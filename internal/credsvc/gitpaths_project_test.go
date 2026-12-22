package credsvc

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitproxy"
)

// projectProxySvc is proxySvc whose two allow-lists name project core alone.
func projectProxySvc(t *testing.T) (*svc, *proxyUpstream) {
	t.Helper()
	s, up, _ := proxySvc(t, func(_ *svc, cfg *Config) {
		pol := cfg.Policy.(*fakePolicy)
		list := []string{"bitbucket/" + testWorkspace + "/core/*"}
		pol.shared.AllowRepos = list
		pol.shared.BitbucketToken.AllowRepos = list
	})
	return s, up
}

var infoRefs = proxyPath(proxyGitPath("info/refs") + "?service=git-upload-pack")

func TestBitbucketProxyProjectPattern(t *testing.T) {
	s, up := projectProxySvc(t)
	up.answerWith(http.StatusOK, `{"project":{"uuid":"{p}","key":"CORE"}}`)
	if resp, body := s.proxyCall(t, http.MethodGet, infoRefs, nil); resp.StatusCode != http.StatusOK {
		t.Errorf("a repository of the project = %d %s", resp.StatusCode, body)
	}
	s, up = projectProxySvc(t)
	up.answerWith(http.StatusOK, `{"project":{"uuid":"{a}","key":"ARCHIVE"}}`)
	resp, ans := s.proxyCall(t, http.MethodGet, infoRefs, nil)
	proxyRefused(t, resp, ans, http.StatusBadRequest, ErrorRequestRefused, gitproxy.ReasonNotAdmitted)
}

func TestGitPathsResolverErrorRefuses(t *testing.T) {
	s, up := projectProxySvc(t)
	up.answerWith(http.StatusInternalServerError, `{}`)
	resp, ans := s.proxyCall(t, http.MethodGet, infoRefs, nil)
	proxyRefused(t, resp, ans, StatusUnavailable, ErrorStateUnavailable, unreadProject)
	for _, c := range up.calls() {
		if strings.Contains(c.path, "info/refs") {
			t.Error("a call was forwarded past a failed project lookup")
		}
	}
	shared, _, err := s.policy.Shared(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := s.server.servesRepo(context.Background(), shared, "bitbucket", testBitbucketRepo); ok || err == nil {
		t.Errorf("a build's repository on a failed lookup = %v, %v", ok, err)
	}
}

func TestPersonCheckListsProjectPattern(t *testing.T) {
	s, f, values := bbListSvc(t, "bitbucket/"+testWorkspace+"/one/*", [2]string{"ws", ""})
	f.lists = map[string][]bbListed{values[config.BitbucketTokenKey("ws")]: bbWorkspaceRepos}
	resp, body := s.personCheckCall(t, bbListReq(testWorkspace), s.personToken(testPersonAccount))
	ans := checkAnswer(t, resp, body)
	var names []string
	for _, p := range ans.BitbucketProjects {
		names = append(names, p.Repositories...)
	}
	if !slices.Equal(names, []string{"bitbucket/" + testWorkspace + "/app-one"}) || ans.NotAdmitted != 3 {
		t.Errorf("listed %v, %d not admitted", names, ans.NotAdmitted)
	}
}
