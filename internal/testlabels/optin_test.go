package testlabels

import (
	"strings"
	"testing"
)

const (
	// optinMap and optinRoot are the committed map and the checkout it describes.
	optinMap  = "../../docs/test-labels/map.json"
	optinRoot = "../.."
	// optinGlob is every test file of the repository. The //fugaro:labels
	// directive is about test files, so a change to one anywhere is a change
	// this check must run for, and the glob is the reach the read map records
	// for this package — it reaches internal/cli's tests without importing it.
	optinGlob = "**/*_test.go"
)

// TestOptedInPackagesAreLabelled is the CLAUDE.md rule enforced: in a package
// the map opted in, every test file carries a directive, so a change that adds
// an unlabelled one fails here rather than at a later run.
func TestOptedInPackagesAreLabelled(t *testing.T) {
	m, err := LoadMap(optinMap)
	if err != nil {
		t.Fatalf("the committed map does not load: %v", err)
	}
	findings, err := Check(optinRoot, m)
	if err != nil {
		t.Fatalf("check %s: %v", optinRoot, err)
	}
	if len(findings) != 0 {
		t.Fatalf("the tree disagrees with the map:\n\t%s", strings.Join(findings, "\n\t"))
	}
	// The glob is the reach and not decoration: it has to cover this package's
	// own test files, or a change to one would not run the check it just added.
	if !matchPath(optinGlob, "internal/testlabels/optin_test.go") {
		t.Fatalf("%s does not cover internal/testlabels/optin_test.go", optinGlob)
	}
}
