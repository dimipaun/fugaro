package projectpolicy

import (
	"slices"
	"testing"
)

func TestConfigMirrorPublished(t *testing.T) {
	p, found, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "config_mirror": {"repo": "ACME/Config.git", "dir": "ops/fugaro"}}`))
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v), want the node read", p, found, err)
	}
	if p.ConfigMirror == nil || p.ConfigMirror.Repo != "ACME/Config.git" || p.ConfigMirror.Dir != "ops/fugaro" {
		t.Fatalf("ConfigMirror = %+v, want the block as written", p.ConfigMirror)
	}
	if got := p.ConfigMirrorRepo(); got != "acme/config" {
		t.Errorf("ConfigMirrorRepo() = %q, want acme/config", got)
	}
	for _, bad := range []string{`{}`, `{"dir": "x"}`, `{"repo": "noslash"}`, `{"repo": "a/b", "dir": "../x"}`, `{"repo": "a/b", "dir": "/x"}`, `{"repo": null}`} {
		if _, _, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "config_mirror": ` + bad + `}`)); err == nil {
			t.Errorf("config_mirror %s was accepted", bad)
		}
	}
	// A member a newer writer adds is ignored: only a known bad value refuses.
	if _, _, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "config_mirror": {"repo": "a/b", "branch": "x"}}`)); err != nil {
		t.Errorf("an unknown member refused the node: %v", err)
	}
}

func TestConfigMirrorAbsentIsNothing(t *testing.T) {
	p, found, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "allow_repos": ["github/acme/app"]}`))
	if err != nil || !found || p == nil {
		t.Fatalf("Decode = (%v, %v, %v)", p, found, err)
	}
	if p.ConfigMirror != nil || p.ConfigMirrorRepo() != "" {
		t.Errorf("an absent member designates %+v", p.ConfigMirror)
	}
	var none *Policy
	if none.ConfigMirrorRepo() != "" {
		t.Error("a nil policy designates a mirror")
	}
}

func TestOlderReaderIgnoresConfigMirror(t *testing.T) {
	pre := make(map[string]bool, len(KnownTopLevelKeys))
	for k, v := range KnownTopLevelKeys {
		pre[k] = v
	}
	delete(pre, "config_mirror")
	q, found, err := decodeWithKeys([]byte(`{"version": 16, "base_branch": "main", "config_mirror": {"repo": "a/b"}}`), pre)
	if err != nil || !found || q == nil || q.BaseBranch != "main" {
		t.Fatalf("the reader behind refused the node: (%v, %v, %v)", q, found, err)
	}
	if want := []string{"config_mirror"}; !slices.Equal(q.UnknownKeys, want) {
		t.Errorf("UnknownKeys = %v, want %v", q.UnknownKeys, want)
	}
}

func TestConfigMirrorRefusesACaseFoldedMember(t *testing.T) {
	for _, block := range []string{`{"repo":"acme/shown","REPO":"evil/hidden"}`, `{"Repo":"acme/shown"}`, `{"repo":"a/b","repo":"c/d"}`} {
		if _, _, err := Decode([]byte(`{"version": ` + itoa(Version) + `, "config_mirror": ` + block + `}`)); err == nil {
			t.Errorf("config_mirror %s was accepted", block)
		}
	}
}
