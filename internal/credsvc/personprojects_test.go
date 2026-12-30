package credsvc

// The person project route (D4745, R12, D4749).

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
)

func (s *svc) personProjectsCall(t *testing.T, req creds.PersonProjectsRequest) creds.PersonProjectsAnswer {
	t.Helper()
	raw, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	resp, body := s.callPerson(t, PersonProjectsPath, string(raw), s.personToken(testPersonAccount))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("the route answered %d: %s", resp.StatusCode, body)
	}
	var ans creds.PersonProjectsAnswer
	if err := json.Unmarshal(body, &ans); err != nil {
		t.Fatal(err)
	}
	return ans
}

func personProjectsSvc(t *testing.T, fake *projectsFake) *svc {
	t.Helper()
	s := projectsSvc(t, fake, func(s *svc, cfg *Config) {
		ac := s.auth.cfg
		ac.PersonAccounts = []string{testPersonAccount}
		a, err := NewAuthenticator(ac)
		if err != nil {
			t.Fatal(err)
		}
		cfg.Auth, s.auth = a, a
	})
	// The fixture's default selector has no status store, so it answers no "none".
	s.server.cfg.Selector = NewBitbucketTokenStore(s.pairs, &http.Client{Transport: fake})
	return s
}

func personRepos(repos ...string) creds.PersonProjectsRequest {
	return creds.PersonProjectsRequest{Repositories: repos}
}

func TestPersonProjectsFromCache(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	want := []creds.RepositoryProject{{Repository: "bitbucket/acme/app", Key: "CORE", UUID: "{p1}"}}
	for range 2 {
		if got := s.personProjectsCall(t, personRepos("bitbucket/acme/app")).Repositories; !reflect.DeepEqual(got, want) {
			t.Fatalf("answer = %+v", got)
		}
	}
	if got := fake.calls(); len(got) != 1 {
		t.Errorf("asked bitbucket.org %v, want one read", got)
	}
}

func TestPersonProjectsBudgetSixtyCacheFree(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	s.personProjectsCall(t, personRepos("bitbucket/acme/app"))
	var repos []string
	for i := range 61 {
		repos = append(repos, fmt.Sprintf("bitbucket/acme/r%d", i))
	}
	// 59 reads are left; the held answer is free and comes back after them.
	got := s.personProjectsCall(t, personRepos(append(repos, "bitbucket/acme/app")...)).Repositories
	if len(got) != 60 || got[59].UUID != "{p1}" || got[58].Repository != "bitbucket/acme/r58" {
		t.Errorf("answered %d repositories: the unbudgeted ones must be left out", len(got))
	}
	if n := len(fake.calls()); n != 60 {
		t.Errorf("%d reads, want 60", n)
	}
}

func TestPersonProjectsSameNoneForHiddenAndMissing(t *testing.T) {
	s := personProjectsSvc(t, newProjectsFake())
	// other exists in a project allow_repos does not name; gone does not exist.
	got := s.personProjectsCall(t, personRepos("bitbucket/acme/other", "bitbucket/acme/gone", "bitbucket/acme/broken", "bitbucket/nowhere/app")).Repositories
	want := []creds.RepositoryProject{
		{Repository: "bitbucket/acme/other"}, {Repository: "bitbucket/acme/gone"}, {Repository: "bitbucket/nowhere/app"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("answer = %+v, want %+v", got, want)
	}
}

func TestPersonProjectsSameNoneWhenBudgetSpent(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	ask := personRepos("bitbucket/acme/other", "bitbucket/acme/gone")
	first := s.personProjectsCall(t, ask).Repositories
	var repos []string
	for i := range 60 {
		repos = append(repos, fmt.Sprintf("bitbucket/acme/r%d", i))
	}
	s.personProjectsCall(t, personRepos(repos...))
	spent := len(fake.calls())
	if got := s.personProjectsCall(t, ask).Repositories; len(got) != 2 || !reflect.DeepEqual(got, first) {
		t.Errorf("answer = %+v, want %+v", got, first)
	}
	if n := len(fake.calls()); n != spent || n != 60 {
		t.Errorf("%d reads after %d, want 60 and no more", n, spent)
	}
}

func TestPersonProjectsNamesCapped(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	body := `{"repositories":[` + strings.Repeat(`"bitbucket/acme/app",`, maxPersonProjectNames) + `"bitbucket/acme/app"]}`
	resp, got := s.callPerson(t, PersonProjectsPath, body, s.personToken(testPersonAccount))
	if resp.StatusCode != StatusRequestRefused || len(fake.calls()) != 0 {
		t.Errorf("answered %d, asked %v: %s", resp.StatusCode, fake.calls(), got)
	}
}

func TestPersonProjectsKeyToUUID(t *testing.T) {
	s := personProjectsSvc(t, newProjectsFake())
	ans := s.personProjectsCall(t, creds.PersonProjectsRequest{Pins: []creds.PinQuestion{
		{Project: "acme/core", Repository: "bitbucket/acme/app"},
		{Project: "acme/libs", Repository: "bitbucket/acme/app"},    // not app's project
		{Project: "acme/other", Repository: "bitbucket/acme/other"}, // not admitted
		{Project: "acme/core", Repository: "bitbucket/acme/broken"},
	}})
	if want := map[string]string{"acme/core": "{p1}"}; !reflect.DeepEqual(ans.Pins, want) || ans.Repositories != nil {
		t.Errorf("answer = %+v, want pins %v", ans, want)
	}
	line := s.onlyAuditLine(t)
	if auditField(line, "purpose") != PurposePersonProjects || auditField(line, "status") != StatusOK {
		t.Errorf("audit line = %v", line)
	}
}

func TestPersonProjectsRefusesNonPerson(t *testing.T) {
	for name, tok := range map[string]func(*svc) string{
		"job":          func(s *svc) string { return s.jobToken() },
		"review job":   func(s *svc) string { return s.reviewJobToken() },
		"build":        func(s *svc) string { return s.buildToken() },
		"verifier":     func(s *svc) string { return s.personToken(testVerifierSA) },
		"orchestrator": func(s *svc) string { return s.orchestratorToken() },
		"coordinator":  func(s *svc) string { return s.personToken(testCoordinatorAccount) },
		"launcher":     func(s *svc) string { return s.launcherToken() },
	} {
		t.Run(name, func(t *testing.T) {
			fake := newProjectsFake()
			s := personProjectsSvc(t, fake)
			resp, body := s.callPerson(t, PersonProjectsPath, `{"repositories":["bitbucket/acme/app"]}`, tok(s))
			if resp.StatusCode != StatusUnverified || len(fake.calls()) != 0 {
				t.Fatalf("answered %d, asked %v: %s", resp.StatusCode, fake.calls(), body)
			}
			if line := s.onlyAuditLine(t); auditField(line, "purpose") != PurposePersonProjects || auditField(line, "caller") == "" {
				t.Errorf("audit line = %v", line)
			}
		})
	}
	// A person presenting a run's headers is refused too.
	s := personProjectsSvc(t, newProjectsFake())
	resp, body := s.callPerson(t, PersonProjectsPath, "{}", s.personToken(testPersonAccount), func(r *http.Request) { r.Header.Set(HeaderRunIdentity, "x") })
	proxyRefused(t, resp, body, StatusUnverified, ErrorUnverifiedRunIdentity, "run or build identity")
	s.onlyAuditLine(t)
}

func TestPersonProjectsRefusedOnWorkspaceService(t *testing.T) {
	ws := wsService(t, newWS2Scope(t, nil))
	resp, body := ws.callPerson(t, PersonProjectsPath, "{}", ws.personToken(testPersonAccount))
	if resp.StatusCode != StatusUnverified {
		t.Errorf("a workspace service answered %d: %s", resp.StatusCode, body)
	}
}

// projectTokenSvc is personProjectsSvc with the project token of "other"'s
// project, and a legacy token that covers only "app": a cold question about
// "other" takes two reads and one about "gone" takes one.
func projectTokenSvc(t *testing.T, fake *projectsFake) *svc {
	t.Helper()
	s := personProjectsSvc(t, fake)
	key := config.BitbucketTokenKey("core")
	s.src.docs = [][]byte{append(s.src.docs[0], []byte(key+": "+fakeCred(t, "core")+"\n")...)}
	s.policy.shared = decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, "allow_repos": ["bitbucket/acme/core/*"],
		"bitbucket_token": {"allow_repos": ["bitbucket/acme/app"]},
		"bitbucket_tokens": {"entries": [{"name": "`+key+`", "type": "project", "project_uuid": "{p3}", "coverage": ["bitbucket/acme/*"]}]}}`)
	return s
}

// spendReads leaves left of the hour's reads.
func (s *svc) spendReads(t *testing.T, left int) {
	t.Helper()
	if _, ok := s.server.projectReads.reserve(personProjectReadsPerHour - left); !ok {
		t.Fatal("the budget was already spent")
	}
}

// "other" is hidden (a token reads it, allow_repos does not admit it) and
// "gone" does not exist: every question about one is answered as for the other.
func TestPersonProjectsHiddenLikeMissing(t *testing.T) {
	const hidden, missing = "bitbucket/acme/other", "bitbucket/acme/gone"
	ask := func(t *testing.T, repo string, setup func(*svc), rest ...string) int {
		t.Helper()
		s := projectTokenSvc(t, newProjectsFake())
		setup(s)
		return len(s.personProjectsCall(t, personRepos(append([]string{repo}, rest...)...)).Repositories)
	}
	var fillers []string
	for i := range 60 {
		fillers = append(fillers, fmt.Sprintf("bitbucket/acme/r%d", i))
	}
	for name, tc := range map[string]struct {
		setup func(*svc)
		rest  []string
		want  int
	}{
		"one read left":   {setup: func(s *svc) { s.spendReads(t, 1) }},
		"two reads left":  {setup: func(s *svc) { s.spendReads(t, 2) }, want: 1},
		"past the budget": {setup: func(*svc) {}, rest: fillers, want: 30},
		"a run looked it up, no budget": {setup: func(s *svc) {
			s.runProjectsCall(t, s.projectsRunToken(t, "acme/other", "acme/gone"), "{}")
			s.spendReads(t, 0)
		}},
		"a run looked it up": {setup: func(s *svc) {
			s.runProjectsCall(t, s.projectsRunToken(t, "acme/other", "acme/gone"), "{}")
			s.spendReads(t, 2)
		}, rest: fillers[:1], want: 1},
	} {
		t.Run(name, func(t *testing.T) {
			h, m := ask(t, hidden, tc.setup, tc.rest...), ask(t, missing, tc.setup, tc.rest...)
			if h != tc.want || m != tc.want {
				t.Errorf("hidden answered %d, missing %d, want %d", h, m, tc.want)
			}
		})
	}
}

func TestPersonProjectsNonesDroppedOnNewTokens(t *testing.T) {
	fake := newProjectsFake()
	s := personProjectsSvc(t, fake)
	s.src.docs = [][]byte{append(s.src.docs[0], []byte(config.BitbucketTokenKey("core")+": "+fakeCred(t, "core")+"\n")...)}
	s.personProjectsCall(t, personRepos("bitbucket/acme/gone"))
	s.policy.shared = projectTokenSvc(t, fake).policy.shared
	s.personProjectsCall(t, personRepos("bitbucket/acme/gone"))
	if n := len(fake.calls()); n < 2 {
		t.Errorf("%d reads: a new token record must drop the held answer", n)
	}
}

// A held token that covers a name leaves it out, hidden or missing, even where
// a healthy token could answer "none" for the hidden one.
func TestPersonProjectsHeldTokenHiddenLikeMissing(t *testing.T) {
	libs := config.BitbucketTokenKey("libs")
	for name, held := range map[string]string{"project token": libs, "legacy token": config.BitbucketSecret} {
		for _, state := range []bbtokens.State{bbtokens.StateBroken, bbtokens.StateBackedOff} {
			t.Run(name+" "+string(state), func(t *testing.T) {
				for _, repo := range []string{"bitbucket/acme/other", "bitbucket/acme/gone"} {
					s := projectTokenSvc(t, newProjectsFake())
					core := config.BitbucketTokenKey("core")
					s.src.docs = [][]byte{append(s.src.docs[0], []byte(libs+": "+fakeCred(t, "libs")+"\n")...)}
					s.policy.shared = decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, "allow_repos": ["bitbucket/acme/core/*"],
						"bitbucket_token": {"allow_repos": ["bitbucket/acme/*"]},
						"bitbucket_tokens": {"entries": [
							{"name": "`+core+`", "type": "project", "project_uuid": "{p3}", "coverage": ["bitbucket/acme/*"]},
							{"name": "`+libs+`", "type": "project", "project_uuid": "{p2}", "coverage": ["bitbucket/acme/*"]}]}}`)
					_, err := s.pairs.UpdateTokenStatus(context.Background(), held, func(st creds.TokenStatus, _ bool) (creds.TokenStatus, error) {
						st.State = creds.State(state)
						if state == bbtokens.StateBackedOff {
							st.Until = time.Now().Add(time.Hour)
						}
						return st, nil
					})
					if err != nil {
						t.Fatal(err)
					}
					if got := s.personProjectsCall(t, personRepos(repo)).Repositories; len(got) != 0 {
						t.Errorf("%s answered %+v, want it left out", repo, got)
					}
				}
			})
		}
	}
}

// A token that is dead and not marked yet, beside a working one, leaves a name
// out, hidden or missing.
func TestPersonProjectsDeadTokenHiddenLikeMissing(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusInternalServerError} {
		for name, dead := range map[string]string{"legacy token": "bb", "project token": "core"} {
			t.Run(fmt.Sprintf("%s %d", name, status), func(t *testing.T) {
				var got [2]int
				for i, repo := range []string{"bitbucket/acme/other", "bitbucket/acme/gone"} {
					fake := newProjectsFake()
					s := projectTokenSvc(t, fake)
					rt := deadToken{fake, fakeCred(t, dead), status}
					s.server.cfg.Selector = NewBitbucketTokenStore(s.pairs, &http.Client{Transport: rt})
					s.policy.shared.BitbucketToken.AllowRepos = []string{"bitbucket/acme/*"}
					got[i] = len(s.personProjectsCall(t, personRepos(repo)).Repositories)
				}
				if got != [2]int{} {
					t.Errorf("hidden answered %d, missing %d, want both left out", got[0], got[1])
				}
			})
		}
	}
}

// deadToken answers status to one token's reads.
type deadToken struct {
	next   http.RoundTripper
	value  string
	status int
}

func (d deadToken) RoundTrip(r *http.Request) (*http.Response, error) {
	if r.Header.Get("Authorization") == "Bearer "+d.value {
		return &http.Response{StatusCode: d.status, Body: http.NoBody}, nil
	}
	return d.next.RoundTrip(r)
}

func TestHeldNonesDropsStaleHold(t *testing.T) {
	var h heldNones
	old, now := [32]byte{1}, time.Now()
	h.keep(old)
	h.keep([32]byte{2})
	h.hold("x", old, now)
	if h.has("x", now) {
		t.Error("a none decided before the change was held")
	}
}

// A repository under a reused key is "none", while the pin question still says
// which UUID the key names now, so that doctor can name the moved pin.
func TestPersonProjectsMovedPin(t *testing.T) {
	s := personProjectsSvc(t, newProjectsFake())
	s.policy.shared = decodeTestPolicy(t, `{"version": 16, "budget": `+testBudgetDoc+`, `+projectsPolicyDoc+
		`, "bitbucket_project_pins": {"acme%2Fcore": "{gone}"}}`)
	ans := s.personProjectsCall(t, creds.PersonProjectsRequest{
		Repositories: []string{"bitbucket/acme/app"},
		Pins:         []creds.PinQuestion{{Project: "acme/core", Repository: "bitbucket/acme/app"}},
	})
	if want := []creds.RepositoryProject{{Repository: "bitbucket/acme/app"}}; !reflect.DeepEqual(ans.Repositories, want) {
		t.Errorf("repositories = %+v, want none", ans.Repositories)
	}
	if want := map[string]string{"acme/core": "{p1}"}; !reflect.DeepEqual(ans.Pins, want) {
		t.Errorf("pins = %v, want %v", ans.Pins, want)
	}
}
