package cli

//fugaro:labels image

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// image_allow.go's tests: `fugaro image allow add|rm|ls`, the project's leak-scan
// allowance list (issue #5146). What the write leaves is this machine's project
// config — the file `fugaro update` then publishes as the node's
// image_scan_allow — so the assertions here are made on the file a person and
// the publisher read.

// allowFile reads the fixture's project config back as the command left it.
func allowFile(t *testing.T) *localcfg.Config {
	t.Helper()
	lc, err := localcfg.Parse([]byte(readFileString(t, os.Getenv("FUGARO_CONFIG"))))
	if err != nil {
		t.Fatalf("the config after the write: %v", err)
	}
	return lc
}

// TestImageAllowAddWritesAndRmRemoves: an allowance is written into the catalog
// the file carries, listed by `image allow ls`, and removed by the rule and
// path it was written with. The blocks the file already had survive every
// write.
func TestImageAllowAddWritesAndRmRemoves(t *testing.T) {
	catalogFixture(t)
	path := os.Getenv("FUGARO_CONFIG")

	pattern := `^home/fugaro/go/pkg/mod/gocloud\.dev@[^/]+/blob/gcsblob/gcsblob\.go$`
	out, _, err := execute(t, "image", "allow", "add", "gcp-service-account", pattern,
		"--description", "gocloud.dev's placeholder service-account JSON")
	if err != nil {
		t.Fatalf("image allow add: %v\n%s", err, out)
	}
	if !strings.Contains(out, "gcp-service-account") || !strings.Contains(out, "image_scan_allow") {
		t.Errorf("image allow add printed %q, want the allowance it wrote and the key it is published as", out)
	}
	lc := allowFile(t)
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.ScanAllow) != 1 {
		t.Fatalf("scan_allow = %+v, want the one allowance written", lc.ImageCatalog)
	}
	a := lc.ImageCatalog.ScanAllow[0]
	if a.Rule != "gcp-service-account" || a.Path != pattern || a.Entry != "" {
		t.Errorf("the allowance written is %+v, want the rule and path the operator gave", a)
	}
	// The entries the file already had survive the write: userSave marshals the
	// whole config back out, so a lost catalog is a file without its entries.
	for _, keep := range []string{"base", "tools", "image_catalog"} {
		if !strings.Contains(readFileString(t, path), keep) {
			t.Errorf("the file after the write no longer holds %q:\n%s", keep, readFileString(t, path))
		}
	}

	// A second allowance limited to an entry lands beside the first.
	if _, _, err := execute(t, "image", "allow", "add", "fugaro-netrc", `^home/fugaro/\.netrc$`, "--entry", "tools"); err != nil {
		t.Fatalf("the second image allow add: %v", err)
	}
	if got := len(allowFile(t).ImageCatalog.ScanAllow); got != 2 {
		t.Fatalf("scan_allow holds %d allowances, want the two written", got)
	}

	// ls lists both, with the entry one is limited to and a dash for the other.
	out, _, err = execute(t, "image", "allow", "ls")
	if err != nil {
		t.Fatalf("image allow ls: %v\n%s", err, out)
	}
	for _, want := range []string{"gcp-service-account", "fugaro-netrc", "tools"} {
		if !strings.Contains(out, want) {
			t.Errorf("image allow ls printed %q, want it to name %q", out, want)
		}
	}

	// rm takes the pair back, and the other allowance stays.
	if _, _, err := execute(t, "image", "allow", "rm", "gcp-service-account", pattern); err != nil {
		t.Fatalf("image allow rm: %v", err)
	}
	left := allowFile(t).ImageCatalog.ScanAllow
	if len(left) != 1 || left[0].Rule != "fugaro-netrc" {
		t.Fatalf("scan_allow = %+v, want only the fugaro-netrc allowance", left)
	}
	// Removing one the project does not have names the command that lists them.
	if _, _, err := execute(t, "image", "allow", "rm", "gcp-service-account", pattern); err == nil {
		t.Error("removing an allowance the project does not have was accepted")
	} else if !strings.Contains(err.Error(), "image allow ls") {
		t.Errorf("the refusal does not name the command that lists the allowances: %v", err)
	}
}

// TestImageAllowAddRefusesAnOverBroadPattern: the list may excuse one rule at
// one path and never turn a rule off, so a pattern that covers every path and a
// rule that names none are refused where the operator writes them, with the fix
// and with the file left exactly as it was.
func TestImageAllowAddRefusesAnOverBroadPattern(t *testing.T) {
	catalogFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)

	for _, tc := range []struct {
		name, rule, pattern, want string
	}{
		{"a bare star", "gcp-service-account", `*`, "not '*': write the path"},
		{"a double star", "gcp-service-account", `**`, "not '*': write the path"},
		{"a regexp that matches every path", "gcp-service-account", `.*`, "covers every path"},
		{"an empty pattern", "gcp-service-account", ``, "must name the path the finding is in"},
		{"no rule", "", `^home/fugaro/\.netrc$`, "must name the scan rule"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := execute(t, "image", "allow", "add", tc.rule, tc.pattern)
			if err == nil {
				t.Fatalf("%s was written: an allowance may not cover every path or name no rule", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not name the fix (%q): %v", tc.want, err)
			}
			if readFileString(t, path) != before {
				t.Errorf("a refused write changed the file:\n%s", readFileString(t, path))
			}
		})
	}

	// An allowance limited to an entry names one the catalog has.
	if _, _, err := execute(t, "image", "allow", "add", "fugaro-netrc", `^home/fugaro/\.netrc$`, "--entry", "nosuch"); err == nil {
		t.Error("an allowance naming an entry the catalog lacks was written")
	} else if !strings.Contains(err.Error(), "names no entry of this catalog") {
		t.Errorf("the refusal does not name the mistake: %v", err)
	}
}

// TestImageAllowAddRefusesADuplicate: the same rule at the same path is one
// allowance, so writing it twice is refused with the command that lists what the
// project has rather than stored beside the first.
func TestImageAllowAddRefusesADuplicate(t *testing.T) {
	catalogFixture(t)
	pattern := `^home/fugaro/\.netrc$`
	if _, _, err := execute(t, "image", "allow", "add", "fugaro-netrc", pattern); err != nil {
		t.Fatalf("the first image allow add: %v", err)
	}
	_, _, err := execute(t, "image", "allow", "add", "fugaro-netrc", pattern)
	if err == nil {
		t.Fatal("the same allowance twice was written")
	}
	if !strings.Contains(err.Error(), "already written") {
		t.Errorf("the refusal does not say the allowance is already there: %v", err)
	}
}

// TestImageAllowIsRefusedInACodingAgentsSession: the allowance widens what the
// leak scan lets through, so the write is the owner's own terminal's and a
// coding agent's session is refused it — the fence the other security-path
// writes keep — with the file left exactly as it was.
func TestImageAllowIsRefusedInACodingAgentsSession(t *testing.T) {
	catalogFixture(t)
	path := os.Getenv("FUGARO_CONFIG")
	before := readFileString(t, path)
	t.Setenv(agentMarkers[0], "1")

	for _, args := range [][]string{
		{"image", "allow", "add", "fugaro-netrc", `^home/fugaro/\.netrc$`},
		{"image", "allow", "rm", "fugaro-netrc", `^home/fugaro/\.netrc$`},
	} {
		out, _, err := execute(t, args...)
		if err == nil {
			t.Fatalf("a coding agent's session ran %v:\n%s", args, out)
		}
		if !strings.Contains(err.Error()+out, "coding agent") {
			t.Errorf("%v: the refusal does not say the session is what is refused: %v\n%s", args, err, out)
		}
		if readFileString(t, path) != before {
			t.Errorf("%v: a refused write left the file changed:\n%s", args, readFileString(t, path))
		}
	}
	// ls is a read and a session may run it.
	if _, _, err := execute(t, "image", "allow", "ls"); err != nil {
		t.Errorf("a coding agent's session was refused the read: %v", err)
	}
}

// TestImageAllowAddRefusesWithNoCatalog: an allowance is published with the
// catalog, so a machine whose config names no catalog is refused with the
// command that writes one rather than a file that would carry an allowance the
// publisher drops.
func TestImageAllowAddRefusesWithNoCatalog(t *testing.T) {
	newCloudFixture(t)
	if _, _, err := execute(t, "image", "allow", "add", "fugaro-netrc", `^home/fugaro/\.netrc$`); err == nil {
		t.Fatal("an allowance was written into a project with no catalog")
	} else if !strings.Contains(err.Error(), "fugaro image add") {
		t.Errorf("the refusal does not name the command that writes the catalog: %v", err)
	}
}

// TestImageAllowAddCarriesThePublishedCatalogIn: a machine whose config names no
// catalog writes the project's published one into the file with the allowance —
// the entries with their services read back from the node's image_services block
// (the node's entries cannot hold them, F20) and the node's own allowances — so
// the write adds to the project's catalog rather than replacing it with a file
// that holds one allowance and no entries.
func TestImageAllowAddCarriesThePublishedCatalogIn(t *testing.T) {
	f := newCloudFixture(t)
	f.budget.DB.Set(projectpolicy.PathRulesMarker(), projectpolicy.RulesVersion)
	f.budget.DB.Set(projectpolicy.PathShared(), json.RawMessage(`{"version":11,
		"image_catalog":{"entries":[{"name":"tools","tags":["node"],"source":{"kind":"image","image":"ghcr.io/acme/tools:1.2"}}]},
		"image_services":{"tools":["redis"]},
		"image_scan_allow":[{"rule":"fugaro-netrc","path":"^home/fugaro/\\.netrc$"}]}`))

	out, errOut, err := execute(t, "image", "allow", "add", "gcp-service-account", `^home/fugaro/go/pkg/mod/gocloud\.dev@[^/]+/blob/gcsblob/gcsblob\.go$`)
	if err != nil {
		t.Fatalf("image allow add: %v\n%s", err, out)
	}
	if !strings.Contains(errOut, "carried in") {
		t.Errorf("stderr = %q, want the note saying the project's catalog is carried into the file", errOut)
	}
	lc := allowFile(t)
	if lc.ImageCatalog == nil || len(lc.ImageCatalog.Entries) != 1 || len(lc.ImageCatalog.ScanAllow) != 2 {
		t.Fatalf("the written catalog = %+v, want the node's entry and both allowances", lc.ImageCatalog)
	}
	if e := lc.ImageCatalog.Entries[0]; e.Name != "tools" || len(e.Services) != 1 || e.Services[0] != "redis" {
		t.Errorf("the carried entry = %+v, want the node's entry with its image_services read back", e)
	}
}
