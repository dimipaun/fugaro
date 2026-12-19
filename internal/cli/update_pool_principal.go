package cli

// update_pool_principal.go is plan task F2 of docs/fixes-after-0-42-2 (#5803):
// 0.42.2's `accounts add` wrote a subscription token's pool of one with no
// owner and no principal, which the publish drops, so the routing check refuses
// the whole node. The policy stage gives such a pool the project principal
// before it publishes, the shape `accounts add` writes now, and writes it into
// the file after the node's write. It runs in the policy migration rather than
// a step before it, so the node and the file are repaired by the one write the
// stage already confirms, and the stage's own tests reach it.

import (
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// poolGivenLine is what the stage says for each pool it repaired.
const poolGivenLine = "pool %s is the project's now: every run may be served from it (it served none before)"

// givePoolsOfOneTheProject returns a copy of lc whose 0.42.2 pools of one carry
// the project principal, and their names; lc itself when there is none. The
// shape is matched exactly: no owner, principal, allowed users or cascade, one
// member that is the same-named claude-oauth credential, and no pool of that
// name the node already publishes with an owner, allowed users or legacy_open.
func givePoolsOfOneTheProject(lc *localcfg.Config, node *projectpolicy.Policy) (*localcfg.Config, []string) {
	if lc == nil || lc.Name == "" {
		return lc, nil
	}
	removed := nameSet(removedNames(lc).Pools)
	var given []string
	for _, p := range lc.Pools {
		if p.Owner != "" || p.Principal != nil || len(p.AllowedUsers) > 0 || p.Cascade || p.LegacyOpen ||
			removed[p.Name] || !slices.Equal(p.Members, []string{p.Name}) ||
			!slices.ContainsFunc(lc.Credentials, func(c config.Credential) bool {
				return c.Name == p.Name && c.Type == config.CredentialTypeClaudeOAuth
			}) {
			continue
		}
		if q, held := craftPoolNamed(node, p.Name); held && (q.Owner != "" || len(q.AllowedUsers) > 0 || q.LegacyOpen) {
			continue
		}
		given = append(given, p.Name)
	}
	if len(given) == 0 {
		return lc, nil
	}
	out := *lc
	out.Pools = givenPools(lc.Pools, given, lc.Name)
	return &out, given
}

// givenPools is pools with the named ones given the project principal, as a
// new slice so the caller's config is not edited under it.
func givenPools(pools []config.Pool, given []string, project string) []config.Pool {
	out := slices.Clone(pools)
	for i := range out {
		if slices.Contains(given, out[i].Name) {
			out[i].Principal = &config.PoolPrincipal{Kind: config.PrincipalProject, ID: project}
		}
	}
	return out
}

// writeLocalPoolPrincipals is the file half, after the node's write: the file
// is re-read so the records earlier stages wrote stay, and a pool someone
// changed since the plan is left as it now is.
func (m *policyMigration) writeLocalPoolPrincipals(cmd *cobra.Command) error {
	// No publish built means the node does not carry the pool, so the file
	// does not take its principal ahead of it.
	if len(m.poolsGiven) == 0 || m.path == "" || m.pub == nil {
		return nil
	}
	old, err := localcfg.ReadConfigFile(m.path)
	if err != nil {
		return userErr("writing the project principal of pool %s into %s: %v", m.poolsGiven[0], m.path, err)
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("writing the project principal of pool %s into %s: %v", m.poolsGiven[0], m.path, err)
	}
	_, given := givePoolsOfOneTheProject(cur, m.node)
	given = slices.DeleteFunc(given, func(name string) bool { return !slices.Contains(m.poolsGiven, name) })
	if len(given) == 0 {
		return nil
	}
	next := *cur
	next.Pools = givenPools(cur.Pools, given, cur.Name)
	return userSave(cmd.OutOrStdout(), m.path, old, &next)
}

// printPoolsGiven is the stage diff's line per repaired pool.
func (m *policyMigration) printPoolsGiven(w io.Writer) {
	if m.pub == nil {
		return
	}
	for _, name := range m.poolsGiven {
		fmt.Fprintf(w, poolGivenLine+"\n", name)
	}
}
