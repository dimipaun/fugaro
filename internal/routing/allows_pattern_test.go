package routing

import "testing"

// TestRoutingPoolMemberReachesPattern: a pool reaches a repository through a
// member's own allow_data_to, and that consent is the secret lists' matcher
// (config.ClaudeAccount.AllowsData, D3937): a member naming a whole workspace
// ("ws/*") consents for every repository of it. It is the admission the retired
// walk moves calls by, so a pattern read as an exact string would leave every
// call of a workspace member where it was.
//
// Red before the rule: Account.allowsData compared case-folded for equality, so
// "ws/*" reached no repository and the pool consented to nobody.
func TestRoutingPoolMemberReachesPattern(t *testing.T) {
	m := &migrator{
		in: Installation{
			Accounts: []Account{{Name: "team-a", AllowDataTo: []string{"ws/*"}}},
		},
		pools: []PoolSpec{{Name: SharedPool, Members: []string{"team-a"}}},
	}
	if !m.poolReaches(SharedPool, "ws/app") {
		t.Error("poolReaches(shared, ws/app) = false for a member with allow_data_to [ws/*], want true")
	}
	if m.poolReaches(SharedPool, "other/app") {
		t.Error("poolReaches(shared, other/app) = true for a member with allow_data_to [ws/*], want false")
	}
}
