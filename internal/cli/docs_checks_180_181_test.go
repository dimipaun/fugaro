package cli

//fugaro:labels unplaced

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// Checks 180 and 181 — the Bitbucket workspace-token work's owner-run checks —
// as the register writes them.
//
// The work takes the check block 180–189 (docs/bitbucket-workspace-token/
// implementation-plan.md, "Checks this plan takes"). 180, the one workspace or
// project token serving many repositories, is task T1.3's to write and the
// owner's to run in T1.4, once a **Premium** sandbox workspace exists (U6).
// 181, the shared project job end to end and the allow-list refusal at publish,
// at deploy and at the proxy, is task T2.6's, and it landed on 2026-11-16: the
// register now carries its row and its `## Check 181:` section, and this file
// holds both. Both are scripts with a dry driver — 180's is T1.3's, 181's is
// T2.7's, which turned the steps the owner used to type into
// `scripts/live-checks/check181.sh` — so what each number's own registration
// must name is that number's script, its test and the commands its steps are,
// not the block's.
//
// What these tests hold, and why the register needs each one: a check is
// registered by two things — a row in the summary table and a `## Check N`
// section below it — and either half alone is a number a reader cannot use. A
// section without its row is a check nothing points at, and a row without its
// section is a promise of steps that are not written. Nothing in this tree
// asserts that pairing register-wide: the backstop that would
// (`TestChecklistChecksAreGuarded`) is deliberately absent
// (docs_compute_backend_test.go asserts its absence), so each work's own docs
// tests carry the assertion for its own numbers. This file carries it for
// 180–189, and check 180 is the one of them written.
//
// The red step is this file run against a register that has neither half: the
// first failure names the row that is missing, and the second the section.

// bitbucketWorkspaceCheck is one check of the block, with the strings its OWN
// registration has to name in the row and in the section below it. Both checks
// of the block ship as a script with a dry driver and one command with required
// arguments, but each names its own script, its own test and its own commands —
// 180's are `--repo owner/name=<checkout>` pairs and a probe repository, 181's
// are `fugaro project policy publish`, `fugaro update` and `fugaro run --repo`
// — so a shared list of names would pin one check's entry points onto the
// other.
type bitbucketWorkspaceCheck struct {
	number string
	// named is what this check's registration names, in the row and in the
	// section alike: the thing a reader runs the check with.
	named []string
}

// bitbucketWorkspaceRegisterChecks are the checks of this block the register
// writes today. No other number of the block is owed: 182–189 stay unwritten
// until a work claims them.
var bitbucketWorkspaceRegisterChecks = []bitbucketWorkspaceCheck{
	{
		number: "180",
		named: []string{
			bitbucketWorkspaceCheck180Command,
			"scripts/live-checks/check180_test.sh",
		},
	},
}

// bitbucketWorkspaceCheck180Command is the invocation the register documents,
// argument for argument, in the row and in the section below it. The four
// arguments after --installation are required — the script refuses to run
// without the token file, the two repository pairs and the probe repository —
// so a register that names `check180.sh --installation <sandbox>` alone
// documents a command that exits 2 with a usage error before it measures
// anything. The two halves carry the same string, and folding the section's
// whitespace is what lets one constant pin both.
const bitbucketWorkspaceCheck180Command = "scripts/live-checks/check180.sh --installation <sandbox> --token-file <the token file> --repo <owner/name>=<checkout path> --repo <owner/name>=<checkout path> --probe-repo <owner/name>"

// bitbucketWorkspaceCheckRowRE matches a whole register summary row: the line
// whose first cell is the number between two pipes, alone. The `|` after the
// number is what anchors it, so a number cited inside another row's prose is not
// a row of its own. The rest of the line comes with it, because the row is the
// half a reader scans: a check whose script is named only in the section below
// is one a reader has to scroll to find.
func bitbucketWorkspaceCheckRowRE(number string) *regexp.Regexp {
	return regexp.MustCompile(`(?m)^\|\s*` + number + `\s*\|.*$`)
}

// TestDocsChecks180181AreRegistered: each check of the block written today has
// both halves of its registration — a row in the summary table and a `## Check
// N:` section below it — and each half says its own check has not been run, that
// the owner runs it and that no agent runs any step of it. Each half also names
// what its own check is run with, because that is what a registration is for:
// for 180 the script the owner types and the test that drives it dry, for 181
// the three commands its steps are typed from. A section whose steps are a
// second, hand-kept list, or a row that names another check's script, is how the
// register and the steps come to disagree.
func TestDocsChecks180181AreRegistered(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	for _, check := range bitbucketWorkspaceRegisterChecks {
		number := check.number
		row := bitbucketWorkspaceCheckRowRE(number).FindString(register)
		if row == "" {
			t.Errorf("%s's register has no `| %s |` row: Check %s is written below it, and the table is where a reader finds it", liveChecksDoc, number, number)
		} else {
			flatRow := strings.ToLower(flattenDoc(row))
			for _, want := range append([]string{
				// The register's own marker for an owner-run check that has
				// not been run. A row that lost either half reads as something
				// an agent did, on a sandbox.
				"**user-run, not run.**",
				"no agent runs any step of it",
				// The workspace and installation this check must never touch.
				"never `belong`",
			}, check.named...) {
				if !strings.Contains(flatRow, want) {
					t.Errorf("Check %s's row does not say %q: an owner-run check is registered with the label it was run under and what you run it with", number, want)
				}
			}
		}
		heading := "\n## Check " + number + ":"
		i := strings.Index(register, heading)
		if i < 0 {
			t.Errorf("%s has no `## Check %s:` section: the row above points at steps that have to be there", liveChecksDoc, number)
			continue
		}
		// Bounded by the next `## ` heading, so a check written after this one
		// does not widen what is read here.
		section := register[i+1:]
		if end := strings.Index(section, "\n## "); end >= 0 {
			section = section[:end]
		}
		// Flattened and folded, because the register's prose wraps: a section
		// that says "no agent runs any step of\nit" says the same thing as one
		// that fits it on a line, and a pin that missed it would be a pin on the
		// line breaks rather than on the claim.
		flat := strings.ToLower(flattenDoc(section))
		for _, want := range append([]string{
			"**not run.**",
			// The register's own rule for an owner-run check: no agent runs any
			// step of it, and the text has to say so.
			"no agent runs any step of it",
			"never `belong`",
		}, check.named...) {
			if !strings.Contains(flat, want) {
				t.Errorf("Check %s's section does not say %q: the check is owner-run and has not been run, and a section that leaves out either half or what to run it with is one a reader cannot use", number, want)
			}
		}
	}

	// The rows and the sections run in number order, so a reader who follows the
	// table top to bottom meets the sections in the same order.
	at := 0
	for _, check := range bitbucketWorkspaceRegisterChecks {
		number := check.number
		i := strings.Index(register[at:], "\n## Check "+number+":")
		if i < 0 {
			t.Errorf("%s writes Check %s's section out of order: the block reads in the order the numbers give", liveChecksDoc, number)
			continue
		}
		at += i
	}
}

// TestDocsCheck181IsRetired: Check 181 measured profile keys and two publish-side
// refusals that are gone, so the register keeps its row and section as one
// retired line and the script and its dry driver are deleted.
func TestDocsCheck181IsRetired(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	row := bitbucketWorkspaceCheckRowRE("181").FindString(register)
	if !strings.Contains(row, "**RETIRED.**") || strings.Contains(strings.ToUpper(row), "NOT RUN") {
		t.Errorf("Check 181's row is not the retired line: %q", row)
	}
	i := strings.Index(register, "\n## Check 181:")
	if i < 0 {
		t.Fatalf("%s has no `## Check 181:` section to say it is retired", liveChecksDoc)
	}
	section := register[i+1:]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	if !strings.Contains(section, "**RETIRED.**") || strings.Contains(strings.ToUpper(section), "NOT RUN") || strings.Contains(section, "check181.sh") {
		t.Errorf("Check 181's section is not the retired line: %q", section)
	}
	for _, f := range []string{"check181.sh", "check181_test.sh"} {
		if _, err := os.Stat("../../scripts/live-checks/" + f); err == nil {
			t.Errorf("scripts/live-checks/%s still exists: Check 181 is retired", f)
		}
	}
}

// TestDocsCheck180StatesWhatOnlyATokenSettles: the section has to carry the
// readings the check exists for — U1–U5 and U7 of the reconciliation, none of
// which any hermetic test can make — in the words the operator follows, because
// T1.4 is the owner running this section and no other document holds its steps.
// Each sentence here is one no offline run can produce: what the token's own
// identity is, whether the scopes are enough to approve and merge, what a
// repository added to the Bitbucket project afterwards does, and what a second
// machine without the allow-list entry plans.
func TestDocsCheck180StatesWhatOnlyATokenSettles(t *testing.T) {
	register := readDoc(t, liveChecksDoc)
	i := strings.Index(register, "\n## Check 180:")
	if i < 0 {
		t.Fatalf("%s has no `## Check 180:` section: this test reads the section's own claims, and the registration test above is the one that says it is missing", liveChecksDoc)
	}
	section := register[i+1:]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	flat := flattenDoc(section)
	for _, want := range []string{
		// The credential the check is about (D461), and the scopes it must
		// carry to be enough (F3).
		"a **project access token** with `repository:write` and `pullrequest:write`",
		// The store, and the allow-list behind it: accepted here is what says
		// the local config's `project_secrets.bitbucket-token` entry names the
		// repositories the token is meant for.
		"`fugaro creds set bitbucket-token < <token-file>`",
		// U1: the clone and the push, with the username Bitbucket's own
		// documentation gives for a token.
		"`x-token-auth`",
		// U2, both halves: the run's pull request is authored by the token, and
		// `GET /2.0/user` is what the token answers about itself.
		"`TestLiveBitbucket`",
		"`GET /2.0/user`",
		// U4: approve and merge, which only the scopes settle.
		"approve and merge",
		// How the run's own row is read: `fugaro run` returns at launch, so
		// the script has to wait for a final row rather than read the row the
		// launch left behind — the reading the check exists for is the run's,
		// and an in-flight row has no push and no pull request in it.
		"it polls the listing until the row for the run it just launched",
		// U3: a repository created in the Bitbucket project after the
		// allow-list was written.
		"added to the Bitbucket project afterwards",
		// The rotation (F3), and the reading it turns on. The revocation is the
		// half that makes the run after it a reading: with the old value still
		// accepted, a run that pushes proves nothing about the new version, so
		// the section has to say that the script waits for the refusal and that
		// the row is UNVERIFIED without it.
		"the next run uses the new version",
		"the script does not launch that run until it has seen the refusal",
		"`CHECK180_ROTATION_SECONDS`",
		"the rotation's row reads **UNVERIFIED**",
		// U5 and D467: the second machine, and the command that shows what it
		// would do without the entry.
		"`fugaro update --plan-only` **without** copying the `project_secrets` entry",
		// The second machine's credentials, BY PATH: the step runs the CLI in a
		// scratch home, so an ADC the check did not name would be looked for
		// there and found nowhere -- and the step's row has to say which flag
		// names the directory rather than report a pass it cannot make.
		"`--gcloud-config <dir>`",
		"**no credential is copied** into the scratch home",
		// What the script's installation guard actually is. The reader decides,
		// from this paragraph, whether to point at an installation a check that
		// stores a project-wide secret, launches billed runs, pushes and merges
		// pull requests: the script refuses `belong` by name and stops when the
		// installation `fugaro doctor --project` reports is not the one typed,
		// and that is all — a sentence promising more is a guard the reader
		// relies on and the script does not have.
		"it accepts **any** installation the doctor agrees with, and only `belong` is refused outright",
		// How the verdict is read. A step that could not verify its criterion
		// has to make the block's last line say so: an UNVERIFIED row inside a
		// block that exits 0 reads as a pass, which is exactly the way this
		// check would lie about the token.
		"only an all-PASS block is a PASS",
		"`CHECK 180 RESULT: PASS (exit 0)`",
		"`INCOMPLETE (exit 3)`",
		"`UNVERIFIED`",
		// U6, settled: the Premium sandbox workspace is the owner's own
		// `dimi_bmb`, and it is the `--workspace` the script defaults to. This
		// sentence used to read "no Premium sandbox workspace is known", which
		// is what made the check unrunnable rather than unmeasured.
		"the Premium sandbox workspace is the owner's own **`dimi_bmb`**",
		"`--workspace`",
	} {
		if !strings.Contains(flat, strings.Join(strings.Fields(want), " ")) {
			t.Errorf("Check 180's section does not say %q: the check is the only place these facts are ever measured, and T1.4 runs this section", want)
		}
	}
}
