package cli

//fugaro:labels doctor

import (
	"regexp"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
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
	"answer it: `fugaro orchestrator patch -f -`",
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
		doctorProseFixes[3]: "gcloud projects remove-iam-policy-binding proj-1234 --member=user:a@example.com --role=roles/admin",
		doctorProseFixes[4]: "fugaro orchestrator patch -f -",
		"/home/u/.local/state/fugaro/orchestrator.log is where the daemon writes what it says, and `fugaro orchestrator install` loads the unit again": "fugaro orchestrator install",
		"the daily image check rebuilds it; to do it now: fugaro image build go":                                                                       "fugaro image build go",
		"run `fugaro secrets set NAME`": "",
		"review the role, or gcloud storage buckets remove-iam-policy-binding gs://b --member=user:a@example.com --role=roles/x": "gcloud storage buckets remove-iam-policy-binding gs://b --member=user:a@example.com --role=roles/x",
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
		doctorCheck{ID: "orchestrator-breaker", Severity: "warning", Problem: "a breaker question has held the orchestrator for 3 hours", Fix: breakerFix},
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
		"  token-signers-1: run `gcloud projects remove-iam-policy-binding proj-1234 --member=user:a@example.com --role=roles/admin`\n",
		"  token-signers-2: run `fugaro doctor --explain token-signers-2`\n",
		"  fix: run `fugaro orchestrator patch -f -`\n",
		"  fix: run `fugaro orchestrator install`\n",
		"· 1 other check, nothing to change; 2 notes in --all\n",
		"To do\n" +
			"  1. run `fugaro doctor --explain token-signers`\n" +
			"  2. run `fugaro doctor --explain token-signers-managed`\n" +
			"  3. run `fugaro orchestrator patch -f -`\n" +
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

// TestDoctorIdentityCarriesTheOneJobsCommand: a value only the check knows (the
// job) is carried by the check, so the fix line is the command with it filled.
func TestDoctorIdentityCarriesTheOneJobsCommand(t *testing.T) {
	c := doctorCheck{ID: "orchestrator-identity", Severity: "warning", Problem: "the account cannot start a run",
		Fix:        doctorProseFixes[1],
		fixCommand: "gcloud run jobs add-iam-policy-binding fugaro-app --region us-east5 --member serviceAccount:orch@proj-1234.iam.gserviceaccount.com --role projects/proj-1234/roles/fugaroJobRunner"}
	got := doctorDefaultOutput(t, []doctorCheck{c})
	if !strings.Contains(got, "  fix: run `"+c.fixCommand+"`\n") || !strings.Contains(got, "  1. run `"+c.fixCommand+"`\n") {
		t.Errorf("the check's own command is not the fix and the To do:\n%s", got)
	}
}
