package cli

import (
	"context"
	"fmt"
	"io"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/task"
)

// launch_workflow_secrets.go is B3's launch refusal (spec B4, D4033): before a
// run is placed, the launcher reads the workflow this launch resolved, and for
// each workflow secret it declares it asks the project's own allow-list — the
// record at creds/projectsecrets the credentials service enforces — whether
// this repository may fetch it. A rule for the name that leaves the repository
// out refuses the launch here, with the one line that admits it, rather than
// starting a run the service refuses at its first fetch (R7).
//
// It reads the RTDB record and not the operator's local config (F16, F17):
// the answer differs per machine, and the record is the list the service
// actually gates on. It reads no value and stores none: every member of the
// record is a name or a repository pattern (G18).
//
// It sits in embedProjectLayer (run_layer.go) because that is where every
// launch shape that has a workflow in hand passes — finishLaunch (a first run,
// a follow-up, a batch, a mailbox launch) and the orchestrator — and it is
// deliberately a check and not a gate on the wire: the credentials service
// refuses an uncovered fetch at run time regardless, so a launcher that cannot
// judge it (no checkout, no readable record) skips rather than stopping a
// launch it cannot read.
//
// It is not the whole of the early refusal the spec once imagined: fugaro
// validate reads no record and stays as it is (D1271 kept, D4033).

// checkLaunchWorkflowSecrets is the launch refusal. data and l are what
// embedProjectLayer resolved the layer against, haveCheckout is whether the
// launcher had a checkout of the repository to resolve a workflow from, spec is
// the launch's own task (spec.Workflow names the workflow, spec.Repo the
// repository), and warn is where a skipped check says why. A nil answer lets
// the launch proceed; a refusal is the user's.
//
// A skip says one line where the launcher had a question and no answer: the
// record cannot be read, or the launch had no checkout to resolve a workflow
// from while the project HAS an allow-list to be checked against. Where there
// is nothing to judge — no workflow, no declared secret, no allow-list written
// yet — it is silent, because a line there would be noise about a check that
// had no question to ask and every --repo launch and every follow-up takes
// that path.
func checkLaunchWorkflowSecrets(ctx context.Context, env *cloudEnv, data []byte, l *config.ProjectRepos, haveCheckout bool, spec *task.Spec, warn io.Writer) error {
	// Two launch shapes are exempt, each because the run they start is not one
	// this check is about: a diagnosis runs on the review-only job to read why
	// a run failed, and refusing it over the very secret whose fetch failed
	// would take away the command that explains the failure; a review is a
	// review job, which declares no workflow secret of its own. Neither is
	// unchecked at run time: the credentials service refuses the fetch either
	// way, as it does for every launch below that skips.
	if spec.Recipe != nil && spec.Recipe.Name == recipe.TroubleshootRecipe {
		return nil
	}
	if spec.ReviewPRs != nil {
		return nil
	}
	skip := func(why string) {
		fmt.Fprintf(warn, "note: %s's workflow secrets are not checked here (%s); the credentials service still refuses at run time\n",
			pluginwire.Printable(spec.Repo), why)
	}
	// A launch with no checkout resolves no workflow: its data is the
	// installation's synthetic anchor, which declares no secret to read a name
	// off, so nothing can be refused. That is the ordinary case of a --repo
	// launch and a follow-up. Where the project HAS an allow-list, that is a
	// check this launch could not be given and it says so in one line; where
	// the project has none there is no list to be checked against, and a line
	// on every such launch would be noise about a question that does not exist.
	if !haveCheckout {
		if _, found, _ := launchAllowList(ctx, env); found {
			skip("no checkout to read the workflow from")
		}
		return nil
	}
	cfg, _, ps := config.Resolve(data, l)
	if len(ps) > 0 {
		return nil // the file does not resolve: announceTemplateCommands says so, and there is no secret to read
	}
	_, wf, err := cfg.SelectWorkflow(spec.Workflow)
	if err != nil {
		return nil // the workflow is not known here: nothing declares a secret
	}
	if len(wf.Secrets) == 0 {
		return nil
	}
	// The workflow declares a secret, so the record decides. A record that
	// cannot be read is not an answer: the launch skips with the failed read
	// named, and the service still refuses an uncovered fetch at run time.
	rec, found, err := launchAllowList(ctx, env)
	if err != nil {
		skip(oneLineCLI(err.Error()))
		return nil
	}
	if !found {
		// No record is an installation no `secrets allow` has written yet, or
		// one with no database to hold it: no name has a rule, and a name with
		// no rule is left as today.
		return nil
	}
	for _, sec := range wf.Secrets {
		if _, ok := rec.Rule(sec.Name); !ok {
			continue // no rule for the name: left as today (B3's acceptance)
		}
		if rec.Allows(sec.Name, spec.Repo) {
			continue
		}
		return userErr("workflow secret %s is not allowed for %s: run `fugaro secrets allow %s %s`",
			pluginwire.Printable(sec.Name), pluginwire.Printable(spec.Repo), pluginwire.Printable(sec.Name), pluginwire.Printable(spec.Repo))
	}
	return nil
}

// launchAllowList reads the project's allow-list record, the document a
// `fugaro secrets allow` writes. found is false when the project has no
// database to hold one or none has been written yet; err names a read that
// failed. It reads no secret value.
func launchAllowList(ctx context.Context, env *cloudEnv) (creds.ProjectSecrets, bool, error) {
	if env.lc.Budget == nil || env.lc.Budget.RTDBURL == "" {
		return creds.ProjectSecrets{}, false, nil
	}
	_, db, err := budgetDBFor(ctx, env.lc)
	if err != nil {
		return creds.ProjectSecrets{}, false, err
	}
	return creds.ReadProjectSecrets(ctx, db)
}
