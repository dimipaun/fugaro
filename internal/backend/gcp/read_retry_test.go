package gcp

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/api/googleapi"

	"github.com/dimipaun/fugaro/internal/gcpfake"
)

// refusing answers the first n requests with status, by default the 429 the
// Cloud Run Admin API gives past its per-minute read quota, and passes the rest
// on.
type refusing struct {
	n      int32
	status int
	seen   atomic.Int32
	header string
	next   http.RoundTripper
}

func (r *refusing) RoundTrip(req *http.Request) (*http.Response, error) {
	if r.seen.Add(1) <= r.n {
		h := http.Header{"Content-Type": {"application/json"}}
		if r.header != "" {
			h.Set("Retry-After", r.header)
		}
		status := cmp.Or(r.status, http.StatusTooManyRequests)
		return &http.Response{StatusCode: status, Status: http.StatusText(status), Header: h, Request: req,
			Body: http.NoBody}, nil
	}
	return r.next.RoundTrip(req)
}

func backendThrough(t *testing.T, rt *refusing) *Backend {
	t.Helper()
	fr := gcpfake.NewRun(t)
	fr.Project, fr.Region = "proj-1234", "us-east5"
	rt.next = http.DefaultTransport
	b, err := New(context.Background(), Options{GCPProject: "proj-1234", Region: "us-east5", HTTPClient: &http.Client{Transport: rt},
		Endpoints: Endpoints{Run: fr.URL + "/", Logging: fr.URL + "/", NoAuth: true}})
	if err != nil {
		t.Fatal(err)
	}
	b.o.Endpoints.NoAuth = false // the real waits, which recordSleeps takes
	return b
}

func recordSleeps(t *testing.T) *[]time.Duration {
	t.Helper()
	var slept []time.Duration
	old := sleepFor
	sleepFor = func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil }
	t.Cleanup(func() { sleepFor = old })
	return &slept
}

// A read refused for quota is repeated after a wait, and the caller sees the
// answer: a launch that gave up on the first 429 sent the person back to launch
// again by hand, which is the load that refused it.
//
// Mutation caught: returning the first 429.
func TestAReadRefusedForQuotaIsRepeated(t *testing.T) {
	slept := recordSleeps(t)
	rt := &refusing{n: 2}
	b := backendThrough(t, rt)
	if _, err := b.LongestTaskTimeout(context.Background()); err != nil {
		t.Fatalf("LongestTaskTimeout after two refusals: %v", err)
	}
	if got := rt.seen.Load(); got != 3 {
		t.Fatalf("requests = %d, want 3 (two refused, one answered)", got)
	}
	if len(*slept) != 2 || (*slept)[0] < readBackoff[0] || (*slept)[1] < readBackoff[1] {
		t.Fatalf("waits = %v, want growing waits of at least %v", *slept, readBackoff[:2])
	}
}

// A read that stays refused ends with the refusal after a bounded number of
// tries, so a command never waits without end on a quota.
func TestAReadRefusedForQuotaGivesUpAfterTheBackoff(t *testing.T) {
	recordSleeps(t)
	rt := &refusing{n: 1000}
	b := backendThrough(t, rt)
	if _, err := b.LongestTaskTimeout(context.Background()); err == nil {
		t.Fatal("a read refused every time succeeded")
	}
	if got, want := int(rt.seen.Load()), len(readBackoff)+1; got != want {
		t.Fatalf("requests = %d, want %d", got, want)
	}
}

// Retry-After longer than the backoff is honoured up to the cap, and a longer
// one is not: the answer is the error, not a silent minute.
func TestRetryAfterIsHonouredUpToTheCap(t *testing.T) {
	slept := recordSleeps(t)
	b := backendThrough(t, &refusing{n: 1, header: "20"})
	if _, err := b.LongestTaskTimeout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] != 20*time.Second {
		t.Fatalf("waits = %v, want [20s]", *slept)
	}
	slept = recordSleeps(t)
	b = backendThrough(t, &refusing{n: 1, header: "600"})
	if _, err := b.LongestTaskTimeout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(*slept) != 1 || (*slept)[0] > readBackoff[0]+time.Second {
		t.Fatalf("waits = %v, want the backoff, not the 600s the header asked for", *slept)
	}
}

// A brief Google failure is repeated on the shorter waits, and a Retry-After
// past them is not waited out.
func TestAReadThatMeetsABriefGoogleErrorIsRepeated(t *testing.T) {
	for _, status := range []int{500, 502, 503, 504} {
		slept := recordSleeps(t)
		rt := &refusing{n: int32(len(briefBackoff)), status: status, header: "20"}
		if _, err := backendThrough(t, rt).LongestTaskTimeout(t.Context()); err != nil {
			t.Fatalf("HTTP %d: %v", status, err)
		}
		if len(*slept) != len(briefBackoff) {
			t.Fatalf("HTTP %d: waits = %v, want %d", status, *slept, len(briefBackoff))
		}
		for i, d := range *slept {
			if d < briefBackoff[i] || d > briefBackoff[i]+time.Second {
				t.Errorf("HTTP %d: wait %d = %v, want about %v", status, i, d, briefBackoff[i])
			}
		}
	}
}

func TestAReadRefusedForGoodIsNotRepeated(t *testing.T) {
	for _, status := range []int{400, 401, 403, 404} {
		slept := recordSleeps(t)
		rt := &refusing{n: 1000, status: status}
		if _, err := backendThrough(t, rt).LongestTaskTimeout(t.Context()); err == nil || rt.seen.Load() != 1 || len(*slept) != 0 {
			t.Errorf("HTTP %d: err = %v after %d requests and waits %v, want one request", status, err, rt.seen.Load(), *slept)
		}
	}
}

func TestALaunchOrCancelIsNotRepeated(t *testing.T) {
	slept := recordSleeps(t)
	rt := &refusing{n: 1000, status: 503}
	b := backendThrough(t, rt)
	if _, err := b.Launch(t.Context(), launchSpec()); err == nil || rt.seen.Load() != 1 {
		t.Errorf("Launch: err = %v after %d requests, want one", err, rt.seen.Load())
	}
	rt.seen.Store(0)
	err := b.Cancel(t.Context(), "projects/proj-1234/locations/us-east5/jobs/"+webJob+"/executions/"+webJob+"-x")
	if err == nil || rt.seen.Load() != 1 || len(*slept) != 0 {
		t.Errorf("Cancel: err = %v after %d requests and waits %v, want one", err, rt.seen.Load(), *slept)
	}
}

func TestAReadKeepsTheAnswerADeadlineWouldHide(t *testing.T) {
	slept := recordSleeps(t)
	ctx, cancel := context.WithTimeout(t.Context(), 900*time.Millisecond)
	defer cancel()
	_, err := backendThrough(t, &refusing{n: 1000, status: 503}).LongestTaskTimeout(ctx)
	var ge *googleapi.Error
	if !errors.As(err, &ge) || ge.Code != 503 || len(*slept) != 0 {
		t.Fatalf("err = %v after waits %v, want the 503 at once", err, *slept)
	}
}
