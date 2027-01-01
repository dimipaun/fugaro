// What the escalation ladder of release 0.54.0 and before left behind: a run that
// may still be going when `fugaro update` ends, its lines in the audit log, and
// its question. Nothing here starts a run.

package orchestrator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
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

// readLadders reads the ladder's last run of every item into the cycle's reports
// alone: the fold never sees one, or a refusal of long ago would pause the queue in
// every cycle. One that cannot be read is its item's note and counts as going for a
// day, so that no run starts beside it.
func (c *cycle) readLadders(ctx context.Context) {
	for _, s := range c.states() {
		for _, w := range s.WorkItems {
			id := ladderRun(w)
			if _, read := c.reports[id]; id == "" || read {
				continue
			}
			reports, err := c.tick.Runs.Runs(ctx, []string{id})
			if err != nil {
				c.noteAt(s.AgentID, w, fmt.Errorf("its last run could not be read: %w", err))
				c.reports[id] = RunReport{RunID: id, Started: true, Deadline: w.Escalation.EnteredAt.Add(followUpBusyLimit)}
			}
			for _, r := range reports {
				c.reports[r.RunID] = r
			}
		}
	}
}

// laddersGoing is how many of the ladder's runs still take room under the caps.
func (c *cycle) laddersGoing() int {
	n := 0
	for _, s := range c.states() {
		for _, w := range s.WorkItems {
			if c.ladderGoing(ladderRun(w)) {
				n++
			}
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
