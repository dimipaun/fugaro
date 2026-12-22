package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// isClaudeEntry is R9's test: the match's literal part starts with a Claude
// prefix. A catch-all `*` has none, and a pool chain for another provider's
// model must not offer a person's subscription for it.
func isClaudeEntry(match string) bool {
	lit, _, _ := strings.Cut(match, "*")
	for _, p := range config.ClaudePatterns {
		if strings.HasPrefix(lit, strings.TrimSuffix(p, "*")) {
			return true
		}
	}
	return false
}

// chainLacksLauncherPool is whether a chain has no `launcher-pool` and holds a
// source a subscription stands in for; a provider- or vertex-only chain is left.
func chainLacksLauncherPool(chain []routing.Source) bool {
	reach := false
	for _, s := range chain {
		switch s.Kind {
		case routing.KindLauncherPool:
			return false
		case routing.KindPool, routing.KindAnthropic:
			reach = true
		}
	}
	return reach
}

func chainPays(chain []routing.Source) bool {
	for _, s := range chain {
		switch s.Kind {
		case routing.KindAnthropic, routing.KindProvider, routing.KindVertex:
			return true
		}
	}
	return false
}

// putLauncherPoolFirst puts `launcher-pool` at the head of every Claude chain
// lacking it (R9). It runs before the publish, so the same update carries it.
// A chain that pays after a pool is R17's, so the budget is enforced first and
// the entry skipped with its cause when that cannot be (R10); nothing here
// fails the update.
func (e *initEngine) putLauncherPoolFirst(ctx context.Context) {
	lc, r := e.lc, e.r
	if lc == nil || r.o.planOnly || r.o.doorName() != updateDoor.name {
		return
	}
	bounded := lc.Budget != nil && lc.Budget.Mode == budget.ModeEnforce && lc.Budget.PerRunUSD > 0
	asked, why := false, ""
	for i, en := range lc.ModelRouting {
		if !chainLacksLauncherPool(en.Chain) {
			continue
		}
		if !isClaudeEntry(en.Match) {
			if config.IsClaudeModel(en.Match) {
				r.note(fmt.Sprintf("launcher-pool not put first for %s: it matches more than Claude", safetext.Field(en.Match)))
			}
			continue
		}
		if !bounded && chainPays(en.Chain) {
			if !asked {
				asked, why = true, e.enforceBudgetForLauncherPool(ctx)
				bounded = why == ""
			}
			if !bounded {
				r.warn(fmt.Sprintf("launcher-pool not put first for %s: %s", safetext.Field(en.Match), why))
				continue
			}
		}
		lc.ModelRouting[i].Chain = append([]routing.Source{{Kind: routing.KindLauncherPool}}, en.Chain...)
		e.launcherPoolInserted = true
	}
	if e.launcherPoolInserted && e.path != "" {
		e.saveLauncherPoolTable()
	}
}

// saveLauncherPoolTable writes the table to the local file as well, so a person
// reads what is published. The publish reads lc, so a failed write only warns.
func (e *initEngine) saveLauncherPoolTable() {
	r := e.r
	old, err := localcfg.ReadConfigFile(e.path)
	var cur *localcfg.Config
	if err == nil {
		cur, err = localcfg.ParseJoined(old)
	}
	if err == nil {
		cur.ModelRouting = e.lc.ModelRouting
		// The publish reads the budget from this file on the next update, and R17
		// refuses a paid source behind the pool unless it says enforce.
		if cur.Budget != nil && e.lc.Budget != nil {
			cur.Budget.Mode, cur.Budget.PerRunUSD = e.lc.Budget.Mode, e.lc.Budget.PerRunUSD
		}
		err = r.writeLocalConfig(cur, e.path, old, true)
	}
	if err != nil {
		r.warn(fmt.Sprintf("launcher-pool is published but not written to %s (%s)", e.path, safetext.FieldErr(err)))
	}
}
