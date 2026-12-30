package cli

//fugaro:labels unplaced

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
)

// Since 0.7.0 launchers hold objectViewer and a runs/-conditioned objectUser
// on the runs bucket, never objectAdmin (docs/bucket-iam/spec.md). The
// sentences that said otherwise are gone from every doc but the hardening's
// own design, the plans and the release notes (not scanned).
func TestDocsLaunchersDoNotHoldObjectAdmin(t *testing.T) {
	stale := []string{
		"Launchers and operators already hold `objectAdmin`",
		"launchers and operators already hold `roles/storage.objectAdmin`",
		"A launcher also gets `roles/storage.objectAdmin`",
		"`fugaroJobRunner` on each workflow job (§3.4), `roles/storage.objectAdmin`",
		"`roles/storage.objectAdmin` on it only to launchers",
		"Anyone holding `roles/storage.objectAdmin` on the runs bucket: launchers and operators",
		"The bucket stays writable by launchers until the hardening lands",
		"every launcher holds `roles/storage.objectAdmin` on the runs bucket and can write the layer object",
		"any launcher's own terminal can publish today",
		"today that is every launcher and every operator, not operators alone",
		"the bucket stays writable by every launcher until then",
		"any launcher holding `roles/storage.objectAdmin`, not only an",
		"any **launcher** holding `roles/storage.objectAdmin` on the runs bucket, not only operators",
		"Until the bucket IAM hardening ships (release 0.7.0,",
		"any run of the same repository, since they share the job's service account and bucket prefix — can plant context there",
		"a profile is a key inside the same launcher-writable `fugaro/project-repos.yaml` object T1 already distrusts",
		"only an operator or the sweeper can clear it there",
		"for an operator, or the sweeper, to run instead",
		"an operator or the sweeper runs instead",
		// The sealed budget token moved a launcher's own write to tokens/
		// (budget-token-channel.md §7.2, D16), so every sentence that states the
		// launcher's write reach as runs/ alone is stale in the other direction:
		// it understates the grant gcp.LauncherBucketCondition writes. These are
		// the phrasings that survived the 0.9.0 change in gcp-setup.md,
		// recipes.md, design/v1.md, docs/shared-config/spec.md, docs/watch-queued/spec.md
		// and release.md.
		"and can write only `runs/`:",
		"write only `runs/`); only operators can write it",
		"on `runs/` only",
		"launchers write only `runs/` since 0.7.0",
		"write only `runs/`, so a launcher's publish",
		// The shared issue store added the third clause (D1727), so the pair is
		// stale the same way runs/ alone is: each of these states the launcher's
		// write reach as `runs/` and `tokens/` as current fact, which this
		// release's condition makes false. The sentence that replaces each one
		// spells three prefixes, so a doc that keeps the pair — or a live check
		// whose FACT tells the operator to expect it — fails here rather than
		// being read as a pass. The historical statements (release.md's 0.9.0
		// rollout note, bucket-iam.md's record of the two earlier forms) are not
		// these phrasings, and bucket-iam.md is skipped by the scan below.
		"write only `runs/` and `tokens/`",
		"write `runs/` and `tokens/` only",
		"on `runs/` and `tokens/` since",
		"`runs/` **or** `tokens/` of this bucket",
		"`runs/`+`tokens/` condition",
	}
	var files []string
	for _, g := range []string{"../../docs/*.md", "../../docs/design/*.md", "../../docs/how-to/*.md", "../../README.md", "../../SECURITY.md", "../../plugin/skills/*/SKILL.md", "../../plugin/skills/*/reference/*.md"} {
		m, _ := filepath.Glob(g)
		files = append(files, m...)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "bucket-iam.md") {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, s := range stale {
			if strings.Contains(string(data), s) {
				t.Errorf("%s still says %q", f, s)
			}
		}
	}
	// Claims the hardening actually makes, which a careless edit could
	// silently widen back out (a mutation of each is proven red in the PR
	// that added it): the end-state table's launcher row, the shared-config
	// error-table row for a refused publish, recipes.md's operator-only
	// sentence, release.md's 0.7.0 section and v1.md's launcher grant. Each of
	// those states the launcher's write reach, which the sealed budget token
	// widened to `runs/` and `tokens/` and the shared issue store to `issues/`,
	// so each is pinned with every prefix and the stale scan above bans the
	// narrower phrasings.
	required := map[string][]string{
		// The page that carried this table was docs/gcp-setup.md, which is the
		// short setup path now; the launcher's grant is written down in the
		// design of record, which is the contract the code cites.
		"../../docs/bucket-iam/spec.md": {
			"runs-bucket-iam", "add-iam-policy-binding", "DATA_WRITE",
			"| Launcher (not an operator) | read | read | **read, write** | read | **read, write** | **read, write** |",
			"**No launcher command writes outside `runs/`, `tokens/`, `issues/` and `briefs/`.**",
			"the absence of launcher writes outside `runs/`, `tokens/`, `issues/` and `briefs/`",
		},
		"../../docs/recipes.md": {
			"It is an operator command: once an operator has applied the 0.7.0 bucket hardening",
			"launchers read the runs bucket but write only `runs/`, `tokens/` and `issues/`",
		},
		"../../docs/release.md": {
			"## Rolling out the 0.7.0 bucket hardening",
			"`runs-bucket-iam` ok",
			"0.9.0's sealed budget token widened that condition to `runs/` and `tokens/`",
		},
		"../../docs/shared-config/spec.md": {
			"plus `objectUser` under the launcher condition",
		},
		"../../docs/watch-queued/spec.md": {
			"launchers write only `runs/` and, since 0.9.0, `tokens/`, where a launch writes its sealed budget token, and since 0.22.0 `issues/`",
		},
		"../../docs/design/v1.md": {
			// The widened half is part of the pin, not only the grant's name: a
			// bullet trimmed back to "under the launcher condition" alone keeps
			// the name and drops the prefixes, which is exactly the state the
			// round-3 review found (both v1.md places said runs/ alone).
			"`roles/storage.objectUser` under the launcher condition — `runs/`, `tokens/` since 0.9.0 (the sealed budget token), `issues/` since 0.22.0 (the shared issue store) and `briefs/` since 0.54.0 (long work item briefs)",
		},
	}
	for file, wants := range required {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range wants {
			if !strings.Contains(string(data), want) {
				t.Errorf("%s lacks %q", file, want)
			}
		}
	}
	// v1.md states the launcher's grant twice — the launch-IAM list under §3.2
	// and the "Who can do what" launchers bullet — and both said runs/ alone, so
	// a Contains over one wording would not notice the other being left behind.
	// The count is over the widened wording, not over the grant's name: counting
	// "under the launcher condition" alone lets both places drop a prefix and
	// still total 2, which a planted mutation confirmed before this was
	// tightened (and the issues/ half is a prefix a third place could lose the
	// same way).
	const v1Grant = "`roles/storage.objectUser` under the launcher condition — `runs/`, `tokens/` since 0.9.0 (the sealed budget token), `issues/` since 0.22.0 (the shared issue store) and `briefs/` since 0.54.0 (long work item briefs)"
	if data, err := os.ReadFile("../../docs/design/v1.md"); err != nil {
		t.Fatal(err)
	} else if n := strings.Count(string(data), v1Grant); n != 2 {
		t.Errorf("../../docs/design/v1.md states the launcher's objectUser grant as `runs/`, `tokens/`, `issues/` and `briefs/` under the launcher condition %d times, want 2 (the launch-IAM bullet and the \"Who can do what\" launchers bullet): one of them is missing a prefix", n)
	}
}

// The release note is an artifact beside the claim the doc makes about it: §3's
// dated update of 2026-11-08 ends "The 0.22.0 notes' `### For operators` entry
// is that one command", and a sentence that names a release file is a claim
// that the file exists and carries the entry — which is the state the reviews
// found missing (the sentence named the next release while the file's
// `### For operators` section carried no step for the launcher's grant). The version is
// read off that sentence rather than typed here, so the file, the sentence and
// the release the doctor text and the replace banner name
// (`infra.issuesGrantRelease`) move together: the note is the step an operator
// runs after this grant ships, and CLAUDE.md puts it in the release notes' own
// `### For operators` section in the same PR.
func TestDocsBucketIAMNamesTheReleaseThatCarriesTheGrant(t *testing.T) {
	const path = "../../docs/bucket-iam/spec.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	const claim = "The <version> notes' `### For operators` entry is that one command."
	m := regexp.MustCompile("The ([0-9]+\\.[0-9]+\\.[0-9]+) notes' `### For operators` entry is that one command\\.").FindStringSubmatch(string(data))
	if m == nil {
		t.Fatalf("%s no longer ends its 2026-11-08 note with %q: the sentence names the release whose notes carry the operator step for the launcher's grant, and this test reads that version off it", path, claim)
	}
	notes := "../../docs/releases/v" + m[1] + ".md"
	body, err := os.ReadFile(notes)
	if err != nil {
		t.Fatalf("%s points an operator at the %s notes' `### For operators` entry, and %s holds no such file: %v", path, m[1], notes, err)
	}
	for _, want := range []string{"### For operators", "Run `fugaro update`", "`issues/`"} {
		if !strings.Contains(string(body), want) {
			t.Errorf("%s lacks %q: it is the note %s names, and the entry it owes is the one command that replaces the launchers' grant with the one covering `issues/`", notes, want, path)
		}
	}
}

// The design doc that gcp/names.go, internal/infra/hardening.go and
// internal/infra/tf/cover.go cite as the contract states the launchers'
// condition in four places — §3's end-state table, §4's H5 bullets, §5's H6
// person row and §12's H5 row — and the file is excluded from the stale scan
// above because it also records what the 0.7.0 decision was. When the sealed
// budget token moved to tokens/ (budget-token-channel.md §7.2, D16) §3 was
// regenerated and the three lower places were left stating the runs/-only
// pair, contradicting the table and the code, and a later review (PR #642)
// found the fourth: §4's H1 item 2, which states in prose what the launcher's
// objectUser grant brings, and still said runs/ alone. This pins them:
//
//   - every launchers' clause the doc spells out, with <bucket> for the
//     bucket name, is one the code writes for that same placeholder, and
//     every clause the code writes is spelled out — so a doc that drops the
//     tokens/ or issues/ clause, or invents one, fails against
//     gcp.LauncherBucketCondition (the issues/ clause is D1727's, added with
//     the shared issue store);
//   - §4's H1 item 2 names every prefix the code's condition writes, read off
//     the condition itself;
//   - the title statements are the current title, built from
//     gcp.LauncherBucketConditionTitle, and the three stale sentences are
//     gone. The pre-seal pair may be *named* in H5's own note (doctor has to
//     recognise it), which is why the ban is on the sentences that read as
//     the current grant rather than on the older title string.
func TestDocsBucketIAMStatesTheLaunchersCurrentCondition(t *testing.T) {
	const path = "../../docs/bucket-iam/spec.md"
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)

	clause := regexp.MustCompile(`resource\.name\.startsWith\("projects/_/buckets/<bucket>/objects/([a-z]+)/"\)`)
	spelled := map[string]bool{}
	for _, m := range clause.FindAllStringSubmatch(doc, -1) {
		spelled[m[1]] = true
	}
	if len(spelled) == 0 {
		t.Fatalf("%s spells no launchers' clause with the <bucket> placeholder: has H5 been rewritten without one?", path)
	}
	for _, m := range regexp.MustCompile(`/objects/([a-z]+)/"\)`).FindAllStringSubmatch(gcp.LauncherBucketCondition("bucket"), -1) {
		if !spelled[m[1]] {
			t.Errorf("%s does not spell the %s/ clause gcp.LauncherBucketCondition writes", path, m[1])
		}
		delete(spelled, m[1])
	}
	for p := range spelled {
		t.Errorf("%s spells a %s/ clause, which is not one of the gcp.LauncherBucketCondition writes", path, p)
	}

	// §4's H1 item 2 states the grant in prose, and the prose is where a prefix
	// went missing twice: it said runs/ alone after the budget token moved to
	// tokens/, and runs/ and tokens/ alone after the shared issue store added
	// issues/. The prefixes are read off the condition, so a change on either
	// side — a clause added to gcp.LauncherBucketCondition, or a bullet that
	// stops before the last prefix — fails here.
	const h1Item = "2. `roles/storage.objectUser` with the launcher condition"
	start := strings.Index(doc, h1Item)
	if start < 0 {
		t.Fatalf("%s's §4 no longer opens H1's second item with %q: the launcher's objectUser grant moved, and this test's prose check needs the new wording", path, h1Item)
	}
	item := doc[start:]
	if end := strings.Index(item, "\n\n"); end >= 0 {
		item = item[:end]
	}
	for _, m := range regexp.MustCompile(`/objects/([a-z]+)/"\)`).FindAllStringSubmatch(gcp.LauncherBucketCondition("bucket"), -1) {
		if !strings.Contains(item, "`"+m[1]+"/`") {
			t.Errorf("%s's H1 item 2 does not say the launcher condition brings access under `%s/`, which is one of the clauses gcp.LauncherBucketCondition writes: the launchers write the sealed budget token and their own issue there (budget-token-channel.md §7.2, D16; D1727)", path, m[1])
		}
	}
	if stale := "which brings `create`, `delete`, `update` and `get` under `runs/`."; strings.Contains(item, stale) {
		t.Errorf("%s's H1 item 2 still states the launcher's grant as runs/ alone (%q), while gcp.LauncherBucketCondition covers tokens/ and issues/ too", path, stale)
	}

	title := gcp.LauncherBucketConditionTitle
	for _, stale := range []string{
		"- `gcp.LauncherBucketConditionTitle` is `fugaro-launchers-runs`, with no description, as for the job grants.",
		"| `objectUser` | person | the condition is exactly `{title: fugaro-launchers-runs, expression: LauncherBucketCondition(b)}` for a bucket `b` in `Cover.Buckets` |",
		"| H5 | Where the condition lives | Go (`gcp.LauncherBucketCondition`), passed as a tfvar, title `fugaro-launchers-runs` | HCL-computed |",
		// §2.2's claim about the launchers' writes, and §2.3's verification list
		// restating it, in each form a widening has left behind: the token moved
		// to tokens/ (so runs/ alone is not the reach), and the shared issue
		// store added issues/ (so neither is the runs/ and tokens/ pair).
		// (No stale entry for §2.3's runs/-only form: its wording is a prefix of
		// the current sentence, which spells the three prefixes, so the ban
		// would fire on the sentence it pins. §2.2's bolded runs/-only claim
		// below catches that state where it is stated.)
		"**No launcher command writes outside `runs/`.**",
		"**No launcher command writes outside `runs/` and `tokens/`.**",
		"the absence of launcher writes outside `runs/` and `tokens/`,",
		// The two title statements and the H6 person row in their 0.9.0 form:
		// each reads as the current grant, so each is stale now.
		"| `objectUser` | person | the condition is exactly `{title: fugaro-launchers-runs-tokens, expression: LauncherBucketCondition(b)}` for a bucket `b` in `Cover.Buckets` |",
		"| H5 | Where the condition lives | Go (`gcp.LauncherBucketCondition`), passed as a tfvar, title `fugaro-launchers-runs-tokens` | HCL-computed |",
		"`gcp.LauncherBucketConditionTitle` is `fugaro-launchers-runs-tokens`, with no description, as for the job grants.",
	} {
		if strings.Contains(doc, stale) {
			t.Errorf("%s still states the launchers' pre-seal condition as the current one: %q", path, stale)
		}
	}
	for _, want := range []string{
		"`gcp.LauncherBucketConditionTitle` is `" + title + "`",
		"`{title: " + title + ", expression: LauncherBucketCondition(b)}`",
		"passed as a tfvar, title `" + title + "`",
		"**No launcher command writes outside `runs/`, `tokens/`, `issues/` and `briefs/`.**",
		"the absence of launcher writes outside `runs/`, `tokens/`, `issues/` and `briefs/`",
	} {
		if !strings.Contains(doc, want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
}

// The launch route's paragraph is what SECURITY.md says of who may start a
// Cloud Run job-shape job; a rewording that drops one of these facts is a
// change to the claim.
func TestDocsSecurityStatesTheLaunchRoute(t *testing.T) {
	doc := readDoc(t, "SECURITY.md")
	for _, s := range []string{
		"is the only way anyone but a project owner starts a Cloud Run job-shape job",
		"a launcher holds neither (D4615)",
		"**A CLI ahead of `fugaro update` cannot launch:**",
		"**Batch launches are out of scope (D4617):**",
	} {
		if !strings.Contains(doc, s) {
			t.Errorf("SECURITY.md no longer says %q", s)
		}
	}
}
