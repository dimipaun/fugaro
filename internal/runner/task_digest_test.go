package runner_test

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// The task is read after the identity is claimed on one path and before it on
// the other, and a rewritten task runs on neither.
func TestTaskDigestHoldsTheRunToItsTask(t *testing.T) {
	for name, tc := range map[string]struct {
		digest func(stored []byte) string
		held   bool
		halts  bool
	}{
		"its own task":                {digest: task.Digest},
		"its own task, claimed early": {digest: task.Digest, held: true},
		"not stated":                  {digest: func([]byte) string { return "" }},
		"rewritten":                   {digest: func([]byte) string { return task.Digest([]byte("as launched")) }, halts: true},
		"rewritten, claimed early":    {digest: func([]byte) string { return task.Digest([]byte("as launched")) }, held: true, halts: true},
	} {
		t.Run(name, func(t *testing.T) {
			b := newCascade(t, cascadeConfig(t), &cascadeService{})
			// Bytes no encoder of ours writes: the digest is of what is stored.
			raw, err := b.store.ReadFile(context.Background(), "task.json")
			if err != nil {
				t.Fatal(err)
			}
			raw = append(raw, "\n \n"...)
			if err := b.store.PutFile(context.Background(), "task.json", raw, "application/json"); err != nil {
				t.Fatal(err)
			}
			c := claimedClaims("app")
			c.TaskDigest = tc.digest(raw)
			custom, err := mintClaimed(t, b, c, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			answerClaim(t, b, func(int, http.Header, []byte) anthropicfake.Reply { return claimAnswer(t, custom) })
			claimed(t, b)
			if tc.held {
				b.deps.ClaimedToken = custom
			}
			rec, err := b.run(t, implement("feature"), review("ship", 0))
			if err != nil || rec == nil {
				t.Fatalf("rec = %+v, err = %v", rec, err)
			}
			if !tc.halts {
				if rec.Status != runstore.StatusSucceeded {
					t.Fatalf("the run ended %s: %s %+v", rec.Status, rec.Reason, rec.Halt)
				}
				return
			}
			if rec.Status != runstore.StatusHalted || rec.Halt == nil || !strings.Contains(rec.Halt.Detail, "task.json") || len(rec.Halt.Detail) > 140 {
				t.Fatalf("a rewritten task ran, or its halt does not name it: %s %+v", rec.Status, rec.Halt)
			}
		})
	}
}
