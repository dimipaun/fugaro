package cli

import (
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
)

// repoAuthSources is the sources one repository's runs go out on, in the table's
// vocabulary.
//
// It is derived from the repository's own configuration — the retired
// `agent.auth` its file writes (auth, read from the raw document, D3761) and
// under oauth the accounts its own jobs go out on — which is what the migration
// reads to write the table, so the words an operator is shown and the table are
// two projections of ONE answer rather than two answers that can drift.
//
// The oauth accounts are infra.WorkflowAccounts' own answer, and not the
// checkout's agent.oauth_token alone: that function is what decided which job
// variants exist and which token each mounts, so reading it from the job set
// keeps this answer and the deployed jobs from ever naming different accounts.
//
// The cascade's answer is the launcher's own credentials first and the project's
// key after them, which is the cascade's two tiers as the ordinary configuration
// writes them (R4: `fallback: auto` is the key in the chain).
func repoAuthSources(ready infra.RepoSpec, auth string, cfg *config.Config, lc *localcfg.Config) []routing.Source {
	switch auth {
	case "oauth":
		accounts := infra.WorkflowAccounts(cfg, lc, ready.Name)
		out := make([]routing.Source, 0, len(accounts))
		for _, account := range accounts {
			out = append(out, routing.Source{Kind: routing.KindPool, Pool: account})
		}
		return out
	case "cascade":
		return []routing.Source{{Kind: routing.KindLauncherPool}, {Kind: routing.KindAnthropic}}
	case "api-key":
		return []routing.Source{{Kind: routing.KindAnthropic}}
	case "vertex":
		return []routing.Source{{Kind: routing.KindVertex}}
	}
	return nil
}
