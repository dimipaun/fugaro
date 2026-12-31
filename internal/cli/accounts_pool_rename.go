package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is `pool rename` (docs/pool-management, D5128): the published
// policy, the config, the project document and the designations, in that order,
// each skipped where it is already done, so a stopped rename finishes when run
// again.

// poolRenameStopped is a test seam: a stop after the numbered step.
var poolRenameStopped = func(int) error { return nil }

func newAccountsPoolRenameCmd() *cobra.Command {
	var shared bool
	cmd := &cobra.Command{
		Use:   "rename OLD NEW",
		Short: "Rename a pool",
		Long: `Rename pool OLD to NEW. Without --shared the pool is your own, renamed at the
credentials service, and a coding agent's session is refused.

With --shared, rename a pool of this project wherever it stands: the published
policy, this config, the project config and everyone's designation of it, in that
order. Stopped part way, the same command finishes it. It is refused while a live
or paused run may use the pool, while NEW is taken, and in a coding agent's
session.

A config on another machine says OLD until it takes the project config, and a
repository's fugaro.yaml that names OLD is not edited. A contributor withdraws
their token under the old name, and an admin marks the renamed pool again.`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if !shared {
				return personalPoolEdit(cmd, credsvc.PersonalPoolEditRequest{Op: "rename", Pool: args[0], To: args[1]})
			}
			return runAccountsPoolRename(cmd, args[0], args[1])
		},
	}
	cmd.Flags().BoolVar(&shared, "shared", false, "rename a pool of this project's config instead of one of your own")
	return cmd
}

// renameNode is the published policy as the rename read it. db is nil for a
// project with no database, which has no policy, run or designation.
type renameNode struct {
	lc    *localcfg.Config
	db    *rtdb.Client
	etag  string
	raw   json.RawMessage
	node  *projectpolicy.Policy
	creds []config.Credential
}

func readRenameNode(ctx context.Context, lc *localcfg.Config) (renameNode, error) {
	n := renameNode{lc: lc}
	if policyNodeUnreachable(lc) {
		return n, nil
	}
	nlc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return n, unwrittenErr(err)
	}
	if why, err := budgetDBUnadoptedErr(ctx, nlc, infra.NewDB(db, nlc.Name, nlc.GCPProject, ""), "nothing was written", ""); why != "" {
		if unread := budgetDBUnread(err); unread != nil {
			return n, unwrittenErr(unread)
		}
		return n, userErr("nothing was written: %s", why)
	}
	etag, found, raw, err := readPolicyNode(ctx, db, nlc)
	if err != nil {
		return n, unwrittenErr(err)
	}
	node, err := publishedPolicyOf(raw, found)
	if err != nil {
		return n, unwrittenErr(err)
	}
	n.lc, n.db, n.etag, n.raw, n.node, n.creds = nlc, db, etag, raw, node, craftCredentialsOf(node)
	return n, nil
}

// pool is the published pool of this name, in either of the node's two blocks.
func (n renameNode) pool(name string) (config.Pool, bool) {
	if p, ok := craftPoolNamed(n.node, name); ok {
		return p, true
	}
	p := routingPoolNamed(n.node, name)
	return p, p.Name != ""
}

// renamedPolicy is raw with the pool's new name wherever the old one stands.
// The members are edited as the document they are, so nothing else moves.
func renamedPolicy(raw []byte, from, to string) ([]byte, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	out := raw
	for _, key := range []string{"craft_pools", "model_routing", "crafts"} {
		if top[key] == nil {
			continue
		}
		dec := json.NewDecoder(bytes.NewReader(top[key]))
		dec.UseNumber()
		var v any
		if err := dec.Decode(&v); err != nil {
			return nil, err
		}
		changed := false
		set := func(m any, field string) {
			if m, ok := m.(map[string]any); ok && m[field] == from {
				m[field], changed = to, true
			}
		}
		block, _ := v.(map[string]any)
		switch key {
		case "craft_pools":
			list, _ := v.([]any)
			for _, p := range list {
				set(p, "name")
			}
		case "model_routing":
			pools, _ := block["pools"].([]any)
			for _, p := range pools {
				set(p, "name")
			}
			entries, _ := block["entries"].([]any)
			for _, e := range entries {
				em, _ := e.(map[string]any)
				chain, _ := em["chain"].([]any)
				for _, s := range chain {
					if sm, ok := s.(map[string]any); ok && sm["kind"] == string(routing.KindPool) {
						set(sm, "pool")
					}
				}
			}
		case "crafts":
			for _, c := range block {
				set(c, "access")
			}
		}
		if !changed {
			continue
		}
		var err error
		if out, err = patchPolicyJSON(out, key, v); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// renamedConfig is old with the pool's definition, its routes and the crafts'
// accesses renamed.
func renamedConfig(old []byte, lc *localcfg.Config, from, to string) ([]byte, error) {
	next := old
	var err error
	if _, ok := accountsPoolOf(lc, from); ok {
		if next, err = yamledit.RenameSeqItem(next, []string{"pools"}, "name", from, to); err != nil {
			return nil, userErr("pools.%s: %v", pluginwire.Printable(from), err)
		}
	}
	table := slices.Clone(lc.ModelRouting)
	routed := false
	for i, e := range table {
		table[i].Chain = slices.Clone(e.Chain)
		for j, s := range e.Chain {
			if s.Kind == routing.KindPool && s.Pool == from {
				table[i].Chain[j].Pool, routed = to, true
			}
		}
	}
	if routed {
		if next, err = localcfg.SetModelRouting(next, table); err != nil {
			return nil, userErr("model_routing: %v", err)
		}
	}
	for _, craft := range craftsNaming(lc, from) {
		if next, err = yamledit.SetScalar(next, []string{"crafts", craft, "access"}, to); err != nil {
			return nil, userErr("crafts.%s.access: %v", craft, err)
		}
	}
	if next, err = yamledit.RemoveListItemWithOptions(next, []string{"node_removals", "pools"}, to,
		yamledit.RemoveOptions{DropEmptyParents: true}); err != nil {
		return nil, userErr("node_removals.pools: %v", err)
	}
	return next, nil
}

// documentHoldsPool is whether a project document defines the pool.
func documentHoldsPool(doc []byte, name string) bool {
	var d struct {
		Pools []config.Pool `yaml:"pools"`
	}
	_ = yaml.Unmarshal(doc, &d) // merged bytes the dry run already judged
	return slices.ContainsFunc(d.Pools, func(p config.Pool) bool { return p.Name == name })
}

// poolRunsRefusal refuses while a run may still use the pool (D5122).
func poolRunsRefusal(ctx context.Context, db *rtdb.Client, pool string) error {
	live, paused, err := creds.PoolUsers(ctx, db, pool, nil, time.Now())
	if err != nil {
		return userErr("nothing was written: the runs that may use the pool are unreadable: %s", oneLine(err.Error()))
	}
	all := slices.Concat(live, paused)
	if len(all) == 0 {
		return nil
	}
	refs := make([]task.Ref, len(all))
	for i, u := range all {
		refs[i] = task.Ref{Slug: u.Slug, RunID: u.ID}
	}
	shown := task.DisplayRuns(refs)
	list := make([]string, len(all))
	for i, u := range all {
		list[i] = fmt.Sprintf("%s (%s)", shown[refs[i]], pluginwire.Printable(u.Launcher.ID))
		if i >= len(live) {
			list[i] = "paused " + list[i]
		}
	}
	return userErr("nothing was written: pools.%s may be used by %s; rename once they end or their launcher cancels",
		pluginwire.Printable(pool), strings.Join(list, ", "))
}

func runAccountsPoolRename(cmd *cobra.Command, from, to string) error {
	ctx := cmd.Context()
	if marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); marker != "" {
		return userErr("refusing to rename a shared pool in a coding agent's session (%s is set): run it yourself: fugaro accounts pool rename %s %s --shared",
			marker, quoteWord(from), quoteWord(to))
	}
	if from == to {
		return userErr("the two names are the same: nothing was written")
	}
	if err := poolMineRefusal(to); err != nil {
		return err
	}
	if why := config.ValidCredentialRef(to); why != "" {
		return userErr("%s; nothing was written", why)
	}
	lc, sel, err := sharedPoolEdit(cmd, "renaming a model pool")
	if err != nil {
		return err
	}
	pub, err := readRenameNode(ctx, lc)
	if err != nil {
		return err
	}
	filePool, inFile := accountsPoolOf(lc, from)
	_, newInFile := accountsPoolOf(lc, to)
	nodePool, onNode := pub.pool(from)
	newNodePool, newOnNode := pub.pool(to)
	renamedInFile := !inFile && newInFile
	// A rerun of this rename: the steps before it stopped are done (D5128).
	rerun := !onNode && (renamedInFile || newOnNode && inFile && !newInFile && slices.Equal(filePool.Members, newNodePool.Members))
	if !rerun {
		if !inFile && !onNode {
			return userErr("there is no pool %s: nothing was written", pluginwire.Printable(from))
		}
		taken := newInFile || newOnNode
		for _, c := range [][]config.Credential{lc.Credentials, pub.creds} {
			_, ok := config.CredentialNamed(c, to)
			taken = taken || ok
		}
		if !taken && pub.db != nil {
			if taken, err = creds.PersonalPoolNamed(ctx, pub.db, to); err != nil {
				return unwrittenErr(err)
			}
		}
		if taken {
			return userErr("%s is already the name of a pool or a credential: nothing was written", pluginwire.Printable(to))
		}
		if inFile && onNode && !slices.Equal(filePool.Members, nodePool.Members) {
			return userErr("pools.%s has members the published policy does not: run `fugaro update` first; nothing was written", pluginwire.Printable(from))
		}
		if pub.db != nil {
			if err := poolRunsRefusal(ctx, pub.db, from); err != nil {
				return err
			}
		}
	}

	var body []byte
	if onNode {
		if body, err = renamedPolicy(pub.raw, from, to); err != nil {
			return unwrittenErr(err)
		}
		if err := checkPolicyBytes(body); err != nil {
			return err
		}
	}
	key := accountsPoolKey(from, "name")
	row, ok := accountsPoolRow(key)
	if !ok {
		return userErr("%s: this fugaro has no registry row for a pool's name; upgrade it or file a bug", key)
	}
	wo := settingsWriteOptions{}
	target, err := settingsResolveTarget(ctx, row, wo, lc, sel)
	if err != nil {
		return err
	}
	old, err := settingsReadDocument(target)
	if err != nil {
		return err
	}
	// Only a rename this file has not taken yet edits it: after it, an access
	// naming the old name means the credential of that name.
	edit := func(old []byte) ([]byte, error) {
		if !inFile && !onNode {
			return old, nil
		}
		return renamedConfig(old, lc, from, to)
	}
	next, err := edit(old)
	if err != nil {
		return err
	}
	after := lc
	if yamledit.Changed(old, next) {
		if after, err = localcfg.ParseJoined(next); err != nil {
			return userErr("the local config this would write does not read back: %v", err)
		}
		after.FillLike(lc)
		if err := settingsLayerGate(cmd, target, wo, key, "", old, next); err != nil {
			return err
		}
	}
	doc, err := publishProjectConfig(ctx, after, projectPublishOptions{DryRun: true})
	switch {
	case err != nil:
		return unwrittenErr(err)
	case doc.Refused != nil:
		return unwrittenErr(doc.Refused)
	case doc.Conflict != nil:
		return userErr("nothing was written: %v, with fugaro update", doc.Conflict)
	case lc.ProjectConfigGeneration == "" && documentHoldsPool(doc.Merged, from):
		// With no base the published keys win, so the old pool would come back.
		return userErr("nothing was written: the published project config would bring pool %s back: run `fugaro config pull` first", pluginwire.Printable(from))
	}

	out := cmd.OutOrStdout()
	current := lc.PolicyGeneration == "" || lc.PolicyGeneration == pub.etag
	generation := ""
	// A rerun after a stop between the policy write and the file write (#6970):
	// the node still as this rename wrote it means nobody changed it since.
	pending := target.path + ".rename-pending"
	mark := fmt.Sprintf("%q %q\n", from, to)
	if !onNode {
		saved, _ := os.ReadFile(pending)
		if written, mine := bytes.CutPrefix(saved, []byte(mark)); mine && sameNode(written, pub.raw) {
			generation = pub.etag
		}
	}
	if onNode {
		// A file that records no generation would not stop another publish
		// from adding the old name back, so it records the one it was read at.
		if lc.PolicyGeneration == "" {
			if err := policyGenerationRecord(out, target.path, lc, pub.etag); err != nil {
				return err
			}
			if old, err = settingsReadDocument(target); err != nil {
				return err
			}
			if next, err = edit(old); err != nil {
				return err
			}
		}
		if current {
			if err := os.WriteFile(pending, append([]byte(mark), body...), 0o600); err != nil {
				return userErr("nothing was renamed: %v", err)
			}
		}
		err := pub.db.PutIfMatch(ctx, projectpolicy.PathShared(), pub.etag, json.RawMessage(body))
		if errors.Is(err, rtdb.ErrPrecondition) {
			return userErr("the published policy changed meanwhile: no pool was renamed; run this again")
		}
		if err != nil {
			return dbErr(pub.lc, err, true)
		}
		fmt.Fprintf(out, "published policy: pool %s is now %s\n", pluginwire.Printable(from), pluginwire.Printable(to))
		etag, _, raw, err := readPolicyNode(ctx, pub.db, pub.lc)
		if err != nil {
			return fmt.Errorf("the published policy was renamed; run the same command again: %w", err)
		}
		if current && sameNode(raw, body) {
			generation = etag
		}
		if err := poolRenameStopped(1); err != nil {
			return err
		}
	}
	if generation != "" {
		if next, err = yamledit.SetScalar(next, []string{"policy_generation"}, generation); err != nil {
			return userErr("policy_generation: %v", err)
		}
	}
	wrote := yamledit.Changed(old, next)
	if wrote {
		if err := applySettingsEdit(cmd, lc, settingsEdit{
			Path: target.path, Kind: target.kind, Old: old, New: next,
			What:    fmt.Sprintf("rename pools.%s to %s", pluginwire.Printable(from), pluginwire.Printable(to)),
			Command: "fugaro accounts pool rename " + quoteWord(from) + " " + quoteWord(to) + " --shared",
		}); err != nil {
			return err
		}
	}
	if generation != "" {
		_ = os.Remove(pending) // only its own rename's: another's is still owed
	}
	if err := poolRenameStopped(2); err != nil {
		return err
	}
	// Read again, so the document is published from the file as it now is.
	_, fresh, err := settingsSelection()
	if err != nil {
		return err
	}
	published, err := publishProjectConfig(ctx, fresh, projectPublishOptions{
		Warn: func(m string) { fmt.Fprintln(cmd.ErrOrStderr(), "warning: "+m) }, Out: out,
	})
	if err != nil {
		return fmt.Errorf("the pool was renamed, but the project config was not published; run the same command again: %w", err)
	}
	if err := poolRenameStopped(3); err != nil {
		return err
	}
	moved, kept := 0, 0
	if pub.db != nil {
		// A designation of the old name may mean a person's own pool where the
		// policy never held it, or once this file was already renamed.
		held := onNode || rerun && newOnNode
		if moved, kept, err = creds.RenameDesignations(ctx, pub.db, lc.Name, from, to, !held || renamedInFile); err != nil {
			return fmt.Errorf("the pool was renamed, but not every designation moved; run the same command again: %w", err)
		}
	}
	if rerun && !wrote && !published.Written && moved == 0 {
		return userErr("there is no pool %s: nothing to rename", pluginwire.Printable(from))
	}
	name := pluginwire.Printable(from)
	fmt.Fprintf(out, "pool %s is now %s; designations moved: %d\n", name, pluginwire.Printable(to), moved)
	if kept > 0 {
		fmt.Fprintf(out, "designations left on %s, whose people have their own pool %s: %d\n", name, name, kept)
	}
	fmt.Fprintf(out, "another machine's config says %s until `fugaro config pull` there\n", name)
	fmt.Fprintf(out, "a fugaro.yaml whose craft access names %s is not edited: change it there\n", name)
	return nil
}
