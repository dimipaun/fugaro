package config

import "testing"

// TestAccountAllowDataToTakesWorkspacePattern: a claude account's allow_data_to
// may name a whole workspace with the secret lists' grammar ("ws/*"), which is
// the entry `fugaro accounts allow <account> 'ws/*'` writes — that command runs
// this very validation (runAccountsAllowList) — so an account serving every
// repository of a workspace needs one entry and not one per repository (D3937).
//
// Red before the rule: ValidateClaudeAccounts held the entry to repoSlugRE and
// refused "ws/*" as "must be a repository as owner/name".
func TestAccountAllowDataToTakesWorkspacePattern(t *testing.T) {
	accounts := map[string]ClaudeAccount{"acme-personal": {AllowDataTo: []string{"ws/*"}}}
	if ps := ValidateClaudeAccounts(accounts); len(ps) != 0 {
		t.Fatalf("an account whose allow_data_to names a workspace pattern = %+v, want no refusal", ps)
	}
	// The pattern is the entry, and the reach is asked with the secret lists'
	// own matcher: a repository the workspace holds is admitted, so the accepted
	// entry is not inert.
	if !accounts["acme-personal"].AllowsData("ws/app") {
		t.Error("AllowsData(ws/app) = false for allow_data_to [ws/*], want true")
	}
}

// TestAccountAllowDataToRefusesWildcardOwner: the grammar is the secret lists'
// exactly (invalidAllowDataToEntry), so a wildcard owner is refused: it is every
// workspace, which one owner's credential must never reach ("*/*", "*/app"),
// and the bare "*" with it, since it admits every repository of every workspace
// — the widening the published policy refuses at every version too.
func TestAccountAllowDataToRefusesWildcardOwner(t *testing.T) {
	for _, bad := range []string{"*", "*/*", "*/app"} {
		ps := ValidateClaudeAccounts(map[string]ClaudeAccount{"acme-personal": {AllowDataTo: []string{bad}}})
		if len(ps) != 1 {
			t.Errorf("allow_data_to entry %q = %+v, want one refusal", bad, ps)
		}
	}
	// A pattern is still exactly two segments: a nested path names no repository
	// this list can hold, so it is refused rather than matched loosely.
	if ps := ValidateClaudeAccounts(map[string]ClaudeAccount{"acme-personal": {AllowDataTo: []string{"ws/*/app"}}}); len(ps) != 1 {
		t.Errorf("a three-segment allow_data_to entry = %+v, want one refusal", ps)
	}
}
