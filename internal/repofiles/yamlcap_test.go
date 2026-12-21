package repofiles

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
)

func TestReadRefusesAYAMLOverTheCap(t *testing.T) {
	for _, c := range []struct {
		n       int
		refused bool
	}{{config.MaxFugaroYAML, false}, {config.MaxFugaroYAML + 1, true}} {
		app := &fake.Provider{Repo: "acme/app", State: fake.State{DefaultBranch: "main",
			Files: map[string]string{YAML: strings.Repeat("a", c.n-1) + "\n"}}}
		got, _, err := Read(context.Background(), Input{Repos: []Listed{{Repo: "acme/app", Provider: "github"}}},
			opens(map[string]gitprov.Provider{"github/acme/app": app}))
		if err != nil || len(got) != 1 {
			t.Fatalf("size %d: %v, %d repos", c.n, err, len(got))
		}
		if (got[0].Unread != "") != c.refused || (c.refused && got[0].YAML != nil) {
			t.Errorf("size %d: Unread = %q, YAML %d bytes", c.n, got[0].Unread, len(got[0].YAML))
		}
	}
}
