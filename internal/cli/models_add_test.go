package cli

//fugaro:labels models

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/routing"
)

// modelsAddCloudExtra is what the offline test appends to the cloud fixture's
// config: one route and one override, both written the block way, because that
// is the shape a models write can edit.
const modelsAddCloudExtra = `
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    models:
      - deepseek/*
    allow_data_to:
      - owner/repo-a
`

// TestModelsAddRefusesAClaudeID: a Claude model is served direct, or routed by
// the owner's routing.claude switch, and a provider route never claims one
// (D785). The refusal names that switch, which is where such a model is
// routed, and nothing is written.
func TestModelsAddRefusesAClaudeID(t *testing.T) {
	_, path := modelsWriteHome(t)
	before := readFileString(t, path)

	_, _, err := execute(t, "models", "add", "claude-sonnet-5-5")
	if err == nil {
		t.Fatal("a Claude ID was added as a provider model")
	}
	if !strings.Contains(err.Error(), "routing.claude") {
		t.Errorf("the refusal does not point at routing.claude: %v", err)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused add wrote the file:\n%s", got)
	}
}

// TestModelsAddRefusesAVariant: a ":" suffix is another price and routing, and
// `fugaro validate` refuses it in a pin — so the command that writes the claim
// refuses it too, rather than landing a model no launch can name.
func TestModelsAddRefusesAVariant(t *testing.T) {
	_, path := modelsWriteHome(t)
	before := readFileString(t, path)

	_, _, err := execute(t, "models", "add", "vendor/model-z:free", "--price-in", "1", "--price-out", "2")
	if err == nil {
		t.Fatal("a variant was added")
	}
	if !strings.Contains(err.Error(), "variant") {
		t.Errorf("the refusal does not say it is a variant: %v", err)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused add wrote the file:\n%s", got)
	}
}

// TestModelsAddRefusesAnUnpricedModelWithoutPrices is the red step: a model the
// built-in catalog does not price is usable only once the owner prices it, and
// the command says which two flags that takes rather than writing a claim whose
// every run is refused at bootstrap (D782).
func TestModelsAddRefusesAnUnpricedModelWithoutPrices(t *testing.T) {
	_, path := modelsWriteHome(t)
	before := readFileString(t, path)

	_, _, err := execute(t, "models", "add", "vendor/model-z")
	if err == nil {
		t.Fatal("an uncatalogued model was added with no price")
	}
	for _, want := range []string{"--price-in", "--price-out"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %s: %v", want, err)
		}
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused add wrote the file:\n%s", got)
	}
	// One flag alone is not the pair the model needs.
	_, _, err = execute(t, "models", "add", "vendor/model-z", "--price-in", "1")
	if err == nil {
		t.Fatal("a half-given price was accepted")
	}
	if !strings.Contains(err.Error(), "--price-out") {
		t.Errorf("the refusal of a lone --price-in does not name --price-out: %v", err)
	}
}

// TestModelsAddAppendsTheExactIDNeverAPattern: the claim is the one model the
// owner named, written as its exact ID (D785). A pattern would claim models
// nobody priced or reviewed, and widen where a repository's code may go by more
// than the owner typed.
func TestModelsAddAppendsTheExactIDNeverAPattern(t *testing.T) {
	_, path := modelsWriteHome(t)

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lc := modelsWriteLocalConfig(t, path)
	models := lc.Providers["openrouter"].Models
	if !slices.Contains(models, "vendor/model-z") {
		t.Errorf("the route does not claim the ID it was given: %v", models)
	}
	for _, m := range models {
		if strings.Contains(m, "*") && strings.HasPrefix("vendor/model-z", strings.TrimSuffix(m, "*")) {
			t.Errorf("the claim was written as a pattern: %v", models)
		}
	}
	// The price is the owner's own, in the two fields the loader requires; the
	// cache rates are left to their defaults (D782).
	p, ok := lc.ModelPrices["vendor/model-z"]
	if !ok {
		t.Fatalf("no model_prices entry was written: %v", lc.ModelPrices)
	}
	if p.InputPerM == nil || *p.InputPerM != 1 || p.OutputPerM == nil || *p.OutputPerM != 2 {
		t.Errorf("the written price is %v/%v, want 1/2", p.InputPerM, p.OutputPerM)
	}
	if p.CacheRead != nil || p.CacheWrite5m != nil {
		t.Errorf("the write invented cache rates: %v", p)
	}
}

// TestModelsAddRefusesARateTheBudgetCannotCount: a rate the price table cannot
// carry is refused by the flag that named it. A model written at 0 would run at
// no cost and one at a negative rate would credit the run, so pricing.Rates.
// Validate accepts only more than 0 and at most pricing.MaxPerM — said here as
// the flag's own refusal rather than as the loader's sentence about a file the
// owner never wrote (the read-back holds that second wall).
func TestModelsAddRefusesARateTheBudgetCannotCount(t *testing.T) {
	for _, c := range []struct {
		name     string
		in, out  string
		wantFlag string
	}{
		{"zero input", "0", "2", "--price-in"},
		{"zero output", "2", "0", "--price-out"},
		{"negative output", "2", "-1.5", "--price-out"},
		{"more than any provider charges", "1001", "2", "--price-in"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, path := modelsWriteHome(t)
			before := readFileString(t, path)

			out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", c.in, "--price-out", c.out)
			if err == nil {
				t.Fatalf("the rate %s/%s was accepted:\n%s", c.in, c.out, out)
			}
			if !strings.Contains(err.Error(), c.wantFlag) || !strings.Contains(err.Error(), "more than 0") {
				t.Errorf("the refusal does not name the flag %s and the rule: %v", c.wantFlag, err)
			}
			if got := readFileString(t, path); got != before {
				t.Errorf("the refused price wrote the file:\n%s", got)
			}
		})
	}
}

// TestModelsAddLeavesAClaimingRouteUnchanged: a route that already claims the
// ID — by the exact entry or by a pattern — is not touched, and the command
// says which claim covers the model (D785).
func TestModelsAddLeavesAClaimingRouteUnchanged(t *testing.T) {
	_, path := modelsWriteHome(t)

	out, _, err := execute(t, "models", "add", "deepseek/deepseek-v4-pro")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !strings.Contains(out, "deepseek/*") {
		t.Errorf("the read does not say which claim covers the model:\n%s", out)
	}
	// The route's own list is what the claim is about, and it is untouched: the
	// exact ID is not appended beside the pattern that already covers it.
	lc := modelsWriteLocalConfig(t, path)
	if models := lc.Providers["openrouter"].Models; !slices.Equal(models, []string{"deepseek/*", "vendor/model-x"}) {
		t.Errorf("a route that already claims the ID gained an entry: %v", models)
	}
	// A catalog-priced claim needs no price of its own, so the file gains no
	// model_prices entry either: the only thing this add writes is the
	// allow-list entry the project's own budget requires.
	if _, ok := lc.ModelPrices["deepseek/deepseek-v4-pro"]; ok {
		t.Errorf("a price was written for a model the catalog prices: %v", lc.ModelPrices)
	}
}

// TestModelsAddAppendsToASetAllowList: a model added to a project whose
// budget.allowed_models is set has to be listed there too, or no run could use
// it (D786).
func TestModelsAddAppendsToASetAllowList(t *testing.T) {
	_, path := modelsWriteHome(t)

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lc := modelsWriteLocalConfig(t, path)
	if !slices.Contains(lc.Budget.AllowedModels, "vendor/model-z") {
		t.Errorf("the allow-list does not name the added model: %v", lc.Budget.AllowedModels)
	}
}

// TestModelsAddLeavesAnAbsentAllowListAbsent: no budget.allowed_models means
// every model the routes open is allowed, so writing one there would make the
// owner's config narrower than it was, and a list of one is a ceiling nobody
// asked for (D786).
func TestModelsAddLeavesAnAbsentAllowListAbsent(t *testing.T) {
	_, path := modelsWriteHomeWith(t, modelsWriteNoBudgetExtra)

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); strings.Contains(got, "allowed_models") {
		t.Errorf("an absent allow-list was written:\n%s", got)
	}
	if lc := modelsWriteLocalConfig(t, path); lc.Budget != nil {
		t.Errorf("a budget block was invented: %+v", lc.Budget)
	}
}

// TestModelsAddNamesTheEndChargedAndWritesNoSwitch: a model the catalog
// prices needs no price, and the command explains what it will be charged at —
// the tier, the end of that tier's range that is charged, and the switch that
// would charge the other end. It writes no price_policy switch and names no
// flag that would: the route is where the switch belongs, and `fugaro
// update --repo` deploys it from there (D795, F29).
func TestModelsAddNamesTheEndChargedAndWritesNoSwitch(t *testing.T) {
	_, path := modelsWriteHome(t)

	out, _, err := execute(t, "models", "add", "deepseek/deepseek-v4-pro")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	// The route names no price_policy, so the note names the dearest end —
	// what an unset policy charges (D2644) — and the switch that would move
	// the charge down.
	for _, want := range []string{"charged the dearest end", "price_policy: cheapest", "fugaro update"} {
		if !strings.Contains(out, want) {
			t.Errorf("the price note does not explain %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "does not accept") {
		t.Errorf("the price note still says the switch cannot be deployed, which is what SA1.1 fixed:\n%s", out)
	}
	if got := readFileString(t, path); strings.Contains(got, "price_policy") {
		t.Errorf("models add wrote a switch, which is the route's to carry:\n%s", got)
	}
	if p := modelsWriteLocalConfig(t, path).Providers["openrouter"]; p.PricePolicy != "" {
		t.Errorf("the route's price_policy is %q, want it left unset", p.PricePolicy)
	}
}

// modelsWriteCheapestExtra is modelsWriteExtra's route with the policy spelled
// out, the one shape in which the note names the cheapest end (D2644).
const modelsWriteCheapestExtra = `
providers:
  openrouter:
    kind: anthropic-compat
    base_url: https://openrouter.ai/api
    auth: bearer
    secret: openrouter-api-key
    price_policy: cheapest
    models:
      - deepseek/*
    allow_data_to:
      - owner/repo-a
repos:
  owner/repo-a: {}
`

// TestModelsAddNamesTheCheapestEndWhenTheRouteSpellsItOut: the note reads the
// row's own bound, so a route that asked for cheapest is told that end is
// charged, the spread to the dearest endpoint of the tier — the undercharge it
// leaves — and that price_policy: highest would move the charge up.
func TestModelsAddNamesTheCheapestEndWhenTheRouteSpellsItOut(t *testing.T) {
	modelsWriteHomeWith(t, modelsWriteCheapestExtra)
	// A clock inside the shipped catalog's 30-day window, so the route's own
	// cheapest policy is the bound that holds: a stale catalog is charged the
	// dearest end whatever the route says, and this test's words are the
	// cheapest one's.
	pinCatalogClock(t, shippedCatalog(t), 3*24*time.Hour)

	out, _, err := execute(t, "models", "add", "deepseek/deepseek-v4-pro")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, want := range []string{"charged the cheapest end", "dearest endpoint of the tier", "price_policy: highest"} {
		if !strings.Contains(out, want) {
			t.Errorf("the price note does not explain %q:\n%s", want, out)
		}
	}
}

// TestModelsAddRefusesInAnAgentSessionEvenWithYes: the file a models write
// edits is the owner's own project config, outside every repository, so a
// coding agent's session prints the diff and the command and writes nothing —
// --yes included (D789).
func TestModelsAddRefusesInAnAgentSessionEvenWithYes(t *testing.T) {
	_, path := modelsWriteHome(t)
	before := readFileString(t, path)
	t.Setenv("CLAUDECODE", "1")

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err == nil {
		t.Fatal("a models write ran in a coding agent's session with --yes")
	}
	if !strings.Contains(err.Error(), "CLAUDECODE") {
		t.Errorf("the refusal does not name the marker it saw: %v", err)
	}
	if !strings.Contains(err.Error(), "fugaro models add vendor/model-z") {
		t.Errorf("the refusal does not print the command to run by hand: %v", err)
	}
	if !strings.Contains(out, "+ ") {
		t.Errorf("the refusal prints no diff:\n%s", out)
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused write changed the file:\n%s", got)
	}
}

// TestModelsAddAsksNothingForAClaim: appending a claim is a widening — the
// route serves the model, so a repository of this project may pin it and send
// its code there — and a widening asks nothing for itself (D1552, D1555): the
// owner's own command is enough, with a terminal or without one, and --yes is
// not what confirms it. What fences a widening is the coding agent's session,
// and this document is outside every repository, so that refusal is the one the
// write path already gave it (D789).
func TestModelsAddAsksNothingForAClaim(t *testing.T) {
	_, path := modelsWriteHome(t)

	noTerminal(t)
	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("a widening with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "vendor/model-z") {
		t.Errorf("the widening wrote nothing:\n%s", got)
	}
	if strings.Contains(out, "Type aurora to confirm") {
		t.Errorf("the widening asked for the project's name:\n%s", out)
	}

	// The flag makes no difference to it, and neither does a terminal.
	_, path = modelsWriteHome(t)
	out, _, err = execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "vendor/model-z") {
		t.Errorf("--yes wrote nothing:\n%s", got)
	}
}

// TestModelsAddAsksNothingForAnAllowListEntry: the other widening of one add is
// the allow-list entry, which decides what a run of this project may use — the
// very key `settings set budget.allowed_models --add` widens — so an add whose
// claim the route already served is a widening too, and like every widening it
// asks nothing (D1552, D1555).
func TestModelsAddAsksNothingForAnAllowListEntry(t *testing.T) {
	_, path := modelsWriteHome(t)

	noTerminal(t)
	if out, _, err := execute(t, "models", "add", "deepseek/deepseek-v4-pro", "--price-in", "1", "--price-out", "2"); err != nil {
		t.Fatalf("a widening with no terminal asked for an answer: %v\n%s", err, out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "deepseek/deepseek-v4-pro") {
		t.Errorf("the widening wrote nothing:\n%s", got)
	}
}

// TestModelsAddAsksForNoTypedNameWhenNothingWidens: a model the route already
// claims and the allow-list already names leaves both widening halves alone, so
// the write of the price alone is the ordinary y/N — one `y` at a terminal, and
// no project name to type. The typed form is for the widening directions D846
// reserves it for, and not for every write.
func TestModelsAddAsksForNoTypedNameWhenNothingWidens(t *testing.T) {
	_, path := modelsWriteHome(t)

	fakeTerminal(t)
	out, _, err := executeStdin(t, "y\n", "models", "add", "vendor/model-x", "--price-in", "3", "--price-out", "4")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "Type aurora to confirm") {
		t.Errorf("a write that widens nothing asked for the project's name:\n%s", out)
	}
	if got := readFileString(t, path); !strings.Contains(got, "input_per_m: 3") {
		t.Errorf("the ordinary confirmation did not write the price:\n%s", got)
	}
}

// TestModelsAddBacksUpAndWritesAtomically: the write keeps the old bytes in a
// backup beside the file, the way `fugaro update` rewrites the same document
// (spec §9), and the comments and keys the edit does not touch survive it
// (D790).
func TestModelsAddBacksUpAndWritesAtomically(t *testing.T) {
	_, path := modelsWriteHome(t)
	before := readFileString(t, path)

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	backups, err := filepath.Glob(path + ".bak-*")
	if err != nil {
		t.Fatal(err)
	}
	if len(backups) != 1 {
		t.Fatalf("%d backups, want one", len(backups))
	}
	if got := readFileString(t, backups[0]); got != before {
		t.Errorf("the backup does not hold the old bytes:\n%s", got)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("the written config is %v, want 0600", info.Mode().Perm())
	}
	after := readFileString(t, path)
	if !strings.Contains(after, "# the owner's route: the catalog prices the deepseek models it claims") {
		t.Errorf("the edit dropped a comment it does not touch:\n%s", after)
	}
	for _, key := range []string{"vendor/model-x", "vendor/model-y", "route_fee_pct"} {
		if !strings.Contains(after, key) {
			t.Errorf("the edit dropped %q:\n%s", key, after)
		}
	}
}

// modelsAddLastLine is the answer's closing line: the last thing the command
// says, which is either the write's own price note or the one line of what is
// still the owner's (spec rule 1).
func modelsAddLastLine(out string) string {
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	return lines[len(lines)-1]
}

// TestModelsAddNamesNoSecondCommand: the write is the whole of what the person
// is told to do (AP6, spec rule 1). The command runs the steps its own change
// owes — the publish, here — and its answer never carries a `next:` list, a
// `project policy publish` to run by hand, or a `fugaro apply` for a step it
// did not leave owed. What it does carry, and only as its closing line, is the
// one thing a write cannot do for the owner: the claim reaches a run through
// the checkout's own deploy (D1574), and that is `fugaro update`.
func TestModelsAddNamesNoSecondCommand(t *testing.T) {
	_, path := modelsWriteHomeWith(t, modelsWritePinnedExtra)
	modelsWriteCheckout(t, modelsWriteHomeDir(t, path), "owner/repo-b", modelsWriteRepoYAML)

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, forbidden := range []string{"next:", "policy publish", "fugaro apply"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("the command sends the person to run something else (%q):\n%s", forbidden, out)
		}
	}
	last := modelsAddLastLine(out)
	if last != "still yours: fugaro update in a checkout, so the route's claim reaches runs" {
		t.Errorf("the answer's closing line is %q, want the one thing still the owner's", last)
	}
	if len(last) >= 140 {
		t.Errorf("the closing line is %d characters, and a line a person reads is under 140: %q", len(last), last)
	}
	if n := strings.Count(out, "still yours:"); n != 1 {
		t.Errorf("the answer carries %d follow-up lines, want one:\n%s", n, out)
	}
	if steps := pendingSteps(record(t)); len(steps) != 0 {
		t.Errorf("the run left %v owed, want nothing: the publish is the command's own step", steps)
	}
}

// TestModelsAddNamesNoSecondCommandWhenTheRouteAlreadyClaimedIt: the same rule
// for the write that leaves the providers block alone — a model the route
// already claims still owes the publish, which this command runs. Nothing of
// the change reaches a run through `fugaro update`, so the answer carries no
// follow-up line at all: the command that did everything names nothing.
func TestModelsAddNamesNoSecondCommandWhenTheRouteAlreadyClaimedIt(t *testing.T) {
	_, path := modelsWriteHomeWith(t, modelsWritePinnedExtra)
	modelsWriteCheckout(t, modelsWriteHomeDir(t, path), "owner/repo-b", modelsWriteRepoYAML)

	out, _, err := execute(t, "models", "add", "deepseek/deepseek-v4-pro", "--price-in", "1", "--price-out", "2")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	for _, forbidden := range []string{"next:", "fugaro update", "fugaro apply", "still yours:"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("the command tells the person to do more (%q):\n%s", forbidden, out)
		}
	}
}

// TestModelsAddNoApplyWritesNothingInTheCloud: --no-apply is the one word that
// keeps a models write a local file edit (D1565), but for the policy read. The fakes the fixture points
// at are reachable and counted, so a write that went to the bucket, the
// database or a host is red here — and what the flag leaves behind is the step
// the command did not run, recorded for `fugaro apply`.
func TestModelsAddNoApplyWritesNothingInTheCloud(t *testing.T) {
	f := newLaunchBudget(t, "observe")
	f.appendConfig(t, modelsAddCloudExtra)
	t.Setenv("PATH", t.TempDir())
	path := os.Getenv("FUGARO_CONFIG")

	out, _, err := execute(t, "models", "add", "vendor/model-z", "--price-in", "1", "--price-out", "2", "--no-apply")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := len(f.run.Requests()) + len(f.logging.Requests()) + dbWrites(f.db.Requests()); n != 0 {
		t.Errorf("models add --no-apply made %d cloud call(s) beyond reading the policy, want none", n)
	}
	lc := modelsWriteLocalConfig(t, path)
	if _, ok := lc.ModelPrices["vendor/model-z"]; !ok {
		t.Errorf("the write did not land in the local project config: %v", lc.ModelPrices)
	}
	if steps := pendingSteps(record(t)); !slices.Equal(steps, []string{initflow.Policy}) {
		t.Errorf("--no-apply left %v owed, want the publish the flag skipped", steps)
	}
	if !strings.Contains(out, "Run `fugaro apply`") {
		t.Errorf("the answer does not name the command that runs what the flag left:\n%s", out)
	}
}

// modelsWriteHomeDir is the config home modelsWriteHome made: the writes'
// fixture puts its checkouts under it, and a test that records one needs the
// directory again.
func modelsWriteHomeDir(t *testing.T, path string) string {
	t.Helper()
	home := filepath.Dir(filepath.Dir(filepath.Dir(path)))
	return home
}

// TestModelsAddCreatesTheOpenRouterRouteForACatalogModel: the built-in catalog
// is OpenRouter's, so a model it prices in a project with no route at all gets
// the OpenRouter route from `models add` itself, open to every repository (the
// owner's answer of 2026-12-02), and the command names the one thing it cannot
// write: the key. A model the catalog does not know still gets no route.
//
// Mutation (return "" first in modelsAddOpenRouterRoute): this test fails on
// the refusal "no provider route at all".
func TestModelsAddCreatesTheOpenRouterRouteForACatalogModel(t *testing.T) {
	_, path := modelsWriteHomeWith(t, "")
	if lc := modelsWriteLocalConfig(t, path); len(lc.Providers) != 0 {
		t.Fatalf("the fixture already has routes: %v", lc.Providers)
	}
	before := readFileString(t, path)
	if _, _, err := execute(t, "models", "add", "vendor/model-z"); err == nil {
		t.Fatal("a model the catalog does not know was added with no route")
	}
	if got := readFileString(t, path); got != before {
		t.Errorf("the refused add wrote the file:\n%s", got)
	}

	const id = "deepseek/deepseek-v4.1-flash"
	out, _, err := execute(t, "models", "add", id)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	r, ok := modelsWriteLocalConfig(t, path).Providers["openrouter"]
	if !ok {
		t.Fatalf("no openrouter route was written:\n%s", readFileString(t, path))
	}
	if r.Kind != "anthropic-compat" || r.BaseURL != "https://openrouter.ai/api" || r.Auth != "bearer" || r.Secret != "openrouter-api-key" {
		t.Errorf("the route is %+v, want OpenRouter's kind, endpoint, auth and key name", r)
	}
	if len(r.AllowDataTo) != 0 || !slices.Equal(r.Models, []string{id}) {
		t.Errorf("the route allows %v and claims %v, want no list and [%s]", r.AllowDataTo, r.Models, id)
	}
	if !strings.Contains(out, "fugaro secrets set openrouter-api-key") {
		t.Errorf("the add does not name the key to store:\n%s", out)
	}
	// The one entry that makes the model one a run of this project can be served
	// on, with the route's own admission written into it: a source admitted to
	// nobody serves no call (D3182), so an entry the add wrote without it would
	// leave the model exactly as unroutable as it was.
	table := modelsWriteLocalConfig(t, path).ModelRouting
	entry, err := routing.Resolve(table, id)
	if err != nil {
		t.Fatalf("the model the add just priced and claimed is routed by no entry of the table: %v\n%s", err, readFileString(t, path))
	}
	if len(entry.Chain) != 1 || entry.Chain[0].Kind != routing.KindProvider || entry.Chain[0].Provider != "openrouter" {
		t.Errorf("the entry's chain is %+v, want the route the model was claimed on", entry.Chain)
	}
	if len(entry.Chain[0].Admit) != 0 {
		t.Errorf("the entry admits %v, want no list", entry.Chain[0].Admit)
	}
	// The key's value is the owner's own to store, and the claim reaches a run
	// through the checkout's deploy: the two things this write cannot do.
	if !strings.Contains(modelsAddLastLine(out), "fugaro update in a checkout") {
		t.Errorf("the add does not end with what is still the owner's:\n%s", out)
	}
}

func TestModelsAddWritesNoList(t *testing.T) {
	_, path := modelsWriteHomeWith(t, "")
	if out, _, err := execute(t, "models", "add", "deepseek/deepseek-v4.1-flash"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	got := readFileString(t, path)
	for _, list := range []string{"allow_data_to", "admit"} {
		if strings.Contains(got, list) {
			t.Errorf("the add wrote a %s list:\n%s", list, got)
		}
	}
}

// TestModelsAddPricesACatalogModelOnAnExistingRoute: the catalog prices a
// model only on a route that claims it, and this write is what adds the claim.
func TestModelsAddPricesACatalogModelOnAnExistingRoute(t *testing.T) {
	_, path := modelsWriteHomeWith(t, modelsAddCloudExtra)

	const id = "mistralai/mistral-5-flash"
	if out, _, err := execute(t, "models", "add", id); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	lc := modelsWriteLocalConfig(t, path)
	if got := lc.Providers["openrouter"].Models; !slices.Equal(got, []string{"deepseek/*", id}) {
		t.Errorf("the route claims %v, want deepseek/* and %s", got, id)
	}
	if _, ok := lc.ModelPrices[id]; ok {
		t.Error("the add wrote a price the catalog already gives")
	}
}
