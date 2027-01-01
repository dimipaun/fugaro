// What the escalation ladder of release 0.54.0 and before left behind: a run that
// may still be going when `fugaro update` ends, its lines in the audit log, and
// its question. Nothing here starts a run.

package orchestrator

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"

	"github.com/dimipaun/fugaro/internal/escalation"
)

// RecipeEscalate is the recipe of the ladder's one stronger pass.
const RecipeEscalate = "escalate"

// ladderRun is the last run the ladder started for w, "" for none. The ledger alone
// names it: no intent was written for one.
func ladderRun(w WorkItem) string {
	if w.Phase != PhaseFailed || w.Escalation == nil || w.Escalation.OuterAttempts == 0 {
		return ""
	}
	return w.Escalation.RunID
}

// ladderRunIDs is ladderRun of every item of every node, without the runs ids
// names already.
func (c *cycle) ladderRunIDs(ids []string) []string {
	var runs []string
	for _, s := range c.states() {
		for _, w := range s.WorkItems {
			if id := ladderRun(w); id != "" && !slices.Contains(ids, id) {
				runs = append(runs, id)
			}
		}
	}
	return runs
}

// laddersGoing is how many of the ladder's runs still take room under the caps.
func (c *cycle) laddersGoing() int {
	n := 0
	for _, id := range c.ladderRunIDs(nil) {
		if c.ladderGoing(id) {
			n++
		}
	}
	return n
}

// ladderGoing reports whether the ladder's run id is still going, its own limit at
// most. An update stops no run, so this goes only once no installation updates
// from 0.54.0 or before.
func (c *cycle) ladderGoing(id string) bool {
	r := c.reports[id]
	return r.Started && !r.Finished && c.now.Before(r.Deadline)
}

// ladderQuestionID is the name of the ladder's question about one item, which still
// holds the item until a person answers it.
func ladderQuestionID(itemID string) string {
	const suffix = "-escalation"
	if len(itemID)+len(suffix) <= maxNameRunes {
		return itemID + suffix
	}
	sum := sha256.Sum256([]byte(itemID))
	tail := "-" + hex.EncodeToString(sum[:])[:questionHashHex]
	return itemID[:min(len(itemID), maxNameRunes-len(tail))] + tail
}

// LadderRunLines are the ids of every log line that can name a rebase or an
// escalate the ladder started for the item.
func LadderRunLines(itemID string) []string {
	lines := []string{EntryID(itemID, "ladder-r2")}
	for n := range escalation.MaxRebases {
		lines = append(lines, EntryID(itemID, "ladder-r0-"+strconv.Itoa(n+1)))
	}
	return lines
}
