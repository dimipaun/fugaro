package cli

import (
	"context"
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
// approves work under. A login that does not answer in time is left out.
func watchNames(ctx context.Context, lc *localcfg.Config) []string {
	names := localNames(ctx, lc)
	ctx, cancel := context.WithTimeout(ctx, watchLoginWait)
	defer cancel()
	login := make(chan string, 1)
	ask := authenticatedUser
	go func() {
		// The lookup may outlive its context, so nothing waits on it alone.
		me, _ := ask(ctx, lc)
		login <- me
	}()
	select {
	case me := <-login:
		if me != "" && !slices.Contains(names, me) {
			names = append(names, me)
		}
	case <-ctx.Done():
	}
	return names
}
