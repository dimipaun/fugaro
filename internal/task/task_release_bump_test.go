package task

import (
	"strings"
	"testing"
)

const bumpInput = `"publication_inputs":[{"name":"lib","version":"1.2.0-rc1","run":"20261222-090000-0001","repo":"acme/lib","pr":7}]`

func TestTaskReleaseBumpParses(t *testing.T) {
	const base = `{"version":1,"run_id":"20261222-100000-abcd","repo":"acme/app","ref":"main","task":"t","overrides":{},`
	s, err := Parse([]byte(base + bumpInput + `,"release_bump":[{"name":"lib"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ReleaseBump) != 1 || s.ReleaseBump[0].Name != "lib" {
		t.Fatalf("got %v", s.ReleaseBump)
	}
}

func TestTaskReleaseBumpRefusesBadValues(t *testing.T) {
	in := []PublicationInput{{Name: "lib", Version: "1.0", Run: "20261222-090000-0001"}}
	for name, bumps := range map[string][]ReleaseBump{
		"name":     {{Name: "Lib"}},
		"empty":    {{}},
		"repeat":   {{Name: "lib"}, {Name: "lib"}},
		"no input": {{Name: "other"}},
	} {
		s := Spec{Version: 1, RunID: "20261222-100000-abcd", Repo: "acme/app", Ref: "main", Task: "t", PublicationInputs: in, ReleaseBump: bumps}
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "release_bump") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}

func TestPublicationInputRepoPR(t *testing.T) {
	for name, c := range map[string]struct {
		repo string
		pr   int
		ok   bool
	}{
		"absent":        {"", 0, true},
		"both":          {"acme/lib", 7, true},
		"repo alone":    {"acme/lib", 0, true},
		"nested":        {"acme/group/lib", 7, true},
		"upper case":    {"Acme/lib", 7, false},
		"git suffix":    {"acme/lib.git", 7, false},
		"not a repo":    {"lib", 7, false},
		"dot segment":   {"acme/..", 7, false},
		"negative pull": {"acme/lib", -1, false},
	} {
		s := Spec{Version: 1, RunID: "20261222-100000-abcd", Repo: "acme/app", Ref: "main", Task: "t",
			PublicationInputs: []PublicationInput{{Name: "lib", Version: "1.0", Run: "20261222-090000-0001", Repo: c.repo, PR: c.pr}}}
		if err := s.Validate(); (err == nil) != c.ok || err != nil && !strings.Contains(err.Error(), "publication_inputs") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
