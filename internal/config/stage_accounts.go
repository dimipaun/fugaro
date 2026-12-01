package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/policy"
)

// The stage vocabulary of the account-choice keys (docs/accounts-add/spec.md
// §11.1) and the one mix the owner's B0 ruling admits
// (docs/mixed-credentials/spec.md §11). Both rules live here because four
// readers judge them — the local config at load, the published policy node,
// `fugaro validate` and the launch — and a second copy of either would be a
// second answer to drift from.
//
// RunStages are the run's own stage names for the stages a run spends a model
// call on, which is what a `stages.<stage>.claude_account` segment may be. It
// is deliberately not every stage name the tree writes: bootstrap, render,
// finalize, writeback and provision spend no model call, so no account could
// apply to them, and naming one is refused rather than silently never
// applying. The names are the runner's own stage literals
// (internal/runner/runner.go, reviewmode.go, artifact.go) and
// recipe.StepAdversarial, which the record's own stage enum does not yet
// carry. triage is the judge that weighs a review round's findings before the
// fix round takes them (D1851): it spends a model call for the same reason the
// reviews do, on the senior reviewer's model (MixedStageModel), so an account
// may be named for it, and it is listed where the run reaches it — after the
// reviews, before the fix.
var RunStages = []string{"plan", "implement", "review_first", "review", "adversarial", "triage", "fix"}

// MixedAccountStages are the stages of a run that mixes credentials: the
// senior review, the adversarial review and the triage that weighs their
// findings, and no other stage
// (docs/mixed-credentials/spec.md §11, "An allow-list, not a denylist"). An
// api-key run may name its one Claude account for these stages only.
//
// triage stands last, after the two reviews, and the order is load-bearing:
// internal/cli's mixedRunAccount takes the first stage of this list that names
// an account to decide which account's job a mixed run starts on, so a name
// sorted ahead of review would move that launch for a repository that names no
// review account.
var MixedAccountStages = []string{"review", "adversarial", "triage"}

// MixedStagePhrase names the mix's stages as a sentence does — "review,
// adversarial and triage" — and is what every message about the mix joins with.
// strings.Join(list, " and ") reads as a run-on once the list is three names,
// and these messages are the launch's own words about which stage may hold the
// account, printed at a terminal and carried in a refusal.
func MixedStagePhrase() string { return mixedStageList("and") }

// MixedStageChoice is the same list where the sentence offers a choice:
// "review, adversarial or triage".
func MixedStageChoice() string { return mixedStageList("or") }

// mixedStageList is MixedAccountStages joined before conj, with the last name
// carrying the conjunction. An empty list names nothing and a one-name list is
// that name: neither is a sentence with a conjunction in it.
func mixedStageList(conj string) string {
	switch len(MixedAccountStages) {
	case 0:
		return ""
	case 1:
		return MixedAccountStages[0]
	}
	return strings.Join(MixedAccountStages[:len(MixedAccountStages)-1], ", ") +
		" " + conj + " " + MixedAccountStages[len(MixedAccountStages)-1]
}

// IsRunStage reports whether stage is one of RunStages.
func IsRunStage(stage string) bool {
	return slices.Contains(RunStages, stage)
}

// AccountStagesAReleasedImageKnows are the stages a *published* policy node's
// claude_account_stages may name and still be read by every job image that
// reads it: RunStages as of the last tag, which is the vocabulary of the reader
// in the field.
//
// A node's reader validates the member's value against its own RunStages
// (internal/projectpolicy, through CheckStageSegment) and refuses the whole
// node over one name it does not know, and a reader is a job image: `fugaro
// update` rebuilds the images behind its own confirmation, so an installation
// can be running one built before this release — an in-flight run included —
// for as long as the operator takes to confirm. Publishing a stage this release
// added would therefore turn every run of that project into an unreadable
// policy on an image that is not rebuilt yet, which is the one thing an update
// must never do (docs/design/update-in-flight.md).
//
// The list is the six names of 0.22.0 "Sloth", the last tag, and it moves the
// way the release-skew constants beside it move — at the start of a release
// cycle, when the tree is rebased onto the tag just cut: the release behind a
// new stage is then a release whose images carry it, and the entry is published
// from that release on. A stage added and published in the same release would
// reach the images of the release before it, which do not know the name.
var AccountStagesAReleasedImageKnows = []string{"plan", "implement", "review_first", "review", "adversarial", "fix"}

// AccountStageHeldBack reports whether a published claude_account_stages entry
// for stage has to wait for the images to catch up: the stage is one this run
// has and the reader in the field does not, so an entry naming it makes the
// node unreadable there. The operator's choice stays where it was written —
// only the published copy holds it back — and it reaches the node from the
// release after the one that added the stage, when the release behind is one
// whose images know the name: a publish cannot ask which image an installation
// is running, so the wait is a release and not a check.
//
// A name that is no stage of a run at all is not held back: it never reaches
// the node, because CheckStageSegment is what refuses it.
func AccountStageHeldBack(stage string) bool {
	return IsRunStage(stage) && !slices.Contains(AccountStagesAReleasedImageKnows, stage)
}

// IsClaudeModel reports whether id is a Claude model's ID, in either spelling a
// pin may carry (a "claude-*" name or an explicit "anthropic/<id>"): it is the
// overlap ladder ClaudePatterns holds, asked by the readers that have to say
// whether a stage runs on Anthropic at all — rung 4's condition, and the mount
// a repository's job is built for (docs/mixed-credentials/spec.md §11).
func IsClaudeModel(id string) bool {
	return slices.ContainsFunc(ClaudePatterns, func(p string) bool { return PatternsOverlap(id, p) })
}

// MixedStageModel is the model a mixed run's stage runs, for the Anthropic
// condition rung 4 carries: the review level's own model (level 2's for review,
// level 3's for adversarial, config.ResolveLevels' own defaults) and the
// reviewer role's when the level names none. A level's model is a pin of its
// own — it runs in place of the role slot the level sits in — so a Claude
// reviewer with a provider's level 2 is a stage the account has nothing to do
// on, and rung 4 is not a rung for it.
//
// It reads the configuration's own model and not a run's: a recipe's roles
// mapping and a task's level override are the run's, and the runner makes this
// same judgement with them applied (r.stageModel, internal/runner). What is
// shared is the rule, so the launch, the runner and the job set cannot drift.
func MixedStageModel(a Agent, stage string) string {
	level := a.Levels.L2
	if stage == "adversarial" {
		level = a.Levels.L3
	}
	if level != nil && level.Model != "" {
		return level.Model
	}
	return a.ModelFor(RoleReviewer)
}

// CheckStageSegment refuses a stages.<stage> key whose segment is not a stage
// a run spends a model call on. path is the key's own path ("stages", or the
// node's spelling of it), so the problem names where it was written.
//
// A segment outside the vocabulary is refused and not ignored: the key would
// otherwise name an account for a stage that never reads it, and the operator
// would believe the account was in use. The stage the tree does not have yet
// is refused for the same reason — the vocabulary is closed, so a recipe that
// adds a stage adds it here in the same change.
func CheckStageSegment(stage, path string) []Problem {
	if IsRunStage(stage) {
		return nil
	}
	return []Problem{{Path: path + "." + stage,
		Message: fmt.Sprintf("%q is not a stage of a run: a stage account may be named for %s, the stages a run spends a model call on (bootstrap, render, finalize, writeback and provision spend none, so no account could apply to them)",
			stage, strings.Join(RunStages, ", "))}}
}

// CheckStageAccountMix judges the stage accounts a run's own credential
// admits, and it is the B0 ruling written once
// (docs/mixed-credentials/spec.md §11). auth is the agent.auth the run
// resolves; stages is the stage account each stage would use, already
// resolved from the config (empty values dropped by the caller or ignored
// here).
//
// Under api-key the ruling admits exactly one Claude account, alongside the
// provider key the gateway holds, and only for the senior review and the
// adversarial review: the coder's stages keep the provider key, so an account
// named for one of them would never be used, and a second account is a second
// credential the ruling does not grant.
//
// Under oauth the keys keep the meaning the accounts design gives them — one
// account for a stage and another for the rest is what the design's rung 2 is
// for — so nothing is refused here. Under vertex a stage account cannot apply
// at all (vertex reaches no Claude OAuth credential), and it is refused rather
// than ignored, the way a segment outside RunStages is. Cascade is refused here
// as well, but the readers that hold the operator's project keys drop them
// before asking (CascadeSkippedStageAccounts, the exemption of Check 191):
// those keys are the operator's own, written in the machine's project file and
// nowhere else, so a cascade repository is told on one line which of them were
// skipped rather than refused for a project they never chose. An unknown auth
// ("") is not judged: the launch resolves it from a checkout it
// may not have yet, and the run itself judges it with the auth it resolves.
// Every *other* value is refused rather than read as oauth: the auth here can
// be a committed fugaro.yaml's own bytes (config.AgentOf validates nothing),
// so a value nobody can place must not be the one that admits a stage account.
func CheckStageAccountMix(auth string, stages map[string]string, path string) []Problem {
	switch auth {
	case "api-key":
		return mixedAccountProblems(stages, path)
	case "oauth", "":
		return nil
	case "vertex", AuthCascade:
		return stageAccountUnderOtherAuth(auth, stages, path)
	default:
		return stageAccountUnderUnknownAuth(auth, stages, path)
	}
}

// CascadeSkippedStageAccounts is the stage accounts a run under auth applies,
// rebuilt without the ones a cascade run never reaches, and the one note line
// that says which were skipped for it ("" when none were).
//
// Under every auth but cascade it is the caller's own map and no note. Under
// cascade a stage account cannot apply at all — the run's credential is the
// credentials service's to pick from its own tiers, so no account of the
// project's reaches a stage (docs/multi-model.md, "The cascade, and the
// project policy switch") — and the accounts a reader can see here are the
// *operator's*: `default_claude_account` and `stages.<stage>.claude_account`
// are written in the operator's own project file and nowhere else (localcfg's
// Config, which refuses them in the shared file and has no counterpart in a
// repository's fugaro.yaml, the keys' only other would-be store; the published
// node's claude_account_stages is the runner's own copy of that file, read
// under api-key alone). So refusing them under cascade would make one
// repository's auth invalidate the operator's whole project: the keys are a
// project-wide default for the stages named, and a cascade repository of the
// same project never asked for them. They are skipped with a note instead, the
// way an api-key job's own mounts already skip them
// (internal/infra/spec.go's mixedStageAccounts), so an operator hears which
// keys of theirs this run does not read rather than losing the launch to them.
//
// What this deliberately does not do is read the accounts' *source*: a
// repository cannot declare a stage account for itself under any auth — the
// key does not exist in a repository's file, and an account choice in the
// shared project file is refused by name (localcfg's sharedForbidden) — so a
// stage account under cascade is always the operator's project-wide one.
//
// The exemption is cascade's, and vertex's refusal (stageAccountUnderOtherAuth)
// stands as it was: the same argument would cover vertex, since that key can be
// nothing but the operator's there too, but widening the exemption is a product
// decision rather than a mechanical one, and the refusal Check 191 met is the
// cascade one.
func CascadeSkippedStageAccounts(auth string, stages map[string]string) (map[string]string, string) {
	if auth != AuthCascade {
		return stages, ""
	}
	var skipped []string
	for _, stage := range slices.Sorted(maps.Keys(stages)) {
		if stages[stage] != "" {
			skipped = append(skipped, stage)
		}
	}
	if len(skipped) == 0 {
		return stages, ""
	}
	return nil, fmt.Sprintf("project stage accounts do not apply to a cascade repository: %s skipped",
		strings.Join(skipped, ", "))
}

// stageAccountUnderUnknownAuth refuses a stage account under an agent.auth
// this binary cannot place. The launch refuses the same name with the same
// sentence where it judges the run's own account (claudeAccountAllowed,
// internal/cli/run.go), and it is here too because the stage keys are read
// before that: an auth nothing knows admits no account, and a key that
// silently never applies is what this whole rule refuses.
func stageAccountUnderUnknownAuth(auth string, stages map[string]string, path string) []Problem {
	var ps []Problem
	for _, stage := range slices.Sorted(maps.Keys(stages)) {
		if stages[stage] == "" {
			continue
		}
		ps = append(ps, Problem{Path: path + "." + stage + ".claude_account",
			Message: fmt.Sprintf("a stage account cannot be judged against an agent.auth of %q, which is not a value this Fugaro knows (agent.auth is one of %s): a stage account applies to a run whose agent.auth is oauth or api-key, so under a value nobody can place the account would never be used — fix agent.auth, or remove the key",
				auth, strings.Join(AgentAuths, ", "))})
	}
	return ps
}

func mixedAccountProblems(stages map[string]string, path string) []Problem {
	var ps []Problem
	named := map[string]bool{}
	for _, stage := range slices.Sorted(maps.Keys(stages)) {
		account := stages[stage]
		if account == "" {
			continue
		}
		if !slices.Contains(MixedAccountStages, stage) {
			ps = append(ps, Problem{Path: path + "." + stage + ".claude_account",
				Message: fmt.Sprintf("an api-key run's %s stage runs on the provider key the gateway holds, so a Claude account named for it would never be used: the one account such a run may hold serves %s and no other stage (docs/mixed-credentials/spec.md §11) — name the account for %s, or remove this key",
					stage, MixedStagePhrase(), MixedStageChoice())})
		}
		named[account] = true
	}
	if len(named) > 1 {
		ps = append(ps, Problem{Path: path,
			Message: fmt.Sprintf("an api-key run holds one provider key and one Claude account, and these keys name %d (%s): name one account for %s, or none",
				len(named), strings.Join(slices.Sorted(maps.Keys(named)), ", "), MixedStagePhrase())})
	}
	return ps
}

// CheckMixBudget is the mix's budget-mode clause, and the second half of the
// same rule (docs/mixed-credentials/spec.md §11): an api-key run's one
// Claude account exists because the gateway holds the provider key and routes
// the coder's calls to it, and only budget.mode: enforce routes a call to a
// provider at all (CheckProviderGateway). So the mix is admitted only when the
// mode the run resolves is enforce — and the clause is judged only where the
// run has the shape that could mix: a coder pin a route this repository may
// use serves. With no such coder there is no provider key in the gateway, the
// account would never be used, and the config is none of this rule's business.
//
// auth, mode, coder and routes are the run's as the caller resolves them (the
// launch and `fugaro validate` each build them the way the run does); def is
// the project default_claude_account, "" when none is set and never the
// unsuffixed-default sentinel (DefaultClaudeAccount, "default") — that value
// names no account of its own, and an api-key run's job carries no OAuth token
// for it, so a project that spells the default key "default" declares no mix
// and is not this clause's business (a local config that admitted the sentinel
// for the key wrote it in so many words: localcfg's choiceRefProblem); stages
// is the declared stage accounts, as CheckStageAccountMix reads them. path is
// where the caller spells the budget mode ("budget.mode" today), and it is the
// key the problem points at: the fix is to raise the mode, or to drop the keys
// that declare a mix this run cannot carry. The repository is deliberately not
// a parameter: the routes it arrives with are already the ones this repository
// may use (runner.ProvidersFor, the caller's own narrowing), and the clause has
// nothing else to ask of it.
func CheckMixBudget(auth, mode, coder, def string, stages map[string]string, routes map[string]ModelProvider, path string) []Problem {
	if auth != "api-key" || mode == BudgetEnforce {
		return nil
	}
	var keys []string
	for _, stage := range slices.Sorted(maps.Keys(stages)) {
		if stages[stage] != "" && slices.Contains(MixedAccountStages, stage) {
			keys = append(keys, "stages."+stage+".claude_account")
		}
	}
	if def != "" && def != DefaultClaudeAccount {
		keys = append(keys, "default_claude_account")
	}
	if len(keys) == 0 {
		return nil
	}
	name, _, served := ProviderFor(routes, coder)
	if !served {
		return nil
	}
	return []Problem{{Path: path, Message: fmt.Sprintf(
		"an api-key run may hold one Claude account for %s only with budget.mode: enforce, and this run resolves %s: the provider key lives in the gateway, which is what routes a call to %s (a provider model is refused in any other mode), so under %s the account named by %s would never be used — set budget.mode: enforce, or remove those keys",
		MixedStagePhrase(), modeName(mode), name, modeName(mode), strings.Join(keys, ", "))}}
}

// modeName is a resolved budget mode as a person reads it: the merged layers
// spell a mode nobody wrote as "" (policy's own zero value), which is the
// observe every unset mode means now, and a sentence that printed the empty
// string would name nothing (AB2, R3, D3010). It is the vocabulary's own
// answer, so a sentence here cannot word a mode differently from the run that
// reads the same string.
func modeName(mode string) string {
	return policy.Mode(mode).Effective()
}

func stageAccountUnderOtherAuth(auth string, stages map[string]string, path string) []Problem {
	var ps []Problem
	for _, stage := range slices.Sorted(maps.Keys(stages)) {
		if stages[stage] == "" {
			continue
		}
		ps = append(ps, Problem{Path: path + "." + stage + ".claude_account",
			Message: fmt.Sprintf("a stage account only applies to a run whose agent.auth is oauth or api-key, and this run's is %s: under %s no Claude OAuth credential reaches the run, so the account would never be used — remove the key, or set agent.auth to oauth (the run's one account) or api-key (one account for %s and no other stage)",
				auth, auth, MixedStagePhrase())})
	}
	return ps
}

// The two paths of a run (F7), and the vocabulary the whole plan speaks with.
// They are TWO questions and they coincide for every type but one: which path
// SERVES a credential (CredentialServingPath) and which path WALKS a pool that
// lists it (PoolWalkPath). The credentials service holds every MODEL key — the
// Claude OAuth and Anthropic-key ones and, since KS11 (D1634 reversed by
// D2975), the OpenRouter one, which it serves per repository out of the bundle
// and selects among by tier — and a run's own gateway is left the built-in
// Vertex, whose platform credential the job holds; the WALK of a pool is still
// the gateway's where a provider key is a member, because the gateway names one
// provider per route (R1) and chooses the member at the stage boundary (F24).
// It lives here, beside the mix rules, because the readers that have to place a
// credential — the run's launch, the credentials service's own candidate list —
// must not answer it differently.
const (
	// CredentialPathCredsvc is the credentials service: every model key, OAuth
	// before API key, tier order, one credential sticky per run (D154).
	CredentialPathCredsvc = "credsvc"
	// CredentialPathRunner is the run's own gateway, which is where a credential
	// whose value the job's own identity or provider route reaches is sent: the
	// built-in Vertex (the project's own GCP identity rather than a key), and a
	// model provider's key, which the gateway names one provider per route for
	// (R1). Failover at a stage boundary, never by retrying a call (F20, D1635).
	CredentialPathRunner = "runner"
)

// CredentialServingPath is the path that serves a credential of this type:
// CredentialPathCredsvc, CredentialPathRunner, or "" for a type neither path
// serves. Every type this release ships has one (ValidateCredentials refuses
// the two that do not), and a type nothing places is "" rather than a guess:
// the readers above place what they can and refuse the rest.
//
// The path that WALKS a pool's list is PoolWalkPath, and a model provider's key
// is the one type where the two answers differ: the service holds that key
// since KS11 (D1634 reversed by D2975) — its value is entered into the bundle,
// one entry per repository (D3008), and no job mounts it any more — while the
// gateway still walks it as a pool member, at a stage boundary (F24). That it
// is a PROVIDER's key rather than Anthropic's own is a third question, and
// ProviderKeyCredentialType is where it is answered.
func CredentialServingPath(typ string) string {
	switch typ {
	case CredentialTypeClaudeOAuth, CredentialTypeAnthropic, CredentialTypeOpenRouter:
		return CredentialPathCredsvc
	case CredentialTypeVertex:
		return CredentialPathRunner
	}
	return ""
}

// PoolServingPaths are the distinct paths the pool's members are WALKED by
// (PoolWalkPath), in CredentialPathCredsvc and CredentialPathRunner order.
// creds is the credentials block of the document the pool is written in; a
// member it does not define is the built-in vertex, which no installation
// defines (D1624).
//
// One path is a pool both halves of a run can walk as a list: the credentials
// service's tier order, or the gateway's ordered members. Two of them are a
// pool that can only fail over where the credential is chosen again — at a
// stage boundary — because neither path can reach the other's members (F7,
// D1668). A member of a type nothing serves contributes no path and is
// reported by name, so a caller that must say which member it could not place
// has the name to say it with.
//
// It is the WALK and not CredentialServingPath because what a pool's order
// means is which mechanism walks the list: a provider key a pool lists is the
// gateway's member although the service holds its value (PoolWalkPath).
func PoolServingPaths(p Pool, creds []Credential) (paths, unplaced []string) {
	seen := map[string]bool{}
	for _, m := range PoolMembers(p, creds) {
		switch {
		case m.Path == "":
			if !slices.Contains(unplaced, m.Name) {
				unplaced = append(unplaced, m.Name)
			}
		case !seen[m.Path]:
			seen[m.Path] = true
			paths = append(paths, m.Path)
		}
	}
	slices.Sort(paths)
	return paths, unplaced
}

// PoolMember is one member of a pool as the reader that has to serve it needs
// it: the credential's name, its type, and the half of a run that WALKS it
// (PoolWalkPath). The type is carried beside the path because the two answer
// different questions — the path is which half of a run can reach the member at
// all, the type is what that member says when it is spent (F5) and which models
// it serves (F23).
type PoolMember struct {
	Name string
	Type string
	// Path is PoolWalkPath(Type), "" for a type neither path walks.
	Path string
}

// PoolMembers are the pool's members, in the order the pool lists them, each
// with its type and path. creds is the credentials block of the document the
// pool is written in, and a member it does not define is the built-in vertex
// (D1624) — the one name a pool may list without a layer defining it
// (config.ValidatePools). The order is the order, not a set: it is what
// failover walks (D1632).
//
// A member of a type nothing serves is carried with an empty Path rather than
// dropped: a caller that has to refuse it, or to say which member it could not
// place, has the name to say it with.
func PoolMembers(p Pool, creds []Credential) []PoolMember {
	types := map[string]string{}
	for _, c := range creds {
		types[c.Name] = c.Type
	}
	out := make([]PoolMember, 0, len(p.Members))
	for _, m := range p.Members {
		typ, ok := types[m]
		if !ok {
			typ = CredentialTypeVertex
		}
		out = append(out, PoolMember{Name: m, Type: typ, Path: PoolWalkPath(typ)})
	}
	return out
}

// PoolWalkPath is the half of a run that WALKS a pool listing a member of this
// type — CredentialPathCredsvc, CredentialPathRunner or "" for a type no pool
// walk takes: one list, walked by one mechanism, which is what makes a pool's
// order mean something (D1668, D1632).
//
// It is not CredentialServingPath, and the one type they part on is why both
// exist. A model provider's key is served by the credentials service since KS11
// (D1634 reversed by D2975) — the service holds it in the bundle, one entry per
// repository (D3008) — and the run still walks it: the gateway names one
// provider per route (R1) and reaches that provider's entry for the repository
// at the stage boundary, so which provider member a stage goes out on is chosen
// in the run (F24). A pool that named a provider member therefore stays the
// list the run's own gateway walks, whatever half holds the key, and only the
// built-in Vertex keeps `CredentialServingPath`'s answer too — its credential
// is the project's own GCP identity, held by nobody else (D498, A2).
//
// It is the question every reader that WALKS a pool has to answer, and it is
// deliberately the answer it was before the flip: the crossing rule (D1668), the
// split that converges it and the published node's read all keep their meaning,
// so no node an installation already holds is refused by the flip — a pool the
// docs recommend, a route with the built-in Vertex as its last fallback
// (D1624), crosses nothing.
func PoolWalkPath(typ string) string {
	switch typ {
	case CredentialTypeClaudeOAuth, CredentialTypeAnthropic:
		return CredentialPathCredsvc
	case CredentialTypeOpenRouter, CredentialTypeVertex:
		return CredentialPathRunner
	}
	return ""
}

// PoolHasVertexMember is the name of the pool's Vertex member, "" when it has
// none: the built-in credential needs no secret and its calls are the
// project's own GCP service, so a pool that lists it cannot be capped by the
// gateway, and under budget.mode: enforce the pool is refused outright
// (D1626, F8) — unless the run's own Vertex calls are the credentials
// service's rather than the job's, which is D3174's lift: the service calls
// Vertex on its own identity and the call is priced and capped as a key's, so
// there is no uncapped path to refuse (internal/runner's
// vertexServedByTheService, which reads it off the run's model path).
func PoolHasVertexMember(p Pool, creds []Credential) string {
	for _, m := range PoolMembers(p, creds) {
		if m.Type == CredentialTypeVertex {
			return m.Name
		}
	}
	return ""
}

// PoolMemberServesModel reports whether THIS member serves the model ID as
// written (F23, D1637). There is no per-member mapping: a craft names one model
// string, the routes are resolved once per run (RoutingClaudeFor), and a pool is
// admitted only if every member can be sent that same string. The member and not
// its type is the subject, because for an OpenRouter member the answer is the
// member's OWN provider's: a pool naming two providers, one whose models carry
// the stage's ID and one whose models carry another, is a pool whose second
// member cannot be sent the model at all — the run's routes send it to the first
// (gateway.routeFor, one route per model), so admitting the pool on the
// strength of a provider the member is not would be admitting a failover onto
// a route that does not exist.
//
// The two spellings are the whole of the rule:
//
//   - the credentials that reach Anthropic itself — the OAuth subscription,
//     the API key — and the Vertex credential, which serves Claude under the
//     owner's own GCP project, take Claude's own ID (the "claude-*" shape). A
//     routed model ID is not one of them: "anthropic/<id>" is the spelling a
//     route claims (CheckClaudeClaim), and a run whose pins carry it has left
//     the direct path.
//   - an OpenRouter member takes the model ID its own provider's route claims,
//     so the model must be one that member's provider serves (Providers is the
//     run's own set, already narrowed to the repository's providers). Claude
//     itself is never claimed there except through that one explicit spelling.
//
// A type neither path serves serves nothing.
func PoolMemberServesModel(m PoolMember, model string, providers map[string]ModelProvider) bool {
	switch m.Type {
	case CredentialTypeClaudeOAuth, CredentialTypeAnthropic, CredentialTypeVertex:
		return IsClaudeModel(model) && !routedSpelling(model)
	case CredentialTypeOpenRouter:
		p, ok := providers[m.Name]
		return ok && p.Matches(model)
	}
	return false
}

// routedSpelling is whether the model is written as a provider route's own ID:
// the one shape a route may claim, which is CheckClaudeClaim's own judgement and
// never a second copy of it — that function is where the shape is written, and
// the vendor prefix it is written with belongs to internal/pricing's map
// (TestRoutingHasOneResolver refuses a file that spells it again). What it reads
// for this caller is whether a pin has left the direct path at all, which is
// what makes a route's spelling a model the credentials that reach Anthropic
// cannot be sent.
func routedSpelling(model string) bool {
	return CheckClaudeClaim(model) == ""
}

// PoolModelProblems is F23's rule at config time (D1637): a pool is admitted
// only if every member serves the model ID as written, and each member that
// does not is reported by name. providers is the run's own route set — the one
// ProvidersFor narrows to a repository — because a member that would serve the
// model through a provider the repository is not admitted to is a member this
// repository has no route for. path is where the caller spells the pool (a
// pool's own name in a credentials block, or the craft's access key), so the
// problem points at the key that names it.
//
// A member of a type neither path serves is not reported here: that is
// ValidateCredentials' and the serving-path readers' own subject, and a pool
// whose members cannot be placed is refused there rather than twice.
func PoolModelProblems(p Pool, creds []Credential, model string, providers map[string]ModelProvider, path string) []Problem {
	var ps []Problem
	for _, m := range PoolMembers(p, creds) {
		if m.Path == "" || PoolMemberServesModel(m, model, providers) {
			continue
		}
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(
			"the pool lists %s, a %s credential, and a pool is admitted only if every member serves the model as written: %s does not serve %s. A craft names one model string and every member is sent it, so there is no per-member mapping — list members that all serve %s (Claude's own ID for the credentials that reach Anthropic and for %s, the provider's own ID for a route's)",
			m.Name, m.Type, m.Name, model, model, CredentialVertex)})
	}
	return ps
}
