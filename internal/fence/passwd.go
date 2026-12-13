package fence

import (
	"errors"
	"fmt"
	"strings"
)

// rewritePasswdHome returns a copy of a passwd file's contents with the home
// field of its uid-0 line set to home. Inside the fence the child runs as uid
// 0 of its own user namespace, and a passwd that still names /root sends every
// reader that trusts it — Java's user.home above all — away from the home the
// run actually uses (#5289).
//
// A home that would corrupt the line (unset, not absolute, or holding a field
// separator or a newline) and a file with no uid-0 line are refused by name
// rather than guessed at: the entry warns with it and runs the child with the
// passwd it already has (F17).
func rewritePasswdHome(data []byte, home string) ([]byte, error) {
	if err := checkPasswdHome(home); err != nil {
		return nil, err
	}
	lines := strings.SplitAfter(string(data), "\n")
	for i, line := range lines {
		// name:passwd:uid:gid:gecos:home:shell — the home field is the sixth,
		// and SplitN keeps a gecos that itself holds a colon in the shell
		// field rather than shifting the line.
		fields := strings.SplitN(line, ":", 7)
		if len(fields) < 7 || fields[2] != "0" {
			continue
		}
		fields[5] = home
		lines[i] = strings.Join(fields, ":")
		return []byte(strings.Join(lines, "")), nil
	}
	return nil, errors.New("fence: the passwd file has no uid-0 line, so its home is left as it is")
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
