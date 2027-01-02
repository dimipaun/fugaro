package bitbucket

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// mergeHost is pull request 12 of acme/web as Bitbucket answers it. Each field
// is what one test changes.
type mergeHost struct {
	title, state, draft, repo, branch, base, author, short, tip, queues string

	userStatus, prStatus, tipStatus, queueStatus int

	status int
	answer string
	drop   bool // the connection is cut with no answer to the merge

	// mu guards what the handler writes: a cut connection gives the client
	// no happens-before with the handler that cut it.
	mu     sync.Mutex
	calls  []string
	puts   []string
	merges int
}

func (h *mergeHost) merged() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.merges
}

func landable() *mergeHost {
	return &mergeHost{state: "OPEN", draft: "false", repo: `{"full_name":"acme/web"}`, branch: "fugaro/x", base: "main",
		author: `{"uuid":"{fugaro}"}`, short: head[:12], tip: head, queues: `{"values":[]}`,
		userStatus: 200, prStatus: 200, tipStatus: 200, queueStatus: 200, status: 200, answer: `{"id":12,"state":"MERGED"}`}
}

func (h *mergeHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, r.Method+" "+strings.TrimPrefix(r.URL.Path, "/2.0"))
	reply := func(status int, body string) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
	const repo = "/2.0/repositories/acme/web"
	switch r.Method + " " + r.URL.Path {
	case "GET /2.0/user":
		reply(h.userStatus, `{"uuid":"{self}"}`)
	case "GET " + repo + "/merge-queues":
		if r.URL.Query().Get("target_branch") != "main" {
			reply(http.StatusTeapot, "")
			return
		}
		reply(h.queueStatus, h.queues)
	case "GET " + repo + "/pullrequests/12":
		reply(h.prStatus, fmt.Sprintf(`{"id":12,"title":%q,"state":%q,"draft":%s,"author":%s,"source":{"branch":{"name":%q},"commit":{"hash":%q},"repository":%s},"destination":{"branch":{"name":%q}}}`,
			h.title, h.state, h.draft, h.author, h.branch, h.short, h.repo, h.base))
	case "GET " + repo + "/refs/branches":
		reply(h.tipStatus, fmt.Sprintf(`{"values":[{"name":"fugaro/x","target":{"hash":%q}}]}`, h.tip))
	case "PUT " + repo + "/pullrequests/12":
		b, _ := io.ReadAll(r.Body)
		h.puts = append(h.puts, string(b))
		reply(h.status, h.answer)
	case "POST " + repo + "/pullrequests/12/merge":
		h.merges++
		if h.drop {
			panic(http.ErrAbortHandler)
		}
		reply(h.status, h.answer)
	default:
		reply(http.StatusTeapot, "")
	}
}

func (h *mergeHost) open(t *testing.T) *Provider {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p, err := New(Options{Workspace: "acme", Slug: "web", Token: "bb-token-1234", BaseURL: srv.URL + "/2.0",
		OwnIdentities: projectpolicy.BitbucketTokenIdentities{"{fugaro}"}})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func wanted() MergeWant {
	return MergeWant{Number: 12, Head: head, Base: "main", Branch: "fugaro/x", Record: func() error { return nil }}
}

func TestBitbucketMergeRechecksHeadAndBase(t *testing.T) {
	h := landable()
	w, recorded := wanted(), -1
	w.Record = func() error { recorded = h.merges; return nil }
	got, err := h.open(t).MergeRechecked(ctx, w)
	if err != nil || got != gitprov.MergeDone || h.merges != 1 || recorded != 0 {
		t.Fatalf("merge = %q, %v after %d merges, recorded at %d", got, err, h.merges, recorded)
	}
	n := len(h.calls)
	if n < 3 || !strings.HasSuffix(h.calls[n-3], "/pullrequests/12") || !strings.HasSuffix(h.calls[n-2], "/refs/branches") || !strings.HasSuffix(h.calls[n-1], "/merge") {
		t.Errorf("the re-read is not right before the merge: %q", h.calls)
	}
}

func TestBitbucketMergeRechecksHeadAndBaseAndMergesNothingElse(t *testing.T) {
	other := strings.Repeat("2", 40)
	for name, tc := range map[string]struct {
		host   func(*mergeHost)
		want   func(*MergeWant)
		reason string
	}{
		"the head moved":                     {host: func(h *mergeHost) { h.short, h.tip = other[:12], other }, reason: MergeHeadMoved},
		"only the branch's tip moved":        {host: func(h *mergeHost) { h.tip = other }, reason: MergeHeadMoved},
		"a tip that shares the abbreviation": {host: func(h *mergeHost) { h.tip = head[:12] + strings.Repeat("3", 28) }, reason: MergeHeadMoved},
		"no head":                            {host: func(h *mergeHost) { h.short = "" }, reason: MergeHeadMoved},
		"the base moved":                     {host: func(h *mergeHost) { h.base = "release" }, reason: MergeBaseChanged},
		"another branch":                     {host: func(h *mergeHost) { h.branch = "fugaro/y" }, reason: MergeOtherBranch},
		"a fork":                             {host: func(h *mergeHost) { h.repo = `{"full_name":"mallory/web"}` }, reason: MergeFork},
		"a fork that is gone":                {host: func(h *mergeHost) { h.repo = "null" }, reason: MergeFork},
		"a person's pull request":            {host: func(h *mergeHost) { h.author = `{"uuid":"{person}"}` }, reason: MergeOtherAuthor},
		"no author":                          {host: func(h *mergeHost) { h.author = "null" }, reason: MergeOtherAuthor},
		"declined":                           {host: func(h *mergeHost) { h.state = "DECLINED" }, reason: MergeNotOpen},
		"a draft":                            {host: func(h *mergeHost) { h.draft = "true" }, reason: MergeDraft},
		"a merge queue":                      {host: func(h *mergeHost) { h.queues = `{"values":[{"state":"ACTIVE"}]}` }, reason: MergeQueued},
		"an unreadable pull request":         {host: func(h *mergeHost) { h.prStatus = 500 }, reason: MergeUnread},
		"an unknown state":                   {host: func(h *mergeHost) { h.state = "QUEUED" }, reason: MergeUnread},
		"an unreadable tip":                  {host: func(h *mergeHost) { h.tipStatus = 403 }, reason: MergeUnread},
		"an abbreviated tip":                 {host: func(h *mergeHost) { h.tip = head[:12] }, reason: MergeUnread},
		"an unreadable queue":                {host: func(h *mergeHost) { h.queueStatus = 403 }, reason: MergeUnread},
		"a queue answer with no list":        {host: func(h *mergeHost) { h.queues = `{}` }, reason: MergeUnread},
		"an unreadable identity":             {host: func(h *mergeHost) { h.userStatus = 500 }, reason: MergeUnread},
		"no expected head":                   {want: func(w *MergeWant) { w.Head = "" }, reason: MergeBadCall},
		"an abbreviated expected head":       {want: func(w *MergeWant) { w.Head = head[:12] }, reason: MergeBadCall},
		"no expected base":                   {want: func(w *MergeWant) { w.Base = "" }, reason: MergeBadCall},
		"no expected branch":                 {want: func(w *MergeWant) { w.Branch = "" }, reason: MergeBadCall},
		"no number":                          {want: func(w *MergeWant) { w.Number = 0 }, reason: MergeBadCall},
		"nothing to record with":             {want: func(w *MergeWant) { w.Record = nil }, reason: MergeBadCall},
		"a record that failed":               {want: func(w *MergeWant) { w.Record = func() error { return errors.New("no log") } }, reason: MergeUnrecorded},
	} {
		t.Run(name, func(t *testing.T) {
			h, w := landable(), wanted()
			if tc.host != nil {
				tc.host(h)
			}
			if tc.want != nil {
				tc.want(&w)
			}
			got, err := h.open(t).MergeRechecked(ctx, w)
			var mr *MergeRefusal
			if !errors.As(err, &mr) || mr.Reason != tc.reason || got != "" {
				t.Errorf("merge = %q, %v; want the refusal %q", got, err, tc.reason)
			}
			if h.merges != 0 {
				t.Errorf("Bitbucket was asked to merge %d times", h.merges)
			}
		})
	}
}

// The token's own account is Fugaro too: an installation with one untyped token
// publishes no identity. An inactive queue merges at once.
func TestBitbucketMergeRechecksHeadAndBaseForTheTokensOwnAccount(t *testing.T) {
	h := landable()
	h.author, h.queues = `{"uuid":"{self}"}`, `{"values":[{"state":"INACTIVE"}]}`
	if got, err := h.open(t).MergeRechecked(ctx, wanted()); err != nil || got != gitprov.MergeDone {
		t.Errorf("merge = %q, %v", got, err)
	}
}

func TestBitbucketMergeAsksOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		host   func(*mergeHost)
		want   gitprov.MergeOutcome
		reason string
		merges int
	}{
		"already merged":        {host: func(h *mergeHost) { h.state = "MERGED" }, want: gitprov.MergeAlready},
		"asynchronous":          {host: func(h *mergeHost) { h.status, h.answer = 202, "" }, want: gitprov.MergeStarted, merges: 1},
		"no answer":             {host: func(h *mergeHost) { h.drop = true }, want: gitprov.MergeUnknown, merges: 1},
		"an unreadable answer":  {host: func(h *mergeHost) { h.answer = "<html>" }, want: gitprov.MergeUnknown, merges: 1},
		"an empty answer":       {host: func(h *mergeHost) { h.answer = "" }, want: gitprov.MergeUnknown, merges: 1},
		"another pull request":  {host: func(h *mergeHost) { h.answer = `{"id":13,"state":"MERGED"}` }, want: gitprov.MergeUnknown, merges: 1},
		"still open":            {host: func(h *mergeHost) { h.answer = `{"id":12,"state":"OPEN"}` }, want: gitprov.MergeUnknown, merges: 1},
		"Bitbucket's own 555":   {host: func(h *mergeHost) { h.status = 555 }, want: gitprov.MergeUnknown, merges: 1},
		"a failed host":         {host: func(h *mergeHost) { h.status = 502 }, want: gitprov.MergeUnknown, merges: 1},
		"a conflict":            {host: func(h *mergeHost) { h.status = 400 }, reason: MergeHostRefused, merges: 1},
		"a ref that changed":    {host: func(h *mergeHost) { h.status = 409 }, reason: MergeHostRefused, merges: 1},
		"a passing limit":       {host: func(h *mergeHost) { h.status = 429 }, reason: MergeRateLimited, merges: 1},
		"a token without merge": {host: func(h *mergeHost) { h.status = 403 }, reason: MergeNotPermitted, merges: 1},
	} {
		t.Run(name, func(t *testing.T) {
			h := landable()
			tc.host(h)
			got, err := h.open(t).MergeRechecked(ctx, wanted())
			var mr *MergeRefusal
			if got != tc.want || (err != nil) != (tc.reason != "") || tc.reason != "" && (!errors.As(err, &mr) || mr.Reason != tc.reason) {
				t.Errorf("merge = %q, %v; want %q %s", got, err, tc.want, tc.reason)
			}
			if n := h.merged(); n != tc.merges {
				t.Errorf("Bitbucket was asked to merge %d times, want %d", n, tc.merges)
			}
		})
	}
}

// Nothing that merged by Provider.Merge before can reach the new call through
// the interfaces it holds.
func TestBitbucketMergeIsNotTheProvidersMerge(t *testing.T) {
	h := landable()
	var prov gitprov.Provider = h.open(t)
	if err := prov.Merge(ctx, 12, head); !errors.Is(err, gitprov.ErrMergeNoHeadPrecondition) {
		t.Errorf("Merge = %v, want ErrMergeNoHeadPrecondition", err)
	}
	if len(h.calls) != 0 {
		t.Errorf("Bitbucket saw %q", h.calls)
	}
}

func TestBitbucketDraftRechecksHeadAndBase(t *testing.T) {
	for name, tc := range map[string]struct {
		title, draft string
		want         bool
		puts         []string
	}{
		"ready":                       {title: "Add search", draft: "true", puts: []string{`{"draft":false,"title":"Add search"}`}},
		"ready, with the prefix":      {title: "[DRAFT] Add search", draft: "false", puts: []string{`{"draft":false,"title":"Add search"}`}},
		"ready already":               {title: "Add search", draft: "false"},
		"a draft again":               {title: "Add search", draft: "false", want: true, puts: []string{`{"draft":true,"title":"Add search"}`}},
		"a draft already":             {title: "Add search", draft: "true", want: true},
		"a draft already, by prefix ": {title: "[DRAFT] Add search", draft: "false", want: true},
	} {
		t.Run(name, func(t *testing.T) {
			h, w, recorded := landable(), wanted(), 0
			h.title, h.draft, h.answer = tc.title, tc.draft, fmt.Sprintf(`{"id":12,"title":"Add search","draft":%v}`, tc.want)
			w.Record = func() error { recorded += 1 + len(h.puts); return nil }
			err := h.open(t).DraftRechecked(ctx, w, tc.want)
			if err != nil || strings.Join(h.puts, "|") != strings.Join(tc.puts, "|") || recorded != len(tc.puts) || h.merges != 0 {
				t.Errorf("err = %v, wrote %q, recorded %d", err, h.puts, recorded)
			}
		})
	}
}

func TestBitbucketDraftChangesNothingElse(t *testing.T) {
	other := strings.Repeat("2", 40)
	for name, tc := range map[string]struct {
		host   func(*mergeHost)
		want   func(*MergeWant)
		reason string
		puts   int
	}{
		"the head moved":              {host: func(h *mergeHost) { h.short, h.tip = other[:12], other }, reason: MergeHeadMoved},
		"only the branch's tip moved": {host: func(h *mergeHost) { h.tip = other }, reason: MergeHeadMoved},
		"the base moved":              {host: func(h *mergeHost) { h.base = "release" }, reason: MergeBaseChanged},
		"another branch":              {host: func(h *mergeHost) { h.branch = "fugaro/y" }, reason: MergeOtherBranch},
		"a fork":                      {host: func(h *mergeHost) { h.repo = `{"full_name":"mallory/web"}` }, reason: MergeFork},
		"a person's pull request":     {host: func(h *mergeHost) { h.author = `{"uuid":"{person}"}` }, reason: MergeOtherAuthor},
		"merged":                      {host: func(h *mergeHost) { h.state = "MERGED" }, reason: MergeNotOpen},
		"an unreadable tip":           {host: func(h *mergeHost) { h.tipStatus = 403 }, reason: MergeUnread},
		"no expected head":            {want: func(w *MergeWant) { w.Head = "" }, reason: MergeBadCall},
		"a record that failed":        {want: func(w *MergeWant) { w.Record = func() error { return errors.New("no log") } }, reason: MergeUnrecorded},
		"Bitbucket refuses":           {host: func(h *mergeHost) { h.status = 400 }, reason: MergeDraftRefused, puts: 1},
		"a token that may not":        {host: func(h *mergeHost) { h.status = 403 }, reason: MergeNotPermitted, puts: 1},
		"Bitbucket's own limit":       {host: func(h *mergeHost) { h.status = 429 }, reason: MergeRateLimited, puts: 1},
		"still a draft after":         {host: func(h *mergeHost) { h.answer = `{"id":12,"draft":true}` }, reason: MergeUnread, puts: 1},
	} {
		t.Run(name, func(t *testing.T) {
			h, w := landable(), wanted()
			h.draft = "true"
			if tc.host != nil {
				tc.host(h)
			}
			if tc.want != nil {
				tc.want(&w)
			}
			err := h.open(t).DraftRechecked(ctx, w, false)
			var r *MergeRefusal
			if !errors.As(err, &r) || r.Reason != tc.reason || len(h.puts) != tc.puts || h.merges != 0 {
				t.Errorf("err = %v, want %s; wrote %q", err, tc.reason, h.puts)
			}
		})
	}
}
