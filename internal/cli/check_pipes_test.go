package cli

//fugaro:labels unplaced

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// A pipe into a grep that stops at its first match (-q, or output to /dev/null
// under GNU grep): under pipefail the writer dies of SIGPIPE and a match reads
// as a miss, so a FAIL can read as PASS.
var pipedEarlyExitGrep = regexp.MustCompile(`(^|[^|])\|\s*[efz]?grep(\s+-\w+)*(\s+(-[a-zA-Z]*q[a-zA-Z]*|--quiet)\b|\s[^|;&]*[^0-9]>\s*/dev/null)`)

func TestDocsCheckScriptsPipeNothingIntoGrepQ(t *testing.T) {
	for _, line := range []string{
		`printf '%s\n' "$1" | grep -q '|FAIL|'`,
		`out apply | grep -Eqi conflict`,
		`printf '%s\n' "$x" | grep 'a' >/dev/null`,
	} {
		if !pipedEarlyExitGrep.MatchString(line) {
			t.Fatalf("the pattern misses %q", line)
		}
	}
	for _, line := range []string{`grep -q '|FAIL|' <<<"$1"`, `a || grep -q b f`, `ls | grep -c x`} {
		if pipedEarlyExitGrep.MatchString(line) {
			t.Fatalf("the pattern wrongly matches %q", line)
		}
	}
	scanned := 0
	for _, root := range []string{"../../scripts", "../../docs"} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			name := filepath.ToSlash(path)
			if err != nil || d.IsDir() || !strings.HasSuffix(name, ".sh") ||
				!(strings.HasPrefix(d.Name(), "check") || strings.Contains(name, "/live-checks/")) {
				return err
			}
			b, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			scanned++
			// check-981's probe runs under `set -u` alone, so it has no pipefail.
			probe, joined := false, ""
			for i, line := range strings.Split(string(b), "\n") {
				trimmed := strings.TrimSpace(line)
				switch {
				case strings.HasSuffix(trimmed, "<<'PROBE'"):
					probe = true
				case trimmed == "PROBE":
					probe = false
				}
				if probe || strings.HasPrefix(trimmed, "#") {
					continue
				}
				if strings.HasSuffix(trimmed, "|") || strings.HasSuffix(trimmed, `\`) {
					joined += strings.TrimSuffix(trimmed, `\`) + " "
					continue
				}
				if pipedEarlyExitGrep.MatchString(joined + trimmed) {
					t.Errorf("%s:%d pipes into an early-exit grep; use grep ... <<<\"$x\"", name, i+1)
				}
				joined = ""
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if scanned < 100 {
		t.Fatalf("scanned only %d check scripts", scanned)
	}
}
