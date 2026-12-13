package config

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestRetiredKeysAreRejectedWithTheFix is X2's red step
// (docs/model-credentials-routing/implementation-plan.md): release 2 rejects
// every retired key with the fix. A repository's file that writes one is refused
// on the default branch (ResolveDefaultBranch) and read as ignored on any other
// ref (Resolve drops it and names it); a project layer that writes one is
// refused too, since a layer is the project's own and has no branch; and the fix
// a person reads is the row's own sentence, naming what replaced the key and the
// `fugaro update` that migrates it. No `fugaro.yaml` version bump (D3072).
func TestRetiredKeysAreRejectedWithTheFix(t *testing.T) {
	if len(RetiredKeys) == 0 {
		t.Fatal("this test reads nothing")
	}
	layer := mustLayer(t, testLayer)
	for _, rk := range RetiredKeys {
		row, ok := scopeRow(rk.Key)
		if !ok {
			t.Fatalf("%s is no Scopes row", rk.Key)
		}
		switch rk.In {
		case InRepo:
			doc := retiredRepoDoc(t, rk.Key)
			// The default branch refuses it, with the fix.
			_, _, ps := ResolveDefaultBranch(doc, layer)
			if len(ps) == 0 {
				t.Errorf("%s: a default branch's file that writes it resolved, want the refusal", rk.Key)
				continue
			}
			if !RefusesRetiredKeys(ps) {
				t.Errorf("%s: the refusal carries no retired key problem: %v", rk.Key, ps)
			}
			if !namesRetiredRefusal(ps, rk.Key) {
				t.Errorf("%s: the refusal does not name the key: %v", rk.Key, ps)
			}
			for _, p := range ps {
				if p.Code != CodeRetiredRefused {
					continue
				}
				if !strings.Contains(p.Message, "fugaro update") {
					t.Errorf("%s: the refusal does not name the fix: %q", rk.Key, p.Message)
				}
				if p.Message != row.RetiredWhy {
					t.Errorf("%s: the refusal reads %q, want the row's own sentence", rk.Key, p.Message)
				}
			}
			// Any other ref reads it as ignored: no problem, the key dropped,
			// and the resolution names it.
			_, res, ps := Resolve(doc, layer)
			if len(ps) > 0 {
				t.Errorf("%s: an older ref's file that writes it is refused: %v", rk.Key, ps)
				continue
			}
			if !namedInNotes(res.Retired, rk.Key) {
				t.Errorf("%s: the resolution does not name the key it dropped: %+v", rk.Key, res.Retired)
			}
		case InProject:
			doc := retiredLayerDoc(t, rk.Key)
			_, ps := ParseProjectLayer(doc, LayerAnchor{Project: "acme", GCPProject: "acme-fugaro"})
			if len(ps) == 0 {
				t.Errorf("%s: a project layer that writes it parsed, want the refusal", rk.Key)
				continue
			}
			if !namesRetiredRefusalIn(ps, "defaults."+rk.Key) {
				t.Errorf("%s: the refusal does not name the key: %v", rk.Key, ps)
			}
			for _, p := range ps {
				if !strings.Contains(p.Message, "fugaro update") {
					t.Errorf("%s: the refusal does not name the fix: %q", rk.Key, p.Message)
				}
			}
		default:
			t.Errorf("%s is retired in %v, which this test does not know", rk.Key, rk.In)
		}
	}
	// The version this release writes is 2 (T1, docs/command-lists): the
	// retired keys are refused on the same release that adds v2, and v1 still
	// reads (F8), so nothing here moved with the bump.
	if CurrentVersion != 2 {
		t.Errorf("CurrentVersion = %d, want 2: release 2 adds the version that makes a command a list of lines", CurrentVersion)
	}
}

// retiredRepoDoc is a valid repository file that writes key and nothing else of
// the retired ones.
func retiredRepoDoc(t *testing.T, key string) []byte {
	t.Helper()
	m := nested(key, retiredValue(key))
	// A grade's access sits beside its model, and the model is a lifted key:
	// the file as written must still be valid, so the model is written too and
	// the default branch earns the lifted refusal for it as well as the retired
	// refusal for the access.
	if strings.HasPrefix(key, "model_grades.") {
		g := strings.Split(key, ".")[1]
		m["model_grades"].(map[string]any)[g].(map[string]any)["model"] = "claude-opus-5-5"
	}
	m["version"] = 1
	m["project"] = "acme"
	m["gcp_project"] = "acme-fugaro"
	m["git"] = map[string]any{"provider": "github"}
	m["workflows"] = map[string]any{"server": map[string]any{"commands": map[string]any{"build": "make", "test": "make test"}}}
	out, err := yaml.Marshal(m)
	if err != nil {
		t.Fatalf("marshalling a file that writes %s: %v", key, err)
	}
	return out
}

// retiredLayerDoc is a valid project layer that writes defaults.<key>.
func retiredLayerDoc(t *testing.T, key string) []byte {
	t.Helper()
	m := map[string]any{
		"version":     1,
		"project":     "acme",
		"gcp_project": "acme-fugaro",
		"defaults":    nested(key, "our-key"),
	}
	out, err := yaml.Marshal(m)
	if err != nil {
		t.Fatalf("marshalling a layer that writes %s: %v", key, err)
	}
	return out
}

// retiredValue is a valid value for the retired key, so the file as written
// passes the checks the drop leaves behind and only the retired refusal is
// judged.
func retiredValue(key string) string {
	switch key {
	case "agent.auth":
		return "api-key"
	case "agent.oauth_token":
		return "bmb"
	}
	return "our-key"
}

// nested is the key's path built as a mapping, its leaf set to v.
func nested(key string, v any) map[string]any {
	parts := strings.Split(key, ".")
	var out any = v
	for i := len(parts) - 1; i >= 0; i-- {
		out = map[string]any{parts[i]: out}
	}
	return out.(map[string]any)
}

func namesRetiredRefusal(ps []Problem, key string) bool {
	for _, p := range ps {
		if p.Code == CodeRetiredRefused && strings.Contains(p.Path, key) {
			return true
		}
	}
	return false
}

func namesRetiredRefusalIn(ps []Problem, path string) bool {
	for _, p := range ps {
		if p.Path == path {
			return true
		}
	}
	return false
}

func namedInNotes(notes []RetiredKeyNote, key string) bool {
	for _, n := range notes {
		if n.Path == key {
			return true
		}
	}
	return false
}

// TestResolveKeepingRetiredDropsTheKeyAndNamesIt: the runner's reader is the one
// that does not refuse a file's retired keys — the migration moves them — and it
// names each. The auth is the exception the field's deletion makes (RA20): even
// this arm drops it before its strict decode, and the migration reads the old
// value from the document's own bytes (RetiredAuthOf, D3761).
func TestResolveKeepingRetiredDropsTheKeyAndNamesIt(t *testing.T) {
	data := []byte("version: 1\nproject: aurora\ngit: { provider: github }\nagent: { auth: api-key }\nworkflows:\n  app: { commands: { build: sh build.sh, test: sh test.sh } }\n")
	if got := RetiredAuthOf(data); got != "api-key" {
		t.Fatalf("RetiredAuthOf = %q, want the file's own value", got)
	}
	kept, res, ps := ResolveKeepingRetired(data, nil)
	if len(ps) > 0 || kept == nil || len(res.Retired) != 1 || !namedInNotes(res.Retired, "agent.auth") {
		t.Fatalf("kept: retired %v, problems %v", res.Retired, ps)
	}
	if _, res, ps = Resolve(data, nil); len(ps) > 0 || len(res.Retired) != 1 {
		t.Fatalf("dropped: retired %v, problems %v", res.Retired, ps)
	}
}
