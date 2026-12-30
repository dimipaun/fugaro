package cli

//fugaro:labels config

import (
	"slices"
	"testing"
)

func TestWorkflowGateSeesCacheWarm(t *testing.T) {
	doc := func(entries string) []byte {
		return []byte("workflows:\n  svc:\n    cache:\n" + entries)
	}
	one := func(warm string) []byte { return doc("      - { key: [go.sum], paths: [/c], warm: " + warm + " }\n") }
	for name, c := range map[string]struct {
		old, next []byte
		want      []string
	}{
		"changed": {one("a"), one("b"), []string{`workflows.svc.cache["go.sum"].warm: ["a"] -> ["b"]`}},
		"added":   {doc("      - { key: [go.sum], paths: [/c] }\n"), one("b"), []string{`workflows.svc.cache["go.sum"].warm:  -> ["b"]`}},
		"dropped": {one("a"), doc("      - { key: [go.sum], paths: [/c] }\n"), []string{`workflows.svc.cache["go.sum"].warm: ["a"] -> `}},
		"same":    {one("a"), one("a"), nil},
		"plain entry added": {
			doc("      - { key: [go.sum], paths: [/c] }\n"),
			doc("      - { key: [go.sum], paths: [/c] }\n      - { key: [x], paths: [/d] }\n"), nil,
		},
		"shared key list": {
			doc("      - { key: [k], paths: [/a], warm: s1 }\n      - { key: [k], paths: [/b], warm: s2 }\n"),
			doc("      - { key: [k], paths: [/a], warm: evil }\n      - { key: [k], paths: [/b], warm: s2 }\n"),
			[]string{`workflows.svc.cache["k"].warm: ["s1" "s2"] -> ["evil" "s2"]`},
		},
		"non-string": {doc("      - { key: [go.sum], paths: [/c] }\n"), one("123"), []string{`workflows.svc.cache["go.sum"].warm:  -> ["123"]`}},
		"reorder": {
			doc("      - { key: [k], paths: [/a], warm: s1 }\n      - { key: [k], paths: [/b], warm: s2 }\n"),
			doc("      - { key: [k], paths: [/b], warm: s2 }\n      - { key: [k], paths: [/a], warm: s1 }\n"), nil,
		},
		"comma in a key": {
			doc("      - { key: [\"a,b\"], paths: [/c], warm: x }\n"),
			doc("      - { key: [a, b], paths: [/c], warm: x }\n"),
			[]string{`workflows.svc.cache["a" "b"].warm:  -> ["x"]`, `workflows.svc.cache["a,b"].warm: ["x"] -> `},
		},
	} {
		if got := workflowExecutableChanges("svc", c.old, c.next); !slices.Equal(got, c.want) {
			t.Errorf("%s: got %q, want %q", name, got, c.want)
		}
	}
}

func TestWritersCacheIsExecutable(t *testing.T) {
	for _, k := range []string{"workflows.*.cache", "layer.templates.*.cache", "layer.templates.*.cache.*.warm"} {
		if !writersExecutableKey(k) {
			t.Errorf("%s is not executable", k)
		}
	}
	if writersExecutableKey("layer.templates.*.cache.*.paths") {
		t.Error("paths is executable")
	}
}
