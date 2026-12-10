package cli

//fugaro:labels unplaced

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// The pin for docs/mobile/telemetry-plan.md, the plan for Firebase
// Crashlytics and Firebase Analytics in the Expo app. It is the rebuilt
// replacement for the draft on PR #693, and what it had to change is what this
// pin is mostly about: the numbers.
//
// The draft asked for D193-D200 and checks 111-113. By the time it was rebuilt
// on main, D193-D197 had been answered by the coordinator (2026-10-21) and the
// register carried written ## Check 111 (the setup wizard's), ## Check 112 and
// ## Check 113 (the website zoom-diagrams plan's). So the plan takes D253-D260
// and checks 120, 121 and 122 instead, and the one property worth pinning is
// that the numbers it takes are the numbers that were free when it took them.
//
// That property cannot be held by a list of numbers written here: a list is a
// copy of the plan's own claim, and it stays green after another work writes a
// decision into the same block. It is held instead by reading the block out of
// every document under docs/ and refusing a number in the plan's range that a
// document other than the plan and its two registrations wrote - which is the
// reading the plan itself performed, and the reason its block moved.
//
// What this pin deliberately does not assert: how the app behaves on a device.
// Nothing here reads the app at run time, and no check in the register can be
// answered without one. The claims below are about documents, about the two
// native config files that are never committed, about the files Phase 7 has
// written into the tree, and about the app's dependency list naming the SDKs
// the plan's flags are read by.
const (
	telemetryPlan         = "docs/mobile/telemetry-plan.md"
	telemetryMobileReadme = "docs/mobile/README.md"
	telemetryImplPlan     = "docs/mobile/implementation-plan.md"
	telemetryRegister     = "docs/gcp-live-checklist.md"
)

// telemetryDecisionFirst and telemetryDecisionLast are the block the plan
// takes. They are the reading of 2026-10-22, and the walk below is what keeps
// them honest: the numbers are checked against every other document rather
// than trusted from this file.
const (
	telemetryDecisionFirst = 253
	telemetryDecisionLast  = 260
)

// telemetryEditedTableRE reads a row of the plan's section 13 "Edited" table,
// keeping the first cell: the path the change edits. The rest of the row is
// prose and names other documents, which is why only the first cell is read.
var telemetryEditedTableRE = regexp.MustCompile(`(?m)^\| ` + "`" + `(docs/[A-Za-z0-9_./-]+)` + "`" + ` \|`)

// telemetryCiteable is the set of documents allowed to name a number in the
// plan's block: the plan itself, and the documents its own section 13 says this
// change edits. It is derived from that table rather than listed here, so that
// a document the plan forgets to declare is a failure rather than a silence -
// and so that the set cannot quietly grow past what the plan admits to
// touching.
//
// The distinction the walk makes is between *taking* a number and *citing* one.
// The four documents that carry D111's amendment cite D259 - the row that
// amended the list they quote - and citing a row is what a dated note does.
// Taking one is what a second work in the same block does, and that is what
// the walk refuses.
func telemetryCiteable(t *testing.T, plan string) map[string]bool {
	t.Helper()
	i := strings.Index(plan, "**Edited:**")
	if i < 0 {
		t.Fatalf("%s has no **Edited:** table; update this test's markers", telemetryPlan)
	}
	j := strings.Index(plan[i:], "**Not touched by this change:**")
	if j < 0 {
		t.Fatalf("%s's edited table is not followed by its \"not touched\" paragraph; update this test's markers", telemetryPlan)
	}
	rows := telemetryEditedTableRE.FindAllStringSubmatch(plan[i:i+j], -1)
	if len(rows) < 6 {
		t.Fatalf("%s's edited table names %d documents; it named six when this pin was written, so the table has moved rather than shrunk", telemetryPlan, len(rows))
	}
	out := map[string]bool{telemetryPlan: true}
	for _, row := range rows {
		out[row[1]] = true
	}
	return out
}

// telemetryDNumberRE reads a decision number as these documents write it:
// `D253`, and `D253-D260` as the two numbers it is. The three-digit form with a
// boundary on both sides is what keeps `D113b` and `D113c` out of the walk -
// they are the mobile work's sub-numbers, and a pattern that read `D113` out of
// `D113b` would put the walk's count three rows out for no reason.
var telemetryDNumberRE = regexp.MustCompile(`\bD([0-9]{3})\b`)

// telemetryCheckNumbers are the three checks the plan takes, read off its own
// section 12 heading rather than listed in a document's prose: the numbers are
// what the register's rows and sections below are read for.
var telemetryCheckNumbers = []string{"120", "121", "122"}

// telemetryCheckRowRE matches a register summary row's first cell: the number
// between two pipes, alone. It is anchored on the closing `|`, so a number cited
// inside another row's prose is not a row of its own.
func telemetryCheckRowRE(number string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\|\s*` + number + `\s*\|`)
}

// telemetryDocs walks docs/ and returns every markdown file in it, as a
// repository-relative path. The walk is the assertion's control as well as its
// input: a walk that read nothing would pass the block check silently, so the
// caller asserts the plan and the register are in the result.
func telemetryDocs(t *testing.T) []string {
	t.Helper()
	var files []string
	err := filepath.WalkDir("../../docs", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		if strings.HasSuffix(path, ".md") {
			files = append(files, strings.TrimPrefix(filepath.ToSlash(path), "../../"))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	return files
}

// TestTelemetryPlanTakesTheNumbersThatWereFree is the headline pin: the block
// the plan takes is free, the checks it takes are registered - each of the three
// with the row in the summary table and the `## Check N:` section below it that
// P7.5 writes, both of them saying the check is owner-run and unrun - and the
// document says so where a reader looks for it.
//
// The register half moved when P7.5 ran. Before it, the assertion was the
// opposite one: a written `## Check 120` section meant the phase's text and the
// register disagreed, because the plan's own rule is that the phase is built
// before the checks that read it are written. It is now the pairing that is
// pinned, which is the assertion docs_checks_145_149_test.go makes for its work
// and docs_mobile_checks_test.go for 81, 82 and 89: the register asserts the
// pairing per work rather than register-wide, because the backstop that would
// assert it once (TestChecklistChecksAreGuarded) is deliberately absent.
//
// The block half is a walk rather than a list, and it is the half that would
// have caught the draft this replaces. Mutations (each run and restored):
// change telemetryDecisionFirst to 252 - the block then covers D252, which the
// website zoom-diagrams work wrote, and the walk fails on
// docs/website/zoom-diagrams/reconciliation.md; delete the
// `docs/mobile/design/push-notifications.md` row from the plan's own section 13
// table - the derivation of the citeable set loses a document, and the guard on
// the table's size fails before the walk can pass on a set that is one document
// too small. Both were verified by hand.
//
// The second mutation is the one that matters for the walk's honesty: it is
// what proves the allowed set is read out of the plan rather than copied into
// this file, because a copy would not have moved.
func TestTelemetryPlanTakesTheNumbersThatWereFree(t *testing.T) {
	plan := readDoc(t, telemetryPlan)

	for _, want := range []string{
		"### 2.1 Decisions: **D253–D260**, and why those",
		"**D253–D260 is the next free block, and this document is where it is taken.**",
		"**D252 is the highest number written anywhere in `docs/`**",
		"### 2.2 Checks: **120, 121 and 122**, and why those",
		"**So the first free number is 120**",
		"**This plan takes 120, 121 and 122**",
		"## 12. Checks this plan takes (120, 121, 122)",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s does not say %q: the block and the checks it takes are the claim this pin exists for", telemetryPlan, want)
		}
	}

	// The register half: the numbers the plan takes are where P7.5 put them, and
	// the reading the plan took its block after has not moved. Either half of a
	// registration alone is a number a reader cannot use - a row with no section
	// points at steps that are not written, and a section with no row is a check
	// nothing points at - and the three are owner-run, so a section that read as
	// a pass is a live claim nobody made. A `## Check 111` section that had gone
	// missing would mean the reading the plan took its block after had moved.
	register := readDoc(t, telemetryRegister)
	for _, section := range []string{"## Check 111", "## Check 112", "## Check 113"} {
		if !strings.Contains(register, section) {
			t.Errorf("%s has no %q section: the telemetry plan read the register as carrying 111-113 and took 120-122 after them, so this reading is what chose the block", telemetryRegister, section)
		}
	}
	for _, number := range telemetryCheckNumbers {
		heading := "\n## Check " + number + ":"
		i := strings.Index(register, heading)
		if i < 0 {
			t.Errorf("%s has no `## Check %s:` section: P7.5 writes the three checks the plan takes, and a check is never run before its text is in the register", telemetryRegister, number)
			continue
		}
		if !telemetryCheckRowRE(number).MatchString(register) {
			t.Errorf("%s has no `| %s |` row: the section written below it is the steps, and the summary table is where a reader finds them", telemetryRegister, number)
		}
		// Bounded by the next `## ` heading, and flattened, because the register's
		// prose wraps: a section that says "no agent runs any step of\nit" says the
		// same thing as one that fits it on a line, and a pin that missed it would
		// be a pin on the line breaks rather than on the claim.
		section := register[i+1:]
		if end := strings.Index(section, "\n## "); end >= 0 {
			section = section[:end]
		}
		flat := strings.ToLower(flattenDoc(section))
		for _, want := range []string{
			"**not run.**",
			// The register's own rule for an owner-run check: no agent runs any
			// step of it, and the text has to say so.
			"no agent runs any step of it",
		} {
			if !strings.Contains(flat, want) {
				t.Errorf("Check %s's section does not say %q: the three are owner-run and have not been run, and a section that leaves either half out reads as something an agent did", number, want)
			}
		}
	}

	files := telemetryDocs(t)
	for _, control := range []string{telemetryPlan, telemetryRegister, telemetryMobileReadme} {
		if !slices.Contains(files, control) {
			t.Fatalf("the walk over docs/ did not read %s; the scan is not the tree", control)
		}
	}
	citeable := telemetryCiteable(t, plan)
	for _, file := range files {
		if citeable[file] {
			continue
		}
		for _, m := range telemetryDNumberRE.FindAllStringSubmatch(readDoc(t, file), -1) {
			var n int
			if _, err := fmt.Sscanf(m[1], "%d", &n); err != nil {
				t.Fatal(err)
			}
			if n >= telemetryDecisionFirst && n <= telemetryDecisionLast {
				t.Errorf("%s names D%d, which is inside the block %s takes (D%d–D%d): the block was read as free, and a document outside the plan and the files its section 13 declares is a second work in the same block - the collision this plan moved its numbers to avoid", file, n, telemetryPlan, telemetryDecisionFirst, telemetryDecisionLast)
			}
		}
	}
}

// TestTelemetryPlanIsRegisteredInTheMobileDocuments: the plan is indexed where
// this work's numbers are read from, and both registrations name the same
// block. The numbers are what a reader checks a plan against, so a plan
// registered in one document and not the other is a plan whose block is read
// from two places.
func TestTelemetryPlanIsRegisteredInTheMobileDocuments(t *testing.T) {
	readme := readDoc(t, telemetryMobileReadme)
	impl := readDoc(t, telemetryImplPlan)

	for _, want := range []string{
		"| [telemetry-plan.md](telemetry-plan.md) |",
		"| **D253–D260** | **the telemetry plan**",
		"| **Checks 120–122** | **the telemetry plan**",
		"**Status (2026-10-22): the telemetry plan is merged and the owner has passed its gate.**",
	} {
		if !strings.Contains(readme, want) {
			t.Errorf("%s does not carry %q: the plan is registered in this file's own numbers table", telemetryMobileReadme, want)
		}
	}

	for _, want := range []string{
		"| **7 — APPROVED 2026-10-22 (telemetry, on merge of its plan)** |",
		"## Phase 7 — APPROVED by the owner on 2026-10-22 (telemetry, on merge of its plan)",
		"**D253–D260** — the next free decision block, read from the tree",
		"**Checks 120, 121 and 122** — the first free numbers after every claim",
	} {
		if !strings.Contains(impl, want) {
			t.Errorf("%s does not carry %q: this is Phase 7's registration", telemetryImplPlan, want)
		}
	}
	for n := 1; n <= 5; n++ {
		row := fmt.Sprintf("| P7.%d *(approved 2026-10-22)*", n)
		if !strings.Contains(impl, row) {
			t.Errorf("%s has no %q: P7.%d's dependency row does not record the approval, so a reader checking that one task is told the phase is unapproved", telemetryImplPlan, row, n)
		}
	}
}

// TestTelemetryPlanGateIsPassedAndTheTwoDocumentsAgree: the owner passed the
// gate on 2026-10-22, on the condition that the plan is merged first, and both
// documents carry that date. The date is stated twice - once in the plan, once
// in the phase it registers - and a gate passed in one document and not the
// other is the failure this pins: a reader who opens only the mobile plan
// cannot start, and a reader who opens only the plan cannot tell whether they
// may.
//
// The plan's own "PROPOSED, not approved" text is gone with it, and the ban is
// checked where it was written rather than by a phrase this test invents: the
// mobile plan's Phase 6 pin already refuses `NOT APPROVED` anywhere in that
// document, and this test refuses the phase heading this change replaced.
func TestTelemetryPlanGateIsPassedAndTheTwoDocumentsAgree(t *testing.T) {
	plan := readDoc(t, telemetryPlan)
	impl := readDoc(t, telemetryImplPlan)

	for _, want := range []string{
		"**The owner passed the gate on 2026-10-22, and the tasks may start once this plan is merged.**",
		"**Status: a plan, and the owner has passed the approval gate for it.**",
		"Phase 7 heading\nnow reads **APPROVED 2026-10-22 (on merge of this plan)**",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s does not say %q: the gate's date and its condition are the plan's status", telemetryPlan, want)
		}
	}

	for _, gone := range []string{
		"## Phase 7 — PROPOSED 2026-10-19",
		"Phase 7 is still **PROPOSED, not approved**",
	} {
		if strings.Contains(impl, gone) {
			t.Errorf("%s still carries %q: the owner approved Phase 7 on 2026-10-22, on merge of the plan", telemetryImplPlan, gone)
		}
	}
	if !strings.Contains(impl, "**7b. The telemetry plan's block (D253–D260), and the phase it registers — added 2026-10-19, PASSED 2026-10-22, for Phase 7 only.**") {
		t.Errorf("%s's approval gate has no step 7b recording the date the telemetry phase was passed", telemetryImplPlan)
	}
	if !strings.Contains(impl, "On that condition **Phase 7 is APPROVED — tasks P7.1–P7.5 may start**") {
		t.Errorf("%s's step 7b does not state the condition the approval carries (on merge of the plan)", telemetryImplPlan)
	}
}

// TestTelemetryPlanNeverCommitsTheNativeConfigFiles: the two files that name
// the Firebase project are never *committed*, and the plan says how a build
// gets them instead. This is the one claim in the plan that is about a file the
// repository must not hold, so it is checked against git rather than by
// searching the plan for the sentence - the sentence is the plan's, and the
// committed set is the tree's.
//
// The rule is the plan's own (§4.3, part 2): P7.1's JS test "fails if the file
// is tracked by git, and fails if it is not ignored". This test holds the
// tracked half only, because in Go the ignored half would be a second reading
// of the same tree: P7.1a added the two lines to `mobile/.gitignore`, and
// `mobile/src/app-config.test.js` is where the `git check-ignore` half lives,
// beside the prebuild fixture it needs. Reading mere *existence* instead - which
// this test did first - is stricter than the rule and false-fails the workflow
// the plan mandates: D260 and P7.1's `npx expo prebuild` writes a local
// `mobile/android/app/google-services.json` from the EAS file secret, and a
// developer running the development build has one on disk. A local copy is not
// a commit, and the plan's rule is about commits.
//
// Mutation (run and restored): `git add -f mobile/google-services.json` on an
// empty file -> fails on the listing, and the walk over the working tree that
// this test used to do would NOT have distinguished that from the legitimate
// untracked copy. `node_modules` is not special-cased any more, because the
// listing is git's and a vendored copy is not tracked either.
func TestTelemetryPlanNeverCommitsTheNativeConfigFiles(t *testing.T) {
	plan := readDoc(t, telemetryPlan)
	for _, want := range []string{
		"`google-services.json`", "`GoogleService-Info.plist`",
		"**never committed**", "**EAS file secrets**",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s does not say %q: the two native config files are never committed and reach a build as EAS file secrets", telemetryPlan, want)
		}
	}

	names := []string{"google-services.json", "GoogleService-Info.plist"}
	out, err := exec.Command("git", "-C", "../..", "ls-files", "-z").Output()
	if err != nil {
		t.Fatalf("git ls-files: %v; this test reads the committed set, so it cannot run without it", err)
	}
	tracked := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(tracked) < 100 {
		t.Fatalf("git ls-files listed %d files; the repository has thousands, so the listing is not the tree and this test would pass on anything", len(tracked))
	}
	for _, path := range tracked {
		if slices.Contains(names, filepath.Base(path)) {
			t.Errorf("%s is committed at %s: the plan requires both native config files to be delivered as EAS file secrets and never committed, because they name the Firebase project", filepath.Base(path), path)
		}
	}
}

// TestTelemetryPlanLinksResolve: every relative link in the documents this
// change edits resolves from the document's own directory. This repository's
// convention is to resolve the target on disk rather than to look for the
// path as a substring - docs_mobile_push_test.go does exactly this for the
// P5.2 entry, and for exactly this reason: a link whose text is right and
// whose target is wrong reads as correct and is not.
//
// It is here because this change got five of them wrong, in the four documents
// below and in no others: `docs/mobile/README.md` and
// `docs/mobile/implementation-plan.md` pointed at `../voice-session/`, which
// lands on the nonexistent `docs/voice-session/` (the file is at
// `docs/mobile/voice-session/`), the plan pointed at `voice-session/` from
// `docs/plans/`, and `docs/mobile/design/voice-evaluation-switch.md` pointed at
// `../plans/`, which lands on `docs/mobile/plans/`. The substring checks above
// cannot see any of that, because the link's *text* is the right path in all
// five.
//
// Mutation (run and restored): point one of the plan's links back at
// `voice-session/reconciliation.md` -> fails with "does not resolve from
// docs/plans/", which is the failure the five real links would have raised.
func TestTelemetryPlanLinksResolve(t *testing.T) {
	for _, doc := range []struct{ path, dir string }{
		{telemetryPlan, "docs/mobile"},
		{telemetryMobileReadme, "docs/mobile"},
		{telemetryImplPlan, "docs/mobile"},
		{"docs/mobile/design/voice-evaluation-switch.md", "docs/mobile/design"},
		// P5.4.1's design of record is added here by its own task, which names
		// this test as the one that resolves every link the document carries.
		{"docs/mobile/design/front-agent.md", "docs/mobile/design"},
	} {
		targets := markdownLinkTargets(readDoc(t, doc.path))
		if len(targets) == 0 {
			t.Errorf("%s carries no markdown link at all; the documents this change edits cite each other", doc.path)
			continue
		}
		for _, target := range targets {
			if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") || strings.HasPrefix(target, "#") {
				continue
			}
			if _, err := os.Stat(filepath.Join("../../", doc.dir, target)); err != nil {
				t.Errorf("%s links %q, which does not resolve from %s/: a reader who follows it lands on nothing", doc.path, target, doc.dir)
			}
		}
	}
}

// TestTelemetryPlanNamesTheFlagsItDependsOn: the plan states the exact native
// switch names, and the app's dependency list names the SDKs the switches are
// read by. The first half is the plan's "nothing here is built" claim from the
// side a reader can check -- the names an implementer has to write down; the
// second half moved when P7.1a wired the SDKs in, P7.2 landed the app's
// statement and P7.3 the allow-list, so what it pins now is that the two
// packages the app still reads are the ones it declares -- `app` and
// `crashlytics`, the Analytics package having left with the owner's ruling of
// 2026-10-30 (D731, task T3.1 of the review-levels re-plan) -- and that the
// module the flags are read in holds both halves: P7.2's `notice.js` and
// P7.3's `events.js` with the seven events D256's answer fixes. **The plan
// half is still read as it stands, D255's always-on list included**: T0.1 is
// the task that amends that document for D731, and until it lands this test
// pins the names it has rather than the ones the app now builds with -- the
// negative below is what holds the package removal in the tree meanwhile.
func TestTelemetryPlanNamesTheFlagsItDependsOn(t *testing.T) {
	plan := readDoc(t, telemetryPlan)
	for _, want := range []string{
		"`firebase_analytics_collection_enabled`",
		"`FIREBASE_ANALYTICS_COLLECTION_ENABLED`",
		"`firebase_crashlytics_collection_enabled`",
		"`FirebaseCrashlyticsCollectionEnabled`",
		"`google_analytics_adid_collection_enabled`",
		"`google_analytics_default_allow_ad_personalization_signals`",
		"`com.google.android.gms.permission.AD_ID`",
		"`analytics_auto_collection_enabled`",
		"`crashlytics_auto_collection_enabled`",
		"`setAnalyticsCollectionEnabled(…)`",
		"`setCrashlyticsCollectionEnabled(…)`",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s does not name %q: section 4.2 is the list of names the plan commits to, and P7.1 confirms each against the SDK's own documentation", telemetryPlan, want)
		}
	}

	pkg := readDoc(t, "mobile/package.json")
	for _, want := range []string{
		"@react-native-firebase/app",
		"@react-native-firebase/crashlytics",
	} {
		if !strings.Contains(pkg, want) {
			t.Errorf("mobile/package.json does not name %s: P7.1a wired the packages in, and the plan's Task P7.1 names them as the dependency the flags depend on", want)
		}
	}
	// ... and the package that left, held from the other side: P7.1's list
	// above names Analytics because the plan is still written under D255, so
	// the manifest is where D731's removal is a fact about the tree. A
	// manifest that declares it again is a build that collects what the
	// privacy statement no longer describes.
	if strings.Contains(pkg, "@react-native-firebase/analytics") {
		t.Errorf("mobile/package.json declares @react-native-firebase/analytics: the owner's ruling of 2026-10-30 (D731) drops Analytics from the app, and website/src/pages/privacy.astro stopped describing it in the same change (review-levels re-plan, task T3.1)")
	}
	// P7.2 built the module's first half: the statement the app shows and the
	// privacy URL it refuses -- with `shared/url`'s validator, whose host list
	// is still the owner's D124 answer and ships empty -- live in
	// `mobile/src/telemetry/notice.js`, and `mobile/src/app/root.js` renders
	// them as the shell's last child, after the body. The statement is the half
	// of it the owner's ruling of 2026-10-30 (D731, which supersedes D255 and
	// orders the plan's section 6, section 7.4 and P7.2 amended) leaves standing,
	// and the plan's own status lines and P7.2 section say so -- including that
	// the task was built ahead of that amendment, and that the statement names
	// the reporters the build still carries. What the plan's section
	// 7.4 reads from this directory -- the event module and the scan that holds
	// it, which admits exactly one collection call site -- is P7.3's, built, and T3.1's.
	notice := "../../mobile/src/telemetry/notice.js"
	if _, err := os.Stat(notice); err != nil {
		t.Errorf("%s is gone: P7.2 ships the app's statement and the privacy link there, and mobile/src/app/root.js renders both", notice)
	}
	for _, name := range []string{
		"mobile/src/telemetry/events.js",
		"mobile/src/telemetry/analytics-calls.test.js",
		"mobile/src/telemetry/events.test.js",
	} {
		if _, err := os.Stat("../../" + name); err != nil {
			t.Errorf("%s is missing: P7.3 wrote the allow-list and the two fences the plan's section 7.4 names, and the module the native flags are read in is that one", name)
		}
	}
	events := readDoc(t, "mobile/src/telemetry/events.js")
	for _, want := range []string{
		"'app_launch'", "'account_added'", "'account_switched'", "'screen_shown'",
		"'command_refused'", "'pairing_finished'", "'crash_reported'",
	} {
		if !strings.Contains(events, want) {
			t.Errorf("mobile/src/telemetry/events.js does not name %s: section 7.2's allow-list is the seven events D256's answer fixes, and none may be dropped from the module they are sent from", want)
		}
	}
}

// TestTelemetryPlanRecordsTheSecretItemsDebtAsStillOpen: the plan says D259's
// D259's four-item list was superseded by the owner's D232 ruling, because
// `SECRET_ITEMS` is an exhaustive allow-list of D111's two items that no task of
// Phase 7 widens (§4.4, §11). That is a claim about the tree, and it is the kind
// that goes quietly wrong: the day someone widens the list, the plan's own
// paragraph becomes false, and the two documents it points at
// (`secret.test.js`'s "knows the list and nothing else" and
// `website/test/privacy.mjs`'s `idToken,macKey` assertion) would be the only
// places that noticed.
//
// So the debt is pinned from both ends: the fence is still shut, and the plan
// still says who owes opening it. **When the widening lands, this test fails and
// the plan's §4.4 and §11 must be rewritten in the same change** - which is the
// point, because that change is the one that also has to move the privacy page's
// paragraph. Nothing here asserts the app's behaviour: the two files are read as
// text, and the plan is read for the two sentences that state the debt.
func TestTelemetryPlanRecordsTheSecretItemsDebtAsStillOpen(t *testing.T) {
	secret := readDoc(t, "mobile/src/accounts/secret.js")
	if !strings.Contains(secret, "Object.freeze(['idToken', 'macKey'])") {
		t.Errorf("mobile/src/accounts/secret.js no longer freezes SECRET_ITEMS to ['idToken', 'macKey']: the plan's §4.4 and §11 say D232 stands and the list is not widened - if a widening has landed, both sections are now wrong and must be rewritten with it")
	}
	store := readDoc(t, "mobile/src/accounts/secure-store.js")
	if !strings.Contains(store, "UNKNOWN_ITEM") {
		t.Errorf("mobile/src/accounts/secure-store.js no longer refuses an unknown secret item: the plan's §4.4 names that refusal as half of the fence D232's standing keeps shut")
	}
	privacy := readDoc(t, "website/test/privacy.mjs")
	if !strings.Contains(privacy, "'idToken,macKey'") {
		t.Errorf("website/test/privacy.mjs no longer asserts SECRET_ITEMS is exactly idToken,macKey: the plan's §4.4 names that assertion as the third place the two-item list is written down, and as the one the widening owes a change to alongside the page")
	}

	// The plan's paragraphs are wrapped, so both sides are flattened: the claim
	// is about the sentence, not about where the line broke.
	plan := flattenDoc(readDoc(t, telemetryPlan))
	for _, want := range []string{
		"**The owner ruled on 2026-10-29 that D232 stands, so `SECRET_ITEMS` is not widened**",
		"**Where the pairing-delivered configuration is stored is task P6.8's choice, and no Phase 7 task writes a secure-storage item.**",
		"**The code allows only the two `SECRET_ITEMS` (`idToken`, `macKey`), and `website/test/privacy.mjs` pins exactly that.**",
	} {
		if !strings.Contains(plan, flattenDoc(want)) {
			t.Errorf("%s does not say %q: the owner's D232 ruling keeps D111 at two items and the fence that keeps it so must be named where the ruling is recorded", telemetryPlan, want)
		}
	}
}
