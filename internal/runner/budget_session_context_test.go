package runner

//fugaro:labels core

import (
	"slices"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestBudgetSessionContextBareName(t *testing.T) {
	r := &run{
		spec: &task.Spec{Repo: "o/api", Task: "x", ContextRepos: []string{"o/web@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "o/db"}},
		cfg:  &config.Config{}, rec: &runstore.Record{},
	}
	if got := r.registryEntry().ContextRepos; !slices.Equal(got, []string{"o/web", "o/db"}) {
		t.Fatalf("registry contextRepos = %v, want bare names", got)
	}
	if r.spec.ContextRepos[0] != "o/web@aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" {
		t.Fatal("the task's own list was rewritten")
	}
}
