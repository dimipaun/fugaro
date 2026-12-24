package cli

//fugaro:labels doctor

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/infra"
	storage "google.golang.org/api/storage/v1"
)

// doctorFixLineRe is the one shape a fix line or a To do item has: one command.
var doctorFixLineRe = regexp.MustCompile("^run `([^`]+)`$")

// doctorFixLineFault says what is wrong with a fix line's text (or a To do
// item), or "" when it is one runnable command and nothing else.
func doctorFixLineFault(text string) string {
	text = strings.TrimPrefix(text, doctorUpdateUnfixed)
	if text == cliBelowRequiredFix {
		return ""
	}
	if n := utf8.RuneCountInString(text); n > 140 {
		if m := doctorFixLineRe.FindStringSubmatch(text); m == nil || n-utf8.RuneCountInString(m[1]) > 140 {
			return "is over 140 characters outside its command"
		}
	}
	m := doctorFixLineRe.FindStringSubmatch(text)
	if m == nil {
		return "is not one command"
	}
	cmd := m[1]
	for _, bad := range []string{"docs/", "§", "section ", "; ", " && ", " then "} {
		if strings.Contains(cmd, bad) {
			return "carries " + bad
		}
	}
	if doctorPlaceholder.MatchString(cmd) {
		return "carries a placeholder"
	}
	return ""
}

// doctorScreenCommands are the fix lines, the series' instance lines and the To
// do items of a default screen, each as the text after its label.
func doctorScreenCommands(screen string) (fixes, todo []string) {
	inTodo := false
	for _, l := range strings.Split(screen, "\n") {
		switch {
		case l == "To do":
			inTodo = true
		case inTodo && strings.HasPrefix(l, "  "):
			_, item, _ := strings.Cut(strings.TrimSpace(l), ". ")
			todo = append(todo, item)
		case inTodo:
			inTodo = false
		case strings.HasPrefix(l, "  fix: "):
			fixes = append(fixes, strings.TrimPrefix(l, "  fix: "))
		}
	}
	return fixes, todo
}

// doctorProseFixes are the kinds of Fix text the checks write: prose with a
// design path in it, a command with a hole, two commands, and one command.
var doctorProseFixes = []string{
	"the same-project layout is the owner's choice (docs/m9-budget-and-dashboard/spec.md §6.0, section 4.3), and removing either binding stops the managed replacement `fugaro update` runs",
	"fugaro update does not grant it: gcloud run jobs add-iam-policy-binding <job> --region us-east5 --member serviceAccount:orch@example.iam.gserviceaccount.com; then review the bindings above",
	"run fugaro update, which moves the grant; if the row outlives it, remove it: gcloud iam service-accounts remove-iam-policy-binding signer@example.iam.gserviceaccount.com --member=user:a@example.com --role=roles/x",
	"review before running: gcloud projects remove-iam-policy-binding proj-1234 --member=user:a@example.com --role=roles/admin",
	"answer it: `fugaro orchestrator answer q-1234`",
}

// TestEveryDoctorFixLineIsOneCommand: whatever a check's own Fix says, every
// finding the census knows prints at most one runnable command on its fix line
// and in the To do list, never the check's prose, a design path or a hole.
func TestEveryDoctorFixLineIsOneCommand(t *testing.T) {
	ids, prefixes, _ := doctorCensus(t)
	var all []string
	for id := range ids {
		all = append(all, id)
	}
	for p := range prefixes {
		all = append(all, p+"1", p+"2")
	}
	sort.Strings(all)
	for _, sev := range []string{"warning", ""} {
		for _, fix := range doctorProseFixes {
			var checks []doctorCheck
			for _, id := range all {
				checks = append(checks, doctorCheck{ID: id, Severity: sev, Problem: "a finding", Fix: fix})
			}
			screen := doctorDefaultOutput(t, checks)
			fixes, todo := doctorScreenCommands(screen)
			if len(todo) == 0 {
				t.Fatalf("no To do list on the screen:\n%s", screen)
			}
			for _, f := range fixes {
				if why := doctorFixLineFault(f); why != "" {
					t.Errorf("Fix %.40q: a fix line %s: %q", fix, why, f)
				}
			}
			for _, item := range todo {
				if strings.HasPrefix(item, "decide ") {
					continue
				}
				if why := doctorFixLineFault(item); why != "" {
					t.Errorf("Fix %.40q: a To do item %s: %q", fix, why, item)
				}
			}
			for _, l := range strings.Split(screen, "\n") {
				if strings.HasPrefix(l, "  ") && strings.Contains(l, ": ") && !strings.HasPrefix(l, "  fix: ") && !strings.Contains(l, "--explain") {
					if _, cmd, _ := strings.Cut(strings.TrimSpace(l), ": "); doctorFixLineRe.MatchString(cmd) {
						if why := doctorFixLineFault(cmd); why != "" {
							t.Errorf("Fix %.40q: an instance line %s: %q", fix, why, l)
						}
					}
				}
			}
		}
	}
}

// TestDoctorOwnCommandIsTheOneCommand: the command a finding takes from its own
// Fix is printed only when that Fix names exactly one, with no hole in it.
func TestDoctorOwnCommandIsTheOneCommand(t *testing.T) {
	withSelfCommand(t, "fugaro")
	for fix, want := range map[string]string{
		// A command the prose only mentions is still one: this is why an ID
		// takes its command from its Fix only when doctorOwnCommandIDs lists it.
		doctorProseFixes[0]: "fugaro update",
		doctorProseFixes[1]: "",
		doctorProseFixes[2]: "",
		doctorProseFixes[3]: "",
		doctorProseFixes[4]: "fugaro orchestrator answer q-1234",
		"/home/u/.local/state/fugaro/orchestrator.log is where the daemon writes what it says, and `fugaro orchestrator install` loads the unit again": "fugaro orchestrator install",
		"the daily image check rebuilds it; to do it now, run `fugaro image build go`":                                                                 "fugaro image build go",
		"fugaro image build go smokes the reference the entry names now":                                                                               "",
		"to review the signer's policy: gcloud iam service-accounts get-iam-policy s@p.iam.gserviceaccount.com --project p":                            "gcloud iam service-accounts get-iam-policy s@p.iam.gserviceaccount.com --project p",
		"run `fugaro secrets set NAME`": "",
		"review the role, or gcloud storage buckets remove-iam-policy-binding gs://b --member=user:a@example.com --role=roles/x": "",
	} {
		got := doctorOneCommand(fix)
		if doctorRun(got) == "" {
			got = ""
		}
		if got != want {
			t.Errorf("doctorOneCommand(%.60q) = %q, want %q", fix, got, want)
		}
	}
}

func TestDoctorManagedRowTakesNoCommandFromItsProse(t *testing.T) {
	if doctorOwnCommand("token-signers-managed") {
		t.Error("token-signers-managed takes its command from prose that only mentions `fugaro update`")
	}
	if !doctorOwnCommand("token-signers-3") {
		t.Error("a numbered signer does not take its own command")
	}
}

func withSelfCommand(t *testing.T, name string) {
	t.Helper()
	old := selfCommand
	selfCommand = func() string { return name }
	t.Cleanup(func() { selfCommand = old })
}

// TestDoctorOwnerScreenOf044: the owner's 0.44.0 screen. Each finding prints
// its one command or none, the To do list is commands (or the --explain that
// prints a finding with none), and no pointer line is left at the end.
func TestDoctorOwnerScreenOf044(t *testing.T) {
	withSelfCommand(t, "fugaro")
	signers := []doctorCheck{
		{ID: "token-signers-1", Severity: "warning", Problem: "user:a@example.com holds roles/admin on proj-1234",
			Fix: "review before running: gcloud projects remove-iam-policy-binding proj-1234 --member=user:a@example.com --role=roles/admin"},
		{ID: "token-signers-2", Severity: "warning", Problem: "user:b@example.com holds the minter role on the signer",
			Fix: "run fugaro update, which moves the grant once the credentials service answers; if the row outlives it, remove it: gcloud iam service-accounts remove-iam-policy-binding signer@proj-1234.iam.gserviceaccount.com --project proj-1234 --member=user:b@example.com --role=projects/proj-1234/roles/fugaroTokenMinter"},
	}
	checks := append(signers,
		doctorCheck{ID: "token-signers-managed", Severity: "warning", Problem: "the managed deployer can sign here",
			Fix: doctorProseFixes[0]},
		doctorCheck{ID: "orchestrator-breaker", Severity: "warning", Problem: "a breaker question has held the orchestrator for 3 hours", Fix: breakerFix("q-1234")},
		doctorCheck{ID: "orchestrator-daemon", Severity: "warning", ownFix: true, Problem: "the login unit is loaded but its daemon is not running",
			Fix: "/home/u/Library/Logs/fugaro/orchestrator.log is where the daemon writes what it says, and `fugaro orchestrator install` loads the unit again"},
		doctorCheck{ID: "orchestrator-identity", Severity: "warning", Problem: "orch@proj-1234.iam.gserviceaccount.com does not hold the table",
			Fix: doctorProseFixes[1]},
		doctorCheck{ID: "pools-legacy-open", Severity: "warning", Problem: "pool p has no owner",
			Fix: "ask a project admin to name each one an owner in the published policy (pools.<name>.owner, and the people it may be served to as pools.<name>.allowed_users)"},
		doctorCheck{ID: "reviews-due-old", Severity: "info", Problem: "the newest review report is old",
			Fix: "keep the cadence with `fugaro runs digest --period day`, or see what is due with `fugaro runs digest --due`"},
		doctorCheck{ID: "runs-bucket-iam-1", Severity: "info", Problem: "a grant the sweep cannot place"},
		doctorCheck{ID: "plugin-settings-1", Severity: "info", Problem: "the wiring runs a command Fugaro does not bless"},
		doctorCheck{ID: "gcp-auth", OK: true},
	)
	got := doctorDefaultOutput(t, checks)
	for _, want := range []string{
		"  fix: run `fugaro orchestrator answer q-1234`\n",
		"  fix: run `fugaro orchestrator install`\n",
		"  1 check ok; 2 findings in --all\n",
		"To do\n" +
			"  1. run `fugaro doctor --explain token-signers`\n" +
			"  2. run `fugaro doctor --explain token-signers-managed`\n" +
			"  3. run `fugaro orchestrator answer q-1234`\n" +
			"  4. run `fugaro orchestrator install`\n" +
			"  5. run `fugaro doctor --explain orchestrator-identity`\n" +
			"  6. run `fugaro doctor --explain pools-legacy-open`\n" +
			"  7. decide reviews-due-old\n",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the screen lacks %q:\n%s", want, got)
		}
	}
	for _, unwanted := range []string{
		"security findings:", "more findings:", "`fugaro doctor --security`", "`fugaro doctor --all`",
		"run the command under", "findings above", "the choice is the owner's", "§", "<job>", "pools.<name>",
		"remove-iam-policy-binding",
	} {
		if strings.Contains(got, unwanted) {
			t.Errorf("the screen still carries %q:\n%s", unwanted, got)
		}
	}
	// Under the managed row, the identity row and the pools row: no fix line.
	lines := strings.Split(got, "\n")
	for i, l := range lines {
		for _, id := range []string{"token-signers-managed", "orchestrator-identity", "pools-legacy-open"} {
			if strings.HasPrefix(l, "! "+id+"  ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "  fix:") {
				t.Errorf("%s prints a fix line with no one command to give: %q", id, lines[i+1])
			}
		}
	}
}

// doctorIsRealCommand reports whether an extracted command is a command and
// not the prose around one: a known head, and no clause of a sentence.
func doctorIsRealCommand(cmd string) bool {
	head, _, _ := strings.Cut(cmd, " ")
	if head != "fugaro" && head != "gcloud" && head != "brew" {
		return false
	}
	for _, prose := range []string{", ", " the ", " it ", " which ", " to ", " once", " now"} {
		if strings.Contains(cmd, prose) {
			return false
		}
	}
	return true
}

// TestDoctorOwnCommandsOfRealChecks: the Fix text the listed checks really
// write, built by their own constructors, gives a real command or none, and
// never a removal to paste.
func TestDoctorOwnCommandsOfRealChecks(t *testing.T) {
	withSelfCommand(t, "fugaro")
	var checks []doctorCheck
	for i, f := range []infra.SignerFinding{
		{Kind: infra.SignerSigns, Member: "user:a@example.com", Role: "roles/admin"},
		{Kind: infra.SignerGrants, Member: "user:a@example.com", Role: "roles/iam.securityAdmin", Account: "signer@proj-1234.iam.gserviceaccount.com"},
		{Kind: infra.SignerSigns, OldMinter: true, Member: "user:b@example.com", Role: "projects/proj-1234/roles/fugaroTokenMinter", Account: "signer@proj-1234.iam.gserviceaccount.com"},
		{Kind: infra.SignerSigns, OldMinter: true, Member: "group:ops@example.com", Role: "projects/proj-1234/roles/fugaroTokenMinter", Account: "signer@proj-1234.iam.gserviceaccount.com"},
		{Kind: infra.SignerUnread, Account: "signer@proj-1234.iam.gserviceaccount.com", Err: "denied"},
		{Kind: infra.SignerUnread, Member: "user:c@example.com", Role: "roles/custom", Err: "denied"},
	} {
		checks = append(checks, signerCheck(fmt.Sprintf("token-signers-%d", i+1), "proj-1234", f, ""))
	}
	writer := &storage.Policy{Bindings: []*storage.PolicyBindings{
		{Role: "roles/storage.objectAdmin", Members: []string{"user:x@example.com", "allUsers"}},
	}}
	checks = append(checks, findingChecks(infra.RunsBucketFindings(writer, "fugaro-runs-proj-1234", "proj-1234", "", nil, nil))...)
	checks = append(checks, findingChecks(infra.RunsBucketFindings(writer, "fugaro-runs-proj-1234", "proj-1234", "", []string{"user:l@example.com"}, []string{"user:o@example.com"}))...)
	checks = append(checks, tokenGrantChecks(infra.JobTokenGrantFindings(&storage.Policy{}, "fugaro-runs-proj-1234", "proj-1234"))...)
	warnRoot, infoRoot := t.TempDir(), t.TempDir()
	reviewsWrite(t, warnRoot, "2026-W43", "2026-11-01")
	reviewsWrite(t, infoRoot, "2026-10-23")
	checks = append(checks,
		reviewsMiss(t, warnRoot, "2026-11-02"),
		reviewsMiss(t, infoRoot, "2026-10-30"),
		doctorCheck{ID: runIndexIncompleteCheckID, Fix: runIndexFix},
		doctorCheck{ID: "orchestrator-breaker", Fix: breakerFix("q-1234")},
	)
	extracted := 0
	for _, c := range checks {
		if !doctorOwnCommand(c.ID) || c.Fix == "" {
			continue
		}
		cmd := doctorOneCommand(c.Fix)
		line := doctorRun(cmd)
		if line == "" {
			continue
		}
		extracted++
		if !doctorIsRealCommand(cmd) {
			t.Errorf("%s: %q is not a command, from the Fix %q", c.ID, cmd, c.Fix)
		}
		if why := doctorFixLineFault(line); why != "" {
			t.Errorf("%s: the fix line %s: %q", c.ID, why, line)
		}
	}
	if extracted == 0 {
		t.Fatal("no listed check gave a command: the test reads no real Fix")
	}
}

// TestDoctorNeverOffersARemoval: token-signers-1's removal of roles/admin is
// not a fix line and not a To do item; the To do sends the reader to --explain.
func TestDoctorNeverOffersARemoval(t *testing.T) {
	withSelfCommand(t, "fugaro")
	c := signerCheck("token-signers-1", "proj-1234", infra.SignerFinding{Kind: infra.SignerSigns, Member: "user:a@example.com", Role: "roles/admin"}, "")
	got := doctorDefaultOutput(t, []doctorCheck{c})
	if strings.Contains(got, "remove-iam-policy-binding") || !strings.Contains(got, "Next: run `fugaro doctor --explain token-signers") {
		t.Errorf("the removal is offered on the screen, or the To do does not explain it:\n%s", got)
	}
}
