package projectpolicy

import (
	"reflect"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

func bbInventory() map[string]RepoAccount {
	return map[string]RepoAccount{
		"Workspace-A/repo-a": {Provider: "bitbucket"},
		"workspace-a/api-x":  {Provider: "bitbucket"},
		"workspace-b/repo-b": {Provider: "bitbucket"},
		"acme/app":           {Provider: "github"},
	}
}

func bbSecrets(allow []string, proxy *bool) map[string]config.ProjectSecret {
	return map[string]config.ProjectSecret{config.BitbucketSecret: {AllowDataTo: allow, Proxy: proxy}}
}

func TestEveryBitbucketRepoAdmitted(t *testing.T) {
	want := []string{"bitbucket/workspace-a/api-x", "bitbucket/workspace-a/repo-a", "bitbucket/workspace-b/repo-b"}
	for name, secrets := range map[string]map[string]config.ProjectSecret{
		"no entry":   nil,
		"absent":     bbSecrets(nil, nil),
		"bare star":  bbSecrets([]string{"*"}, nil),
		"star/star":  bbSecrets([]string{"*/*"}, nil),
		"star among": bbSecrets([]string{"workspace-a/*", "*"}, nil),
	} {
		b, err := DeriveBitbucketTokenFor(bbInventory(), secrets)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if b == nil || !b.Proxy || !reflect.DeepEqual(b.AllowRepos, want) {
			t.Errorf("%s: got %+v, want proxy and %v", name, b, want)
		}
	}
	if b, err := DeriveBitbucketTokenFor(map[string]RepoAccount{"acme/app": {Provider: "github"}}, nil); err != nil || b != nil {
		t.Errorf("no Bitbucket repository: got %+v, %v, want no block", b, err)
	}
}

func TestBitbucketWrittenEmptyListAdmitsNobody(t *testing.T) {
	b, err := DeriveBitbucketTokenFor(bbInventory(), bbSecrets([]string{}, nil))
	if err != nil || b != nil {
		t.Errorf("got %+v, %v, want no block for a written empty list", b, err)
	}
}

func TestProxyFalseStillPublishesTrue(t *testing.T) {
	off := false
	for _, proxy := range []*bool{nil, &off} {
		b, err := DeriveBitbucketTokenFor(bbInventory(), bbSecrets(nil, proxy))
		if err != nil || b == nil || !b.Proxy {
			t.Errorf("proxy %v: got %+v, %v, want proxy true", proxy, b, err)
		}
	}
}

func TestBitbucketAllowListNarrows(t *testing.T) {
	b, err := DeriveBitbucketTokenFor(bbInventory(), bbSecrets([]string{"workspace-a/*"}, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bitbucket/workspace-a/*"}
	if !b.Proxy || !reflect.DeepEqual(b.AllowRepos, want) {
		t.Errorf("got %+v, want proxy and %v", b, want)
	}
	if _, err := DeriveBitbucketTokenFor(bbInventory(), bbSecrets([]string{"*/acme"}, nil)); err == nil {
		t.Error("a wildcard owner in a written list is still refused")
	}
}
