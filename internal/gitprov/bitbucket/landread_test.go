package bitbucket

import (
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

const (
	landBase  = "3333333333333333333333333333333333333333"
	landOlder = "4444444444444444444444444444444444444444"
	landRepo  = "/2.0/repositories/acme/web"
	landSpec  = head + ".." + landBase
)

func landPull(sha, base, repo, participants string) string {
	return fmt.Sprintf(`{"id": 12, "state": "OPEN", "author": {"account_id": "557058:1", "uuid": "{f}"}, "participants": [%s],
		"source": {"branch": {"name": "fugaro/x"}, "commit": {"hash": %q}, "repository": {"full_name": %q}},
		"destination": {"branch": {"name": %q}, "commit": {"hash": "stale"}}}`, participants, sha[:12], repo, base)
}

func landBranch(name, sha string) string {
	return fmt.Sprintf(`{"values": [{"name": %q, "target": {"hash": %q}}]}`, name, sha)
}

func landCommitList(sha string, parents ...string) string {
	return `{"values": [{"hash": "` + sha + `", "parents": [{"hash": "` + strings.Join(parents, `"}, {"hash": "`) + `"}]}], "next": "NEXT"}`
}

// landReplies are the answers of a pull request that could land, by path: in
// turn, the last one for good. A reply that is a number is that HTTP status.
func landReplies() map[string][]string {
	return map[string][]string{
		"/pullrequests/12":                   {landPull(head, "main", "acme/web", "")},
		"branch fugaro/x":                    {landBranch("fugaro/x", head)},
		"branch main":                        {landBranch("main", landBase)},
		"/diffstat/" + landSpec:              {`{"values": [{"status": "renamed", "old": {"path": "auth/a.go"}, "new": {"path": "docs/a.go"}}], "next": "NEXT"}`, `{"values": [{"status": "added", "old": null, "new": {"path": "b.go"}}, {"status": "removed", "old": {"path": "c.go"}, "new": null}]}`},
		"/file-conflicts/" + landSpec:        {`{"values": []}`},
		"/commit/" + head + "/statuses":      {`{"values": [{"state": "SUCCESSFUL"}]}`},
		"/commits/" + head:                   {landCommitList(head, landOlder)},
		"/commits/" + landBase:               {`{"values": [{"hash": "` + landBase + `"}, {"hash": "` + landOlder + `"}], "next": "NEXT"}`},
		"/commit/" + landBase + "/statuses":  {`{"values": []}`},
		"/commit/" + landOlder + "/statuses": {`{"values": []}`},
	}
}

func landReadOf(t *testing.T, replies map[string][]string) (gitprov.LandRead, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, landRepo)
		if key == "/refs/branches" {
			key = "branch " + strings.TrimSuffix(strings.TrimPrefix(r.URL.Query().Get("q"), `name="`), `"`)
		}
		if strings.HasPrefix(key, "/diffstat/") && r.URL.Query().Get("topic") != "true" {
			t.Errorf("the diff is not from the merge base: %s", r.URL)
		}
		list := replies[key]
		if len(list) == 0 || r.Method != "GET" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			w.WriteHeader(http.StatusTeapot)
			return
		}
		if len(list) > 1 {
			replies[key] = list[1:]
		}
		var status int
		if _, err := fmt.Sscanf(list[0], "%d", &status); err == nil {
			w.WriteHeader(status)
			return
		}
		io.WriteString(w, strings.ReplaceAll(list[0], "NEXT", "http://"+r.Host+r.URL.Path+"?topic=true&page=2"))
	}))
	t.Cleanup(srv.Close)
	p, err := New(Options{Workspace: "acme", Slug: "web", Token: "bb-token-1234", BaseURL: srv.URL + "/2.0"})
	if err != nil {
		t.Fatal(err)
	}
	return p.LandRead(ctx, 12, head)
}

func TestLandReadAnswersEverythingAtTheHead(t *testing.T) {
	got, err := landReadOf(t, landReplies())
	if err != nil {
		t.Fatal(err)
	}
	if got.PR.Base != "main" || got.PR.SourceBranch != "fugaro/x" || got.PR.AuthorID != "557058:1" || got.AuthorUUID != "{f}" || got.PR.HeadSHA != head || got.Fork {
		t.Errorf("pull request = %+v, fork %v", got.PR, got.Fork)
	}
	if want := []string{"docs/a.go", "auth/a.go", "b.go", "c.go"}; !slices.Equal(got.Paths, want) || !got.PathsComplete || got.BaseSHA != landBase {
		t.Errorf("paths = %v, complete %v, against %s", got.Paths, got.PathsComplete, got.BaseSHA)
	}
	if got.Conflict != gitprov.LandConflictNone || got.Reviews != gitprov.LandReviewsNotReported || got.Checks != gitprov.LandChecksPass || got.BaseWithoutChecks {
		t.Errorf("LandRead = %+v", got)
	}
}

func TestLandReadEachAnswer(t *testing.T) {
	const statuses = "/commit/" + head + "/statuses"
	endless := slices.Repeat([]string{`{"values": [{"status": "added", "new": {"path": "a.go"}}], "next": "NEXT"}`}, 2)
	for name, tc := range map[string]struct {
		set map[string][]string
		ok  func(gitprov.LandRead) bool
	}{
		"a conflict": {map[string][]string{"/file-conflicts/" + landSpec: {`{"values": [{"path": "a.go", "scenario": "content"}]}`}},
			func(r gitprov.LandRead) bool { return r.Conflict == gitprov.LandConflictFound }},
		"changes requested": {map[string][]string{"/pullrequests/12": {landPull(head, "main", "acme/web", `{"state": "approved"}, {"state": "changes_requested"}, {"state": null}`)}},
			func(r gitprov.LandRead) bool { return r.Reviews == gitprov.LandReviewsChangesRequested }},
		"a failure on the second page": {map[string][]string{statuses: {`{"values": [{"state": "SUCCESSFUL"}], "next": "NEXT"}`, `{"values": [{"state": "FAILED"}]}`}},
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksFail }},
		"what failed, in the host's words": {map[string][]string{statuses: {`{"values": [{"state": "SUCCESSFUL", "name": "lint"}, {"state": "FAILED", "key": "unit", "description": "1 failed"}]}`}},
			func(r gitprov.LandRead) bool {
				return len(r.Failed) == 1 && r.Failed[0].Name == "unit" && r.Failed[0].Output == "1 failed"
			}},
		"a stopped build": {map[string][]string{statuses: {`{"values": [{"state": "STOPPED"}]}`}},
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksFail }},
		"a running build": {map[string][]string{statuses: {`{"values": [{"state": "INPROGRESS"}]}`}},
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksPending && r.ChecksMoving }},
		"no checks, the base has none": {map[string][]string{statuses: {`{"values": []}`}},
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksNone && r.BaseWithoutChecks }},
		"no checks, an older base commit has one": {map[string][]string{statuses: {`{"values": []}`}, "/commit/" + landOlder + "/statuses": {`{"values": [{"state": "FAILED"}]}`}},
			func(r gitprov.LandRead) bool { return r.Checks == gitprov.LandChecksNone && !r.BaseWithoutChecks }},
		"a merge commit on the branch": {map[string][]string{"/commits/" + head: {landCommitList(head, landOlder, landBase)}},
			func(r gitprov.LandRead) bool { return !r.PathsComplete && len(r.Paths) == 4 }},
		"a branch cut from an older base": {map[string][]string{"/commits/" + head: {landCommitList(head, strings.Repeat("5", 40))}},
			func(r gitprov.LandRead) bool { return !r.PathsComplete }},
		"a list with no end": {map[string][]string{"/diffstat/" + landSpec: endless},
			func(r gitprov.LandRead) bool { return !r.PathsComplete && len(r.Paths) == landMaxPages }},
	} {
		replies := landReplies()
		maps.Copy(replies, tc.set)
		if got, err := landReadOf(t, replies); err != nil || !tc.ok(got) {
			t.Errorf("%s: LandRead = %+v, %v", name, got, err)
		}
	}
}

func TestLandReadNeverAnswersForAnUnreadPart(t *testing.T) {
	const statuses = "/commit/" + head + "/statuses"
	pull := landPull(head, "main", "acme/web", "")
	for name, set := range map[string]map[string][]string{
		"the base":                      {"branch main": {"403"}},
		"the files":                     {"/diffstat/" + landSpec: {"555"}},
		"no file list":                  {"/diffstat/" + landSpec: {`{}`}},
		"a rename without its old path": {"/diffstat/" + landSpec: {`{"values": [{"status": "renamed", "new": {"path": "a.go"}}]}`}},
		"the branch's commits":          {"/commits/" + head: {"403"}},
		"no commits of the branch":      {"/commits/" + head: {`{}`}},
		"the conflicts":                 {"/file-conflicts/" + landSpec: {"403"}},
		"no conflict list":              {"/file-conflicts/" + landSpec: {`{}`}},
		"the checks":                    {statuses: {"403"}},
		"no check list":                 {statuses: {`{}`}},
		"checks with no end":            {statuses: {`{"values": [{"state": "SUCCESSFUL"}], "next": "NEXT"}`}},
		"the base's commits":            {statuses: {`{"values": []}`}, "/commits/" + landBase: {"403"}},
		"the base's checks":             {statuses: {`{"values": []}`}, "/commit/" + landOlder + "/statuses": {"403"}},
		"a fork":                        {"/pullrequests/12": {landPull(head, "main", "stranger/web", "")}},
		"the second read":               {"/pullrequests/12": {pull, "502"}},
		"a base changed meanwhile":      {"/pullrequests/12": {pull, landPull(head, "release", "acme/web", "")}},
	} {
		replies := landReplies()
		maps.Copy(replies, set)
		got, err := landReadOf(t, replies)
		if err == nil || got.Checks != "" || got.Conflict != "" || got.Reviews != "" || got.PathsComplete || got.BaseWithoutChecks {
			t.Errorf("%s: LandRead = %+v, %v; want an error and no answer", name, got, err)
		}
		if got.Fork != (name == "a fork") {
			t.Errorf("%s: fork = %v", name, got.Fork)
		}
	}
}

// The pull request names 12 digits of its head; the last case shares them.
func TestLandReadShowsAnotherHead(t *testing.T) {
	twin := head[:12] + strings.Repeat("2", 28)
	for name, set := range map[string]map[string][]string{
		"before":                {"/pullrequests/12": {landPull(landOlder, "main", "acme/web", "")}, "branch fugaro/x": {landBranch("fugaro/x", landOlder)}},
		"after":                 {"branch fugaro/x": {landBranch("fugaro/x", head), landBranch("fugaro/x", landOlder)}},
		"the same abbreviation": {"branch fugaro/x": {landBranch("fugaro/x", twin)}},
	} {
		replies := landReplies()
		maps.Copy(replies, set)
		if got, err := landReadOf(t, replies); !errors.Is(err, gitprov.ErrHeadMoved) || got.PR.HeadSHA == head || len(got.PR.HeadSHA) != 40 || got.Checks != "" {
			t.Errorf("%s: LandRead = %+v, %v; want ErrHeadMoved and the head it is at", name, got, err)
		}
	}
}

// The host's 12 digits are no head to compare a full commit with.
func TestLandReadNamesNoHeadItDidNotRead(t *testing.T) {
	for name, replies := range map[string][]string{"at once": {"502"}, "moved": {"502"}, "later": {landBranch("fugaro/x", head), "502"}} {
		all := landReplies()
		all["branch fugaro/x"] = replies
		if name == "moved" {
			all["/pullrequests/12"] = []string{landPull(landOlder, "main", "acme/web", "")}
		}
		if got, err := landReadOf(t, all); err == nil || got.PR.HeadSHA != "" || got.PR.Number != 12 {
			t.Errorf("%s: LandRead = %+v, %v; want an error and no head", name, got, err)
		}
	}
}

func TestLandReadOfAClosedPullRequest(t *testing.T) {
	replies := map[string][]string{"/pullrequests/12": {strings.Replace(landPull(head, "main", "acme/web", ""), "OPEN", "MERGED", 1)}}
	if got, err := landReadOf(t, replies); !errors.Is(err, gitprov.ErrPRNotOpen) || got.PR.State != gitprov.PRMerged {
		t.Fatalf("LandRead = %+v, %v", got, err)
	}
}
