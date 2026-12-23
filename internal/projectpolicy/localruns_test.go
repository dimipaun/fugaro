package projectpolicy

import (
	"encoding/json"
	"fmt"
	"testing"
)

func localRunsNode(t *testing.T, block string) *Policy {
	t.Helper()
	p, _, err := Decode(fmt.Appendf(nil, `{"version":%d%s}`, Version, block))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLocalRunsDefaultOff(t *testing.T) {
	var none *Policy
	for _, p := range []*Policy{none, localRunsNode(t, ""), localRunsNode(t, `,"local_runs":{}`),
		localRunsNode(t, `,"local_runs":{"repos":{"github%2Facme%2Fapp":"all"}}`)} {
		if got := p.LocalRunsFor("github/acme/app"); got != LocalRunsOff {
			t.Errorf("mode = %q, want off", got)
		}
	}
	if _, _, err := Decode(fmt.Appendf(nil, `{"version":%d,"local_runs":{"mode":"yes"}}`, Version)); err == nil {
		t.Error("a mode this release does not know was accepted")
	}
	raw := fmt.Appendf(nil, `{"version":%d,"local_runs":{"mode":"all","later":1}}`, Version)
	if _, _, err := Decode(raw); err != nil {
		t.Errorf("a reader refused a member it does not know: %v", err)
	}
	if _, _, err := DecodeStrict(raw); err == nil {
		t.Error("a writer accepted a member it does not know")
	}
}

func TestLocalRunsRepoKeyRefused(t *testing.T) {
	for _, key := range []string{"github/Acme/App", "acme/app", "github/acme/app.git"} {
		raw := fmt.Appendf(nil, `{"version":%d,"local_runs":{"mode":"all","repos":{%q:"off"}}}`, Version, escKey(key))
		if _, _, err := Decode(raw); err == nil {
			t.Errorf("the key %s was accepted", key)
		}
	}
}

func TestLocalRunsRepoOnlyTightens(t *testing.T) {
	const repo = "github/acme/app"
	for _, c := range []struct{ project, own, want LocalRunsMode }{
		{LocalRunsAll, LocalRunsNoSecrets, LocalRunsNoSecrets},
		{LocalRunsAll, LocalRunsOff, LocalRunsOff},
		{LocalRunsNoSecrets, LocalRunsAll, LocalRunsNoSecrets},
		{LocalRunsOff, LocalRunsAll, LocalRunsOff},
	} {
		block, err := json.Marshal(LocalRuns{Mode: c.project, Repos: LocalRunsRepos{repo: c.own}})
		if err != nil {
			t.Fatal(err)
		}
		raw := fmt.Appendf(nil, `{"version":%d,"local_runs":%s}`, Version, block)
		p, _, err := DecodeStrict(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if got := p.LocalRunsFor(repo); got != c.want {
			t.Errorf("project %s, repository %s: mode = %s, want %s", c.project, c.own, got, c.want)
		}
		if got := p.LocalRunsFor("github/acme/other"); got != c.project {
			t.Errorf("another repository: mode = %s, want %s", got, c.project)
		}
	}
}
