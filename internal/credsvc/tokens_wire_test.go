package credsvc

import (
	"context"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/bbtokens"
	"github.com/dimipaun/fugaro/internal/creds"
)

func write401(t *testing.T, st *fakeTokenStatuses, now, verified time.Time) creds.TokenStatus {
	t.Helper()
	st.plant("ci", creds.TokenStatus{VerifiedAt: verified})
	w := tokenStatuses{store: st, now: func() time.Time { return now }}
	if err := w.Write(context.Background(), "ci", bbtokens.Status{State: bbtokens.StateBroken}); err != nil {
		t.Fatal(err)
	}
	got, _ := st.status(t, "ci")
	return got
}

func TestBitbucket401WithinTheCacheWindowOfAVerifyDoesNotMark(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for _, verified := range []time.Time{now.Add(-BundleCacheTTL + time.Second), now.Add(time.Hour)} {
		if got := write401(t, newFakeTokenStatuses(), now, verified); got.State != "" {
			t.Errorf("verified %v: state %q, want unmarked", verified, got.State)
		}
	}
}

func TestBitbucket401AfterTheCacheWindowMarks(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	for _, verified := range []time.Time{{}, now.Add(-BundleCacheTTL)} {
		if got := write401(t, newFakeTokenStatuses(), now, verified); got.State != creds.StateBroken {
			t.Errorf("verified %v: state %q, want broken", verified, got.State)
		}
	}
}

func TestBitbucket401RacingACredsSetDoesNotMark(t *testing.T) {
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	st := newFakeTokenStatuses()
	w := tokenStatuses{store: st, now: func() time.Time { return now }}
	if _, err := w.Read(context.Background(), "ci"); err != nil {
		t.Fatal(err)
	}
	st.plant("ci", creds.TokenStatus{VerifiedAt: now}) // creds set lands after the snapshot
	if err := w.Write(context.Background(), "ci", bbtokens.Status{State: bbtokens.StateBroken}); err != nil {
		t.Fatal(err)
	}
	if got, _ := st.status(t, "ci"); got.State != "" {
		t.Errorf("state %q, want unmarked", got.State)
	}
}
