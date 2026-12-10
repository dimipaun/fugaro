package cli

//fugaro:labels unplaced

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// Check 340 — the prefix-limited listing grant, R12's gate — as the register
// writes it.
//
// The number is the periodic-reviews work's
// (docs/periodic-reviews/implementation-plan.md §P8 claims 340–342 and
// reserves 344–349; 343 is the same plan's R9, claimed by the designation
// design of 2026-11-17), and the register is another work stream's file: this is
// the task that implements the check writing its own row and section, which is
// the register's rule for a work that reserved none.
//
// A check is registered by two things — a row in the summary table and a
// `## Check N:` section below it — and either half alone is a number a reader
// cannot use. The backstop that would assert the pairing register-wide
// (`TestChecklistChecksAreGuarded`) is deliberately absent, so each work's own
// docs tests carry the assertion for its own numbers; this file carries it for
// 340.
//
// The check is also the reason this work ships a script rather than a list of
// steps: it creates an account, grants bucket IAM and writes objects, so the
// owner's work has to be one command with its own teardown. What is pinned here
// is that the register says so and names that command, and that the script and
// its test are really there — a row pointing at a file nobody wrote is a
// promise, and a section telling the owner to run one is what CONTRIBUTING.md
// now requires of a new owner-run check — the ones already in the register keep
// the shape their sections have until the work that touches them converts
// them.
//
// Check 343's own pin lives in this file rather than one of its own: the two
// checks are the same work's, and a second `internal/cli/docs_*_test.go` file
// moves the census row `docs/rigor-modes/reconciliation.md` keeps of how many
// folders ship a pin — a figure eight tests hold to the tree — for no reading
// of the register that this file cannot carry.
const check340Number = "340"

// check340Sections is the register's own register of written sections, read as
// the numbers they carry.
var check340NumberRE = regexp.MustCompile(`(?m)^## Check ([0-9]+)`)

// check340Section returns Check 340's section, bounded by the next `## `
// heading so that a check written after it does not widen what is read.
func check340Section(t *testing.T, register string) string {
	t.Helper()
	i := strings.Index(register, "\n## Check "+check340Number+":")
	if i < 0 {
		t.Fatalf("%s has no `## Check %s:` section: the row above it points at steps that have to be there", liveChecksDoc, check340Number)
	}
	section := register[i+1:]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	return section
}

// check340Row returns Check 340's summary row, or "" when the table has none.
func check340Row(register string) string {
	re := regexp.MustCompile(`(?m)^\|\s*` + check340Number + `\s*\|.*$`)
	return re.FindString(register)
}

// TestDocsCheck340IsRegistered: the check has both halves of its registration,
// the row records the run that answered it, and the section names the ONE
// command the owner runs. A check this one is owner-run: a pass belongs in the
// row only off the run that produced it — the fourth run, held by
// TestDocsCheck340RecordsTheFourthRun — and a section that listed steps instead
// of a script would be the hand work the owner's standing rule of 2026-11-07
// exists to remove.
func TestDocsCheck340IsRegistered(t *testing.T) {
	register := readDoc(t, liveChecksDoc)

	row := check340Row(register)
	if row == "" {
		t.Fatalf("%s's register has no `| %s |` row: Check %s is written below it, and the table is where a reader finds it", liveChecksDoc, check340Number, check340Number)
	}
	if !strings.Contains(row, "USER-RUN, PASS (2026-11-13).") {
		t.Errorf("Check %s's row does not read `USER-RUN, PASS (2026-11-13).`: the fourth run of 2026-11-13 held every criterion with a clean Restore, and the row is where a reader takes that from", check340Number)
	}

	section := check340Section(t, register)
	// Flattened and folded, because the register's prose wraps: a pin that
	// missed a phrase across a line break would be a pin on the line breaks.
	flat := strings.ToLower(flattenDoc(section))
	for _, want := range []string{
		"**pass, 2026-11-13.**",
		// The register's own rule for an owner-run check: no agent runs any
		// step of it, and the text has to say so.
		"no agent runs any step of it",
		// The one command, and the two arguments it takes. The check refuses
		// without either, so a section that printed a bare script name would be
		// a command that stops on its own guard.
		"bash scripts/live-checks/check340.sh --project <project> --bucket <sandbox bucket>",
		// What it is for, and what happens on the reading that stops the plan.
		"list-prefix",
		"r12",
		"e4",
		// Exit 1 is two readings, and the section has to say so: a teardown
		// that could not confirm what it deleted exits 1 beside a PASSing
		// list-prefix row, and a reader who takes every exit 1 for E4 stops
		// R12's Terraform on a run that answered the question it was run for.
		"or every criterion held and the restore could not confirm what it deleted",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("Check %s's section does not say %q: the section is where the owner reads what the check settles and how to run it, and a pin that has moved is a section that stopped saying it", check340Number, want)
		}
	}

	// The script and its test are really there: the section names a command, and
	// a command naming a file nobody wrote is a promise rather than a check.
	for _, path := range []string{"scripts/live-checks/check340.sh", "scripts/live-checks/check340_test.sh"} {
		if _, err := os.Stat("../../" + path); err != nil {
			t.Errorf("%s is named by Check %s and does not exist: %v", path, check340Number, err)
		}
	}

	// Who wrote it, cited as the plan cites it. §P8 names the number and says the
	// task that implements each check writes its row and its section; it defines
	// no task id for this one, so a section naming one would point a reader at a
	// task that exists nowhere.
	if !strings.Contains(flat, "the task that implemented check "+check340Number) {
		t.Errorf("Check %s's section does not say who wrote it (the task that implemented Check %s): the register's rule is that the task which implements a check writes its row and its section, and a section that leaves that out reads as the register's own work", check340Number, check340Number)
	}
	if strings.Contains(section, "**CK340**") {
		t.Errorf("Check %s's section cites a task id (`**CK340**`) that docs/periodic-reviews/implementation-plan.md does not define: the plan's §P8 allocates the number and no task, and a citation a reader cannot look up is worse than none", check340Number)
	}
}

// TestDocsCheck340RecordsTheFirstRun: the check has been run once and the run
// settled nothing, and the register has to say so in both halves — a row or a
// section that reads "NOT RUN" with no account of the attempt beside it is a
// record a reader has to take on trust, and one that reads "NOT RUN" while the
// attempt is nowhere is how the same run gets made twice for the same
// non-answer. What the first run measured and what it did not is pinned, because
// a section that says only "it aborted" leaves the next reader unable to tell
// whether the fallback was reached. And no PASS for `list-prefix` may be
// recorded: an aborted run is not a reading about the attribute, and the whole
// point of the row above is that this check has not answered.
func TestDocsCheck340RecordsTheFirstRun(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	section := flattenDoc(check340Section(t, register))
	for _, want := range []string{
		// The date, the exit, and what exit 2 means here.
		"2026-11-07",
		"First run: 2026-11-07, exit `2`",
		"it settled nothing about the attribute",
		"aborted",
		// What the run did measure, and what it did not: the fallback was never
		// reached, and the reports/ listing is the failure that stopped it.
		"full-path form was never reached",
		"the `reports/` listing **failed**",
		// The two faults the run's own block had, and the fixes, so a reader of
		// the first run's paste-back knows what to expect from the next one.
		"service-account impersonation",
		"denied on resource (or it may not exist)",
		"service-accounts list",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the first run ended exit 2 and the register is where what it did and did not measure is recorded", check340Number, want)
		}
	}
	// The row is where a reader looks first, and it has to carry the attempt
	// beside the pass: the pass belongs to the fourth run, and a reader who
	// stopped at the table has to be able to tell which run settled the check
	// from which one settled nothing.
	row := check340Row(register)
	if !strings.Contains(row, "2026-11-07") || !strings.Contains(row, "exit `2`") {
		t.Errorf("Check %s's row does not record the 2026-11-07 attempt and its exit 2: the row and the section are one registration, and a reader who stops at the table has to see that the one attempt settled nothing", check340Number)
	}
	// What this run left behind is an attempt and not an answer: the section
	// has to say the PASS came later, or its block reads as the block that
	// answered R12's question.
	if !strings.Contains(section, "Four runs have been made and the fourth is the answer") {
		t.Errorf("Check %s's section does not tie the PASS to the fourth run: the first run ended exit 2 and measured nothing about the attribute, so a section that let its block be read as the answer would hand R12 a string nobody measured", check340Number)
	}
}

// TestDocsCheck340RecordsTheSecondRun: the check has now been run TWICE, both
// times on 2026-11-07 and both times exit 2, and the second run has to be
// recorded beside the first. It matters because it is the run that lost the
// fallback: the relative form measured five of its rows (four PASSing, the
// `reports/` listing FAILing with the binding read back as present), a `tokens/`
// listing refused with a denial naming `storage.objects.get` was read as "a call
// that did not answer" and stopped the run, and the full-path form — the only
// one left that could answer the attribute — was never tried. A section that
// recorded only the first attempt would leave the next reader with a fix that
// has since been run once more and still answered nothing; and the row has to
// carry both attempts, because the row is where a reader stops.
func TestDocsCheck340RecordsTheSecondRun(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	section := flattenDoc(check340Section(t, register))
	for _, want := range []string{
		// The second attempt, its exit, and the standing statement that the
		// attribute is still unanswered.
		"Second run: 2026-11-07, exit `2`",
		"no `PASS` was recorded for `list-prefix` anywhere here off it",
		// What the relative form measured, and the reading that separates a
		// clause which does not match from a grant that never landed: the
		// policy named the binding.
		"found the binding present",
		// The refusal that stopped it, and that it was left unclassified.
		"unclassified",
		"`storage.objects.get`",
		"the **full-path form was never reached**",
		// The three fixes this task made, so a reader of the second run's
		// paste-back knows what the next run will do differently.
		"either permission is a refusal",
		// The other half of the widened refusal rule, and the half the second
		// run's own reading forced: the two guarded listings are asked with a
		// WILDCARD so the List request is the one that goes out, and a denial
		// naming only the object permission says it did not — so the row is NOT
		// OBSERVED rather than a criterion that held, it FAILS the form, and the
		// run ends exit 2 with no string for R12's builder rather than exit 0
		// with the guard unmeasured. A section that stopped at "either
		// permission is a refusal" would have the owner read the two listing
		// rows as readings about the listing clause whatever the clause allows.
		"recorded as **NOT OBSERVED**",
		"neither a criterion that held nor one that failed",
		"it **FAILS the check**",
		"/tokens/*",
		// The third reading of the row that matters, and the one no string comes
		// with: a run whose readable criteria held is still not an answer while
		// the guard is unread.
		"**`list-prefix: INFO — not settled`**",
		// What that revision did about the forms, and where it stands now: it read
		// both, and the third run below retired the second one. A section that
		// stopped at "the fixes" would have the owner look for a full-path form
		// this check no longer reads.
		"**both** candidate forms to the end of their criteria",
		"**and both of those are history now**",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the check has been run twice and the second run is where the fallback was lost, so the register has to carry it", check340Number, want)
		}
	}
	// A missing bucket is a stop of its own, and the row and the stop have to
	// say how to make one: the script grants IAM on a bucket and writes into
	// it, so the bucket is the owner's to create.
	for _, want := range []string{
		"gcloud storage buckets create",
		"--location=us-central1 --uniform-bucket-level-access",
		"never creates the bucket",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: a bucket that is not there stops the run, and a stop that does not name the create command leaves the owner with a check that will not start", check340Number, want)
		}
	}
	// The row is where a reader stops, so it carries every run.
	if row := check340Row(register); !strings.Contains(row, "Four runs have been made") {
		t.Errorf("Check %s's row does not record all four runs: the row and the section are one registration, and a reader who stops at the table has to see that the check has been run four times, twice aborting, once failing on the bare reports/ prefix and once passing", check340Number)
	}
}

// TestDocsCheck340RecordsTheThirdRun: the third run is the one that read the
// probe, and it is the reading the current script is built on — so the register
// has to carry it, and the two things it settled have to survive a later edit.
// It settled the attribute's VALUE FORM, which is what R12's builder waits for:
// the relative form listed what the job lists, and the full-path form listed
// nothing at all, which retires the second candidate rather than leaving it as
// an open question. And it read the bare `reports/` prefix as REFUSED while the
// bucket policy named the reports binding, which is why the revision after it
// reads the four prefixes the job actually lists and asks the bare prefix as a
// DIAGNOSTIC that gates nothing: a check that kept gating on a listing the job
// never makes would fail R12 on a request nobody sends. The row stayed NOT RUN
// until that revision had itself been run, and the section has to say so in as
// many words — a reader who took the settled form for a settled check would
// have handed R12 its string off a script nobody had run, which is what the
// fourth run (TestDocsCheck340RecordsTheFourthRun) then supplied.
func TestDocsCheck340RecordsTheThirdRun(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	raw := check340Section(t, register)
	section := flattenDoc(raw)
	for _, want := range []string{
		// The run, its exit, and that it is the first reading of the probe.
		"Third run: 2026-11-13, exit `1`",
		"the first run that really read the probe",
		// What the relative form measured, including the refusal that failed the
		// criterion on a prefix the job does not list.
		"`runs/<slug>/` and `reports/<slug>/`",
		"the **bare `reports/`**",
		"REFUSED with a denial naming `storage.objects.list`",
		// The reading that settles the value form — every listing refused under
		// the other candidate — and the answer R12's builder takes from it.
		"**every listing was refused**",
		"the attribute carries the request's OWN RELATIVE prefix (`runs/`, `reports/`)",
		// The job's own listings, which are what the criterion now holds and what
		// the diagnostic is not — and where that set comes from: R12's design,
		// cited to the reader the tree has today rather than to a job nobody has
		// built. A section that called it a reading of R11 would present a
		// forward-looking assumption as measured evidence, and R11 cannot exist
		// yet: the plan builds R12 first.
		"`reports/<slug>/<YYYY>/` and `reports/<YYYY>/`",
		"what that row is worth comes from the **design**, not from a reading of code",
		"`internal/cli/runs_digest.go:662` and `:690`",
		"**R11 does not exist in this tree**",
		"and never the bare `reports/` or the bucket root",
		"a **DIAGNOSTIC** that gates nothing",
		// The row stayed NOT RUN until the fourth run, and one more run of the
		// same command is what cleared it.
		"the row above stayed **NOT RUN**",
		"one more run of the same command",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the third run is the reading the current script is built on, and the register is where a later revision has to find what it settled and what is still unrun", check340Number, want)
		}
	}
	// The revision reads one form, and the section has to say the check no longer
	// reads the other — the sentences it replaced are what a reader would
	// otherwise still look for.
	for _, gone := range []string{
		"no single attribute value starts with both candidate strings",
		"let **both** forms through",
		"`reports/<slug>/` **and** the bare `reports/` must list",
	} {
		if strings.Contains(section, gone) {
			t.Errorf("Check %s's section still reads as the two-form check (%q): the third run settled the value form and the revision after it reads the relative one alone, so the sentence is a shape the script no longer has", check340Number, gone)
		}
	}
	// The bare prefix is asked three ways and changes nothing: a section that
	// named only the gcloud call would leave the owner unable to tell a gcloud
	// refusal from a clause that does not reach the prefix.
	for _, want := range []string{
		"reports-bare-diagnostic",
		"delimiter=/",
		"mode-`0600` `curl` config file",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the bare prefix is a diagnostic asked three ways, and its row is what the next revision of the check reads", check340Number, want)
		}
	}
	// The three probes, read from the raw section: a `gs://` URL carries `//`,
	// which flattenDoc folds into a space for the prose pins above.
	for _, want := range []string{
		"gcloud storage ls gs://<bucket>/reports/",
		"gcloud storage ls gs://<bucket>/reports/*",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("Check %s's diagnostic paragraph does not name %q: the bare prefix is asked three ways, and a row that named one of the gcloud calls but not the other could not tell a refusal of the plain request from a refusal of the wildcard one", check340Number, want)
		}
	}
	// The year-level object is this check's own and is deleted by name: a Restore
	// that walked the year prefix would take the owner's own reports with it.
	for _, want := range []string{
		"deleted **by name**",
		"**never as the `reports/<YYYY>/` prefix**",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the check seeds at the year level the job writes to, and the teardown has to name its own object rather than the prefix that holds the owner's reports", check340Number, want)
		}
	}
}

// TestDocsCheck340RecordsTheFourthRun: the fourth run is the one that answered
// the check, and it is the reading the register's PASS rests on — so the
// section has to carry it, and what it measured has to survive a later edit.
// It settled the value form for good (the attribute carries the request's own
// prefix, and that is the string R12's builder writes), it held every criterion
// with a clean Restore, and it explains the bare `reports/` refusal the third
// run left open as gcloud's own request rather than as a clause that does not
// reach the prefix — which is why R12 needs no change for it. And it records
// why the run before it could not be made: the bucket had to have uniform
// bucket-level access enabled, and the guard that stops on that (#2584) is what
// turns it into a stop with the command to run rather than a reading.
func TestDocsCheck340RecordsTheFourthRun(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	section := flattenDoc(check340Section(t, register))
	for _, want := range []string{
		// The run, its exit, and that it is the one that answered.
		"Fourth run: 2026-11-13, exit `0`",
		"the run that answers the check",
		// What it held: every criterion, and a Restore that confirmed the
		// teardown — which is what makes the PASS a reading rather than a run
		// that happened to end 0.
		"every criterion held",
		"its **Restore was clean**",
		// The stop before it, and the guard that makes the missing access mode
		// a stop rather than a reading: without either, the next reader takes a
		// bucket's configuration for a failure of the grant.
		"The bucket had to have uniform bucket-level access enabled first",
		"#2584",
		"872a5a32a",
		// The two halves of the command the stop names, pinned apart from each
		// other: flattenDoc folds a `gs://` URL's `//` into a space, so a pin
		// written across the URL would be a pin on the folding rather than on
		// the command.
		"gcloud storage buckets update",
		"--uniform-bucket-level-access",
		// The answer itself, which is the only thing the check exists to
		// produce: the value form, and the two prefixes R12's builder writes.
		"the attribute carries the request's own prefix",
		`api.getAttribute('storage.googleapis.com/objectListPrefix', '').startsWith("<prefix>/")`,
		"`runs/` for the runs binding and `reports/` for the reports binding",
		// The diagnostic, answered, and why it changes nothing about R12: the
		// job never lists the bare prefix, so a clause that does reach it is
		// enough and no edit is owed.
		"refused naming `storage.objects.list`",
		"prefix=reports/&delimiter=/",
		"it needs no change on that account",
		"the row above is a **PASS**",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the fourth run is the reading the PASS rests on, and the register is where R12's builder finds the string it writes", check340Number, want)
		}
	}
	// The plan records the same pass, so a reader of the plan and a reader of
	// the register read one fact: the plan's §P8 is what claims the number.
	plan := flattenDoc(readDoc(t, "docs/periodic-reviews/implementation-plan.md"))
	if !strings.Contains(plan, "the register's row reads **USER-RUN, PASS (2026-11-13)**") {
		t.Errorf("docs/periodic-reviews/implementation-plan.md does not record Check %s's PASS in §P8: the plan claims the number and the register records what the run measured, and a plan still reading NOT RUN sends the next reader to a check that answers", check340Number)
	}
}

// TestDocsCheck340NamesEveryBlockKey: the section's reading paragraph names the
// rows the script prints, read from the script's own BLOCK_KEYS rather than a
// paraphrase of it. A paragraph that missed a key the script prints leaves a
// reader a row they cannot place, and one that named a key the script does not
// print is worse: the owner would go looking in the pasted block for a row that
// was never in it. The bare-reports diagnostic is the row this matters for now,
// because it is the one row whose absence from a block would otherwise read as
// an incomplete paste rather than as the diagnostic it is.
func TestDocsCheck340NamesEveryBlockKey(t *testing.T) {
	const script = "scripts/live-checks/check340.sh"
	keys := blockKeys(t, readRepoFile(t, script))
	if len(keys) < 10 {
		t.Fatalf("%s: BLOCK_KEYS parsed as %d keys (%v), which cannot be the block", script, len(keys), keys)
	}
	section := check340Section(t, readDoc(t, liveChecksDoc))
	const heading = "**Reading the `CHECK 340 RESULT` block.**"
	i := strings.Index(section, heading)
	if i < 0 {
		t.Fatalf("%s: the Check %s section has no %q paragraph", liveChecksDoc, check340Number, heading)
	}
	para := section[i:]
	if j := strings.Index(para, "\n\n"); j >= 0 {
		para = para[:j]
	}
	for _, k := range keys {
		if !strings.Contains(para, "`"+k+"`") {
			t.Errorf("%s's Check %s %q paragraph does not name the block key `%s`, which %s's BLOCK_KEYS prints", liveChecksDoc, check340Number, heading, k, script)
		}
	}
}

// TestDocsCheck340CensusReadsTheRegister: the design's own census of the
// register is a reading of the register, and the two move together — the same
// rule docs/coordinator/README.md's row is held to. This design's row said the
// highest WRITTEN `## Check` section was 290 while this work's own 340 was
// written below it, which is exactly the drift the coordinator's test exists to
// catch for its own row.
func TestDocsCheck340CensusReadsTheRegister(t *testing.T) {
	highest := 0
	for _, m := range check340NumberRE.FindAllStringSubmatch(readDoc(t, liveChecksDoc), -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > highest {
			highest = n
		}
	}
	if highest == 0 {
		t.Fatalf("%s carries no `## Check` section: this assertion would otherwise pass whatever the census claims", liveChecksDoc)
	}
	const census = "docs/periodic-reviews/README.md"
	m := check340CensusHighestRE.FindStringSubmatch(readDoc(t, census))
	if m == nil {
		t.Fatalf("%s's checks row no longer states the highest written `## Check` section: that statement is what a reader takes the register's progress from", census)
	}
	if claimed, _ := strconv.Atoi(m[1]); claimed != highest {
		t.Errorf("%s's Checks 340–349 row says the register's highest written `## Check` section is %d, and the register's is %d: the row is a reading of the register, and this design is the one that wrote the section", census, claimed, highest)
	}
}

// check340CensusHighestRE reads the census's own sentence rather than a table
// cell: the row wraps across the whole line, and the number is the sentence's.
var check340CensusHighestRE = regexp.MustCompile("The register's highest \\*\\*written\\*\\* `## Check` section is \\*\\*([0-9]+)\\*\\*")

// TestDocsContributingOwnerRunRuleLinksTheChecklist: CONTRIBUTING.md is at the
// repository root, so a link in it is written from there. The rule this work
// added linked `gcp-live-checklist.md`, which resolves to nothing at the root —
// a reader following it gets a 404 from a rule about being runnable.
func TestDocsContributingOwnerRunRuleLinksTheChecklist(t *testing.T) {
	const path = "CONTRIBUTING.md"
	const want = "[docs/gcp-live-checklist.md](docs/gcp-live-checklist.md)"
	if !strings.Contains(readDoc(t, path), want) {
		t.Errorf("%s's owner-run-check rule does not link the checklist as %s: the file is at the repository root, so a link without `docs/` resolves to nothing", path, want)
	}
	// Every relative link in the file, resolved: the rule is one of a list, and a
	// link that does not resolve is one a reader cannot follow. The count is
	// asserted first: a pattern that quietly stopped matching would leave the
	// loop below passing over nothing, which is the same as not checking.
	links := relativeDocLinks(readDoc(t, path))
	if len(links) == 0 {
		t.Errorf("%s carries no relative link, so this pin checks nothing", path)
	}
	for _, target := range links {
		if _, err := os.Stat("../../" + target); err != nil {
			t.Errorf("%s links %s and there is no such file at the repository root: %v", path, target, err)
		}
	}
}

// relativeDocLinks returns the targets of the markdown links in doc that are
// paths into this repository, with any anchor removed. A target is matched
// whether or not it carries whitespace: a link rewritten with a space in it is
// still one a reader clicks and this test has to resolve, and a pattern that
// skipped those would pass while checking nothing at all.
func relativeDocLinks(doc string) []string {
	var out []string
	for _, m := range check340LinkRE.FindAllStringSubmatch(doc, -1) {
		target, ok := strings.CutPrefix(m[1], "#")
		if ok || target == "" {
			continue
		}
		if strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:") {
			continue
		}
		target, _, _ = strings.Cut(target, "#")
		out = append(out, target)
	}
	return out
}

var check340LinkRE = regexp.MustCompile(`\]\(([^()]+)\)`)

// TestDocsCheck340ComesAfterTheHighestWrittenSection: the section is appended
// where the register's written sections end rather than inserted among older
// ones, and its number is above every other written section's. A block is
// registered by appending to it, and a section written in the middle is how a
// reader loses track of which numbers are live.
func TestDocsCheck340ComesAfterTheHighestWrittenSection(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	section := check340Section(t, register)
	at := strings.Index(register, section)
	if at < 0 {
		t.Fatalf("%s: the section could not be placed", liveChecksDoc)
	}
	var highest int
	for _, m := range check340NumberRE.FindAllStringSubmatch(register[:at], -1) {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			t.Fatalf("%s: heading %q does not carry a number", liveChecksDoc, m[0])
		}
		if n > highest {
			highest = n
		}
	}
	if highest >= 340 {
		t.Errorf("%s writes Check %s after `## Check %d`: the check is appended to the register's written sections, and one written in the middle of the older ones is a reader's trap", liveChecksDoc, check340Number, highest)
	}
}

// TestDocsCheck340IsThePlansNumber: the register's number is the plan's, and the
// plan is where the check is defined. A register section under a number the plan
// does not claim is a check nobody allocated, and the plan is the one place that
// says which numbers this work holds.
func TestDocsCheck340IsThePlansNumber(t *testing.T) {
	plan := flattenDoc(readDoc(t, "docs/periodic-reviews/implementation-plan.md"))
	for _, want := range []string{
		"**Check 340 — the prefix-limited listing grant (R12's, and it gates R12).**",
		"Owner-run, and **PASS on 2026-11-13**",
		"Check 340, Check 341 and Check 342 are this round's; Check 343 is R9's, claimed by the designation design of 2026-11-17, and 344–349 are reserved and unused.",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("docs/periodic-reviews/implementation-plan.md no longer says %q: the register's row and section are this work's number, and the plan is what claims it", want)
		}
	}
}

// Check 343 — the opt-in commit into the designated repository, R9's check — and
// the command it is.
//
// The check is one command, and that command has TWO flags: `--commit-reports`
// is refused unless the launch also names `--recipe commit-reports`, because the
// recipe's `commit_reports` step is what reads the reports the launcher hands in
// (`checkCommitReportsRecipe`, internal/cli/run_commit_reports.go; the flag's own
// help in internal/cli/run.go). A row or a section writing the flag alone sends
// the owner to a launch refused at their terminal — the one reading of the check
// that is wrong before a single step of it runs — so what is pinned is the whole
// command, in the row, in the section and in every step that runs it.
const check343Number = "343"

// check343FullCommand is the whole of what the owner types, as the working skill
// writes it (plugin/skills/working/SKILL.md) and as this repository's own launch
// tests spell it (internal/cli/run_commit_reports_test.go).
const check343FullCommand = `fugaro run --recipe commit-reports --commit-reports "commit the stored reports"`

// check343Section returns Check 343's section, bounded by the next `## ` heading
// so a check written after it does not widen what is read.
func check343Section(t *testing.T, register string) string {
	t.Helper()
	i := strings.Index(register, "\n## Check "+check343Number+":")
	if i < 0 {
		t.Fatalf("%s has no `## Check %s:` section: the row above it points at steps that have to be there", liveChecksDoc, check343Number)
	}
	section := register[i+1:]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	return section
}

// check343Row returns Check 343's summary row, or "" when the table has none.
func check343Row(register string) string {
	re := regexp.MustCompile(`(?m)^\|\s*` + check343Number + `\s*\|.*$`)
	return re.FindString(register)
}

// TestDocsCheck343NamesTheCommandTheOwnerRuns: the row, the section, every step
// that runs the check, the plan's §P8 and the README's Checks row carry the whole
// command, and the half of it that is refused stands nowhere on its own.
func TestDocsCheck343NamesTheCommandTheOwnerRuns(t *testing.T) {
	register := readDoc(t, liveChecksDoc)

	row := check343Row(register)
	if row == "" {
		t.Fatalf("%s has no summary row for Check %s: a section without its row is half a registration", liveChecksDoc, check343Number)
	}
	if !strings.Contains(row, check343FullCommand) {
		t.Errorf("Check %s's row does not carry the whole command %q: the row is where a reader stops, and `--commit-reports` without its recipe is refused at the terminal", check343Number, check343FullCommand)
	}

	section := flattenDoc(check343Section(t, register))
	if !strings.Contains(section, check343FullCommand) {
		t.Errorf("Check %s's section does not carry the whole command %q", check343Number, check343FullCommand)
	}
	// Every step that runs the check names it, not "it": steps 2, 4 and 5 are
	// three separate launches, and a step saying "run it again" leaves the reader
	// to guess which of the two flags the previous one used.
	for _, want := range []string{
		"2. In the designated repository's checkout, run `" + check343FullCommand + "`",
		"4. Run `" + check343FullCommand + "` again with nothing new in the store",
		"5. Leave a file in the folder the store does not hold, run `" + check343FullCommand + "` once more",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("Check %s's section does not say %q: the steps are three launches of the same command, and each has to name it", check343Number, want)
		}
	}
	// The negative, and the one that matters: the bare flag, in the backticks a
	// command is written in, nowhere in the register. That is Check 343's own
	// section today and any future sentence quoting what the owner runs tomorrow.
	if strings.Contains(register, "`fugaro run --commit-reports`") {
		t.Errorf("%s still writes `fugaro run --commit-reports` as a command: the launch is refused without `--recipe commit-reports` (internal/cli/run_commit_reports.go), so a reader who types it is stopped at the terminal", liveChecksDoc)
	}

	plan := flattenDoc(readDoc(t, "docs/periodic-reviews/implementation-plan.md"))
	if !strings.Contains(plan, check343FullCommand) {
		t.Errorf("Check %s's paragraph in the plan does not carry the whole command %q: the plan is where the check is defined", check343Number, check343FullCommand)
	}
	readme := flattenDoc(readDoc(t, "docs/periodic-reviews/README.md"))
	if !strings.Contains(readme, check343FullCommand) {
		t.Errorf("Check %s's Checks row in the README does not carry the whole command %q", check343Number, check343FullCommand)
	}
}
