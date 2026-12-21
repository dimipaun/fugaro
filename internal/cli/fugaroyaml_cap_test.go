package cli

//fugaro:labels core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestFugaroYAMLCapReaders(t *testing.T) {
	for _, c := range []struct {
		n    int
		want error
	}{{config.MaxFugaroYAML, nil}, {config.MaxFugaroYAML + 1, config.ErrFugaroYAMLTooLarge}} {
		body := strings.Repeat("a", c.n-1) + "\n"
		dir := t.TempDir()
		testutil.IsolateGit(t)
		testutil.Git(t, dir, "init", "-q")
		if err := os.WriteFile(filepath.Join(dir, "fugaro.yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		testutil.Git(t, dir, "add", "fugaro.yaml")
		testutil.Git(t, dir, "commit", "-q", "-m", "y")
		testutil.Git(t, dir, "update-ref", "refs/remotes/origin/main", "HEAD")
		if _, err := readFugaroYAML(filepath.Join(dir, "fugaro.yaml")); !errors.Is(err, c.want) {
			t.Errorf("size %d, file read: %v", c.n, err)
		}
		if _, err := checkoutFugaroYAMLAtRef(context.Background(), dir, "main"); !errors.Is(err, c.want) {
			t.Errorf("size %d, ref read: %v", c.n, err)
		}
	}
}

func TestDefaultBranchParseAndBaseBranchCap(t *testing.T) {
	for _, c := range []struct {
		n       int
		refused bool
	}{{config.MaxFugaroYAML, false}, {config.MaxFugaroYAML + 1, true}} {
		dir := repoCheckout(t, "https://github.com/acme/web.git", strings.Repeat("a", c.n-1)+"\n")
		db := defaultBranchParse(context.Background(), dir)
		got := len(db.problems) == 1 && db.problems[0].Message == config.ErrFugaroYAMLTooLarge.Error()
		if got != c.refused || !db.read || (c.refused && db.data != nil) {
			t.Errorf("size %d: refused=%v read=%v data=%d problems=%v", c.n, got, db.read, len(db.data), db.problems)
		}
		if has, ok := baseBranchFugaroYAML(context.Background(), dir, "main"); !has || !ok {
			t.Errorf("size %d: baseBranchFugaroYAML = %v, %v", c.n, has, ok)
		}
	}
}
