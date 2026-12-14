package fence

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// rewritePasswdHome returns a copy of a passwd file's contents with the home
// field of the line of uid set to home. Inside the fence the child runs as the
// run's own uid, and a passwd that names another home for it sends every
// reader that trusts it — Java's user.home above all — away from the home the
// run actually uses (#5289, F16).
//
// A home that would corrupt the line (unset, not absolute, or holding a field
// separator or a newline) and a file with no line for uid are refused by name
// rather than guessed at: the entry warns with it and runs the child with the
// passwd it already has (F17).
func rewritePasswdHome(data []byte, uid int, home string) ([]byte, error) {
	if err := checkPasswdHome(home); err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines {
		// name:passwd:uid:gid:gecos:home:shell — the home field is the sixth,
		// and SplitN keeps a gecos that itself holds a colon in the shell
		// field rather than shifting the line.
		fields := strings.SplitN(line, ":", 7)
		if len(fields) < 7 || fields[2] != strconv.Itoa(uid) {
			continue
		}
		fields[5] = home
		lines[i] = strings.Join(fields, ":")
		return []byte(strings.Join(lines, "")), nil
	}
	return nil, fmt.Errorf("fence: the passwd file has no line for uid %d, so its home is left as it is", uid)
}

// checkPasswdHome refuses a home a passwd line cannot carry. An empty home is
// the unset case and says so; the rest name the value.
func checkPasswdHome(home string) error {
	switch {
	case home == "":
		return errors.New("fence: $HOME is unset, so the passwd home is left as it is")
	case !strings.HasPrefix(home, "/"):
		return fmt.Errorf("fence: $HOME %q is not absolute, so the passwd home is left as it is", home)
	case strings.ContainsAny(home, ":\n"):
		return fmt.Errorf("fence: $HOME %q holds a separator or a newline, so the passwd home is left as it is", home)
	}
	return nil
}
