package bbtokens

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const acmeApp = "bitbucket/acme/app"

var acmeProject = projectpolicy.RepoProject{Key: "ACME", UUID: projectUUID}

func legacyPolicy(coverage ...string) *projectpolicy.Policy {
	return &projectpolicy.Policy{BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: coverage}}
}

func TestRepoProjectUsesSelectedToken(t *testing.T) {
	f := newProjectFake(t)
	f.reply("acme", "app", http.StatusOK, projectUUID)
	records := []Record{
		{Name: "bitbucket-token--ws", Type: TypeWorkspace, Coverage: []string{"bitbucket/acme/*"}},
		{Name: "bitbucket-token--one", Type: TypeRepo, Coverage: []string{acmeApp}},
	}
	snap := Snapshot{Bundle: testTokens{"bitbucket-token--ws": "ws-value", "bitbucket-token--one": "one-value"}}
	l := NewProjectLookup(records, snap.Bundle, f.client())
	got, err := l.Admission(NewSelector(records, l, fakeStatus{}), snap).RepoProject(context.Background(), acmeApp)
	if err != nil || got != acmeProject {
		t.Fatalf("RepoProject = %v, %v", got, err)
	}
	if seen := f.seen(); len(seen) != 1 || seen[0].auth != "Bearer one-value" {
		t.Fatalf("asked %+v, want the repository token alone", seen)
	}
}

func TestRepoProjectAdmissionUnknownIsNotNone(t *testing.T) {
	f := newProjectFake(t)
	f.reply("acme", "app", http.StatusInternalServerError, "")
	snap := Snapshot{Policy: legacyPolicy("bitbucket/acme/acme/*"), Bundle: testTokens{LegacyName: "legacy-value"}}
	l := NewProjectLookup(nil, snap.Bundle, f.client())
	sel := NewSelector(nil, l, fakeStatus{})
	ctx := context.Background()

	_, err := sel.Select(ctx, snap, acmeApp, false)
	if ref := refusalClass(t, err); ref.Class != ClassNotCovered {
		t.Fatalf("Select = %v, want not covered", err)
	}
	if _, err := l.Admission(sel, snap).RepoProject(ctx, acmeApp); err == nil {
		t.Fatal("a failed lookup answered \"in no project\"")
	}
	// Not covered with nothing failed is "in no project".
	got, err := l.Admission(sel, snap).RepoProject(ctx, "bitbucket/other/app")
	if err != nil || got != (projectpolicy.RepoProject{}) {
		t.Fatalf("uncovered = %v, %v", got, err)
	}
}

func TestCoverageAsksCandidateToken(t *testing.T) {
	f := newProjectFake(t)
	f.reply("acme", "app", http.StatusOK, projectUUID)
	// The workspace token could read it too, and is not asked about coverage
	// that is the legacy record's.
	records := []Record{{Name: "bitbucket-token--ws", Type: TypeWorkspace, Coverage: []string{"bitbucket/other/*"}}}
	snap := Snapshot{
		Policy: legacyPolicy("bitbucket/acme/acme/*"),
		Bundle: testTokens{"bitbucket-token--ws": "ws-value", LegacyName: "legacy-value"},
	}
	l := NewProjectLookup(records, snap.Bundle, f.client())
	choice, err := NewSelector(records, l, fakeStatus{}).Select(context.Background(), snap, acmeApp, false)
	if err != nil || choice.Name != LegacyName {
		t.Fatalf("Select = %v, %v", choice, err)
	}
	if seen := f.seen(); len(seen) != 1 || seen[0].auth != "Bearer legacy-value" {
		t.Fatalf("asked %+v, want the candidate's own token alone", seen)
	}
}

func TestRepoProjectEvictsOn403(t *testing.T) {
	f := newProjectFake(t)
	f.reply("acme", "app", http.StatusOK, projectUUID)
	l := NewProjectLookup(nil, testTokens{tokCI: "ci-value", LegacyName: "legacy-value"}, f.client())
	now := time.Unix(0, 0)
	l.now = func() time.Time { return now }
	ask := func(tok Name, want projectpolicy.RepoProject, calls int) {
		t.Helper()
		got, err := l.RepoProjectOf(context.Background(), acmeApp, tok)
		if err != nil || got != want || len(f.seen()) != calls {
			t.Fatalf("%s: got %v, %v after %d calls; want %v after %d", tok, got, err, len(f.seen()), want, calls)
		}
	}
	ask(tokCI, acmeProject, 1)
	ask(tokCI, acmeProject, 1)
	f.reply("acme", "app", http.StatusForbidden, "")
	// Another token never reads the first one's held answer, and its 403
	// evicts it.
	ask(LegacyName, projectpolicy.RepoProject{}, 2)
	ask(tokCI, projectpolicy.RepoProject{}, 3)

	f.reply("acme", "app", http.StatusOK, projectUUID)
	ask(tokCI, acmeProject, 4)
	l.Evict(acmeApp) // the proxy's own 403 or 404
	ask(tokCI, acmeProject, 5)
	now = now.Add(ProjectLookupTTL)
	ask(tokCI, acmeProject, 6)

	if _, err := l.RepoProjectOf(context.Background(), acmeApp, "bitbucket-token--absent"); err == nil {
		t.Fatal("a token with no value answered")
	}
}

func TestCoverageByProjectSpendsNoWiderToken(t *testing.T) {
	f := newProjectFake(t)
	f.reply("acme", "app", http.StatusOK, projectUUID)
	records := []Record{{Name: "bitbucket-token--one", Type: TypeRepo, Coverage: []string{acmeApp}}}
	snap := Snapshot{
		Policy: legacyPolicy("bitbucket/acme/acme/*"),
		Bundle: testTokens{"bitbucket-token--one": "one-value", LegacyName: "legacy-value"},
	}
	l := NewProjectLookup(records, snap.Bundle, f.client())
	got, err := l.Admission(NewSelector(records, l, fakeStatus{}), snap).RepoProject(context.Background(), acmeApp)
	if err != nil || got != acmeProject {
		t.Fatalf("RepoProject = %v, %v", got, err)
	}
	if seen := f.seen(); len(seen) != 1 || seen[0].auth != "Bearer one-value" {
		t.Fatalf("asked %+v, want the repository token alone", seen)
	}
}

func TestCoverageByProjectHeldTokenIsNotAsked(t *testing.T) {
	for state, class := range map[State]RefusalClass{StateBroken: ClassBroken, StateExhausted: ClassThrottled} {
		f := newProjectFake(t)
		snap := Snapshot{Policy: legacyPolicy("bitbucket/acme/acme/*"), Bundle: testTokens{LegacyName: "legacy-value"}}
		l := NewProjectLookup(nil, snap.Bundle, f.client())
		status := fakeStatus{marks: map[Name]Status{LegacyName: {State: state}}}
		_, err := NewSelector(nil, l, status).Select(context.Background(), snap, acmeApp, false)
		if ref := refusalClass(t, err); ref.Class != class || len(f.seen()) != 0 {
			t.Errorf("%s: %v after %d calls, want %s and none", state, err, len(f.seen()), class)
		}
	}
}

func TestRepoProjectNamedNoneIsAnError(t *testing.T) {
	f := newProjectFake(t)
	f.reply("acme", "app", http.StatusOK, "")
	l := NewProjectLookup(nil, testTokens{tokCI: "ci-value"}, f.client())
	got, err := l.RepoProjectOf(context.Background(), acmeApp, tokCI)
	if err == nil || got != (projectpolicy.RepoProject{}) {
		t.Fatalf("RepoProjectOf = %v, %v", got, err)
	}

	// The same through admission, where a project token's own lookup is what
	// would cover the repository.
	records := []Record{projectRecord(tokCI, projectUUID)}
	snap := Snapshot{Bundle: testTokens{tokCI: "ci-value"}}
	l = NewProjectLookup(records, snap.Bundle, f.client())
	got, err = l.Admission(NewSelector(records, l, fakeStatus{}), snap).RepoProject(context.Background(), acmeApp)
	if err == nil || got != (projectpolicy.RepoProject{}) {
		t.Fatalf("project token: RepoProject = %v, %v", got, err)
	}
}
