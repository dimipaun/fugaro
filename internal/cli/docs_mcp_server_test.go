package cli

//fugaro:labels unplaced

// The hosted MCP server's design folder, pinned.
//
// docs/mcp-server/ is a design-only folder: README.md (the index, the reading
// of the number block and what a reader should not take from it), spec.md (the
// owner's spec copied verbatim as §0, then the design written to his answers),
// reconciliation.md (the findings F1-F32, the fifteen decisions D920-D934 and
// the answers of 2026-11-04, and the answer of 2026-11-05, D935) and
// implementation-plan.md (the tasks M1-M10). It
// adds no code and no task in it is approved, so nothing here pins a command, a
// flag or an option.
//
// What it does pin is the half of these documents that rots silently:
//
//  * TestDocsMCPServerIsWritten -- the four files exist, each carries the
//    folder's status line word for word, and the plan states the two gates
//    every task waits behind, with the amendment's own cuts (M9 out of the
//    first slice, M4 and M6 cancelled and to be rerun) among them. The two
//    licence files the folder ships beside them carry the status line too
//    (mcpFolderDocs): the table is pinned as the table it says it is -- not the
//    gate, and claiming no clearance of its own -- and the gate is pinned as the
//    record it says it is, the owner's clearance of 2026-11-07 and no line of
//    counsel's.
//  * TestDocsMCPServerAnswersAreTheOnesInForce -- the answers of 2026-11-04 and
//    the answer of 2026-11-05 are dated in reconciliation.md §4, every one of
//    the fifteen and the sixteenth is the recommendation (no
//    row says otherwise), D922's restatement is recorded rather than the answer
//    it replaced, the "D922/D933 tension" the first answer created is gone
//    from every file, and the one amendment that is NOT the recommendation
//    (H1, accepted and documented after the security review) is recorded as the
//    amendment it is rather than as a decision that was taken.
//  * TestDocsMCPServerNamesWhatItDesigns -- the design's tool is `spawn_task`
//    where §0's verbatim copy still says `submit_task`, the subtree is
//    `mcpauth`, and the launch path is `fugaro run`'s own.
//  * TestDocsMCPServerCitationsResolve -- every `path:line` citation resolves to
//    a file of this tree and a line inside it, measured against an independent
//    census so a regexp that stopped matching fails rather than passing
//    vacuously.
//
// The citation resolver is the cloud senior review's (`csrCitationRE`,
// `csrCensusRE`, `csrResolveCitation`, `csrBareNames`), through the
// config-management folder's own pattern: three docs tests asking one question
// of one tree should not each carry their own, and a second copy is the one that
// drifts.

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// mcpPlainCitationRE finds the shape README.md writes its citations in: a path
// and a line with no backticks around them. csrCitationRE cannot see those, and
// the README is where this folder's number block lives -- so without this the
// citation check passes on README vacuously, which is the one failure mode the
// census cannot catch when a whole file is written in a shape the regexp does
// not know.
// The optional backtick after the extension is the README's own house style: it
// closes the code span before the colon, writing the path in code and the line
// beside it, so a pattern that demanded the two be backticked together would
// still see none of the README's citations.
var mcpPlainCitationRE = regexp.MustCompile("[A-Za-z0-9_][A-Za-z0-9_./-]*\\.(?:go|md|json|ts|tf|tmpl|yaml|yml)`?:[0-9]+")

// mcpAnyCitationRE finds any cited path carrying a line -- backticked or not,
// a range or a single number. It is not a check; it is what tells a shortened
// reference which file it continues, the way a reader takes one.
var mcpAnyCitationRE = regexp.MustCompile("`?([A-Za-z0-9_][A-Za-z0-9_./-]*\\.(?:go|md|json|ts|tf|tmpl|yaml|yml)):(\\d+(?:-\\d+)?)`?")

// mcpShortCitationRE finds the shortened reference: a line with no path beside
// it, backticked. `internal/budget/rules/rules.go:552`, read at `:573` is one
// citation written in two halves, and the second half is a number that moved
// with the first one's file.
var mcpShortCitationRE = regexp.MustCompile("`:(\\d+(?:-\\d+)?)`")

// mcpRulesCitedPath is the one file this folder's claims about the database
// rules all stand on. Every rules work edits it, so a number into it is stale
// the week after it is written unless something reads what the number lands on.
const mcpRulesCitedPath = "internal/budget/rules/rules.go"

// mcpRulesCitation is one citation of the folder into that file, held to the
// line it names: cited is written exactly as the document writes it, and anchor
// is the text those lines have to carry.
type mcpRulesCitation struct {
	doc    string // the document that makes the citation
	claim  string // what the citation is there for
	cited  string // the line or range it names
	anchor string // text that line or range carries
}

// mcpRulesCitations are those citations: ONE ENTRY PER CITATION, in the order
// the documents write them, so a claim cited twice appears twice. The check
// below counts the two sides, because the claim is that every citation into
// this file is read rather than that the file is cited: a citation added
// without an entry fails, and an entry no citation is left for fails too.
//
// None of these carries the shape csrCitationRE knows. A range
// (`rules.go:505-506`) ends in a number the pattern does not accept, and the
// shortened half of a citation (`:573`) carries no path at all -- and
// csrCensusRE, which is the floor the older check is measured against, misses
// both for the same reason. So these citations resolved to nothing and were
// checked by nothing while their numbers moved: `rules.go:517` had been
// `userClaim`, and the twelve lines the workspaces work merged into
// Generate() made it a comment. The anchors are what makes the number and the
// claim the same fact again.
var mcpRulesCitations = []mcpRulesCitation{
	{mcpSpec, "the `mu` claim binds nothing against a minter, which is §8's residual risk in the rules' own words", "505-506", "binds nothing"},
	{mcpSpec, "`USER` is what `coordinator/` still grants and `mcpauth` deliberately does not", "529", "const userClaim"},
	{mcpSpec, "the residual risk's own words again, quoted in §8", "505-506", "binds nothing"},
	{mcpReconciled, "`USER` defined as a signed-in, device-allow-listed person", "529", "const userClaim"},
	{mcpReconciled, "the `mu` claim binds nothing against a minter", "505-506", "binds nothing"},
	{mcpReconciled, "the pairing session's own claim is `PAIRING`", "552", "const pairingClaim"},
	{mcpReconciled, "the `PAIRING` case that reads it", "573", `case "PAIRING":`},
	{mcpReconciled, "the device allowlist `PathDevices`", "470", "const PathDevices"},
	{mcpReconciled, "the `USER` claim that requires the allowlist", "529", "const userClaim"},
	{mcpReconciled, "whoever can sign for the project chooses the uid and every claim in it", "494-499", "chooses both the uid"},
	{mcpPlan, "the claim M7's coordinator subtree is fenced by", "529", "const userClaim"},
	{mcpPlan, "`config/admin` is readable by no client token, the fact the exposure argument rests on", "57-59", "config/admin by nobody with a"},
}

const (
	mcpReadme     = "docs/mcp-server/README.md"
	mcpSpec       = "docs/mcp-server/spec.md"
	mcpReconciled = "docs/mcp-server/reconciliation.md"
	mcpPlan       = "docs/mcp-server/implementation-plan.md"

	// mcpLicence is the dependency licence table the owner reads to clear the
	// `zitadel/oidc` set (his ruling of 2026-11-07). It sits beside the design
	// documents and carries their status line, but it is not one of them: it
	// states no answer of the owner's and no bound of the design, so the pins
	// that ask a document for those stay on the four. It owes the two things
	// the four owe that a table can carry -- the status line, and citations
	// that resolve -- and both are checked over mcpFolderDocs.
	mcpLicence = "docs/mcp-server/licence-table.md"

	// mcpGate is §6 check 1's gate file: the record of the owner's clearance of
	// the set, which he gave on 2026-11-07 by reading the table above. The check
	// asks for an artifact rather than a run's word, so what is pinned here is
	// the artifact itself -- who cleared what, when, by what reading and in whose
	// words -- and the one claim it must never carry, which is counsel's. A
	// record that lost the owner's name or the date would be a clearance nobody
	// could trace, which is the state the check exists to refuse.
	mcpGate = "docs/mcp-server/licence-gate.md"

	// mcpStatus is the line every file in this folder carries, word for word.
	// It is the folder's whole claim about itself -- the design is answered,
	// which of the plan's tasks are built and which are not, and the fact that
	// the folder itself approves nothing -- and a file that dropped it would
	// read as a design somebody may build from, which is the one thing this
	// folder is not. The built half is the six tasks merged on `main` since
	// the answers: a status line that still said "nothing implemented" would be
	// the folder's one load-bearing false claim. M4's clause is the newest and
	// the one with a state of its own: the front door is built whole now -- the
	// account, the service, its public invoker binding and the store its records
	// live in -- and it is still OFF on every installation, because the flag
	// that turns it on is the release's own and no released command writes
	// `fugaro update --mcp-server` yet, which is D934's answer rather than a
	// half-built task. A line that said only "M4 is built" would read as a front
	// door an owner can turn on today. M5's clause is "M5 is built"
	// and not "M5 is built in this pull request": the line outlives the pull
	// request, and a phrase that named one would be false on `main` the day it
	// merged. M5's clause used to carry an exception -- the paired device M-a
	// asks for, which M5's approve step did not build: the page rendered its
	// number and posted it back from the browser that answered it, which bound
	// the page to the flow and not a device to a person, so a status line
	// saying M5 were built whole was the claim the review found. That exception
	// was M5b -- the owner's ruling of 2026-11-07 made the paired-device
	// approval a task of its own and a hard prerequisite before any binary
	// links the front door -- and M5b is built, but what it built is the
	// endpoint's half, and M-a's first requirement is still not met: the act is
	// proved by the ID token and by no key a device holds, so the endpoint
	// cannot tell a paired device from any other holder of one, and any browser
	// holding a session token produces the same act the page's own form does.
	// Naming that gap is this line's whole job: "the approval this front door
	// takes is the paired device's" was the claim, and it would let a wiring
	// task delete the guard while the owner's prerequisite is unmet, so the
	// line states M-a's first requirement as not met instead -- H1's accepted
	// residual risk, whose closing change, the device-held key registered at
	// pairing, is built nowhere and in no task. What is unbuilt beside it is
	// the delivery of a flow to the paired device, which `approval.go`'s own
	// header says is not built ("How the flow reaches the paired device is not
	// built here"): nothing renders a QR of the flow's binding and no launcher
	// reads the page, so the act the endpoint accepts is one no client produces
	// yet. Both exceptions sit on M5b's clause for the same reason M7's, M10's
	// and M8's sit on theirs. M7's clause is the same shape: the resource server
	// and the tool registry are built and the tasks after it are not,
	// and naming M7 built says nothing about a merge, for the reason M5's
	// clause does not. Its clause carried an exception of its own -- the
	// reading of the installation's published state, which is where D933's two
	// lists come from: identity.go held the Roster seam and no task of the
	// plan implemented it over that state, so a line saying M7 were built whole
	// would have claimed a control the tree did not perform. M12 is the task
	// that closed it, the reading being `roster.go` over the entry the
	// installation's own module renders onto the front door's revision, and
	// the clause moved with it. M10's clause was that shape until
	// M4's store half landed: the audit, the record and the revocation are
	// built, and the store they are at rest in is M2's bucket-backed one, whose
	// bucket and single grant in an installation are M4's store half -- so M10
	// stood "built except the store", and it is the one clause the store half
	// closed rather than added. A line that still carried it would be false in
	// the direction that matters least (a task described as owing less than it
	// does), which is why it is named here as removed rather than left to look
	// like an oversight. M8's was the same shape once more: the four read tools
	// were built and no binary registered them, and the wiring that would serve
	// them was carried by no task of this plan -- M5b gated it and is built, so
	// the gate was met and the exception was named for what was missing rather
	// than for something that was still waited on. M12 is that wiring, so both
	// exceptions closed together, and the line names M12 built with what it
	// carries rather than M7 and M8 with what they owed. M9's clause
	// names a second fact beside "not started", because the task it was waiting
	// on stopped existing: the launch-override fence was ruled on twice on
	// 2026-11-09 -- built as a split launcher role first, and declined later the
	// same day -- so M9 waits on M4 and M7 alone and no task of the plan builds a
	// fence. A line that still said M9 waited on one would name a task the plan
	// removed and a control the tree does not have.
	mcpStatus = "**Status: design answered by the owner 2026-11-04; M1, M2, M3, M4, M6 and M10 are built and merged on `main`; the front door M4 creates is OFF on every installation until a release writes the flag that turns it on, `fugaro update --mcp-server` (D934); M5 is built and M5b is built with it — the paired-device approval the owner ruled a task of its own on 2026-11-07 — and what is built of it is the endpoint's half: the authorize POST takes the device's act as a shape of its own, the ID token is spent once and a family ages, all of it proved by the ID token and by no device key, so M-a's first requirement is not met — the endpoint cannot tell a paired device from any other holder of one, which is H1's accepted residual risk — and the delivery of a flow to that device, with no QR of the flow's binding rendered and no launcher reading the page, is built nowhere and carried by M12b, which M12 waits on; M12 is built — the front door mounted on the service, the reading of the installation's published state its lists come from, M8's four read tools served from a binary and the two bounds the open registration endpoint is accepted under are all its — and the door stays dormant until an installation turns it on, which no release writes the flag for yet (D934), because a build without M12b's delivery refuses to enable it (D2126); M9 is not started, and the launch-override fence it was to wait on is declined for v1 and left unbuilt (the owner's ruling of 2026-11-09); this folder approves no task.**"
)

func mcpDocs() []string { return []string{mcpReadme, mcpSpec, mcpReconciled, mcpPlan} }

// mcpFolderDocs is every file of the folder that carries the status line and
// whose citations have to resolve: the four documents that state the design, the
// licence table beside them, and the gate file that table is evidence for.
func mcpFolderDocs() []string { return append(mcpDocs(), mcpLicence, mcpGate) }

// TestDocsMCPServerIsWritten: the four files are there, each carries the status
// line, and the plan still says what every task in it waits behind.
func TestDocsMCPServerIsWritten(t *testing.T) {
	for _, path := range mcpFolderDocs() {
		flat := flattenDoc(readDoc(t, path))
		if !strings.Contains(flat, mcpStatus) {
			t.Errorf("%s does not carry the folder's status line %q: every file of an answered design folder says in one line that the design is answered, which tasks of the plan are built and which are not, and that the folder approves no task, and a file that drops it reads as a design somebody may build from",
				path, mcpStatus)
		}
	}

	// The licence table says what it is, and what it is not: the artifact the
	// owner read to clear D921's set is the one a later edit could turn into a
	// clearance nobody gave. Nothing else in the tree pins its two denials, so
	// the reading it exists for and the reading it must never carry are both
	// stated here -- and the second is a refusal as well as a demand, because a
	// line saying the clearance had been given is the shape that reads as the
	// gate's answer without being the gate file. What it says instead is where
	// that answer is: the gate file, pinned below.
	table := flattenDoc(readDoc(t, mcpLicence))
	for _, want := range []string{
		"This file is a table, and it is not a gate.",
		"it claims no clearance of its own",
		"the record of it is [licence-gate.md](licence-gate.md)",
	} {
		if !strings.Contains(table, want) {
			t.Errorf("%s does not state %q: the owner cleared D921's dependency set by reading this table, so a table that claimed the clearance, or that stopped saying it is evidence rather than the gate, would be the merge condition's answer written by the artifact under it",
				mcpLicence, want)
		}
	}
	for _, refuse := range []string{"= the clearance", "the clearance is given", "the gate is met"} {
		if strings.Contains(table, refuse) {
			t.Errorf("%s carries %q: the table is evidence for reconciliation.md §6 check 1 and not the gate, and no line of it may read as the clearance itself -- the owner's clearance is a record of its own, and it is [licence-gate.md](licence-gate.md)",
				mcpLicence, refuse)
		}
	}

	// The gate file is the record §6 check 1 asks for, and it is pinned as a
	// record: the owner by name, the date, the reading the clearance rests on,
	// his words, the table as the evidence, and the refusal that keeps it honest
	// -- counsel was never asked. A file that dropped any of them would still
	// read as a clearance while being one nobody could trace to an act.
	gate := flattenDoc(readDoc(t, mcpGate))
	for _, want := range []string{
		"Dimi Paun",
		"2026-11-07",
		`"Cleared: all permissive."`,
		"The table is the evidence this clearance stands on",
		"Counsel was not asked about the transitive set and has cleared nothing",
		"§6 check 1 is met",
		"M5b is a hard prerequisite before the front door is served",
	} {
		if !strings.Contains(gate, want) {
			t.Errorf("%s does not state %q: the owner cleared D921's dependency set himself on 2026-11-07, that clearance is an artifact rather than a run's word, and the file that records it is the only thing this tree has that answers reconciliation.md §6 check 1",
				mcpGate, want)
		}
	}
	for _, refuse := range []string{"counsel cleared", "counsel has cleared", "counsel's clearance of the transitive"} {
		if strings.Contains(gate, refuse) {
			t.Errorf("%s carries %q: counsel was never asked about the transitive set, so a line of the gate file reading as counsel's clearance would record a review that has not happened -- the whole clearance is the owner's",
				mcpGate, refuse)
		}
	}

	plan := flattenDoc(readDoc(t, mcpPlan))
	for _, want := range []string{
		// The two gates the plan states before the first task: the review the
		// coordinator runs -- which has run, so the gate is the finding each
		// task now answers -- and the licence, which no review could settle and
		// which the owner cleared himself on 2026-11-07 by reading the table.
		"independent SECURITY review of [spec.md](spec.md) §8",
		"**run by the coordinator**",
		"The second gate is met",
		"D921's licence",
		"the five whose marker says **mandatory** are M3, M4, M5, M7 and M9",
		// The owner's act itself, and the gate file it produced, so the plan
		// cannot go back to waiting on a check the owner has answered.
		`"Cleared: all permissive"`,
		"the gate file the check describes",
		// And the cuts the amendment made: `spawn_task` out of the first slice,
		// and the two tasks whose drafts predate the answers they now build.
		"M9 leaves the first slice",
		"Cancelled on 2026-11-04 and to be rerun from this amended plan",
		// And the owner's ruling of 2026-11-07: the paired device M-a asks for
		// is M5b, a task of its own, and it is a gate -- M5 merges dormant and
		// the guard is relaxed by building M5b rather than by deleting its
		// message. A plan that dropped either half would leave the front door
		// looking wireable once M5 was in.
		"M5b is a hard prerequisite before anything wires the front door",
		"M5b must land before it may be relaxed",
		// And what M5b itself left, in its own section: the endpoint's half of the
		// device requirement -- the shape, the spend and the family's age -- with
		// M-a's first requirement stated as NOT met and the delivery to the paired
		// device named as owed rather than as built. A plan that read as having
		// built the requirement whole is the reading a wiring task mounts the door
		// on, and it is the reading the review of this branch found here.
		"**What landed is the part of the first requirement the",
		"**Both are owed, and named as owed**",
		"**M-a's first requirement stands unmet**",
	} {
		if !strings.Contains(plan, want) {
			t.Errorf("%s does not state %q: the plan gates every task on the security review and on the licence, it names which tasks are marked mandatory, and it states which tasks the amendment deferred and which it cancelled -- a later edit that dropped any of those would leave a task looking startable",
				mcpPlan, want)
		}
	}
}

// TestDocsMCPServerAnswersAreTheOnesInForce: the answers of 2026-11-04 are in
// reconciliation.md §4, dated, and the folder is written to the ones in force.
//
// This is the test the folder needed and did not have. D922 was answered one way
// and restated the same day, and between the two the design said the opposite of
// what it says now in four files at once -- so what is pinned here is not just
// that the answers are present but that the folder is not carrying the replaced
// one: no row calls any answer "not the recommendation", and the tension the
// replaced answer created is gone. The same shape recurred on 2026-11-09, when
// the launch-override fence was ruled and declined within one day and the task
// channel replaced the execution override for part of it, so those sentences are
// refused here too.
func TestDocsMCPServerAnswersAreTheOnesInForce(t *testing.T) {
	rec := readDoc(t, mcpReconciled)
	if !strings.Contains(rec, "### The owner's answers, 2026-11-04") {
		t.Fatalf("%s does not carry the answers section: the fifteen decisions were answered on 2026-11-04 and the record of that is the section a reader looks for first", mcpReconciled)
	}

	// Every decision is written at least twice in the reconciliation -- once as
	// the question put to the owner and once as the answer -- because a decision
	// whose answer went missing would leave the question table reading as if it
	// were still open.
	for i := 920; i <= 934; i++ {
		d := fmt.Sprintf("**D%d**", i)
		if n := strings.Count(rec, d); n < 2 {
			t.Errorf("%s names %s %d times and the folder writes each decision twice (the question of §4's first table and its answer in §4's second): the answer's row is missing or the question's is",
				mcpReconciled, d, n)
		}
	}

	// D922's replaced answer is recorded as replaced rather than as the answer,
	// and the one amendment that is not the recommendation -- H1, the paired
	// device, which the owner accepted and asked to have documented instead of
	// fixed -- is recorded as exactly that in every file. A file that dropped it
	// would read as a threat model whose every finding was answered with a
	// change, which is the one thing this folder's review did not do.
	for _, path := range mcpDocs() {
		doc := readDoc(t, path)
		for _, want := range []string{"not the recommendation", "H1", "residual risk"} {
			if !strings.Contains(doc, want) {
				t.Errorf("%s does not state %q: the review's finding H1 was answered by accepting and documenting a residual risk rather than by fixing it, and a file that left either half out would read as if every finding of the review had been answered with a change", path, want)
			}
		}
		if strings.Contains(doc, "D922/D933 tension") {
			t.Errorf("%s still carries the D922/D933 tension text: D922's restatement closed the subtree, so the database rule and D933's tool rule agree and the sentence that said otherwise has to be gone from every file rather than left beside its replacement", path)
		}
		if !strings.Contains(doc, ".read: false") || !strings.Contains(doc, ".write: false") {
			t.Errorf("%s does not state the closed rule: D922's answer in force is `.read: false` and `.write: false`, and a file that states the subtree without them is a file a builder could read as leaving it open", path)
		}
	}

	// The restatement itself is recorded, in the two files that carry the
	// answer, so a reader of either cannot conclude that the first answer stands.
	for _, path := range []string{mcpReconciled, mcpSpec, mcpPlan} {
		if flat := flattenDoc(readDoc(t, path)); !strings.Contains(flat, "restated") {
			t.Errorf("%s does not record that D922's answer was restated the same day: the folder's earlier record was the other answer, and a reader who finds only the current one cannot tell that it moved", path)
		}
	}

	// The answer of 2026-11-05 (D935), from the independent review of the plan's
	// M3, is recorded the way the fifteen before it are: a section of its own in
	// the reconciliation, the decision written twice -- the question of §4's
	// first table and the answer under it -- and the two files that carry the
	// design naming it, because a reader of the plan or the index alone has to
	// find the same answer the reconciliation records.
	if !strings.Contains(rec, "### The answer of 2026-11-05") {
		t.Fatalf("%s does not carry the answer of 2026-11-05: the review of the plan's M3 found that the closed subtree is still reachable by everyone the installation lists (F32), the owner answered it the same day, and that answer is what the plan's M2, M3, M4, M5 and M10 are written to", mcpReconciled)
	}
	if n := strings.Count(rec, "**D935**"); n < 2 {
		t.Errorf("%s names **D935** %d times and the folder writes each decision twice (the question of §4's first table and its answer in §4's second): the answer's row is missing or the question's",
			mcpReconciled, n)
	}
	for _, path := range []string{mcpReadme, mcpPlan} {
		if flat := flattenDoc(readDoc(t, path)); !strings.Contains(flat, "D935") {
			t.Errorf("%s never names D935: the token records leave the project's database, and the index and the plan are what a reader meets first, so an amendment that reached the reconciliation alone would leave both describing a store the records have left", path)
		}
	}

	// And the claim the review overturned is gone rather than left standing
	// beside its replacement: the closed subtree was written as the one place
	// nothing but the coordinator's database grant reaches, which is exactly
	// what F32 disproved.
	for _, path := range mcpDocs() {
		if flat := flattenDoc(readDoc(t, path)); strings.Contains(flat, "the one place in this design where nothing but the coordinator's database admin grant reaches the data") {
			t.Errorf("%s still says the closed subtree is the one place nothing but the coordinator's database grant reaches: it sits in the project's shared database, whose viewer and admin grants are project-level and cover every node in it (F32, D935), so the sentence states the opposite of the answer in force", path)
		}
	}

	// The store's name, and the reach the second review of this work removed.
	// Section 8 and M4 first named the recommended bucket under the managed
	// prefix `fmgd-`, on the claim that no project-level storage binding exists
	// -- and both halves are gone: the managed deployer's conditioned role is
	// bound at project level on that prefix (deployer.tf:379, :142) and every
	// operator can act as the deployer (deployer.tf:501), so a prefixed name put
	// the store inside the reach it exists to leave. What is pinned is the name
	// that replaces it, the sentence that says why, and the reading check 8
	// gains -- so a later edit that quietly restored the prefix fails here.
	plan := flattenDoc(readDoc(t, mcpPlan))
	if !strings.Contains(plan, "fugaro-mcpauth-<gcp-project>") {
		t.Errorf("%s does not name the store's bucket %q: §8 and M4 recommend a bucket of its own and the name is the whole of what keeps the managed deployer's conditioned role off it", mcpPlan, "fugaro-mcpauth-<gcp-project>")
	}
	if !strings.Contains(plan, "`fmgd-` is the managed deployer's fence") {
		t.Errorf("%s does not say why the store's name is outside the managed prefix: the deployer's conditioned storage role is a project-level binding on `fmgd-` (deployer.tf:379) and every operator can act as the deployer (deployer.tf:501), so the reason is the correction rather than a detail", mcpPlan)
	}
	for _, path := range mcpDocs() {
		flat := flattenDoc(readDoc(t, path))
		if strings.Contains(flat, "fmgd-<gcp-project>-mcpauth") {
			t.Errorf("%s still names the store's bucket under the managed prefix `fmgd-<gcp-project>-mcpauth`: the managed deployer's conditioned storage role reaches every bucket carrying that prefix and every operator can act as the deployer, so a store so named is readable and rewritable by both (the second review of this work, 2026-11-05)", path)
		}
		if strings.Contains(flat, "No project-level storage binding exists anywhere") {
			t.Errorf("%s still says no project-level storage binding exists anywhere: the managed deployer's `fugaroDeployerStorage` is one, conditioned on `fmgd-` (deployer.tf:379), and the claim is what made the store's name wrong", path)
		}
	}
	if !strings.Contains(flattenDoc(readDoc(t, mcpReconciled)), "impersonate the deployer as an operator") {
		t.Errorf("%s: check 8 does not carry the operator-impersonating-the-deployer reading: the store's name keeps that identity off it, and only a live project can show the name did what it was chosen to do", mcpReconciled)
	}

	// And the third reversal: the launch-override fence was ruled and declined
	// on 2026-11-09, and the task channel came and went with it, so the
	// sentences that stated that channel as the design in force are gone from
	// every file and one restored from the version before the reversal fails
	// here. Worth a pin for D922's reason and one of its own: the task channel
	// is what a reader would implement the ceiling from, and the ruling that put
	// it there lasted half a day -- the same gap the D922 restatement left, in
	// the file that states the spend rule rather than the rule for the subtree.
	for _, path := range mcpDocs() {
		flat := flattenDoc(readDoc(t, path))
		for _, stale := range []string{
			"a field of its own, on the run's own task",
			"moved the channel and left the rule as it was",
			"holds no `runWithOverrides`, so nothing it launches reaches the container's environment at all",
			"written into **the run's own task",
			"the ceiling read out of the run's own task",
			"the run's own task carries the ceiling",
		} {
			if strings.Contains(flat, stale) {
				t.Errorf("%s still states the task channel as the design in force (%q): the owner declined the fence later on 2026-11-09 and gave the front door the launcher's permissions, so D924's ceiling rides the execution override its original answer named (`internal/backend/backend.go:124-144`) and nothing about a launch travels in the run's task -- a reader who met the superseded sentence would implement the channel the ruling withdrew", path, stale)
			}
		}
	}
}

// TestDocsMCPServerNamesWhatItDesigns: the names the design fixes are the names
// the documents use.
//
// §0 is the owner's spec copied verbatim, so it keeps the tool name he wrote
// there while the design around it uses the one he answered. That is the one
// place the two disagree on purpose, and a reader who met the disagreement
// without the note would think a tool was missing.
func TestDocsMCPServerNamesWhatItDesigns(t *testing.T) {
	spec := readDoc(t, mcpSpec)
	if !strings.Contains(spec, "- **submit_task**: start a task") {
		t.Errorf("%s no longer carries §0 verbatim: the owner's spec is copied word for word, and %q is how it names the tool", mcpSpec, "submit_task")
	}
	if !strings.Contains(spec, "`spawn_task`") {
		t.Errorf("%s never names `spawn_task`: D931's answer of 2026-11-04 gives the tool that name, and the design's own sections have to use it", mcpSpec)
	}

	for _, path := range mcpDocs() {
		if flat := flattenDoc(readDoc(t, path)); !strings.Contains(flat, "mcpauth") {
			t.Errorf("%s does not name `mcpauth`: D922's answer gives the token records' subtree that name, and four documents that each describe the subtree have to call it the same thing", path)
		}
	}
	// README.md is the index and names the tool only in passing; the three
	// documents that state the design are the ones that have to use his name for
	// it.
	for _, path := range []string{mcpSpec, mcpReconciled, mcpPlan} {
		if flat := flattenDoc(readDoc(t, path)); !strings.Contains(flat, "spawn_task") {
			t.Errorf("%s never names `spawn_task`: D931's answer of 2026-11-04 gives the tool that name, and a document that still calls it `submit_task` is written to an answer that was replaced", path)
		}
	}

	// The launch path is `fugaro run`'s own, named by the two things it reuses:
	// the claim that makes a submit idempotent, and the pre-check that carries
	// the kill switch.
	for _, want := range []string{"internal/runstore/launch.go:112", "internal/budget/precheck.go:58"} {
		if flat := flattenDoc(readDoc(t, mcpSpec)); !strings.Contains(flat, want) {
			t.Errorf("%s does not cite %q: D931's single launch path is the design's answer to a front door that could otherwise spend money a person's launch cannot, and the citation is what makes the claim checkable", mcpSpec, want)
		}
	}
}

// TestDocsMCPServerDisclosesWhatTheCodeDoesNotDo: the places where this
// folder's documents state a control or a bound that no code in the tree
// carries say so in their own words.
//
// All were raised by the review of this branch and all are disclosures rather
// than fixes: the store is specified to write HMAC-keyed hashes and a MAC over
// each record, and it hashes with a plain unkeyed sha256 and writes no MAC
// (M2's row, merged on `main` before this branch); the open registration
// endpoint is accepted under a per-source rate limit and a sweep that no task of
// the plan carried until the owner wrote M12 (and that M12 built); the loser of a rotation race is answered inside a grace
// window, and the endpoint refuses it instead; and the approve step is meant to
// read an identity out of the launcher and operator lists, which M7 reads at the
// MCP endpoint and the approve step still does not -- the reading of the
// published state those lists live in being M7's own exception, and the four
// read tools M8 builds being registered on no binary being M8's, and both of
// those M12 closed. Each exception is disclosed in the section that carries it,
// and the clause the status line carries for it is pinned to a sentence, so that
// neither can be dropped alone. What M12 closed is pinned the same way and for
// the same reason: the record of the gap -- who was owed it, what carried it and
// what the code does now -- is the sentence a later edit has to keep, so a
// document cannot quietly drop the fact that the bound was the wiring task's
// before it was anybody's.
// A document that asserted any of them as a fact would be a security document
// promising a control the code does not perform -- so what is pinned is the
// caveat itself, in the file a reader meets first, and the section that carries
// each as a finding.
func TestDocsMCPServerDisclosesWhatTheCodeDoesNotDo(t *testing.T) {
	spec := flattenDoc(readDoc(t, mcpSpec))
	for _, want := range []string{
		// The keyed hash and the MAC, marked as the design's requirement rather
		// than as what the code does, with the line that hashes without a key.
		"The keyed hashes and the MACs the store is specified to write",
		"Both are designed and not built",
		"the store hashes with a plain unkeyed `sha256` (`ee/coordinator/mcpauth/store.go:503`)",
		// And the two bounds: what was owed, who answered it, and what the task
		// that carried them built. The record is the sentence, because the growth
		// §8 accepts was accepted unbounded while no task carried them.
		"The two bounds the open registration endpoint is accepted under",
		"the owner was owed the assignment of them",
		"until it came the bound was the wiring task's",
		"That task is M12",
		"with the guard deleted and replaced by `TestTheFrontDoorIsServedOnlyWhenEnabled`",
		// And M5b's own: the endpoint's half is built, M-a's first requirement is
		// stated as not met, and the delivery of a flow to the paired device is
		// not -- the half the endpoint waits for and no task of the plan carries.
		// The status line names both as M5b's exceptions and this is the section
		// behind that clause.
		"**and neither is the delivery of a flow to the paired device**",
		"M-a's first requirement, that the approval is the paired device's, is not met on",
		"**The delivery is M12b's**",
		"**and M12 refuses to enable a door without it**",
		// And the one M7 itself leaves unbuilt: the reading of the published
		// state its two lists come from. The seam is in the tree and the
		// reading is not, so the section names both and names its carrier.
		"Where the front door's own two lists are read from",
		"the design says the installation's published state, and the reading is M12's",
		"no implementation of that interface over the published state was in the tree and no task of this plan carried one",
		"`ee/coordinator/mcpauth/roster.go` reads the entry the installation's own module renders onto the front door's revision",
		// And the one M8 itself leaves unserved: the four read tools are
		// built and registered on no binary, so the wiring that would serve
		// them is named, and with it where the slugs it needs come from.
		"the only callers of `RegisterReadTools` and `NewProjectRuns` are this package's own tests and the front door's own wiring",
		"`FUGARO_COORDINATOR_REPOS` the installation already puts on the front door's own service",
		// And the two halves of the flow the review of this branch found
		// promised: the grace window a lost rotation race is answered in, and
		// the launcher and operator lists the approve step is supposed to read
		// an identity out of. What is built answers neither -- M7 reads the
		// lists at the MCP endpoint, and the approve step still mints for any
		// verified address -- so the sentence that would read as the control
		// says instead where it is and is not, which is the reading a later
		// edit must keep.
		"answer's second half is not built",
		"no grace window exists in the tree",
		"The last of the bounds this paragraph used to state is built",
		"at one door and not at the other",
		"M5's approve step still mints a code and a family for any verified Firebase address",
		"that token reaches no tool",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("%s does not state %q: the keyed hash and the MAC, the two bounds the open registration endpoint is accepted under, the reading of the published state the front door's lists come from, the four read tools that are registered on no binary, the grace window a lost rotation race is answered in and the launcher and operator lists the approve step would read an identity out of are all specified in this folder and built nowhere, so a document that dropped the caveat would read as a control the tree performs", mcpSpec, want)
		}
	}

	// M8's exception is a claim about the code, and one the tests of the
	// package it is about would otherwise falsify: they construct the reach and
	// register the tools on it, which "called by nobody, constructed nowhere"
	// stopped being true of. The clause names its callers -- this package's own
	// tests while the door was dormant, and M12's wiring beside them now -- and
	// it is read in both documents that carry it, the spec a reader meets first
	// and the plan a task is written from, because a claim about what the tree
	// does is the one thing here that code can go and check.
	const callers = "the only callers of `RegisterReadTools` and `NewProjectRuns` are this package's own tests and the front door's own wiring"
	for _, path := range []string{mcpSpec, mcpPlan} {
		if !strings.Contains(flattenDoc(readDoc(t, path)), callers) {
			t.Errorf("%s no longer says that %s: the read reach M8 adds is served by the front door's own command and by nothing else, and a sentence that stopped naming the callers would read as a reach something else has", path, callers)
		}
	}

	rec := flattenDoc(readDoc(t, mcpReconciled))
	for _, want := range []string{
		"### The two bounds, and the task that carries them",
		"the store hashes with a plain unkeyed sha256",
		"raised as a finding rather than closed by an edit here",
		// And the §4a paragraph the owner's answer added, which is where the
		// record of the gap and of the task that closed it lives beside the
		// finding it answered.
		"**The owner answered it on 2026-11-11 — the task that carries both bounds is M12, and it is built.**",
		// And M7's own exception, stated where §4a says what every built task
		// still owes: the seam is merged and the reading behind it was nobody's.
		"nothing in the tree implemented it over that state, because no task of the plan carried the reading",
		"the owner wrote one on 2026-11-11 and it is built: M12 below",
		// And M8's, in the same place and the same shape: the four read tools
		// are built and served by no binary, and the wiring that would serve
		// them is carried by no task of the plan -- M5b gated it and is built,
		// so what is missing is the wiring and not the approval.
		"no binary registered them, which was the wiring no task of this plan carried",
		"**M12 is that wiring, and it is built**",
	} {
		if !strings.Contains(rec, want) {
			t.Errorf("%s does not state %q: each gap is raised there as a finding for the owner to assign, and a reconciliation that dropped one would leave the caveat in the spec with nothing behind it", mcpReconciled, want)
		}
	}

	// And the clause in the status line every file carries, which is where a
	// reader meets M12 first: it is pinned here so that dropping it is an edit to
	// a sentence a test reads rather than one the line carries alone, the sections
	// above being what the clause points a reader at. What it has to keep is what
	// M12 carries and the two facts that make it dormant -- the door serves
	// nothing without an installation's own switch, and a build without M12b's
	// delivery refuses to enable one at all.
	const built = "M12 is built — the front door mounted on the service, the reading of the installation's published state its lists come from, M8's four read tools served from a binary and the two bounds the open registration endpoint is accepted under are all its"
	const dormant = "and the door stays dormant until an installation turns it on, which no release writes the flag for yet (D934), because a build without M12b's delivery refuses to enable it (D2126)"
	for _, path := range mcpFolderDocs() {
		flat := flattenDoc(readDoc(t, path))
		if !strings.Contains(flat, built) {
			t.Errorf("%s carries no clause for what M12 built: the front door is mounted on the service with the reading, the four read tools and the two bounds its, and a status line that dropped that would read as a wiring nobody wrote", path)
		}
		if !strings.Contains(flat, dormant) {
			t.Errorf("%s does not say the door is dormant and why: it serves nothing until an installation writes the switch and a build that can deliver the flow exists, and a status line that dropped that would read as a door an owner can turn on today", path)
		}
	}
}

// TestDocsMCPServerCitationsResolve: every file and line these documents cite
// exists. A reconciliation is only worth as much as the code behind it, and a
// citation whose line moved turns a checked finding into an unchecked one with
// no other symptom. The licence table's one citation is read here too: it is
// the line the whole table's claim about the library's surface rests on. The
// gate file is the one file of the folder that cites no line at all -- it stands
// on the table, which is a document rather than a line of code -- so the demand
// that a file cite something is made of the files that stand on the tree.
//
// Existing is the floor and not the demand: the folder's citations into
// internal/budget/rules/rules.go are then read at the line they name
// (mcpRulesCitations), because a number that resolves to a comment is a
// citation that passed the check above while holding nothing. The twelve lines
// the workspace family added to Generate() moved every citation below it, and
// the one test that read its cited text caught one of them.
func TestDocsMCPServerCitationsResolve(t *testing.T) {
	bare := csrBareNames(t)
	for _, path := range mcpFolderDocs() {
		doc := readDoc(t, path)
		// The census first, and independently: how many path-looking tokens
		// carrying a line the document holds at all. The check below has to see
		// at least that many, so a regexp that stopped matching a shape the
		// prose uses fails here rather than quietly checking less.
		census := len(csrCensusRE.FindAllString(doc, -1))
		matches := csrCitationRE.FindAllStringSubmatch(doc, -1)
		if len(matches) < census {
			t.Fatalf("%s holds %d path-looking tokens carrying a line and the citation check matched %d of them: the document cites a shape csrCitationRE no longer knows, so those citations are unchecked",
				path, census, len(matches))
		}
		for _, m := range matches {
			mcpCheckCitation(t, path, m[1], m[2], bare)
		}
		for _, tok := range mcpPlainCitationRE.FindAllString(doc, -1) {
			cut := strings.LastIndex(tok, ":")
			mcpCheckCitation(t, path, strings.TrimSuffix(tok[:cut], "`"), tok[cut:], bare)
		}
		if len(matches)+len(mcpPlainCitationRE.FindAllString(doc, -1)) == 0 && path != mcpGate {
			t.Errorf("%s cites no file and line at all: every document in this folder stands on the code it was reconciled against, so a file the check finds no citation in is a file the check has gone blind on", path)
		}
		t.Logf("%s: %d backticked citations carrying a line, against a census of %d path-looking tokens with one, and %d written without backticks",
			path, len(matches), census, len(mcpPlainCitationRE.FindAllString(doc, -1)))
	}
	// Then the citations into the rules file, read rather than only resolved:
	// a line that exists and carries something else is the one failure the
	// check above cannot see.
	mcpCheckRulesCitations(t)
}

// mcpCheckRulesCitations reads every citation the folder makes into
// internal/budget/rules/rules.go and holds it to the text it names, then counts
// both sides of the table: a citation with no entry behind it is unchecked, and
// an entry with no citation left is a pin that has outlived the claim it was
// written for. The counts are per citation and not per document, because a
// document cited three times with one anchor behind it is one citation held and
// two that are not.
func mcpCheckRulesCitations(t *testing.T) {
	t.Helper()
	lines := coordinatorFileLines(t, mcpRulesCitedPath)
	if lines == nil {
		return
	}
	held := map[string]int{}
	for _, c := range mcpRulesCitations {
		held[c.doc+" "+c.cited]++
		lo, hi := mcpCitedRange(t, c)
		if lo == 0 {
			continue
		}
		if hi > len(lines) {
			t.Errorf("%s cites %s:%s for %s, but the file holds %d lines: a citation past the end names a line that is not there",
				c.doc, mcpRulesCitedPath, c.cited, c.claim, len(lines))
			continue
		}
		if body := strings.Join(lines[lo-1:hi], "\n"); !strings.Contains(body, c.anchor) {
			t.Errorf("%s cites %s:%s for %s, and those lines carry no %q (%s): a citation whose number moved reads as checked while it holds nothing, so the number and the claim behind it have to be the same fact",
				c.doc, mcpRulesCitedPath, c.cited, c.claim, c.anchor, strings.Join(lines[lo-1:hi], " "))
		}
	}
	seen := map[string]int{}
	for _, doc := range mcpFolderDocs() {
		for _, cited := range mcpRulesCitationsIn(readDoc(t, doc)) {
			seen[doc+" "+cited]++
		}
	}
	for key, cited := range seen {
		switch entries := held[key]; {
		case entries == 0:
			t.Errorf("%s cites %s at %s and mcpRulesCitations holds no entry for it: cite the line that carries the claim and name it there, or the next edit to the file moves the number and nothing notices",
				strings.Fields(key)[0], mcpRulesCitedPath, key[strings.Index(key, " ")+1:])
		case entries < cited:
			t.Errorf("%s cites %s at %s %d times and mcpRulesCitations holds %d entries for it: one entry holds one citation, and a citation with none behind it is read by nothing",
				strings.Fields(key)[0], mcpRulesCitedPath, key[strings.Index(key, " ")+1:], cited, entries)
		}
	}
	for key, entries := range held {
		if seen[key] < entries {
			t.Errorf("mcpRulesCitations holds %d entries for %s at %s and the folder cites it %d times: delete the entries no citation is left for, or the next citation of that range is checked against a claim the file has stopped making",
				entries, strings.Fields(key)[0], key[strings.Index(key, " ")+1:], seen[key])
		}
	}
	t.Logf("%s: %d citations into %s, each read at the line it names", strings.Join(mcpFolderDocs(), ", "), len(mcpRulesCitations), mcpRulesCitedPath)
}

// mcpCitedRange turns one entry's citation into the line range it names.
func mcpCitedRange(t *testing.T, c mcpRulesCitation) (int, int) {
	t.Helper()
	lo, hi := c.cited, c.cited
	if cut := strings.Index(c.cited, "-"); cut >= 0 {
		lo, hi = c.cited[:cut], c.cited[cut+1:]
	}
	from, err := strconv.Atoi(lo)
	if err != nil {
		t.Errorf("%s cites %s:%s, whose line is not a number: %v", c.doc, mcpRulesCitedPath, c.cited, err)
		return 0, 0
	}
	to, err := strconv.Atoi(hi)
	if err != nil {
		t.Errorf("%s cites %s:%s, whose range is not two numbers: %v", c.doc, mcpRulesCitedPath, c.cited, err)
		return 0, 0
	}
	return from, to
}

// mcpRulesCitationsIn returns the line or range every citation into the rules
// file names, in the order the text writes them: the full `path:line` form, and
// the shortened `:line` that continues the last path named before it -- which
// is how the folder writes a second citation of one file, and how a reader
// takes it. A shortened reference is attributed to the file named nearest above
// it, so a `:573` after a `rules.json.tmpl:10-13` belongs to the template and
// not to the rules.
func mcpRulesCitationsIn(text string) []string {
	var out []string
	last := ""
	for _, line := range strings.Split(text, "\n") {
		at := 0
		for _, m := range mcpAnyCitationRE.FindAllStringSubmatchIndex(line, -1) {
			last = line[m[2]:m[3]]
			at = m[1]
			if last == mcpRulesCitedPath {
				out = append(out, line[m[4]:m[5]])
			}
		}
		for _, m := range mcpShortCitationRE.FindAllStringSubmatch(line[at:], -1) {
			if last == mcpRulesCitedPath {
				out = append(out, m[1])
			}
		}
	}
	return out
}

// mcpCheckCitation resolves one cited file and line to a line of this tree.
func mcpCheckCitation(t *testing.T, doc, cited, lineRef string, bare map[string][]string) {
	t.Helper()
	file, ok := csrResolveCitation(cited, bare)
	if !ok {
		t.Errorf("%s cites %q, which is not a file in this tree: a reconciliation whose citations have moved is a reconciliation nobody can check", doc, cited)
		return
	}
	line, err := strconv.Atoi(strings.TrimPrefix(lineRef, ":"))
	if err != nil {
		t.Errorf("%s cites %q%s, whose line is not a number: %v", doc, cited, lineRef, err)
		return
	}
	body, err := os.ReadFile("../../" + filepath.FromSlash(file))
	if err != nil {
		t.Errorf("%s cites %q, which could not be read, so the line is unchecked: %v", doc, cited, err)
		return
	}
	// The trailing newline every file ends with is not a line of it: counting it
	// makes a citation to the phantom last line resolve and still pass.
	lines := len(strings.Split(strings.TrimSuffix(string(body), "\n"), "\n"))
	if line < 1 || line > lines {
		t.Errorf("%s cites %q%s, but %s holds %d lines: line %d is past the end of the file, so the citation names a line that is not there",
			doc, cited, lineRef, file, lines, line)
	}
}
