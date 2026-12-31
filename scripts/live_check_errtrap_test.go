package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// errTrapMark opens every $() whose failure the line itself handles, in a
// script with an ERR trap. bash 3.2, the one macOS ships, runs the trap in
// there whatever the line does next, so a handled failure would end a good run
// as "an internal error"; bash 5 does not, and no test on Linux would see it.
const errTrapMark = "trap exit ERR; "

var (
	errTrapInstall  = regexp.MustCompile(`(?m)^\s*(.*; )?trap on_error ERR`)
	errTrapAssign   = regexp.MustCompile(`(?m)^[ \t]*((?:(?:if|elif|while|until|!)[ \t]+)*)(?:\w+=)"?\$\(`)
	errTrapHandler  = regexp.MustCompile(`^"?[ \t]*(\\\n[ \t]*)?(\|\||&&)`)
	errTrapFallback = regexp.MustCompile(`\|\| (true|:|printf [^|]*|echo [^|]*)\s*$`)
	// The commands that read no file and call nothing outside: not worth a mark.
	errTrapPlain   = regexp.MustCompile(`^\s*(mktemp|printf|cd|dirname|field_of|lower|rcol)\b`)
	errTrapHeredoc = regexp.MustCompile(`(?:^|[^<])<<-?[ \t]*['"]?([A-Za-z_]\w*)`)
	errTrapQuote   = regexp.MustCompile(`"(\\.|[^"\\])*"|'[^']*'`)
	errTrapPiped   = regexp.MustCompile(`(\||&&)\s*(sed|tr|cut|head|tail|awk|pwd)?`)
)

// dropHeredocs takes the here-documents' bodies out: they are another program's
// text, or a script that installs no trap.
func dropHeredocs(src string) string {
	var out strings.Builder
	end := ""
	for _, line := range strings.SplitAfter(src, "\n") {
		if end != "" {
			if strings.TrimSpace(line) == end {
				end = ""
			}
			continue
		}
		out.WriteString(line)
		if m := errTrapHeredoc.FindStringSubmatch(line); m != nil {
			end = m[1]
		}
	}
	return out.String()
}

// substEnd is the index just past the ) that closes the $( whose body starts at
// i, or -1.
func substEnd(s string, i int) int {
	quoted := []bool{false} // one entry per open $( ( or "
	for i < len(s) {
		top := quoted[len(quoted)-1]
		switch c := s[i]; {
		case c == '\\':
			i++
		case c == '"':
			if top {
				quoted = quoted[:len(quoted)-1]
			} else {
				quoted = append(quoted, true)
			}
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			quoted = append(quoted, false)
			i++
		case top:
		case c == '\'':
			n := strings.IndexByte(s[i+1:], '\'')
			if n < 0 {
				return -1
			}
			i += n + 1
		case c == '(':
			quoted = append(quoted, false)
		case c == ')':
			if quoted = quoted[:len(quoted)-1]; len(quoted) == 0 {
				return i + 1
			}
		}
		i++
	}
	return -1
}

// unmarkedHandled names each x=$(...) in src whose failure is handled where it
// stands and whose body has no mark.
func unmarkedHandled(src string) []string {
	src = dropHeredocs(src)
	var out []string
	for _, m := range errTrapAssign.FindAllStringSubmatchIndex(src, -1) {
		start := m[1]
		end := substEnd(src, start)
		if end < 0 {
			out = append(out, "no closing ) found for: "+strings.TrimSpace(src[m[0]:m[1]]))
			continue
		}
		body := src[start : end-1]
		if m[2] == m[3] && !errTrapHandler.MatchString(src[end:]) {
			continue
		}
		bare := errTrapQuote.ReplaceAllString(body, "Q")
		plain := errTrapPlain.MatchString(bare)
		for _, p := range errTrapPiped.FindAllStringSubmatch(bare, -1) {
			plain = plain && p[2] != ""
		}
		if plain || strings.HasPrefix(body, errTrapMark) || errTrapFallback.MatchString(bare) || strings.HasPrefix(body, "<") {
			continue
		}
		line, _, _ := strings.Cut(strings.TrimLeft(src[m[0]:], " \t\n"), "\n")
		out = append(out, line)
	}
	return out
}

func TestLiveChecksMarkHandledSubstitutions(t *testing.T) {
	for src, want := range map[string]int{
		"x=$(reader a) || x=\"\"\n":                              1,
		"if x=$(reader a); then :; fi\n":                         1,
		"x=$(reader <<'PY'\nit's (one)\nPY\n) || stop no\n":      1,
		"x=$(printf a | reader b) \\\n  || stop no\n":            1,
		"x=$(reader a)\n":                                        0,
		"x=$(trap exit ERR; reader a) || x=\"\"\n":               0,
		"x=$(reader a || true) || x=\"\"\n":                      0,
		"x=$(printf '%s' \"$(date)\" | sed 's/)//') || x=\"\"\n": 0,
	} {
		if got := unmarkedHandled(src); len(got) != want {
			t.Errorf("%q: %d unmarked, want %d", src, len(got), want)
		}
	}
	checked := 0
	for _, glob := range []string{"live-checks/*.sh", "*.sh", "../docs/*/*.sh"} {
		files, err := filepath.Glob(glob)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			src, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			if strings.HasSuffix(f, "_test.sh") || !errTrapInstall.Match(src) {
				continue
			}
			checked++
			for _, line := range unmarkedHandled(string(src)) {
				t.Errorf("%s: open this $() with %q, or macOS's bash ends the run on a failure it handles: %s", f, errTrapMark, line)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no script with an ERR trap was found")
	}
}

// TestLiveCheckErrTrap runs Check 96's own trap and its own retry loop: a first
// refusal it retries leaves no aborted row, and a failure nothing handles still
// leaves one, in a $() of its own and in an argument's.
func TestLiveCheckErrTrap(t *testing.T) {
	src, err := os.ReadFile("live-checks/check96.sh")
	if err != nil {
		t.Fatal(err)
	}
	var funcs strings.Builder
	for _, name := range []string{"fact", "on_error", "impersonated_token"} {
		body, ok := shellFunc(string(src), name)
		if !ok {
			t.Fatalf("check96.sh has no %s", name)
		}
		funcs.WriteString(body + "\n")
	}
	const head = `set -Eeuo pipefail
FACTS_FILE=$1/facts SVCURL=https://service.test CHECK96_GRANT_POLL=0
: >"$FACTS_FILE"
owner() { :; }
boom() { return 3; }
gcloud() { [ -e "$FACTS_FILE.asked" ] || { : >"$FACTS_FILE.asked"; return 1; }; printf token; }
`
	shells := []string{"bash"}
	if _, err := os.Stat("/bin/bash"); err == nil {
		shells = append(shells, "/bin/bash") // 3.2 on macOS, whatever PATH has first
	}
	for _, sh := range shells {
		for _, tc := range []struct {
			name, step string
			aborted    bool
		}{
			{"retried", `impersonated_token sa "$1/err" >/dev/null; [ -e "$FACTS_FILE.asked" ]; fact mint PASS token`, false},
			{"fallback", `x=$(trap exit ERR; boom) || x=none; fact mint PASS "$x"`, false},
			{"status kept", `rc=0; x=$(trap exit ERR; boom) || rc=$?; [ "$rc" = 3 ]; fact mint PASS "$x"`, false},
			{"marked but unhandled", `x=$(trap exit ERR; boom); fact mint PASS "$x"`, true},
			{"later command hides it", `x=$(trap exit ERR; boom; echo fine); fact mint PASS "$x"`, true},
			{"assignment", `x=$(boom); fact mint PASS "$x"`, true},
			{"argument", `fact mint PASS "$(boom)"`, true},
			{"plain command", `boom; fact mint PASS done`, true},
		} {
			dir := t.TempDir()
			script := head + funcs.String() + "trap on_error ERR\n" + tc.step + "\n"
			out, runErr := exec.Command(sh, "-c", script, "check", dir).CombinedOutput()
			facts, err := os.ReadFile(filepath.Join(dir, "facts"))
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(facts), "aborted|FAIL|"); got != tc.aborted {
				t.Errorf("%s, %s: aborted row = %v, want %v\nfacts: %s\noutput: %s (%v)", sh, tc.name, got, tc.aborted, facts, out, runErr)
			}
			if !tc.aborted && runErr != nil {
				t.Errorf("%s, %s: ended %v: %s", sh, tc.name, runErr, out)
			}
		}
	}
}
