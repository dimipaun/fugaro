package cli

//fugaro:labels update

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// seedProxyBundle stores one version of the credentials service's bundle
// document, as `fugaro creds set` writes it: a nil doc is the container with
// no version at all.
func seedProxyBundle(t *testing.T, sm *gcpfake.Secrets, doc []byte) {
	t.Helper()
	sm.Seed(credsvc.BundleSecretID(initProjectName), map[string]string{gcp.LabelManaged: gcp.ManagedValue}, doc)
	sm.AllowAccess()
}

func proxyKeyEntry(t *testing.T, path string) config.ProjectSecret {
	t.Helper()
	lc, err := localcfg.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return lc.ProjectSecrets[config.BitbucketSecret]
}

// TestUpdateRemovesProxyKey: update takes the retired key out of the local
// config with one line, keeps the entry's list, and a repeat writes nothing.
func TestUpdateRemovesProxyKey(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	r.appendConfig(t, "project_secrets:\n  "+config.BitbucketSecret+": { allow_data_to: [acme/other], proxy: true }\n")
	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	out := &syncBuf{}
	e.r.w = out
	e.removeProxyKey()

	if got := readFileString(t, r.cfg); strings.Contains(got, "proxy") {
		t.Errorf("the key is still in the local config:\n%s", got)
	}
	entry := proxyKeyEntry(t, r.cfg)
	if len(entry.AllowDataTo) != 1 || entry.AllowDataTo[0] != "acme/other" {
		t.Errorf("allow_data_to = %v, want the list kept", entry.AllowDataTo)
	}
	if n := strings.Count(out.String(), "\n"); n != 1 || !strings.Contains(out.String(), "project_secrets.bitbucket-token.proxy") {
		t.Errorf("want one line naming the key, got:\n%s", out.String())
	}
	if e.lc.ProjectSecrets[config.BitbucketSecret].ProxyStated() {
		t.Error("the run's own config still holds the key")
	}

	before := readFileString(t, r.cfg)
	again := rigEngine(t, r, &initOptions{door: updateDoor.name})
	out2 := &syncBuf{}
	again.r.w = out2
	again.removeProxyKey()
	if readFileString(t, r.cfg) != before || out2.String() != "" {
		t.Errorf("a repeat changed or said something: %q", out2.String())
	}
}

// TestUpdateRemovesProxyFalse: a hand-written hold is removed too (D3905), and
// the setup door leaves the key alone.
func TestUpdateRemovesProxyFalse(t *testing.T) {
	noAgentSession(t)
	r := updateRig(t)
	r.appendConfig(t, "project_secrets:\n  "+config.BitbucketSecret+": { proxy: false }\n")
	setup := rigEngine(t, r, &initOptions{door: "setup"})
	setup.r.w = &syncBuf{}
	setup.removeProxyKey()
	if !proxyKeyEntry(t, r.cfg).ProxyStated() {
		t.Fatal("the setup door removed the key")
	}

	e := rigEngine(t, r, &initOptions{door: updateDoor.name})
	e.r.w = &syncBuf{}
	e.removeProxyKey()
	if proxyKeyEntry(t, r.cfg).ProxyStated() {
		t.Errorf("proxy: false is still in the local config:\n%s", readFileString(t, r.cfg))
	}
}

// TestUpdateRemovesProxyKeyAndSettles: updates over an installation whose
// config still carries the key: after the first, none reports bitbucket_token
// or moves the Bitbucket block, and the third writes no node.
func TestUpdateRemovesProxyKeyAndSettles(t *testing.T) {
	r := newConvergeRig(t, currentNode())
	r.appendConfig(t, "project_secrets:\n  "+config.BitbucketSecret+": { allow_data_to: [acme/other], proxy: false }\n")
	registerInstallation(t, r.initRig)
	cfg := configPathFor(t)

	convergeOn(t, r, nil)
	if strings.Contains(readFileString(t, cfg), "proxy:") {
		t.Errorf("the first update left the key:\n%s", readFileString(t, cfg))
	}
	if p := convergeNode(t, r); p.BitbucketToken == nil || !p.BitbucketToken.Proxy {
		t.Errorf("the node's bitbucket_token = %+v, want the derived block with proxy true", p.BitbucketToken)
	}

	node := func() string {
		b, err := json.Marshal(r.db.Value(projectpolicy.PathShared()))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	// The profiles and workflow images the first run's installation stage wrote
	// reach the node one run later (TestUpdateStopsRepublishingMode), so the
	// block is compared after the second update and the whole node after the third.
	block := func() string { return fmt.Sprint(convergeNode(t, r).BitbucketToken) }
	blockBefore := block()
	currentRelease(t)
	fakeTerminal(t)
	for i := 2; i <= 3; i++ {
		before := node()
		out, errOut, err := executeStdin(t, "aurora\n", "update")
		if err != nil {
			t.Fatalf("update %d failed (exit %d):\n%s\n%s", i, ExitCode(err), out, errOut)
		}
		if strings.Contains(out+errOut, "bitbucket_token") {
			t.Errorf("update %d still reports bitbucket_token:\n%s%s", i, out, errOut)
		}
		if got := block(); got != blockBefore {
			t.Errorf("update %d moved bitbucket_token: %s, was %s", i, got, blockBefore)
		}
		if after := node(); i == 3 && after != before {
			t.Errorf("update 3 wrote the node:\ngot  %s\nwant %s", after, before)
		}
	}
}
