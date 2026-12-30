package config

import (
	"slices"
	"strings"
	"testing"
)

// layer_commands_test.go is T2's tests (docs/command-lists/implementation-plan.md):
// the project layer's own version 2, where a template's six commands are lists
// of lines (R4). The layer has its own version and no conversion chain (F1), and
// R3's rule is judged on each file's own tree before any merge (F9).

// layerV1 is a version-1 layer: the six commands are strings, as they have been.
const layerV1 = `version: 1
project: acme
gcp_project: acme-fugaro
templates:
  svc:
    commands:
      build: make
      test: make test
`

// layerV2 is layerV1 at version 2: build is a one-item list and test a two-item
// list, so the join is R1's.
const layerV2 = `version: 2
project: acme
gcp_project: acme-fugaro
templates:
  svc:
    commands:
      build: [make]
      test:
        - make test
        - make vet
`

// TestLayerV1CommandsUnchanged: a version-1 layer reads exactly as it always
// did — one string per command, Items reading it as its one item, and the
// joined text verbatim (R4, F8).
func TestLayerV1CommandsUnchanged(t *testing.T) {
	l := mustLayer(t, layerV1)
	c := l.Templates["svc"].Commands
	if c.Build != "make" || c.Test != "make test" {
		t.Errorf("commands = %+v, want the strings the layer wrote", c)
	}
	if got := c.Items("test"); !slices.Equal(got, []string{"make test"}) {
		t.Errorf("Items(test) = %q, want the string as its one item", got)
	}
}

// TestLayerV2CommandLists: a version-2 layer is accepted and its command lists
// join as R1 says — a one-item list is its item verbatim, a longer list each
// item on its own line as eval '<item>' with the return check between them — so
// every reader below the decoder is unchanged (R4, R1).
func TestLayerV2CommandLists(t *testing.T) {
	l := mustLayer(t, layerV2)
	c := l.Templates["svc"].Commands
	if c.Build != "make" {
		t.Errorf("build = %q, want the one-item list's item verbatim", c.Build)
	}
	want := "eval 'make test'\n__fugaro_rc=$?; [ \"$__fugaro_rc\" -eq 0 ] || exit \"$__fugaro_rc\"\neval 'make vet'"
	if c.Test != want {
		t.Errorf("test = %q,\nwant %q", c.Test, want)
	}
	if got := c.Items("test"); !slices.Equal(got, []string{"make test", "make vet"}) {
		t.Errorf("Items(test) = %q, want the two items", got)
	}
}

// TestLayerV2StringRefused: a version-2 layer refuses a string in a template's
// six command keys, naming the list to write (R3), on the layer's own tree.
func TestLayerV2StringRefused(t *testing.T) {
	got := layerProblems(t, `version: 2
project: acme
gcp_project: acme-fugaro
templates:
  svc:
    commands:
      build: make
      test: make test
`)
	for _, want := range []string{"templates.svc.commands.build", "must be a list of lines", "write build: [make]"} {
		if !strings.Contains(got, want) {
			t.Errorf("problems %q, want one containing %q", got, want)
		}
	}
}

// TestLayerV1ListNamesVersion2 is R3's rule the other way: a version-1 layer
// refuses a list in a template's six command keys, naming the version that reads
// it.
func TestLayerV1ListNamesVersion2(t *testing.T) {
	got := layerProblems(t, `version: 1
project: acme
gcp_project: acme-fugaro
templates:
  svc:
    commands:
      build: [make]
`)
	if !strings.Contains(got, "templates.svc.commands.build") || !strings.Contains(got, "write version: 2") {
		t.Errorf("problems %q, want the list refused naming version 2", got)
	}
}

// TestLayerV2WorkflowListReplacesTemplateList: a workflow's own command list
// replaces the template's, key by key, as it does at version 1 (resolve.go's
// overlay), while a command the workflow leaves out keeps the template's.
func TestLayerV2WorkflowListReplacesTemplateList(t *testing.T) {
	l := mustLayer(t, layerV2)
	repo := `version: 2
project: acme
gcp_project: acme-fugaro
git: { provider: github }
workflows:
  server:
    template: svc
    commands:
      test: [make integration]
`
	cfg, res, ps := Resolve([]byte(repo), l)
	if len(ps) > 0 {
		t.Fatalf("the file does not resolve over the layer: %v", ps)
	}
	c := cfg.Workflows["server"].Commands
	if c.Test != "make integration" {
		t.Errorf("test = %q, want the workflow's own list to replace the template's", c.Test)
	}
	if c.Build != "make" {
		t.Errorf("build = %q, want the template's command the workflow does not set", c.Build)
	}
	if got := res.SourceOf("workflows.server.commands.test"); got != SourceRepo {
		t.Errorf("SourceOf(test) = %q, want %q", got, SourceRepo)
	}
	if got := res.SourceOf("workflows.server.commands.build"); got != SourceTemplate("svc") {
		t.Errorf("SourceOf(build) = %q, want %q", got, SourceTemplate("svc"))
	}
}
