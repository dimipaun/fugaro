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
	derived, err := DeriveOwnAccounts(
		map[string]config.ClaudeAccount{"ops": {AllowDataTo: []string{"acme/app"}}}, nil,
		map[string]RepoAccount{"acme/app": {Provider: "github"}})
	if err != nil {
		t.Fatalf("DeriveOwnAccounts: %v", err)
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
	// An account no enrolled repository reaches is left out of the derived block,
	// so the writer never has to land an empty entry for it.
	emptied, err := DeriveOwnAccounts(
		map[string]config.ClaudeAccount{"ops": {}},
		nil, map[string]RepoAccount{})
	if err != nil {
		t.Fatalf("DeriveOwnAccounts: %v", err)
	}
	if _, ok := emptied["ops"]; ok {
		t.Error("an account with no reach is derived, want it left out")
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

// TestValidProfileAccountsAllowsPatterns: the write-side subset rule is gone
// (D4191, F3), so the profile's own allow_repos is no longer held to anything:
// a workspace pattern is a legal list, an exact list is, a list the accounts do
// not reach is, and no list at all is. Every one of them was refused — the
// pattern as "must write exact repositories", the absent list as undecidable
// against the accounts it serves, the unreached repository as the subset rule
// itself — and none of them is a rule any more, because the account's own
// record is the whole of its reach (D3800/D3805) and a profile is not what
// admits a token to a repository.
//
// The membership rule is what remains, and the last case pins it: an account
// the block does not define is refused wherever it is named.
func TestValidProfileAccountsAllowsPatterns(t *testing.T) {
	const accounts = `{"ops":{"allow_data_to":["github/ws/app"]}}`
	for name, list := range map[string]string{
		"a workspace pattern":                     `,"allow_repos":["github/ws/*"]`,
		"an exact list":                           `,"allow_repos":["github/ws/app"]`,
		"a repository the account does not reach": `,"allow_repos":["github/ws/other"]`,
		"no allow_repos":                          ``,
	} {
		t.Run(name, func(t *testing.T) {
			profile := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
				`"claude_accounts":["ops"]` + list + `}}`
			if _, err := decodeStrictNode(t, accountsNode(accounts, profile)); err != nil {
				t.Errorf("a profile listing an account with %s was refused: %v", name, err)
			}
		})
	}
	t.Run("an account the block does not define", func(t *testing.T) {
		profile := `{"standard":{"provider":"github","cpu":2,"memory":"4Gi","timeout_class":"6h",` +
			`"claude_accounts":["ghost"],"allow_repos":["github/ws/*"]}}`
		if _, err := decodeStrictNode(t, accountsNode(accounts, profile)); err == nil {
			t.Error("a profile naming an account the block does not define was accepted")
		}
	})
}
