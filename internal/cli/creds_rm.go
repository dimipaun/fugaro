package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// `fugaro creds rm` removes a Bitbucket token: the bundle entry first, through
// the bundle's one writer (bundleAddVerified), then the local record and the
// state node that point at it. The entry goes first because a record with no
// entry serves nothing, while an entry whose record went first would still be
// read by the workflow-secrets reader's fallback. A retry after a failed record
// or state write finds the entry gone and finishes the rest.
//
// Model credentials are out of scope: a running cascade re-reads them per call.

func newCredsRmCmd() *cobra.Command {
	var o cloudOptions
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove a Bitbucket token from the credentials service's bundle secret (the owner)",
		Long: `Remove one Bitbucket token: ` + config.BitbucketSecret + ` or ` + config.BitbucketTokenPrefix + `<name>.

The bundle entry goes first, in one verified write that disables the version it
replaced; then the token's bitbucket_tokens record in this machine's project
config and its node in the project's credential state.

Refused, with nothing removed, when the removal would leave a Bitbucket
repository with no covering token (one this config lists, or one the published
allow_repos names). A Secret Manager copy that fugaro update would copy back
into the bundle is disabled first, never destroyed. A token marked broken still
counts as covering. A wildcard in the published allow_repos cannot be listed,
so it is named instead.

It reads no value and asks nothing. It is refused from a coding agent's session
and from a run's process. Run fugaro update afterwards to publish the change.`,
		Args: func(_ *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				return userErr("creds rm needs the token's NAME: %s or %s<name>", config.BitbucketSecret, config.BitbucketTokenPrefix)
			case len(args) > 1:
				return userErr("creds rm takes one NAME. Nothing was removed")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			return credsRm(cmd, o, args[0])
		},
	}
	addCloudFlags(cmd, &o)
	return cmd
}

func credsRm(cmd *cobra.Command, o cloudOptions, name string) error {
	ctx := cmd.Context()
	if err := credsOwnerOnly(os.Getenv, "removed"); err != nil {
		return err
	}
	account, typed := config.BitbucketTokenAccount(name)
	if !typed && name != config.BitbucketSecret {
		// The name is not echoed: a value pasted here must not be printed.
		return userErr("creds rm removes only %s or %s<name>; a Claude account leaves with %s accounts rm. Nothing was removed",
			config.BitbucketSecret, config.BitbucketTokenPrefix, selfCommand())
	}
	sel, lc, err := selectProject(ctx, o)
	if err != nil {
		return err
	}
	btState, err := bitbucketWriters(ctx, sel, lc)
	if err != nil {
		return err
	}
	store, err := openBundleStore(ctx, lc)
	if err != nil {
		return err
	}
	if err := store.check(ctx); err != nil {
		return remoteErr(err, nil)
	}
	var before bundleDoc
	switch before, err = store.access(ctx, "latest"); {
	case errors.Is(err, errNoBundleVersion):
	case errors.Is(err, errBundleDisabled):
		return credsDisabledRefusal(store.id, "removed")
	case err != nil:
		return remoteErr(err, nil)
	}
	var keys []string
	if len(before.raw) > 0 {
		b, err := credsvc.ParseBundle(before.raw)
		if err != nil {
			return credsDocRefusal(store.id, err)
		}
		for _, e := range bitbucketBundleTokens(b) {
			keys = append(keys, e.Key)
		}
	}
	inBundle := slices.Contains(keys, name)
	hasRecord := typed && slices.ContainsFunc(lc.BitbucketTokens, func(r config.BitbucketToken) bool { return r.Name == account })
	if !inBundle && !hasRecord {
		statuses, err := (&creds.RTDBStore{DB: btState.db}).TokenStatuses(ctx)
		if err != nil {
			return userErr("nothing was removed: the credential state could not be read: %v", err)
		}
		if _, ok := statuses[name]; !ok {
			return userErr("nothing to remove: the bundle, the project config and the credential state hold no %s", safetext.Field(name))
		}
	}

	if inBundle {
		p, _, err := projectpolicy.ReadCarriedForward(ctx, btState.db)
		if err != nil {
			return userErr("nothing was removed: the published policy could not be read: %v", err)
		}
		var published []string
		var pins map[string]string
		if p != nil {
			pins = p.BitbucketProjectPins
			if p.BitbucketToken != nil {
				published = p.BitbucketToken.AllowRepos
			}
		}
		left := slices.DeleteFunc(slices.Clone(keys), func(k string) bool { return k == name })
		repos, wildcards := credsRmRepos(lc, published)
		asks, err := bitbucketTokenAsks(ctx, newBBProjects(lc), lc, pins, repos, left)
		if err != nil {
			return userErr("nothing was removed: %v", err)
		}
		var uncovered []string
		for _, a := range asks {
			if len(a.tokens) == 0 {
				uncovered = append(uncovered, a.repo)
			}
		}
		if len(wildcards) > 0 {
			fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s\n", credsRmWildcardLine(wildcards))
		}
		if len(uncovered) > 0 {
			return userErr("nothing was removed: no other token covers %s; store one with %s creds set first",
				safetext.Field(strings.Join(uncovered, ", ")), selfCommand())
		}
		if !typed {
			if err := credsRmBrokenWarning(ctx, cmd, btState, asks); err != nil {
				return err
			}
		}
	}
	var doc []byte
	if inBundle {
		root, rootMap, err := bundleNodes(before.raw)
		if err != nil {
			return err
		}
		deleteBundleNode(rootMap, name)
		if len(rootMap.Content) == 0 {
			return userErr("nothing was removed: %s is the bundle's last credential; the service refuses an empty bundle", safetext.Field(name))
		}
		if doc, err = marshalBundle(root); err != nil {
			return err
		}
		if _, err := credsvc.ParseBundle(doc); err != nil {
			return credsDocRefusal(store.id, err)
		}
	}
	// A record or node left by an earlier run is checked too: the copy would
	// still put the entry back. It is last so no refusal above leaves it disabled.
	w := cmd.OutOrStdout()
	if err := credsRmDisableCopies(ctx, w, lc, name, account, typed); err != nil {
		return err
	}

	run := stepRunFor(cmd, "creds-rm", w)
	defer run.close()
	if inBundle {
		st := run.rep.Step("Removing " + safetext.Field(name) + " from " + safetext.Field(store.id))
		defer st.Abandon()
		res, err := bundleAddVerified(ctx, cmd, st, store, before, doc, nil)
		if err != nil {
			return err
		}
		st.Done("version " + safetext.Field(res.version))
	}
	if hasRecord {
		if err := credsRmRecord(w, btState, account); err != nil {
			return err
		}
	}
	if err := btState.db.Patch(ctx, credsRmStatusParent, map[string]any{strings.TrimPrefix(creds.PathTokenStatus(name), credsRmStatusParent+"/"): nil}); err != nil {
		return userErr("%s left the bundle, but its node in the credential state could not be removed: %v. Run this again to finish", safetext.Field(name), err)
	}
	fmt.Fprintf(w, "removed %s; run %s update to publish the change\n", safetext.Field(name), selfCommand())
	return nil
}

// credsRmStatusParent is the parent of every token's state node.
var credsRmStatusParent = strings.TrimSuffix(creds.PathTokenStatus("x"), "/x")

// credsRmRepos are the Bitbucket repositories a token must still cover: every
// one this config lists, which the workflow-secrets reader serves whether
// proxied or not, and every concrete name the published allow_repos holds. A
// wildcard admits repositories nobody can list, so it is answered apart.
func credsRmRepos(lc *localcfg.Config, published []string) (repos, wildcards []string) {
	seen := map[string]bool{}
	add := func(r string) {
		if k := strings.ToLower(r); !seen[k] {
			seen[k] = true
			repos = append(repos, r)
		}
	}
	for _, r := range slices.Sorted(maps.Keys(lc.Repos)) {
		if lc.Repos[r].Provider == "bitbucket" {
			add(r)
		}
	}
	for _, pattern := range published {
		if strings.Contains(pattern, "*") {
			wildcards = append(wildcards, pattern)
			continue
		}
		if r, ok := strings.CutPrefix(pattern, "bitbucket/"); ok {
			add(r)
		}
	}
	return repos, wildcards
}

func credsRmWildcardLine(wildcards []string) string {
	return "allow_repos admits " + safetext.Field(strings.Join(wildcards, ", ")) + ", whose repositories cannot be listed: check a token still covers them"
}

// credsRmBrokenWarning: the untyped entry is the reader's fallback for a
// repository whose covering typed tokens are all marked broken, and that
// fallback leaves with it.
func credsRmBrokenWarning(ctx context.Context, cmd *cobra.Command, btState *bitbucketStateWriters, asks []bitbucketAsk) error {
	statuses, err := (&creds.RTDBStore{DB: btState.db}).TokenStatuses(ctx)
	if err != nil {
		return userErr("nothing was removed: the credential state could not be read: %v", err)
	}
	var lost []string
	for _, a := range asks {
		if !slices.ContainsFunc(a.tokens, func(k string) bool { return statuses[k].State != creds.StateBroken }) {
			lost = append(lost, a.repo)
		}
	}
	if len(lost) > 0 {
		fmt.Fprintf(cmd.ErrOrStderr(), "warning: only a token marked broken covers %s; its fallback to %s goes with this removal\n",
			safetext.Field(strings.Join(lost, ", ")), config.BitbucketSecret)
	}
	return nil
}

// credsRmDisableCopies disables each Secret Manager copy that update's git
// copy (gitCopyRead) would put back under name, so the removal sticks. The
// versions stay, disabled and reversible: no Fugaro command takes the copy away
// alone (`secrets rm` also drops the project_secrets entry that carries the
// coverage). It reads version metadata only, never a value.
func credsRmDisableCopies(ctx context.Context, w io.Writer, lc *localcfg.Config, name, account string, typed bool) error {
	var ids []string
	if !typed {
		ids = []string{gcp.ProjectSecretID(lc.Name, config.BitbucketSecret)}
	} else {
		slugs, taken := map[string]string{}, map[string]bool{}
		for _, rec := range lc.BitbucketTokens {
			taken[rec.Name] = true
		}
		for _, repo := range slices.Sorted(maps.Keys(lc.Repos)) {
			if lc.Repos[repo].Provider != "bitbucket" {
				continue
			}
			if slug, err := task.Slug("bitbucket", repo); err == nil {
				slugs[repo] = slug
			}
		}
		names := gitCopyNames(slugs, taken)
		for _, repo := range slices.Sorted(maps.Keys(slugs)) {
			key := names[repo]
			for _, rec := range lc.BitbucketTokens {
				if rec.Type == config.BitbucketTokenTypeRepo && len(rec.Coverage) == 1 && strings.EqualFold(rec.Coverage[0], repo) {
					key = rec.Name
				}
			}
			if key == account {
				ids = append(ids, gcp.SecretID(slugs[repo], config.BitbucketSecret))
			}
		}
	}
	if len(ids) == 0 {
		return nil
	}
	svc, err := gcp.NewSecrets(ctx, gcpOptions(lc))
	if err != nil {
		return remote(err)
	}
	for _, id := range ids {
		n, err := svc.DisableEnabledVersions(ctx, id)
		if err != nil {
			return userErr("nothing was removed: %s could not be disabled:\n%s", safetext.Field(id), safetext.FieldErr(err))
		}
		if n > 0 {
			fmt.Fprintf(w, "disabled %d %s of %s, a copy update would put back\n", n, plural(n, "version", "versions"), safetext.Field(id))
		}
	}
	return nil
}

// credsRmRecord drops the token's record from this machine's project config,
// through the same read-validate-backup-write writeRecord uses.
func credsRmRecord(out io.Writer, w *bitbucketStateWriters, account string) error {
	old, err := localcfg.ReadConfigFile(w.sel.Path)
	if err != nil {
		return userErr("reading the project config %s: %v", safetext.Field(w.sel.Path), err)
	}
	onDisk, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("the project config %s: %v", safetext.Field(w.sel.Path), err)
	}
	next := *onDisk
	next.BitbucketTokens = slices.DeleteFunc(slices.Clone(onDisk.BitbucketTokens), func(r config.BitbucketToken) bool { return r.Name == account })
	if len(next.BitbucketTokens) == len(onDisk.BitbucketTokens) {
		return nil
	}
	return userSave(out, w.sel.Path, old, &next)
}
