package image

import (
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestParseScanFindings: the leak scan's report is one finding per line,
// "<rule>\t<path>\t<severity>", and a line that is not three fields is skipped
// rather than read as a finding with a guessed part.
func TestParseScanFindings(t *testing.T) {
	report := strings.Join([]string{
		"fugaro-git-config-credential\t/src/.git/config\tCRITICAL",
		"aws-access-key-id\t/app/config.json\tHIGH",
		"",
		"a line with no tabs",
		"only\ttwo",
		"\tempty-rule\tLOW",
		"trailing\t/p\tMEDIUM\textra",
	}, "\n")
	got := ParseScanFindings(report)
	want := []ScanFinding{
		{Rule: "fugaro-git-config-credential", Path: "/src/.git/config", Severity: "CRITICAL"},
		{Rule: "aws-access-key-id", Path: "/app/config.json", Severity: "HIGH"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("ParseScanFindings = %+v, want %+v", got, want)
	}
}

// TestScanFindingLines: a finding prints its severity, its path and its rule,
// and never a value the rule matched; no finding prints nothing at all.
func TestScanFindingLines(t *testing.T) {
	if lines := ScanFindingLines(nil); lines != nil {
		t.Errorf("ScanFindingLines(nil) = %v, want nil", lines)
	}
	lines := ScanFindingLines([]ScanFinding{{Rule: "fugaro-credential-file", Path: "/root/.netrc", Severity: "CRITICAL"}})
	if len(lines) != 1 || lines[0] != "[CRITICAL] /root/.netrc: fugaro-credential-file" {
		t.Errorf("ScanFindingLines = %v", lines)
	}
	for _, want := range []string{"CRITICAL", "/root/.netrc", "fugaro-credential-file"} {
		if !strings.Contains(lines[0], want) {
			t.Errorf("the line %q does not name %q", lines[0], want)
		}
	}
}

// TestScanFindingLinesBounded: at most ScanFindingsMax findings print, then one
// line says how many were left out for the build's log.
func TestScanFindingLinesBounded(t *testing.T) {
	findings := make([]ScanFinding, ScanFindingsMax+3)
	for i := range findings {
		findings[i] = ScanFinding{Rule: "rule", Path: "/p/" + strconv.Itoa(i), Severity: "HIGH"}
	}
	lines := ScanFindingLines(findings)
	if len(lines) != ScanFindingsMax+1 {
		t.Fatalf("ScanFindingLines printed %d lines, want %d findings and the remainder", len(lines), ScanFindingsMax)
	}
	if lines[len(lines)-1] != "and 3 more" {
		t.Errorf("the last line is %q, want \"and 3 more\"", lines[len(lines)-1])
	}
}
