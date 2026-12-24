package credsvc

import (
	"net/http"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
)

// admitBothHosts admits every repository on both hosts, as a wildcard
// allow_repos does.
func admitBothHosts(t *testing.T, s *svc) {
	s.policy.shared = decodeTestPolicy(t, testPolicyDocAllowRepos(`["*"]`,
		`"default": {"allow_repos": ["`+testRepo+`"]},
			"`+testAccount+`": {"allow_repos": ["`+testRepo+`"]}`))
}

func TestLabelHostByAppID(t *testing.T) {
	s, _ := labelRouteSvcWith(t, func(s *svc, _ *Config) { admitBothHosts(t, s) })
	resp, body := s.labelCall(t, labelBody(testRepoPath, creds.LabelActionList, "", 0, ""))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a listing with an App ID was refused: HTTP %d %s", resp.StatusCode, body)
	}
	if got := auditField(s.auditLines(t)[0], "credential"); got == bbtokenName {
		t.Errorf("a call with an App ID was resolved to Bitbucket (credential %q)", got)
	}
}

func TestLabelHostEmptyAppIDIsBitbucket(t *testing.T) {
	s, f := bitbucketLabelSvcWith(t, func(s *svc, _ *Config) { admitBothHosts(t, s) })
	resp, body := s.bitbucketGet(t, 7)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("a read with no App ID was refused: HTTP %d %s", resp.StatusCode, body)
	}
	if f.count() == 0 {
		t.Error("a read with no App ID never reached Bitbucket")
	}
}
