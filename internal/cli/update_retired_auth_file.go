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
// It is the update door's alone and a planning run writes nothing; and it never
// loops: a second update reads a checkout whose file no longer writes the key
// and says nothing about it.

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
	// rewritten: the key is still there and the person deletes it by hand.
	liftAuthWriteWarn = "agent.auth is still in fugaro.yaml, so its value had to be read as it was: %s. Delete it by hand"
)

// liftRememberedCheckouts is every repository this machine has a checkout of,
// keyed by the identity readCheckoutConfigs keys on, so the two reads pick the
// same directory for one owner/name.
func liftRememberedCheckouts(lc *localcfg.Config) map[string]string {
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

// removeRetiredAuth is the retired `agent.auth` one repository's file writes:
// the key is taken out of the checkout's file and the line says what its value
// became, or the delete line is answered where there is no checkout to edit.
// p.write is false for a run that plans, which edits no file.
//
// The became sentence is repoAuthSources' own answer, the same words the
// routing migration prints for the repository, so the removal and the migration
// cannot name two different credentials for one value. cfg is nil because the
// account a value reaches is read from the installation's config alone
// (infra.WorkflowAccounts keeps lc and the repository), not from the file.
func (p *liftPlan) removeRetiredAuth(r lift.Repo) (string, bool) {
	dir := ""
	if p.remembered != nil {
		dir = p.remembered[checkoutKeyFor(r.Repo, p.remembered)]
	}
	if dir == "" {
		// No checkout to reach: the default branch's own bytes decide whether
		// the line is owed, so a branch that no longer writes the key earns
		// none.
		if config.RetiredAuthOf(r.Config) == "" {
			return "", false
		}
		return liftAuthDeleteLine, true
	}
	path := filepath.Join(dir, repoNoticeYAMLFile)
	data, err := readFugaroYAML(path)
	if err != nil {
		return "", false
	}
	auth := config.RetiredAuthOf(data)
	if auth == "" {
		return "", false
	}
	sources := repoAuthSources(infra.RepoSpec{Name: r.Repo, Provider: r.Provider}, auth, nil, p.lc)
	if len(sources) == 0 {
		return liftAuthDeleteLine, true
	}
	if !p.write {
		return fmt.Sprintf(liftAuthRemovedLine, repoSourceSentence(sources)), true
	}
	next, err := yamledit.RemoveKeyWithOptions(data, []string{"agent", "auth"}, yamledit.RemoveOptions{DropEmptyParents: true})
	if err != nil {
		return fmt.Sprintf(liftAuthWriteWarn, oneLineCLI(err.Error())), true
	}
	if err := writeFileAtomic(path, next); err != nil {
		return fmt.Sprintf(liftAuthWriteWarn, oneLineCLI(err.Error())), true
	}
	return fmt.Sprintf(liftAuthRemovedLine, repoSourceSentence(sources)), true
}
