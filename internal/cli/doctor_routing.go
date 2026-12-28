package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/spf13/cobra"
)

// doctor's reading of the project's routing table (RT7). Five reports, one
// check ID each, and nothing here decides a rule of its own: the table is judged
// by RT3's checks through the helper RT6 added to validate.go
// (modelRoutingProblems), which is the same answer `validate` refuses a file
// with and `fugaro routing set` refuses a write with — a second assembly of the
// checks here would be free to hand them another table, another budget or
// another model list, which is the drift the checks exist to catch one level
// down.
//
// What doctor adds around that answer is the three states a person meets before
// a launch does, each read from where it is really written: the installation's
// bundle (a source whose secret is not in it), this project's own pools (a chain
// that goes out on the launcher's pool where there is none to designate), and
// the installation's records (a table that can pause where nothing would resume
// what it recorded, D3186).
//
// These checks are the project's and not a repository's, so they read the local
// config wherever doctor runs — the table is the project's (contract-table.md)
// — and every repository they name is the config's own spelling of it (owner/
// name), which is what `admit` is written in.
const (
	// doctorRoutingTableID is RT3's answer for the table itself: a chain that
	// reaches nothing, a source naming a pool or a provider the project does not
	// declare, a model no entry matches, one pattern written twice. It is a
	// failure and not a warning, because a launch of this project is refused on
	// it (R22).
	doctorRoutingTableID = "routing-table"
	// doctorRoutingLoneSubscriptionID is a subscription token in no pool (X2),
	// a warning (D5126). It carries its own id rather than the table's
	// because the fix is not an entry of the table: a pool has to hold it.
	doctorRoutingLoneSubscriptionID = "routing-lone-subscription"
	// doctorRoutingBundleID is a source whose secret this installation's bundle
	// does not hold, read from the document itself.
	doctorRoutingBundleID = "routing-bundle-source"
	// doctorRoutingPauseID is a table that goes out on a pool where the
	// installation records no resident orchestrator, so a run whose pools are
	// exhausted ends with no credential rather than pausing (D3186).
	doctorRoutingPauseID = "routing-pause-orchestrator"
)

// doctorRoutingTableChecks is the five reports, in the order a reader asks the
// questions: what is wrong with the table, then the three states around it, then
// what a pause of it would need.
//
// Nothing is reported for a project whose table governs none of its
// repositories: such a project's runs reach their models the release-1 way
// (routingTableGoverns, O7, R25, D3196), and judging it would report every model
// unrouted from a table that never answered for it. An installation that
// publishes no table at all is the same answer and stays silent, which is what
// doctor has always done for it.
//
// checkBitbucketToken is `--check-bitbucket-token`, the flag doctor already
// reads the bundle behind: the one report that opens the document takes it, and
// every other report here is answered from this machine's own files.
func doctorRoutingTableChecks(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, checkBitbucketToken bool) []doctorCheck {
	if lc == nil {
		return nil
	}
	repos := slices.Sorted(maps.Keys(lc.Repos))
	if !routingTableGoverns(lc.ModelRouting, repos) {
		return nil
	}
	// The project's own model list (RT5's routingModels), which is what makes
	// this read the project's whole answer rather than one file's: a layer, a
	// pin or a review level names a model every repository of the project runs
	// on, and the table has to carry it. A resolution that failed is no model
	// list rather than a wrong one — the pins and levels this machine cannot
	// read are the file checks' subject, not this one's.
	//
	// The models only an engine names are read apart, because RT7 reports them
	// as the publish judges them (D4131) rather than as the crafts are judged:
	// a model no entry answers — or one two patterns claim — is a failure, and
	// the publish refuses it; every other problem such a model has, a source
	// that cannot reach it among them, is a table the publish writes as it
	// stands, and the warning says so without failing doctor.
	var models, engineModels []string
	if ms, err := routingModels(cmd, lc); err == nil {
		for _, m := range ms {
			if m.engineOnly {
				engineModels = append(engineModels, m.model)
				continue
			}
			models = append(models, m.model)
		}
	}
	pools := publishedPoolsOr(ctx, lc)
	problems, warnings := modelRoutingProblems(pools, repos, models)
	if len(engineModels) > 0 {
		// The engine models are asked of the same helper, with the whole model
		// list beside them: the table's own problems (a chain that reaches
		// nothing, a source naming an undeclared pool) are the same problems
		// either way, and only what the second read adds is the engine models'
		// own.
		all := append(slices.Clone(models), engineModels...)
		allProblems, allWarnings := modelRoutingProblems(pools, repos, all)
		warnings = allWarnings
		for _, p := range allProblems {
			if slices.ContainsFunc(problems, func(q routing.Problem) bool { return sameRoutingProblem(p, q) }) {
				continue
			}
			if p.Code == routing.CodeNoEntry || p.Code == routing.CodeTwinPattern {
				problems = append(problems, p)
				continue
			}
			warnings = append(warnings, p)
		}
	}
	out := make([]doctorCheck, 0, len(problems)+len(warnings)+2)
	for _, p := range problems {
		out = append(out, doctorCheck{ID: doctorRoutingTableID,
			Problem: oneLine(p.Message),
			Fix:     doctorRoutingFix(p)})
	}
	for _, p := range warnings {
		// A token in no pool is reported under its own id (X2): the fix is a
		// pool, not an entry of the table.
		id := doctorRoutingTableID
		if p.Code == routing.CodeLoneSubscription {
			id = doctorRoutingLoneSubscriptionID
		}
		out = append(out, doctorCheck{ID: id, Severity: "warning",
			Problem: oneLine(p.Message),
			Fix:     doctorRoutingFix(p)})
	}
	out = append(out, doctorRoutingBundleChecks(ctx, lc, repos, checkBitbucketToken)...)
	out = append(out, doctorRoutingPauseChecks(lc)...)
	out = append(out, doctorContinueChecks(lc)...)
	return out
}

// sameRoutingProblem is whether two of RT3's problems are one problem: the
// table's own are the same problem whichever models the checks were handed, so
// the read that adds the engine models reports them again and they are read
// once.
func sameRoutingProblem(a, b routing.Problem) bool {
	return a.Path == b.Path && a.Code == b.Code && a.Message == b.Message
}

// doctorRoutingFix is the command that writes what one of RT3's problems asks
// for, so the line a person reads does not send them to a second reading of the
// sentence above it. The table is the project's own file and one command writes
// an entry of it; a lone token and an empty pool are mended in the pools.
func doctorRoutingFix(p routing.Problem) string {
	switch p.Code {
	case routing.CodeEmptyPool:
		return selfCommand() + " accounts pool add --shared POOL ACCOUNT"
	case routing.CodeLoneSubscription:
		return selfCommand() + " accounts pool add --shared NAME [MEMBER...] (a pool may be a pool of one)"
	}
	return selfCommand() + " routing set (writes the entry this line is about)"
}

// doctorRoutingBundleChecks is whether this installation's bundle holds the
// secret each source of the table is served by, for the repositories that source
// admits.
//
// **Only the kinds whose secret is one entry of the bundle are judged here** —
// the project's Anthropic key and a provider key — and each is asked through the
// service's own resolver (credsvc.ResolveProviderKey), which is the accessor the
// servicing path itself reads (credsvc's planSource, ownNamedEntry): a
// repository's own entry (RepoCredentialKey) serves it, else the project's
// (ProjectProviderKey, D3670), and this check derives no spelling of either.
// A pool source's secret is one of its members', and which of them the bundle
// holds is the pool reader's answer (poolOfferingOf), which takes the published
// policy and is unexported: re-deriving it here would be a second reading of
// what a bundle key means, which is the one thing this check may not add.
//
// The bundle document is read behind the flag doctor already reads it behind
// (`--check-bitbucket-token`), and a run without it gets the unread line that
// names the flag. Doctor's account check reads it by default (D4154: anywhere
// but an agent session, a run process and http2debug), but that read answers
// one question about accounts; this check's source-by-source walk stays opt-in,
// because it is the service's every credential that it compares against;
// what the check compares is names, and what its lines carry is names — no
// value is printed, put in an error or written anywhere.
//
// A source whose entry is missing is not an error of the config: the source is
// inert for that repository — it serves nothing and the call falls to the
// chain's next source (D3180) — which is exactly what an owner cannot see from
// either side alone, and why the report is a warning rather than a measurement.
func doctorRoutingBundleChecks(ctx context.Context, lc *localcfg.Config, repos []string, optedIn bool) []doctorCheck {
	// need is one source of the table, over one repository it admits, with the
	// entry the bundle has to hold for it.
	type need struct {
		repo       string
		slug       string
		credential string
		// secret is the name `fugaro secrets set` takes for this credential —
		// a provider's own `.secret`, the project's key secret
		// (config.AnthropicSecret) for the Anthropic kind — which is not the
		// axis the bundle holds it under: a provider's entry is keyed by the
		// provider's name (credsvc.RepoCredentialKey, the rule the writer and
		// the loader share) and the command resolves the key by its own
		// secret's name (config.ProviderBySecret, its .secret). A source whose
		// secret name this config does not state names no usable command.
		secret string
		// named is the credential as a person knows it (the project's Anthropic
		// key, a provider's key by its name), never the account axis's own value.
		named  string
		claims routing.Source
	}
	var needs []need
	for _, repo := range repos {
		slug, err := task.Slug(lc.Repos[repo].Provider, repo)
		if err != nil {
			// No git provider recorded for this repository, so there is no slug
			// and no entry name to ask the bundle about: its sources are not
			// judged rather than asked with a name invented here (`fugaro
			// update` writes the provider into this config).
			continue
		}
		for _, e := range lc.ModelRouting {
			for _, s := range e.Chain {
				var credential, secret string
				switch s.Kind {
				case routing.KindAnthropic:
					credential, secret = config.AnthropicKeyAccount, config.AnthropicSecret
				case routing.KindProvider:
					p, ok := lc.Providers[s.Provider]
					if !ok {
						// The table names a provider this config does not
						// declare, so there is no key to enter and no name to
						// enter it under: the table's own check reports that
						// entry, and a line here would name a command that
						// cannot be run.
						continue
					}
					credential, secret = s.Provider, p.Secret
				default:
					continue
				}
				if !infra.ChainSourceServes(s, repo) {
					continue
				}
				needs = append(needs, need{repo: repo, slug: slug, credential: credential,
					secret: secret, named: doctorRoutingCredentialName(s), claims: s})
			}
		}
	}
	if len(needs) == 0 {
		return nil
	}
	what := fmt.Sprintf("the table goes out on %d credential(s) of one repository each", len(needs))
	unreadable := func(why, fix string) []doctorCheck {
		return []doctorCheck{{ID: doctorRoutingBundleID, Severity: "info", unread: true,
			Problem: fmt.Sprintf("%s, and %s: whether this installation's bundle holds them could not be checked", what, why),
			Fix:     fix}}
	}
	readWhat := "or read the document's names yourself: " + selfCommand() + " creds ls"
	// The document is opened only where a person asked for it: an ordinary run
	// reads no bundle at all, and says which flag answers the question.
	if !optedIn {
		return unreadable("the bundle is read only where a person asks for it, and this run did not",
			"rerun doctor at your own terminal with "+checkBitbucketTokenFlag+" to read it, "+readWhat)
	}
	if err := credsOwnerOnly(os.Getenv, "read"); err != nil {
		return unreadable("the bundle was not read ("+oneLineCLI(err.Error())+")",
			"rerun doctor at your own terminal, with the bundle's accessor available, "+readWhat)
	}
	store, err := openBundleStore(ctx, lc)
	if err != nil {
		return unreadable("the bundle ("+oneLineCLI(err.Error())+")",
			"rerun doctor at your own terminal, with the bundle's accessor available, "+readWhat)
	}
	if err := store.check(ctx); err != nil {
		// The container's absence is the one failed read here that is a state
		// of the installation rather than a read this caller may not make: a
		// 403 is what a non-admin's doctor gets, and reporting it as an absent
		// container would hand them an apply the container is not missing for,
		// as a warning --strict fails on.
		var missing bundleContainerMissing
		if !errors.As(err, &missing) {
			return unreadable("the bundle ("+oneLineCLI(err.Error())+")",
				"rerun doctor at your own terminal, with the bundle's accessor available, "+readWhat)
		}
		return []doctorCheck{{ID: doctorRoutingBundleID, Severity: "warning",
			Problem: fmt.Sprintf("%s, and this installation has no bundle container (%s): every one of those sources is served nothing, and the call falls to the chain's next source", what, pluginwire.Printable(store.id)),
			Fix:     selfCommand() + " update (re-applies the installation root with the credentials service on, which creates the container), then " + selfCommand() + " creds set NAME"}}
	}
	meta, err := store.newest(ctx)
	switch {
	case errors.Is(err, errNoBundleVersion):
		return []doctorCheck{{ID: doctorRoutingBundleID, Severity: "warning",
			Problem: fmt.Sprintf("%s, and this installation's bundle (%s) holds no version: every one of those sources is served nothing, and the call falls to the chain's next source", what, pluginwire.Printable(store.id)),
			Fix:     selfCommand() + " creds set NAME (writes the bundle's first version)"}}
	case err != nil:
		return unreadable("the bundle's newest version ("+oneLineCLI(err.Error())+")",
			"rerun doctor at your own terminal, with the bundle's accessor available, "+readWhat)
	}
	if meta.state != "ENABLED" {
		fix := selfCommand() + " creds set NAME writes a new version"
		if meta.state == "DISABLED" {
			fix = fmt.Sprintf("gcloud secrets versions enable %s --secret=%s (the document is there; Secret Manager will not serve a disabled version), then %s creds set NAME writes a new one", pluginwire.Printable(meta.number), pluginwire.Printable(store.id), selfCommand())
		}
		return []doctorCheck{{ID: doctorRoutingBundleID, Severity: "warning",
			Problem: fmt.Sprintf("%s, and the newest version of the bundle (%s, version %s) is %s: Secret Manager will not serve it, so every one of those sources is served nothing", what, pluginwire.Printable(store.id), pluginwire.Printable(meta.number), pluginwire.Printable(meta.state)),
			Fix:     fix}}
	}
	doc, err := store.access(ctx, meta.number)
	if err != nil {
		return unreadable("the bundle's document ("+oneLineCLI(err.Error())+")",
			"rerun doctor at your own terminal, with the bundle's accessor available, "+readWhat)
	}
	b, err := credsvc.ParseBundle(doc.raw)
	if err != nil {
		return unreadable("the document is not one the service accepts: "+oneLineCLI(err.Error()),
			"rerun doctor at your own terminal, with the bundle's accessor available, "+readWhat)
	}
	var out []doctorCheck
	for _, n := range needs {
		if _, _, ok := credsvc.ResolveProviderKey(b, n.slug, n.credential); ok {
			continue
		}
		out = append(out, doctorCheck{ID: doctorRoutingBundleID, Severity: "warning",
			Problem: fmt.Sprintf("this project's table is served on %s for %s, and this installation's bundle holds no such credential: a run served by that source is served nothing, and the call falls to the chain's next source", n.named, pluginwire.Printable(n.repo)),
			Fix:     doctorRoutingBundleFix(n.claims, n.repo, n.secret)})
	}
	if len(out) > 0 {
		return out
	}
	return []doctorCheck{{ID: doctorRoutingBundleID, OK: true, Severity: "info",
		Problem: fmt.Sprintf("%s, and this installation's bundle holds every one of them", what),
		Fix:     "nothing to run for this: a source is served by the entry the bundle holds for its repository, and every source of this table has one"}}
}

// doctorRoutingCredentialName spells one source's credential as the owner knows
// it, and never as the account axis's own value (config.AnthropicKeyAccount):
// the two kinds here are the project's Anthropic key and a provider's, and the
// provider's own name is the one its entry in this config is written under.
func doctorRoutingCredentialName(s routing.Source) string {
	if s.Kind == routing.KindProvider {
		return fmt.Sprintf("the %s key", pluginwire.Printable(s.Provider))
	}
	return "the project's Anthropic key"
}

// doctorRoutingBundleFix is the command that puts one source's credential into
// the bundle, which is the fix for the state the line above it reports. The two
// kinds are written by two different writers, and each line names the one that
// writes it: a provider's key is entered per repository by `fugaro secrets set`,
// and a repository's own Anthropic key is copied into the bundle by `fugaro
// update` — out of the repository's OWN container and no other
// (copyRepositoryKeys), so an update copies nothing for a repository that holds
// no key of its own and the line has to name storing one first. The name
// `secrets set` takes is the provider's own secret's name and not the
// provider's (config.ProviderBySecret, which is the lookup its own name check
// makes), so the line names the secret the config stores that key under rather
// than a name the command would refuse.
func doctorRoutingBundleFix(s routing.Source, repo, secret string) string {
	set := selfCommand() + " secrets set " + quoteWord(secret) + " --repo " + quoteWord(repo)
	if s.Kind == routing.KindProvider {
		return set
	}
	return set + " stores this repository's own key, and then " + selfCommand() + " update copies it into the bundle"
}

// doctorRoutingPauseChecks is a table that can pause where nothing would resume
// it.
//
// A pool is a subscription's home (RT3's own reading of a chain, R17): it is the
// kind that runs out at a reset rather than at a balance, so it is the kind a
// run pauses on — and a pause is resumed by the resident orchestrator, which an
// installation records once `fugaro update` has given it one (D3184, D3185).
// Without that record a run whose pools are exhausted halts with the reset in
// its reason instead of pausing (D3186), which is a run that stops where it
// could have waited: the line names the state and the one command that changes
// it.
//
// An installation that cannot carry an orchestrator at all — no credentials
// service recorded, no Firebase backend for one to read — is the same fact with
// no command behind it, so it is information and never a warning: an update
// would only repeat what it says.
func doctorRoutingPauseChecks(lc *localcfg.Config) []doctorCheck {
	subs := 0
	for _, e := range lc.ModelRouting {
		for _, s := range e.Chain {
			if s.Kind == routing.KindPool || s.Kind == routing.KindLauncherPool {
				subs++
			}
		}
	}
	if subs == 0 || orchestratorBlockHeld(lc.GCPProject) {
		return nil
	}
	problem := fmt.Sprintf("the table goes out on a pool in %d place(s), and this installation records no resident orchestrator: a run whose pools are exhausted ends with the reset in its reason instead of pausing until it, because nothing would resume what it recorded", subs)
	if !orchestratorCarryable(lc) {
		return []doctorCheck{{ID: doctorRoutingPauseID, Severity: "info",
			Problem: problem + ", and this installation has no " + orchestratorMissing(lc) + " for one to use",
			Fix:     "no action: fugaro update gives the installation a resident orchestrator once it has both, and says on every run what is still missing"}}
	}
	return []doctorCheck{{ID: doctorRoutingPauseID, Severity: "warning",
		Problem: problem,
		Fix:     "run fugaro update: it writes the resident orchestrator's block and applies it, and nothing else is needed"}}
}

// orchestratorCarryable reports whether this installation records both halves a
// resident orchestrator is made of — the credentials service it is reached
// through and the Firebase backend its process reads — which is the pair
// doctor's own identity check reads (doctorOrchestratorIdentity) to tell a block
// an update has yet to write from an installation that cannot carry one at all.
func orchestratorCarryable(lc *localcfg.Config) bool {
	return lc.CredentialsService != nil && lc.Budget != nil &&
		lc.Budget.FirebaseProject != "" && lc.Budget.RTDBURL != ""
}

const doctorContinueID = "pause-continue"

// continueSpendLine is the one line doctor and update say for the continue
// steps of the LOCAL config (not the published node): extra usage the account
// bills, outside the budget. One step is named, several are counted.
func continueSpendLine(p *projectpolicy.Pause) string {
	steps := continueSteps(p)
	switch len(steps) {
	case 0:
		return ""
	case 1:
		for tok, exp := range steps {
			return fmt.Sprintf("continue:%s until %s: extra usage, outside the budget", tok, exp.UTC().Format("2006-01-02"))
		}
	}
	return fmt.Sprintf("%d continue steps: extra usage, outside the budget", len(steps))
}

func doctorContinueChecks(lc *localcfg.Config) []doctorCheck {
	if lc == nil {
		return nil
	}
	line := continueSpendLine(lc.Pause)
	if line == "" {
		return nil
	}
	return []doctorCheck{{ID: doctorContinueID, Severity: "info", Problem: line,
		Fix: "no action: the account's extra-usage limit is the cap; drop the continue step to stop it"}}
}
