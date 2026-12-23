package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// reviewKeyStage is the credentials copy stage with one more write: the
// review-signing key the sign route reads, generated where the bundle holds
// none. It runs there because the policy naming the account is published and
// the service reading the bundle is this release's. An entry the bundle holds
// is never replaced; rotating it is `creds set --generate`'s.
type reviewKeyStage struct{ *copyStage }

type reviewKey struct {
	account, name string
	store         *bundleStore
	before        bundleDoc
}

func (k *reviewKey) detail() string {
	return "generate the review-signing key for account " + safetext.Field(k.account)
}

// reviewKeyAccount is the account the sign route signs under, read the way the
// service reads it (credsvc.ReviewAccountName over the published policy).
func reviewKeyAccount(ctx context.Context, lc *localcfg.Config) (string, error) {
	shared, found, err := repoPolicyRead(ctx, lc)
	if err != nil || !found {
		return config.DefaultClaudeAccount, err
	}
	return credsvc.ReviewAccountName(shared, config.DefaultClaudeAccount), nil
}

// reviewKeyRead answers the key this run owes, nil where it owes none. The
// gates are the git copy's: the owner's own session only.
func reviewKeyRead(ctx context.Context, e *initEngine) (*reviewKey, error) {
	lc := e.lc
	if agentMarker(os.Getenv, e.r.stdinTerminal()) != "" || managedFlagRunMarker(os.Getenv) != "" || refuseHTTP2Debug(os.Getenv) != nil {
		return nil, &copySkip{reason: "the review-signing key was not checked: run " + selfCommand() + " update in your own terminal", undone: true}
	}
	if lc.CredentialsService == nil {
		return nil, nil
	}
	unread := func(err error) (*reviewKey, error) {
		return nil, &copySkip{reason: "the review-signing key was not checked: " + oneLineCLI(remoteErr(err, nil).Error()), undone: true}
	}
	store, err := openBundleStore(ctx, lc)
	if err != nil {
		return unread(err)
	}
	if err := store.check(ctx); err != nil {
		return unread(err)
	}
	if err := bundleOwnerProbe(ctx, store, lc, "generated"); err != nil {
		return nil, &copySkip{reason: fmt.Sprintf("the review-signing key was not checked: a project owner of %s must run %s update", safetext.Field(lc.GCPProject), selfCommand()), undone: true}
	}
	account, err := reviewKeyAccount(ctx, lc)
	if err != nil {
		return unread(err)
	}
	before, err := providerKeyBundleBefore(ctx, store)
	if err != nil {
		return unread(err)
	}
	_, root, err := bundleNodes(before.raw)
	if err != nil {
		return nil, err
	}
	name := config.ReviewSigningKeySecret(account)
	if _, has := bundleNodeValue(root, name); has {
		return nil, nil
	}
	return &reviewKey{account: account, name: name, store: store, before: before}, nil
}

// write adds the key as one version through the writer every bundle write uses,
// which answers a concurrent write instead of losing it.
func (k *reviewKey) write(ctx context.Context, e *initEngine) error {
	value, err := generateReviewSigningValue()
	if err != nil {
		return err
	}
	defer clear(value)
	raw, err := setBundleEntry(k.before.raw, k.name, string(value))
	if err != nil {
		return err
	}
	if _, err := credsvc.ParseBundle(raw); err != nil {
		return credsDocRefusal(k.store.id, err)
	}
	st := report.New(report.Options{}).Step("credentials-review-key")
	_, err = bundleAddVerified(ctx, e.r.cmd, st, k.store, k.before, raw, value)
	return err
}

// Check folds the key into the copy's own answer.
func (s reviewKeyStage) Check(ctx context.Context) (initflow.Status, error) {
	st, err := s.copyStage.Check(ctx)
	if err != nil {
		return st, err
	}
	k, err := reviewKeyRead(ctx, s.e)
	if skip, ok := copySkipOf(err); ok {
		// A copy that already leaves work owed has said why.
		if skip.undone && !st.Undone && st.State != initflow.Todo {
			return initflow.Status{State: initflow.Skipped, Detail: skip.reason, Undone: true}, nil
		}
		return st, nil
	}
	if err != nil || k == nil {
		return st, err
	}
	if st.State == initflow.Todo {
		st.Detail = k.detail() + "; " + st.Detail
		return st, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: k.detail()}, nil
}

func (s reviewKeyStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	pl, err := s.copyStage.Plan(ctx, env)
	if err != nil {
		return pl, err
	}
	k, err := reviewKeyRead(ctx, s.e)
	if _, ok := copySkipOf(err); ok {
		return pl, nil
	}
	if err != nil || k == nil {
		return pl, err
	}
	if pl.NothingToDo {
		return initflow.Plan{Detail: k.detail()}, nil
	}
	pl.Detail = k.detail() + "; " + pl.Detail
	return pl, nil
}

func (s reviewKeyStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	out, err := s.copyStage.Apply(ctx, env)
	if err != nil {
		return out, err
	}
	k, err := reviewKeyRead(ctx, s.e)
	if skip, ok := copySkipOf(err); ok {
		fmt.Fprintln(s.e.r.w, skip.reason)
		return out, nil
	}
	if err != nil || k == nil {
		return out, err
	}
	if err := k.write(ctx, s.e); err != nil {
		return initflow.Outcome{}, err
	}
	return withReviewKey(out, "generated the review-signing key for account "+safetext.Field(k.account)), nil
}

// withReviewKey names the generated key in the copy stage's outcome: the summary
// line is what the update screen shows, so the key goes there as well as in the detail.
func withReviewKey(out initflow.Outcome, done string) initflow.Outcome {
	if !out.Changed {
		return initflow.Outcome{Changed: true, Detail: done, Summary: done}
	}
	out.Detail = done + "; " + out.Detail
	out.Summary = strings.TrimSuffix(done+", "+out.Summary, ", ")
	return out
}
