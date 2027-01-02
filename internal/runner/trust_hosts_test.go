package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// hostCaller is the service's front door for one run. The fake signer's tokens
// cannot pass the real one, so it checks only that the run sent both identities.
type hostCaller struct {
	credsvc.Verifier
	id credsvc.Identity
}

func (c hostCaller) Verify(_ context.Context, req credsvc.Request) (credsvc.Identity, error) {
	if req.JobIDToken != gitServiceIDToken || req.RunIDToken == "" {
		return credsvc.Identity{}, errors.New("the run did not present both of its identities")
	}
	return c.id, nil
}

type hostSecrets []byte

func (s hostSecrets) Latest(context.Context) ([]byte, error) { return s, nil }

// hostInTest answers a code host's requests from answers, by path and sorted
// query, and a 404 for the rest.
type hostInTest struct {
	auth    string // what every request must carry
	answers map[string]string
	mu      sync.Mutex
	asked   []string
}

func (h *hostInTest) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	asked := r.URL.Path
	if query := r.URL.Query().Encode(); query != "" {
		asked += "?" + query
	}
	h.mu.Lock()
	h.asked = append(h.asked, asked)
	h.mu.Unlock()
	body, ok := h.answers[asked]
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Header.Get("Authorization") != h.auth:
		w.WriteHeader(http.StatusUnauthorized)
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		body = `{}`
	}
	_, _ = io.WriteString(w, body)
}

// hostTrustService is the real credentials service of a project that holds repo,
// whose operator carol is linked to account carolID. Its calls to Bitbucket
// reach host.
func hostTrustService(t *testing.T, provider, carolID, token string, host http.Handler) *credsvc.Server {
	t.Helper()
	repo := provider + "/acme/app"
	db := gcpfake.NewRTDB(t)
	set := func(path, doc string) {
		var node any
		if err := json.Unmarshal([]byte(doc), &node); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		db.Set(path, node)
	}
	set(projectpolicy.PathShared(), `{
		"version": `+strconv.Itoa(projectpolicy.Version)+`, "allow_repos": ["`+repo+`"],
		"bitbucket_token": {"allow_repos": ["bitbucket/acme/app"], "proxy": true},
		"job_shapes": {"standard": {"cpu": 1, "memory": "2Gi"}},
		"image_catalog": {"entries": [{"name": "app", "default": true, "source": {"kind": "dockerfile", "repo": "acme/app", "path": ".fugaro/app.Dockerfile"}}]}
	}`)
	scope, err := accesslib.ParseScope(repo)
	if err != nil {
		t.Fatal(err)
	}
	roster, err := accesslib.Encode([]accesslib.Grant{{User: "user:carol@example.com", Role: accesslib.RoleOperator, Scope: scope}})
	if err != nil {
		t.Fatal(err)
	}
	set(accesslib.PathNode, string(roster))
	set(accesslib.PathAccounts, `{"accounts": [{"user": "user:carol@example.com", "`+provider+`": "`+carolID+`"}]}`)
	client, err := rtdb.New(db.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	slug, err := task.Slug(provider, "acme/app")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := credsvc.NewServer(credsvc.Config{
		Auth: hostCaller{id: credsvc.Identity{
			Slug: slug, Repo: repo, Run: svcRunID, Project: "aurora", Branch: "fugaro/" + svcRunID,
			Job: svcJob, JobAccount: credsvc.ProfileJobAccount("proj-1234"), JobClass: credsvc.ClassProfileJob,
			Workflow: "app", Purpose: string(identitywire.PurposeCode), ProfileJob: gcp.ProfileJobName("standard", "app"),
		}},
		Bundles:       &credsvc.BundleLoader{Source: hostSecrets(config.BitbucketSecret + ": " + token + "\n")},
		Policy:        credsvc.RTDBPolicy{DB: client},
		Kills:         credsvc.RTDBKills{DB: client},
		FollowUpTrust: credsvc.RTDBAccess{DB: client},
		State:         &creds.RTDBStore{DB: client}, Slips: &creds.RTDBStore{DB: client}, DB: client, Probes: client,
		Client: &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host != "api.bitbucket.org" {
				return nil, fmt.Errorf("the service called %s", r.URL.Host)
			}
			rec := httptest.NewRecorder()
			host.ServeHTTP(rec, r)
			return rec.Result(), nil
		})},
		AuditLog: slog.NewTextHandler(io.Discard, nil), Log: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return srv
}

// hostRun is a follow-up of pull request 7 in a job that reaches service.
func hostRun(t *testing.T, service http.Handler) *run {
	t.Helper()
	srv := httptest.NewServer(service)
	t.Cleanup(srv.Close)
	meta := gitMetadataFake(t, gitServiceIDToken)
	return proxiedRun(t, pushIdentity(t), func(r *run) {
		r.d.Env = []string{
			providers.EnvCredentialsServiceURL + "=" + srv.URL,
			metadataHostEnv + "=" + strings.TrimPrefix(meta.URL, "http://"),
		}
		r.d.RetryDelay = time.Millisecond
		r.spec.PR = 7
		r.follow = &followState{pr: gitprov.PRInfo{Number: 7, AuthorID: "9000"}}
	})
}

// wantDecided reads the comments and decides who counts as prepareFollowUp does.
// want is each author who counts, with why; links is whether each is linked.
func wantDecided(t *testing.T, r *run, want map[string][]string, links map[string]string, notes ...string) {
	t.Helper()
	all, err := r.provider.Comments(t.Context(), r.spec.PR)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 4 {
		t.Fatalf("the host listed %d comments, want 4", len(all))
	}
	who, err := r.askWhoCounts(t.Context(), all, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	sel := followup.Select(all, time.Time{}, who.trust, followup.DefaultLimits, r.redactor())
	if !maps.EqualFunc(sel.AuthorReasons, want, slices.Equal) || len(sel.Comments) != len(want) {
		t.Errorf("%d comments are used, by %v; want one each by %v", len(sel.Comments), sel.AuthorReasons, want)
	}
	if !slices.Contains(sel.UntrustedAuthors, "mallory") {
		t.Errorf("the stranger is not among those left out: %v", sel.UntrustedAuthors)
	}
	if got := r.authorLinks(t.Context(), sel, who); !maps.Equal(got, links) {
		t.Errorf("the links are %v, want %v", got, links)
	}
	if !slices.Equal(who.notes, notes) {
		t.Errorf("the notes are %q, want %q", who.notes, notes)
	}
}

func TestTheRealHostsDecide(t *testing.T) {
	const at = "2026-12-01T10:00:00Z"

	t.Run("github", func(t *testing.T) {
		token := "host-token-of-" + strings.ReplaceAll(t.Name(), "/", "-")
		person := func(id int, login, association string) string {
			return fmt.Sprintf(`{"id": %d, "body": "please change this", "created_at": %q, "author_association": %q, "user": {"id": %d, "login": %q, "type": "User"}}`,
				id+100, at, association, id, login)
		}
		can := func(permission string, id int) string {
			return fmt.Sprintf(`{"permission": %q, "user": {"id": %d}}`, permission, id)
		}
		host := &hostInTest{auth: "Bearer " + token, answers: map[string]string{
			"/graphql": `{"data": {"repository": {"pullRequest": {"reviewThreads": {"pageInfo": {"hasNextPage": false}, "nodes": []}}}}}`,
			"/repos/acme/app/pulls/7/reviews?per_page=100": `[]`,
			"/repos/acme/app/issues/7/comments?per_page=100": "[" + strings.Join([]string{
				person(1001, "ana", "CONTRIBUTOR"), person(1002, "bob", "COLLABORATOR"),
				person(1003, "carol", "MEMBER"), person(1004, "mallory", "NONE")}, ",") + "]",
			"/repos/acme/app/collaborators/ana/permission":     can("write", 1001),
			"/repos/acme/app/collaborators/bob/permission":     can("admin", 1002),
			"/repos/acme/app/collaborators/mallory/permission": can("read", 1004),
		}}
		api := httptest.NewServer(host)
		t.Cleanup(api.Close)
		p, err := github.New(github.Options{Owner: "acme", Repo: "app", BaseURL: api.URL, ServiceHeldKey: true})
		if err != nil {
			t.Fatal(err)
		}
		p.UseServiceTokens(hostToken(token))
		r := hostRun(t, hostTrustService(t, "github", "1003", token, http.NotFoundHandler()))
		r.provider = p

		wantDecided(t, r,
			map[string][]string{"ana": {gitprov.ReasonWriteAccess}, "bob": {gitprov.ReasonWriteAccess}, "carol": {followup.ReasonFugaroRole}},
			map[string]string{"ana": runstore.LinkNotLinked, "bob": runstore.LinkNotLinked, "carol": runstore.LinkLinked})
	})

	const (
		carolID   = "557058:00000000-0000-0000-0000-000000000003"
		reviewers = "/2.0/repositories/acme/app/effective-default-reviewers?"
	)
	account := func(n int, name string) string {
		return fmt.Sprintf(`"type": "user", "display_name": %q, "uuid": "{00000000-0000-4000-8000-%012d}"`, name, n)
	}
	accountID := func(n int) string { return fmt.Sprintf(`, "account_id": "557058:00000000-0000-0000-0000-%012d"`, n) }
	bitbucket := func(t *testing.T) (*hostInTest, *credsvc.Server) {
		token := "host-token-of-" + strings.ReplaceAll(t.Name(), "/", "-")
		var comments []string
		for i, name := range []string{"ana", "bob", "carol", "mallory"} {
			comments = append(comments, fmt.Sprintf(`{"id": %d, "created_on": %q, "content": {"raw": "please change this"}, "user": {%s}}`,
				i+1, at, account(i+1, name)+accountID(i+1)))
		}
		host := &hostInTest{auth: "Bearer " + token, answers: map[string]string{
			"/2.0/repositories/acme/app/pullrequests/7/comments?pagelen=100": `{"values": [` + strings.Join(comments, ",") + `]}`,
			reviewers + "pagelen=100": `{"values": [{"reviewer_type": "repository", "user": {` + account(1, "ana") + accountID(1) + `}}],
				"next": "https://api.bitbucket.org` + reviewers + `pagelen=100&page=2"}`,
			// No account_id, as Bitbucket may leave it out: the uuid is enough.
			reviewers + "page=2&pagelen=100": `{"values": [{"reviewer_type": "project", "user": {` + account(2, "bob") + `}}]}`,
		}}
		return host, hostTrustService(t, "bitbucket", carolID, token, host)
	}
	open := func(t *testing.T, service http.Handler) *run {
		r := hostRun(t, service)
		startForward(t, r)
		if err := r.openProvider(t.Context(), gitprov.KindBitbucket, "the workflow"); err != nil {
			t.Fatal(err)
		}
		return r
	}

	t.Run("bitbucket", func(t *testing.T) {
		_, service := bitbucket(t)
		wantDecided(t, open(t, service),
			map[string][]string{"ana": {gitprov.ReasonDefaultReviewer}, "bob": {gitprov.ReasonDefaultReviewer}, "carol": {followup.ReasonFugaroRole}},
			map[string]string{"ana": runstore.LinkNotLinked, "bob": runstore.LinkNotLinked, "carol": runstore.LinkLinked})
	})

	// A service released before the call answers it as any path it does not
	// know, so the real refusal of one is what the adapter must recognise.
	t.Run("bitbucket, a service that does not know the call", func(t *testing.T) {
		host, service := bitbucket(t)
		older := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.URL.Path = strings.Replace(r.URL.Path, "/effective-default-reviewers", "/a-call-of-a-later-release", 1)
			service.ServeHTTP(w, r)
		})
		wantDecided(t, open(t, older),
			map[string][]string{"carol": {followup.ReasonFugaroRole}},
			map[string]string{"carol": runstore.LinkLinked},
			"Not every author was checked: the credentials service does not serve default reviewers to this run (HTTP 400)")
		if slices.ContainsFunc(host.asked, func(uri string) bool { return strings.Contains(uri, "later-release") }) {
			t.Errorf("the refused call reached Bitbucket: %v", host.asked)
		}
	})
}

// hostToken is an installation token the service already minted.
type hostToken string

func (h hostToken) Token(context.Context, time.Duration) (string, time.Time, error) {
	return string(h), time.Now().Add(time.Hour), nil
}
