package cli

//fugaro:labels update

import (
	"bytes"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestLooseningWithYesAndNoTerminalIsCut: --yes is not a person, so with no
// terminal a loosening is left out of the publish (D4405).
func TestLooseningWithYesAndNoTerminalIsCut(t *testing.T) {
	noTerminal(t)
	t.Setenv("CLAUDECODE", "")
	f := looserPublishFixture(t)
	f.db.Set(projectpolicy.PathShared(), v3Node(map[string]any{"budget": map[string]any{"mode": "enforce", "per_run_usd": 5}}))
	out, err := newMigrationRig(t, f, &initOptions{yes: true}).apply(t, false)
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if !strings.Contains(out, "a widening needs a terminal") {
		t.Errorf("no line says the edit was cut:\n%s", out)
	}
	if got := nodeCeiling(t, f); got != 5 {
		t.Errorf("the node's ceiling is %v, want the published 5", got)
	}
}

// TestConfirmOwnWriteJSONWithNoTerminalRefuses: --json is no terminal and is
// not nobody either.
func TestConfirmOwnWriteJSONWithNoTerminalRefuses(t *testing.T) {
	var out bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&out)
	err := confirmOwnWrite(cmd, &localcfg.Config{Name: "aurora"}, initflow.Conditions{JSON: true}, false, false, "write the node")
	if err == nil || !strings.Contains(err.Error(), initflow.NeedsTerminal("the confirmation of this step")) {
		t.Fatalf("err = %v, want the needs-a-terminal refusal", err)
	}
	if out.Len() != 0 {
		t.Errorf("printed %q before the refusal", out.String())
	}
}

// TestConfirmWideningPrintsNoBannerWhereNothingIsAsked: the banner is the
// question's, and only --ask puts one.
func TestConfirmWideningPrintsNoBannerWhereNothingIsAsked(t *testing.T) {
	for name, c := range map[string]initflow.Conditions{"a terminal": {Terminal: true}, "no terminal": {}} {
		var out bytes.Buffer
		cmd := &cobra.Command{}
		cmd.SetOut(&out)
		_ = confirmWidening(cmd, &localcfg.Config{Name: "aurora"}, c, "it admits a member", "write the record")
		if strings.Contains(out.String(), "⚠ CONFIRM") {
			t.Errorf("%s: a banner with nothing asked: %q", name, out.String())
		}
	}
}
