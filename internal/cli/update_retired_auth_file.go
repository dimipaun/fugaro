package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// update_retired_auth_file.go is issue #5124's own: the retired `agent.auth` a
// repository's file still writes is taken out of the checkout this machine
// holds and reported in one line saying what its value became.
//
// The sentence the lift step (update_lift.go) prints for the key says `fugaro
// update` "migrates this key into them and offers its removal" (config's
// whyRetiredAuth). The migration half is the routing migration's
// (update_routing_migrate.go): it reads the same checkout, takes the value from
// the document's own bytes and writes the project's routing table and pools
// from it. The removal half was missing, so a person edited the file by hand
// and the message promised what the command did not do. This file is the
// removal half, and it is the lift step's rather than the routing migration's
// because it is the lift step that prints the sentence.
//
// # When it removes, and when it only names
//
// The key comes out of the checkout's fugaro.yaml only where this machine holds
// a checkout of the repository (localcfg's remembered checkouts, the read the
// routing migration already makes). The write is a plain edit in a git working
// tree, which the person reviews and commits or does not — never a prompt, and
// never a rewrite of the repository's default branch. The value the key held is
// named in the credential's own terms ("the account ada", "the project's
// Anthropic key"), never as a repository auth mode; an auth no source answers
// keeps the key and gets the delete line instead, so nothing is carried away.
//
// A repository this machine holds no checkout of is one whose file cannot be
// reached: there the line names the file and the key to delete. The read that
// decides it is the lift step's own default-branch read (r.Config), so a
// repository whose default branch no longer writes the key earns no line.
//
// And the key comes out only where its value is already in the routing table,
// because that table is what carries the credential the key named and the
// migration that settles it reads this same checkout: a run whose table does
// not land would drop the value for good. So a first update on an installation
// that has not migrated yet names the key and leaves it, and the update whose
// config carries the table takes it out (removeRetiredAuth has the whole
// argument).
//
// The retired-key note the lift step prints for every other key
// (update_lift.go's nameRepo) stands down wherever this run speaks for
// `agent.auth` itself: the removal's line, the delete line, and the checkout
// the removal already left clean — where the note would promise a removal the
// update no longer has to offer. It names the key only where this run has
// nothing of its own: the key is still in the checkout and the table is not
// settled, so the key stays and the note says so in the branch's own sentence.
//
// # The plan reads, the execution pass writes
//
// The edit is not made by the read that picks the line: the loop's preview pass
// checks every stage read-only (initflow.loop.preview), so removeRetiredAuth
// only decides, and records the checkout in the plan. liftStage.say makes the
// edits when the run executes, before it prints the lines, so the preview pass
// edits nothing and a plan the execution pass reads again — a repository held
// after the preview (UR5) — still finds the key and still names the removal. A
// write that fails leaves the line saying the key is still there rather than
// claiming a removal.
//
// It is an applying update run's alone, and it never loops: a second update
// reads a checkout whose file no longer writes the key, makes no edit, claims
// no removal and prints no note for it.

// retiredAuthKey is the retired `agent.auth` path, spelled once for the two
// places this file and the repository-file offer (update_layer_routing.go) name
// it.
const retiredAuthKey = "agent.auth"

// The step's lines, each a constant because a person reads them and their
// length is pinned (TestMessagesAreLaconic, CLAUDE.md's bound on what a command
// tells someone). None names a repository auth mode: what the value became is
// the sentence's second half, in the credential's own terms.
const (
	// liftAuthRemovedLine is said where the key left the checkout's file: the
	// %s is the credential its value now reaches (repoSourceSentence).
	liftAuthRemovedLine = "removed agent.auth from fugaro.yaml: its runs go out on %s"
	// liftAuthDeleteLine is said where this machine holds no checkout to edit:
	// it names the file and the key to delete.
	liftAuthDeleteLine = "delete agent.auth from fugaro.yaml: a repository has no auth mode any more"
	// liftAuthWriteWarn is said where the checkout's file could not be
	// rewritten: the key is still there and the person deletes it by hand. Its
	// first %s is the credential the removal line names — the migration is done
	// whatever the file says — and the second is the write's own error.
	liftAuthWriteWarn = "agent.auth is still in fugaro.yaml: its runs go out on %s, so delete the key by hand (the write failed: %s)"
)

// liftAuthEdit is one removal a plan read and the execution pass makes: the
// repository it is about, the file to rewrite, the credential the removal line
// names its runs go out on (liftAuthWriteWarn says the same words where the
// write fails), and which of the plan's lines to replace if it does.
type liftAuthEdit struct {
	repo   string
	path   string
	became string
	line   int
}

// rememberedCheckoutDirs is every repository this machine has a checkout of,
// keyed by the identity readCheckoutConfigs keys on, so the two reads pick the
// same directory for one owner/name.
func rememberedCheckoutDirs(lc *localcfg.Config) map[string]string {
	out := map[string]string{}
	if lc == nil {
		return out
	}
	checkouts, err := localcfg.LoadCheckouts(os.Getenv)
	if err != nil {
		return out
	}
	for _, c := range checkouts.ProjectCheckouts(lc.Name) {
		if dir := checkoutPath(c); dir != "" {
			out[localcfg.CheckoutIdentity{Provider: c.Provider, Repo: c.Repo}.Key()] = dir
		}
	}
	return out
}

// removeRetiredAuth reads the retired `agent.auth` one repository's file
// writes: the line says what its value became, the edit is the checkout to
// rewrite, or the delete line is answered where there is no checkout to edit —
// including one this machine remembers but cannot read, which is a file this
// run cannot reach however well it remembers the directory. It writes nothing —
// the edit is liftPlan.applyAuthEdits' (say, when the run executes).
//
// The third answer is whether this run is the one that speaks for `agent.auth`
// in that repository, so the retired-key note stands down: said where there is
// a line of our own, and said where the checkout writes no key either — the
// removal is already there, and this run has nothing to offer. Unsaid only
// where the key is still in the checkout and no line of ours names it, which is
// where the routing table is not settled yet.
//
// The became sentence is repoAuthSources' own answer, the same words the
// routing migration prints for the repository, so the removal and the migration
// cannot name two different credentials for one value. cfg is nil because the
// account a value reaches is read from the installation's config alone
// (infra.WorkflowAccounts keeps lc and the repository), not from the file.
func (p *liftPlan) removeRetiredAuth(r lift.Repo) (string, *liftAuthEdit, bool) {
	dir := ""
	if p.remembered != nil {
		dir = p.remembered[checkoutKeyFor(r.Repo, p.remembered)]
	}
	if dir == "" {
		return unreachableAuthLine(r.Config)
	}
	path := filepath.Join(dir, repoNoticeYAMLFile)
	data, err := readFugaroYAML(path)
	if err != nil {
		// The remembered checkout cannot be read (moved or deleted, a symlink,
		// a file too big): as unreachable as one this machine never held, so
		// the key is named rather than passed over in silence — an applying run
		// is never quieter than `--plan-only`, which opens no checkout.
		return unreachableAuthLine(r.Config)
	}
	auth := config.RetiredAuthOf(data)
	if auth == "" {
		// The checkout writes no key: this machine took it out and the person
		// has not committed it yet, so the removal is already there and this run
		// has nothing more to offer — the retired-key note stands down with it,
		// because it would promise a removal the update no longer has (a second
		// update prints nothing about the key, #5124).
		return "", nil, true
	}
	sources := repoAuthSources(infra.RepoSpec{Name: r.Repo, Provider: r.Provider}, auth, nil, p.lc)
	if len(sources) == 0 {
		return liftAuthDeleteLine, nil, true
	}
	// The key comes out only where its value is already in the routing table:
	// the table is what carries the credential the key named, and the migration
	// that settles it reads this same checkout, in the converge's tail. Take the
	// key out first and a run whose table does not land — a project repository
	// this machine holds no checkout of, a config that does not validate, a
	// failed stage, a lost lease — drops the value for good, and every later run
	// routes that repository as if its calls had never named a credential. So
	// where the table is not settled this run names the key as the retired one
	// it is and takes it out on the update whose config carries the table.
	if p.lc == nil || len(p.lc.ModelRouting) == 0 {
		return "", nil, false
	}
	became := repoSourceSentence(sources)
	return fmt.Sprintf(liftAuthRemovedLine, became), &liftAuthEdit{repo: r.Repo, path: path, became: became}, true
}

// unreachableAuthLine is the line for a repository whose file this run cannot
// open: no checkout is held, or the remembered one cannot be read. The default
// branch's own bytes answer it — a branch that no longer writes the key earns
// nothing, a branch that still writes one gets the delete line — so the same
// bytes decide the same way wherever the file could not be reached.
func unreachableAuthLine(branch []byte) (string, *liftAuthEdit, bool) {
	if config.RetiredAuthOf(branch) == "" {
		return "", nil, false
	}
	return liftAuthDeleteLine, nil, true
}

// applyAuthEdits makes the removals the plan read, once, in the pass that
// executes. A write that fails replaces the line it was read for with the one
// saying the key is still there — naming what its value became all the same,
// because the migration is done whatever the file says — so no line claims a
// removal the run did not make.
func (p *liftPlan) applyAuthEdits() {
	for _, e := range p.authEdits {
		if err := removeRetiredAuthKey(e.path); err != nil {
			p.lines[e.line] = e.repo + ": " + fmt.Sprintf(liftAuthWriteWarn, e.became, oneLineCLI(err.Error()))
		}
	}
}

// removeRetiredAuthKey takes `agent.auth` out of one checkout's file, with the
// block a removal empties (DropEmptyParents): the same edit the repository-file
// offer shows as a diff. A file that no longer writes the key is left alone,
// so a plan read once and applied once cannot fail on its own removal.
func removeRetiredAuthKey(path string) error {
	data, err := readFugaroYAML(path)
	if err != nil {
		return err
	}
	if config.RetiredAuthOf(data) == "" {
		return nil
	}
	next, err := yamledit.RemoveKeyWithOptions(data, []string{"agent", "auth"}, yamledit.RemoveOptions{DropEmptyParents: true})
	if err != nil {
		return err
	}
	return writeFileAtomic(path, next)
}
