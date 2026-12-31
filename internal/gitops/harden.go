package gitops

// The runner's git runs outside the agent's fence on a checkout the agent can
// write, so nothing the agent can write may name a command for it to run:
//
//   - the global configuration (~/.gitconfig, XDG) is not read at all, unless
//     the process was started with GIT_CONFIG_GLOBAL naming one;
//   - keys with a fixed name are overridden on the command line, and every
//     credential helper but the runner's own is reset there;
//   - keys the agent names (trailer.<x>.command, hook.<x>.command, ...) cannot be
//     overridden that way, so they are removed from the checkout's and its
//     gitlinks' configuration before each call, and the call is refused if one
//     stays;
//   - a filter other than git-lfs's, a merge driver or a textconv command is
//     never dropped, as git would silently do something else without it: the
//     call is refused, naming the key;
//   - transport and TLS keys of the checkout (http.*, url.*, a remote's proxy)
//     are removed the same way: they would send the token to another host.
//     The system's, an environment-named global's and the environment's own
//     proxy and CA stay;
//   - git looks for no repository above or beside the checkout's .git;
//   - git and whatever it runs are not looked up under HOME, and in a marked
//     job image only where root alone can write (internal/toolpath).

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"

	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/toolpath"
)

var hardened atomic.Bool

// Hardened reports whether Harden is in effect.
func Hardened() bool { return hardened.Load() }

// Harden makes every git command of this process distrust what the checkout's
// writer controls, and returns the undo (for tests). `fugaro exec` calls it; a
// command on a person's own checkout must not, as it edits .git/config.
func Harden() (restore func()) {
	was := hardened.Swap(true)
	return func() { hardened.Store(was) }
}

// ConfigKeyError refuses a git call over a key Fugaro will neither run nor drop.
type ConfigKeyError struct{ Key string }

func (e *ConfigKeyError) Error() string {
	return "git config sets " + e.Key + ", which Fugaro does not run: remove it"
}

// CheckConfig refuses what a git call in r would refuse now, without one.
func (r *Repo) CheckConfig(ctx context.Context) error {
	_, err := r.Command(ctx, r.processEnv())
	return err
}

// Command returns git with args in r, under env. Every git the runner runs on a
// checkout is built here.
func (r *Repo) Command(ctx context.Context, env []string, args ...string) (*exec.Cmd, error) {
	cmd, err := r.command(ctx, env, args...)
	if err == nil && subcommand(args) == "fetch" {
		// Killed outright, a fetch leaves .git/shallow.lock, which fails every
		// later one. WaitDelay kills one that does not stop.
		cmd.WaitDelay = gitWaitDelay
		cmd.Cancel = func() error {
			if cmd.Process.Signal(syscall.SIGTERM) != nil {
				return cmd.Process.Kill() // Windows has no SIGTERM
			}
			return nil
		}
	}
	return cmd, err
}

// subcommand is the git command args name, after git's own options.
func subcommand(args []string) string {
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-c" || args[i] == "-C":
			i++
		case !strings.HasPrefix(args[i], "-"):
			return args[i]
		}
	}
	return ""
}

func (r *Repo) command(ctx context.Context, env []string, args ...string) (*exec.Cmd, error) {
	if !hardened.Load() {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir, cmd.Env = r.Dir, env
		return cmd, nil
	}
	env = hardenEnv(env)
	// The listing also reads the global file the commands will not, so that a
	// filter there is refused and not ignored.
	list := slices.DeleteFunc(slices.Clone(env), func(kv string) bool { return kv == "GIT_CONFIG_GLOBAL="+os.DevNull })
	if err := sanitize(ctx, r.fence, r.Dir, list, env, map[string]bool{}); err != nil {
		return nil, fmt.Errorf("refusing git: %w", err)
	}
	return rawGit(ctx, r.Dir, env, args...), nil
}

// hardenEnv drops the home directory's global configuration and the PATH entries the agent can
// write (the image puts ~/.local/bin and mise's shims before /usr/bin). git
// hands this PATH to the programs it starts.
func hardenEnv(env []string) []string {
	home, path, global := "", "", os.DevNull
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		switch k {
		case "HOME":
			home = v
		case "PATH":
			path = v
		case "GIT_CONFIG_GLOBAL":
			// Set by whoever started the runner, which the agent cannot.
			global = v
		}
	}
	dirs := slices.DeleteFunc(filepath.SplitList(path), func(d string) bool {
		return !filepath.IsAbs(d) || home != "" && home != "/" && strings.HasPrefix(d, filepath.Clean(home)+string(filepath.Separator))
	})
	return append(slices.Clone(env), "GIT_CONFIG_GLOBAL="+global, "PATH="+toolpath.Filter(strings.Join(dirs, string(filepath.ListSeparator))))
}

// overrides are the command-line settings, which outrank every file.
func overrides(env []string) []string {
	set := []string{
		"core.fsmonitor=false", "core.sshCommand=ssh -F /dev/null", "core.askPass=", "core.pager=cat",
		"core.editor=true", "sequence.editor=true", "core.alternateRefsCommand=true",
		"commit.gpgSign=false", "tag.gpgSign=false", "push.gpgSign=false",
		// Agent-set, they push its tags and write exec lines into a rebase's todo.
		"push.followTags=false", "rebase.instructionFormat=%s",
		// gpg reads ~/.gnupg, which the agent writes; an empty option clears the list.
		"gpg.program=false", "gpg.ssh.program=false", "gpg.x509.program=false", "push.pushOption=",
		"protocol.ext.allow=never", "lfs.standalonetransferagent=",
		"http.sslVerify=true",
		"gc.auto=0", "maintenance.auto=false",
		// A submodule's own git reads a configuration sanitize may not visit.
		"diff.submodule=short", "submodule.recurse=false",
		"fetch.recurseSubmodules=false", "push.recurseSubmodules=no",
		// A checkout whose .git was moved away is no repository, not a bare one.
		"safe.bareRepository=explicit",
		// Empty resets the helpers of every file and of the environment; the
		// runner's own follows.
		"credential.helper=",
	}
	for _, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		n, ok := strings.CutPrefix(k, "GIT_CONFIG_VALUE_")
		if !ok || v != credentialHelper {
			continue
		}
		for _, kv := range env {
			if key, ok := strings.CutPrefix(kv, "GIT_CONFIG_KEY_"+n+"="); ok {
				// An https remote: a local or git:// one is the agent's choice,
				// and a local push runs the target's hooks.
				set = append(set, key+"="+credentialHelper, "protocol.file.allow=never", "protocol.git.allow=never")
			}
		}
	}
	var out []string
	for _, s := range set {
		out = append(out, "-c", s)
	}
	return out
}

// rawGit is the hardened command with no look at the configuration: what
// sanitize itself reads with.
func rawGit(ctx context.Context, dir string, env []string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append(overrides(env), args...)...)
	// With toolpath's check on, git is the file it vouches for; otherwise exec
	// resolved "git" on the runner's own PATH, so resolve it on env's.
	switch bin, err := toolpath.Look("git"); {
	case err != nil:
		cmd.Err = err
	case bin != "git":
		cmd.Path, cmd.Err = bin, nil
	default:
		path := ""
		for _, kv := range env {
			if v, ok := strings.CutPrefix(kv, "PATH="); ok {
				path = v // the last wins, as in the child
			}
		}
		for _, d := range filepath.SplitList(path) {
			bin := filepath.Join(d, "git")
			if st, err := os.Stat(bin); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
				cmd.Path, cmd.Err = bin, nil
				break
			}
		}
	}
	// Discovery stops at dir: a .git moved above it, or above its symlink
	// target, is not read.
	ceiling := filepath.Dir(dir)
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		ceiling += string(filepath.ListSeparator) + filepath.Dir(real)
	}
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, append(slices.Clone(env), "GIT_CEILING_DIRECTORIES="+ceiling), gitWaitDelay
	return cmd
}

// runCmd runs a command rawGit or Command built, under fence when there is one.
func runCmd(ctx context.Context, cmd *exec.Cmd, fence []string) error {
	if len(fence) == 0 || cmd.Err != nil {
		return cmd.Run()
	}
	// The whole group: killing the fence's first process alone would leave git running.
	code, err := procgroup.Run(ctx, procgroup.Cmd{Name: cmd.Path, Args: cmd.Args[1:], Fence: fence, Dir: cmd.Dir, Env: cmd.Env,
		Stdin: cmd.Stdin, Stdout: cmd.Stdout, Stderr: cmd.Stderr, Grace: gitWaitDelay})
	if err == nil && code != 0 {
		err = fencedExit(code)
	}
	return err
}

// fencedExit is a fenced git's failure, as exec.ExitError is another's.
type fencedExit int

func (e fencedExit) Error() string { return fmt.Sprintf("exit status %d", int(e)) }

// runsACommand reports whether git or git-lfs may run a command key names.
func runsACommand(key, value string) bool {
	parts := strings.Split(key, ".")
	section, name := strings.ToLower(parts[0]), strings.ToLower(parts[len(parts)-1])
	sub := ""
	if len(parts) > 2 {
		sub = strings.Join(parts[1:len(parts)-1], ".")
	}
	switch section {
	case "include", "includeif", "alias", "pager":
		return true
	case "core":
		return slices.Contains([]string{"fsmonitor", "sshcommand", "askpass", "gitproxy", "pager", "editor", "alternaterefscommand"}, name)
	case "pull":
		// A strategy is a git-merge-<name> program, and the first value wins.
		return name == "twohead" || name == "octopus"
	case "sequence":
		return name == "editor"
	case "hook":
		return true
	case "gc":
		return name == "recentobjectshook"
	case "diff":
		return name == "external" || name == "command"
	case "difftool", "mergetool":
		return name == "cmd" || name == "path"
	case "gpg":
		return name == "program" || name == "defaultkeycommand"
	case "trailer":
		return name == "command" || name == "cmd"
	case "interactive":
		return name == "difffilter"
	case "remote":
		return name == "receivepack" || name == "uploadpack" || name == "vcs"
	case "submodule":
		return name == "update" && strings.HasPrefix(value, "!")
	case "lfs":
		sub = strings.ToLower(sub)
		return name == "standalonetransferagent" || strings.HasPrefix(sub, "customtransfer.") || strings.HasPrefix(sub, "extension.")
	}
	return false
}

// setsTransport reports whether key says where the network git connects, or
// how it trusts what answers. Per-URL forms outrank the command line, so these
// are removed, not overridden. core.gitProxy is a command (runsACommand).
func setsTransport(key string) bool {
	parts := strings.Split(key, ".")
	switch strings.ToLower(parts[0]) {
	case "http", "url":
		return true
	case "remote":
		return strings.HasPrefix(strings.ToLower(parts[len(parts)-1]), "proxy")
	}
	return false
}

// isForeignFilter reports whether key is a filter command that is not
// git-lfs's own, as `git lfs install` writes them.
func isForeignFilter(key, value string) bool {
	parts := strings.Split(key, ".")
	name := strings.ToLower(parts[len(parts)-1])
	if len(parts) < 3 || !strings.EqualFold(parts[0], "filter") || name != "clean" && name != "smudge" && name != "process" {
		return false
	}
	return strings.Join(parts[1:len(parts)-1], ".") != "lfs" || !slices.Contains([]string{"git-lfs clean -- %f", "git-lfs smudge -- %f", "git-lfs smudge --skip -- %f", "git-lfs filter-process", "git-lfs filter-process --skip"}, value)
}

// isDriver reports whether key is a merge driver or a textconv command.
func isDriver(key string) bool {
	parts := strings.Split(key, ".")
	section, name := strings.ToLower(parts[0]), strings.ToLower(parts[len(parts)-1])
	return len(parts) > 2 && (section == "merge" && name == "driver" || section == "diff" && name == "textconv")
}

// sanitize removes the command-running and transport keys from dir's repository
// configuration, and from that of each gitlink checked out below it: git
// status and diff run a git of their own in those.
func sanitize(ctx context.Context, fence []string, dir string, listEnv, env []string, seen map[string]bool) error {
	if _, err := os.Lstat(filepath.Join(dir, ".git")); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil || seen[real] {
		return err
	}
	seen[real] = true
	// A global file the commands do not read drops its drivers too.
	noGlobal := slices.Contains(env, "GIT_CONFIG_GLOBAL="+os.DevNull)
	read := func(env []string, args ...string) ([]byte, error) {
		var out, stderr bytes.Buffer
		cmd := rawGit(ctx, dir, env, args...)
		cmd.Stdout, cmd.Stderr = &out, &stderr
		if err := runCmd(ctx, cmd, fence); err != nil && !errors.Is(err, exec.ErrWaitDelay) {
			return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
		}
		return out.Bytes(), nil
	}
	// A second pass proves the first: a key left (a locked or read-only
	// config) refuses the call.
	for pass := 0; ; pass++ {
		list, err := read(listEnv, "config", "--list", "--show-scope", "-z")
		if err != nil {
			return err
		}
		var bad [][2]string // scope flag, key
		f := strings.Split(string(list), "\x00")
		for i := 0; i+1 < len(f); i += 2 {
			key, value, _ := strings.Cut(f[i+1], "\n")
			dropped := f[i] == "local" || f[i] == "worktree" || f[i] == "global" && noGlobal
			if f[i] != "command" && isForeignFilter(key, value) || dropped && isDriver(key) {
				return &ConfigKeyError{key}
			}
			if (f[i] == "local" || f[i] == "worktree") && (runsACommand(key, value) || setsTransport(key)) {
				bad = append(bad, [2]string{"--" + f[i], key})
			}
		}
		if len(bad) == 0 {
			break
		}
		if pass == 2 {
			return fmt.Errorf("%s still sets %s", dir, bad[0][1])
		}
		for _, b := range bad {
			// A key from an included file is not in this one: it goes with
			// the include, and the next pass says whether it did.
			_, _ = read(env, "config", b[0], "--unset-all", b[1])
		}
	}
	index, err := read(env, "ls-files", "-s", "-z")
	if err != nil {
		return err
	}
	for _, e := range strings.Split(string(index), "\x00") {
		if meta, path, ok := strings.Cut(e, "\t"); ok && strings.HasPrefix(meta, "160000 ") {
			if err := sanitize(ctx, fence, filepath.Join(dir, path), listEnv, env, seen); err != nil {
				return err
			}
		}
	}
	return nil
}
