package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// TestProxyHaltNamesNoFlag: the halt for a block with proxy: false names no
// `--proxy` flag, which no command reads (G12b).
func TestProxyHaltNamesNoFlag(t *testing.T) {
	p := &projectpolicy.Policy{Version: projectpolicy.Version, BitbucketToken: &projectpolicy.BitbucketToken{AllowRepos: []string{"bitbucket/acme/app"}}}
	p.Profiles = map[string]projectpolicy.Profile{projectpolicy.DefaultProfileName: {JobProfile: config.JobProfile{Provider: gitprov.KindBitbucket}}}
	r := sharedBitbucketRunIn(t, sharedBitbucketJob(), p, true, nil)
	admitProjectProxyRun(t, r, "")
	err := r.startProxiedGit(context.Background())
	if err == nil {
		t.Fatal("a run the block does not serve started")
	}
	if strings.Contains(err.Error(), "--proxy") {
		t.Errorf("the halt names the proxy flag: %v", err)
	}
	if !strings.Contains(err.Error(), "fugaro update") {
		t.Errorf("the halt names no fix: %v", err)
	}
}
