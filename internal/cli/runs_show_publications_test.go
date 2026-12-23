package cli

//fugaro:labels runs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The record is a file the run's job wrote, so what it names is printed as one
// plain line each, and a name listed twice is shown twice, marked.
func TestRunsShowPublications(t *testing.T) {
	f := showRig(t)
	out, errOut, err := execute(t, "runs", "show", showTip)
	if err != nil || strings.Contains(out, "Publications") {
		t.Fatalf("a run that published nothing: %v (%s)\n%s", err, errOut, out)
	}
	rec := showRecord(t, f, showTip)
	rec.Publications = []runstore.Publication{
		{Name: "web", Version: "1.2.0", Status: runstore.PublicationPublished},
		{Name: "api", Status: runstore.PublicationFailed, Reason: "build failed"},
		{Name: "web", Version: "9\n\x1b[31mRun:  forged\u202e", Status: runstore.PublicationReused},
	}
	writeRecord(t, f, showTip, rec)

	out, errOut, err = execute(t, "runs", "show", showTip)
	if err != nil {
		t.Fatalf("runs show: %v (%s)", err, errOut)
	}
	for _, want := range []string{
		"\n  web 1.2.0 published (name listed more than once)\n",
		"\n  api - failed\n",
		"\n  web 9 Run: forged reused (name listed more than once)\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("runs show does not print %q:\n%s", want, out)
		}
	}

	out, errOut, err = execute(t, "runs", "show", showTip, "--json")
	if err != nil {
		t.Fatalf("runs show --json: %v (%s)", err, errOut)
	}
	validateRunsShowDoc(t, out)
	var doc runsShowDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Publications) != 3 || doc.Publications[1].Reason != "build failed" || doc.Publications[2].Name != "web" {
		t.Errorf("publications = %+v, want all three entries in the record's order", doc.Publications)
	}
}

func TestRunsShowPublicationsRedacted(t *testing.T) {
	const secret = "planted-value-for-redaction"
	t.Setenv(config.ReservedSecrets[config.AnthropicSecret], secret)
	f := showRig(t)
	rec := showRecord(t, f, showTip)
	rec.Publications = []runstore.Publication{{Name: secret, Version: secret, Commit: secret,
		Status: runstore.PublicationStatus(secret), Reason: secret}}
	writeRecord(t, f, showTip, rec)
	for _, args := range [][]string{{"runs", "show", showTip}, {"runs", "show", showTip, "--json"}} {
		out, errOut, err := execute(t, args...)
		if err != nil {
			t.Fatalf("%v: %v (%s)", args, err, errOut)
		}
		if strings.Contains(out, secret) {
			t.Errorf("%v prints the secret:\n%s", args, out)
		}
	}
}
