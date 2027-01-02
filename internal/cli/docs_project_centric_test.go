package cli

//fugaro:labels unplaced

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// TestChecklistHasCheck52: docs/gcp-live-checklist.md must carry the UNVERIFIED
// questions phase 3 depends on (design project-centric.md §13 and §4.5; plan
// 2026-10-14-project-centric.md Task 3.0) as one owner-run, not-yet-run,
// sandbox-only check numbered 52 — with its row in the check list and Check
// 43's guard block (the three hard stops and the project pinning) inside its
// section, so a reader cannot mistake it for something CI covers and no step
// of it can run against a project other than fugaro-dev.
//
// U1 is not a probe any more: the owner ruled it on 2026-10-15 (a Bitbucket
// credential cannot be scoped to one project's repositories), so the step is a
// record of that ruling with no commands, and the assertions below fail if the
// dead probe — its token, its scratch workspace, its projects and repositories
// — comes back.
//
// The owner runs this document against real accounts, so the assertions below
// are deliberately per-line: each is a fact the section must state (a stop it
// can take, a flag a command must carry, a FACT it records, a step of its
// Restore), and each of the hand mutations the review named fails one of them
// — deleting a flag, reintroducing a removed command, or dropping a safety
// stop fails here rather than passing on the section's heading alone.
//
// Two mutations of the row's wording were verified, run and restored: the
// status marker back to "**NOT RUN**" — the claim the review found false, since
// the owner ran the three probes on 2026-10-16 → FAIL, and the U3 answer
// weakened from "**yes, the condition is honoured**" to "**yes, the condition
// is expected**" → FAIL.
func TestChecklistHasCheck52(t *testing.T) {
	const path = "../../docs/gcp-live-checklist.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	// The heading itself carries the four markers the plan's Task 3.0 fixes
	// ("installation fugaro, sandbox only, never belong; run by you") and the
	// run that answered the three probes, so it is asserted as a whole rather
	// than as substrings that would also pass on the heading alone. The
	// status marker is the run and not "NOT RUN": the owner ran U2, U3 and U4
	// on 2026-10-16, and a heading that read "NOT RUN" would be the same false
	// claim this test was rewritten to catch.
	const heading = "## Check 52: the four probes phase 3 depends on (installation fugaro, sandbox only, never belong; run by you; RUN 2026-10-16: U2 accepted, U3 honoured, U4 no quota — see the result at the end of the section)"
	section := docSection(t, path, doc, heading)
	// The section's body, with the heading line stripped: the constraints must
	// live in the sentences that carry them, not only in the title.
	body := section
	if i := strings.Index(body, "\n"); i != -1 {
		body = body[i+1:]
	}
	chk52MustContain(t, body, "body", []string{
		"no agent creates a credential, no agent runs a live step",
		"no step of this check creates a token for the `edgeappinc` workspace or probes any repository that is not a scratch repository created for the probe",
		"you run every command",
		"**Never `belong`**",
		"Never run this against `belong`, never create a `edgeappinc` workspace token",
	})

	// Its row in the check list (the summary table), not only the section.
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| 52 |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("the check list has no Check 52 row")
	}
	chk52MustContain(t, row, "row", []string{
		// Three override executions can run, and the row names exactly the three:
		// (a)'s reference call, (c)'s literal comparison, and the length-only run
		// when the container's command is a shell. (b) is a template-level
		// `--update-secrets` update and the bare `gcloud run jobs execute` carries
		// no override, so neither is one — "two" undercounted the three and "four"
		// counted a call that is not an override.
		"**three** override executions on the sandbox job",
		"the bare `gcloud run jobs execute` carries no override at all",
		"fugaro-chk52-probe",
		"fugaro-probe-in",
		"fugaro-other-probe",
		// U1 is answered by ruling: the row must say so, and must not promise a
		// Bitbucket credential, project or scratch repository.
		"no longer a probe",
		"nothing on the Bitbucket side",
		// And the row must carry the run that answered it, with the three
		// answers and not the question again. It said "the UNVERIFIED questions
		// phase 3 depends on, written and answered before any phase 3 code" —
		// a sentence an owner reads as a result — and this test used to pin it
		// to "**NOT RUN**", which was true when it was written and false from
		// 2026-10-16, when the owner ran U2, U3 and U4. The plan's own words
		// are "they are answered before any phase 3 code is written" — a
		// requirement — and the row now says which run answered them, with the
		// three results, in the same breath as that requirement.
		"written and **RUN 2026-10-16**",
		"before any phase 3 code was written",
		"**U2**",
		"**accepted, the reference works**",
		"**U3**",
		"**yes, the condition is honoured**",
		"**U4**",
		"**no service-account quota**",
	})
	// The section's own record of the run, which is what every other document
	// cites rather than restating the question as open: the block, its date and
	// one line per probe, each carrying that probe's answer.
	chk52MustContain(t, body, "body", []string{
		"### Result of the 2026-10-16 run",
		"**U2 — accepted.**",
		"**U3 — yes, the condition is honoured.**",
		"**U4 — no service-account quota.**",
	})
	// A statement that the check has not run is the false claim the review
	// found in four files; in this document the row and the section are where
	// it would come back, so neither may carry it.
	for what, text := range map[string]string{"row": row, "section": section} {
		if strings.Contains(text, "NOT RUN") {
			t.Errorf("docs/gcp-live-checklist.md's Check 52 %s says NOT RUN: the owner ran the three probes on 2026-10-16 (U2 accepted, U3 honoured, U4 no quota), and the result is recorded at the end of the section", what)
		}
	}
	// And the design that rests its Secret Manager half on U3 must carry the
	// same answer: it is one of the places the review found saying the check
	// had never run. The two phrases are asserted separately because the
	// design wraps the line between them.
	if design, err := os.ReadFile("../../docs/managed-deployer-fence/spec.md"); err == nil {
		for _, want := range []string{"RUN 2026-10-16 and answered yes", "the condition is honoured"} {
			if !strings.Contains(string(design), want) {
				t.Errorf("docs/managed-deployer-fence/spec.md no longer records Check 52's U3 as %q: the design's Secret Manager half rests on that answer, and the review found this file saying the check had never run", want)
			}
		}
	} else {
		t.Fatal(err)
	}
	for _, dead := range []string{"scratch Bitbucket", "project access token", "fugaro-probe-1"} {
		if strings.Contains(row, dead) {
			t.Errorf("the Check 52 row still describes U1 as a running probe (%q)", dead)
		}
	}
	// The row's count of override executions, both halves: the miscounts are
	// what a reader plans the check's blast radius from, and neither the
	// undercount ("two") nor the overcount ("four") names a call the section
	// actually sends.
	if strings.Contains(row, "four override executions") || strings.Contains(row, "two override executions") {
		t.Error("the Check 52 row miscounts the override executions: the section sends three (the reference call, the literal comparison and the length-only run)")
	}

	// Check 43's guard block inside the section — the three hard stops and
	// the project pinning, not merely a ${P:?...}.
	chk52MustContain(t, section, "section", []string{
		"P=fugaro-dev",
		`[ "$P" = fugaro-dev ] && [ -n "$L" ] \`,
		`|| { echo "Check 52 stopped: re-run the whole setup block`,
		`fugaro doctor --project fugaro --all | grep -q '^project: .*(GCP fugaro-dev,'`,
		`|| { echo "Check 52 stopped: this is not the fugaro-dev installation" >&2; exit 1; }`,
		`git remote get-url origin | grep -Eq '[:/]edgeappinc/fugarosandbox(\.git)?$'`,
		`|| { echo "Check 52 stopped: this checkout's origin is not the sandbox" >&2; exit 1; }`,
	})

	// U1 is dead as a step: the section must record the owner's ruling, must
	// carry no command that creates or reads a credential, and must name no
	// Bitbucket repository at all. Every one of these fails if the probe comes
	// back.
	chk52MustContain(t, section, "section", []string{
		"### 2. U1 — answered by the owner's ruling; no probe",
		"**OWNER RULING, 2026-10-15 — \"probe U1: cannot be scoped\".**",
		"Bitbucket stays on the per-repository path",
		// The ruling's consequences, which the plan carries in the same words
		// (Task 3.0 step 2, the §13 map and "Accepted as deferred"): Bitbucket
		// has no project-wide credential, so a shared job has nothing to hold
		// for it, the phase's shared jobs are GitHub's, and the one step the
		// ruling lands in is Task 3.7's live check. The section used to say
		// "D5 stays exactly as the design already has it" while the design's
		// D5 row still read "First-class in phase 3, via a project-wide
		// Bitbucket access token" — the opposite of the ruling, and the reason
		// the plan's design-amendments list now owes a D5 amendment.
		"**Phase 3's shared project jobs serve GitHub repositories.**",
		"plan Tasks 3.1 to 3.7 proceed as written",
		"Check 53 runs the GitHub path and its FACT says so",
		"**D5 no longer reads \"first-class in phase 3\", and the design is amended to record that.**",
		"the plan carries the amendment that puts the ruling in both",
		"**This step has no commands, and it creates and probes nothing.**",
		"**FACT:** the ruling in the owner's own words, with its date",
		"no credential, project or repository was created for U1",
	})
	var u1 string
	if i := strings.Index(section, "### 2. U1 —"); i != -1 {
		j := strings.Index(section[i:], "### 3. U2 —")
		u1 = section[i : i+j]
	} else {
		t.Fatal("the Check 52 section has no U1 step")
	}
	for _, dead := range []string{
		"PROBE_WS", "OUT_WS", "PROBE_PROJECT", "OUT_PROJECT", // the scratch scope's variables
		"PROBE_TOKEN", "GIT_ASKPASS", "credential.helper", // the credential path
		"bitbucket.org", "git remote", "ls-remote", "security find-internet-password",
		// The claim that the design needs no amendment, which is false while
		// its D5 row reads "First-class in phase 3, via a project-wide
		// Bitbucket access token": the plan owes a D5 amendment (Task 0.5).
		"D5 stays exactly as the design already has it",
	} {
		if strings.Contains(u1, dead) {
			t.Errorf("the Check 52 U1 step still carries the dead probe (%q): it is a record of the ruling, with no commands", dead)
		}
	}

	// T2.6's dated note, under §2 (2026-11-16), and the shape it has to have.
	// The section's own bans above are why the note cannot restate what changed:
	// it names the rulings and points at the work's own folder instead. What it
	// must not do is leave the record reading as the live one — the 2026-10-15
	// ruling was amended on 2026-11-16, the later rulings are D460–D462 and
	// D2302, and the shared job those settled had Check 181, now retired.
	flatU1 := strings.Join(strings.Fields(u1), " ")
	for _, want := range []string{
		"**Amended 2026-11-16: the ruling's second half has moved, and the first has not.**",
		"the rulings **D460–D462**",
		"**D2302**",
		"(bitbucket-workspace-token/reconciliation-secrets-brokering.md)",
		"(shared-jobs-default/spec.md)",
		"was **Check 181**, now retired",
		"no project-wide credential is scoped to a set of repositories",
	} {
		if !strings.Contains(flatU1, strings.Join(strings.Fields(want), " ")) {
			t.Errorf("Check 52's U1 step does not carry T2.6's dated note (%q): the ruling this step records was amended on 2026-11-16, and a section that still reads as the live one is how a reader takes the 2026-10-15 reading for the current one", want)
		}
	}
	// And no command anywhere in the section is a git command: the check reads
	// and writes no repository, so the whole credential-helper machinery
	// (K1) is gone with the probe it protected.
	for _, line := range sectionCommands(section) {
		// The guard's own origin assertion is the one git command left, and it
		// is one of the three hard stops: it reads the sandbox checkout's
		// remote, not a repository this check would touch.
		if strings.HasPrefix(line, "git ") && !strings.HasPrefix(line, "git remote get-url origin") {
			t.Errorf("the Check 52 section still runs a git command, and no step touches a repository any more: %q", line)
		}
	}
	for _, dead := range []string{
		"credential.helper", "git credential fill", "ASKPASS", "PROBE_TOKEN", "bitbucket.org",
		"scratch workspace", "project access token",
	} {
		if strings.Contains(section, dead) {
			t.Errorf("the Check 52 section still carries the dead U1 credential machinery (%q)", dead)
		}
	}

	// I-b: the prompt works in bash and zsh alike; `read -p` is bash-only. The
	// token prompt is gone with U1 — the throwaway secret value is the only
	// thing this check ever types, and it is never echoed.
	chk52MustContain(t, section, "section", []string{
		`read -rs THROWAWAY`,
		`: "${THROWAWAY:?a throwaway value you typed}"`,
	})
	if strings.Contains(section, "read -p ") {
		t.Error("the Check 52 section prompts with read -p, which is bash-only (zsh: no coprocess)")
	}

	// Each throwaway secret is created only if it is the one that is gone
	// (review 5): the NEED test above it decides whether to *prompt*, and a
	// re-run after a partial cleanup — a failed or interrupted run leaves one
	// of the two deleted and the other in place — would stop with
	// ALREADY_EXISTS on the survivor and never reach step 1. So every create
	// is introduced by its own describe and `||`.
	chk52MustContain(t, section, "section", []string{
		`gcloud secrets describe "${PROBE_IN:?}" --project="${P:?}" >/dev/null 2>&1 \`,
		`gcloud secrets describe "${PROBE_OUT:?}" --project="${P:?}" >/dev/null 2>&1 \`,
		`|| printf '%s' "${THROWAWAY:?}" | gcloud secrets create "${PROBE_IN:?}"  --project="${P:?}" --data-file=-`,
		`|| printf '%s' "${THROWAWAY:?}" | gcloud secrets create "${PROBE_OUT:?}" --project="${P:?}" --data-file=-`,
	})
	for _, line := range strings.Split(section, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), `printf '%s' "${THROWAWAY:?}" | gcloud secrets create`) {
			t.Errorf("the Check 52 section creates a probe secret unconditionally, so a re-run after a partial cleanup stops on ALREADY_EXISTS: %q", strings.TrimSpace(line))
		}
	}

	// I-a: the baseline is recorded once and never overwritten, or Restore's
	// diff compares the job with itself.
	chk52MustContain(t, section, "section", []string{
		"already recorded, not overwriting",
		`[ -e "${CHK52_TMP:?}/job-before.json" ]`,
	})

	// I-d: IAM propagation, and the API the impersonated reads need.
	chk52MustContain(t, section, "section", []string{
		`gcloud services enable iamcredentials.googleapis.com --project="${P:?}"`,
		`for i in $(seq 1 12); do`,
		`sleep 10`,
		`if [ "$INSIDE" = ok ]; then`,
	})

	// I-e: one FACT line per step, each pinned by its own sentence.
	chk52MustContain(t, section, "section", []string{
		"**FACT:** the recorded job env (names, never values)",
		"**FACT:** the ruling in the owner's own words, with its date",
		"**FACT:** whether the execution-level override is accepted and whether the referenced value arrives (the length, never the value)",
		"If (a) is refused, the API's own error (its status, code and message) is the FACT",
		"**FACT:** the two exit statuses (`inside` after the poll window, `outside` only once `inside` was `ok`)",
		"**which condition was in place when the inside read succeeded** — `with-type` or `no-type`",
		"**FACT:** the sandbox project's current service-account count and the quota it is counted against **as the API reports it**",
	})

	// The Restore: every artifact the check created is named with the command
	// that removes it. A Restore that stops after the first command leaves the
	// conditional grant, the probe account, a probe secret or a mode-700
	// directory of the job's plain env values behind.
	chk52MustContain(t, section, "section", []string{
		`gcloud run jobs describe "${SANDBOX_JOB:?}" --project="${P:?}" --region="${L:?}" --format=json > "${CHK52_TMP:?}/job-after.json"`,
		`diff <(jq -S '.spec.template' "${CHK52_TMP:?}/job-before.json") <(jq -S '.spec.template' "${CHK52_TMP:?}/job-after.json")`,
		`gcloud run jobs update "${SANDBOX_JOB:?}" --project="${P:?}" --region="${L:?}" --remove-secrets=PROBE_REF`,
		`gcloud projects remove-iam-policy-binding "${P:?}"`,
		`--condition="${PROBE_COND:?}"`,
		`gcloud iam service-accounts remove-iam-policy-binding "${PROBE_SA:?}" --project="${P:?}"`,
		`--role="roles/iam.serviceAccountTokenCreator"`,
		`gcloud secrets delete "${PROBE_IN:?}" --project="${P:?}" --quiet`,
		`gcloud secrets delete "${PROBE_OUT:?}" --project="${P:?}" --quiet`,
		`gcloud iam service-accounts delete "${PROBE_SA:?}" --project="${P:?}" --quiet`,
		`rm -rf "${CHK52_TMP:?}"`,
		// The conditional grant is removed with whichever condition is bound:
		// step 4's fallback may have replaced the type term's.
		`--condition="${PROBE_COND_NOTYPE:?}"`,
		// Nothing to restore on the Bitbucket side, and the section must say so
		// rather than list a cleanup that never happens.
		"**And there is nothing to restore on the Bitbucket side.**",
		"there is no scratch repository to delete, no project to remove and no token to revoke",
		// The evidence is the plan-only run, not the template diff alone.
		`fugaro update --plan-only --project fugaro   # in the sandbox checkout: must report NO change to the job's template`,
		"**FACT:** that the second diff is empty **and** that the plan-only run reports nothing to change",
	})
	// The Restore's job check happens twice: once against the drift U2(b)
	// added, once after --remove-secrets. With only the first pair the job is
	// never compared with step 1's baseline again.
	// The diff is over the template, never the whole describe: the two `run
	// jobs update` calls bump metadata.generation and the status conditions, so
	// a whole-object diff can never come out empty and the second one — the
	// Restore's evidence — would always report drift.
	if n := strings.Count(section, `diff <(jq -S '.spec.template' "${CHK52_TMP:?}/job-before.json") <(jq -S '.spec.template' "${CHK52_TMP:?}/job-after.json")`); n != 2 {
		t.Errorf("the Check 52 section diffs the job's template against step 1's baseline %d times, want 2 (before and after --remove-secrets)", n)
	}
	if strings.Contains(section, `diff "${CHK52_TMP:?}/job-before.json" "${CHK52_TMP:?}/job-after.json"`) {
		t.Error("the Check 52 section diffs the whole job JSON, which the updates' own generation bump makes non-empty even when the template is restored")
	}
	// Restore runs from a fresh shell, and the guard block defines only P and
	// L: the step's variables block is what defines SANDBOX_JOB, PROBE_SA,
	// PROBE_IN, PROBE_OUT, PROBE_COND and CHK52_TMP. Without re-running it the
	// first command aborts on ${SANDBOX_JOB:?} and nothing is restored.
	chk52MustContain(t, section, "section", []string{
		"**First re-run the guard block and the step's variables block, in that order**",
		"the step's variables block defines `SANDBOX_JOB`, `SANDBOX_JOB_SA`, `SANDBOX_BUCKET`, `NUMBER`, `PROBE_SA`, `PROBE_IN`, `PROBE_OUT`, `PROBE_COND`, `PROBE_COND_NOTYPE` and `CHK52_TMP`",
		"**Then the job**",
	})
	// The two blocks come before the job, not after it (review 4): the job's
	// first command aborts on ${SANDBOX_JOB:?} until they have run, so a Restore
	// that sends the reader to the job first restores nothing. The old order —
	// "The job first ... Then re-run the guard block" — fails here.
	if i, j := strings.Index(section, "**First re-run the guard block and the step's variables block, in that order**"),
		strings.Index(section, "**Then the job**"); i == -1 || j == -1 || i > j {
		t.Error("the Check 52 section's Restore names the job before the guard block and the step's variables block, which the job's first command needs: the job cannot come first")
	}
	if strings.Contains(section, "**The job first**") {
		t.Error("the Check 52 section's Restore still puts the job before the blocks that define its variables")
	}
	// Restore runs from a fresh shell: OWNER is set in step 4's block only, so
	// the removal of the token-creator grant must default it here too.
	if !strings.Contains(section, `OWNER=${OWNER:-$(gcloud auth list`) {
		t.Error("the Check 52 section's Restore does not default OWNER for a fresh shell")
	}

	// U2: the execution-level override is the API's jobs.run, never a gcloud
	// flag; the execution's name comes from the run's own operation metadata,
	// never a racy --limit=1 listing; and the container override carries args
	// or clearArgs, never both. The checks are over the section's command
	// lines, since the prose says why those spellings are wrong.
	for _, line := range sectionCommands(section) {
		switch {
		case strings.Contains(line, "--overrides"):
			t.Errorf("the Check 52 section has a command using `gcloud run jobs execute --overrides`, which does not exist: %q", line)
		case strings.Contains(line, "--limit=1"):
			t.Errorf("the Check 52 section has a command naming the execution from a --limit=1 listing, which a concurrent run can race: %q", line)
		case strings.Contains(line, "clearArgs"):
			t.Errorf("the Check 52 section has a command setting clearArgs alongside args, which asks for two contradictory things: %q", line)
		}
	}
	if strings.Contains(section, `"clearArgs"`) {
		t.Error("the Check 52 section's JSON override body sets clearArgs alongside args")
	}
	chk52MustContain(t, section, "section", []string{
		`jobs/${SANDBOX_JOB:?}:run`,
		`OPERATION=$(jq -r '.name // empty' "${CHK52_TMP:?}/run-a.json")`,
		`jq -r '.metadata.name // empty'`,
		`internal/backend/gcp/run.go`,
		`"value":"plain-literal"`,
		// A refusal is an answer, not a stop: (a) branches on the API's error
		// so (b), (c), U3 and U4 still run, and nothing aborts on a missing
		// execution name.
		`if jq -e '.error' "${CHK52_TMP:?}/run-a.json" >/dev/null 2>&1; then`,
		`echo "U2(a): the API REFUSED the secret-reference override. Record this error as the FACT and go on:"`,
		`if [ -n "${EXEC:-}" ]; then`,
		// The refusal's status is inside .error (review 4): the API's error body
		// is {"error":{code,message,status}}, so a top-level `.status` prints
		// null and the FACT would record `"status": null` as the API's answer.
		`jq -c '{status: .error.status, code: .error.code, message: .error.message}' "${CHK52_TMP:?}/run-a.json"`,
		// (c)'s own response is read and printed too, not merely written: the
		// comparison's result — accepted or refused — was never shown, so the
		// FACT's "what the plain-literal comparison does" had no input.
		`if jq -e '.error' "${CHK52_TMP:?}/run-c.json" >/dev/null 2>&1; then`,
		`echo "U2(c): the same call with a plain literal value was REFUSED — record this error:"`,
		`jq -c '{status: .error.status, code: .error.code, message: .error.message}' "${CHK52_TMP:?}/run-c.json"`,
		`jq -c '{name, done}' "${CHK52_TMP:?}/run-c.json"`,
		// The executions these override calls start fail by design: the image's
		// own CMD is `fugaro exec`, and the run it executes is named by
		// FUGARO_RUN, which only the launcher's override sets. Without the
		// sentence, a reader takes the failed execution for the probe's answer.
		"An execution these override calls start is expected to end as a *failed* run, and that is not the probe's answer",
		"the base image's `CMD [\"fugaro\", \"exec\"]` (`images/base/Dockerfile:338`)",
		"the failure of these executions' own tasks recorded as the expected outcome, not as the answer",
	})

	// The section's code citations, resolved against the tree by the SYMBOL
	// they name: the response's Operation metadata is read in
	// internal/backend/gcp/run.go, and a section that pins a line instead is
	// one merge away from sending a reader to code that is not the field the
	// step reads back.
	checkCitations(t, section, "Check 52 section", chk52Citations)
	chkNoLineCites(t, section, "Check 52 section")
	if strings.Contains(section, `jq -c '{status, code:`) {
		t.Error("the Check 52 section prints the refusal's status from the response's top level, where it is null: the API's error body carries it inside .error")
	}
	if strings.Contains(section, `: "${EXEC:?`) {
		t.Error("the Check 52 section aborts when (a)'s operation reports no execution name: a refused override is the likely answer, and its error is the FACT, not a stop")
	}
	// (a)'s poll is guarded on the operation name (review 5): a response that
	// is neither an error body nor an operation — a curl that never reached the
	// API, a body jq cannot parse — leaves OPERATION empty, and `${OPERATION:?}`
	// in the poll would stop the whole shell, so (b), (c), U3 and U4 would
	// never run and the FACT would be missing most of its steps. The test used
	// to pin only the `${EXEC:?}` sibling, which is why the gap survived: what
	// has to come first is the empty test, then the poll.
	if i, j := strings.Index(section, `if [ -z "$OPERATION" ]; then`), strings.Index(section, "${OPERATION:?"); i == -1 || j == -1 || i > j {
		t.Error("the Check 52 section polls with ${OPERATION:?...} without first testing the operation name for empty: a transport or parse failure would abort the shell and (b), (c), U3 and U4 would never run")
	}
	chk52MustContain(t, section, "section", []string{
		`if [ -z "$OPERATION" ]; then`,
		`echo "U2(a): the response carried no operation name — a transport or parse failure, not the API's answer. Record what came back, and go on:"`,
		`head -c 400 "${CHK52_TMP:?}/run-a.json"; echo`,
	})

	// The three read-backs are v1 JSON paths, because `gcloud run jobs describe`
	// and `gcloud run jobs executions describe` force the v1 API
	// (version_override='v1', surface/run/jobs/describe.py:78 and
	// surface/run/jobs/executions/describe.py:80 in gcloud 588.0.0): a v1 Job
	// nests the revision at spec.template.spec.template.spec, a v1 Execution at
	// spec.template.spec with no top-level `template`. The v2-shaped spellings
	// print '' and null, so SANDBOX_JOB_SA would stay empty and the override
	// read-back would record "not visible" — the section's own FACT input.
	chk52MustContain(t, section, "section", []string{
		`--format='value(spec.template.spec.template.spec.serviceAccountName)'`,
		`--format='value(spec.template.spec.template.spec.containers[0].command)'`,
		`--format=json | jq '.spec.template.spec.containers[0].env'`,
		// And the read-back's argument is the bare execution ID (review 4):
		// `gcloud run jobs executions describe` resolves it through the
		// `run.namespaces.executions` concept spec, which parses a bare ID and
		// never the full resource path EXEC holds, so the full name stops with
		// "Cannot find execution [...]" before any request.
		`gcloud run jobs executions describe "${EXEC##*/}" \`,
	})
	for _, full := range []string{
		`executions describe "${EXEC:?`,
		`executions describe "${EXEC}"`,
		`executions describe "${EXEC:-}`,
	} {
		if strings.Contains(section, full) {
			t.Errorf("the Check 52 section describes the execution by its full resource name (%q), which the v1 `executions describe` surface cannot parse: use ${EXEC##*/}", full)
		}
	}
	for _, v2 := range []string{
		`--format='value(template.template.serviceAccountName)'`,
		`--format='value(template.template.containers[0].command)'`,
		`jq '.template.containers[0].env'`,
	} {
		if strings.Contains(section, v2) {
			t.Errorf("the Check 52 section reads a v2 JSON path (%q) off the v1 resource gcloud prints, so it prints empty or null", v2)
		}
	}

	// U3: the condition names the project NUMBER (a project ID never matches),
	// never the ID; the reads are impersonated and send the payload to
	// /dev/null; and extracting the accessor grant before U2 is a step.
	if strings.Contains(section, "projects/${P:?}/secrets/") {
		t.Error("the Check 52 section writes the IAM condition with the project ID; Secret Manager resources are named by project NUMBER")
	}
	chk52MustContain(t, section, "section", []string{
		`PROBE_COND="expression=resource.name.startsWith('projects/${NUMBER:?}/secrets/fugaro-probe')`,
		// versions.access is evaluated on a SecretVersion, so a type term that
		// accepted only .../Secret would deny the inside read and record a
		// false "not honoured".
		`(resource.type == 'secretmanager.googleapis.com/Secret' || resource.type == 'secretmanager.googleapis.com/SecretVersion')`,
		`PROBE_COND_NOTYPE="expression=resource.name.startsWith('projects/${NUMBER:?}/secrets/fugaro-probe'),title=chk52-probe-prefix-notype"`,
		`COND_USED=with-type`,
		`--condition="${PROBE_COND_NOTYPE:?}"`,
		`gcloud secrets add-iam-policy-binding "${PROBE_IN:?}" --project="${P:?}"`,
		`--role="roles/secretmanager.secretAccessor"`,
	})
	if strings.Contains(section, `resource.type == 'secretmanager.googleapis.com/Secret',title`) {
		t.Error("the Check 52 section's condition accepts only Secret, not SecretVersion: versions.access is evaluated on a SecretVersion, so the inside read would be denied")
	}
	if n := strings.Count(section, `--impersonate-service-account="${PROBE_SA:?}"`); n < 2 {
		t.Errorf("the Check 52 section has %d impersonated secret reads, want at least 2 (inside and outside)", n)
	}
	if n := strings.Count(section, `--out-file=/dev/null`); n < 2 {
		t.Errorf("the Check 52 section sends %d secret payloads to /dev/null, want at least 2", n)
	}

	// U3's fallback is only run when the inside read was denied, and it says
	// which condition was in place: a denial under the type term must never be
	// recorded as the name prefix's.
	if !strings.Contains(section, `if [ "$INSIDE" != ok ]; then`) {
		t.Error("the Check 52 section has no fallback for a denied inside read, so a type term that does not match a SecretVersion would be recorded as the prefix term failing")
	}

	// The closing paragraph, which is what the owner reads last.
	chk52MustContain(t, section, "section", []string{
		"**Paste back:** every FACT line above, never a token, key or secret value.",
		"never point a probe at edgeserver or edgeweb**",
	})

	// Every command that acts on a project names it, and no gcloud/curl/git
	// command interpolates an unguarded `${VAR}`: an empty variable there is
	// an empty argument gcloud resolves from its ambient configuration.
	unguarded := regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	for _, line := range sectionCommands(section) {
		if strings.HasPrefix(line, "gcloud ") &&
			!strings.Contains(line, `--project="${P:?}"`) &&
			!strings.Contains(line, `"${P:?}"`) &&
			!strings.Contains(line, `projects/${P:?}`) {
			t.Errorf("the Check 52 section has a gcloud command that does not name the project: %q", line)
		}
		if m := unguarded.FindString(line); m != "" {
			t.Errorf("the Check 52 section has an unguarded %s in a command: %q", m, line)
		}
	}

	// U3's inside read is written `if gcloud secrets versions access …`, so it
	// must be scanned like any other command: a collector that looked only at a
	// line's first word would let that one drop its --project unnoticed.
	var sawKeywordCommand bool
	for _, line := range sectionCommands(section) {
		if strings.HasPrefix(line, "gcloud secrets versions access") {
			sawKeywordCommand = true
		}
	}
	if !sawKeywordCommand {
		t.Error("the Check 52 section's `if gcloud secrets versions access …` reads are not read as commands, so nothing checks their --project or their variables")
	}

	// The access token for the REST calls comes from a command substitution
	// and is never stored.
	if n := strings.Count(section, `Bearer $(gcloud auth print-access-token)`); n < 3 {
		t.Errorf("the Check 52 section issues %d REST calls with a substituted access token, want at least 3", n)
	}
}

// chk52MustContain fails the test for each want that is not in got, naming the part
// of the section (its body, its table row, the whole section) that should hold
// it.
func chk52MustContain(t *testing.T, got, part string, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("the Check 52 section's %s is missing %q", part, w)
		}
	}
}

// stripCommandPrefix removes the shell keywords and operators a command can be
// introduced by, so that `if gcloud …; then` and `… && gcloud …` are read as
// gcloud commands: U3's inside read is an `if gcloud secrets versions access
// …`, and a check that only looked at a line's first word would let that one
// drop its --project or interpolate an unguarded variable unnoticed.
func stripCommandPrefix(line string) string {
	for {
		trimmed := line
		for _, p := range []string{"if ", "elif ", "then ", "else ", "do ", "! ", "&& ", "|| ", "; ", "| "} {
			if strings.HasPrefix(line, p) {
				trimmed = strings.TrimSpace(line[len(p):])
				break
			}
		}
		if trimmed == line {
			return line
		}
		line = trimmed
	}
}

// sectionCommands returns the section's `gcloud`, `curl` and `git` invocations
// as logical lines: backslash continuations are joined, leading shell keywords
// are stripped, and only lines that then start with one of those verbs count
// (so a command inside prose, a comment or a `$(…)` is not read as a command of
// its own).
func sectionCommands(section string) []string {
	return commandLines(section, "gcloud ", "curl ", "git ")
}

// fugaroCommands returns the section's `fugaro` invocations, read the same way
// sectionCommands reads the cloud ones. Check 49 is a Fugaro check — its steps
// are mostly `fugaro` commands — so its rule that every one of them names the
// installation has to be checked over them and not over the gcloud commands
// alone.
func fugaroCommands(section string) []string {
	return commandLines(section, "fugaro ")
}

// commandLines is sectionCommands and fugaroCommands' shared reader: the
// section's logical lines that begin with one of verbs, once backslash
// continuations are joined and the shell keywords a command can be introduced
// by are stripped.
func commandLines(section string, verbs ...string) []string {
	var joined []string
	var buf string
	for _, raw := range strings.Split(section, "\n") {
		trimmed := strings.TrimRight(raw, " \t")
		if strings.HasSuffix(trimmed, "\\") {
			buf += strings.TrimSuffix(trimmed, "\\") + " "
			continue
		}
		joined = append(joined, buf+trimmed)
		buf = ""
	}
	joined = append(joined, buf)
	var out []string
	for _, line := range joined {
		line = stripCommandPrefix(strings.TrimSpace(line))
		for _, verb := range verbs {
			if strings.HasPrefix(line, verb) {
				out = append(out, line)
				break
			}
		}
	}
	return out
}

// TestChecklistHasCheck49: docs/gcp-live-checklist.md must carry the phase 1
// owner-run check (design project-centric.md §5; plan
// 2026-10-14-project-centric.md Task 1.7) as one owner-run, not-yet-run,
// installation-`fugaro`-only check numbered 49 — with its row in the check
// list and Check 43's guard block (the three hard stops and the project
// pinning) inside its section, so a reader cannot mistake it for something CI
// covers and no step of it can run against a project other than fugaro-dev.
//
// The owner runs this document against the live installation, so the
// assertions are per-line facts the section must state — a stop it can take, a
// flag a command must carry, a FACT it records, a step of its Restore — and
// each of the hand mutations the review named fails one of them rather than
// passing on the heading alone. Three of them are corrections the code forces
// on the plan's own wording, and each is asserted both ways:
//
//   - the plan names `fugaro upgrade --cloud`, which does not exist (there is
//     no --cloud flag; `cloud` is one of the converge's four checkout steps),
//     so the section must name the real command — `fugaro update`, since U7,
//     the command U4 left in `fugaro upgrade`'s place;
//   - finding 15: only `fugaro update --repo` writes a job's environment, so the
//     runner rollout is two steps and not one;
//   - step 6 cannot point "the sandbox's fugaro.yaml at a repository": no key
//     of fugaro.yaml names a repository (internal/config/config.go), so the
//     un-enrolled state is made with the allow-list itself.
//
// Phase 3 ships in 0.9.0 (the owner's ruling of 2026-10-15), so the section
// must not depend on any phase 3 code; the one thing it may say about the
// binding's live proof is that it belongs to Check 53 step 6, which is a
// pointer to a later check and not a dependency on it.
//
// The review of #421 found four things a first pass at this section got wrong
// against the code, and each is now a fact the test holds the section to:
//
//   - a `fugaro run` with no task is refused at internal/cli/run.go:220, before
//     openCloud and long before the allow-list gate, so steps 3, 5, 6(a), 7
//     and 8 would never have produced the FACTs they claim — every one of them
//     carries the setup block's `TASK`, and every `fugaro run` line is checked
//     for it;
//   - a published budget.per_run_usd is the WHOLE project's ceiling and this
//     installation also runs the live dimipaun/fugaro dogfood, so the section
//     must confirm nothing is in flight, publish the number the job's
//     environment already carries, and record that the seeded allow-list still
//     admits github/dimipaun/fugaro;
//   - the Restore must put the operator's project config back BEFORE
//     `fugaro update --repo` reads the job environment out of it, must not run
//     `fugaro budget set` (no step changes the caps node), and must check the
//     .claude/settings.json (the file the deleted pin step used to rewrite —
//     D949, U2 — and no step writes any more);
//   - the step 3 environment read prints NAMES and value LENGTHS, and values
//     only for the three variables that are not credentials — the review found
//     the first pass printing FUGARO_FIREBASE_API_KEY's value.
//
// Each step's FACT lines are pinned INDIVIDUALLY rather than counted: a total
// count passes when one step's line is deleted and another's is added, which
// is one of the hand mutations below.
//
// Hand mutations, run and restored against this tree, each of which this test
// fails on: step 5's first FACT line deleted, or any of steps 1-4's turned
// into "Note:"; step 1's "no run in flight" FACT deleted, or a FACT line put
// before step 1; the `TASK=` line blanked in the setup block, or a `fugaro
// run` line losing its `"$TASK"`; `FUGARO_RUN` put back to a bare slug with no
// run id; `fugaro budget set --global --per-run` put back into the Restore;
// either `git diff -- .claude/settings.json` dropped; the step 3 `printable`
// set widened to the API key, or the read reverted to a `--format` that prints
// the whole env array; the "Use `fugaro image refresh` for the image half, not
// `fugaro update`" paragraph deleted; the `github/dimipaun/fugaro` entry no
// longer named; the "no other repository's run started" FACT deleted; and each
// of the stale citations (doctor.go:748, cloud.go:53, runner.go:797,
// gcp/run.go:82-98,
// upgrade_cloud.go:162, run.go:441 — the last a number that belongs to no
// citation at all, since launchPolicyGates is called at run.go:473) put back;
// and the citations the second review found drifted (run.go:507 for the
// missing-task message, run.go:449 for the allow-list gate, runner.go:863 and
// :922, runstore.go:411 and :405, policy.go:203 and :261-264, run.go:817-823,
// runner.go:992, upgrade_cloud.go:166, project.go:461, gcp/run.go:87) put
// back — chk49Citations is what holds their replacements to the tree.
func TestChecklistHasCheck49(t *testing.T) {
	const path = "../../docs/gcp-live-checklist.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	const heading = "## Check 49: policy as data, end to end (installation fugaro only, never belong; run by you; NOT RUN)"
	section := docSection(t, path, doc, heading)
	body := section
	if i := strings.Index(body, "\n"); i != -1 {
		body = body[i+1:]
	}
	chk49MustContain(t, body, "body", []string{
		"**Never `belong`**",
		"you run every command",
		"no agent runs any step of it",
		"no step of this check types, prints or records a secret value or a key value",
		// The phase the check belongs to, and the release it ships in: the
		// owner ruled on 2026-10-15 that phases 3 to 6 ship in 0.9.0, so
		// nothing here may depend on phase 3 code.
		"0.9.0",
	})

	// Its row in the check list (the summary table), not only the section.
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| 49 |") {
			row = line
			break
		}
	}
	if row == "" {
		t.Error("the check list has no `| 49 |` row")
	} else {
		chk49MustContain(t, row, "row", []string{
			"USER-RUN, NOT RUN",
			"never `belong`",
			"See \"Check 49\" below",
			"sandbox repository only",
		})
	}

	// Check 43's guard block inside the section — the three hard stops and
	// the project pinning, not merely a ${P:?...}.
	chk49MustContain(t, section, "section", []string{
		"P=fugaro-dev",
		`[ "$P" = fugaro-dev ] && [ -n "$L" ] && [ -n "$TASK" ] && [ -n "$C" ] \`,
		// C is the operator's project config, and it is the block's and not
		// step 1's: step 8 restores it in a later shell, and a step-8 shell
		// that never ran step 1 would expand `cp "$C.before-49" "$C"` to
		// `cp ".before-49" ""` and put nothing back.
		"C=$HOME/.config/fugaro/projects/fugaro.yaml",
		`|| { echo "Check 49 stopped: re-run the whole setup block`,
		`fugaro doctor --project fugaro --all | grep -q '^project: .*(GCP fugaro-dev,'`,
		`|| { echo "Check 49 stopped: this is not the fugaro-dev installation" >&2; exit 1; }`,
		`git remote get-url origin | grep -Eq '[:/]edgeappinc/fugarosandbox(\.git)?$'`,
		`|| { echo "Check 49 stopped: this checkout's origin is not the sandbox" >&2; exit 1; }`,
		// The block is re-run at the start of every step, and pasted into a
		// file: an interactive zsh does not honour its `#` comments.
		"RE-RUN THIS WHOLE BLOCK at the start of every",
		"Paste the block into a file, not straight into an interactive zsh",
	})

	// The order the design fixes (design §5): the rules go first, then the
	// runner, and only then the policy — publishing before the rules are
	// deployed is a policy the runs it bounds cannot read.
	chk49MustContain(t, section, "section", []string{
		"### 2. The rules deploy",
		"### 3. The runner rollout, and the two halves it actually needs (finding 15)",
		"### 4. Publish",
		"rules deploy",
		"runner rollout",
		"`policy publish`",
		"Publishing refuses without the rules marker",
		"config/limits/policyRules",
	})

	// Finding 15, both ways: the rollout is two owner steps, `fugaro
	// update` is the only one that writes a job's environment, and the
	// command the plan named does not exist. The section names the converge
	// and its cloud step (U7: the step is `fugaro update`'s now — the command
	// the plan spelled it with, `fugaro upgrade`, is gone, U4), and never the
	// `--cloud` flag that was never one of its flags.
	chk49MustContain(t, section, "section", []string{
		"finding 15",
		"the only path that writes a job's environment is `fugaro update`",
		"`fugaro update`'s cloud step only **reports** drift in the jobs' environment",
		"`fugaro image refresh`",
		"# the job environment: back to step 1's, through the only path that writes it\nfugaro update --project fugaro",
	})
	for _, dead := range []string{
		"fugaro upgrade --cloud", // no such flag: `cloud` is one of the converge's four steps
		"fugaro upgrade --project fugaro --cloud",
	} {
		if strings.Contains(section, dead) {
			t.Errorf("the Check 49 section names a command that does not exist (%q): no command has a --cloud flag, and `cloud` is one of the converge's four checkout steps", dead)
		}
	}

	// Step 6(b)'s admissionCheck citation, and it has to be pinned as the
	// PHRASE: the section spells the first number of that sentence out as
	// `internal/runner/runner.go:883` and abbreviates the second to `(:951)`,
	// so a full-path guard alone cannot hold the abbreviation. The number is
	// resolved against the tree in chk49Citations below as well, so a drift in
	// the file — not just in the sentence — fails here.
	chk49MustContain(t, chk49Step(t, section, "**(b) The run's own.**"), "step 6(b)", []string{
		"`admissionCheck` ever runs (`:951`)",
	})
	if strings.Contains(section, "`admissionCheck` ever runs (`:862`)") {
		t.Error("the Check 49 section's step 6(b) cites :862 for admissionCheck: the call is at :951 on this tree (`admissionCheck(ctx)` in the run's own start), and :862 is inside openCheckout")
	}

	// Step 6, both ways: no key of fugaro.yaml names a repository, so the
	// un-enrolled state is made with the allow-list, and the refusal it
	// produces is the launcher's; the run-side half is a direct launch.
	chk49MustContain(t, section, "section", []string{
		"has no key that names a repository",
		"fugaro project repos rm bitbucket/edgeappinc/fugarosandbox --project fugaro",
		"The launch stops before any execution exists",
		"FUGARO_RUN",
		"The run stops before any lease exists",
		"Record which layer refused",
		"Check 53 step 6",
		"live test of the binding itself belongs to Check 53 step 6",
	})
	if strings.Contains(section, "Point the sandbox's `fugaro.yaml` at a repository") {
		t.Error("the Check 49 section still points fugaro.yaml at a repository: no key of fugaro.yaml names one, so that edit cannot change which repository a run is for")
	}
	// The `credential` line the plan asked for does not exist: the run refuses
	// before the provider is opened, so there is no credential line to be
	// absent. The section says so rather than asserting a line nobody emits.
	if strings.Contains(section, "the absence of a `credential` line") {
		t.Error("the Check 49 section still asserts the absence of a `credential` line: no step of the run emits one, because the refusal is before the provider is opened")
	}

	// Every step asserts its own outcome, and each step's FACT lines are
	// pinned INDIVIDUALLY, by a phrase that occurs in that step and nowhere
	// else in the section. A total count is not enough: with only
	// `strings.Count(section, "**FACT:**") >= 8`, deleting step 5's line and
	// adding one to step 1 passes, and turning every FACT of steps 1 to 4
	// into "Note:" passes too. Each want below is one step's own FACT text,
	// so either mutation fails the step it happened in.
	chk49Facts := []struct {
		step string
		want []string
	}{
		{"### 1.", []string{
			"**FACT:** the state as recorded — `fugaro runs ls --all --project fugaro` shows **no run in flight**",
		}},
		{"### 2.", []string{
			// The two act lines are the SECOND command's, not the --plan-only
			// one's: --plan-only with --firebase-project stops after the installation
			// root and never reaches deployDatabase, so a FACT the owner reads
			// off the plan-only line above it is a FACT the owner cannot
			// produce. The stop is installRoot's plan-only return
			// (init.go:1285-1287), taken at init_firebase.go:210-213 — NOT the
			// Firebase root's applyRoot at :289, which the run never reaches.
			"**FACT:** the two act lines printed by the **second** command",
			"**FACT:** the read-back —",
		}},
		{"### 3.", []string{
			"**FACT:** the job's environment carries `FUGARO_RTDB_URL`",
			"**FACT:** one ordinary sandbox run with the policy still unpublished",
		}},
		{"### 4.", []string{
			"**FACT:** the printed diff verbatim",
			"**FACT:** the seeded allow-list names `bitbucket/edgeappinc/fugarosandbox`",
			"**FACT:** the node's `version`",
			"**FACT:** the `budget.per_run_usd` line of the printed diff",
		}},
		{"### 5.", []string{
			"**FACT:** the run's own record —",
			"**FACT:** no other repository's run started",
			"**FACT:** the run's own per-call charge",
		}},
		{"**(a) The launcher's.**", []string{
			"**FACT:** the launcher's refusal verbatim",
		}},
		{"**(b) The run's own.**", []string{
			"**FACT:** the run's own refusal text verbatim",
			"**FACT:** no lease was taken and no git token was minted",
		}},
		{"### 7.", []string{
			"**FACT:** the launcher's refusal, and the two documents read side by side",
			"**FACT:** neither document claims the launch-side check cannot be bypassed",
		}},
		{"### 8.", []string{
			"**FACT:** the restore is complete —",
			"**FACT:** the sandbox still runs",
		}},
	}
	total := 0
	for _, tc := range chk49Facts {
		step := chk49Step(t, section, tc.step)
		if n := strings.Count(step, "**FACT:**"); n != len(tc.want) {
			t.Errorf("the Check 49 section's %s step carries %d FACT lines, want exactly the %d pinned below: a step's own FACT lines are what the owner pastes back for it", tc.step, n, len(tc.want))
		}
		total += len(tc.want)
		for _, w := range tc.want {
			if !strings.Contains(step, w) {
				t.Errorf("the Check 49 section's %s step is missing its FACT line %q", tc.step, w)
			}
		}
	}
	if n := strings.Count(section, "**FACT:**"); n != total {
		t.Errorf("the Check 49 section carries %d FACT lines and the per-step pins above account for %d: every FACT line belongs to a step, and an unpinned one is a line nothing guards", n, total)
	}
	// No "**FACT:**" may sit outside the steps the pins walk: the section's
	// steps must partition it, or a FACT in the body above step 1 would be
	// counted by neither loop.
	if head := section[:strings.Index(section, "### 1.")]; strings.Contains(head, "**FACT:**") {
		t.Error("the Check 49 section has a FACT line before its first step, which no per-step pin above reaches")
	}

	// The Restore returns the installation to its recorded state, and the
	// published policy has a command to leave with, not an outline. It does
	// NOT write the caps node: nothing in the check changes it, so a
	// `fugaro budget set` there would write a node the check never touched.
	chk49MustContain(t, section, "section", []string{
		"### 8. Restore",
		"the sandbox still runs",
	})
	// The Restore's own COMMANDS, read in step 8's slice and not over the
	// whole section: the section's prose also writes `cp "$C.before-49" "$C"`
	// (the setup block's comment explains why C is the block's), and the FACT
	// names `cmp "$C.before-49" "$C"` — so a section-wide Contains passes with
	// the restore's own first line deleted, which is the line the whole
	// ordering argument rests on.
	chk49MustContain(t, chk49Step(t, section, "### 8."), "step 8", []string{
		// The order, and the file it puts back first.
		"the operator's project config: back first, because the next line reads it",
		`cp "$C.before-49" "$C"`,
		"fugaro update --project fugaro",
		"git diff -- fugaro.yaml",
		"git diff -- .claude/settings.json",
		"fugaro budget show --json --project fugaro",
		"fugaro project show --json --project fugaro",
		"fugaro project policy publish --delete --project fugaro",
	})
	// …but a substring pin over the slice cannot SEE a deletion or a swap in
	// the block itself, because step 8's own FACT prose repeats four of those
	// strings verbatim. So the restore's first fenced block is read as its own
	// lines — comments and blanks dropped, in the order the shell runs them —
	// and the two commands the step's whole ordering argument rests on are
	// checked by INDEX, not by presence. Deleting the two json-show lines, or
	// swapping `fugaro update` above the `cp`, both fail here.
	restore := chk49FencedBlocks(chk49Step(t, section, "### 8."))[0]
	var restoreLines []string
	for _, l := range strings.Split(restore, "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			restoreLines = append(restoreLines, l)
		}
	}
	// chk49FencedBlocks keeps the fence's own info string ("bash") as the
	// block's first line, and it is not a command.
	if len(restoreLines) > 0 && !strings.ContainsAny(restoreLines[0], " \t") {
		restoreLines = restoreLines[1:]
	}
	at := func(want string) int {
		for i, l := range restoreLines {
			if l == want {
				return i
			}
		}
		return -1
	}
	const (
		restoreConfig = `cp "$C.before-49" "$C"`
		writeEnv      = "fugaro update --project fugaro"
	)
	if i := at(restoreConfig); i != 0 {
		t.Errorf("step 8's restore block has %q at command %d of its own block, want 0: the operator's config goes back before anything reads it, and the step's FACT prose repeats the string so only the block's own order can be checked", restoreConfig, i)
	}
	if i := at(writeEnv); i != 1 {
		t.Errorf("step 8's restore block has %q at command %d, want 1 — immediately after the config restore: `update` writes the job environment out of that file (`internal/infra/spec.go:753`), so running it first writes whatever the config says now into the job, which is the inversion the step calls out", writeEnv, i)
	}
	for _, want := range []string{
		"git diff -- fugaro.yaml",
		"git diff -- .claude/settings.json",
		"fugaro budget show --json --project fugaro",
		"fugaro project show --json --project fugaro",
	} {
		if at(want) < 0 {
			t.Errorf("step 8's restore block has no %q line of its own: the step's FACT prose writes the same string, so the substring pin above cannot see this line deleted", want)
		}
	}
	// …and there is no revert at all any more: `update --repo` writes no file
	// in the checkout (the anchor left the converge, U9b), so step 8's diff of
	// `fugaro.yaml` is a confirmation, and a diff there is the operator's own
	// change rather than the command's.
	chk49MustContain(t, chk49Step(t, section, "### 8."), "step 8", []string{
		"a diff here is the operator's own change, left alone",
	})
	// Read as a command line, not as a substring: the section SAYS it has no
	// `fugaro budget set`, and that sentence is the point — it is running one
	// that would write a node no step changed.
	for _, line := range fugaroCommands(section) {
		if strings.HasPrefix(line, "fugaro budget set") {
			t.Errorf("the Check 49 section runs %q: no step of this check changes the caps node, so that write restores a value the check only recorded", line)
		}
	}
	chk49MustContain(t, section, "section", []string{
		"There is no `fugaro budget set` in this restore, and that is deliberate",
	})

	// The project-wide ceiling: the installation also runs the live
	// dimipaun/fugaro dogfood, and the published per_run_usd is the whole
	// project's, so the check must say so, confirm nothing is in flight, and
	// publish the number the job environment already carries.
	chk49MustContain(t, section, "section", []string{
		"dimipaun/fugaro` dogfood pipeline",
		"a published `budget.per_run_usd` is the **whole project's** per-run ceiling",
		"no step below ever lowers it",
		"fugaro runs ls --all --project fugaro",
		"**FACT:** the state as recorded — `fugaro runs ls --all --project fugaro` shows **no run in flight**",
		"and it still names the dogfood's own repository, `github/dimipaun/fugaro`",
		"fugaro project repos add github/dimipaun/fugaro --project fugaro",
		"**FACT:** no other repository's run started",
	})

	// Every `fugaro run` carries the block's TASK. A launch with no task is
	// refused at run.go:220, before openCloud (:229) and long before the
	// allow-list gate at run.go:473 (`launchPolicyGates`; :441 is a comment
	// inside budgetPrecheck's block, which is the stale number the section is
	// checked against below), so a bare `fugaro run` in step 3, 5, 6(a), 7 or 8
	// never reaches what the step is there to produce.
	chk49MustContain(t, section, "section", []string{
		"TASK='Do not change any file and do not open a pull request. Reply with the single word ok.'",
		"Every `fugaro run` below carries a task, and it has to",
		// The runs' ref, and why it is master: the sandbox has no `main`, and
		// --ref is not cross-checked against the remote at launch.
		"Every `fugaro run` below passes `--ref master`, and it is `master` because the sandbox repository has no `main`",
		"`internal/gitops/gitops.go`",
		`fugaro run "$TASK" --workflow <the sandbox's workflow> --ref master --json --project fugaro`,
		`fugaro run "$TASK" --workflow <the sandbox's workflow> --ref master --project fugaro`,
	})
	// Every run names the sandbox's base branch, and it is `master`: the
	// sandbox repository has no `main` (deploy/sandbox/fugaro.yaml), and --ref
	// is carried into the job verbatim (run.go:589-594) and fetched by the
	// runner (gitops.go:239), so a run pointed at a branch that does not exist
	// halts on the fetch. Checked as a property of every `fugaro run` line
	// rather than as `--ref main` asserted absent, so any other wrong branch is
	// caught too.
	var runs int
	for _, line := range fugaroCommands(section) {
		if strings.HasPrefix(line, "fugaro run ") {
			runs++
			if !strings.Contains(line, `"$TASK"`) {
				t.Errorf("the Check 49 section has a `fugaro run` with no task: %q — the launcher refuses a taskless launch before the allow-list gate, so this step never reaches its own refusal", line)
			}
			if !strings.Contains(line, "--ref master") {
				t.Errorf("the Check 49 section has a `fugaro run` that does not pass `--ref master`: %q — the sandbox's base branch is master, --ref is not checked against the remote at launch, and the runner's fetch of a branch that does not exist fails the run", line)
			}
		}
	}
	if runs < 5 {
		t.Errorf("the Check 49 section has %d `fugaro run` lines, want at least 5 (steps 3, 5, 6(a), 7 and 8), so the TASK and --ref rules above are checked over all of them", runs)
	}

	// `fugaro image refresh` is the image half, not the converge: `fugaro
	// update` runs four checkout steps and its `plugin` one installs the plugin
	// in Claude Code at user scope while `rules` and `policy` deploy the rules
	// and the policy node, and the check must say so rather than sending the
	// owner through writes it then has to undo. It is `fugaro update` the
	// sentence names since U7 — `fugaro upgrade` is gone (U4). Since L5 (U6a,
	// D3340) the converge writes nothing in the checkout either: the pin merge
	// is deleted (U2, D949) and the leftover pin a plugin step used to take out
	// of `.claude/settings.json` is a notice `update` prints and `doctor`
	// reports, naming the line to delete, so the pin below is what keeps that
	// correction in the sentence — where it read "the one write of its four
	// steps", it now says there is none.
	chk49MustContain(t, section, "section", []string{
		"Use `fugaro image refresh` for the image half, not `fugaro update`",
		"**So the converge writes nothing in this checkout at all.**",
		"`internal/cli/update_check.go` is where those four steps live (`checkSteps`): `plugin`, `cloud`, `rules`, `policy`",
		// Both places the settings file is compared: step 8's block and
		// step 8's FACT. One without the other is a restore that checks the
		// file and a FACT that does not claim it.
		"git diff -- .claude/settings.json\ncmp -s /tmp/chk49-claude-settings-before.json .claude/settings.json",
		"`git diff -- .claude/settings.json` is empty (step 3's warning: the converge writes no file of this check's any more",
	})

	// The step 3 read prints the environment's NAMES and value LENGTHS, and
	// the values only of the three that are not credentials. The set is
	// pinned exactly, so adding FUGARO_FIREBASE_API_KEY to it — the review's
	// finding: a --format that printed the env array printed the key — fails
	// here. The old read is asserted absent for the same reason.
	chk49MustContain(t, section, "section", []string{
		`printable = {"FUGARO_RTDB_URL", "FUGARO_BUDGET_MODE", "FUGARO_MAX_RUN_USD"}`,
		"# LENGTH of each value. Never a value: FUGARO_FIREBASE_API_KEY is a",
	})
	for _, dead := range []string{
		"spec.template.spec.template.spec.containers[0].env)' | tr ','",
		"FUGARO_FIREBASE_API_KEY\", \"FUGARO_MAX_RUN_USD",
	} {
		if strings.Contains(section, dead) {
			t.Errorf("the Check 49 section's step 3 read prints the job environment's values (%q): FUGARO_FIREBASE_API_KEY is a credential and the read prints names and lengths only", dead)
		}
	}

	// Step 3 is the job environment and the image, and the checkout's own file
	// is not its business: `fugaro update` writes no file there any more,
	// because the repository stage stopped calling the anchor (U9b; the
	// gcp_project: line is `fugaro project repos add`'s). The check runs the
	// command twice (step 3 and step 8), so the section has to say that neither
	// run edits `fugaro.yaml` and step 8 has to leave a diff alone — the old
	// warning about the anchor's write and its revert is gone with the write.
	chk49MustContain(t, chk49Step(t, section, "### 3."), "step 3", []string{
		"`update` writes no file in this checkout, and there is nothing to put back",
		"the checkout's `gcp_project:` line is written by `fugaro project repos add` and by no other command",
		"a diff there is the operator's own working-tree change, not this check's",
	})

	// The citations the review found drifted. Asserted ABSENT rather than
	// pinned present: a line number that moved under a legitimate change is
	// not this test's to freeze, but a number that points at something else
	// today is a citation a reader cannot follow, which is what these were.
	for _, dead := range []string{
		"internal/cli/doctor.go:748",
		"internal/cli/cloud.go:53",
		"internal/runner/runner.go:797",
		"internal/backend/gcp/run.go:82-98",
		"internal/cli/upgrade_cloud.go:162",
		"internal/cli/run.go:441",
		// upgrade's Long text: :84 is blank, `pin` is :85-89, `plugin` is
		// :90-94 and `cloud` is :95-110. A range that stops at :88 describes
		// one of the three steps and claims all three.
		"internal/cli/upgrade.go:84-88",
		// NOT listed here: `internal/cli/project_cmd.go:352` for
		// `allowSourcesOf`. It was the wrong number when it was added, then the
		// right one after the first merge with next moved the function down,
		// and wrong again — :384 — after the second. The section cites no
		// number for it now (chkNoLineCites holds that), so there is nothing
		// here to keep off the list: the numbers are what moved, not the
		// citation.
		// The Firebase root's applyRoot at init_firebase.go:289 is what
		// --plan-only never reaches: the run has already returned at :210-213
		// on installRoot's plan-only stop (init.go:1285-1287). Citing :290 as
		// the stop points at code a --plan-only run cannot execute.
		"internal/cli/init_firebase.go:290",
		// Step 6(b)'s admissionCheck. :862 was the call when the section was
		// written; the merge with next moved it twice (to :922, then to :951,
		// where `admissionCheck(ctx)` is called in the run's own start), and
		// :862 is now inside openCheckout. This entry catches the citation only
		// if it is ever written out in full; the section abbreviates it, and
		// the phrase pin above step 6 is what actually holds it.
		"internal/runner/runner.go:862",
		// The citations the second review found drifted: each pointed at
		// unrelated code at HEAD after the merge with next moved the file under
		// it. The replacements are resolved against the tree by
		// chk49Citations; these entries keep the old numbers from coming back
		// from the same reading that produced them.
		"internal/cli/run.go:507",
		"internal/cli/run.go:449",
		"internal/cli/run.go:817-823",
		"internal/runner/runner.go:863",
		"internal/runner/runner.go:922",
		"internal/runner/runner.go:992",
		"internal/runner/project.go:461",
		"internal/runner/policy.go:203",
		"internal/runner/policy.go:261-264",
		"internal/runstore/runstore.go:411",
		"internal/runstore/runstore.go:405",
		"internal/cli/upgrade_cloud.go:166",
		"internal/backend/gcp/run.go:87",
	} {
		if strings.Contains(section, dead) {
			t.Errorf("the Check 49 section cites %q, which does not point at what it says on this tree", dead)
		}
	}

	// Step 2's plan-only claim, pinned present as well as its wrong citation
	// asserted absent: what stops a `--plan-only` run is installRoot's own
	// plan-only return, taken at init_firebase.go:210-213 — not the Firebase
	// root's applyRoot, which that run never reaches. The substantive claim
	// (the act lines are the second command's) is unchanged and pinned above.
	chk49MustContain(t, chk49Step(t, section, "### 2."), "step 2", []string{
		"`internal/cli/init_install.go`'s `installRoot`",
		"`internal/cli/init_firebase.go`",
		"the one whose stop this is **not**",
	})

	// Step 1's backup keeps the FIRST copy, and the guard paragraph names every
	// variable the first hard stop asserts. The unguarded `cp` was the review's
	// finding: steps are re-run block by block, so a second pass through step 1
	// overwrote the pre-check file with whatever step 8 had just put back, and
	// step 8's byte-for-byte FACT then compared the operator's config against
	// itself. The paragraph said the stop asserts `P`, `L` and `TASK` and did
	// not mention `C`, which is the variable whose emptiness does the damage.
	chk49MustContain(t, chk49Step(t, section, "### 1."), "step 1", []string{
		`[ -e "$C.before-49" ] || cp "$C" "$C.before-49"`,
		"KEEP THE FIRST COPY",
	})
	chk49MustContain(t, section, "section", []string{
		"`P` is exactly `fugaro-dev`, and `L`, `TASK` **and `C`** are non-empty",
	})

	// Every variable the section's commands read is set by the block that is
	// re-run at the start of every step, or is a step's own (the map below).
	// The review found the first pass breaking exactly this: step 1 assigned
	// `C` and step 8 — a later shell, where step 1's shell is gone — used it,
	// so `cp "$C.before-49" "$C"` expanded to `cp ".before-49" ""`, the
	// operator's config was never put back, and the `fugaro update --repo` that
	// follows read the job environment out of a file that was still edited.
	block := chk49FencedBlocks(section)[0]
	assigned := map[string]bool{}
	for _, m := range regexp.MustCompile(`(?m)^([A-Z][A-Z0-9_]*)=`).FindAllStringSubmatch(block, -1) {
		assigned[m[1]] = true
	}
	for _, name := range []string{"P", "L", "JOB", "C", "TASK"} {
		if !assigned[name] {
			t.Errorf("the Check 49 setup block does not set %s, and every step below runs in a shell that has only what the block sets: a step that reads it reads an empty string", name)
		}
	}
	stepLocal := map[string]bool{
		"RUN": true, // step 5's, from the launch's own output
	}
	// The shell's own, which no block has to set: $HOME is the operator's
	// and is the same in every shell of the check.
	shellOwn := map[string]bool{"HOME": true}
	// Every command line in the section, not only the ones that act on a
	// project: the review's own break was in a `cp`, which no verb list
	// collects. Comment lines are skipped — they are prose, and `${VAR:?}`
	// in a comment is a sentence about the convention, not a read.
	ref := regexp.MustCompile(`\$\{?([A-Z][A-Z0-9_]*)`)
	for _, b := range chk49FencedBlocks(section) {
		for _, line := range strings.Split(b, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			for _, m := range ref.FindAllStringSubmatch(line, -1) {
				if assigned[m[1]] || stepLocal[m[1]] || shellOwn[m[1]] {
					continue
				}
				t.Errorf("the Check 49 section reads $%s in %q, and neither the setup block that every step re-runs nor a step's own assignment sets it: in the shell that runs this line it is empty", m[1], line)
			}
		}
	}

	// FUGARO_RUN is `<repo-slug>/<run-id>`, parsed by runstore.ParseRef, and
	// the override must name a run that does not exist — never one of
	// dimipaun/fugaro's, which would point the sandbox's job at another
	// repository's stored task.
	chk49MustContain(t, section, "section", []string{
		"**`FUGARO_RUN` is `<repo-slug>/<run-id>`, both halves required.**",
		"`internal/runstore/runstore.go`",
		"--update-env-vars FUGARO_RUN=not-this-jobs-slug-000000000000/20261015-000000-dead",
		"a run id that names no run anywhere",
	})

	// Every citation the section makes in full is resolved against the tree,
	// by the SYMBOL it names, and by nothing else: a line number drifts with
	// the next merge and leaves the owner on unrelated code, which is what
	// these citations did twice. The section's two abbreviated citations —
	// `(:229)` for openCloud and `(:951)` for admissionCheck — are held by the
	// phrase pins above.
	checkCitations(t, section, "Check 49 section", chk49Citations)
	chkNoLineCites(t, section, "Check 49 section")

	// No step handles a secret value: the check reads the rules' bytes, the
	// node's version and the job environment's key *presence*, never a value.
	chk49MustContain(t, section, "section", []string{
		"never its value",
	})
	for _, dead := range []string{
		"gcloud secrets versions access", "--data-file", "gcloud secrets create",
		"print-access-token", "FUGARO_FIREBASE_API_KEY=", "ANTHROPIC_API_KEY=",
	} {
		if strings.Contains(section, dead) {
			t.Errorf("the Check 49 section handles a secret value (%q): this check never reads, prints or records one", dead)
		}
	}

	// The closing paragraph, which is what the owner reads last.
	chk49MustContain(t, section, "section", []string{
		"**Paste back:** every FACT line above, never a secret value and never a key value.",
		"Never run this against `belong`.",
	})

	// Every command that acts on a project names it, and no gcloud/fugaro
	// command interpolates an unguarded `${VAR}`: an empty variable there is
	// an empty argument gcloud resolves from its ambient configuration.
	unguarded := regexp.MustCompile(`\$\{[A-Za-z_][A-Za-z0-9_]*\}`)
	for _, line := range sectionCommands(section) {
		if strings.HasPrefix(line, "gcloud ") &&
			!strings.Contains(line, `--project="${P:?}"`) &&
			!strings.Contains(line, `"${P:?}"`) &&
			!strings.Contains(line, `projects/${P:?}`) {
			t.Errorf("the Check 49 section has a gcloud command that does not name the project: %q", line)
		}
		if m := unguarded.FindString(line); m != "" {
			t.Errorf("the Check 49 section has an unguarded %s in a command: %q", m, line)
		}
	}
	// `fugaro doctor --project fugaro` is the guard's own cross-check; every
	// other fugaro command acts on the installation and must name it too.
	var sawDoctor bool
	for _, line := range fugaroCommands(section) {
		if strings.HasPrefix(line, "fugaro doctor --project fugaro") {
			sawDoctor = true
			continue
		}
		if !strings.Contains(line, "--project fugaro") {
			t.Errorf("the Check 49 section has a fugaro command that does not name the installation: %q", line)
		}
		if m := unguarded.FindString(line); m != "" {
			t.Errorf("the Check 49 section has an unguarded %s in a fugaro command: %q", m, line)
		}
	}
	if !sawDoctor {
		t.Error("the Check 49 section's guard block is not read as a command, so nothing checks that it pins the installation")
	}
}

// chk49FencedBlocks returns the Check 49 section's fenced code blocks, in
// order. The first is the setup block every step re-runs, which is the one
// whose assignments a step in a later shell can rely on.
func chk49FencedBlocks(section string) []string {
	parts := strings.Split(section, "```")
	var out []string
	for i := 1; i < len(parts); i += 2 {
		out = append(out, parts[i])
	}
	return out
}

// chk49StepMarkers is the Check 49 section's steps in the order they appear,
// `### 6.` included for the boundary it draws and not pinned itself: step 6's
// own FACT lines belong to its two halves, which are what the section asserts
// separately, and its introductory paragraph asserts none.
var chk49StepMarkers = []string{
	"### 1.", "### 2.", "### 3.", "### 4.", "### 5.", "### 6.",
	"**(a) The launcher's.**", "**(b) The run's own.**", "### 7.", "### 8.",
	"**Paste back:**",
}

// chk49Step returns one step of the Check 49 section: from its marker to the
// next step's, so a FACT line is attributed to the step that carries it rather
// than to the section as a whole. A marker that is missing, or out of order,
// fails the test: the pins below are only as good as the slicing.
func chk49Step(t *testing.T, section, marker string) string {
	t.Helper()
	i := -1
	for k, m := range chk49StepMarkers {
		if m == marker {
			i = k
			break
		}
	}
	if i < 0 {
		t.Fatalf("chk49Step(%q): not one of the Check 49 section's step markers", marker)
	}
	from := strings.Index(section, marker)
	if from < 0 {
		t.Fatalf("the Check 49 section has no %q step", marker)
	}
	to := len(section)
	for _, next := range chk49StepMarkers[i+1:] {
		if j := strings.Index(section[from+len(marker):], next); j >= 0 {
			to = from + len(marker) + j
			break
		}
	}
	if to <= from {
		t.Fatalf("the Check 49 section's %q step is empty: %q must come after it", marker, chk49StepMarkers[i+1])
	}
	return section[from:to]
}

// chk49MustContain fails the test for each want that is not in got, naming the
// part of the section (its body, its table row, the whole section) that should
// hold it.
func chk49MustContain(t *testing.T, got, part string, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("the Check 49 section's %s is missing %q", part, w)
		}
	}
}

// The owner runs this section against the live installation and it spends real
// money on both sides of the comparison (Anthropic tokens and provider
// credit), so the assertions below are per-claim: the ONE figure the check
// records, the script that measures it, the two halves a routed call needs,
// and the restore. The stale premise it was written on — a job mounting
// ANTHROPIC_API_KEY, a secret version disabled and re-enabled, and the
// `auth` note an old step read a message from — is asserted ABSENT
// instead, because every model key now reaches a run through the credentials
// service and the section must measure the installation as it is now.
func TestChecklistHasCheck50(t *testing.T) {
	const path = "../../docs/gcp-live-checklist.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	// The heading carries the four markers the plan's Task 1b.4 fixes
	// ("installation fugaro only, never belong; run by you", and its result), so it is
	// asserted as a whole rather than as four substrings that would also pass
	// on the heading alone.
	const heading = "## Check 50: a Claude senior through a provider route, and whether its cache markers survive (installation fugaro only, never belong; run by you; **NOT PASSED**: the routed call is refused)"
	section := docSection(t, path, doc, heading)
	body := section
	if i := strings.Index(body, "\n"); i != -1 {
		body = body[i+1:]
	}

	mustContain := func(part, got string, want ...string) {
		t.Helper()
		for _, w := range want {
			if !strings.Contains(got, w) {
				t.Errorf("the Check 50 section's %s is missing %q", part, w)
			}
		}
	}

	// The row is how an owner finds the check at all, so it is read from the
	// document rather than from the section.
	var row string
	for _, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "| 50 | ") {
			row = line
			break
		}
	}
	if row == "" {
		t.Fatal("docs/gcp-live-checklist.md carries no `| 50 |` row: the row is how the owner finds the check")
	}
	mustContain("row", row,
		`See "Check 50" below`,
		"**RUN 2026-12-29: FAIL, not passed.**",
		"never `belong`",
		"sandbox repository only",
		"cache reads",
		"scripts/live-checks/check50.sh",
	)

	// The one question and the one figure that answers it: the routed run's own
	// cache_read, with the token counts and the two cost figures read against
	// it. A routed senior that reports no cache read is charged the full input
	// rate, which is what the design's §6.2 leaves open.
	mustContain("body", body,
		"**The number this check records is ONE figure: the routed run's own `cache_read`.**",
		"`cache_write_5m`",
		"`serving_model`",
		"`priced_as`",
		"`route`",
		"`cost.model_usd`",
		"`cost.reported_usd`",
		"charged the full input rate",
		"`docs/multi-model.md`",
		"`routing-cache-markers`",
		"`fugaro doctor --all`",
		"reviewer stage",
	)

	// The script is how it is run, at the owner's own terminal; its test drives
	// every step of it against fakes, which is where its own rows are pinned.
	mustContain("body", body,
		"`scripts/live-checks/check50.sh`",
		"`scripts/live-checks/check50_test.sh`",
		"`go test ./scripts`",
		"--sandbox",
		"--dry-run",
		"installation `fugaro`",
		"`fugaro-dev`",
		"`us-east5`",
		"`openrouter`",
		"**Never `belong`**",
	)

	// One mode, a default for every value, and the one value that has none: the
	// sandbox checkout's path, because every write lands in it.
	mustContain("body", body,
		"**One mode, and a default for every value.**",
		"the one value with no default is the sandbox checkout's path",
		"a missing one is refused with the single line that says what to export",
	)

	// A row it cannot measure is INFO rather than a failure — including a run
	// whose reviewer stage produced no line at all, which is neither a zero nor
	// a pass.
	mustContain("body", body,
		"**A row the check cannot measure reads INFO, never FAIL.**",
		"*not produced*",
	)

	// The two halves a routed call needs — the route entry's claim and the
	// published switch — neither routing on its own, resolved through
	// config.RoutingClaudeFor and pricing.RouteIDFor, with a repository's
	// config still refused a `routing:` key (D1a) and no list to opt in (D4208).
	mustContain("body", body,
		"**The two halves a routed call needs, and neither routes on its own.**",
		"`routing.claude`",
		"`via: openrouter`",
		"D1a",
		"D4208",
		"`fugaro project policy publish`",
		"`config.RoutingClaudeFor`",
		"`internal/config/routing.go`",
		"`RouteIDFor`",
		"`internal/pricing/canonical.go`",
		"`dec.KnownFields(true)`",
		"`FUGARO_MODEL_PRICES`",
	)

	// No mounted key and no secret version moved: the direct run is whatever
	// the credentials service serves a Claude call from now, and the absence of
	// the `route` attribute on a direct line is the evidence it went to
	// Anthropic.
	mustContain("body", body,
		"**The direct run is whatever the credentials service serves a Claude call from now.**",
		"No job mounts a model key any more",
		"nothing here disables or re-enables a secret version",
		"**no `route` attribute**",
		"`internal/gateway/log.go`",
		"**not a baseline**",
		"`internal/runner/runner.go`",
	)

	// The restore is the one destructive moment: every write is put back by its
	// own arm, a dirty checkout is refused, and a restore that cannot finish
	// prints STILL PUBLISHED rather than reporting success.
	mustContain("body", body,
		"**The restore is the one destructive moment, and it says what it did.**",
		"byte-for-byte",
		"`no-policy`",
		"`policy-no-routing`",
		"`policy-routing`",
		"the job's environment through `fugaro update`",
		"is dirty is refused before anything is written",
		"**STILL PUBLISHED**",
		"**Two of the restore arms can be refused by design**",
		"`buildProjectPolicy`",
		"`internal/cli/project_cmd.go`",
	)

	// Never a value: the check reads names, versions and log lines, and no line
	// of it reads, prints or records a key.
	mustContain("body", body,
		"**Every record is read, never a value.**",
		"**never a value** here",
	)

	// Where a failure lands, and that it is not a stop for the rest of the
	// check: the docs change and the design's conclusion does not.
	mustContain("body", body,
		"**Where a failure lands.**",
		"changes documentation and help text only",
		"the design's conclusion does not change",
		"**A failure here is not a stop for the rest of the check**",
		"**Paste back:**",
	)

	// The premise this check was written on is gone: a mounted ANTHROPIC_API_KEY
	// with its secret version, and the `auth` note the old steps read a
	// message from. Every model key now reaches a run through the credentials
	// service (IS6, IS7), so a section that still disables a secret version or
	// stops on that note is measuring a job that no longer exists.
	for _, stale := range []string{
		"claudeDirectKeyNote",
		"agent.auth",
		"anthropicKeyNeeded",
		"Task 1b.3",
		"gcloud secrets versions",
		"ANTHROPIC_API_KEY",
	} {
		if strings.Contains(section, stale) {
			t.Errorf("the Check 50 section still says %q: the check's premise was a job that mounts ANTHROPIC_API_KEY and an `agent.auth` note, and every model key now reaches a run through the credentials service", stale)
		}
	}

	checkCitations(t, section, "Check 50 section", chk50Citations)
	chkNoLineCites(t, section, "Check 50 section")
}

// chk49Citations are the code citations the Check 49 section makes in full.
// Resolved against the tree by checkCitations: every one is the PATH plus the
// symbol the sentence names, with no line number, because a merge that moves
// code under a number is what made these drift in the first place — twice.
var chk49Citations = []chkCitation{
	{"internal/runner/policy.go", "func (r *run) policyCeiling"},
	{"internal/cli/project_cmd.go", "func requirePolicyRules"},
	{"internal/cli/run.go", "taskText(cmd, o.tf, args, prSet)"},
	{"internal/cli/run.go", "launchPolicyGates(ctx, env, slug, spec, kind, clone, shared, warn)"},
	{"internal/cli/run.go", "pass the task as TEXT or with --task-file (- for stdin)"},
	// The ref's own fallback moved with the ruling that gave the base branch
	// four layers: the launcher takes --ref as it is (a first run's spec is
	// buildAttemptSpec's) and resolves the ref through launchBaseBranch in
	// basebranch.go when the flag is empty. The number this sentence used to
	// carry ((:630), the shape chkNoLineCites cannot see) pointed at the
	// --plan-task gate by then, so both halves are named instead.
	{"internal/cli/run.go", "func buildAttemptSpec"},
	{"internal/cli/basebranch.go", "func launchBaseBranch"},
	{"internal/gitops/gitops.go", "\"fetch\", \"--quiet\", \"origin\", ref"},
	{"internal/runner/runner.go", "CheckoutNewBranch(ctx, ref, r.firstRunBranch())"},
	{"internal/cli/cloud.go", "\"project\", \"\", \"the Fugaro project"},
	{"internal/cli/doctor.go", "\"project: %s (GCP %s, %s)\\n\""},
	{"internal/localcfg/select.go", "this checkout belongs to project"},
	// installRoot's own plan-only return. The bare identifier `planOnly` is all
	// over init_run.go, so the anchor is the line it prints: a token the file
	// carries exactly once.
	{"internal/cli/init_run.go", "--plan-only: nothing applied; the plan is"},
	{"internal/cli/init_firebase.go", "r.installRoot(ctx, c, t, wd, lc, spec)"},
	{"internal/cli/init_firebase.go", "r.applyRoot(ctx, c, ft, fwd, \"firebase\""},
	{"internal/cli/init_firebase.go", "already has the rules"},
	{"internal/cli/init_firebase.go", "\"The Firebase project %s:\\n\""},
	// The FACT for this citation names the two `deployDatabase` act lines
	// verbatim, so the anchors are those two acts — not `changes the mode`,
	// the same function's third act, which is what an old drifted number
	// (`firebasedb.go:222`) used to point at and which the sentence is not
	// about.
	{"internal/infra/firebasedb.go", "deploys the security rules"},
	{"internal/infra/firebasedb.go", "records the rules generation"},
	{"internal/cli/upgrade_cloud.go", "func jobConfigCopyNote"},
	{"internal/cli/image_refresh_steps.go", "func (r *initRun) refreshCloneJobs"},
	// `fugaro upgrade` is gone (U4): its four steps are update --check's
	// checkSteps, the anchor for the sentence's list of steps.
	{"internal/cli/update_check.go", "var checkSteps = []checkStep{"},
	// The anchor left the converge (U9b), so the Check 49 section cites
	// init_repo_stage.go no more: the sentences about `update --repo` are about
	// the job environment (`upgrade_cloud.go`), the image
	// (`image_refresh_steps.go`) and the converge's steps (`update_check.go`),
	// all cited above, and the checkout's `gcp_project:` line is `fugaro project
	// repos add`'s.
	{"internal/projectpolicy/match.go", "func Canonical(provider, repo string)"},
	{"internal/cli/project_cmd.go", "func allowSourcesOf"},
	{"internal/runstore/runstore.go", "runRefRE"},
	{"internal/runstore/runstore.go", "func ParseRef"},
	{"internal/cli/exec.go", "os.Getenv(\"FUGARO_RUN\")"},
	{"internal/runner/runner.go", "r.d.Store.ReadTaskDigest(ctx)"},
	{"internal/backend/gcp/names.go", "func BucketCondition"},
	{"internal/runner/project.go", "The run stops before any lease exists"},
	{"internal/infra/spec.go", "env[MaxRunUSDEnv]"},
}

// chk50Citations are the code citations the Check 50 section makes in full,
// resolved against the tree by checkCitations.
var chk50Citations = []chkCitation{
	// The two halves a routed call needs, neither routing on its own: the
	// switch's own resolution and the route's canonical spelling.
	{"internal/config/routing.go", "func RoutingClaudeFor"},
	{"internal/pricing/canonical.go", "func RouteIDFor"},
	// D1a: a repository's config has no shape for a routing key and is refused
	// rather than ignored.
	{"internal/config/config.go", "dec.KnownFields(true)"},
	// The price of the ID the switch sends travels through the job's
	// environment, which is where a routed run is charged from.
	{"internal/pricing/overrides.go", "EnvName = \"FUGARO_MODEL_PRICES\""},
	{"internal/infra/spec.go", "env[ModelPricesEnv]"},
	// The `route` attribute exists only for a provider call, so its absence on a
	// direct line is the evidence the call went to Anthropic.
	{"internal/gateway/log.go", "is the Anthropic upstream"},
	{"internal/gateway/log.go", "attrs = append(attrs, \"route\", c.route)"},
	// Why the two compared runs carry a task that COMMITS: a run with nothing
	// ahead of its base is recorded not-ready, so a no-change run is not the run
	// the one figure is read from.
	{"internal/runner/runner.go", "the agent made no commits"},
	// The two restore arms that can be refused by design, which leave the
	// check's own switch published.
	{"internal/cli/project_cmd.go", "func buildProjectPolicy"},
}

// chk52Citations are the code citations the Check 52 section makes in full,
// resolved against the tree by checkCitations.
var chk52Citations = []chkCitation{
	{"internal/backend/gcp/run.go", "op.Metadata"},
	{"internal/backend/gcp/run.go", "func (b *Backend) Launch"},
	{"internal/backend/gcp/run.go", "func (b *Backend) toExecution"},
	{"internal/cli/exec.go", "os.Getenv(\"FUGARO_RUN\")"},
	{"internal/localcfg/select.go", "this checkout belongs to project"},
}

// chkCitation is one code citation a checklist section makes: the text the
// document carries, and a token — a symbol, a signature, a sentence — that has
// to be in the file it names. The citations are the way an owner reads the code
// behind a FACT, so a number that has drifted leaves them on unrelated code.
//
// The citation is preferred WITHOUT a line number: `internal/x/y.go` plus the
// symbol the section names, which is the form a code move cannot break. A
// number, or a range, is kept only where the section is about lines as such —
// and then the token has to be inside it.
//
// A pin on the NUMBER cannot hold a drift: the same reading that produces the
// number produces the next one, and until someone makes that reading the pin
// keeps passing while the sentence points somewhere else. Resolving the token
// against the tree is what makes a drift fail — and a symbol that stays put is
// what keeps it from failing on every merge.
type chkCitation struct{ cite, anchor string }

// parseCitation reads "internal/x/y.go" (the preferred form: resolve the
// anchor anywhere in the file), "internal/x/y.go:123" or
// "internal/x/y.go:123-130". numbered reports which form it read.
func parseCitation(cite string) (path string, first, last int, numbered bool) {
	i := strings.LastIndex(cite, ":")
	if i < 0 {
		return cite, 0, 0, false
	}
	p, spec := cite[:i], cite[i+1:]
	if j := strings.Index(spec, "-"); j >= 0 {
		first, last = atoiOrZero(spec[:j]), atoiOrZero(spec[j+1:])
	} else {
		first, last = atoiOrZero(spec), atoiOrZero(spec)
	}
	if first <= 0 || last < first {
		return cite, 0, 0, false
	}
	return p, first, last, true
}

func atoiOrZero(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// checkCitations resolves each citation against the tree, from internal/cli to
// the repository root, and PREFERS THE SYMBOL: a citation without a line number
// is satisfied by the token being anywhere in the file, which is what survives
// a merge that moves code. A citation that carries a number — or a range — has
// to hold its token inside it, and when it does not, the failure says where the
// token is now, so the next drift is one edit rather than a search.
//
// Two failures it reports: the section no longer carries the citation at all
// (the doc and this table have to move together), and the citation is there but
// the token is not where it says (the number drifted off the code the sentence
// is about, or the symbol the sentence names is gone).
func checkCitations(t *testing.T, section, part string, cites []chkCitation) {
	t.Helper()
	for _, c := range cites {
		if !strings.Contains(section, c.cite) {
			t.Errorf("the %s no longer carries the citation %q: if the code moved, fix the section and this table in the same commit — the table is what resolves the citation against the tree", part, c.cite)
			continue
		}
		path, first, last, numbered := parseCitation(c.cite)
		data, err := os.ReadFile(filepath.Join("..", "..", filepath.FromSlash(path)))
		if err != nil {
			t.Errorf("the %s cites %s, which cannot be read from here: %v", part, c.cite, err)
			continue
		}
		lines := strings.Split(string(data), "\n")
		if !numbered {
			if !chkCitationIn(lines, c.anchor, 1, len(lines)) {
				t.Errorf("the %s cites %s for %q, and no line of %s carries it: the symbol the sentence names is not in the file at all — fix the citation and this table in the same commit", part, c.cite, c.anchor, path)
			}
			continue
		}
		if last > len(lines) {
			t.Errorf("the %s cites %s, and %s has %d lines: the citation is past the end of the file", part, c.cite, path, len(lines))
			continue
		}
		if !chkCitationIn(lines, c.anchor, first, last) {
			t.Errorf("the %s cites %s for %q, and that is not in %s:%d-%d (which reads %q … %q): the citation points at code that is not what the sentence names%s",
				part, c.cite, c.anchor, path, first, last, strings.TrimSpace(lines[first-1]), strings.TrimSpace(lines[last-1]), chkCitationMoved(lines, c.anchor, path))
		}
	}
}

// chkCitationIn reports whether the token is on a line of lines[first-1:last].
func chkCitationIn(lines []string, anchor string, first, last int) bool {
	for n := first; n <= last && n <= len(lines); n++ {
		if strings.Contains(lines[n-1], anchor) {
			return true
		}
	}
	return false
}

// chkNoLineCites holds the rule the citation tables follow: a checklist section
// cites code by PATH AND SYMBOL, never by `path.go:NNN`. A number is true only
// until the next merge — the merge with next moved every one of the numbers
// this test used to carry, twice — while the symbol the sentence names is what
// the reader actually needs and what the tree keeps.
//
// A relative abbreviation inside a section (`(:229)`, `(:951)`) is not matched:
// it has no path, and the phrase pins in each section are what hold those.
func chkNoLineCites(t *testing.T, section, part string) {
	t.Helper()
	for _, m := range chkLineCiteFindings(section) {
		t.Errorf("the %s cites %q: cite the file and the symbol the sentence names instead (`internal/x/y.go`, the function or constant), because a line number is one merge away from pointing at unrelated code", part, m)
	}
}

// chkLineCiteFindings is the scan behind chkNoLineCites, as a plain function so
// the mutation rows below can hold it to what it must catch.
func chkLineCiteFindings(section string) []string {
	return regexp.MustCompile("[A-Za-z0-9_][A-Za-z0-9_./-]*\\.go:[0-9]+").FindAllString(section, -1)
}

// TestChecklistHasCheck50CitationsPreferSymbols holds the citation rule to
// itself, for all three sections that follow it (49, 50 and 52): the resolver
// reads both forms, and the scan that keeps the sections on the symbol form
// catches a line number however it is written and stays silent on the form the
// sections now use. Without this, a scan that quietly matched nothing would
// look exactly like three sections that follow the rule.
func TestChecklistHasCheck50CitationsPreferSymbols(t *testing.T) {
	type parseCase struct {
		cite        string
		path        string
		first, last int
		numbered    bool
	}
	for _, tc := range []parseCase{
		{"internal/x/y.go", "internal/x/y.go", 0, 0, false},
		{"internal/x/y.go:12", "internal/x/y.go", 12, 12, true},
		{"internal/x/y.go:12-30", "internal/x/y.go", 12, 30, true},
	} {
		path, first, last, numbered := parseCitation(tc.cite)
		if path != tc.path || first != tc.first || last != tc.last || numbered != tc.numbered {
			t.Errorf("parseCitation(%q) = %q %d %d %v, want %q %d %d %v", tc.cite, path, first, last, numbered, tc.path, tc.first, tc.last, tc.numbered)
		}
	}
	for _, tc := range []struct {
		text string
		want bool
	}{
		{"`internal/cli/project_cmd.go:470`", true},
		{"internal/backend/gcp/run.go:118-129", true},
		{"the refusal lives at internal/runner/runner.go:2121", true},
		{"`internal/cli/project_cmd.go`", false},
		{"`internal/runner/runner.go`, `r.fail(\"the agent made no commits\")`", false},
		{"a bare `(:229)` abbreviation has no path and is not this scan's", false},
	} {
		if got := len(chkLineCiteFindings(tc.text)) > 0; got != tc.want {
			t.Errorf("chkLineCiteFindings(%q) found a line citation = %v, want %v", tc.text, got, tc.want)
		}
	}
	if !chkCitationIn([]string{"a", "func f()", "b"}, "func f()", 2, 2) || chkCitationIn([]string{"a", "func f()", "b"}, "func f()", 1, 1) {
		t.Error("chkCitationIn does not hold an anchor to the range it is given: a numbered citation would pass wherever the token happened to be")
	}
}

// chkCitationMoved is the tail of a failed numbered citation: where the token
// is now, if it is anywhere in the file. The fix for a drift is to write the
// citation the way the table prefers — the path and the symbol, no number.
func chkCitationMoved(lines []string, anchor, path string) string {
	var at []string
	for i, l := range lines {
		if strings.Contains(l, anchor) {
			at = append(at, fmt.Sprintf("%d", i+1))
		}
	}
	if len(at) == 0 {
		return fmt.Sprintf("; no line of %s carries %q either, so the symbol is gone and the section needs a new one", path, anchor)
	}
	return fmt.Sprintf("; %s carries it at line(s) %s — cite %s with that symbol and no line number, which the next code move cannot break", path, strings.Join(at, ", "), path)
}
