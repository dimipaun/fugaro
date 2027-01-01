package localcfg

import (
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func joinedFile(t *testing.T, g func(string) string, name string) string {
	t.Helper()
	return filepath.Join(g("XDG_CONFIG_HOME"), "fugaro", "state", "joined-projects", name)
}

func join(t *testing.T, g func(string) string, name, gcp string) {
	t.Helper()
	if err := SaveJoined(g, name, gcp); err != nil {
		t.Fatal(err)
	}
}

func TestJoinedRoundTrips(t *testing.T) {
	g := sharedEnv(t)
	if j, _, err := ReadJoined(g); err != nil || len(j) != 0 {
		t.Fatalf("nothing joined: %v, %v", j, err)
	}
	join(t, g, "acme", "acme-fugaro")
	join(t, g, "acme", "acme-fugaro")
	if j, _, err := ReadJoined(g); err != nil || !maps.Equal(j, map[string]string{"acme": "acme-fugaro"}) {
		t.Fatalf("%v, %v", j, err)
	}
	p := joinedFile(t, g, "acme")
	if b, err := os.ReadFile(p); err != nil || string(b) != "acme-fugaro\n" {
		t.Fatalf("%q, %v", b, err)
	}
	for path, want := range map[string]os.FileMode{p: 0o600, filepath.Dir(p): 0o700} {
		if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
			t.Errorf("%s: %v, %v, want %v", path, fi.Mode(), err, want)
		}
	}
}

func TestSaveJoinedRefusesAnotherGCPProject(t *testing.T) {
	t.Run("joined", func(t *testing.T) {
		g := sharedEnv(t)
		join(t, g, "acme", "acme-fugaro")
		p := joinedFile(t, g, "acme")
		if err := SaveJoined(g, "acme", "other-fugaro"); err == nil || !strings.Contains(err.Error(), p) {
			t.Fatalf("err = %v, want %s in it", err, p)
		}
		if b, _ := os.ReadFile(p); string(b) != "acme-fugaro\n" {
			t.Fatalf("the join now says %q", b)
		}
	})
	t.Run("set up here", func(t *testing.T) {
		g := sharedEnv(t, "acme")
		if err := SaveJoined(g, "acme", "other-fugaro"); err == nil || !strings.Contains(err.Error(), mustPath(t, g, "acme")) {
			t.Fatalf("err = %v", err)
		}
		if j, _, err := ReadJoined(g); err != nil || len(j) != 0 {
			t.Fatalf("a refused join was saved: %v, %v", j, err)
		}
	})
}

func TestSaveJoinedRefusesABadNameOrID(t *testing.T) {
	g := sharedEnv(t)
	for name, gcp := range map[string]string{"../acme": "acme-fugaro", "acme": "Not An ID"} {
		if err := SaveJoined(g, name, gcp); err == nil {
			t.Errorf("joined %q as %q", name, gcp)
		}
	}
}

func TestJoinedReadsOnlyWhatItCanTrust(t *testing.T) {
	g := sharedEnv(t)
	join(t, g, "acme", "acme-fugaro")
	writeFile(t, joinedFile(t, g, ".DS_Store"), "x")
	if j, _, err := ReadJoined(g); err != nil || len(j) != 1 {
		t.Fatalf("%v, %v", j, err)
	}
	p := joinedFile(t, g, "zeta")
	writeFile(t, p, "")
	j, bad, err := ReadJoined(g)
	if err != nil || len(j) != 1 || bad["zeta"] == nil || !strings.Contains(bad["zeta"].Error(), p) {
		t.Fatalf("%v, %v, %v, want %s in zeta's error", j, bad, err, p)
	}
}

func TestKnownProjectsCountsANameOnce(t *testing.T) {
	g := sharedEnv(t, "acme", "beta")
	join(t, g, "acme", "acme-fugaro")
	join(t, g, "zeta", "zeta-fugaro")
	if names, err := KnownProjects(g); err != nil || !slices.Equal(names, []string{"acme", "beta", "zeta"}) {
		t.Fatalf("%v, %v", names, err)
	}
	if names, err := Projects(g); err != nil || !slices.Equal(names, []string{"acme", "beta"}) {
		t.Fatalf("Projects counts a join: %v, %v", names, err)
	}
}

func TestWriteDefaultProjectTakesAJoinedProject(t *testing.T) {
	g := sharedEnv(t)
	join(t, g, "acme", "acme-fugaro")
	if err := WriteDefaultProject(g, "acme"); err != nil {
		t.Fatal(err)
	}
	if d, err := ReadDefaultProject(g); d != "acme" || err != nil {
		t.Fatalf("%q, %v", d, err)
	}
}

func TestForgetProjectDropsTheJoin(t *testing.T) {
	g := sharedEnv(t)
	env := func(k string) string {
		if k == "XDG_CACHE_HOME" {
			return filepath.Join(g("XDG_CONFIG_HOME"), "cache")
		}
		return g(k)
	}
	join(t, env, "acme", "acme-fugaro")
	join(t, env, "zeta", "zeta-fugaro")
	if err := ForgetProject(env, "acme"); err != nil {
		t.Fatal(err)
	}
	if j, _, err := ReadJoined(env); err != nil || !maps.Equal(j, map[string]string{"zeta": "zeta-fugaro"}) {
		t.Fatalf("%v, %v", j, err)
	}
}

func TestSelectJoined(t *testing.T) {
	acme := &Checkout{Project: "acme"}
	evil := &Checkout{Project: "acme", GCPProject: "evil-proj"}
	for name, tc := range map[string]struct {
		local   []string
		def     string
		agent   bool
		in      SelectInput
		offline bool // no Shared

		want     string   // the project selected
		fetched  bool     // from its shared config, else its local one
		refusal  []string // what the refusal says
		projects []string // the refusal's Projects
	}{
		"only":                      {want: "acme", fetched: true},
		"only, agent":               {agent: true, want: "acme", fetched: true},
		"--project":                 {in: SelectInput{Project: "acme"}, want: "acme", fetched: true},
		"FUGARO_PROJECT":            {in: SelectInput{EnvProject: "acme"}, want: "acme", fetched: true},
		"checkout":                  {in: SelectInput{Checkout: acme}, want: "acme", fetched: true},
		"checkout, another GCP":     {in: SelectInput{Checkout: evil, GCPProject: "evil-proj"}, refusal: []string{"acme was joined as acme-fugaro, not evil-proj: use acme-fugaro, or remove", "joined-projects/acme"}},
		"--gcp-project, another":    {in: SelectInput{GCPProject: "evil-proj"}, refusal: []string{"acme was joined as acme-fugaro, not evil-proj: use acme-fugaro, or remove"}},
		"default is local":          {local: []string{"beta"}, def: "beta", want: "beta"},
		"default is joined":         {local: []string{"beta"}, def: "acme", want: "acme", fetched: true},
		"default is joined, agent":  {local: []string{"beta"}, def: "acme", agent: true, refusal: []string{"acme, beta"}, projects: []string{"acme", "beta"}},
		"default joined, offline":   {local: []string{"beta"}, def: "acme", offline: true, refusal: []string{"project acme is joined here, not set up"}, projects: []string{"acme", "beta"}},
		"checkout, offline":         {in: SelectInput{Checkout: acme}, offline: true, refusal: []string{"project acme is joined here, not set up"}, projects: []string{"acme"}},
		"several, no default":       {local: []string{"beta"}, refusal: []string{"acme, beta"}, projects: []string{"acme", "beta"}},
		"local config wins":         {local: []string{"acme"}, want: "acme"},
		"creating ignores the join": {in: SelectInput{Creating: true}},
	} {
		t.Run(name, func(t *testing.T) {
			base := sharedEnv(t, tc.local...)
			join(t, base, "acme", "acme-fugaro")
			if tc.def != "" {
				if err := WriteDefaultProject(base, tc.def); err != nil {
					t.Fatal(err)
				}
			}
			st := &sharedStub{}
			in := tc.in
			in.Getenv = func(k string) string {
				if tc.agent && k == "CLAUDECODE" {
					return "1"
				}
				return base(k)
			}
			if !tc.offline {
				in.Shared = st.hook
			}
			sel, c, err := Select(in)
			if tc.fetched != (st.calls == 1) || st.calls > 1 {
				t.Errorf("fetched %d times (%s)", st.calls, st.gcp)
			}
			if tc.refusal != nil {
				se, ok := err.(*SelectError)
				if !ok || c != nil {
					t.Fatalf("%+v, %v (%T), want a refusal", sel, err, err)
				}
				for _, want := range tc.refusal {
					if !strings.Contains(se.Msg, want) {
						t.Errorf("refusal lacks %q: %s", want, se.Msg)
					}
				}
				if !slices.Equal(se.Projects, tc.projects) {
					t.Errorf("Projects = %v, want %v", se.Projects, tc.projects)
				}
				return
			}
			if err != nil || sel.Name != tc.want || (c != nil) != (tc.want != "") {
				t.Fatalf("%+v, %v, %v", sel, c, err)
			}
			if tc.fetched && (sel.From != "shared config" || sel.Path != "" || st.name != "acme" || st.gcp != "acme-fugaro") {
				t.Errorf("%+v from %+v", sel, st)
			}
			if tc.want != "" && !tc.fetched && sel.Path == "" {
				t.Errorf("%+v, want the local config", sel)
			}
		})
	}
}

// A $FUGARO_CONFIG file is the project's local config only while it agrees with
// the join. The saved default is no row: $FUGARO_CONFIG is selected before it.
func TestSelectJoinedAgainstFugaroConfig(t *testing.T) {
	for name, in := range map[string]SelectInput{
		"--project":      {Project: "acme"},
		"checkout":       {Checkout: &Checkout{Project: "acme"}},
		"FUGARO_PROJECT": {EnvProject: "acme"},
	} {
		for _, gcp := range []string{"acme-fugaro", "evil-proj"} {
			t.Run(name+" "+gcp, func(t *testing.T) {
				in.Getenv = sharedEnv(t)
				join(t, in.Getenv, "acme", "acme-fugaro")
				in.EnvConfig = filepath.Join(t.TempDir(), "x.yaml")
				writeFile(t, in.EnvConfig, projectYAML("acme", gcp))
				st := &sharedStub{}
				in.Shared = st.hook
				sel, c, err := Select(in)
				if st.calls != 0 {
					t.Errorf("fetched %d times", st.calls)
				}
				if gcp == "acme-fugaro" {
					if err != nil || c == nil || sel.Path != in.EnvConfig {
						t.Fatalf("%+v, %v, %v", sel, c, err)
					}
					return
				}
				want := "acme is joined as acme-fugaro, but FUGARO_CONFIG says evil-proj: unset it, or remove " + joinedFile(t, in.Getenv, "acme")
				if err == nil || err.Error() != want || c != nil {
					t.Fatalf("%+v, %v, want %s", sel, err, want)
				}
			})
		}
	}
}
