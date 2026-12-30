package cli

//fugaro:labels project

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// bbYAML is remoteYAML for a Bitbucket repository.
var bbYAML = strings.Replace(remoteYAML, "provider: github", "provider: bitbucket", 1)

// bulkWorld is the enrolment world outside any checkout: every repository is
// read from its remote, each open is recorded, and each run of the stages is
// counted.
type bulkWorld struct {
	*addRig
	mu     sync.Mutex
	opened []string
	// noYAML are the repositories whose default branch holds no fugaro.yaml.
	noYAML map[string]bool
	stages int
	asked  []creds.PersonCheckRequest
}

func newBulkWorld(t *testing.T, allow ...string) *bulkWorld {
	t.Helper()
	return newBulkWorldOver(t, enrolRigLocal, allow...)
}

func newBulkWorldOver(t *testing.T, local string, allow ...string) *bulkWorld {
	t.Helper()
	r := enrolRigOver(t, local)
	t.Chdir(t.TempDir())
	ownerAtTheTerminal(t)
	w := &bulkWorld{addRig: r, noYAML: map[string]bool{}}
	r.db.Set(projectpolicy.PathShared()+"/allow_repos", append([]string{"github/owner/repo-a"}, allow...))
	r.db.Set(projectpolicy.PathShared()+"/job_shapes", map[string]any{
		"standard":           map[string]any{"provider": "github", "cpu": 2, "memory": "8Gi", "timeout_class": "6h"},
		"standard-bitbucket": map[string]any{"provider": "bitbucket", "cpu": 2, "memory": "8Gi", "timeout_class": "6h"},
	})
	stubEnrolledRead(t, nil, func(*cloudEnv) gitprov.Opener {
		return func(_ context.Context, kind, repo string) (gitprov.Provider, []string, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			name := kind + "/" + repo
			w.opened = append(w.opened, name)
			switch {
			case w.noYAML[name]:
				return held(repo, nil, ""), nil, nil
			case kind == "bitbucket":
				return held(repo, nil, bbYAML), nil, nil
			}
			return held(repo, nil, remoteYAML), nil, nil
		}
	})
	was := bulkRunStages
	bulkRunStages = func(ctx context.Context, cmd *cobra.Command, run *stepRun, lc *localcfg.Config, path string, old, before []byte, noCheckout bool) (map[string]initflow.StageResult, error) {
		w.stages++
		return was(ctx, cmd, run, lc, path, old, before, noCheckout)
	}
	t.Cleanup(func() { bulkRunStages = was })
	return w
}

// serve stands the credentials service in: the App's repositories, and the
// Bitbucket workspace listing as the service answers it.
func (w *bulkWorld) serve(t *testing.T, app []string, projects []creds.PersonCheckBitbucketProject, notAdmitted int) {
	t.Helper()
	standPersonCheck(t, func(rw http.ResponseWriter, r *http.Request) {
		var req creds.PersonCheckRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.mu.Lock()
		w.asked = append(w.asked, req)
		w.mu.Unlock()
		switch req.Check {
		case creds.PersonCheckApp:
			_ = json.NewEncoder(rw).Encode(creds.PersonCheckAnswer{Repositories: app})
		default:
			_ = json.NewEncoder(rw).Encode(creds.PersonCheckAnswer{BitbucketProjects: projects, NotAdmitted: notAdmitted})
		}
	})
}

// refuseService fails the test on any call of the service.
func refuseService(t *testing.T) {
	t.Helper()
	standPersonCheck(t, func(rw http.ResponseWriter, _ *http.Request) {
		t.Error("the credentials service was asked")
		rw.WriteHeader(http.StatusInternalServerError)
	})
}

func (w *bulkWorld) openedOf(name string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := 0
	for _, o := range w.opened {
		if o == name {
			n++
		}
	}
	return n
}

func (w *bulkWorld) bulk(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	return executeStdinReader(t, enrolNoStdin{t}, append([]string{"project", "repos", "add"}, args...)...)
}

func (w *bulkWorld) allowRepos(t *testing.T) []string {
	t.Helper()
	node, _ := w.db.Value(projectpolicy.PathShared()).(map[string]any)
	var out []string
	if l, ok := node["allow_repos"].([]any); ok {
		for _, e := range l {
			out = append(out, e.(string))
		}
	}
	return out
}

// wsProjects is the workspace ws as the service lists it: ONE and TWO hold
// admitted repositories, ARCHIVE two retired ones.
var wsProjects = []creds.PersonCheckBitbucketProject{
	{Key: "ARCHIVE", UUID: "{00000000-0000-0000-0000-000000000003}", Repositories: []string{"bitbucket/ws/old-one", "bitbucket/ws/old-two"}},
	{Key: "ONE", UUID: "{00000000-0000-0000-0000-000000000001}", Repositories: []string{"bitbucket/ws/app-one"}},
	{Key: "TWO", UUID: "{00000000-0000-0000-0000-000000000002}", Repositories: []string{"bitbucket/ws/app-two"}},
}

func withExclude(entries ...string) string {
	return enrolRigLocal + "exclude_repos:\n  - " + strings.Join(entries, "\n  - ") + "\n"
}

func TestReposAddBulkEnrolsEveryAdmittedRepositoryOnce(t *testing.T) {
	names := []string{"github/owner/repo-b", "github/owner/repo-c", "github/owner/repo-d"}
	w := newBulkWorld(t, names...)
	out, errOut, err := w.bulk(t, names...)
	if err != nil {
		t.Fatalf("repos add %v: %v\n%s\n%s", names, err, out, errOut)
	}
	if n := strings.Count(out, enrolNoteLine); n != 1 {
		t.Errorf("%d note lines, want one for the batch:\n%s", n, out)
	}
	local := readFileString(t, w.cfg)
	for _, n := range names {
		if w.openedOf(n) != 1 {
			t.Errorf("%s was opened %d times, want once", n, w.openedOf(n))
		}
		if !strings.Contains(local, strings.TrimPrefix(n, "github/")+":") {
			t.Errorf("the local config holds no entry for %s:\n%s", n, local)
		}
		if !strings.Contains(out, n+": done: enrolled") {
			t.Errorf("no done line for %s:\n%s", n, out)
		}
	}
}

// TestReposAddBulkAsksNothing is issue 5810 for the batch: at the owner's
// terminal it prints its plan and runs it, reading nothing from stdin.
func TestReposAddBulkAsksNothing(t *testing.T) {
	names := []string{"github/owner/repo-b", "github/owner/repo-c"}
	for _, noApply := range []bool{false, true} {
		w := newBulkWorld(t, names...)
		args := names
		if noApply {
			args = append([]string{"--no-apply"}, names...)
		}
		out, errOut, err := w.bulk(t, args...)
		if err != nil {
			t.Fatalf("repos add %v: %v\n%s\n%s", args, err, out, errOut)
		}
		if strings.Contains(out, "to confirm") {
			t.Errorf("the batch asked for the project's name:\n%s", out)
		}
		if !strings.Contains(out, bulkEnrolmentNote(noApply)) {
			t.Errorf("no note line before the writes:\n%s", out)
		}
		if local := readFileString(t, w.cfg); !strings.Contains(local, "owner/repo-c:") {
			t.Errorf("the batch wrote no entry:\n%s", local)
		}
	}
}

func TestReposAddBulkRunsTheStagesOnce(t *testing.T) {
	names := []string{"github/owner/repo-b", "github/owner/repo-c", "github/owner/repo-d"}
	w := newBulkWorld(t, names...)
	if out, _, err := w.bulk(t, names...); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if w.stages != 1 {
		t.Errorf("the stages ran %d times for three repositories, want once", w.stages)
	}
}

func TestReposAddBulkRefusedInAnAgentSession(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/*")
	refuseService(t)
	t.Setenv("CLAUDECODE", "1")
	before := readFileString(t, w.cfg)
	out, _, err := w.bulk(t, "bitbucket/ws/*")
	if err == nil || !strings.Contains(err.Error(), "agent") {
		t.Fatalf("err = %v, want the agent-session refusal\n%s", err, out)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if len(w.opened) != 0 || readFileString(t, w.cfg) != before {
		t.Errorf("the refused run read %v or wrote the config", w.opened)
	}
}

func TestReposAddBulkSkipsNotAdmittedAndLeavesTheNode(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/app-*")
	w.serve(t, nil, wsProjects[1:], 3)
	before := w.allowRepos(t)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*", "github/owner/zzz")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "3 listed repositories are not on the allow-list") {
		t.Errorf("no count line for the repositories the list does not admit:\n%s", out)
	}
	if !strings.Contains(out, "github/owner/zzz: skipped: "+bulkNotAdmittedDetail) {
		t.Errorf("the named repository the list does not admit is not skipped with its fix:\n%s", out)
	}
	if w.openedOf("github/owner/zzz") != 0 {
		t.Error("a repository the list does not admit was read")
	}
	if got := w.allowRepos(t); !slices.Equal(got, before) {
		t.Errorf("allow_repos = %v, want it unchanged %v", got, before)
	}
}

func TestReposAddBulkOlderServiceNamesUpdate(t *testing.T) {
	for _, msg := range []string{
		"the request is refused before any credential is read: the body is not one JSON object of this route's fields",
		"the request is refused before any credential is read: the call names no check this route answers: it answers github-app and bitbucket-tokens",
	} {
		t.Run(msg[len(msg)-20:], func(t *testing.T) {
			w := newBulkWorld(t, "bitbucket/ws/*")
			standPersonCheck(t, func(rw http.ResponseWriter, _ *http.Request) {
				rw.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(rw).Encode(map[string]string{"error": "request_refused", "message": msg})
			})
			_, _, err := w.bulk(t, "bitbucket/ws/*")
			if err == nil || !strings.Contains(err.Error(), "fugaro update") {
				t.Fatalf("err = %v, want the fix `fugaro update`", err)
			}
			if len(err.Error()) > 140 {
				t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
			}
		})
	}
}

func TestReposAddBulkGitHubPatternWithoutAnAppID(t *testing.T) {
	local := strings.Replace(enrolRigLocal, `owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }`,
		`owner/repo-a: { provider: github, github_app_id: "12345", workflows: [web] }
  owner/repo-x: { provider: github, github_app_id: "67890", workflows: [web] }`, 1)
	w := newBulkWorldOver(t, local, "github/owner/*")
	refuseService(t)
	_, _, err := w.bulk(t, "github/owner/*")
	if err == nil || !strings.Contains(err.Error(), "github_app_id") {
		t.Fatalf("err = %v, want the refusal naming the App ID's fix", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
}

func TestReposAddBulkListsAGitHubPattern(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "github/owner/repo-c")
	w.serve(t, []string{"owner/repo-b", "owner/repo-c", "owner/other", "else/repo-z"}, nil, 0)
	out, errOut, err := w.bulk(t, "github/owner/*")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if len(w.asked) != 1 || w.asked[0].AppID != "12345" {
		t.Errorf("the service was asked %+v, want the App 12345 once", w.asked)
	}
	for _, n := range []string{"github/owner/repo-b", "github/owner/repo-c"} {
		if !strings.Contains(out, n+": done: enrolled") {
			t.Errorf("no done line for %s:\n%s", n, out)
		}
	}
	if !strings.Contains(out, "1 listed repositories are not on the allow-list") || w.openedOf("github/else/repo-z") != 0 {
		t.Errorf("the listing was not filtered by the pattern and the list:\n%s", out)
	}
}

func TestReposAddBulkNamesAnExclusionThatMatchedNothing(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/ws/zzz-*"), "bitbucket/ws/*")
	w.serve(t, nil, wsProjects[1:], 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "matched nothing: bitbucket/ws/zzz-*") {
		t.Errorf("the exclusion that matched nothing is not named:\n%s", out)
	}
}

func TestReposAddBulkDoesNotRefuseAProjectWithNoAdmittedRepository(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/ws/@ARC/*"), "bitbucket/ws/app-*")
	projects := append([]creds.PersonCheckBitbucketProject{{Key: "ARC", UUID: "{00000000-0000-0000-0000-00000000000a}"}}, wsProjects[1:]...)
	w.serve(t, nil, projects, 2)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("a project with no admitted repository was refused: %v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(readFileString(t, w.cfg), "{00000000-0000-0000-0000-00000000000a}") {
		t.Errorf("the resolved project's UUID was not recorded:\n%s", readFileString(t, w.cfg))
	}
}

func TestReposAddBulkRefusesAWildcardWorkspace(t *testing.T) {
	for _, arg := range []string{"bitbucket/*/*", "*/ws/*"} {
		t.Run(arg, func(t *testing.T) {
			w := newBulkWorld(t, "bitbucket/ws/*")
			refuseService(t)
			_, _, err := w.bulk(t, arg)
			if err == nil || !strings.Contains(err.Error(), "bitbucket/<ws>/*") {
				t.Fatalf("err = %v, want the refusal naming bitbucket/<ws>/*", err)
			}
			if len(err.Error()) > 140 {
				t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
			}
		})
	}
}

func TestReposAddBulkIgnoresAnExclusionForAnotherWorkspace(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/other/@ARC/*", "bitbucket/other/*"), "bitbucket/ws/*")
	w.serve(t, nil, wsProjects[1:], 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("an exclusion for another workspace refused the run: %v\n%s\n%s", err, out, errOut)
	}
	if strings.Contains(out, "bitbucket/other") {
		t.Errorf("an exclusion for another workspace was judged:\n%s", out)
	}
}

func TestReposAddBulkSkipsNoFugaroYAMLWithoutAStarter(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "github/owner/repo-c")
	w.noYAML["github/owner/repo-c"] = true
	out, errOut, err := w.bulk(t, "github/owner/repo-b", "github/owner/repo-c")
	if err != nil {
		t.Fatalf("one skipped repository stopped the batch: %v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "github/owner/repo-c: skipped: no fugaro.yaml") || strings.Contains(out, "pull request") {
		t.Errorf("the repository with no fugaro.yaml is not skipped without a starter:\n%s", out)
	}
	if !strings.Contains(out, "github/owner/repo-b: done: enrolled") {
		t.Errorf("the other repository was not enrolled:\n%s", out)
	}
	// Nothing enrolled and a line skipped: the exit is non-zero.
	w2 := newBulkWorld(t, "github/owner/repo-c", "github/owner/repo-e")
	w2.noYAML["github/owner/repo-c"], w2.noYAML["github/owner/repo-e"] = true, true
	if out, _, err := w2.bulk(t, "github/owner/repo-c", "github/owner/repo-e"); err == nil {
		t.Errorf("a batch that enrolled nothing exited 0:\n%s", out)
	}
}

func TestReposAddBulkSkipsOwnRoot(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "bitbucket/ws/app-one")
	// A profile serves every forge (job-model P4), so a repository keeps its own
	// root only where the node defines no profile at all.
	w.db.Set(projectpolicy.PathShared()+"/job_shapes", nil)
	out, errOut, _ := w.bulk(t, "github/owner/repo-b", "bitbucket/ws/app-one")
	out += errOut
	if !strings.Contains(out, "bitbucket/ws/app-one: skipped: keeps its own root") || !strings.Contains(out, "from its checkout") {
		t.Errorf("the own-root repository is not skipped with its fix:\n%s", out)
	}
	if w.openedOf("bitbucket/ws/app-one") != 0 {
		t.Error("an own-root repository was read")
	}
}

func TestReposAddBulkNeverReadsAnExcludedRepository(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/ws/@ARCHIVE/*"), "bitbucket/ws/*")
	w.serve(t, nil, wsProjects, 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	for _, n := range []string{"bitbucket/ws/old-one", "bitbucket/ws/old-two"} {
		if w.openedOf(n) != 0 {
			t.Errorf("the excluded %s was read", n)
		}
		if strings.Contains(out, n+":") {
			t.Errorf("the excluded %s got a line of its own:\n%s", n, out)
		}
	}
	if !strings.Contains(out, "excluded 2 listed repositories") {
		t.Errorf("no summary line for the excluded repositories:\n%s", out)
	}
	if !strings.Contains(readFileString(t, w.cfg), "{00000000-0000-0000-0000-000000000003}") {
		t.Errorf("the excluded project's UUID was not recorded")
	}
}

func TestReposAddBulkEnrolsAnExactlyNamedExcludedRepository(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/ws/@ARCHIVE/*"), "bitbucket/ws/*")
	w.serve(t, nil, wsProjects, 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*", "bitbucket/ws/old-one")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "bitbucket/ws/old-one: done: enrolled") || w.openedOf("bitbucket/ws/old-two") != 0 {
		t.Errorf("the exactly named repository was not enrolled, or its excluded neighbour was read:\n%s", out)
	}
}

func TestReposAddBulkRefusesAnUnknownExcludeKey(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/ws/@NOPE/*"), "bitbucket/ws/*")
	w.serve(t, nil, wsProjects, 0)
	before := readFileString(t, w.cfg)
	_, _, err := w.bulk(t, "bitbucket/ws/*")
	if err == nil || !strings.Contains(err.Error(), "bitbucket/ws/@NOPE/*") || !strings.Contains(err.Error(), "empty project") {
		t.Fatalf("err = %v, want the refusal naming the entry and the empty-project case", err)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if len(w.opened) != 0 || readFileString(t, w.cfg) != before {
		t.Errorf("the refused run read %v or wrote the config", w.opened)
	}
}

func TestReposAddBulkAllowListOnlyTakesOneArgument(t *testing.T) {
	w := newBulkWorld(t)
	_, _, err := w.bulk(t, "github/owner/repo-b", "github/owner/repo-c", "--allow-list-only")
	if err == nil || !strings.Contains(err.Error(), "--allow-list-only") {
		t.Fatalf("err = %v, want --allow-list-only refused over two arguments", err)
	}
	if _, _, err := w.bulk(t, "github/owner/repo-b", "*"); err == nil || !strings.Contains(err.Error(), "--allow-list-only") {
		t.Fatalf("err = %v, want * refused in a batch", err)
	}
}

// bulkPersonVerifier admits every caller of the person routes as one person.
type bulkPersonVerifier struct{ buildRouteVerifier }

func (*bulkPersonVerifier) VerifyPersonCaller(context.Context, string) (string, error) {
	return "owner@example.com", nil
}

// bulkBitbucketPolicy is the published node the service lists against.
type bulkBitbucketPolicy struct{ p *projectpolicy.Policy }

func (b bulkBitbucketPolicy) Shared(context.Context) (*projectpolicy.Policy, bool, error) {
	return b.p, true, nil
}

func TestReposAddBulkBitbucketEndToEnd(t *testing.T) {
	w := newBulkWorldOver(t, withExclude("bitbucket/ws/@ARCHIVE/*"), "bitbucket/ws/*")
	repo := func(slug, key, uuid string) string {
		return `{"slug":"` + slug + `","full_name":"ws/` + slug + `","project":{"key":"` + key + `","uuid":"` + uuid + `"}}`
	}
	site := newBitbucketSite(t, map[string]bitbucketReply{"GET /2.0/repositories/ws": {status: 200, body: `{"values":[` +
		repo("app-one", "ONE", "{00000000-0000-0000-0000-000000000001}") + "," +
		repo("app-two", "TWO", "{00000000-0000-0000-0000-000000000002}") + "," +
		repo("old-one", "ARCHIVE", "{00000000-0000-0000-0000-000000000003}") + "," +
		repo("old-two", "ARCHIVE", "{00000000-0000-0000-0000-000000000003}") + `]}`}})
	base, err := url.Parse(site.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	db := gcpfake.NewRTDB(t)
	client, err := rtdb.New(db.URL, rtdb.Auth{IDToken: func() string { return "" }})
	if err != nil {
		t.Fatal(err)
	}
	key := config.BitbucketTokenKey("ws")
	value := "fake-" + t.Name() + "-not-a-real-credential"
	audit := &buildRouteLog{}
	srv, err := credsvc.NewServer(credsvc.Config{
		Auth:    &bulkPersonVerifier{},
		Bundles: &credsvc.BundleLoader{Source: buildRouteBundle{doc: []byte(key + ": " + value + "\n")}},
		Policy: bulkBitbucketPolicy{p: &projectpolicy.Policy{
			AllowRepos: []string{"bitbucket/ws/*"},
			BitbucketTokens: &projectpolicy.BitbucketTokens{Entries: []projectpolicy.BitbucketTokenNode{
				{Name: key, Type: "workspace", Coverage: []string{"bitbucket/ws/*"}},
			}},
		}},
		State:    &creds.RTDBStore{DB: client},
		Kills:    buildRouteKills{},
		Client:   &http.Client{Transport: &bitbucketTransport{base: base, site: site}},
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		DB:       client,
		Probes:   client,
		Slips:    &creds.RTDBStore{DB: client},
		AuditLog: slog.NewJSONHandler(audit, nil),
	})
	if err != nil {
		t.Fatalf("building the credentials service: %v", err)
	}
	service := httptest.NewServer(srv)
	t.Cleanup(service.Close)
	was := appPersonCheck
	appPersonCheck = func(*localcfg.Config) (*creds.ServicePersonCheck, error) {
		return &creds.ServicePersonCheck{URL: service.URL, HTTP: service.Client(), IDToken: func(context.Context) (string, error) { return "person-token", nil }}, nil
	}
	t.Cleanup(func() { appPersonCheck = was })

	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	for _, n := range []string{"bitbucket/ws/app-one", "bitbucket/ws/app-two"} {
		if !strings.Contains(out, n+": done: enrolled") {
			t.Errorf("no done line for %s:\n%s", n, out)
		}
	}
	for _, n := range []string{"bitbucket/ws/old-one", "bitbucket/ws/old-two"} {
		if w.openedOf(n) != 0 {
			t.Errorf("%s in ARCHIVE was read", n)
		}
	}
	local := readFileString(t, w.cfg)
	if !strings.Contains(local, "{00000000-0000-0000-0000-000000000003}") || !strings.Contains(local, "ws/app-one:") {
		t.Errorf("the batch did not record ARCHIVE's UUID or the entries:\n%s", local)
	}
	if p := site.paths(); len(p) != 1 || p[0] != "api.bitbucket.org /2.0/repositories/ws" {
		t.Errorf("the service asked Bitbucket %v, want the one listing", p)
	}
	if strings.Contains(out+errOut, value) || strings.Contains(audit.text(), value) {
		t.Error("the token's value reached the output or the audit log")
	}
}

// TestReposAddBulkMessagesFitALine holds each message the batch builds to 140
// characters with realistic long names, as a person reads it.
func TestReposAddBulkMessagesFitALine(t *testing.T) {
	const (
		ws    = "acme-engineering-platform"
		entry = "bitbucket/" + ws + "/@ARCHIVE/*"
	)
	// A 25-character workspace and a 76-character repository name.
	repo := "bitbucket/" + ws + "/payments-reconciliation-service-" + strings.Repeat("x", 76-len("bitbucket/")-len(ws)-1-len("payments-reconciliation-service-"))
	if len(repo) != 76 {
		t.Fatalf("repo is %d characters", len(repo))
	}
	entries := []string{entry, "bitbucket/" + ws + "/@LEGACY/*", "bitbucket/" + ws + "/old-*", "bitbucket/" + ws + "/@SANDBOX/*"}
	line := func(detail string) string { return bulkLineText(bulkRepoLine(repo, initflow.RepoSkipped, detail)) }
	for name, msg := range map[string]string{
		"note":            bulkEnrolmentNote(false),
		"note no-apply":   bulkEnrolmentNote(true),
		"unresolved":      bulkUnresolvedMsg(entry),
		"not admitted":    line(bulkNotAdmittedDetail),
		"own root":        line(bulkOwnRootDetail),
		"image":           line(bulkImageDetail("integration-tests")),
		"unread":          bulkLineText(bulkRepoLine(repo, initflow.RepoUnread, strings.Repeat("the provider answered 502 Bad Gateway ", 5))),
		"skipped cause":   line(strings.Repeat("workflow integration-tests: unknown catalog entry ", 4)),
		"no app id":       line(bulkNoAppIDDetail),
		"not built":       line(bulkUnbuiltDetail("payments-builder")),
		"no fugaro.yaml":  line("no fugaro.yaml on the base branch: commit one"),
		"excluded":        bulkEntriesNote("excluded 40 listed repositories: ", entries),
		"matched nothing": bulkEntriesNote("exclude_repos entries that matched nothing: ", entries),
	} {
		if n := len([]rune(msg)); n > 140 {
			t.Errorf("%s: %d characters: %s", name, n, msg)
		}
		// A fixed detail names its fix whole; only a cause read from elsewhere is cut.
		if !slices.Contains([]string{"unread", "skipped cause"}, name) && strings.HasSuffix(msg, "...") {
			t.Errorf("%s: cut: %s", name, msg)
		}
	}
}

// An exclusion spelled in another case than the listing is refused before any
// listing or read, never silently matching nothing.
func TestReposAddBulkRefusesAMixedCaseExclusion(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/*")
	// Written past the rig, as a person edits the file by hand.
	if err := os.WriteFile(w.cfg, []byte("exclude_repos: [\"bitbucket/WS/@ARCHIVE/*\"]\n"+readFileString(t, w.cfg)), 0o600); err != nil {
		t.Fatal(err)
	}
	w.serve(t, nil, wsProjects, 0)
	out, _, err := w.bulk(t, "bitbucket/ws/*")
	if err == nil || !strings.Contains(err.Error(), "lower case") {
		t.Fatalf("err = %v, want the mixed-case exclusion refused:\n%s", err, out)
	}
	for _, n := range []string{"bitbucket/ws/old-one", "bitbucket/ws/old-two"} {
		if w.openedOf(n) != 0 || strings.Contains(out, n+": done") {
			t.Errorf("the archive repository %s was read or enrolled:\n%s", n, out)
		}
	}
	if len(w.asked) != 0 {
		t.Errorf("the workspace was listed before the refusal: %+v", w.asked)
	}
}

// A recorded UUID that differs from the listing's only in case still excludes
// the project, and is not recorded again.
func TestReposAddBulkMatchesARecordedUUIDInAnyCase(t *testing.T) {
	local := withExclude("bitbucket/ws/@ARCHIVE/*") + "exclude_project_uuids:\n  bitbucket/ws/@ARCHIVE/*: \"{ABCDEF00-0000-0000-0000-000000000003}\"\n"
	w := newBulkWorldOver(t, local, "bitbucket/ws/*")
	projects := append([]creds.PersonCheckBitbucketProject{{Key: "ARCHIVE", UUID: "{abcdef00-0000-0000-0000-000000000003}", Repositories: wsProjects[0].Repositories}}, wsProjects[1:]...)
	w.serve(t, nil, projects, 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	for _, n := range []string{"bitbucket/ws/old-one", "bitbucket/ws/old-two"} {
		if w.openedOf(n) != 0 {
			t.Errorf("%s was read past its project's recorded UUID", n)
		}
	}
	if strings.Contains(readFileString(t, w.cfg), "{abcdef00-0000-0000-0000-000000000003}") {
		t.Errorf("the UUID was recorded a second time:\n%s", readFileString(t, w.cfg))
	}
}

// A name the service lists that is no canonical Bitbucket name is refused on
// its own line and never read or enrolled.
func TestReposAddBulkRefusesAMalformedListedName(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/*")
	w.serve(t, nil, []creds.PersonCheckBitbucketProject{{Key: "ONE", UUID: "{00000000-0000-0000-0000-000000000001}",
		Repositories: []string{"bitbucket/ws/app-one", "bitbucket/ws/bad name", "bitbucket/ws/App-Three"}}}, 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if !strings.Contains(out, "bitbucket/ws/app-one: done: enrolled") {
		t.Errorf("the well-formed name was not enrolled:\n%s", out)
	}
	for _, n := range []string{"bitbucket/ws/bad name", "bitbucket/ws/App-Three"} {
		if !strings.Contains(out, n+": skipped: "+bulkMalformedDetail) {
			t.Errorf("no refusal line for %q:\n%s", n, out)
		}
		if w.openedOf(n) != 0 {
			t.Errorf("%q was read", n)
		}
	}
}

// One owner/name listed under both providers enrols once; the line of the one
// skipped says which provider's repository it is and why.
func TestReposAddBulkSaysWhichProviderOfACollisionWasSkipped(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "bitbucket/owner/repo-b")
	w.serve(t, []string{"owner/repo-b"}, []creds.PersonCheckBitbucketProject{{Key: "ONE", UUID: "{00000000-0000-0000-0000-000000000001}",
		Repositories: []string{"bitbucket/owner/repo-b"}}}, 0)
	out, _, _ := w.bulk(t, "github/owner/*", "bitbucket/owner/*")
	var line string
	for _, l := range strings.Split(out, "\n") {
		if strings.HasPrefix(l, "github/owner/repo-b:") {
			line = l
		}
	}
	if !strings.Contains(line, "bitbucket/owner/repo-b") || !strings.Contains(line, "same owner/name") {
		t.Errorf("the github line does not say the bitbucket repository of that name was read instead: %q\n%s", line, out)
	}
	if n := len([]rune(line)); n > 140 {
		t.Errorf("the line is %d characters: %s", n, line)
	}
}

// TestReposAddBulkSettlesOwnerNameFromTheAllowList is issue 5789 for the
// batch: each bare owner/name settles its provider as a single name does.
func TestReposAddBulkSettlesOwnerNameFromTheAllowList(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/app-one", "github/owner/repo-b")
	out, errOut, err := w.bulk(t, "ws/app-one", "owner/repo-b")
	if err != nil {
		t.Fatalf("repos add: %v\n%s\n%s", err, out, errOut)
	}
	for _, n := range []string{"bitbucket/ws/app-one", "github/owner/repo-b"} {
		if w.openedOf(n) != 1 || !strings.Contains(out, n+": done: enrolled") {
			t.Errorf("%s opened %d times, want once and enrolled:\n%s", n, w.openedOf(n), out)
		}
	}

	w = newBulkWorld(t, "bitbucket/acme/dup", "github/acme/dup", "github/owner/repo-b")
	before := readFileString(t, w.cfg)
	if _, _, err := w.bulk(t, "acme/dup", "owner/repo-b"); err == nil || !strings.Contains(err.Error(), "bitbucket/acme/dup") || !strings.Contains(err.Error(), "github/acme/dup") {
		t.Errorf("err = %v, want the refusal naming both spellings", err)
	}
	if _, _, err := w.bulk(t, "bitbucket/owner/repo-a", "owner/repo-b"); err == nil || !strings.Contains(err.Error(), "github") {
		t.Errorf("err = %v, want the prefix the entry contradicts refused", err)
	}
	if _, _, err := w.bulk(t, "nobody/here", "owner/repo-b"); err == nil || !strings.Contains(err.Error(), "provider/nobody/here") {
		t.Errorf("err = %v, want the name no provider admits refused", err)
	}
	if got := readFileString(t, w.cfg); got != before || len(w.opened) != 0 {
		t.Errorf("a refused batch wrote the config or opened %v", w.opened)
	}
}

// TestReposRmOwnerNameUnchanged: `repos rm` never asks the allow-list, which
// is what it edits; a bare name with no entry and no checkout is refused.
func TestReposRmOwnerNameUnchanged(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/solo")
	_, _, err := executeStdinReader(t, enrolNoStdin{t}, "project", "repos", "rm", "ws/solo")
	if err == nil || !strings.Contains(err.Error(), "cannot tell which git provider") {
		t.Fatalf("err = %v, want the provider refusal", err)
	}
	if !slices.Contains(w.allowRepos(t), "bitbucket/ws/solo") {
		t.Errorf("allow_repos = %v after a refused rm", w.allowRepos(t))
	}
}

func TestReposAddBulkRefusesWhenNothingIsAdmitted(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b")
	w.serve(t, nil, nil, 3)
	before := readFileString(t, w.cfg)
	out, _, err := w.bulk(t, "bitbucket/ws/*")
	if err == nil || !strings.Contains(err.Error(), "--allow-list-only") {
		t.Fatalf("err = %v, want the refusal naming --allow-list-only\n%s", err, out)
	}
	if len(err.Error()) > 140 {
		t.Errorf("the refusal is %d characters: %v", len(err.Error()), err)
	}
	if readFileString(t, w.cfg) != before {
		t.Error("the refused batch wrote the config")
	}
}

func TestReposAddBulkTypedPrefixBeatsTheAllowList(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/acme/dup", "github/acme/dup", "github/owner/repo-b")
	out, errOut, err := w.bulk(t, "bitbucket/acme/dup", "owner/repo-b")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	if w.openedOf("bitbucket/acme/dup") != 1 || w.openedOf("github/acme/dup") != 0 {
		t.Errorf("opened %v, want only the typed bitbucket repository", w.opened)
	}
}

func TestReposAddBulkNoPolicyPublished(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "github/owner/repo-c")
	w.db.Set(projectpolicy.PathShared(), nil)
	out, _, err := w.bulk(t, "github/owner/repo-b", "github/owner/repo-c")
	if err == nil || !strings.Contains(err.Error(), "no policy is published") {
		t.Fatalf("err = %v, want the no-policy refusal\n%s", err, out)
	}
	if len(w.opened) != 0 {
		t.Errorf("opened %v", w.opened)
	}
}

// A repository path may nest in the allow-list, but this machine's config keys
// repos by owner/name, so the batch is refused whole and writes nothing.
func TestReposAddBulkNestedName(t *testing.T) {
	w := newBulkWorld(t, "github/owner/grp/name", "github/owner/repo-b")
	before := readFileString(t, w.cfg)
	out, _, err := w.bulk(t, "github/owner/grp/name", "github/owner/repo-b")
	if err == nil || !strings.Contains(err.Error(), "owner/grp/name") || !strings.Contains(err.Error(), "must look like owner/name") {
		t.Fatalf("err = %v, want the refusal naming the nested name\n%s", err, out)
	}
	if readFileString(t, w.cfg) != before {
		t.Error("the refused batch wrote the config")
	}
}

func TestReposAddBulkPatternAndBareName(t *testing.T) {
	w := newBulkWorld(t, "bitbucket/ws/app-*", "github/owner/repo-b")
	w.serve(t, nil, wsProjects[1:], 0)
	out, errOut, err := w.bulk(t, "bitbucket/ws/*", "owner/repo-b")
	if err != nil {
		t.Fatalf("%v\n%s\n%s", err, out, errOut)
	}
	for _, n := range []string{"bitbucket/ws/app-one", "bitbucket/ws/app-two", "github/owner/repo-b"} {
		if !strings.Contains(out, n+": done: enrolled") || w.openedOf(n) != 1 {
			t.Errorf("%s not enrolled once:\n%s", n, out)
		}
	}
}

// bulkRun is w.bulk with the stderr kept apart, so a test can watch it fill.
func (w *bulkWorld) bulkRun(t *testing.T, errOut io.Writer, args ...string) (string, error) {
	t.Helper()
	cmd := NewRootCmd()
	var out strings.Builder
	cmd.SetIn(enrolNoStdin{t})
	cmd.SetOut(&out)
	cmd.SetErr(errOut)
	cmd.SetArgs(NormalizeRepoArgs(append([]string{"project", "repos", "add"}, args...)))
	err := cmd.Execute()
	return out.String(), err
}

func TestBulkEnrolPrintsTheListedCount(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "github/owner/repo-c")
	w.serve(t, []string{"owner/repo-a", "owner/repo-b", "owner/repo-c"}, nil, 0)
	_, errOut, err := w.bulk(t, "github/owner/*")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	// repo-a is the checkout's own root: skipped, not read.
	want := "listed 3 repositories in github/owner/*: 1 skipped, 2 to read\n"
	if !strings.Contains(errOut, want) {
		t.Errorf("stderr lacks %q:\n%s", want, errOut)
	}
}

func TestBulkEnrolStreamsOneLinePerRepository(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b", "github/owner/repo-c")
	w.serve(t, []string{"owner/repo-b", "owner/repo-c"}, nil, 0)
	var mu sync.Mutex
	var errOut strings.Builder
	locked := writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return errOut.Write(p)
	})
	inner := enrolledReadOpener
	var seen string
	enrolledReadOpener = func(e *cloudEnv) gitprov.Opener {
		open := inner(e)
		return func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
			if repo == "owner/repo-c" {
				mu.Lock()
				seen = errOut.String()
				mu.Unlock()
			}
			return open(ctx, kind, repo)
		}
	}
	if _, err := w.bulkRun(t, locked, "github/owner/*"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(seen, "[1/2] github/owner/repo-b  ") || strings.Contains(seen, "[2/2]") {
		t.Errorf("before the second read stderr held %q, want only line 1", seen)
	}
	if !strings.Contains(errOut.String(), "[2/2] github/owner/repo-c  ") {
		t.Errorf("no line for the second repository:\n%s", errOut.String())
	}
}

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

func TestBulkEnrolJSONUnchangedByProgress(t *testing.T) {
	w := newBulkWorld(t, "github/owner/repo-b")
	w.serve(t, []string{"owner/repo-b"}, nil, 0)
	out, errOut, err := w.bulk(t, "github/owner/*")
	if err != nil {
		t.Fatalf("%v\n%s", err, errOut)
	}
	for _, l := range []string{"listed ", "[1/1]"} {
		if strings.Contains(out, l) {
			t.Errorf("stdout carries progress %q:\n%s", l, out)
		}
	}
}

func TestReposAddBulkEnrolsABitbucketProject(t *testing.T) {
	for name, c := range map[string]struct {
		pin  string
		want bool
	}{
		"unpinned":    {"", true},
		"pinned":      {wsProjects[1].UUID, true},
		"pinned away": {wsProjects[2].UUID, false},
	} {
		w := newBulkWorld(t, "bitbucket/ws/one/*")
		if c.pin != "" {
			w.db.Set(projectpolicy.PathShared()+"/bitbucket_project_pins", projectpolicy.ProjectPins{"ws/one": c.pin})
		}
		w.serve(t, nil, wsProjects[1:2], 2)
		out, errOut, err := w.bulk(t, "bitbucket/ws/ONE/*")
		if got := strings.Contains(out, "bitbucket/ws/app-one: done: enrolled"); got != c.want || (err == nil) != c.want {
			t.Errorf("%s: enrolled %v, err %v\n%s\n%s", name, got, err, out, errOut)
		}
	}
}
