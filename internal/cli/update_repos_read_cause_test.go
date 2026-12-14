package cli

//fugaro:labels update

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func unreadCause(t *testing.T, status int, body string) string {
	t.Helper()
	url := startEnrolledMintBody(t, status, body)
	setReviewReadIdentity(t)
	lc := enrolledLC(map[string]localcfg.Repo{
		"acme/app": {Provider: gitprov.KindGitHub, GitHubAppID: reviewHeadAppID},
	})
	lc.CredentialsService = &localcfg.CredentialsService{URL: url}
	stubEnrolledRead(t, nil, enrolledProvider)
	views, _ := readEnrolledRepos(context.Background(), enrolledIn{LC: lc})
	return onlyView(t, views).Unread
}

func startEnrolledMintBody(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestEnrolledReadNamesServiceBehind(t *testing.T) {
	body := `{"error":"unverified_run_identity","message":"refused"}`
	t.Setenv("CLAUDECODE", "")
	got := unreadCause(t, http.StatusForbidden, body)
	if !strings.Contains(got, "behind this release") || !strings.Contains(got, "this update reads again after it moves") {
		t.Errorf("the reason %q does not name the service being behind", got)
	}
	t.Setenv("CLAUDECODE", "1")
	// An agent's session reads nothing itself, so the line is checked where the
	// refusal is translated.
	err := enrolledReadRefusal(fmt.Errorf("%w: the service answered 403, refused: unverified_run_identity", github.ErrServiceRead))
	if !strings.Contains(err.Error(), "owner's own `fugaro update`") {
		t.Errorf("the agent's line %q does not name the owner's update", err)
	}
}

func TestEnrolledReadNamesMintClass(t *testing.T) {
	for class, want := range map[string]string{
		"app_key": "holds no usable GitHub App key",
		"stopped": "kill switch",
		"policy":  "project policy",
	} {
		got := unreadCause(t, http.StatusServiceUnavailable, `{"error":"state_unavailable","class":"`+class+`"}`)
		if !strings.Contains(got, want) {
			t.Errorf("class %s: the reason %q does not name %q", class, got, want)
		}
		if len(got) > 140 {
			t.Errorf("class %s: the reason is %d characters", class, len(got))
		}
	}
	got := unreadCause(t, http.StatusServiceUnavailable, `{"error":"state_unavailable","class":"upstream","upstream_status":401}`)
	if !strings.Contains(got, "(401)") {
		t.Errorf("the reason %q does not carry the upstream status", got)
	}
	got = unreadCause(t, http.StatusBadRequest, `{"error":"bad_shape"}`)
	if !strings.Contains(got, "shape") {
		t.Errorf("the reason %q does not name a refused request shape", got)
	}
	// An agent's session reads nothing itself, so the line is checked where the
	// refusal is translated.
	t.Setenv("CLAUDECODE", "1")
	got = enrolledReadRefusal(fmt.Errorf("%w: the service answered 503, refused: state_unavailable (app_key)", github.ErrServiceRead)).Error()
	if !strings.Contains(got, "the owner runs `fugaro creds set github-app-key`") || len(got) > 140 {
		t.Errorf("the agent's reason %q does not hand the owner the command within 140 characters", got)
	}
}

func TestJobImagesUnreadNamesCause(t *testing.T) {
	one := jobImagesUnreadLine(3, 3, map[string]bool{"the credentials service holds no usable GitHub App key": true})
	if !strings.Contains(one, "3 of 3 not checked: the credentials service holds") {
		t.Errorf("a shared cause is not named: %q", one)
	}
	many := jobImagesUnreadLine(2, 3, map[string]bool{"a": true, "b": true})
	if !strings.Contains(many, "may still run an image") {
		t.Errorf("mixed causes keep the general line: %q", many)
	}
}

type entriesProvider struct {
	gitprov.Provider
	err error
}

func (entriesProvider) Contents(context.Context, string, string) ([]byte, error) { return nil, nil }
func (entriesProvider) Tree(context.Context, string, string, gitprov.TreeLimit) ([]gitprov.TreeFile, error) {
	return nil, nil
}
func (entriesProvider) Commit(context.Context, string) (string, error) { return "", nil }
func (p entriesProvider) Entries(context.Context, string, string) ([]gitprov.DirEntry, error) {
	return []gitprov.DirEntry{{Name: "a", Dir: true}}, p.err
}

type noEntriesProvider struct{ entriesProvider }

func (noEntriesProvider) Entries() {}

func TestEnrolledReadsForwardsEntries(t *testing.T) {
	l, ok := enrolledReadThrough(entriesProvider{}).(gitprov.DirLister)
	if !ok {
		t.Fatal("the wrapped provider lost its directory listing")
	}
	got, err := l.Entries(context.Background(), "", "abc")
	if err != nil || len(got) != 1 || got[0].Name != "a" {
		t.Fatalf("Entries = %v, %v", got, err)
	}
	// A failure the service would not mint gets the same short reason as the other reads.
	refusal := fmt.Errorf("%w: the service answered 403, refused: unverified_run_identity", github.ErrServiceRead)
	l, _ = enrolledReadThrough(entriesProvider{err: refusal}).(gitprov.DirLister)
	if _, err := l.Entries(context.Background(), "", "abc"); err == nil || err.Error() != enrolledReadRefusal(refusal).Error() {
		t.Errorf("the refusal is not translated: %v", err)
	}
	if _, ok := enrolledReadThrough(noEntriesProvider{}).(gitprov.DirLister); ok {
		t.Error("a provider with no listing was given one")
	}
}
