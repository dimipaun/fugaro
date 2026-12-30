package cli

// The CLI's half of the config-mirror act (GM4, D4098, D4099): after a layer or
// project-document write lands, ask the credentials service to commit that
// generation to the project's mirror repository. The request names a document
// and a generation and carries no content. A mirror never fails a publish: a
// failure is one line and an owed `config-mirror` step that `fugaro apply` runs.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// configMirrorPublished reads the project's published policy; a test replaces it.
var configMirrorPublished = func(ctx context.Context, lc *localcfg.Config) (*projectpolicy.Policy, error) {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, err
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil, err
	}
	// `fugaro update` publishes the project config before it migrates the node.
	if found {
		if raw, _, err = projectpolicy.Migrate(raw); err != nil {
			return nil, err
		}
	}
	return publishedPolicyOf(raw, found)
}

// mirrorPublished mirrors one generation just written. It prints at most one
// line and returns nothing: the publish it follows has already landed.
func mirrorPublished(ctx context.Context, w io.Writer, lc *localcfg.Config, document string, gen int64) {
	mirrorPublishedSplit(ctx, w, w, lc, document, gen)
}

// mirrorPublishedSplit puts the success line on log and keeps a warning on w.
func mirrorPublishedSplit(ctx context.Context, w, log io.Writer, lc *localcfg.Config, document string, gen int64) {
	if lc == nil || gen <= 0 || configuredCredentialsServiceURL(lc) == "" || agentMarker(os.Getenv, stdinIsTerminal(os.Stdin)) != "" {
		return
	}
	// A policy that cannot be read says nothing about a mirror: quiet and owing
	// nothing, so an installation that sets none never hears of it.
	pol, err := configMirrorPublished(ctx, lc)
	if err != nil || pol == nil || pol.ConfigMirrorRepo() == "" {
		return
	}
	if err := mirrorGeneration(ctx, lc, document, gen, publishMessageOf(ctx)); err != nil {
		fmt.Fprintf(w, "warning: the %s was published but not mirrored: %s; `%s apply` retries it\n", document, oneLineCLI(err.Error()), selfCommand())
		owe(lc, w)
		return
	}
	fmt.Fprintf(log, "mirrored the %s, generation %d\n", document, gen)
	settleMirror(lc)
}

// mirrorGeneration is the one call. A service that answers 503, has no such
// act or is an older version is a refusal said in its own words, never a
// reason to fail anything.
func mirrorGeneration(ctx context.Context, lc *localcfg.Config, document string, gen int64, msg string) error {
	url := configuredCredentialsServiceURL(lc)
	identity, _ := personMintTokens(func(ctx context.Context) (personMint, error) {
		return serviceReadIdentity(ctx, url, "mirroring the project config")
	})
	act := &creds.ServicePersonAct{URL: url, IDToken: identity, HTTP: personActClient()}
	if msg == "" {
		msg = "config: " + document + " " + strconv.FormatInt(gen, 10)
	}
	if _, err := act.ConfigMirror(ctx, document, gen, msg); err != nil {
		err = serviceDown(err)
		return errors.New(strings.TrimPrefix(err.Error(), creds.ErrPersonAct.Error()+": "))
	}
	return nil
}

func publishMessageOf(ctx context.Context) string {
	m, _ := ctx.Value(publishMessageKey{}).(string)
	return m
}

// owe records the step; a record that cannot be written adds its own line.
func owe(lc *localcfg.Config, w io.Writer) {
	p, _, err := loadPendingSteps(lc)
	if err == nil {
		p.Add(apply.PendingStep{Step: apply.ConfigMirror, Project: lc.Name, GCPProject: lc.GCPProject,
			Change: apply.Change{Kind: apply.Resource, Key: apply.ResourceConfigMirror}})
		err = apply.SavePending(os.Getenv, lc.Name, p)
	}
	if err != nil {
		fmt.Fprintf(w, "warning: the mirror is owed and could not be recorded: %s\n", oneLineCLI(err.Error()))
	}
}

// settleMirror drops an owed step a later success has overtaken; it is a hint,
// so a record it cannot read is left as it is.
func settleMirror(lc *localcfg.Config) {
	if p, recorded, err := loadPendingSteps(lc); err == nil && recorded && slicesHas(p.Names(), apply.ConfigMirror) {
		p.Clear(apply.ConfigMirror)
		_ = apply.SavePending(os.Getenv, lc.Name, p)
	}
}

func slicesHas(names []string, n string) bool {
	for _, s := range names {
		if s == n {
			return true
		}
	}
	return false
}

// applyConfigMirror is the owed step: it mirrors the generations the bucket
// holds now, which the service commits or finds already there. It reports
// whether the step is done; nothing configured is done.
func applyConfigMirror(ctx context.Context, w io.Writer, lc *localcfg.Config) bool {
	if lc == nil || configuredCredentialsServiceURL(lc) == "" {
		return true
	}
	if m := agentMarker(os.Getenv, stdinIsTerminal(os.Stdin)); m != "" {
		fmt.Fprintf(w, "warning: the config mirror is the owner's, not a coding agent's session's; run `%s apply` yourself\n", selfCommand())
		return false
	}
	pol, err := configMirrorPublished(ctx, lc)
	if err == nil && (pol == nil || pol.ConfigMirrorRepo() == "") {
		return true
	}
	if err != nil {
		fmt.Fprintf(w, "warning: the config mirror was not retried: %s\n", oneLineCLI(err.Error()))
		return false
	}
	b, err := sharedBucketOpener(ctx, lc.BucketURL())
	if err != nil {
		fmt.Fprintf(w, "warning: the config mirror was not retried: %s\n", oneLineCLI(err.Error()))
		return false
	}
	defer b.Close()
	done := true
	for _, d := range []struct {
		name, key string
		limit     int
	}{{creds.ConfigMirrorLayer, config.ReposKey, config.ReposMaxBytes}, {creds.ConfigMirrorProject, infra.ProjectConfigObject, projectConfigMaxBytes}} {
		_, gen, rerr := b.ReadMaxStrict(ctx, d.key, d.limit)
		switch {
		case errors.Is(rerr, blobx.ErrNotExist):
			continue
		case rerr != nil:
			fmt.Fprintf(w, "warning: the %s was not mirrored: %s\n", d.name, oneLineCLI(pluginwire.Printable(rerr.Error())))
			done = false
			continue
		}
		if err := mirrorGeneration(ctx, lc, d.name, gen, ""); err != nil {
			fmt.Fprintf(w, "warning: the %s was not mirrored: %s\n", d.name, oneLineCLI(err.Error()))
			done = false
			continue
		}
		fmt.Fprintf(w, "mirrored the %s, generation %d\n", d.name, gen)
	}
	return done
}
