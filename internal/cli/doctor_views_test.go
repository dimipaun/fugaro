package cli

//fugaro:labels doctor

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/shellword"
)

func emitDoctorText(t *testing.T, o doctorOutput, asJSON bool, v doctorView) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	cmd := &cobra.Command{}
	cmd.SetOut(&buf)
	err := emitDoctor(cmd, o, asJSON, v)
	return buf.String(), err
}

func TestDoctorExplain(t *testing.T) {
	long := "the grant on the runs bucket is not one Fugaro writes. " + strings.Repeat("More words about it. ", 12)
	o := doctorOutput{Checks: []doctorCheck{
		{ID: "runs-bucket-iam-1", Severity: "warning", Problem: long, Fix: "fugaro update. Then check the grant by hand."},
		{ID: "runs-bucket-iam-2", Severity: "warning", Problem: "second grant", Fix: "fugaro update"},
		{ID: "base-image", Problem: "no base image", Fix: "fugaro update"},
	}}
	if f := newDoctorCmd().Flags().Lookup("explain"); f == nil {
		t.Fatal("doctor has no --explain flag")
	}

	out, err := emitDoctorText(t, o, false, doctorView{explain: "runs-bucket-iam-1"})
	if err != nil {
		t.Fatalf("explain of a failing finding returned %v", err)
	}
	if !strings.Contains(out, "More words about it. More words") || !strings.Contains(out, "Then check the grant by hand.") {
		t.Errorf("explain does not print Problem and Fix in full:\n%s", out)
	}
	for _, l := range strings.Split(out, "\n") {
		if len([]rune(l)) > 80 {
			t.Errorf("line not wrapped (%d runes): %q", len([]rune(l)), l)
		}
	}
	if strings.Contains(out, "fugaro doctor:") || strings.Contains(out, "base-image") || strings.Contains(out, "second grant") {
		t.Errorf("explain printed more than the finding:\n%s", out)
	}

	// The series name matches every instance, each under its own heading.
	out, err = emitDoctorText(t, o, false, doctorView{explain: "runs-bucket-iam"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "==> runs-bucket-iam-1  [") || !strings.Contains(out, "==> runs-bucket-iam-2  [") || !strings.Contains(out, "second grant") {
		t.Errorf("series explain misses an instance:\n%s", out)
	}

	_, err = emitDoctorText(t, o, false, doctorView{explain: "no-such-finding"})
	if err == nil || !strings.Contains(err.Error(), "no-such-finding") {
		t.Errorf("unknown id error = %v, want one naming it", err)
	}
}

func TestDoctorJSONTitleAndCommand(t *testing.T) {
	o := doctorOutput{OK: true, Checks: []doctorCheck{
		{ID: "base-image", Problem: "no base image. Long second sentence.", Fix: "fugaro update"},
		{ID: "policy-rules-skew", Severity: "warning", Problem: "rules old", Fix: "fugaro update"},
		{ID: "cli-version", Severity: "info", Skipped: true, Problem: "needs the network", Fix: "run doctor without --offline"},
	}}
	out, err := emitDoctorText(t, o, true, doctorView{})
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Checks []map[string]any `json:"checks"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	skip := doc.Checks[2]
	if _, ok := skip["title"]; ok {
		t.Errorf("a skipped check carries a title: %v", skip)
	}
	if _, ok := skip["command"]; ok {
		t.Errorf("a skipped check carries a command: %v", skip)
	}
	for _, c := range doc.Checks[:2] {
		if c["title"] == nil || c["title"] == "" || c["command"] == nil || c["command"] == "" {
			t.Errorf("%v: title and command must both be set", c["id"])
		}
		if c["problem"] == nil || c["fix"] == nil {
			t.Errorf("%v: problem and fix must stay", c["id"])
		}
	}
	if got, want := doc.Checks[0]["title"], doctorShortProblem(doctorCheck{ID: "base-image", Problem: o.Checks[0].Problem}); got != want {
		t.Errorf("title = %q, want the screen's short %q", got, want)
	}
	if doc.Checks[0]["problem"] != "no base image. Long second sentence." {
		t.Errorf("problem changed: %v", doc.Checks[0]["problem"])
	}
}

func TestDoctorNotesPrintFirst(t *testing.T) {
	o := doctorOutput{
		Checks: []doctorCheck{{ID: "base-image", Problem: "no base image", Fix: "fugaro update"}},
		Notes:  []config.Problem{{Message: "a key the project now owns"}},
	}
	out, _ := emitDoctorText(t, o, false, doctorView{})
	n, v := strings.Index(out, "note: a key the project now owns"), strings.Index(out, "fugaro doctor:")
	if n < 0 || v < 0 || n > v {
		t.Errorf("the note must print before the report (note at %d, verdict at %d):\n%s", n, v, out)
	}
}

func TestDoctorExplainInAnAgentSessionIsText(t *testing.T) {
	noAgentSession(t)
	t.Setenv("CLAUDECODE", "1")
	pinStdinTerminal(t, false)
	t.Setenv("HOME", t.TempDir())

	out, _, err := execute(t, "doctor", "--offline", "--explain", "cli-version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "==> cli-version  [") || json.Valid([]byte(out)) {
		t.Errorf("explain in an agent session is not the finding's text:\n%s", out)
	}

	out, _, _ = execute(t, "doctor", "--offline", "--explain", "cli-version", "--json")
	if !json.Valid([]byte(out)) {
		t.Errorf("an explicit --json must still print the document:\n%s", out)
	}
}

func TestDoctorExplainKeepsACommandWholeAndColoursATerminalOnly(t *testing.T) {
	fix := "gcloud storage buckets remove-iam-policy-binding gs://fugaro-runs-fugaro-sandbox --member=serviceAccount:" +
		strings.Repeat("x", 100) + "@fugaro-sandbox.iam.gserviceaccount.com --role=roles/storage.objectAdmin --all"
	checks := append(findingChecks([]infra.BucketFinding{{Severity: "warning", Problem: strings.Repeat("word ", 60) + "end", Fix: fix}}),
		doctorCheck{ID: "broken", Problem: "it broke", Fix: "to put it right on this machine, in your own terminal, run `fugaro update --project sandbox`, then look again"},
		doctorCheck{ID: "tail", Severity: "warning", Problem: "p", Fix: "review the role, or " + fix},
		doctorCheck{ID: "passing", OK: true, Problem: "all is well"},
		doctorCheck{ID: "prose", Severity: "warning", Problem: "p", Fix: "gcloud secrets versions enable 1 --secret=s (the document is there), then look again"},
		doctorCheck{ID: "noted", Severity: "info", Problem: "a note"})
	explain := func(id string) string {
		var buf bytes.Buffer
		if err := printDoctorExplain(&buf, checks, id); err != nil {
			t.Fatal(err)
		}
		return buf.String()
	}

	series := explain("runs-bucket-iam")
	for _, want := range []string{"\n==> runs-bucket-iam-1  [security]\nWarning: word", "word end\nFix:\n  " + fix + "\n"} {
		if !strings.Contains(series, want) {
			t.Errorf("explain lacks %q:\n%s", want, series)
		}
	}
	if got := explain("broken"); !strings.Contains(got, "Error: it broke\n") || !strings.Contains(got, "`fugaro update --project sandbox`,") {
		t.Errorf("an error lost its label or its command was broken:\n%s", got)
	}
	if got := explain("tail"); !strings.Contains(got, "\nFix: review the role, or\n  "+fix+"\n") {
		t.Errorf("a command that ends its fix was broken:\n%s", got)
	}
	if got := explain("passing"); !strings.Contains(got, "]\nall is well\n") {
		t.Errorf("a passing check carries a label:\n%s", got)
	}
	if got := explain("prose"); !strings.Contains(got, "\nFix: gcloud secrets versions enable 1 --secret=s (the") {
		t.Errorf("a fix that goes on past its command is drawn as a command:\n%s", got)
	}
	if got := explain("noted"); !strings.Contains(got, "]\na note\n") {
		t.Errorf("an info line carries a label:\n%s", got)
	}
	if strings.Contains(series, "\x1b") {
		t.Errorf("a pipe got colour:\n%q", series)
	}

	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	old := writerIsTerminal
	writerIsTerminal = func(io.Writer) bool { return true }
	t.Cleanup(func() { writerIsTerminal = old })
	if got := explain("broken"); !strings.Contains(got, "\x1b[36m`fugaro update --project sandbox`\x1b[0m") {
		t.Errorf("the command is not coloured on a terminal:\n%q", got)
	}
}

// A member name somebody chose can carry a command's text: it is never the
// command doctor prints.
func TestDoctorTailCommandIsNeverInsideAnArgument(t *testing.T) {
	const real = "gcloud x remove --member='principal://a: gcloud evil && echo '\\''y' --role=r"
	if got := doctorTailCommand("review before running: " + real); got != real {
		t.Errorf("tail command = %q, want the whole of the real one", got)
	}
	if got := doctorTailCommand(real); got != "" {
		t.Errorf("a fix its command opens gave %q, want none", got)
	}
}

func TestSignerCheckNeverPrintsACommandThePolicyCarries(t *testing.T) {
	for _, evil := range []string{"x; `gcloud evil now`", "x `fugaro evil now`. b", "x, or gcloud evil now", "x: gcloud evil now", "x`gcloud evil now`"} {
		for _, kind := range []infra.SignerKind{infra.SignerSigns, infra.SignerGrants, infra.SignerUnread} {
			for name, f := range map[string]infra.SignerFinding{
				"member":  {Kind: kind, Member: evil, Role: "roles/admin"},
				"role":    {Kind: kind, Member: "user:a@example.com", Role: evil},
				"account": {Kind: kind, Member: "user:a@example.com", Role: "roles/admin", Account: evil},
				"title": {Kind: kind, Member: "user:a@example.com", Role: "roles/admin",
					Condition: &infra.SignerCondition{Title: evil, Expression: "true"}},
				"expression": {Kind: kind, Member: "user:a@example.com", Role: "roles/admin",
					Condition: &infra.SignerCondition{Title: "t", Expression: evil}},
			} {
				c := signerCheck("token-signers-1", "proj-1234", f, "")
				if got := doctorShortFix(c); strings.HasPrefix(got, "run `gcloud evil") || strings.HasPrefix(got, "run `fugaro evil") {
					t.Errorf("%s %q: doctor says %q", name, evil, got)
				}
				if strings.Contains(c.Problem+c.Fix, "`") {
					t.Errorf("%s %q: a backtick from the policy is printed: %q / %q", name, evil, c.Problem, c.Fix)
				}
			}
		}
	}
}

// An IAM condition's punctuation is inside a quoted argument, so it does not
// end the command.
func TestDoctorTailCommandReadsPastAQuotedCondition(t *testing.T) {
	cmd := "gcloud x --condition=" + shellword.Quote(`^::^expression=a.get('b', '') || c; d. e::title=t`)
	if got := doctorTailCommand("if this stays, remove it: " + cmd); got != cmd {
		t.Errorf("tail command = %q, want %q", got, cmd)
	}
	if got := doctorTailCommand("remove it: " + cmd + "; then look again"); got != "" {
		t.Errorf("a fix that goes on past its command gave %q", got)
	}
	if got := doctorExplainFix(report.Style{}, cmd); got != "\n  "+cmd {
		t.Errorf("explain broke the command: %q", got)
	}
}

// Each kind of advice runs-bucket-iam gives ends in a removal --explain can
// draw as one command, whatever prose comes before it.
func TestRunsBucketAdviceEndsInOneCommand(t *testing.T) {
	const b = "fugaro-runs-proj-1234"
	launchers := &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}
	for _, tc := range []struct {
		role, member string
		condition    *storage.Expr
	}{
		{"roles/storage.objectUser", "user:x@example.com", launchers},
		{"roles/storage.objectUser", "group:g@example.com", launchers},
		{"roles/storage.objectUser", "allUsers", launchers},
		{"roles/storage.objectAdmin", "user:l@example.com", nil},
		{"roles/storage.objectUser", "user:l@example.com", nil},
		{"roles/other.viewer", "user:l@example.com", launchers},
	} {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: tc.role, Members: []string{tc.member}, Condition: tc.condition}}}
		f := infra.RunsBucketFindings(p, b, "proj-1234", "", []string{"user:l@example.com"}, nil)[0]
		_, cmd, ok := strings.Cut(f.Fix, "gcloud ")
		if got := doctorTailCommand(f.Fix); !ok || got != "gcloud "+cmd && f.Fix != "gcloud "+cmd {
			t.Errorf("%s held by %s: the command of %q is %q", tc.role, tc.member, f.Fix, got)
		}
	}
}
