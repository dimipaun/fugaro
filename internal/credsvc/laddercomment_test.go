package credsvc

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
)

const testLadderRun = "20260101-000000-abcd"

// ladderSvc is the label route's fixture with the pull request's general
// comments added in front of its fake GitHub.
func ladderSvc(t *testing.T) (*svc, *labelFake, *[]map[string]any) {
	t.Helper()
	s, gh := labelRouteSvc(t)
	comments := &[]map[string]any{}
	inner := gh.srv.Config.Handler
	gh.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != gh.repoPath("/issues/7/comments") {
			inner.ServeHTTP(w, r)
			return
		}
		gh.mu.Lock()
		defer gh.mu.Unlock()
		if r.Method == http.MethodPost {
			var c map[string]any
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &c)
			c["user"] = map[string]any{"login": labelAppAuthor, "type": "Bot"}
			*comments = append(*comments, c)
			gh.write(w, http.StatusCreated, c)
			return
		}
		gh.write(w, http.StatusOK, *comments)
	})
	return s, gh, comments
}

func ladderBody(number int, runID, rung, ladderRun string) string {
	return `{"repository":` + strconv.Quote(testRepoPath) + `,"app_id":"` + testAppID + `","number":` + strconv.Itoa(number) +
		`,"run_id":"` + runID + `","rung":"` + rung + `","ladder_run":"` + ladderRun + `"}`
}

func (s *svc) ladderCall(t *testing.T, body string, mutate ...func(*http.Request)) (*http.Response, []byte) {
	t.Helper()
	return s.callPerson(t, LadderCommentPath, body, s.orchestratorToken(), mutate...)
}

func TestLadderCommentRouteWritesItsOwnWords(t *testing.T) {
	s, gh, comments := ladderSvc(t)
	resp, body := s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d: %s", resp.StatusCode, body)
	}
	want := "**Fugaro:** the ladder moved this pull request to rung R2, run " + testLadderRun + ".\n\n" +
		"<!-- fugaro:escalation run=" + testLadderRun + " rung=R2 -->"
	if len(*comments) != 1 || (*comments)[0]["body"] != want {
		t.Fatalf("posted %v", *comments)
	}
	if strings.Contains(string(body), gh.token) {
		t.Error("the answer carries the token")
	}

	for name, req := range map[string]string{
		"text":      strings.Replace(ladderBody(7, s.run, "R2", testLadderRun), "{", `{"body":"hi",`, 1),
		"rung":      ladderBody(7, s.run, "R5", testLadderRun),
		"ladderRun": ladderBody(7, s.run, "R2", testLadderRun+" rung=R1 --> hi"),
		"run":       ladderBody(7, "nope", "R2", testLadderRun),
	} {
		if resp, body := s.ladderCall(t, req); resp.StatusCode != StatusRequestRefused {
			t.Errorf("%s: status %d: %s", name, resp.StatusCode, body)
		}
	}
	if len(*comments) != 1 {
		t.Errorf("a refused call posted: %v", *comments)
	}
}

func TestLadderCommentRoutePostsOnce(t *testing.T) {
	s, _, comments := ladderSvc(t)
	// Somebody else's copy of the marker does not count.
	*comments = append(*comments, map[string]any{
		"body": "<!-- fugaro:escalation run=" + testLadderRun + " rung=R2 -->",
		"user": map[string]any{"login": "someone", "type": "User"},
	})
	for range 2 {
		if resp, body := s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun)); resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %s", resp.StatusCode, body)
		}
	}
	if len(*comments) != 2 {
		t.Errorf("comments = %d, want the stranger's and one of ours", len(*comments))
	}
}

func TestLadderCommentRouteAdmitsTheDaemonOnly(t *testing.T) {
	s, gh, _ := ladderSvc(t)
	resp, _ := s.callPerson(t, LadderCommentPath, ladderBody(7, s.run, "R2", testLadderRun), s.personToken(testPersonAccount))
	if resp.StatusCode != StatusUnverified || gh.count() != 0 {
		t.Errorf("a person: status %d, %d requests", resp.StatusCode, gh.count())
	}
}

func TestLadderCommentRouteRefusesAnUncorroboratedPullRequest(t *testing.T) {
	for name, change := range map[string]func(*labelPR){
		"another branch":      func(p *labelPR) { p.head = "fugaro/" + testLadderRun },
		"not-corroborated":    func(p *labelPR) { p.author = "someone" },
		"a closed one is out": func(p *labelPR) { p.state = "closed" },
	} {
		s, gh, comments := ladderSvc(t)
		change(&gh.pull)
		resp, body := s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun))
		if resp.StatusCode != StatusRequestRefused || len(*comments) != 0 {
			t.Errorf("%s: status %d, posted %d: %s", name, resp.StatusCode, len(*comments), body)
		}
	}
}

func TestLadderCommentRouteIsAuditedOnce(t *testing.T) {
	s, _, _ := ladderSvc(t)
	s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun))
	s.ladderCall(t, ladderBody(7, s.run, "R9", testLadderRun))
	lines := s.auditLines(t)
	if len(lines) != 2 {
		t.Fatalf("%d audit lines: %v", len(lines), lines)
	}
	for i, status := range []string{StatusOK, ErrorRequestRefused} {
		if lines[i]["purpose"] != PurposeLadderComment || lines[i]["status"] != status {
			t.Errorf("line %d = %v", i, lines[i])
		}
	}
	if strings.Contains(s.audit.String(), "Fugaro:**") {
		t.Error("an audit line carries the comment")
	}
}

func TestLadderCommentRouteRefusesByName(t *testing.T) {
	s, _, comments := ladderSvc(t)
	s.kills.global = true
	resp, body := s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun))
	if resp.StatusCode != StatusUnavailable || !strings.Contains(string(body), string(reasonStopped)) {
		t.Errorf("stopped: status %d: %s", resp.StatusCode, body)
	}
	s.kills.global = false
	for range labelWritesPerRepo {
		s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun))
	}
	resp, body = s.ladderCall(t, ladderBody(7, s.run, "R2", testLadderRun))
	if resp.StatusCode != StatusUnavailable || !strings.Contains(string(body), string(reasonRateLimited)) || len(*comments) != 1 {
		t.Errorf("rate: status %d, %d comments: %s", resp.StatusCode, len(*comments), body)
	}
}

func TestLadderCommentRouteRefusesBitbucket(t *testing.T) {
	s, bb := bitbucketLabelSvc(t)
	body := strings.Replace(ladderBody(7, s.run, "R2", testLadderRun), strconv.Quote(testRepoPath), strconv.Quote(testBitbucketRepo), 1)
	resp, got := s.ladderCall(t, strings.Replace(body, testAppID, "", 1))
	if resp.StatusCode != StatusUnavailable || !strings.Contains(string(got), string(reasonUnsupported)) || bb.count() != 0 {
		t.Errorf("status %d: %s", resp.StatusCode, got)
	}
}

func TestLadderCommentRoutePathMatchesClient(t *testing.T) {
	if creds.LadderCommentPath != LadderCommentPath || LadderCommentPath != "/v1/github/ladder-comments" {
		t.Errorf("client %q, service %q", creds.LadderCommentPath, LadderCommentPath)
	}
	purpose, _ := routeAct(LadderCommentPath)
	if purpose != PurposeLadderComment || !ValidPurpose(purpose) {
		t.Errorf("purpose %q", purpose)
	}
}
