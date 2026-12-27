package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// publishRefusal asks the policy stage's own plan about doc, the config a
// command is about to write at path, and only reads (D5112). err is why that
// publish would be refused; nil too where nothing would be published. newer
// says the published node has moved past the file, which a publish asks about
// rather than refuses.
//
// The run is not given its project through setProject: in an agent's session
// that puts the published project keys over doc's, and the check would pass an
// edit the owner's own publish refuses.
func publishRefusal(ctx context.Context, cmd *cobra.Command, path string, doc []byte) (newer bool, err error) {
	_, m, err := publishPlan(ctx, cmd, path, doc)
	return m != nil && m.generations != nil, err
}

// publishPlan is that plan and the stage that made it; m is nil where nothing
// would be published.
func publishPlan(ctx context.Context, cmd *cobra.Command, path string, doc []byte) (*policyMigrateStage, *policyMigration, error) {
	lc, err := localcfg.ParseAt(os.Getenv, path, doc)
	if err != nil {
		return nil, nil, userErr("nothing was written: %w", err)
	}
	if policyNodeUnreachable(lc) {
		return nil, nil, nil
	}
	r := newInitRun(cmd, &initOptions{asJSON: true})
	s := newPolicyMigrateStage(&initEngine{r: r, lc: lc, path: path})
	m, _, err := s.plan(ctx)
	var notOurs *policyMigrationNotOurs
	switch {
	case errors.As(err, &notOurs):
		if notOurs.unread != nil {
			return nil, nil, unwrittenErr(notOurs.unread)
		}
		return nil, nil, nil
	case err != nil:
		return nil, nil, unwrittenErr(err)
	}
	return s, m, nil
}

// budgetDBUnread is budgetDBUnadoptedErr's error where the database could not be
// read, nil where it was read and is not this project's. infra calls a denied
// read the user's error too, so the type alone does not tell them apart.
func budgetDBUnread(err error) error {
	if err == nil {
		return nil
	}
	var refused *infra.UserError
	if errors.As(err, &refused) && !errors.Is(err, rtdb.ErrPermission) {
		return nil
	}
	return &ExitError{Code: ExitCode(initErr(err)), Err: fmt.Errorf("budget database unreadable: %s", safetext.Clip(oneLine(err.Error()), 88))}
}

// unwrittenErr is a publish's reason as a command that has written nothing says
// it: once, and without checkPolicyBytes' advice on a file nobody wrote.
func unwrittenErr(err error) error {
	if head, _, cut := strings.Cut(err.Error(), ": check the values it is built from"); cut {
		return userErr("%s", head)
	}
	if strings.Contains(err.Error(), "nothing was written") || strings.Contains(err.Error(), "nothing written") {
		return err
	}
	return fmt.Errorf("nothing was written: %w", err)
}

// poolEditRefusal refuses a pool edit whose publish would be refused, unless
// the config before it is refused too: one with two problems is repaired one
// command at a time (D5112). A newer node is the publish's own question: a pool
// edit deletes nothing.
func poolEditRefusal(ctx context.Context, cmd *cobra.Command, e settingsEdit) error {
	_, err := publishRefusal(ctx, cmd, e.Path, e.New)
	if err == nil {
		return nil
	}
	if _, before := publishRefusal(ctx, cmd, e.Path, e.Old); before != nil {
		return nil
	}
	return err
}

// nodeOnlyPoolRefusal is the way out for a pool only the published node holds
// that lists name: a publish keeps such a pool, so it would list a credential
// that is gone. It is "" where there is none.
func nodeOnlyPoolRefusal(node *projectpolicy.Policy, lc *localcfg.Config, name string) string {
	removed := removedNames(lc).Pools
	for _, p := range craftPoolsOf(node) {
		if _, stated := accountsPoolOf(lc, p.Name); stated || slices.Contains(removed, p.Name) || !slices.Contains(p.Members, name) {
			continue
		}
		words := []string{quoteWord(p.Name)}
		for _, m := range p.Members {
			if _, ok := config.CredentialNamed(lc.Credentials, m); !ok {
				return fmt.Sprintf("pools.%s also lists %s, which this config does not define: run this from the config that does",
					pluginwire.Printable(p.Name), pluginwire.Printable(m))
			}
			words = append(words, quoteWord(m))
		}
		if p.Strategy != "" {
			words = append(words, "--strategy", quoteWord(p.Strategy))
		}
		return fmt.Sprintf("pools.%s is published but not in this config: run `fugaro accounts pool add --shared %s` first",
			pluginwire.Printable(p.Name), strings.Join(words, " "))
	}
	return ""
}

// nodeOnlyCredential is whether the published policy types name and this config
// neither does nor has recorded its removal: the publish would keep that entry,
// so deleting its secret leaves the project a credential with no value (D5131).
func nodeOnlyCredential(node *projectpolicy.Policy, lc *localcfg.Config, name string) bool {
	if _, ok := config.CredentialNamed(lc.Credentials, name); ok || slices.Contains(removedNames(lc).CraftCredentials, name) {
		return false
	}
	_, ok := config.CredentialNamed(craftCredentialsOf(node), name)
	return ok
}

// publishedCraftRefusal is the way out for a published craft whose access names
// the account and that lc, the config the removal would write, does not state: a
// publish keeps that access, so it would name a credential that is gone (D5131).
// A name that is also a pool's means the pool, which stays.
func publishedCraftRefusal(node *projectpolicy.Policy, lc *localcfg.Config, name string) string {
	isPool := func(p config.Pool) bool { return p.Name == name }
	published := policyCraftsOf(node)
	// A pool of that name the node holds means the pool, which stays — unless
	// this config records its removal, and the publish would then take it off
	// the node: the access would be left naming the account instead.
	heldPool := slices.ContainsFunc(craftPoolsOf(node), isPool) && !slices.Contains(removedNames(lc).Pools, name)
	if published == nil || slices.ContainsFunc(lc.Pools, isPool) || heldPool {
		return ""
	}
	for _, craft := range config.CraftNames {
		if published.Of(craft).Access == name && lc.Crafts.Of(craft).Access == "" && !slices.Contains(removedNames(lc).Crafts, craft) {
			return fmt.Sprintf("the published craft %s uses %s: run `fugaro accounts craft set %s --access NAME` first",
				craft, pluginwire.Printable(name), craft)
		}
	}
	return ""
}

// ownPublishedPolicy is the published node as a publish of this config would
// read it, nil where nothing is published or nothing would be.
func ownPublishedPolicy(ctx context.Context, lc *localcfg.Config) (*projectpolicy.Policy, error) {
	if policyNodeUnreachable(lc) {
		return nil, nil
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, err
	}
	if notOurs, err := budgetDBUnadoptedErr(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "", ""); notOurs != "" {
		return nil, budgetDBUnread(err)
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil, err
	}
	// The publish migrates an older node and keeps its pools, so it is read as
	// the publish would write it.
	if found {
		if raw, _, err = projectpolicy.Migrate(raw); err != nil {
			return nil, err
		}
	}
	return publishedPolicyOf(raw, found)
}
