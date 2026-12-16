package report

import (
	"strconv"
	"strings"
)

const exitPrefix = "# exit "

// InvocationHeader is the first four lines of a command's log. The caller
// redacts argv; this only lays it out.
func InvocationHeader(version string, argv []string, cwd, project string) string {
	if project == "" {
		project = "-"
	}
	return "# fugaro " + version + "\n# argv: " + strings.Join(argv, " ") + "\n# cwd: " + cwd + "\n# project: " + project + "\n"
}

// ExitLine is the last line of a log, written after the command's output.
func ExitLine(code int) string { return exitPrefix + strconv.Itoa(code) }

// ParseExitLine reads ExitLine back and refuses every other line, the
// header's included; a trailing newline is allowed.
func ParseExitLine(line string) (int, bool) {
	line = strings.TrimSuffix(line, "\n")
	rest, ok := strings.CutPrefix(line, exitPrefix)
	if !ok {
		return 0, false
	}
	n, err := strconv.Atoi(rest)
	return n, err == nil && ExitLine(n) == line
}
