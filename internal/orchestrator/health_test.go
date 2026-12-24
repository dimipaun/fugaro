package orchestrator_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/orchestrator"
)

func TestHealthRoundTrip(t *testing.T) {
	ctx := context.Background()
	db := rtdbClient(t, gcpfake.NewRTDB(t))
	at := time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC)
	w, err := orchestrator.NewHealthWriter(db, daemonID, clockAt(at))
	if err != nil {
		t.Fatal(err)
	}

	if _, found, err := orchestrator.ReadHealth(ctx, db, daemonID); err != nil || found {
		t.Fatalf("an unwritten node: found %v, err %v", found, err)
	}
	// An idle daemon's node must still exist.
	if err := w.WriteHealth(ctx, orchestrator.Health{}); err != nil {
		t.Fatal(err)
	}
	if _, found, err := orchestrator.ReadHealth(ctx, db, daemonID); err != nil || !found {
		t.Fatalf("an empty health node: found %v, err %v", found, err)
	}

	want := orchestrator.Health{
		LastCycle: at,
		Breakers: map[string]orchestrator.BreakerHealth{
			"github": {State: "open", Kind: "infrastructure", OpenedAt: at, RetryAt: at.Add(time.Minute), CoolOffSeconds: 60, LastError: "502 from API"},
		},
		Counts:      orchestrator.HealthCounts{Active: 12, Landing: 2, NeedsPerson: 1},
		NeedsPerson: []orchestrator.HealthItem{{ID: "12", Reason: "deadline passed", Action: "read the run"}},
		LastError:   "502 from API",
		Refused:     []orchestrator.RefusedReissues{{Item: "12", Count: 2}},
	}
	if err := w.WriteHealth(ctx, want); err != nil {
		t.Fatal(err)
	}
	got, _, err := orchestrator.ReadHealth(ctx, db, daemonID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("read back %+v, wrote %+v", got, want)
	}

	for _, dep := range []string{"github", "database"} {
		if err := w.RequestReset(ctx, dep); err != nil {
			t.Fatal(err)
		}
	}
	reset, err := orchestrator.ReadHealthReset(ctx, db, daemonID)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[string]time.Time{"github": at, "database": at}; !reflect.DeepEqual(reset.Requested, want) {
		t.Errorf("reset requests %v, want %v", reset.Requested, want)
	}
	if got, _, err := orchestrator.ReadHealth(ctx, db, daemonID); err != nil || got.LastError == "" {
		t.Errorf("a reset request touched the health node: %+v, %v", got, err)
	}
}

func TestHealthIgnoresUnknownFields(t *testing.T) {
	ctx := context.Background()
	db := rtdbClient(t, gcpfake.NewRTDB(t))
	for path, doc := range map[string]map[string]any{
		mustPath(t, orchestrator.HealthPath): {
			"later": true, "last_error": "x",
			"breakers": map[string]any{"github": map[string]any{"state": "open", "later": 1}},
		},
		mustPath(t, orchestrator.HealthResetPath): {"later": true},
	} {
		etag, _, err := db.GetETag(ctx, path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.PutIfMatch(ctx, path, etag, doc); err != nil {
			t.Fatal(err)
		}
	}
	h, found, err := orchestrator.ReadHealth(ctx, db, daemonID)
	if err != nil || !found || h.LastError != "x" || h.Breakers["github"].State != "open" {
		t.Errorf("health with unknown fields: %+v, found %v, err %v", h, found, err)
	}
	if _, err := orchestrator.ReadHealthReset(ctx, db, daemonID); err != nil {
		t.Errorf("reset with unknown fields: %v", err)
	}
}
