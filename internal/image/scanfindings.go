package image

import (
	"fmt"
	"strings"
)

// ScanFindingsMax is how many findings a failed catalog scan prints before it
// says how many more there are: the operator reads the rule, the path and the
// severity of the first few, and the build's log holds the rest.
const ScanFindingsMax = 10

// ScanFinding is one finding the leak scan refused an image for: the rule that
// matched, the path inside the image it matched at, and the rule's severity. It
// never carries what the rule matched — a finding's value stays out of every
// line, log and --json (CLAUDE.md).
type ScanFinding struct {
	Rule     string
	Path     string
	Severity string
}

// ParseScanFindings reads the leak scan's report (images/scan.sh's
// SCAN_REPORT, which a catalog build's catalog-scan step writes): one finding
// per line, "<rule>\t<path>\t<severity>". A line that is not exactly three
// tab-separated non-empty fields is skipped rather than read as a finding with
// a guessed part, so a report a later scanner writes is never mangled into a
// wrong rule or path.
func ParseScanFindings(report string) []ScanFinding {
	var out []ScanFinding
	for _, line := range strings.Split(report, "\n") {
		rule, rest, ok := strings.Cut(line, "\t")
		if !ok || rule == "" {
			continue
		}
		path, severity, ok := strings.Cut(rest, "\t")
		if !ok || path == "" || severity == "" || strings.Contains(severity, "\t") {
			continue
		}
		out = append(out, ScanFinding{Rule: rule, Path: path, Severity: severity})
	}
	return out
}

// ScanFindingLines is findings as the lines a failed build prints, in the
// report's own order: "[<severity>] <path>: <rule>", at most ScanFindingsMax
// of them and then one line naming how many were left out. nil for no finding,
// so a caller prints nothing new for a scan that refused nothing.
func ScanFindingLines(findings []ScanFinding) []string {
	if len(findings) == 0 {
		return nil
	}
	shown, more := findings, 0
	if len(shown) > ScanFindingsMax {
		more, shown = len(shown)-ScanFindingsMax, shown[:ScanFindingsMax]
	}
	lines := make([]string, 0, len(shown)+1)
	for _, f := range shown {
		lines = append(lines, fmt.Sprintf("[%s] %s: %s", f.Severity, f.Path, f.Rule))
	}
	if more > 0 {
		lines = append(lines, fmt.Sprintf("and %d more", more))
	}
	return lines
}
