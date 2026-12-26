package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

type modelsRmOptions struct {
	yes bool
	// noApply is --no-apply (D1565): the change is written and the steps that
	// make it live are saved for `fugaro apply` instead of run here.
	noApply *bool
}

// modelsRmDoor is this command's own name: the door its chain's run is filed
// and printed under (modelsAddDoor's reason).
const modelsRmDoor = "models rm"

func newModelsRmCmd() *cobra.Command {
	var o modelsRmOptions
	cmd := &cobra.Command{
		Use:   "rm <id>",
		Short: "Stop letting this project run a model: drop its claim, price and allow-list entry",
		Long: "Remove a model from this project's own config.\n\n" +
			"The model's exact entry is dropped from the route's models, its model_prices\n" +
			"entry, its budget.allowed_models entry and the model_routing entry models add\n" +
			"wrote; the last stays while a craft, engine or pin still runs the model. A pattern\n" +
			"that claims the model\n" +
			"is left, and the command says so: the model stays usable until the route's\n" +
			"own list stops covering it.\n\n" +
			"A repository that pins the model is not refused (D783). It is a warning:\n" +
			"the repositories this machine can read that pin it are named, with the role\n" +
			"each names it in, and so are the repositories it cannot read. The next run\n" +
			"of each one fails at launch with no provider for the model, until the pin is\n" +
			"changed with `fugaro models use` or the model is added back.\n\n" +
			"Only the keys it changes are rewritten: every comment and every other key of\n" +
			"the file is kept. The command publishes the policy node itself, which carries\n" +
			"the model_prices and budget.allowed_models halves of the removal to the runs\n" +
			"that read it; with --no-apply the change is saved and the publish is owed, and\n" +
			"`fugaro apply` runs it later. The route's own claims are in the copy of the\n" +
			"providers block each job holds, so a repository stops routing to the model when\n" +
			"`fugaro update` is run in its checkout.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runModelsRm(cmd, args[0], &o) },
	}
	o.noApply = addNoApplyFlag(cmd)
	return cmd
}

func runModelsRm(cmd *cobra.Command, id string, o *modelsRmOptions) error {
	if err := modelsRmRefuseID(id); err != nil {
		return err
	}
	sel, lc, err := modelsLocalFile()
	if err != nil {
		return err
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	_, allowing, err := seedPublished(cmd.Context(), lc, sel.Path, old, "budget.allowed_models")
	if err != nil {
		return err
	}
	if err := modelsRmRefuseEmptyingAllow(allowing, id); err != nil {
		return err
	}

	next := old
	claim, err := modelsRmClaim(sel.Path, lc, id, &next)
	if err != nil {
		return err
	}
	if err := modelsRmPrice(cmd.Context(), sel.Path, lc, id, &next); err != nil {
		return err
	}
	if err := modelsRmAllow(cmd.Context(), sel.Path, lc, id, &next); err != nil {
		return err
	}
	// A pattern that still claims the model keeps it usable, and its route with it.
	routeKept := false
	if claim.by == "" {
		if routeKept, err = modelsRmRouting(cmd, sel.Path, id, &next); err != nil {
			return err
		}
	}

	if next, err = keepAllowList(cmd.Context(), lc, sel.Path, old, next); err != nil {
		return err
	}
	changed := yamledit.Changed(old, next)
	// What the file would carry after the removal is read from the bytes the
	// write lands, never reasoned about from the edit this command made: the
	// warning's own sentence — no provider serves the model — is true of a config
	// the model is gone from, and only that config can say whether it is.
	var after *localcfg.Config
	if changed {
		if after, err = modelsReparseLocal(sel.Path, next); err != nil {
			return err
		}
	}

	what := fmt.Sprintf("remove %s from the project config", id)
	if claim.route != "" {
		what += fmt.Sprintf(" (route %s claims it no longer)", claim.route)
	}
	// No Typed: every half of a removal takes something out of the file, and
	// D846 reserves the project's own name for the writes that widen.
	if err := modelsEditLocal(cmd, lc, sel, settingsEdit{
		Old:     old,
		New:     next,
		What:    what,
		Command: "fugaro models rm " + id,
		Yes:     o.yes,
	}); err != nil {
		return err
	}
	// The warning is about the break this removal makes, so it follows the write:
	// a refused one — a coding agent's session, a file the edit cannot splice —
	// left every pin where it was, and a warning would send the owner to repair
	// a break nothing caused. A removal that removed nothing (an ID of neither
	// the config nor its price table) makes no break either, and modelsRmServes
	// answers for the rest: a model a route still serves is not one the next run
	// fails without.
	if changed {
		modelsRmWarn(cmd, lc, id, modelsRmServes(after, id))
	}
	out := cmd.OutOrStdout()
	if routeKept {
		fmt.Fprintf(out, "the routing entry for %s stays: a craft, an engine or a pin still runs the model, or it is the table's last entry\n", oneLine(id))
	}
	if changed && claim.by != "" {
		fmt.Fprintf(out, "%s is still claimed by %s on route %s: a pattern is not this command's to remove\n", oneLine(id), oneLine(claim.by), oneLine(claim.route))
	}
	if !changed && claim.route == "" && claim.by == "" {
		fmt.Fprintf(out, "%s is not a model of this project's config or of its price table: nothing to remove\n", oneLine(id))
	}
	if !changed {
		return nil
	}
	// The change's own follow-up (AP6): the policy stage publishes the
	// model_prices and budget.allowed_models halves of the removal into the node
	// every run of the project is admitted by. The route's own claim is not
	// published — that copy is each job's, refreshed by its repository's own
	// redeploy, which is per checkout (D1574) and so is never queued by a
	// project-wide change (apply's ResourceModel row).
	return chainApply(cmd.Context(), cmd, lc, sel, modelsRmDoor,
		[]apply.Change{{Kind: apply.Resource, Key: apply.ResourceModel}}, old, next, *o.noApply)
}

// modelsRmRefuseID refuses an ID the config cannot carry, the shapes
// modelsAddRefuseID refuses and in its order: a command that cannot remove an
// alias or a variant tells the owner so instead of reporting nothing to remove
// for a key it never looked for — "nothing to remove" for `sonnet` reads as
// "that model is already gone", which is the one thing it does not mean. A
// Claude ID is the owner's routing switch, not a claim, so there is nothing
// here to drop either (D785), and its refusal names that switch.
func modelsRmRefuseID(id string) error {
	switch {
	case isClaudeModel(id):
		return userErr("%s is a Claude model: Claude models go direct to Anthropic, or down the route the owner's routing.claude switch names, and no provider route claims one, so there is nothing here to remove. Change routing.claude in the project config instead", config.CodeSpan(id))
	case strings.Contains(id, ":"):
		return modelsRefuseVariant(id)
	case pricing.IsAlias(id):
		return userErr("%s is not an explicit model ID: this command removes the model_prices key, the route claim and the allowed_models entry that name one, and an alias names none of them. Name the vendor/model ID the project config carries", config.CodeSpan(id))
	}
	if why := config.CheckModelID(id); why != "" {
		return userErr("%s: name a model ID the project config may carry", why)
	}
	return nil
}

// modelsRmRefuseEmptyingAllow is the one refusal `rm` makes about the file
// itself: budget.allowed_models is never left as an empty list, which the
// strict loader refuses (spec §5), so the last entry is refused here with the
// reason rather than written into a file the next command would not read.
func modelsRmRefuseEmptyingAllow(lc *localcfg.Config, id string) error {
	if lc.Budget == nil || len(lc.Budget.AllowedModels) != 1 || lc.Budget.AllowedModels[0] != id {
		return nil
	}
	return userErr("budget.allowed_models holds %s and nothing else, and an empty list is not a value this config can carry (the loader refuses it: nothing could tell \"no model is allowed\" from \"not decided yet\"): add the models the project should allow, or remove the budget.allowed_models key entirely, and run this again", config.CodeSpan(id))
}

// modelsRmClaimNote is what the claim half of the removal found: the route the
// exact entry sat on, and the pattern that still claims the model if one does.
type modelsRmClaimNote struct {
	route string
	by    string
}

// modelsRmClaim drops the exact entry from its route's models (spec §5). A
// route that claims the model by a pattern only is left alone — the pattern is
// the owner's, and removing it would stop the route serving models they never
// asked about — and the command says the ID stays claimed by it.
func modelsRmClaim(path string, lc *localcfg.Config, id string, next *[]byte) (modelsRmClaimNote, error) {
	for _, name := range sortedProviderNames(lc.Providers) {
		p := lc.Providers[name]
		exact, pattern := false, ""
		for _, pat := range p.Models {
			switch {
			case pat == id:
				exact = true
			case config.PatternMatches(pat, id):
				pattern = pat
			}
		}
		if !exact && pattern == "" {
			continue
		}
		// A pattern that claims the model is a claim: it keeps covering it
		// after this removal, and the sentence saying so is the difference
		// between "removed" and "removed from this route's list".
		note := modelsRmClaimNote{route: name, by: pattern}
		if !exact {
			return note, nil
		}
		if len(p.Models) == 1 {
			return modelsRmClaimNote{}, userErr("providers.%s.models holds %s and nothing else, and a route that serves no model is refused by the loader (\"must list the model IDs the provider serves\"): remove the route, or name the models it should keep serving", name, config.CodeSpan(id))
		}
		out, err := yamledit.RemoveListItem(*next, []string{"providers", name, "models"}, id)
		if err != nil {
			if err, ok := modelsSpliceRefusal(path, err); ok {
				return modelsRmClaimNote{}, err
			}
			return modelsRmClaimNote{}, userErr("providers.%s.models: %v", name, err)
		}
		*next = out
		return note, nil
	}
	return modelsRmClaimNote{}, nil
}

// modelsRmPrice drops the model's model_prices entry, when the file prices it
// by hand.
func modelsRmPrice(ctx context.Context, path string, lc *localcfg.Config, id string, next *[]byte) error {
	seeded, stated, err := seedPublished(ctx, lc, path, *next, "model_prices")
	if err != nil {
		return err
	}
	if _, ok := stated.ModelPrices[id]; !ok {
		return nil
	}
	var out []byte
	if len(stated.ModelPrices) == 1 {
		// A file with no block keeps the published prices.
		out, err = yamledit.SetEmptyMapping(seeded, []string{"model_prices"})
	} else {
		out, err = yamledit.RemoveKey(seeded, []string{"model_prices", id})
	}
	if err != nil {
		if err, ok := modelsSpliceRefusal(path, err); ok {
			return err
		}
		return userErr("model_prices.%s: %v", id, err)
	}
	*next = out
	return nil
}

// modelsRmAllow drops the model's budget.allowed_models entry.
func modelsRmAllow(ctx context.Context, path string, lc *localcfg.Config, id string, next *[]byte) error {
	seeded, stated, err := seedPublished(ctx, lc, path, *next, "budget.allowed_models")
	if err != nil {
		return err
	}
	if stated.Budget == nil || !slices.Contains(stated.Budget.AllowedModels, id) {
		return nil
	}
	out, err := yamledit.RemoveListItem(seeded, []string{"budget", "allowed_models"}, id)
	if err != nil {
		if err, ok := modelsSpliceRefusal(path, err); ok {
			return err
		}
		return userErr("budget.allowed_models: %v", err)
	}
	*next = out
	return nil
}

// modelsRmWarn is the whole of the protection D783 leaves: it names every
// repository and role this machine can see that pins the model, every
// repository it cannot read, and what the next run of each one does. The second
// sentence is the break itself — the run has no provider for the model — and it
// is printed only for a file the model is really gone from (served): a route
// that goes on claiming it, by the pattern this command deliberately leaves, is
// a run that still launches, and a warning saying otherwise would send the owner
// to change a pin that needs no change.
func modelsRmWarn(cmd *cobra.Command, lc *localcfg.Config, id string, served bool) {
	pins, unseen := modelsModelPinned(lc, id)
	if len(pins) == 0 && len(unseen) == 0 {
		return
	}
	out := cmd.OutOrStdout()
	if len(pins) > 0 {
		fmt.Fprintf(out, "warning: %s is pinned by %s\n", oneLine(id), modelsPinsSentence(pins))
		if !served {
			fmt.Fprintf(out, "warning: the next run of %s fails at launch: no provider serves it once the claim is gone. Change the pin with `fugaro models use <repo> %s %s`, or put the model back with `fugaro models add %s`\n", pluralRepos(pins), strings.Join(modelsRoleNames, "|"), oneLine(id), oneLine(id))
		}
	}
	if len(unseen) > 0 {
		fmt.Fprintf(out, "warning: this machine cannot read %s (no checkout here), so a pin there is unknown: run `fugaro models ls` in that checkout to see it\n", strings.Join(unseen, ", "))
	}
}

// modelsRmServes reports whether the file this removal wrote still serves the
// model: a route claims it — by the pattern the removal deliberately leaves, or
// by an exact entry on another route — or its budget.allowed_models goes on
// naming it. The edited config answers, not this command's account of its own
// edit, so the sentence about the next run having no provider is printed only
// where there is none.
func modelsRmServes(after *localcfg.Config, id string) bool {
	if _, _, ok := config.ProviderFor(after.Providers, id); ok {
		return true
	}
	return after.Budget != nil && slices.Contains(after.Budget.AllowedModels, id)
}

// pluralRepos is "that run" for one repository and "those runs" for more, so
// the sentence agrees with the list it just printed.
func pluralRepos(pins []modelsPin) string {
	seen := map[string]bool{}
	for _, p := range pins {
		seen[p.Repo] = true
	}
	if len(seen) == 1 {
		return "that repository"
	}
	return "those repositories"
}

// modelsRmRouting takes out the entry `models add` wrote for the model, one
// provider source; a longer chain is the owner's own and stays. kept is
// an entry left in place because the table without it is refused, or because an
// empty table would leave the published one standing.
func modelsRmRouting(cmd *cobra.Command, path, id string, next *[]byte) (kept bool, err error) {
	parsed, err := modelsReparseLocal(path, *next)
	if err != nil {
		return false, err
	}
	lc, err := seedRouting(cmd.Context(), parsed)
	if err != nil {
		return false, err
	}
	table := make(routing.Table, 0, len(lc.ModelRouting))
	for _, e := range lc.ModelRouting {
		if e.Match != id || len(e.Chain) != 1 || e.Chain[0].Provider == "" {
			table = append(table, e)
		}
	}
	if len(table) == len(lc.ModelRouting) {
		return false, nil
	}
	if len(table) == 0 {
		return true, nil
	}
	in, err := routingChecks(cmd, lc, table)
	if err != nil {
		return false, err
	}
	if problems, _ := routing.Problems(in); len(problems) > 0 {
		return true, nil
	}
	out, err := localcfg.SetModelRouting(*next, table)
	if err != nil {
		if refusal, ok := modelsSpliceRefusal(path, err); ok {
			return false, refusal
		}
		return false, userErr("%s", err)
	}
	*next = out
	return false, nil
}
