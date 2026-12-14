package projectpolicy

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
)

// accountsNode is a policy node carrying the accounts and profiles blocks under
// test, with the minimum the decoder otherwise needs. An empty block is left
// out of the document, which is the way a node says it carries none.
func accountsNode(accounts, profiles string) string {
	body := `"version":` + itoa(Version) + `,"budget":{"mode":"enforce"},"allow_repos":["github/acme/app"]`
	if accounts != "" {
		body += `,"accounts":` + accounts
	}
	if profiles != "" {
		body += `,"profiles":` + profiles
	}
	return "{" + body + "}"
}

// TestAccountsBlockStrictDecode: an accounts entry is the gate a token is
// bounded by, so a key inside it that this Fugaro does not read is not a
// dropped field but a rule gone quiet. The cases are the ones the providers
// and profiles blocks are held against, each of which reads as "the list the
// document states" while being a different list: an unknown key
// (DisallowUnknownFields, with the member-spelling check refusing it a second
// time — a name no member answers to is not a spelling of one), a member
// spelled in another case (encoding/json folds case, so "Allow_Repos" answers
// to allow_repos while every check that reads the raw document looks up the
// documented spelling), and a member or a block key written twice (the decoder
// keeps the last one it reads).
//
// Two mutations prove the two mechanisms: taking spelledMember out of the
// member loop (`known := member`) lets the case-folded entry through, and
// taking the strict decode and that loop out together lets the unknown key
// through.
func TestAccountsBlockStrictDecode(t *testing.T) {
	for name, tc := range map[string]struct{ accounts, want string }{
		"an unknown key inside an entry": {
			`{"ops":{"allow_repos":["github/acme/infra"],"allow_repo":["github/acme/infra"]}}`,
			"accounts.ops",
		},
		"a case-folded member": {
			`{"ops":{"Allow_Repos":["github/acme/infra"]}}`,
			"write allow_repos",
		},
		"a member written twice": {
			`{"ops":{"allow_repos":["github/acme/infra"],"allow_repos":["github/acme/app"]}}`,
			"names \"allow_repos\" twice",
		},
		"an account written twice": {
			`{"ops":{"allow_repos":["github/acme/infra"]},"ops":{"allow_repos":["github/acme/app"]}}`,
			"names \"ops\" twice",
		},
		"a block that is not an object":  {`5`, "accounts"},
		"an entry that is not an object": {`{"ops":["github/acme/infra"]}`, "accounts.ops"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Decode([]byte(accountsNode(tc.accounts, ""))); err == nil {
				t.Fatalf("Decode accepted %s", tc.accounts)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
		})
	}

	// And the documented spelling decodes, whole, with the block read as a
	// known key rather than filed under UnknownKeys: a reader that dropped it
	// there would enforce no account's allow_repos at all while the profiles
	// beside it still name accounts.
	p, err := decodeNode(t, accountsNode(`{"ops":{"allow_repos":["github/acme/infra","github/acme/app"]}}`, ""))
	if err != nil {
		t.Fatal(err)
	}
	if got := p.Accounts["ops"].Reach(); len(got) != 2 || got[0] != "github/acme/infra" {
		t.Fatalf("accounts.ops.allow_data_to = %v", got)
	}
	if len(p.UnknownKeys) != 0 {
		t.Errorf("the accounts block was tolerated as unknown: %v", p.UnknownKeys)
	}
	if names := p.AccountNames(); len(names) != 1 || names[0] != "ops" {
		t.Errorf("AccountNames = %v", names)
	}
	// An empty block defines nothing and is legal: it is a node that serves no
	// account, not one whose block went missing (which is what a missing entry
	// for a profile's account is refused for below).
	p, err = decodeNode(t, accountsNode(`{}`, ""))
	if err != nil || len(p.Accounts) != 0 {
		t.Fatalf("an empty accounts block: %v, %v", p, err)
	}
	// An unknown top-level key beside it keeps the P8 tolerance.
	p, err = decodeNode(t, `{"version":`+itoa(Version)+`,"budget":{"mode":"enforce"},"future_key":1,"accounts":{"ops":{"allow_repos":["github/acme/app"]}}}`)
	if err != nil || p.Accounts["ops"].Reach()[0] != "github/acme/app" {
		t.Fatalf("a node with an unknown top-level key: %v, %v", p, err)
	}
	if len(p.UnknownKeys) != 1 || p.UnknownKeys[0] != "future_key" {
		t.Errorf("UnknownKeys = %v, want the unknown key alone", p.UnknownKeys)
	}
}

// TestAccountListExact: an account's list is the answer to "may this token be
// used by this repository" (D3), and each mutation below is a way of losing
// that answer rather than stating it: a form that admits every repository at a
// stroke — the opposite of a per-repository decision — and an entry that is not
// a canonical provider-qualified repository names a repository nothing matches.
// Both spellings are held to the same rules, because a release-behind reader
// reads allow_repos and this one reads allow_data_to.
//
// A workspace pattern with a literal provider and owner is NOT one of them at
// version 14 (D3935, D3937): TestAccountPatternAtVersion14 pins that a
// "bitbucket/ws/*" entry is legal, and TestAccountPatternRefusedBelow14 pins
// the version boundary. What this test refuses is the three forms that stay
// refused at every version — the bare "*", a wildcard provider and a wildcard
// owner (TestAccountWildcardOwnerRefused) — beside the non-canonical entries.
//
// An empty list is NOT one of them either: an account that serves nobody is a
// state the node may state (D3807), and TestEmptyAccountDecodes pins both
// halves — the read path takes it and the write path refuses it one more
// release.
func TestAccountListExact(t *testing.T) {
	for name, tc := range map[string]struct{ accounts, want string }{
		"the every-repository wildcard":   {`{"ops":{"allow_data_to":["*"]}}`, "admits every repository"},
		"a wildcard provider":             {`{"ops":{"allow_data_to":["*/acme/app"]}}`, "provider segment"},
		"a wildcard owner":                {`{"ops":{"allow_data_to":["github/*/app"]}}`, "owner segment"},
		"a wildcard owner in the mirror":  {`{"ops":{"allow_repos":["github/*/app"]}}`, "owner segment"},
		"no provider":                     {`{"ops":{"allow_data_to":["acme/app"]}}`, "must name a provider"},
		"an unknown provider":             {`{"ops":{"allow_data_to":["gitlab/acme/app"]}}`, "is not a git provider kind"},
		"a repository written twice":      {`{"ops":{"allow_data_to":["github/acme/app","github/acme/app"]}}`, "listed twice"},
		"a repeat in the mirror":          {`{"ops":{"allow_repos":["github/acme/app","github/acme/app"]}}`, "listed twice"},
		"an account name that is not one": {`{"Ops":{"allow_data_to":["github/acme/app"]}}`, "account name"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := Decode([]byte(accountsNode(tc.accounts, ""))); err == nil {
				t.Fatalf("Decode accepted %s", tc.accounts)
			} else if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the refusal does not say %q: %v", tc.want, err)
			}
		})
	}
	// The default account is a legal KEY here (D5): a profile lists it as
	// "default", and its entry is derived from project_secrets. It is
	// reserved in claude_accounts, not in the policy.
	if _, _, err := Decode([]byte(accountsNode(`{"default":{"allow_data_to":["github/acme/app"]}}`, ""))); err != nil {
		t.Fatalf("an accounts entry for the default account was refused: %v", err)
	}
}

// accountsNodeAt is accountsNode with the node's version spelled, so a test can
// hold the pattern rule to the boundary D3935 draws: an account's reach may be
// a workspace pattern at version 14 and stays exact below it.
func accountsNodeAt(version int, accounts, profiles string) string {
	body := `"version":` + itoa(version) + `,"budget":{"mode":"enforce"},"allow_repos":["github/acme/app"]`
	if accounts != "" {
		body += `,"accounts":` + accounts
	}
	if profiles != "" {
		body += `,"profiles":` + profiles
	}
	return "{" + body + "}"
}

// TestAccountPatternAtVersion14: from policy version 14 an account's reach entry
// may be a workspace pattern with a literal provider and owner (D3935, D3937),
// which is how one account serves a whole workspace and a pattern-only
// repository reaches an account at all. It holds in both spellings (Reach reads
// allow_data_to first, allow_repos for a node the release behind wrote), and the
// pattern is matched by the same segment matcher the allow-list uses
// (MatchRepo), so the entry the derivation publishes is the entry this reader
// accepts.
func TestAccountPatternAtVersion14(t *testing.T) {
	for name, accounts := range map[string]string{
		"a workspace pattern in allow_data_to": `{"ops":{"allow_data_to":["bitbucket/ws/*"]}}`,
		"a workspace pattern in the mirror":    `{"ops":{"allow_repos":["bitbucket/ws/*"]}}`,
		"a wildcard inside the name segment":   `{"ops":{"allow_data_to":["bitbucket/ws/api-*"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			p, _, err := Decode([]byte(accountsNodeAt(14, accounts, "")))
			if err != nil {
				t.Fatalf("version 14 refused a workspace pattern: %v", err)
			}
			got := p.Accounts["ops"].Reach()
			if len(got) != 1 || !strings.Contains(got[0], "*") {
				t.Fatalf("Reach = %v, want the pattern", got)
			}
			// The published pattern admits the repositories its own segments
			// describe, which is the whole point of the entry: a pattern-only
			// repository must reach the account (R3). The "bitbucket/ws/*" forms
			// admit any name in the workspace; the "api-*" form admits only the
			// family it names.
			if strings.HasSuffix(got[0], "ws/*") && !AdmitRepo(got, "bitbucket/ws/new") {
				t.Errorf("Reach %v does not admit bitbucket/ws/new", got)
			}
			if !AdmitRepo(got, "bitbucket/ws/api-v2") {
				t.Errorf("Reach %v does not admit bitbucket/ws/api-v2", got)
			}
			// The writer's gate takes the same node.
			if _, err := decodeStrictNode(t, accountsNodeAt(14, accounts, "")); err != nil {
				t.Errorf("the writer's gate refused a version-14 workspace pattern: %v", err)
			}
		})
	}
}

// TestAccountPatternRefusedBelow14: a node below policy version 14 keeps the
// exact reach the release behind enforced. A pattern is a form that release's
// reader refuses whether or not the node's number is one it knows (F5), so this
// reader holds a version-13 node to the same rule — the bump D3935 is what
// makes the pattern the documented refusal rather than a member error.
func TestAccountPatternRefusedBelow14(t *testing.T) {
	for name, accounts := range map[string]string{
		"a workspace pattern in allow_data_to": `{"ops":{"allow_data_to":["bitbucket/ws/*"]}}`,
		"a workspace pattern in the mirror":    `{"ops":{"allow_repos":["bitbucket/ws/*"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Decode([]byte(accountsNodeAt(13, accounts, "")))
			if err == nil {
				t.Fatalf("version 13 accepted %s", accounts)
			}
			if !strings.Contains(err.Error(), "carries a wildcard") {
				t.Errorf("the refusal does not name the wildcard: %v", err)
			}
		})
	}
}

// TestAccountWildcardOwnerRefused: the three forms that admit every repository
// stay refused at every version, pattern grammar and all (D3935, D3937, F19):
// the bare "*", a wildcard provider and a wildcard owner. An account's list is
// the account's own per-repository data rule (D3), and each of the three is its
// opposite — a wildcard owner is every workspace at a stroke, which is the
// widening the list must never make.
func TestAccountWildcardOwnerRefused(t *testing.T) {
	for name, tc := range map[string]struct{ accounts, want string }{
		"the bare star":            {`{"ops":{"allow_data_to":["*"]}}`, "admits every repository"},
		"a wildcard provider":      {`{"ops":{"allow_data_to":["*/ws/*"]}}`, "provider segment"},
		"a wildcard owner":         {`{"ops":{"allow_data_to":["bitbucket/*/*"]}}`, "owner segment"},
		"a wildcard owner, mirror": {`{"ops":{"allow_repos":["bitbucket/*/*"]}}`, "owner segment"},
	} {
		for _, version := range []int{13, 14} {
			t.Run(name+"/v"+itoa(version), func(t *testing.T) {
				_, _, err := Decode([]byte(accountsNodeAt(version, tc.accounts, "")))
				if err == nil {
					t.Fatalf("version %d accepted %s", version, tc.accounts)
				}
				// Below 14 the whole pattern grammar is gone, so any wildcard is
				// refused as one; from 14 the entry reaches the pattern rule, which
				// names the segment that carries the wildcard.
				want := tc.want
				if version < accountPatternVersion {
					want = "carries a wildcard"
				}
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal does not say %q: %v", want, err)
				}
			})
		}
	}
}

// TestAccountHasNoAllowRepos: the account's record is allow_data_to alone (R1,
// D3800/D3801). The retired allow_repos is not a member a caller reads or
// writes: it is taken at decode and folded into AllowDataTo (accountOf, R6), so
// one spelling reaches every caller and no second field can disagree with the
// first. The mutation this kills is putting the mirror back on the record: a
// caller could then read a reach the node's own word does not state, which is
// the tie this task removes.
func TestAccountHasNoAllowRepos(t *testing.T) {
	typ := reflect.TypeOf(Account{})
	if typ.NumField() != 1 {
		t.Fatalf("Account has %d members, want AllowDataTo alone", typ.NumField())
	}
	if f := typ.Field(0); f.Name != "AllowDataTo" || f.Tag.Get("json") != "allow_data_to" {
		t.Fatalf("Account's member = %s %q, want AllowDataTo spelled allow_data_to", f.Name, f.Tag.Get("json"))
	}
	// A node the release behind wrote carries the retired spelling only, and
	// this reader takes it: Reach answers the account's list, so no caller
	// knows which spelling the node used.
	node, err := decodeNode(t, accountsNode(`{"ops":{"allow_repos":["github/acme/app"]}}`, ""))
	if err != nil {
		t.Fatalf("a node carrying the retired spelling was refused: %v", err)
	}
	if got := node.Accounts["ops"].Reach(); !slices.Equal(got, []string{"github/acme/app"}) {
		t.Errorf("Reach = %v, want the retired spelling folded in", got)
	}
	// And what this release writes carries the new spelling alone.
	raw, err := json.Marshal(map[string]Account{"ops": NewAccount([]string{"github/acme/app"})})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "allow_repos") {
		t.Errorf("the written record still carries the retired member: %s", raw)
	}
	if !strings.Contains(string(raw), `"allow_data_to"`) {
		t.Errorf("the written record does not carry allow_data_to: %s", raw)
	}
	// NewAccount never shares a backing array with its caller: mutating the
	// slice passed must not move the published record.
	list := []string{"github/acme/app"}
	written := NewAccount(list)
	list[0] = "github/acme/other"
	if written.Reach()[0] != "github/acme/app" {
		t.Errorf("NewAccount aliased its input: %v", written)
	}
}

// TestAccountDecodesOldFieldOnly: a node the release behind wrote carries only
// allow_repos, and this release still reads it (R6, the lenient reader): the
// entry decodes and Reach answers the retired spelling. The new spelling alone
// decodes too, and when both are present AllowDataTo is the one answered
// (accountOf).
func TestAccountDecodesOldFieldOnly(t *testing.T) {
	node, err := decodeNode(t, accountsNode(`{"ops":{"allow_repos":["github/acme/app"]}}`, ""))
	if err != nil {
		t.Fatalf("a node with only the old field was refused: %v", err)
	}
	if got := node.Accounts["ops"].Reach(); !slices.Equal(got, []string{"github/acme/app"}) {
		t.Errorf("Reach = %v, want the mirror", got)
	}
	node, err = decodeNode(t, accountsNode(`{"ops":{"allow_data_to":["github/acme/app"]}}`, ""))
	if err != nil {
		t.Fatalf("a node with only the new field was refused: %v", err)
	}
	if got := node.Accounts["ops"].Reach(); !slices.Equal(got, []string{"github/acme/app"}) {
		t.Errorf("Reach = %v, want allow_data_to", got)
	}
}

// TestEmptyAccountDecodes: an account that serves nobody is a state a node may
// state on the READ path (D3807) — an emptied account must not stall an update —
// so an empty, null or absent list decodes and Reach answers the empty list. A
// stated allow_data_to decides on its presence and not on its length, so an empty
// or null one beside a mirror is the account that serves nobody rather than the
// account the mirror describes. The
// WRITE path refuses the same bytes: DeriveOwnAccounts leaves an emptied account
// out of the block rather than publishing an entry for it, so a node the writer
// is handed carrying one is a derivation that went wrong, and the publisher's
// gate names it. What stays refused on both paths is a wildcard or a
// non-canonical entry (TestAccountListExact): those are a different list, not an
// empty one.
func TestEmptyAccountDecodes(t *testing.T) {
	for name, accounts := range map[string]string{
		"an empty allow_data_to":                   `{"ops":{"allow_data_to":[]}}`,
		"an empty allow_repos":                     `{"ops":{"allow_repos":[]}}`,
		"a null allow_data_to":                     `{"ops":{"allow_data_to":null}}`,
		"a null allow_repos":                       `{"ops":{"allow_repos":null}}`,
		"no list at all":                           `{"ops":{}}`,
		"an empty allow_data_to beside the mirror": `{"ops":{"allow_data_to":[],"allow_repos":["github/acme/app"]}}`,
		"a null allow_data_to beside the mirror":   `{"ops":{"allow_data_to":null,"allow_repos":["github/acme/app"]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			node, err := decodeNode(t, accountsNode(accounts, ""))
			if err != nil {
				t.Fatalf("Decode refused %s: %v", accounts, err)
			}
			if got := node.Accounts["ops"].Reach(); len(got) != 0 {
				t.Errorf("Reach = %v, want the empty list", got)
			}
			_, _, err = DecodeStrict([]byte(accountsNode(accounts, "")))
			if err == nil {
				t.Fatalf("the writer's gate accepted %s, which the derivation never writes", accounts)
			}
			if !strings.Contains(err.Error(), "accounts.ops.allow_data_to") {
				t.Errorf("the refusal does not name the empty list: %v", err)
			}
		})
	}
}

// accountBlockOf is the accounts block of a marshalled node, entry by entry.
func accountBlockOf(t *testing.T, raw []byte) map[string]json.RawMessage {
	t.Helper()
	var members map[string]json.RawMessage
	if err := json.Unmarshal(raw, &members); err != nil {
		t.Fatal(err)
	}
	block, ok := members["accounts"]
	if !ok {
		t.Fatalf("the published node carries no accounts block: %s", raw)
	}
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(block, &entries); err != nil {
		t.Fatal(err)
	}
	return entries
}

// TestTheReleaseBehindRefusesAVersion15Node is the pin R1 exists for: the node
// this release writes no longer carries the member the release behind reads, and
// the version bump (D3802) is what makes that reader refuse the node as a whole,
// by number, instead of halting partway through its accounts block. A run in
// flight holds an image of the release behind, and the bump is what turns the
// dropped member into one sentence naming the release that reads the node
// (`fugaro update`), rather than a bootstrap that stops on a node it cannot
// honour.
//
// The mutations this kills are dropping the bump and dropping the row: with the
// version still 14 the release behind's own account reader meets
// `unknown field "allow_data_to"` in every entry, and with no VersionSince row
// the refusal cannot name the release that reads the node.
func TestTheReleaseBehindRefusesAVersion15Node(t *testing.T) {
	derived, err := DeriveAccounts(
		map[string]Profile{"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"ops"}}}},
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"acme/app"}}}, nil, nil)
	if err != nil {
		t.Fatalf("DeriveAccounts: %v", err)
	}
	node, err := decodeNode(t, accountsNode("", ""))
	if err != nil {
		t.Fatal(err)
	}
	node.Accounts = derived
	raw, err := json.Marshal(node)
	if err != nil {
		t.Fatalf("marshalling the published node: %v", err)
	}
	entries := accountBlockOf(t, raw)
	if len(entries) == 0 {
		t.Fatalf("the published accounts block is empty: %s", raw)
	}
	for _, name := range sortedStringKeys(entries) {
		if strings.Contains(string(entries[name]), "allow_repos") {
			t.Errorf("accounts.%s still carries the retired member: %s", name, entries[name])
		}
		if !strings.Contains(string(entries[name]), `"allow_data_to"`) {
			t.Errorf("accounts.%s does not carry allow_data_to: %s", name, entries[name])
		}
	}
	if node.Version != Version {
		t.Fatalf("the published node is version %d, want %d", node.Version, Version)
	}
	// The release behind refuses by version, and its sentence names the release
	// that reads the node: Version 15 arrived in 0.41.0 (VersionSince), which is
	// the fix the operator is given instead of a node read with the accounts
	// block dropped.
	sentence := SkewSentence(&VersionError{Found: Version, Understood: Version - 1}, ReaderRunner)
	rel, ok := VersionRelease(Version)
	if !ok || rel == "" {
		t.Fatalf("VersionSince has no row for version %d", Version)
	}
	for _, want := range []string{itoa(Version), rel, "fugaro update"} {
		if !strings.Contains(sentence, want) {
			t.Errorf("the release behind's refusal does not say %q: %s", want, sentence)
		}
	}
	// The emptied account is left out of the derived block, so the writer never
	// has to land an entry for it.
	emptied, err := DeriveOwnAccounts(
		map[string]config.ClaudeAccount{"ops": {}},
		nil, map[string]RepoAccount{"acme/app": {Provider: "github"}})
	if err != nil {
		t.Fatalf("DeriveOwnAccounts: %v", err)
	}
	if _, ok := emptied["ops"]; ok {
		t.Error("an emptied account is derived, want it left out")
	}
}

// decodeNode decodes a policy node that must decode.
func decodeNode(t *testing.T, raw string) (*Policy, error) {
	t.Helper()
	p, found, err := Decode([]byte(raw))
	if err != nil {
		return nil, err
	}
	if !found {
		t.Fatal("Decode found no policy")
	}
	return p, nil
}

// decodeStrictNode decodes a policy node through the WRITER's gate — the read
// publish makes before it lands bytes (DecodeStrict), which applies the rules
// Decode has dropped.
func decodeStrictNode(t *testing.T, raw string) (*Policy, error) {
	t.Helper()
	p, found, err := DecodeStrict([]byte(raw))
	if err != nil {
		return nil, err
	}
	if !found {
		t.Fatal("DecodeStrict found no policy")
	}
	return p, nil
}

// coveredAccounts is an accounts block defining the one account the profile
// below it names: the shape every refusal test breaks one field of. It carries
// the allow_repos mirror alone, which is the node the release behind writes and
// this release still reads.
const coveredAccounts = `{"ops":{"allow_repos":["github/acme/app","github/acme/tools"]}}`

// coveredProfile is a profile that serves that account over exactly the
// repositories the account covers: the pair the subset rule accepts, and so the
// shape that publishes under either reader — the read path has dropped the rule
// (D3805) and the write path keeps it one more release (D3801).
const coveredProfile = `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
	`"claude_accounts":["ops"],"allow_repos":["github/acme/app","github/acme/tools"]}}`

// TestProfileAllowReposMustBeCoveredByAccount is the subset rule (D3) where
// this release still applies it: the WRITE path (strict, DecodeStrict), which
// is the publisher's own gate and the rules CheckProfiles hands the deployer
// and the `project profile` guard. A profile's own allow_repos may only narrow
// what the accounts it serves cover, never widen it: the account is the
// credential and a repository the account does not cover is one the token must
// never reach. The mutation is deleting the coverage loop: the node then lands
// under which a run of that repository holds a token whose owner said it may not
// be used there.
//
// The read path has dropped the rule (D3805), which is why every case below
// names DecodeStrict: the same bytes Decode now accepts are the bytes the writer
// refuses, and the two lines in TestPublishedProfilesReadByTheReleaseBehind are
// that pair.
//
// The refusal must name both lists and the repository that is in one and not
// the other (design §4.4 row 2), because the fix differs with which list is
// wrong.
func TestProfileAllowReposMustBeCoveredByAccount(t *testing.T) {
	profile := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["ops"],"allow_repos":["github/acme/app","github/acme/other"]}}`
	raw := accountsNode(coveredAccounts, profile)
	_, _, err := DecodeStrict([]byte(raw))
	if err == nil {
		t.Fatal("a profile admitting a repository its account does not cover was accepted by the writer's gate")
	}
	for _, want := range []string{
		"profiles.standard.claude_accounts",
		"github/acme/other",             // the repository in one list and not the other
		"accounts.ops.allow_data_to",    // the account's list, by name
		"profiles.standard.allow_repos", // the profile's list, by name
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The read path has dropped the rule: the same bytes decode.
	if _, err := decodeNode(t, raw); err != nil {
		t.Errorf("the read path refused a profile the rule no longer holds it to: %v", err)
	}
	// A subset is covered: the profile's list narrows the account's.
	subset := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["ops"],"allow_repos":["github/acme/app"]}}`
	if _, err := decodeStrictNode(t, accountsNode(coveredAccounts, subset)); err != nil {
		t.Fatalf("a profile narrower than its account was refused: %v", err)
	}
	// And the covered case itself lands.
	if _, err := decodeStrictNode(t, accountsNode(coveredAccounts, coveredProfile)); err != nil {
		t.Fatalf("the covered profile was refused: %v", err)
	}
	// Two accounts: EVERY one must cover the profile, not just one of them. A
	// profile served by two accounts is two jobs, and the repository reaches
	// whichever the run selects.
	two := `{"ops":{"allow_repos":["github/acme/app","github/acme/tools"]},"narrow":{"allow_repos":["github/acme/app"]}}`
	profileTwo := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["narrow","ops"],"allow_repos":["github/acme/app","github/acme/tools"]}}`
	_, _, err = DecodeStrict([]byte(accountsNode(two, profileTwo)))
	if err == nil || !strings.Contains(err.Error(), "accounts.narrow.allow_data_to") {
		t.Fatalf("a profile admitted by one account and not the other was accepted: %v", err)
	}
}

// TestProfileWithAccountsNeedsOwnExactAllowRepos: a profile that serves an
// account must write its own allow_repos, exactly, on the write path. An absent
// list means the project's (§4.1), which no account is required to cover — so
// the subset rule cannot be decided against it — and a wildcard makes the same
// question undecidable from the other end. The mutation is reading an absent
// list as the project's and skipping the rule: the profile then admits every
// repository the project enrolls while its accounts cover some of them, which is
// precisely the widening the rule exists to prevent.
func TestProfileWithAccountsNeedsOwnExactAllowRepos(t *testing.T) {
	noList := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","claude_accounts":["ops"]}}`
	_, _, err := DecodeStrict([]byte(accountsNode(coveredAccounts, noList)))
	if err == nil || !strings.Contains(err.Error(), "profiles.standard.claude_accounts") {
		t.Fatalf("a profile serving an account with no allow_repos of its own: %v", err)
	}
	if !strings.Contains(err.Error(), "must write its own allow_repos") {
		t.Errorf("the refusal does not name the missing list: %v", err)
	}
	// The read path has dropped the rule: the same bytes decode.
	if _, err := decodeNode(t, accountsNode(coveredAccounts, noList)); err != nil {
		t.Errorf("the read path refused an absent profile list: %v", err)
	}

	wildcard := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["ops"],"allow_repos":["github/acme/*"]}}`
	_, _, err = DecodeStrict([]byte(accountsNode(coveredAccounts, wildcard)))
	if err == nil || !strings.Contains(err.Error(), "profiles.standard.allow_repos[0]") {
		t.Fatalf("a profile serving an account with a wildcard list: %v", err)
	}
	if !strings.Contains(err.Error(), "carries a wildcard") {
		t.Errorf("the refusal does not name the wildcard: %v", err)
	}
	// A profile that serves NO account is untouched by both rules: the
	// project's list applies, wildcards and all, which is every profile of
	// this release's predecessor — and both readers take it.
	plain := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","allow_repos":["github/acme/*"]}}`
	if _, err := decodeStrictNode(t, accountsNode(coveredAccounts, plain)); err != nil {
		t.Fatalf("a profile serving no account was refused by the writer's gate: %v", err)
	}
	if _, err := decodeNode(t, accountsNode(coveredAccounts, plain)); err != nil {
		t.Fatalf("a profile serving no account was refused by the read path: %v", err)
	}
}

// TestPublishedProfilesReadByTheReleaseBehind is the profile half of the pin
// D3801 exists for. The release behind applies the subset rule when it reads a
// node, and it refuses the whole node over one profile (F6) — so this release
// must not publish a profile/account pair the rule rejects, or a run in flight,
// the credentials service and every older CLI lose the whole policy. That is why
// the write path keeps the rule one more release while the read path drops it:
// the node the writer lands is the node the release behind can read, and the
// node release N+1 writes is the node this release's runs read.
func TestPublishedProfilesReadByTheReleaseBehind(t *testing.T) {
	uncovered := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["ops"],"allow_repos":["github/acme/app","github/acme/other"]}}`
	raw := accountsNode(coveredAccounts, uncovered)
	p, err := decodeNode(t, raw)
	if err != nil {
		t.Fatalf("the read path refused a node it has dropped the rule for: %v", err)
	}
	// Both write-path gates refuse it: the publisher's own gate on the bytes
	// (DecodeStrict), and the values the `project profile` guard and the
	// deployer's validation are held to (CheckProfiles).
	if _, _, err := DecodeStrict([]byte(raw)); err == nil {
		t.Error("the publisher's gate accepted a profile its account does not cover: the release behind refuses the whole node over it")
	}
	if err := CheckProfiles(p.Profiles, p.Accounts); err == nil {
		t.Error("CheckProfiles accepted a profile its account does not cover")
	}
	// The pair the writer does land is one both readers take.
	if _, err := decodeStrictNode(t, accountsNode(coveredAccounts, coveredProfile)); err != nil {
		t.Errorf("the writer's gate refused the covered profile: %v", err)
	}
}

// TestProfileAccountMustBeInTheAccountsBlock: an account's policy list is what
// says which repositories its token may be used by, so a profile naming an
// account the node does not define names a token whose reach is undecidable —
// and, on the job side, a job whose account segment nothing describes. The
// mutation is skipping the membership check: the node decodes and a run is
// admitted on a profile whose account no rule bounds.
func TestProfileAccountMustBeInTheAccountsBlock(t *testing.T) {
	missing := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["ghost"],"allow_repos":["github/acme/app"]}}`
	_, _, err := Decode([]byte(accountsNode(coveredAccounts, missing)))
	if err == nil {
		t.Fatal("a profile naming an account the node does not define was accepted")
	}
	for _, want := range []string{"profiles.standard.claude_accounts[0]", `"ghost"`, "accounts.<name>"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}

	twice := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["ops","ops"],"allow_repos":["github/acme/app"]}}`
	if _, _, err := Decode([]byte(accountsNode(coveredAccounts, twice))); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("an account listed twice: %v", err)
	}

	// A malformed name is refused as a name, and the refusal does not echo it
	// (it may be a pasted value).
	bad := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["Acme Team"],"allow_repos":["github/acme/app"]}}`
	_, _, err = Decode([]byte(accountsNode(coveredAccounts, bad)))
	if err == nil || !strings.Contains(err.Error(), "account name") {
		t.Fatalf("a malformed account name: %v", err)
	}
	if strings.Contains(err.Error(), "Acme Team") {
		t.Errorf("the refusal echoes the malformed name: %v", err)
	}
}

// TestProfileAccountWithAnthropicKeyRefused is D4's no-API-key rule. The
// mutation is dropping the check: the profile publishes, and the account job's
// container then holds a key no OAuth run of it can use — and "which
// credential does this job serve" stops being answerable from the profile.
//
// The entry is the reserved secret's name, which is the spelling a profile can
// carry (config.MountsAnthropicKey documents why the design's other one — a
// provider whose key variable is ANTHROPIC_API_KEY — cannot be written here in
// this release). The variable spelling is refused one rule earlier, by
// CheckSecretName, and the test holds that too: it is refused exactly the same
// way on a profile serving no account, so D4 is not what refuses it, and a
// policy cannot carry an Anthropic key beside a claude_accounts list by that
// route either.
//
// The same entry on a profile that serves NO account is legal: an api-key
// profile is how an installation runs without OAuth at all.
func TestProfileAccountWithAnthropicKeyRefused(t *testing.T) {
	accountsLine := `"claude_accounts":["ops"],"allow_repos":["github/acme/app","github/acme/tools"],`
	profile := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		accountsLine + `"secrets":["` + config.AnthropicSecret + `"]}}`
	_, _, err := Decode([]byte(accountsNode(coveredAccounts, profile)))
	if err == nil {
		t.Fatal("a profile serving accounts and mounting the Anthropic API key was accepted")
	}
	for _, want := range []string{"profiles.standard.secrets[0]", "Anthropic API key", "claude_accounts"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The refusal says which of the two to drop, and never echoes the entry
	// (it may be the value itself).
	if !strings.Contains(err.Error(), "Drop the entry") {
		t.Errorf("the refusal names no fix: %v", err)
	}
	if strings.Contains(err.Error(), config.AnthropicSecret) {
		t.Errorf("the refusal echoes the entry: %v", err)
	}
	// The same entry on a profile serving no account is legal.
	plain := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":["` + config.AnthropicSecret + `"]}}`
	if _, err := decodeNode(t, accountsNode("", plain)); err != nil {
		t.Fatalf("an api-key profile was refused: %v", err)
	}
	// The variable spelling: refused as a secret NAME, with or without
	// accounts, and never reaching D4's sentence.
	variable := config.ReservedSecrets[config.AnthropicSecret]
	for _, withAccounts := range []bool{true, false} {
		body := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":["` + variable + `"]}}`
		if withAccounts {
			body = `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` + accountsLine + `"secrets":["` + variable + `"]}}`
		}
		_, _, err := Decode([]byte(accountsNode(coveredAccounts, body)))
		if err == nil {
			t.Fatalf("a profile mounting the variable %s was accepted", variable)
		}
		if !strings.Contains(err.Error(), "must be a secret name") {
			t.Errorf("the refusal of the variable spelling (accounts: %v) is not the name rule's: %v", withAccounts, err)
		}
		if strings.Contains(err.Error(), "Anthropic API key") {
			t.Errorf("the variable spelling reached D4's rule (accounts: %v): %v", withAccounts, err)
		}
	}
	// An ordinary secret beside the accounts is not what D4 refuses.
	withSecret := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		accountsLine + `"secrets":["deploy-key"]}}`
	if _, err := decodeNode(t, accountsNode(coveredAccounts, withSecret)); err != nil {
		t.Fatalf("a profile serving accounts and a git secret was refused: %v", err)
	}
}

// TestSecretsRefusalUnchanged: the new field is a permission of its own, and it
// does not open the old door. A Claude OAuth token listed in a profile's
// secrets: is refused exactly as it was — the token is added by the deployer,
// never by an operator — and listing the account in claude_accounts beside it
// changes nothing. The mutation is relaxing isClaudeOAuthSecret to allow an
// account the profile also lists: a node could then mount a token through
// secrets: and the account axis, and the deployer's job-naming rule would read
// one where the runner reads the other.
func TestSecretsRefusalUnchanged(t *testing.T) {
	for name, secrets := range map[string]string{
		"the default account's token":   `["claude-oauth-token"]`,
		"a named account's token":       `["claude-oauth-token-ops"]`,
		"a name merely shaped like one": `["claude-oauth-token-nobody"]`,
	} {
		t.Run(name, func(t *testing.T) {
			profile := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
				`"claude_accounts":["ops"],"allow_repos":["github/acme/app","github/acme/tools"],"secrets":` + secrets + `}}`
			_, _, err := Decode([]byte(accountsNode(coveredAccounts, profile)))
			if err == nil {
				t.Fatalf("a profile mounting %s in secrets: was accepted", secrets)
			}
			for _, want := range []string{"person-owned", "phase 5"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("the refusal no longer says %q: %v", want, err)
				}
			}
			// And on its own, with no account listed: the refusal is the
			// secret's, not the pairing's.
			alone := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","secrets":` + secrets + `}}`
			if _, _, err := Decode([]byte(accountsNode("", alone))); err == nil {
				t.Fatalf("a profile mounting %s in secrets: was accepted", secrets)
			}
		})
	}
}

// TestDeriveAccounts: the policy's accounts block is derived from the
// operator's local config, never hand-written (D3): each account's
// allow_data_to slugs are qualified with the provider of the profile(s) naming
// the account, and only accounts some profile names are published. The
// mutations are the ones that make the derived block disagree with the file it
// came from: leaving an account unqualified (an entry no canonical repository
// matches, so the account covers nothing), publishing every configured account
// (a list of repositories on the readable node for an account no job mounts),
// or reading allow_data_to from the wrong account.
func TestDeriveAccounts(t *testing.T) {
	profiles := map[string]Profile{
		"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"ops", "default"}}},
		"mirror":   {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"ops"}}},
	}
	accounts := map[string]config.ClaudeAccount{
		"ops":    {AllowDataTo: []string{"acme/tools", "acme/app"}},
		"unused": {AllowDataTo: []string{"acme/other"}},
	}
	secrets := map[string]config.ProjectSecret{
		"claude-oauth-token": {AllowDataTo: []string{"acme/sandbox"}},
	}
	got, err := DeriveAccounts(profiles, accounts, secrets, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("the derived block = %v, want the two accounts some profile names (and not the configured 'unused')", got)
	}
	if want := []string{"github/acme/app", "github/acme/tools"}; !slices.Equal(got["ops"].Reach(), want) {
		t.Errorf("ops.allow_data_to = %v, want %v (provider-qualified, sorted, deduplicated over both profiles)", got["ops"].Reach(), want)
	}
	if want := []string{"github/acme/sandbox"}; !slices.Equal(got["default"].Reach(), want) {
		t.Errorf("default.allow_data_to = %v, want %v (from project_secrets)", got["default"].Reach(), want)
	}
	// The derived block is what the node's own rules accept, so what publish
	// writes is a policy a reader decodes.
	node, _, err := Decode([]byte(accountsNode(`{"ops":{"allow_repos":["github/acme/app","github/acme/tools"]},"default":{"allow_repos":["github/acme/sandbox"]}}`, coveredProfile)))
	if err != nil {
		t.Fatalf("the derived shape was refused by the node's own rules: %v", err)
	}
	if len(node.Accounts) != 2 {
		t.Errorf("the node's accounts = %v", node.AccountNames())
	}

	// A profile naming an account the file does not define is refused, naming
	// the profile and the block the operator edits (design §4.4 row 1). The
	// assertion is the "no entry" sentence and not just the path: an account
	// that resolves to the zero value is refused by the empty-list rule below
	// too, and a test that accepted either would not be pinning this one.
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"ghost"}}}}, accounts, secrets, nil)
	if err == nil || !strings.Contains(err.Error(), "defines no claude_accounts entry for") {
		t.Fatalf("an undefined account: %v", err)
	}
	if !strings.Contains(err.Error(), "profiles.standard.claude_accounts") {
		t.Errorf("the refusal does not name the profile entry: %v", err)
	}
	// The default account without a project_secrets entry: refused, naming the
	// entry the operator adds — and again the sentence, not the block's name
	// alone, which the empty-list refusal also carries.
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"default"}}}}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "is not stored project-wide") {
		t.Fatalf("the default account with no project_secrets entry: %v", err)
	}
	// An account whose allow_data_to is empty may be used by no repository, so
	// its policy list would be empty — which no profile may serve (and which
	// no project-wide container exists for, D6).
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"ops"}}}},
		map[string]config.ClaudeAccount{"ops": {}}, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "may be used by no repository") {
		t.Fatalf("an account with no allow_data_to: %v", err)
	}
	// A profile that names an account and no provider is refused for the
	// field it is missing, not for the account's repository: this runs before
	// the document is judged (internal/cli/project_cmd.go), and Canonical("",
	// slug) would otherwise answer first and tell the operator their
	// repository is not one. The sentence is validProfiles' own
	// (profiles.go's provider required rule, providerRequired).
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{ClaudeAccounts: []string{"ops"}}}},
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"acme/app"}}}, secrets, nil)
	if err == nil || !strings.Contains(err.Error(), "profiles.standard.provider: a profile must name the provider it serves") {
		t.Fatalf("an account-naming profile with no provider: %v", err)
	}
	if strings.Contains(err.Error(), "is not a repository") {
		t.Errorf("the refusal reports the account's repository rather than the missing provider: %v", err)
	}
	// No profile names an account: the block is absent, not empty.
	got, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{Provider: "github"}}}, accounts, secrets, nil)
	if err != nil || got != nil {
		t.Fatalf("a project serving no account derived %v, %v", got, err)
	}
}

// TestDeriveAccountsRefusesAWildcardEntry: project_secrets.<name>.allow_data_to
// accepts a segment wildcard (config.ProjectSecret.AllowsData, owner ruling of
// 2026-10-27), and the DEFAULT account's entry is the one that reaches a
// published policy node — so this is where a wildcard has to stop. The policy's
// accounts.<name>.allow_data_to is exact (validAccounts refuses a wildcard), and
// the refusal names the block the operator edits rather than letting Canonical
// report a pattern ValidateProjectSecrets accepts as "not a repository".
func TestDeriveAccountsRefusesAWildcardEntry(t *testing.T) {
	profiles := map[string]Profile{
		"standard": {JobProfile: config.JobProfile{Provider: "bitbucket", ClaudeAccounts: []string{"default"}}},
	}
	_, err := DeriveAccounts(profiles, nil, map[string]config.ProjectSecret{
		"claude-oauth-token": {AllowDataTo: []string{"myworkspace/*"}},
	}, nil)
	if err == nil || !strings.Contains(err.Error(), "which is exact") {
		t.Fatalf("a wildcard project_secrets entry reached the policy's account list: %v", err)
	}
	for _, want := range []string{"project_secrets.claude-oauth-token.allow_data_to", "accounts.default.allow_data_to"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "is not a repository") {
		t.Errorf("the refusal calls the pattern not a repository, which project_secrets accepts: %v", err)
	}
	// An exact list for the same account is unaffected.
	got, err := DeriveAccounts(profiles, nil, map[string]config.ProjectSecret{
		"claude-oauth-token": {AllowDataTo: []string{"myworkspace/api"}},
	}, nil)
	if err != nil {
		t.Fatalf("an exact entry was refused: %v", err)
	}
	if want := []string{"bitbucket/myworkspace/api"}; !slices.Equal(got["default"].Reach(), want) {
		t.Errorf("default.allow_data_to = %v, want %v", got["default"].Reach(), want)
	}
}

// TestCheckWrittenAccountFieldsReturnsTheReadError: the member-spelling check
// reads an entry as a map, and an entry it cannot read that way is an error —
// the same error checkWrittenProfileFields returns for the profiles block, and
// never a check that quietly does not run. A spelling check skipped for the
// entry it was written for is the check a case-folded or misspelt member walks
// past, which is the whole failure the check exists to stop, and
// decodeAccountBlock's other guards are not something this one may lean on:
// they are what a later change to that function can remove.
//
// The error is unreachable through Decode (the strict decode refuses anything
// that is not an object first, which TestAccountsBlockStrictDecode's "an entry
// that is not an object" case pins), so the guard is held here, where it can be
// reached, rather than through a document no Parse can produce. The mutation is
// restoring the `err == nil` guard this function was extracted from: the four
// cases below then pass silently.
func TestCheckWrittenAccountFieldsReturnsTheReadError(t *testing.T) {
	for name, raw := range map[string]string{
		"an entry that is not an object": `["github/acme/app"]`,
		"a number":                       `5`,
		"a string":                       `"github/acme/app"`,
		"an object with trailing data":   `{"allow_repos":["github/acme/app"]} junk`,
	} {
		t.Run(name, func(t *testing.T) {
			err := checkWrittenAccountFields("ops", json.RawMessage(raw))
			if err == nil {
				t.Fatalf("%s was read as an entry whose members are spelled correctly: the spelling check did not run", name)
			}
			if !strings.Contains(err.Error(), "accounts.ops") {
				t.Errorf("the refusal does not name the entry it is about: %v", err)
			}
		})
	}

	// The two refusals the check itself makes, unchanged by the extraction: a
	// member spelled in another case, and a name no member answers to.
	for name, tc := range map[string]struct{ raw, want string }{
		"a case-folded member": {`{"Allow_Repos":["github/acme/app"]}`, "write allow_repos"},
		"an unknown member":    {`{"allow_repo":["github/acme/app"]}`, `unknown field "allow_repo"`},
	} {
		t.Run(name, func(t *testing.T) {
			err := checkWrittenAccountFields("ops", json.RawMessage(tc.raw))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want a refusal naming %q, got %v", tc.want, err)
			}
		})
	}

	// And the documented spelling passes, so the error is the reader's and not
	// a blanket refusal of the block.
	if err := checkWrittenAccountFields("ops", json.RawMessage(`{"allow_repos":["github/acme/app"]}`)); err != nil {
		t.Errorf("the documented spelling was refused: %v", err)
	}
}

// TestAccountsBlockRefusesTheReviewVariantSuffix: an account of the published
// policy whose own name ends in the review-only job variant's suffix is
// refused where the block is read (CSR7, the owner's ruling of 2026-11-04,
// config.ReviewVariantSuffix). The variant's job name and service account are
// the coding job's with the suffix on the account segment, so such an account
// derives exactly the name and the service account of another account's review
// variant: the coding job of that name mounts the App key, which the review
// container must never be able to read (O1). The rule is config's, asked here
// through config.ValidClaudeAccountRef as every other account name of this
// node is, so the policy and the local config refuse one name with one
// sentence.
//
// The mutation is dropping the suffix case from config.ValidClaudeAccountRef:
// the node decodes and an installation publishes a policy the deployer has to
// refuse later, or — worse, on a node published by hand — one whose variant
// runs as an account that mounts the key.
func TestAccountsBlockRefusesTheReviewVariantSuffix(t *testing.T) {
	const name = "ops-review"
	const accounts = `{"` + name + `":{"allow_repos":["github/acme/app"]}}`
	_, _, err := Decode([]byte(accountsNode(accounts, "")))
	if err == nil {
		t.Fatalf("a node defining the account %s was accepted", name)
	}
	if !strings.Contains(err.Error(), "accounts."+name) {
		t.Errorf("the refusal does not name the field the account is written at: %v", err)
	}
	// The sentence is config's own (config.ValidClaudeAccountRef), which is
	// what keeps the policy and the local config from parting company; the
	// path echoes the key because the key IS the path here, and the sentence
	// after it names the suffix rather than the account.
	if !strings.Contains(err.Error(), `may not end in "`+config.ReviewVariantSuffix+`"`) {
		t.Errorf("the refusal does not carry the suffix rule's sentence: %v", err)
	}

	// A profile naming it is refused too, at the entry that names it: the
	// accounts block and the reference to it are the same rule.
	profile := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
		`"claude_accounts":["` + name + `"],"allow_repos":["github/acme/app"]}}`
	if _, _, err := Decode([]byte(accountsNode(accounts, profile))); err == nil {
		t.Errorf("a profile serving the account %s was accepted", name)
	}
}

// TestDeriveAccountsPublishesTheProjectsAnthropicKey: the project's own
// Anthropic API key is an axis value the policy's accounts block must carry,
// and this is the ONE path that writes that block (every publish, `fugaro
// update` and the deployer's discovery call DeriveAccounts). Without an entry
// for the sentinel the block would hold none, and the credentials service
// intersects a repository's admission with that block (credsvc's
// admittedAccounts reads shared.Accounts[name]) — so a sentinel no derive could
// write is a review class no installation could ever be served by, however the
// service's candidate list is built (the mutation is exactly that: taking the
// sentinel's branch out of DeriveAccounts makes every case below red with "the
// local config defines no claude_accounts entry").
//
// The list it publishes is the naming profiles' own allow_repos, and it is
// kept to the reach the key itself has (config.ProjectSecretReaches: the
// project_secrets entry where there is one, D2's sweep where there is not), so
// the accounts block can never admit a repository the operator's own key entry
// excludes. The last cases are the refusals, each naming the block the operator
// edits.
func TestDeriveAccountsPublishesTheProjectsAnthropicKey(t *testing.T) {
	sentinel := config.AnthropicKeyAccount
	profiles := func(accounts ...string) map[string]Profile {
		return map[string]Profile{
			"standard": {JobProfile: config.JobProfile{
				Provider:       "github",
				AllowRepos:     []string{"github/acme/app", "github/acme/tools"},
				ClaudeAccounts: accounts,
			}},
		}
	}
	got, err := DeriveAccounts(profiles(sentinel), nil, nil, nil)
	if err != nil {
		t.Fatalf("a profile naming the project's own key derived no block: %v", err)
	}
	if want := []string{"github/acme/app", "github/acme/tools"}; !slices.Equal(got[sentinel].Reach(), want) {
		t.Errorf("accounts.%s.allow_data_to = %v, want %v (the profile's own list as it stands)", sentinel, got[sentinel].Reach(), want)
	}
	// The derived block is what the node's own rules accept, written exactly as
	// publish writes it: the profile lists the sentinel and the block carries
	// it. This is the assertion the finding's "no supported path can write it"
	// is about — a published node carrying the sentinel decodes.
	block, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := Decode([]byte(accountsNode(string(block),
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","claude_accounts":["`+sentinel+`"],`+
			`"allow_repos":["github/acme/app","github/acme/tools"]}}`)))
	if err != nil {
		t.Fatalf("the derived block was refused by the node's own rules: %v", err)
	}
	if want := []string{"github/acme/app", "github/acme/tools"}; !slices.Equal(node.Accounts[sentinel].Reach(), want) {
		t.Errorf("the node's accounts.%s.allow_data_to = %v, want %v", sentinel, node.Accounts[sentinel].Reach(), want)
	}

	// A project_secrets entry for the key narrows the list — a wildcard entry
	// is a gate and never the list itself, because the published list is exact
	// (D3) while a project_secrets entry may carry a segment wildcard.
	for name, tc := range map[string]struct {
		entry config.ProjectSecret
		want  []string
	}{
		"an exact entry":     {config.ProjectSecret{AllowDataTo: []string{"acme/app"}}, []string{"github/acme/app"}},
		"a segment wildcard": {config.ProjectSecret{AllowDataTo: []string{"acme/*"}}, []string{"github/acme/app", "github/acme/tools"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := DeriveAccounts(profiles(sentinel), nil, map[string]config.ProjectSecret{config.AnthropicSecret: tc.entry}, nil)
			if err != nil {
				t.Fatalf("an installation holding the key for %v: %v", tc.entry.AllowDataTo, err)
			}
			if !slices.Equal(got[sentinel].Reach(), tc.want) {
				t.Errorf("accounts.%s.allow_data_to = %v, want %v", sentinel, got[sentinel].Reach(), tc.want)
			}
		})
	}

	// The key's entry reaching none of the profile's repositories: refused, and
	// the refusal names both lists' blocks — the profile's own allow_repos and
	// the key's entry — because the two fixes it offers are on those two.
	_, err = DeriveAccounts(profiles(sentinel), nil, map[string]config.ProjectSecret{config.AnthropicSecret: {AllowDataTo: []string{"acme/other"}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "may serve no repository") {
		t.Fatalf("the key reaching none of the profile's repositories: %v", err)
	}
	for _, want := range []string{"profiles.standard.claude_accounts", "accounts." + sentinel + ".allow_data_to", "profiles." + "standard" + ".allow_repos", "project_secrets." + config.AnthropicSecret + ".allow_data_to"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
	// A profile that names the sentinel and writes no allow_repos of its own is
	// refused the same way: the list is built from that field, so there is
	// nothing to publish (and D3's own refusal is about a profile that lists
	// accounts without a list at all).
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{sentinel}}}}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "may serve no repository") {
		t.Fatalf("a profile naming the key with no allow_repos of its own: %v", err)
	}
	// A wildcard on the profile's own list is refused at the derive (as it is
	// for an account's entry): the published list is exact, and the refusal
	// names the profile's list rather than reporting a value the profile's own
	// rules would call a pattern.
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{
		Provider: "github", AllowRepos: []string{"github/acme/*"}, ClaudeAccounts: []string{sentinel},
	}}}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "a pattern, and the project's own key's list is published as accounts."+sentinel+".allow_data_to, which is exact") {
		t.Fatalf("a wildcard profile list under the sentinel: %v", err)
	}
	if strings.Contains(err.Error(), "is not a repository") {
		t.Errorf("the refusal calls the pattern not a repository, which a profile's own list may spell: %v", err)
	}
	// A profile list this block cannot spell at all (an entry with no provider)
	// is refused where the list is built, rather than reaching accounts.<name>
	// as a value a run's own reader would then have to refuse.
	_, err = DeriveAccounts(map[string]Profile{"standard": {JobProfile: config.JobProfile{
		Provider: "github", AllowRepos: []string{"acme/app"}, ClaudeAccounts: []string{sentinel},
	}}}, nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "which is not a repository as this block spells one") {
		t.Fatalf("a profile list with no provider segment: %v", err)
	}
}

// TestDeriveAccountsPublishesTheProjectsProviderKey: the account axis's second
// non-account value (AK6a) is an axis value this block must carry, on the same
// terms as the sentinel above — without an entry for it, the credentials
// service's admittedAccounts (which intersects a repository's child admission
// with shared.Accounts[name]) would admit nothing for it, so a profile that
// publishes the provider key would be a review no installation could be served
// by. DeriveAccounts is the one path that writes the block.
//
// One rule is the provider key's own and is the reason this is a test of its
// own rather than another case above: the credential is the credentials
// service's, held once for the project, so no project_secrets entry narrows its
// reach (config.ProjectSecretReaches answers every repository for the name, and
// ValidateProjectSecrets could not admit an entry under it) — the naming
// profiles' own allow_repos IS the published list, not a bound on one. The
// mutation is taking the value's branch out of DeriveAccounts: then the value
// takes the account path, and every case below is red with "is not defined
// here" (the local config defines no claude_accounts entry for it, and can
// define none).
func TestDeriveAccountsPublishesTheProjectsProviderKey(t *testing.T) {
	value := config.ProviderKeyAccount
	profiles := func(allowRepos []string) map[string]Profile {
		return map[string]Profile{
			"standard": {JobProfile: config.JobProfile{
				Provider:       "github",
				AllowRepos:     allowRepos,
				ClaudeAccounts: []string{value},
			}},
		}
	}
	want := []string{"github/acme/app", "github/acme/tools"}
	got, err := DeriveAccounts(profiles([]string{"github/acme/app", "github/acme/tools"}), nil, nil, nil)
	if err != nil {
		t.Fatalf("a profile naming the provider key derived no block: %v", err)
	}
	if !slices.Equal(got[value].Reach(), want) {
		t.Errorf("accounts.%s.allow_data_to = %v, want %v (the profile's own list as it stands)", value, got[value].Reach(), want)
	}
	// The derived block is what the node's own rules accept, and the profile's
	// authority is unchanged: the entry is a reference (config.
	// ValidClaudeAccountRef), and the block is what makes it satisfiable.
	block, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	node, _, err := Decode([]byte(accountsNode(string(block),
		`{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h","claude_accounts":["`+value+`"],`+
			`"allow_repos":["github/acme/app","github/acme/tools"]}}`)))
	if err != nil {
		t.Fatalf("the derived block was refused by the node's own rules: %v", err)
	}
	if !slices.Equal(node.Accounts[value].Reach(), want) {
		t.Errorf("the node's accounts.%s.allow_data_to = %v, want %v", value, node.Accounts[value].Reach(), want)
	}
	// No project_secrets entry narrows the list: one for the project's own key
	// beside it leaves the provider key's list whole, and so does one written
	// under the provider key's own name — which no installation may write
	// (ValidateProjectSecrets admits only ReservedSecrets' names, and
	// ProviderKeySecret is deliberately not one), and which this function must
	// therefore not read as a bound either.
	for name, secrets := range map[string]map[string]config.ProjectSecret{
		"the project's own key, narrowed to another repository": {config.AnthropicSecret: {AllowDataTo: []string{"acme/other"}}},
		"an entry under the provider key's own name":            {config.ProviderKeySecret: {AllowDataTo: []string{"acme/other"}}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := DeriveAccounts(profiles([]string{"github/acme/app", "github/acme/tools"}), nil, secrets, nil)
			if err != nil {
				t.Fatalf("an installation holding %v: %v", secrets, err)
			}
			if !slices.Equal(got[value].Reach(), want) {
				t.Errorf("accounts.%s.allow_data_to = %v, want %v: the provider key is held for the whole project, and the profiles naming it are the whole of its bound", value, got[value].Reach(), want)
			}
		})
	}

	// The refusals, each naming the list the operator edits. A profile naming
	// the value with no allow_repos of its own has nothing to publish, and the
	// sentence says why in this value's own words: no project_secrets entry
	// narrows it, so there is no second block to go and edit.
	_, err = DeriveAccounts(profiles(nil), nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "the project's provider key may serve no repository") {
		t.Fatalf("a profile naming the provider key with no allow_repos of its own: %v", err)
	}
	for _, want := range []string{"profiles.standard.claude_accounts", "accounts." + value + ".allow_data_to", "profiles.standard.allow_repos", "no project_secrets entry narrows it", "take the provider key off the profile"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "project_secrets.") {
		t.Errorf("the refusal names a project_secrets entry, which this value cannot have (ValidateProjectSecrets admits only ReservedSecrets' names): %v", err)
	}
	// A wildcard on the profile's own list is refused at the derive, naming the
	// published block as exact rather than reporting a value the profile's own
	// rules would call a pattern.
	_, err = DeriveAccounts(profiles([]string{"github/acme/*"}), nil, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "a pattern, and the project's provider key's list is published as accounts."+value+".allow_data_to, which is exact") {
		t.Fatalf("a wildcard profile list under the provider key: %v", err)
	}
	if strings.Contains(err.Error(), "is not a repository") {
		t.Errorf("the refusal calls the pattern not a repository, which a profile's own list may spell: %v", err)
	}
}

// TestDeriveAccountsAdmitsARepositorysOwnAccount — THE RED STEP — is the
// per-repository source of the accounts block: a repository whose runs are not
// on a profile job (every Bitbucket repository, and every repository no
// workflow sends to a shared one) names its accounts in its own repos entry,
// and the published block carries the repository's canonical name for each of
// them. Without it the block has no entry for the account at all, so the
// credentials service's intersection with the repository's child admission is
// empty and every model call of its runs is answered 503 state_unavailable.
//
// The mutation is dropping the repos argument's merge in DeriveAccounts (or
// dropping the call to deriveRepoAccounts): the derived block then comes back
// nil for this config and the two assertions below fail naming the account.
//
// The canonical name is the assertion that matters and not the owner/name the
// file spells: allow_repos is provider-qualified, and the qualification is the
// repository entry's own provider — the one place a per-repository job's
// provider is stated.
func TestDeriveAccountsAdmitsARepositorysOwnAccount(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{
		"acme-team": {AllowDataTo: []string{"acme/sandbox"}},
	}
	repos := map[string]RepoAccount{
		"acme/sandbox": {Provider: "bitbucket", Accounts: []string{"acme-team"}},
	}
	got, err := DeriveAccounts(nil, accounts, nil, repos)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/acme/sandbox"}; !slices.Equal(got["acme-team"].Reach(), want) {
		t.Fatalf("accounts.acme-team.allow_data_to = %v, want %v (the repository's own entry, qualified with its provider)", got["acme-team"].Reach(), want)
	}
	// The derived block is what the node's own rules accept: what publish
	// writes is a policy a reader decodes, and a run's job reads the same
	// shape.
	if _, _, err := Decode([]byte(accountsNode(`{"acme-team":{"allow_repos":["bitbucket/acme/sandbox"]}}`, ""))); err != nil {
		t.Fatalf("the derived shape was refused by the node's own rules: %v", err)
	}
	// The default account is admitted the same way, through the
	// project_secrets entry that stores its token project-wide — the one
	// source of its list, and the reason a repository entry naming it is
	// refused without one (the next test).
	got, err = DeriveAccounts(nil, nil, map[string]config.ProjectSecret{
		"claude-oauth-token": {AllowDataTo: []string{"acme/sandbox"}},
	}, map[string]RepoAccount{"acme/sandbox": {Provider: "bitbucket", Accounts: []string{"default"}}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/acme/sandbox"}; !slices.Equal(got["default"].Reach(), want) {
		t.Errorf("accounts.default.allow_data_to = %v, want %v (the default account's own project_secrets entry)", got["default"].Reach(), want)
	}
	// A repository entry naming no account states nothing about accounts, which
	// is the shape every entry has today: the block is absent, not empty.
	got, err = DeriveAccounts(nil, accounts, nil, map[string]RepoAccount{"acme/sandbox": {Provider: "bitbucket"}})
	if err != nil || got != nil {
		t.Fatalf("a repository entry naming no account derived %v, %v", got, err)
	}
}

// TestDeriveAccountsRefusesARepositoryEntryItsAccountDoesNotCover is D3 asked
// of a repository's own entry: the account is the credential, and a repository
// the account's own list does not cover is one whose runs the token must never
// reach — so the entry is refused rather than published, with the sentence
// naming the account, the repository and the list the operator edits.
//
// The mutation is skipping the coverage check (repoAccountCovers): the entry
// then publishes an admission for a repository the account's allow_data_to
// excludes, which is the widening this rule exists to prevent — and the
// service's intersection would admit the repository to the account anyway,
// because the child and the node would both name it.
func TestDeriveAccountsRefusesARepositoryEntryItsAccountDoesNotCover(t *testing.T) {
	accounts := map[string]config.ClaudeAccount{
		"acme-team": {AllowDataTo: []string{"acme/other"}},
	}
	repos := map[string]RepoAccount{
		"acme/sandbox": {Provider: "bitbucket", Accounts: []string{"acme-team"}},
	}
	_, err := DeriveAccounts(nil, accounts, nil, repos)
	if err == nil {
		t.Fatal("a repository entry naming an account that does not cover it was published")
	}
	for _, want := range []string{"repos.acme/sandbox.claude_accounts", "acme-team", "acme/other", "claude_accounts.acme-team.allow_data_to"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not say %q: %v", want, err)
		}
	}
	// The provider is required on an entry that names accounts: an allow_repos
	// entry is provider-qualified, and this entry is the only place a
	// per-repository job's provider is stated — refused for the missing field
	// rather than qualified by a guess (providerRequired, the profiles' own
	// rule).
	_, err = DeriveAccounts(nil, accounts, nil, map[string]RepoAccount{
		"acme/sandbox": {Accounts: []string{"acme-team"}},
	})
	if err == nil || !strings.Contains(err.Error(), "repos.acme/sandbox.claude_accounts") {
		t.Fatalf("a repository entry with no provider: %v", err)
	}
	if !strings.Contains(err.Error(), "must name the provider it serves") {
		t.Errorf("the refusal does not name the missing provider: %v", err)
	}
	// An account the config does not define names a token whose repositories
	// are undecidable: refused, naming the block to define.
	_, err = DeriveAccounts(nil, accounts, nil, map[string]RepoAccount{
		"acme/sandbox": {Provider: "bitbucket", Accounts: []string{"ghost"}},
	})
	if err == nil || !strings.Contains(err.Error(), "defines no claude_accounts entry for") {
		t.Fatalf("an undefined account named by a repository entry: %v", err)
	}
	// The default account with no project_secrets entry: the same refusal the
	// profile path makes, because the token has no project-wide copy to be
	// mounted from.
	_, err = DeriveAccounts(nil, nil, nil, map[string]RepoAccount{
		"acme/sandbox": {Provider: "bitbucket", Accounts: []string{"default"}},
	})
	if err == nil || !strings.Contains(err.Error(), "the default account may serve no repository project_secrets does not reach") {
		t.Fatalf("the default account named by a repository entry with no project_secrets entry: %v", err)
	}
}

// TestDeriveAccountsUnionsARepositoryEntryWithAProfile: a profile and a
// repository entry may name one account, and what is published is the union —
// nothing a profile derived is narrowed by a repository entry, and nothing a
// repository entry adds is dropped because a profile also names the account.
// The two are one answer about one credential, and the account's own list is
// the bound on both (the refusal test above).
//
// The account here serves two jobs, which is the case the union is for: a
// github profile serves it (a shared job) and a bitbucket repository's own
// entry names it (a per-repository job). The profile path qualifies the
// account's whole allow_data_to with the profile's provider — the file spells
// a repository as owner/name, and the profile's provider is what makes it
// canonical — so the same repository also appears under the profile's
// provider; the repository entry adds the repository's own canonical name,
// which is the admission that repository's per-repository job reads.
//
// The mutation is assigning instead of unioning in DeriveAccounts' merge loop
// (out[ref] = repoAccounts[ref]): the account then serves only the repository
// its own entry names, and the profile's repository — already admitted, and
// admitted by the node before this change — loses its admission, which is the
// one direction a publish may never move in.
func TestDeriveAccountsUnionsARepositoryEntryWithAProfile(t *testing.T) {
	profiles := map[string]Profile{
		"standard": {JobProfile: config.JobProfile{Provider: "github", ClaudeAccounts: []string{"ops"}}},
	}
	accounts := map[string]config.ClaudeAccount{
		"ops": {AllowDataTo: []string{"acme/app", "acme/sandbox"}},
	}
	repos := map[string]RepoAccount{
		"acme/sandbox": {Provider: "bitbucket", Accounts: []string{"ops"}},
	}
	got, err := DeriveAccounts(profiles, accounts, nil, repos)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"bitbucket/acme/sandbox", "github/acme/app", "github/acme/sandbox"}
	if !slices.Equal(got["ops"].Reach(), want) {
		t.Errorf("accounts.ops.allow_data_to = %v, want %v (the profile's repositories and the repository entry's, as one list)", got["ops"].Reach(), want)
	}
	// One repository both sources name, in the same spelling — a bitbucket
	// profile serving the repository its own entry names — is held once: the
	// union is a set, and a duplicate would be a second admission of the same
	// repository under the same provider.
	got, err = DeriveAccounts(map[string]Profile{
		"standard": {JobProfile: config.JobProfile{Provider: "bitbucket", ClaudeAccounts: []string{"ops"}}},
	}, map[string]config.ClaudeAccount{
		"ops": {AllowDataTo: []string{"acme/sandbox"}},
	}, nil, repos)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"bitbucket/acme/sandbox"}; !slices.Equal(got["ops"].Reach(), want) {
		t.Errorf("accounts.ops.allow_data_to = %v, want %v (one repository named by both sources, held once)", got["ops"].Reach(), want)
	}
	// The account's own list is still the bound: a repository entry naming an
	// account the profile also names is refused when the account does not cover
	// it, exactly as it is without the profile.
	_, err = DeriveAccounts(profiles, accounts, nil, map[string]RepoAccount{
		"acme/elsewhere": {Provider: "bitbucket", Accounts: []string{"ops"}},
	})
	if err == nil || !strings.Contains(err.Error(), "repos.acme/elsewhere.claude_accounts") {
		t.Fatalf("a repository entry outside the account's own list, under a profile that names it too: %v", err)
	}
}
