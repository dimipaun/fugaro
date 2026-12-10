package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

// TestDocsMobileFrontAgentDesignIsWritten (mobile plan Task P5.4.1, approved
// by the owner on 2026-11-26): the design of record for the conversational
// front agent exists, says plainly that it is design only and that the approval
// of P5.4 builds nothing, and carries the sections the task's Files line names:
// the front agent's job, its conversation with the user, the brief it shapes,
// the "go" it waits for and the handoff it makes. Its red state is this test:
// there was no docs/mobile/design/front-agent.md in the tree, and the plan says
// P5.4.1 writes it rather than re-grounding a draft.
func TestDocsMobileFrontAgentDesignIsWritten(t *testing.T) {
	const path = "docs/mobile/design/front-agent.md"
	doc := readDoc(t, path)
	flat := flattenDoc(doc)
	for _, want := range []string{
		// The status line, the task it is, and the approval it is written under.
		"design only; nothing is implemented",
		"design of record",
		"Task P5.4",
		"**P5.4.1**",
		"approved P5.4 on 2026-11-26",
		"P5.4.1–P5.4.9",
		// The functional spec's future option this document designs.
		"functional-spec-v0.1.md",
		// The structure the task's Files line names: the job, the conversation,
		// the brief, the "go" and the handoff.
		"## 1. The problem",
		"## 3. The proposal",
		"### 3.1 The front agent's job",
		"### 3.2 Its conversation with the user",
		"### 3.3 The brief it shapes",
		`### 3.4 The "go" it waits for`,
		"### 3.5 The handoff it makes",
		// The plan's four open questions are answered in the document rather than
		// before it, each as its own question.
		"## 4. Question 1 — the placement",
		"## 5. Question 2 — the credential",
		"## 6. Question 3 — the brief's carriage",
		"## 7. Question 4 — the memory and the retention",
		"**Q1 — ",
		"**Q2 — ",
		"**Q3 — ",
		"**Q4 — ",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
	// It decides nothing silently: the questions are answered as recommendations
	// with the alternative priced, not as settled decisions.
	for _, want := range []string{
		"the alternative, priced",
		"the owner's to ratify or amend",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s lacks %q", path, want)
		}
	}
}

// TestDocsMobileFrontAgentAttributesTheGoesRulesCorrectly (review finding on
// PR #4180): D128's amendment of 2026-10-17 is the owner's ruling that a spoken
// confirmation is allowed with a read-back and an explicit "confirm" — its own
// utterance, the fixed phrase, one action. The replayed "go", the unresolved
// target and the conversation's timeout are P6.2's other rules, not the
// amendment's, and §3.4 must not hang a parenthetical over the whole list and
// claim otherwise. The wording is pinned to the plan's P5.4.4 and
// shared/front-agent/README.md, which name the amendment for the same three
// clauses and nothing else.
func TestDocsMobileFrontAgentAttributesTheGoesRulesCorrectly(t *testing.T) {
	const path = "docs/mobile/design/front-agent.md"
	flat := flattenDoc(readDoc(t, path))
	for _, want := range []string{
		"**D128's amendment of 2026-10-17** gives a spoken confirmation its shape — its **own utterance**, recognised as the fixed phrase, and **one \"go\" authorises exactly one run**",
		"P6.2's other rules come with it",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s lacks %q: §3.4 attributes the go's rules", path, want)
		}
	}
	// The old shape put the amendment at the end of the sentence, where it
	// reached the timeout and unresolved-target refusals too.
	if strings.Contains(flat, "refused (D128's amendment of 2026-10-17)") {
		t.Errorf("%s still hangs D128's amendment over the whole list of the go's refusals", path)
	}
}

// TestDocsMobileFrontAgentStatesItsFourRecommendations: the whole point of
// P5.4.1 is that the owner ratifies or amends a written design rather than
// answering into a blank, so each of the plan's four questions is answered with
// the recommended option named — the placement, the credential, the brief's
// carriage and the memory — and the recommendation is the one the plan's own
// task sections are written against. Delete one section and this pin fails on
// the statement it was meant to hold, which is exactly the red step the task
// names.
func TestDocsMobileFrontAgentStatesItsFourRecommendations(t *testing.T) {
	const path = "docs/mobile/design/front-agent.md"
	flat := flattenDoc(readDoc(t, path))
	for _, want := range []string{
		// Q1 — the placement: a sibling service per installation, priced against
		// D172's own alternative, a second agent behind the phase-1 consumer.
		"**Recommended: a sibling service per installation**",
		"a second agent behind the phase-1 consumer on the laptop",
		"dies with the laptop",
		// Q2 — the credential: candidate (A) the credentials service is the
		// target, candidate (B) a mounted secret is the interim.
		"**Recommended: the credentials service",
		"the third place a model credential would live",
		"a Secret Manager secret mounted into this one service",
		// Q3 — the brief travels with the "go", in its own bounded field beside
		// the launch action and never inside the action's target.
		"**Recommended: yes",
		"never inside the action's `target`",
		"a repo alone",
		// Q4 — the phone holds the draft, the host holds the session, and the
		// turns expire with the mailbox.
		"**Recommended: the phone holds the draft and the host holds the session**",
		"72 hours",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s lacks the recommendation %q: answers 1–4 are the whole reason this design is written before the tasks that read it", path, want)
		}
	}
}

// TestDocsMobileFrontAgentNamesTheNeverListsRuleFour: the always-on
// orchestrator's never-list forbids a model credential "of its own, ever", and
// its rule 4 is about the resident process. The front agent is the first task
// that has to say what that rule means for a process that is not the resident
// one — a second process, holding its own model session — so the design names
// §6's rule 4 and states what it means here rather than inheriting it unread.
func TestDocsMobileFrontAgentNamesTheNeverListsRuleFour(t *testing.T) {
	const path = "docs/mobile/design/front-agent.md"
	flat := flattenDoc(readDoc(t, path))
	for _, want := range []string{
		// The rule, quoted from the always-on design's §6.
		"design/always-on-orchestrator.md",
		"§6",
		"No model credential of its own, ever",
		// What it means here: the front agent is a second process, and the rule
		// that forbids the resident process a credential does not by itself
		// answer the question for this one — which is why Q2 is asked.
		"a second process",
		"the rule is about the resident process",
		"what it means for a second one",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("%s lacks %q: §6 rule 4 is the ground this design stands on, and a second process is the fact that makes Q2 askable rather than answered", path, want)
		}
	}
}

// TestDocsMobileFrontAgentDisclosureIsStated (mobile plan Task P5.4.8): SECURITY.md
// owes a reader a section of its own for the front agent — what it is, that it
// is a second model session rather than a run, and what it reads — and the
// spend sentence D116 turns on: the conversation is the operator's own model
// account and outside every cap Fugaro has, which is the sentence the phone's
// screen carries. The section sits beside P5.2.10's and is not an edit of it.
// Its red state is this pin: deleting the spend sentence from the section fails
// here, which is the task's own Red step.
func TestDocsMobileFrontAgentDisclosureIsStated(t *testing.T) {
	const path = "SECURITY.md"
	doc := readDoc(t, path)
	if !strings.Contains(doc, "\n### The front agent's model session\n") {
		t.Fatalf("%s has no `### The front agent's model session` section: the front agent is a second model session with a spend of its own, and the section is where the trust model states it", path)
	}
	section := flattenDoc(docSection(t, path, doc, "### The front agent's model session"))
	for _, want := range []string{
		// What it is: a second model session the phone talks to, and not a run.
		"A phone's conversation with a front agent is a second model session, and it is not a run",
		"It is hosted by the consumer the installation already runs",
		"It holds no mailbox key",
		// It holds no model credential of its own, and the spend is the fact D116
		// turns on: the operator's own model account, outside every cap Fugaro has.
		"the front agent holds no model credential of its own",
		"what the conversation spends is the operator's own model account, and it is outside every cap Fugaro has",
		// The cap is the design's recommendation and not a fact: the review of
		// P5.4.8 found the section stating one that does not exist, and the pin
		// below is what keeps the disclosure honest about it.
		"no cap Fugaro enforces bounds it yet",
		"is the design's recommendation (question 9) and not built",
		// What the session is asked with, and what it can reach beside that:
		// the review of P5.4.8 found the section claiming the session read
		// nothing but the brief and the transcript while it is a Claude Code
		// session with the default tools and no permission prompts in the
		// consumer's own directory. The pins below are the real posture, and
		// the fix that is owed before a credential is served.
		"The session's prompt is the brief and the transcript, and its reach beside them is not bounded yet",
		"a Claude Code session with its default tool set, its default settings sources and no permission prompts, started in the consumer's own working directory",
		"passes no `--tools`, no `--setting-sources` and no `--strict-mcp-config`",
		"always passes `--dangerously-skip-permissions`",
		"nothing restricts the session yet",
		// The retention as it is: the session's own record stays on the host,
		// and a conversation abandoned before the "go" is never ended -- the
		// claim that the session is deleted was false.
		"The host's own record of the session is not deleted",
		"Deleting that file is not built yet",
		"72 hours",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("%s's front agent section lacks %q: the section is where the second model session and its spend are stated, and the phone's screen quotes it", path, want)
		}
	}
}

// TestDocsMobileFrontAgentHandoffSharesTheLauncher: P5.4.6 hands the brief to
// the launcher P5.1d wrote, so `internal/orchestrator/resident_launch.go` has a
// second writer and belongs in the shared-files table — a shared file no table
// names is the merge the table exists to prevent. Its level is its other file's
// (`internal/cli/mailbox.go`) and not P5.1d's: P5.1's block carries its own
// levels, so P5.1d places nothing on this plan's ladder.
func TestDocsMobileFrontAgentHandoffSharesTheLauncher(t *testing.T) {
	const path = "docs/mobile/implementation-plan.md"
	plan := readDoc(t, path)
	shared := docSection(t, path, plan, "### The shared files, from the full Files lists")

	row := ""
	for _, l := range strings.Split(shared, "\n") {
		if strings.HasPrefix(l, "| `internal/orchestrator/resident_launch.go` |") {
			row = l
			break
		}
	}
	if row == "" {
		t.Fatalf("%s's shared-files table has no `internal/orchestrator/resident_launch.go` row: P5.1d writes it and P5.4.6 writes it too when P5.1 is the launcher, and a shared file no table names is the merge the table exists to prevent", path)
	}
	for _, want := range []string{
		"**P5.1d**",        // the writer whose block is P5.1's own
		"P5.4.6**",         // the handoff, the second writer
		"P5.1's own block", // why P5.1d places nothing here
	} {
		if !strings.Contains(row, want) {
			t.Errorf("%s's resident_launch.go row lacks %q", path, want)
		}
	}
}

// TestDocsMobileFrontAgentIsIndexedAndPlanned: the README indexes the design
// with a row that says what it is, and the plan's Task P5.4.1 entry names the
// three files the plan gives this change. A design that is landed but unindexed
// is one a reader of the directory does not find.
func TestDocsMobileFrontAgentIsIndexedAndPlanned(t *testing.T) {
	const design = "design/front-agent.md"

	index := readDoc(t, "docs/mobile/README.md")
	// The path alone proves nothing: the status paragraph below the index names
	// it too, to say the design does not exist yet. What the directory needs is a
	// row, so the check is for the row's own shape.
	row := ""
	for _, l := range strings.Split(index, "\n") {
		if strings.HasPrefix(l, "| [design/front-agent.md](design/front-agent.md) |") {
			row = l
			break
		}
	}
	if row == "" {
		t.Errorf("docs/mobile/README.md has no `| [%s](%s) |` index row", design, design)
	}
	// The index row is the directory's one-line statement of what the design is,
	// so the status it carries is the claim a reader takes away: it is design
	// only, it is P5.4's, and P5.4.1 wrote it.
	for _, want := range []string{
		"front agent",
		"P5.4",
		"design only",
	} {
		if !strings.Contains(row, want) {
			t.Errorf("docs/mobile/README.md's %s row lacks %q", design, want)
		}
	}

	plan := readDoc(t, "docs/mobile/implementation-plan.md")
	heading := "### Task P5.4.1:"
	start := strings.Index(plan, heading)
	if start < 0 {
		t.Fatalf("docs/mobile/implementation-plan.md has no %q entry", heading)
	}
	rest := plan[start+len(heading):]
	end := strings.Index(rest, "\n### Task ")
	if end < 0 {
		t.Fatalf("%s's entry runs to the end of the plan: no following task", heading)
	}
	entry := heading + rest[:end]
	for _, want := range []string{
		"docs/mobile/design/front-agent.md",
		"internal/cli/docs_mobile_front_agent_test.go",
		"docs/mobile/README.md",
		"approval of 2026-11-26",
	} {
		if !strings.Contains(entry, want) {
			t.Errorf("docs/mobile/implementation-plan.md's P5.4.1 entry lacks %q", want)
		}
	}
}
