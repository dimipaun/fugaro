package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/catalog"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The published policy node an older Fugaro wrote, carried over to the version
// this one reads, IN PLACE: the policy stage of `fugaro update`'s converge, and
// the one door into the two functions below since U4 of
// docs/plugin-user-scope/implementation-plan.md retired the second command. The
// diff a check shows and the write an apply makes are those functions', so the
// two cannot drift.
//
// It exists for the owner's rule of 2026-10-30 — `fugaro update` is the whole
// upgrade, and it works perfectly. Before this, a bump of projectpolicy.Version
// (0.14.0 raised it to 4) left every installation holding an older node with
// one way forward, 'fugaro project policy publish --delete' and a fresh
// publish: a deletion, and one that loses every field the owner had edited into
// the node by hand (allow_repos, clone_urls, routing, job shapes, accounts,
// blocks no release models). The migration moves the node instead
// (projectpolicy.Migrate) and adds what the version this Fugaro writes needs
// and the node alone cannot state: the bitbucket_token block and
// bitbucket_api_roots, derived from the project's own local config with the
// publisher's own functions.
//
// The write is a writer's write, so it holds the writer's posture (P8): a node
// carrying keys this Fugaro does not know is refused rather than rewritten, and
// the refusal names the count and never a value. Migrate preserves those keys —
// its Change.Kept is read off the node for exactly that reason — so the refusal
// is this stage's decision and not the migration's: a node whose unknown blocks
// only a newer Fugaro can read is that Fugaro's to migrate.

// policyMigration is one read of the published node and the node it would be
// written as: the plan the operator is shown, and the write itself. Everything
// the write needs is read once, here, because the ETag the write is conditional
// on is the ETag of the node the operator read the diff against — a second read
// between the confirmation and the write would make the confirmed diff and the
// written document two different things.
type policyMigration struct {
	lc      *localcfg.Config
	db      *rtdb.Client
	etag    string // the published node's ETag, as read; the write is conditional on it
	from    int
	moved   []byte // the node as it will be written: Migrate's output, plus what was derived
	changes []projectpolicy.Change
	derived []string // the top-level members derived from the local config, sorted

	// logTo is set when this run publishes after a config command: the diff and
	// the notes go there instead of the screen, a widening's excepted (show).
	logTo io.Writer

	// identities is what the creds state store holds for the project's typed
	// Bitbucket tokens, keyed by each token's document key (R12). It is read
	// once, from the same database this plan's node came from, because three
	// readers of one plan need it — the migration's derived members, the drift
	// comparison and the write's own verification — and a second read of a
	// store the plan already had in hand would be a second state.
	identities map[string]string

	// node is the node as it stands: the migrated document when there is a
	// migration, the published one otherwise. It is what the publish and the
	// re-seed read, so both work on the document the operator's diff showed.
	node *projectpolicy.Policy
	// drift is what the local config states and the node does not carry: the
	// publish's reason to exist, and what the re-seed writes back.
	drift []policyDrift
	// generations is set when the published node has moved past the one this
	// machine's config was written from (D854): the publish is refused, and the
	// stage offers to re-seed instead of writing.
	generations *policyGenerationState
	// pub is the node the local config states, when the published one does not
	// carry it. It is built on top of the migrated node when there is one, so
	// the one write of this run carries both.
	pub *policyPublish
	// path is the local config file this machine's policy keys live in: where
	// the published generation is recorded and where a re-seed writes. It is
	// empty when the run holds no such file, and the publish half then writes
	// nothing rather than recording a baseline in a file it was not built from.
	path string
	// record is the generation this run records in this machine's file when it
	// writes no node at all: the file and the node agree, and the generation the
	// file records as the one its policy keys were written from is not the node's
	// own. It is empty whenever the run writes the node — the record then follows
	// that write (recordGeneration) — and when the file is not this installation's
	// to write (path empty) or already records the node's generation.
	record string
	// recorded is what this machine's file recorded as the generation its policy
	// keys were written from when this plan was read: the value `record` is
	// compared against and the one the check line names. It is read here rather
	// than off the config later, because the plan is one read of one state — a
	// re-seed rewrites the file's policy keys under the same config struct, and
	// a plan that read them again afterwards would be comparing two states.
	recorded string

	// next is this machine's local config as this run writes it (U1b, R14): a
	// copy whose legacy image_map the migration has turned into repo_images,
	// set only when the map the project serves is still the old member. It is
	// what the publisher's own member comes from and what the file is rewritten
	// from, with userSave's backup, once the node's write has landed. It is nil
	// for every other run, which leaves the file exactly as it is.
	next *localcfg.Config
	// dropped is the one line per name the map's migration dropped (R1): a name
	// no enrolled repository has reaches no job before the migration either, so
	// nothing is lost by leaving it out. It is printed with the diff, so a
	// person reads what the write drops before confirming it.
	dropped []string
	// migratedMap is whether this run's file states the map in the new member
	// because of the migration (U1b, R14), rather than because the operator wrote
	// it there: its drift row is then this run's own upgrade of the member and
	// not a difference between the file and the node, which is what the
	// generation refusal has to read (migratesTheNodesOwnMap) and what a re-seed
	// has no value of the node's to write for (reseedDrift).
	migratedMap bool
	// poolsGiven is the 0.42.2 pools of one this run gives the project
	// principal (givePoolsOfOneTheProject): the publish carries them, and the
	// file is written after the node's write (writeLocalPoolPrincipals).
	poolsGiven []string

	// importCloneURLs is the published node's clone_urls block, when this
	// machine's file states none of its own and there is a file to write it
	// into (D842, D844). It is nil in the common case: an installation whose
	// file already states the block, and one whose node carries none — the
	// case D843 words, where no default is seeded into a file nobody wrote.
	// A plan that holds it writes the file and not the node, which is why it
	// is read here beside the plan rather than discovered at the write.
	importCloneURLs map[string]string

	// firstPublish is whether the write this plan holds is the project's FIRST
	// published node: nothing is at the path today, so the write creates it
	// rather than replacing one. The distinction is not decoration — every other
	// sentence of this stage is worded for a node that is already there ("this
	// rewrites the published policy node in place", the diff against it, the
	// generation the file was written from) — and the publish that admits no
	// repository is confirmed differently when it is the first (#1674).
	firstPublish bool

	// derivedWarns is the accounts derivation's own warnings, from the members
	// this run patches into the node before it migrates it (withDerivedMembers):
	// a workspace pattern whose owner the node's allow_repos does not qualify is
	// left out of the derived block, and the operator reads why rather than
	// finding an account silently narrower. It is printed beside the publish's
	// own warnings (m.pub.warns), deduplicated, so the two halves of one write
	// cannot say the same thing twice.
	derivedWarns []string
	// enginesDropped is the engines this write takes off the node for
	// engines_removed.
	enginesDropped []string
	// removalLines is engineRemovalLines for this write, for the screen.
	removalLines []string

	// tookEngines is the engines this file states that the plan left as the
	// node holds them (D5158); replacesEngines is whether it puts one of the
	// file's over the node's instead.
	tookEngines     config.Engines
	replacesEngines bool
	// take writes tookEngines into the file. The confirmation calls it once
	// nothing can cut the plan any more: a file taken under a plan that is
	// then cut records no generation, and is taken again over a later edit.
	take func() error
	// grades is what the retired grades' migration found (update_grades_migrate.go).
	grades *gradeMigration
	// gradeEngines is the engines catalog the publish writes: the file's own
	// plus the engines this run's grade migration adds. It is never part of
	// the drift or the generation check — those are about the file's values,
	// and the added engines are this run's migration of the node's own member.
	gradeEngines config.Engines

	// raw is the published node as read, before anything is derived into it:
	// what withoutEdit migrates for a caller the access gate refuses.
	raw []byte
	// before is what the config a command wrote over would have published, set
	// only where that command may publish its own edit: no terminal and no
	// agent session (#5928).
	before, after []byte
	named         bool
	pool          []*namedPool
	// waits is set where a held pool left this run nothing of the file's to
	// publish.
	waits bool
	// idle is set where the run has nothing to write. Only a waiting publish
	// returns such a plan, for the stage to retry on the merged engines.
	idle bool
	// behind is set where this file is older than the node (D854).
	behind bool
	// stale is set where the file is behind the node and a held pool hid what
	// differs: no generation is recorded, or the next publish would put the
	// file over another admin's change.
	stale bool
	// partial is set where the write was narrowed to that edit, so the node
	// does not state all the config does.
	partial bool
	// wroteOver is the bytes this machine's config held before the write whose
	// steps this run answers (initOptions.wroteOver: the after-write hook's own
	// record and a management command's chain). It is what ownReseedEdit reads to
	// keep that write's change when a re-seed replaces a member's whole block,
	// and nil for every run that is not such a write's own.
	wroteOver []byte
	// keptOwnEdit is set where the re-seed kept that write's change, so the file
	// still states a value the node does not: the member the command wrote is not
	// live, the step stays owed (D1575), and the command ends on the sentence
	// that says so instead of claiming the node carries the change.
	keptOwnEdit bool
	// refused is the access gate's cause when this run was cut to withoutEdit.
	refused string
	// detail takes the generation record's line in an update, whose screen keeps
	// one line per step; nil is the command's stdout.
	detail io.Writer
}

// policyNodeUnreachable is whether this project has no published policy node to
// read at all. The node lives in the project's Realtime Database, so a config
// that names no budget backend has none — not a failure of this stage but the
// absence of the thing it migrates, which is why it is a skip and not an error
// (a config written before the budget backend, or one whose operator never
// configured it, is a state `fugaro update` must not stop on).
func policyNodeUnreachable(lc *localcfg.Config) bool {
	return lc.Budget == nil || lc.Budget.RTDBURL == ""
}

// policyMigrationNotOurs is the answer policyMigrationFor gives for a database
// the shared ownership predicate refuses (budgetDBUnadopted): there is nothing
// to migrate HERE, and the callers turn it into the skip their own vocabulary
// has — a skipped stage rather than a refusal — rather than into an error,
// because the rest of the run has
// nothing to do with that database, exactly as the rules stage's skip is not a
// refusal.
//
// It is a type and not a plain error so a caller cannot mistake it for a failed
// read of the node, which is the run's error: this is a state the operator
// resolves with the sentence the refusal carries — Check's own words, or the
// command the config's half names.
//
// unread is set where the predicate had no answer because the database could not
// be read. The stage skips on that too, since the run has other work; a caller
// about to delete something may not take it for "not ours".
type policyMigrationNotOurs struct {
	reason string
	unread error
}

func (e *policyMigrationNotOurs) Error() string { return e.reason }

// policyMigrationFor reads the published node and works out what it would be
// written as. published is whether a node is there at all — a project with a
// budget backend and no published policy is a state of its own, and one the
// delete and show paths already word ("runs fall back to the ceiling their
// job's environment carries"), not the same thing as a node already at this
// version. The migration is nil when there is nothing to migrate.
//
// It is a writer, so it holds a writer's gate (budgetDBUnadopted), and it holds
// it HERE, before the node is read: this is the second stage that writes into
// the budget database, and the rules stage being skipped over a database the
// installation never adopted does not stop this one from migrating the node in
// it — the read, the ETag and the write all land in that same database, and
// this stage reaches this function whatever the stage in front of it answered.
//
// That gate is the rules stage's own, the same function and not a second one
// worded alike (the second review's finding: the two drifted, and a database the
// rules stage skipped came out writable for this stage). It is asked of every
// shape — no Firebase project recorded, the installation's own project with a
// URL pointing at the database beside it, a project other than the
// installation's own — so the two stages answer the same question the same way
// by construction, and the ordinary installation (budget.firebase_project equal
// to gcp_project, its own database and its own mark) asks a read it already had
// to make anyway.
func policyMigrationFor(ctx context.Context, lc *localcfg.Config) (m *policyMigration, published bool, err error) {
	return policyMigrationForIn(ctx, lc, policyConfigPath(lc), nil, nil, false)
}

// policyMigrationForIn is policyMigrationFor with the local config file named by
// the caller that holds it: `fugaro update`'s stage knows the exact file the run
// selected, and the path this package derives from the project alone could name
// another file that holds the same project (the one a --config run did not
// read). The publish records the generation it wrote in that file (D854) and the
// re-seed writes it, so the file has to be the one the plan was built from.
//
// held is the set of repositories the run holds (D3644 as amended): this stage
// publishes for every other repository and leaves a held one's entry exactly as
// the node carries it (O4).
//
// say takes the line of each pool left off the node when the run builds no
// publish, whose diff would carry it; nil drops them.
func policyMigrationForIn(ctx context.Context, lc *localcfg.Config, configPath string, held []string, projects *bbProjects, keepNodeEngines bool, say ...func(string)) (m *policyMigration, published bool, err error) {
	decideEffortHold(ctx, lc)
	decideEmptyPoolHold(ctx, lc)
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, false, err
	}
	if why, err := budgetDBUnadoptedErr(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "this stage migrates no policy there", selfCommand()+" update"); why != "" {
		return nil, false, &policyMigrationNotOurs{reason: why, unread: budgetDBUnread(err)}
	}
	etag, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil, false, err
	}
	// The identities the node's bitbucket_tokens key carries (R12) are read
	// from this same database, once, before anything is derived from them: a
	// project that names no typed token answers nil without a read at all, so
	// the installation holding the legacy bitbucket-token alone converges with
	// no step (R3).
	identities, err := bitbucketTokenIdentities(ctx, db, lc)
	if err != nil {
		return nil, false, err
	}
	// The retired grades become engines on a copy (docs/grade-engines M1). Only
	// the node the publish writes takes them: the drift, the generation check
	// and a re-seed read the file as it is.
	layerPath, _ := localcfg.ReposFile(os.Getenv, lc.Name)
	migrated, grades, gradeWarns := migrateGradesForPublish(lc, configPath, layerPath, raw)
	if !found {
		gradesMigrated := firstPublishCarriesGrades(migrated, lc)
		lc = migrated
		// #1656: a project that has never published a node is not always a
		// project with nothing to do. The local config can state something only
		// the node can carry — an image_catalog or the orchestrator's guardrails,
		// neither of which any job's environment carries — and a stage that
		// reported done here left the operator's catalog, or the guardrails they
		// had just written, in a file no run reads, with
		// `fugaro project policy publish` as the second command `fugaro update`'s
		// one command must not need.
		if !gradesMigrated && !firstPublishCarriesANodeOnlyMember(lc) {
			return nil, false, nil
		}
		m, published, err = firstPolicyPublish(ctx, db, lc, etag, configPath, identities, grades, gradeWarns, projects)
		var waits *publishWaits
		if errors.As(err, &waits) {
			_, lines := publishedCraftPools(lc, nil, publishedCraftCredentials(lc, nil))
			sayHeld(say, lines)
			for _, f := range say {
				f(waits.line())
			}
			return nil, false, nil
		}
		return m, published, err
	}
	node, derivedWarns, derr := withDerivedMembers(raw, lc, identities)
	moved, changes, err := projectpolicy.Migrate(node)
	switch {
	case err == nil && len(changes) == 0:
		// A node already at this version: nothing is migrated, so nothing is
		// derived for it either, and the derivation's refusal is not the
		// MIGRATION's to make here. It is a config a publish refuses (an
		// allow_data_to entry the policy's own reader rejects), and the
		// publish half below is where it lands — there, it is the refusal the
		// publish it was about to make deserves, and on a node the config does
		// not ask to publish it is not a failure of the policy stage of every
		// fugaro update at all.
		moved, changes = nil, nil
	case derr != nil:
		// The derivation's own error is the refusal whether or not Migrate
		// had one: a member the local config cannot state is a config a
		// publish refuses too, and carrying on writes a node without the
		// block a publish would have put there — the state a proxied run's
		// whole admission is missing from. It also says more than Migrate's
		// note can about the node it did refuse: the note says only that the
		// block belongs to a publish, the derivation names the entry to fix.
		return nil, true, derr
	case err != nil:
		return nil, true, policyMigrationRefusal(err)
	}
	base := raw
	if moved != nil {
		base = moved
	}
	// The version the operator's diff names is the node's own, read off the
	// document rather than off the migration: a run that only publishes has no
	// Change to read it from, and both doors word their outcome with it.
	var head struct {
		Version int `json:"version"`
	}
	_ = json.Unmarshal(raw, &head)
	m = &policyMigration{lc: lc, db: db, etag: etag, moved: moved, changes: changes,
		from: head.Version, path: configPath, recorded: lc.PolicyGeneration,
		derived: derivedMembers(base, raw), identities: identities, derivedWarns: derivedWarns, raw: raw}
	// The publish half reads the same node, through the same ownership gate and
	// the same ETag: the stage is one writer, and a publish that opened a second
	// read path would be the second writer — with its own, weaker gate — that
	// #1460's review found between two stages worded alike. The decode is that
	// writer's one (projectpolicy.DecodeStrict, the read the explicit door and
	// checkPolicyBytes make): the publish builds model_routing from the typed
	// members rather than patching it, so a member inside the key that this
	// release does not model — growth the contract allows without a version bump
	// (R21, R25) — would be dropped from the node silently. A top-level
	// key this Fugaro does not model is carried over (policyNodeForPublish).
	old, _, derr := projectpolicy.DecodeStrict(base)
	if derr != nil {
		return nil, true, policyMigrationRefusal(derr)
	}
	m.node = old
	removalsSaid := false
	behind := configPath != "" && lc.PolicyGeneration != "" && lc.PolicyGeneration != etag
	m.behind = behind
	// The kept-entries line is settleWorkflowImages' to say; only {} is said here.
	cleared := lc.WorkflowImages != nil && len(lc.WorkflowImages) == 0
	if line := dropRemovedWorkflowImages(ctx, configPath, lc, old.WorkflowImages, behind); cleared && line != "" {
		m.dropped = append(m.dropped, line)
	}
	if behind {
		// A merge replaces nothing another machine published, so a file behind
		// the node still lands its workflow_images: patched onto the node as
		// read, and never by the publish the generation check refuses.
		if next := workflowImagesBehind(lc, old.WorkflowImages); jsonText(next) != jsonText(old.WorkflowImages) {
			patched, err := patchPolicyJSON(base, "workflow_images", next)
			if err != nil {
				return nil, true, userErr("editing %s: %v; nothing was written", projectpolicy.PathShared(), err)
			}
			old.WorkflowImages = next
			moved, base, m.moved = patched, patched, patched
			m.changes = append(m.changes, projectpolicy.Change{From: projectpolicy.Version, To: projectpolicy.Version,
				Changed: "workflow_images merged with this machine's entries"})
		}
		// The image maps and catalog land the same way (#6764).
		var changed []string
		if merged, _, ok := mergePublishedImages(ctx, configPath, lc, old, true, true); ok {
			patched, keys, err := patchPublishedImages(merged, old, base)
			if err != nil {
				return nil, true, userErr("editing %s: %v; nothing was written", projectpolicy.PathShared(), err)
			}
			changed, base = keys, patched
		}
		if len(changed) > 0 {
			moved, m.moved = base, base
			m.changes = append(m.changes, projectpolicy.Change{From: projectpolicy.Version, To: projectpolicy.Version,
				Changed: strings.Join(changed, ", ") + " merged with this machine's entries"})
		}
		// So do the settings the node holds no value for.
		for _, add := range settingsTheNodeLacks(lc, old) {
			patched, err := patchPolicyJSON(base, add.key, add.v)
			if err != nil {
				return nil, true, userErr("editing %s: %v; nothing was written", projectpolicy.PathShared(), err)
			}
			add.set()
			moved, base, m.moved = patched, patched, patched
			m.changes = append(m.changes, projectpolicy.Change{From: projectpolicy.Version, To: projectpolicy.Version,
				Changed: fmt.Sprintf("%s is now %s, with this machine's values where none was published", add.key, jsonText(add.v))})
		}
		// The engines land the same way (D5103 as amended): the file's merged
		// over the node's, and no other member of the node is touched. It asks
		// the file and the node alone, so an update that stopped before this
		// write is finished by the next one.
		// A held pool keeps this file behind on every update (m.stale), so a
		// take there would leave each `engines set` unpublished, or put the
		// node's engine back over it where the plan writes: the replace stands.
		// So it does while retired grades wait: their engines were chosen from
		// this file's before any take, and their publish writes the catalog.
		var noTake string
		if keepNodeEngines {
			// No merge of the project file ran, so an engine that differs may
			// be a teammate's edit this machine never read: the node's stands
			// (D5158), on a copy the stage then writes into the file (D5178).
			cat, _ := publishedEngines(lc, old)
			took := config.Engines{}
			for name, e := range old.Engines {
				if _, stated := lc.Engines[name]; stated && jsonText(cat[name]) != jsonText(e) {
					took[name] = withoutRefusedEfforts(name, e, lc.Providers)
				}
			}
			engines := maps.Clone(lc.Engines)
			maps.Copy(engines, took)
			switch {
			case len(took) == 0:
			case holdsPool(lc, old):
				noTake = "a pool is held"
			case len(migrated.Engines) > len(lc.Engines):
				noTake = "grades wait to migrate"
			default:
				// A taken engine's parent comes with it, or the loader would name
				// a key this file never held; a name already in engines is not
				// asked again, so a cycle on the node ends.
				for grew := true; grew; {
					grew = false
					for _, e := range took {
						parent, held := old.Engines[e.Extends]
						if _, has := engines[e.Extends]; held && !has {
							parent = withoutRefusedEfforts(e.Extends, parent, lc.Providers)
							engines[e.Extends], took[e.Extends], grew = parent, parent, true
						}
					}
				}
				// The file must still load with them, by the check its own write
				// makes: where it would not, nothing is taken and the replace
				// below stands, so the update completes.
				err := takenEnginesLoad(configPath, took)
				next := *lc
				next.Engines = engines
				if err == nil {
					// And the node must be publishable with them: the publish's
					// own check, on the catalog it would write.
					probe := *old
					probe.Engines, probe.Engine = publishedEngines(&next, old)
					_, err = mergedEngineProblems(&probe, old, &next)
				}
				if err != nil {
					noTake = err.Error()
				} else {
					m.tookEngines = took
					lc, m.lc = &next, &next
				}
			}
		}
		// A removal lands with them (D5155), on any machine.
		if cat, pick, gone, kept := engineRemovals(lc, old); jsonText(cat) != jsonText(old.Engines) || jsonText(pick) != jsonText(old.Engine) {
			m.removalLines = engineRemovalLines(gone, kept)
			m.derivedWarns = append(m.derivedWarns, m.removalLines...)
			m.enginesDropped, removalsSaid = gone, true
			probe := *old
			probe.Engines, probe.Engine = cat, pick
			line, err := mergedEngineProblems(&probe, old, lc)
			if err != nil {
				return nil, true, err
			}
			if line != "" {
				m.derivedWarns = append(m.derivedWarns, line)
			}
			patched := base
			for _, member := range []struct {
				key  string
				v    any
				same bool
			}{{"engines", cat, jsonText(cat) == jsonText(old.Engines)}, {"engine", pick, jsonText(pick) == jsonText(old.Engine)}} {
				if member.same {
					continue
				}
				var err error
				if patched, err = patchPolicyJSON(patched, member.key, member.v); err != nil {
					return nil, true, userErr("editing %s: %v; nothing was written", projectpolicy.PathShared(), err)
				}
			}
			// An engine the node held with another value is named: it may be
			// a teammate's edit this machine's file is put over.
			changed := "engines merged with this machine's entries"
			var replaced, added []string
			for _, name := range slices.Sorted(maps.Keys(cat)) {
				if _, held := old.Engines[name]; !held {
					added = append(added, name)
				} else if jsonText(cat[name]) != jsonText(old.Engines[name]) {
					replaced = append(replaced, name)
				}
			}
			switch {
			case len(replaced) > 0:
				changed = withheldLine(changed+enginesReplacedHead, replaced, "")
				m.replacesEngines = true
			case keepNodeEngines && len(added) > 0:
				// This machine never reads the bucket's list, so an engine a
				// teammate removed comes back here: it is named (D5172).
				changed = withheldLine(changed+"; added to the node: ", added, "")
			}
			old.Engines, old.Engine = cat, pick
			moved, base, m.moved = patched, patched, patched
			m.changes = append(m.changes, projectpolicy.Change{From: projectpolicy.Version, To: projectpolicy.Version, Changed: changed})
			if noTake != "" {
				m.noteNoTake(noTake)
			}
		}
	}
	m.stale = behind && holdsPool(lc, old)
	// The map `update` still has to migrate (U1b, R14): the effective one is the
	// legacy member, so this run publishes repo_images and rewrites this
	// machine's file into it. Everything below is planned from the migrated
	// config, so the node the operator's diff shows and the node the write lands
	// are one document, and the file the record is written into is the file the
	// migration left.
	if next, dropped, migrated := migratedImageMapConfig(ctx, lc, old, projects); migrated {
		// The node is written with the map in its new form AND in the old one
		// (R14, D3376 as amended): repo_images is what a reader of this release
		// looks a repository up by, and the legacy member is what the file
		// states today, so a job image from before L11 — an in-flight run's,
		// which nothing here may stop — keeps serving the image it serves.
		// U1c is the step that takes the old member away once repo_images is on
		// the node. The FILE drops it: this file no longer writes the old
		// member, and the write below is the one that takes it out.
		pub := *next
		pub.ImageMap = lc.ImageMap
		lc, m.lc, m.next, m.dropped, m.migratedMap = &pub, &pub, next, dropped, true
	} else {
		// A migration left undone says why here.
		m.derivedWarns = append(m.derivedWarns, dropped...)
	}
	// A held repository keeps the entry the node already carries (O4, D3644 as
	// amended): the publish reaches every other repository and leaves this one
	// exactly as it was, so a release that moves the map does not reach a
	// repository the run could not finish. The pin is on the config the publish
	// is built from and never on m.next, which is this machine's own file.
	lc = carryHeldRepoImages(lc, old, held)
	lc, m.poolsGiven = givePoolsOfOneTheProject(lc, old)
	lc, keptLines, _ := mergePublishedImages(ctx, configPath, lc, old, behind, behind)
	m.dropped = append(m.dropped, keptLines...)
	m.lc = lc
	m.importCloneURLs = cloneURLsToImport(lc, old, configPath)
	m.drift = policyConfigDrift(lc, old, identities)
	_, _, gone, kept := engineRemovals(lc, old)
	var waits *publishWaits
	if len(m.drift) > 0 {
		// The file differs from the node, so it is the publish's to write (or
		// D854's to refuse): the grades this file and the node hold go with it.
		if len(migrated.Engines) > len(lc.Engines) {
			m.gradeEngines = migrated.Engines
		}
		m.grades = grades
		m.derivedWarns = append(m.derivedWarns, gradeWarns...)
		if err := publishPlanFor(ctx, db, lc, m, base, old); errors.As(err, &waits) {
			// Nothing of the file's goes to the node, so nothing of the run may
			// read as published: not the map, the grades or a removal.
			m.waits, m.drift, m.gradeEngines, m.grades = true, nil, nil, nil
			m.next, m.dropped, m.migratedMap = nil, nil, false
		} else if err != nil {
			return nil, true, err
		}
	}
	if len(m.drift) == 0 {
		// Nothing of the file's goes to the node, which may be newer than the
		// file: only the node's own grades migrate, patched onto it as read.
		patched, g, lines, err := nodeGradeMigration(base, configPath, layerPath)
		if err != nil {
			return nil, true, err
		}
		if patched != nil {
			moved, base, m.moved = patched, patched, patched
			m.changes = append(m.changes, projectpolicy.Change{From: projectpolicy.Version, To: projectpolicy.Version,
				Changed: "model_grades became engines"})
		}
		m.grades = g
		if patched != nil {
			m.derivedWarns = append(m.derivedWarns, lines...)
		} else {
			// Nothing goes to the node, so no diff prints them: the tail
			// that removes the blocks does.
			g.lines = lines
		}
	}
	if m.pub != nil && len(gone) > 0 {
		m.enginesDropped = gone
	}
	if lines := engineRemovalLines(gone, kept); m.pub != nil && len(lines) > 0 {
		m.removalLines = lines
	}
	if m.pub == nil && !removalsSaid {
		// No publish prints it, and the engine a removal left on the node is
		// still the person's to know about (D5163).
		for _, line := range engineRemovalLines(nil, kept) {
			for _, f := range say {
				f(line)
			}
		}
	}
	if m.pub == nil {
		_, stays := keptRoutes(lc, old)
		for _, line := range stays {
			for _, f := range say {
				f(line)
			}
		}
		_, lines := publishedCraftPools(lc, old, publishedCraftCredentials(lc, old))
		sayHeld(say, lines)
		if waits != nil {
			for _, f := range say {
				f(waits.line())
			}
		}
	}
	// The write is the publisher's write, so it holds the publisher's gate
	// (P3, requirePolicyRules): a policy node is read by the runs a deployed
	// rules generation admits, and one written under rules that predate the
	// policy model is a policy nothing reads. It is checked only when a node is
	// about to be written — a node already at this version, carrying what the
	// config states, is left alone whatever the deployed rules are, and D854's
	// re-seed writes the local file and not the node — and it is checked here
	// rather than at the write because the operator reads the diff before it: a
	// refusal after the confirmation would be a document they confirmed
	// and did not get.
	writes := moved != nil || m.pub != nil
	// The generation record belongs to the agreement between the file and the
	// node, not to this run's write: a run that writes no node — the file
	// already states what the node carries — still refreshes it when the
	// generation the file records is not the node's own. Without that, a record
	// left behind by a migration-only write, by the explicit door or by a
	// hand-fixed re-seed refusal would refuse the operator's next legitimate edit
	// and offer to re-seed the file over it, which is the overwrite D854 exists
	// to prevent, one round later.
	if !writes && !m.waits && !m.stale && m.generations == nil && m.path != "" && m.recorded != etag {
		m.record = etag
	}
	if writes {
		if err := requirePolicyRules(ctx, db, lc); err != nil {
			return nil, true, err
		}
	}
	// A file whose grades the node already holds as engines still hands the
	// stage its migration, so the converge's tail takes the block out.
	gradesSettle := m.grades != nil && m.grades.settled && (m.grades.fromLocal || m.grades.fromLayer)
	m.idle = !writes && m.generations == nil && m.record == "" && len(m.importCloneURLs) == 0 && !gradesSettle
	if m.idle && !m.waits {
		return nil, true, nil
	}
	return m, true, nil
}

// carryHeldRepoImages is the config this run publishes from with every held
// repository's entry left as the published node carries it (O4, D3644 as
// amended): the repository the run could not finish keeps the entry it is
// admitted by, so a release that moves the map does not reach it while it stays
// held. A held repository the node does not map is taken out of the config's
// map rather than published for the first time — the run does not decide the
// held repository's entry in either direction. The entry comes from the map the
// node serves, which is the legacy member on a node this run is migrating
// (nodeEntryFor): the held repository is mapped there and nowhere else, and
// dropping it would leave the publish's own repo_images — which wins over the
// legacy member as a whole (R2) — with no entry for it at all.
//
// Both per-repository members of the node are carried, not just repo_images:
// the legacy image_map is what the release behind reads, and this stage
// publishes it too while a file states it (policyNodeForPublish), so a held
// repository's entry there must stay the node's as well — otherwise the very
// migration that carries repo_images would rewrite the map the release behind
// reads for the repository the run could not finish.
//
// A config that states neither member is returned as it is: the publish's own
// keep rule then hands the node's map back whole (repoImagesForPublish), so the
// held repository's entry is already the node's.
//
// A repo_images key belongs to the held repository when its canonical name is
// the slug or ends in "/<slug>" (those keys carry the provider in front, slugs
// do not); an image_map key is a bare slug and matches the held one directly.
func carryHeldRepoImages(lc *localcfg.Config, node *projectpolicy.Policy, held []string) *localcfg.Config {
	if len(held) == 0 || node == nil || (lc.RepoImages == nil && lc.ImageMap == nil) {
		return lc
	}
	out := *lc
	if lc.RepoImages != nil {
		effective, canonicalKeys := node.EffectiveRepoImages()
		out.RepoImages = make(map[string]string, len(lc.RepoImages)+len(held))
		for key, entry := range lc.RepoImages {
			if !heldRepoKey(key, held) {
				out.RepoImages[key] = entry
				continue
			}
			if carried, ok := nodeEntryFor(effective, canonicalKeys, key); ok {
				out.RepoImages[key] = carried
			}
		}
		for key, entry := range node.RepoImages {
			if heldRepoKey(key, held) {
				out.RepoImages[key] = entry
			}
		}
	}
	if lc.ImageMap != nil {
		out.ImageMap = make(map[string]string, len(lc.ImageMap))
		for key, entry := range lc.ImageMap {
			if !heldRepoKey(key, held) {
				out.ImageMap[key] = entry
				continue
			}
			if carried, ok := node.ImageMap[key]; ok {
				out.ImageMap[key] = carried
			}
		}
	}
	return &out
}

// nodeEntryFor is the entry the node serves the repository a repo_images key
// names, looked up by the key the config states: directly where the node
// answers from repo_images, and under the repository's own bare name where it
// answers from the legacy image_map — the upgrade this run may be doing, in
// which the held repository is mapped on the node there and nowhere else (R2,
// D3372). Dropping that entry instead would leave the held repository with none
// at all, because the repo_images this run publishes wins over the legacy
// member as a whole.
func nodeEntryFor(effective map[string]string, canonicalKeys bool, key string) (string, bool) {
	if canonicalKeys {
		entry, ok := effective[key]
		return entry, ok
	}
	_, slug, ok := strings.Cut(key, "/")
	if !ok {
		return "", false
	}
	entry, ok := effective[slug]
	return entry, ok
}

// heldRepoKey is whether a repo_images key — the canonical provider/owner/name —
// is one of the held repositories, which are named by their own owner/name.
func heldRepoKey(key string, held []string) bool {
	for _, slug := range held {
		if key == slug || strings.HasSuffix(key, "/"+slug) {
			return true
		}
	}
	return false
}

// heldRepoLines is what a publishing stage reports about each repository the run
// holds: the step did not reach it, so the entry the node carries stays as it is
// (O4).
func heldRepoLines(slugs []string) []initflow.RepoLine {
	out := make([]initflow.RepoLine, 0, len(slugs))
	for _, slug := range slugs {
		out = append(out, newRepoLine(slug, initflow.RepoNeedsYou, "this release's policy has not reached it"))
	}
	return out
}

// migratedImageMapConfig is this machine's local config as an `update` writes
// it when the map the project serves is still the legacy image_map (U1b, R14):
// a copy that drops the old member and states the new one, and whether such a
// copy is what this run writes at all.
//
// The map it migrates is the EFFECTIVE one (RepoImagesEffective), so a project
// that already serves repo_images — from this file or from the node — is left
// exactly as it is, and a second `update` rewrites nothing: that is what makes
// the migration idempotent. A file that states repo_images AND still carries the
// old member is the one exception, and it is a rewrite this function does: the
// new member is what every reader serves (R2), so the old one is dropped rather
// than read as a map of its own.
//
// The node handed in is the published one, nil for a project that has never
// published a node, and the migrated map is the union of R1's sources
// (migrateImageMap): a name enrolled at two providers becomes two keys, and a
// name no enrolled repository has is dropped with its line.
//
// The node keeps the old member (D3376 as amended): what this function answers
// is the local config and nothing else, and the publisher it feeds leaves a node
// that carries image_map as it is. The step after the credentials service
// (U1c) is what removes it.
//
// The file is only rewritten when there is something to migrate: a config that
// predates either member, and one whose file writes an empty legacy map — which
// is how a published map is taken away on purpose, and states no map to move —
// keep the member they have and the readers read them as they do today (R2).
func migratedImageMapConfig(ctx context.Context, lc *localcfg.Config, node *projectpolicy.Policy, projects *bbProjects) (next *localcfg.Config, dropped []string, migrated bool) {
	served, fromRepoImages := lc.RepoImagesEffective(node)
	if fromRepoImages {
		if lc.ImageMap == nil {
			return lc, nil, false
		}
		// The file states both members, so the old one loses (R2) and is dropped
		// here rather than published back onto the node: a writer of this
		// release may have put a legacy key in the file beside the new map, and
		// leaving it would take the publish half's own row back onto the node
		// (R14).
		out := *lc
		out.ImageMap = nil
		return &out, nil, true
	}
	if served == nil {
		return lc, nil, false
	}
	if projects == nil {
		projects = newBBProjects(lc)
		projects.listing = true // update's own path (D4750)
	}
	images, dropped, err := migrateImageMap(ctx, projects, lc, node)
	if err != nil {
		// The legacy map the readers serve stays until a lookup answers.
		return lc, []string{"the image map is left as it is: " + err.Error()}, false
	}
	if len(images) == 0 {
		// Every name was dropped: no enrolled repository has one of them, so no
		// job reached any of them before the migration either and there is
		// nothing to move. The config is left as it is rather than rewritten
		// into a member that maps nothing — the write would state an empty map
		// to say what the absent member already says, and a name dropped is a
		// name the file keeps spelling until the operator edits it out.
		return lc, nil, false
	}
	out := *lc
	out.ImageMap = nil
	out.RepoImages = images
	return &out, dropped, true
}

// firstPublishNodeOnlyMembers names the members only the node can carry that
// the local config states, in the order the node's own text writes them, so a
// line about a first publish names what this file holds and not the member it
// does not.
//
// A member written but stating no value is not one of them:
// ImageCatalogEffective is nil for a config that names no catalog and for one
// that writes an empty catalog, which publishes no member at all (D1156),
// ImageMapEffective is nil for the same two spellings of the map (D1906),
// CloneURLsEffective is nil for them too (a block with no entry publishes no
// member, SD5), and OrchestratorEffective is nil for a block that sets no key
// (SetsNothing). The publish would create a policy that admits nothing and
// carry none of them with it.
//
// The rule is a member only the node can carry, listed here one at a time and
// asked of the publisher's own guard for that member: `lc.X != nil` where the
// publisher's guard is that (the bake switch, the triage switch and the
// review-against-task switch among them: BakeReposEffective, TriageEffective
// and ReviewAgainstTaskEffective hand back a written answer whatever it is, and
// the rows that compare them are reached by `lc.BakeRepos != nil`,
// `lc.Triage != nil` and `lc.ReviewAgainstTask != nil`), and the block's own
// emptiness where the publisher hands the node's member back for a config that
// states none (the crafts family, whose three members are compared by
// publishedCraftCredentials, publishedCraftPools and publishedCrafts, and the
// cascade and the grades N4 merges beside them, whose guards are
// credentialsStated and Empty).
func firstPublishNodeOnlyMembers(lc *localcfg.Config) []string {
	var out []string
	if lc.ImageCatalogEffective(nil) != nil {
		out = append(out, "the image_catalog")
	}
	// Both spellings of the map are asked here (R14, D3371): a file that states
	// repo_images states a member only the node can carry just as the old
	// spelling does — `image map set` writes it there and nothing else carries
	// it — and one that still spells image_map is the member this run migrates
	// and publishes. Asking the old field alone would leave a project that had
	// never published a node told there was nothing to do, with its mapping
	// reaching no run.
	if lc.RepoImages != nil || lc.ImageMapEffective(nil) != nil {
		out = append(out, "the repo-to-image map")
	}
	if lc.BakeReposEffective(nil) != nil {
		out = append(out, "the bake switch")
	}
	if lc.OrchestratorEffective(nil) != nil {
		out = append(out, "the orchestrator's guardrails")
	}
	// The triage switch is the newest of them (D1854): a repository's own file
	// states the switch for itself (agent.triage, read from the base), and the
	// answer a project's runs read is the node's, so a project whose config
	// writes the switch and which never published a node has left it in a file
	// no run reads.
	if lc.TriageEffective(nil) != nil {
		out = append(out, "the triage switch")
	}
	// The review-against-task switch joins them (RA8b, R7, D2935): a
	// repository's own file states the switch for itself, and the answer a
	// project's runs read is the node's — a published false is the project-wide
	// default a repository's own true turns back on — so a project whose config
	// writes it and which never published a node has left the owner's own
	// ceiling in a file no run reads. The node's own text writes it one row
	// after the triage switch (init_policy_publish.go's publish), so it is
	// listed here beside it.
	if lc.ReviewAgainstTaskEffective(nil) != nil {
		out = append(out, "the review-against-task switch")
	}
	// The member's switch for the personal half of a workspace's credentials
	// joins them (R9 of docs/workspace-credentials/, WC6, D2972): the
	// workspace's service — the only enforcer — reads the member's PUBLISHED
	// policy and never anything on the member's disk, so a member that set the
	// switch on their own machine and whose project never published a node has
	// left their own act in a file no service reads. The node's own text writes
	// it beside the review-against-task switch (init_policy_publish.go's
	// publish), so it is listed here beside it.
	if lc.PersonalWorkspaceTokensEffective(nil) != nil {
		out = append(out, "the personal-workspace-tokens switch")
	}
	// The pools' subscription switch joins them (F22, D1636): it is read off
	// the node and nowhere else — a run asks the published policy whether it
	// may spread a project across subscriptions at all — so a project whose
	// config writes it and which never published a node has left the owner's
	// own act in a file no run reads.
	if lc.SubscriptionSpreadEffective(nil) != nil {
		out = append(out, "the pools' subscription switch")
	}
	// The clone URLs join them (SD5, D842): the URL a run clones from is the
	// member the runner computes from the published node, and no job's
	// environment carries it, so a project whose config writes the block and
	// which has never published a node has left where its runs clone from in a
	// file no run reads — the state a cluster with no browser console could not
	// leave at all before this release (G3).
	if lc.CloneURLsEffective(nil) != nil {
		out = append(out, "the clone URLs")
	}
	// The crafts join them (MC18, D1667): what a craft's calls go out on — the
	// credential or the pool its access names, the model it runs and the pool
	// that spreads it across subscriptions — is read off the published node and
	// nowhere else (docs/model-crafts §1–3), so a project whose config states
	// them and which has never published a node has left the owner's crafts in a
	// file no run reads, with `fugaro project policy publish` as the second
	// command the HARD RULE forbids. Each block is its own entry because the
	// list names what this file holds, and the guard is the publisher's own:
	// publishedCraftCredentials, publishedCraftPools and publishedCrafts hand the
	// node's member back for a config that states no block.
	if len(lc.Credentials) > 0 {
		out = append(out, "the craft credentials")
	}
	if len(lc.Pools) > 0 {
		out = append(out, "the craft pools")
	}
	if lc.Crafts != (config.Crafts{}) {
		out = append(out, "the crafts")
	}
	// The routing table joins them (RT4, R21, F49): the node's key is the table a
	// run's calls are served from, and its presence is what the credentials
	// service reads as the marker that an installation has been migrated (PL3),
	// so a project whose config states one and which has never published a node
	// has left the owner's routing in a file no run reads. The publisher's drift
	// row closes that gap for a project that already holds a node; only this list
	// closes it for one that holds none, and it is asked of the publisher's own
	// guard for the member (modelRoutingForPublish writes the table for a config
	// that states one).
	if len(lc.ModelRouting) > 0 {
		out = append(out, "the routing table")
	}
	// The cascade and the model grades are the crafts' own case (N4, D2607): the
	// credentials service reads the cascade off the published node — its
	// fallback, its threshold and D142's two controls — and a rung reads its
	// model and its access there (runner/policy.go), so a project whose config
	// states either and which has never published a node has left the owner's
	// own statement in a file no run reads. The publish's own drift rows close
	// that gap for a project that already holds a node; only this list closes it
	// for one that holds none, and without the entry the stage reports there is
	// nothing to do, which is the second command the HARD RULE forbids. Each is
	// asked of the publisher's guard for it, the crafts family's rule one block
	// up: a cascade block written with every member absent is no statement
	// (credentialsStated, publishedCredentials' own guard).
	if credentialsStated(lc.CredentialCascade) {
		out = append(out, "the credential cascade")
	}
	return out
}

// firstPublishCarriesGrades is whether the grades' migration added engines to
// the config the first node is built from: engines are no node-only member, but
// the grades they came from must leave the files, and only a publish that
// lands lets the tail take them out (R7).
func firstPublishCarriesGrades(migrated, orig *localcfg.Config) bool {
	return len(migrated.Engines) > len(orig.Engines)
}

// firstPublishCarriesANodeOnlyMember is whether the local config states
// something only the node can carry, which is what a first publish is made for:
// an image catalog (D1156), the repo-to-image map (D1906), the bake switch
// (D1901) and the orchestrator's guardrails (D1239) are read out of the
// published policy and nowhere else — no job's environment carries any of them,
// and the shared config refuses the map and the switches outright. The triage
// switch joins them (D1854) for the half a repository cannot write: a
// repository's own file states the switch for itself, and the answer a
// project's runs read is the node's. The review-against-task switch joins them
// (RA8b, R7, D2935) for that same half, one switch over: the file's own answer
// is a repository's, a published false is the project-wide default its true
// turns back on, and a project whose config writes an answer the node does not
// carry has left the owner's ceiling in a file no run reads. The clone URLs
// join them (SD5, D842) for the whole of the member: the runner computes a
// run's clone URL from the published node, so the block the local config writes
// reaches no run until the node carries it. The pools' subscription switch
// joins them last (F22, D1636) for the same reason, one over: whether a run may
// spread a project across two or more subscriptions at all is the node's
// answer, and a written true is what makes a pool of two or more subscriptions
// serve anything. So each of them is a member a project that has never
// published a node has left in a file no run reads.
//
// The members that are not node-only are not this stage's to publish here: a
// budget ceiling, a base branch or a model list reaches every run through the
// job's own environment and the shared config, so a project that has never
// published a node is a project those are already read for.
func firstPublishCarriesANodeOnlyMember(lc *localcfg.Config) bool {
	return len(firstPublishNodeOnlyMembers(lc)) > 0
}

// firstPolicyPublish is the publish half of a project that has never published a
// node: the document the local config states, built by the publisher's own
// function (policyNodeForPublish), so the node this stage writes and the node
// `fugaro project policy publish` writes are the same document from the same
// config.
//
// The write creates the node rather than replacing one, which is what makes it
// the one write of this stage that is not a "rewrite" and the only one with a
// first-publishing question to ask (the empty allow-list, in
// policyMigrationConfirm). Everything else is the stage's ordinary posture: the
// ETag the read found absent is the precondition the create is conditional on
// (rtdb.PutIfMatch), the publisher's rules gate is asked before the write
// (requirePolicyRules, P3), and the generation the write lands is recorded in
// the file it was built from (D854).
//
// The drift is measured against an empty node rather than a nil one: there is no
// published policy for the local config to agree with, so every member the
// config states is a member the node does not carry yet — which is what the
// operator's diff is a diff OF. policyConfigDrift reads a nil node as "nothing
// to differ from" and would print no diff at all.
func firstPolicyPublish(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, etag, configPath string, identities map[string]string, grades *gradeMigration, gradeWarns []string, projects *bbProjects) (*policyMigration, bool, error) {
	// The project has never published a node, so there is no published half of
	// the map to serve: a file that still spells the old member is migrated here
	// too (U1b, R14), and the first node this run creates carries repo_images
	// rather than the member L11 retires.
	next, dropped, migrated := migratedImageMapConfig(ctx, lc, nil, projects)
	body, pol, sources, warns, err := policyNodeForPublish(ctx, next, nil, nil, false, false, false, identities)
	if err != nil {
		if heldByUpdate(next, nil) {
			err = &publishWaits{err}
		}
		return nil, false, err
	}
	m := &policyMigration{lc: next, db: db, etag: etag, path: configPath,
		recorded: lc.PolicyGeneration, firstPublish: true, identities: identities,
		grades: grades}
	m.derivedWarns = append(m.derivedWarns, gradeWarns...)
	if migrated {
		m.next, m.dropped = next, dropped
	}
	m.drift = policyConfigDrift(next, &projectpolicy.Policy{}, identities)
	m.pub = &policyPublish{body: body, pol: pol, drift: m.drift, sources: sources,
		adopted: lc.PolicyGeneration == "", warns: warns}
	if err := requirePolicyRules(ctx, db, lc); err != nil {
		return nil, false, err
	}
	return m, false, nil
}

// publishPlanFor works out what this run does about a node that does not carry
// what the local config states: publish it, or — when this machine's file was
// written from a generation the node has moved past — refuse the publish and
// offer to re-seed the file instead (D854).
//
// The refusal is the answer to a drift that is not this run's own: the node was
// moved by another machine (or by a hand edit) after this file was written from
// it, so publishing would replace an operator's newer node with an older file.
// The map's own migration is the exception, and the one this stage adds: a file
// behind the node's generation whose map is the node's own, in the old member,
// has nothing the refusal protects — the publish writes that same map back, with
// the provider in every key (migratesTheNodesOwnMap) — and refusing it would
// leave `fugaro update` stuck on the member L11 renames.
//
// It is a question and not a wall — the stage prints the three-way state and
// asks for the re-seed, which writes the file and never the node — and it is
// asked before the publish is built, so nothing of this run's own edit is
// carried into a node it does not write.
func publishPlanFor(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, m *policyMigration, base []byte, old *projectpolicy.Policy) error {
	// A run that holds no local config file can neither record the generation it
	// published nor answer the generation refusal by re-seeding one (D854), and a
	// node written from it would be a node with no baseline anywhere: both are
	// left to a run that holds a file.
	if m.path == "" {
		return nil
	}
	if lc.PolicyGeneration != "" && lc.PolicyGeneration != m.etag && !m.migratesTheNodesOwnMap() {
		m.generations = &policyGenerationState{recorded: lc.PolicyGeneration, published: m.etag}
		return nil
	}
	drift, from := m.drift, lc
	if m.gradeEngines != nil {
		pub := *lc
		pub.Engines = m.gradeEngines
		from, drift = &pub, policyConfigDrift(&pub, old, m.identities)
	}
	body, pol, sources, warns, err := policyNodeForPublish(ctx, from, old, base, true, false, false, m.identities)
	if err != nil {
		if heldByUpdate(from, old) {
			return &publishWaits{err}
		}
		return err
	}
	m.pub = &policyPublish{body: body, pol: pol, drift: drift, sources: sources,
		adopted: lc.PolicyGeneration == "", warns: warns}
	return nil
}

// publishWaits is a publish refused while the update holds a pool: what the
// publish is checked against waits with the pool, so it waits too instead of
// stopping the update.
type publishWaits struct{ cause error }

func (w *publishWaits) Error() string { return w.cause.Error() }
func (w *publishWaits) Unwrap() error { return w.cause }

func (w *publishWaits) line() string {
	why := w.cause.Error()
	// The publish's own preamble would take the whole line.
	if _, after, ok := strings.Cut(why, "so nothing was written: "); ok {
		why = after
	}
	return "the other policy edits wait with the empty pool: " + report.Short(oneLineCLI(why))
}

// heldByUpdate is whether the update's own hold keeps a pool of lc off node.
func heldByUpdate(lc *localcfg.Config, node *projectpolicy.Policy) bool {
	why, _ := lc.EmptyPoolHold()
	return why == effortHeldInUpdate && holdsPool(lc, node)
}

// holdsPool is whether an empty pool of lc is held and node's copy of it is not
// empty too.
func holdsPool(lc *localcfg.Config, node *projectpolicy.Policy) bool {
	return slices.ContainsFunc(lc.Pools, func(p config.Pool) bool {
		q, held := craftPoolNamed(node, p.Name)
		return emptyPoolHeld(lc, p) && !(held && len(q.Members) == 0)
	})
}

// sayHeld says the lines of the pools held for being empty: with nothing
// published, a pool left off for another reason is no news (a settled update).
func sayHeld(say []func(string), lines []string) {
	for _, line := range lines {
		if strings.Contains(line, emptyPoolCause) {
			for _, f := range say {
				f(strings.TrimSpace(line))
			}
		}
	}
}

// migratesTheNodesOwnMap is whether the only thing this run has left to do is
// the node's own repository-to-image map in its new form (U1b, R14): the map
// this file serves is the block the node carries, and the member the migration
// plans to write is that same map with the provider in every key (R1).
//
// It is what keeps the map's migration out of the generation refusal (D854),
// which exists to stop an older file replacing a newer node: there is no such
// file here — every member the file and the node share agrees, and the map's
// own migration is this run's upgrade of the member rather than a value of the
// file's — so the run publishes the map it was going to publish anyway, and
// `fugaro update` converges instead of refusing this file on every later run.
// Anything else the node and the file differ on leaves the refusal in place.
//
// The node must carry the map in the OLD member alone, and the file must state
// no other block: a node that serves repo_images already decides that member
// itself, and the file's map is then a value of the file's the generation
// refusal is about.
func (m *policyMigration) migratesTheNodesOwnMap() bool {
	return m.migratedMap && len(m.drift) == 1 && m.drift[0].Member == "repo_images" &&
		m.node != nil && m.node.ImageMap != nil && m.node.RepoImages == nil
}

// reseedRefuses is whether the re-seed would leave a member to the hand. It
// asks a scratch parse of the file, because reseedPolicyKeys edits the config
// it is given; a file it cannot read counts as a refusal.
func (m *policyMigration) reseedRefuses() bool {
	old, err := localcfg.ReadConfigFile(m.path)
	if err != nil {
		return true
	}
	scratch, err := localcfg.ParseJoined(old)
	if err != nil {
		return true
	}
	var members []string
	for _, d := range m.reseedDrift() {
		members = append(members, d.Member)
	}
	// No own edit: the question is what the file as it stands would go to the
	// hand for, which is a property of the file and the node alone.
	_, _, hand := reseedPolicyKeys(old, scratch, m.node, members, reseedOwnEdit{})
	return len(hand) > 0
}

// reseedDrift is m.drift without the row the map's own migration added (U1b,
// R14): this run's file states the new member because the migration is about to
// write it there, and a re-seed writes the published node's values into the file
// — there is no value of the node's for this member, and the run that carries
// the migration out is the one that publishes it. Naming it would send the
// operator to a hand edit for a splice there is nothing to make.
func (m *policyMigration) reseedDrift() []policyDrift {
	if !m.migratedMap {
		return m.drift
	}
	out := make([]policyDrift, 0, len(m.drift))
	for _, d := range m.drift {
		if d.Member == "repo_images" {
			continue
		}
		out = append(out, d)
	}
	return out
}

// policyMigrationRefusal is Migrate's own refusal with the remedy that fits
// this side of the skew: a *VersionError carries the shared sentence alone
// (Migrate's contract: the caller prints SkewSentence), so a node ahead of this
// Fugaro is told to upgrade the binary and one behind it — a version below the
// chain's first step, 1 or 2, which 0.8.0 and 0.8.5 wrote and no step reaches
// (projectpolicy.VersionSince) — is told the move that works. Anything else, a
// malformed node among them, is returned as it came: it is not a skew and has
// no version to word.
func policyMigrationRefusal(err error) error {
	var ve *projectpolicy.VersionError
	if errors.As(err, &ve) {
		return userErr("%s", projectpolicy.SkewSentence(ve, projectpolicy.ReaderCLI))
	}
	return err
}

// policyMigrationConfirm is the tail both doors run, to the line and in the
// order: the in-flight refusal, the diff, and the write behind the
// confirmation the delete path takes. It is one function because the decision
// is one decision — the node every run of the project is admitted by,
// rewritten with what the operator has just read — and all three of its parts
// are that decision: a sentence worded twice is a sentence that can drift, and
// an order kept twice is one that can differ, which is what it was before this
// (the step printed the diff and then refused, showing a document the operator
// could not act on without a second run of the same command).
//
// What each door does around it is its own: the agent-session refusal and the
// absent node's detail, and how a failure is worded where the door reports one.
//
// admitted is the managed project's gate's answer for this node (M1, D1016):
// true means the document the write puts at the shared path was judged and
// admitted, so the confirmations that exist to make the operator read it are
// the gate's own and are not asked again. It is a parameter and not a field of
// the migration for the reason initflow.Managed gives for its own: a caller
// that could assert an admission could assert it for a node nobody judged, and
// a caller under no gate passes false and gets exactly the code that was here
// before.
// The answer about the runs in flight is not among the confirmations admitted
// stands in for: it is asked before any of them and whatever admitted the
// write, because it is about the runs that read the node and not about who
// approved this one.
//
// managed is whether the project's marks say it is managed, and it is the
// reading the rest of init makes for that question (initGate.underway, the same
// answer the gate's own stages take in initflow.GateStandsIn). It changes
// the confirmations of the owner's own session: a person at a real terminal is
// not asked to type the project's name to publish the node, so the typed
// confirmation below is replaced by a note of what is written — for a node that
// is there and for a project's first one alike, the empty-allow-list first
// publish above being the only write that keeps a question of its own. Nothing
// is typed in either case (T7, docs/no-prompt-policy): the session the note
// does not reach takes confirmStageWrite's confirmation instead, where the
// person at the terminal answers by being there and --ask is the flag that puts
// the question back. The upgrade door has no gate and passes false, so it keeps
// that confirmation exactly as it was.
//
// inflight is what this door does about the runs in flight over the node
// (inflightAnswer): the update door passes inflightQuiet, because the owner's
// ruling of 2026-11-09 is that `fugaro update` is safe while runs are in flight
// and never tells anybody to wait, the doors that reach the stage without being
// the update door (`fugaro setup`, and the composite doors running a named
// subset of the stages: `fugaro accounts add`, `accounts rm`, `accounts switch`)
// pass inflightManaged
// and keep the answer of 2026-11-06. It is a parameter and not a field of the
// migration for
// the reason the paragraph above gives for admitted: a door is a fact of the
// command, not of the node.
//
// c is the run's own conditions, the reading initRun.conditions hands every
// other confirmation in this package (the marker and the terminal among them):
// it is passed rather than read here so that the session the confirmations
// below are scoped to is one reading and cannot disagree with itself. `fugaro
// upgrade`, which has no initRun, passes the same two facts its own agent
// refusal was made from.
//
// ownerHand is whether the command this run is converging for already IS the
// owner's hand at their own terminal (initOptions.ownerHand): `fugaro accounts
// switch` is refused in a coding agent's session before it reads anything, so
// the account choice its publish carries was made by the owner typing that
// command, and leaving it for a terminal would second-guess the same decision —
// which D2097 does not do (F10, D1540). It waives the terminal for the
// account-choice widening and for nothing else
// (policyMigration.accountChoiceOnly): a ceiling raised in the same publish is
// the separate decision D846 reserves for the project's own hand. It is a
// parameter for the reason admitted is: a door is a fact of the command, not of
// the node.
func policyMigrationConfirm(ctx context.Context, cmd *cobra.Command, m *policyMigration, yes bool, w io.Writer, admitted, managed, ownerHand bool, c initflow.Conditions, inflight inflightAnswer) error {
	// cutTo replaces *m, so the log is read once, here.
	logTo := m.logTo
	noteTo := w
	if logTo != nil {
		noteTo = logTo
	}
	// The in-flight answer is about the NODE this run rewrites, and it is asked
	// before the branch below: D854's re-seed carries a pending migration with it
	// (confirmReseed writes the re-seeded file and then the migrated node), and a
	// re-seed that answered its own confirmation and re-seeded the operator's
	// file before asking about the run in flight would move that file under a
	// write this refusal exists to stop — and would ask the operator to confirm
	// the re-seed of a run that a plain --yes cannot then finish.
	if err := m.refuseRunsInFlight(ctx, yes, inflight, managed, c, w); err != nil {
		return err
	}
	// A publish that carries a grant is refused in a coding agent's session
	// whatever the gate said (D2617): the grant members are judged on the gate's
	// side — loosening() is what the gate refuses a managed project's --yes for
	// — and the session's own refusal is asked here beside it, before the diff,
	// so a grant a coding agent queued in the local config is published by the
	// owner's own next `fugaro update` and never by the session that wrote it.
	if err := m.refuseGrantsInAnAgentSession(c); err != nil {
		return err
	}
	// --ask's own read, the one confirmNow asks its question on: it puts back a
	// confirmation only where the gate replaced one, and this door's read of the
	// marks is that fact here (initRun.asksBack is the same read made at the
	// run). A project the marks did not answer "managed" for keeps the
	// confirmation it always had, in its terminal arm as well, instead of one
	// the flag puts back (restoreAsk).
	ask := c.Ask && managed
	if m.generations != nil {
		// A re-seed's migration writes too: with no terminal, a loosening is cut
		// from it like any other write's.
		if !admitted && !stdinIsTerminal(cmd.InOrStdin()) && m.writesNode() && len(m.loosening()) > 0 {
			fix := "run " + selfCommand() + " update at a terminal"
			if !m.cutTo(w, "a widening needs a terminal", fix, fix+" to publish them") {
				return nil
			}
			if err := quietly(cmd, logTo, func() error {
				return confirmOwnWrite(cmd, m.lc, restoreAsk(c, ask), managed, yes, policyMigrationWhat)
			}); err != nil {
				return err
			}
			return m.write(ctx)
		}
		return m.confirmReseed(ctx, cmd, restoreAsk(c, ask), managed, yes, w, admitted)
	}
	if !m.writesNode() {
		if len(m.importCloneURLs) > 0 {
			// The import is a write of its own, and the only one this run
			// makes: the block has been readable to this operator inside the
			// published node and nowhere else, so it is confirmed the way the
			// node's own write is rather than riding on the one-line record
			// that would otherwise be this run's whole work (spec §6.4).
			if err := quietly(cmd, logTo, func() error {
				return confirmOwnWrite(cmd, m.lc, restoreAsk(c, ask), managed, yes, policyCloneURLsWhat)
			}); err != nil {
				return err
			}
			if err := m.takeNow(); err != nil {
				return err
			}
			if err := m.recordGeneration(ctx, cmd); err != nil {
				return err
			}
			return m.importPolicyNodeCloneURLs(w)
		}
		// The one write of this run is the generation record in this machine's
		// file: there is no node to rewrite and so nothing for the operator to
		// confirm by name — the file is backed up and replaced the same way, and
		// the two lines the caller prints say what was recorded and where the
		// backup is.
		if err := m.takeNow(); err != nil {
			return err
		}
		return m.recordGeneration(ctx, cmd)
	}
	m.show(w)
	what := m.what() + ": every run of the project reads it"
	if !m.firstPublish {
		// A node that is there carries the fields the operator edited into it by
		// hand; the first one has no such fields to carry over, and saying it did
		// would describe a document the project does not have.
		what += ", and the fields you edited into it by hand are carried over rather than published again"
	}
	if m.firstPublish && admitsNoRepository(m.pub) {
		// The first node of a project whose local config lists no repository
		// admits nothing, and from the moment it is published every run of the
		// project stops before it starts (doctor's allow-list-empty). The diff
		// above shows the empty list as one line among the ones a first publish
		// adds, which reads as harmless, so the consequence is said before the
		// write and the person at the terminal is what answers it (nothing is
		// typed, T7) — the publisher's own confirmation, reused rather than
		// worded a second time, and the same one the explicit door asks
		// (#1674). It replaces the confirmations below rather than joining
		// them: it is the stricter of the two (only --ask puts the question
		// back, and a session with no terminal, a coding agent's, or
		// --non-interactive or --json is refused), and a document this node's
		// confirmation already covers needs no second question.
		if err := confirmEmptyAllowList(cmd, m.lc, c); err != nil {
			return err
		}
	} else if managed && initflow.PersonAtTheTerminal(c) && !admitted {
		// The owner's ruling of 2026-11-06: no typed prompt for a person at a
		// real terminal on a managed project, except data loss and secret
		// values. Rewriting the node from the person's own local config is
		// neither, so the person is told what is written and it is written.
		//
		// A project's FIRST node is this case too, and deliberately: the
		// document is entirely the person's own local config, nothing is
		// replaced and nothing is deleted, and the write is the one the project
		// needs to have a policy at all — the diff above the note is the first
		// publish's own (printFirstPublishDiff), naming every member the node is
		// created with, and the note says the node is the project's first. The
		// first publish that keeps the publisher's own confirmation rather than
		// this note is the empty allow-list one handled above, which is the
		// write that would stop every run of the project
		// (confirmEmptyAllowList, #1674).
		//
		// The condition is the gate's own reading of who is there
		// (initflow.PersonAtTheTerminal, GateStandsIn's condition half): a
		// real terminal, no marker, and none of --ask, --non-interactive and
		// --json. The terminal is the load-bearing half, because a pipe and a
		// coding agent's tool call carry no marker and a managed project is
		// reached by scripts, cron and ssh without a tty as well as by a
		// person; --ask is the owner asking for the confirmations back, which
		// is never a licence to skip one.
		//
		// A coding agent's session carries a marker and keeps every
		// confirmation below; an unmanaged project reads managed false and
		// keeps them too. The gate's own admission (admitted) is untouched:
		// where the gate judged and admitted the document, the confirmations
		// below were already the gate's own and were not asked again.
		fmt.Fprintf(noteTo, "note: %s\n", what)
	} else if !admitted {
		// A publish that raises a ceiling, removes one or widens the model list
		// is the widening the settings commands keep for the project's own hand.
		// At a terminal it is said and written; with none (cron, CI) only the
		// release's migration is written, and the owner's own update publishes
		// the rest. The account the owner just chose with the command they typed
		// is written either way (D2097), and so is a grant (D1542), except that
		// a command with no terminal publishes only what it names (D4960).
		if loosening := m.loosening(); len(loosening) > 0 {
			// Only the --json the person typed is no person: the internal runs of
			// settings set, accounts add and repos add set c.JSON themselves and
			// still publish at a terminal (D4460).
			terminal := stdinIsTerminal(cmd.InOrStdin())
			typedJSON := boolFlag(cmd, "json")
			if terminal && !typedJSON {
				fmt.Fprintf(w, "%s\n", m.looseningWhy(loosening))
				if ask {
					if err := confirmStageWrite(cmd, m.lc, restoreAsk(c, true), managed, yes, m.what()); err != nil {
						return err
					}
				}
			} else if narrow := !terminal && c.Agent == "" && m.named; narrow || !(m.grantOnly(loosening) || (ownerHand && m.accountChoiceOnly(loosening))) {
				fix := "run " + selfCommand() + " update at a terminal"
				cause, cc := "a widening needs a terminal", c
				if terminal {
					cause = "a widening needs no --json"
					cc.Terminal, cc.JSON, cc.Ask = false, false, false
				}
				if !(narrow && m.cutToNamed(w, cause, fix, ownerHand)) && !m.cutTo(w, cause, fix, fix+" to publish them") {
					return nil
				}
				if err := quietly(cmd, logTo, func() error {
					return confirmOwnWrite(cmd, m.lc, restoreAsk(cc, ask && !terminal), managed, yes, m.what())
				}); err != nil {
					return err
				}
			}
		} else if err := quietly(cmd, logTo, func() error {
			return confirmOwnWrite(cmd, m.lc, restoreAsk(c, ask), managed, yes, what)
		}); err != nil {
			return err
		}
	}
	if err := m.write(ctx); err != nil {
		return err
	}
	// The file half of the map's migration, after the node's own write (U1b,
	// R14): the map the project serves is repo_images from here on, and the
	// local config is rewritten into the member the node now carries.
	if err := m.writeLocalImageMap(cmd); err != nil {
		return err
	}
	if err := m.writeLocalPoolPrincipals(cmd); err != nil {
		return err
	}
	// After everything that can still refuse: the file takes an engine only
	// when this same apply goes on to record the generation, so no update takes
	// twice. A node written with no take is harmless: the file is still stale
	// and the next update takes.
	if err := m.takeNow(); err != nil {
		return err
	}
	if err := m.recordGeneration(ctx, cmd); err != nil {
		return err
	}
	// The import rides on the confirmation the node's write has just taken:
	// this run is publishing the node the local config states, and the block's
	// home is now the file, so it is written there in the run the operator
	// confirmed rather than left for the next one.
	return m.importPolicyNodeCloneURLs(w)
}

// inflightAnswer is what a door does about the runs a node write finds in
// flight over it (refuseRunsInFlight).
type inflightAnswer int

const (
	// inflightAsk refuses the write without --yes and tells the operator to
	// wait for the runs: the answer of the door that is NOT the whole upgrade,
	// where the person is in the middle of something else and a node of theirs
	// is being published, and the refusal costs them nothing the HARD RULE
	// promises them because the one command the upgrade is stays `fugaro
	// update`. No door passes it since U4 retired the second one — the answer
	// is kept, and kept first, because it is the enum's zero value: a door that
	// forgot to pass one refuses the write rather than making it, and of the
	// two that is the safe side.
	inflightAsk inflightAnswer = iota
	// inflightQuiet writes and says nothing about the runs. `fugaro update` is
	// the whole upgrade, and the owner's ruling of 2026-11-09 is that it is
	// safe while runs are in flight, always: stopping every running job to
	// update is unacceptable for one developer and impossible for a team of ten
	// or twenty. The audit that establishes it is
	// docs/design/update-in-flight.md.
	//
	// The count is not the stage's to print either. The door prints it once,
	// itself, before the first stage (update_in_flight.go's
	// announceRunsInFlight) — a door line and a stage line about the same runs
	// would be the two readings of one fact this package keeps collapsing into
	// one, and the door's is the one that can say what the update as a whole
	// does, which is what the person deciding whether to update now needs.
	//
	// It is the owner's own session's alone: a coding agent's session keeps the
	// refusal (refuseRunsInFlight), because every ruling widens the person's
	// session and never a marker's. And it is `fugaro update`'s alone, which is
	// why it is not what every door into the stage passes (inflightManaged):
	// `fugaro setup` and the composite doors reach this stage too, and the
	// ruling is about the one command the whole upgrade is.
	inflightQuiet
	// inflightManaged is the answer the doors that are not `fugaro update` had
	// before 2026-11-09, kept for them: the owner's ruling of 2026-11-06 is
	// that a managed project's policy write is never refused for the runs in
	// flight — with up to twenty cloud runs running the refusal fired nearly
	// every time and left the owner unable to apply a policy at all — so the
	// count is printed as a note and the write proceeds. Every other session,
	// a project that is not managed and a coding agent's session included, is
	// refused without --yes.
	//
	// It is `fugaro setup`'s and the composite doors' — `fugaro accounts add`,
	// `accounts rm` and `accounts switch` converge the same stages through
	// stagesNamed (spec §2.5 rule 2) and none of them is the update door, so
	// none gets the update door's answer, and the update door's own line
	// (announceRunsInFlight) is not one of theirs. What they keep is what they
	// had, which is this.
	inflightManaged
)

// refuseRunsInFlight is the guard a door holds before a node write: a run that
// is mid-flight read the policy this write replaces, so the door that is not
// the whole upgrade refused it without --yes, and --yes was the way past it
// once the operator had read what the write does (the same reading `publish
// --delete` has). A run
// that writes no node — D854's re-seed alone, or the generation record alone —
// asks nothing: no run in flight reads this machine's file.
//
// The answer is the door's and not this function's (inflightAnswer): the update
// door passes inflightQuiet, which reads no count at all and returns before the
// write, so `fugaro update` neither refuses nor tells anybody to wait. What it
// does instead — the note it prints, and the one step of it that can still
// bind a run in flight — is update_in_flight.go's. inflightManaged is the other
// ruling (2026-11-06), kept for the doors that are not the update door: a
// managed project's own session is told the count and writes.
//
// A coding agent's session is not the session any of this is about (c): every
// ruling widens the person's own session and never a marker's, so a marker gets
// the refusal whatever its door passes. It is the same scoping the managed
// case's own sentence had (2026-11-06), kept after that sentence was, and the
// gate is what a marker's update is judged by in any case — a session the gate
// refuses never reaches this call.
func (m *policyMigration) refuseRunsInFlight(ctx context.Context, yes bool, answer inflightAnswer, managed bool, c initflow.Conditions, w io.Writer) error {
	if !m.writesNode() {
		return nil
	}
	// inflightQuiet is the one answer that reads nothing: the update door has
	// already read the count for its own line (announceRunsInFlight), and a
	// count that cannot be read is silence there rather than a refusal of the
	// one command the upgrade is.
	if answer == inflightQuiet && c.Agent == "" {
		return nil
	}
	inflight, err := runsInFlight(ctx, m.db, m.lc)
	if err != nil {
		return err
	}
	if inflight == 0 {
		return nil
	}
	if answer == inflightManaged && managed && c.Agent == "" {
		fmt.Fprintf(w, "%d run(s) are in flight and a run whose model calls go through the credentials service reads the new policy on its next call\n", inflight)
		return nil
	}
	if yes {
		return nil
	}
	return userErr("%d run(s) are in flight: a run that is mid-flight read the policy this migration would rewrite, so it is refused while they run; wait for them (fugaro runs ls), then repeat it", inflight)
}

// writesNode is whether this run's confirmation ends in a write to the published
// node: the migration, the publish, or both in one write.
func (m *policyMigration) writesNode() bool { return m.moved != nil || m.pub != nil }

// raisesVersion is whether the write this run holds moves the published node's
// version: the walk across versions does, and the step that runs at a version
// rather than across two — AB8a's rewrite of a budget mode the vocabulary
// dropped — does not. The two credentials rules around the write are what ask
// it (credentialsMoveHeld, credentialsResolveBeforeRaise): they exist because
// the node's version and the process reading it move together, and a node
// rewritten at the version it already has asks no service to be replaced for
// it, which is the whole of what D3025 buys (no bump, no image rebuilt).
func (m *policyMigration) raisesVersion() bool {
	return m.moved != nil && m.from != projectpolicy.Version
}

// sameVersion is whether this run's write is the one step that runs at a
// version rather than across two (projectpolicy.Migrate's own answer for a node
// at this version whose budget mode says the word the vocabulary dropped). It
// is read off the node's version and not off the changes, because the version
// is what the write is: a node already at this version can only change through
// that step, so the number and the write are one fact.
func (m *policyMigration) sameVersion() bool {
	return m.moved != nil && m.from == projectpolicy.Version
}

// admitsNoRepository is whether the document this publish would write admits no
// repository at all, which is the node that stops every run of the project
// before it starts. It is asked of the built publish and not of the local
// config: the allow-list a publish writes also carries what the shared config's
// repositories add and the entries a node already had, and a confirmation keyed
// on the file alone would refuse a write whose allow-list is not empty.
func admitsNoRepository(p *policyPublish) bool { return p != nil && len(p.pol.AllowRepos) == 0 }

// what names this run's write as the confirmation and the outcome read it: the
// migration and the publish are one write and are worded as one, and either
// alone is worded as itself.
func (m *policyMigration) what() string {
	switch {
	case m.firstPublish:
		return "this writes the project's first published policy node, from your local config"
	case m.moved != nil && m.pub != nil:
		return "this rewrites the published policy node in place, carrying the migration and what your local config states"
	case m.pub != nil:
		return policyPublishWhat
	default:
		return policyMigrationWhat
	}
}

// payload is the document this stage writes: the publish's, when the local
// config states something the node does not carry — built on the migrated node
// when a migration is pending too, so the one write carries both — and the
// migrated node otherwise.
func (m *policyMigration) payload() []byte {
	if m.pub != nil {
		return m.pub.body
	}
	return m.moved
}

// doneDetail is the line both doors report the write with.
func (m *policyMigration) doneDetail() string {
	switch {
	case m.refused != "" && !m.writesNode():
		return "left the policy node as it is: " + m.refused
	case m.refused != "":
		return fmt.Sprintf("migrated the published policy from version %d to %d in place, without the local edits: %s", m.from, projectpolicy.Version, m.refused)
	case m.partial:
		return "published only what this command changed"
	case m.firstPublish:
		return "published the project's first policy node, carrying what the local config states"
	case m.sameVersion() && m.pub != nil:
		return "rewrote the published policy node in place, with what the local config states"
	case m.moved != nil && m.pub != nil:
		return fmt.Sprintf("migrated the published policy from version %d to %d in place, with what the local config states", m.from, projectpolicy.Version)
	case m.pub != nil:
		return "published the node the local config states"
	case m.generations != nil:
		return fmt.Sprintf("re-seeded %s from the published policy node", m.path)
	case m.sameVersion():
		return fmt.Sprintf("rewrote the published policy node in place: %s", m.changes[0].Changed)
	case m.writesNode():
		return fmt.Sprintf("migrated the published policy from version %d to %d in place", m.from, projectpolicy.Version)
	case len(m.importCloneURLs) > 0:
		return fmt.Sprintf("imported the published policy node's clone_urls block into %s", m.path)
	default:
		return fmt.Sprintf("recorded the published policy's generation in %s", m.path)
	}
}

// recordGeneration is the tail of every write this stage makes: the generation
// this machine's file is written from, written into the file. A run that wrote
// the node records the generation it wrote — read back and checked against the
// document, never assumed (recordPublishedGeneration) — and a run that wrote no
// node records the generation the node it already agrees with is at (m.record).
// The record belongs to the agreement between the file and the node rather than
// to the write: a record left behind at an older generation is what refuses the
// operator's own next edit, and hands them a re-seed that reverts it.
//
// It is a no-op for a run with nothing of its own to record, which is the run
// whose file already records the generation the node is at.
func (m *policyMigration) recordGeneration(ctx context.Context, cmd *cobra.Command) error {
	if m.stale {
		return nil
	}
	w := m.detailOr(cmd.OutOrStdout())
	if m.writesNode() {
		// The node the run built is handed on so the record of what it removed
		// can be cleared in the same write of the file (published, nil for a run
		// that migrated a node and published none).
		var published *projectpolicy.Policy
		if m.pub != nil {
			published = m.pub.pol
		}
		return recordPublishedGeneration(ctx, w, m.db, m.lc, m.path, m.payload(), published)
	}
	if m.record == "" {
		return nil
	}
	// The node already lacks what it lacks: a removal another machine made first
	// is spent, and would delete a later entry of that name.
	return policyGenerationRecordOf(w, m.path, m.lc, m.record, m.node)
}

// takeNow runs the plan's take; a plan that was cut has none.
func (m *policyMigration) takeNow() error {
	if m.take == nil {
		return nil
	}
	return m.take()
}

// detailOr is where the generation record's line goes: the update's detail stream
// when the stage set one, else w.
func (m *policyMigration) detailOr(w io.Writer) io.Writer {
	if m.detail != nil {
		return m.detail
	}
	return w
}

// confirmReseed is D854's remedy: the operator reads the three-way state and, on
// confirming it, gets this machine's local config re-seeded from the published
// node — backed up first — instead of the node being overwritten with what the
// older file says. A migration pending beside it is carried out afterwards,
// because the re-seed has just made the file the node's own, so writing the
// migrated node no longer replaces anything a newer publish decided.
//
// admitted is policyMigrationConfirm's (M1, D1016): a re-seed that carries a
// pending migration with it does write the node (writesNode), and that node is
// the document the gate judged — the move of this machine's file is the same
// kind of write as the local config an admitted installation apply writes
// afterwards. A bare re-seed never reaches here admitted: nothing is published,
// so there is no document for a verdict to be about, and the gate keeps the
// session's own refusal for it.
//
// The confirmation is confirmStageWrite's, the same one the node's own write
// takes: the file the re-seed replaces is backed up beside it, so nothing is
// lost and nothing secret is written, and a person at their own terminal
// answers it by having read the three-way state above (nothing is typed, T7).
func (m *policyMigration) confirmReseed(ctx context.Context, cmd *cobra.Command, c initflow.Conditions, managed, yes bool, w io.Writer, admitted bool) error {
	m.printGenerationState(w)
	if !admitted {
		if err := quietly(cmd, m.logTo, func() error {
			return confirmOwnWrite(cmd, m.lc, c, managed, yes, policyReseedWhat)
		}); err != nil {
			return err
		}
	}
	written, kept, err := applyPolicyReseed(cmd, m.path, m.lc, m.node, m.reseedDrift(), m.wroteOver)
	if err != nil {
		return err
	}
	// The file keeps the change this run's own write made (m.wroteOver), so the
	// member that write set is not the node's yet and the step it owed is owed:
	// the caller reports it as such rather than as a policy the node carries.
	m.keptOwnEdit = kept
	fmt.Fprintf(w, "re-seeded %s from the published policy node: %s\n", m.path, strings.Join(written, ", "))
	if !m.writesNode() {
		// Nothing was written to the node, so the generation recorded is the one
		// the file's policy keys now come from: the node as this run read it, and
		// nothing of this run's own may move it. There is no node write for
		// Verify to read back either, which is the whole of what it asks
		// (writesNode): a re-seed that carries a migration with it does write the
		// node and is verified like any other write.
		if m.stale {
			return m.importPolicyNodeCloneURLs(w)
		}
		if err := m.takeNow(); err != nil {
			return err
		}
		if err := policyGenerationRecord(m.detailOr(w), m.path, m.lc, m.generations.published); err != nil {
			return err
		}
		return m.importPolicyNodeCloneURLs(w)
	}
	if err := m.write(ctx); err != nil {
		return err
	}
	if err := m.writeLocalImageMap(cmd); err != nil {
		return err
	}
	if err := m.writeLocalPoolPrincipals(cmd); err != nil {
		return err
	}
	// The migration is the write that moved the generation: the one recorded is
	// the node this run has just written, read back, and not the one the file was
	// re-seeded from — recording the generation the node was at before the write
	// would leave the file refusing the operator's own next edit against the node
	// this very run wrote.
	if err := m.takeNow(); err != nil {
		return err
	}
	if err := m.recordGeneration(ctx, cmd); err != nil {
		return err
	}
	return m.importPolicyNodeCloneURLs(w)
}

// printGenerationState is D854's three-way state: what this machine's config was
// written from, what the published node is now, and the members the two differ
// on — the ones a re-seed writes back.
func (m *policyMigration) printGenerationState(w io.Writer) {
	fmt.Fprintf(w, "%s has moved past the generation this machine's config was written from, so publishing from here would replace it with an older file: %s\n",
		projectpolicy.PathShared(), m.generations.text())
	printReseedDrift(w, m.drift)
	fmt.Fprintf(w, "  re-seeding writes the published node's values into %s instead (the file is backed up first); publishing stays yours to do afterwards\n", m.path)
}

// cutForRefusal turns this plan into withoutEdit's write for a caller the
// access gate refused with err, and prints the one warning. It reports whether
// a node write is left.
func (m *policyMigration) cutForRefusal(w io.Writer, err error) bool {
	cause := "the caller could not be read"
	if strings.Contains(err.Error(), "needs admin") {
		cause = "you are not a project admin"
	}
	return m.cutTo(w, cause, "a project admin's "+selfCommand()+" update migrates it", "ask a project admin to publish them")
}

// cutTo turns this plan into withoutEdit's write for cause and prints the one
// warning, ending in fixLeft when nothing is left to write and fixMigrated
// when the migration is. It reports whether a node write is left.
func (m *policyMigration) cutTo(w io.Writer, cause, fixLeft, fixMigrated string) bool {
	next := m.withoutEdit()
	if next == nil {
		*m = policyMigration{refused: cause}
		fmt.Fprintf(w, "warning: the policy node is left as it is: %s; %s\n", cause, fixLeft)
		return false
	}
	next.refused = cause
	*m = *next
	fmt.Fprintf(w, "warning: the policy node is migrated without your local edits: %s; %s\n", cause, fixMigrated)
	return true
}

// withoutEdit is the write left to a caller the access gate refuses: the
// release's migration of the published node plus the two mobile constants, and
// nothing from the local config (no publish, no derived member, no re-seed). It
// is nil when there is no migration, or when the migrated node needs a block
// only the local config can derive (policyNodeNeedsDerived).
//
// A file behind the node's generation records nothing (path empty): recording
// the node it did not read would make its older keys look like the node's own.
// Nor does a plan that took an engine, which this write leaves out of the file.
func (m *policyMigration) withoutEdit() *policyMigration {
	if m.moved == nil || m.raw == nil {
		return nil
	}
	node, err := releaseConstants(m.raw)
	if err != nil {
		return nil
	}
	moved, changes, err := projectpolicy.Migrate(node)
	if err != nil || len(changes) == 0 || policyNodeNeedsDerived(moved, m.from) {
		return nil
	}
	out := &policyMigration{lc: m.lc, db: m.db, etag: m.etag, from: m.from, moved: moved, changes: changes,
		identities: m.identities, raw: m.raw, path: m.path, recorded: m.recorded, importCloneURLs: m.importCloneURLs, detail: m.detail, behind: m.behind}
	if m.generations != nil || len(m.tookEngines) > 0 {
		out.path, out.importCloneURLs = "", nil
	}
	return out
}

// releaseConstants is the published node with the members a release adds from no
// config: the two mobile constants, where the node lacks them.
func releaseConstants(node []byte) ([]byte, error) {
	for _, member := range []struct {
		key string
		v   any
	}{
		{mobileKey, projectpolicy.DefaultMobile()},
		{projectpolicy.MobileCrashReportsKey, projectpolicy.MobileCrashReportsForPublish(nil)},
	} {
		if b, was, err := jsonMember(node, member.key); err == nil && was && !projectpolicy.IsNull(b) {
			continue
		}
		var err error
		if node, err = patchPolicyJSON(node, member.key, member.v); err != nil {
			return nil, err
		}
	}
	return node, nil
}

// policyNodeNeedsDerived is whether a node, judged from the node alone, needs a
// block a publish derives from the local config and does not carry it: an
// allow-list that reaches Bitbucket with no token block, or an account named
// with no accounts block. The local config is never asked: the caller this
// guards controls it. from is the published node's version: from
// ShapeFreeFloor up the migration leaves the Bitbucket block as the node had it.
func policyNodeNeedsDerived(raw []byte, from int) bool {
	p, _, err := projectpolicy.Decode(raw)
	if err != nil || p == nil {
		return true
	}
	if from < projectpolicy.ShapeFreeFloor && p.BitbucketToken == nil && p.BitbucketTokens == nil {
		for _, pattern := range p.AllowRepos {
			if seg, _, _ := strings.Cut(pattern, "/"); matchesSegment(seg, "bitbucket") {
				return true
			}
		}
	}
	if len(p.Accounts) > 0 {
		return false
	}
	if p.DefaultClaudeAccount != "" && p.DefaultClaudeAccount != config.DefaultClaudeAccount {
		return true
	}
	for _, name := range p.ClaudeAccountStages {
		if name != "" && name != config.DefaultClaudeAccount {
			return true
		}
	}
	return p.ModelRouting != nil && len(p.ModelRouting.Pools) > 0
}

// matchesSegment is one allow-list segment against a value: "*" within a
// segment never crosses a "/", as projectpolicy.MatchRepo reads it.
func matchesSegment(pattern, value string) bool {
	ok, err := path.Match(pattern, value)
	return err == nil && ok
}

// derivedMembers is the top-level members the node gained on the way from raw
// to moved: what the publisher's own derivations added. It is read off the two
// documents rather than tracked as the derivation runs, because Migrate itself
// adds members too (the version) and the diff has to say which is which.
func derivedMembers(moved, raw []byte) []string {
	var out []string
	for _, key := range []string{bitbucketTokenKey, projectpolicy.BitbucketTokensKey, bitbucketAPIRootsKey, verifierAccountsKey} {
		before, was, err := jsonMember(raw, key)
		if err == nil && was && !projectpolicy.IsNull(before) {
			continue
		}
		now, is, err := jsonMember(moved, key)
		if err == nil && is && !projectpolicy.IsNull(now) {
			out = append(out, key)
		}
	}
	return out
}

const (
	bitbucketTokenKey    = "bitbucket_token"
	bitbucketAPIRootsKey = "bitbucket_api_roots"
	verifierAccountsKey  = "verifier_accounts"
	accountsKey          = "accounts"
	allowReposKey        = "allow_repos"
	mobileKey            = "mobile"
	policyMigrationWhat  = "this rewrites the published policy node in place"
	policyPublishWhat    = "this rewrites the published policy node in place, from your local config"
	policyReseedWhat     = "this re-seeds your local config from the published policy node"
	policyCloneURLsWhat  = "this imports the published policy node's clone_urls block into your local config, which becomes the block's source from then on"
	policyNoDBReason     = "the project's config names no Firebase budget backend, so there is no published policy node to read"
)

// withDerivedMembers patches into the node the members a publish would have
// derived from the project's local config and the node cannot state — the
// bitbucket_token block, the typed bitbucket_tokens key, the
// bitbucket_api_roots allow-list, the verifier_accounts list and the accounts
// block — using the publisher's own functions (DeriveBitbucketTokenFor,
// DeriveBitbucketTokens, DeriveOwnAccounts, and the config's
// bitbucket_api_roots and verifier_accounts, which the publisher copies). The
// returned node is the input byte for byte when there was nothing to add.
//
// It runs whether or not the migration would have refused, and before it: a
// version-3 node whose job shape mounts the project's Bitbucket credential is
// refused by Migrate (the block that credential is bounded by is derived at
// publish, and a step whose only input is the node cannot state it), but a node
// with no job shape mounting the token migrates cleanly without the block — and
// the migrated node is then read by every run of the project, where a block a
// publish would have written is missing and the project's Bitbucket runs fail
// closed. Both are the same omission and get the same answer.
//
// A member the node already carries is never rewritten: the block is the
// node's, and the owner may have narrowed its allow-list by hand. The error is
// the derivation's own (the config's allow_data_to cannot become a policy
// entry), and it is the caller's to place: only a write that would carry the
// block — a pending migration — is stopped by it, because a node that is not
// migrated derives nothing and so needs nothing.
//
// identities is the half of the typed tokens the file does not state (R12), and
// it is read by the caller from the creds state store rather than here, because
// the same read answers the drift comparison and the write's verification too.
//
// The accounts derivation takes the node's own allow_repos (nodeAllowRepos), so
// an account whose allow_data_to is a workspace pattern (D3937) is carried as
// the pattern the allow-list qualifies its owner with (D3934, R3) rather than
// dropped. The derivation's warnings are returned for the caller to print: an
// owner nothing qualifies is left out of the block, and the operator reads why.
func withDerivedMembers(raw []byte, lc *localcfg.Config, identities map[string]string) ([]byte, []string, error) {
	carries := func(key string) bool {
		before, was, err := jsonMember(raw, key)
		return err == nil && was && !projectpolicy.IsNull(before)
	}
	node := raw
	var warns []string
	if !carries(bitbucketTokenKey) {
		token, err := projectpolicy.DeriveBitbucketTokenFor(lc.PolicyRepos(), lc.ProjectSecrets)
		if err != nil {
			return raw, nil, userErr("%v", err)
		}
		if token != nil {
			if node, err = patchPolicyJSON(node, bitbucketTokenKey, token); err != nil {
				return raw, nil, userErr("deriving the policy's %s block from %s: %v", bitbucketTokenKey, lc.Name, err)
			}
		}
	}
	// The typed tokens are the other half of the same file and travel the same
	// way (R5): the records are in the config and the identities are in the
	// creds state store, and a node the migration rewrote without the key is a
	// node whose runs cannot tell one token's coverage from another's.
	if !carries(projectpolicy.BitbucketTokensKey) {
		tokens, err := projectpolicy.DeriveBitbucketTokens(lc.BitbucketTokens, identities)
		if err != nil {
			return raw, nil, userErr("%v", err)
		}
		if tokens != nil {
			if node, err = patchPolicyJSON(node, projectpolicy.BitbucketTokensKey, tokens); err != nil {
				return raw, nil, userErr("deriving the policy's %s key from %s: %v", projectpolicy.BitbucketTokensKey, lc.Name, err)
			}
		}
	}
	if !carries(bitbucketAPIRootsKey) && len(lc.BitbucketAPIRoots) > 0 {
		var err error
		if node, err = patchPolicyJSON(node, bitbucketAPIRootsKey, lc.BitbucketAPIRoots); err != nil {
			return raw, nil, userErr("carrying %s's %s allow-list into the policy: %v", lc.Name, bitbucketAPIRootsKey, err)
		}
	}
	// The verifier list travels the same way and is copied for the same reason:
	// it reaches the service through this node, so a node the migration rewrote
	// without it would be a route the owner named and that the credentials
	// stage can no longer read (C3.9g3, D1075). A config silent about the list
	// states none — which is the node's own answer, and the node is what is
	// being migrated — so only a written list is carried.
	if !carries(verifierAccountsKey) && lc.VerifierAccounts != nil && len(*lc.VerifierAccounts) > 0 {
		var err error
		if node, err = patchPolicyJSON(node, verifierAccountsKey, *lc.VerifierAccounts); err != nil {
			return raw, nil, userErr("carrying %s's %s verifier list into the policy: %v", lc.Name, verifierAccountsKey, err)
		}
	}
	// The mobile block is carried for the reason the policy stage compares it:
	// a node this migration writes without one is
	// a difference the very next run publishes, so a migrated node states
	// the defaults a publish would (MobileForPublish).
	if !carries(mobileKey) {
		var err error
		if node, err = patchPolicyJSON(node, mobileKey, projectpolicy.DefaultMobile()); err != nil {
			return raw, nil, userErr("carrying the policy's %s block into %s: %v", mobileKey, lc.Name, err)
		}
	}
	// The app's crash-report switch travels beside the block for the same
	// reason (D731, D738): a node this migration writes without the key is a
	// difference the very next run publishes, and until that run the switch
	// reads off (MobileCrashReportsOn), so a migrated node states the default a
	// publish would (MobileCrashReportsForPublish).
	if !carries(projectpolicy.MobileCrashReportsKey) {
		var err error
		if node, err = patchPolicyJSON(node, projectpolicy.MobileCrashReportsKey, projectpolicy.MobileCrashReportsForPublish(nil)); err != nil {
			return raw, nil, userErr("carrying the policy's %s key into %s: %v", projectpolicy.MobileCrashReportsKey, lc.Name, err)
		}
	}
	// The accounts block is the same case one member over (D3800, R5): a publish
	// DERIVES it from the file — each account's own
	// claude_accounts.<name>.allow_data_to, qualified by the provider of its
	// repositories entry (DeriveOwnAccounts) — and no key of the file states it,
	// so a node this migration writes without one is a difference the very next
	// run publishes. That run takes the publish path, which rebuilds every member
	// from the file, and the node's own members go with it: the allow-list an
	// owner narrowed by hand in bitbucket_api_roots is replaced by this machine's
	// (the rule above, one door over). Carrying the derivation is what keeps a
	// migration the node's own where the node states something, and a block the
	// node already carries is never rewritten, for the reason the four above are
	// not.
	if !carries(accountsKey) {
		accounts, w, err := projectpolicy.DeriveOwnAccountsAdmitting(lc.ClaudeAccounts, lc.ProjectSecrets, lc.PolicyRepos(), nodeAllowRepos(raw))
		warns = w
		if err != nil {
			return raw, nil, userErr("%v", err)
		}
		if accounts != nil {
			if node, err = patchPolicyJSON(node, accountsKey, accounts); err != nil {
				return raw, nil, userErr("deriving the policy's %s block from %s: %v", accountsKey, lc.Name, err)
			}
		}
	}
	return node, warns, nil
}

// nodeAllowRepos is the allow-list the node bytes carry: the list a workspace
// pattern in a derived accounts block is qualified by (D3934, R3). It is read
// off the document being migrated and not off the config, because the config
// holds no project allow_repos (F15) — the node is where it lives. A node that
// states none answers nil, which is the derivation's no-allow-list case.
func nodeAllowRepos(raw []byte) []string {
	b, ok, err := jsonMember(raw, allowReposKey)
	if err != nil || !ok {
		return nil
	}
	var list []string
	if err := json.Unmarshal(b, &list); err != nil {
		return nil
	}
	return list
}

// What `fugaro update` says when it leaves the policy step undone (R8, R20): the
// node is never written, and nothing else stops. It names update because
// `fugaro apply` runs recorded steps only, and this one may have no record.
const (
	policyMovedLine = "the published policy changed during this update, so this update did not write it; run fugaro update again"
	policyMovedTodo = "run `fugaro update` again: the policy was not written"
)

// policyOwedError marks a refusal of the policy write that an update with a
// pinned project config leaves owed instead of failing on. Every other door
// keeps the refusal as it is.
type policyOwedError struct {
	kind string
	err  error
}

func (e *policyOwedError) Error() string { return e.err.Error() }
func (e *policyOwedError) Unwrap() error { return e.err }

// write puts the migrated node back with the ETag it was read at. A concurrent
// writer — another publish, a hand edit through the console — makes the
// precondition fail, and that is a refusal, not a retry: the run showed a diff
// of the node this write replaces, and a write that suppressed a change
// nobody read would be exactly the unasked rewrite `--delete` exists to avoid.
func (m *policyMigration) write(ctx context.Context) error {
	if err := m.db.PutIfMatch(ctx, projectpolicy.PathShared(), m.etag, json.RawMessage(m.payload())); err != nil {
		if errors.Is(err, rtdb.ErrPrecondition) {
			return &policyOwedError{kind: policyMovedLine, err: userErr("%s changed since this %s read it; nothing was written, run %s again",
				projectpolicy.PathShared(), m.writeName(), selfCommand()+" update")}
		}
		return dbErr(m.lc, err, true)
	}
	return nil
}

// writeName is what the ETag refusal calls the write that lost the race: the
// migration's own name when it is a migration, and the publish's otherwise.
func (m *policyMigration) writeName() string {
	if m.moved != nil {
		return "migration"
	}
	return "publish"
}

// print is the one confirmation diff: what each step changes, what stays as it
// was, what had to come from the local config, and — when the node mounts the
// project's Bitbucket credential and no block could be derived — the republish
// that is still the operator's move (Migrate's own note, passed through rather
// than worded a second time here).
func (m *policyMigration) print(w io.Writer) {
	m.printWarns(w)
	m.printBody(w)
}

// show is print for the run's own screen. After a config command the diff is
// the run's account and goes to the log; the derivation's warnings, what
// printKept names and a widening's whole diff stay where the person reads them.
func (m *policyMigration) show(w io.Writer) {
	if m.logTo == nil || len(m.loosening()) > 0 {
		m.print(w)
		return
	}
	m.printWarns(w)
	m.printKept(w)
	m.printBody(m.logTo)
}

// quietly runs a confirmation whose note, after a config command, belongs in
// the log: the person just typed the command it confirms.
func quietly(cmd *cobra.Command, to io.Writer, f func() error) error {
	if to == nil {
		return f()
	}
	prev := cmd.OutOrStdout()
	cmd.SetOut(to)
	defer cmd.SetOut(prev)
	return f()
}

func (m *policyMigration) printWarns(w io.Writer) {
	// The accounts derivation's warnings (T6) are printed beside the diff, one
	// line each: an account whose workspace pattern no allow_repos entry
	// qualifies is left out of the block this write carries, and the operator
	// reads why rather than finding a credential silently narrower. The two
	// halves of one write — the members the migration derives and the node the
	// publish builds — are deduplicated, so a warning both would make prints once.
	warns := append([]string{}, m.derivedWarns...)
	if m.pub != nil {
		warns = append(warns, m.pub.warns...)
	}
	slices.Sort(warns)
	for _, line := range slices.Compact(warns) {
		fmt.Fprintln(w, line)
	}
}

func (m *policyMigration) printBody(w io.Writer) {
	if m.moved != nil {
		// A patch that drops an engine names it in its own line.
		kept := "; nothing is removed"
		if len(m.enginesDropped) > 0 {
			kept = ""
		}
		if m.sameVersion() {
			// The step runs at the version rather than across two (AB8a): the
			// node's number does not move, so a line naming two versions would
			// be a diff of a change that is not there.
			fmt.Fprintf(w, "%s: rewritten in place at version %d%s\n",
				projectpolicy.PathShared(), m.from, kept)
		} else {
			fmt.Fprintf(w, "%s: published (version %d) and rewritten in place as version %d%s\n",
				projectpolicy.PathShared(), m.from, projectpolicy.Version, kept)
		}
		for _, ch := range m.changes {
			head := fmt.Sprintf("%d to %d: %s", ch.From, ch.To, ch.Changed)
			if ch.From == ch.To {
				// The step that runs at a version says what it changed without
				// the two numbers that would read as a version move (AB8a).
				head = ch.Changed
			}
			fmt.Fprintf(w, "  %s\n", head)
			kept := make([]string, 0, len(ch.Kept))
			for _, name := range ch.Kept {
				if !slices.Contains(m.derived, name) {
					kept = append(kept, name)
				}
			}
			if len(kept) > 0 {
				fmt.Fprintf(w, "    kept as it is: %s\n", strings.Join(kept, ", "))
			}
			m.printChangeNote(w, ch)
		}
		if len(m.derived) > 0 {
			fmt.Fprintf(w, "  derived from the project's local config, as a publish derives them: %s\n", strings.Join(m.derived, ", "))
		}
	}
	if m.pub != nil {
		if m.firstPublish {
			printFirstPublishDiff(w, m.pub.drift, m.pub.sources)
		} else {
			printPolicyPublishDiff(w, m.pub.drift, m.pub.sources)
		}
		// A pool this file states that the node cannot carry is neither written
		// nor dropped in silence (D2608): the line names it and says what it
		// needs, asked of the publisher's own function so the line and the
		// omission cannot part company — the call the explicit door's own diff
		// makes (printPolicyDiff). It is printed here rather than carried as a
		// drift row because such a pool can never reach the node: a row that
		// reported it would fire on every run of `fugaro update` and never
		// converge, which is the second command the HARD RULE forbids.
		m.printUnpublishedPools(w)
		if m.pub.adopted {
			// D854's other half: an installation that records no generation has
			// no baseline to compare against, so this run adopts the node it is
			// publishing from instead of asking a question with no information in
			// it — and it says so, because "adopted" is what the operator has to
			// know to read the record that appears in their file afterwards.
			fmt.Fprintf(w, "  this machine's config records no generation for its policy keys, so this run adopts the one it publishes as the generation the file is written from\n")
		}
	}
	if m.record != "" {
		fmt.Fprintf(w, "%s carries what the local config states, so nothing is published; this run records its generation (%s) in %s, which is what the next edit of the config is read against\n",
			projectpolicy.PathShared(), m.record, m.path)
	}
	// The names the map's migration dropped (R1) are printed with the diff, so
	// the operator reads what the write leaves out before confirming it: each is
	// a repository no enrolled repository of the project has, and no job reached
	// its mapping before the migration either.
	m.printDropped(w)
	m.printPoolsGiven(w)
}

func (m *policyMigration) printChangeNote(w io.Writer, ch projectpolicy.Change) {
	if ch.Note != "" && !slices.Contains(m.derived, bitbucketTokenKey) {
		fmt.Fprintf(w, "    %s\n", ch.Note)
	}
}

func (m *policyMigration) printUnpublishedPools(w io.Writer) {
	if m.pub == nil {
		return
	}
	_, lines := publishedCraftPools(m.lc, m.node, m.pub.pol.CraftCredentials)
	for _, line := range lines {
		fmt.Fprintln(w, line)
	}
}

func (m *policyMigration) printDropped(w io.Writer) {
	for _, line := range m.dropped {
		fmt.Fprintln(w, line)
	}
}

// printKept is what no publish may drop in silence: the pools the node cannot
// carry, the repositories the map migration leaves out, and a migration's note
// that republishing is still the operator's move.
func (m *policyMigration) printKept(w io.Writer) {
	if m.moved != nil {
		for _, ch := range m.changes {
			m.printChangeNote(w, ch)
		}
	}
	m.printUnpublishedPools(w)
	m.printDropped(w)
}

// writeLocalImageMap rewrites this machine's local config as the map's
// migration leaves it (U1b, R14): the old member gone, the new one stated, and
// the file backed up first (userSave, the rule every writer of this file
// follows). It is the file half of the same run that published repo_images —
// the node keeps image_map until the step after the credentials service removes
// it (D3376 as amended), while nothing but this file reads the local member, so
// the file drops it in the run that rewrote the node.
//
// The node's write lands first and this write is not conditional on it, which
// is why it is called after it: a file rewritten while the node's write was
// refused would leave the project serving the old map with no repo_images
// anywhere, and the run's error would be about a write the operator can retry.
func (m *policyMigration) writeLocalImageMap(cmd *cobra.Command) error {
	if m.next == nil || m.path == "" {
		return nil
	}
	old, err := localcfg.ReadConfigFile(m.path)
	if err != nil {
		return userErr("rewriting %s with the migrated repository-to-image map: %v", m.path, err)
	}
	// The file is re-read and re-parsed rather than written from the plan's own
	// config: the stages this run has already run record their own work in it —
	// the credentials service's switch and the key switches on a repository
	// entry, the base images — and the parse the run started with would take
	// those records away with the member this write removes.
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return userErr("rewriting %s with the migrated repository-to-image map: %v", m.path, err)
	}
	if cur.ImageMap == nil && maps.Equal(cur.RepoImages, m.next.RepoImages) {
		// A writer of this release put the member back while the run was going
		// (repos add seeds the map it reads): what is left is the member this
		// run published from, and a rewrite would only back the file up.
		return nil
	}
	next := *cur
	next.ImageMap, next.RepoImages = nil, m.next.RepoImages
	if err := userSave(cmd.OutOrStdout(), m.path, old, &next); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "the repository-to-image map in %s is repo_images now: each key carries the provider its repository is at\n", m.path)
	return nil
}

// policyMigrateStage is the stage itself. It is SelfConfirming, like the
// engines: it shows its own diff and takes its own confirmation, and refuses a
// coding agent's session and a run with no terminal and no --yes.
type policyMigrateStage struct {
	e         *initEngine
	planned   bool
	m         *policyMigration
	published bool
	err       error

	// heldRepos is the repositories the run held before this stage (Held, D3644
	// as amended): the publish leaves each of their entries as the node carries
	// them (carryHeldRepoImages) and says so in its own line (RepoLines).
	heldRepos []string
	// wrote is whether this run put the node (Apply's own confirmation). The
	// held lines are about a write that landed, and the plan holds one from the
	// check on (writesNode), so the flag and not the plan is what RepoLines
	// reads: a Todo or Skipped stage's own detail — the version this run would
	// write, or the service that holds it — stands on the preview rather than
	// being replaced by the repositories' summary.
	wrote bool

	// docChecked and docPending are the one read of the project document this
	// run makes to tell whether a publish is owed (R14); forget drops them.
	docChecked, docPending bool
	// docRefused is why that publish would be refused, nil where it would not.
	docRefused error

	// noMerge is whether this run's project-file publish, in the owner's own
	// session, returned no merged document: the plan then keeps the node's
	// engines (D5158).
	noMerge bool

	// plannedOnMerge is whether the cached plan read the merged engines from
	// a copy (withMergedEngines), which it does only after this machine's own
	// config was refused.
	plannedOnMerge bool
	// lifted is set for the effort stage's publish, made after the images and
	// the service moved: the config to publish from, its pool hold lifted.
	lifted *localcfg.Config
}

// documentPending is whether the project document has a change to publish: the
// step is owed by a settings write that touched a project key, and the node
// alone would call itself done. A read that fails is not an owed publish: the
// write names its own failure. A merge that would change this machine's engines
// is owed too when the plan was made on them (plannedOnMerge): the node can
// read done while the file the effort stage publishes from is still the old
// one. Only then: a plan this machine's own config passed owes no merge, and
// taking one would put a teammate's engine beside this machine's routing table.
func (s *policyMigrateStage) documentPending(ctx context.Context) bool {
	if !s.docChecked {
		s.docChecked = true
		res, err := publishProjectConfig(ctx, s.e.lc, projectPublishOptions{DryRun: true, ConvergeRead: s.e.r.convergeRead, RosterUnread: s.e.r.rosterUnread})
		s.docPending = res.Pending || err == nil && s.plannedOnMerge && mergedEnginesDoc(s.e.lc, res.Merged) != nil
		// An address this machine does not hold yet is the installation stage's to
		// write first, so only one it holds says how the publish will end.
		if s.docRefused = nil; s.e.lc.CredentialsService != nil {
			s.docRefused = res.Refused
		}
	}
	return s.docPending
}

// publishDocument publishes the project document ahead of the node (R14),
// and says in one line when a coding agent's session cannot (D4103).
func (s *policyMigrateStage) publishDocument(ctx context.Context) (bool, error) {
	before, _ := s.e.lc.Marshal()
	unrecorded := s.e.lc.ProjectConfigGeneration == ""
	res, err := publishProjectConfig(withConfigPin(ctx, s.e.r.pin), s.e.lc, projectPublishOptions{Warn: s.e.r.warn, Out: s.e.r.w, Resolve: s.e.r.o.layerMerge, ConvergeRead: s.e.r.convergeRead, RosterUnread: s.e.r.rosterUnread})
	if err != nil {
		return false, err
	}
	if res.AgentMarker != "" {
		s.e.r.warn(projectAgentLine(res.AgentMarker))
	}
	if res.Moved {
		s.e.r.warn(pinMovedLine)
		s.e.r.owe(pinMovedTodo)
	}
	if res.Written {
		fmt.Fprintf(s.e.r.stageDetail(), "published the project config to %s/%s\n", s.e.lc.BucketURL(), infra.ProjectConfigObject)
	}
	s.docChecked = false
	// A plan made with no generation recorded could not merge the image maps.
	recorded := unrecorded && s.e.lc.ProjectConfigGeneration != ""
	if after, _ := s.e.lc.Marshal(); recorded || projectKeysMoved(before, after) {
		s.forget()
	}
	s.takeMergedEngines(res.Merged)
	// A plan that read another answer from the dry run is made again.
	if noMerge := res.Merged == nil && res.AgentMarker == ""; noMerge != s.noMerge {
		s.noMerge = noMerge
		if s.m != nil && (s.m.replacesEngines || len(s.m.tookEngines) > 0) {
			s.forget()
		}
	}
	return res.Written, nil
}

// takeMergedEngines brings the run's config to the engines the project file
// holds after its merge, which can be a teammate's: the plan lays this config's
// engines over the node's (D5103), and the ones loaded before the merge would
// put this machine's old value back over theirs.
func (s *policyMigrateStage) takeMergedEngines(merged []byte) {
	doc := mergedEnginesDoc(s.e.lc, merged)
	if doc != nil {
		s.e.lc.Engines, s.e.lc.Engine, s.e.lc.EnginesRemoved = doc.Engines, doc.Engine, doc.EnginesRemoved
	}
	// A plan made on a copy read a merge that may not be the one written.
	if doc != nil || s.plannedOnMerge {
		s.forget()
	}
}

// enginesTookLine is the line for an engine the file gave up for the node's.
func enginesTookLine(name string) string {
	return "engine " + safetext.Field(name) + ": took the published one; change it with `" + selfCommand() + " engines set`"
}

// fileWithEngines is the file at path as the take writes it: read again, with
// took over its own engines. The plan's judgment and the write share it, so
// they cannot differ.
func fileWithEngines(path string, took config.Engines) (old []byte, next *localcfg.Config, err error) {
	if old, err = localcfg.ReadConfigFile(path); err != nil {
		return nil, nil, err
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return nil, nil, err
	}
	file := *cur
	file.Engines = maps.Clone(cur.Engines)
	if file.Engines == nil {
		file.Engines = config.Engines{}
	}
	maps.Copy(file.Engines, took)
	return old, &file, nil
}

// takenEnginesLoad asks userSave's own question of the file a take would
// write, and writes nothing: a rule the loader gains is asked here with it.
func takenEnginesLoad(path string, took config.Engines) error {
	_, next, err := fileWithEngines(path, took)
	if err != nil {
		return err
	}
	data, err := next.Marshal()
	if err != nil {
		return err
	}
	_, err = localcfg.Parse(data)
	return err
}

const (
	enginesReplacedHead = "; replaced on the node: "
	enginesNoTakeHead   = "no published engine taken: "
)

// noteNoTake names, under the line of the replace, why the take that would
// have kept the node's engines did not run (#6974): a plan that replaces none
// says nothing. Over the cap the cause is cut and its fix, the text after the
// last colon, is kept.
func (m *policyMigration) noteNoTake(cause string) {
	at := slices.IndexFunc(m.changes, func(ch projectpolicy.Change) bool { return strings.Contains(ch.Changed, enginesReplacedHead) })
	if at < 0 {
		return
	}
	room := withheldLineMax - len(enginesNoTakeHead)
	cause, _, _ = strings.Cut(strings.TrimSpace(cause), "\n")
	cause = strings.TrimSuffix(cause, enginesNothingWritten)
	var fix string
	if i := strings.LastIndex(cause, ": "); i > 0 && len(cause)-i < room/2 {
		cause, fix = cause[:i], clipped(cause[i:], room/2)
	}
	m.changes = slices.Insert(m.changes, at+1, projectpolicy.Change{From: projectpolicy.Version, To: projectpolicy.Version,
		Changed: enginesNoTakeHead + clipped(cause, room-len(fix)) + fix})
}

// takeNodeEngines writes the node's engines the plan kept into this machine's
// file, before the node's generation is recorded: a file left differing under
// that record would publish its old value over the teammate's next time.
func (s *policyMigrateStage) takeNodeEngines(m *policyMigration) error {
	if len(m.tookEngines) == 0 {
		return nil
	}
	old, next, err := fileWithEngines(s.e.path, m.tookEngines)
	if err != nil {
		return userErr("taking the published engines into %s: %v; nothing was written", safetext.Field(s.e.path), err)
	}
	mine := maps.Clone(s.e.lc.Engines)
	maps.Copy(mine, m.tookEngines)
	if err := userSave(s.e.r.stageDetail(), s.e.path, old, next); err != nil {
		return err
	}
	s.e.lc.Engines = mine
	for _, name := range slices.Sorted(maps.Keys(m.tookEngines)) {
		s.e.r.noteShown(enginesTookLine(name))
	}
	return nil
}

// enginesRemovedNames is the names lc lists as removed: a name listed false is
// none.
func enginesRemovedNames(lc *localcfg.Config) []string {
	var names []string
	for _, name := range slices.Sorted(maps.Keys(lc.EnginesRemoved)) {
		if lc.EnginesRemoved[name] {
			names = append(names, name)
		}
	}
	return names
}

// mergedEnginesDoc is the merged project file when its engines or the names it
// lists as removed differ from lc's, and nil otherwise or when it does not
// read. A stated empty areas list differs from none: it clears the node's.
func mergedEnginesDoc(lc *localcfg.Config, merged []byte) *localcfg.Config {
	if merged == nil {
		return nil
	}
	doc, err := parseProjectDoc(merged, SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: "fugaro-runs-" + lc.GCPProject, ImageSource: lc.ImageSource})
	if err != nil || jsonText(doc.Engines) == jsonText(lc.Engines) && jsonText(doc.Engine) == jsonText(lc.Engine) &&
		(doc.Engine.Areas == nil) == (lc.Engine.Areas == nil) && slices.Equal(enginesRemovedNames(doc), enginesRemovedNames(lc)) {
		return nil
	}
	return doc
}

// withMergedEngines is lc for a plan made before the project file's merge is
// written: a copy that holds the merged engines, so a teammate's change is not
// judged against this machine's old value. lc itself is left alone, because
// the publish would read a change to it as this machine's edit.
func withMergedEngines(lc *localcfg.Config, merged []byte) *localcfg.Config {
	doc := mergedEnginesDoc(lc, merged)
	if doc == nil {
		return lc
	}
	next := *lc
	next.Engines, next.Engine, next.EnginesRemoved = doc.Engines, doc.Engine, doc.EnginesRemoved
	return &next
}

// mergedBeforePublish is the project file's merge, dry: nil where there is
// none to take (an agent's session, a skipped or refused publish).
func (s *policyMigrateStage) mergedBeforePublish(ctx context.Context) []byte {
	merged, _ := s.dryPublish(ctx)
	return merged
}

// dryPublish is the project file's merge, dry, and whether the owner's own
// publish will return none: a conflict or a failed read is not that answer.
func (s *policyMigrateStage) dryPublish(ctx context.Context) (merged []byte, none bool) {
	res, err := publishProjectConfig(withConfigPin(ctx, s.e.r.pin), s.e.lc, projectPublishOptions{
		DryRun: true, Out: io.Discard, Resolve: s.e.r.o.layerMerge, ConvergeRead: s.e.r.convergeRead, RosterUnread: s.e.r.rosterUnread})
	if err != nil {
		return nil, false
	}
	return res.Merged, res.Merged == nil && res.AgentMarker == "" && !res.Pending
}

// policyNoneDetail is what both doors say for a project that has a budget
// backend and no node in it. It is the state the delete and show paths already
// word, and it is not the same thing as a node already at this version: an
// operator told "the published policy is version 4" would go looking for a
// policy that is not there.
func policyNoneDetail() string {
	return fmt.Sprintf("no policy is published at %s: runs fall back to the ceiling their job's environment carries", projectpolicy.PathShared())
}

func newPolicyMigrateStage(e *initEngine) *policyMigrateStage { return &policyMigrateStage{e: e} }

func (policyMigrateStage) Name() string    { return initflow.Policy }
func (policyMigrateStage) SelfConfirming() {}

// Held takes the set of repositories the run held before this stage (D3644).
func (s *policyMigrateStage) Held(held []string) { s.heldRepos = held }

// RepoLines is the stage's line for each repository the run holds: the publish
// reached every other one, so this release's policy has not reached that one
// (O4). A run that holds nothing, and a stage that has not written, reports
// none: the line is about the node this run put, and a stage before its write —
// or one held back from it — has reached no repository at all.
func (s *policyMigrateStage) RepoLines() []initflow.RepoLine {
	if !s.wrote {
		return nil
	}
	return heldRepoLines(s.heldRepos)
}

func (policyMigrateStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.Policy, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}
}

// plan reads the node once per run: the stage's check, its plan and its apply
// all ask the same question, and the answer is what the confirmation is made
// against.
func (s *policyMigrateStage) plan(ctx context.Context) (*policyMigration, bool, error) {
	if !s.planned {
		s.planned = true
		// The routing migration reaches the node here and not through the
		// config the run holds (update_routing_migrate.go's routingForPublish):
		// the table the migration answers for this installation is published by
		// this stage, RT4's publisher builds `model_routing` from the config it
		// is given, and the config the run holds may not carry it — a local
		// config that did would change the infra plan of the very update that
		// migrates (ChainPlanFor reads it). The copy is built once per run and
		// the run's own config is left as it is.
		s.e.holdRemovals(ctx, true)
		from := s.e.lc
		if s.lifted != nil {
			from = s.lifted
		}
		lc := s.e.r.routingForPublish(from)
		lc.SetRemovalHold(s.e.removalHold)
		lc.SetImagesBase(s.e.holdImagesBase(ctx))
		s.plannedOnMerge = false
		lc.SetEffortHold(effortHeldInUpdate)
		// The update's images move after this stage; every other door asks.
		if s.lifted == nil && !s.e.r.o.afterWrite && s.e.r.o.doorName() == updateDoor.name {
			lc.SetEmptyPoolHold(effortHeldInUpdate)
		}
		// No take under a typed --json: its confirmation is refused, and the
		// replace is the widening that cuts the plan instead (D5158).
		typedJSON := s.e.r.cmd != nil && boolFlag(s.e.r.cmd, "json")
		m, published, err := policyMigrationForIn(ctx, lc, s.e.path, s.heldRepos, s.e.r.bbProjects(lc), s.noMerge && !typedJSON, s.e.r.warn)
		// This machine's own config first, and the merged engines only for a
		// plan that was refused: the copy takes the engines and not the routing
		// table beside them, so a plan made on it from the start would refuse a
		// teammate's new engine whose entry only the project file holds. The
		// merge can cure any refusal this machine's stale engines cause, so a
		// retry that passes is kept. One refused as well is kept only for a
		// tie or a chain, where the merged catalog is what the apply would
		// publish; otherwise this machine's own refusal is the true one, and
		// the retry's would name a teammate's engine in its place (#6911). A
		// publish that waits on a held pool is retried too, and stands where
		// the retry is refused.
		if err != nil || m != nil && m.waits {
			if next := withMergedEngines(lc, s.mergedBeforePublish(ctx)); next != lc {
				next.SetEffortHold(effortHeldInUpdate)
				m2, published2, err2 := policyMigrationForIn(ctx, next, s.e.path, s.heldRepos, s.e.r.bbProjects(next), false, s.e.r.warn)
				if err2 == nil || errors.As(err, new(*mergedEnginesError)) {
					s.plannedOnMerge = true
					m, published, err = m2, published2, err2
				}
			}
		}
		// Asked only of a plan that would replace an engine on the node, so the
		// preview names what the apply does (D5158).
		if err == nil && m != nil && m.replacesEngines && !s.noMerge && !typedJSON {
			if _, none := s.dryPublish(ctx); none {
				s.noMerge = true
				m, published, err = policyMigrationForIn(ctx, lc, s.e.path, s.heldRepos, s.e.r.bbProjects(lc), true, s.e.r.warn)
			}
		}
		// A re-seed that refuses records no generation, so its take would be
		// made again on every update, over each `engines set` (D5158).
		if err == nil && m != nil && len(m.tookEngines) > 0 && m.generations != nil && m.reseedRefuses() {
			m, published, err = policyMigrationForIn(ctx, lc, s.e.path, s.heldRepos, s.e.r.bbProjects(lc), false, s.e.r.warn)
		}
		if m != nil && m.idle {
			m = nil
		}
		s.m, s.published, s.err = m, published, err
		if m != nil {
			s.e.r.gradeMig = m.grades
			if m.grades != nil {
				for _, l := range m.grades.all {
					if !slices.Contains(s.e.r.res.Warnings, l) {
						s.e.r.res.Warnings = append(s.e.r.res.Warnings, l)
					}
				}
			}
		}
	}
	return s.m, s.published, s.err
}

// forget drops the read the check, the plan and the apply share for the whole
// run, so the next of them reads the node and the rules it is gated on again.
// It exists because a run changes under this stage's feet: the rules stage
// (init_rules_stage.go) runs before it and deploys the generation this stage's
// write is gated on (requirePolicyRules), while the read-only preview pass —
// every stage's check, before the first apply — is where this stage's refusal
// is made. Without this the refusal cached there outlives the deploy that
// answered it, and the run refuses its own work with a sentence about rules
// that are no longer deployed.
func (s *policyMigrateStage) forget() {
	if s == nil { // defaultCatalogEntryAfterMove names the missing stage itself
		return
	}
	s.planned, s.m, s.published, s.err = false, nil, false, nil
	s.docChecked = false
}

// Check reports what the published node is. A refusal here is the run's, not a
// step left for the user: a malformed node, or one written by a newer Fugaro,
// is not something the operator of this binary can finish by hand, and the
// message says which of the two it is.
//
// The three states it skips instead of refusing — a project whose config names
// no database to read the node in, a database the ownership pair does not
// prove is ours, and a node this run holds where it is while the credentials
// service is not replaced — are one word in the plan view and two facts to a
// caller: every one of them leaves the node exactly as it was, so a step run
// for this stage stays owed (Undone), and only a run that published something
// answers it.
func (s *policyMigrateStage) Check(ctx context.Context) (initflow.Status, error) {
	st, err := s.checkNode(ctx)
	// A stage that skips leaves the step owed as it always did; one that finds
	// the node done still has the project document to publish.
	if err != nil || st.State != initflow.Done && (st.State != initflow.Todo || !s.e.r.o.planOnly) {
		return st, err
	}
	pending := s.documentPending(ctx)
	// A refusal is said only of a stage that runs anyway: one that is done has
	// nothing to publish, and stopping at it would hold every later stage.
	if s.docRefused != nil && (pending || st.State == initflow.Todo) {
		// Whole: the command that repairs it ends the line.
		return initflow.Status{State: initflow.Todo, Detail: strings.TrimPrefix(s.docRefused.Error(), "nothing was published: ")}, nil
	}
	if pending && st.State == initflow.Done {
		return initflow.Status{State: initflow.Todo, Detail: "the project config has changes to publish or take"}, nil
	}
	return st, err
}

func (s *policyMigrateStage) checkNode(ctx context.Context) (initflow.Status, error) {
	if policyNodeUnreachable(s.e.lc) {
		return initflow.Status{State: initflow.Skipped, Detail: policyNoDBReason, Undone: true}, nil
	}
	m, published, err := s.plan(ctx)
	var notOurs *policyMigrationNotOurs
	if errors.As(err, &notOurs) {
		return initflow.Status{State: initflow.Skipped, Detail: notOurs.reason, Undone: true}, nil
	}
	if err != nil {
		return initflow.Status{}, err
	}
	// The node's version and the credentials service's process move together:
	// a run that replaces no service may not raise the node either, or the
	// service deployed on the project refuses every cascade and
	// Bitbucket-proxied call until a later update succeeds
	// (init_stages.go's credentialsMoveHeld has the whole argument).
	var held string
	if m != nil && m.raisesVersion() {
		held = s.e.credentialsMoveHeld()
	}
	switch {
	case !published && m == nil:
		return initflow.Status{State: initflow.Done, Detail: policyNoneDetail()}, nil
	case !published:
		// The project has no node and the local config states a member only the
		// node carries, so the check is not the no-policy state: it is the first
		// publish this run would make, and it says so, naming the member the
		// operator's own file states, rather than reporting the stage done.
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("no policy is published at %s, and the local config states %s, which only the node carries: this run publishes the project's first node, after your confirmation", projectpolicy.PathShared(), strings.Join(firstPublishNodeOnlyMembers(s.e.lc), " and "))}, nil
	case m == nil:
		return initflow.Status{State: initflow.Done, Detail: fmt.Sprintf("the published policy is version %d", projectpolicy.Version)}, nil
	case held != "":
		return initflow.Status{State: initflow.Skipped, Detail: fmt.Sprintf("the published policy is version %d and this run holds it there: %s; run %s from the owner's own session", m.from, held, selfCommand()+" update"), Undone: true}, nil
	case m.generations != nil:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the published policy at %s has moved past the generation this machine's config was written from (%s)", projectpolicy.PathShared(), m.generations.text())}, nil
	case m.record != "":
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the published policy node carries what the local config states, and the config records %s as the generation its policy keys were written from: this run records %s in %s",
			generationText(m.recorded), m.record, m.path)}, nil
	case m.moved == nil && len(m.importCloneURLs) > 0 && len(m.drift) == 0 && m.record == "":
		// The only thing this run has to do is move the block: the node is at
		// this version, the file states nothing the node does not carry, and
		// the block the node holds is not in the file. A check line that said
		// "the local config states what the published policy does not carry"
		// would name an empty list, which reads as a bug rather than as the
		// migration the next update is.
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the published policy node carries a clone_urls block this machine's config file does not: this run imports it into %s", m.path)}, nil
	case m.moved == nil:
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the local config states what the published policy does not carry: %s", memberListText(m.drift))}, nil
	}
	if m.sameVersion() {
		// The node's number does not move, so the line for a version the node
		// is behind would say the version twice (AB8a). What this run does is
		// the step, and the step's own sentence is the detail.
		return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the published policy is version %d and this run rewrites it in place: %s", m.from, m.changes[0].Changed)}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: fmt.Sprintf("the published policy is version %d and this Fugaro writes version %d", m.from, projectpolicy.Version)}, nil
}

// memberListText names the members a plan would write, for a check line.
func memberListText(drift []policyDrift) string {
	names := make([]string, 0, len(drift))
	for _, d := range drift {
		names = append(names, d.Member)
	}
	return strings.Join(names, ", ")
}

func (s *policyMigrateStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	if policyNodeUnreachable(s.e.lc) {
		return initflow.Plan{NothingToDo: true, Detail: policyNoDBReason}, nil
	}
	m, published, err := s.plan(ctx)
	var notOurs *policyMigrationNotOurs
	if errors.As(err, &notOurs) {
		return initflow.Plan{NothingToDo: true, Detail: notOurs.reason}, nil
	}
	if err != nil {
		return initflow.Plan{}, err
	}
	switch {
	case !published && m == nil:
		return initflow.Plan{NothingToDo: true, Detail: policyNoneDetail()}, nil
	case m == nil && s.documentPending(ctx):
		return initflow.Plan{Detail: "publish the project config"}, nil
	case m == nil:
		return initflow.Plan{NothingToDo: true, Detail: fmt.Sprintf("the published policy is version %d", projectpolicy.Version)}, nil
	}
	m.logTo = s.e.r.afterWriteLog()
	if env.Interactive || env.Yes {
		m.show(streamThrough(s.e.r.rep, s.e.r.cmd.OutOrStdout()))
	}
	return initflow.Plan{Detail: m.planDetail()}, nil
}

// planDetail is what the stage says it is about to do, in the wording that fits
// this run's plan: the migration, the publish, or D854's re-seed of the local
// file.
func (m *policyMigration) planDetail() string {
	switch {
	case m.firstPublish:
		return fmt.Sprintf("publish the project's first policy node, carrying %s, after your confirmation", strings.Join(firstPublishNodeOnlyMembers(m.lc), " and "))
	case m.generations != nil:
		return fmt.Sprintf("re-seed %s from the published policy node, after your confirmation", m.path)
	case m.record != "":
		return fmt.Sprintf("record the published policy node's generation (%s) in %s", m.record, m.path)
	case m.moved == nil && len(m.importCloneURLs) > 0 && m.pub == nil:
		return fmt.Sprintf("import the published policy node's clone_urls block into %s, after your confirmation", m.path)
	case m.moved == nil:
		return "publish the node the local config states, after your confirmation"
	case m.sameVersion() && m.pub == nil:
		return "rewrite the published policy node in place, after your confirmation"
	case m.sameVersion():
		return "rewrite the published policy node in place and publish what the local config states, in one write, after your confirmation"
	case m.pub == nil:
		return fmt.Sprintf("migrate the published policy from version %d to %d in place, after your confirmation", m.from, projectpolicy.Version)
	default:
		return fmt.Sprintf("migrate the published policy from version %d to %d in place and publish what the local config states, in one write, after your confirmation", m.from, projectpolicy.Version)
	}
}

// Apply is the write. The refusals are the ones the delete path has, in the
// same order and the same words where they are the same refusal: a coding
// agent's session, and no terminal (--yes is what stands in for the
// confirmation of the write where it reaches, confirmStageWrite, which asks
// nothing of a person and types nothing: T7, docs/no-prompt-policy). The answer
// about the runs in flight is the door's rather than the stage's
// (inflightAnswer, refuseRunsInFlight): `fugaro update` implies no refusal and
// no request to wait at all — the owner's ruling of 2026-11-09, the whole
// upgrade being this command — the doors that reach this stage without being
// the update door (`fugaro setup`, and the composite doors naming a subset of
// the stages) keep the answer of
// 2026-11-06 they had before it. The refusal --yes is the way past is
// `fugaro project policy publish --delete`'s, the same reading
// (internal/cli/project_cmd.go).
func (s *policyMigrateStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	defer s.e.reloadOld()
	docWritten, err := s.publishDocument(ctx)
	if err != nil {
		return initflow.Outcome{}, err
	}
	// A managed project's gate is asked FIRST, and only this door has one: in a
	// coding agent's session on a managed project the step that rewrites the
	// published node is judged by the gate before it writes, and an admitted
	// one proceeds (M1, D1016). The session's own refusal is kept for every
	// other case, which is why it moves below the plan rather than going away:
	// the plan is read-only, so a session that is going to refuse refuses after
	// the same reads it has always made in the loop's preview pass, and the
	// sentence it reads is the one it always read.
	gate := s.e.r.gateUnderway()
	if !gate {
		if marker := agentMarker(os.Getenv, s.e.r.stdinTerminal()); marker != "" {
			return initflow.Outcome{}, &initflow.AgentError{Marker: marker}
		}
	}
	if policyNodeUnreachable(s.e.lc) {
		return initflow.Outcome{Detail: policyNoDBReason}, nil
	}
	m, _, err := s.plan(ctx)
	var notOurs *policyMigrationNotOurs
	if errors.As(err, &notOurs) {
		return initflow.Outcome{Detail: notOurs.reason}, nil
	}
	if err != nil {
		return initflow.Outcome{}, err
	}
	if m == nil {
		if docWritten {
			return initflow.Outcome{Changed: true, Detail: "published the project defaults", Summary: "project defaults published"}, nil
		}
		return initflow.Outcome{Detail: "No changes"}, nil
	}
	m.detail = s.e.r.stageDetail()
	// The door named this file's own removals; one the project file's merge
	// brought since is named here, before the write (D5173).
	if late := slices.DeleteFunc(slices.Clone(m.enginesDropped), func(name string) bool { return slices.Contains(s.e.enginesRemovedSaid, name) }); len(late) > 0 && runsCount(s.e.inFlightAgents)+s.e.inFlightPauses.paused > 0 {
		s.e.r.warn(enginesRemovedInFlightLine(late))
	}
	// The role project policy publish asks (#5825), before the managed gate
	// judges the document: a refused caller gets the release's migration and
	// nothing from their own local config, which they control.
	if m.writesNode() {
		if err := settingsAccessGate(ctx, m.lc, s.e.r.cmd.CommandPath()+" publishing the policy node"); err != nil && !m.cutForRefusal(s.e.r.w, err) {
			return initflow.Outcome{Detail: m.doneDetail(), Warned: true}, nil
		}
	}
	// The write's own precondition, before the gate is asked and before the
	// confirmation: a node whose version rises is written by a run that will
	// replace the service reading it, and the image that replacement pins is
	// resolved here, before the write, so a registry read or a signature this
	// run cannot make fails the run with the node exactly where it was
	// (credentialsResolveBeforeRaise; a run that replaces nothing at all never
	// reaches this line, Check having held the stage back).
	if m.raisesVersion() {
		if err := s.e.credentialsResolveBeforeRaise(ctx); err != nil {
			return initflow.Outcome{}, err
		}
	}
	admitted, err := s.gateStep(ctx, m)
	if err != nil {
		return initflow.Outcome{}, err
	}
	if !admitted {
		if marker := agentMarker(os.Getenv, s.e.r.stdinTerminal()); marker != "" {
			return initflow.Outcome{}, &initflow.AgentError{Marker: marker}
		}
	}
	m.take = func() error { return s.takeNodeEngines(m) }
	// Read before nameOwnEdit, which bails where the command may not publish its
	// own edit: a re-seed reached from a local write keeps that write's change
	// whatever the session is, so the pair is this run's either way.
	m.wroteOver = s.e.r.o.wroteOver
	s.nameOwnEdit(ctx, m)
	// The diff, the confirmation and every line of the write go through the
	// run's own writer, and the questions this stage asks are the shared ones
	// (confirmEmptyAllowList, confirmStageWrite), which hold
	// the command rather than the run: the whole call is put to the person with
	// the line in flight down (initRun.asking), so neither the diff nor the
	// CONFIRM block under it is drawn over (G1).
	cmd := s.e.r.cmd
	m.logTo = s.e.r.afterWriteLog()
	if err := s.e.r.asking(func() error {
		return policyMigrationConfirm(ctx, cmd, m, env.Yes, s.e.r.w, admitted, s.e.r.gateUnderway(), s.e.r.o.ownerHand(), s.e.r.conditions(), s.inflightAnswer())
	}); err != nil {
		var owed *policyOwedError
		if errors.As(err, &owed) && s.e.r.pin != nil && s.e.r.pin.projectGen != 0 {
			s.e.r.warn(owed.kind)
			// Nothing was written, so Verify has no write to hold the node to; a node
			// left at a version this release cannot read still fails there.
			if !m.raisesVersion() {
				s.forget()
			}
			return initflow.Outcome{Detail: "left for another fugaro update", Warned: true, Todo: []string{policyMovedTodo}}, nil
		}
		return initflow.Outcome{}, err
	}
	// The node is written — a nil error from the confirmation is the write at
	// m.write having landed — so this run reached every repository that is not
	// held, which is what RepoLines reports. A confirmation whose whole work was
	// the generation record writes no node (writesNode) and sets nothing.
	// A plan made on a copy (a take, a merged map) put the generation there
	// alone: a later policy apply of this run would read its config as stale.
	if m.lc != nil && m.lc.PolicyGeneration != "" {
		s.e.lc.PolicyGeneration = m.lc.PolicyGeneration
	}
	s.wrote = m.writesNode()
	if s.wrote {
		// The diff is the log's; a write that was cut carries no line.
		for _, line := range m.removalLines {
			s.e.r.warn(line)
		}
	}
	if m.grades != nil && s.wrote {
		m.grades.published = true
	}
	if admitted {
		// The record follows the write (D1014) and not the admission: what an
		// owner reads is that this node was published, and a step that failed
		// inside the write has published nothing to record.
		if err := s.e.r.gateApplied(ctx); err != nil {
			return initflow.Outcome{}, err
		}
	}
	return policyOutcome(m), nil
}

func policyOutcome(m *policyMigration) initflow.Outcome {
	// A re-seed that kept the write's own change left it unpublished — the node
	// does not carry it until a publish does — so the step the write owed stays
	// owed: the warned outcome is the one a caller the roles refuse and a
	// widening with no terminal get (D1575), and it is what keeps the command
	// from saying the node carries a change it does not.
	out := initflow.Outcome{Changed: m.refused == "" || m.writesNode(), Detail: m.doneDetail(), Warned: m.refused != "" || m.keptOwnEdit}
	// A refused migration keeps its Detail on the screen: the reason is the line.
	if out.Changed && !out.Warned {
		out.Summary = m.summary()
	}
	return out
}

// summary is doneDetail for the screen: what the step did, in a few words.
func (m *policyMigration) summary() string {
	switch {
	case m.firstPublish:
		return "published the first policy"
	case m.raisesVersion():
		return fmt.Sprintf("policy migrated to version %d", projectpolicy.Version)
	case m.sameVersion() && !m.partial:
		return "policy rewritten in place"
	case m.writesNode():
		return "policy published"
	}
	return "recorded the policy generation"
}

// inflightAnswer is what the door this run was opened by does about the runs in
// flight over the node the stage writes.
//
// `fugaro update`'s answer is the owner's ruling of 2026-11-09 (inflightQuiet):
// the whole upgrade is that command, it is safe while runs are in flight, and
// it never asks anybody to wait. That ruling is that door's, and the doors that
// reach this stage without being it — `fugaro setup`, and the composite doors
// (`fugaro accounts add`, `accounts rm`, `accounts switch`), whose stage list is
// built from initStages through stagesNamed too — keep
// the answer they had before it (inflightManaged), which is the ruling of
// 2026-11-06 those doors' own users were given: a managed project's own session
// writes and is told the count, every other session is refused without --yes.
// A ruling widens the door it was made for, never every door into one stage —
// the same scoping the coding-agent marker takes (refuseRunsInFlight).
//
// It is read off the door and not taken as a parameter of the stage for the
// reason initflow.Managed gives for its own fields: a stage that could be
// handed any answer could be handed one no door gave it, and the door is the
// fact the answer is about.
func (s *policyMigrateStage) inflightAnswer() inflightAnswer {
	if s.e.r.o.doorName() == updateDoor.name {
		return inflightQuiet
	}
	return inflightManaged
}

// Verify reads the node back: a write that claims a version it did not land is
// a policy this Fugaro would keep rewriting on every run.
//
// The version is not the whole of the answer. A node already at this version
// whose one step changes nothing comes back byte for byte and is never judged
// by the reader gate — and that gate judged the document the migration was
// about to write, not the bytes the database now holds. Decode is that gate,
// called here on what was read back: a node at this version that the current
// reader refuses is a write that landed a policy no run of the project can
// admit itself by.
func (s *policyMigrateStage) Verify(ctx context.Context) error {
	if s.m == nil || !s.m.writesNode() {
		// The run wrote no node: D854's re-seed wrote this machine's file and left
		// the node exactly as it was, and a record-only run wrote the file alone.
		// There is nothing of this run's to read back, and the node a re-seed read
		// is another machine's to change. The question is asked of the write the
		// plan holds, never of a flag one branch of one confirmation sets: a
		// re-seed that carries a migration with it (writesNode) is a node write
		// like any other, and a Verify that skipped it would leave a migration that
		// did not land to the next run — the loop that keeps rewriting.
		return nil
	}
	_, found, raw, err := readPolicyNode(ctx, s.m.db, s.m.lc)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("the published policy is gone")
	}
	_, changes, err := projectpolicy.Migrate(raw)
	if err != nil {
		return err
	}
	if len(changes) > 0 {
		if ch := changes[0]; ch.From == ch.To {
			// The step that runs at a version rather than across two: the number
			// a version-move refusal names would be the one the node already
			// had, which reads as a node that converged when nothing landed.
			return fmt.Errorf("the published policy was written but the migration's step at version %d is still owed for it, so the run would rewrite the node again", ch.From)
		}
		return fmt.Errorf("the published policy is still version %d", changes[0].From)
	}
	p, _, err := projectpolicy.Decode(raw)
	if err != nil {
		return fmt.Errorf("the published policy was written but cannot be read back: %w", err)
	}
	if s.m.pub != nil && !s.m.partial {
		// A publish that landed is a node the config states what it says: the
		// write is the whole of the fix, and a node that still differs is a
		// publish this Fugaro would make again on every run.
		// A node release 2 marked had its retired members emptied
		// (RetireRelease2), which this run's in-memory config still states until
		// the converge's tail rewrites the file (migrateRouting), so the config is
		// compared as that file will hold it.
		lc := *s.m.lc
		if p.ModelRouting != nil && p.ModelRouting.MigratedRelease >= jobModelRoutingRelease2 {
			if lc.CredentialCascade != nil {
				c := *lc.CredentialCascade
				lc.CredentialCascade = &c
			}
			lc.RetireRelease2Members()
		}
		if drift := policyConfigDrift(&lc, p, s.m.identities); len(drift) > 0 {
			return fmt.Errorf("the published policy was written but still does not carry what the local config states (%s)", memberListText(drift))
		}
	}
	return nil
}

// defaultJobShape is the default job shape `fugaro update` writes: the name it is
// written under and the canonical repositories this project enrols.
type defaultJobShape struct {
	Name  string
	Repos []string
}

// jobShape is the job shape as it is written: the resources every job shape
// must state.
func (d defaultJobShape) jobShape() config.JobShape {
	return config.JobShape{CPU: config.DefaultCPU, Memory: config.DefaultMemory}
}

// usedProviders is the providers this project's repositories use, in
// config.Providers order, with each provider's repositories as canonical names
// (R1: the default job shape is the provider's, and allow_repos is derived from
// the repositories the project enrols, which is how a run of one of them is
// admitted).
//
// A repos: entry that records no provider is left out rather than guessed: the
// checkout's fugaro.yaml decides which provider that repository is on
// (localcfg accepts such an entry, allowSourcesOf skips it for the same
// reason), so this config does not say which default would serve it. A
// provider outside config.Providers is left out too: no policy may define a
// job shape for it (projectpolicy.validJobShapes), so writing one would make the
// publish refuse the config the update had just written.
func usedProviders(lc *localcfg.Config) ([]string, map[string][]string) {
	repos := map[string][]string{}
	for _, name := range slices.Sorted(maps.Keys(lc.Repos)) {
		r := lc.Repos[name]
		if r.Provider == "" {
			continue
		}
		c, err := projectpolicy.Canonical(r.Provider, name)
		if err != nil {
			continue
		}
		repos[r.Provider] = append(repos[r.Provider], c)
	}
	var order []string
	for _, p := range config.Providers {
		if _, ok := repos[p]; ok {
			order = append(order, p)
		}
	}
	return order, repos
}

// writtenDefaultJobShapes is the default job shape the block does not define yet:
// DefaultJobShapeName, which serves every forge, when the project enrols a
// repository and the config has no job shape of that name. A name the config
// already defines is never returned, whatever it holds (R1): an existing
// job shape is the operator's.
func writtenDefaultJobShapes(lc *localcfg.Config, providers []string, repos map[string][]string) []defaultJobShape {
	if len(providers) == 0 {
		return nil
	}
	if _, ok := lc.JobShapes[projectpolicy.DefaultJobShapeName]; ok {
		return nil
	}
	var all []string
	for _, p := range providers {
		all = append(all, repos[p]...)
	}
	return []defaultJobShape{{Name: projectpolicy.DefaultJobShapeName, Repos: all}}
}

// defaultJobShapeNames spells the job shapes of a write as a person reads them in
// the file: "job_shapes.standard, job_shapes.standard-bitbucket".
func defaultJobShapeNames(defaults []defaultJobShape) string {
	return strings.Join(jobShapeNames(defaults), ", ")
}

// jobShapeNames is those names as a list, for the one line a withheld write
// prints: nameList is what caps it.
func jobShapeNames(defaults []defaultJobShape) []string {
	names := make([]string, len(defaults))
	for i, d := range defaults {
		names[i] = "job_shapes." + d.Name
	}
	return names
}

// createDefaultJobShapes writes the default job shape when this project enrols a
// repository and the config does not define it yet, so that the installation stage — the one that turns job shapes into
// project jobs — deploys its job in this same `fugaro update` (S5, R1, D2310).
//
// It is the update door's and the enrolment's (which applies the installation
// too): a job shape describes a project that exists, and `fugaro setup` is a first
// run whose plan the operator reads before anything is created.
//
// The step is here, before the loop, and not a stage of its own: what it writes
// is an input to the spec the installation stage plans, so the apply must carry
// the job shapes this run wrote (the same reason syncAccess is where it is), and
// it runs after makeOnboardingRepoEntry so that the repository this run onboards
// counts among the providers in use.
//
// The project's default catalog entry is written in the same step and after the
// job shapes above, because the entry is written only when every repository this
// config lists is admitted by one of them (writeDefaultCatalogEntry).
func (e *initEngine) createDefaultJobShapes(ctx context.Context) {
	r, o := e.r, e.r.o
	if e.lc == nil || !o.runsUpdatePreamble() || o.planOnly {
		return
	}
	dropped := e.removeUnnamedForgeDefaults(ctx)
	providers, repos := usedProviders(e.lc)
	created := writtenDefaultJobShapes(e.lc, providers, repos)
	hadBlock := e.lc.JobShapes != nil
	if len(created) > 0 {
		if !hadBlock {
			e.lc.JobShapes = map[string]config.JobShape{}
		}
		for _, d := range created {
			e.lc.JobShapes[d.Name] = d.jobShape()
		}
	}
	// The entry joins the config before the spec below is composed, so the
	// installation stage deploys the shared jobs with the image this run just
	// gave the project (projectJobImage reads the default entry), and so that
	// the spec this run holds is the one its own config yields.
	e.writeDefaultCatalogEntry(ctx)
	// The job-model migration of IM7 runs here, beside that write and for its
	// reason: it adds the catalog entries a repository's own image definitions
	// become, and it records which entry each workflow runs. It is before the
	// loop, so the policy stage publishes the mapping in this same run, and a
	// run in flight meets neither (the map is what the profile-job launcher
	// reads, F29).
	e.migrateJobModelImages(ctx)
	// The job-model switch, on the mapping that step just computed
	// (update_job_model.go): the mapping is what moves launches onto the profile
	// jobs, and it is no longer gated — J5d-a removed the per-account job a
	// withheld mapping fell back to — so what closes the gap for an account whose
	// token the bundle lacks is the credentials copy, later in the stage loop
	// (D4150).
	e.jobModelSwitch(ctx)
	if len(created) == 0 && len(dropped) == 0 {
		return
	}
	// The written config is held to the deployer's own reading before it is
	// kept, and withdrawn whole when the deployer would refuse it: `fugaro
	// update` is the whole upgrade and must converge (CLAUDE.md), and a project
	// whose GitHub repositories record two different App IDs has no shared
	// GitHub job at all (infra.projectJobGitHubAppID refuses it), so a default
	// job shape written there would stop the run whole. Nothing is written in
	// that case — the file keeps what the operator had, those repositories keep
	// the per-repository jobs they run today, and the line says why, so the
	// next update writes the job shape once the reason is fixed.
	spec, err := installOptions(o, e.lc)
	if err != nil {
		for _, d := range created {
			delete(e.lc.JobShapes, d.Name)
		}
		if !hadBlock {
			e.lc.JobShapes = nil
		}
		for name, pr := range dropped {
			if e.lc.JobShapes == nil {
				e.lc.JobShapes = map[string]config.JobShape{}
			}
			e.lc.JobShapes[name] = pr
		}
		// The node keeps what the local config kept, so the two agree.
		e.forgeDefaultsGone = nil
		if len(created) == 0 {
			r.warn("kept " + strings.Join(slices.Sorted(maps.Keys(dropped)), ", ") + ": this config cannot compose its jobs")
			return
		}
		r.withheld(
			withheldLine("no default job shape written: this config cannot compose ",
				jobShapeNames(created),
				"; the log says why"),
			fmt.Sprintf("no default job shape was written (%s): %s",
				defaultJobShapeNames(created), oneLineCLI(err.Error())))
		return
	}
	// The spec every stage below builds is the one this config now yields, so
	// the installation stage plans and deploys the jobs of the job shapes just
	// written (the rebuild init_members.go's defaultMembers does for the
	// members it discovered).
	e.spec = spec
	if len(dropped) > 0 {
		fmt.Fprintf(r.w, "%sremoved %s from the local config: no workflow names it, and standard serves every forge\n",
			o.programPrefix(), strings.Join(slices.Sorted(maps.Keys(dropped)), ", "))
	}
	for _, d := range created {
		fmt.Fprintf(r.w, "%swrote the default job shape %s to the local config: a workflow that names no job shape runs on it; it admits %s\n",
			o.programPrefix(), d.Name, strings.Join(d.Repos, ", "))
	}
}

// settlePublishedCatalog reads the project's published policy node once, into
// the options every spec this run composes is built from: the installation's
// profile jobs are composed from the effective catalog — this machine's when it
// states one, the published node's otherwise — which is the catalog the
// launcher resolves a launch against, so the job set the deployer declares and
// the job a launch lands on cannot come apart (F13).
//
// It is before the first stage for the reason createDefaultJobShapes is: the
// spec every stage below builds carries the answer. The node goes through the
// run's own memo, so the policy stage that rewrites a node the release behind
// published is not read here as one this release refuses, and the read is made
// once for the whole run.
//
// A read that fails leaves the node unsettled rather than stopping the run:
// the stages that need the node read it themselves and report their own
// failure, and no step of a converging update may be stopped for a question
// this one answers for itself (CLAUDE.md's HARD RULE). Unsettled is the local
// config's own catalog, which is the job set every release before this one
// deployed.
func (r *initRun) settlePublishedCatalog(ctx context.Context, lc *localcfg.Config) {
	p, _, err := r.policyMemo().read(ctx, lc)
	if err != nil && !olderPolicyNode(err) {
		r.warn("could not read the published policy; job-shape jobs follow the local catalog")
		return
	}
	if p != nil {
		r.o.publishedPolicy = p
	}
}

// defaultCatalogEntryName is the name of the entry `fugaro update` writes into
// a project's image catalog: the installation's pinned base image, as a
// prebuilt entry marked default (D2305, S10). The name is the base image kind's
// because that is what the entry holds, and `fugaro image ls` reads the two
// side by side. It is config.DefaultCatalogEntry, the one spelling of the name
// the deployer and the runner read when they compute which jobs exist (F13).
const defaultCatalogEntryName = config.DefaultCatalogEntry

// writeDefaultCatalogEntry writes the project's default catalog entry into the
// local config, so that the shared project jobs of every job shape have an image
// the project's own catalog names (internal/infra's projectJobImage resolves
// exactly this entry for them, F21) and so that the project has a default an
// operator can curate a baked image into.
//
// The entry is a reference to the base image this config pins, and nothing
// builds it (D2305): the write says which image the project's jobs run today
// and gives the catalog a place to grow, and it needs no build, no bucket and
// no cloud call of its own.
//
// It writes nothing, and says why, in every state where the entry would make
// this run refuse something it converges today. The entry is the image of every
// job whose repository names no image, so a project that keeps a per-repository
// job for any reason would meet the deployer's refusal for a bare `checkout:
// baked` workflow (internal/infra's unbuiltOnBaked, D1191) — and a repository
// no job shape admits is not on a shared job either, a repository this run read
// no fugaro.yaml of cannot be judged, and one of the workflows it did read may
// be such a workflow: the three states defaultCatalogEntryRefusal reads, over
// every repository the project lists
// rather than the checkout's own alone (C1, R9). The other states are the
// project's own: a catalog this machine's config does not hold is not one to
// write into, and an entry the config already has under this name is the
// operator's.
//
// Every line it prints is one line — what happened, and whether anything is
// left for the operator — and the reason whole is in the run's log
// (withholdDefaultCatalogEntry, initRun.withheld), and it is silent in the one
// state where there is nothing to say: a project that already marks a default
// has the entry this write is for, whether an earlier update or the operator
// put it there.
func (e *initEngine) writeDefaultCatalogEntry(ctx context.Context) {
	e.writeDefaultCatalogEntryAt(ctx, false)
}

// writeDefaultCatalogEntryAt is the write; again is the re-check's pass, which
// registers nothing more.
func (e *initEngine) writeDefaultCatalogEntryAt(ctx context.Context, again bool) {
	r := e.r
	// The published node, once per run and through the run's own memo
	// (policyReadOnce), because it is where the project's catalog is when this
	// machine's config names none (the keep rule, D1140): an entry written over
	// a published catalog would replace it rather than be added to it, which is
	// the note `fugaro image add` prints for the same write.
	//
	// An older node is tolerated rather than reported, as it is everywhere else
	// this run reads one (init.go's effectiveVerifiers): it is the node this
	// same run migrates in place, so it is a state `fugaro update` has to
	// converge through and not a fact about the project's catalog.
	p, _, err := r.policyMemo().read(ctx, e.lc)
	if err != nil && !olderPolicyNode(err) {
		e.withholdDefaultCatalogEntry(
			"no default catalog entry written: the project's policy could not be read; the log says why",
			fmt.Sprintf("the project's published policy could not be read (%s)", oneLineCLI(policyReadErr(err).Error())))
		return
	}
	var published *config.Catalog
	if p != nil {
		published = p.ImageCatalog
	}
	cat := e.lc.ImageCatalogEffective(published)
	if cat != nil {
		if _, ok := catalog.Default(*cat); ok {
			// The project has a default entry, so there is nothing to write and
			// nothing to say: this write is for the project that has none.
			return
		}
	}
	if e.lc.ImageCatalog == nil && published != nil && len(published.Entries) > 0 {
		e.withholdDefaultCatalogEntry(
			"no default catalog entry written: the project publishes a catalog this config does not hold; nothing to do",
			"this machine's project config names no image catalog, and the project has one published, so an entry written here would replace that catalog rather than be added to it")
		return
	}
	base := e.lc.BaseImage(config.BaseKind)
	if base == "" {
		e.withholdDefaultCatalogEntry(
			"no default catalog entry written: this config records no base image to write the entry on; nothing to do",
			"this config records no base image for the base kind, so there is no reference to write the entry on")
		return
	}
	entry := config.Entry{
		Name:    defaultCatalogEntryName,
		Default: true,
		Source:  config.Source{Kind: config.SourceImage, Image: base},
	}
	if slices.ContainsFunc(catalogEntries(cat), func(x config.Entry) bool { return x.Name == entry.Name }) {
		e.withholdDefaultCatalogEntry(
			fmt.Sprintf("no default catalog entry written: the catalog already has an entry named %s; mark the entry you want as the default", entry.Name),
			fmt.Sprintf("this project's catalog already has an entry named %s, and an entry of the operator's is never written over: mark the entry you want as the default in the project config, or rename that one",
				entry.Name))
		return
	}
	if line, why := e.defaultCatalogEntryRefusal(ctx, cat, entry, p); why != "" {
		e.withholdDefaultCatalogEntry(line, why)
		if views, _ := e.repos(ctx); !again && len(unreadRepos(e.lc, views)) > 0 {
			e.afterServiceMoves("default-catalog-entry", e.defaultCatalogEntryAfterMove)
		}
		return
	}
	var next config.Catalog
	if cat != nil {
		next = *cat
	}
	next.Entries = append(catalogEntries(cat), entry)
	if problems := config.ValidateCatalog("image_catalog", next); len(problems) > 0 {
		e.withholdDefaultCatalogEntry(
			"no default catalog entry written: this project's catalog cannot carry the entry; nothing to do",
			fmt.Sprintf("the entry is not one this project's catalog can carry (%s: %s)", problems[0].Path, problems[0].Message))
		return
	}
	e.lc.ImageCatalog = &next
	fmt.Fprintf(r.w, "%swrote the default catalog entry %s (%s) to the local config: it is the image every shared job of this project runs, and a %s that gives it a baked image moves every job of the project onto it\n",
		r.o.programPrefix(), entry.Name, base, selfCommand()+" image add")
}

// defaultCatalogEntryAfterMove is the entry's write once a repository that was
// unread reads: the entry joins the file and the node in this update, and the
// node goes through the policy stage's own write, so its rules gate holds.
func (e *initEngine) defaultCatalogEntryAfterMove(ctx context.Context, _ []repoView) error {
	before := e.lc.ImageCatalog
	e.policy.forget()
	e.writeDefaultCatalogEntryAt(ctx, true)
	if e.lc.ImageCatalog == before {
		return nil
	}
	old, err := localcfg.ReadConfigFile(e.path)
	if err != nil {
		return err
	}
	next, err := localcfg.ParseJoined(old)
	if err != nil {
		return err
	}
	next.ImageCatalog = e.lc.ImageCatalog
	if err := e.r.writeLocalConfig(next, e.path, old, true); err != nil {
		return err
	}
	if e.policy == nil {
		return errors.New("the entry is in the local config only: nothing publishes it")
	}
	out, err := e.policy.Apply(ctx, e.rereadEnv)
	if err != nil {
		return fmt.Errorf("entry not published: %w", err)
	}
	if err := entryNotPublished(out); err != nil {
		return err
	}
	// A warned write left the local edits out, so the step is still owed.
	e.r.policyLanded = !out.Warned
	return nil
}

// entryNotPublished is the error for a publish that returned no error and wrote
// nothing: the stage skipped for a reason it carries in the outcome, and the
// entry is in the local file only.
func entryNotPublished(out initflow.Outcome) error {
	if out.Changed || out.Detail == "" || out.Detail == "No changes" {
		return nil
	}
	return fmt.Errorf("the entry is in the local config only: %s", safetext.Clip(oneLine(out.Detail), 80))
}

// repinDefaultCatalogEntry moves the project's default catalog entry onto the
// base image this run pinned, in the config the images stage is about to write.
//
// The entry write above runs before the loop, where the base image this config
// records is still the release behind — the pin moves in the images stage, which
// is the only step that resolves it — so an entry written there and never moved
// would name the runner image of the release behind, for every shared job of the
// project, and the early return above would keep it there: the entry is the
// image the jobs run, and this is the step that knows where the base moved to.
//
// It moves only what this tool put in place, by the rule the same stage applies
// to base_images (isManaged, and never downgraded): an entry an operator gave a
// baked image, or one whose image is not a base pin of this kind, is theirs and
// is left alone.
func (e *initEngine) repinDefaultCatalogEntry(next *localcfg.Config, host, owner, kind, pin, version string) {
	cat, moved := repinnedDefaultCatalog(next.ImageCatalog, host, owner, kind, pin, version)
	for _, name := range moved {
		fmt.Fprintf(e.r.w, "  the default catalog entry %s = %s (the base image this run pinned)\n", name, pin)
	}
	next.ImageCatalog = cat
}

// repinnedDefaultCatalog is cat with its default entry moved onto pin, and the
// names of the entries it moved; cat itself is not changed.
func repinnedDefaultCatalog(cat *config.Catalog, host, owner, kind, pin, version string) (*config.Catalog, []string) {
	if kind != config.BaseKind || cat == nil || len(cat.Entries) == 0 {
		return cat, nil
	}
	entries := slices.Clone(cat.Entries)
	var moved []string
	for i, entry := range entries {
		if !entry.Default || entry.Source.Kind != config.SourceImage {
			continue
		}
		cur := entry.Source.Image
		if !isManaged(cur, host, kind, owner) || newer(curVersion(cur, host, kind, owner), version) || cur == pin {
			continue
		}
		entries[i].Source.Image = pin
		moved = append(moved, entry.Name)
	}
	if len(moved) == 0 {
		return cat, nil
	}
	next := *cat
	next.Entries = entries
	return &next, moved
}

// withholdDefaultCatalogEntry is how this write says it did not write: one
// line — what happened and what, if anything, is left for the operator, which
// is why the line ends in "nothing to do" where the project needs no repair —
// and the reason whole, which the run's log keeps (initRun.withheld). It names
// no command but `fugaro update`, because every reason is a fact about the
// project's own configuration that the operator edits.
//
// The line carries the repositories where they are what the operator acts on
// and they fit within its bound (withheldLine), and the log carries them all
// either way: the owner's rule of 2026-11-24 is that this warning is one line
// of about withheldLineMax characters, and a project can list twenty
// repositories.
func (e *initEngine) withholdDefaultCatalogEntry(line, why string) {
	e.r.withheld(line, why)
}

// withheldLineMax is how long the line a withheld write builds may be: the
// owner's rule of 2026-11-24, that such a warning is one line of about this
// many characters rather than the 600 it was. It is the line itself, without
// the reporter's own `Warning: ` label in front of it (initRun.warn prints
// whatever the caller builds).
const withheldLineMax = 140

// withheldLine is one line of a withheld write: the fixed head and the fixed
// tail with the names the write is about between them, cut to as many names as
// leave the whole line within withheldLineMax characters
// (nameList). The count is what holds the bound for a project that lists twenty
// repositories or names two long job shapes; what the line cuts is in the run's
// log with the rest of the reason (initRun.withheld).
func withheldLine(head string, names []string, tail string) string {
	return head + nameList(names, withheldLineMax-len(head)-len(tail)) + tail
}

// nameList names as many of the names a withheld write is about as fit budget
// characters, with the rest counted, "and 3 more". The count is part of the
// line, so a list that only fits without it is cut one name further: what the
// reader is left with has to say that it is not the whole list, or the line
// reads as a project with one repository.
//
// One name is the floor, and it is named whole even when it alone runs over the
// budget: a line a little long reads better than one whose remedy names no
// repository, and half a repository name is not one the operator can act on.
func nameList(names []string, budget int) string {
	if len(names) == 0 {
		return ""
	}
	shown := len(names)
	list := strings.Join(names, ", ")
	for shown > 1 && len(list) > budget {
		shown--
		list = strings.Join(names[:shown], ", ") + fmt.Sprintf(", and %d more", len(names)-shown)
	}
	return list
}

// catalogEntries is the entries of a catalog a config may not have at all, as a
// list a caller appends to: the copy is what keeps the config's own slice out
// of the write below.
func catalogEntries(cat *config.Catalog) []config.Entry {
	if cat == nil {
		return nil
	}
	return slices.Clone(cat.Entries)
}

// defaultCatalogEntryRefusal is what holds the entry back — the one line the
// screen reads, and the reason whole, which the run's log keeps — and both of
// them empty when nothing holds it back: the three states in which the entry
// would be the image of a job this run has to deploy and the deployer would
// refuse that job.
//
// The first is a repository the project does not admit. Such a repository runs
// on the per-repository job its own root deploys, and that job's image is the
// catalog's default — so a bare `checkout: baked` workflow of it, which carries
// no image of its own to keep instead, meets unbuiltOnBaked. The write waits
// for the whole list: the entry is the project's, and half a project on it is a
// project whose next update refuses.
//
// The second is every repository this run could not read, which is the same
// refusal one step earlier and the reason the two are separate: a repository
// this run read no fugaro.yaml of cannot be judged, so a bare `checkout: baked`
// workflow of it is refused by the deployer at its own repository stage, in a
// run this one cannot warn. What a stage must not do is guess at one (R13), so
// the entry waits until every repository the project lists was read — the state
// in which the repositories whose workflows the entry could be the image of are
// the ones this run reads.
//
// The third is the workflows of every repository this run read, which are the
// ones it really builds: the entry is asked of the one resolver here, so that a
// workflow that pins an entry, needs tags, or writes an image of its own — the
// three ways a job keeps an image that is not the default — is not read as one
// that would take it. What is left is the workflow the entry would be handed to
// and the deployer would refuse, and the workflow whose own resolution the
// entry would break: a project with no catalog has one the moment this entry is
// written, and a workflow's image_name, its needs and the repository-to-image
// map are read only against a catalog, so a job that runs the base image today
// can be refused the moment the entry lands.
//
// The image a workflow resolves to is read from the project's effective map, in
// the member's own keyspace: repo_images by the provider of the repository this
// run read (v.Provider, R1's source for it), and the legacy member by bare name
// when the project still serves that one (R2). A repository whose provider this
// machine does not know has no key in the new map, which is the same answer the
// lookup gives it at the launch.
func (e *initEngine) defaultCatalogEntryRefusal(ctx context.Context, cat *config.Catalog, entry config.Entry, node *projectpolicy.Policy) (line, why string) {
	repos, unlooked, lookupErr := unadmittedRepos(ctx, e.r.bbProjects(e.lc), e.lc, node)
	if len(repos) > 0 {
		return withheldLine("no default catalog entry written: this project does not admit ", repos, "; nothing to do"),
			fmt.Sprintf("this project does not admit %s — a repository is admitted when the project's published allow_repos names it and a job shape of its provider admits it — and a repository it does not admit runs on the per-repository job its own root deploys, so the entry would be the image of that job: a checkout: baked workflow of it that writes no image of its own is refused there (unbuiltOnBaked, D1191)",
				strings.Join(repos, ", "))
	}
	if len(unlooked) > 0 {
		return withheldLine("no default catalog entry written: Bitbucket project lookup failed for ", unlooked, "; see the log"),
			lookupErr.Error()
	}
	views, _ := e.repos(ctx)
	if repos := unreadRepos(e.lc, views); len(repos) > 0 {
		// The head's length is part of the bound: the line a person reads is
		// this one with the reporter's own label in front of it, and the names
		// it cuts are the run's log's business (withheldLineMax).
		return withheldLine("no default catalog entry written: this run read no fugaro.yaml of ", repos, "; nothing to do"),
			fmt.Sprintf("this run read no fugaro.yaml of %s: a repository it could not read keeps the per-repository job its own root deploys, whose image is this project's catalog default — where a checkout: baked workflow that writes no image of its own is refused (unbuiltOnBaked, D1191) — and a stage never plans from a repository it did not read (R13)",
				strings.Join(repos, ", "))
	}
	asked := config.Catalog{Entries: append(catalogEntries(cat), entry)}
	images, fromRepoImages := e.lc.RepoImagesEffective(node)
	for _, v := range views {
		if !v.Read() {
			// A view that could not be read carries its reason alone, nothing to
			// resolve workflows against — and it is one of unreadRepos' above.
			continue
		}
		for _, name := range slices.Sorted(maps.Keys(v.Cfg.Workflows)) {
			req := catalog.ImageRequest{Canonical: v.Repo, Provider: v.Provider, Workflow: v.Cfg.Workflows[name], Backend: catalog.Backend(e.lc.Backend())}
			if fromRepoImages {
				req.RepoImages = images
			} else {
				req.LegacyMap = images
			}
			// The workflow's image is asked of the resolver twice, with the catalog
			// this project has (nil for a project with none) and with the one the
			// entry would give it, because the entry is what makes a catalog exist at
			// all and the resolver reads a workflow's image_name, its needs and the
			// project's map only against one: a pin naming an entry this project
			// does not have is inert today and a refusal the moment the entry is
			// written, so the write is held back by it rather than turning a job that
			// runs the base image into one the deployer refuses.
			req.Catalog = cat
			if _, err := catalog.JobImage(req); err != nil {
				// A workflow whose image is already unresolvable is not what holds the
				// write back: the entry did not break it, and a project refused for it
				// would never get a default entry at all.
				continue
			}
			req.Catalog = &asked
			sel, err := catalog.JobImage(req)
			if err != nil {
				return fmt.Sprintf("no default catalog entry written: workflow %s of %s would stop resolving; fix the image it names", name, v.Repo),
					fmt.Sprintf("workflow %s of %s would stop resolving once this project has a catalog: %v — a workflow's image_name, its needs and the repository-to-image map (repo_images) are read only against one, and the entry is what makes one exist, so a job that runs the base image today would be refused the moment the entry is written",
						name, v.Repo, err)
			}
			if sel.Source != catalog.SourceCatalog || sel.Entry.Name != entry.Name {
				continue
			}
			return fmt.Sprintf("no default catalog entry written: workflow %s of %s writes no image of its own; give it a dockerfile", name, v.Repo),
				fmt.Sprintf("workflow %s of %s writes no image of its own, so the entry would be the image of a job that cannot run it and the deployer would refuse it (unbuiltOnBaked, D1191)",
					name, v.Repo)
		}
	}
	return "", ""
}

// unadmittedRepos is the repositories this project's config lists that no
// job shape of it admits, in the order the config names them: the repositories
// whose runs are per-repository ones.
//
// A repository is admitted when the project admits it on a job shape —
// projectpolicy.Admits' answer, which is the gate a run of a shared
// job is held to (internal/runner's admissionCheck, and internal/credsvc's
// pairShared on the serving side), read here on the config this run is about to
// publish rather than on the node: the job shape's own allow_repos when it names
// one, and the project's own enrolment otherwise.
func unadmittedRepos(ctx context.Context, projects *bbProjects, lc *localcfg.Config, node *projectpolicy.Policy) (out, unlooked []string, lookupErr error) {
	_, used := usedProviders(lc)
	if node != nil {
		for _, name := range config.Providers {
			projects.Want(node.AllowRepos, used[name]...)
		}
	}
	for _, name := range config.Providers {
		for _, canonical := range used[name] {
			ok, err := admittedByAJobShape(ctx, projects, lc, node, canonical)
			switch {
			case err != nil:
				unlooked, lookupErr = append(unlooked, canonical), err
			case !ok:
				out = append(out, canonical)
			}
		}
	}
	return out, unlooked, lookupErr
}

// unreadRepos is every repository this run was to read and read no workflows
// of: the repositories the reader answered with a view that says why, and the
// ones this project's config lists that it answered with no view of at all. A
// repository this run could not read keeps the per-repository job its own root
// deploys — a job the project's catalog default is the image of just as much as
// an unadmitted repository's — and its workflows are not this run's to read, so
// nothing here writes the entry on a guess at them (R13).
//
// A name is spelled the way this project's lists spell one ("github/acme/app")
// where the config names the repository's provider, and as the reader named it
// ("acme/app") where it does not: a repository this config does not list is
// still one the project lists (the published list names repositories a
// machine's config need not), and it is the reader that knows it.
//
// A repository the config lists with no provider is no repository this run
// reads, so it is not one the write waits for either (usedProviders is the same
// list the rest of this file walks).
func unreadRepos(lc *localcfg.Config, views []repoView) []string {
	read := map[string]bool{}
	for _, v := range views {
		if !v.Read() {
			continue
		}
		if p := repoProviderOf(lc, v.Repo); p != "" {
			if c, err := projectpolicy.Canonical(p, v.Repo); err == nil {
				read[c] = true
			}
		}
	}
	_, used := usedProviders(lc)
	var out []string
	for _, name := range config.Providers {
		for _, canonical := range used[name] {
			if !read[canonical] {
				out = append(out, canonical)
			}
		}
	}
	for _, v := range views {
		if v.Read() {
			continue
		}
		name := v.Repo
		if p := repoProviderOf(lc, v.Repo); p != "" {
			if c, err := projectpolicy.Canonical(p, v.Repo); err == nil {
				name = c
			}
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// admittedByAJobShape reports whether the project admits the repository on a
// job shape, which is what projectpolicy.Admits answers: the project's own
// enrolment (a job shape's own list is not read, D4190), on any job shape, since a
// job shape serves every forge.
//
// The enrolment is the node's allow_repos, and reading it is not a formality: a
// publish keeps the list the node holds and never re-seeds it from this config
// (publishAllowRepos), so a repository this config lists and the node does not
// admit is one whose runs every shared job refuses — the state `fugaro doctor`
// reports as allow-list-uncovered — and it keeps the per-repository job its own
// root deploys whatever the job shapes say.
//
// A node that is not there at all has no list to read, and this run's own
// publish is what seeds one from the repositories this config lists
// (publishAllowRepos seeds a node that is absent).
func admittedByAJobShape(ctx context.Context, projects projectpolicy.ProjectResolver, lc *localcfg.Config, node *projectpolicy.Policy, canonical string) (bool, error) {
	if node != nil {
		admitted, err := projectpolicy.AdmitRepoIn(ctx, projects, node.AllowRepos, node.BitbucketProjectPins, canonical)
		if err != nil || !admitted {
			return false, err
		}
	}
	return len(lc.JobShapes) > 0, nil
}
