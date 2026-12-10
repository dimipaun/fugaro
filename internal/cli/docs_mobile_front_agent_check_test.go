package cli

//fugaro:labels unplaced

import (
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Check 1000 — the front agent's turn reaches the person, the "go" starts
// exactly one run, and the run's stored task carries the brief's title — as the
// register writes it (mobile plan Task P5.4.9; the design of record
// docs/mobile/design/front-agent.md §3.1–§3.5).
//
// A check is registered by two things — a row in the summary table and a
// `## Check N:` section at the end — and either half alone is a number a reader
// cannot use: a section without its row is a check nothing points at, and a row
// without its section is a promise of steps that are not written. The
// register-wide backstop that would assert the pairing is deliberately absent,
// so each work's own docs tests carry the assertion for its own numbers; this
// file carries it for 1000.
//
// The number is read from the register rather than assumed: the plan sends
// P5.4.9 to "the first free number at merge", and the register's own rule makes
// that the number free PAST EVERY CLAIM rather than the lowest free number, so
// the section records the reading (the highest written section is 981, and
// 990–999 are docs/release-safety-audit's) and the test pins it.
const check1000Number = "1000"

// check1000Heading is the section's own heading start; check1000AnyRE reads every
// written section's number.
const check1000Heading = "## Check " + check1000Number + ":"

var check1000AnyRE = regexp.MustCompile(`(?m)^## Check ([0-9]+):`)

// check1000Section returns the register's section for the check, from its
// heading to the next top-level heading, so a section written after it does not
// widen what is read.
func check1000Section(t *testing.T, register string) string {
	t.Helper()
	i := strings.Index(register, "\n"+check1000Heading)
	if i < 0 {
		t.Fatalf("%s has no `%s` section: the row above it points at steps that have to be there", liveChecksDoc, check1000Heading)
	}
	rest := register[i+1:]
	if j := strings.Index(rest[1:], "\n## "); j >= 0 {
		rest = rest[:j+1]
	}
	return rest
}

// TestDocsCheck1000IsRegistered: the check has both halves of its registration,
// both say it has not been run and that no agent runs any step of it, and both
// name the tail this check is the front agent's. A row or a section that read as
// a pass would be a live claim nobody made — the check is a person's, and no
// step of it has been run — and the register's own marker for an owner-run check
// is on both halves. This test run against a register that has neither half is
// the red step's first failure.
func TestDocsCheck1000IsRegistered(t *testing.T) {
	register := readDoc(t, liveChecksDoc)

	// The row is a row of the summary table, not a paragraph that reads like
	// one: the register's summary is a single table, so the line above it is a
	// row too. A blank line before it ends the table, and the row then renders
	// as a headerless paragraph no reader can place — which the raw-text match
	// below cannot see.
	lines := strings.Split(register, "\n")
	for i, l := range lines {
		if !strings.HasPrefix(l, "| "+check1000Number+" |") {
			continue
		}
		if i == 0 || !strings.HasPrefix(lines[i-1], "| ") {
			t.Errorf("%s: the line above the | %s | row is not a table row: a blank line there ends the summary table and the row renders as a headerless paragraph", liveChecksDoc, check1000Number)
		}
		break
	}

	row := strings.ToLower(flattenDoc(registerRow(t, register, check1000Number)))
	for _, want := range []string{
		// The register's own marker for an owner-run check that has not been
		// run: a row that lost either half reads as something an agent did.
		"**user-run, not run.**",
		"no agent runs any step of it",
		// The installation and the session this check must never touch.
		"never `belong`",
		// The task that wrote it and the design it proves.
		"p5.4.9",
		"mobile/implementation-plan.md",
		"mobile/design/front-agent.md",
		// The endpoint the check needs, which is what makes it owner-run.
		"fugaro mailbox",
		"front agent",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("%s: the | %s | row lacks %q: the row is the check's registration and where a reader finds what it is", liveChecksDoc, check1000Number, want)
		}
	}

	section := strings.ToLower(flattenDoc(check1000Section(t, register)))
	for _, want := range []string{
		"**user-run, not run: no agent runs any step of it.**",
		"never `belong`",
		"p5.4.9",
		"mobile/design/front-agent.md",
		// The surface the check drives, named so a reader knows what to start.
		"fugaro mailbox",
		// The guard's own refusals, by name.
		"coding agent",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("%s: the Check %s section lacks %q: the check is owner-run and has not been run, and a section that leaves either half out reads as something an agent did", liveChecksDoc, check1000Number, want)
		}
	}
}

// TestDocsCheck1000StatesWhatItProves: the plan's Verification names the three
// facts the section must state — the front agent's turn reaching the user, the
// "go" starting exactly one run, and the run's stored task carrying the brief's
// `# Task:` title. A section without them is the plan's second red step: delete
// the "what it proves" list and this pin fails on the claim it was written to
// hold.
func TestDocsCheck1000StatesWhatItProves(t *testing.T) {
	section := strings.ToLower(flattenDoc(check1000Section(t, readDoc(t, liveChecksDoc))))
	for _, want := range []string{
		// 1 — the turn reaches the person.
		"the front agent's turn reaches the user",
		"on the phone's screen",
		// 2 — the go starts exactly one run.
		"the \"go\" starts exactly one run",
		"exactly one",
		"a repeated \"go\" starts none",
		// 3 — the run's stored task carries the brief's title.
		"the run's stored task carries the brief's `# task:` title",
		"# task:",
		// Why each needs the run: no offline test settles them.
		"a real phone, a real model session and a real run",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("%s: the Check %s section does not say %q: the section names what the check proves, and the three facts are the whole of why it is written", liveChecksDoc, check1000Number, want)
		}
	}
}

// TestDocsCheck1000NumberIsFreeAtMerge: the number is a claim taken under the
// register's own rule — the number free PAST EVERY CLAIM at the merge — and the
// section is where the reading is written. A row or a section for a number the
// register already carries is what the red step asks for: write one and the two
// counts below fail.
func TestDocsCheck1000NumberIsFreeAtMerge(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	if got := strings.Count(register, "\n"+check1000Heading); got != 1 {
		t.Fatalf("%s carries %d `%s` sections, want exactly one: a check's number is one section and one row", liveChecksDoc, got, check1000Heading)
	}
	if got := strings.Count(register, "\n| "+check1000Number+" |"); got != 1 {
		t.Fatalf("%s carries %d `| %s |` rows, want exactly one: a check's number is one section and one row", liveChecksDoc, got, check1000Number)
	}

	// The section is appended where the register's written sections end rather
	// than inserted among older ones, and its number is above every other
	// written section's — which is what "past every claim" means for the
	// register's own baseline.
	at := strings.Index(register, "\n"+check1000Heading)
	var highest int
	for _, m := range check1000AnyRE.FindAllStringSubmatch(register[:at], -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s: heading %q does not carry a number", liveChecksDoc, m[0])
		}
		if n > highest {
			highest = n
		}
	}
	if highest >= 1000 {
		t.Errorf("%s: the section for %s is not the highest written one (highest below it is %d): a check above the highest written section is appended, and its number is the free one at its merge", liveChecksDoc, check1000Number, highest)
	}

	// The section records the reading that fixed the number: the highest written
	// section, and the block that pushed the claim past it. A section that named
	// the number without the reading would leave a later reader unable to check
	// it was free.
	flat := strings.ToLower(flattenDoc(check1000Section(t, register)))
	for _, want := range []string{
		"the number this section takes",
		"past every claim",
		"not the lowest free number",
		// The highest written section, and the block above it that is the claim
		// the number is past.
		"981",
		"990 to 999",
		"release-safety-audit",
		"a **claim, settled at this merge**",
		// The plan's Question 6: the number is read rather than assumed, and
		// 110 — named by the voice work and by PR #632 — is not settled here.
		"110 is not settled here",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s: the Check %s section's own reading of its number does not say %q: the number is a claim settled at this merge, and the section is where that is recorded", liveChecksDoc, check1000Number, want)
		}
	}
}

// TestDocsCheck1000IsNotClaimedAsRun: the register's own rule for a check nobody
// has run, applied to this one — the words that would read as a result are the
// ones that must not be here. The check is the owner's, and the whole of its
// registration says so.
func TestDocsCheck1000IsNotClaimedAsRun(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	row := registerRow(t, register, check1000Number)
	for _, banned := range []string{"PASSED", "PASS on", "RAN on", "was run on"} {
		if strings.Contains(row, banned) {
			t.Errorf("Check %s's row says %q: nobody has run the check, and a row that reads as a result is a claim its owner never made", check1000Number, banned)
		}
	}
	flat := strings.ToLower(flattenDoc(check1000Section(t, register)))
	for _, banned := range []string{"passed", "was run", "ran on"} {
		if strings.Contains(flat, banned) {
			t.Errorf("Check %s's section says %q: the check has not been run, and the section is the plan for the run, not the run", check1000Number, banned)
		}
	}
}
