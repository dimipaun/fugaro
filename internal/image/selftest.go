package image

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/dimipaun/fugaro/images"
	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/verify"
)

// SelftestSpec is what `fugaro image build --local` asks `fugaro image
// selftest`, running inside the freshly built image, to check.
type SelftestSpec struct {
	Base      string          `json:"base"`       // the workflow's base (always config.BaseKind now)
	RepoDir   string          `json:"repo_dir"`   // the baked checkout, /work/repo
	Commit    string          `json:"commit"`     // the commit the checkout must be at
	Origin    string          `json:"origin"`     // the origin URL the checkout must keep
	CheckInit bool            `json:"check_init"` // require tini as PID 1
	Verify    verify.Settings `json:"verify"`     // the workflow's settings for `fugaro verify build`
	// CheckHardening requires /etc/sudoers.d to hold only its README and
	// /etc/sudoers to grant the fugaro user nothing. It inspects real
	// absolute paths, so it is only meaningful inside the real container,
	// the same way CheckInit is; both are false in the host-only unit tests.
	CheckHardening bool `json:"check_hardening,omitempty"`
	// RootChecks makes the selftest run only the filesystem scans
	// (no-setuid, no-setgid, no-file-caps) over /, and only as root:
	// running as fugaro, a directory it can't list (mode 0711, say) could
	// hide a setuid binary or a capability. `fugaro image build --local`
	// runs it in a second container with --user 0 and merges the report.
	// Every other field is ignored.
	RootChecks bool `json:"root_checks,omitempty"`
	// SkipVerify leaves out `fugaro verify build`: the Cloud Build smoke
	// (SpecForCloud) checks the image's structure only, since the build
	// would run repository code, and it runs without the network.
	SkipVerify bool `json:"skip_verify,omitempty"`
	// Tools runs the presence checks of images/base/tools.tsv: "critical"
	// (a derived image's smoke, which is also where the runtime contract is
	// reported as one check: the critical rows are the contract list),
	// "all" (the base's CI smoke) or "" (none).
	Tools string `json:"tools,omitempty"`
	// ToolsOnly runs the presence checks alone (Tools, default "all"), for
	// the base image itself, which has no checkout. CheckMiseCache is
	// honoured with them; every other field is ignored.
	ToolsOnly bool `json:"tools_only,omitempty"`
	// Mise checks that every tool the checkout's mise config and
	// image.tools declare is installed: the base kind.
	Mise bool `json:"mise,omitempty"`
	// NoCheckout marks an image that carries no checkout: a dockerfile
	// entry built with baking off, where nothing put a checkout (or the
	// mise config one carries) in the image. The smoke runs no checkout
	// check then, so the checks that remain — the user, init, hardening
	// and the runtime contract — are asked of the container alone.
	NoCheckout bool `json:"no_checkout,omitempty"`
	// CheckMiseCache requires the base image's mise download cache,
	// /home/fugaro/.cache/mise, to exist as a directory the agent's user
	// owns and can write in. A derived build mounts a BuildKit cache on that
	// path, and BuildKit creates a mount target that does not exist itself
	// as root, so the base must create it (§4). It inspects an absolute
	// path, so it is only meaningful inside the real container, the same way
	// CheckInit and CheckHardening are.
	CheckMiseCache bool `json:"check_mise_cache,omitempty"`
}

// SpecForCloud is the selftest the Cloud Build smoke step runs in the
// candidate image, as `fugaro image render --cloud-outputs` writes it: the
// runtime contract on any base, the structural checks, init and hardening,
// and the baked checkout at commit with origin, but never the workflow's
// build. With dockerfile: the repository controls the whole image, its
// fugaro included, so the smoke runs repository code: it gets no secrets
// and no network, and nothing in it may need them.
//
// baked says whether the image carries a checkout: a dockerfile entry built
// with baking off carries none, and its smoke drops the checkout and mise
// checks rather than failing on a checkout that was never put in it. Every
// other build (a derived workflow image, and a catalog entry whose definition
// composed a bake stage) passes true.
func SpecForCloud(cfg *config.Config, workflow, commit, origin string, baked bool) (SelftestSpec, error) {
	if _, ok := cfg.Workflows[workflow]; !ok {
		return SelftestSpec{}, fmt.Errorf("fugaro.yaml has no workflow %q", workflow)
	}
	if !baked {
		return SelftestSpec{Base: config.BaseKind, NoCheckout: true,
			CheckInit: true, CheckHardening: true, SkipVerify: true, Tools: "critical", CheckMiseCache: true}, nil
	}
	return SelftestSpec{Base: config.BaseKind, RepoDir: "/work/repo", Commit: commit, Origin: origin,
		CheckInit: true, CheckHardening: true, SkipVerify: true, Tools: "critical", Mise: true, CheckMiseCache: true}, nil
}

// Check is one smoke-test result.
type Check struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail,omitempty"`
}

// Report is the smoke test's result. Passed is true when every check is OK.
type Report struct {
	Passed bool    `json:"passed"`
	Checks []Check `json:"checks"`
}

// homeCredentialFiles must not exist in the agent user's HOME: the agent's
// credentials come from the environment and the runner, never from files
// baked into the image. It is design base-image.md section 9's rule, and it
// names the file each tool of section 6's runtime table would write in HOME.
// The base carries Claude Code alone (image setup skill IS4), and the paths
// of the harnesses it dropped stay listed: this is a refusal list, so a
// derived image that adds one of them must not be able to bake its
// credential in unnoticed.
var homeCredentialFiles = []string{
	".git-credentials", ".netrc", ".docker/config.json", ".config/gh/hosts.yml",
	".codex/auth.json", ".gemini/oauth_creds.json", ".local/share/opencode/auth.json",
	".config/gcloud/credentials.db", ".config/gcloud/application_default_credentials.json", ".claude/.credentials.json",
}

// literalTokenRE finds a registry token written into .npmrc or .yarnrc.yml
// as a literal rather than as an environment reference such as ${NPM_TOKEN}.
var literalTokenRE = regexp.MustCompile(`(?m)(_authToken\s*=|npmAuthToken\s*:)\s*["']?[^"'\s$]`)

// expectedSetuidBinaries is the standard Debian 13 setuid-root set,
// observed directly on the Fugaro base image (`find / -xdev -perm
// -4000 -type f`): chfn, chsh, gpasswd, mount, newgrp, passwd and umount,
// all shipped by Debian's login/util-linux packages that
// images/base/Dockerfile installs transitively. sudo and su are
// deliberately absent from this set: the base image ships both setuid, but
// every derived-image build strips their setuid bits (`chmod u-s` in
// images/derived/Dockerfile.tmpl) once image.setup steps are done. For su
// this closes the route a setup step's `passwd -d root` would open, since
// Debian's pam_unix allows an empty password (nullok). If sudo, su or
// anything else shows up here, that is a real finding, not noise.
//
// A package installed by image.setup or image.apt that ships its own setuid
// binary (for example openssh-client's ssh-keysign) will trip this check and
// needs an explicit allowance added here, not a silent pass.
var expectedSetuidBinaries = map[string]bool{
	"usr/bin/chfn":    true,
	"usr/bin/chsh":    true,
	"usr/bin/gpasswd": true,
	"usr/bin/mount":   true,
	"usr/bin/newgrp":  true,
	"usr/bin/passwd":  true,
	"usr/bin/umount":  true,
}

// expectedSetgidBinaries is the standard Debian 13 setgid set, observed
// on the Fugaro base image the same way (`find / -xdev -perm -2000
// -type f`): chage and expiry (group shadow, from passwd) and the PAM
// password helpers. It has the same semantics as expectedSetuidBinaries:
// anything else is a finding, and a package that legitimately ships one
// needs an explicit allowance here.
var expectedSetgidBinaries = map[string]bool{
	"usr/bin/chage":                  true,
	"usr/bin/expiry":                 true,
	"usr/sbin/pam_extrausers_chkpwd": true,
	"usr/sbin/unix_chkpwd":           true,
}

// expectedFileCaps is the set of files allowed to carry file capabilities
// (security.capability): none, since the base installs nothing that needs
// one. It follows expectedSetuidBinaries' semantics.
var expectedFileCaps = map[string]bool{}

// geteuid is os.Geteuid, as a var so a test can exercise the root gate: the
// tests skip as root, and a non-root process cannot become one.
var geteuid = os.Geteuid

// Selftest runs the derived-image smoke checks in the current environment,
// which is the image itself. The verify build's output goes to log.
func Selftest(ctx context.Context, spec SelftestSpec, log io.Writer) Report {
	var r Report
	add := func(name string, ok bool, format string, args ...any) {
		r.Checks = append(r.Checks, Check{Name: name, OK: ok, Detail: fmt.Sprintf(format, args...)})
	}

	uid := geteuid()
	if spec.ToolsOnly {
		checkTools(ctx, cmp.Or(spec.Tools, "all"), add)
		if spec.CheckMiseCache {
			checkMiseCacheDir(agentMiseCacheDir, agentUID, agentGID, add)
		}
		r.Passed = len(r.Checks) > 0
		for _, c := range r.Checks {
			r.Passed = r.Passed && c.OK
		}
		return r
	}
	if spec.RootChecks {
		if uid != 0 {
			add("root-scan", false, "the filesystem scans must run as root (uid 0), not uid %d, or unreadable directories could hide files", uid)
		} else {
			checkSetuid(ctx, "/", add)
			checkSetgid(ctx, "/", add)
			checkFileCaps(ctx, "/", add)
		}
		r.Passed = len(r.Checks) > 0
		for _, c := range r.Checks {
			r.Passed = r.Passed && c.OK
		}
		return r
	}
	add("user", uid != 0, "uid %d", uid)
	if _, err := exec.LookPath("sudo"); err == nil {
		if _, err := output(ctx, "sudo", "-n", "true"); err == nil {
			add("no-sudo", false, "passwordless sudo works; the build-time sudo rule was not removed")
		} else {
			add("no-sudo", true, "passwordless sudo is not available")
		}
	}
	if spec.CheckHardening {
		checkSudoers("/etc/sudoers.d", "/etc/sudoers", add)
		checkManagedSettingsDir(filepath.Dir(agent.ManagedSettingsPath), agentUID, agentGID, add)
	}
	if spec.CheckInit {
		cmdline, err := os.ReadFile("/proc/1/cmdline")
		init := strings.TrimSpace(strings.ReplaceAll(string(cmdline), "\x00", " "))
		add("init", err == nil && strings.Contains(init, "tini"), "PID 1 is %q", init)
	}
	if out, err := output(ctx, "claude", "--version"); err != nil {
		add("claude", false, "claude --version: %v: %s", err, out)
	} else {
		add("claude", true, "%s", out)
	}
	if spec.Tools != "" {
		first := len(r.Checks)
		checkTools(ctx, spec.Tools, add)
		// A derived image's smoke asks for the critical tier, and that tier
		// is the runtime contract (D1151): the rows it just reported are
		// summarised, with the shell the table does not carry, as the one
		// check a caller reads to know the image meets the contract. The
		// base image's own smoke (ToolsOnly) has no contract to report: it
		// is the image the contract is written for.
		if spec.Tools == "critical" && !spec.ToolsOnly {
			checkContract(r.Checks[first:], add)
		}
	}
	// An image that carries no checkout has nothing for the checkout check or
	// the mise check to read: skip both, and let the checks that remain speak
	// for it.
	checkoutOK := true
	if !spec.NoCheckout {
		checkoutOK = checkCheckout(ctx, spec, add)
		if spec.Mise && checkoutOK {
			checkMise(ctx, spec.RepoDir, add)
		}
	}
	checkHome(add)
	if spec.CheckMiseCache {
		checkMiseCacheDir(agentMiseCacheDir, agentUID, agentGID, add)
	}
	if checkoutOK && !spec.SkipVerify {
		if err := verifyBuild(ctx, spec.Verify, log); err != nil {
			add("verify-build", false, "%v", err)
		} else {
			add("verify-build", true, "fugaro verify build passed")
		}
	}

	r.Passed = true
	for _, c := range r.Checks {
		r.Passed = r.Passed && c.OK
	}
	return r
}

// contractShell is the shell the runtime contract requires: the runner and
// `fugaro verify build` run every workflow command through `sh -c`, so a
// base has to carry that one (images/base/tools.tsv lists bash as kit
// instead, and the base image's own CI smoke covers it).
const contractShell = "sh"

// checkContract reports the "contract" check: the runtime contract of the
// spec's §Runtime contract, asserted on whatever base the image was built
// FROM (D1151). Its list is images/base/tools.tsv's critical rows — the
// rows a derived image's smoke has just run, read from the table rather
// than restated, and that built table is the contract list — plus a shell.
// The FROM line is never read: the spec says Fugaro does not check it, and
// a catalog image may come from any base, so what is judged is what the
// image can do. The structural and hardening checks the same smoke runs
// (not root, no passwordless sudo, tini as PID 1, the setuid and capability
// scan) are the rest of the contract and are untouched by this check.
func checkContract(rows []Check, add func(string, bool, string, ...any)) {
	var missing []string
	evaluated := 0
	for _, c := range rows {
		// checkTools reports the table it could not read as one "tools"
		// check, and each row it did evaluate as "tool:<name>": only the
		// latter are rows of the contract.
		if strings.HasPrefix(c.Name, "tool:") {
			evaluated++
		}
		// Every detail checkTools writes names what is wrong, the tool
		// included, and a table it could not parse names the table.
		if !c.OK {
			missing = append(missing, c.Detail)
		}
	}
	// With no row evaluated there is nothing this check can pass on: either
	// the table could not be read (its failure is in missing already) or
	// every row it lists belongs to another tier or architecture. Summarising
	// that as "0 critical tools are present" would pass an image nothing was
	// asked of, so the contract fails closed instead.
	if evaluated == 0 {
		missing = append(missing, "no row of tools.tsv was evaluated against the contract")
	}
	switch path, err := exec.LookPath(contractShell); {
	case err != nil:
		missing = append(missing, contractShell+" is not on PATH")
	default:
		if fi, err := os.Stat(path); err != nil || fi.Mode()&0o111 == 0 {
			missing = append(missing, contractShell+" is not executable")
		}
	}
	if len(missing) > 0 {
		add("contract", false, "the image does not meet the runtime contract: %s", strings.Join(missing, "; "))
		return
	}
	add("contract", true, "%d critical tools and the shell %s are present", evaluated, contractShell)
}

// checkCheckout checks the baked checkout and the baked-checkout contract.
// It reports whether the checkout exists at the right commit.
func checkCheckout(ctx context.Context, spec SelftestSpec, add func(string, bool, string, ...any)) bool {
	repo, err := gitops.Open(spec.RepoDir, nil)
	if err != nil {
		add("checkout", false, "%v", err)
		return false
	}
	repo.StripEnv = gitops.ModelCredentialVars
	head, err := repo.HeadSHA(ctx)
	if err != nil || head != spec.Commit {
		add("checkout", false, "%s is at %s, want %s (%v)", spec.RepoDir, head, spec.Commit, err)
		return false
	}
	add("checkout", true, "%s at %s", spec.RepoDir, head)

	origin, _ := output(ctx, "git", "-C", spec.RepoDir, "remote", "get-url", "origin")
	switch problem := originProblem(origin); {
	case problem != "":
		add("origin", false, "%s", problem)
	case origin != spec.Origin:
		add("origin", false, "origin is %s, want %s", origin, spec.Origin)
	default:
		add("origin", true, "%s", origin)
	}
	// Every config scope counts: the runner supplies credentials at run time,
	// and a helper baked in anywhere would shadow it. The patterns are
	// finalize-checkout's own (images.GitCredential*). Only the section is
	// reported, because the key or value can hold a token.
	if section := credentialConfigSection(ctx, spec.RepoDir); section != "" {
		add("git-credentials", false, "git config still has a %s setting", section)
	} else {
		add("git-credentials", true, "no credential helper, header or credential-bearing rewrite in any git config scope")
	}
	return true
}

// credentialURLRE is images.GitCredentialURL, applied to insteadOf and
// pushInsteadOf lines the way finalize-checkout greps them.
var credentialURLRE = regexp.MustCompile(images.GitCredentialURL)

// credentialConfigSection returns the section ("credential", "http", "url"
// or "remote") of the first credential setting in any git config scope of
// repo, or "" if there is none. It applies finalize-checkout's checks: any
// credential.* key, any http.extraheader, and any url.*.insteadOf,
// url.*.pushInsteadOf or remote.*.url/pushurl whose line carries a URL with
// userinfo.
func credentialConfigSection(ctx context.Context, repo string) string {
	get := func(re string) string {
		out, _ := output(ctx, "git", "-C", repo, "config", "--get-regexp", re)
		return out
	}
	if get(images.GitCredentialHelperKey) != "" {
		return "credential"
	}
	if get(images.GitCredentialExtraHeaderKey) != "" {
		return "http"
	}
	for _, re := range []string{images.GitCredentialInsteadOfKey, images.GitCredentialPushInsteadOfKey, images.GitCredentialRemoteURLKey} {
		for _, line := range strings.Split(get(re), "\n") {
			if credentialURLRE.MatchString(line) {
				// The section ("url" or "remote") only: the rest of the
				// line can hold the token.
				section, _, _ := strings.Cut(line, ".")
				return section
			}
		}
	}
	return ""
}

// checkMise reports "mise-tools": every tool the checkout's mise config and
// image.tools declare is installed. It reads mise offline in dir, so it
// works in the smoke's container, which has no network.
func checkMise(ctx context.Context, dir string, add func(string, bool, string, ...any)) {
	cmd := exec.CommandContext(ctx, "mise", "ls", "--current", "--missing", "--json")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "MISE_OFFLINE=1", "NO_COLOR=1")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		add("mise-tools", false, "mise ls --current --missing: %v: %s", err, pluginwire.Printable(strings.TrimSpace(stderr.String())))
		return
	}
	var missing map[string][]struct {
		Version string `json:"version"`
	}
	if err := json.Unmarshal(out, &missing); err != nil {
		add("mise-tools", false, "mise ls printed no JSON: %v", err)
		return
	}
	var names []string
	for _, tool := range slices.Sorted(maps.Keys(missing)) {
		for _, v := range missing[tool] {
			names = append(names, tool+"@"+v.Version)
		}
	}
	if len(names) > 0 {
		add("mise-tools", false, "not installed: %s (the image's mise install did not run or failed; start from fugaro image render)", pluginwire.Printable(strings.Join(names, ", ")))
		return
	}
	add("mise-tools", true, "every tool the mise config declares is installed")
}

func checkHome(add func(string, bool, string, ...any)) {
	home, err := os.UserHomeDir()
	if err != nil {
		add("home-credentials", false, "%v", err)
		return
	}
	var found []string
	for _, rel := range homeCredentialFiles {
		if _, err := os.Stat(filepath.Join(home, rel)); err == nil {
			found = append(found, "~/"+rel)
		}
	}
	for _, rel := range []string{".npmrc", ".yarnrc.yml"} {
		if data, err := os.ReadFile(filepath.Join(home, rel)); err == nil && literalTokenRE.Match(data) {
			found = append(found, "~/"+rel+" (a literal token)")
		}
	}
	if len(found) > 0 {
		add("home-credentials", false, "credentials in the agent's HOME: %s", strings.Join(found, ", "))
		return
	}
	add("home-credentials", true, "none in %s", home)
}

// checkSetuid reports the "no-setuid" check: no setuid-root binary exists
// under root beyond expectedSetuidBinaries. It runs `find -xdev -perm -4000
// -type f`, which walks a single filesystem and stops at mount points. Any
// find error, such as a directory it can't read, fails the check (see
// scan), which is why the real scan runs as root (SelftestSpec.RootChecks).
func checkSetuid(ctx context.Context, root string, add func(string, bool, string, ...any)) {
	checkModeBit(ctx, root, "-4000", "no-setuid", "setuid-root", expectedSetuidBinaries, add)
}

// checkSetgid reports the "no-setgid" check: no setgid binary exists under
// root beyond expectedSetgidBinaries, found the way checkSetuid finds
// setuid ones (`find -xdev -perm -2000 -type f`).
func checkSetgid(ctx context.Context, root string, add func(string, bool, string, ...any)) {
	checkModeBit(ctx, root, "-2000", "no-setgid", "setgid", expectedSetgidBinaries, add)
}

// checkModeBit reports check name: no regular file under root on its
// filesystem has the mode bits perm (a find -perm argument) unless its
// root-relative path is in expected.
func checkModeBit(ctx context.Context, root, perm, name, what string, expected map[string]bool, add func(string, bool, string, ...any)) {
	out, err := scan(ctx, "find", root, "-xdev", "-perm", perm, "-type", "f")
	if err != nil {
		add(name, false, "scanning for %s binaries: %v", what, err)
		return
	}
	all, extra := unexpectedPaths(root, strings.Split(out, "\n"), expected)
	if len(extra) > 0 {
		add(name, false, "unexpected %s binaries: %s", what, strings.Join(extra, ", "))
		return
	}
	add(name, true, "%d %s binaries, all in the expected Ubuntu set", all, what)
}

// checkFileCaps reports the "no-file-caps" check: no file under root on its
// filesystem carries file capabilities beyond expectedFileCaps. A setup
// step with sudo could grant one (setcap cap_setuid+ep …), which the
// setuid check can't see. It runs getcap over `find -xdev -type f`, since
// `getcap -r` would descend into /proc and other mounts. The base image
// ships getcap (libcap2-bin); without it the check fails rather than pass
// unchecked.
func checkFileCaps(ctx context.Context, root string, add func(string, bool, string, ...any)) {
	getcap, err := exec.LookPath("getcap")
	if err != nil {
		add("no-file-caps", false, "getcap (libcap2-bin) is not in the image, so file capabilities can't be checked")
		return
	}
	out, err := scan(ctx, "find", root, "-xdev", "-type", "f", "-exec", getcap, "{}", "+")
	if err != nil {
		add("no-file-caps", false, "scanning for file capabilities: %v", err)
		return
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		// getcap prints "<path> <capabilities>" for each file that has any.
		if i := strings.LastIndex(strings.TrimSpace(line), " "); i > 0 {
			paths = append(paths, strings.TrimSpace(line)[:i])
		}
	}
	_, extra := unexpectedPaths(root, paths, expectedFileCaps)
	if len(extra) > 0 {
		add("no-file-caps", false, "unexpected file capabilities on: %s", strings.Join(extra, ", "))
		return
	}
	add("no-file-caps", true, "no file capabilities")
}

// scan runs a filesystem scan and returns its stdout. Any failure fails the
// check that asked for it: a directory find can't read, or a cancelled
// context, would otherwise shrink the result into a false pass. Only the
// last line of stderr is reported, trimmed, since it names a path at most.
func scan(ctx context.Context, name string, args ...string) (string, error) {
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
		return "", fmt.Errorf("%s: %w: %s", name, err, lines[len(lines)-1])
	}
	return stdout.String(), nil
}

// unexpectedPaths turns find-style absolute paths under root into
// root-relative ones and returns how many there were and, sorted, those not
// in expected.
func unexpectedPaths(root string, lines []string, expected map[string]bool) (int, []string) {
	n := 0
	var extra []string
	for _, line := range lines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		rel, err := filepath.Rel(root, line)
		if err != nil {
			rel = line
		}
		rel = filepath.ToSlash(rel)
		n++
		if !expected[rel] {
			extra = append(extra, rel)
		}
	}
	sort.Strings(extra)
	return n, extra
}

// checkSudoers reports the "sudoers" check: sudoersDir (normally
// /etc/sudoers.d) holds nothing but its README, and sudoersFile (normally
// /etc/sudoers) grants the fugaro user nothing. sudoersFile is normally
// mode 0440 root:root, unreadable to the non-root fugaro user the selftest
// runs as. That permission-denied result is treated as a pass, not because
// unreadability proves the file grants nothing, but because no grant in it
// could take effect: the derived image strips sudo's setuid bit, which the
// no-setuid scan and the no-sudo check enforce. No sudoers line is ever printed in a check's detail, because it
// could describe (though not itself contain) sensitive configuration.
func checkSudoers(sudoersDir, sudoersFile string, add func(string, bool, string, ...any)) {
	entries, err := os.ReadDir(sudoersDir)
	if err != nil {
		add("sudoers", false, "reading %s: %v", sudoersDir, err)
		return
	}
	var extra []string
	for _, e := range entries {
		if e.Name() != "README" {
			extra = append(extra, e.Name())
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		add("sudoers", false, "%s has unexpected entries: %s", sudoersDir, strings.Join(extra, ", "))
		return
	}

	data, err := os.ReadFile(sudoersFile)
	switch {
	case err == nil:
		for _, line := range strings.Split(string(data), "\n") {
			t := strings.TrimSpace(line)
			if t == "" || strings.HasPrefix(t, "#") {
				continue
			}
			if fields := strings.Fields(t); len(fields) > 0 && fields[0] == "fugaro" {
				add("sudoers", false, "%s grants the fugaro user a rule", sudoersFile)
				return
			}
		}
	case os.IsPermission(err):
		// Expected: sudoers is root-only, so fugaro can't read it, which
		// itself means it grants fugaro nothing through this file.
	default:
		add("sudoers", false, "reading %s: %v", sudoersFile, err)
		return
	}
	add("sudoers", true, "%s has only README; %s grants fugaro nothing", sudoersDir, sudoersFile)
}

// agentUID and agentGID are the fugaro user's, as the base image creates it.
const agentUID, agentGID = 1000, 1000

// agentMiseCacheDir is where mise keeps the downloads a run reuses, and
// where a derived build mounts its BuildKit cache (§4). The base image
// creates it, owned by fugaro.
const agentMiseCacheDir = "/home/fugaro/.cache/mise"

// checkManagedSettingsDir reports the "managed-settings-dir" check: dir
// (normally /etc/claude-code) exists, is a real directory, is writable by
// the agent's user (uid, gid), and is empty. The runner is not root, so the
// image makes the directory the agent user's to hold the managed settings it
// writes at run time. Nothing may be baked into it: a managed-mcp.json or a
// managed-settings.d/ drop-in would be settings the runner can't vouch for,
// and a baked managed-settings.json, which the runner replaces at run time,
// is refused too, so an image.setup step that wrote one fails the build.
//
// Writability is worked out from the owner, group and mode bits against
// uid and gid, not by trying to write, because part of the selftest runs as
// root, for whom everything is writable.
func checkManagedSettingsDir(dir string, uid, gid uint32, add func(string, bool, string, ...any)) {
	const name = "managed-settings-dir"
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
		add(name, false, "%s: %v; rebuild the image on an M9a base image", dir, err)
		return
	case fi.Mode()&os.ModeSymlink != 0:
		add(name, false, "%s is a symbolic link", dir)
		return
	case !fi.IsDir():
		add(name, false, "%s is not a directory", dir)
		return
	}
	fileUID, fileGID, ok := ownerOf(fi)
	if !ok {
		add(name, false, "cannot read the owner of %s on this platform", dir)
		return
	}
	if !dirWritableBy(fi, fileUID, fileGID, uid, gid) {
		add(name, false, "%s (owner %d:%d, mode %04o) is not writable by uid %d; the base image must create it owned by the fugaro user", dir, fileUID, fileGID, fi.Mode().Perm(), uid)
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		add(name, false, "reading %s: %v", dir, err)
		return
	}
	if len(entries) > 0 {
		names := make([]string, len(entries))
		for i, e := range entries {
			names[i] = e.Name()
		}
		sort.Strings(names)
		add(name, false, "%s must be empty at build time (the runner writes managed-settings.json at run time), but holds: %s", dir, strings.Join(names, ", "))
		return
	}
	add(name, true, "%s is an empty directory writable by uid %d", dir, uid)
}

// checkMiseCacheDir reports the "mise-cache-dir" check: dir (normally
// /home/fugaro/.cache/mise) exists, is a real directory, is owned by the
// agent's user (uid, gid), and is writable by it — the last by writing a
// probe file when the selftest runs as that user, and from the mode bits
// otherwise. The base image creates it as fugaro (§4); a derived build's
// BuildKit cache mount on it would otherwise create it as root, and the
// run's mise could not write its cache in the root-owned directory that
// ships in the image.
func checkMiseCacheDir(dir string, uid, gid uint32, add func(string, bool, string, ...any)) {
	const name = "mise-cache-dir"
	// Lstat, so only the last path component is judged. A symlinked
	// *parent* — ~/.cache itself, say — is followed and never reported,
	// which is harmless in the image: the base image lays the whole path
	// down for real, and a build that pointed ~/.cache elsewhere would only
	// move where the cache lives, while a symlinked mise directory itself
	// can point anywhere (at /tmp, at another mount) and is refused.
	fi, err := os.Lstat(dir)
	switch {
	case err != nil:
		add(name, false, "%s: %v; the base image must create it as the fugaro user, or a derived build's mise cache mount leaves it root-owned", dir, err)
		return
	case fi.Mode()&os.ModeSymlink != 0:
		add(name, false, "%s is a symbolic link", dir)
		return
	case !fi.IsDir():
		add(name, false, "%s is not a directory", dir)
		return
	}
	fileUID, fileGID, ok := ownerOf(fi)
	if !ok {
		add(name, false, "cannot read the owner of %s on this platform", dir)
		return
	}
	if fileUID != uid {
		add(name, false, "%s is owned by uid %d (mode %04o), not the fugaro user's uid %d; a derived build's mise cache mount would leave it root-owned, and the run's mise could not write its cache", dir, fileUID, fi.Mode().Perm(), uid)
		return
	}
	// When the selftest runs as the user that must write (the fugaro user,
	// in the image), prove it by creating and removing a file: the mode
	// bits alone miss an ACL, a read-only mount and an immutable flag. As
	// anyone else, such as root in the second scan container, for whom
	// every directory is writable, the owner, group and mode bits have to
	// decide (see dirWritableBy).
	if os.Geteuid() == int(uid) {
		if err := miseCacheProbe(dir); err != nil {
			add(name, false, "%s (owner %d:%d, mode %04o) is not writable by uid %d: creating and removing a file in it failed: %v", dir, fileUID, fileGID, fi.Mode().Perm(), uid, err)
			return
		}
	} else if !dirWritableBy(fi, fileUID, fileGID, uid, gid) {
		add(name, false, "%s (owner %d:%d, mode %04o) is not writable by uid %d", dir, fileUID, fileGID, fi.Mode().Perm(), uid)
		return
	}
	add(name, true, "%s is a directory owned by uid %d and writable by it", dir, uid)
}

// miseCacheProbe is the writability probe checkMiseCacheDir makes when the
// selftest runs as the user that must write. A var so a test can make the
// probe fail without owning the directory: root ignores the mode bits, so
// as root a read-only directory can't be made to fail the probe for real.
var miseCacheProbe = probeDirWritable

// probeDirWritable creates and removes a file in dir, which is what mise
// does when it writes a cache entry there. The probe is removed even when
// closing it fails, so a check that fails leaves the directory as it found
// it.
func probeDirWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".fugaro-selftest-*")
	if err != nil {
		return err
	}
	name := f.Name()
	return errors.Join(f.Close(), os.Remove(name))
}

// verifyBuild runs `fugaro verify build` from PATH, as the agent would,
// against a scratch state directory holding the workflow's settings.
func verifyBuild(ctx context.Context, s verify.Settings, log io.Writer) error {
	state, err := os.MkdirTemp("", "fugaro-selftest-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(state)
	if err := verify.WriteSettings(state, s); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "fugaro", "verify", "build")
	cmd.Dir = s.RepoDir
	cmd.Env = append(os.Environ(), "FUGARO_STATE_DIR="+state)
	cmd.Stdout, cmd.Stderr = log, log
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("fugaro verify build: %w", err)
	}
	return nil
}

func output(ctx context.Context, name string, args ...string) (string, error) {
	var buf bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	return strings.TrimSpace(buf.String()), err
}
