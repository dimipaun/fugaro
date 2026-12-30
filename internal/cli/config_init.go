package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/updatecheck"
	"github.com/dimipaun/fugaro/internal/versionstamp"
)

// minimalFugaroYAML is the minimal fugaro.yaml of a repository of project
// whose installation is in GCP project gcp (decision L12): base_branch
// only when it is not main, template only when named. version is the file's
// version, from starterFugaroYAMLVersion: 1 for a repository whose
// installation is behind this release, 2 once it is at it (D3953).
func minimalFugaroYAML(project, gcp, template, baseBranch string, version int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "version: %d\nproject: %s\ngcp_project: %s\n", version, project, gcp)
	if baseBranch != "" && baseBranch != "main" {
		fmt.Fprintf(&b, "git:\n  base_branch: %s\n", baseBranch)
	}
	if template != "" {
		fmt.Fprintf(&b, "template: %s\n", template)
	}
	return b.String()
}

// starterFugaroYAMLVersion is the version `config init` and the enroll
// starter write: version 2 once the project's required-CLI stamp is at or
// above this release, version 1 until then (D3953).
//
// A version-2 file is refused by an installation whose credentials service
// still runs an older release (F2), so the list form may only be written
// once `fugaro update` of this release has moved the stamp: the stamp is the
// one signal that the installation's own readers are new enough. A dev build
// names no release to compare with, a project with no database carries no
// stamp, and a read that does not answer all leave it at version 1 — the
// shape every installation reads today.
func starterFugaroYAMLVersion(ctx context.Context, lc *localcfg.Config) int {
	ver := releaseVersion()
	if ver == "" || lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return 1
	}
	res, err := newStampSource(versionstamp.Options{Open: stampOpen, Getenv: os.Getenv}).Required(ctx, versionstamp.Query{
		URL:    lc.Budget.RTDBURL,
		NoAuth: lc.Endpoints.NoAuth,
	})
	if err != nil || !res.Found || !updatecheck.AtOrBelow(ver, res.Stamp.Min) {
		return 1
	}
	return config.CurrentVersion
}

// compareExistingMinimalFile is config init's idempotent-or-refuse rule
// (design §12: "exits 0 when the file already says exactly that"): path
// absent means proceed: stop is false. Anything else means RunE should
// return right away, with err (nil for the idempotent case).
//
// texts are the files this command may call its own: the one it is about to
// write, and — before that write, where the check runs — the same file at the
// other version a run of a binary on the far side of the installation's update
// wrote (D3953). A rerun then stays the idempotent no-op design §12 asks for,
// instead of refusing a file that is exactly what this command wrote itself.
func compareExistingMinimalFile(w io.Writer, path string, texts ...string) (stop bool, err error) {
	switch old, rerr := os.ReadFile(path); {
	case rerr == nil && slices.Contains(texts, string(old)):
		fmt.Fprintf(w, "%s is already this minimal file; nothing written\n", path)
		return true, nil
	case rerr == nil:
		return true, userErr("%s exists; fugaro config init never overwrites it (delete it first, or edit it by hand)", path)
	case !errors.Is(rerr, fs.ErrNotExist):
		return true, userErr("%v", rerr)
	default:
		return false, nil
	}
}

// writeMinimalFugaroYAML creates path with text, refusing to replace
// anything already there or to follow a symlink into writing somewhere
// else (O_EXCL, and O_NOFOLLOW where the platform has it —
// openfile_other.go says what that half loses): a plain
// os.ReadFile-then-os.WriteFile leaves a window, between the existence check
// and the write, where another process (or a symlink an attacker's checkout
// planted at this path) could change what the write actually touches.
// ErrExist here means something appeared in that window. A var so a test can
// make the race happen deterministically, by writing path itself just before
// calling through to the real implementation.
//
// The Lstat is the platform-independent half of that refusal, and it is what
// covers the case where there is no O_NOFOLLOW: a symlink already at path is
// refused here on every platform, where the flag is what refuses one that
// appeared a moment later (openfile_other.go says what that half loses). It is
// a separate call from the create and therefore racy in that same window, so
// it does not replace the flag — it is the part of the refusal that survives
// where the flag does not exist.
var writeMinimalFugaroYAML = func(path, text string) error {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symlink; refusing to write through it", path)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|oNoFollow, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write([]byte(text)); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func newConfigInitCmd() *cobra.Command {
	var (
		o                    cloudOptions
		template, baseBranch string
	)
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write the minimal fugaro.yaml of a repository whose project publishes a repo settings",
		Long: "Write the minimal fugaro.yaml (version, project, gcp_project) into this checkout, for a project that\n" +
			"publishes a repo settings. It asks nothing and takes no flag for the write: the file it writes is a\n" +
			"repository file, reviewed and committed like any other. It never overwrites a fugaro.yaml, and writes\n" +
			"nothing that does not resolve against the repo settings. Unlike fugaro config publish, it never refuses\n" +
			"in a coding-agent session: it writes a repository file, which still goes through a reviewed pull\n" +
			"request, not a published, trusted object.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if template != "" && !config.ProjectNameRE.MatchString(template) {
				return userErr("--template %q is not a template name", template)
			}
			if baseBranch != "" && !config.ValidBranchName(baseBranch) {
				return userErr("--base-branch %q is not a plain git branch name", baseBranch)
			}
			root, err := gitRead(ctx, ".", "rev-parse", "--show-toplevel")
			if err != nil {
				return userErr("not inside a git checkout; run this from the repository")
			}
			_, lc, err := selectProject(ctx, o)
			if err != nil {
				return err
			}
			path := filepath.Join(root, "fugaro.yaml")
			// The idempotent-or-refuse check runs before anything
			// networked: a rerun of the same command is idempotent (exit
			// 0) even when the bucket the layer check below needs is
			// unreachable, or the published layer has since changed,
			// design §12's point of a script running this unattended
			// across many repositories. That is why it is handed both
			// versions of the file rather than the one the stamp picks:
			// the stamp read is networked, and a repository initialized
			// before the installation's update holds the other version.
			if stop, err := compareExistingMinimalFile(cmd.OutOrStdout(), path,
				minimalFugaroYAML(lc.Name, lc.GCPProject, template, baseBranch, 1),
				minimalFugaroYAML(lc.Name, lc.GCPProject, template, baseBranch, config.CurrentVersion),
			); stop {
				return err
			}
			text := minimalFugaroYAML(lc.Name, lc.GCPProject, template, baseBranch, starterFugaroYAMLVersion(ctx, lc))
			rf, err := resolveFugaroYAML(ctx, []byte(text), lc, layerOptions{})
			if err != nil {
				return err
			}
			if rf.Layer.Layer == nil {
				return userErr("project %s publishes no repo settings, so a minimal fugaro.yaml would not resolve; write a full one with /fugaro:setup", lc.Name)
			}
			if len(rf.Problems) > 0 {
				return userErr("the minimal fugaro.yaml would not resolve against project %s's layer: %s", lc.Name, pluginwire.Printable(layerProblemsText(rf.Problems)))
			}
			// rf.Cfg is non-nil whenever rf.Problems is empty
			// (config.Resolve never returns both); the switch below
			// still checks every field it reads matches what
			// minimalFugaroYAML actually asked for, not just that
			// something resolved: a disagreement here would mean
			// minimalFugaroYAML and config.Resolve mean different
			// things by the same text, and the write must never go
			// ahead on that silently.
			wantBranch := baseBranch
			if wantBranch == "" {
				wantBranch = "main"
			}
			switch {
			case rf.Cfg.Project != lc.Name:
				return userErr("internal error: the minimal fugaro.yaml resolved to project %q, not %q", pluginwire.Printable(rf.Cfg.Project), lc.Name)
			case rf.Cfg.GCPProject != lc.GCPProject:
				return userErr("internal error: the minimal fugaro.yaml resolved to gcp_project %q, not %q", pluginwire.Printable(rf.Cfg.GCPProject), lc.GCPProject)
			case rf.Cfg.Git.BaseBranch != wantBranch:
				return userErr("internal error: the minimal fugaro.yaml resolved to base branch %q, not %q", pluginwire.Printable(rf.Cfg.Git.BaseBranch), wantBranch)
			case template != "" && rf.Cfg.Workflows[config.ImplicitWorkflow].Template != template:
				return userErr("internal error: the minimal fugaro.yaml resolved to template %q, not %q", pluginwire.Printable(rf.Cfg.Workflows[config.ImplicitWorkflow].Template), template)
			}
			switch err := writeMinimalFugaroYAML(path, text); {
			case err == nil:
			case errors.Is(err, fs.ErrExist):
				// A TOCTOU race: something created path between the
				// check above and this write. Re-apply the same
				// idempotent-or-refuse rule instead of either
				// overwriting it or reporting a raw "file exists".
				if stop, err := compareExistingMinimalFile(cmd.OutOrStdout(), path, text); stop {
					return err
				}
				return userErr("%s appeared and then disappeared while being written; try again", path)
			default:
				return userErr("%v", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote %s: workflow %s from template %s (resolved sha256 %s)\n", path, config.ImplicitWorkflow, rf.Cfg.Workflows[config.ImplicitWorkflow].Template, rf.Res.ConfigSHA256[:12])
			return nil
		},
	}
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		if err.Error() == "unknown flag: --profile" {
			return userErr("--profile is now --template: pass --template <name>")
		}
		return err
	})
	cmd.Flags().StringVar(&template, "template", "", "the repo settings' template to use (default: its default_template)")
	cmd.Flags().StringVar(&baseBranch, "base-branch", "", "the repository's base branch, when it is not main")
	addCloudFlags(cmd, &o)
	return cmd
}
