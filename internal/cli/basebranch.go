package cli

import (
	"context"
	"path/filepath"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// launchBaseBranch is the base branch a new run is cut from, and the source
// that named it, through config.EffectiveBaseBranch — the one function every
// layer resolves through: the working directory's checkout of repo when its
// fugaro.yaml writes git.base_branch, else the local config's
// repos.<r>.base_branch, else the project's base_branch, else main.
//
// The project's is the installation config's own top-level base_branch, else
// the one the published policy node carries (projectBaseBranch below).
func launchBaseBranch(ctx context.Context, env *cloudEnv, repo string) (branch, source string) {
	file, fileSets := checkoutBaseBranch(ctx, repo)
	repoBranch := ""
	if r, ok := env.localRepo(repo); ok {
		repoBranch = env.lc.OwnBaseBranch(r)
	}
	needed := !(fileSets && file != "") && repoBranch == ""
	return config.EffectiveBaseBranch(file, fileSets, repoBranch, env.projectBaseBranch(ctx, needed))
}

// originCheckBase is the branch update's origin fugaro.yaml check fetches: the
// one runs read the file from, so the layers below the file count.
func originCheckBase(ctx context.Context, lc *localcfg.Config, repo string, rf resolvedFile) string {
	localBase := ""
	if lr, ok := lc.RepoFor(repo); ok {
		localBase = lc.OwnBaseBranch(lr)
	}
	b, _ := config.EffectiveBaseBranch(rf.Cfg.Git.BaseBranch, *fileSetsBaseBranch(rf), localBase,
		(&cloudEnv{lc: lc}).projectBaseBranch(ctx, localBase == ""))
	return b
}

// checkoutBaseBranch is layer 1: the base branch the working directory's
// checkout of repo names, and whether its fugaro.yaml writes git.base_branch
// at all. The flag is the file's own text (config.SetsGitBaseBranch), never
// the resolved value: Resolve fills the default in, so a resolved config
// cannot tell a file that writes main from one that writes nothing, and the
// layers below must not be consulted for a file that chose main itself.
//
// The file is read from the working tree, as the launcher has always read it
// for this decision: a launch with no --ref is resolving the ref from that
// same checkout, so there is no ref to read it at yet.
func checkoutBaseBranch(ctx context.Context, repo string) (branch string, fileSets bool) {
	root := checkoutRoot(ctx, repo)
	if root == "" {
		return "", false
	}
	data, err := readFugaroYAML(filepath.Join(root, "fugaro.yaml"))
	if err != nil || !config.SetsGitBaseBranch(data) {
		return "", false
	}
	if c := checkoutConfig(ctx, repo); c != nil {
		return c.Git.BaseBranch, true
	}
	return "", false
}

// projectBaseBranch is layer 3: the installation config's top-level
// base_branch, else the published policy node's. needed says the two layers
// above answered nothing, and the policy is read only then: a launch whose
// base the checkout's file or the repository's local entry already named must
// not pay for a database read, and — more to the point — must not be affected
// by one.
//
// A read that fails or finds no node answers "" and is not reported here: the
// project default is not worth failing a launch over, and the launch's own
// policy gate (launchPolicyGates) makes the same read with policyReadErr's
// wording when the node is one a launch has to satisfy. A node too old to
// carry the key is not an error either: BaseBranch is simply empty, which is
// what every node published before this release says.
func (e *cloudEnv) projectBaseBranch(ctx context.Context, needed bool) string {
	b, _ := e.projectBaseBranchErr(ctx, needed)
	return b
}

// projectBaseBranchErr is projectBaseBranch with the read's own failure still
// on it, for the caller whose answer may not have an unresolved value folded
// into the default: `accounts rm`'s referrer check judges a repository at the
// base branch a launch of it resolves (accountsRmRefs), and a base read that
// failed there would point the check at main while every run of the repository
// is cut from the branch the policy node names — a repository naming the
// account at that branch scored clean, and a session admitted to a one-way
// delete. The launcher keeps the swallow above because its own answer is a ref
// a run is written with; this one is a verdict about a file.
func (e *cloudEnv) projectBaseBranchErr(ctx context.Context, needed bool) (string, error) {
	if e.lc.BaseBranch != "" || !needed {
		return e.lc.BaseBranch, nil
	}
	p, found, err := e.policy.read(ctx, e.lc)
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	return p.BaseBranch, nil
}

// layersBaseBranch is the base branch the two layers below the file name: the
// local config's repos.<r>.base_branch, else the project's base_branch, else
// main. It is what a launch with an explicit --ref resolves, the file that
// decides a base there being the one at that ref (fileSets false: no file of
// this checkout's is the judge).
func (e *cloudEnv) layersBaseBranch(ctx context.Context, repo string) string {
	b, _ := e.layersBaseBranchErr(ctx, repo)
	return b
}

// layersBaseBranchErr is layersBaseBranch with the project layer's read failure
// on the error instead of folded into the default, for the caller that has to
// score a base it could not read as unresolved rather than as main — the
// referrer check of `accounts rm` (projectBaseBranchErr says why). The two
// layers above the project one are local and cannot fail; only the policy node
// read can.
func (e *cloudEnv) layersBaseBranchErr(ctx context.Context, repo string) (string, error) {
	repoBranch := ""
	if r, ok := e.localRepo(repo); ok {
		repoBranch = e.lc.OwnBaseBranch(r)
	}
	project, err := e.projectBaseBranchErr(ctx, repoBranch == "")
	if err != nil {
		return "", err
	}
	b, _ := config.EffectiveBaseBranch("", false, repoBranch, project)
	return b, nil
}

// baseBranchFugaroYAML reports whether the base branch a per-repository image
// build clones holds a fugaro.yaml, and whether this checkout can answer at
// all. The build reads the file from the branch it clones — its render step
// has no working tree of the repository to fall back on, and neither has any
// run of the repository's jobs — so a fugaro.yaml that exists only in the
// checkout fails the build after it was billed. ok is false when the checkout
// holds no remote-tracking ref of the branch (nothing fetched, or a branch it
// never saw): then there is no answer here to refuse on, and the build goes
// ahead and finds the file, or fails with the build's own words. A
// remote-tracking ref that is merely stale reads as "no file", which is the
// same assumption the repository stage's own read of the branch makes
// (resolveRepoTarget), and the refusal names the base branch so the user can
// check it. No fetch is attempted here: this check is local by design.
func baseBranchFugaroYAML(ctx context.Context, root, base string) (has, ok bool) {
	if root == "" || base == "" {
		return false, false
	}
	ref := "refs/remotes/origin/" + base
	if _, err := gitRead(ctx, root, "rev-parse", "--verify", "--quiet", ref+"^{commit}"); err != nil {
		return false, false
	}
	_, err := gitRead(ctx, root, "cat-file", "-s", ref+":fugaro.yaml")
	return err == nil, true
}

// fileSetsBaseBranch is whether a resolved file writes git.base_branch
// itself: the question config.EffectiveBaseBranch's fileSets argument asks,
// and the one infra.Inputs carries for the same reason (its doc comment has
// why a resolved config cannot answer it).
func fileSetsBaseBranch(rf resolvedFile) *bool {
	sets := rf.Res != nil && rf.Res.SourceOf("git.base_branch") == config.SourceRepo
	return &sets
}

// specBaseBranch is the task field a launch writes for base: nothing when the
// winning layer is the default (main), which is what every launch carried
// before the field existed. A value of main is dropped rather than written:
// the runner resolves main anyway, and the field is what a runner older than
// baseBranchSince refuses the whole task over (task.Parse decodes with
// DisallowUnknownFields), so a launch that changes nothing must write nothing.
func specBaseBranch(base string) string {
	if base == config.DefaultBaseBranch {
		return ""
	}
	return base
}

// resolvedBaseBranch is specBaseBranch for a base branch the layers resolved,
// with one more case dropped: the checkout's own fugaro.yaml naming it. The
// runner reads that file at the ref it checks out, so the field would only be
// a second copy of a value the file already carries — and a copy is what a
// runner older than baseBranchSince refuses the whole task over.
func resolvedBaseBranch(base, source string) string {
	if source == config.BaseBranchSourceFile {
		return ""
	}
	return specBaseBranch(base)
}
