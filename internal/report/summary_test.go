package report

import (
	"bytes"
	"strings"
	"testing"
)

func sampleBlock() SummaryBlock {
	return SummaryBlock{
		Header: "fugaro update 0.42.2 → 0.43.0 · belong",
		Groups: []SummaryGroup{
			{KindDone, "Infrastructure", []string{"applied", "rules published"}},
			{KindLeft, "Images", []string{"base rebuilt"}},
		},
		Other: 7,
		Todo:  []string{"restart Claude Code", "run fugaro doctor"},
		Log:   "/tmp/update.log",
	}
}

func colourStyle() Style {
	return NewStyle(Options{Out: &bytes.Buffer{}, Getenv: envOf(nil), IsTerminal: aTerminal})
}

func TestSummaryBlockRender(t *testing.T) {
	var buf bytes.Buffer
	sampleBlock().Render(&buf, colourStyle())
	out := buf.String()
	for _, want := range []string{
		"fugaro update 0.42.2 → 0.43.0 · belong",
		"Infrastructure\x1b[0m  applied, rules published",
		"Images\x1b[0m          base rebuilt",
		"7 steps unchanged",
		"To do",
		"1. restart Claude Code",
		"2. run fugaro doctor",
		"Log: /tmp/update.log",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "\x1b[") {
		t.Errorf("a terminal block carries colour:\n%q", out)
	}
	b := sampleBlock()
	b.Groups, b.Other, b.Todo = nil, 0, nil
	buf.Reset()
	b.Render(&buf, Style{})
	if strings.Contains(buf.String(), "other steps") || strings.Contains(buf.String(), "To do") {
		t.Errorf("empty parts print nothing:\n%s", buf.String())
	}
}

func TestSummaryBlockPlain(t *testing.T) {
	b := sampleBlock()
	b.ASCII = true
	var buf bytes.Buffer
	b.Render(&buf, Style{})
	out := buf.String()
	if strings.Contains(out, "\x1b") || strings.Contains(out, "\r") {
		t.Errorf("escape or carriage return off a terminal:\n%q", out)
	}
	if !strings.Contains(out, "  Infrastructure") || !strings.Contains(out, "  7 steps unchanged") {
		t.Errorf("ASCII alphabet not used:\n%s", out)
	}
	for _, r := range strings.Split(out, "\n")[2:] {
		if strings.ContainsAny(r, "✔!○·–") && !strings.HasPrefix(r, "! ") {
			t.Errorf("non-ASCII mark in %q", r)
		}
	}
}

func TestSummaryBlockFailedKeepsRerun(t *testing.T) {
	b := sampleBlock()
	b.Rerun = "Rerun fugaro update to resume at images."
	var buf bytes.Buffer
	b.Render(&buf, Style{})
	lines := strings.Split(buf.String(), "\n")
	if lines[1] != b.Rerun || lines[2] != b.Header {
		t.Errorf("rerun line must come first, above the header:\n%s", buf.String())
	}
	b.Rerun = ""
	buf.Reset()
	b.Render(&buf, Style{})
	if strings.Contains(buf.String(), "Rerun") {
		t.Errorf("no rerun line when unset")
	}
}

func TestSummaryBlockFencedByRules(t *testing.T) {
	for _, ascii := range []bool{false, true} {
		b := sampleBlock()
		b.ASCII = ascii
		var buf bytes.Buffer
		b.Render(&buf, Style{})
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		first, last := lines[0], lines[len(lines)-1]
		bar := "─"
		if ascii {
			bar = "-"
		}
		open := strings.Repeat(bar, 25) + " SUMMARY " + strings.Repeat(bar, 26)
		if first != open || last != strings.Repeat(bar, 60) {
			t.Errorf("ascii=%v: the block must open on the SUMMARY rule and close on a bare one:\n%s", ascii, buf.String())
		}
	}
}

func TestSummaryBlockLabelInASCII(t *testing.T) {
	b := sampleBlock()
	b.ASCII, b.Header = true, ""
	var buf bytes.Buffer
	b.Render(&buf, Style{})
	lines := strings.Split(buf.String(), "\n")
	if want := strings.Repeat("-", 25) + " SUMMARY " + strings.Repeat("-", 26); lines[0] != want {
		t.Errorf("opening rule = %q, want %q", lines[0], want)
	}
	if lines[1] == "" {
		t.Errorf("an empty header prints a blank line:\n%s", buf.String())
	}
}

func TestSummaryBlockOtherNoun(t *testing.T) {
	b := sampleBlock()
	b.OtherNoun = "checks"
	var buf bytes.Buffer
	b.Render(&buf, Style{})
	out := buf.String()
	if !strings.Contains(out, "7 checks unchanged") || strings.Contains(out, "steps") {
		t.Errorf("the other line takes the noun:\n%s", out)
	}
}

func TestSummaryBlockOtherNounDefaultsToSteps(t *testing.T) {
	var buf bytes.Buffer
	sampleBlock().Render(&buf, Style{})
	if !strings.Contains(buf.String(), "7 steps unchanged") {
		t.Errorf("an empty noun keeps steps:\n%s", buf.String())
	}
}

func TestSummaryBlockOtherNounSingular(t *testing.T) {
	for noun, want := range map[string]string{"": "1 step unchanged", "checks": "1 check unchanged"} {
		b := sampleBlock()
		b.Other, b.OtherNoun = 1, noun
		var buf bytes.Buffer
		b.Render(&buf, Style{})
		if !strings.Contains(buf.String(), want) {
			t.Errorf("noun %q: one other is not singular:\n%s", noun, buf.String())
		}
	}
}

func TestSummaryBlockOneTodoIsNext(t *testing.T) {
	b := sampleBlock()
	b.Todo = []string{"/reload-plugins in open Claude Code sessions"}
	var buf bytes.Buffer
	b.Render(&buf, Style{})
	out := buf.String()
	if !strings.Contains(out, "\nNext: /reload-plugins in open Claude Code sessions\n") || strings.Contains(out, "To do") {
		t.Errorf("one item is a Next: line:\n%s", out)
	}
}
