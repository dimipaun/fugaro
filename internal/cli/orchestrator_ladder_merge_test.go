package cli

//fugaro:labels orchestrator

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

const (
	ladderReviewRun = "20261108-110000-aaaa"
	ladderJudgeRun  = "20261108-120000-bbbb"
)

var ladderRepoYAML = "version: 1\nproject: aurora\ngit: { provider: github }\nworkflows:\n" + cloudRepoWorkflows

type ladderMergeFixture struct {
	*ladderReadFixture
	m orchestratorLadderMerge
	// file is the repository's fugaro.yaml by branch; a branch it lacks has none.
	file map[string]string
}

// newLadderMergeFixture is a head that everything has read: the run that pushed
// it, a clean signed review and a judge that says merge.
func newLadderMergeFixture(t *testing.T) *ladderMergeFixture {
	t.Helper()
	rf := newLadderReadFixture(t)
	isolateCache(t)
	f := &ladderMergeFixture{ladderReadFixture: rf, m: orchestratorLadderMerge{rf.r}, file: map[string]string{}}
	publishedLayer(t, f.cloudFixture, "")
	f.shared(t, "Docs may merge.")
	prev := readRepoConfigAtRef
	readRepoConfigAtRef = func(_ context.Context, _ *cloudEnv, _, ref string) ([]byte, error) {
		if text, ok := f.file[ref]; ok {
			return []byte(text), nil
		}
		return nil, github.ErrFileNotFound
	}
	t.Cleanup(func() { readRepoConfigAtRef = prev })
	setFixBriefVerifier(t)
	f.prov.State.Changes = map[string]gitprov.PRChanges{triageHeadSHA: {Files: []gitprov.PRChange{{Path: "docs/a.md", Patch: "@@ -1 +1 @@"}}}}
	f.run(t, triageRunID, nil, func(r *runstore.Record) { r.PushedHead = triageHeadSHA })
	f.findings(t)
	f.launched(t, orchestrator.MergeLaunchReview, ladderReviewRun)
	f.launched(t, orchestrator.MergeLaunchJudge, ladderJudgeRun)
	f.review(t, "ship")
	f.judge(t, "")
	return f
}

// shared rewrites escalation.merge_rules in the config file, as a person does
// while the daemon runs.
func (f *ladderMergeFixture) shared(t *testing.T, rules ...string) {
	t.Helper()
	path := os.Getenv("FUGARO_CONFIG")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	text, _, _ := strings.Cut(string(data), "\nescalation:")
	text = strings.TrimSuffix(text, "\n") + "\n"
	if len(rules) > 0 {
		list, err := json.Marshal(rules)
		if err != nil {
			t.Fatal(err)
		}
		text += "escalation: { merge_rules: " + string(list) + " }\n"
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// launched is rung 3's line for a run, and the run itself, ended.
func (f *ladderMergeFixture) launched(t *testing.T, kind orchestrator.MergeKind, id string) {
	t.Helper()
	f.run(t, id, nil, nil)
	transition := strings.TrimPrefix(orchestrator.MergeEntryID("wi-1", kind, triageHeadSHA), "wi-1:")
	if err := f.r.Append(context.Background(), orchestrator.Entry{Subject: "wi-1", Transition: transition, RunID: id}); err != nil {
		t.Fatal(err)
	}
}

// signedPut stores data and its signature, made for run by.
func (f *ladderMergeFixture) signedPut(t *testing.T, id, by, name, sigName string, data []byte) {
	t.Helper()
	store := runstore.Open(f.d.env.bucket.Bucket, appSlug, id)
	for n, body := range map[string][]byte{name: data, sigName: []byte(fixBriefSign(appSlug, by, data))} {
		if err := store.PutFile(context.Background(), n, body, "application/json"); err != nil {
			t.Fatal(err)
		}
	}
}

func (f *ladderMergeFixture) review(t *testing.T, verdict string, issues ...runner.ReviewIssue) {
	t.Helper()
	art := storedReviewArtifact(fixFirstArtifact(ladderReviewRun))
	art.HeadSHA, art.Verdict, art.Issues = triageHeadSHA, verdict, issues
	if issues == nil {
		art.Issues = []runner.ReviewIssue{}
	}
	data, err := json.Marshal(art)
	if err != nil {
		t.Fatal(err)
	}
	f.signedPut(t, ladderReviewRun, ladderReviewRun, runstore.ArtifactPrefix+runner.ReviewArtifactName, runstore.ArtifactPrefix+runner.ReviewSignName, data)
}

func (f *ladderMergeFixture) judge(t *testing.T, digest string) {
	t.Helper()
	f.judgeSignedBy(t, digest, ladderJudgeRun)
}

func (f *ladderMergeFixture) judgeSignedBy(t *testing.T, digest, by string) {
	t.Helper()
	data, err := json.Marshal(map[string]any{
		"kind": "merge_judge_verdict", "version": runner.MergeJudgeInputVersion, "run": ladderJudgeRun, "repository": appSlug,
		"pr": triagePRNumber, "head": triageHeadSHA, "brief_sha256": digest,
		"verdict": runstore.MergeJudge{Verdict: runstore.MergeJudgeMergeWithFollowUps, Reason: "docs only", Rule: "Docs may merge.", FollowUps: []runstore.MergeJudgeFollowUp{}},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.signedPut(t, ladderJudgeRun, by, runstore.MergeJudgeVerdictName, runstore.MergeJudgeSignName, data)
}

func (f *ladderMergeFixture) read(t *testing.T) orchestrator.MergeReading {
	t.Helper()
	got, err := f.m.MergeAt(context.Background(), f.item, triageHeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func (f *ladderMergeFixture) refuses(t *testing.T, why string) error {
	t.Helper()
	got, err := f.m.MergeAt(context.Background(), f.item, triageHeadSHA)
	if err == nil || got.Read {
		t.Fatalf("%s: %+v, %v; want an error and nothing read", why, got, err)
	}
	return err
}

func issue(severity, summary string) runner.ReviewIssue {
	return runner.ReviewIssue{Severity: severity, Class: "correctness", File: "docs/a.md", Line: 1, Summary: summary, Fix: "fix it", Evidence: "the hunk"}
}

func TestMergeAtReadsOneHead(t *testing.T) {
	f := newLadderMergeFixture(t)
	// A newer run at another head is not the one judged.
	f.run(t, "20261108-130000-cccc", nil, func(r *runstore.Record) { r.PushedHead = strings.Repeat("b", 40) })
	f.findings(t, `{"severity":"nit","path":"docs/a.md","key":"k1"}`)
	got := f.read(t)
	if !got.Read || got.Number != triagePRNumber || got.Record == nil || got.Record.RunID != triageRunID {
		t.Fatalf("read %+v, want the run that pushed the head", got)
	}
	if got.Findings.Read != orchestrator.FindingsReadable || len(got.Findings.List) != 1 || got.Findings.List[0].Severity != orchestrator.SeverityLow {
		t.Errorf("findings %+v, want one low", got.Findings)
	}
	if got.ReviewRun != ladderReviewRun || !got.Scored || got.JudgeRun != ladderJudgeRun || !got.JudgeScored || got.Verdict.Verdict != runstore.MergeJudgeMergeWithFollowUps {
		t.Errorf("review %q %v, judge %q %v %+v", got.ReviewRun, got.Scored, got.JudgeRun, got.JudgeScored, got.Verdict)
	}
	if got.Base != "main" || got.Method != "merge" || got.Paths == nil || !slices.Equal(got.Paths.Paths, []string{"docs/a.md"}) || got.PatchTruncated {
		t.Errorf("base %q, method %q, paths %+v", got.Base, got.Method, got.Paths)
	}
}

func TestMergeAtRunFindingWords(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.findings(t, `{"severity":"blocker","path":"a","key":"k1"}`, `{"severity":"odd","path":"b","key":"k2"}`)
	got := f.read(t).Findings.List
	if len(got) != 2 || got[0].Severity != orchestrator.SeverityCritical || got[1].Severity != "odd" {
		t.Errorf("findings %+v, want critical, and the unknown word kept", got)
	}
}

func TestMergeAtPullRequestOfAnotherRun(t *testing.T) {
	for name, change := range map[string]func(*ladderMergeFixture){
		"a branch of no run":       func(f *ladderMergeFixture) { f.prov.State.PRs[0].Spec.Branch = "someone/patch" },
		"a run of no item":         func(f *ladderMergeFixture) { f.prov.State.PRs[0].Spec.Branch = "fugaro/" + ladderNewerRun },
		"a fork's branch":          func(f *ladderMergeFixture) { f.prov.Repo = "acme/fork" },
		"a record that is missing": func(f *ladderMergeFixture) { f.item.RunID = "20261108-080000-dead" },
	} {
		t.Run(name, func(t *testing.T) {
			f := newLadderMergeFixture(t)
			change(f)
			if got := f.read(t); got.Read {
				t.Errorf("read %+v, want unread", got)
			}
		})
	}
}

func TestMergeAtUnverifiedReviewIsUnscored(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.signedPut(t, ladderReviewRun, triageRunID, runstore.ArtifactPrefix+runner.ReviewArtifactName, runstore.ArtifactPrefix+runner.ReviewSignName, []byte(`{}`))
	if got := f.read(t); got.Scored || got.ReviewRun != ladderReviewRun || len(got.ReviewFindings.List) != 0 {
		t.Errorf("review %+v, want named and unscored", got)
	}
}

func TestMergeAtRunningReviewIsNotNamed(t *testing.T) {
	f := newLadderMergeFixture(t)
	running := func(r *runstore.Record) { r.Status = runstore.StatusRunning }
	f.run(t, ladderReviewRun, nil, running)
	f.run(t, ladderJudgeRun, nil, running)
	if got := f.read(t); got.Scored || got.ReviewRun != "" || got.JudgeScored || got.JudgeRun != ladderJudgeRun {
		t.Errorf("read %+v, want no review and a judge not scored", got)
	}
}

func TestMergeAtEndedJudgeWithoutVerdict(t *testing.T) {
	f := newLadderMergeFixture(t)
	if err := os.Remove(filepath.Join(f.dir, "runs", "runs", appSlug, ladderJudgeRun, runstore.MergeJudgeSignName)); err != nil {
		t.Fatal(err)
	}
	if got := f.read(t); !got.JudgeScored || got.Verdict.Verdict != "" {
		t.Errorf("judge %v %+v, want scored with no verdict", got.JudgeScored, got.Verdict)
	}
}

func TestMergeAtForgedVerdictIsNoVerdict(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.judgeSignedBy(t, "", triageRunID)
	if got := f.read(t); !got.JudgeScored || got.Verdict.Verdict != "" {
		t.Errorf("judge %v %+v, want scored with no verdict", got.JudgeScored, got.Verdict)
	}
}

func TestMergeAtVerifyOutageIsAnError(t *testing.T) {
	f := newLadderMergeFixture(t)
	setFixBriefVerifierAt(t, "http://127.0.0.1:1")
	if err := f.refuses(t, "an outage"); !errors.Is(err, runner.ErrReviewVerifyUnavailable) {
		t.Errorf("err %v, want ErrReviewVerifyUnavailable", err)
	}
}

func TestMergeAtReportsARenamesOldPath(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.prov.State.Changes[triageHeadSHA] = gitprov.PRChanges{
		Files:     []gitprov.PRChange{{Path: "docs/b.go", PreviousPath: "internal/creds/b.go"}},
		Truncated: true, PatchTruncated: true,
	}
	got := f.read(t)
	if got.Paths == nil || !slices.Contains(got.Paths.Paths, "internal/creds/b.go") || !slices.Contains(got.Paths.Paths, "docs/b.go") {
		t.Errorf("paths %+v, want both sides", got.Paths)
	}
	if got.Paths == nil || !got.Paths.Truncated || !got.PatchTruncated {
		t.Errorf("the host's cut listing reads as whole: %+v, %v", got.Paths, got.PatchTruncated)
	}
}

// noChanges is a host that cannot list a pull request's files.
type noChanges struct{ gitprov.Provider }

func TestMergeAtHostWithNoListingLeavesPathsUnread(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.triage.open = gitprov.Static(noChanges{f.prov})
	if got := f.read(t); got.Paths != nil {
		t.Errorf("paths %+v, want none read", got.Paths)
	}
}

func TestMergeAtFailedListingIsAnError(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.prov.State.Changes = nil
	f.refuses(t, "a listing that failed")
}

func TestMergeAtMapsReviewSeverities(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.review(t, "fix first", issue("minor", "a"), issue("major", "b"), issue("blocker", "c"))
	var got []orchestrator.Severity
	for _, x := range f.read(t).ReviewFindings.List {
		got = append(got, x.Severity)
	}
	if want := []orchestrator.Severity{orchestrator.SeverityLow, orchestrator.SeverityCritical, orchestrator.SeverityCritical}; !slices.Equal(got, want) {
		t.Errorf("severities %v, want %v", got, want)
	}
}

func TestMergeAtRejectRefuses(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.review(t, "reject", issue("minor", "a"))
	got := f.read(t).ReviewFindings
	if !slices.ContainsFunc(got.List, func(x orchestrator.Finding) bool { return x.Severity == orchestrator.SeverityCritical }) {
		t.Errorf("findings %+v, want a critical one", got)
	}
}

func TestMergeAtRebasedHead(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.run(t, triageRunID, nil, func(r *runstore.Record) { r.PushedHead = strings.Repeat("b", 40) })
	f.run(t, ladderNewerRun, func(s *task.Spec) {
		s.Recipe = &task.Recipe{Name: orchestrator.RecipeRebase, Source: "catalog", YAML: "x", SHA256: "2d711642b726b04401627ca9fbac32f5c8530fb1903cc4db02258717921a4881"}
	}, func(r *runstore.Record) { r.PushedHead = triageHeadSHA })
	got := f.read(t)
	if got.Record == nil || got.Record.RunID != ladderNewerRun || got.Findings.Read != orchestrator.FindingsReadable || len(got.Findings.List) != 0 {
		t.Fatalf("read %+v, want the rebase with no findings", got)
	}
	if got.Record.ChangedFiles == nil || !slices.Equal(got.Record.ChangedFiles.Paths, []string{"docs/a.md"}) {
		t.Errorf("changed files %+v, want the host's", got.Record.ChangedFiles)
	}
}

func TestMergeAtReadsTheRulesFromTheBaseBranch(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.file["main"] = ladderRepoYAML + "merge: { rules: ['Tests may merge.'], tests: run, method: squash }\n"
	f.file["fugaro/"+triageRunID] = ladderRepoYAML + "merge: { rules: ['Anything may merge.'] }\n"
	got := f.read(t)
	if want := []string{"Docs may merge.", "Tests may merge."}; !slices.Equal(got.Rules, want) || !got.RunTestsChosen || got.Method != "squash" {
		t.Errorf("rules %q, tests %v, method %q", got.Rules, got.RunTestsChosen, got.Method)
	}
}

func TestMergeAtNoFileUsesTheSharedRules(t *testing.T) {
	f := newLadderMergeFixture(t)
	if got := f.read(t); !slices.Equal(got.Rules, []string{"Docs may merge."}) || got.Base != "main" {
		t.Errorf("rules %q, base %q", got.Rules, got.Base)
	}
	f.shared(t)
	if got := f.read(t); len(got.Rules) != 0 {
		t.Errorf("rules %q, want none", got.Rules)
	}
}

// A daemon runs for weeks: what it loaded at its start decides no merge.
func TestMergeAtRereadsTheLocalConfig(t *testing.T) {
	f := newLadderMergeFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	t.Setenv("FUGARO_CONFIG", "") // the path is the one the daemon loaded
	edit := func(old, with string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.Replace(string(data), old, with, 1)
		if text == string(data) {
			t.Fatalf("the config holds no %q", old)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	edit("Docs may merge.", "Docs never merge.")
	edit("base_branch: main", "base_branch: develop")
	if got := f.read(t); !slices.Equal(got.Rules, []string{"Docs never merge."}) || got.Base != "develop" {
		t.Errorf("rules %q, base %q; want the file's as it stands", got.Rules, got.Base)
	}
	edit("Docs never merge.", " ")
	f.refuses(t, "a blank rule")
	edit(`[" "]`, `["Docs may merge."]`)
	edit("gcp_project: proj-1234", "gcp_project: proj-9999")
	f.refuses(t, "a file that names another project")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	f.refuses(t, "a config that is gone")
}

func TestMergeAtUnreadRulesAreAnError(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.file["main"] = "version: 1\nmerge: [\n"
	f.refuses(t, "a file that does not parse")
	readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) { return nil, errors.New("503") }
	f.refuses(t, "a file that was not read")
}

func TestMergeAtCachedLayerIsAnError(t *testing.T) {
	f := newLadderMergeFixture(t)
	cacheLayerNow(t, "aurora", testProjectLayer)
	read := layerRead
	t.Cleanup(func() { layerRead = read })
	layerRead = func(context.Context, *blobx.Bucket) ([]byte, int64, error) {
		return nil, 0, &net.OpError{Op: "dial", Err: errors.New("no route to host")}
	}
	if err := f.refuses(t, "a layer only the cache holds"); !strings.Contains(err.Error(), "could not be read fresh") {
		t.Errorf("err %v, want the cached copy refused", err)
	}
}

func TestMergeAtBaseBranchIsNotMain(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.file["main"] = strings.Replace(ladderRepoYAML, "provider: github", "provider: github, base_branch: develop", 1)
	if got := f.read(t); got.Base == "main" {
		t.Errorf("base %q, want one the gate asks about", got.Base)
	}
}

func TestMergeAtKeepsRowsThatShareAName(t *testing.T) {
	f := newLadderMergeFixture(t)
	row := func(match string) string {
		return "security:\n  patterns:\n    - { name: app-code, match: '" + match + "', category: credentials }\n"
	}
	publishedLayer(t, f.cloudFixture, testProjectLayer+row("layer/**"))
	f.file["main"] = strings.Replace(ladderRepoYAML, "version: 1\nproject: aurora\n", minimalAnchored, 1) + row("repo/**")
	got := f.read(t).AskPaths
	for _, p := range []string{"layer/x", "repo/x", "sub/CLAUDE.md", "fugaro.yaml", "a/fugaro.yaml"} {
		if len(sensitivity.Match([]string{p}, got)) == 0 {
			t.Errorf("%s needs no person under %+v", p, got)
		}
	}
}

func TestMergeAtRunTestsNeedTheSameHead(t *testing.T) {
	f := newLadderMergeFixture(t)
	for head, want := range map[string]bool{triageHeadSHA: true, strings.Repeat("b", 40): false} {
		f.run(t, triageRunID, nil, func(r *runstore.Record) {
			r.PushedHead, r.HeadSHA = triageHeadSHA, triageHeadSHA
			r.Verify = []verify.Record{{Runner: true, Kind: verify.KindTest, HeadSHA: head, CleanTree: true, Passed: true}}
		})
		if got := f.read(t); got.RunTests != want {
			t.Errorf("a test at %s: RunTests %v, want %v", head[:8], got.RunTests, want)
		}
	}
}

func TestMergeAtNoticesAChangedBrief(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.review(t, "ship", issue("minor", "a"))
	review, err := f.m.reviewAt(context.Background(), f.item, triagePRNumber, triageHeadSHA)
	if err != nil {
		t.Fatal(err)
	}
	brief, err := mergeBrief([]string{"Docs may merge."}, triagePRNumber, triageHeadSHA, f.prov.State.Changes[triageHeadSHA], review.Brief)
	if err != nil {
		t.Fatal(err)
	}
	f.judge(t, sha256Hex(brief))
	if got := f.read(t); got.BriefChanged {
		t.Error("the brief the judge answered reads as changed")
	}
	f.shared(t, "Docs never merge.")
	if got := f.read(t); !got.BriefChanged {
		t.Error("a changed rule is not noticed")
	}
}

func TestMergeAtSharedRulesReachTheGate(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.shared(t, "Docs may merge.", "Ask: auth.")
	got := f.read(t)
	brief, err := mergeBrief(got.Rules, triagePRNumber, triageHeadSHA, f.prov.State.Changes[triageHeadSHA], nil)
	if err != nil {
		t.Fatal(err)
	}
	var in runner.MergeJudgeInput
	if err := json.Unmarshal(brief, &in); err != nil || !slices.Equal(in.Rules, []string{"Docs may merge.", "Ask: auth."}) || in.Head != triageHeadSHA {
		t.Errorf("brief %+v, %v", in, err)
	}
}

func TestMergeAtMergedPullRequestStillReads(t *testing.T) {
	f := newLadderMergeFixture(t)
	f.prov.State.PRs[0].State = gitprov.PRMerged
	readRepoConfigAtRef = func(context.Context, *cloudEnv, string, string) ([]byte, error) { return nil, errors.New("503") }
	if got := f.read(t); !got.Read || !got.Scored || got.Base != "" {
		t.Errorf("read %+v, want the landing's own facts and no base", got)
	}
}
