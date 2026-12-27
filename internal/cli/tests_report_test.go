package cli

//fugaro:labels runs

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/testreg"
)

func TestTestsReport(t *testing.T) {
	digestCheckout(t)
	f := newCloudFixture(t)
	ctx := context.Background()
	bucket, err := blobx.Open(ctx, f.bucket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bucket.Close() })
	store := testreg.BucketStore{Bucket: bucket, Slug: appSlug}
	id := time.Now().UTC().Add(-time.Hour).Format("20060102-150405") + "-abcd"
	res := testreg.RunResult{
		Run:         id,
		Selection:   &testreg.Selection{Loop: []testreg.Pick{{Path: "a_test.go"}}, Total: 3},
		Loop:        testreg.Split{Caught: []string{"a_test.go"}},
		Misses:      []testreg.Miss{{Test: "p.TestSeeded", File: "m_test.go", From: "a", To: "b"}},
		FullCIError: "full CI was not read: no token",
	}
	if err := store.Record(ctx, res); err != nil {
		t.Fatal(err)
	}
	// One run outside --since, and one whose record does not decode.
	old := res
	old.Run = time.Now().UTC().Add(-10*24*time.Hour).Format("20060102-150405") + "-abcd"
	if err := store.Record(ctx, old); err != nil {
		t.Fatal(err)
	}
	bad := time.Now().UTC().Add(-2*time.Hour).Format("20060102-150405") + "-abcd"
	if err := bucket.Put(ctx, "runs/"+appSlug+"/"+bad+"/tests.json", []byte(`{"at":"yesterday"}`), "application/json"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Fold(ctx, func(reg *testreg.Registry) {
		reg.Files = map[string]testreg.Entry{"slow_test.go": {Durations: []float64{9}, Flaky: 1, Runs: 4}}
	}); err != nil {
		t.Fatal(err)
	}

	out, errOut, err := execute(t, "tests", "report", "--json")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	if !strings.Contains(errOut, "1 unreadable test records left out, first: reading ") {
		t.Errorf("warning: %s", errOut)
	}
	var doc testsReportDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if doc.Version != 1 || doc.Runs != 1 || doc.Unreadable != 1 || doc.RegistryUnreadable || doc.Caught != 1 || doc.Missed != 1 || *doc.CatchRate != 0.5 || doc.Slowest[0].Path != "slow_test.go" ||
		!doc.NoFullCI || doc.FullCIUnread != 1 || doc.FullCIError != "full CI was not read: no token" {
		t.Errorf("document: %s", out)
	}
	out, errOut, err = execute(t, "tests", "report")
	if err != nil {
		t.Fatalf("%v (%s)", err, errOut)
	}
	for _, want := range []string{"catch rate 50%", "p.TestSeeded", "1 of 4  slow_test.go", "1, 0 of 3",
		"no full CI run in the registry", "full CI not fully read by 1 run, last: full CI was not read: no token"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in:\n%s", want, out)
		}
	}
}

func TestLastRunesKeepsTheCause(t *testing.T) {
	long := "full CI was not fully read: " + strings.Repeat("x", 200) + ": HTTP 403"
	got := lastRunes(long, 90)
	if !strings.HasSuffix(got, ": HTTP 403") || !strings.HasPrefix(got, "…") || len([]rune(got)) != 90 {
		t.Errorf("lastRunes = %q", got)
	}
	if got := lastRunes("no token", 90); got != "no token" {
		t.Errorf("a short reason changed: %q", got)
	}
}
