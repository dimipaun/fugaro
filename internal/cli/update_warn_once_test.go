package cli

//fugaro:labels update

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// TestUpdateWarnsOnce: three plans saying one text draw one line.
func TestUpdateWarnsOnce(t *testing.T) {
	var out bytes.Buffer
	r := &initRun{w: &out}
	for range 3 {
		r.warn("a repeated text")
	}
	r.warn("another text")
	if n := strings.Count(out.String(), "a repeated text"); n != 1 {
		t.Fatalf("the repeated text printed %d times, want 1:\n%s", n, out.String())
	}
	if !strings.Contains(out.String(), "another text") {
		t.Fatalf("a different text was dropped:\n%s", out.String())
	}
	if r.warnRepeats["a repeated text"] != 3 {
		t.Fatalf("count = %d, want 3", r.warnRepeats["a repeated text"])
	}
}

// TestRepeatedWarningStaysInJSON: the screen dedups, the result does not.
func TestRepeatedWarningStaysInJSON(t *testing.T) {
	r := &initRun{w: &bytes.Buffer{}}
	r.warn("same")
	r.warn("same")
	b, err := json.Marshal(r.res)
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(b), `"same"`); n != 2 {
		t.Fatalf("warnings carry %d copies, want 2: %s", n, b)
	}
}

// TestRetiredCopyWarningsSayNoActionNeeded: a warning of the retire and
// profile-key steps ends in what to do or in "no action needed".
func TestRetiredCopyWarningsSayNoActionNeeded(t *testing.T) {
	for _, m := range []string{localJobShapeKeysWarn, jobShapeKeysWarn, jobShapeKeysWriteWarn, forgeDefaultKeptLine} {
		if !strings.Contains(m, "no action needed") && !strings.Contains(m, "a later update retries") {
			t.Errorf("%q says neither what to do nor \"no action needed\"", m)
		}
	}
}

// TestWarnIsSafeFromManyGoroutines: the catalog rebuild warns from one
// goroutine per entry.
func TestWarnIsSafeFromManyGoroutines(t *testing.T) {
	var out bytes.Buffer
	r := &initRun{w: &out}
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r.warn("shared text")
			r.warn(fmt.Sprintf("own text %d", i))
		}()
	}
	wg.Wait()
	if len(r.res.Warnings) != 16 || r.warnRepeats["shared text"] != 8 {
		t.Fatalf("warnings = %d, shared count = %d; want 16 and 8", len(r.res.Warnings), r.warnRepeats["shared text"])
	}
	if n := strings.Count(out.String(), "shared text"); n != 1 {
		t.Fatalf("shared text printed %d times, want 1", n)
	}
}
