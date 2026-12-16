//go:build darwin || linux

package cli

//fugaro:labels secrets

import (
	"bytes"
	"context"
	"errors"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/creack/pty"
	"golang.org/x/sys/unix"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
)

// ttyFixture is a pseudo-terminal: tty is what fugaro reads as stdin, and
// everything the terminal would display (its echo) collects from master.
type ttyFixture struct {
	master, tty *os.File
	mu          sync.Mutex
	shown       bytes.Buffer
	copied      chan struct{}
	abandoned   bool // a cancelled readSecret left a read pending
}

func newTTY(t *testing.T) *ttyFixture {
	t.Helper()
	master, tty, err := pty.Open()
	if err != nil {
		t.Skipf("no pty: %v", err)
	}
	f := &ttyFixture{master: master, tty: tty, copied: make(chan struct{})}
	go func() {
		defer close(f.copied)
		buf := make([]byte, 256)
		for {
			n, err := master.Read(buf)
			f.mu.Lock()
			f.shown.Write(buf[:n])
			f.mu.Unlock()
			if err != nil {
				return
			}
		}
	}()
	t.Cleanup(func() {
		// Closing a blocking fd waits for a read in flight, so first end
		// the one a cancel abandoned (in a real run it dies with the
		// process): feed it a line and wait until it has taken it.
		if f.abandoned {
			_, _ = master.WriteString("\n")
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
				n, err := unix.IoctlGetInt(int(tty.Fd()), ioctlInputQueue)
				if err != nil || n == 0 {
					break
				}
				if time.Now().After(deadline) {
					t.Error("the abandoned read never took its line")
					break
				}
			}
		}
		// Closing the tty then ends the master's read.
		tty.Close()
		select {
		case <-f.copied:
		case <-time.After(5 * time.Second):
			t.Error("the pty's reader did not stop")
		}
		master.Close()
	})
	return f
}

func (f *ttyFixture) echo(t *testing.T) bool {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(f.tty.Fd()), ioctlGetTermios)
	if err != nil {
		t.Fatal(err)
	}
	return tio.Lflag&unix.ECHO != 0
}

// waitEcho waits until the terminal's ECHO flag is want.
func (f *ttyFixture) waitEcho(t *testing.T, want bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); f.echo(t) != want; {
		if time.Now().After(deadline) {
			t.Fatalf("ECHO never became %v", want)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (f *ttyFixture) displayed() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown.String()
}

type readResult struct {
	value []byte
	err   error
}

func startRead(ctx context.Context, f *ttyFixture, prompt *bytes.Buffer, name string, multiline bool) chan readResult {
	done := make(chan readResult, 1)
	go func() {
		v, err := readSecret(ctx, f.tty, prompt, name, multiline)
		done <- readResult{v, err}
	}()
	return done
}

func waitRead(t *testing.T, done chan readResult) readResult {
	t.Helper()
	select {
	case r := <-done:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("readSecret did not return")
		return readResult{}
	}
}

func TestReadSecretHiddenPrompt(t *testing.T) {
	f := newTTY(t)
	if !f.echo(t) {
		t.Fatal("a fresh pty has ECHO off")
	}
	var prompt bytes.Buffer
	done := startRead(context.Background(), f, &prompt, "claude-oauth-token", false)
	f.waitEcho(t, false) // off during the read
	if _, err := f.master.WriteString(tokenValue + "\n"); err != nil {
		t.Fatal(err)
	}
	r := waitRead(t, done)
	if r.err != nil || string(r.value) != tokenValue {
		t.Fatalf("readSecret = %q, %v", r.value, r.err)
	}
	f.waitEcho(t, true) // and back on after
	if !strings.Contains(prompt.String(), "Paste the value for claude-oauth-token (input hidden)") || strings.Contains(prompt.String(), "trailing newline") {
		t.Fatalf("prompt = %q", prompt.String())
	}
	time.Sleep(100 * time.Millisecond) // let any echo arrive
	if strings.Contains(f.displayed(), tokenValue) || strings.Contains(f.displayed(), "EXAMPLE") {
		t.Fatalf("the terminal echoed the value: %q", f.displayed())
	}
}

// TestReadSecretHiddenPromptCancelled: Ctrl-C cancels the command's context
// (main's signalContext); the read must return at once and leave the
// terminal echoing again.
func TestReadSecretHiddenPromptCancelled(t *testing.T) {
	f := newTTY(t)
	ctx, cancel := context.WithCancel(context.Background())
	var prompt bytes.Buffer
	done := startRead(ctx, f, &prompt, "claude-oauth-token", false)
	f.waitEcho(t, false)
	_, _ = f.master.WriteString("sk-partial") // typed, no Enter yet
	// Linux hands what the master writes to the line discipline from a
	// workqueue, after write returns. Cancelling at once can restore ECHO
	// before that worker has seen the bytes, and the kernel then echoes them
	// (CI: "the terminal echoed the value"), which a person's keystrokes,
	// arriving long before their Ctrl-C, never see. Let the bytes arrive
	// while ECHO is still off.
	time.Sleep(200 * time.Millisecond)
	cancel()
	f.abandoned = true
	r := waitRead(t, done)
	if !errors.Is(r.err, errCancelled) || ExitCode(r.err) != ExitUserError || r.value != nil || strings.Contains(r.err.Error(), "partial") {
		t.Fatalf("readSecret = %q, %v", r.value, r.err)
	}
	if !f.echo(t) {
		t.Fatal("cancelling left the terminal with ECHO off")
	}
	if strings.Contains(f.displayed(), "partial") {
		t.Fatalf("the terminal echoed the value: %q", f.displayed())
	}
}

func TestReadSecretHiddenPromptRefusesMultiline(t *testing.T) {
	f := newTTY(t)
	var prompt bytes.Buffer
	r := waitRead(t, startRead(context.Background(), f, &prompt, "github-app-key", true))
	if ExitCode(r.err) != ExitUserError || !strings.Contains(r.err.Error(), "redirect it from a file") || prompt.Len() != 0 {
		t.Fatalf("readSecret = %v, prompt %q", r.err, prompt.String())
	}
	if !f.echo(t) {
		t.Fatal("ECHO turned off")
	}
}

// The hidden prompt itself is never entered for a name the project copy
// already covers: at a real terminal, with a line already waiting in stdin,
// the run finishes done without taking it, storing anything, or printing a
// prompt. (TestInitSecretsDoesNotPromptForProjectCoveredName asserts the same
// run's outcome at a faked terminal; this one is what rules out the read
// happening at all.) If the fix regressed, the first line is read and stored
// and the bytes after its Enter are dropped, so the next prompt waits: the
// test then fails on its timeout, not at once.
func TestInitSecretsNeverReadsStdinForProjectCoveredName(t *testing.T) {
	tty := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, tty.tty)
	r.e.lc.ProjectSecrets = map[string]config.ProjectSecret{
		"bitbucket-token":    {AllowDataTo: []string{"acme/app"}},
		"claude-oauth-token": {AllowDataTo: []string{"acme/app"}},
	}
	for _, name := range []string{"bitbucket-token", "claude-oauth-token"} {
		r.store.seedProject(r.e.lc.Name, name, tokenValue)
	}
	// Lines are waiting: a prompt that were reached reads the first
	// (and, if the fix regressed, stores it) and drops the bytes after its
	// Enter, so a regression fails on a timeout, not at once. More lines than names, since a
	// regression is free to prompt for more of them than this test knows.
	if _, err := tty.master.WriteString(strings.Repeat(tokenValue+"\n", 8)); err != nil {
		t.Fatal(err)
	}
	res, err := r.run(t)
	if err != nil {
		t.Fatalf("%v (prompts %q)", err, r.errOut.String())
	}
	if got := stateOf(res, initflow.Secrets); got != initflow.Done {
		t.Fatalf("state = %q, want done", got)
	}
	if n := r.store.setCalls(); n != 0 {
		t.Fatalf("%d value(s) stored: the prompt was reached", n)
	}
	if s := r.errOut.String(); strings.Contains(s, "Paste the value") {
		t.Fatalf("a prompt was printed: %q", s)
	}
}

// TestInitPromptStatesTheReachOfAProjectWorkflowSecret: the stage's prompt is
// where a person decides whether storing the shared copy is safe, so its reach
// sentence must be the entry's own — an entry that lists one repository says
// one, exactly as `secrets set`'s store-time note says it. workflow_secrets is
// the newest source of a project-scope name, and reading "no repository can
// mount it" over an entry that lists this repository would tell the person the
// opposite of what the store is about to do.
func TestInitPromptStatesTheReachOfAProjectWorkflowSecret(t *testing.T) {
	tty := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, tty.tty)
	r.workflowSecretConfig(t, "app-signing-key")
	r.e.lc.WorkflowSecrets = map[string]config.ProjectSecret{
		"app-signing-key": {AllowDataTo: []string{"acme/app"}},
	}
	r.stage.resolve(context.Background())
	if !r.stage.projectScope("app-signing-key") {
		t.Fatal("the stage does not read the entry as a project-wide one: the prompt under test would not fire")
	}
	// The other two names are stored, so the workflow secret is the one
	// prompted for and this test's line is the one the prompt reads.
	slug := mustSlug("bitbucket", "acme/app")
	r.store.seed(slug, "bitbucket-token", tokenValue)
	r.store.seed(slug, "claude-oauth-token", tokenValue)
	if _, err := tty.master.WriteString(tokenValue + "\n"); err != nil {
		t.Fatal(err)
	}
	res, err := r.run(t)
	if err != nil {
		t.Fatalf("%v (prompts %q)", err, r.errOut.String())
	}
	// The run stores this test's value, so the stage ends applied rather than
	// done: what the test is about is the sentence it printed, and the store is
	// asserted so that a run which printed the prompt and read nothing cannot
	// pass it.
	if got := stateOf(res, initflow.Secrets); got != initflow.Changed {
		t.Fatalf("state = %q, want changed (prompts %q)", got, r.errOut.String())
	}
	if n := r.store.setCalls(); n != 1 {
		t.Fatalf("%d value(s) stored, want the one this test piped in", n)
	}
	shown := r.errOut.String()
	const reach = "only the repositories its allow_data_to lists can mount it (acme/app), whatever a published policy admits"
	if !strings.Contains(shown, reach) {
		t.Errorf("the prompt does not state the entry's reach: want %q in\n%s", reach, shown)
	}
	if strings.Contains(shown, "no repository can mount it") {
		t.Errorf("the prompt says nobody can mount a value the entry allows this repository:\n%s", shown)
	}
	noLeak(t, tokenValue, shown, r.out.String())
}

// TestSecretsStageNeverPromptsForARepositoryLevelSecret: at a real terminal,
// with lines already waiting in stdin, a repository-level secret no job mounts
// project-wide is never asked for. The prompt it would reach is take's else
// arm, which stores the repository's own copy through this stage's own Secret
// Manager write — the store D2313 closed at the command, reached here by
// another route, and one no shared job mounts — so find() would then count the
// name covered and a later run would never ask again, with nothing a shared job
// reads ever stored. The two platform names are seeded, so the stage has nothing to
// ask for at all: the run ends done, the store is untouched and the waiting
// lines are still waiting. (TestSecretsStageDoesNotAskForARepositoryLevelSecret
// pins the same name's absence from the line and its presence in the ruling's
// sentence.)
func TestSecretsStageNeverPromptsForARepositoryLevelSecret(t *testing.T) {
	repoSecretsOn(t)
	tty := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, tty.tty)
	r.workflowSecretConfig(t, "app-signing-key")
	r.stage.resolve(context.Background())
	if r.stage.projectScope("app-signing-key") {
		t.Fatal("the fixture is not the state this case is about: the secret has a project-wide meaning")
	}
	slug := mustSlug("bitbucket", "acme/app")
	r.store.seed(slug, "bitbucket-token", tokenValue)
	r.store.seed(slug, "claude-oauth-token", tokenValue)
	// Lines are waiting: a prompt that were reached reads the first (and, if the fix
	// regressed, stores it) and drops the bytes after its Enter, so a
	// regression fails on a timeout, not at once.
	lines := strings.Repeat(tokenValue+"\n", 8)
	if _, err := tty.master.WriteString(lines); err != nil {
		t.Fatal(err)
	}
	// Linux hands what the master writes to the line discipline from a
	// workqueue, after write returns (the same note
	// TestReadSecretHiddenPromptCancelled carries), so wait for the bytes to
	// arrive: what the assertion is about is that they stay there.
	before := 0
	for deadline := time.Now().Add(5 * time.Second); before < len(lines); {
		if time.Now().After(deadline) {
			t.Fatalf("the waiting lines never arrived (%d of %d): the stage read them", before, len(lines))
		}
		time.Sleep(5 * time.Millisecond)
		before = queued(t, tty)
	}
	res, err := r.run(t)
	if err != nil {
		t.Fatalf("%v (prompts %q)", err, r.errOut.String())
	}
	if got := stateOf(res, initflow.Secrets); got != initflow.Done {
		t.Fatalf("state = %q, want done (prompts %q)", got, r.errOut.String())
	}
	if n := r.store.setCalls(); n != 0 {
		t.Fatalf("%d value(s) stored: the prompt was reached", n)
	}
	if s := r.errOut.String(); strings.Contains(s, "Paste the value") {
		t.Fatalf("a prompt was printed: %q", s)
	}
	if after := queued(t, tty); after != before || before == 0 {
		t.Errorf("the terminal was read: %d -> %d", before, after)
	}
}

// TestSecretsStagePromptNamesAStoreThatStillWorks: the prompt's way out is a
// command the person runs in their own terminal, so it must be one that stores
// something. For a repository-level secret it was not (D2313): `secrets set
// NAME --repo OWNER/NAME` answers the notice and writes nothing, so the prompt
// named a step that does nothing. What it names instead is the store that
// still exists for the name — the project's copy, which is the same store
// answering the prompt stores — and it says why the repository-level copy is
// not on offer.
func TestSecretsStagePromptNamesAStoreThatStillWorks(t *testing.T) {
	repoSecretsOn(t)
	tty := newTTY(t)
	r := newSecretsRig(t, bitbucketOrigin, tty.tty)
	r.workflowSecretConfig(t, "app-signing-key")
	r.e.lc.WorkflowSecrets = map[string]config.ProjectSecret{
		"app-signing-key": {AllowDataTo: []string{"acme/app"}},
	}
	r.stage.resolve(context.Background())
	if !r.stage.projectScope("app-signing-key") {
		t.Fatal("the stage does not read the entry as a project-wide one: the prompt under test would not fire")
	}
	// The other two names are stored, so the workflow secret is the one
	// prompted for and this test's line is the one the prompt reads.
	slug := mustSlug("bitbucket", "acme/app")
	r.store.seed(slug, "bitbucket-token", tokenValue)
	r.store.seed(slug, "claude-oauth-token", tokenValue)
	if _, err := tty.master.WriteString(tokenValue + "\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.run(t); err != nil {
		t.Fatalf("%v (prompts %q)", err, r.errOut.String())
	}
	shown := r.errOut.String()
	if strings.Contains(shown, "app-signing-key --repo") {
		t.Errorf("the prompt offers a store the ruling answers with the notice:\n%s", shown)
	}
	for _, want := range []string{
		"its repository-level copy is disabled for now (D2313), so this project's copy is the only one it is stored in",
		"'fugaro secrets set app-signing-key'",
	} {
		if !strings.Contains(shown, want) {
			t.Errorf("the prompt does not say %q:\n%s", want, shown)
		}
	}
	noLeak(t, tokenValue, shown, r.out.String())
}

// hiddenPromptBuf is a prompt writer the test can read while the engine writes it.
type hiddenPromptBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *hiddenPromptBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *hiddenPromptBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

const hiddenPromptText = "Paste: "

func startHidden(ctx context.Context, t *testing.T, f *ttyFixture, prompt *hiddenPromptBuf) chan readResult {
	t.Helper()
	if err := pty.Setsize(f.master, &pty.Winsize{Rows: 24, Cols: 80}); err != nil {
		t.Fatal(err)
	}
	done := make(chan readResult, 1)
	go func() {
		v, err := readHiddenLine(ctx, f.tty, prompt, hiddenPromptText)
		done <- readResult{v, err}
	}()
	f.waitEcho(t, false)
	return done
}

func waitPrompt(t *testing.T, prompt *hiddenPromptBuf, want string) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); !strings.Contains(prompt.String(), want); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the prompt never showed %q, it shows %q", want, prompt.String())
		}
	}
}

func typeAt(t *testing.T, f *ttyFixture, s string) {
	t.Helper()
	if _, err := f.master.WriteString(s); err != nil {
		t.Fatal(err)
	}
}

var starAllowList = regexp.MustCompile(`^(\*|\x1b\[\d+[AG]|\x1b\[[KJ]|\r\n)*\n?received \d+ characters\n$`)

func TestReadSecretHiddenPromptStars(t *testing.T) {
	f := newTTY(t)
	var prompt hiddenPromptBuf
	done := startHidden(context.Background(), t, f, &prompt)
	typeAt(t, f, "aé") // two runes, three bytes
	waitPrompt(t, &prompt, hiddenPromptText+"**")
	typeAt(t, f, "\x7f") // one Backspace drops the whole rune
	erase := "\x1b[9G\x1b[K"
	waitPrompt(t, &prompt, "**"+erase)
	typeAt(t, f, "xy\r")
	r := waitRead(t, done)
	if r.err != nil || string(r.value) != "axy" {
		t.Fatalf("read = %q, %v", r.value, r.err)
	}
	want := hiddenPromptText + "**" + erase + "**" + "\nreceived 3 characters\n"
	if got := prompt.String(); got != want {
		t.Fatalf("prompt = %q, want %q", got, want)
	}
	if rest := strings.TrimPrefix(prompt.String(), hiddenPromptText); !starAllowList.MatchString(rest) {
		t.Fatalf("something besides stars was written: %q", rest)
	}
	f.waitEcho(t, true)
	if d := f.displayed(); d != "" {
		t.Fatalf("the terminal displayed %q", d)
	}
}

func TestReadSecretHiddenPromptCtrlC(t *testing.T) {
	f := newTTY(t)
	var prompt hiddenPromptBuf
	done := startHidden(context.Background(), t, f, &prompt)
	typeAt(t, f, "partial")
	waitPrompt(t, &prompt, "*******")
	typeAt(t, f, "\x03")
	r := waitRead(t, done)
	if !errors.Is(r.err, errCancelled) || ExitCode(r.err) != ExitUserError || r.value != nil || r.err.Error() != "cancelled; nothing was stored" {
		t.Fatalf("read = %q, %v", r.value, r.err)
	}
	f.waitEcho(t, true)
	if d := f.displayed(); d != "" {
		t.Fatalf("the terminal displayed %q", d)
	}
}

// A second read in the same process gets its whole paste: no read from the
// first is still outstanding to take the start of it.
func TestTwoHiddenPromptsInOneProcess(t *testing.T) {
	f := newTTY(t)
	var p1, p2 hiddenPromptBuf
	done := startHidden(context.Background(), t, f, &p1)
	typeAt(t, f, "one\r")
	if r := waitRead(t, done); string(r.value) != "one" {
		t.Fatalf("first = %q, %v", r.value, r.err)
	}
	done = startHidden(context.Background(), t, f, &p2)
	typeAt(t, f, "tw")
	waitPrompt(t, &p2, hiddenPromptText+"**")
	typeAt(t, f, "o\r")
	if r := waitRead(t, done); string(r.value) != "two" {
		t.Fatalf("second = %q, %v", r.value, r.err)
	}
}

func TestReadSecretHiddenPromptLongLine(t *testing.T) {
	f := newTTY(t)
	var prompt hiddenPromptBuf
	done := startHidden(context.Background(), t, f, &prompt)
	line := strings.Repeat("a", 5000)
	go f.master.WriteString(line + "\r")
	r := waitRead(t, done)
	if r.err != nil || string(r.value) != line {
		t.Fatalf("a %d-byte line read as %d bytes, %v", len(line), len(r.value), r.err)
	}
}

func TestReadSecretHiddenPromptEnds(t *testing.T) {
	t.Run("Ctrl-D is ignored", func(t *testing.T) {
		f := newTTY(t)
		var prompt hiddenPromptBuf
		done := startHidden(context.Background(), t, f, &prompt)
		typeAt(t, f, "ab\x04c\r")
		if r := waitRead(t, done); r.err != nil || string(r.value) != "abc" {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
	})
	t.Run("a panic restores the terminal", func(t *testing.T) {
		f := newTTY(t)
		var prompt hiddenPromptBuf
		done := make(chan readResult, 1)
		go func() {
			v, err := readHiddenRaw(context.Background(), f.tty, &prompt, hiddenPromptText, func(int, int) { panic("draw") }, nil)
			done <- readResult{v, err}
		}()
		f.waitEcho(t, false)
		typeAt(t, f, "abc")
		r := waitRead(t, done)
		if r.err == nil || r.value != nil {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
		f.waitEcho(t, true)
	})
}

// The cap's tail is swallowed up to Enter: left in the tty queue it would be
// read, shown and run by the shell once fugaro exits.
func TestReadSecretHiddenPromptCapSwallowsTheTail(t *testing.T) {
	f := newTTY(t)
	var prompt hiddenPromptBuf
	done := startHidden(context.Background(), t, f, &prompt)
	wrote := make(chan struct{})
	go func() {
		defer close(wrote)
		f.master.WriteString(strings.Repeat("a", maxSecretBytes+3000) + "\r")
	}()
	r := waitRead(t, done)
	if r.err == nil || !strings.Contains(r.err.Error(), "64 KiB") || strings.Contains(r.err.Error(), "Secret Manager") || r.value != nil {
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
		t.Fatalf("a later read got %q, %v", r.value, r.err)
	}
}

func TestReadSecretHiddenPromptKeys(t *testing.T) {
	read := func(t *testing.T, input string) readResult {
		f := newTTY(t)
		var prompt hiddenPromptBuf
		done := startHidden(context.Background(), t, f, &prompt)
		typeAt(t, f, input)
		return waitRead(t, done)
	}
	t.Run("escape sequences and NUL are dropped, tab kept, CRLF ends at CR", func(t *testing.T) {
		r := read(t, "a\x1b[A\x1b[200~b\x1b[201~\x1bOP\t\x00c\r\n")
		if r.err != nil || string(r.value) != "ab\tc" {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
	})
	t.Run("a lone ESC does not swallow Enter", func(t *testing.T) {
		if r := read(t, "ab\x1b\r"); r.err != nil || string(r.value) != "ab" {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
	})
	t.Run("an unfinished CSI does not swallow Ctrl-C", func(t *testing.T) {
		if r := read(t, "ab\x1b[\x03"); !errors.Is(r.err, errCancelled) || r.value != nil {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
	})
	t.Run("Ctrl-U clears the value", func(t *testing.T) {
		f := newTTY(t)
		var prompt hiddenPromptBuf
		done := startHidden(context.Background(), t, f, &prompt)
		typeAt(t, f, "abc")
		waitPrompt(t, &prompt, hiddenPromptText+"***")
		typeAt(t, f, "\x15")
		waitPrompt(t, &prompt, "\x1b[8G\x1b[K")
		typeAt(t, f, "xy\r")
		if r := waitRead(t, done); r.err != nil || string(r.value) != "xy" {
			t.Fatalf("read = %q, %v", r.value, r.err)
		}
	})
}
