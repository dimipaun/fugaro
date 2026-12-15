package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"os"
	"reflect"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The managed gate as `fugaro project policy publish` reads it (M3, D1012,
// spec §4.2).
//
// Why this command is in the set, and why it is the command whose rules have
// to be written rather than assumed. The node it writes is what every run of
// the project is admitted by: allow_repos decides which repositories may run
// at all, a profile's allow_repos decides which repositories the job it
// selects serves, the accounts block decides which repositories may hold which
// token, the routing block decides where a Claude call goes, and the budget
// block is the ceiling a run is held to. So the step is the shape the gate
// exists for — a document the command builds before it writes, whose whole
// effect is visible in that document — and it is also the shape that can
// WIDEN something, which is why §4.2's rule for it is a list of things that
// must not change rather than a plan a person reads: repos unchanged or
// narrower, routing unchanged, the credentials block unchanged, and --delete,
// --seed-repos and --remove-routing never admitted at all.
//
// The rules are read over the node the publish WOULD write and the node it
// replaces, never over the command line or the flags (spec §4.1 rule 2): a
// rule that read the arguments could be satisfied by spelling one change
// another way, and --seed-repos is in the list precisely because "the change,
// spelled as a flag" is what a widening is.
//
// And they come in the two shapes §4.1 asks for rather than one: the rules
// below that each judge a single member of the node, and the one rule that
// holds every member none of them judges (policyUnjudgedRefusal) — because the
// document is judged whole or it is judged by a list somebody wrote, and a
// member nobody wrote a rule for is then a member an agent's session may move.
//
// What this file does NOT do is decide whether the session may go on. That is
// initflow's own rule — whether the managed case removes this step's
// confirmation, asked with the answer these rules produced — because a command
// that restated D55's rule would be a second copy
// of it to drift from, and the second copy is the one that would widen a
// confirmation instead of narrowing it (D1026). Nor does it read the marks:
// that is the one helper every command in the set calls (managed_gate.go,
// M6, D1015/D1017/D1024/D1025), and a command that re-implemented it would be
// the drift that helper exists to prevent.

// The rules, in the words the refusal and the audit record carry. Each is a
// constant because the two readers grep for the same text: the session reads
// the rule that refused (D1023) and the owner reads it again, months later, in
// the record of a run they did not watch (D1014). Each names where it is
// written down, so an owner comparing a refusal against the design finds the
// table it came from.
//
// §4.2's first rule for this command — "a node under the deployed rules
// generation" — is deliberately NOT one of them, because both its halves are
// the command's own checks and both are asked before the gate is: the deployed
// generation is requirePolicyRules (the runs database's rules marker against
// this binary's, refused with the command's own sentence), and the read node's
// generation is refuseNewerPolicy. A rule here over the node this build would
// write could never fire — buildProjectPolicy states this binary's own
// generation — and a rule that cannot fire is worse than an absent one: every
// admission's record names the rules that ran, and an owner auditing it would
// read a check that structurally cannot fail as one that just happened to pass.
const (
	// policyReposRule is §4.2's "repos unchanged or narrower".
	policyReposRule = "repos is unchanged or narrower (spec §4.2)"
	// policyProfileRule, policyAccountsRule and policyBitbucketRule are §4.1
	// rule 5's "no widening of an allow list", once per list the node carries.
	// They are separate rules rather than one because the refusal has to say
	// WHICH list grew: a profile's scope, an account's repositories and the
	// bitbucket token's reach are three different things a widening grants.
	policyProfileRule   = "no profile admits a repository it did not admit before (spec §4.1 rule 5)"
	policyAccountsRule  = "no account admits a repository it did not admit before (spec §4.1 rule 5)"
	policyBitbucketRule = "no bitbucket token entry admits a repository it did not admit before (spec §4.1 rule 5)"
	// policyRoutingRule and policyCredentialsRule are §4.2's other two
	// unchangeable members: where a model call goes, and how the cascade that
	// may pay for one behaves.
	policyRoutingRule = "routing is unchanged (spec §4.2)"
	// policyRoutingTableRule is the one thing the routing rule above lets a
	// session do: publish the first routing table of a project, when it sends
	// every Claude call to Anthropic and to nothing else.
	policyRoutingTableRule = "a first routing table sends Claude calls only to Anthropic and its own accounts (spec §4.2)"
	policyCredentialsRule  = "the credentials block is unchanged (spec §4.2)"
	// policyCapRule is §4.1 rule 6: no increase of a cap, whichever command it
	// is. The rule's own words are the spec's body sentence, and it reads the
	// budget block's four ceilings and the orchestrator's guardrails together
	// (policyCeilingMembers): the spawn rates, the batch size and the running
	// cap bound how much work a project's orchestrator sets going at once, which
	// is a cap this rule refuses to see raised for the same reason a per-run
	// dollar ceiling is.
	policyCapRule = "no cap is raised (spec §4.1 rule 6)"
	// policyUnjudgedRule is §4.1 rule 2's fail-closed half, and the one rule
	// that reads the whole node rather than one member of it: every member the
	// rules above do not judge is unchanged, whatever it is. It is what makes
	// this command's rules a gate rather than a list — see
	// policyUnjudgedRefusal for why the question cannot be asked of a list of
	// members.
	policyUnjudgedRule = "every member of the node that no rule of this gate judges is unchanged (spec §4.1 rule 2)"
	// The three flags §4.2 names as never admitted. They are rules and not a
	// check on the arguments for the reason the rules above are read off the
	// node: what is refused is the effect, and the effect of --seed-repos is an
	// allow-list that grows.
	policyDeleteRule      = "--delete is never admitted (spec §4.2)"
	policySeedReposRule   = "--seed-repos is never admitted (spec §4.2)"
	policyRoutingFlagRule = "--remove-routing is never admitted (spec §4.2)"
)

// ruleSaid is one rule's refusal: the rule first, in its own words, and then
// what fired. One function so the sentence the session reads and the record
// the owner keeps carry the rule in the same position, which is what lets an
// owner grep a refusal out of a day of records.
func ruleSaid(rule, detail string) string { return rule + ": " + detail }

// policyPublishVerdict is the gate's verdict over the node a publish would
// write: every rule read over the exact bytes that would be written, against
// the node those bytes replace. It is built here rather than in project_cmd.go
// so the rules sit beside their own words, and it is built BEFORE the first
// write and before any argument of a write is prepared (D1021).
//
// An unreadable or undecodable document never reaches this function: the
// command's own reads refuse it first (readPolicyNode, refuseNewerPolicy,
// publishedPolicyOf), which is the fail-closed direction the gate's own type
// documents — "no verdict" must never read as "admitted".
func policyPublishVerdict(old, pol *projectpolicy.Policy, body []byte, seedRepos, removeRouting bool) managedmode.Converge {
	var passed, refused []string
	judge := func(rule, refusal string) {
		if refusal == "" {
			passed = append(passed, rule)
			return
		}
		refused = append(refused, refusal)
	}
	judge(policyReposRule, policyReposRefusal(old, pol))
	judge(policyProfileRule, policyProfileRefusal(old, pol))
	judge(policyAccountsRule, policyAccountsRefusal(old, pol))
	judge(policyBitbucketRule, policyBitbucketRefusal(old, pol))
	judge(policyRoutingRule, policyRoutingRefusal(old, pol))
	judge(policyCredentialsRule, policyCredentialsRefusal(old, pol))
	judge(policyRoutingTableRule, policyRoutingTableRefusal(old, pol))
	judge(policyCapRule, policyCapRefusal(old, pol))
	judge(policyUnjudgedRule, policyUnjudgedRefusal(old, pol))
	if seedRepos {
		refused = append(refused, ruleSaid(policySeedReposRule, "the flag re-seeds allow_repos from this machine's own repositories and the shared config, so the list it writes is the list this machine happens to hold: a publish never re-adds a name an operator removed"))
	}
	if removeRouting {
		refused = append(refused, ruleSaid(policyRoutingFlagRule, "the flag drops the published routing block, and that block is where a project's Claude calls are sent"))
	}
	if len(refused) > 0 {
		return managedmode.ConvergeRefused(body, refused)
	}
	return managedmode.ConvergeAdmitted(body, passed)
}

// policyDeleteVerdict is the gate's verdict over a removal. It is refused by
// construction: a removal changes what every run of the project is admitted by
// exactly as much as a publish does, and it is the owner's own decision. The
// document it names is the node AS IT WAS READ — the one the deletion would
// remove — because that is the document an owner comparing a record against
// the database is looking at (D1022's digest is over the bytes the gate read).
func policyDeleteVerdict(raw []byte) managedmode.Converge {
	return managedmode.ConvergeRefused(raw, []string{
		ruleSaid(policyDeleteRule, "the published node is what every run of the project is admitted by, so removing it is the owner's own decision and not one a plan can stand in for"),
	})
}

// policyReposRefusal is §4.2's rule over the node's own allow-list. A publish
// with no node to replace has no "narrower" answer at all: nothing admitted
// before, everything the list names admitted after, so it is refused — the
// same fail-closed answer --seed-repos gets, and for the same reason, since a
// first publish IS a seed.
func policyReposRefusal(old, pol *projectpolicy.Policy) string {
	if old == nil {
		return ruleSaid(policyReposRule, "there is no published node for this list to be unchanged or narrower than, so every repository it names would be admitted where none was")
	}
	if e := widenedAllowList(old.AllowRepos, pol.AllowRepos); e != "" {
		return ruleSaid(policyReposRule, fmt.Sprintf("%s is admitted by no entry of the published list", e))
	}
	return ""
}

// policyProfileRefusal is §4.1 rule 5 over the profiles block, which is the
// example the rule itself names: a profile that admits one more repository
// than it did is one more repository whose runs hold whatever that profile
// mounts. A profile the published node does not define at all is refused by
// the same answer — everything it admits is newly admitted.
func policyProfileRefusal(old, pol *projectpolicy.Policy) string {
	for _, name := range slices.Sorted(maps.Keys(pol.Profiles)) {
		if e := widenedAllowList(profileAllowRepos(old, name), pol.Profiles[name].AllowRepos); e != "" {
			return ruleSaid(policyProfileRule, fmt.Sprintf("profiles.%s admits %s, which the published block did not", name, e))
		}
	}
	return ""
}

// policyAccountsRefusal is the same rule over the accounts block: it is what
// bounds the token a run of that account's job holds, so one more repository
// in an account's list is one more repository that token may be used by. An
// entry the node's own allow_repos admits is no widening: every account serves
// every admitted repository (D4206), and that list is judged by the repos rule.
func policyAccountsRefusal(old, pol *projectpolicy.Policy) string {
	for _, name := range slices.Sorted(maps.Keys(pol.Accounts)) {
		if e := widenedAllowList(accountAllowRepos(old, name), pol.Accounts[name].Reach()); e != "" && !projectpolicy.AdmitRepo(pol.AllowRepos, e) {
			return ruleSaid(policyAccountsRule, fmt.Sprintf("accounts.%s admits %s, which the published block did not", name, e))
		}
	}
	return ""
}

// policyBitbucketRefusal is the same rule over the bitbucket token's block:
// the block is the token's whole reach, so an entry that grew is a credential
// that reaches one more workspace or repository.
func policyBitbucketRefusal(old, pol *projectpolicy.Policy) string {
	if e := widenedAllowList(bitbucketAllowRepos(old), bitbucketAllowRepos(pol)); e != "" {
		return ruleSaid(policyBitbucketRule, fmt.Sprintf("%s is admitted by no entry of the published block", e))
	}
	return ""
}

// policyRoutingRefusal is §4.2's routing rule: the block decides where a
// Claude call goes, so any difference at all — a destination added, a switch
// turned off, a model list that moved — is refused. --remove-routing is the
// flag that would do one of those on purpose, and it has its own rule.
func policyRoutingRefusal(old, pol *projectpolicy.Policy) string {
	if reflect.DeepEqual(routingOf(old), routingOf(pol)) {
		return ""
	}
	return ruleSaid(policyRoutingRule, fmt.Sprintf("the published block is %s and this publish writes %s", routingText(routingOf(old)), routingText(routingOf(pol))))
}

// policyRoutingTableRefusal judges the routing table and the pools it names, the
// two members the unjudged rule would otherwise close the gate on. A table that
// is unchanged passes. A table where none was published passes only when no
// source can send a call anywhere but Anthropic (a pool of the project's own
// Claude accounts, or the project's Anthropic key) and every pool member is one
// of those credentials, so the write cannot widen where a call goes. Changing a
// table that is already published stays the owner's own write.
func policyRoutingTableRefusal(old, pol *projectpolicy.Policy) string {
	oldTable, oldPools := tableOf(old)
	newTable, newPools := tableOf(pol)
	if reflect.DeepEqual(oldTable, newTable) && reflect.DeepEqual(oldPools, newPools) {
		return ""
	}
	if len(oldTable.Entries) > 0 || len(oldTable.Pools) > 0 || len(oldPools) > 0 {
		return ruleSaid(policyRoutingTableRule, "a routing table is already published and this publish changes it")
	}
	for _, e := range newTable.Entries {
		for _, src := range e.Chain {
			if src.Kind != routing.KindPool && src.Kind != routing.KindAnthropic {
				return ruleSaid(policyRoutingTableRule, fmt.Sprintf("%s routes to a source of kind %s", e.Match, src.Kind))
			}
		}
	}
	kinds := map[string]string{}
	for _, c := range pol.CraftCredentials {
		kinds[c.Name] = c.Type
	}
	for _, pools := range [][]config.Pool{newPools, newTable.Pools} {
		for _, p := range pools {
			for _, m := range p.Members {
				if t := kinds[m]; t != config.CredentialTypeClaudeOAuth && t != config.CredentialTypeAnthropic {
					return ruleSaid(policyRoutingTableRule, fmt.Sprintf("pool %s holds %s, which is not a Claude account or an Anthropic key", p.Name, m))
				}
			}
		}
	}
	return ""
}

// tableOf is a node's routing table and its craft pools, empty for no node.
func tableOf(p *projectpolicy.Policy) (projectpolicy.ModelRouting, []config.Pool) {
	if p == nil {
		return projectpolicy.ModelRouting{}, nil
	}
	var t projectpolicy.ModelRouting
	if p.ModelRouting != nil {
		t = *p.ModelRouting
	}
	return t, p.CraftPools
}

// policyCredentialsRefusal is §4.2's credentials rule: the block says how the
// cascade behaves once routing turns it on, so a publish that changed it would
// change how a run reaches for another credential — and whether it may spend a
// paid tier — without touching a route.
func policyCredentialsRefusal(old, pol *projectpolicy.Policy) string {
	if reflect.DeepEqual(credentialsOf(old), credentialsOf(pol)) {
		return ""
	}
	return ruleSaid(policyCredentialsRule, "the block this publish would write is not the block the published node carries")
}

// policyCapRefusal is §4.1 rule 6, decided by policyLoosening: the same
// comparison `settings set` decides its own typed confirmation with, so a
// widening this door refuses is a widening that door refuses too — and the
// refusal names the member, because "a cap was raised" is not an answer an
// owner can act on. The comparison reads the node's budget block and its
// orchestrator block (policyCeilingMembers), so a publish that raises a spawn
// rate or a running cap is refused here rather than left to the unjudged rule
// below: a member a rule reads is a member this gate judges, and the two doors
// that write a node then ask the same question about the same member.
func policyCapRefusal(old, pol *projectpolicy.Policy) string {
	loosening := policyLoosening(old, pol)
	if len(loosening) == 0 {
		return ""
	}
	what := fmt.Sprintf("%s from %s to %s", loosening[0].Member, loosening[0].Was, loosening[0].Now)
	if len(loosening) > 1 {
		what += fmt.Sprintf(", and %d more member(s)", len(loosening)-1)
	}
	return ruleSaid(policyCapRule, what)
}

// policyUnjudgedRefusal is the rule that closes this gate over every member the
// rules above do not read, and it is the rule that makes this command's rules a
// gate at all (spec §4.1 rule 2).
//
// Why the question is asked of the whole node and not of a list of members.
// Each rule above judges one member, and a gate that judged only the members
// someone remembered to write down is a gate a session steps around by editing
// one nobody did: review_floor, a provider's base_url, the image catalog, the
// Bitbucket API roots, a profile's secrets, the price overrides — the node
// carries sixteen members and no reader of one rule would notice the other
// fifteen. The one member no list can name is the one a later release adds to
// projectpolicy.Policy, and that is the case that decides the shape here: a
// rule written as a list is a rule that silently stops covering the node the
// day the node grows, while a comparison of the two nodes minus the judged
// members covers whatever the node holds, named or not. A rule added above for
// a new member therefore only has to take that member out of this comparison;
// it never has to remember to add one — and forget the subtraction instead, and
// the member it judges is simply still covered here.
//
// §4.1's own preamble is the rule in one sentence: a field the gate does not
// know is a refusal, never a pass. A member this build's Policy DOES know and
// no rule here reads is the same field one release earlier.
//
// The comparison is over the two documents and never over the two Go values: a
// policy decoded from the database and a policy built from the config file are
// the same document, and they are not the same struct. config's carriers keep
// unexported mirrors of what the FILE wrote (`allowReposWritten`,
// `allowDataToWritten`), a decode off the node sets none of them and a load of
// a file that writes `allow_repos` in a profile sets it, so a reflect.DeepEqual
// of the two structs would refuse a publish whose nodes are byte for byte the
// same — every publish from a config that writes a profile's allow_repos, the
// routine case, refused as a change nobody made. What is compared instead is
// the member map of each node's own JSON, which is what the record's digest is
// taken over (D1022) and what a run reads: the document is the artifact.
func policyUnjudgedRefusal(old, pol *projectpolicy.Policy) string {
	changed, err := unjudgedMemberChanges(old, pol)
	if err != nil {
		// A comparison that could not be made is not a pass. It is the same
		// answer every unreadable read of this command gets: the node to be
		// written holds a member nobody judged, and nobody can say it did not
		// change.
		return ruleSaid(policyUnjudgedRule, fmt.Sprintf("the node this publish would write cannot be compared against the one it replaces (%v), so no member of it was judged", err))
	}
	if len(changed) == 0 {
		return ""
	}
	return ruleSaid(policyUnjudgedRule, fmt.Sprintf("this publish would write a different %s than the node it replaces, and no rule of this gate reads it: a coding agent's session writes what these rules judged, so the project's owner publishes this at their own terminal", safetext.FieldListLine(changed)))
}

// unjudgedMemberChanges names the members of the node this publish would write
// that are not what the node it replaces holds, once the members the rules
// above judge are taken out of both. A member only one of the two nodes carries
// is a change like any other: it is the shape a member ADDED by this release
// takes (image_catalog, verifier_accounts), and reading it as "nothing to
// compare" would admit exactly the member whose absence the older node proves
// was never judged by anybody.
func unjudgedMemberChanges(old, pol *projectpolicy.Policy) ([]string, error) {
	was, err := policyMemberMap(policyWithoutJudgedMembers(old))
	if err != nil {
		return nil, err
	}
	now, err := policyMemberMap(policyWithoutJudgedMembers(pol))
	if err != nil {
		return nil, err
	}
	names := make(map[string]bool, len(was)+len(now))
	for name := range was {
		names[name] = true
	}
	for name := range now {
		names[name] = true
	}
	out := make([]string, 0, len(names))
	for name := range names {
		if !reflect.DeepEqual(was[name], now[name]) {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// policyWithoutJudgedMembers is a node with every member the rules above judge
// replaced by its zero value, so that what is left is exactly what no rule of
// this gate reads: the budget block (the four ceilings policyLoosening
// compares), the node's own allow_repos, each profile's allow_repos, the
// accounts block (an entry carries nothing but the list that rule reads), the
// bitbucket token's allow_repos — and not its proxy switch, which no rule reads
// and which is therefore still held to equality below — the routing block, the
// credentials block and the orchestrator block (its five counts and the two
// class models, the guardrails policyLoosening compares as caps).
//
// The orchestrator block is taken out whole and not member by member because
// every member it can carry is judged: the two class models are one member each
// (policyDecisionModelMember) and the five counts are the rest, so there is no
// member of the block left for this comparison to hold on its own — the node's
// decoder and the local config's loader both hold it to policy.ValidOrchestrator,
// which knows the two classes and refuses a third.
//
// A nil node is the zero policy: a project with nothing published has no member
// for any of them to be unchanged, which is the answer policyReposRefusal gives
// this door first and the answer this one gives it too.
func policyWithoutJudgedMembers(p *projectpolicy.Policy) projectpolicy.Policy {
	var out projectpolicy.Policy
	if p == nil {
		return out
	}
	out = *p
	out.Budget = projectpolicy.Budget{}
	out.AllowRepos = nil
	out.Profiles = profilesWithoutAllowRepos(p.Profiles)
	out.Accounts = nil
	out.BitbucketToken = bitbucketTokenWithoutAllowRepos(p.BitbucketToken)
	out.Routing = nil
	out.ModelRouting = nil
	out.CraftPools = nil
	out.Credentials = nil
	out.Orchestrator = nil
	return out
}

// policyMemberMap is a node as the document it is: each member's name to the
// value it carries, through encoding/json, so that what the comparison above
// sees is what a reader of the node sees and never how this build happens to
// hold it.
func policyMemberMap(p projectpolicy.Policy) (map[string]any, error) {
	b, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(b, &doc); err != nil {
		return nil, err
	}
	return doc, nil
}

// profilesWithoutAllowRepos and bitbucketTokenWithoutAllowRepos take the one
// judged member out of the two blocks that carry an unjudged one beside it: a
// profile's cpu, memory, timeout_class and secrets are no rule's business
// above, and the token block's proxy switch is no rule's either, so both stay
// in the comparison. The entries are copied rather than emptied in place — the
// caller's policy is the one the command goes on to write.
func profilesWithoutAllowRepos(in map[string]projectpolicy.Profile) map[string]projectpolicy.Profile {
	if in == nil {
		return nil
	}
	out := make(map[string]projectpolicy.Profile, len(in))
	for name, pr := range in {
		pr.AllowRepos = nil
		out[name] = pr
	}
	return out
}

func bitbucketTokenWithoutAllowRepos(t *projectpolicy.BitbucketToken) *projectpolicy.BitbucketToken {
	if t == nil {
		return nil
	}
	out := *t
	out.AllowRepos = nil
	return &out
}

// widenedAllowList is the one predicate behind every "no widening of an allow
// list" rule (spec §4.1 rule 5): the first entry of now that no entry of old
// admits, or "" when the list did not grow. It is asked with the project's own
// matcher rather than compared as text, so an entry spelled as a pattern that
// admits more than the pattern it replaces — a segment wildcard, or the "*"
// that admits every repository — is caught rather than read as a rename. The
// answer is the entry itself so the refusal can name what would have been
// admitted.
func widenedAllowList(old, now []string) string {
	for _, entry := range now {
		if !projectpolicy.AdmitRepo(old, entry) {
			return entry
		}
	}
	return ""
}

// profileAllowRepos, accountAllowRepos and bitbucketAllowRepos read one entry
// of each list off a node that may not have it: a policy that is not
// published at all is nil, and a block the node does not carry is the empty
// list — which is what makes "the published node admitted nothing here" the
// answer for a member that appeared.
func profileAllowRepos(p *projectpolicy.Policy, name string) []string {
	if p == nil {
		return nil
	}
	return p.Profiles[name].AllowRepos
}

func accountAllowRepos(p *projectpolicy.Policy, name string) []string {
	if p == nil {
		return nil
	}
	return p.Accounts[name].Reach()
}

func bitbucketAllowRepos(p *projectpolicy.Policy) []string {
	if p == nil || p.BitbucketToken == nil {
		return nil
	}
	return p.BitbucketToken.AllowRepos
}

func routingOf(p *projectpolicy.Policy) *projectpolicy.Routing {
	if p == nil {
		return nil
	}
	return p.Routing
}

func credentialsOf(p *projectpolicy.Policy) *projectpolicy.Credentials {
	if p == nil {
		return nil
	}
	return p.Credentials
}

// policyPublishGate is the gate this command reads: the project's own for a
// coding agent's session, and the zero gate — which refuses nothing and reads
// nothing — for anybody else's.
//
// Why a person's session reads nothing at all. The gate exists to replace the
// confirmation a coding agent cannot give; a person at a terminal gives it
// themselves, and their own decision is the record of it. So their run builds
// no client and makes no call: a transient storage or Resource Manager failure
// must not stop a publish that is not the gate's business, and an ordinary
// installation must not start paying for a property that is false there
// (D1025).
//
// Why the marks are read AFTER openProjectBudget: the ownership question
// (D1017) is asked by that call with the command's own words for what it
// declined to do, and a database this installation may not write has no
// business clearing anything. The helper asks it again for a managed project
// and writes nothing either way.
//
// Why an installation whose clients cannot be built reads no mark at all. The
// marks live in GCS and Resource Manager, so a config with no endpoints for
// them is a project this program cannot even ask about — and not one it has
// proved is managed. That is the fail-closed direction twice over: the zero
// gate admits nothing, so the removal keeps its refusal and the publish goes on
// as the edit it is (D3425) — which is what an installation that predates the
// endpoints block (or that never configured the cloud half) read before this
// design existed. Failing the command instead would replace a refusal an
// operator can act on with a sentence about endpoints the session has no
// business reading, and the gate is consulted in a coding agent's session only,
// so nothing else in this command's behaviour can depend on it.
func policyPublishGate(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, agent string) (managedGate, error) {
	if agent == "" {
		return managedGate{}, nil
	}
	clients, err := newInitClients(ctx, lc)
	if err != nil {
		return managedGate{}, nil
	}
	return readManagedGate(ctx, managedGateEnv{lc: lc, s: clients.Storage, crm: clients.CRM, db: db}, managedGateFacts{
		Subcommand:  "project policy publish",
		Argv:        os.Args[1:],
		Declined:    "nothing was published",
		AgentMarker: agent,
	})
}

// publishAgentRefusal is the refusal a coding agent's session reads at this
// command's removal: taking the policy away changes what every run of the
// project is admitted by, an irreplaceable delete is refused to a session
// (D3430), and the sentence names what would have gone.
//
// policyPublishProceed's removal branch is its only reader: a publish proceeds
// whatever the gate answered (D3425) — the second read that finds the mark
// revoked included (D1024) — so no other path refuses with it.
func publishAgentRefusal(agent string) error {
	return userErr("nothing was removed: fugaro project policy publish --delete removes the policy every run of the project is admitted by, which is a person's: %s", initflow.AgentRefusal(agent))
}

// policyPublishProceed is whether the session may go on and what it reads
// about it: initflow's own rule — does the managed case remove this step's
// confirmation — asked with the gate's answer, and initflow's own sentence for
// the one case in which a step in a coding agent's session proceeds. A person's
// session is touched by neither.
//
// removal is which of the command's two writes this is. A publish is an edit
// and a session's to make (D3425, D3424), so it proceeds whatever the gate
// answered — including the zero gate of a project the read did not prove is
// managed, which is where the gate admits nothing. A removal is never an
// agent's: it is refused here, and only a gate that admitted it (which no rule
// of the gate does today) would print the sentence that it proceeded.
func policyPublishProceed(agent string, out io.Writer, m initflow.Managed, removal bool) error {
	if agent == "" {
		return nil
	}
	if removal && !m.Removes() {
		return publishAgentRefusal(agent)
	}
	if m.Removes() {
		fmt.Fprintln(out, initflow.AgentProceeded(agent))
	}
	return nil
}
