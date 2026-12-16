//go:build darwin || linux

package cli

//fugaro:labels initsecrets

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

type loopResult struct {
	res *initflow.Result
	err error
}

// start runs the stage's loop in the background, as init does on a terminal.
func (r *secretsRig) start(ctx context.Context) chan loopResult {
	done := make(chan loopResult, 1)
	go func() {
		res, err := initflow.Run(ctx, []initflow.Stage{r.stage}, r.e.options())
		done <- loopResult{res, err}
	}()
	return done
}

func waitLoop(t *testing.T, done chan loopResult) loopResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the loop did not return")
		return loopResult{}
	}
}

// answer waits for the nth prompt containing marker and for the terminal to
// stop echoing, then types input as the user would.
func (r *secretsRig) answer(t *testing.T, f *ttyFixture, marker string, n int, input string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); strings.Count(r.errOut.String(), marker) < n; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no prompt %q (%d): stderr %q", marker, n, r.errOut.String())
		}
	}
	f.waitEcho(t, false)
	if len(input) > 4096 {
		// More than the terminal buffers: the stage stops reading at the
		// error, so the rest of the paste is not for this goroutine to wait on.
		go func() { _, _ = f.master.WriteString(input) }()
		return
	}
	if _, err := f.master.WriteString(input); err != nil {
		t.Fatal(err)
	}
}

func queued(t *testing.T, f *ttyFixture) int {
	t.Helper()
	n, err := unix.IoctlGetInt(int(f.tty.Fd()), ioctlInputQueue)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// pastes: the answers of a Bitbucket checkout's whole prompt sequence.
func (r *secretsRig) bitbucketSession(t *testing.T, f *ttyFixture, claude string) {
	r.answer(t, f, "bitbucket-token (input hidden)", 1, "bb-secret-value-EXAMPLE\n")
}

// The prompts are hidden, validate, store through the engine, and nothing
// the user types is ever shown, printed or put in the result.
func TestSecretPromptHidden(t *testing.T) {
	f := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, f.tty)
	done := r.start(context.Background())
	r.bitbucketSession(t, f, "claude-oauth-token")
	lr := waitLoop(t, done)
	if lr.err != nil || lr.res.Failed != nil || stateOf(lr.res, "secrets") != initflow.Changed {
		t.Fatalf("%v, %+v", lr.err, lr.res)
	}
	// bitbucket-token has no project-wide default (round 2, the owner's ruling
	// of 2026-10-15: a repository access token is issued for one repository),
	// so the prompt stores this repository's own copy -- where claude-oauth-token
	// goes too, for its own reason (person-owned; see the next test).
	if got := r.store.latest(bitbucketSlug, "bitbucket-token"); got != "bb-secret-value-EXAMPLE" {
		t.Errorf("bitbucket-token = %q", got)
	}
	if got := r.store.latestProject("aurora", "bitbucket-token"); got != "" {
		t.Errorf("bitbucket-token was stored project-wide: %q", got)
	}
	f.waitEcho(t, true)
	time.Sleep(100 * time.Millisecond) // let any echo arrive
	if d := f.displayed(); strings.Contains(d, "EXAMPLE") {
		t.Fatalf("the terminal echoed a value: %q", d)
	}
	if !strings.Contains(r.errOut.String(), "(input hidden)") {
		t.Errorf("prompts: %q", r.errOut.String())
	}
	// Nothing the user typed is in any output; held values are released.
	for _, v := range []string{"bb-secret-value-EXAMPLE", tokenValue} {
		noLeak(t, v, resultJSON(t, lr.res), r.out.String(), r.errOut.String())
	}
	for _, h := range r.e.redact {
		if h != "" {
			t.Errorf("a value is still held for redaction: %q", h)
		}
	}
}

// A repository the project's own allow_data_to does not name never writes the
// project copy (code review, high). project_secrets.bitbucket-token lists
// acme/other alone, so the shared copy belongs to acme/other: init on
// acme/app must store this repository's own copy -- the container the job it
// is about to deploy mounts -- and leave the shared one exactly as it found
// it. The scope test the stage used before this was repo-unaware ("the list
// is non-empty, so the name has a project-wide meaning"), so the prompt wrote
// the typed value over acme/other's copy, a copy acme/app may not even mount,
// and Verify then failed: it reads the same eligibility back per repository.
func TestSecretsStageKeepsTheProjectCopyForARepoItDoesNotAllow(t *testing.T) {
	f := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, f.tty)
	r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
		"bitbucket-token": {AllowDataTo: []string{"acme/other"}},
	}
	// The shared copy, already stored by the repository the list names.
	r.store.seedProject("aurora", "bitbucket-token", "acme-others-token-EXAMPLE")
	done := r.start(context.Background())
	r.bitbucketSession(t, f, "claude-oauth-token")
	lr := waitLoop(t, done)
	if lr.err != nil || lr.res.Failed != nil || stateOf(lr.res, "secrets") != initflow.Changed {
		t.Fatalf("%v, %+v", lr.err, lr.res)
	}
	if got := r.store.latestProject("aurora", "bitbucket-token"); got != "acme-others-token-EXAMPLE" {
		t.Errorf("the shared project copy another repository mounts was overwritten: %q", got)
	}
	if got := r.store.latest(bitbucketSlug, "bitbucket-token"); got != "bb-secret-value-EXAMPLE" {
		t.Errorf("this repository's own copy = %q", got)
	}
	if !strings.Contains(r.errOut.String(), "in this repository's own copy") {
		t.Errorf("the prompt does not say where the value goes: %q", r.errOut.String())
	}
	for _, v := range []string{"bb-secret-value-EXAMPLE", tokenValue} {
		noLeak(t, v, r.out.String(), r.errOut.String(), resultJSON(t, lr.res))
	}
}

// A multi-line PEM is pasted once, hidden, and stored whole with its line
// breaks, whatever line ends the terminal sends.
func TestMultilinePEMAccepted(t *testing.T) {
	for name, nl := range map[string]string{"CR": "\r", "CRLF": "\r\n", "LF": "\n"} {
		t.Run(name, func(t *testing.T) {
			f := newTTY(t)
			r := newSecretsRig(t, githubOrigin, f.tty)
			done := r.start(context.Background())
			r.answer(t, f, "github-app-key (input hidden)", 1, strings.ReplaceAll(pemValue, "\n", nl))
			lr := waitLoop(t, done)
			if lr.err != nil || lr.res.Failed != nil {
				t.Fatalf("%v, %+v", lr.err, lr.res)
			}
			if got := r.store.latestProject("aurora", "github-app-key"); got != pemValue {
				t.Fatalf("stored %q", got)
			}
			// The project-scope prompt names the command that stores this
			// repository's own copy instead (code review, low): the stage has
			// no --repo flag of its own and `fugaro update --repo` never runs
			// it, so pointing at a flag of this command would send the person
			// looking for one that does not exist.
			if !strings.Contains(r.errOut.String(), "creds set github-app-key") {
				t.Errorf("the prompt does not name the repository-copy command: %q", r.errOut.String())
			}
			// Typed in this run: the App pre-check may use it from memory.
			if string(r.e.r.appKeyMem) != pemValue {
				t.Fatalf("the typed key is not held in memory for the pre-check")
			}
			f.waitEcho(t, true)
			time.Sleep(100 * time.Millisecond)
			if d := f.displayed(); strings.Contains(d, "EXAMPLE") || strings.Contains(d, "MIIE") {
				t.Fatalf("the terminal echoed the key: %q", d)
			}
			noLeak(t, pemValue, resultJSON(t, lr.res), r.out.String(), r.errOut.String())
		})
	}
}

// A paste that is not a PEM, and Ctrl-C mid-paste, store nothing, restore
// the terminal and never quote what was typed.
func TestPEMPasteRefusedOrCancelled(t *testing.T) {
	for name, input := range map[string]string{
		"not a pem":      "just-some-text-EXAMPLE\r",
		"ctrl-c":         "-----BEGIN RSA PRIVATE KEY-----\rMIIEEXAMPLEpartial0000\r\x03",
		"ctrl-d":         "-----BEGIN RSA PRIVATE KEY-----\rMIIEEXAMPLEpartial0000\r\x04",
		"over the cap":   "",
		"too many lines": "",
	} {
		t.Run(name, func(t *testing.T) {
			if name == "over the cap" {
				input = "-----BEGIN RSA PRIVATE KEY-----\r" + strings.Repeat("A", 70*1024) + "\r-----END RSA PRIVATE KEY-----\r"
			}
			if name == "too many lines" {
				input = strings.ReplaceAll(longPEM(200), "\n", "\r")
			}
			f := newTTY(t)
			r := newSecretsRig(t, githubOrigin, f.tty)
			r.store.seed(mustSlug("github", "acme/app"), "claude-oauth-token", "stored-already-0001")
			done := r.start(context.Background())
			r.answer(t, f, "github-app-key (input hidden)", 1, input)
			lr := waitLoop(t, done)
			if lr.res == nil || lr.res.Failed == nil || r.store.setCalls() != 0 {
				t.Fatalf("%+v sets %d", lr.res, r.store.setCalls())
			}
			if lr.res.Failed != nil {
				if strings.Contains(lr.res.Failed.Error+lr.res.Cause.Error()+r.errOut.String(), "EXAMPLE") {
					t.Fatalf("an error quoted the paste: %+v", lr.res.Failed)
				}
			}
			f.abandoned = false
			f.waitEcho(t, true)
		})
	}
}

// --yes and --non-interactive never prompt and never read the terminal:
// the value typed ahead stays in the terminal's queue.
func TestFlagsNeverPrompt(t *testing.T) {
	for name, set := range map[string]func(*initOptions){
		"--yes":                   func(o *initOptions) { o.yes = true },
		"--non-interactive":       func(o *initOptions) { o.nonInteractive = true },
		"--yes --non-interactive": func(o *initOptions) { o.yes, o.nonInteractive = true, true },
		"--json":                  func(o *initOptions) { o.asJSON = true },
	} {
		t.Run(name, func(t *testing.T) {
			f := newTTY(t)
			r := newSecretsRig(t, bitbucketOrigin, f.tty, set)
			if _, err := f.master.WriteString(tokenValue + "\n"); err != nil {
				t.Fatal(err)
			}
			time.Sleep(100 * time.Millisecond)
			before := queued(t, f)
			res, err := r.run(t)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(r.errOut.String(), "hidden") || r.store.setCalls() != 0 || stateOf(res, "secrets") != initflow.NeedsYou {
				t.Fatalf("stderr %q, sets %d, %+v", r.errOut.String(), r.store.setCalls(), res.Stages)
			}
			if after := queued(t, f); after != before || before == 0 {
				t.Fatalf("the terminal was read: %d bytes queued before, %d after", before, after)
			}
			if !f.echo(t) {
				t.Error("the terminal's echo was touched")
			}
			noLeak(t, tokenValue, resultJSON(t, res), r.out.String(), r.errOut.String())
		})
	}
}

// A failing store leaves nothing stored, names the secret and not the value
// (whatever form a server echoes it in), and every output stays clean.
func TestSecretNeverInErrors(t *testing.T) {
	const val = "bb-secret-value-EXAMPLE"
	f := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, f.tty)
	r.store.setHook = func(id string, value []byte) error {
		return errors.New("backend rejected " + string(value) + " / " + "YmItc2VjcmV0LXZhbHVlLUVYQU1QTEU=" + "\nsecond line " + string(value))
	}
	done := r.start(context.Background())
	r.answer(t, f, "bitbucket-token (input hidden)", 1, val+"\n")
	lr := waitLoop(t, done)
	if lr.res.Failed == nil || lr.res.Cause == nil {
		t.Fatalf("%+v", lr.res)
	}
	if !strings.Contains(lr.res.Failed.Error, "bitbucket-token") {
		t.Errorf("the failure does not name the secret: %q", lr.res.Failed.Error)
	}
	if r.store.latest(bitbucketSlug, "bitbucket-token") != "" || len(r.store.secrets) != 0 {
		t.Error("a failed store left state behind")
	}
	noLeak(t, val, lr.res.Failed.Error, lr.res.Failed.Fix, lr.res.Cause.Error(), resultJSON(t, lr.res), r.out.String(), r.errOut.String())
	for _, h := range r.e.redact {
		if h != "" {
			t.Errorf("a value is still held for redaction: %q", h)
		}
	}
	// Exit code 2: a remote failure, like fugaro secrets set.
	if ExitCode(lr.res.Cause) != ExitRemoteError {
		t.Errorf("exit %d", ExitCode(lr.res.Cause))
	}
}

// Against the real client and the Secret Manager fake: a good store creates
// the secret with the labels update --repo adopts; a server that echoes the
// payload (raw, or base64 as sent) in its error cannot make it reach an
// output, and nothing is stored.
func TestSecretsStageAgainstSecretManagerFake(t *testing.T) {
	const val = "bb-secret-value-EXAMPLE"
	session := func(t *testing.T, sm *gcpfake.Secrets, f *ttyFixture) loopResult {
		r := newSecretsRig(t, bitbucketOrigin, f.tty)
		r.e.lc = &localcfg.Config{Name: "aurora", GCPProject: "proj-1234", Region: "us-east5", Repos: map[string]localcfg.Repo{"acme/app": {Provider: "bitbucket"}}, Endpoints: localcfg.Endpoints{SecretManager: sm.URL + "/", NoAuth: true}}
		r.stage = newSecretsStage(r.e) // the real client, not the memStore
		sm.Seed(gcp.SecretID(bitbucketSlug, "claude-oauth-token"), map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: mustLabel(t, bitbucketSlug), gcp.LabelSecret: "claude-oauth-token"}, []byte(tokenValue))
		done := r.start(context.Background())
		r.answer(t, f, "bitbucket-token (input hidden)", 1, val+"\n")
		lr := waitLoop(t, done)
		noLeak(t, val, resultJSON(t, lr.res), r.out.String(), r.errOut.String())
		if lr.res.Cause != nil {
			noLeak(t, val, lr.res.Cause.Error(), lr.res.Failed.Error)
		}
		return lr
	}
	t.Run("stored", func(t *testing.T) {
		sm := gcpfake.NewSecrets(t)
		lr := session(t, sm, newTTY(t))
		if lr.res.Failed != nil || stateOf(lr.res, "secrets") != initflow.Changed {
			t.Fatalf("%+v", lr.res)
		}
		// The prompt stores the git credential in the repository's own
		// container, where the prompt's own text says it will (round 2, the
		// owner's ruling of 2026-10-15: bitbucket-token has no project-wide
		// default) -- with the repository's labels, never the installation's.
		id := gcp.SecretID(bitbucketSlug, "bitbucket-token")
		if string(sm.Latest(id)) != val {
			t.Fatalf("stored %q, want %s", sm.Latest(id), id)
		}
		if sm.Latest(gcp.ProjectSecretID("aurora", "bitbucket-token")) != nil {
			t.Error("the prompt stored a project copy of a per-repository credential")
		}
		var labels map[string]string
		for _, rq := range sm.Requests() {
			if rq.Method == "POST" && strings.HasSuffix(rq.Path, "/secrets") {
				var body struct{ Labels map[string]string }
				_ = json.Unmarshal(rq.Body, &body)
				labels = body.Labels
			}
		}
		if labels[gcp.LabelManaged] != gcp.ManagedValue || labels[gcp.LabelProject] != "" || labels[gcp.LabelRepo] != mustLabel(t, bitbucketSlug) || labels[gcp.LabelSecret] != "bitbucket-token" {
			t.Errorf("labels = %v", labels)
		}
	})
	t.Run("the server echoes the payload", func(t *testing.T) {
		sm := gcpfake.NewSecrets(t)
		sm.FailAddVersion = "bad payload " + val + " " + base64.StdEncoding.EncodeToString([]byte(val))
		lr := session(t, sm, newTTY(t))
		if lr.res.Failed == nil || !strings.Contains(lr.res.Failed.Error, "bitbucket-token") {
			t.Fatalf("%+v", lr.res)
		}
		if sm.Latest(gcp.SecretID(bitbucketSlug, "bitbucket-token")) != nil {
			t.Error("a value was stored")
		}
	})
}

func mustLabel(t *testing.T, slug string) string {
	t.Helper()
	l, err := gcp.RepoLabel(slug)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

// --json never prompts and confirms no step at all, on a terminal in every
// other way: the run stops at the first step that needs a word — the local
// config write the installation would otherwise make — so the secrets stage,
// whose value only a terminal can take, is never reached, and nothing is read
// or stored.
func TestJSONNeverPromptsThroughTheCommand(t *testing.T) {
	initOnTTY(t, true)
}

func initOnTTY(t *testing.T, asJSON bool) {
	const val = "bb-secret-value-EXAMPLE"
	r := newInitRig(t)
	r.stateBucket()
	r.script["plan"] = map[string]any{"exit": 0}
	r.save(t)
	testutil.IsolateGit(t)
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", "https://bitbucket.org/acme/sandbox.git")
	if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(checkoutYAML("bitbucket", "oauth", "aurora", "")), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, dir, "add", "fugaro.yaml")
	testutil.Git(t, dir, "commit", "-q", "-m", "fugaro.yaml")
	fetched(t, dir) // the stages read the default branch's file
	for _, k := range agentMarkers {
		t.Setenv(k, "")
	}
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = realWriterIsTerminal })
	t.Chdir(dir)

	f := newTTY(t)
	cmd := NewRootCmd()
	var out, errOut syncBuf
	cmd.SetIn(f.tty)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	args := []string{"setup"}
	if asJSON {
		args = append(args, "--json")
	}
	cmd.SetArgs(args)
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	rig := &secretsRig{errOut: &errOut}
	// The installation's local config write is the last confirmation before the
	// secrets stage. Nothing is typed at it (T7): the person at the terminal is
	// the whole answer, so this only waits for the run to reach it.
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(errOut.String()+out.String(), "written as shown"); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the run never reached the local config confirmation: %q", errOut.String())
		}
	}
	if asJSON {
		_, _ = f.master.WriteString(val + "\n") // typed ahead: must stay unread
		time.Sleep(100 * time.Millisecond)
		before := queued(t, f)
		var err error
		select {
		case err = <-done:
		case <-time.After(20 * time.Second):
			t.Fatal("init did not return")
		}
		if ExitCode(err) != ExitUserError {
			t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, errOut.String())
		}
		// --json confirms no step at all, so the run stops at the first step it
		// cannot confirm -- the local config write -- and every later stage,
		// the secrets stage among them, is blocked: --json never prompts, and
		// here it never gets as far as the hidden read. The refusal's own
		// sentence is one clause on the screen and the whole of it in the log
		// the failed step names (report.Brief).
		if whole := errOut.String() + namedLog(t, errOut.String()); !strings.Contains(whole, "not confirmed (--json confirms no step") {
			t.Fatalf("no --json refusal: %q", whole)
		}
		var res convergeJSON
		if jerr := json.Unmarshal([]byte(out.String()), &res); jerr != nil || res.state("installation") != "failed" || res.state("secrets") != "blocked" {
			t.Fatalf("%v:\n%s", jerr, out.String())
		}
		if strings.Contains(errOut.String(), "hidden") || queued(t, f) != before || before == 0 {
			t.Fatalf("a prompt was shown or the terminal read: %q", errOut.String())
		}
		for _, rq := range r.sm.Requests() {
			if rq.Method == "POST" {
				t.Fatalf("the stage wrote to Secret Manager: %s", rq.Path)
			}
		}
		noLeak(t, val, out.String(), errOut.String()) // the terminal's own echo of the typed-ahead line is not the program's
		return
	}
	rig.answer(t, f, "bitbucket-token (input hidden)", 1, val+"\n")
	var err error
	select {
	case err = <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("init did not return")
	}
	// The repository stage after the secrets is not what is under test: this
	// rig has no base image for it, which it refuses before any cloud call.
	if err != nil && !strings.Contains(err.Error(), "no base_images entry") {
		t.Fatalf("%v\n%s", err, errOut.String())
	}
	slug := mustSlug("bitbucket", "acme/sandbox")
	// Both land in the repository's own container: bitbucket-token has no
	// project-wide default (a repository access token serves one repository),
	// and the Claude token is person-owned.
	if string(r.sm.Latest(gcp.SecretID(slug, "bitbucket-token"))) != val || string(r.sm.Latest(gcp.SecretID(slug, "claude-oauth-token"))) != tokenValue {
		t.Fatal("the values were not stored")
	}
	if r.sm.Latest(gcp.ProjectSecretID("aurora", "bitbucket-token")) != nil {
		t.Error("the git credential was stored project-wide")
	}
	f.waitEcho(t, true)
	time.Sleep(100 * time.Millisecond)
	for _, v := range []string{val, tokenValue} {
		noLeak(t, v, out.String(), errOut.String(), f.displayed())
	}
}

// The update door asks for a value only under --ask (D3347, R18). C1's
// stand-in answers `fugaro update` with the working directory's checkout, and
// for the name the node covers and this machine's config cannot store, that
// checkout's prompt is the only step that takes it — but the flag is what turns
// the prompt on here, where every other door asks at any real terminal. Without
// it the stage asks nothing and leaves the `fugaro secrets set` line; with it,
// at the owner's own terminal, it asks and stores where projectScope decides.
func TestUpdateAsksValuesOnlyUnderAsk(t *testing.T) {
	rig := func(t *testing.T, f *ttyFixture) *secretsRig {
		t.Helper()
		r := newSecretsRig(t, bitbucketOrigin, f.tty, func(o *initOptions) { o.door = updateDoor.name })
		r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
			"claude-oauth-token": {AllowDataTo: []string{"acme/app"}},
		}
		readNodeFrom(r, bitbucketTokenNode(t, "bitbucket/acme/app"))
		r.store.seedProject(r.e.lc.Name, "claude-oauth-token", tokenValue)
		return r
	}

	t.Run("without --ask the value is left, never prompted for", func(t *testing.T) {
		f := newTTY(t)
		r := rig(t, f)
		lr := waitLoop(t, r.start(context.Background()))
		if got := stateOf(lr.res, initflow.Secrets); got != initflow.NeedsYou {
			t.Fatalf("state = %q, want needs you: a value is missing and the flag was not passed", got)
		}
		if strings.Contains(r.errOut.String(), "(input hidden)") {
			t.Fatalf("the update door prompted without --ask: %q", r.errOut.String())
		}
		if got := r.store.latestProject(r.e.lc.Name, "bitbucket-token"); got != "" {
			t.Fatalf("a value was stored without --ask: %q", got)
		}
		if strings.Contains(r.out.String(), initflow.AskValues()) {
			t.Errorf("the flag's value line printed where nothing is asked: %q", r.out.String())
		}
	})

	t.Run("with --ask it asks and stores the value it read about", func(t *testing.T) {
		f := newTTY(t)
		r := rig(t, f)
		r.e.r.o.ask = true
		done := r.start(context.Background())
		r.answer(t, f, "bitbucket-token (input hidden)", 1, "bb-secret-value-EXAMPLE\n")
		lr := waitLoop(t, done)
		if lr.err != nil || lr.res.Failed != nil {
			t.Fatalf("%v, %+v: the update door did not ask for the token it read about (stderr %q)", lr.err, lr.res, r.errOut.String())
		}
		if got := stateOf(lr.res, initflow.Secrets); got != initflow.Changed {
			t.Fatalf("state = %q, want changed: the value was taken at the prompt", got)
		}
		// The prompt's own decision, which is the checkout door's: the name the
		// node makes project-wide is stored in the installation's own container.
		if got := r.store.latestProject(r.e.lc.Name, "bitbucket-token"); got != "bb-secret-value-EXAMPLE" {
			t.Fatalf("the project's copy = %q, want the value the prompt took", got)
		}
		// And the flag's own line, printed by the stage where it really asks and
		// not by the gate, which knows neither that a value is missing nor that
		// this checkout can be asked about (D3347, R18).
		if !strings.Contains(r.out.String(), initflow.AskValues()) {
			t.Errorf("--ask did not say that the value is asked for here: %q", r.out.String())
		}
		for _, l := range lr.res.Left {
			if strings.Contains(strings.Join(l.Commands, "\n"), "fugaro update") {
				t.Fatalf("the run left its own door for a value it took: %v", l.Commands)
			}
		}
		noLeak(t, "bb-secret-value-EXAMPLE", tokenValue, resultJSON(t, lr.res), r.out.String(), r.errOut.String())
	})

	t.Run("with --ask and every name stored the flag says nothing", func(t *testing.T) {
		f := newTTY(t)
		r := rig(t, f)
		r.e.r.o.ask = true
		// The one name this rig finds missing is stored where the stage reads
		// it, so the flag has no value to ask for and its line must not promise
		// one.
		r.store.seedProject(r.e.lc.Name, "bitbucket-token", "stored-EXAMPLE")
		lr := waitLoop(t, r.start(context.Background()))
		if got := stateOf(lr.res, initflow.Secrets); got != initflow.Done {
			t.Fatalf("state = %q, want done: every name is stored (stderr %q)", got, r.errOut.String())
		}
		if strings.Contains(r.errOut.String(), "(input hidden)") {
			t.Fatalf("the stage prompted where every name is stored: %q", r.errOut.String())
		}
		if strings.Contains(r.out.String(), initflow.AskValues()) {
			t.Errorf("--ask printed its value line where no value is missing: %q", r.out.String())
		}
	})
}

func startPEM(ctx context.Context, t *testing.T, f *ttyFixture, prompt *hiddenPromptBuf) chan readResult {
	t.Helper()
	if err := pty.Setsize(f.master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	done := make(chan readResult, 1)
	go func() {
		v, err := readHiddenPEM(ctx, f.tty, prompt, "github-app-key")
		done <- readResult{v, err}
	}()
	f.waitEcho(t, false)
	return done
}

// Only the count of lines reaches the screen, never a line of the key.
func TestReadHiddenPEMShowsLineCount(t *testing.T) {
	f := newTTY(t)
	var prompt hiddenPromptBuf
	done := startPEM(context.Background(), t, f, &prompt)
	want := longPEM(28)
	typeAt(t, f, strings.ReplaceAll(want, "\n", "\r"))
	r := waitRead(t, done)
	if r.err != nil || string(r.value) != want {
		t.Fatalf("read %d bytes, %v", len(r.value), r.err)
	}
	f.waitEcho(t, true)
	time.Sleep(100 * time.Millisecond)
	if !strings.Contains(prompt.String(), "28 lines") {
		t.Errorf("no line count in %q", prompt.String())
	}
	for _, shown := range []string{prompt.String(), f.displayed()} {
		if strings.Contains(shown, "MIIE") || strings.Contains(shown, "EXAMPLE") || strings.Contains(shown, "RSA") {
			t.Errorf("a line of the key reached the screen: %q", shown)
		}
	}
}

// The rules the stage kept: Backspace and Ctrl-U within a line, Ctrl-D, Ctrl-C,
// a control byte after ESC [, a cancelled ctx; the terminal is restored each time.
func TestReadHiddenPEMRules(t *testing.T) {
	const begin, end = "-----BEGIN RSA PRIVATE KEY-----\r", "-----END RSA PRIVATE KEY-----\r"
	for _, c := range []struct {
		name, in, want string
		cancelled      bool
		errHas         string
	}{
		{name: "backspace and ctrl-u edit the current line", in: "-----BEGIN RSA PRIVATE KEYzz\x7f\x7f-----\rjunk\x15MIIEAAAA\r" + end, want: "-----BEGIN RSA PRIVATE KEY-----\nMIIEAAAA\n-----END RSA PRIVATE KEY-----\n"},
		{name: "ctrl-d ends the input", in: begin + "MIIEAAAA\r\x04", errHas: "before the -----END line"},
		{name: "ctrl-c cancels", in: begin + "MIIEAAAA\r\x03", cancelled: true},
		{name: "ctrl-c after ESC [ still cancels", in: begin + "\x1b[\x03", cancelled: true},
		{name: "enter after ESC still lands", in: begin + "MIIEAAAA\x1b\r" + end, want: "-----BEGIN RSA PRIVATE KEY-----\nMIIEAAAA\n-----END RSA PRIVATE KEY-----\n"},
		{name: "backspace at a line start leaves the lines before it", in: begin + "\x7f\x7f\x08MIIEAAAA\r\x7f" + end, want: "-----BEGIN RSA PRIVATE KEY-----\nMIIEAAAA\n-----END RSA PRIVATE KEY-----\n"},
		{name: "a -----ENDX line is a body line", in: begin + "-----ENDX\rMIIEAAAA\r" + end, want: "-----BEGIN RSA PRIVATE KEY-----\n-----ENDX\nMIIEAAAA\n-----END RSA PRIVATE KEY-----\n"},
		{name: "not a pem", in: "just text\r", errHas: "-----BEGIN"},
		{name: "too many lines", in: strings.ReplaceAll(longPEM(maxPEMLines+5), "\n", "\r"), errHas: "more than"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTTY(t)
			var prompt hiddenPromptBuf
			done := startPEM(context.Background(), t, f, &prompt)
			typeAt(t, f, c.in)
			r := waitRead(t, done)
			switch {
			case c.cancelled:
				if !errors.Is(r.err, errCancelled) || r.value != nil {
					t.Fatalf("read = %q, %v", r.value, r.err)
				}
			case c.errHas != "":
				if r.err == nil || !strings.Contains(r.err.Error(), c.errHas) || r.value != nil {
					t.Fatalf("read = %q, %v", r.value, r.err)
				}
			case r.err != nil || string(r.value) != c.want:
				t.Fatalf("read = %q, %v", r.value, r.err)
			}
			f.waitEcho(t, true)
		})
	}
	t.Run("a cancelled ctx", func(t *testing.T) {
		f := newTTY(t)
		var prompt hiddenPromptBuf
		ctx, cancel := context.WithCancel(context.Background())
		done := startPEM(ctx, t, f, &prompt)
		cancel()
		if r := waitRead(t, done); !errors.Is(r.err, errCancelled) || r.value != nil {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
		f.waitEcho(t, true)
		f.abandoned = true
	})
}

// An over-cap paste is read and discarded to its -----END line, so its tail is
// not left in the tty queue for the shell to run once fugaro exits.
func TestReadHiddenPEMCapSwallowsTheTail(t *testing.T) {
	// A Ctrl-D at a line start or a -----ENDX line in the tail must not end the discard early.
	for name, mid := range map[string]string{"plain": "", "ctrl-d in the tail": "\x04AAA\r", "ENDX line in the tail": "-----ENDX\r"} {
		t.Run(name, func(t *testing.T) { capSwallowsTheTail(t, mid) })
	}
}

func capSwallowsTheTail(t *testing.T, mid string) {
	f := newTTY(t)
	var prompt hiddenPromptBuf
	done := startPEM(context.Background(), t, f, &prompt)
	line := strings.Repeat("A", 999) + "\r"
	paste := "-----BEGIN RSA PRIVATE KEY-----\r" + strings.Repeat(line, (maxSecretBytes+3000)/1000) + mid + strings.Repeat(line, 3) + "-----END RSA PRIVATE KEY-----\r"
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		f.master.WriteString(paste)
	}()
	r := waitRead(t, done)
	if r.err == nil || !strings.Contains(r.err.Error(), "64 KiB") || r.value != nil {
		t.Fatalf("read = %q, %v", r.value, r.err)
	}
	select {
	case <-wrote:
	case <-time.After(5 * time.Second):
		t.Fatal("the tail of the paste was left unread")
	}
	f.waitEcho(t, true)
	var p2 hiddenPromptBuf
	done = startHidden(context.Background(), t, f, &p2)
	typeAt(t, f, "ok\r")
	if r := waitRead(t, done); string(r.value) != "ok" {
		t.Fatalf("a later read saw %q, %v", r.value, r.err)
	}
}

// Input still queued when a hidden prompt returns is dropped, on a refusal and
// on a success alike: the tail of a paste must not reach the next reader (the
// shell). The tail is written from inside the engine's own callback, so it is
// queued before the engine returns.
func TestHiddenPromptFlushesPendingInput(t *testing.T) {
	const tail = "KEYBODYTAIL"
	for _, c := range []struct {
		name  string
		paste string
		pem   bool
		last  bool
		fails bool
	}{
		{name: "single line", paste: "abc\r"},
		{name: "PEM refused", paste: "just text\r", pem: true, fails: true},
		{name: "PEM accepted", paste: "-----BEGIN X-----\r", pem: true, last: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newTTY(t)
			var prompt hiddenPromptBuf
			queueTail := func() {
				typeAt(t, f, tail)
				for deadline := time.Now().Add(5 * time.Second); queued(t, f) == 0; time.Sleep(5 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Error("the tail never reached the tty queue")
						return
					}
				}
			}
			done := make(chan readResult, 1)
			go func() {
				var v []byte
				var err error
				if c.pem {
					v, err = readHiddenRaw(context.Background(), f.tty, &prompt, "P: ", func(int, int) {}, &hiddenLines{
						eof: errors.New("eof"),
						onLine: func(int, []byte) (bool, error) {
							queueTail()
							if c.fails {
								return false, errors.New("refused")
							}
							return c.last, nil
						},
					})
				} else {
					v, err = readHiddenRaw(context.Background(), f.tty, &prompt, "P: ", func(before, after int) {
						if before == 0 {
							queueTail()
						}
					}, nil)
				}
				done <- readResult{v, err}
			}()
			f.waitEcho(t, false)
			typeAt(t, f, c.paste)
			waitRead(t, done)
			f.waitEcho(t, true)
			if n := queued(t, f); n != 0 {
				t.Fatalf("%d bytes of the tail are still queued for the next reader", n)
			}
			var p2 hiddenPromptBuf
			done = startHidden(context.Background(), t, f, &p2)
			typeAt(t, f, "ok\r")
			if r := waitRead(t, done); string(r.value) != "ok" {
				t.Fatalf("a later read saw %q, %v", r.value, r.err)
			}
		})
	}
}
