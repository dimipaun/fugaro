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
		{"over 400 cut", "## Task\n\n" + strings.Repeat("é", 401), strings.Repeat("é", 399) + "…", ""},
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
