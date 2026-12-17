//go:build darwin || linux

package cli

//fugaro:labels creds

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
)

// TestCredsSetReadsHiddenPrompt: at a real terminal, `fugaro creds set` reads
// the value the way `fugaro secrets set` does — a hidden prompt, no echo —
// and never from an argument, a flag or the environment. The terminal is a
// pseudo-terminal (secrets_pty_test.go's newTTY), so this is the one path
// TestCredsSetValueNeverFromArgvOrEnv cannot reach: a value pasted at the
// prompt.
//
// The command runs in its own goroutine because it blocks in the read until
// the line arrives; the pty's ECHO flag is what tells the test the prompt has
// been reached, and the result comes back on a channel (which is also what
// makes the buffers below safe to read).
func TestCredsSetReadsHiddenPrompt(t *testing.T) {
	tty := newTTY(t)
	if !tty.echo(t) {
		t.Fatal("a fresh pty has ECHO off")
	}
	sm := credsFixtureFor(t)
	sm.seed(t, nil)
	value := credsValue(t, "prompt")

	type result struct {
		out, errOut string
		err         error
	}
	done := make(chan result, 1)
	go func() {
		cmd := NewRootCmd()
		var out, errOut bytes.Buffer
		cmd.SetIn(tty.tty)
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(NormalizeRepoArgs([]string{"creds", "set", config.ClaudeOAuthToken}))
		err := cmd.Execute()
		done <- result{out.String(), errOut.String(), err}
	}()

	tty.waitEcho(t, false) // off while the value is read
	if _, err := tty.master.WriteString(value + "\n"); err != nil {
		t.Fatal(err)
	}
	r := <-done
	if r.err != nil {
		t.Fatalf("%v (stderr %q)", r.err, r.errOut)
	}
	tty.waitEcho(t, true) // and back on afterwards

	if got := sm.value(t); !strings.Contains(got, config.ClaudeOAuthToken+": "+value) {
		t.Fatalf("the bundle is %q, want the value just typed", got)
	}
	if !strings.Contains(r.errOut, "Paste the value for "+config.ClaudeOAuthToken+" (input hidden)") {
		t.Errorf("the prompt was not printed: %q", r.errOut)
	}
	if strings.Contains(r.errOut, "trailing newline") {
		t.Errorf("the hidden prompt's read keeps its own newline handling: %q", r.errOut)
	}
	if !strings.Contains(r.out, "version 1") {
		t.Errorf("the write was not reported: %q", r.out)
	}
	assertNoValue(t, r.out+r.errOut, value)

	// What the terminal itself displayed: the value was typed into it, so an
	// echo that leaked would be here and nowhere else.
	if got := tty.displayed(); strings.Contains(got, value) {
		t.Errorf("the terminal echoed the value: %q", got)
	}
	// The command reads the bundle document and nothing else, and it is the
	// only secret in this fixture: no other value was read, and none was
	// written anywhere but the one container.
	if got := sm.Accessed(); len(got) != 0 && !slicesAll(got, credsvc.BundleSecretID("aurora")) {
		t.Errorf("values were read from %q", got)
	}
}

// slicesAll reports whether every element of got is want. It is here rather
// than slices.Equal because the number of reads is not what this asserts: it
// is that the only container read is the bundle.
func slicesAll(got []string, want string) bool {
	for _, g := range got {
		if g != want {
			return false
		}
	}
	return true
}

// TestCredsSetRefusesTheAppKeyAtATerminal: the App key is the one entry whose
// value is not one line, and it is refused at a terminal BEFORE anything is
// read. The hidden prompt takes one line, so a prompt that took the -----BEGIN
// line and then failed the shape check would have had the operator paste a
// private key into a terminal for nothing. The refusal is the same sentence
// `fugaro secrets set` makes for its one multi-line secret (readSecret,
// secrets.go), with this command's name, and it names the way in: stdin, from
// the key file.
//
// The pty is real and nothing is ever written to it: the point is that the
// command answers without waiting for a line, which is why this test needs no
// timeout of its own -- a prompt that read would hang here.
func TestCredsSetRefusesTheAppKeyAtATerminal(t *testing.T) {
	tty := newTTY(t)
	sm := credsFixtureFor(t)
	sm.seed(t, nil)

	cmd := NewRootCmd()
	var out, errOut bytes.Buffer
	cmd.SetIn(tty.tty)
	cmd.SetOut(&out)
	cmd.SetErr(&errOut)
	cmd.SetArgs(NormalizeRepoArgs([]string{"creds", "set", config.GitHubAppKeySecret}))
	err := cmd.Execute()
	if err == nil || ExitCode(err) != ExitUserError {
		t.Fatalf("creds set %s at a terminal = %v, want a user error", config.GitHubAppKeySecret, err)
	}
	for _, want := range []string{"hidden prompt can't take", "< PATH-TO-THE-KEY-FILE", config.GitHubAppKeySecret} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal is %q, want it to say %q", err, want)
		}
	}
	if n := sm.writes(); n != 0 {
		t.Fatalf("%d version(s) written at a terminal", n)
	}
	if got := sm.Accessed(); len(got) != 0 {
		t.Errorf("a value was read for a refusal that happens before the read: %q", got)
	}
	// The prompt is never printed: the refusal comes first, so there is nothing
	// for the operator to paste a key into, and the terminal displays no part
	// of one.
	if strings.Contains(errOut.String(), "Paste the value") {
		t.Errorf("the hidden prompt was printed for the App key: %q", errOut.String())
	}
	if shown := tty.displayed(); strings.Contains(shown, "PRIVATE KEY") {
		t.Errorf("the terminal displayed a key: %q", shown)
	}
}

// TestCredsSetGenerateReadsNothingAtATerminal: the mode an owner actually uses
// at their own terminal reads no value at all — no hidden prompt, no line typed
// into it — and the key it writes is one the service's loader reads. The pty is
// real and nothing is ever written to it: a mode that prompted would hang here,
// which is what the timeout below catches, and the terminal displays no part of
// what was written.
func TestCredsSetGenerateReadsNothingAtATerminal(t *testing.T) {
	tty := newTTY(t)
	sm := credsFixtureFor(t)
	sm.seed(t, nil)
	name := config.ReviewSigningKeySecret("alice")

	type result struct {
		out, errOut string
		err         error
	}
	done := make(chan result, 1)
	go func() {
		cmd := NewRootCmd()
		var out, errOut bytes.Buffer
		cmd.SetIn(tty.tty)
		cmd.SetOut(&out)
		cmd.SetErr(&errOut)
		cmd.SetArgs(NormalizeRepoArgs([]string{"creds", "set", "--generate", name}))
		err := cmd.Execute()
		done <- result{out.String(), errOut.String(), err}
	}()
	var r result
	select {
	case r = <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("creds set --generate waited for input: the mode reads no value")
	}
	if r.err != nil {
		t.Fatalf("%v (stderr %q)", r.err, r.errOut)
	}
	if strings.Contains(r.errOut, "Paste the value") {
		t.Errorf("the hidden prompt was printed for a generated key: %q", r.errOut)
	}
	if !tty.echo(t) {
		t.Error("the terminal's ECHO was switched off: nothing was read")
	}

	b, err := credsvc.ParseBundle(sm.Latest(sm.id))
	if err != nil {
		t.Fatalf("the service's loader refuses the document this command wrote: %v", err)
	}
	gotName, key, err := b.ReviewSigningKey("alice", false)
	if err != nil {
		t.Fatalf("the loader refuses the key this command wrote: %v", err)
	}
	if gotName != name || len(key) != credsvc.ReviewSigningKeyBytes {
		t.Errorf("the entry the loader answers is %q with %d bytes", gotName, len(key))
	}
	if shown := tty.displayed(); strings.Contains(shown, hex.EncodeToString(key)) {
		t.Errorf("the terminal displayed the key: %q", shown)
	}
	assertNoValue(t, r.out+r.errOut, hex.EncodeToString(key))
}

// TestCredsSetBitbucketTokenPromptsWithNoLineInFlight: at a terminal, every
// question of a typed token's write and the hidden value prompt appear on a
// clean line, and the `Writing` step is drawn only once the value is read. The
// output is the pty itself, so a frame drawn over a prompt would show here.
func TestCredsSetBitbucketTokenPromptsWithNoLineInFlight(t *testing.T) {
	t.Setenv("TERM", "xterm")
	t.Setenv("NO_COLOR", "")
	const name = "bitbucket-token--ci"
	f := newBitbucketFixture(t, bitbucketTokenSince, repoTokenAnswers())
	f.seed(t, []byte(config.ClaudeOAuthToken+": "+credsValue(t, "existing")+"\n"))
	tty := newTTY(t)

	done := make(chan error, 1)
	go func() {
		cmd := NewRootCmd()
		cmd.SetIn(tty.tty)
		cmd.SetOut(tty.tty)
		cmd.SetErr(tty.tty)
		cmd.SetArgs(NormalizeRepoArgs([]string{"creds", "set", name}))
		done <- cmd.Execute()
	}()

	answer := func(prompt, line string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); !strings.Contains(tty.displayed(), prompt); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("never saw %q; the terminal shows %q", prompt, tty.displayed())
			}
		}
		if strings.Contains(tty.displayed(), "Writing") {
			t.Fatalf("a Writing line is in flight at the prompt %q: %q", prompt, tty.displayed())
		}
		if _, err := tty.master.WriteString(line + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	answer("the token's type", "repo")
	answer("what the token reaches", "acme/fugaro")
	answer("the day the token stops working", "")
	tty.waitEcho(t, false)
	answer("Paste the value for "+name, bitbucketTokenValue)

	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("creds set did not finish")
	}
	shown := tty.displayed()
	if !strings.Contains(shown, "Writing") {
		t.Errorf("the write was never reported: %q", shown)
	}
	if n := f.writes(); n != 1 {
		t.Fatalf("%d version(s) written, want one", n)
	}
}
