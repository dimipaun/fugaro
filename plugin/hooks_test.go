package plugin_test

// The plugin's one hook is a SessionStart reminder: it prints the working
// skill's own reporting rules at startup, on resume and after a compaction, so
// a session that has been compacted — and dropped what it was told once —
// hears them again. The hook's text is the working skill's text: the test
// below reads the reminder out of the skill's "Name a run by its short ID"
// bullet and requires the command to print exactly it, so the two cannot
// drift. The command reads nothing, calls no network and runs no Fugaro
// command: it is a plain printf of those lines.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type remindersHook struct {
	Hooks struct {
		SessionStart []struct {
			Matcher string `json:"matcher"`
			Hooks   []struct {
				Type    string `json:"type"`
				Command string `json:"command"`
			} `json:"hooks"`
		} `json:"SessionStart"`
	} `json:"hooks"`
}

// pluginHook reads the plugin's hooks/hooks.json, the file Claude Code loads
// with the plugin: the hook ships because the file sits in the plugin the
// marketplace publishes (source ./plugin), beside the skills and the manifest.
func pluginHook(t *testing.T) remindersHook {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("hooks", "hooks.json"))
	if err != nil {
		t.Fatalf("the plugin ships no hooks/hooks.json, so no session-start reminder reaches an agent: %v", err)
	}
	var h remindersHook
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&h); err != nil {
		t.Fatalf("hooks/hooks.json: %v", err)
	}
	return h
}

// workingReminder is the reminder's one home: the lines under the working
// skill's "Name a run by its short ID" bullet. A missing bullet or no lines is
// a failure, because the hook would then have no text to be checked against.
func workingReminder(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("skills", "working", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(string(data), "\n")
	const anchor = "- **Name a run by its short ID.**"
	start := -1
	for i, l := range lines {
		if strings.HasPrefix(l, anchor) {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("skills/working/SKILL.md has no %q bullet: it is the reminder's one home", anchor)
	}
	var out []string
	for _, l := range lines[start+1:] {
		if !strings.HasPrefix(l, "  - ") {
			break
		}
		out = append(out, strings.TrimPrefix(l, "  - "))
	}
	if len(out) == 0 {
		t.Fatalf("the %q bullet carries no reminder lines", anchor)
	}
	return out
}

// TestSessionStartHookPrintsTheWorkingReminder: the hook fires at startup, on
// resume and after a compaction, and prints the working skill's four reporting
// rules — load the skill, name a run by its short ID, name a plan task by its
// plan name, and give a full run ID only inside a command, in the form its
// help asks for — as at most four short lines.
func TestSessionStartHookPrintsTheWorkingReminder(t *testing.T) {
	h := pluginHook(t)
	if len(h.Hooks.SessionStart) != 1 {
		t.Fatalf("hooks/hooks.json has %d SessionStart entries, want 1: the plugin carries no other hook", len(h.Hooks.SessionStart))
	}
	entry := h.Hooks.SessionStart[0]
	if entry.Matcher != "startup|resume|compact" {
		t.Errorf("the SessionStart matcher is %q, want startup|resume|compact: the rule must survive a compaction, and no other source runs it", entry.Matcher)
	}
	if len(entry.Hooks) != 1 {
		t.Fatalf("the SessionStart entry has %d hooks, want 1", len(entry.Hooks))
	}
	hook := entry.Hooks[0]
	if hook.Type != "command" {
		t.Errorf("the reminder hook type is %q, want command", hook.Type)
	}

	lines := workingReminder(t)
	if len(lines) > 4 {
		t.Errorf("the reminder is %d lines, want at most 4", len(lines))
	}
	const maxLine = 120
	for i, l := range lines {
		if len(l) > maxLine {
			t.Errorf("reminder line %d is %d bytes, want at most %d", i+1, len(l), maxLine)
		}
	}
	if bad := unsafeReminder(lines); bad != "" {
		t.Fatalf("reminder line %q could end the single-quoted printf argument", bad)
	}
	want := "printf '%s\\n' '" + strings.Join(lines, "' '") + "'"
	if hook.Command != want {
		t.Errorf("the SessionStart command does not print the working skill's reminder:\n got %q\nwant %q", hook.Command, want)
	}
}

// unsafeReminder returns the first line that could end the hook's
// single-quoted printf argument, or "" when none can.
func unsafeReminder(lines []string) string {
	for _, l := range lines {
		if strings.ContainsAny(l, "'\\\n\r\x00") {
			return l
		}
	}
	return ""
}

// TestReminderRefusesALineThatEscapesTheQuotes: the command is the skill's
// lines glued inside '...', so a line carrying a quote or backslash would run
// as shell.
func TestReminderRefusesALineThatEscapesTheQuotes(t *testing.T) {
	lines := workingReminder(t)
	if bad := unsafeReminder(lines); bad != "" {
		t.Fatalf("the shipped reminder is unsafe: %q", bad)
	}
	for _, evil := range []string{"'; id; '", `a\`, "x\ny"} {
		if unsafeReminder(append(append([]string{}, lines...), evil)) != evil {
			t.Errorf("a reminder line %q is not refused", evil)
		}
	}
}
