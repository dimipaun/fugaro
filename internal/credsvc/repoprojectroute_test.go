package credsvc

// The run's project route (D4744, R13). Credentials are built at run time.

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

// projectsFake is bitbucket.org's repository document by slug.
type projectsFake struct {
	mu     sync.Mutex
	answer map[string]projectDoc
	asked  []string
}

type projectDoc struct {
	status    int
	key, uuid string
}

func (f *projectsFake) RoundTrip(r *http.Request) (*http.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	slug := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	f.asked = append(f.asked, slug)
	d, ok := f.answer[slug]
	if !ok {
		d.status = http.StatusNotFound
	}
	body, _ := json.Marshal(map[string]any{"project": map[string]any{"key": d.key, "uuid": d.uuid}})
	return &http.Response{StatusCode: d.status, Body: io.NopCloser(strings.NewReader(string(body)))}, nil
}

func (f *projectsFake) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.asked)
}

func newProjectsFake() *projectsFake {
	return &projectsFake{answer: map[string]projectDoc{
		"app":    {http.StatusOK, "CORE", "{p1}"},
		"lib":    {http.StatusOK, "LIBS", "{p2}"},
		"broken": {http.StatusInternalServerError, "", ""},
		"other":  {http.StatusOK, "OTHER", "{p3}"},
	}}
}

const projectsPolicyDoc = `"allow_repos": ["bitbucket/acme/core/*"],
	"bitbucket_token": {"allow_repos": ["bitbucket/acme/*"]}`

// projectsSvc is a service whose bundle holds the legacy Bitbucket token over
// the workspace acme, asking fake.
func projectsSvc(t *testing.T, fake *projectsFake, mutate ...func(*svc, *Config)) *svc {
	t.Helper()
	return newSvcWith(t, func(s *svc, cfg *Config) {
		pol := &fakePolicy{shared: decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, `+projectsPolicyDoc+`}`), sharedFound: true}
		cfg.Policy, s.policy = pol, pol
		cfg.Client = &http.Client{Transport: fake}
		s.src.docs = [][]byte{append(mintBundleDoc(t), []byte(config.BitbucketSecret+": "+fakeCred(t, "bb")+"\n")...)}
		for _, m := range mutate {
			m(s, cfg)
		}
	})
}

// projectsRunToken is a run of bitbucket/acme/app reading context.
func (s *svc) projectsRunToken(t *testing.T, context ...string) string {
	t.Helper()
	slug := bitbucketSlug(t, "acme/app")
	return s.runToken(func(c map[string]any) {
		c["fs"], c["frp"] = slug, "bitbucket/acme/app"
		c["sub"] = "r~" + slug + "~" + s.run
		c["user_id"] = c["sub"]
		if len(context) > 0 {
			c["fcr"] = context
		}
	})
}

func runProjectsAnswer(t *testing.T, resp *http.Response, body []byte) []creds.RepositoryProject {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the route answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.RunProjectsAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatal(err)
	}
	return ans.Repositories
}

func (s *svc) runProjectsCall(t *testing.T, run, body string) []creds.RepositoryProject {
	t.Helper()
	resp := s.postTokens(t, RunProjectsPath, body, run, s.jobToken(), s.job)
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return runProjectsAnswer(t, resp, raw)
}

func TestRepoProjectRouteAnswers(t *testing.T) {
	s := projectsSvc(t, newProjectsFake())
	got := s.runProjectsCall(t, s.projectsRunToken(t, "acme/lib", "acme/gone", "acme/broken"), "{}")
	// gone is "none"; broken could not be read and is left out.
	want := []creds.RepositoryProject{
		{Repository: "bitbucket/acme/app", Key: "CORE", UUID: "{p1}"},
		{Repository: "bitbucket/acme/lib", Key: "LIBS", UUID: "{p2}"},
		{Repository: "bitbucket/acme/gone"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer = %+v, want %+v", got, want)
	}
	line := s.onlyAuditLine(t)
	if auditField(line, "purpose") != PurposeRunProjects || auditField(line, "status") != StatusOK {
		t.Errorf("audit line = %v", line)
	}
}

func TestRepoProjectRouteSignedReposOnly(t *testing.T) {
	fake := newProjectsFake()
	s := projectsSvc(t, fake)
	got := s.runProjectsCall(t, s.projectsRunToken(t), `{"repositories":["bitbucket/acme/other"],"repository":"bitbucket/acme/other"}`)
	if len(got) != 1 || got[0].Repository != "bitbucket/acme/app" || !slices.Equal(fake.calls(), []string{"app"}) {
		t.Errorf("answer = %+v, asked %v", got, fake.calls())
	}
}

func TestRepoProjectRouteAnswersReviewRun(t *testing.T) {
	s := projectsSvc(t, newProjectsFake())
	slug := bitbucketSlug(t, "acme/app")
	run := s.reviewRunToken(func(c map[string]any) {
		c["fs"], c["frp"] = slug, "bitbucket/acme/app"
		c["sub"] = "r~" + slug + "~" + s.run
		c["user_id"] = c["sub"]
	})
	resp := s.postTokens(t, RunProjectsPath, "{}", run, s.reviewJobToken(), s.job)
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if got := runProjectsAnswer(t, resp, raw); len(got) != 1 || got[0].Key != "CORE" {
		t.Errorf("answer = %+v", got)
	}
}

func TestRepoProjectRouteRefusesOtherClasses(t *testing.T) {
	const person = testPersonAccount
	for name, tok := range map[string]func(*svc) string{
		"job":          func(s *svc) string { return s.jobToken() },
		"review job":   func(s *svc) string { return s.reviewJobToken() },
		"build":        func(s *svc) string { return s.buildToken() },
		"verifier":     func(s *svc) string { return s.personToken(testVerifierSA) },
		"orchestrator": func(s *svc) string { return s.orchestratorToken() },
		"coordinator":  func(s *svc) string { return s.personToken(testCoordinatorAccount) },
		"launcher":     func(s *svc) string { return s.launcherToken() },
		"person":       func(s *svc) string { return s.personToken(person) },
	} {
		t.Run(name, func(t *testing.T) {
			fake := newProjectsFake()
			s := projectsSvc(t, fake)
			resp, body := s.callPerson(t, RunProjectsPath, "{}", tok(s))
			if resp.StatusCode != StatusUnverified || len(fake.calls()) != 0 {
				t.Fatalf("answered %d, asked %v: %s", resp.StatusCode, fake.calls(), body)
			}
			line := s.onlyAuditLine(t)
			if auditField(line, "purpose") != PurposeRunProjects || auditField(line, "caller") == "" {
				t.Errorf("audit line = %v", line)
			}
		})
	}
}
