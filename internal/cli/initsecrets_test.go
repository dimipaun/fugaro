package cli

//fugaro:labels initsecrets

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// pemValue is a fake key; its body lines are what a leak check looks for.
const pemValue = "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAfakefakefakefake0000EXAMPLE\nZmFrZWZha2VmYWtl0000EXAMPLEEXAMPLE0000\n-----END RSA PRIVATE KEY-----\n"

// syncBuf is a buffer a test reads while the stage writes to it.
type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *syncBuf) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

// memStore is a Secret Manager that keeps what it is given in memory, with
// failure injection. It has no read of a value either.
type memStore struct {
	mu      sync.Mutex
	secrets map[string]*memSecret
	sets    int
	lists   int
	listErr error
	// setHook, when set, is called with each value before it is stored; its
	// error fails the store, leaving nothing.
	setHook func(id string, value []byte) error
}

type memSecret struct {
	labels   map[string]string
	versions [][]byte
}

func newMemStore() *memStore { return &memStore{secrets: map[string]*memSecret{}} }

func (m *memStore) seed(slug, name string, value string) {
	label, _ := gcp.RepoLabel(slug)
	id := gcp.SecretID(slug, name)
	s := &memSecret{labels: map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}}
	if value != "" {
		s.versions = append(s.versions, []byte(value))
	}
	m.secrets[id] = s
}

func (m *memStore) List(_ context.Context, labels map[string]string) ([]gcp.SecretInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lists++
	if m.listErr != nil {
		return nil, m.listErr
	}
	var out []gcp.SecretInfo
	for id, s := range m.secrets {
		match := true
		for k, v := range labels {
			match = match && s.labels[k] == v
		}
		if !match {
			continue
		}
		info := gcp.SecretInfo{ID: id, Labels: s.labels, Versions: len(s.versions)}
		if n := len(s.versions); n > 0 {
			info.Latest = fmt.Sprint(n)
		}
		out = append(out, info)
	}
	return out, nil
}

func (m *memStore) Set(_ context.Context, id string, value []byte, labels map[string]string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sets++
	if m.setHook != nil {
		if err := m.setHook(id, value); err != nil {
			return "", err
		}
	}
	s := m.secrets[id]
	if s == nil {
		s = &memSecret{labels: labels}
		m.secrets[id] = s
	}
	s.versions = append(s.versions, append([]byte(nil), value...))
	return fmt.Sprint(len(s.versions)), nil
}

// seedProject stores a project-wide copy: the labels fugaro secrets set
// --project-wide writes and every project-wide listing reads (design §4),
// under the installation's own ID (gcp.ProjectSecretID), not a repository's.
func (m *memStore) seedProject(project, name, value string) {
	s := &memSecret{labels: map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: project, gcp.LabelSecret: name}}
	if value != "" {
		s.versions = append(s.versions, []byte(value))
	}
	m.secrets[gcp.ProjectSecretID(project, name)] = s
}

func (m *memStore) latest(slug, name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.secrets[gcp.SecretID(slug, name)]; s != nil && len(s.versions) > 0 {
		return string(s.versions[len(s.versions)-1])
	}
	return ""
}

// latestProject is latest for a project-wide copy (D2's default scope for a
// name that has a project-wide meaning, gcp.ProjectSecretID).
func (m *memStore) latestProject(project, name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s := m.secrets[gcp.ProjectSecretID(project, name)]; s != nil && len(s.versions) > 0 {
		return string(s.versions[len(s.versions)-1])
	}
	return ""
}

func (m *memStore) setCalls() int { m.mu.Lock(); defer m.mu.Unlock(); return m.sets }

// secretsRig is the secrets stage in the loop, in a checkout of origin, with
// the given stdin.
type secretsRig struct {
	e      *initEngine
	stage  *secretsStage
	store  *memStore
	out    *syncBuf // the loop's account (stdout)
	errOut *syncBuf // prompts and warnings (stderr)
	dir    string   // the checkout
}

var realWriterIsTerminal = writerIsTerminal

// checkoutYAML is a fugaro.yaml of project aurora for provider, with the auth
// set to the caller's value (and extra lines of the workflow, such as secrets).
func checkoutYAML(provider, auth, project string, workflowExtra string) string {
	return "version: 1\nproject: " + project + "\ngit: { provider: " + provider + " }\nagent: { auth: " + auth + " }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh }" + workflowExtra + " }\n"
}

// writeConfig (re)writes the checkout's fugaro.yaml.
// The stage reads the default branch's file (a checkout's working tree is not
// to be trusted), so it is committed and fetched as origin/main.
func (r *secretsRig) writeConfig(t *testing.T, yaml string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, "fugaro.yaml"), []byte(yaml), 0o644); err != nil {
		t.Fatal(err)
	}
	testutil.Git(t, r.dir, "add", "fugaro.yaml")
	testutil.Git(t, r.dir, "commit", "-q", "--allow-empty", "-m", "fugaro.yaml")
	fetched(t, r.dir)
}

// workflowSecretConfig is a default branch whose workflow declares the
// application secret name, so the stage's wanted list carries it (the names
// the repository's jobs mount, one of which is a workflow's own).
func (r *secretsRig) workflowSecretConfig(t *testing.T, name string) {
	t.Helper()
	provider := r.e.lc.Repos["acme/app"].Provider
	r.writeConfig(t, checkoutYAML(provider, "oauth", "aurora", ", secrets: [{ name: "+name+", env: APP_SIGNING_KEY }]"))
}

// removeConfig is a default branch with no fugaro.yaml.
func (r *secretsRig) removeConfig(t *testing.T) {
	t.Helper()
	testutil.Git(t, r.dir, "rm", "-q", "-f", "fugaro.yaml")
	testutil.Git(t, r.dir, "commit", "-q", "-m", "no fugaro.yaml")
	fetched(t, r.dir)
}

// newSecretsRig makes a checkout whose origin is origin, runs from it, and
// builds the stage over a memStore (open is replaced; the fake-server tests
// use the real client instead).
func newSecretsRig(t *testing.T, origin string, in io.Reader, opts ...func(*initOptions)) *secretsRig {
	t.Helper()
	testutil.IsolateGit(t)
	// The rig runs the init flow from a checkout that has an origin, so every
	// command in it remembers that checkout (recordCheckout): under a config
	// home of the test's own, never the developer's — which is what this
	// override is for.
	isolateProjects(t, t.TempDir())
	dir := t.TempDir()
	testutil.Git(t, dir, "init", "-q", "-b", "main")
	testutil.Git(t, dir, "remote", "add", "origin", origin)
	t.Chdir(dir)
	r := &secretsRig{store: newMemStore(), out: &syncBuf{}, errOut: &syncBuf{}, dir: dir}
	cmd := NewRootCmd()
	cmd.SetIn(in)
	cmd.SetErr(r.errOut)
	o := &initOptions{}
	for _, f := range opts {
		f(o)
	}
	r.e = &initEngine{r: &initRun{o: o, w: r.out, cmd: cmd}, lc: &localcfg.Config{Name: "aurora"}}
	provider := "github"
	if strings.Contains(origin, "bitbucket") {
		provider = "bitbucket"
	}
	// The repository is the project's own (the local config lists it): the
	// hostile-checkout gate has its own tests.
	r.e.lc.Repos = map[string]localcfg.Repo{"acme/app": {Provider: provider}}
	r.writeConfig(t, checkoutYAML(provider, "oauth", "aurora", ""))
	for _, k := range agentMarkers {
		t.Setenv(k, "") // this session may be a coding agent's
	}
	writerIsTerminal = func(io.Writer) bool { return true } // the tests' buffers stand for the terminal
	t.Cleanup(func() { writerIsTerminal = realWriterIsTerminal })
	r.stage = newSecretsStage(r.e)
	r.stage.open = func(context.Context) (secretStore, error) { return r.store, nil }
	old := selfCommand
	selfCommand = func() string { return "fugaro" }
	t.Cleanup(func() { selfCommand = old })
	return r
}

func (r *secretsRig) run(t *testing.T) (*initflow.Result, error) {
	t.Helper()
	return r.e.r.runStages(context.Background(), []initflow.Stage{r.stage}, r.e.options())
}

// noLeak fails when any of texts holds value, or its base64 or JSON form,
// or (for a multi-line value) one of its longer lines.
func noLeak(t *testing.T, value string, texts ...string) {
	t.Helper()
	esc, _ := json.Marshal(value)
	forms := []string{value, base64.StdEncoding.EncodeToString([]byte(value)), strings.Trim(string(esc), `"`)}
	for _, l := range strings.Split(value, "\n") {
		if len(l) >= 12 {
			forms = append(forms, l)
		}
	}
	for _, text := range texts {
		for _, f := range forms {
			if strings.Contains(text, f) {
				t.Fatalf("a secret value reached an output: %q in %q", f, text)
			}
		}
	}
}

func resultJSON(t *testing.T, res *initflow.Result) string {
	t.Helper()
	b, err := res.JSON()
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func stateOf(res *initflow.Result, name string) initflow.State {
	for _, s := range res.Stages {
		if s.Name == name {
			return s.State
		}
	}
	return ""
}

const (
	githubOrigin    = "https://github.com/acme/app.git"
	bitbucketOrigin = "https://bitbucket.org/acme/app.git"
)

var bitbucketSlug = mustSlug("bitbucket", "acme/app")

// readerSpy is stdin that is not a file, and notes any read.
type readerSpy struct {
	io.Reader
	read bool
}

func (s *readerSpy) Read(p []byte) (int, error) { s.read = true; return s.Reader.Read(p) }

// Stdin that is not a terminal is never read for values: not a spy reader,
// not a pipe holding a value, not even when something claims it is a
// terminal. The stage leaves the one-line commands instead and stores nothing.
func TestNonTTYNeverReadForValues(t *testing.T) {
	t.Run("reader", func(t *testing.T) {
		spy := &readerSpy{Reader: strings.NewReader(tokenValue + "\n")}
		r := newSecretsRig(t, bitbucketOrigin, spy)
		res, err := r.run(t)
		if err != nil {
			t.Fatal(err)
		}
		if spy.read || r.store.setCalls() != 0 || stateOf(res, "secrets") != initflow.NeedsYou || len(res.Left) != 1 {
			t.Fatalf("read %v, sets %d, stages %+v, left %v", spy.read, r.store.setCalls(), res.Stages, res.Left)
		}
		noLeak(t, tokenValue, resultJSON(t, res), r.out.String(), r.errOut.String())
	})
	t.Run("pipe", func(t *testing.T) {
		pr, pw, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { pr.Close() })
		if _, err := pw.WriteString(tokenValue + "\n"); err != nil {
			t.Fatal(err)
		}
		r := newSecretsRig(t, bitbucketOrigin, pr)
		if _, err := r.run(t); err != nil {
			t.Fatal(err)
		}
		pw.Close()
		if rest, _ := io.ReadAll(pr); string(rest) != tokenValue+"\n" || r.store.setCalls() != 0 {
			t.Fatalf("the pipe was read: %q left; sets %d", rest, r.store.setCalls())
		}
	})
	// Even when the terminal test is fooled, the stage reads only a real
	// terminal file: a pipe or a reader still is not one.
	t.Run("claimed terminal", func(t *testing.T) {
		old := stdinIsTerminal
		stdinIsTerminal = func(io.Reader) bool { return true }
		t.Cleanup(func() { stdinIsTerminal = old })
		pr, pw, _ := os.Pipe()
		t.Cleanup(func() { pr.Close(); pw.Close() })
		_, _ = pw.WriteString(tokenValue + "\n")
		for _, in := range []io.Reader{pr, &readerSpy{Reader: strings.NewReader(tokenValue + "\n")}} {
			r := newSecretsRig(t, bitbucketOrigin, in)
			res, err := r.run(t)
			if err != nil {
				t.Fatal(err)
			}
			if spy, ok := in.(*readerSpy); ok && spy.read {
				t.Fatal("a reader was read")
			}
			if r.store.setCalls() != 0 || stateOf(res, "secrets") != initflow.NeedsYou {
				t.Fatalf("sets %d, stages %+v", r.store.setCalls(), res.Stages)
			}
		}
		pw.Close()
		if rest, _ := io.ReadAll(pr); string(rest) != tokenValue+"\n" {
			t.Fatalf("the pipe was read: %q left", rest)
		}
	})
}

func TestSelfCommandQuotesTheBinaryPath(t *testing.T) {
	old := os.Args
	t.Cleanup(func() { os.Args = old })
	for arg, want := range map[string]string{
		"fugaro":                "fugaro",
		"/usr/local/bin/fugaro": "/usr/local/bin/fugaro",
		"./bin/fugaro":          "./bin/fugaro",
		"/My Tools/fugaro":      "'/My Tools/fugaro'",
		"/it's/fugaro":          `'/it'\''s/fugaro'`,
		"/a\nb":                 "fugaro",
	} {
		os.Args = []string{arg}
		if got := selfCommand(); got != want {
			t.Errorf("selfCommand(%q) = %q, want %q", arg, got, want)
		}
	}
}

// Secrets are per repository (Q4): another repository's stored secret does
// not count, and what the stage names carries this repository's slug.
func TestSecretsArePerRepository(t *testing.T) {
	r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
	other := mustSlug("bitbucket", "acme/other")
	r.store.seed(other, "bitbucket-token", "someone-elses-value")
	r.store.seed(other, "claude-oauth-token", "someone-elses-value")
	res, err := r.run(t)
	if err != nil || stateOf(res, "secrets") != initflow.NeedsYou {
		t.Fatalf("%v, %+v", err, res.Stages)
	}
	if !strings.Contains(strings.Join(res.Left[0].Commands, "\n"), "creds set bitbucket-token") || strings.Contains(strings.Join(res.Left[0].Commands, "\n"), "other") {
		t.Errorf("left = %q", res.Left[0].Commands)
	}
	if gcp.SecretID(bitbucketSlug, "bitbucket-token") == gcp.SecretID(other, "bitbucket-token") {
		t.Error("two repositories share a secret ID")
	}
}

// Outside a checkout, or in one of another host's, the stage has nothing to take.
func TestSecretsSkippedOutsideAGithubOrBitbucketCheckout(t *testing.T) {
	r := newSecretsRig(t, "https://gitlab.example/acme/app.git", strings.NewReader(""))
	r.removeConfig(t)
	r.e.lc.Repos = map[string]localcfg.Repo{"acme/app": {Provider: "gitlab"}}
	res, err := r.run(t)
	if err != nil || stateOf(res, "secrets") != initflow.Skipped {
		t.Fatalf("%v, %+v", err, res.Stages)
	}
	r = newSecretsRig(t, githubOrigin, strings.NewReader(""))
	t.Chdir(t.TempDir())
	res, err = r.run(t)
	if err != nil || stateOf(res, "secrets") != initflow.Skipped {
		t.Fatalf("%v, %+v", err, res.Stages)
	}
}

// A checkout that is not this project's is skipped, and nothing is created
// for it: a fugaro.yaml of another project, a provider the local config and
// the file disagree on, a repository the project does not know.
func TestSecretsSkippedForAnUnrelatedCheckout(t *testing.T) {
	for name, tc := range map[string]struct {
		yaml  string // "" removes the file
		local string // the local config's provider for acme/app
	}{
		"another project":       {yaml: checkoutYAML("github", "oauth", "other", "")},
		"no project":            {yaml: checkoutYAML("github", "oauth", "", "")},
		"provider disagreement": {yaml: checkoutYAML("github", "oauth", "aurora", ""), local: "bitbucket"},
		"unknown repository":    {yaml: ""},
	} {
		t.Run(name, func(t *testing.T) {
			spy := &readerSpy{Reader: strings.NewReader("")}
			r := newSecretsRig(t, githubOrigin, spy)
			if tc.yaml == "" {
				r.removeConfig(t)
			} else {
				r.writeConfig(t, tc.yaml)
			}
			r.e.lc.Repos = nil // the project does not list it, unless the case says it does
			if tc.local != "" {
				r.e.lc.Repos = map[string]localcfg.Repo{"acme/app": {Provider: tc.local}}
			}
			res, err := r.run(t)
			if err != nil || stateOf(res, "secrets") != initflow.Skipped || r.store.setCalls() != 0 || len(r.store.secrets) != 0 || len(res.Left) != 0 {
				t.Fatalf("%v, %+v", err, res.Stages)
			}
		})
	}
}

// The local config's entry alone onboards a checkout without a fugaro.yaml:
// the git credential is asked for, the Claude credential is not assumed, and
// the stage says so.
func TestSecretsWithoutFugaroYAMLTakesOnlyTheGitCredential(t *testing.T) {
	r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
	r.removeConfig(t)
	r.e.lc.Repos = map[string]localcfg.Repo{"acme/app": {Provider: "bitbucket"}}
	res, err := r.run(t)
	if err != nil || len(res.Left) != 1 || strings.Contains(strings.Join(res.Left[0].Commands, "\n"), "claude") || !strings.Contains(strings.Join(res.Left[0].Commands, "\n"), "bitbucket-token") {
		t.Fatalf("%v, %+v", err, res)
	}
	var detail string
	for _, st := range res.Stages {
		detail = st.Detail
	}
	if !strings.Contains(detail, "no fugaro.yaml") {
		t.Errorf("the assumption is not said: %q", detail)
	}
}

// TestInitSecretsAskNoAuthEntry: the stage asks for no entry because of the
// auth a file writes. On the tree before this task an `oauth` file got its own
// entry per allowed named account (the account loop initsecrets gated on
// the file's auth); the key is retired and the field is gone (RA20), so the
// names a repository's jobs mount are its git credential and the workflows'
// own, whatever its file says.
func TestInitSecretsAskNoAuthEntry(t *testing.T) {
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	r.e.lc.ClaudeAccounts = map[string]config.ClaudeAccount{
		"acme-personal": {AllowDataTo: []string{"acme/app"}},
	}
	cfg, problems := config.Parse([]byte(checkoutYAML("github", "oauth", "aurora", "")))
	if cfg == nil {
		t.Fatalf("the fixture's fugaro.yaml does not parse: %v", problems)
	}
	tg := &secretTarget{}
	if why := r.stage.fillTarget(tg, "acme/app", localcfg.Repo{Provider: "github"}, cfg); why != "" {
		t.Fatalf("fillTarget: %s", why)
	}
	if slices.Contains(tg.wanted, config.ClaudeAccountSecret("acme-personal")) {
		t.Errorf("an oauth file gets its own named-account entry: wanted = %v", tg.wanted)
	}
}

// TestInitFiltersProviderSecretNamedLikeClaudeOAuth is a true end-to-end
// exercise of resolve()'s allowedClaudeOAuthMounts call (not just the
// function in isolation, which TestAllowedClaudeOAuthMountsDropsDisallowedNames
// already pins): a model provider's own secret name is free-form and
// config.Validate does not police its shape, so it can still land on
// claude-oauth-token-<x> by accident or typo, with cfg != nil (unlike the
// workflow-secret probe below, which config.Validate now makes
// unreachable, cfg == nil). Even though nothing stops the local config
// from being misconfigured this way, init must never treat it as a
// legitimate named Claude account's secret.
func TestInitFiltersProviderSecretNamedLikeClaudeOAuth(t *testing.T) {
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	r.e.lc.Providers = map[string]config.ModelProvider{
		"oops": {Kind: config.ModelProviderKind, BaseURL: "https://example.invalid", Auth: "bearer",
			Secret: "claude-oauth-token-evil", Models: []string{"deepseek/*"}, AllowDataTo: []string{"acme/app"}},
	}
	r.writeConfig(t, checkoutYAML("github", "api-key", "aurora", ""))
	res, err := r.run(t)
	if err != nil || len(res.Left) != 1 {
		t.Fatalf("%v, left %v", err, res.Left)
	}
	cmds := strings.Join(res.Left[0].Commands, "\n")
	if strings.Contains(cmds, "claude-oauth-token-evil") {
		t.Fatalf("a provider secret that merely looks like a named Claude account was prompted for: %q", cmds)
	}
}

// TestTakeRefusesDisallowedClaudeOAuthName unit-tests take()'s own
// independent backstop directly (not through Apply(), which resolve()'s
// filter already keeps such a name out of tg.wanted for, so a disallowed
// name never reaches take() on the normal path): even called for a name
// resolve() should never have offered, take() refuses it itself before
// reading or storing anything, so the backstop holds even if resolve()'s
// filter were ever wrong or bypassed.
func TestTakeRefusesDisallowedClaudeOAuthName(t *testing.T) {
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	r.stage.tg = &secretTarget{repo: "acme/app", slug: appSlug}
	err := r.stage.take(context.Background(), r.store, nil, io.Discard, "claude-oauth-token-nobody")
	if err == nil || !strings.Contains(err.Error(), "not a configured claude_accounts name") {
		t.Fatalf("err = %v", err)
	}
	if r.store.setCalls() != 0 {
		t.Fatal("a value was stored despite the refusal")
	}
}

// TestTakeRefusesCodexOAuthName is the same independent backstop for the
// Codex harness's reserved names (config.CodexOAuthToken and the whole
// codex-oauth-token-<name> namespace, owner ruling of 2026-10-18):
// allowedHarnessOAuthMounts keeps them out of tg.wanted, and take() refuses
// one itself — before the prompt, before the value is read, before anything
// is stored — even called for a name that filter should never have offered.
func TestTakeRefusesCodexOAuthName(t *testing.T) {
	for _, name := range []string{"codex-oauth-token", "codex-oauth-token-acme"} {
		spy := &readerSpy{Reader: strings.NewReader(tokenValue + "\n")}
		r := newSecretsRig(t, githubOrigin, spy)
		r.stage.tg = &secretTarget{repo: "acme/app", slug: appSlug}
		err := r.stage.take(context.Background(), r.store, nil, io.Discard, name)
		if err == nil || !strings.Contains(err.Error(), "reserved for the Codex harness's OAuth credential") {
			t.Fatalf("%s: err = %v", name, err)
		}
		if spy.read {
			t.Fatalf("%s: the value was read before the refusal", name)
		}
		if r.store.setCalls() != 0 {
			t.Fatalf("%s: a value was stored despite the refusal", name)
		}
		if s := r.out.String() + r.errOut.String(); strings.Contains(s, name) {
			t.Fatalf("%s: a prompt was written for a reserved name: %q", name, s)
		}
	}
}

// TestInitNeverPromptsForWorkflowDeclaredClaudeOAuthName is the review's
// exact probe: a workflow's own secrets: names
// claude-oauth-token-other-team, where other-team is a real
// claude_accounts entry this repository is not even allowed (allow_data_to
// lists only acme/other). This must never get the "claude setup-token"
// treatment a legitimate named account gets, and must never be asked for
// or stored, whatever layer catches it. config.Validate
// (internal/config/validate.go) now refuses to parse a fugaro.yaml that
// declares a secret in this namespace at all, so this checkout's cfg comes
// back nil and the stage falls back to asking only for the git credential
// — proving the probe is defeated end-to-end, not merely that one
// function's return value changed.
func TestInitNeverPromptsForWorkflowDeclaredClaudeOAuthName(t *testing.T) {
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	r.e.lc.ClaudeAccounts = map[string]config.ClaudeAccount{
		"other-team": {AllowDataTo: []string{"acme/other"}}, // not this repository
	}
	r.writeConfig(t, "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n"+
		"  app: { commands: { build: sh build.sh, test: sh test.sh }, secrets: [{ name: claude-oauth-token-other-team, env: FOO_TOKEN }] }\n")
	res, err := r.run(t)
	if err != nil || len(res.Left) != 1 {
		t.Fatalf("%v, left %v", err, res.Left)
	}
	cmds := strings.Join(res.Left[0].Commands, "\n")
	if strings.Contains(cmds, "other-team") || strings.Contains(cmds, "FOO_TOKEN") {
		t.Fatalf("the workflow-declared claude-oauth-token-<name> secret was prompted for: %q", cmds)
	}
	var detail string
	for _, st := range res.Stages {
		detail = st.Detail
	}
	if !strings.Contains(detail, "no fugaro.yaml") {
		t.Errorf("the invalid fugaro.yaml was not treated as absent: %q", detail)
	}
}

// TestAllowedHarnessOAuthMountsDropsDisallowedNames is a surgical,
// bypass-the-YAML-pipeline unit test of resolve()'s defense-in-depth
// filter: config.Validate is supposed to stop infra.SecretMounts from ever
// carrying a claude-oauth-token-<name> entry a workflow declared itself
// (TestInitNeverPromptsForWorkflowDeclaredClaudeOAuthName proves that end
// to end), but this filter must not assume that upstream refusal ran —
// constructing the mounts slice directly, as SecretMounts would return it
// for an (otherwise impossible, post-Validate) workflow secret of that
// shape, proves the filter itself drops it independently. The Codex names
// (codex-oauth-token, reserved ahead of the harness) and the name reserved
// for a configured provider's key are dropped by the same filter, and the
// provider's *own* key mount (the conventional name, actually in use) is
// kept.
func TestAllowedHarnessOAuthMountsDropsDisallowedNames(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{
		"acme-personal": {AllowDataTo: []string{"acme/app"}},
		"other-team":    {AllowDataTo: []string{"acme/other"}}, // not acme/app
	}
	providers := map[string]config.ModelProvider{
		// Its key IS the conventional name: the mount SecretMounts builds for
		// it must survive the filter.
		"openrouter": {Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
			Secret: "openrouter-api-key", Models: []string{"deepseek/*"}, AllowDataTo: []string{"acme/app"}},
		// Its key is not: `deepseek-api-key` is reserved for it and belongs to
		// no mount of anyone else's.
		"deepseek": {Kind: config.ModelProviderKind, BaseURL: "https://api.deepseek.com/anthropic", Auth: "bearer",
			Secret: "ds-key", Models: []string{"qwen/*"}, AllowDataTo: []string{"acme/app"}},
	}
	mounts := []infra.SecretMount{
		{Logical: "github-app-key", Env: "FUGARO_GITHUB_APP_PRIVATE_KEY"},
		{Logical: "claude-oauth-token", Env: "CLAUDE_CODE_OAUTH_TOKEN"},
		{Logical: "claude-oauth-token-acme-personal", Env: "SHOULD_NOT_APPEAR"},        // allowed
		{Logical: "claude-oauth-token-other-team", Env: "FOO_TOKEN"},                   // configured: every account serves every admitted repository (D4200)
		{Logical: "claude-oauth-token-nobody", Env: "BAR_TOKEN"},                       // not configured at all
		{Logical: "codex-oauth-token", Env: "CODEX_TOKEN"},                             // reserved: no Codex harness
		{Logical: "codex-oauth-token-acme", Env: "CODEX_ACME_TOKEN"},                   // reserved: not a workflow's
		{Logical: "deepseek-api-key", Env: "DS_TOKEN"},                                 // reserved for deepseek's key
		{Logical: "openrouter-api-key", Env: "FUGARO_PROVIDER_KEY_OPENROUTER_API_KEY"}, // openrouter's own key
		{Logical: "npm-token", Env: "NPM_TOKEN"},                                       // an ordinary workflow secret, untouched
	}
	got := allowedHarnessOAuthMounts(&localcfg.Config{ClaudeAccounts: accounts, Providers: providers}, "acme/app", mounts)
	var logicals []string
	for _, m := range got {
		logicals = append(logicals, m.Logical)
	}
	want := []string{"github-app-key", "claude-oauth-token", "claude-oauth-token-acme-personal", "claude-oauth-token-other-team", "openrouter-api-key", "npm-token"}
	if strings.Join(logicals, ",") != strings.Join(want, ",") {
		t.Fatalf("allowedHarnessOAuthMounts = %v, want %v", logicals, want)
	}
}

// The secrets stage is ahead of the repository stage (whose first image
// build needs them stored) and --yes cannot reach it; a stage after it does
// not run while it needs the user.
func TestSecretsBeforeFirstBuild(t *testing.T) {
	names := initflow.Names()
	if slices.Index(names, initflow.Secrets) > slices.Index(names, initflow.Repository) || !slices.Contains(initflow.Needs(initflow.Repository), initflow.Secrets) {
		t.Fatalf("order %v", names)
	}
	if initflow.YesCovers(initflow.Secrets) {
		t.Fatal("--yes covers the secrets stage")
	}
	r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""), func(o *initOptions) { o.yes = true })
	repo := &stubStage{name: initflow.Repository}
	res, err := initflow.Run(context.Background(), []initflow.Stage{repo, r.stage}, r.e.options())
	if err != nil {
		t.Fatal(err)
	}
	if repo.applied || stateOf(res, "repository") != initflow.Blocked {
		t.Fatalf("the repository stage ran, or is not blocked: %+v", res.Stages)
	}
	// Once the secrets are stored, it runs.
	r.store.seed(bitbucketSlug, "bitbucket-token", "stored-already-0001")
	r.store.seed(bitbucketSlug, "claude-oauth-token", "stored-already-0002")
	res, err = initflow.Run(context.Background(), []initflow.Stage{repo, r.stage}, r.e.options())
	if err != nil || !repo.applied || stateOf(res, "secrets") != initflow.Done {
		t.Fatalf("%v, %+v", err, res.Stages)
	}
}

// projectSharedForApp is the local config shape Task 9 exists for: the names
// every kind of secret may be stored project-wide under, all allowed for
// acme/app -- the reserved ones (the git credential, the default Claude
// account's bare name) through project_secrets, a model provider's key
// through its own allow_data_to.
func projectSharedForApp(r *secretsRig, repo string) {
	r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
		"bitbucket-token":    {AllowDataTo: []string{repo}},
		"claude-oauth-token": {AllowDataTo: []string{repo}},
	}
	r.e.lc.Providers = map[string]config.ModelProvider{
		"openrouter": {Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
			Secret: "openrouter-api-key", Models: []string{"deepseek/*"}, AllowDataTo: []string{repo}},
	}
}

// TestInitRepoDoesNotAskForAProjectCoveredSecret: D2 extends #343's 40i to
// the swept-in reserved names (plan Task 2.1 step 4). A git credential the
// project already holds is not missing here even though the local config has
// no project_secrets entry and no allow-list at all: eligibility for a
// reserved name no longer needs one, so the stage must not ask for a value
// that would then be stored as a repository copy and win over the project's
// forever.
//
// The GitHub App key is the git credential this holds for now (githubOrigin):
// bitbucket-token is no longer swept in at all (round 2, item 2), and
// TestInitRepoAsksForTheBitbucketToken pins the other side.
func TestInitRepoDoesNotAskForAProjectCoveredSecret(t *testing.T) {
	ctx := context.Background()
	r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
	if r.e.lc.ProjectSecrets != nil {
		t.Fatalf("the rig's local config has project_secrets; this test proves nothing: %v", r.e.lc.ProjectSecrets)
	}
	r.stage.resolve(ctx)
	if _, ok := infra.ProjectSecretCandidate(r.e.lc, "github-app-key", "acme/app"); !ok {
		t.Fatal("the swept-in name is not a project candidate here: the test would prove nothing")
	}
	r.store.seedProject(r.e.lc.Name, "github-app-key", tokenValue)
	got, err := r.stage.find(ctx, r.store)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(got, "github-app-key") {
		t.Errorf("find = %v, want the project-covered git credential not missing", got)
	}
	if r.store.setCalls() != 0 {
		t.Fatal("a value was stored")
	}
}

// TestInitRepoAsksForTheBitbucketToken: bitbucket-token has no project-wide
// default (config.PerRepositorySecret, the owner's ruling of 2026-10-15), so
// the initialisation of a Bitbucket repository asks for it even when a
// project-wide copy of that name exists: the name is not a project candidate
// for this repository, nothing may mount the project copy, and reading it as
// covered would leave the repository's runs authenticating with another
// repository's token. The stage's scope decision is the same
// infra.ProjectSecretCandidate the store uses, so where it asks is where the
// value goes -- the repository's own copy.
func TestInitRepoAsksForTheBitbucketToken(t *testing.T) {
	ctx := context.Background()
	r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
	if r.e.lc.ProjectSecrets != nil {
		t.Fatalf("the rig's local config has project_secrets; this test proves nothing: %v", r.e.lc.ProjectSecrets)
	}
	r.stage.resolve(ctx)
	if _, ok := infra.ProjectSecretCandidate(r.e.lc, "bitbucket-token", "acme/app"); ok {
		t.Fatal("bitbucket-token was treated as project-wide eligible")
	}
	if r.stage.projectScope("bitbucket-token") {
		t.Fatal("init would store the per-repository credential project-wide")
	}
	// A project-wide copy of the name exists -- as one built before this
	// ruling leaves behind -- and does not cover this repository.
	r.store.seedProject(r.e.lc.Name, "bitbucket-token", tokenValue)
	got, err := r.stage.find(ctx, r.store)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(got, "bitbucket-token") {
		t.Errorf("find = %v, want the git credential still missing: a project copy of it is not this repository's", got)
	}
}

// End to end at a terminal: the stage never reaches the prompt for a name the
// project copy already covers. It is not merely told the names exist -- the
// stage is Done, so nothing it would print or store is anywhere, and no
// command is left for the user either (before the fix this run ended
// NeedsYou with "fugaro secrets set bitbucket-token --repo acme/app").
func TestInitSecretsDoesNotPromptForProjectCoveredName(t *testing.T) {
	r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
	projectSharedForApp(r, "acme/app")
	fakeTerminal(t) // canPrompt() is true: a name wrongly called missing would be prompted for
	covered := []string{"bitbucket-token", "claude-oauth-token"}
	for _, name := range covered {
		r.store.seedProject(r.e.lc.Name, name, tokenValue)
	}
	res, err := r.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := stateOf(res, initflow.Secrets); got != initflow.Done {
		t.Fatalf("state = %q, want done (out %q, errOut %q)", got, r.out.String(), r.errOut.String())
	}
	if n := r.store.setCalls(); n != 0 {
		t.Fatalf("%d value(s) stored: a project-covered name was prompted for", n)
	}
	text := r.out.String() + r.errOut.String()
	for _, want := range []string{"secrets set", "Paste the value for"} {
		if strings.Contains(text, want) {
			t.Fatalf("%q reached the output: a project-covered name was asked for", want)
		}
	}
	for _, l := range res.Left {
		if strings.Contains(strings.Join(l.Commands, "\n"), "secrets set") {
			t.Fatalf("a project-covered name was left as a command: %v", l.Commands)
		}
	}
	noLeak(t, tokenValue, text)
}

// The regression guard: a repository whose own copy has a version is not
// missing, with or without a project copy as well (today's rule, unchanged by
// the project-copy read above -- the fix must not make the project copy look
// like the preferred one).
func TestInitSecretsPrecedenceUnchangedWhenRepoAlreadyStored(t *testing.T) {
	ctx := context.Background()
	slug := mustSlug("bitbucket", "acme/app")
	for _, tc := range []struct {
		name    string
		project bool
	}{
		{"the repository's own copy only", false},
		{"the repository's copy and a project copy", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
			projectSharedForApp(r, "acme/app")
			r.stage.resolve(ctx)
			for _, name := range []string{"bitbucket-token", "claude-oauth-token"} {
				r.store.seed(slug, name, tokenValue)
				if tc.project {
					r.store.seedProject(r.e.lc.Name, name, tokenValue)
				}
			}
			if got, err := r.stage.find(ctx, r.store); err != nil || len(got) != 0 {
				t.Fatalf("find = %v, %v; want nothing missing", got, err)
			}
		})
	}
}

// §3a: a provider configured with no allow_data_to may be used by every
// repository, so a project-wide copy of its key covers each repository's init
// -- not only one some list happens to name.
func TestInitSecretsProviderNoListNeverPromptsAnyRepo(t *testing.T) {
	for _, repo := range []string{"acme/app", "acme/other"} {
		t.Run(repo, func(t *testing.T) {
			ctx := context.Background()
			r := newSecretsRig(t, "https://github.com/"+repo+".git", strings.NewReader(""))
			r.e.lc.Repos = map[string]localcfg.Repo{repo: {Provider: "github"}}
			r.e.lc.Providers = map[string]config.ModelProvider{
				"openrouter": {Kind: config.ModelProviderKind, BaseURL: "https://openrouter.ai/api", Auth: "bearer",
					Secret: "openrouter-api-key", Models: []string{"deepseek/*"}}, // no allow_data_to at all
			}
			r.writeConfig(t, checkoutYAML("github", "api-key", "aurora", ""))
			slug := mustSlug("github", repo)
			r.store.seed(slug, "github-app-key", tokenValue)
			r.store.seed(slug, "anthropic-api-key", tokenValue)
			r.store.seedProject(r.e.lc.Name, "openrouter-api-key", tokenValue)
			if _, ok := infra.ProjectSecretCandidate(r.e.lc, "openrouter-api-key", repo); !ok {
				t.Fatalf("the provider's key is not a project candidate for %s: the test would prove nothing", repo)
			}
			r.stage.resolve(ctx)
			if got, err := r.stage.find(ctx, r.store); err != nil || len(got) != 0 {
				t.Fatalf("find = %v, %v; want nothing missing for %s", got, err, repo)
			}
			res, err := r.run(t)
			if err != nil {
				t.Fatal(err)
			}
			if got := stateOf(res, initflow.Secrets); got != initflow.Done {
				t.Fatalf("state = %q, want done (out %q)", got, r.out.String())
			}
			for _, l := range res.Left {
				if strings.Contains(strings.Join(l.Commands, "\n"), "secrets set") {
					t.Fatalf("a project-covered provider key was left as a command: %v", l.Commands)
				}
			}
		})
	}
}

// TestSetupKeepsItsValuePrompt: U3b puts value entry behind --ask on `fugaro
// update` alone (D3347, R18). `setup`'s own value entry is not behind the flag:
// it asks for a value at any real terminal exactly as it always has, and the
// flag is not even registered on that door (it is refused by name).
func TestSetupKeepsItsValuePrompt(t *testing.T) {
	fakeTerminal(t)
	r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
	if !r.stage.canPrompt() {
		t.Fatal("setup's canPrompt() is false without --ask: setup must keep its value prompt")
	}
	r.e.r.o.door = updateDoor.name
	if r.stage.canPrompt() {
		t.Fatal("update's canPrompt() is true without --ask: a value is asked for only under the flag there")
	}
	r.e.r.o.ask = true
	if !r.stage.canPrompt() {
		t.Fatal("update's canPrompt() is false under --ask at a real terminal")
	}
}

// TestUpdateNeverAsksAnAgentOrJSON: the flag turns value entry on at the
// owner's own terminal and nowhere else. A coding agent's session and --json
// ask for no value even under it, whatever the terminal says.
//
// The two differ in what the run does with the missing value (D3425): an
// agent's session is handed the line naming the repository and the command that
// stores each name and the update goes on, while --json is a run nobody is at
// and the step is left for the person, who is the only one who can type it.
func TestUpdateNeverAsksAnAgentOrJSON(t *testing.T) {
	for _, tc := range []struct {
		name     string
		set      func(*testing.T, *initOptions)
		want     initflow.State
		wantLine string
	}{
		{
			name:     "a coding agent's session",
			set:      func(t *testing.T, o *initOptions) { t.Setenv("CLAUDECODE", "1") },
			want:     initflow.Skipped,
			wantLine: "fugaro creds set bitbucket-token",
		},
		{"--json", func(t *testing.T, o *initOptions) { o.asJSON = true }, initflow.NeedsYou, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakeTerminal(t) // even a real terminal does not open the prompt here
			noAgentSession(t)
			r := newSecretsRig(t, bitbucketOrigin, strings.NewReader("value\n"),
				func(o *initOptions) { o.door = updateDoor.name; o.ask = true })
			tc.set(t, r.e.r.o)
			if r.stage.canPrompt() {
				t.Fatal("canPrompt() is true: a value must never be asked for an agent's session or under --json")
			}
			lr := waitLoop(t, r.start(context.Background()))
			if strings.Contains(r.errOut.String(), "(input hidden)") {
				t.Fatalf("the stage prompted where it must not: %q", r.errOut.String())
			}
			if got := stateOf(lr.res, initflow.Secrets); got != tc.want {
				t.Fatalf("state = %q, want %q", got, tc.want)
			}
			if tc.wantLine != "" {
				lineSaying(t, stageDetailOf(lr.res, initflow.Secrets)+"\n"+r.out.String(), tc.wantLine)
			}
			if r.store.setCalls() != 0 {
				t.Fatal("a value was stored where none may be taken")
			}
		})
	}
}

// TestUpdateAskWithNoTerminalFailsAtOnce: under --ask on the update door, a
// value with no terminal to type it at is refused rather than left waiting
// (D1540): the stage reads nothing from stdin, prompts nothing and answers the
// loop with the `fugaro secrets set` line for each missing name at once.
func TestUpdateAskWithNoTerminalFailsAtOnce(t *testing.T) {
	noAgentSession(t)
	noTerminal(t)
	spy := &readerSpy{Reader: strings.NewReader("bb-secret-value-EXAMPLE\n")}
	r := newSecretsRig(t, bitbucketOrigin, spy,
		func(o *initOptions) { o.door = updateDoor.name; o.ask = true })
	lr := waitLoop(t, r.start(context.Background()))
	if spy.read {
		t.Fatal("stdin was read: a value with no terminal must fail at once, never wait")
	}
	if strings.Contains(r.errOut.String(), "(input hidden)") {
		t.Fatalf("the stage prompted with no terminal: %q", r.errOut.String())
	}
	if got := stateOf(lr.res, initflow.Secrets); got != initflow.NeedsYou {
		t.Fatalf("state = %q, want needs you: the value is left with the command that stores it", got)
	}
	var cmds []string
	for _, l := range lr.res.Left {
		cmds = append(cmds, l.Commands...)
	}
	if !slices.ContainsFunc(cmds, func(c string) bool { return strings.Contains(c, "creds set ") }) {
		t.Fatalf("the left lines name no command that stores the value: %q", cmds)
	}
	if r.store.setCalls() != 0 {
		t.Fatal("a value was stored with no terminal to type one at")
	}
}

type stubStage struct {
	name    string
	applied bool
	// onCheck, when set, runs from Check -- the pass every run makes, applying
	// or not. A test that needs the stage to do something while the loop is
	// running it (reporting its per-repository lines) hooks here, as the real
	// stage does (secretsStage.reportList).
	onCheck func()
}

func (s *stubStage) Name() string { return s.name }
func (s *stubStage) Check(context.Context) (initflow.Status, error) {
	if s.onCheck != nil {
		s.onCheck()
	}
	return initflow.Status{State: initflow.Todo}, nil
}
func (s *stubStage) Plan(context.Context, initflow.Env) (initflow.Plan, error) {
	return initflow.Plan{}, nil
}
func (s *stubStage) Apply(context.Context, initflow.Env) (initflow.Outcome, error) {
	s.applied = true
	return initflow.Outcome{Changed: true}, nil
}
func (s *stubStage) Verify(context.Context) error { return nil }
func (s *stubStage) Left() initflow.Left          { return initflow.Left{} }

// Through the init command, with the real Secret Manager client against the
// fake: at a terminal the run reaches the secrets stage, which shows no hidden
// prompt here (the run's output is not a terminal), so it leaves the values as
// commands, reads nothing from stdin and stores nothing; with the secrets
// stored, the run finishes.
func TestInitSecretsStageThroughTheCommand(t *testing.T) {
	r := newInitRig(t)
	dir := t.TempDir()
	testutil.IsolateGit(t)
	testutil.Git(t, dir, "init", "-q")
	testutil.Git(t, dir, "remote", "add", "origin", "https://bitbucket.org/acme/sandbox.git") // the rig's local config knows it
	t.Chdir(dir)
	fakeTerminal(t)
	spy := &readerSpy{Reader: strings.NewReader(tokenValue + "\n")}
	cmd := NewRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetIn(spy)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs([]string{"setup"})
	err := cmd.Execute()
	if ExitCode(err) != ExitUserError {
		t.Fatalf("exit %d, err %v\n%s", ExitCode(err), err, errOut.String())
	}
	if spy.read {
		t.Fatal("stdin was read")
	}
	// The whole command (code review, low): `secrets set bitbucket-token`
	// alone is a prefix of both scopes, and this name's scope is the
	// repository's own copy.
	if !strings.Contains(out.String(), "left for you (secrets, command):") ||
		!strings.Contains(out.String(), "creds set bitbucket-token") {
		t.Fatalf("the secrets stage left no command naming the value:\n%s", out.String())
	}
	noLeak(t, tokenValue, out.String(), errOut.String())
	for _, rq := range r.sm.Requests() {
		if rq.Method == "POST" {
			t.Fatalf("the stage wrote to Secret Manager: %s %s", rq.Method, rq.Path)
		}
	}
	// Stored: the stage is done and init finishes.
	sandbox := mustSlug("bitbucket", "acme/sandbox")
	label, _ := gcp.RepoLabel(sandbox)
	labels := func(name string) map[string]string {
		return map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: label, gcp.LabelSecret: name}
	}
	r.sm.Seed(gcp.SecretID(sandbox, "bitbucket-token"), labels("bitbucket-token"), []byte(tokenValue))
	if _, _, err := executeStdin(t, "", "setup"); err != nil {
		t.Fatal(err)
	}
}

// bitbucketTokenNode is the project's published policy for the Bitbucket
// token, seeded into a fake Realtime Database with the rules generation that
// makes a node visible to projectpolicy.Read. allow is the token block's
// allow_repos, which is what the owner's project_secrets.bitbucket-token
// entry is derived into (projectpolicy.DeriveBitbucketTokenFor) -- so a machine
// reading it reads the allow-list, never a value. Hermetic: the local config
// names the fake's own URL and the fake holds the rules.
func bitbucketTokenNode(t *testing.T, allow ...string) *gcpfake.RTDB {
	t.Helper()
	db := gcpfake.NewRTDB(t)
	db.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	db.Set(projectpolicy.PathShared(), map[string]any{
		"version":         projectpolicy.Version,
		"allow_repos":     []string{"bitbucket/acme/app"},
		"budget":          map[string]any{"mode": "off"},
		"bitbucket_token": map[string]any{"allow_repos": allow},
	})
	return db
}

// readNodeFrom makes the rig's local config name db, so the run's own memoized
// policy read (initRun.policy, the read update --repo already makes) reaches
// the fake and not the network.
func readNodeFrom(r *secretsRig, db *gcpfake.RTDB) {
	r.e.lc.Budget = &localcfg.Budget{RTDBURL: db.URL}
	r.e.lc.Endpoints.NoAuth = true
}

// TestUpdateRepoReadsTheAllowListFromTheNode is SD17: the allow-list the owner
// published is what `fugaro update --repo` reads, so the operator no longer
// copies project_secrets.bitbucket-token to every machine -- and a machine
// without that entry is no longer handed a per-repository token.
//
// The rig is the operator's second machine: a Bitbucket checkout of acme/app,
// a local config with no project_secrets block at all, and the project's
// published node. The project copy of the token already has a version, which
// is the ordinary state (the owner stored the value once), so the run must be
// Done: nothing prompted for, nothing stored, and no `secrets set` line left
// for the person -- the three things the copy-the-entry step used to be for.
//
// The control is the same rig with no node read: the name is then this
// repository's own, which is what the stage answered before this change and
// what a machine that cannot reach its project's policy still gets.
func TestUpdateRepoReadsTheAllowListFromTheNode(t *testing.T) {
	ctx := context.Background()
	run := func(t *testing.T, node *gcpfake.RTDB) (*secretsRig, *initflow.Result) {
		t.Helper()
		r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
		// The Claude credential is the one name this machine's local config
		// carries, so the only name the node decides here is the Bitbucket
		// token -- which is the name SD17 is about, and the only one the node
		// carries a project_secrets-derived block for.
		r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
			"claude-oauth-token": {AllowDataTo: []string{"acme/app"}},
		}
		if node != nil {
			readNodeFrom(r, node)
		}
		fakeTerminal(t) // canPrompt() is true: a name wrongly called missing would be prompted for
		r.store.seedProject(r.e.lc.Name, "claude-oauth-token", tokenValue)
		r.store.seedProject(r.e.lc.Name, "bitbucket-token", tokenValue)
		res, err := r.run(t)
		if err != nil {
			t.Fatal(err)
		}
		return r, res
	}

	t.Run("the node admits this repository", func(t *testing.T) {
		r, res := run(t, bitbucketTokenNode(t, "bitbucket/acme/app"))
		if _, ok := infra.ProjectSecretCandidate(r.e.lc, "bitbucket-token", "acme/app"); ok {
			t.Fatal("the local config alone admits the token, so the node half would prove nothing")
		}
		if got := stateOf(res, initflow.Secrets); got != initflow.Done {
			t.Fatalf("state = %q, want done (out %q, errOut %q)", got, r.out.String(), r.errOut.String())
		}
		if n := r.store.setCalls(); n != 0 {
			t.Fatalf("%d value(s) stored: a name the published allow-list covers was asked for", n)
		}
		text := r.out.String() + r.errOut.String()
		for _, want := range []string{"secrets set", "Paste the value for"} {
			if strings.Contains(text, want) {
				t.Fatalf("%q reached the output: a covered name was asked for", want)
			}
		}
		for _, l := range res.Left {
			if strings.Contains(strings.Join(l.Commands, "\n"), "secrets set") {
				t.Fatalf("a covered name was left as a command: %v", l.Commands)
			}
		}
		noLeak(t, tokenValue, text)
	})

	// The node's list is provider-qualified, and a GitHub repository of the
	// same owner/name uses the App key: reading the node for it would hand it
	// a credential it does not use.
	t.Run("a GitHub repository is not admitted by the Bitbucket block", func(t *testing.T) {
		r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
		readNodeFrom(r, bitbucketTokenNode(t, "bitbucket/acme/app"))
		r.stage.resolve(ctx)
		if r.stage.projectScope("bitbucket-token") {
			t.Fatal("a GitHub repository was admitted by the Bitbucket token's published allow-list")
		}
	})

	// An entry the local config carries is the owner's own decision and
	// decides: a machine that holds one keeps the answer it holds, whatever the
	// node says (D854's rule, read on this list).
	t.Run("a local entry keeps its answer", func(t *testing.T) {
		r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""))
		readNodeFrom(r, bitbucketTokenNode(t, "bitbucket/acme/app"))
		r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
			"bitbucket-token": {AllowDataTo: []string{"acme/other"}},
		}
		r.stage.resolve(ctx)
		if r.stage.projectScope("bitbucket-token") {
			t.Fatal("the node widened an entry the local config wrote")
		}
	})

	// The node covers the name and the project has no value stored for it:
	// this machine cannot store the copy the stage's own decision picks.
	// `secrets set` decides the scope from the local config alone, so with no
	// entry of its own its --project-wide is refused and its bare form stores
	// the repository's own copy -- a copy the project's own leaves unread,
	// which is exactly what find() refuses to prompt a covered name for. The
	// line left is the run's own door, which asks at a terminal and stores
	// the project's copy.
	t.Run("a covered name with no project value leaves the run's own door", func(t *testing.T) {
		r := newSecretsRig(t, bitbucketOrigin, strings.NewReader(""), func(o *initOptions) { o.door = updateDoor.name })
		r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
			"claude-oauth-token": {AllowDataTo: []string{"acme/app"}},
		}
		readNodeFrom(r, bitbucketTokenNode(t, "bitbucket/acme/app"))
		r.stage.resolve(ctx)
		if !r.stage.projectScope("bitbucket-token") || r.stage.projectScopeLocal("bitbucket-token") {
			t.Fatal("the fixture is not the state this case is about: the node admits the repository and the local config does not")
		}
		r.store.seedProject(r.e.lc.Name, "claude-oauth-token", tokenValue)
		res, err := r.run(t)
		if err != nil {
			t.Fatal(err)
		}
		if got := stateOf(res, initflow.Secrets); got != initflow.NeedsYou {
			t.Fatalf("state = %q, want needs-you (out %q, errOut %q)", got, r.out.String(), r.errOut.String())
		}
		var left []string
		for _, l := range res.Left {
			left = append(left, l.Commands...)
		}
		joined := strings.Join(left, "\n")
		if strings.Contains(joined, "secrets set bitbucket-token") {
			t.Fatalf("the machine was handed the refused command for the token:\n%s", joined)
		}
		// The token is the only name left, and the credentials service holds
		// it: the other wanted name has a project version, so it is not left.
		if len(left) != 1 || !strings.HasSuffix(left[0], "creds set bitbucket-token") {
			t.Fatalf("left = %v, want creds set alone:\n%s", left, joined)
		}
	})

	// No node read is not an empty policy: a run whose config names no
	// database address, or whose read failed, keeps the answer it had before
	// this change -- the token is this repository's own, and the stage asks
	// for it.
	t.Run("no node read is not a node that admits nobody", func(t *testing.T) {
		r, res := run(t, nil)
		if got := stateOf(res, initflow.Secrets); got != initflow.NeedsYou {
			t.Fatalf("state = %q, want needs-you: with no node the token is this repository's own (out %q, errOut %q)", got, r.out.String(), r.errOut.String())
		}
		left := ""
		for _, l := range res.Left {
			left += strings.Join(l.Commands, "\n") + "\n"
		}
		if !strings.Contains(left, "creds set bitbucket-token") {
			t.Fatalf("the run does not leave the repository-scope command for the token:\n%s", left)
		}
	})
}

// A bundle nobody could read is unknown: the git name is neither reported
// stored nor missing, the stage says so once with the real command, and no
// per-name bundle warning is printed under a marker.
func TestSecretsStageGitBundleUnreadableSaysUnknownOnce(t *testing.T) {
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }))
	defer broken.Close()
	for _, tc := range []struct{ name, marker, want string }{
		{"agent session", "CLAUDECODE", "coding agent"},
		{"run", "FUGARO_RUN", "Fugaro run"},
		{"unreadable", "", "could not be read"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newSecretsRig(t, githubOrigin, strings.NewReader(""))
			noAgentSession(t)
			if tc.marker != "" {
				t.Setenv(tc.marker, "1")
			}
			r.e.lc.CredentialsService = &localcfg.CredentialsService{URL: "https://credentials.example.com"}
			r.e.lc.Endpoints.NoAuth, r.e.lc.Endpoints.SecretManager = true, broken.URL+"/"
			stage := r.stage
			for range 2 {
				stage.bundleHoldsGit(context.Background(), "github-app-key")
				stage.bundleHoldsGit(context.Background(), "bitbucket-token")
			}
			out := r.out.String()
			if n := strings.Count(out, "git credential not checked"); n != 1 {
				t.Fatalf("said %d times, want once:\n%s", n, out)
			}
			if !strings.Contains(out, tc.want) || !strings.Contains(out, "fugaro creds ls") || strings.Contains(out, "secrets set") {
				t.Errorf("line lacks its cause or the real command:\n%s", out)
			}
			if tc.marker != "" && strings.Contains(out, "bundle was not read") {
				t.Errorf("noisy per-name warning under a marker:\n%s", out)
			}
		})
	}
}
