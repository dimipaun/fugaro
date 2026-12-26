package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pricing"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

type modelsAddOptions struct {
	route       string
	priceIn     float64
	priceOut    float64
	priceInSet  bool
	priceOutSet bool
	yes         bool
	// project and config are the settings family's two aiming flags
	// (settingsAimFlags): a caller names the installation this write lands in
	// rather than whichever one this machine's environment would have picked
	// (desktop-console.md §3.4 rule 3). They are how the console aims a write
	// at the project it is showing rather than at the ambient one.
	project string
	config  string
	// dryRun is --dry-run: the change is computed and printed and nothing is
	// written — no config file, no published policy node, no saved apply step.
	// It is a read, so it asks nothing and it makes no change live.
	dryRun bool
	// jsonOut is --json: the dry run's own document
	// (schemas/models-add-plan.schema.json), refused without --dry-run for the
	// reason settings give the same pair — the two answer different questions,
	// so a caller that asked for a document must say so.
	jsonOut bool
	// noApply is --no-apply (D1565): the change is written and the steps that
	// make it live are saved for `fugaro apply` instead of run here. It is the
	// flag's own word, read at RunE's time (the flag is parsed after this
	// struct is built).
	noApply *bool
}

// modelsAddDoor is this command's own name: the door its chain's run is filed
// and printed under, so the lines a person reads name the command they ran and
// not `fugaro update` (accountsAddRunStages' rule).
const modelsAddDoor = "models add"

// modelsAddLocalFileWhat names these two commands in the refusal a project
// selected from a layer and with no file of its own reads. It is the same
// sentence modelsLocalFile passes for `models rm`: the two commands edit one
// file, and a project that has none of its own has nothing for either to
// write.
const modelsAddLocalFileWhat = "models add and models rm"

// modelsAddChanges is the change one `models add` makes, in apply's own closed
// vocabulary: the model of the project, whose one step is the policy publish.
// It is named once so the plan a dry run prints and the chain a write runs
// cannot come to disagree about which step the change owes — and the step table
// (apply.Steps) is the one place either reads it from.
var modelsAddChanges = []apply.Change{{Kind: apply.Resource, Key: apply.ResourceModel}}

func newModelsAddCmd() *cobra.Command {
	var o modelsAddOptions
	cmd := &cobra.Command{
		Use:   "add <id>",
		Short: "Let this project run a model: claim it on a route and price it",
		Long: "Add a model to this project's own config.\n\n" +
			"The model ID is appended to a route's models — the exact ID, never a\n" +
			"pattern — and the project's model_routing table gains the entry that routes\n" +
			"it: the route that claims it, admitted to the repositories that route\n" +
			"already admits. A model the table already routes is left alone, and the\n" +
			"table's own checks gate the write. A model the built-in price catalog does\n" +
			"not price needs --price-in and --price-out (dollars per million tokens),\n" +
			"which write a model_prices entry. When budget.allowed_models is set the ID is\n" +
			"appended to it; when it is absent it stays absent.\n\n" +
			"A model the built-in catalog prices, in a project with no route of its own\n" +
			"for it and no openrouter entry, gets the OpenRouter route written as well:\n" +
			"providers.openrouter, open to every repository, its key stored under\n" +
			"openrouter-api-key (fugaro secrets set openrouter-api-key). --route\n" +
			"turns that off.\n\n" +
			"Only the keys it changes are rewritten: every comment and every other key of\n" +
			"the file is kept.\n\n" +
			"The change reaches a run when the policy node is published, which this command\n" +
			"does itself: the model_prices entry, the budget.allowed_models entry and the\n" +
			"model_routing entry are what a run reads from there. With --no-apply the change\n" +
			"is saved and the publish is owed, and `fugaro apply` runs it later. A route's\n" +
			"own claim is not published — a run routes by the copy of the providers block in\n" +
			"its job's environment — so a repository routes to the model once `fugaro update`\n" +
			"has been run in its checkout. The last line names what is still yours: that\n" +
			"`fugaro update` where a claim was appended, and the key's value where the route\n" +
			"is new.\n\n" +
			"--dry-run says what the change would do — the layer and the file it would\n" +
			"write, the entry it would append to the route's models, to the table and to\n" +
			"budget.allowed_models, the model_prices entry with both rates, and the\n" +
			"follow-up step it would run or save — and writes nothing: no config file, no\n" +
			"published policy node and no saved apply step. It is answered with no terminal,\n" +
			"and a refusal the write would print (an unknown ID, a half-given price) is the\n" +
			"same refusal. With --json it prints the versioned document\n" +
			"schemas/models-add-plan.schema.json describes, which is what a caller that\n" +
			"draws the change reads; --json is the dry run's own shape and is refused\n" +
			"without --dry-run.\n\n" +
			"--project and --config name the installation this write lands in, the way\n" +
			"every settings write does (desktop-console.md §3.4 rule 3); without them the\n" +
			"selection is the ambient one and a machine with two installations refuses.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o.priceInSet = cmd.Flags().Changed("price-in")
			o.priceOutSet = cmd.Flags().Changed("price-out")
			return runModelsAdd(cmd, args[0], &o)
		},
	}
	f := cmd.Flags()
	settingsAimFlags(cmd, &o.project, &o.config)
	f.StringVar(&o.route, "route", "", "the route that claims the model (default: the route that claims it already, or the only one)")
	f.Float64Var(&o.priceIn, "price-in", 0, "input price, dollars per million tokens (required for a model the catalog does not price)")
	f.Float64Var(&o.priceOut, "price-out", 0, "output price, dollars per million tokens (required for a model the catalog does not price)")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what the change would do and write nothing")
	f.BoolVar(&o.jsonOut, "json", false, "print the dry run's document (with --dry-run)")
	o.noApply = addNoApplyFlag(cmd)
	return cmd
}

func runModelsAdd(cmd *cobra.Command, id string, o *modelsAddOptions) error {
	if err := modelsAddDryRunFlags(o); err != nil {
		return err
	}
	if err := modelsPriceFlags(o); err != nil {
		return err
	}
	if err := modelsPriceRange(o); err != nil {
		return err
	}
	// The aiming pair names the installation this write lands in rather than
	// whichever one the ambient environment selects: settingsAimedLocalFile is
	// the same resolution and the same refusal `settings set` takes, with this
	// family's own sentence for a project that has no file of its own.
	sel, lc, err := settingsAimedLocalFile(settingsWriteOptions{project: o.project, config: o.config}, modelsAddLocalFileWhat)
	if err != nil {
		return err
	}
	if err := modelsAddRefuseID(id); err != nil {
		return err
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next := old
	// A model only the built-in catalog knows, in a project with no OpenRouter
	// route yet, gets that route here: the catalog is OpenRouter's, so every
	// leaf but the key's value is a fact about OpenRouter, not a choice.
	newRoute, err := modelsAddOpenRouterRoute(sel.Path, lc, id, o.route, &next)
	if err != nil {
		return err
	}
	route := newRoute
	if route == "" {
		if route, err = modelsAddRoute(lc, id, o.route); err != nil {
			return err
		}
	}

	claim, err := modelsAddClaim(sel.Path, lc, route, id, &next)
	if err != nil {
		return err
	}
	// The catalog prices a model only on a route that claims it, so a new
	// route's price is read from the config as this write leaves it.
	priceCfg := lc
	if newRoute != "" {
		if priceCfg, err = localcfg.Parse(next); err != nil {
			return userErr("providers.%s: the route this command would add does not read back: %v", newRoute, err)
		}
	}
	table, _, err := priceTable(priceCfg, budgetNow())
	if err != nil {
		return err
	}
	price, priced, err := modelsAddPrice(cmd.Context(), lc, sel.Path, table, id, o, &next)
	if err != nil {
		return err
	}
	allowed, err := modelsAddAllow(cmd.Context(), sel.Path, lc, id, &next)
	if err != nil {
		return err
	}
	routed, routedChain, err := modelsAddRouting(cmd, sel, &next, id, route)
	if err != nil {
		return err
	}
	if next, err = keepAllowList(cmd.Context(), lc, sel.Path, old, next); err != nil {
		return err
	}
	if o.dryRun {
		return modelsAddDryRun(cmd, modelsAddDryRunInput{
			sel: sel, lc: lc, old: old, next: next, id: id, route: route,
			claim: claim, allowed: allowed, price: priced, routed: routed, routedChain: routedChain, o: o,
		})
	}

	// D846's two widening halves: the claim, which puts the model on a route a
	// repository may send its code to, and the allow-list entry, which is the key
	// `settings set budget.allowed_models --add` already makes the typed form.
	// Either one is a widening, and a widening is the owner's own step: it asks
	// nothing at their terminal and a coding agent's session is refused it
	// (modelsAddTypedWhy, D1552). A step that changed nothing (the note it
	// returned is empty) widens nothing.
	claimAppended, allowAppended := claim.by == "", allowed.summary != ""
	what := modelsAddWhat(id, route, claim, price, allowed, routed)
	if newRoute != "" {
		what = "add the OpenRouter route " + newRoute + " (" + modelsOpenRouterBaseURL + ", key " + modelsOpenRouterSecret + ", every repository) and " + what
	}
	edit := settingsEdit{
		Old:     old,
		New:     next,
		What:    what,
		Command: modelsAddCommand(id, o),
		Yes:     o.yes,
	}
	if claimAppended || allowAppended {
		edit.Typed, edit.TypedWhy = true, modelsAddTypedWhy(claimAppended, allowAppended)
	}
	if newRoute != "" {
		edit.TypedWhy = "this sends code to a new place: every repository of this project may then have its code sent to OpenRouter; " + edit.TypedWhy
	}
	if err := modelsEditLocal(cmd, lc, sel, edit); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if claim.by != "" {
		fmt.Fprintf(out, "%s is already claimed by %s on route %s: the route is unchanged\n", oneLine(id), oneLine(claim.by), oneLine(route))
	}
	if price.full != "" {
		fmt.Fprintln(out, price.full)
	}
	after, err := modelsReparseLocal(sel.Path, next)
	if err != nil {
		return err
	}
	if after.Budget == nil || len(after.Budget.AllowedModels) == 0 {
		fmt.Fprintln(out, "budget.allowed_models is not set, so it stays absent: every model the routes open is allowed")
	}
	if routed.by != "" {
		fmt.Fprintf(out, "model_routing already routes %s: the entry %s answers it, so the table is unchanged\n", oneLine(id), oneLine(routed.by))
	}
	// The one line the command ends with (spec rule 1): what the write could not
	// do for the owner. Everything else it did itself.
	if line := modelsAddFollowUp(newRoute, claimAppended); line != "" {
		fmt.Fprintln(out, line)
	}
	if !yamledit.Changed(old, next) {
		return nil
	}
	// The change's own follow-up (AP6): the policy stage publishes the price and
	// the allow-list entry into the node every run of the project is admitted by.
	// What it does NOT carry is the route's own claim — that lives in the copy of
	// the providers block each job holds, refreshed by that repository's own
	// redeploy, which is per checkout (D1574) and so is never queued by a
	// project-wide change (apply's ResourceModel row): `fugaro update` in
	// a checkout is still what carries a claim to a job.
	//
	// A model already claimed by a pattern the change did not touch owes the
	// publish for the same reason: the price and the allow-list entry are the
	// node's.
	return chainApply(cmd.Context(), cmd, lc, sel, modelsAddDoor, modelsAddChanges, old, next, *o.noApply)
}

// The OpenRouter route `models add` writes when the built-in catalog, which is
// OpenRouter's, is the only thing that knows the model. 5.5% is OpenRouter's
// fee on credit purchases, which every call on the route carries.
const (
	modelsOpenRouterRoute   = "openrouter"
	modelsOpenRouterBaseURL = "https://openrouter.ai/api"
	modelsOpenRouterSecret  = "openrouter-api-key"
	modelsOpenRouterFeePct  = "5.5"
)

// modelsAddOpenRouterRoute writes providers.openrouter into next and returns
// its name when the model is in the built-in catalog, no --route was given, no
// route claims it and the project has no entry of that name; it returns "" and
// writes nothing otherwise. The route carries no list: every provider serves
// every repository the project admits.
func modelsAddOpenRouterRoute(path string, lc *localcfg.Config, id, flag string, next *[]byte) (string, error) {
	if flag != "" {
		return "", nil
	}
	if _, _, ok := config.ProviderFor(lc.Providers, id); ok {
		return "", nil
	}
	if _, ok := lc.Providers[modelsOpenRouterRoute]; ok {
		return "", nil
	}
	cat, err := loadCatalog()
	if err != nil {
		return "", err
	}
	if _, ok := cat.Models[id]; !ok {
		return "", nil
	}
	out := *next
	for _, leaf := range []struct{ key, value string }{
		{"kind", "anthropic-compat"},
		{"base_url", modelsOpenRouterBaseURL},
		{"auth", "bearer"},
		{"secret", modelsOpenRouterSecret},
		{"route_fee_pct", modelsOpenRouterFeePct},
	} {
		if out, err = modelsProviderSplice(path, modelsOpenRouterRoute, leaf.key, leaf.value, out); err != nil {
			return "", err
		}
	}
	*next = out
	return modelsOpenRouterRoute, nil
}

// modelsAddCatalogPrices is whether the built-in catalog carries the model: the
// fact that makes `fugaro models add <id>` the command a person who wants that
// model runs, with no price flags of its own (modelsAddPrice reads the row the
// catalog prices it at). It is what the no-entry refusal is judged on, beside
// the ID being one this command takes at all (modelsAddRefuseID), so the refusal
// points at the add only where the add is the shorter road: a model only
// `--price-in`/`--price-out` could write keeps RT3's own `fugaro routing set`.
func modelsAddCatalogPrices(id string) bool {
	cat, err := loadCatalog()
	if err != nil {
		return false
	}
	_, ok := cat.Models[id]
	return ok
}

// modelsAddNote is one sentence a write produces: the full text the owner
// reads, and the short half the sentence names, so a long explanation is
// printed beside the write rather than pasted into the sentence itself.
type modelsAddNote struct {
	full    string
	summary string
	// by is the claim that already covered the model, when one did.
	by string
}

// modelsAddRefuseID is step 1's refusal of what no route may serve: a Claude ID
// (D785), a ":" variant and an alias, the shapes `fugaro validate` refuses in
// a pin.
func modelsAddRefuseID(id string) error {
	switch {
	case isClaudeModel(id):
		return userErr("%s is a Claude model: Claude models go direct to Anthropic, or down the route the owner's routing.claude switch names, and a provider route never claims one (D785). To send it through a provider, set routing.claude.via and routing.claude.models in the project config", config.CodeSpan(id))
	case strings.Contains(id, ":"):
		return modelsRefuseVariant(id)
	case pricing.IsAlias(id):
		return userErr("%s is not an explicit model ID: name the vendor/model ID the route serves, as a pin must", config.CodeSpan(id))
	}
	if why := config.CheckModelID(id); why != "" {
		return userErr("%s: name a model ID a route may claim", why)
	}
	return nil
}

// modelsPriceFlags refuses a half-given price: a model needs both rates or
// neither, and one alone would be stored as a rate the owner never stated.
func modelsPriceFlags(o *modelsAddOptions) error {
	if o.priceInSet == o.priceOutSet {
		return nil
	}
	missing := "--price-out"
	if o.priceOutSet {
		missing = "--price-in"
	}
	return userErr("%s without %s: write both rates (dollars per million tokens), or neither and let the built-in catalog price the model", modelsPriceFlagGiven(o), missing)
}

// modelsPriceRange refuses a rate the price table cannot carry, before the file
// is built: every rate is dollars per million tokens and must be more than 0 and
// at most pricing.MaxPerM (pricing.Rates.Validate), and a rate outside that is
// refused by the read-back too — with the loader's words about a file the owner
// never wrote, which is the wrong place to learn that a model billed at nothing
// is not a price a budget can count.
func modelsPriceRange(o *modelsAddOptions) error {
	for _, f := range []struct {
		flag  string
		value float64
		set   bool
	}{
		{"--price-in", o.priceIn, o.priceInSet},
		{"--price-out", o.priceOut, o.priceOutSet},
	} {
		if !f.set || modelsRateCarries(f.value) {
			continue
		}
		return userErr("%s %s: a rate is US dollars per million tokens and must be more than 0 and at most %d, so a model billed at nothing — or at more than any provider charges — is not a price this config carries. Name the rate the provider charges", f.flag, modelsPriceText(f.value), pricing.MaxPerM)
	}
	return nil
}

// modelsRateCarries reports whether one rate is one pricing.Rates.Validate
// accepts for input_per_m and output_per_m.
func modelsRateCarries(v float64) bool {
	return !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 && v <= pricing.MaxPerM
}

// modelsPriceFlagGiven is the half of the price pair the owner did type, so the
// refusal of a half-given price names what was passed beside what was not.
func modelsPriceFlagGiven(o *modelsAddOptions) string {
	if o.priceOutSet {
		return "--price-out"
	}
	return "--price-in"
}

// modelsAddRoute is the route the model is claimed on: --route, else the route
// whose models already claim the ID, else the only route there is (spec §4
// step 1). Anything else refuses and names the routes to choose from rather
// than guessing at where the owner's code may go.
func modelsAddRoute(lc *localcfg.Config, id, flag string) (string, error) {
	if flag != "" {
		if _, ok := lc.Providers[flag]; !ok {
			return "", userErr("--route %s: this project has no route of that name (it has %s)", oneLine(flag), modelsRouteNames(lc))
		}
		return flag, nil
	}
	if name, _, ok := config.ProviderFor(lc.Providers, id); ok {
		return name, nil
	}
	if names := sortedProviderNames(lc.Providers); len(names) == 1 {
		return names[0], nil
	}
	return "", userErr("no route claims %s and this project has more than one, so pass --route: %s", config.CodeSpan(id), modelsRouteNames(lc))
}

// modelsRouteNames is the project's route names for a message, or the words for
// a project with none: a write that has nowhere to land says so.
func modelsRouteNames(lc *localcfg.Config) string {
	names := sortedProviderNames(lc.Providers)
	if len(names) == 0 {
		return "no provider route at all — add one to the project config first"
	}
	return strings.Join(names, ", ")
}

// modelsAddClaim is step 2: a route that already claims the ID — by an exact
// entry or by a pattern — is not changed, and the claim is named; otherwise the
// exact ID is appended to that route's models, never a pattern (D785).
func modelsAddClaim(path string, lc *localcfg.Config, route, id string, next *[]byte) (modelsAddNote, error) {
	for _, pat := range lc.Providers[route].Models {
		if config.PatternMatches(pat, id) {
			return modelsAddNote{summary: "the route already claims it", by: pat}, nil
		}
	}
	out, err := yamledit.AddListItem(*next, []string{"providers", route, "models"}, id)
	if err != nil {
		if err, ok := modelsSpliceRefusal(path, err); ok {
			return modelsAddNote{}, err
		}
		return modelsAddNote{}, userErr("providers.%s.models: %v", route, err)
	}
	*next = out
	return modelsAddNote{
		full:    fmt.Sprintf("providers.%s.models does not carry %s: the exact ID was appended, never a pattern, so the route claims this one model and no other", route, id),
		summary: "claim it on route " + route,
	}, nil
}

// modelsAddPrice is step 3: a model the table prices needs no price of its own
// and the command explains what it is charged at; one the table cannot price
// requires both rates (D782). Rates given for a priced model become a
// model_prices entry that replaces its row, and the command says so.
func modelsAddPrice(ctx context.Context, lc *localcfg.Config, path string, table *pricing.Table, id string, o *modelsAddOptions, next *[]byte) (modelsAddNote, modelsAddPriceFact, error) {
	entry, priced := table.Lookup(id)
	if !priced && !o.priceInSet {
		why := table.Refusal(id)
		if why == "" {
			why = "the built-in price catalog does not price it for this route"
		}
		return modelsAddNote{}, modelsAddPriceFact{}, userErr("%s has no price a run can use: %s. Pass --price-in and --price-out (dollars per million tokens): that writes model_prices.%s, and the cache fields stay at their defaults", config.CodeSpan(id), why, id)
	}
	fact := modelsAddPriceFact{input: o.priceIn, output: o.priceOut, source: modelsAddPriceGiven}
	if !o.priceInSet {
		// The rates are the model's own, and where they come from is the second
		// half: a table row the owner's model_prices replaced carries no
		// catalog provenance (pricing.Table.With clears it), so `entry.Catalog`
		// naming nothing is exactly the file's own entry.
		fact = modelsAddPriceFact{input: entry.Rates.InputPerM, output: entry.Rates.OutputPerM, source: modelsAddPriceLocal}
		if entry.Catalog == nil {
			return modelsAddNote{
				full:    fmt.Sprintf("model_prices already prices %s at $%g/M in and $%g/M out", id, entry.Rates.InputPerM, entry.Rates.OutputPerM),
				summary: "the model_prices entry already in the file prices it",
			}, fact, nil
		}
		fact.source = modelsAddPriceCatalog
		return modelsAddNote{full: modelsCatalogPriceNote(id, entry), summary: "the built-in catalog prices it"}, fact, nil
	}
	seeded, _, err := seedPublished(ctx, lc, path, *next, "model_prices")
	if err != nil {
		return modelsAddNote{}, modelsAddPriceFact{}, err
	}
	out, err := yamledit.SetScalar(seeded, []string{"model_prices", id, "input_per_m"}, modelsPriceText(o.priceIn))
	if err == nil {
		out, err = yamledit.SetScalar(out, []string{"model_prices", id, "output_per_m"}, modelsPriceText(o.priceOut))
	}
	if err != nil {
		if err, ok := modelsSpliceRefusal(path, err); ok {
			return modelsAddNote{}, modelsAddPriceFact{}, err
		}
		return modelsAddNote{}, modelsAddPriceFact{}, userErr("model_prices.%s: %v", id, err)
	}
	*next = out
	if priced {
		return modelsAddNote{
			full:    fmt.Sprintf("model_prices.%s now carries $%s/M in and $%s/M out, which replaces the row %s was priced at", id, modelsPriceText(o.priceIn), modelsPriceText(o.priceOut), id),
			summary: "the price you gave replaces the row it had",
		}, fact, nil
	}
	return modelsAddNote{
		full:    fmt.Sprintf("model_prices.%s carries $%s/M in and $%s/M out; the cache fields are left at their defaults", id, modelsPriceText(o.priceIn), modelsPriceText(o.priceOut)),
		summary: "priced at $" + modelsPriceText(o.priceIn) + "/M in and $" + modelsPriceText(o.priceOut) + "/M out",
	}, fact, nil
}

// modelsCatalogPriceNote is what a catalog-priced model needs the owner to
// read: the end of the tier's range that is charged, the numbers behind that
// range when the charge leaves room above it, and the switch that would charge
// the other end — which belongs on the route, where `fugaro update`
// deploys it, so the command points there rather than writing one (F7, D795,
// F29).
func modelsCatalogPriceNote(id string, m pricing.Model) string {
	c := m.Catalog
	// The end charged is the row's own bound, not a default written down
	// here: highest is what an unset price_policy means (D2644), and the
	// note names the end that is charged and the switch that would move it
	// to the other one.
	end, other, otherPolicy := "dearest", "cheapest", config.PricePolicyCheapest
	if c.Bound == "min" {
		end, other, otherPolicy = "cheapest", "dearest", config.PricePolicyHighest
	}
	note := fmt.Sprintf("%s needs no price of your own: the built-in catalog prices it, and a call is charged the %s end of its %s tier — $%g/M in and $%g/M out", id, end, c.Tier, m.Rates.InputPerM, m.Rates.OutputPerM)
	if spread := m.CatalogRange(); spread != "" {
		note += "; " + spread
	}
	return note + fmt.Sprintf("; price_policy: %s would charge that tier's %s endpoint, which you set on the route in your project config and fugaro update deploys; this command has no switch for it (D795, F29)", otherPolicy, other)
}

// modelsAddAllow is step 4: a set budget.allowed_models gains the ID, because
// no run could use the model otherwise; an absent one stays absent, because a
// list of one would make the owner's config narrower than it was (D786). The
// returned note is empty when the list already admitted the model.
func modelsAddAllow(ctx context.Context, path string, lc *localcfg.Config, id string, next *[]byte) (modelsAddNote, error) {
	seeded, stated, err := seedPublished(ctx, lc, path, *next, "budget.allowed_models")
	if err != nil {
		return modelsAddNote{}, err
	}
	if stated.Budget == nil || len(stated.Budget.AllowedModels) == 0 {
		return modelsAddNote{}, nil
	}
	if slices.Contains(stated.Budget.AllowedModels, id) {
		return modelsAddNote{}, nil
	}
	out, err := yamledit.AddListItem(seeded, []string{"budget", "allowed_models"}, id)
	if err != nil {
		if err, ok := modelsSpliceRefusal(path, err); ok {
			return modelsAddNote{}, err
		}
		return modelsAddNote{}, userErr("budget.allowed_models: %v", err)
	}
	*next = out
	return modelsAddNote{
		full:    "budget.allowed_models now names " + id + ": without it no run could use the model",
		summary: "budget.allowed_models gains it",
	}, nil
}

// modelsAddRouting is step 5: the `model_routing` entry that makes the model one
// a run of this project can be served on, because a project that publishes a
// table reaches its models by that table and by nothing else (R1, R22) — a model
// with a claim, a price and an allow-list entry but no entry of the table is a
// model `fugaro models use` refuses and a run cannot start.
//
// It is the edit `fugaro routing set` makes (routingSetEdit) written through the
// one writer of that block (localcfg.SetModelRouting), so this command is not a
// second writer of `model_routing` with a second idea of what an entry is, and
// the table's own checks gate it in the same words, with nothing written
// (routingRefuse).
//
// The checks judge the table against every model a run of this project can call,
// not only the one being added (routingModels, R22): the entry written here is
// the project's first table where it had none, and the node's table is replaced
// wholesale by a locally stated one (modelRoutingForPublish), so a table carrying
// this model's entry alone would turn every other pin the project writes into a
// model no run can start. That is the refusal `fugaro routing set` already gives,
// and it leaves the project exactly as it was.
//
// The entry is the model's exact ID and the route's own source — the provider
// key this model is claimed on — with no admit list: publish writes the
// project's allow_repos into it for readers that still gate on one.
//
// An entry that already answers the model — an exact one, or a pattern, which is
// how the migration's own tables spell many models — is left alone: the table is
// not rewritten beside it, and the note says which entry answers.
func modelsAddRouting(cmd *cobra.Command, sel localcfg.Selection, next *[]byte, id, route string) (modelsAddNote, []string, error) {
	lc, err := modelsReparseLocal(sel.Path, *next)
	if err != nil {
		return modelsAddNote{}, nil, err
	}
	if lc, err = seedRouting(cmd.Context(), lc); err != nil {
		return modelsAddNote{}, nil, err
	}
	if entry, err := routing.Resolve(lc.ModelRouting, id); err == nil {
		return modelsAddNote{by: entry.Match}, nil, nil
	}
	chain := []routing.Source{{
		Kind:     routing.KindProvider,
		Provider: route,
	}}
	table, err := routingSetEdit(id, chain)(lc.ModelRouting)
	if err != nil {
		return modelsAddNote{}, nil, err
	}
	full, err := routingModels(cmd, lc)
	if err != nil {
		return modelsAddNote{}, nil, err
	}
	names := make([]string, 0, len(full)+1)
	for _, m := range full {
		names = append(names, m.model)
	}
	if err := routingRefuse(cmd, lc, table, names); err != nil {
		return modelsAddNote{}, nil, err
	}
	written, err := localcfg.SetModelRouting(*next, table)
	if err != nil {
		if refusal, ok := modelsSpliceRefusal(sel.Path, err); ok {
			return modelsAddNote{}, nil, refusal
		}
		return modelsAddNote{}, nil, userErr("%s", err)
	}
	*next = written
	return modelsAddNote{summary: "the routing entry"}, routingSourcesSpelled(chain), nil
}

// routingSourcesSpelled is a chain as `fugaro routing set` takes it and
// `fugaro routing ls` prints it, one source per string: the document a dry run
// carries spells a chain the way the command that reads one back spells it, so a
// consumer names a source in the vocabulary a person writes it in.
func routingSourcesSpelled(chain []routing.Source) []string {
	out := make([]string, 0, len(chain))
	for _, s := range chain {
		out = append(out, routingSourceString(s))
	}
	return out
}

// modelsAddFollowUp is the one line the command ends with (spec rule 1, §4 step
// 7): the two things a write cannot do for the owner and names rather than
// leaving to be discovered. The key's value is the owner's own to type into the
// secret this command opened the route with, and `fugaro update` is what carries
// a change of the providers block to a repository's runs — a job holds its own
// copy of that block, deployed per checkout (D1574) — where the price, the
// allow-list entry and the routing entry all reach a run through the policy
// node this command publishes itself. Nothing else is named here: what the
// command did, it did.
func modelsAddFollowUp(newRoute string, claimAppended bool) string {
	var parts []string
	if newRoute != "" {
		parts = append(parts, "fugaro secrets set "+modelsOpenRouterSecret)
	}
	if newRoute != "" || claimAppended {
		parts = append(parts, "fugaro update in a checkout, so the route's claim reaches runs")
	}
	if len(parts) == 0 {
		return ""
	}
	return "still yours: " + strings.Join(parts, "; ")
}

// modelsAddTypedWhy is the sentence the write prints for the wideness of the
// edit at hand: the claim is where code may go, the allow-list entry is what a
// run of this project may use, and an add that is both names both. It ends
// there and asks for nothing, because a widening is the owner's own step and a
// coding agent's session is what refuses it (D1552).
func modelsAddTypedWhy(claim, allow bool) string {
	var widens string
	switch {
	case claim && allow:
		widens = "this widens where code may go and raises a limit: the route then serves the model, so a repository of this project may pin it and have its code sent there, and a run of this project may use it"
	case claim:
		widens = "this widens where code may go: the route then serves the model, so a repository of this project may pin it and have its code sent there"
	default:
		widens = "this raises a limit: budget.allowed_models decides which models a run of this project may use, and it names one more"
	}
	return widens
}

// modelsAddWhat is the sentence's own line: the short half of each step, so
// the long explanations are printed beside the write and not pasted into it.
func modelsAddWhat(id, route string, notes ...modelsAddNote) string {
	parts := []string{"add " + id + " to the project config, on route " + route}
	for _, n := range notes {
		if n.summary != "" {
			parts = append(parts, n.summary)
		}
	}
	return strings.Join(parts, "; ")
}

// modelsAddCommand is the command an agent session prints for the person to run
// at their own terminal: the same flags, spelled out.
func modelsAddCommand(id string, o *modelsAddOptions) string {
	c := "fugaro models add " + id
	if o.route != "" {
		c += " --route " + o.route
	}
	if o.priceInSet {
		c += " --price-in " + modelsPriceText(o.priceIn) + " --price-out " + modelsPriceText(o.priceOut)
	}
	return c
}

// A rate as the file writes it: the shortest decimal that reads back as the
// same number, so 1 is written 1 and never 1.000000.
func modelsPriceText(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// The models add plan (MD1): what `--dry-run` answers with, and the shape a
// caller that draws the change — the console's Manage window — is written from.
// The document is the change as data: every fact a consumer would otherwise
// have to work out is one the write path already computed, and
// schemas/models-add-plan.schema.json is its contract. A member is only ever
// added within a version, and removing or retyping one bumps the version
// (D848), so a consumer that reads version 1 keeps reading it.
const modelsAddPlanVersion = 1

// Where the rates in the document come from, as `prices.source` names it: the
// rates the caller passed (which are written as a model_prices entry), the
// built-in catalog's row for the model, or the file's own model_prices entry.
// The second and third are the models read's own words (modelsSourceCatalog,
// modelsSourceLocal), so one vocabulary describes both surfaces.
const (
	modelsAddPriceGiven   = "given"
	modelsAddPriceCatalog = modelsSourceCatalog
	modelsAddPriceLocal   = modelsSourceLocal
)

// The follow-up step's two states: the step the write would run now, and the
// step --no-apply would leave saved for `fugaro apply`.
const (
	modelsAddPlanStepRun   = "run"
	modelsAddPlanStepSaved = "saved"
)

// modelsAddPlanDoc is the dry run's document. Refusal is empty in every
// document this CLI prints: a refusal is this program's own sentence with a
// non-zero exit and no document at all, which is what a consumer branches on,
// and it is written out because the shape is the contract.
type modelsAddPlanDoc struct {
	Version int    `json:"version"`
	Layer   string `json:"layer"`
	Path    string `json:"path"`
	Model   string `json:"model"`
	Route   string `json:"route"`
	// Changed is whether the file would change at all: false is a
	// classification and not an error — the command exits 0 with this document
	// — and it is the answer to an add whose claim, price and allow-list entry
	// the file already holds.
	Changed       bool                 `json:"changed"`
	Claim         modelsAddPlanClaim   `json:"claim"`
	Routing       modelsAddPlanRouting `json:"routing"`
	AllowedModels modelsAddPlanAllow   `json:"allowed_models"`
	Prices        modelsAddPlanPrice   `json:"prices"`
	Steps         []modelsAddPlanStep  `json:"steps"`
	Refusal       string               `json:"refusal"`
}

// modelsAddPlanRouting is the `model_routing` entry the change would write: the
// key it lands under, the match it answers (the exact ID, never a pattern), and
// the chain it names, each source spelled the way `fugaro routing set` takes it
// — the same spelling `fugaro routing ls --json` prints. RoutedBy is the match
// of the entry that already answers the model, so a consumer draws the entry the
// change would write or the one that is there; the two are never both set, and
// one of them always is, because a table that routes the model at all is read as
// one or the other.
type modelsAddPlanRouting struct {
	Key      string   `json:"key"`
	Match    string   `json:"match"`
	Chain    []string `json:"chain"`
	RoutedBy string   `json:"routed_by"`
}

// modelsAddPlanClaim is the `providers.<route>.models` entry the change would
// append: Entry is the exact ID that lands there, and ClaimedBy is the existing
// entry or pattern that already covers the model — the two are never both set,
// and one of them always is, because a model the route already claims is a
// claim this change leaves alone.
type modelsAddPlanClaim struct {
	Key       string `json:"key"`
	Entry     string `json:"entry"`
	ClaimedBy string `json:"claimed_by"`
}

// modelsAddPlanAllow is the `budget.allowed_models` entry the change would
// append. Present is whether the key is set at all: an absent list stays absent
// rather than becoming a list of one (D786), so a document whose Entry is empty
// and whose Present is false describes a project where every model a route
// opens is allowed.
type modelsAddPlanAllow struct {
	Key     string `json:"key"`
	Entry   string `json:"entry"`
	Present bool   `json:"present"`
}

// modelsAddPlanPrice is the model_prices entry the model lands at, with both
// rates: the two the caller gave, the catalog row's, or the file's own entry's.
type modelsAddPlanPrice struct {
	Key        string  `json:"key"`
	InputPerM  float64 `json:"input_per_m"`
	OutputPerM float64 `json:"output_per_m"`
	Source     string  `json:"source"`
}

// modelsAddPlanStep is one follow-up step the change owes, by the step table's
// own name, and whether the write would run it or leave it saved.
type modelsAddPlanStep struct {
	Name  string `json:"name"`
	State string `json:"state"`
}

// modelsAddDryRunInput is the facts a dry run prints, gathered where the write
// path has already computed them.
type modelsAddDryRunInput struct {
	sel     localcfg.Selection
	lc      *localcfg.Config
	old     []byte
	next    []byte
	id      string
	route   string
	claim   modelsAddNote
	allowed modelsAddNote
	routed  modelsAddNote
	// routedChain is the entry's own chain, spelled the way `fugaro routing
	// set` takes it, and empty when the change writes no entry.
	routedChain []string
	price       modelsAddPriceFact
	o           *modelsAddOptions
}

// modelsAddPriceFact is the model_prices entry a change carries: both rates and
// where they come from.
type modelsAddPriceFact struct {
	input  float64
	output float64
	source string
}

// modelsAddDryRunFlags refuses the combination the command does not take:
// --json is the dry run's own shape, so a caller that asked for a document must
// say so (settingsDryRunFlags' rule, and the console always passes both).
func modelsAddDryRunFlags(o *modelsAddOptions) error {
	if o.jsonOut && !o.dryRun {
		return userErr("--json is the dry run's document: pass --dry-run with it, or read this project's models with `fugaro models ls --json`")
	}
	return nil
}

// modelsAddDryRun is --dry-run's whole answer: the refusals the write would
// make, then the document, and nothing written. It is reached after every
// refusal about the arguments (an unknown ID, a half-given price) has been
// made, so those are the write's own sentences, and it makes the write's own
// last two checks itself through modelsAddPrecheck.
//
// The follow-up is the change's own — the step table's names, not a second list
// — and its state is --no-apply's own word: a write that saves its steps prints
// the same document with them saved, which is what apply would then do.
func modelsAddDryRun(cmd *cobra.Command, in modelsAddDryRunInput) error {
	if err := modelsAddPrecheck(in.sel, in.old, in.next); err != nil {
		return err
	}
	changed := yamledit.Changed(in.old, in.next)
	steps := []modelsAddPlanStep{}
	if changed {
		names, err := chainSteps(modelsAddChanges)
		if err != nil {
			return err
		}
		state := modelsAddPlanStepRun
		if *in.o.noApply {
			state = modelsAddPlanStepSaved
		}
		for _, name := range names {
			steps = append(steps, modelsAddPlanStep{Name: safetext.Field(name), State: state})
		}
	}
	doc := modelsAddPlanDoc{
		Version: modelsAddPlanVersion,
		// The layer is the local project config and never another: this command
		// edits the selected installation's own file and nothing else (D780).
		Layer:   settingsLayerLocal,
		Path:    safetext.Field(in.sel.Path),
		Model:   safetext.Field(in.id),
		Route:   safetext.Field(in.route),
		Changed: changed,
		Claim: modelsAddPlanClaim{
			Key:       safetext.Field("providers." + in.route + ".models"),
			ClaimedBy: safetext.Field(in.claim.by),
		},
		Routing: modelsAddPlanRouting{
			Key:      safetext.Field("model_routing"),
			Chain:    modelsAddPlanChainFields(in.routedChain),
			RoutedBy: safetext.Field(in.routed.by),
		},
		AllowedModels: modelsAddPlanAllow{
			Key:     safetext.Field("budget.allowed_models"),
			Present: in.lc.Budget != nil && len(in.lc.Budget.AllowedModels) > 0,
		},
		Prices: modelsAddPlanPrice{
			Key:        safetext.Field("model_prices." + in.id),
			InputPerM:  in.price.input,
			OutputPerM: in.price.output,
			Source:     safetext.Field(in.price.source),
		},
		Steps: steps,
	}
	// A claim is appended exactly when nothing already covers the model, and
	// the allow-list entry exactly when the list is set and does not name it
	// (modelsAddClaim, modelsAddAllow): the notes carry which half happened,
	// and the document states the entry rather than a summary of it.
	if in.claim.by == "" {
		doc.Claim.Entry = safetext.Field(in.id)
	}
	// The entry is written exactly when no entry of the table answers the model
	// (modelsAddRouting), so the match is the ID in that case and empty in the
	// other, where RoutedBy names the entry that is there.
	if in.routed.by == "" {
		doc.Routing.Match = safetext.Field(in.id)
	}
	if in.allowed.summary != "" {
		doc.AllowedModels.Entry = safetext.Field(in.id)
	}
	return writeModelsAddPlan(cmd.OutOrStdout(), doc, in.o.jsonOut)
}

// modelsAddPrecheck is the two refusals the write path makes over the edited
// bytes before it writes them (modelsEditLocal): the strict read-back the
// command's own read used, and the price table built from the edited bytes, so
// a claim the catalog refuses or a model_prices entry the compile cannot
// express is refused here rather than written into a file that would refuse
// every launch (design D5). Same calls, same bytes, same sentences — the dry
// run answers for the write, so it must be refused wherever the write would be
// (D1106's rule for the settings dry run).
func modelsAddPrecheck(sel localcfg.Selection, old, next []byte) error {
	if !yamledit.Changed(old, next) {
		return nil
	}
	after, err := modelsReparseLocal(sel.Path, next)
	if err != nil {
		return err
	}
	if _, _, err := priceTable(after, budgetNow()); err != nil {
		return userErr("the project config this would write does not price its models: %v", err)
	}
	return nil
}

// writeModelsAddPlan prints the dry run's document: the versioned JSON document
// with --json, and the same facts as a table without it. The two shapes carry
// the same facts or the table is a second contract, and a second contract is
// the one that drifts — which is why the table renders the document rather than
// the notes it was built from.
func writeModelsAddPlan(w io.Writer, doc modelsAddPlanDoc, jsonOut bool) error {
	if jsonOut {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "FIELD\tVALUE")
	for _, row := range [][2]string{
		{"version", strconv.Itoa(doc.Version)},
		{"layer", doc.Layer},
		{"path", doc.Path},
		{"model", doc.Model},
		{"route", doc.Route},
		{"changed", strconv.FormatBool(doc.Changed)},
		{"claim", modelsAddPlanClaimText(doc.Claim)},
		{"routing", modelsAddPlanRoutingText(doc.Routing)},
		{"allowed_models", modelsAddPlanAllowText(doc.AllowedModels)},
		{"prices", modelsAddPlanPriceText(doc.Prices)},
		{"steps", modelsAddPlanStepsText(doc.Steps)},
		{"refusal", doc.Refusal},
	} {
		fmt.Fprintf(tw, "%s\t%s\n", row[0], row[1])
	}
	return tw.Flush()
}

// modelsAddPlanChainFields is a chain as the document writes it: one field per
// source, through the one rewriting rule a field a consumer prints goes through
// (safetext), and never nil — an absent chain is an empty list in the document,
// so a consumer reads one without a nil check.
func modelsAddPlanChainFields(chain []string) []string {
	out := make([]string, 0, len(chain))
	for _, s := range chain {
		out = append(out, safetext.Field(s))
	}
	return out
}

// modelsAddPlanClaimText renders the claim the one way a table cell carries it:
// the key and the entry that lands on it, or the entry that already covers the
// model.
func modelsAddPlanClaimText(c modelsAddPlanClaim) string {
	if c.Entry != "" {
		return c.Key + " += " + c.Entry
	}
	if c.ClaimedBy != "" {
		return "already claimed by " + c.ClaimedBy
	}
	return ""
}

// modelsAddPlanRoutingText renders the routing entry the claim's way: the entry
// the change would write — its match and the chain that serves it — or the entry
// that already answers the model.
func modelsAddPlanRoutingText(r modelsAddPlanRouting) string {
	if r.Match != "" {
		return r.Key + " += " + r.Match + " → " + strings.Join(r.Chain, ", ")
	}
	if r.RoutedBy != "" {
		return "already routed by " + r.RoutedBy
	}
	return ""
}

// modelsAddPlanAllowText renders the allow-list entry the same way, with the
// third answer a list can give: the key is not set, so it stays absent.
func modelsAddPlanAllowText(a modelsAddPlanAllow) string {
	switch {
	case a.Entry != "":
		return a.Key + " += " + a.Entry
	case a.Present:
		return a.Key + " already names it"
	default:
		return a.Key + " is not set, so it stays absent"
	}
}

// modelsAddPlanPriceText renders the rates and where they come from, in words a
// reader who has not run the command can act on.
func modelsAddPlanPriceText(p modelsAddPlanPrice) string {
	return fmt.Sprintf("%s: $%s/M in and $%s/M out (%s)",
		p.Key, modelsPriceText(p.InputPerM), modelsPriceText(p.OutputPerM), modelsAddPlanPriceSourceText(p.Source))
}

// modelsAddPlanPriceSourceText is the source word in a sentence: the document's
// own three words, named rather than spelled a second time.
func modelsAddPlanPriceSourceText(source string) string {
	switch source {
	case modelsAddPriceGiven:
		return "the rates you gave"
	case modelsAddPriceCatalog:
		return "the built-in catalog prices it"
	case modelsAddPriceLocal:
		return "the file's own model_prices already prices it"
	}
	return source
}

// modelsAddPlanStepsText renders the follow-up: one step per name with its own
// state, and the words for a change that writes nothing, which owes none.
func modelsAddPlanStepsText(steps []modelsAddPlanStep) string {
	if len(steps) == 0 {
		return "nothing: this change writes nothing"
	}
	parts := make([]string, 0, len(steps))
	for _, s := range steps {
		parts = append(parts, s.Name+" ("+s.State+")")
	}
	return strings.Join(parts, ", ")
}
