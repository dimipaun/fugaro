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
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// publishRefusal asks the policy stage's own plan about doc, the config a
// command is about to write at path, and only reads (D5092). err is why that
// publish would be refused; nil too where nothing would be published. newer
// says the published node has moved past the file, which a publish asks about
// rather than refuses.
//
// The run is not given its project through setProject: in an agent's session
// that puts the published project keys over doc's, and the check would pass an
// edit the owner's own publish refuses.
func publishRefusal(ctx context.Context, cmd *cobra.Command, path string, doc []byte) (newer bool, err error) {
	lc, err := localcfg.ParseAt(os.Getenv, path, doc)
	if err != nil {
		return false, userErr("nothing was written: %w", err)
	}
	if policyNodeUnreachable(lc) {
		return false, nil
	}
	r := newInitRun(cmd, &initOptions{asJSON: true})
	m, _, err := newPolicyMigrateStage(&initEngine{r: r, lc: lc, path: path}).plan(ctx)
	var notOurs *policyMigrationNotOurs
	switch {
	case errors.As(err, &notOurs):
		return false, nil
	case err != nil:
		return false, unwrittenErr(err)
	}
	return m != nil && m.generations != nil, nil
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

// nodeOnlyPoolRefusal is the way out for a pool only the published node holds
// that lists name: a publish keeps such a pool, so it would list a credential
// that is gone. nil where there is none, or the node was not read.
func nodeOnlyPoolRefusal(ctx context.Context, lc *localcfg.Config, name string) error {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil
	}
	node, err := publishedPolicyOf(raw, found)
	if err != nil {
		return nil
	}
	removed := removedNames(lc).Pools
	for _, p := range craftPoolsOf(node) {
		if _, stated := accountsPoolOf(lc, p.Name); stated || slices.Contains(removed, p.Name) || !slices.Contains(p.Members, name) {
			continue
		}
		words := []string{quoteWord(p.Name)}
		for _, m := range p.Members {
			if _, ok := config.CredentialNamed(lc.Credentials, m); !ok {
				return userErr("nothing was written: pools.%s also lists %s, which this config does not define: run this from the config that does",
					pluginwire.Printable(p.Name), pluginwire.Printable(m))
			}
			words = append(words, quoteWord(m))
		}
		if p.Strategy != "" {
			words = append(words, "--strategy", quoteWord(p.Strategy))
		}
		return userErr("nothing was written: pools.%s is published but not in this config: run `fugaro accounts pool add --shared %s` first",
			pluginwire.Printable(p.Name), strings.Join(words, " "))
	}
	return nil
}
