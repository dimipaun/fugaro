package report

import (
	"strings"
	"testing"
)

func TestInvocationHeaderLines(t *testing.T) {
	got := InvocationHeader("0.42.1", []string{"run", "--title", "x"}, "/work/repo", "belong")
	want := "# fugaro 0.42.1\n# argv: run --title x\n# cwd: /work/repo\n# project: belong\n"
	if got != want {
		t.Fatalf("header = %q, want %q", got, want)
	}
	if !strings.Contains(InvocationHeader("v", nil, "/c", ""), "# project: -\n") {
		t.Fatal("an empty project must read as -")
	}
}

func TestExitLineRoundTrips(t *testing.T) {
	for _, code := range []int{0, 1, 2, 130, -1} {
		line := ExitLine(code)
		got, ok := ParseExitLine(line)
		if !ok || got != code {
			t.Fatalf("ParseExitLine(%q) = %d, %v; want %d, true", line, got, ok, code)
		}
		if got, ok := ParseExitLine(line + "\n"); !ok || got != code {
			t.Fatalf("a trailing newline must be accepted: %d, %v", got, ok)
		}
	}
	if ExitLine(3) != "# exit 3" {
		t.Fatalf("ExitLine(3) = %q", ExitLine(3))
	}
}

func TestParseExitLineRefusesOtherLines(t *testing.T) {
	for _, line := range []string{
		"", "# exit", "# exit ", "# exit code", "# exit 3 4", "# exit 3x", "# exit +3", "# exit  3", "3", "0", "# exit 007", "# exit -0", "# exit 99999999999999999999", "# exit 3 ", " # exit 3", "# exit 3\r\n",
		"exit 3", "#exit 3", "# fugaro 0.42.1", "# argv: exit 3", "# cwd: /a", "# project: -", "Failed in 3s",
	} {
		if n, ok := ParseExitLine(line); ok {
			t.Fatalf("ParseExitLine(%q) = %d, true; want refusal", line, n)
		}
	}
}
