package runner

import (
	"strings"
	"testing"
)

func TestSplitTaskSummary(t *testing.T) {
	long := strings.Repeat("word ", 50) // 250 runes, more than inlineText keeps
	for _, tc := range []struct {
		name, body, summary, rest string
	}{
		{"present", "## Task\n\nRename the\nflag.\n\n## Changes\n\nDid it.", "Rename the flag.", "\n## Changes\n\nDid it."},
		{"CRLF and case", "## task\r\n\r\nRename it.\r\n\r\nDid it.\r\n", "Rename it.", "\r\nDid it.\r\n"},
		{"text above it stays", "Intro.\n\n## Task\nRename it.\n\nDid it.", "Rename it.", "Intro.\n\n\nDid it."},
		{"prose after it with no heading", "## Task\n\nRename it.\n\nI renamed it.\n\nAnd tested.", "Rename it.", "\nI renamed it.\n\nAnd tested."},
		{"absent", "I renamed it.\n\n### Task\n\nNot this.", "", "I renamed it.\n\n### Task\n\nNot this."},
		{"empty", "## Task\n\n## Changes\n\nDid it.", "", "## Task\n\n## Changes\n\nDid it."},
		{"empty before a deeper heading", "## Task\n### Changes\nDid it.", "", "## Task\n### Changes\nDid it."},
		{"empty at the end", "Did it.\n\n## Task\n", "", "Did it.\n\n## Task\n"},
		{"only markup", "## Task\n\n<>\n\nDid it.", "", "## Task\n\n<>\n\nDid it."},
		{"a fence is not a paragraph", "## Task\n```\ncode\n```\nDid it.", "", "## Task\n```\ncode\n```\nDid it."},
		{"a fence ends the paragraph", "## Task\nRename it.\n```\ncode\n```", "Rename it.", "```\ncode\n```"},
		{"250 runes kept whole", "## Task\n\n" + long, strings.TrimSpace(long), ""},
		{"400 runes kept whole", "## Task\n\n" + strings.Repeat("é", 400), strings.Repeat("é", 400), ""},
		{"over 400 cut, and kept whole in the rest", "## Task\n\n" + strings.Repeat("é", 401) + "\n\nDid it.", strings.Repeat("é", 399) + "…", "## Task\n\n" + strings.Repeat("é", 401) + "\n\nDid it."},
		{"bullets right under it", "## Task\n\nRename it.\n- did A\n- did B", "Rename it.", "- did A\n- did B"},
		{"star and plus bullets", "## Task\nRename it.\n* did A\n+ did B", "Rename it.", "* did A\n+ did B"},
		{"ordered item", "## Task\nRename it.\n1. did A", "Rename it.", "1. did A"},
		{"ordered item with a parenthesis", "## Task\nRename it.\n1) did A", "Rename it.", "1) did A"},
		{"quote", "## Task\nRename it.\n> did A", "Rename it.", "> did A"},
		{"table", "## Task\nRename it.\n| a | b |\n| - | - |", "Rename it.", "| a | b |\n| - | - |"},
		{"HTML block", "## Task\nRename it.\n<details>\ndid A\n</details>", "Rename it.", "<details>\ndid A\n</details>"},
		{"tilde fence", "## Task\nRename it.\n~~~\ncode\n~~~", "Rename it.", "~~~\ncode\n~~~"},
		{"dash rule", "## Task\nRename it.\n---\nDid it.", "Rename it.", "---\nDid it."},
		{"star rule, CRLF", "## Task\r\nRename it.\r\n***\r\nDid it.", "Rename it.", "***\r\nDid it."},
		{"opens with a bullet", "## Task\n\n- did A\n\nmore", "", "## Task\n\n- did A\n\nmore"},
		{"dashes, numbers and wrapped lines are prose", "## Task\n\nRename 1. and 2) - the old\n-x flag - in\n3.5 and **all**\n**of** it.\n\nDid it.", "Rename 1. and 2) - the old -x flag - in 3.5 and \\*\\*all\\*\\* \\*\\*of\\*\\* it.", "\nDid it."},
		{"fenced heading", "```\n## Task\n\nQuoted.\n```\n\nDid it.", "", "```\n## Task\n\nQuoted.\n```\n\nDid it."},
		{"fenced, then real", "```\n## Task\n```\n## Task\nRename it.", "Rename it.", "```\n## Task\n```"},
		{"cleaned", "## Task\n\nAsk @octocat about <!-- fugaro:x --> #12 [a](b).", "Ask @\u200boctocat about -- fugaro:x -- 12 a(b).", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			summary, rest := splitTaskSummary(tc.body)
			if summary != tc.summary || rest != tc.rest {
				t.Fatalf("got %q, %q\nwant %q, %q", summary, rest, tc.summary, tc.rest)
			}
		})
	}
}

func TestSplitTaskSummaryKeepsTheHandBack(t *testing.T) {
	body := "## Task\n\nRename it.\n\n## Deferred\n\n- the docs\n\n## Verification\n\n- ran the tests"
	_, rest := splitTaskSummary(body)
	for _, text := range []string{body, rest} {
		hb, err := parseHandBack(text, true)
		if err != nil {
			t.Fatal(err)
		}
		if len(hb.Deferred.Entries) != 1 || len(hb.Verification.Entries) != 1 {
			t.Fatalf("hand-back of %q = %+v", text, hb)
		}
	}
}
