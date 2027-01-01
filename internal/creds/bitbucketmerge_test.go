package creds

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
)

func TestBitbucketMergeClient(t *testing.T) {
	head := strings.Repeat("a", 40)
	call := BitbucketMergeRequest{Repository: "acme/web", Number: 7, HeadSHA: head, Base: "main", Branch: "fugaro/x"}
	answer := func(outcome string) string { return `{"repository":"acme/web","number":7,"outcome":"` + outcome + `"}` }
	for name, tc := range map[string]struct {
		status int
		body   string
		want   gitprov.MergeOutcome
		err    error
	}{
		"merged":                 {200, answer("merged"), gitprov.MergeDone, nil},
		"already merged":         {200, answer("already-merged"), gitprov.MergeAlready, nil},
		"started":                {200, answer("started"), "", ErrBitbucketMergeUnknown},
		"unknown":                {200, answer("unknown"), "", ErrBitbucketMergeUnknown},
		"a word nobody knows":    {200, answer("landed"), "", ErrBitbucketMergeUnknown},
		"another pull request":   {200, strings.Replace(answer("merged"), "7", "8", 1), "", ErrBitbucketMergeUnknown},
		"not JSON":               {200, "<html>", "", ErrBitbucketMergeUnknown},
		"a front end's 504":      {504, "upstream request timeout", "", ErrBitbucketMergeUnknown},
		"a refusal":              {400, `{"error":"request_refused","reason":"head-moved"}`, "", ErrBitbucketMerge},
		"a service with no such": {404, `{"error":"not_found"}`, "", ErrBitbucketMerge},
	} {
		t.Run(name, func(t *testing.T) {
			asked, sent := 0, ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				asked, sent = asked+1, r.URL.Path+" "+r.Header.Get("Authorization")+" "+string(b)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			c := &ServiceBitbucketMerge{URL: srv.URL, IDToken: func(context.Context) (string, error) { return "id-token", nil }}
			got, err := c.Merge(t.Context(), call)
			if got != tc.want || !errors.Is(err, tc.err) || asked != 1 {
				t.Errorf("merge = %q, %v after %d calls", got, err, asked)
			}
			if want := BitbucketMergePath + ` Bearer id-token {"repository":"acme/web","number":7,"head_sha":"` + head + `","base":"main","branch":"fugaro/x"}`; sent != want {
				t.Errorf("sent %s", sent)
			}
			var ans *httpjson.ServiceAnswer
			if name == "a refusal" && (!errors.As(err, &ans) || ans.Reason != "head-moved") {
				t.Errorf("the refusal's reason is lost: %v", err)
			}
		})
	}
	for _, change := range []func(*BitbucketMergeRequest){
		func(r *BitbucketMergeRequest) { r.HeadSHA = head[:12] }, func(r *BitbucketMergeRequest) { r.HeadSHA = "" },
		func(r *BitbucketMergeRequest) { r.Base = "" }, func(r *BitbucketMergeRequest) { r.Branch = "" },
		func(r *BitbucketMergeRequest) { r.Number = 0 }, func(r *BitbucketMergeRequest) { r.Repository = "web" },
	} {
		bad := call
		change(&bad)
		c := &ServiceBitbucketMerge{URL: "http://127.0.0.1:1", IDToken: func(context.Context) (string, error) {
			t.Error("an identity was minted for a call that is not sent")
			return "", nil
		}}
		if _, err := c.Merge(t.Context(), bad); !errors.Is(err, ErrBitbucketMerge) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestBitbucketDraftClient(t *testing.T) {
	head := strings.Repeat("a", 40)
	call := BitbucketMergeRequest{Repository: "acme/web", Number: 7, HeadSHA: head, Base: "main", Branch: "fugaro/x"}
	for name, tc := range map[string]struct {
		draft  bool
		status int
		body   string
		ok     bool
	}{
		"made ready":             {false, 200, `{"repository":"acme/web","number":7,"outcome":"ready"}`, true},
		"made a draft":           {true, 200, `{"repository":"acme/web","number":7,"outcome":"draft"}`, true},
		"the other state":        {true, 200, `{"repository":"acme/web","number":7,"outcome":"ready"}`, false},
		"a refusal":              {true, 400, `{"error":"request_refused","reason":"head-moved"}`, false},
		"a front end's 504":      {false, 504, "upstream request timeout", false},
		"a service with no such": {false, 404, `{"error":"not_found"}`, false},
	} {
		t.Run(name, func(t *testing.T) {
			sent := ""
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				sent = r.URL.Path + " " + string(b)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer srv.Close()
			c := &ServiceBitbucketMerge{URL: srv.URL, IDToken: func(context.Context) (string, error) { return "id-token", nil }}
			if err := c.SetDraft(t.Context(), call, tc.draft); (err == nil) != tc.ok || (err != nil && !errors.Is(err, ErrBitbucketDraft)) {
				t.Errorf("err = %v", err)
			}
			state := map[bool]string{true: "draft", false: "ready"}[tc.draft]
			if want := BitbucketDraftPath + ` {"repository":"acme/web","number":7,"head_sha":"` + head + `","base":"main","branch":"fugaro/x","state":"` + state + `"}`; sent != want {
				t.Errorf("sent %s", sent)
			}
		})
	}
}
