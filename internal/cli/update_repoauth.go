package cli

import (
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
)

// authVertex is agent.auth's Vertex spelling, as config.AgentAuths holds it. The
// config package names no constant for this one — the two consts beside it exist
// for the readers that tell those values apart (config's AuthAPIKey, AuthOAuth)
// — and the switch below is a third such reader.
const authVertex = "vertex"

// repoAuthSources is the sources one repository's runs go out on, in the table's
// vocabulary.
//
// It is derived from the repository's own configuration — its agent.auth, and
// under oauth the accounts its own jobs go out on — which is what the migration
// reads to write the table, so the words an operator is shown and the table are
// two projections of ONE answer rather than two answers that can drift.
//
// The oauth accounts are infra.WorkflowAccounts' own answer, and not the
// checkout's agent.oauth_token alone: that function is what decided which job
// variants exist and which token each mounts, so reading it from the job set
// keeps this answer and the deployed jobs from ever naming different accounts.
// That set is the default account alone since JX7, which plans no job per
// named account, so the accounts a run may still reach through the credentials
// service are the routing table's own business and not this line's.
//
// The cascade's answer is the launcher's own credentials first and the project's
// key after them, which is the cascade's two tiers as the ordinary configuration
// writes them (R4: `fallback: auto` is the key in the chain).
func repoAuthSources(ready infra.RepoSpec, cfg *config.Config, lc *localcfg.Config) []routing.Source {
	switch cfg.Agent.Auth {
	case config.AuthOAuth:
		accounts := infra.WorkflowAccounts(cfg, lc, ready.Name)
		out := make([]routing.Source, 0, len(accounts))
		for _, account := range accounts {
			out = append(out, routing.Source{Kind: routing.KindPool, Pool: account})
		}
		return out
	case config.AuthCascade:
		return []routing.Source{{Kind: routing.KindLauncherPool}, {Kind: routing.KindAnthropic}}
	case config.AuthAPIKey:
		return []routing.Source{{Kind: routing.KindAnthropic}}
	case authVertex:
		return []routing.Source{{Kind: routing.KindVertex}}
	}
	return nil
}
