package cli

//fugaro:labels runs

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The record is a file the run's job wrote: what it names is redacted and each
// entry stays one line.
func TestRunsShowWaitsOn(t *testing.T) {
	const secret = "planted-value-for-redaction"
	t.Setenv(config.ReservedSecrets[config.AnthropicSecret], secret)
	f := showRig(t)
	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil || strings.Contains(out, "Waits on") {
		t.Fatalf("a run that waits on nothing: %v (%s)\n%s", err, errOut, out)
	}
	rec := showRecord(t, f, showTip)
	rec.WaitsOn = []runstore.WaitsOn{
		{Repo: "acme/payments-api", PR: 118, Publication: "api", Version: "2.4.0-pre", Run: showRoot},
		{Repo: "acme/lib", PR: 7, Publication: secret, Version: "1\nRun:  forged", Run: showRoot},
	}
	rec.Bumped = []runstore.Bump{{Name: "api", From: "2.4.0-pre", To: secret, By: runstore.BumpByReleased}}
	writeRecord(t, f, showTip, rec)

	out, errOut, err = execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	for _, want := range []string{
		"\nWaits on: acme/payments-api#118 (publication api 2.4.0-pre)\n",
		"\nWaits on: acme/lib#7 (publication [REDACTED] 1 Run: forged)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("runs show does not print %q:\n%s", want, out)
		}
	}

	out, errOut, err = execute(t, "runs", "show", showTip, "--json")
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	if strings.Contains(out, secret) {
		t.Errorf("--json prints the secret:\n%s", out)
	}
	validateRunsShowDoc(t, out)
	var doc struct {
		WaitsOn []runstore.WaitsOn `json:"waits_on"`
		Bumped  []runstore.Bump    `json:"bumped"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.WaitsOn) != 2 || !slices.Equal(doc.WaitsOn[:1], rec.WaitsOn[:1]) {
		t.Errorf("waits_on = %+v", doc.WaitsOn)
	}
	if len(doc.Bumped) != 1 || doc.Bumped[0].Name != "api" || doc.Bumped[0].To != "[REDACTED]" {
		t.Errorf("bumped = %+v", doc.Bumped)
	}
}
