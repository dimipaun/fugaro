package cli

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// watchLoginWait is how long watch waits for the Google login's email. A var so
// a test can shorten it.
var watchLoginWait = 3 * time.Second

// localNames are the names this machine knows its person by: the one a launch
// records and the one their orchestrator's queue goes under. It is never nil.
func localNames(ctx context.Context, lc *localcfg.Config) []string {
	names := []string{}
	for _, who := range []func(context.Context) (string, error){lc.Me, func(ctx context.Context) (string, error) { return queuePerson(ctx, lc) }} {
		if me, err := who(ctx); err == nil && !slices.Contains(names, me) {
			names = append(names, me)
		}
	}
	return names
}

// watchNames are localNames and the Google login's, the other name a person
// approves work under. unread says a login that may have a name gave none in
// time, so the person's work under it is not known to be theirs.
func watchNames(ctx context.Context, lc *localcfg.Config) (names []string, unread bool) {
	names = localNames(ctx, lc)
	ctx, cancel := context.WithTimeout(ctx, watchLoginWait)
	defer cancel()
	type answer struct {
		me  string
		err error
	}
	login := make(chan answer, 1)
	ask := authenticatedUser
	go func() {
		// The lookup may outlive its context, so nothing waits on it alone.
		me, err := ask(ctx, lc)
		login <- answer{me, err}
	}()
	select {
	case a := <-login:
		if a.me != "" && !slices.Contains(names, a.me) {
			names = append(names, a.me)
		}
		// A service account, or no login at all, has no name to miss.
		return names, a.err != nil && !errors.Is(a.err, errServiceAccount) && !lc.Endpoints.NoAuth
	case <-ctx.Done():
		return names, true
	}
}
