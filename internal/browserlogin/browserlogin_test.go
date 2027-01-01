package browserlogin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func readCode(q url.Values) (string, error) { return q.Get("code"), nil }

func get(t *testing.T, raw string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(body)
}

func TestServeIgnoresAWrongStateAndTakesTheRightOne(t *testing.T) {
	ln, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	base := "http://" + ln.Addr().String() + "/done?code="
	if !strings.HasPrefix(base, "http://127.0.0.1:") {
		t.Fatalf("listening at %s", base)
	}
	cb := Serve(t.Context(), ln, "/done", "right", "the page", readCode)
	get(t, base+"a&state=wrong")
	get(t, base+"b")
	resp, body := get(t, base+"c&state=right")
	if body != "the page" || resp.Header.Get("Referrer-Policy") != "no-referrer" || resp.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("answered %q with %v", body, resp.Header)
	}
	if resp.Request.URL.Path != closingPath || resp.Request.URL.RawQuery != "" {
		t.Errorf("the browser ended at %s, and its history keeps that", resp.Request.URL)
	}
	cb.Close()
	if v, err := cb.Wait(time.Minute); v != "c" || err != nil {
		t.Errorf("Wait = %q, %v", v, err)
	}
}

func TestWaitEnds(t *testing.T) {
	ln, err := Listen()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cb := Serve(ctx, ln, "/done", "s", "", readCode)
	if _, err := cb.Wait(time.Millisecond); !errors.Is(err, ErrNoAnswer) {
		t.Errorf("an unanswered wait: %v", err)
	}
	cancel()
	defer cb.Close()
	if _, err := cb.Wait(time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled wait: %v", err)
	}
}

// Released together, thousands of times: a check followed by a close would close
// twice and panic.
func TestTheCallbackRecordsOneAnswerOfMany(t *testing.T) {
	for round := range 2000 {
		cb := newCallback()
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				<-start
				cb.finish(fmt.Sprintf("code-%d", i), nil)
			})
		}
		close(start)
		wg.Wait()
		if v, err := cb.Wait(time.Minute); err != nil || v == "" {
			t.Fatalf("round %d: %q, %v", round, v, err)
		}
	}
}
