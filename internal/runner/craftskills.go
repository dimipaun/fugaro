package runner

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
)

const (
	craftSkillWords = "Before anything else, load these skills with the Skill tool, unless this conversation already has them, and follow them: %s. If one is not available, go on without it."
	// A skill such as /edge-review fixes what it finds, and nothing denies a
	// reviewer the edit tools.
	reviewSkillWords = " Use them to review only: change no file, start no fix loop, and give your answer in the format asked for above, whatever a skill says."
)

// sessionSkills is what this run saw one session load. partial marks a
// session another process started: what it loaded there is unknown.
type sessionSkills struct {
	loaded  []string
	partial bool
}

// tellCraftSkills adds the words that load the stage's skills to req and
// returns the skills. The caller asks only for a stage that loads the
// checkout's own settings; the runs layOutSkills skips have none.
func (r *run) tellCraftSkills(stage string, req *agent.Request) []string {
	craft := stageCraft(stage)
	listed := r.cfg.Agent.CraftSkills[craft]
	if len(listed) == 0 || r.review || r.artifact || r.evaluate {
		return nil
	}
	words := "\n\n" + fmt.Sprintf(craftSkillWords, strings.Join(listed, ", "))
	if craft == config.CraftCoder {
		// The system prompt survives a compaction.
		req.AppendSystemPrompt += words
	} else {
		// At the end: a configured /command must stay first.
		req.Prompt += words + reviewSkillWords
	}
	return listed
}

// stageSkills is the row's account of the listed skills, nil for a stage told
// of none. It must run before the row joins the record: a skill is warned
// about only the first time its craft misses it.
//
// Only listed names leave it: the model writes the names it calls.
func (r *run) stageSkills(log *slog.Logger, stage string, listed []string, req agent.Request, res agent.Result, relay *agent.Relay) *runstore.StageSkills {
	if len(listed) == 0 {
		return nil
	}
	sess, known := r.sessionSkills[req.SessionID]
	sess.partial = sess.partial || req.Resume && !known
	sess.loaded = slices.Concat(sess.loaded, relay.SkillsLoaded)
	if r.sessionSkills == nil {
		r.sessionSkills = map[string]sessionSkills{}
	}
	r.sessionSkills[req.SessionID] = sess
	if res.SessionID != "" {
		// Claude Code may report another ID than the one it was asked for.
		r.sessionSkills[res.SessionID] = sess
	}

	out := &runstore.StageSkills{Listed: listed}
	craft := stageCraft(stage)
	warned := missingSkills(r.rec.Stages)
	var unused []string
	for _, s := range listed {
		switch {
		// Before loaded: a call that names a skill the session lacks fails.
		case relay.SkillsKnown && !slices.Contains(relay.Skills, s):
			out.Missing = append(out.Missing, s)
			if !slices.Contains(warned, craftSkill{craft, s}) {
				log.Warn("a listed skill was not found; the stage ran without it", "craft", craft, "skill", s)
			}
		case slices.Contains(sess.loaded, s):
			out.Loaded = append(out.Loaded, s)
		default:
			unused = append(unused, s)
		}
	}
	if len(unused) > 0 && !sess.partial {
		log.Info("listed skills were not loaded", "craft", craft, "skills", strings.Join(unused, ","))
	}
	return out
}

type craftSkill struct{ craft, skill string }

// missingSkills is each craft's missing skills over the rows, once each.
func missingSkills(stages []runstore.StageTiming) []craftSkill {
	var out []craftSkill
	for _, st := range stages {
		if st.Skills == nil {
			continue
		}
		for _, s := range st.Skills.Missing {
			if m := (craftSkill{stageCraft(st.Name), s}); !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	return out
}

// skillsFooter is the pull-request body's line per listed skill a stage did
// not have. A name is printed as it is: the config's pattern keeps it safe,
// and inlineText would escape its underscores inside the code span.
func (r *run) skillsFooter() string {
	if r.rec == nil {
		return ""
	}
	var lines []string
	for _, m := range missingSkills(r.rec.Stages) {
		lines = append(lines, fmt.Sprintf("Skill `%s` (%s) was not found; the stage ran without it.", m.skill, m.craft))
	}
	return strings.Join(lines, "\n")
}
