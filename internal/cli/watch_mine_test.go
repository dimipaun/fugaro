package cli

//fugaro:labels watch

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/testutil"
)

// TestWatchNames: a person's names are the ones their daemon approves under,
// and a Google login that never answers costs a bounded wait, not the screen.
func TestWatchNames(t *testing.T) {
	testutil.IsolateGit(t)
	oldLogin, oldWait := authenticatedUser, watchLoginWait
	t.Cleanup(func() { authenticatedUser, watchLoginWait = oldLogin, oldWait })
	lc := &localcfg.Config{User: "sam@example.com"}

	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { return "sam@corp.example", nil }
	if got := watchNames(t.Context(), lc); !slices.Equal(got, []string{"sam@example.com", "sam@corp.example"}) {
		t.Fatalf("names = %v", got)
	}

	release := make(chan struct{})
	defer close(release)
	authenticatedUser = func(context.Context, *localcfg.Config) (string, error) { <-release; return "late@example.com", nil }
	watchLoginWait = 10 * time.Millisecond
	if got := watchNames(t.Context(), lc); !slices.Equal(got, []string{"sam@example.com"}) {
		t.Fatalf("names = %v, want the local one alone", got)
	}
}
