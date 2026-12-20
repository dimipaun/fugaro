package cli

import (
	"fmt"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// reviewSigningOrphansStep is the update tail step's name.
const reviewSigningOrphansStep = "Naming orphan review-signing keys"

// reviewSigningOrphanProblem names one account's orphan keys (D4470).
const reviewSigningOrphanProblem = "%s: review-signing keys left in the bundle, no token"

// reviewSigningOrphans is every account, sorted, whose review-signing entry is
// in keys while names (the bundle's model credentials) holds no token of it.
func reviewSigningOrphans(names map[string]bool, keys []string) []string {
	var out []string
	for _, k := range keys {
		// The default account's key signs every profile job's review whether or
		// not a default token exists, so it is never an orphan.
		if acct, _, ok := config.ReviewSigningKeyAccount(k); ok && acct != config.DefaultClaudeAccount && !names[acct] && !slices.Contains(out, acct) {
			out = append(out, acct)
		}
	}
	slices.Sort(out)
	return out
}

// reviewSigningOrphanFix is the command that removes acct's orphan keys.
func reviewSigningOrphanFix(acct string) string {
	return selfCommand() + " accounts rm " + quoteWord(acct)
}

// reviewSigningOrphanMessage is the update's line for acct.
func reviewSigningOrphanMessage(acct string) string {
	return fmt.Sprintf(reviewSigningOrphanProblem+"; run `%s`", safetext.Field(acct), reviewSigningOrphanFix(acct))
}

// nameReviewSigningOrphans warns once per orphan account. It reads only what
// this run's bundle reading already holds, so a run that did not read the
// bundle says nothing.
func (e *initEngine) nameReviewSigningOrphans() {
	r := e.r
	if r.o.doorName() != updateDoor.name || !r.credsRead || !r.credsRecord {
		return
	}
	for _, acct := range reviewSigningOrphans(r.credsNames, r.credsReviewSigning) {
		r.warn(reviewSigningOrphanMessage(acct))
	}
}
