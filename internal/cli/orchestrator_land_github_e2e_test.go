package cli

//fugaro:labels orchestrator

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os/exec"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// Whole landings on GitHub, through what the daemon really uses: its tick, its
// openers and token sources, the real credentials service and its mints. GitHub is
// a stand-in, and it is strict, because a lenient one hid that the daemon could
// land nothing (#7812).

const (
	ghAppID = "314"
	ghNode  = "PR_node7"
	ghBot   = "fugaro-aurora"
)

// The tokens, by the permissions that the service asked GitHub for.
var ghPurposes = map[string]string{
	"checks:read contents:read metadata:read pull_requests:read statuses:read": "read",
	"administration:read contents:read metadata:read pull_requests:read":       "gate",
	"contents:write metadata:read pull_requests:write":                         "merge",
	"metadata:read pull_requests:write":                                        "label",
	"contents:read metadata:read pull_requests:read":                           "person",
}

// ghPermissionDocs is where each permission below is from.
const ghPermissionDocs = "docs.github.com/en/rest/authentication/permissions-required-for-github-apps (2022-11-28)"

type ghRoute struct {
	method string
	path   *regexp.Regexp
	query  string
	// needs is any one of these permissions, as ghPermissionDocs lists them, and
	// none for an endpoint that it does not list.
	needs []string
	// by are the tokens that this call may come with.
	by    []string
	serve func(g *strictGitHub, m []string, body map[string]any) (int, any)
}

func ghAt(path string) *regexp.Regexp { return regexp.MustCompile("^" + path + "$") }

const ghRepo = "/repos/acme/app"

var ghRoutes = []ghRoute{
	{"GET", ghAt(ghRepo + "/pulls/7"), "", []string{"pull_requests:read", "contents:read"}, []string{"read", "gate", "merge", "label"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) { return 200, g.pull() }},
	{"GET", ghAt(ghRepo + "/pulls"), "direction=desc&head=acme:BRANCH&per_page=1&sort=created&state=all", []string{"pull_requests:read"}, []string{"read"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) { return 200, []any{g.pull()} }},
	{"GET", ghAt(ghRepo + "/pulls"), "per_page=100&state=open", []string{"pull_requests:read"}, []string{"label"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) {
			if g.w.prov.State.PRs[0].State == gitprov.PRMerged {
				return 200, []any{}
			}
			return 200, []any{g.pull()}
		}},
	{"GET", ghAt(ghRepo + "/pulls/7/files"), "per_page=100", []string{"pull_requests:read"}, []string{"read"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) {
			return 200, []any{map[string]any{"filename": "fetch.sh", "status": "added", "changes": 1, "patch": "@@ -0,0 +1 @@\n+echo retry",
				"contents_url": "https://api.github.com" + ghRepo + "/contents/fetch.sh?ref=" + g.w.head}}
		}},
	{"GET", ghAt(ghRepo + "/commits/heads/(main)"), "", []string{"contents:read"}, []string{"read"},
		func(g *strictGitHub, m []string, _ map[string]any) (int, any) {
			return 200, map[string]any{"sha": g.git("rev-parse", m[1])}
		}},
	{"GET", ghAt(ghRepo + `/compare/(\w{40})\.\.\.(\w{40})`), "per_page=100", []string{"contents:read"}, []string{"read"},
		func(g *strictGitHub, m []string, _ map[string]any) (int, any) {
			var files, commits []any
			for _, name := range strings.Fields(g.git("diff", "--name-only", m[1]+"..."+m[2])) {
				files = append(files, map[string]any{"filename": name, "status": "modified"})
			}
			for _, sha := range strings.Fields(g.git("rev-list", m[1]+".."+m[2])) {
				commits = append(commits, map[string]any{"sha": sha, "parents": []any{map[string]any{"sha": sha + "^"}}})
			}
			return 200, map[string]any{"base_commit": map[string]any{"sha": m[1]}, "total_commits": len(commits), "commits": commits, "files": files}
		}},
	{"GET", ghAt(ghRepo + `/commits/(\w{40})/check-runs`), "per_page=100", []string{"checks:read"}, []string{"read"},
		func(g *strictGitHub, m []string, _ map[string]any) (int, any) {
			run := map[string]any{"id": g.job, "app": map[string]any{"slug": "github-actions"}, "name": "unit", "status": "completed", "conclusion": "success", "output": map[string]any{}}
			if g.failing == m[1] {
				run["conclusion"], run["output"] = "failure", map[string]any{"title": "TestFetch failed"}
			}
			return 200, map[string]any{"total_count": 1, "check_runs": []any{run}}
		}},
	{"GET", ghAt(ghRepo + `/commits/(\w{40})/status`), "per_page=100", []string{"statuses:read"}, []string{"read"},
		func(*strictGitHub, []string, map[string]any) (int, any) {
			return 200, map[string]any{"statuses": []any{}}
		}},
	{"GET", ghAt(ghRepo + "/contents/fugaro.yaml"), "ref=REF", []string{"contents:read"}, []string{"person"},
		func(g *strictGitHub, m []string, _ map[string]any) (int, any) {
			file := g.git("show", m[len(m)-1]+":fugaro.yaml")
			return 200, map[string]any{"type": "file", "encoding": "base64", "size": len(file), "content": base64.StdEncoding.EncodeToString([]byte(file))}
		}},
	// The endpoint is not on the list: any token reads a public account.
	{"GET", ghAt(`/users/` + ghBot + `\[bot\]`), "", nil, []string{"read"},
		func(*strictGitHub, []string, map[string]any) (int, any) {
			return 200, map[string]any{"id": 42, "login": ghBot + "[bot]", "type": "Bot"}
		}},
	{"GET", ghAt(ghRepo + "/rulesets"), "per_page=100", []string{"metadata:read"}, []string{"gate"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) {
			if g.ruled {
				return 200, []any{map[string]any{"id": 5}}
			}
			return 200, []any{}
		}},
	// "the bypass_actors property is only returned if the user making the API
	// request has write access to the ruleset": the same docs, /rest/repos/rules.
	{"GET", ghAt(ghRepo + "/rulesets/5"), "", []string{"metadata:read"}, []string{"gate", "merge"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) {
			out := map[string]any{"id": 5, "target": "branch", "enforcement": "active",
				"conditions": map[string]any{"ref_name": map[string]any{"include": []any{"~DEFAULT_BRANCH"}, "exclude": []any{}}}}
			if g.bypass != "" {
				out["current_user_can_bypass"] = g.bypass
			}
			return 200, out
		}},
	// 404 is GitHub's answer for a branch with no protection.
	{"GET", ghAt(ghRepo + "/branches/main/protection"), "", []string{"administration:read"}, []string{"gate"},
		func(g *strictGitHub, _ []string, _ map[string]any) (int, any) {
			if g.protection != 0 {
				return g.protection, ghSays("Upgrade to GitHub Pro or make this repository public to enable this feature.")
			}
			return 404, ghSays("Branch not protected")
		}},
	{"PUT", ghAt(ghRepo + "/pulls/7/merge"), "", []string{"contents:write"}, []string{"merge"},
		func(g *strictGitHub, _ []string, body map[string]any) (int, any) {
			if g.refuses != "" {
				return 405, map[string]any{"message": g.refuses}
			}
			if sha, _ := body["sha"].(string); len(body) != 1 {
				return 422, map[string]any{"message": "unexpected body"}
			} else if sha != g.w.head {
				return 409, ghSays("Head branch was modified. Review and try the merge again.")
			} else if err := g.w.prov.Merge(context.Background(), signedPR, sha); err != nil {
				return 405, map[string]any{"message": err.Error()}
			}
			return 200, map[string]any{"merged": true, "message": "Pull Request successfully merged"}
		}},
	// The label calls: labels are an issue's, and either permission writes them.
	{"POST", ghAt(ghRepo + "/labels"), "", []string{"issues:write", "pull_requests:write"}, []string{"label"},
		func(g *strictGitHub, _ []string, body map[string]any) (int, any) {
			name := fmt.Sprint(body["name"])
			if g.defined[name] {
				return 422, map[string]any{"message": "Validation Failed", "errors": []any{map[string]any{"resource": "Label", "code": "already_exists", "field": "name"}}}
			}
			g.defined[name] = true
			return 201, map[string]any{"name": name}
		}},
	{"POST", ghAt(ghRepo + "/issues/7/labels"), "", []string{"issues:write", "pull_requests:write"}, []string{"label"},
		func(g *strictGitHub, _ []string, body map[string]any) (int, any) {
			names, _ := body["labels"].([]any)
			for _, n := range names {
				g.labels[fmt.Sprint(n)] = true
			}
			return 200, []any{}
		}},
	{"DELETE", ghAt(ghRepo + "/issues/7/labels/(.+)"), "", []string{"issues:write", "pull_requests:write"}, []string{"label"},
		func(g *strictGitHub, m []string, _ map[string]any) (int, any) {
			delete(g.labels, m[1])
			return 200, []any{}
		}},
}

// strictGitHub is GitHub's API over the fixture's repository and its one pull
// request. A call that GitHub does not know fails the test.
type strictGitHub struct {
	t   *testing.T
	srv *httptest.Server
	key *rsa.PrivateKey
	w   *signedWorld

	mu     sync.Mutex
	tokens map[string]map[string]string
	calls  []string
	labels map[string]bool
	// defined are the labels that the repository has.
	defined map[string]bool
	// failing is a commit whose check fails, and refuses why a merge is.
	failing, refuses string
	// withheld is a permission the App was not granted.
	withheld string
	// job is the Actions job behind the check, where its log can be read.
	job int
	// ruled has a ruleset cover the base branch.
	ruled bool
	// bypass is what that ruleset says of who asks, and protection the status of
	// the base's classic protection, zero for a base that has none.
	bypass     string
	protection int
}

func newStrictGitHub(t *testing.T) *strictGitHub {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	g := &strictGitHub{t: t, key: key, tokens: map[string]map[string]string{}, labels: map[string]bool{}, defined: map[string]bool{}, bypass: "never"}
	g.srv = httptest.NewServer(g)
	t.Cleanup(g.srv.Close)
	return g
}

// serves has the credentials service hold the App's key and ask this GitHub. It
// answers the bundle's entry.
func (g *strictGitHub) serves(cfg *credsvc.Config) string {
	cfg.Client = &http.Client{Transport: g}
	raw, err := json.Marshal(string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(g.key)})))
	if err != nil {
		g.t.Fatal(err)
	}
	return config.GitHubAppKeySecret + ": " + string(raw) + "\n"
}

// RoundTrip sends what the service asks api.github.com here, and nothing else.
func (g *strictGitHub) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.URL.Scheme+"://"+r.URL.Host != "https://api.github.com" {
		return nil, fmt.Errorf("the service called %s", r.URL.Host)
	}
	to, err := url.Parse(g.srv.URL)
	if err != nil {
		return nil, err
	}
	r = r.Clone(r.Context())
	r.URL.Scheme, r.URL.Host, r.Host = to.Scheme, to.Host, to.Host
	return http.DefaultTransport.RoundTrip(r)
}

// attach points the daemon's own calls at g, and has its launches read the
// repository's file there as they do outside a test.
func (g *strictGitHub) attach(w *signedWorld) {
	g.w = w
	repo := w.d.env.lc.Repos["acme/app"]
	repo.GitHubAppID = ghAppID
	w.d.env.lc.Repos["acme/app"] = repo
	api, root, id := serviceReadGitHubAPIURL, githubAPIURL, personIDToken
	g.t.Cleanup(func() { serviceReadGitHubAPIURL, githubAPIURL, personIDToken = api, root, id })
	serviceReadGitHubAPIURL, githubAPIURL = g.srv.URL, g.srv.URL
	personIDToken = func(_ context.Context, url string) (personMint, error) {
		return personMint{Token: w.tokenFor(joinLauncher, url)}, nil
	}
	realRepoConfigRead(g.t)
}

func (g *strictGitHub) git(args ...string) string {
	out, err := exec.Command("git", append([]string{"-C", g.w.remote}, args...)...).Output()
	if err != nil {
		g.t.Errorf("git %v: %v", args, err)
	}
	if args[0] == "show" {
		return string(out)
	}
	return strings.TrimSpace(string(out))
}

func (g *strictGitHub) pull() map[string]any {
	pr := g.w.prov.State.PRs[0]
	out := map[string]any{"number": signedPR, "node_id": ghNode, "title": "Retry the fetch", "html_url": pr.URL, "state": "open", "draft": pr.Draft,
		"user": map[string]any{"id": 42, "login": ghBot + "[bot]"}, "changed_files": 1, "mergeable": true,
		"head": map[string]any{"ref": pr.Spec.Branch, "sha": g.w.head, "repo": map[string]any{"full_name": "acme/app"}},
		"base": map[string]any{"ref": pr.Spec.Base, "sha": "stale"}}
	var labels []any
	for l := range maps.Keys(g.labels) {
		labels = append(labels, map[string]any{"name": l})
	}
	out["labels"] = labels
	if pr.State == gitprov.PRMerged {
		out["state"], out["merged"], out["merged_at"] = "closed", true, time.Now().UTC().Format(time.RFC3339)
	}
	return out
}

func (g *strictGitHub) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	g.mu.Lock()
	defer g.mu.Unlock()
	raw, _ := io.ReadAll(r.Body)
	var body map[string]any
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			g.t.Errorf("%s %s: %v", r.Method, r.URL, err)
		}
	}
	status, answer := g.answer(r, body)
	rw.Header().Set("Content-Type", "application/json")
	rw.WriteHeader(status)
	_ = json.NewEncoder(rw).Encode(answer)
}

func ghSays(message string) map[string]any { return map[string]any{"message": message} }

const ghForbidden = "Resource not accessible by integration"

func (g *strictGitHub) answer(r *http.Request, body map[string]any) (int, any) {
	bearer, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	switch r.Method + " " + r.URL.RequestURI() {
	case "GET " + ghRepo + "/installation", "GET /app", "POST /app/installations/9/access_tokens":
		if err := g.isApp(bearer); err != nil {
			g.t.Errorf("%s %s: %v", r.Method, r.URL, err)
			return 401, ghSays("A JSON web token could not be decoded")
		}
		return g.asApp(r, body)
	}
	perms := g.tokens[bearer]
	if perms == nil {
		g.t.Errorf("%s %s came with no installation token", r.Method, r.URL)
		return 401, ghSays("Bad credentials")
	}
	purpose := ghPurposes[ghSet(perms)]
	if r.Method+" "+r.URL.RequestURI() == "POST /graphql" {
		return g.graphql(purpose, perms, body)
	}
	for _, route := range ghRoutes {
		m := route.path.FindStringSubmatch(r.URL.Path)
		if m == nil || route.method != r.Method {
			continue
		}
		query, err := url.QueryUnescape(r.URL.RawQuery)
		if err != nil {
			break
		}
		want := route.query
		if ref := r.URL.Query().Get("ref"); ref != "" {
			want, m = strings.Replace(want, "REF", ref, 1), append(m, ref)
		}
		if strings.Contains(want, "BRANCH") {
			want = strings.Replace(want, "BRANCH", g.w.prov.State.PRs[0].Spec.Branch, 1)
		}
		if query != want {
			continue
		}
		g.calls = append(g.calls, purpose+" "+r.Method+" "+strings.TrimPrefix(r.URL.Path, ghRepo))
		if !slices.Contains(route.by, purpose) {
			g.t.Errorf("%s %s came with the %s token", r.Method, r.URL, purpose)
		}
		if route.needs != nil && !slices.ContainsFunc(route.needs, func(p string) bool { return ghHolds(perms, p) }) {
			return 403, ghSays(ghForbidden)
		}
		return route.serve(g, m, body)
	}
	g.t.Errorf("GitHub has no %s %s, as far as this test knows", r.Method, r.URL)
	return 404, ghSays("Not Found")
}

// graphql serves the two kinds of call the provider makes. GitHub's reference
// names no permission for a mutation: a token that holds neither write is refused.
func (g *strictGitHub) graphql(purpose string, perms map[string]string, body map[string]any) (int, any) {
	query, _ := body["query"].(string)
	vars, _ := body["variables"].(map[string]any)
	call := func(name, by string, needs ...string) (any, bool) {
		g.calls = append(g.calls, purpose+" graphql "+name)
		if purpose != by {
			g.t.Errorf("graphql %s came with the %s token", name, purpose)
		}
		for _, p := range needs {
			if !ghHolds(perms, p) {
				return map[string]any{"data": nil, "errors": []any{map[string]any{"type": "FORBIDDEN", "message": ghForbidden}}}, false
			}
		}
		return nil, true
	}
	for name, draft := range map[string]bool{"markPullRequestReadyForReview": false, "convertPullRequestToDraft": true} {
		if !strings.Contains(query, name+"(input: {pullRequestId: $id})") {
			continue
		}
		if vars["id"] != ghNode {
			g.t.Errorf("%s of node %v", name, vars["id"])
		}
		if no, ok := call(name, "merge", "pull_requests:write"); !ok {
			return 200, no
		}
		g.w.prov.State.PRs[0].Draft = draft
		return 200, map[string]any{"data": map[string]any{name: map[string]any{"pullRequest": map[string]any{"isDraft": draft}}}}
	}
	base, _ := vars["base"].(string)
	if !strings.Contains(query, "reviewDecision") || vars["owner"] != "acme" || vars["name"] != "app" || vars["number"] != float64(signedPR) || base != g.git("rev-parse", "main") {
		g.t.Errorf("GitHub knows no such query, as far as this test knows: %s %v", query, vars)
		return 200, map[string]any{"errors": []any{ghSays("unknown")}}
	}
	// As the REST endpoints of the same facts need.
	if no, ok := call("reviewDecision", "read", "pull_requests:read", "contents:read", "checks:read", "statuses:read"); !ok {
		return 200, no
	}
	return 200, map[string]any{"data": map[string]any{"repository": map[string]any{
		"pullRequest": map[string]any{"headRefOid": g.w.head, "reviewDecision": nil},
		"object":      map[string]any{"history": map[string]any{"nodes": []any{map[string]any{"statusCheckRollup": nil}}}}}}}
}

func (g *strictGitHub) asApp(r *http.Request, body map[string]any) (int, any) {
	switch r.URL.Path {
	case "/app":
		return 200, map[string]any{"id": 314, "slug": ghBot}
	case ghRepo + "/installation":
		return 200, map[string]any{"id": 9}
	}
	if repos, _ := body["repositories"].([]any); len(repos) != 1 || repos[0] != "app" || len(body) != 2 {
		g.t.Errorf("a token was asked for %v", body)
	}
	perms := map[string]string{}
	asked, _ := body["permissions"].(map[string]any)
	for name, level := range asked {
		if perms[name], _ = level.(string); name == g.withheld {
			return 422, ghSays("The permissions requested are not granted to this installation.")
		}
	}
	if ghPurposes[ghSet(perms)] == "" {
		g.t.Errorf("a token for no known purpose: %s", ghSet(perms))
	}
	token := fmt.Sprintf("stand-in-%d", len(g.tokens))
	g.tokens[token] = perms
	return 201, map[string]any{"token": token, "expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339), "permissions": perms}
}

// isApp holds a bearer to the App's own signed token.
func (g *strictGitHub) isApp(bearer string) error {
	parts := strings.Split(bearer, ".")
	if len(parts) != 3 {
		return errors.New("not a JSON web token")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return err
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&g.key.PublicKey, crypto.SHA256, sum[:], sig); err != nil {
		return err
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return err
	}
	var claims struct {
		Issuer any   `json:"iss"`
		Until  int64 `json:"exp"`
	}
	if err := json.Unmarshal(raw, &claims); err != nil {
		return err
	}
	// GitHub takes a token of ten minutes at most.
	if left := time.Until(time.Unix(claims.Until, 0)); fmt.Sprint(claims.Issuer) != ghAppID || left <= 0 || left > 10*time.Minute {
		return fmt.Errorf("issued by %v, for %s", claims.Issuer, left)
	}
	return nil
}

func ghSet(perms map[string]string) string {
	var out []string
	for _, name := range slices.Sorted(maps.Keys(perms)) {
		out = append(out, name+":"+perms[name])
	}
	return strings.Join(out, " ")
}

func ghHolds(perms map[string]string, need string) bool {
	name, level, _ := strings.Cut(need, ":")
	return perms[name] == level || perms[name] == "write"
}

// wrote are the calls that changed the pull request's draft state or merged it,
// each with the token it came with.
func (g *strictGitHub) wrote() (out []string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, c := range g.calls {
		if strings.Contains(c, "PUT ") || strings.Contains(c, "graphql mark") || strings.Contains(c, "graphql convert") {
			out = append(out, c)
		}
	}
	return out
}

const (
	ghMerges = "merge PUT /pulls/7/merge"
	ghReady  = "merge graphql markPullRequestReadyForReview"
	ghDraft  = "merge graphql convertPullRequestToDraft"
)

func newGitHubWorld(t *testing.T, policy projectpolicy.LandingPolicy) (*signedWorld, *strictGitHub) {
	t.Helper()
	g := newStrictGitHub(t)
	w := newSignedWorldOn(t, g)
	w.df.db.Set(projectpolicy.PathShared()+"/landing_policy", string(policy))
	return w, g
}

func (w *signedWorld) ticks(n int) {
	w.t.Helper()
	for range n {
		w.tick()
	}
}

func TestGitHubLandsAReadyPullRequest(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	s := w.df.state(t)
	after := signedItem("wi-2", "Then log it", "Log each retry.", w.now)
	after.DependsOn = []string{"wi-1"}
	after.Approved.SpecDigest = orchestrator.SpecDigest(after)
	s.WorkItems = append(s.WorkItems, after)
	w.df.putState(t, s)
	w.code()
	if run := w.df.item(t, "wi-2").RunID; run != "" {
		t.Fatalf("the dependent started as %s before the merge", run)
	}
	w.ticks(4)
	if it := w.df.item(t, "wi-1"); it.Phase != orchestrator.PhaseDone || !slices.Equal(g.wrote(), []string{ghMerges}) || w.merges()[0] != "sha="+w.head {
		t.Fatalf("the item is %s after %v\n%v\n%s", it.Phase, g.wrote(), g.calls, w.out)
	}
	if w.df.item(t, "wi-2").RunID == "" {
		t.Errorf("the dependent did not start\n%s", w.out)
	}
}

// A lower level for some files hides no critical one from the landing, nor does a
// record that names none.
func TestGitHubLandsNoCriticalPullRequest(t *testing.T) {
	named := "    areas:\n      - name: docs\n        members:\n          - repo: acme/app\n            paths: ['docs/**']\n        level: poc\n"
	const docs = "    areas:\n      - name: docs\n        match: 'docs/**'\n        level: poc\n"
	critical := &runstore.RigorRecord{Level: rigor.Critical, From: rigor.FromRequest, At: runstore.RigorAtBootstrap}
	for name, tc := range map[string]struct {
		rigor string
		code  func(*signedWorld)
	}{
		"the repository's level, and a file of a lower area": {"    repos:\n      acme/app: critical\n" + named, (*signedWorld).code},
		"the project's level, and a file of a lower area":    {"    default: critical\n" + docs, (*signedWorld).code},
		// As `fugaro run --pr 7 --mode critical` leaves it before the next run.
		"a level that an earlier run was given": {"    default: pro\n", func(w *signedWorld) {
			if w.followed(func(rec *runstore.Record) { rec.Rigor = critical }) == "" {
				w.t.Fatalf("no follow-up started\n%s", w.out)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
			publishedLayer(t, w.df.cloudFixture, strings.Replace(pauseLayer(), "defaults:\n", "defaults:\n  rigor:\n"+tc.rigor, 1))
			w.also = map[string]string{"docs/a.md": "a\n"}
			tc.code(w)
			w.ticks(4)
			if it := w.df.item(t, "wi-1"); len(g.wrote()) != 0 || it.Landing == nil || it.Landing.Step != orchestrator.LandStepPerson || !strings.Contains(w.out.String(), "Its rigor is critical") {
				t.Errorf("wrote %v, %+v\n%s", g.wrote(), it.Landing, w.out)
			}
		})
	}
}

// A repository whose App lacks a permission that the mint asks for is a person's.
func TestGitHubLandsNothingWithoutThePermission(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	g.withheld = "administration"
	w.code()
	w.ticks(4)
	if it := w.df.item(t, "wi-1"); len(g.wrote()) != 0 || it.Landing == nil || it.Landing.Step != orchestrator.LandStepRefused || !strings.Contains(w.out.String(), "Administration: Read-only") {
		t.Errorf("wrote %v, %+v\n%s", g.wrote(), it.Landing, w.out)
	}
}

// GitHub shows who may bypass a ruleset only to those who may change it, and its
// own word about the merge's token is enough.
func TestGitHubLandsUnderARuleset(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	g.ruled = true
	w.code()
	w.ticks(4)
	if it := w.df.item(t, "wi-1"); it.Phase != orchestrator.PhaseDone || !slices.Equal(g.wrote(), []string{ghMerges}) || !slices.Contains(g.calls, "merge GET /rulesets/5") {
		t.Errorf("the item is %s after %v\n%s", it.Phase, g.calls, w.out)
	}
}

// What only a person can settle is asked once, with its cause, and holds no other
// item's launch.
func TestGitHubAsksOnceAboutRulesItCannotRead(t *testing.T) {
	for name, tc := range map[string]struct {
		set  func(*strictGitHub)
		says string
	}{
		"no word about the App": {func(g *strictGitHub) { g.ruled, g.bypass = true, "" }, "GitHub does not say"},
		"a plan without rules":  {func(g *strictGitHub) { g.protection = 403 }, "GitHub hides the base's rules"},
	} {
		t.Run(name, func(t *testing.T) {
			w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
			tc.set(g)
			w.code()
			w.ticks(3)
			s := w.df.state(t)
			s.WorkItems = append(s.WorkItems, signedItem("wi-2", "Then log it", "Log each retry.", w.now))
			w.df.putState(t, s)
			w.ticks(3)
			it := w.df.item(t, "wi-1")
			if len(g.wrote()) != 0 || it.Landing == nil || it.Landing.Step != orchestrator.LandStepRefused || !strings.Contains(w.out.String(), tc.says) {
				t.Errorf("wrote %v, %+v\n%s", g.wrote(), it.Landing, w.out)
			}
			asked := 0
			for _, d := range w.df.state(t).Decisions {
				if strings.Contains(fmt.Sprintf("%+v", d), tc.says) {
					asked++
				}
			}
			if asked != 1 {
				t.Errorf("a person was asked %d times: %+v", asked, w.df.state(t).Decisions)
			}
			if open := w.openBreakers(); len(open) != 0 || w.df.item(t, "wi-2").RunID == "" {
				t.Errorf("open breakers %v, and wi-2 is %+v\n%s", open, w.df.item(t, "wi-2"), w.out)
			}
		})
	}
}

// An outage of GitHub behind the same mint asks nobody, and opens the breaker.
func TestGitHubOutageOpensTheBreaker(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	g.protection = 502
	w.code()
	w.ticks(3)
	if it := w.df.item(t, "wi-1"); len(w.openBreakers()) == 0 || len(g.wrote()) != 0 || it.Landing != nil && it.Landing.Step == orchestrator.LandStepRefused {
		t.Errorf("no breaker opened: %+v\n%s", it.Landing, w.out)
	}
}

func (w *signedWorld) openBreakers() (out []string) {
	for name, b := range w.d.breakers.Snapshot() {
		if b.State == string(orchestrator.DepOpen) {
			out = append(out, fmt.Sprint(name))
		}
	}
	return out
}

func TestGitHubLandsAfterASignedReview(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingSignedAll)
	w.reviewed()
	if got := g.wrote(); len(got) != 0 {
		t.Fatalf("it merged before the review was read: %v", got)
	}
	w.ticks(2)
	if it := w.df.item(t, "wi-1"); it.Phase != orchestrator.PhaseDone || !slices.Equal(g.wrote(), []string{ghMerges}) {
		t.Errorf("the item is %s after %v\n%s", it.Phase, g.wrote(), w.out)
	}
}

// leavesDraft has the item's run end with a draft whose tests pass and whose
// review left one nit, and the daemon ask a judge, which says land.
func (w *signedWorld) leavesDraft() {
	w.t.Helper()
	w.tick()
	w.coding = w.runOf("wi-1")
	w.works(w.coding, func(rec *runstore.Record) {
		rec.Status, rec.Outcome, rec.FailureClass, rec.Reason = runstore.StatusFailed, runstore.OutcomeDraft, failure.ReviewNotConverged, "one nit is left"
		rec.HeadSHA = rec.PushedHead
		rec.Verify = []verify.Record{{N: 1, Runner: true, Kind: verify.KindTest, HeadSHA: rec.PushedHead, CleanTree: true, Passed: true, Tests: 3}}
		rec.Reviews = []runstore.ReviewSummary{{Verdict: "changes", Head: rec.PushedHead, Tier: runstore.TierSenior}}
	})
	w.prov.State.PRs[0].Draft = true
	if err := w.store(w.coding).PutFile(context.Background(), triageFindingsObject,
		[]byte(`{"version":1,"run":"`+w.coding+`","findings":[{"severity":"nit","path":"fetch.sh","key":"k"}]}`), "application/json"); err != nil {
		w.t.Fatal(err)
	}
	w.asked()
	w.judged(map[string]any{"version": 1, "move": "land", "reason": "only a nit is left", "follow_ups": []string{"rename the helper"}})
}

// asked is the tick in which the daemon starts a judge.
func (w *signedWorld) asked() {
	w.t.Helper()
	n := len(w.be.starts())
	for range 3 {
		if w.tick(); len(w.be.starts()) > n {
			return
		}
	}
	w.t.Fatalf("no judge started: %+v\n%s", w.df.state(w.t), w.out)
}

func TestGitHubLandsADraftOnTheJudgesWord(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	w.leavesDraft()
	w.ticks(4)
	if it := w.df.item(t, "wi-1"); it.Phase != orchestrator.PhaseDone || !slices.Equal(g.wrote(), []string{ghReady, ghMerges}) {
		t.Errorf("the item is %s after %v\n%s", it.Phase, g.wrote(), w.out)
	}
}

// A refusal is a person's to settle, and the pull request stays as the landing
// left it: their answer tries the merge again.
func TestGitHubAsksAPersonAboutARefusedMerge(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	g.refuses = "Repository rule violations found"
	w.leavesDraft()
	w.ticks(6)
	it := w.df.item(t, "wi-1")
	if !slices.Equal(g.wrote(), []string{ghReady, ghMerges}) || it.Landing == nil || it.Landing.Step != orchestrator.LandStepRefused || !strings.Contains(w.out.String(), g.refuses) {
		t.Errorf("the landing is %+v after %v\n%s", it.Landing, g.wrote(), w.out)
	}
}

// A landing that ends and asks nobody makes its draft one again: GitHub asks to
// try the merge later, and by then the policy is manual.
func TestGitHubMakesADraftAgain(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	g.refuses = "Base branch was modified. Review and try the merge again."
	w.leavesDraft()
	w.tick()
	if got := g.wrote(); !slices.Equal(got, []string{ghReady, ghMerges}) {
		t.Fatalf("it wrote %v\n%s", got, w.out)
	}
	w.df.db.Set(projectpolicy.PathShared()+"/landing_policy", string(projectpolicy.LandingManual))
	w.ticks(4)
	if got := g.wrote(); !slices.Equal(got, []string{ghReady, ghMerges, ghDraft}) || !w.prov.State.PRs[0].Draft {
		t.Errorf("the draft is %v after %v\n%s", w.prov.State.PRs[0].Draft, got, w.out)
	}
}

// A ready pull request whose check fails on GitHub goes to the judge, which is
// told what failed.
func TestGitHubSendsAFailingCheckToTheJudge(t *testing.T) {
	w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
	w.code()
	g.failing = w.head
	w.asked()
	w.judged(map[string]any{"version": 1, "move": "rework", "engine": "same", "reason": "one test fails", "blocking_issues": []string{"fix TestFetch"}})
	if !strings.Contains(w.prompt, "TestFetch failed") || !strings.Contains(w.prompt, "+echo retry") {
		t.Errorf("the judge was not shown the check and the change:\n%s", w.prompt)
	}
	if got := g.wrote(); len(got) != 0 {
		t.Errorf("it wrote %v", got)
	}
}
