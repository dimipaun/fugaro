package cli

//fugaro:labels watch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/testutil"
)

// The --json feed is a contract the desktop console reads (the JSON contract
// doc, §2): a ready run is in ready[], no pull request is looked up for it, and
// the key sets are pinned against a golden, so no change can add or drop a
// field by accident.
func TestWatchJSONShape(t *testing.T) {
	f := newBudgetFixture(t, "")
	seedWatch(f, "mine")
	run := runID(10*time.Minute, "ff01")
	f.writeTask(t, appSlug, run, "")
	f.writeFinishedResult(t, appSlug, run, "succeeded", "ready", 42, "https://github.com/acme/app/pull/42", 10*time.Minute)
	// The run records who launched it, so the shape golden covers the
	// launcher's key too (a launch that recorded no launcher has no
	// key, which the same field's own tests pin).
	f.writeLaunchBy(t, appSlug, run, "dana@example.com", time.Now().Add(-11*time.Minute))
	calls := testutil.FakeCommand(t, "gh", "echo MERGED\n")

	out, _, err := execute(t, "watch", "--once", "--json")
	if err != nil {
		t.Fatal(err)
	}
	// --json is the machine view and consults nothing: the feed is the runs
	// bucket's own record, so not one gh ran.
	if got, err := os.ReadFile(calls); err == nil && len(got) > 0 {
		t.Fatalf("--json ran gh: %s", got)
	}

	var a map[string]any
	if err := json.Unmarshal([]byte(out), &a); err != nil {
		t.Fatal(err)
	}
	ready, _ := a["ready"].([]any)
	if len(ready) != 1 {
		t.Fatalf("ready = %v, want the ready run in the feed", a["ready"])
	}
	first, _ := ready[0].(map[string]any)
	if first["pr_url"] != "https://github.com/acme/app/pull/42" {
		t.Fatalf("ready[0] = %v", first)
	}

	if got := keysOf(t, a); !reflect.DeepEqual(got, goldenKeys(t, "watch_json_keys.golden")) {
		t.Fatalf("watch --json top-level keys = %v", got)
	}
	if got := keysOf(t, first); !reflect.DeepEqual(got, goldenKeys(t, "watch_json_ready_keys.golden")) {
		t.Fatalf("watch --json ready[] keys = %v", got)
	}
}

// keysOf is m's keys, sorted: the shape of a document, without its values.
func keysOf(t *testing.T, m map[string]any) []string {
	t.Helper()
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// goldenKeys reads testdata/<name>, one key per line.
func goldenKeys(t *testing.T, name string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("%v (create it: one JSON key per line, sorted)", err)
	}
	return strings.Fields(string(b))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}
