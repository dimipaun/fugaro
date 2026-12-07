package cli

// The one refusal a command makes when its project came from the published
// shared config (F13, D3772, D3773): selection_guard.go's helper, held to the
// one line and the flag it names, and to the no-op for every selection a
// machine owns.

import (
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// TestSharedSelectionIsRefused: the helper refuses a selection that came from
// the published shared config, in one line naming `--config`, and passes every
// other selection -- the local config, --config, the checkout and the
// environment all name a file this machine owns and none of them is the
// bucket-editable one.
func TestSharedSelectionIsRefused(t *testing.T) {
	err := refuseSharedSelection(localcfg.Selection{Name: "aurora", From: "shared config"}, "offboarded")
	if err == nil {
		t.Fatal("a selection from the shared config was not refused")
	}
	if ExitCode(err) != ExitUserError {
		t.Errorf("exit %d, want %d (a refusal, not an outage): %v", ExitCode(err), ExitUserError, err)
	}
	for _, want := range []string{"nothing was offboarded", "shared config", "`--config <file>`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal must carry %q: %v", want, err)
		}
	}
	if strings.ContainsAny(err.Error(), "\r\n") {
		t.Errorf("the refusal is not one line: %q", err.Error())
	}
	if n := len([]rune(err.Error())); n > maxMessageChars {
		t.Errorf("the refusal is %d characters, over the %d a message gets: %q", n, maxMessageChars, err.Error())
	}
	for _, from := range []string{"--config", "checkout", "only project config", "FUGARO_PROJECT", "FUGARO_CONFIG"} {
		if err := refuseSharedSelection(localcfg.Selection{Path: "/x", Name: "aurora", From: from}, "offboarded"); err != nil {
			t.Errorf("%s selected a config this machine owns, and the guard refused it: %v", from, err)
		}
	}
}
