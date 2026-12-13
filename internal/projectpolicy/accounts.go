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
type Account struct {
	// AllowDataTo are the canonical repositories (Canonical) whose runs may use
	// this account's token, spelled the way the account's own record spells
	// them. This release reads it where a node carries it (Reach) and does not
	// write it: the release behind decodes an account entry strictly and knows
	// only AllowRepos, so publishing this spelling now would cost every run in
	// flight the whole node (MarshalJSON, D3801).
	AllowDataTo []string `json:"allow_data_to"`
	// AllowRepos is the mirror of AllowDataTo, and the one spelling this release
	// publishes (MarshalJSON): the release behind's reader knows it alone, and a
	// run in flight on that image keeps its account by reading it (D3801).
	// Reach answers it where the node states no AllowDataTo, which is every node
	// written by the release behind.
	//
	// The name is the retired one (D3800: one word for one thing), and it goes
	// with the mirror in the release after this one, which starts writing
	// AllowDataTo and bumps Version (D3802).
	AllowRepos []string `json:"allow_repos"`
}

// MarshalJSON writes an account the way this release's node carries it: the
// allow_repos mirror alone, never allow_data_to beside it (D3801, F6). The
// release behind decodes an account entry strictly and refuses a member it does
// not know, so a node carrying allow_data_to is refused whole — the run in
// flight on the previous image, the credentials service and an older member's
// CLI all lose it — which is the failure the mirror exists to prevent. This
// release reads both spellings (Reach) and writes the one every reader already
// knows; the release after writes allow_data_to and drops the mirror, with the
// Version bump that refuses an image which could not read it (D3802).
//
// It is here rather than in a step of the writer for the reason
// Profile.MarshalJSON gives: two writers build the node by marshalling a Policy
// (publish and update), and a property of what this type writes is one neither
// of them can forget.
func (a Account) MarshalJSON() ([]byte, error) {
	type wire struct {
		AllowRepos []string `json:"allow_repos"`
	}
	return json.Marshal(wire{AllowRepos: a.Reach()})
}

// Reach is the repositories this account may serve: its own allow_data_to when
// it states one, else the allow_repos mirror a release-behind writer published
// (D3801, R6). It is the one reader of the record, so no caller chooses between
// the two spellings itself and none can read the mirror where the account's own
// word is present.
func (a Account) Reach() []string {
	if len(a.AllowDataTo) > 0 {
		return a.AllowDataTo
	}
	return a.AllowRepos
}

// NewAccount is the one writer of the record: it sets the account's own
// allow_data_to and the allow_repos mirror to the same list, cloned so the two
// fields never share a backing array (D3801). Every derivation builds through
// it, so the two spellings cannot drift — and what the node then carries is the
// mirror of the two alone (MarshalJSON), so the list this release writes is one
// the release behind reads.
func NewAccount(list []string) Account {
	return Account{AllowDataTo: slices.Clone(list), AllowRepos: slices.Clone(list)}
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

// accountMembers is the member names an accounts entry is spelled with, read
// from the struct's own json tags the way profileMembers is (carrierMembers),
// so a field this type gains is held to its spelling without a second list.
var accountMembers = carrierMembers(reflect.TypeOf(Account{}))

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
// An entry decodes whether it carries allow_data_to, the allow_repos mirror, or
// both: this release writes the mirror alone (MarshalJSON), the release behind
// wrote only allow_repos, and the release after writes allow_data_to and drops
// the mirror. Reach is what a reader asks.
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
		var acct Account
		if err := dec.Decode(&acct); err != nil {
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
		out[name] = acct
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
// WRITE path still refuses it this release (strict), exactly as
// validProfileAccounts keeps the subset rule: the release behind refuses an
// empty allow_repos node-wide (F6), and DeriveOwnAccounts publishes an entry
// with an empty list for an emptied account — so a node this release wrote with
// one would cost every run in flight, the credentials service and every older
// CLI the whole policy (D3801). Release N+1 drops the refusal here, beside the
// allow_repos mirror.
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
// Both spellings are held to the same rules, because a release-behind reader
// reads the allow_repos mirror and this one reads allow_data_to: a node whose
// mirror carries a refused form or a duplicate is refused here rather than read
// as one whose account reaches nothing.
func validAccounts(accounts map[string]Account, strict bool, version int) error {
	patternAllowed := version >= accountPatternVersion
	for _, name := range sortedStringKeys(accounts) {
		at := fmt.Sprintf("projectpolicy: accounts.%s", name)
		if msg := config.ValidClaudeAccountRef(name); msg != "" {
			return fmt.Errorf("%s: %s", at, msg)
		}
		acct := accounts[name]
		if strict && len(acct.Reach()) == 0 {
			return fmt.Errorf("%s.allow_repos: an account's list is empty (a written null reads the same way), and the release behind refuses an empty list node-wide — so publishing one would cost every run in flight the whole policy. Name the repositories this token may be used by, or leave the account out", at)
		}
		for _, field := range []struct {
			key  string
			list []string
		}{
			{"allow_data_to", acct.AllowDataTo},
			{"allow_repos", acct.AllowRepos},
		} {
			seen := map[string]bool{}
			for i, repo := range field.list {
				if err := ValidPattern(repo); err != nil {
					return fmt.Errorf("%s.%s[%d]: %w", at, field.key, i, err)
				}
				if strings.Contains(repo, "*") {
					if !patternAllowed {
						return fmt.Errorf("%s.%s[%d]: %q carries a wildcard, and an account's list is exact below policy version %d: it names the repositories whose runs may use that token, and a wildcard admits every repository at a stroke. Write the repositories themselves", at, field.key, i, repo, accountPatternVersion)
					}
					if err := validReachPattern(repo); err != nil {
						return fmt.Errorf("%s.%s[%d]: %w", at, field.key, i, err)
					}
				}
				if seen[repo] {
					return fmt.Errorf("%s.%s[%d]: %q is listed twice; list each repository once", at, field.key, i, repo)
				}
				seen[repo] = true
			}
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
// The subset rule (D3) is kept where a node is WRITTEN and relaxed where one is
// read (strict, D3805, R6). D3805 removes it: a profile no longer writes its own
// exact allow_repos, and no account is asked to cover one — the account's own
// allow_data_to is the whole of its reach (DeriveOwnAccounts), and the
// per-account job guard reads it at launch. But the release behind still applies
// the rule to a node it reads, and it refuses the whole node over one profile
// (F6): a node this release published without the rule would cost every run in
// flight, the credentials service and every older CLI the whole policy (D3801,
// the reason Account.MarshalJSON still writes the allow_repos mirror). So the
// publish path and the `project profile` guard keep the rule one more release,
// and only the read path drops it now — release N+1 removes it here and from the
// publisher's gate, beside the allow_data_to write R1 defers.
//
// Membership stays because a profile still names the accounts it serves: one job
// is deployed per (profile, provider, account), so a name the block does not
// define is a job whose account nothing describes. The secrets refusal
// (isClaudeOAuthSecret) is deliberately NOT relaxed here: this field is the
// permission, and a Claude OAuth token stays something an operator never lists
// among a profile's mounts (§4.1).
func validProfileAccounts(at string, pr Profile, accounts map[string]Account, strict bool) error {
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
	// D3, on the write path alone (see the doc): the profile's own list, exact,
	// and covered by every account it names. The read path has dropped it.
	if !strict {
		return nil
	}
	if len(pr.AllowRepos) == 0 {
		return fmt.Errorf("%s.claude_accounts: a profile that lists accounts must write its own allow_repos: an absent list means the project's (%s.allow_repos is not written), and no account is required to cover the project's whole enrollment — so which repositories this profile admits is undecidable against the accounts it serves. Write the repositories this profile admits, exactly, with no wildcard",
			at, at)
	}
	for i, pattern := range pr.AllowRepos {
		if strings.Contains(pattern, "*") {
			return fmt.Errorf("%s.allow_repos[%d]: %q carries a wildcard, and a profile that lists accounts must write exact repositories: whether an account covers this profile is decided repository by repository (an account's own allow_repos may hold no wildcard either), and a wildcard makes the subset rule undecidable. Write the repositories themselves", at, i, pattern)
		}
	}
	for _, ref := range pr.ClaudeAccounts {
		acct := accounts[ref]
		for _, repo := range pr.AllowRepos {
			if !AdmitRepo(acct.Reach(), repo) {
				return fmt.Errorf("%s.claude_accounts: the profile admits %s, and the account %q does not: accounts.%s.allow_repos is %s and profiles.%s.allow_repos is %s, so %s is on the profile's list and not on the account's. An account's list is derived from the project's local config (%s) — add the repository there and publish again, or take it off the profile's allow_repos",
					at, repo, ref, ref, strings.Join(acct.Reach(), ", "), profileNameOf(at), strings.Join(pr.AllowRepos, ", "), repo, accountSourcePhrase(ref))
			}
		}
	}
	return nil
}

// profileNameOf answers a profile's name from the "projectpolicy: profiles.<name>"
// path a refusal is built with, so the coverage refusal can name the profile's
// own list as the operator's config spells it.
func profileNameOf(at string) string {
	name := strings.TrimPrefix(at, "projectpolicy: profiles.")
	if i := strings.IndexByte(name, '.'); i >= 0 {
		name = name[:i]
	}
	return name
}

// DeriveAccounts is the policy's accounts block, derived from the operator's
// local config: the one anchor, one edit rule (D3, D5). It is publish's
// function, and the deployer's — `fugaro update` validates the profiles it is
// about to deploy against the same block (internal/infra's ProjectJobs), so
// the document that gates a run and the jobs that run are built from one
// answer.
//
// The translation is spelled out because the two documents spell a repository
// differently. config's claude_accounts.<name>.allow_data_to holds owner/name
// slugs, which the local config's own rules hold to a repository with no
// provider (a named account is one credential per person or team, and the
// plugins that read it are per-repository). A policy's allow_repos entry is
// provider-qualified (Canonical), because the run that reads it has to decide
// a repository of one provider on a job that serves exactly one. So each slug
// is qualified with the provider of the profile(s) naming the account, through
// Canonical — the one function the matcher and the allow-list are built from.
//
// Only accounts some profile or some repository entry names are published. An
// account nothing lists is one no job mounts, and a block entry for it would
// be a list of repositories published on the readable node for no reason
// (§5(2): the node is read by every run). The two sources are a union, and
// neither narrows the other: a repository entry adds the ONE canonical name of
// the repository it is written on to each account it names, so an account a
// profile already serves gains the spelling of that repository's own provider
// beside the profile's — which is what the per-repository job's run reads.
//
// The default account (D5) is one case where the source is not
// claude_accounts: "default" is reserved there (it is the unsuffixed
// claude-oauth-token every repository already uses), so its list comes from
// the project_secrets entry that already decides whether its project-wide copy
// exists at all.
//
// The account axis's two non-account values — the project's own Anthropic API
// key (config.AnthropicKeyAccount, AK4) and the project's provider key
// (config.ProviderKeyAccount, AK6a) — are the others, and the only values whose
// source is a profile rather than a block of the local config: each one's list
// is the naming profiles' own allow_repos, kept where the value's own
// credential reaches the repository (nonAccountSlugs says why). Publishing
// those lists is what makes the values usable at all — the accounts block is
// what the credentials service intersects a repository's admission with
// (credsvc's admittedAccounts), so a value with no entry here is one no review
// call could ever be served by.
//
// Every refusal names the profile that lists the account and the block the
// operator edits (design §4.4 rows 1 and 2): this runs at publish and at
// `fugaro update`, and both readers are the operator, at a terminal.
func DeriveAccounts(profiles map[string]Profile, accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret, repos map[string]RepoAccount) (map[string]Account, error) {
	named := map[string][]string{} // account name → the profiles naming it, sorted
	for _, name := range profileMapNames(profiles) {
		for _, ref := range profiles[name].ClaudeAccounts {
			named[ref] = append(named[ref], name)
		}
	}
	repoAccounts, err := deriveRepoAccounts(repos, accounts, projectSecrets)
	if err != nil {
		return nil, err
	}
	if len(named) == 0 && len(repoAccounts) == 0 {
		return nil, nil
	}
	out := make(map[string]Account, len(named)+len(repoAccounts))
	for _, ref := range sortedStringKeys(named) {
		if msg := config.ValidClaudeAccountRef(ref); msg != "" {
			return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: %s", named[ref][0], msg)
		}
		if ref == config.AnthropicKeyAccount {
			// The sentinel's list is the one this block does not read out of a
			// block of the local config (nonAccountSlugs says why), so it is
			// built here rather than through accountSlugs below: those slugs
			// are the config's own spelling of a repository and are qualified
			// with the naming profile's provider here, while the sentinel's
			// list is already this block's.
			list, err := nonAccountSlugs(ref, "the project's own key", "the key", named[ref], profiles, projectSecrets)
			if err != nil {
				return nil, err
			}
			if len(list) == 0 {
				return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: the project's own Anthropic API key may serve no repository, and an account's policy list cannot be empty: accounts.%s.allow_repos is profiles.%s.allow_repos — the repositories the profiles naming the key admit — kept where project_secrets.%s.allow_data_to reaches them, and that list is empty. Write the repositories this profile admits, or take the key off the profile",
					named[ref][0], ref, named[ref][0], config.AnthropicSecret)
			}
			out[ref] = NewAccount(list)
			continue
		}
		if ref == config.ProviderKeyAccount {
			// The same shape for the axis's second non-account value (AK6a),
			// with one difference the refusal names: the provider key is the
			// credentials service's own credential, held once for the project,
			// so no project_secrets entry narrows its reach
			// (config.ProjectSecretReaches) and the naming profiles' own
			// allow_repos is the list itself rather than a bound on one.
			list, err := nonAccountSlugs(ref, "the project's provider key", "the provider key", named[ref], profiles, projectSecrets)
			if err != nil {
				return nil, err
			}
			if len(list) == 0 {
				return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: the project's provider key may serve no repository, and an account's policy list cannot be empty: accounts.%s.allow_repos is profiles.%s.allow_repos, the repositories the profiles naming it admit, and that list is empty — the provider key is the credentials service's own credential, held once for the project, so no project_secrets entry narrows it. Write the repositories this profile admits, or take the provider key off the profile",
					named[ref][0], ref, named[ref][0])
			}
			out[ref] = NewAccount(list)
			continue
		}
		slugs, source, err := accountSlugs(ref, accounts, projectSecrets, named[ref][0])
		if err != nil {
			return nil, err
		}
		if len(slugs) == 0 {
			return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: the account %q may be used by no repository, and an account's policy list cannot be empty: %s must name at least one repository (owner/name), which is what lets the account's project-wide copy exist and what accounts.%s.allow_repos is derived from — add one, or drop the account from the profile",
				named[ref][0], ref, source, ref)
		}
		var list []string
		for _, profileName := range named[ref] {
			provider := profiles[profileName].Provider
			// A profile that names an account without naming a provider has
			// no provider to qualify the account's repositories with, and it
			// is refused for the field it is missing rather than for the
			// slug: this runs before the document is judged (see
			// providerRequired), and Canonical('', slug) would otherwise
			// report the repository as the problem.
			if provider == "" {
				return nil, providerRequired("projectpolicy: profiles." + profileName)
			}
			for _, slug := range slugs {
				if strings.Contains(slug, "*") {
					// A project_secrets entry may carry a segment wildcard
					// (config.ProjectSecret.AllowsData, owner ruling of
					// 2026-10-27), and the default account's list is the one
					// that reaches a published policy node. It cannot here:
					// accounts.<name>.allow_repos is exact (validAccounts
					// refuses a wildcard), because a run decides one repository
					// at a time. Refused by name, since Canonical's own sentence
					// would call a pattern that ValidateProjectSecrets accepts
					// "not a repository".
					return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: %s holds %q, a pattern, and this account's list is published as accounts.%s.allow_repos, which is exact: a wildcard admits every repository at a stroke, and an account's list names the repositories whose runs may use its token (D3). Name the repositories themselves in %s, or take the account off the profile", profileName, source, slug, ref, source)
				}
				canonical, err := Canonical(provider, slug)
				if err != nil {
					return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: %s holds %q, which is not a repository: %v — an account's allow_repos entry is a provider-qualified repository name (the account's list is qualified with the profile's provider, %s here)", profileName, source, slug, err, provider)
				}
				if !slices.Contains(list, canonical) {
					list = append(list, canonical)
				}
			}
		}
		slices.Sort(list)
		out[ref] = NewAccount(list)
	}
	// The repositories' own entries are the union's other half, and they are
	// merged last so that an account a profile also names keeps what the
	// profile derived and gains what the repository adds: the two are one
	// answer about the same credential, and a repository entry narrows nothing
	// (its own D3 check is against the account's list, not against the
	// profile's).
	for _, ref := range sortedStringKeys(repoAccounts) {
		out[ref] = NewAccount(unionRepos(out[ref].AllowRepos, repoAccounts[ref].AllowRepos))
	}
	return out, nil
}

// unionRepos is two allow_repos lists as one, sorted and without a repeat: the
// profile-derived list and the repository-derived one are each already sorted
// and repeat-free, and their union is not.
func unionRepos(a, b []string) []string {
	if len(b) == 0 {
		return a
	}
	out := append(append(make([]string, 0, len(a)+len(b)), a...), b...)
	slices.Sort(out)
	return slices.Compact(out)
}

// deriveRepoAccounts is the accounts block's second source: the repositories
// whose own entries name accounts (the local config's
// repos.<owner/name>.claude_accounts, read here as RepoAccount), each
// contributing the one canonical name of the repository it is written on to
// every account it names.
//
// The coverage check is asked here, repository by repository: an account may
// serve only what its own list covers — claude_accounts.<n>.allow_data_to for a
// named account, the project_secrets entry for the default account, the reach
// ProjectSecretReaches answers for the axis's two non-account values — so an
// entry naming an account that does not cover its repository is refused rather
// than published. The account is the credential, and a repository it does not
// cover is one whose runs the token must never reach; the refusal names the
// repository, the account and the block the operator edits. This is the one
// subset rule that survives D3805: it decides a repository's own account entry,
// never a profile's list.
//
// The provider is required and is the entry's own (providerRequired): an
// allow_repos entry is provider-qualified, and a per-repository job's runs are
// of the repository's own provider — a repository entry with no provider has
// no provider to qualify its repository with, and guessing one would publish
// an admission no run of that repository could ever read.
func deriveRepoAccounts(repos map[string]RepoAccount, accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret) (map[string]Account, error) {
	if len(repos) == 0 {
		return nil, nil
	}
	out := map[string]Account{}
	for _, repo := range sortedStringKeys(repos) {
		entry := repos[repo]
		if len(entry.Accounts) == 0 {
			// A repos entry that names no account states nothing about
			// accounts, which is the shape every one of them has today.
			continue
		}
		at := "projectpolicy: repos." + repo + ".claude_accounts"
		if entry.Provider == "" {
			return nil, providerRequired(at)
		}
		canonical, err := Canonical(entry.Provider, repo)
		if err != nil {
			return nil, fmt.Errorf("%s: %q is not a repository this block can publish: %v — an accounts entry's allow_repos is a provider-qualified repository name, qualified here with the provider of the repository's own repos entry (%s)",
				at, repo, err, entry.Provider)
		}
		for i, ref := range entry.Accounts {
			one := fmt.Sprintf("%s[%d]", at, i)
			if msg := config.ValidClaudeAccountRef(ref); msg != "" {
				return nil, fmt.Errorf("%s: %s", one, msg)
			}
			if err := repoAccountCovers(ref, repo, accounts, projectSecrets); err != nil {
				return nil, fmt.Errorf("%s: %w", one, err)
			}
			out[ref] = NewAccount(append(out[ref].AllowRepos, canonical))
		}
	}
	for _, ref := range sortedStringKeys(out) {
		list := out[ref].AllowRepos
		slices.Sort(list)
		out[ref] = NewAccount(slices.Compact(list))
	}
	return out, nil
}

// repoAccountCovers is the coverage rule for one repository entry: whether the
// account it names covers the repository at all, and, when it does not, the
// refusal naming the list the operator edits. It is asked between a repository
// entry and the accounts it names, and it reads each account's own source the
// way accountSlugs does: a named account's claude_accounts entry, the default
// account's project_secrets entry, and for the axis's two non-account values the
// reach ProjectSecretReaches answers.
//
// The entry is refused rather than narrowed because an account's list is the
// bound on where its token may be read (D3), and a repository the account does
// not cover is one the operator said the token is not for: publishing it anyway
// would admit a repository the credential's own list excludes, which is the
// widening this rule exists to prevent.
func repoAccountCovers(ref, repo string, accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret) error {
	switch {
	case config.AxisNonAccountValue(ref):
		subject, short := "the project's own key", "the key"
		if ref == config.ProviderKeyAccount {
			subject, short = "the project's provider key", "the provider key"
		}
		if secret := nonAccountSecret(ref); !config.ProjectSecretReaches(projectSecrets, secret, repo) {
			return fmt.Errorf("%s may serve no repository the project_secrets entry does not reach, and project_secrets.%s.allow_data_to does not reach %s: add the repository there, or take %s off this repository's claude_accounts",
				subject, secret, repo, short)
		}
	case ref == config.DefaultClaudeAccount:
		secret := config.ClaudeAccountSecret(config.DefaultClaudeAccount)
		if !config.ProjectSecretReaches(projectSecrets, secret, repo) {
			return fmt.Errorf("the default account may serve no repository project_secrets does not reach: its token is %s, and a job mounts it only where project_secrets carries a %s entry whose allow_data_to lists the repository — add `%s: {allow_data_to: [%s]}` there and publish again, or take the account off this repository's claude_accounts",
				secret, secret, secret, repo)
		}
	default:
		acct, ok := accounts[ref]
		if !ok {
			return fmt.Errorf("the local config defines no claude_accounts entry for %q, so the repositories this account serves are undecidable: define it as `claude_accounts: {%s: {allow_data_to: [%s]}}`, or take the account off this repository's claude_accounts",
				ref, ref, repo)
		}
		if !acct.AllowsData(repo) {
			return fmt.Errorf("the account %q may serve no repository its own allow_data_to does not name, and %s holds %s: add %s to claude_accounts.%s.allow_data_to and publish again, or take the account off this repository's claude_accounts",
				ref, accountSourcePhrase(ref), strings.Join(acct.AllowDataTo, ", "), repo, ref)
		}
	}
	return nil
}

// nonAccountSlugs is the policy list of one of the account axis's non-account
// values: the repositories the profiles naming it admit — their own
// allow_repos, which is already canonical — kept only where the value's own
// credential reaches them (config.ProjectSecretReaches).
//
// The profiles are the source, and these are the only axis values whose source
// is not a block of the local config. The project's own Anthropic API key is
// stored project-wide with no list of repositories to serve (D2's sweep:
// ProjectSecretReaches answers "every repository" for a name with no
// project_secrets entry), and where there is such an entry it decides reach —
// it may carry a segment wildcard, which a published accounts list may not
// (D3), so it is a gate here and never the list itself. The project's provider
// key (AK6a) has no entry at all and cannot have one: the credential is the
// credentials service's, so ProjectSecretReaches answers "every repository"
// for it and the naming profiles' own allow_repos is the whole bound. The
// profile is where a repository says its reviews are served by one of these
// credentials, and a profile's own allow_repos is exact, so reading the list
// off the profiles is the one reading that is both exact and answerable from a
// document a run holds.
//
// subject is the value's own phrase in the refusals below and short is how the
// move that works names it ("take the key off the profile"): the two values
// are one rule with two subjects, and a sentence that named one of them for
// the other would send the operator to edit the wrong profile entry — or, for
// the reach clause, to a project_secrets entry the provider key cannot have.
//
// A repository the value does not reach is left off and never admitted: this
// list is what a review call of that repository may be served by, and a
// repository the value's own entry excludes is one the operator said it is not
// for.
func nonAccountSlugs(ref, subject, short string, named []string, profiles map[string]Profile, projectSecrets map[string]config.ProjectSecret) ([]string, error) {
	var list []string
	for _, profileName := range named {
		// A profile's own allow_repos is already the spelling this block
		// carries (canonical: "github/acme/app", the node holds every entry to
		// it below), so it is read as it stands and is never qualified with the
		// profile's provider the way an account's allow_data_to is — and the
		// provider is not needed for it, which is why a profile that names none
		// is refused by the node's own rule (providerRequired, validProfiles)
		// and not here.
		for _, canonical := range profiles[profileName].AllowRepos {
			if strings.Contains(canonical, "*") {
				// A published accounts entry is exact (validAccounts refuses a
				// wildcard), and a pattern that reached the block would admit
				// every repository at a stroke. Refused here because this is
				// where the list is built.
				return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: profiles.%s.allow_repos holds %q, a pattern, and %s's list is published as accounts.%s.allow_repos, which is exact: a wildcard admits every repository at a stroke, and an account's list names the repositories whose runs may use its token (D3). Name the repositories themselves, or take %s off the profile",
					profileName, profileName, canonical, subject, ref, short)
			}
			if err := ValidPattern(canonical); err != nil {
				return nil, fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: profiles.%s.allow_repos holds %q, which is not a repository as this block spells one: %v — accounts.%s.allow_repos is derived from this list",
					profileName, profileName, canonical, err, ref)
			}
			// The reach question is asked in the spelling the value's own entry
			// is written in, which is the repository as owner/name with no
			// provider (ProjectSecret.AllowsData, and every caller of
			// ProjectSecretReaches passes that spelling): the provider is the
			// first segment of a canonical name.
			_, repo, _ := strings.Cut(canonical, "/")
			if !config.ProjectSecretReaches(projectSecrets, nonAccountSecret(ref), repo) {
				continue
			}
			if !slices.Contains(list, canonical) {
				list = append(list, canonical)
			}
		}
	}
	slices.Sort(list)
	return list, nil
}

// accountSlugs is the owner/name list an account's policy entries are derived
// from, and the name of the block it came from (for a refusal to name). The
// default account reads project_secrets — the entry that stores the reserved
// claude-oauth-token project-wide — and every other account reads its own
// claude_accounts entry (the project's own Anthropic API key is
// anthropicKeySlugs above, and DeriveAccounts answers it before this
// function). A missing one is a refusal, not an empty list: the two states
// have different fixes, and the operator reads which one it is.
func accountSlugs(ref string, accounts map[string]config.ClaudeAccount, projectSecrets map[string]config.ProjectSecret, profileName string) ([]string, string, error) {
	if ref == config.DefaultClaudeAccount {
		secret := config.ClaudeAccountSecret(config.DefaultClaudeAccount)
		entry, ok := projectSecrets[secret]
		if !ok {
			return nil, "", fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: the default account (%q) is not stored project-wide in the project's local config: its token is %s, and a project job mounts it only when project_secrets carries a %s entry whose allow_data_to lists the repositories that may use it — add `project_secrets: {%s: {allow_data_to: [owner/name]}}` there, or drop the account from the profile",
				profileName, ref, secret, secret, secret)
		}
		return entry.AllowDataTo, "project_secrets." + secret + ".allow_data_to", nil
	}
	acct, ok := accounts[ref]
	if !ok {
		return nil, "", fmt.Errorf("projectpolicy: profiles.%s.claude_accounts: the local config defines no claude_accounts entry for %q: an account's policy list is derived from its own allow_data_to there, so a profile naming an account the file does not define names a token whose repositories are undecidable — define it as `claude_accounts: {%s: {allow_data_to: [owner/name]}}`, or drop the account from the profile",
			profileName, ref, ref)
	}
	return acct.AllowDataTo, "claude_accounts." + ref + ".allow_data_to", nil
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
