package gitops

//fugaro:labels core

import (
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/testutil"
)

func TestShowFugaroYAMLCap(t *testing.T) {
	repo, _ := setup(t)
	for _, c := range []struct {
		n    int
		want error
	}{{config.MaxFugaroYAML, nil}, {config.MaxFugaroYAML + 1, config.ErrFugaroYAMLTooLarge}} {
		testutil.WriteFiles(t, repo.Dir, map[string]string{"fugaro.yaml": strings.Repeat("a", c.n-1) + "\n"})
		testutil.Git(t, repo.Dir, "add", "fugaro.yaml")
		testutil.Git(t, repo.Dir, "commit", "--quiet", "-m", "yaml")
		data, err := repo.ShowFugaroYAML(ctx, "HEAD")
		if !errors.Is(err, c.want) || (c.want == nil && len(data) != c.n) {
			t.Fatalf("size %d: len %d, err %v", c.n, len(data), err)
		}
	}
}
