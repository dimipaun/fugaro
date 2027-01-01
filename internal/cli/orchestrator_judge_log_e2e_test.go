package cli

//fugaro:labels orchestrator

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

func init() { ghPurposes["actions:read"] = "actions" }

// servesLog has g answer for the job's log as GitHub does: a redirect to a host
// that must not see the token.
func (g *strictGitHub) servesLog(log string) {
	storage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			g.t.Error("the storage host was sent the token")
		}
		io.WriteString(w, log)
	}))
	g.t.Cleanup(storage.Close)
	g.job = 55
	g.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != ghRepo+"/actions/jobs/55/logs" {
			g.ServeHTTP(w, r)
			return
		}
		g.mu.Lock()
		held := ghSet(g.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")])
		g.mu.Unlock()
		// "Actions" repository permissions (read): ghPermissionDocs.
		if held != "actions:read" {
			g.t.Errorf("the log was asked for with %q", held)
		}
		http.Redirect(w, r, storage.URL+"/log?sig=x", http.StatusFound)
	})
}

// The judge reads the failing job's log through the real credentials service, and
// is asked all the same where the App may not read Actions.
func TestGitHubShowsTheJudgeTheFailingLog(t *testing.T) {
	for name, withheld := range map[string]string{"granted": "", "not granted": "actions"} {
		t.Run(name, func(t *testing.T) {
			w, g := newGitHubWorld(t, projectpolicy.LandingInJob)
			g.withheld = withheld
			g.servesLog("2027-01-01T10:00:00.1234567Z --- FAIL: TestFetchRetries\n2027-01-01T10:00:01.1234567Z ##[error]exit code 1\n2027-01-01T10:00:02.1234567Z Post job cleanup.\n")
			w.code()
			g.failing = w.head
			w.asked()
			w.judged(map[string]any{"version": 1, "move": "rework", "engine": "same", "reason": "one test fails", "blocking_issues": []string{"fix it"}})
			if !strings.Contains(w.prompt, "TestFetch failed") || strings.Contains(w.prompt, "--- FAIL: TestFetchRetries") != (withheld == "") || strings.Contains(w.prompt, "Post job") {
				t.Errorf("the judge was shown:\n%s", w.prompt)
			}
			if strings.Contains(w.out.String(), "gets no CI log") != (withheld != "") {
				t.Errorf("the daemon said:\n%s", w.out)
			}
		})
	}
}
