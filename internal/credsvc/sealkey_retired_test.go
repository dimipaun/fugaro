package credsvc

// This package held the seal-key release wire, and BR23 retires it with the
// carrier it served (R21). The tree's one constructor of a seal key is the Cloud
// Run channel's (`internal/budget/token`'s NewKey), which stays until the
// launcher plan's LM18; every constructor this file names went with the release.

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// retiredReleaseNames are the identifiers BR23 deletes: the block's key fact,
// the public key's parser, the wrapped blob's environment variable, and the two
// file names. They are matched as text, never as Go fields, because the
// acceptance's point is that no constructor in the tree names one of them any
// more: the words `seal` and `key` are not on this list, and the two places
// that name the retired key as text — the block writer (BR16's) and this task's
// own reader — spell `seal_key` with an underscore and match none of the five.
var retiredReleaseNames = []string{
	"BatchSealKey",
	"ParseSealKeyPublicKey",
	"FUGARO_BUDGET_TOKEN_WRAPPED",
	"sealkey_wire",
	"wrap_contract",
}

// TestNoConstructorNamesTheSealKey: no non-test Go file in the module names one
// of the retired identifiers. It is the acceptance's own rule ("the deletion is
// refused for a name still referenced") carried as a test, so a later change
// that reaches for the retired release fails here rather than at a build that
// passes with a name nothing answers.
func TestNoConstructorNamesTheSealKey(t *testing.T) {
	root := filepath.Join("..", "..")
	var offenders []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		name := d.Name()
		if d.IsDir() {
			switch name {
			case ".git", "node_modules", "vendor", "testdata":
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			return nil
		}
		body, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, want := range retiredReleaseNames {
			if strings.Contains(string(body), want) {
				offenders = append(offenders, path+": "+want)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walking the module: %v", err)
	}
	for _, o := range offenders {
		t.Errorf("a Go file still names a retired identifier: %s", o)
	}
}
