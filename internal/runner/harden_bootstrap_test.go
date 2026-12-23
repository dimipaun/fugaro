package runner_test

//fugaro:labels core

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/gitops"
)

// A driver the runner would drop, there before the first stage, ends the run
// as a config error naming the key.
func TestRunRefusesAForeignMergeDriverAtBootstrap(t *testing.T) {
	refusesAtBootstrap(t, "merge.m.driver")
}

func TestRunRefusesAForeignFilterAtBootstrap(t *testing.T) {
	refusesAtBootstrap(t, "filter.f.clean")
}

// refusesAtBootstrap has the warm step, the last thing before the first stage,
// set key in the checkout.
func refusesAtBootstrap(t *testing.T, key string) {
	t.Helper()
	f := newWarmFixture(t, warmYAML(t, "git config "+key+" true"))
	t.Cleanup(gitops.Harden())
	staged := false
	_, err := f.h.run(t, func(*testing.T, context.Context, agent.Request) (agent.Result, error) {
		staged = true
		return agent.Result{}, errors.New("no stage should run")
	})
	if staged {
		t.Error("an agent stage ran")
	}
	if err == nil || !strings.Contains(err.Error(), key) {
		t.Fatalf("err = %v, want a refusal naming %s", err, key)
	}
	rec, err := f.h.store.ReadRecord(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if rec.FailureClass != failure.ConfigInvalid {
		t.Errorf("class = %s, reason %q, want %s", rec.FailureClass, rec.Reason, failure.ConfigInvalid)
	}
}
