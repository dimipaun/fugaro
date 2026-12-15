package projectpolicy

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
)

// Account is one Claude account's entry of the policy's accounts block: which
// repositories its token may be used by (design project-named-oauth-tokens
// §4.1, D3). It is the policy's answer to a question a shared job cannot ask
// any other way: the job's profile is shared by every repository admitted to
// it, so the repositories an account's token may reach must be a fact of the
// node every run of that job reads, not of a per-repository document.
//
// It carries the account's own repositories and nothing else — no secret, no
// value. The token's logical name is a pure function of the account's name
// (config.ClaudeAccountSecret), and the node is readable by every run token of
// the job (§5(2)).
//
// The list is the account's OWN allow_data_to, and never a union of it with a
// profile's or a repository's account list: the account is the credential, and
// its own data rule is the whole of its reach (docs/no-repo-credential-tie,
// D3800/D3801). An entry may be empty: an account that serves nobody is a state
// a node may state (D3807), and Reach answers it as the empty list.
//
// The retired allow_repos a release-behind writer published is not a member of
// this record: it is read at decode and folded into AllowDataTo (accountOf,
// R6), so a node the release behind wrote reads as the account it names and no
// caller holds a second spelling. The node carries allow_data_to alone from
// version 15 (MarshalJSON is the struct's own tag), and the bump is what makes
// a job image of the release behind refuse such a node by version rather than
// by the member it does not know (D3802).
type Account struct {
	// AllowDataTo are the canonical repositories (Canonical) whose runs may use
	// this account's token, spelled the way the account's own record spells
	// them. It is the one member this release writes, and the one Reach answers.
	AllowDataTo []string `json:"allow_data_to"`
}

// Reach is the repositories this account may serve: its own allow_data_to.
//
// It is the one reader of the record, so no caller picks a member itself. The
// allow_repos mirror a release-behind writer published is folded in at decode
// (accountOf), which is why this has no fallback: by the time a caller holds an
// Account, which spelling the node carried no longer matters.
func (a Account) Reach() []string { return a.AllowDataTo }

// NewAccount is the one writer of the record: it sets the account's own
// allow_data_to, cloned so the record never shares a backing array with the
// slice the caller passed. Every derivation builds through it.
func NewAccount(list []string) Account {
	return Account{AllowDataTo: slices.Clone(list)}
}

// RepoAccount is one repository's own account list: the local config's
// repos.<owner/name>.claude_accounts key, as this block's derivation reads it.
// It is the second source of the accounts block, beside the profiles, and it
// exists because a profile is not the only kind of job a repository's runs
// land on.
//
// A profile's job is shared by every repository the profile admits, so the
// accounts its runs may use are a fact of the profile. A repository whose runs
// are NOT on a profile job — a per-repository job, which is every repository
// of a provider with no shared job (Bitbucket) and every repository no
// workflow sends to one — has no profile to name its accounts in, and while
// this block was derived from the profiles alone such a repository had no way
// to be admitted to an account at all: the block carried no entry for its
// account, so the credentials service's intersection (credsvc's
// admittedAccounts) was empty, the cascade offered no candidate and every
// model call of such a run was answered 503 state_unavailable.
//
// The key is the repository as the local config spells it (owner/name, the
// same spelling a claude_accounts allow_data_to entry and a profile's
// allow_repos are matched against), which is what the coverage check below is
// decided on.
type RepoAccount struct {
	// Provider is the git provider kind the repository's own repos entry names
	// (config.Providers). It qualifies the repository into the canonical name
	// this block publishes, exactly as a profile's provider qualifies the
	// allow_data_to of the accounts it names — an entry of this block is
	// provider-qualified, and nothing else in the local config says which
	// provider a per-repository job's runs are. An entry that names accounts
	// without one is refused (providerRequired) rather than qualified by a
	// guess.
	Provider string
	// Accounts are the account names this repository's own runs may be served
	// by, in the order the file writes them.
	Accounts []string
}

// accountCarrier is an accounts entry as a node may spell it: this release's
// allow_data_to, and the retired allow_repos a release-behind writer published
// (D3800). A reader takes allow_data_to where the node states one, else the
// mirror (R6) — accountOf is that reading — and Account is the record it
// builds, so no caller chooses between the two spellings. It is a carrier and
// not the record for the reason accountMembers gives below: the node's spelling
// is the carrier's, the reader's answer is Account's.
type accountCarrier struct {
	AllowDataTo []string `json:"allow_data_to"`
	AllowRepos  []string `json:"allow_repos"`
}

// accountMembers is the member names an accounts entry is spelled with, read
// from the carrier's own json tags the way profileMembers is (carrierMembers),
// so a member the node may carry is held to its spelling without a second list.
var accountMembers = carrierMembers(reflect.TypeOf(accountCarrier{}))

// accountOf is the record one node entry reads as: the account's own
// allow_data_to where the entry states the member, else the allow_repos mirror
// the release behind wrote it with (R6). What decides is the member's presence
// and never its length — an entry that states an empty (or null) allow_data_to
// beside a mirror states an account that serves nobody (D3807), and reading the
// mirror there would widen a reach past the word the node wrote. It is the one
// fold, so the record a caller holds is the account's list whatever spelling the
// node used.
func accountOf(c accountCarrier, statesAllowDataTo bool) Account {
	if statesAllowDataTo {
		return Account{AllowDataTo: c.AllowDataTo}
	}
	return Account{AllowDataTo: c.AllowRepos}
}

// decodeAccountBlock reads the accounts block off the node, refusing a key
// inside an entry that this Fugaro does not know, for the reason
// decodeProfileBlock gives for the profiles block: a misspelt key here is not
// a dropped field but an enforced one gone quiet. A misspelt allow_data_to
// decodes to the nil slice, and what a run then holds is an account whose list
// of repositories is empty — the gate the job's token is bounded by, absent
// while the node appears to state it (an empty list is itself legal, D3807, so
// a dropped one is silent). Unknown *top-level* keys keep the P8 tolerance; a
// newer field inside an entry bumps Version, which is what refuses a node this
// binary cannot read.
//
// An entry decodes whether it carries allow_data_to, the retired allow_repos,
// or both: this release writes allow_data_to alone, and the release behind
// wrote only allow_repos, which accountOf folds in (R6) when the entry states
// no allow_data_to at all — a stated one wins even when it is empty.
//
// The member names are held to the documented spelling too
// (checkMemberNames' duplicate half, plus spelledMember against
// accountMembers): encoding/json folds case, so a strict decode alone would
// read {"allow_data_to": [...], "Allow_Data_To": null} as whichever of the two
// the document wrote last.
func decodeAccountBlock(raw json.RawMessage) (map[string]Account, error) {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("projectpolicy: accounts: %w", err)
	}
	// The block's own keys, duplicates included, before the map above has
	// folded them away: a key written twice is read as the last of the two, so
	// a repeated account is one whose list this reader never saw.
	names, err := objectMemberNames(raw)
	if err != nil {
		return nil, fmt.Errorf("projectpolicy: accounts: %w", err)
	}
	if err := checkNoDuplicateNames("accounts", names); err != nil {
		return nil, fmt.Errorf("projectpolicy: %w", err)
	}
	out := make(map[string]Account, len(entries))
	for _, name := range sortedStringKeys(entries) {
		dec := json.NewDecoder(bytes.NewReader(entries[name]))
		dec.DisallowUnknownFields()
		var carrier accountCarrier
		if err := dec.Decode(&carrier); err != nil {
			return nil, fmt.Errorf("projectpolicy: accounts.%s: %w", name, err)
		}
		members, err := objectMemberNames(entries[name])
		if err != nil {
			return nil, fmt.Errorf("projectpolicy: accounts.%s: %w", name, err)
		}
		if err := checkNoDuplicateNames("accounts."+name, members); err != nil {
			return nil, fmt.Errorf("projectpolicy: %w", err)
		}
		if err := checkWrittenAccountFields(name, entries[name]); err != nil {
			return nil, err
		}
		out[name] = accountOf(carrier, slices.Contains(members, "allow_data_to"))
	}
	return out, nil
}

// checkWrittenAccountFields applies the account rule that reads the written
// document rather than the decoded value: the spelling of an entry's members.
// It is decodeAccountBlock's twin of checkWrittenProfileFields, in the same
// shape and for the same reason — a name that differs only in case is matched
// by encoding/json and by nothing else here, so a misspelt allow_data_to leaves
// the nil slice, and what a run then holds is an account whose list of
// repositories is empty while the node appears to state it.
//
// An entry this function cannot read as an object is an error, exactly as it is
// in checkWrittenProfileFields, and never a check that quietly does not run: a
// spelling check skipped for the entry it was written for is the check a
// case-folded or misspelt member walks past, which is the whole failure the
// check exists to stop. Through Decode the error is unreachable — the strict
// decode above refuses anything that is not an object first — and it is
// returned anyway, because a check that depends on another one running first is
// a check a later change to that one can silently disable.
func checkWrittenAccountFields(name string, raw json.RawMessage) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return fmt.Errorf("projectpolicy: accounts.%s: %w", name, err)
	}
	for _, member := range memberNames(fields) {
		known := spelledMember(accountMembers, member)
		if known == member {
			continue
		}
		if known == "" {
			// Unreachable through Decode: the strict decode above refuses a
			// name no member answers to. Kept so this function holds on its
			// own too.
			return fmt.Errorf("projectpolicy: accounts.%s: unknown field %q", name, member)
		}
		return fmt.Errorf("projectpolicy: accounts.%s.%s: an account entry's members are spelled as the policy spells them — write %s. A name that differs only in case is read by the decoder and not by this document's own checks, so the list it names would be the one the decoder read", name, member, known)
	}
	return nil
}

// accountPatternVersion is the policy version from which an account's reach may
// be a workspace pattern (D3935, D3937). It is a literal rather than Version so
// a reader one step behind (ReadsVersion) holds a node to that node's own rule:
// a version-13 node keeps exact reach, and only a node written at 14 carries
// the pattern grammar. Removing this version key is the owner's go read
// backwards.
const accountPatternVersion = 14

// validAccounts checks the accounts block, entry by entry: each key an account
// name, and each value a list of provider-qualified repositories. From
// accountPatternVersion an entry may also be a workspace pattern with a literal
// provider and owner ("bitbucket/ws/*", D3935, D3937), which is how one account
// serves a whole workspace; version is the number on the node being read, so a
// node below 14 keeps the exact list the release behind enforced.
//
// An empty list is legal on the READ path (D3807): an account that serves nobody
// is a state the node may state, and one it must not stall an update over. The
// WRITE path still refuses it (strict): DeriveOwnAccounts leaves an emptied
// account out of the block rather than publishing an entry for it, so a node
// this release writes carrying one is a derivation that went wrong, and the
// publisher's gate names it.
//
// The rules that remain are about the account's list being the *answer* to "may
// this token be used by this repository", and each one is a way of losing that
// answer rather than stating it:
//
//   - the forms that admit every repository at a stroke are refused at every
//     version, because the list is the account's own data rule (D3) and any of
//     them is its opposite: the bare "*", a wildcard provider ("*/ws/*") and a
//     wildcard owner ("bitbucket/*/*"), the last two on top of the workspace
//     pattern below;
//   - below accountPatternVersion a wildcard is refused outright: the release
//     behind has no pattern grammar, so a pattern is a form its reader refuses
//     whether or not the node's number is one it knows (F5), and this reader
//     holds a node below 14 to the same rule;
//   - an entry that is not a canonical, provider-qualified repository name is a
//     repository nothing matches: MatchRepo compares segment against segment,
//     and a two-segment "acme/app" would name no repository this reader could
//     look up.
//
// Both spellings are held to the same rules, because a release-behind node
// states its list as allow_repos and this release's node states it as
// allow_data_to: a node whose list carries a refused form or a duplicate is
// refused here rather than read as one whose account reaches nothing.
func validAccounts(accounts map[string]Account, strict bool, version int) error {
	patternAllowed := version >= accountPatternVersion
	for _, name := range sortedStringKeys(accounts) {
		at := fmt.Sprintf("projectpolicy: accounts.%s", name)
		if msg := config.ValidClaudeAccountRef(name); msg != "" {
			return fmt.Errorf("%s: %s", at, msg)
		}
		acct := accounts[name]
		if strict && len(acct.Reach()) == 0 {
			return fmt.Errorf("%s.allow_data_to: an account's list is empty (a written null reads the same way), and an account that serves nobody is left out of the block rather than published: name the repositories this token may be used by, or leave the account out", at)
		}
		seen := map[string]bool{}
		for i, repo := range acct.Reach() {
			if err := ValidPattern(repo); err != nil {
				return fmt.Errorf("%s.allow_data_to[%d]: %w", at, i, err)
			}
			if strings.Contains(repo, "*") {
				if !patternAllowed {
					return fmt.Errorf("%s.allow_data_to[%d]: %q carries a wildcard, and an account's list is exact below policy version %d: it names the repositories whose runs may use that token, and a wildcard admits every repository at a stroke. Write the repositories themselves", at, i, repo, accountPatternVersion)
				}
				if err := validReachPattern(repo); err != nil {
					return fmt.Errorf("%s.allow_data_to[%d]: %w", at, i, err)
				}
			}
			if seen[repo] {
				return fmt.Errorf("%s.allow_data_to[%d]: %q is listed twice; list each repository once", at, i, repo)
			}
			seen[repo] = true
		}
	}
	return nil
}

// validReachPattern holds one workspace-pattern reach entry (version 14 and
// above, D3935, D3937) to the shape an account's list may carry: a literal
// provider and a literal owner, with "*" inside the repository segment alone,
// as in "bitbucket/ws/*". The three forms that admit every repository — the
// bare "*", a wildcard provider ("*/ws/*") and a wildcard owner
// ("bitbucket/*/*") — are refused here, at every version, because an account's
// list names the repositories whose runs may use that token and each of the
// three is every repository at a stroke.
//
// It is called only for an entry ValidPattern already accepted, so a non-"*"
// entry names at least a provider and an owner (ValidPattern's segment floor).
func validReachPattern(repo string) error {
	if repo == "*" {
		return fmt.Errorf("%q admits every repository at a stroke, and an account's list names the repositories whose runs may use that token. Write a workspace pattern with a literal provider and owner, as in \"bitbucket/ws/*\"", repo)
	}
	segs := strings.Split(repo, "/")
	if strings.Contains(segs[0], "*") {
		return fmt.Errorf("%q has a wildcard in its provider segment, and an account's list names the repositories whose runs may use that token: write a literal provider, as in \"bitbucket/ws/*\"", repo)
	}
	if strings.Contains(segs[1], "*") {
		return fmt.Errorf("%q has a wildcard in its owner segment, and a wildcard owner admits every workspace: write a literal owner, as in \"bitbucket/ws/*\"", repo)
	}
	return nil
}

// validProfileAccounts holds one profile that lists Claude accounts to the
// rules that bind it: every listed account is an account the policy defines,
// listed once, and no Anthropic API key is mounted beside it (D4). It is the
// gate's definition (design project-named-oauth-tokens §4.1).
//
// The subset rule (D3) is gone, on both paths (D4191): a profile no longer
// writes its own exact allow_repos, and no account is asked to cover one — the
// account's own allow_data_to is the whole of its reach (DeriveOwnAccounts), and
// the per-account job guard reads it at launch. So a profile that lists accounts
// may write any allow_repos, a wildcard included, and nothing pairs the two
// lists here. An account whose own reach is empty is left off the block and off
// every profile that names it by the writer, so the membership rule below never
// meets one it cannot answer for.
//
// Membership stays because a profile still names the accounts it serves: one job
// is deployed per (profile, provider, account), so a name the block does not
// define is a job whose account nothing describes. The secrets refusal
// (isClaudeOAuthSecret) is deliberately NOT relaxed here: this field is the
// permission, and a Claude OAuth token stays something an operator never lists
// among a profile's mounts (§4.1).
func validProfileAccounts(at string, pr Profile, accounts map[string]Account) error {
	if len(pr.ClaudeAccounts) == 0 {
		// A profile that lists no account serves none — the state of every
		// profile today. Its secrets are then the only credential it mounts,
		// and the rule below is about a list that is not there.
		return nil
	}
	seen := make(map[string]bool, len(pr.ClaudeAccounts))
	for i, ref := range pr.ClaudeAccounts {
		if msg := config.ValidClaudeAccountRef(ref); msg != "" {
			return fmt.Errorf("%s.claude_accounts[%d]: %s", at, i, msg)
		}
		if _, ok := accounts[ref]; !ok {
			return fmt.Errorf("%s.claude_accounts[%d]: the policy defines no account %q: one job is deployed per (profile, provider, account), and accounts.<name> is what says which repositories that account's token may be used by, so this entry names a job whose account nothing describes. Publish derives the block from the project's local config (%s) — so this node was hand-written, or published from a config whose account was removed since",
				at, i, ref, accountSourcePhrase(ref))
		}
		if seen[ref] {
			return fmt.Errorf("%s.claude_accounts[%d]: an account is listed twice; list each account once", at, i)
		}
		seen[ref] = true
	}
	// D4: no Anthropic API key beside the accounts, in either spelling. The
	// entry is not echoed — it may be the value itself (the same reason
	// CheckSecretName's refusal is not).
	for i, secret := range pr.Secrets {
		if config.MountsAnthropicKey(secret) {
			return fmt.Errorf("%s.secrets[%d]: a profile that lists claude_accounts may not also mount an Anthropic API key (D4): an account job holds its account's token, and a key beside it is a credential no OAuth run of that job can use — and which credential the job serves would stop being answerable from the profile. Drop the entry, or the claude_accounts list", at, i)
		}
	}
	return nil
}

// nonAccountSecret is the logical secret name whose reach bounds one non-account
// axis value's published list: the project's own Anthropic API key's own secret
// (config.AnthropicSecret), which an operator may narrow with a project_secrets
// entry, or the provider key's name (config.ProviderKeySecret), for which
// config.ProjectSecretReaches answers "every repository" because the credential
// is the credentials service's and no entry of that block can name it.
func nonAccountSecret(ref string) string {
	if ref == config.ProviderKeyAccount {
		return config.ProviderKeySecret
	}
	return config.AnthropicSecret
}

// accountSourcePhrase is the "where this account's list comes from" clause the
// refusals above share, so one names the block the operator can actually edit:
// a named account's own allow_data_to, the default account's project_secrets
// entry, or — for the axis's two non-account values — the profiles that name
// them. The last three are NOT claude_accounts entries, and naming that block
// for them would send the operator to write a key this configuration refuses
// (config.ValidateClaudeAccounts).
func accountSourcePhrase(ref string) string {
	switch ref {
	case config.AnthropicKeyAccount:
		return "the profiles that name the project's own Anthropic API key (their own allow_repos, kept where project_secrets." + config.AnthropicSecret + " reaches them)"
	case config.ProviderKeyAccount:
		return "the profiles that name the project's provider key (their own allow_repos: the credential is the credentials service's, held once for the project, so no project_secrets entry narrows it)"
	case config.DefaultClaudeAccount:
		return "project_secrets for the default account"
	}
	return "claude_accounts." + ref + ".allow_data_to"
}

// AccountNames is the policy's accounts block keys, sorted: what a reader
// lists (`policy show`, D10) and what the refusals below name.
func (p *Policy) AccountNames() []string { return sortedStringKeys(p.Accounts) }
