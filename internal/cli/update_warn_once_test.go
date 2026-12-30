package cli

//fugaro:labels update

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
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

// A warning about a Google outage is followed, once a run, by the line that
// says the login is fine.
func TestWarningOnAGoogleOutageSaysTheLoginIsFine(t *testing.T) {
	const line = "Google's service is unavailable and your login is fine: run fugaro update again in a few minutes"
	for name, c := range map[string]struct {
		err  error
		want int
	}{
		"an API":                {&googleapi.Error{Code: 503, Message: "backend"}, 1},
		"an API with no answer": {&googleapi.Error{Code: 502, Body: "<html>"}, 1},
		"the budget database":   {&rtdb.Error{Op: "GET", Path: "budget/503", Status: 500, Msg: "x"}, 1},
		"a quota":               {&googleapi.Error{Code: 429, Message: "quota"}, 0},
		"a refusal":             {&rtdb.Error{Op: "GET", Path: "budget/503", Status: 403, Msg: "x"}, 0},
		"no network":            {&rtdb.Error{Op: "GET", Path: "budget", Msg: "dial tcp"}, 0},
	} {
		for _, repo := range []bool{false, true} {
			var out bytes.Buffer
			r := &initRun{w: &out, o: &initOptions{door: updateDoor.name}}
			for _, what := range []string{"acme/app", "acme/lib"} {
				msg := fmt.Sprintf("%s was not read (%s)", what, safetext.FieldErr(fmt.Errorf("reading it: %w", c.err)))
				if repo {
					r.warnRepo(what, msg)
				} else {
					r.warn(msg)
				}
			}
			if n := strings.Count(out.String(), line); n != c.want || len(r.res.Warnings) != 2+c.want {
				t.Errorf("%s: said %d times, warnings %q, want %d", name, n, r.res.Warnings, c.want)
			}
		}
	}
}

// Doctor and the account commands read through a run with no options.
func TestWarningOnAnOutageNeedsNoOptions(t *testing.T) {
	r := &initRun{w: &bytes.Buffer{}}
	r.warn((&googleapi.Error{Code: 503, Message: "backend"}).Error())
	if len(r.res.Warnings) != 1 {
		t.Errorf("warnings %q, want the one", r.res.Warnings)
	}
}
