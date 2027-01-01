package github

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

const landBase = "3333333333333333333333333333333333333333"

// landCommits is a comparison's commits when the branch has two and no merge.
const landCommits = `"total_commits": 2, "commits": [{"parents": [{"sha": "1"}]}, {"parents": [{"sha": "2"}]}]`

// landHost is a pull request GitHub would let land; a test changes one answer.
// A reply that is a number is that HTTP status.
type landHost struct {
	pulls                                  []string // in turn, the last for good
	base, compare, runs, statuses, graphql string
	asked                                  []string
}

func landPull(sha, base, headRepo, mergeable string) string {
	return fmt.Sprintf(`{"number": 12, "state": "open", "user": {"id": 99, "login": "fugaro[bot]"}, "changed_files": 2, "mergeable": %s,
		"head": {"ref": "fugaro/x", "sha": %q, "repo": {"full_name": %q}}, "base": {"ref": %q, "sha": "stale"}}`, mergeable, sha, headRepo, base)
}

func landGraphQL(head, decision, rollup string) string {
	return fmt.Sprintf(`{"data": {"repository": {"pullRequest": {"headRefOid": %q, "reviewDecision": %s},
		"object": {"history": {"nodes": [{"statusCheckRollup": null}, {"statusCheckRollup": %s}]}}}}}`, head, decision, rollup)
}

func newLandHost() *landHost {
	return &landHost{
		// GitHub has no conflict answer until it has been asked once.
		pulls: []string{landPull(mergeHead, "release/1", "Acme/web", "null"), landPull(mergeHead, "release/1", "Acme/web", "true")},
		base:  `{"sha": "` + landBase + `"}`,
		compare: `{"base_commit": {"sha": "` + landBase + `"}, ` + landCommits + `, "files": [
			{"filename": "docs/a.go", "previous_filename": "auth/a.go", "status": "renamed"}, {"filename": "b.go", "status": "modified"}]}`,
		runs:     `{"check_runs": [{"status": "completed", "conclusion": "success"}]}`,
		statuses: `{"statuses": [{"state": "success"}]}`,
		graphql:  landGraphQL(mergeHead, "null", "null"),
	}
}

func (h *landHost) read(t *testing.T) (gitprov.LandRead, error) {
	t.Helper()
	p := fakeAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
		var reply string
		switch r.Method + " " + r.URL.EscapedPath() {
		case "GET /repos/acme/web/pulls/12":
			reply = h.pulls[0]
			if len(h.pulls) > 1 {
				h.pulls = h.pulls[1:]
			}
		case "GET /repos/acme/web/commits/heads%2Frelease%2F1":
			reply = h.base
		case "GET /repos/acme/web/compare/" + landBase + "..." + mergeHead:
			reply = h.compare
		case "GET /repos/acme/web/commits/" + mergeHead + "/check-runs":
			reply = h.runs
		case "GET /repos/acme/web/commits/" + mergeHead + "/status":
			reply = h.statuses
		case "POST /graphql":
			var in struct {
				Variables map[string]any `json:"variables"`
			}
			if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Variables["base"] != landBase || in.Variables["number"] != 12.0 {
				t.Errorf("graphql variables = %v, %v", in.Variables, err)
			}
			reply = h.graphql
		default:
			return false
		}
		h.asked = append(h.asked, r.URL.Path)
		var status int
		if _, err := fmt.Sscanf(reply, "%d", &status); err == nil {
			w.WriteHeader(status)
			return true
		}
		io.WriteString(w, reply)
		return true
	})
	return p.LandRead(ctx, 12, mergeHead)
}

func TestLandReadAnswersEverythingAtTheHead(t *testing.T) {
	got, err := newLandHost().read(t)
	if err != nil {
		t.Fatal(err)
	}
	if got.PR.Base != "release/1" || got.PR.SourceBranch != "fugaro/x" || got.PR.AuthorID != "99" || got.PR.HeadSHA != mergeHead || got.Fork {
		t.Errorf("pull request = %+v, fork %v", got.PR, got.Fork)
	}
	if want := []string{"docs/a.go", "auth/a.go", "b.go"}; !slices.Equal(got.Paths, want) || !got.PathsComplete || got.BaseSHA != landBase {
		t.Errorf("paths = %v, complete %v, against %s", got.Paths, got.PathsComplete, got.BaseSHA)
	}
	if got.Conflict != gitprov.LandConflictNone || got.Reviews != gitprov.LandReviewsNoneMissing || got.Checks != gitprov.LandChecksPass || got.BaseWithoutChecks {
		t.Errorf("LandRead = %+v", got)
	}
}

func TestLandReadEachAnswer(t *testing.T) {
	none := func(h *landHost) { h.runs, h.statuses = `{"check_runs": []}`, `{"statuses": []}` }
	last := func(h *landHost, pull string) { h.pulls = h.pulls[:1]; h.pulls = append(h.pulls, pull) }
	for name, tc := range map[string]struct {
		set func(*landHost)
		ok  func(gitprov.LandRead) bool
	}{
		"a conflict": {func(h *landHost) { last(h, landPull(mergeHead, "release/1", "acme/web", "false")) },
			func(r gitprov.LandRead) bool { return r.Conflict == gitprov.LandConflictFound }},
		"a conflict still computed": {func(h *landHost) { h.pulls = h.pulls[:1] },
			func(r gitprov.LandRead) bool { return r.Conflict == gitprov.LandConflictComputing }},
		"a review missing": {func(h *landHost) { h.graphql = landGraphQL(mergeHead, `"REVIEW_REQUIRED"`, "null") },
			func(r gitprov.LandRead) bool { return r.Reviews == gitprov.LandReviewsMissing }},
		"changes requested": {func(h *landHost) { h.graphql = landGraphQL(mergeHead, `"CHANGES_REQUESTED"`, "null") },
			func(r gitprov.LandRead) bool { return r.Reviews == gitprov.LandReviewsChangesRequested }},
		"approved": {func(h *landHost) { h.graphql = landGraphQL(mergeHead, `"APPROVED"`, "null") },
			func(r gitprov.LandRead) bool { return r.Reviews == gitprov.LandReviewsNoneMissing }},
		"a fork": {func(h *landHost) { h.pulls = []string{landPull(mergeHead, "release/1", "stranger/web", "true")} },
			func(r gitprov.LandRead) bool { return r.Fork }},
		"a failing status beside a passing run": {func(h *landHost) { h.statuses = `{"statuses": [{"state": "failure"}]}` },
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksFail }},
		"what failed, in the host's words": {func(h *landHost) {
			h.runs = `{"check_runs": [{"status": "completed", "conclusion": "success", "name": "lint"}, {"status": "completed", "conclusion": "failure", "name": "unit", "output": {"title": "1 failed", "summary": null, "text": "FAIL TestFetch"}}]}`
			h.statuses = `{"statuses": [{"state": "failure", "context": "ci/build", "description": "exit 1"}]}`
		}, func(r gitprov.LandRead) bool {
			return len(r.Failed) == 2 && r.Failed[0].Name == "unit" && strings.Contains(r.Failed[0].Output, "1 failed") && strings.Contains(r.Failed[0].Output, "FAIL TestFetch") &&
				r.Failed[1].Name == "ci/build" && r.Failed[1].Output == "exit 1"
		}},
		"a check held for a person": {func(h *landHost) {
			h.runs = `{"check_runs": [{"status": "completed", "conclusion": "action_required", "name": "deploy"}]}`
		}, func(r gitprov.LandRead) bool {
			return r.Checks == gitprov.LandChecksPending && !r.ChecksMoving && len(r.Failed) == 0
		}},
		"only a status": {func(h *landHost) { h.runs = `{"check_runs": []}` },
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksPass }},
		"no checks, the base has none": {none,
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksNone && r.BaseWithoutChecks }},
		"no checks, the base has some": {func(h *landHost) { none(h); h.graphql = landGraphQL(mergeHead, "null", `{"state": "SUCCESS"}`) },
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksNone && !r.BaseWithoutChecks }},
		"a list at the host's limit": {func(h *landHost) {
			h.compare = `{"base_commit": {"sha": "` + landBase + `"}, ` + landCommits + `, "files": [` +
				strings.TrimSuffix(strings.Repeat(`{"filename": "a.go"},`, compareFilesLimit), ",") + `]}`
		}, func(r gitprov.LandRead) bool { return !r.PathsComplete && len(r.Paths) == compareFilesLimit }},
		"a merge commit on the branch": {func(h *landHost) {
			h.compare = strings.Replace(h.compare, `[{"sha": "2"}]`, `[{"sha": "2"}, {"sha": "3"}]`, 1)
		}, func(r gitprov.LandRead) bool { return !r.PathsComplete && len(r.Paths) == 3 }},
		"more commits than listed": {func(h *landHost) {
			h.compare = strings.Replace(h.compare, `"total_commits": 2`, `"total_commits": 3`, 1)
		}, func(r gitprov.LandRead) bool { return !r.PathsComplete }},
		"no commits listed": {func(h *landHost) { h.compare = strings.Replace(h.compare, landCommits, `"x": 0`, 1) },
			func(r gitprov.LandRead) bool { return !r.PathsComplete }},
		"a check still running": {func(h *landHost) { h.runs = `{"check_runs": [{"status": "in_progress"}]}` },
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksPending && r.ChecksMoving }},
		"every check skipped": {func(h *landHost) {
			h.runs, h.statuses = `{"check_runs": [{"status": "completed", "conclusion": "skipped"}]}`, `{"statuses": []}`
		}, func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksPending && !r.ChecksMoving }},
		"a list short of the count": {func(h *landHost) {
			h.compare = `{"base_commit": {"sha": "` + landBase + `"}, ` + landCommits + `, "files": [{"filename": "a.go"}]}`
		}, func(r gitprov.LandRead) bool { return !r.PathsComplete }},
	} {
		h := newLandHost()
		tc.set(h)
		if got, err := h.read(t); err != nil || !tc.ok(got) {
			t.Errorf("%s: LandRead = %+v, %v", name, got, err)
		}
	}
}

func TestLandReadNeverAnswersForAnUnreadPart(t *testing.T) {
	for name, set := range map[string]func(*landHost){
		"the base":                      func(h *landHost) { h.base = "404" },
		"the files":                     func(h *landHost) { h.compare = "500" },
		"files of another base":         func(h *landHost) { h.compare = `{"base_commit": {"sha": "` + mergeOther + `"}, "files": []}` },
		"no file list":                  func(h *landHost) { h.compare = `{"base_commit": {"sha": "` + landBase + `"}}` },
		"a rename without its old path": func(h *landHost) { h.compare = strings.Replace(h.compare, "previous_filename", "x", 1) },
		"the check runs":                func(h *landHost) { h.runs = "403" },
		"no check runs in the reply":    func(h *landHost) { h.runs = `{}` },
		"the statuses":                  func(h *landHost) { h.statuses = "403" },
		"no statuses in the reply":      func(h *landHost) { h.statuses = `{}` },
		"the reviews": func(h *landHost) {
			h.graphql = `{"data": null, "errors": [{"message": "Resource not accessible by integration"}]}`
		},
		"an unknown review decision": func(h *landHost) { h.graphql = landGraphQL(mergeHead, `"NEW"`, "null") },
		"no base commits": func(h *landHost) {
			h.graphql = `{"data": {"repository": {"pullRequest": {"headRefOid": "` + mergeHead + `"}}}}`
		},
		"the second read":          func(h *landHost) { h.pulls[1] = "502" },
		"a base changed meanwhile": func(h *landHost) { h.pulls[1] = landPull(mergeHead, "main", "acme/web", "true") },
	} {
		h := newLandHost()
		set(h)
		got, err := h.read(t)
		if err == nil || got.Checks != "" || got.Conflict != "" || got.Reviews != "" || got.PathsComplete || got.BaseWithoutChecks {
			t.Errorf("%s: LandRead = %+v, %v; want an error and no answer", name, got, err)
		}
	}
}

func TestLandReadShowsAnotherHead(t *testing.T) {
	for name, set := range map[string]func(*landHost){
		"before": func(h *landHost) { h.pulls = []string{landPull(mergeOther, "release/1", "acme/web", "true")} },
		"after":  func(h *landHost) { h.pulls[1] = landPull(mergeOther, "release/1", "acme/web", "true") },
	} {
		h := newLandHost()
		set(h)
		if got, err := h.read(t); !errors.Is(err, gitprov.ErrHeadMoved) || got.PR.HeadSHA != mergeOther || got.Checks != "" {
			t.Errorf("%s: LandRead = %+v, %v; want ErrHeadMoved and the head it is at", name, got, err)
		}
	}
	h := newLandHost()
	h.graphql = landGraphQL(mergeOther, "null", "null")
	if _, err := h.read(t); !errors.Is(err, gitprov.ErrHeadMoved) {
		t.Errorf("reviews of another head: %v", err)
	}
}

func TestLandReadOfAClosedPullRequestReadsNothingElse(t *testing.T) {
	h := newLandHost()
	h.pulls = []string{strings.Replace(h.pulls[1], `"open"`, `"closed", "merged": true`, 1)}
	got, err := h.read(t)
	if !errors.Is(err, gitprov.ErrPRNotOpen) || got.PR.State != gitprov.PRMerged || len(h.asked) != 1 {
		t.Fatalf("LandRead = %+v, %v after %v", got, err, h.asked)
	}
}
