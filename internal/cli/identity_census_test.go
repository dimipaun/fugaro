package cli

//fugaro:labels unplaced

// identity_census_test.go is LM18's census: the one place in this repository
// that builds a run's identity is the credentials service, and no launcher,
// runner or other command holds a signer of its own.
//
// It is a source census and not a behaviour test because that is the property
// LM18 is: the bridge a launcher of the release behind signed a run's identity
// across was removed, and what keeps it removed is that nothing outside the
// service can build a signer at all. A behavioural test would show one path
// signing locally; this one shows there is no such path, including the ones
// nobody has written yet (LM18's red step: it fails while (*cloudEnv).tokenSigner
// exists).

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// censusAllowedSigners are the trees that may name a signer: the package that
// defines one (internal/budget/token) and the credentials service, which is the
// only caller — a run's identity is the service's ticket, claimed by the run
// with its own Google ID token (LM6, LM7).
var censusAllowedSigners = []string{"internal/budget/token/", "internal/credsvc/"}

// censusSignerNames are the names that mean "this code signs a run's identity":
// the IAM signer itself, the claim-set mint built on it, the interface the
// service signs through, and the two names of the sealed object the bridge
// writes and opens (token.KeySize and token.PutObject, seal.go and object.go).
var censusSignerNames = []string{
	"token.NewIAMSigner",
	"token.IAMSigner",
	"token.MintAt",
	"token.Signer",
	"token.PutObject",
	"token.KeySize",
}

func TestNoSignerOutsideTheService(t *testing.T) {
	root := consoleBoundaryRoot(t)
	files, err := consoleBoundaryWalk(root, consoleBoundaryIgnoredDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	// A scan that silently lost the module would pass by looking at nothing:
	// this repository has hundreds of .go files and the walk found none of them
	// only if it went wrong.
	if len(files) < 100 {
		t.Fatalf("the census found %d .go files under %s, so it proves nothing about the tree", len(files), root)
	}

	var offences []string
	scanned := 0
	for _, rel := range files {
		// Tests are not the product: a fixture stubs the service's signer on
		// purpose (launch_identity_e2e_test.go's IdentitySignerFor), and what
		// this census is about is what a launch of this release can build.
		if strings.HasSuffix(rel, "_test.go") || censusAllowed(rel) {
			continue
		}
		body, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("reading %s: %v", rel, err)
		}
		scanned++
		for _, name := range censusSignerNames {
			if bytes.Contains(body, []byte(name)) {
				offences = append(offences, rel+" names "+name)
			}
		}
	}
	if scanned < 100 {
		t.Fatalf("the census read %d non-test .go files, which is too few for this module's tree", scanned)
	}
	if len(offences) > 0 {
		t.Fatalf("a run's identity is the credentials service's alone (LM18) and these files build a signer of their own:\n  %s",
			strings.Join(offences, "\n  "))
	}

	// The seal and the object it opens are deleted and not merely unreferenced:
	// a file left behind is a signer a later change reaches for again.
	for _, gone := range []string{"internal/budget/token/seal.go", "internal/budget/token/object.go"} {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("%s is still in the tree: the bridge's seal and the object it opens are removed by LM18 (the launcher signs nothing)", gone)
		}
	}
}

// censusAllowed reports whether a module-root-relative path is inside one of the
// trees that may name a signer.
func censusAllowed(rel string) bool {
	for _, prefix := range censusAllowedSigners {
		if strings.HasPrefix(rel, prefix) {
			return true
		}
	}
	return false
}
