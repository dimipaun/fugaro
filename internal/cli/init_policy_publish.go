package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// The publish half of the policy stage of `fugaro update`: the node every run
// of the project is admitted by, built from the local config and written by the
// one command the user runs, instead of a second command (`fugaro project
// policy publish`) after every config edit. The migration half stays where it
// was (init_policy_migrate.go); this file is the diff, the confirmation, the
// ETag write and the generation record. Both halves share one read, one
// ownership gate and one write path (policyMigrationFor), and both doors build
// the document through policyNodeForPublish, so the stage and
// `fugaro project policy publish` cannot drift into two builds of one node.

// policyPublish is the node the local config states, when the published one
// does not carry it.
type policyPublish struct {
	body    []byte
	pol     *projectpolicy.Policy
	drift   []policyDrift
	sources map[string]string // where each seeded allow_repos entry came from, for the printed list
	adopted bool              // no generation was recorded for this file, so this run adopts the published one (D854)
	warns   []string          // the accounts derivation's one-line warnings (T6), printed with the diff
}

// policyDrift is one member the local config states and the published node does
// not carry: what the three-way state prints, and what a re-seed writes back.
type policyDrift struct {
	Member string
	File   string // the local config's value, when it is a scalar worth printing
	Node   string // the published node's value, the same way
	// Lines, when set, is what the printer prints for this member instead of the
	// Member: File -> Node row. The accounts block is the one member that uses
	// it: it prints one count line per account and never a repository beside an
	// account (D3803).
	Lines []string
}

// publishedMode is the mode a local config's spelling asks for (AB8a): the word
// the mode's vocabulary dropped (D3009) is no mode of its own, and the answer
// the vocabulary gives for it is the mode it means. Every reader of a file's
// mode on the way to the published node asks it here, so neither the drift
// comparison nor the node a publish builds can put the word back into the node
// the migration has just taken it out of — which is what the update would
// otherwise do to the very node it converged, on every run of it. A live mode,
// and the empty spelling a config that states none carries, come back
// unchanged; the file itself loses the word in AB8b, not here.
func publishedMode(mode string) string {
	if policy.Mode(mode).Removed() {
		return policy.Mode(mode).Effective()
	}
	return mode
}

// repoImagesForPublish is the keep rule for the repository-to-image map's new
// member (R14, D3371): ImageMapEffective's rule one member over, and stated
// beside it for its reason — this file's map when it writes one, a written map
// with no entry included, which is how a published one is taken away on purpose,
// and the published node's otherwise.
//
// A nil answer is the whole of the answer, as it is for the old member: the
// publisher omits the key when the map names no entry, so a project that maps
// nothing keeps the node byte for byte what it was before the key existed. And
// the two halves cannot be one field, for the reason the old member's rule
// gives: "this file says nothing" must keep the node's map, and "this file says
// nothing is mapped" must take it away.
func repoImagesForPublish(lc *localcfg.Config, published projectpolicy.RepoImages) projectpolicy.RepoImages {
	effective := published
	if lc.RepoImages != nil {
		effective = projectpolicy.RepoImages(lc.RepoImages)
	}
	if len(effective) == 0 {
		return nil
	}
	return effective
}

// workflowImagesForPublish is this file's workflow_images merged into the
// published map: a publish sets this machine's own entries and keeps the ones
// other machines published. Nil when no entry is left, and the publisher then
// omits the key.
func workflowImagesForPublish(lc *localcfg.Config, published projectpolicy.WorkflowImages) projectpolicy.WorkflowImages {
	return lc.WorkflowImagesEffective(published)
}

// dropRemovedWorkflowImages brings lc's workflow_images in line with what other
// machines published, judged against the project config the file at path was
// last written from. A published entry the file no longer names is removed. A
// line still as that config had it is no change of this machine's: it follows
// the project config where that moved, and the node where only the node did
// (behind). An entry that config never held is another machine's own and stays.
// A read that fails changes nothing.
//
// A written empty map takes every entry away but one another machine added to
// the project config since; from a file older than the node (behind), only the
// entries the file was written with. The line returned says what was left.
func dropRemovedWorkflowImages(ctx context.Context, path string, lc *localcfg.Config, node projectpolicy.WorkflowImages, behind bool) (left string) {
	own := lc.WorkflowImages
	if own != nil && len(own) == 0 {
		lc.WorkflowImages = nil
		defer func() {
			if n := len(lc.WorkflowImagesEffective(node)); n > 0 {
				left = fmt.Sprintf("workflow_images: {} left %d entries: another machine published since; to clear them, add it back and run %s update", n, selfCommand())
			}
		}()
		if !behind {
			_, base, now, ok := workflowImageDocuments(ctx, path)
			for key, entry := range node {
				if now[key] == "" || now[key] == base[key] {
					lc.DropWorkflowImage(key, entry)
				}
			}
			if !ok && len(node) > 0 {
				return fmt.Sprintf("workflow_images: {} cleared %d entries; the project config was not read", len(node))
			}
			return ""
		}
	}
	if len(own) == 0 && len(node) == 0 {
		return ""
	}
	file, base, now, ok := workflowImageDocuments(ctx, path)
	if !ok {
		return ""
	}
	unnamed := 0
	for key, entry := range node {
		switch {
		case own[key] != "" || file[key] != "":
		case base[key] == entry:
			lc.DropWorkflowImage(key, entry)
		case now[key] == "":
			unnamed++
		}
	}
	for key, entry := range own {
		if lc.WorkflowImageMapped(key) || base[key] != entry {
			continue
		}
		switch theirs := node[key]; {
		case now[key] == "":
			lc.DropWorkflowImage(key, entry)
		case now[key] != entry && now[key] != theirs:
			// Published to the project config alone: this publish finishes it.
			lc.MapWorkflowImage(key, now[key])
		case now[key] != entry || (behind && theirs != ""):
			lc.TakeWorkflowImage(key, theirs)
		}
	}
	if unnamed > 0 {
		return keptWorkflowImagesLine(unnamed, "the project config")
	}
	return ""
}

// keptWorkflowImagesLine says how many published entries where does not name, and
// how to remove one: only a person's update can, so an agent's session is told no way.
func keptWorkflowImagesLine(n int, where string) string {
	return keptLine("workflow_images", n, where)
}

func keptLine(member string, n int, where string) string {
	line := fmt.Sprintf("%s: kept %d not in %s", member, n, where)
	if agentMarker(os.Getenv, stdinIsTerminal(os.Stdin)) != "" {
		return line
	}
	return line + fmt.Sprintf("; to remove one, add it, run %s update, delete it, run it again", selfCommand())
}

// workflowImageDocuments is workflow_images in the file at path, in the project
// config that file was last written from, and in the published one now.
func workflowImageDocuments(ctx context.Context, path string) (own, base, now map[string]string, ok bool) {
	type doc struct {
		WorkflowImages map[string]string `yaml:"workflow_images"`
	}
	var b, n doc
	file, ok := projectDocuments(ctx, path, &b, &n)
	if !ok {
		return nil, nil, nil, false
	}
	return file.WorkflowImages, b.WorkflowImages, n.WorkflowImages, true
}

// projectDocuments decodes into base the project config the file at path was
// last written from, and into now the published one. The generation is the
// file's own: a publish earlier in the run moves the one of a config in memory
// and not its map. ok is false unless all three were read.
func projectDocuments(ctx context.Context, path string, base, now any) (file *localcfg.Config, ok bool) {
	file, err := localcfg.Load(path)
	if err != nil || file.ProjectConfigGeneration == "" {
		return nil, false
	}
	s, err := cfgSessionFor(ctx, file)
	if err != nil {
		return nil, false
	}
	defer s.b.Close()
	s.warn = io.Discard
	if s.project == nil {
		return nil, false
	}
	data, known, err := s.base(ctx, s.project)
	if err != nil || !known || s.read(ctx, s.project) != nil || !s.project.exists || s.check(s.project, s.project.theirs) != nil {
		return nil, false
	}
	decode := func(data []byte, into any) bool {
		return yamledit.SafeDecode(func() error { return yaml.Unmarshal(data, into) }) == nil
	}
	if !decode(data, base) || !decode(s.project.theirs, now) {
		return nil, false
	}
	return file, true
}

// workflowImagesBehind is the map a file behind the node may publish: the node
// wins an entry the two name differently, as it does for the file's other keys
// (D854), except one this run mapped from the repository itself.
func workflowImagesBehind(lc *localcfg.Config, node projectpolicy.WorkflowImages) projectpolicy.WorkflowImages {
	out := workflowImagesForPublish(lc, node)
	for key, entry := range node {
		if _, ok := lc.WorkflowImages[key]; ok && !lc.WorkflowImageMapped(key) {
			out[key] = entry
		}
	}
	return out
}

// workflowImagesLines is what `project policy publish` says about
// workflow_images: the entries it kept or replaced where this config, as the
// person wrote it, and the node differ.
func workflowImagesLines(own map[string]string, old, pol *projectpolicy.Policy) (lines []string) {
	if own != nil && len(own) == 0 {
		return []string{"workflow_images: {} clears published entries at every publish while it is in this config; run " + selfCommand() + " update to drop it"}
	}
	for _, key := range slices.Sorted(maps.Keys(own)) {
		var was string
		if old != nil {
			was = old.WorkflowImages[key]
		}
		switch now := pol.WorkflowImages[key]; {
		case now != "" && now != own[key]:
			lines = append(lines, fmt.Sprintf("workflow_images[%s]: took the published %s", pluginwire.Printable(key), pluginwire.Printable(now)))
		case now != "" && was != "" && was != now:
			lines = append(lines, fmt.Sprintf("workflow_images[%s]: replaced the published %s with %s", pluginwire.Printable(key), pluginwire.Printable(was), pluginwire.Printable(now)))
		}
	}
	kept := 0
	for key := range pol.WorkflowImages {
		if _, ok := own[key]; !ok {
			kept++
		}
	}
	if len(own) > 0 && kept > 0 {
		lines = append(lines, keptWorkflowImagesLine(kept, "this config"))
	}
	return lines
}

// localRunsForPublish overlays this file's local_runs mode and repository
// entries on the node's, so a file silent about them (or about one repository)
// never drops what another machine published.
func localRunsForPublish(lc *localcfg.Config, node *projectpolicy.LocalRuns) *projectpolicy.LocalRuns {
	var out projectpolicy.LocalRuns
	if node != nil {
		out.Mode, out.Repos = node.Mode, maps.Clone(node.Repos)
	}
	if lc.LocalRuns.Mode != "" {
		out.Mode = lc.LocalRuns.Mode
	}
	for repo, mode := range lc.LocalRuns.Repos {
		if out.Repos == nil {
			out.Repos = projectpolicy.LocalRunsRepos{}
		}
		out.Repos[repo] = mode
	}
	if out.Mode == "" && len(out.Repos) == 0 {
		return nil
	}
	return &out
}

// policyConfigDrift is the members of the published node the local config is
// the source of and that the node does not carry, in the order a diff reads.
//
// Two members are not the config's: the mobile block and the app's
// crash-report switch beside it, whose source is the publisher's own default
// for a node that carries neither (projectpolicy.MobileForPublish and
// MobileCrashReportsForPublish, O9), and the rows are there for the same reason
// the config's own are — a publish would write a member the node does not
// carry, and a stage that could not see it would leave the node at the release
// behind for ever. They are the only members of the list a config cannot state.
//
// The comparison is the JSON both sides spell, so a member the node omits and a
// config that states nothing for it are one value (the carrier's omitempty is
// what drops an empty list on the way in). Only the members a config edit has to
// reach a run through are compared: allow_repos is the node's own (no command of
// this release writes it from the local config), and `providers` reaches a run
// through its own job's copy, not through this node (F9), so a config whose only
// difference is its providers: block is no reason to rewrite what every run of
// the project is admitted by. The credentials block is not in that list any
// more: this release's local config carries it (credential_cascade), so it is
// compared below through the publisher's own merge (D2607).
//
// The file's mode is compared as the mode it asks for (publishedMode), which is
// AB8a's rule and the reason the comparison is not the two spellings.
func policyConfigDrift(lc *localcfg.Config, p *projectpolicy.Policy, identities map[string]string) []policyDrift {
	if lc.Budget == nil || p == nil {
		// A config with no budget block names no budget backend, so the stage
		// reads no node for it at all (policyNodeUnreachable); and a node the
		// database holds as empty is nothing to differ from.
		return nil
	}
	var out []policyDrift
	add := func(member string, file, node any, show bool) {
		if jsonText(file) == jsonText(node) {
			return
		}
		d := policyDrift{Member: member}
		if show {
			d.File, d.Node = jsonText(file), jsonText(node)
		}
		out = append(out, d)
	}
	add("local_runs", localRunsForPublish(lc, p.LocalRuns), p.LocalRuns, false)
	// The file's own mode is asked through the vocabulary (AB8a): the word the
	// mode's vocabulary dropped (D3009) is no mode of its own — a file that
	// spells it asks for the mode it means, which is the mode the migration has
	// just written into the published node — so a row comparing the two
	// spellings would report this stage's own rewrite as a difference, and the
	// publish that followed would put the word back into the node the step
	// exists to take it out of. The node's side is its own bytes: a node that
	// carries no mode at all is a member this file states and the node does not,
	// which is what the settings read marks unpublished. The file itself loses
	// the word in AB8b, not here.
	add("budget.mode", publishedMode(lc.BudgetMode()), p.Budget.Mode, true)
	add("budget.per_run_usd", lc.Budget.PerRunUSD, p.Budget.PerRunUSD, true)
	add("budget.max_run_tokens", lc.Budget.MaxRunTokens, p.Budget.MaxRunTokens, true)
	add("budget.allowed_models", allowedModelsForPublish(lc, p), p.Budget.AllowedModels, false)
	add("model_prices", pricesForPublish(lc, p), p.Prices, false)
	add("base_branch", lc.BaseBranch, p.BaseBranch, true)
	if lc.Routing != nil && lc.Routing.Claude != nil {
		add("routing", lc.Routing, p.Routing, false)
	}
	if lc.ReviewFloor != nil {
		if floor, err := lc.ReviewFloorPolicy(); err == nil {
			add("review_floor", floor, p.ReviewFloor, false)
		}
	}
	// The follow-up trust is the floor's case one member over (R12, R13): the
	// node is where every run of the project reads whose comments steer it, so a
	// config that states the block where the node does not carry it is exactly
	// the gap this stage exists to close — without the row the owner's own
	// `followup:` edit would reach no run until they ran the explicit publish,
	// which is the second command the HARD RULE forbids. It is compared through
	// the publisher's own keep rule, which is the floor's rule: a config that
	// states nothing keeps the node's value and is no difference — nil would
	// read as a difference against every node that carries one, and the value
	// is then deliberately the node's (R13) — while a written block, the empty one
	// that clears the trust included, is the operator's edit and is reported
	// like any other.
	if lc.Followup != nil {
		add("followup", followupForCompare(lc.Followup), followupForCompare(p.Followup), false)
	}
	// The verifier list is compared the same way and for the same reason: the
	// node is where the credentials service's list comes from, so a config edit
	// that names a verifier and a node that carries none is exactly the gap
	// this stage exists to close. A config silent about the list names nothing
	// — it keeps the node's (localcfg's rule) — and a written empty one differs
	// from a node that still carries a list, which is the removal an operator
	// has to see.
	if lc.VerifierAccounts != nil {
		add("verifier_accounts", *lc.VerifierAccounts, p.VerifierAccounts, false)
	}
	// The same rule for the image catalog (D1140): a config silent about it
	// keeps the node's, and a config that states one, an empty one included,
	// differs from a node that carries another, so a catalog-only edit reaches
	// the node through `fugaro update` with no second command.
	if lc.ImageCatalog != nil {
		cat := lc.ImageCatalogEffective(nil)
		add("image_catalog", cat, p.ImageCatalog, false)
		// The services the entries declare are derived from that same catalog
		// (D1904) and travel as a key of their own (F20), so a config that adds
		// or removes one is a difference this comparison has to see: comparing
		// the catalog alone would leave an entry's services on the node exactly
		// as they were, and the run would start what the operator just removed.
		add("image_services", projectpolicy.ImageServicesFromCatalog(cat), p.ImageServices, false)
		// The hosts a fenced command may reach are derived from that same
		// catalog (F6, R1) and travel as a key of their own, so a config that
		// adds or removes one is a difference this comparison has to see:
		// comparing the catalog alone would leave an entry's egress on the node
		// exactly as it was, and the runner would keep reaching what the
		// operator just removed.
		add("image_egress", projectpolicy.ImageEgressFromCatalog(cat), p.ImageEgress, false)
		// The leak-scan allowances a catalog states (issue #5146) are derived
		// from that same catalog and travel as a key of their own (F20), so a
		// config that allows a path and a node that carries none is the gap this
		// stage exists to close: the rebuild reads the node, and an allowance
		// that never reached it would leave the finding in every image built
		// there.
		add("image_scan_allow", projectpolicy.ScanAllowFromCatalog(cat), p.ImageScanAllow, false)
		add("image_downloads", projectpolicy.ImageDownloadsFromCatalog(cat), p.ImageDownloads, false)
	}
	// The repo-to-image map is compared the same way and for the same reason
	// (D1906): it is where a run's own repository is looked up, so a config that
	// maps a repository and a node that carries no map is exactly the gap this
	// stage exists to close — every run of that repository would take the
	// catalog's default image instead of the one the owner mapped it to. A
	// config silent about the map keeps the node's, and a written empty one
	// differs from a node that still maps something, which is the removal an
	// operator has to see.
	if lc.ImageMap != nil {
		// Both sides are the block's own type, so what is compared is the JSON
		// the node is written with — the escaped keys — and not the config
		// spelling of a name against the node's (ImageMap).
		add("image_map", projectpolicy.ImageMap(lc.ImageMapEffective(nil)), p.ImageMap, false)
	}
	// The repository-to-image map in its new form is compared the same way and
	// for the same reason (R14, D3371), one member over: from L11 on it is where
	// a run's own repository is looked up, so a config that maps a repository
	// and a node that carries no repo_images is exactly the gap this stage
	// exists to close. The row above stays while a file or a node still holds
	// the old member: `update` migrates it (migratedImageMapConfig), and the two
	// rows are then what the operator's diff reads, one naming what leaves the
	// file and one naming what the node gains.
	//
	// The map the file states is the effective one, so a machine whose config
	// predates the field does not report the node's own map back at it as a
	// difference the next run would publish on every update.
	if lc.RepoImages != nil {
		add("repo_images", repoImagesForPublish(lc, nil), p.RepoImages, false)
	}
	// The workflow-to-image map reaches the profile-job launcher off this node
	// (IM7, F29). It is compared through the publisher's own merge, so an entry
	// only another machine names is no difference.
	add("workflow_images", workflowImagesForPublish(lc, p.WorkflowImages), p.WorkflowImages, false)
	// The bake switch reaches a run off this node too (D1901), so a config that
	// states it where the node states the other answer is a difference a publish
	// closes. It is compared by the publisher's own keep rule, which is the
	// orchestrator line's reason: the node's value is handed to the rule, so a
	// config that writes nothing is not reported as a difference — nil would
	// read as a difference against a node that states either answer — while a
	// written false against a node that says nothing (or true) is exactly the
	// edit this stage exists to carry.
	if lc.BakeRepos != nil {
		add("bake_repos", lc.BakeReposEffective(p.BakeRepos), p.BakeRepos, false)
	}
	// The clone URLs reach a run off this node and nowhere else — a job's
	// environment carries none of them — and the block's source is this file
	// since SD5 (D842), so a config that states one where the node carries
	// another is exactly the gap this stage exists to close: without the
	// comparison, `fugaro project clone-url set` names `fugaro update` and the
	// update publishes nothing. It is compared by the publisher's own keep rule
	// (CloneURLsEffective), so a config that writes no block is not reported —
	// nil would read as a difference against every node that carries one, and
	// the block is then deliberately the node's own (D844) — while a written
	// empty block against a node that carries entries is the removal an
	// operator has to see.
	if lc.CloneURLs != nil {
		add("clone_urls", projectpolicy.CloneURLs(lc.CloneURLsEffective(nil)), p.CloneURLs, false)
	}
	// The binaries block reaches a run off this node and nowhere else (D981,
	// D983) — no job's environment carries it — and the local config is its
	// carrier from this release on (AR1, D987), so a config that states one
	// where the node carries another is exactly the gap this stage exists to
	// close: without the comparison, the operator's own `binaries:` edit would
	// reach no run until they ran the explicit publish, which is the second
	// command the HARD RULE forbids. It is compared by the publisher's own keep
	// rule (BinariesEffective), the clone_urls line's reason: a config that
	// writes no block is not reported — nil would read as a difference against
	// every node that carries a block, and the block is then deliberately the
	// node's own (D987) — while a written block, the empty one that clears the
	// list included, is the operator's edit and is reported like any other.
	if lc.Binaries != nil {
		add("binaries", lc.BinariesEffective(p.Binaries), p.Binaries, false)
	}
	// The designated repository reaches a run off this node and nowhere else
	// (D2750, D2751; periodic-reviews R14), and the local config is its carrier,
	// the binaries block's line word for word: without the comparison the
	// operator's own `reports_commit:` edit would reach no run until they ran the
	// explicit publish, which is the second command the HARD RULE forbids. It is
	// compared by the publisher's own keep rule (ReportsCommitEffective), so a
	// config that writes no block is not reported — nil would read as a
	// difference against every node that carries a designation, and the block is
	// then deliberately the node's own (D987) — while a written block, the empty
	// one that takes the designation away included, is the operator's edit and is
	// reported like any other.
	if lc.ReportsCommit != nil {
		add("reports_commit", lc.ReportsCommitEffective(p.ReportsCommit), p.ReportsCommit, false)
	}
	if lc.ConfigMirror != nil {
		add("config_mirror", lc.ConfigMirrorEffective(p.ConfigMirror), p.ConfigMirror, false)
	}
	// The crafts, their credentials and their pools reach a run off this node
	// and nowhere else (docs/model-crafts §1–3), and the local config is their
	// carrier from this release on (MC18, D1667), so a config that states one
	// where the node carries another is exactly the gap this stage exists to
	// close: without the comparison the operator's own `credentials:` or
	// `crafts:` edit would reach no run until they ran the explicit publish,
	// which is the second command the HARD RULE forbids.
	//
	// Each row is compared through the publisher's own merge — the one
	// buildProjectPolicy writes the node with — and not by a rule of its own
	// here, the clone_urls line's reason: a config that states nothing is then
	// not reported as a difference (the merge hands the node's own member back,
	// so the two sides are one document and the row is silent), while a written
	// block is the operator's edit and is reported like any other. A pool the
	// config states and the node cannot carry is not a difference either: the
	// publish leaves it out and names it (D2608), so reporting it would send the
	// operator to a command that cannot close the gap it fired on — the rule the
	// accounts entry above follows.
	craftCreds := publishedCraftCredentials(lc, p)
	add("craft_credentials", craftCreds, p.CraftCredentials, false)
	craftPools, _ := publishedCraftPools(lc, p, craftCreds)
	add("craft_pools", craftPools, p.CraftPools, false)
	add("crafts", publishedCrafts(lc, p), p.Crafts, false)
	// The routing table is the same case one key over (RT4, R21, F49): the
	// key's presence on the node is what tells the credentials service the
	// installation is migrated (PL3), and the node is where a run reads it —
	// no job's environment carries a table — so a config that states one where
	// the node carries none is exactly the gap this stage exists to close:
	// without the row the owner's own `model_routing:` block would reach no run
	// until they ran the explicit publish, which is the second command the HARD
	// RULE forbids. It is compared through the publisher's own merge, the craft
	// rows' reason, and it is handed the craft_pools this publish would write
	// (craftPools above): the pools travel in both blocks, so the row and the
	// node cannot come to describe different projects.
	add("model_routing", modelRoutingForPublish(lc, p, craftPools, p.AllowRepos), p.ModelRouting, false)
	// The cascade and the model grades are the same case one block over
	// (D2607, F5, F6): the local config is their carrier from this release on,
	// so a config that states a member the node does not carry is exactly the
	// gap this stage exists to close — without the comparison the operator's
	// own `credential_cascade:` or `model_grades:` edit would reach no run
	// until they ran the explicit publish, which is the second command the HARD
	// RULE forbids. Each is compared through the publisher's own merge, the
	// craft rows' reason: a config that states nothing is not reported as a
	// difference (the merge hands the node's own member back, so the two sides
	// are one document and the row is silent), while a written block is the
	// operator's edit and is reported like any other.
	if lc.CredentialCascade != nil {
		add("credentials", publishedCredentials(lc, p.Credentials), p.Credentials, false)
	}
	// The engines and the project's pick from them are the same case one block
	// over (B4, T2 of docs/engines, D4120): the local config is their carrier
	// from this release on and the node is where a run reads them — no job's
	// environment carries a catalog — so a config that states one where the node
	// carries none is exactly the gap this stage exists to close: without the
	// rows the owner's own `engines:` or `engine:` edit would reach no run until
	// they ran the explicit publish, which is the second command the HARD RULE
	// forbids. Each is compared through the publisher's own merge, the rows
	// above's reason: a config that states nothing is not reported as a
	// difference (the merge hands the node's own member back, so the two sides
	// are one document and the row is silent), while a written catalog or pick is
	// the operator's edit and is reported like any other.
	engines, enginePick := publishedEngines(lc, p)
	add("engines", engines, p.Engines, false)
	add("engine", enginePick, p.Engine, false)
	// The pause block is the same case one key over (R11, D3184, D3187, D3190):
	// the local config carries it and the node is what the credentials service
	// reads, so a config that states a member the node does not carry is
	// exactly the gap this stage exists to close — without the comparison the
	// operator's own `pause:` edit would reach no run until they ran the
	// explicit publish, which is the second command the HARD RULE forbids. It
	// is compared through the publisher's own merge, the rows above's reason: a
	// config that states nothing is not reported as a difference, while a
	// written block is the operator's edit and is reported like any other.
	if lc.Pause != nil {
		add("pause", pauseForPublish(lc, p.Pause), p.Pause, false)
	}
	add("orchestrator_deadlines", lc.OrchestratorDeadlinesEffective(p.OrchestratorDeadlines), p.OrchestratorDeadlines, false)
	add("landing_policy", lc.LandingPolicyEffective(p.LandingPolicy), p.LandingPolicy, true)
	add("orchestrator_runs_per_task", lc.RunsPerTaskEffective(p.RunsPerTask), p.RunsPerTask, true)
	// The triage switch reaches a run off this node too (D1854), so a config
	// that states it where the node states the other answer is a difference a
	// publish closes, and it is compared the bake switch's way: the node's value
	// is handed to the publisher's keep rule, so a config that writes nothing is
	// not reported as a difference — nil would read as one against a node that
	// states either answer — while a written false against a node that says
	// nothing (or true) is exactly the edit this stage exists to carry.
	if lc.Triage != nil {
		add("triage", lc.TriageEffective(p.Triage), p.Triage, false)
	}
	// The review-against-task switch reaches a run off this node too (R7 of
	// docs/review-against-task/), so a config that states it where the node
	// states the other answer is a difference a publish closes, and it is
	// compared the triage switch's way: the node's value is handed to the
	// publisher's keep rule, so a config that writes nothing is not reported as
	// a difference — nil would read as one against a node that states either
	// answer — while a written false, the project-wide default (D2935), against
	// a node that says nothing (or true) is exactly the edit this stage exists
	// to carry.
	if lc.ReviewAgainstTask != nil {
		add("review_against_task", lc.ReviewAgainstTaskEffective(p.ReviewAgainstTask), p.ReviewAgainstTask, false)
	}
	// The member's switch for the personal half of a workspace's credentials
	// reaches the workspace's service off this node and nowhere else (R9 of
	// docs/workspace-credentials/, WC6, D2972) — the service reads the member's
	// PUBLISHED policy, never anything on the member's disk — so a config that
	// states it where the node states the other answer is a difference a publish
	// closes, and it is compared the triage switch's way: the node's value is
	// handed to the publisher's keep rule, so a config that writes nothing is
	// not reported as a difference — nil would read as one against a node that
	// states either answer — while a written true against a node that says
	// nothing (or false) is exactly the edit this stage exists to carry. Without
	// the row the member's admin's own act would reach no run: `settings set`
	// writes the local config, and `fugaro update` — the one command that brings
	// an installation forward — is where the node learns it.
	if lc.PersonalWorkspaceTokens != nil {
		add("personal_workspace_tokens", lc.PersonalWorkspaceTokensEffective(p.PersonalWorkspaceTokens), p.PersonalWorkspaceTokens, false)
	}
	// The pools' subscription switch reaches a run off this node too (F22,
	// D1636), so a config that states it where the node states the other answer
	// is a difference a publish closes, and it is compared the triage switch's
	// way: the node's value is handed to the publisher's keep rule, so a config
	// that writes nothing is not reported as a difference — nil would read as
	// one against a node that states either answer — while a written true
	// against a node that says nothing (or false) is exactly the edit this
	// stage exists to carry. Without the row the owner's own act would reach no
	// run: `settings set subscription_spread true` writes the local config, and
	// `fugaro update` — the one command that brings an installation forward —
	// is where the node learns it.
	if lc.SubscriptionSpread != nil {
		add("subscription_spread", lc.SubscriptionSpreadEffective(p.SubscriptionSpread), p.SubscriptionSpread, false)
	}
	// The orchestrator block is compared by the publisher's own keep rule
	// (D1239, D1234): a config that states a block that sets a key differs from
	// a node carrying another — or none — so a guardrail-only edit reaches the
	// node through `fugaro update` with no second command. The node's own block
	// is handed to the rule here, where the catalog's line passes nil: a written
	// block that sets no key is not a statement but the absent one
	// (OrchestratorEffective, SetsNothing), so comparing against nil would
	// report a difference a publish does not close.
	if lc.Orchestrator != nil {
		add("orchestrator", lc.OrchestratorEffective(p.Orchestrator), p.Orchestrator, false)
	}
	// The members a publish DERIVES from the local config are compared too, by
	// their own derivation: the accounts block, which is each account's OWN
	// claude_accounts.<name>.allow_data_to (DeriveOwnAccounts, D3800), and each
	// profile's list of the accounts it serves. Without them a config edit that
	// only declares an account is a config the node never learns: the account
	// keys are looked up per account here and the naming profile beside them, so
	// a profile that gains a name moves this member and nothing else.
	//
	// The comparison is the derivation and never the profiles block as a whole,
	// because the rest of a profile is the node's own — `fugaro project repos
	// add` writes its allow_repos — and a publish that fired on those would
	// rewrite the node on every run of the project without ever closing the gap
	// it fired on.
	// The node's own allow_repos is handed to the derivation, so a workspace
	// pattern account (D3937) is compared as the pattern the allow-list
	// qualifies its owner with (D3934, R3): the drift a publish closes. The
	// derivation's warnings are not this comparison's to print — the publish it
	// sends the operator to prints them, and a row here would fire on every run
	// without ever converging.
	profiles := policyJobShapes(lc)
	accounts, _, err := projectpolicy.DeriveOwnAccountsAdmitting(lc.ClaudeAccounts, lc.ProjectSecrets, lc.PolicyRepos(), p.AllowRepos)
	if err != nil {
		// The config names an account that cannot be published at all (one no
		// field defines, a repository an account names whose repos entry carries
		// no provider). There is no pair of documents to compare then, and the
		// entry stands for the member: it sends the run to the publisher, whose
		// own refusal names the file and the entry to fix.
		out = append(out, policyDrift{Member: "accounts"})
		return out
	}
	// The member is printed as one count line per account (D3803), never as the
	// repositories beside an account: the drift row carries the lines, and the
	// printers print them instead of a Member: File -> Node row. The lines are
	// the node's against the derivation's, so a reach that moved over other
	// repositories at the same count is a line marked as changed here too —
	// otherwise the one row this comparison fired on would read as no change.
	if jsonText(accounts) != jsonText(p.Accounts) {
		out = append(out, policyDrift{Member: "accounts", Lines: accountDiffText(p.Accounts, accounts)})
	}
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		if _, ok := p.JobShapes[name]; !ok {
			// The NAME is a difference a publish closes, and the only one in
			// the block this comparison reports: a config that defines a
			// profile the node does not carry is a profile nothing resolves —
			// a workflow that names it, and the default of a provider (R8) —
			// and `fugaro update` writing the default profile of a provider a
			// project uses is exactly that config (S5, R1, D2310): the node of
			// an installation that never carried one learns it here, in the
			// same run, or the shared job the installation stage deploys is a
			// job no policy names. The contents are still not compared, for
			// the reason above them: a publish that fired on those would
			// rewrite the node on every run without closing the gap it fired
			// on.
			out = append(out, policyDrift{Member: "job_shapes." + name, File: jsonText(profiles[name])})
		}
	}
	// The account-choice keys are compared too — the project's
	// default_claude_account and each stage's own claude_account — because
	// this file is their only store and the publish is what carries them
	// (docs/mixed-credentials/spec.md §11): the runner reads them off the
	// published node alone (resolveMixedStages, mixedDefaultAccount), so a
	// config that names an account while the node does not carry it is a
	// launch that admits the mix and a job that mounts the token beside a
	// runner that never sees the keys (B7).
	//
	// They are compared whether or not this file states them, which is the
	// derived members' rule above and not the keep rule review_floor, the
	// verifier list and the catalog get: the publisher COPIES these members
	// from the file and keeps none of them, so a file silent about the key
	// states no account — the node it builds carries no member — and a node
	// that names one is a difference only a publish closes. The stage names
	// are the union of the two documents' for the same reason: an entry the
	// node carries and the file does not is a stage the publish takes off the
	// account, and comparing the file's own stages alone would leave the
	// runner serving it there.
	//
	// A stage the release behind cannot read is not one of these members on the
	// file's side (config.AccountStageHeldBack, the publisher's own rule): the entry
	// stays in the local config and the publisher writes nothing for it, so
	// reporting it here would be a difference no publish closes — the operator
	// would be sent to a command that cannot close the gap it fired on. The
	// node's side is compared as it is: a node that carries such an entry is
	// still a difference, and the publish takes it off.
	fileAccounts, nodeAccounts := configAccountValues(lc), policyAccountValues(p)
	for _, member := range accountChoiceNames(fileAccounts, nodeAccounts) {
		add(member, fileAccounts[member], nodeAccounts[member], false)
	}
	// The Bitbucket token's own block is derived from the local config as the
	// typed family below it is, and it is the block the credentials service's
	// proxy is admitted by (G3): whether a repository's git credential is
	// brokered instead of mounted is the published node's answer alone, so a
	// config that forwards while the node carries no block — or one that carries
	// a block the config does not state — is a project whose runs and whose
	// operator disagree about where the credential comes from.
	//
	// The block is derived from the inventory and allow_data_to, never from the
	// local proxy key (D3911). A machine that states no entry and derives no block
	// leaves the node's alone: it may simply not hold the inventory.
	state := lc.ProjectSecrets
	if token, err := projectpolicy.DeriveBitbucketTokenFor(lc.PolicyRepos(), state); err == nil {
		if _, stated := state[config.BitbucketSecret]; stated || token != nil {
			add(bitbucketTokenKey, token, p.BitbucketToken, false)
		}
	}
	// The typed Bitbucket tokens are DERIVED from the local config, like the
	// accounts block and for a stronger reason: the node is the only place the
	// credentials service learns what each token reaches (R5), and this key is
	// new with a release that does not move the node's version — so an
	// installation whose node is already at this version has NO migration step
	// that would carry it, and this comparison is the whole of what makes
	// `fugaro update` publish it. Without the row the operator's own records
	// reach no run, and the one command the upgrade is would need a second one.
	//
	// It is compared by the derivation and not by the records as written, which
	// is the accounts rule above: the node's spelling of a coverage entry is
	// provider-qualified and the file's is not, so comparing the file's own
	// form would report a difference on every run — a publish on every update,
	// forever. A derivation the config cannot state is reported as the member
	// alone (the accounts case), and the publisher's own refusal names the
	// entry to fix.
	//
	// A config that names no record derives none, and a node that carries the
	// key is then a difference this stage closes: removing the block is how an
	// operator takes the tokens away, and it is a removal they have to see.
	tokens, err := projectpolicy.DeriveBitbucketTokens(lc.BitbucketTokens, identities)
	if err != nil {
		out = append(out, policyDrift{Member: projectpolicy.BitbucketTokensKey})
		return out
	}
	add(projectpolicy.BitbucketTokensKey, tokens, p.BitbucketTokens, false)
	// The mobile block is one of the two members of this comparison whose source
	// is neither this machine's config nor the node: a publish writes the node's
	// own block when it carries one and O9's defaults when it does not
	// (projectpolicy.MobileForPublish), so the row is silent for a node that
	// carries a block — the switches are the project's own answers and this
	// machine has no opinion about them — and fires for a node published before
	// the key existed, which is the node an installation at the release behind
	// holds.
	//
	// It is the typed Bitbucket tokens' argument and the whole of what makes
	// O9's "on in policy, answering only after `update` publishes it" true: the
	// key is new with a release that does not move the node's version, so an
	// installation whose node is already at this version has NO migration step
	// that would carry it, and without this row the stage would find nothing to
	// do about a node that is current in every other member — the pairing route
	// would answer `mobile_disabled` for every installation that ran the update,
	// and the block would reach a node only where an operator had written one by
	// hand. It is compared through the publisher's own function rather than by a
	// rule of its own here, so the node this stage decides on and the node the
	// publish writes cannot disagree (F40, the plan's global constraint).
	add("mobile", projectpolicy.MobileForPublish(p.Mobile), p.Mobile, false)
	// The app's crash-report switch is the row above's twin and it is a key of
	// its own, beside the block and never inside it (policy.go's
	// Policy.MobileCrashReports): a member added inside the block would be
	// refused by every reader of the release behind — the block decodes strictly
	// — which is exactly what update promises never to do while runs are in
	// flight. So the switch travels as a tolerated top-level key, and this row
	// is what carries it: the node's own answer where it carries one, and the
	// publish's default otherwise (MobileCrashReportsForPublish), so a node
	// published before the key existed is a difference this stage reports and
	// publishes once, and the run after finds nothing.
	add(projectpolicy.MobileCrashReportsKey, projectpolicy.MobileCrashReportsForPublish(p.MobileCrashReports), p.MobileCrashReports, false)
	return out
}

// followupForCompare is a follow-up trust as the drift comparison has to read
// it, on either side: a block whose trusted list is empty is the block with no
// list at all. The Realtime Database keeps no member for an empty list (the
// rule binaries.go states), so a file stating `followup: {trusted: []}`
// publishes `"trusted":[]` and the node reads back with `trusted` null — and
// comparing the two spellings reports the publish's own write as a difference
// on that update and every later one, which the check after the write refuses
// (init_policy_migrate.go). The switch is left as it stands: a written false is
// a value the database keeps, and one that differs from the node's is the edit
// this stage exists to carry.
func followupForCompare(f *config.Followup) *config.Followup {
	if f == nil || len(f.Trusted) > 0 {
		return f
	}
	c := *f
	c.Trusted = nil
	return &c
}

// stageAccountMember is the member a stage's account is published under: the
// node spells the stage accounts as one member keyed by stage, so this is the
// key inside it that a diff and a widening sentence name.
func stageAccountMember(stage string) string { return "claude_account_stages." + stage }

// configAccountValues is the account-choice members this file states, keyed the
// way the published node spells them, with the keys it states nothing for left
// out. The two are the keys `settings set` writes (internal/settings, the
// claude_account entries), and the key names are what the diff and the widening
// sentence show an operator. A stage the release behind cannot read is left out
// as well, because the publish states nothing for it either
// (config.AccountStageHeldBack): the member this function reports is the one a
// publish would write, and a stage held back is not.
func configAccountValues(lc *localcfg.Config) map[string]string {
	out := map[string]string{}
	if lc.DefaultClaudeAccount != "" {
		out["default_claude_account"] = lc.DefaultClaudeAccount
	}
	for stage, choice := range lc.ClaudeAccountStages {
		if choice.ClaudeAccount == "" || config.AccountStageHeldBack(stage) {
			continue
		}
		out[stageAccountMember(stage)] = choice.ClaudeAccount
	}
	return out
}

// accountChoiceNames is the account-choice members either side names, in the
// order both diffs read: the project's default, then the stages by name.
func accountChoiceNames(sides ...map[string]string) []string {
	names := map[string]bool{}
	for _, side := range sides {
		for name := range side {
			names[name] = true
		}
	}
	var out []string
	if names["default_claude_account"] {
		out = append(out, "default_claude_account")
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		if name != "default_claude_account" {
			out = append(out, name)
		}
	}
	return out
}

// splitAccountChoices separates a re-seed's unwritten members into the
// account-choice keys and everything else, in the order they came. The two take
// different remedies in the refusal (applyPolicyReseed), so the split happens
// where the sentence is built rather than in the members' own shape: a member
// that is an account choice is recognised by name and prefix, which is the same
// spelling stageAccountMember and the published node use.
func splitAccountChoices(hand []string) (accounts, rest []string) {
	for _, member := range hand {
		if member == "default_claude_account" || strings.HasPrefix(member, "claude_account_stages.") {
			accounts = append(accounts, member)
			continue
		}
		rest = append(rest, member)
	}
	return accounts, rest
}

// jsonText is a value as the two documents spell it, with the empty forms
// folded onto the absent one: a node that omits a member and a config that
// states an empty list for it mean the same thing, and comparing their bytes
// would report a difference no publish can close.
func jsonText(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return "?"
	}
	switch string(b) {
	case "null", "[]", "{}":
		return ""
	}
	return string(b)
}

// policyConfigPath is the local config file this installation's policy keys live
// in: the file a publish records the published generation in (D854), and the
// file a re-seed writes.
//
// It is worked out from the project and the environment rather than handed down,
// because the path the run selected is not handed down to the publish — the
// engine that reaches it holds the run and its flags, and the function below
// reaches the publish without them (policyMigrationFor). $FUGARO_CONFIG wins
// when it holds this project, the
// project's own path under the config directory (localcfg.ProjectPath)
// otherwise: the two places a project config is. A file that does not load as
// this project is never taken for it, and a run whose config is somewhere else
// entirely (`--config`) gets no path at all — the publish half is then left out
// of the plan rather than recording a baseline in a file it was not built from,
// because a baseline that belongs to another file suppresses exactly the refusal
// D854 adds.
func policyConfigPath(lc *localcfg.Config) string {
	var candidates []string
	if p := os.Getenv("FUGARO_CONFIG"); p != "" {
		candidates = append(candidates, p)
	}
	if p, err := localcfg.ProjectPath(os.Getenv, lc.Name); err == nil {
		candidates = append(candidates, p)
	}
	for _, p := range candidates {
		if held, err := localcfg.Load(p); err == nil && held.Name == lc.Name {
			return p
		}
	}
	return ""
}

// policyContextRefusal refuses the node about to be published when it carries a
// catalog entry whose source names a build context, while no released runner
// reads that member (imageContextShipped). The member is not optional the way
// the catalog key itself is: an older runner decodes the node strictly and
// refuses the whole image_catalog block an unknown member sits in
// (projectpolicy's catalogSourceMembers), so the node would fail every run of
// the project rather than the one job the entry builds — the failure D1403
// keeps out of a published node.
//
// The gate is true from 0.26.0, the release that first writes and reads the
// member, so the branch below is the record of what the release behind met
// rather than something an operator meets today: a 0.25.0 installation's
// `fugaro update` refuses to publish this node, and this release's publishes
// it (the pair is one fact with internal/infra's imageContextShipped, and the
// release's notes say which one carries it).
//
// The node is judged and not the local config, because the node is what the
// older runner reads: a config silent about the catalog keeps the published
// one, so the member can reach these bytes from either side. Both doors build
// the node through policyNodeForPublish, which is why the check is here.
//
// shipped is passed rather than read so a test can ask both halves of the
// gate.
func policyContextRefusal(p *projectpolicy.Policy, shipped bool) error {
	if shipped || p == nil || p.ImageCatalog == nil {
		return nil
	}
	for _, e := range p.ImageCatalog.Entries {
		if e.Source.Context == "" {
			continue
		}
		return userErr("the image catalog's entry %s names a build context, and no fugaro release reads that key yet: the policy node is decoded strictly by every runner, so a published node carrying it is refused whole and every run of the project fails until someone removes it. Leave context: off the entry until the release that reads it ships, then fugaro update publishes it",
			e.Name)
	}
	return nil
}

const (
	enginesNothingWritten   = " (nothing written)"
	enginesAlreadyPublished = " (already published)"
)

// engineFixLine is full with the fix and the tail, or short with them when two
// long names put full over the cap: the fix is what must survive the cut.
func engineFixLine(full, short, fix, tail string) string {
	fix += tail
	if len(full+fix) <= withheldLineMax {
		return full + fix
	}
	return short + fix
}

// mergedEnginesError is a tie or a chain the merge adds: the one refusal whose
// retry is the answer even when refused too, because the apply publishes the
// merged catalog.
type mergedEnginesError struct{ error }

func (e *mergedEnginesError) Unwrap() error { return e.error }

// mergedEngineProblems judges the catalog a publish would write (D5170). Only a
// strength tie and a two-level extends are asked, and only one the merge adds
// refuses: one the node holds already is returned as a line, because refusing
// it would stop every machine over a mistake this file did not make. A pick or
// an extends that names no engine is not asked: under the effort hold the
// policy stage publishes one before the effort stage adds its engine (D5095).
//
// lc is the file being published, or nil: a refused tie with an engine it
// neither states nor lists as removed also names the removal, the fix for a
// rename made by hand, which records none (#6911). It is named as a
// condition, because that engine may as well be a teammate's live one.
func mergedEngineProblems(pol, old *projectpolicy.Policy, lc *localcfg.Config) (string, error) {
	var held, stated config.Engines
	if old != nil {
		held = old.Engines
	}
	if lc != nil {
		stated = lc.Engines
	}
	var line string
	set := func(name string) string { return selfCommand() + " engines set " + safetext.Field(name) }
	problem := func(isNew bool, full, short, fix string) error {
		if isNew {
			return &mergedEnginesError{userErr("%s", engineFixLine(full, short, fix, enginesNothingWritten))}
		}
		if line == "" {
			line = engineFixLine(full, short, fix, enginesAlreadyPublished)
		}
		return nil
	}
	names := slices.Sorted(maps.Keys(pol.Engines))
	holder := map[int]string{}
	for _, name := range names {
		s := pol.Engines[name].Strength
		if s == nil || *s < 1 {
			continue
		}
		other, tied := holder[*s]
		if !tied {
			holder[*s] = name
			continue
		}
		// The engine to change is the one this merge brought to the strength.
		at := func(n string) bool { return held[n].Strength != nil && *held[n].Strength == *s }
		fix := name
		if at(name) && !at(other) {
			fix = other
		}
		isNew := !at(name) || !at(other)
		cmd, short := set(fix), fmt.Sprintf("engine %s ties another's strength: ", safetext.Field(fix))
		_, otherStated := stated[other]
		if _, nameStated := stated[name]; isNew && otherStated != nameStated {
			gone := other
			if otherStated {
				gone = name
			}
			if !lc.EnginesRemoved[gone] {
				rm := " engines rm " + safetext.Field(gone)
				short = "strength tie: "
				// Two longest names leave no room for the second program name.
				if len(short+cmd+"; if renamed, "+selfCommand()+rm+enginesNothingWritten) > withheldLineMax {
					cmd += "; if renamed," + rm
				} else {
					cmd += "; if renamed, " + selfCommand() + rm
				}
			}
		}
		if err := problem(isNew,
			fmt.Sprintf("engines %s and %s share strength %d: change one with ", safetext.Field(other), safetext.Field(name), *s),
			short, cmd); err != nil {
			return "", err
		}
	}
	for _, name := range names {
		parent := pol.Engines[name].Extends
		if parent == "" || pol.Engines[parent].Extends == "" {
			continue
		}
		fix := name
		if held[name].Extends == parent {
			fix = parent
		}
		// A chain whose base moved is still the chain the node held: name was
		// two levels deep before this merge.
		if err := problem(held[name].Extends != parent || held[parent].Extends == "",
			fmt.Sprintf("engine %s extends %s, which extends another: flatten it with ", safetext.Field(name), safetext.Field(parent)),
			fmt.Sprintf("engine %s extends a chain: ", safetext.Field(fix)), set(fix)); err != nil {
			return "", err
		}
	}
	if problems := pol.EngineRoutingProblems(); len(problems) > 0 {
		return "", userErr("%s: %s%s", problems[0].Path, problems[0].Message, enginesNothingWritten)
	}
	return line, nil
}

// policyNodeForPublish is the one build both doors take: the node the operator's
// config states, on top of the node it replaces, with the allow-list seeded or
// kept as the writer's rule has it. `fugaro project policy publish` and the
// policy stage call it, so the bytes they write from one local config cannot
// differ; TestUpdateStageAndTheExplicitDoorBuildTheSameNode is the guard.
func policyNodeForPublish(ctx context.Context, lc *localcfg.Config, old *projectpolicy.Policy, base []byte, exists, seed, removeRouting bool, identities map[string]string) ([]byte, *projectpolicy.Policy, map[string]string, []string, error) {
	decideEffortHold(ctx, lc)
	decideEmptyPoolHold(ctx, lc)
	allow, sources, err := publishAllowRepos(ctx, lc, old, seed)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// Only a node that holds a pin has one to lose.
	if old != nil && len(old.BitbucketProjectPins) > 0 {
		if _, db, err := budgetDBFor(ctx, lc); err != nil {
			old.SecretRulesUnread = true
		} else {
			noteSecretRules(ctx, db, old)
		}
	}
	pol, warns, keepRouting, err := buildProjectPolicy(lc, allow, old, removeRouting, identities)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// The routing table is the one member the builder above does not assemble:
	// it is built here, from the installation's own `model_routing:` block and
	// the pools this publish has just written into craft_pools, and it is
	// refused here as well as by the writer's own read-back below — the decode's
	// sentence for a broken node is the block's own, while this one names the
	// table the operator is about to publish and the fix the check carries.
	pol.ModelRouting = modelRoutingForPublish(lc, old, pol.CraftPools, pol.AllowRepos)
	_, keptLines := keptRoutes(lc, old)
	warns = append(warns, keptLines...)
	if problems, _ := pol.ModelRoutingProblems(); len(problems) > 0 {
		// A pool the publish left out is the usual cause, and its line is
		// otherwise printed only after a build that succeeded. A 0.42.2 pool of
		// one gets its own fix: an owner alone serves nobody, and the file
		// never publishes legacy_open.
		_, lines := publishedCraftPools(lc, old, pol.CraftCredentials)
		_, shaped := givePoolsOfOneTheProject(lc, old)
		var dropped strings.Builder
		for _, name := range shaped {
			fmt.Fprintf(&dropped, "\ncraft_pools %s not published: run %s update, or give it principal: {kind: project}", name, selfCommand())
		}
		for _, line := range lines {
			if !slices.ContainsFunc(shaped, func(name string) bool { return strings.HasPrefix(line, "  craft_pools "+name+" not published:") }) {
				dropped.WriteString("\n" + line)
			}
		}
		for _, line := range keptLines {
			dropped.WriteString("\n" + line)
		}
		return nil, nil, nil, nil, userErr("the routing table this publish would write is not one a run can be served by, so nothing was written: %s %s%s", problems[0].Path, problems[0].Message, dropped.String())
	}
	// The engines are the one block whose models the routing check above cannot
	// see: publishedModels reads the crafts and the grades, and a catalog is
	// neither. So the models of the engines this publish would write are asked
	// here, where the table the operator is about to publish is in hand and the
	// refusal names the engine and the craft they wrote (D4131), rather than
	// being left to the resolver's sentence from inside a run. A node that names
	// no engine is not asked, and neither is one that publishes no table: with no
	// table nothing is routed and every model is served as it was, the gate
	// ModelRoutingProblems itself reads.
	line, err := mergedEngineProblems(pol, old, lc)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if line != "" {
		warns = append(warns, line)
	}
	// The pause block is the same case one key over (R11, D3184, D3187, D3190):
	// the local config is its carrier, the node is where the credentials
	// service reads it, and the merge is written here so that this build and
	// the explicit door write the same node (the routing line's reason). The
	// merged block is refused by the block's own rule, which no single read
	// could ask: the file's block was held to it at load and the node's at
	// decode, and a member the file states beside a member the node holds is a
	// pair neither of them saw — a 20m in-job floor is valid beside the
	// default's 30m minimum and invalid beside a node whose min_pause is 15m.
	// Refused here, the sentence names the file's key while both halves are
	// still in hand; left to the node's decode, the operator would meet it on
	// the next run of the project, in a refusal of the whole node.
	var publishedPause *projectpolicy.Pause
	if old != nil {
		publishedPause = old.Pause
	}
	pol.Pause = pauseForPublish(lc, publishedPause)
	if lc.Pause != nil {
		if err := projectpolicy.ValidPause(pol.Pause, "pause"); err != nil {
			return nil, nil, nil, nil, userErr("the pause block this config and the published node make together is not one a run can use: %v; write the member in the file too", err)
		}
	}
	if err := continueExpiryRefusal(old, pol.Pause, time.Now()); err != nil {
		return nil, nil, nil, nil, err
	}
	if err := policyContextRefusal(pol, imageContextShipped); err != nil {
		return nil, nil, nil, nil, err
	}
	body, err := policyNodeBytes(pol, base, exists, keepRouting, lc.CloneURLs == nil, lc.Binaries == nil)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	// A key only a newer Fugaro knows is not this publish's to drop.
	if old != nil {
		for _, key := range old.UnknownKeys {
			member, _, err := jsonMember(base, key)
			if err == nil {
				body, err = patchPolicyJSON(body, key, member)
			}
			if err != nil {
				return nil, nil, nil, nil, userErr("keeping %s of %s: %v; nothing was written", pluginwire.Printable(key), projectpolicy.PathShared(), err)
			}
		}
	}
	// Release 2's own edit is run over the node this publish is about to write,
	// and not over the node it replaces: the retired members are emptied and the
	// release marker is written in the one call, over the same bytes, so a node
	// that carries the marker is one whose retired members went with it, and no
	// publish claims an emptying nobody ran (X3, R25). Both doors take this
	// build, so the two write the same document from one config; and it is what
	// lets `fugaro update` converge in a single run, because the node the update
	// writes is the node release 2's migration would leave behind even when the
	// node it met carried no routing table at all — the case the migration step
	// alone cannot reach, the marker living inside a table that was not there.
	next, retired, err := projectpolicy.RetireRelease2(body)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	if retired {
		body = next
		// The typed policy is read back off the bytes the publish writes, so the
		// document this returns and the value the caller's own read-back decodes
		// are one; the strict read below is the gate on those same bytes.
		p, found, err := projectpolicy.Decode(body)
		if err != nil || !found || p == nil {
			return nil, nil, nil, nil, userErr("the policy this publish would write is one it cannot read back (%v)", err)
		}
		pol = p
	}
	if err := checkPolicyBytes(body); err != nil {
		return nil, nil, nil, nil, err
	}
	return body, pol, sources, warns, nil
}

// modelRoutingForPublish is the node's `model_routing` member: the table the
// installation's runs are routed by and the project's pools in their new shape
// (RT4, contract-table.md). It is the one key whose presence tells the
// credentials service the installation is migrated (PL3), so its two rules are
// what makes a publish safe:
//
// The key is written when the config states a table, and kept when the node
// carries one — the keep direction every other member of the node is written in
// (clone_urls, binaries, the craft blocks). A machine whose config predates the
// key, and an owner who declined to write it, keep a project routed exactly as
// it was: un-routing an installation is never something a publish infers from a
// silence, and a node that carries the key and no entry keeps carrying it (what
// MG2 wrote is what the next publish writes back). A project with neither is
// written no key at all — its pools stay inert and its calls are served as they
// are today, which is the state an installation that has not migrated is in.
//
// Each pool is the `craft_pools` entry this publish writes — the very pool the
// node carries in the old shape — with the three members `craft_pools` may not
// carry (rule, principal, threshold) taken from the config's own pool where it
// states one and from the node's own `model_routing` member where it does not.
// Nothing else is read back off the node: the entry itself is the published one,
// so an edit to a pool's members, its owner or its allowed users moves the two
// blocks together. A pool left out of craft_pools (an ownerless one this
// machine's config states) is left out here, which is what keeps the service
// from resolving a source to a pool no run may be served from.
func modelRoutingForPublish(lc *localcfg.Config, old *projectpolicy.Policy, pools []config.Pool, allow []string) *projectpolicy.ModelRouting {
	var out projectpolicy.ModelRouting
	node := make(map[string]config.Pool)
	if old != nil && old.ModelRouting != nil {
		out.Entries = old.ModelRouting.Entries
		out.MigratedRelease = old.ModelRouting.MigratedRelease
		for _, q := range old.ModelRouting.Pools {
			node[q.Name] = q
		}
	}
	// The migration marker is the migration's own and is never invented here:
	// what the node carries is carried. It is written by the one edit that also
	// empties the retired members (projectpolicy.RetireRelease2, run over these
	// bytes on the way out of this build), so the marker and the emptying always
	// travel together — the job-model switch reads the marker as "release 2's
	// migration ran" (update_job_model.go), and a publish that stamped it on its
	// own would open that gate for a node whose retired members are still there.
	// A table naming a pool held off the node waits with it.
	if len(lc.ModelRouting) > 0 && !routesAHeldNewPool(lc, old) {
		kept, _ := keptRoutes(lc, old)
		out.Entries = append(slices.Clone(lc.ModelRouting), kept...)
	}
	if len(out.Entries) == 0 && (old == nil || old.ModelRouting == nil) {
		return nil
	}
	out.Entries = admitChainSources(out.Entries, allow)
	stated := make(map[string]config.Pool, len(lc.Pools))
	for _, c := range lc.Pools {
		stated[c.Name] = c
	}
	for _, q := range pools {
		pub := q
		// The three members come off the node only where the config states none
		// of its own: craft_pools may not carry them, so the node's member of
		// that name is the only copy of what the migration wrote — and never a
		// zero written over a member this machine's file says nothing about,
		// which would be the migration's principal dropped by a config that
		// merely predates it.
		if held, ok := node[q.Name]; ok {
			pub.Rule, pub.Principal, pub.Threshold = held.Rule, held.Principal, held.Threshold
		}
		if c, ok := stated[q.Name]; ok {
			// A held pool is the node's, whole.
			if was, has := node[q.Name]; has && emptyPoolHeld(lc, c) {
				out.Pools = append(out.Pools, was)
				continue
			}
			if c.Rule != "" {
				pub.Rule = c.Rule
			}
			if c.Principal != nil {
				pub.Principal = c.Principal
			}
			if c.Threshold != nil {
				pub.Threshold = c.Threshold
			}
		}
		out.Pools = append(out.Pools, pub)
	}
	return &out
}

// keptRoutes is the node's route of each model a publish from lc keeps on the
// node though the file neither states nor routes it, and a line for each naming
// the command that takes the model off. Without its route the kept model would
// have every later update refused (#7014). The entry matches that model alone:
// under the node's own pattern it would route a model the file does state.
func keptRoutes(lc *localcfg.Config, node *projectpolicy.Policy) (kept []routing.Entry, lines []string) {
	if node == nil || node.ModelRouting == nil || len(lc.ModelRouting) == 0 || routesAHeldNewPool(lc, node) {
		return nil, nil
	}
	seen := map[string]bool{}
	each := func(crafts func(string) config.Craft, visit func(model, craft string)) {
		for _, name := range config.CraftNames {
			c := crafts(name)
			for _, model := range c.Models.Or(c.Model) {
				if model != "" && !seen[model] {
					seen[model] = true
					visit(model, name)
				}
			}
		}
	}
	engineCraft := func(e config.Engine) func(string) config.Craft {
		return func(name string) config.Craft { return e.Crafts[name] }
	}
	stated := func(string, string) {}
	each(lc.Crafts.Of, stated)
	for _, e := range lc.Engines {
		each(engineCraft(e), stated)
	}
	keep := func(model, fix string) {
		if _, err := routing.Resolve(lc.ModelRouting, model); !errors.Is(err, routing.ErrNoEntry) {
			return
		}
		e, err := routing.Resolve(node.ModelRouting.Entries, model)
		if err != nil {
			return
		}
		kept = append(kept, routing.Entry{Match: model, Chain: e.Chain})
		lines = append(lines, enginesLine(model+" stays published with its route", "; "+fix+"`"))
	}
	if crafts := publishedCrafts(lc, node); crafts != nil {
		each(crafts.Of, func(model, craft string) {
			keep(model, "remove it with `"+selfCommand()+" accounts craft rm "+craft)
		})
	}
	engines, _ := publishedEngines(lc, node)
	for _, name := range slices.Sorted(maps.Keys(engines)) {
		each(engineCraft(engines[name]), func(model, _ string) {
			keep(model, "replace it with `"+selfCommand()+" engines set "+safetext.Field(name))
		})
	}
	return kept, lines
}

// withKeptRoutes is lc with keptRoutes in its table and the pools and
// credentials the publish would write, for a reader that asks what the
// published models are served by. The hold is the policy stage's own: lifted,
// an engine cut to its efforts would lose the models the node keeps.
//
// The pools and credentials are the published blocks, not the file's: a kept
// route may name a pool only the node holds, and reading the file's pools alone
// would withdraw the Vertex permission such a pool carries — or, with the file's
// credentials, read a non-builtin member it does not state as the built-in
// Vertex, planning the permission for a route that reaches nothing (#7029).
func withKeptRoutes(lc *localcfg.Config, node *projectpolicy.Policy) *localcfg.Config {
	next := *lc
	next.SetEffortHold(effortHeldInUpdate)
	kept, _ := keptRoutes(&next, node)
	next.ModelRouting = append(slices.Clone(lc.ModelRouting), kept...)
	next.Credentials = publishedCraftCredentials(lc, node)
	next.Pools, _ = publishedCraftPools(lc, node, next.Credentials)
	return &next
}

// routesAHeldNewPool is whether the file's table names an empty pool that is
// held and that the node has never had, so no publish would declare it.
func routesAHeldNewPool(lc *localcfg.Config, old *projectpolicy.Policy) bool {
	return slices.ContainsFunc(lc.Pools, func(p config.Pool) bool {
		if _, held := craftPoolNamed(old, p.Name); held || !emptyPoolHeld(lc, p) {
			return false
		}
		return routesPool(lc.ModelRouting, p.Name)
	})
}

// routesPool is whether a source of table names the pool.
func routesPool(table routing.Table, pool string) bool {
	return slices.ContainsFunc(table, func(e routing.Entry) bool {
		return slices.ContainsFunc(e.Chain, func(s routing.Source) bool { return s.Kind == routing.KindPool && s.Pool == pool })
	})
}

// pauseForPublish is the node's `pause` member: how long a run waits inside its
// own job for an exhausted credential's reset, how short a pause may be and how
// long one chain may stay paused in total (R11, D3184, D3187, D3190). The local
// config is the block's carrier (localcfg.Config.Pause) and it is merged the way
// every carrier of that shape is: a member the file states is this machine's, a
// member it leaves out is the node's, and a file that says nothing about the
// block keeps the node's whole (publishedCredentials, D2607).
//
// Silence keeps the node's block rather than writing the defaults over it,
// which is the whole reason the block is a pointer: the node is what the
// credentials service reads to decide between waiting, pausing and halting
// (PR3), so a publish that wrote the defaults onto a node the operator had set
// would move every run of the project back to a 5m in-job wait with nothing
// having asked for it.
//
// A block that states no member — an absent block, `pause: {}`, and a block
// whose five members are all absent — is no block (SetsNothing), the cascade's
// rule: the database keeps none for an empty object, so a publish that wrote one
// would report a difference against the node it had just written on every run
// after it.
func pauseForPublish(lc *localcfg.Config, node *projectpolicy.Pause) *projectpolicy.Pause {
	if lc.Pause == nil || lc.Pause.SetsNothing() {
		return node
	}
	out := *lc.Pause
	if node != nil {
		if out.Mode == "" {
			out.Mode = node.Mode
		}
		if out.WaitInJob == "" {
			out.WaitInJob = node.WaitInJob
		}
		if out.MinPause == "" {
			out.MinPause = node.MinPause
		}
		if out.MaxPause == "" {
			out.MaxPause = node.MaxPause
		}
		// The step list is a member the file leaves out, and the node's own is
		// then what stands: a publish whose file states any other member must
		// not drop a node's [halt] back to the [pause] every release behaves as.
		if len(out.OnExhausted) == 0 {
			out.OnExhausted = node.OnExhausted
		}
	}
	return &out
}

// policyCeiling is one member a publish loosens: the node's key, and the two
// values as a settings write spells them.
type policyCeiling struct {
	Member string
	Was    string
	Now    string
}

// policyCeilingMembers are the published node's ceiling members, in key order:
// the keys `settings set` compares through settingsLoosens, and the
// orchestrator's guardrails (D1239, O4), which are caps of the same rule — what
// bounds how much work a project's orchestrator sets going at once, which §4.1
// rule 6 refuses in the words of its own body: "a command that would raise a cap
// is refused, whichever command it is". Every other member a publish changes is
// judged too, by its own classifier or by unknownWidening, which fails closed.
var policyCeilingMembers = func() []string {
	out := []string{
		"budget.mode", "budget.per_run_usd", "budget.max_run_tokens", "budget.allowed_models",
		"local_runs.mode", "landing_policy", "orchestrator_runs_per_task",
		"orchestrator.max_running", "orchestrator.batch_size", "orchestrator.spawn_per_minute",
		"orchestrator.spawn_per_hour", "orchestrator.spawn_per_day",
	}
	// The block's model member is one member per class: a class's model is
	// compared with its own class's and never with the other's, so a class
	// added to the vocabulary later is a member this list carries as soon as
	// DecisionClasses names it.
	for _, class := range policy.DecisionClasses {
		out = append(out, policyDecisionModelMember(class))
	}
	return out
}()

// policyDecisionModelPrefix is the member name a decision class's model is
// compared under. It is one prefix because both readers of the member have to
// recognize it: the list above spells it through policyDecisionModelMember, and
// settingsLoosens is where its two values are compared.
const policyDecisionModelPrefix = "orchestrator.decision_model_per_class."

// policyDecisionModelMember is the ceiling member one class's model is compared
// as. The name is the node's own path to the entry, so a refusal naming it says
// which class moved.
func policyDecisionModelMember(class policy.DecisionClass) string {
	return policyDecisionModelPrefix + string(class)
}

// policyCeilingValues is a node's ceiling members spelled the way the settings
// commands spell them, so the one comparison (settingsLoosens) decides both
// doors and a widening this stage would ask nobody about is a widening
// `settings set` refuses. The spellings are the ones settings_set.go reads: the
// mode's own name, a list joined with ",", a number as the yaml file writes it —
// where 0 is the value that sets no cap at all, which settingsLoosens already
// reads as the loosest a ceiling can be written — and a decision model by its
// name, compared by its tier rather than parsed as a number.
//
// The orchestrator block is spelled with its unset keys filled from the
// guardrails Fugaro ships (policy.WithDefaults), because that is the ceiling a
// node that states none is held to: a project with no spawn rate written is a
// project held to 2 a minute, so a file that starts stating 60 raises that
// ceiling exactly as one that raises a stated 4 does, and a file that stops
// stating a rate it did state gives the shipped guardrail back. The running cap
// is the one key WithDefaults leaves unset with no person to take it from: it is
// spelled as the node states it, and the empty spelling says the person's own
// max_parallel is what bounds a run — a value no file of this project's can
// raise, and so not one this comparison answers for.
func policyCeilingValues(p *projectpolicy.Policy) map[string]string {
	out := make(map[string]string, len(policyCeilingMembers))
	if p == nil {
		return out
	}
	out["local_runs.mode"] = string(projectpolicy.LocalRunsOff)
	if p.LocalRuns != nil && p.LocalRuns.Mode != "" {
		out["local_runs.mode"] = string(p.LocalRuns.Mode)
	}
	// Left out when unset, so a dropped key reads as removed.
	if p.LandingPolicy != "" {
		out["landing_policy"] = string(p.LandingPolicy)
	}
	out["orchestrator_runs_per_task"] = strconv.Itoa(int(p.RunsPerTask.Effective()))
	out["budget.mode"] = p.Budget.Mode
	out["budget.per_run_usd"] = formatFloat(p.Budget.PerRunUSD)
	out["budget.max_run_tokens"] = strconv.FormatInt(p.Budget.MaxRunTokens, 10)
	out["budget.allowed_models"] = strings.Join(p.Budget.AllowedModels, ", ")
	var o policy.Orchestrator
	if p.Orchestrator != nil {
		o = *p.Orchestrator
	}
	o = o.WithDefaults(0)
	if o.MaxRunning != 0 {
		out["orchestrator.max_running"] = strconv.FormatInt(o.MaxRunning, 10)
	}
	out["orchestrator.batch_size"] = strconv.FormatInt(o.BatchSize, 10)
	out["orchestrator.spawn_per_minute"] = strconv.FormatInt(o.SpawnPerMinute, 10)
	out["orchestrator.spawn_per_hour"] = strconv.FormatInt(o.SpawnPerHour, 10)
	out["orchestrator.spawn_per_day"] = strconv.FormatInt(o.SpawnPerDay, 10)
	for class, name := range o.DecisionModelPerClass {
		out[policyDecisionModelMember(class)] = name
	}
	return out
}

// orchestratorEffectiveValues is the orchestrator block as this machine reads it
// for the project, spelled as the settings keys above so that the one comparison
// (settingsLoosens) measures it too.
//
// It is the daemon's own reading without the node
// (orchestrator_run.go's orchestratorBlock): the file's block where it states
// one, Fugaro's guardrails filling what it leaves unset, and the person's own
// max_parallel filling the running cap they did not take. The node is left out
// because the write that reads this is a command editing a file offline, which
// is the residual settingsEffectiveCeiling documents for the node's other
// members: where the file states nothing and a node states less than the
// guardrail, this is the higher of the two, and a write landing between them
// reads as a tightening though the daemon would be raised by it. Reading the
// guardrail is still what closes the hole that matters — a file stating its
// first rate is measured against the ceiling Fugaro ships and not against
// nothing — and the node itself the read refuses to dial for a file edit is not
// something a wider base could answer.
//
// It is a second spelling of a block policyCeilingValues already spells because
// the two ask the same question of different layers: that one compares a node
// about to replace another, and this one what a run gets from the file. The
// block is the one family whose layers do not combine by the tighter-wins rule —
// localcfg.OrchestratorEffective REPLACES the published block wholesale when the
// file states any key of it — so a file that starts stating a rate raises what a
// run gets whatever the node is pinned at, and a write into the file is measured
// against the file's own block rather than against a clamp the node applies.
func orchestratorEffectiveValues(lc *localcfg.Config) map[string]string {
	blk := policy.Orchestrator{}
	maxParallel := int64(0)
	if lc != nil {
		if eff := lc.OrchestratorEffective(nil); eff != nil {
			blk = *eff
		}
		maxParallel = int64(lc.MaxParallel)
	}
	filled := blk.WithDefaults(maxParallel)
	return policyCeilingValues(&projectpolicy.Policy{Orchestrator: &filled})
}

// policyLoosening is the ceiling members the node about to be published would
// loosen, measured against the node it replaces, in key order.
//
// The comparison is settingsLoosens, the same function `settings set` decides
// with, because the two are one question: what a run of this project is
// admitted by. A member the new node states nothing for is the ceiling REMOVED
// — the value text cannot say it, since an emptied model list reads as a subset
// of every list and a mode that is gone reads as nothing to compare — so it is
// named here, the way `settings unset` is typed before its own comparison is
// asked rather than by it.
func policyLoosening(old, new *projectpolicy.Policy) []policyCeiling {
	was, now := policyCeilingValues(old), policyCeilingValues(new)
	var out []policyCeiling
	for _, member := range policyCeilingMembers {
		before, after := was[member], now[member]
		if before == after {
			continue
		}
		switch {
		case after == "":
			out = append(out, policyCeiling{Member: member, Was: before, Now: "(removed)"})
		case settingsLoosens(member, before, after):
			out = append(out, policyCeiling{Member: member, Was: before, Now: after})
		}
	}
	out = append(out, policyLocalRunsRepoWidening(old, new)...)
	out = append(out, policyEgressWidening(old, new)...)
	out = append(out, policyPinWidening(old, new)...)
	return append(out, policyContinueWidening(old, new)...)
}

// policyLocalRunsRepoWidening is the repositories whose own tightening the new
// node lifts: the entry's mode rose, or the entry is gone.
func policyLocalRunsRepoWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if old == nil || old.LocalRuns == nil {
		return nil
	}
	var out []policyCeiling
	for _, repo := range slices.Sorted(maps.Keys(old.LocalRuns.Repos)) {
		was := old.LocalRuns.Repos[repo]
		now := projectpolicy.LocalRunsAll // no entry: the project's mode alone decides
		if new != nil && new.LocalRuns != nil {
			if m, ok := new.LocalRuns.Repos[repo]; ok {
				now = m
			}
		}
		if now.Looser(was) {
			out = append(out, policyCeiling{Member: "local_runs.repos." + repo, Was: string(was), Now: string(now)})
		}
	}
	return out
}

// continueSteps maps a block's continue steps to their expiry.
func continueSteps(p *projectpolicy.Pause) map[string]time.Time {
	out := map[string]time.Time{}
	for _, st := range p.OnExhaustedSteps() {
		// The latest expiry per token: a list may name a token twice, and the
		// widest step is what a check must judge.
		if tok, exp, ok := projectpolicy.ContinueStep(st); ok && exp.After(out[tok]) {
			out[tok] = exp
		}
	}
	return out
}

// leadingContinue maps the continue steps that lead a list to their latest
// expiry: only those are live, so a step behind a halt or pause spends nothing.
func leadingContinue(steps []string) map[string]time.Time {
	out := map[string]time.Time{}
	for _, st := range projectpolicy.LeadingContinueSteps(steps) {
		if tok, exp, ok := projectpolicy.ContinueStep(st); ok && exp.After(out[tok]) {
			out[tok] = exp
		}
	}
	return out
}

// continueWidened is the tokens live in now that were not live in was, or live
// there with an earlier expiry. A step that stays dead, leaves or ends sooner
// only narrows.
func continueWidened(was, now []string) []string {
	before, after := leadingContinue(was), leadingContinue(now)
	var out []string
	for _, tok := range slices.Sorted(maps.Keys(after)) {
		if b, had := before[tok]; !had || after[tok].After(b) {
			out = append(out, tok)
		}
	}
	return out
}

// policyContinueWidening is the continue steps this publish makes live or
// renews with a later expiry: each lets a token spend the account's extra usage
// outside the budget, so the gate and the agent fence see it as a raise.
func policyContinueWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if new == nil {
		return nil
	}
	var oldSteps []string
	if old != nil {
		oldSteps = old.Pause.OnExhaustedSteps()
	}
	was, now := leadingContinue(oldSteps), leadingContinue(new.Pause.OnExhaustedSteps())
	var out []policyCeiling
	for _, tok := range continueWidened(oldSteps, new.Pause.OnExhaustedSteps()) {
		wasText := "(none)"
		if before, had := was[tok]; had {
			wasText = before.UTC().Format(time.RFC3339)
		}
		out = append(out, policyCeiling{Member: "pause.on_exhausted continue:" + tok, Was: wasText, Now: now[tok].UTC().Format(time.RFC3339)})
	}
	return out
}

// maxContinueDays caps how far ahead a publish may set a continue expiry.
const maxContinueDays = 90

// continueExpiryRefusal refuses a new or later-renewed continue expiry past the
// cap. A step already published that far out is left as written: the reader
// never refuses it, and only a new step or a later expiry meets the cap.
func continueExpiryRefusal(old *projectpolicy.Policy, p *projectpolicy.Pause, now time.Time) error {
	var was map[string]time.Time
	if old != nil {
		was = continueSteps(old.Pause)
	}
	for tok, exp := range continueSteps(p) {
		if exp.After(now.AddDate(0, 0, maxContinueDays)) && exp.After(was[tok]) {
			return userErr("pause.on_exhausted: continue:%s expires more than %d days ahead; pick an earlier date", tok, maxContinueDays)
		}
	}
	return nil
}

// policyEgressWidening is the image_egress hosts this publish adds: an entry
// whose host set is not a subset of the one the node carries, a new entry
// included. It rides policyLoosening so the gate and the agent fence
// both see it; a removed
// host or entry only narrows the fence and is skipped.
func policyEgressWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if new == nil {
		return nil
	}
	var out []policyCeiling
	for _, entry := range slices.Sorted(maps.Keys(new.ImageEgress)) {
		was := old.EgressFor(entry)
		var added []string
		for _, h := range new.ImageEgress[entry] {
			if !slices.Contains(was, h) {
				added = append(added, h)
			}
		}
		if len(added) > 0 {
			out = append(out, policyCeiling{Member: "image_egress " + entry, Was: strings.Join(was, ","), Now: strings.Join(new.ImageEgress[entry], ",")})
		}
	}
	return out
}

// policyAccountWidening is the account-choice members this publish would SET
// where the node it replaces names none of them or names another account: the
// project's default_claude_account, and each stage's own claude_account.
//
// It is a widening in the sense a terminal is asked for, and it is measured
// member by member against the node it replaces for that reason. The account is
// the credential a mixed run's review goes out on
// (docs/mixed-credentials/spec.md §11), so a node that starts naming one hands
// a stage a credential it did not hold — and, to an api-key run, the mix the
// ruling admits, which the launch resolver reads off this node and nothing else,
// while the credential itself is mounted into the job's environment from this
// machine's config. So the publish is the moment the operator's choice becomes
// the project's, and that is the difference from the local write of the same key
// `settings set` makes: both are confirmed, and only this one hands the account
// to every run.
//
// A member this publish REMOVES — the node names one and this file names none —
// is not a widening: it takes a credential away from a stage, and the
// comparison settingsLoosens makes for a ceiling has the same shape (a member
// the new node states nothing for is carried by the removal branch above). A
// member the publish CHANGES to another account is one: the project's runs stop
// going out on the account the node named, which is a widening of who holds the
// review credential wherever the new name is pointed at.
func policyAccountWidening(old, new *projectpolicy.Policy) []policyCeiling {
	was, now := policyAccountValues(old), policyAccountValues(new)
	var out []policyCeiling
	for _, member := range accountChoiceNames(was, now) {
		after := now[member]
		// A member the node states nothing for is the account this publish
		// REMOVES, which is the tightening direction and is skipped; a member
		// the two name alike is no change at all.
		if after == "" || after == was[member] {
			continue
		}
		before := was[member]
		if before == "" {
			before = "(not set)"
		}
		out = append(out, policyCeiling{Member: member, Was: before, Now: after})
	}
	return out
}

// policyFollowupWidening is the follow-up trust this publish would WIDEN: the
// member created where the node carried none, an ID the node's list lacks, or
// `allow_public` turned on (R12, R14's rule).
//
// It is a loosening and not a grant: widening who may steer a run is letting a
// person into the project's work — an agent runs a follow-up with the workflow's
// secrets and the model credential — so it is the class D4031 fences rather than
// the class D1542 waives the terminal for (see grantOnly), and R18 is the same
// rule asked at the explicit publish door, where a project the read does not
// prove is managed runs no gate at all.
//
// A member the publish REMOVES is not a widening, exactly as the account and
// craft removals are not: a list that loses an ID, or a switch turned off,
// trusts less than the node did. So the comparison walks the NEW side only, and
// a node the new one does not widen is no entry however much it drops. The
// values are the block's own, keyed per member, which is what makes the entry's
// text name the ID or the switch the widening is about.
func policyFollowupWidening(old, new *projectpolicy.Policy) []policyCeiling {
	was, now := policyFollowupValues(old), policyFollowupValues(new)
	if len(now) == 0 {
		return nil
	}
	if len(was) == 0 {
		// The member itself, where the node carried none: the first block a
		// project publishes says nothing to compare ID by ID, and naming the
		// block is what tells the operator what their publish created.
		return []policyCeiling{{Member: "followup", Was: "(not set)", Now: policyFollowupText(new)}}
	}
	var out []policyCeiling
	for _, member := range slices.Sorted(maps.Keys(now)) {
		if _, held := was[member]; held {
			continue
		}
		out = append(out, policyCeiling{Member: "followup." + member, Was: "(not set)", Now: now[member]})
	}
	return out
}

// policyCeilingNames is a loosening as the members it names, for a sentence that
// has to say which members widened without spelling what they widened from: the
// refusals R18 and D4031 carry.
func policyCeilingNames(loosening []policyCeiling) string {
	names := make([]string, 0, len(loosening))
	for _, c := range loosening {
		names = append(names, c.Member)
	}
	return strings.Join(names, ", ")
}

// policyFollowupValues is a node's follow-up trust as one value per member: one
// per trusted ID, and the switch only when it is on. An absent block and an
// empty one are the same value — the zero trust, which is why a publish that
// clears the member is no widening of it.
func policyFollowupValues(p *projectpolicy.Policy) map[string]string {
	if p == nil || p.Followup == nil {
		return nil
	}
	out := map[string]string{}
	for _, id := range p.Followup.Trusted {
		out["trusted "+id] = id
	}
	if p.Followup.AllowPublic {
		out["allow_public"] = "true"
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// policyFollowupText is a block as one line, for the entry that names the member
// a first block creates: the node's own block is what it describes, and the
// operator reading the arrow has to see the trust that appeared, not the word
// "set".
func policyFollowupText(p *projectpolicy.Policy) string {
	if p == nil || p.Followup == nil {
		return "(not set)"
	}
	parts := slices.Clone(p.Followup.Trusted)
	if p.Followup.AllowPublic {
		parts = append(parts, "allow_public")
	}
	if len(parts) == 0 {
		return "(not set)"
	}
	return strings.Join(parts, ", ")
}

// policyCraftWidening is the grants this publish would ADD or REWRITE where the
// node it replaces carries them not at all or carries another value: a
// credential the node does not name, a credential whose type changes, a pool the
// node does not name or one whose members, strategy, owner or users change, a
// craft's access, a member of the cascade (its backoff and D142's two controls),
// and a model grade's access.
//
// They are the node's spending and egress grant (F12/D1628, D2617): a credential
// is a token a run's calls go out on, a pool is the set of them a craft may be
// served by, a craft's access is which of the two that craft's calls use, the
// cascade is where a run's calls fall over when one is exhausted, and a grade's
// access is what the ladder's rung spends. So a publish that adds one hands
// every run of the project a credential it did not hold, and one that repoints
// an access moves a craft's calls onto another credential. That is the
// account-choice members' own class rather than a ceiling settingsLoosens reads
// (a credential and a pool are no member of policyCeilingMembers), so their
// comparison is asked beside it, and this release's publish — which writes the
// blocks from the installation's config (MC18, N4) — is what makes them a change
// this node can meet at all.
//
// A member this publish REMOVES is not a widening, exactly as the account
// members' removal is not: it takes a grant away from the node. Nor is a craft's
// MODEL, which decides what a stage runs and not whose credential it spends, so
// only the access half of the craft block is measured.
//
// Nor is the member MC4's conversion derives where the node holds none
// (craftGrantDerived): the credential an account of the installation's own keys
// is written down as, and the craft key naming it. The account is the
// installation's already — its token, its allow_data_to, and the stage keys that
// reach it — and the craft key is the account that craft's stages already run
// on, which is F17's whole contract ("a run before and after resolves the same
// model and credential"). Counting it here would make the migration a step the
// owner has to answer for by name, and the first `fugaro update` after this
// release the one that stops for it: the HARD RULE's own loss, on an
// installation whose config predates these keys and which has nothing to do but
// run the command.
func policyCraftWidening(old, new *projectpolicy.Policy, lc *localcfg.Config) []policyCeiling {
	was, now := policyCraftGrantValues(old), policyCraftGrantValues(new)
	derived := craftDerivedAccesses(lc)
	names := map[string]bool{}
	for _, side := range []map[string]string{was, now} {
		for name := range side {
			names[name] = true
		}
	}
	var out []policyCeiling
	for _, member := range slices.Sorted(maps.Keys(names)) {
		after := now[member]
		// A member the node states nothing for is the grant this publish
		// REMOVES, skipped above; one the two state alike is no change at all.
		if after == "" || after == was[member] {
			continue
		}
		// Only a member the node does NOT hold can be the migration's: a value
		// it does hold and this publish rewrites is the operator's own, whatever
		// it names.
		if was[member] == "" && craftGrantDerived(lc, derived, member, after) {
			continue
		}
		before := was[member]
		if before == "" {
			before = "(not set)"
		}
		out = append(out, policyCeiling{Member: member, Was: before, Now: after})
	}
	out = append(out, effortWidening(old, new)...)
	return append(out, craftMaxOutputWidening(old, new)...)
}

// effortWidening is the crafts and engine crafts whose effective effort new
// raises over old. An unset effort counts as high, the model API's own default.
func effortWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if old == nil || new == nil {
		return nil
	}
	var out []policyCeiling
	add := func(member, was, now string) {
		rank := func(e string) int {
			if e == "" {
				e = "high"
			}
			return slices.Index(config.Efforts, e)
		}
		if rank(now) > rank(was) {
			out = append(out, policyCeiling{Member: member, Was: cmp.Or(was, "(not set)"), Now: cmp.Or(now, "(not set)")})
		}
	}
	var was, now config.Crafts
	if old.Crafts != nil {
		was = *old.Crafts
	}
	if new.Crafts != nil {
		now = *new.Crafts
	}
	for _, craft := range config.CraftNames {
		add("crafts "+craft+".effort", was.Inherited(craft).Effort, now.Inherited(craft).Effort)
	}
	// A removed engine is no widening.
	for _, name := range slices.Sorted(maps.Keys(new.Engines)) {
		a, b := engine.Lineup(old.Engines, name), engine.Lineup(new.Engines, name)
		for _, craft := range config.CraftNames {
			x, y := a.Of(craft).Effort, b.Of(craft).Effort
			if x == "" && y == "" {
				continue // the crafts' own line above says it
			}
			add("engines "+name+" "+craft+".effort", cmp.Or(x, was.Inherited(craft).Effort), cmp.Or(y, now.Inherited(craft).Effort))
		}
	}
	return out
}

// craftMaxOutputWidening is the crafts whose effective output limit new sets,
// raises or removes: only a cut of a set value is no loosening, because even a
// first value can lift a repository's tightening the node does not show (R8).
func craftMaxOutputWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if old == nil || new == nil {
		return nil
	}
	limit := func(p *projectpolicy.Policy, craft string) (n int64) {
		if p.Crafts != nil {
			for ; craft != "" && n == 0; craft = config.CraftParent(craft) {
				n = p.Crafts.Of(craft).MaxOutputTokens
			}
		}
		return n
	}
	text := func(n int64) string {
		if n == 0 {
			return "(not set)"
		}
		return strconv.FormatInt(n, 10)
	}
	var out []policyCeiling
	for _, craft := range config.CraftNames {
		was, now := limit(old, craft), limit(new, craft)
		if now != was && (was == 0 || now == 0 || now > was) {
			out = append(out, policyCeiling{Member: "crafts " + craft + ".max_output_tokens", Was: text(was), Now: text(now)})
		}
	}
	return out
}

// craftGrantDerived is whether a craft member is the one MC4's conversion
// derives for an installation whose config predates the craft keys
// (init_craft_migrate.go): a credential of type claude-oauth under the name of an
// account the installation's own keys declare — the account written down as the
// typed credential this release reads (spec §1) — and a craft access that is
// exactly the one the conversion derives for that craft (craftDerivedAccesses).
//
// The names are read off the config's own account keys (lc.ClaudeAccounts) and
// never off the node's accounts block: that block is each credential's own
// record and leaves out one whose own reach is empty (DeriveOwnAccounts), so a
// name the config declares can be absent from it. Every name the conversion
// writes is one of the config's own.
//
// The access half is asked per craft and not by the account it names: a craft
// moved onto ANOTHER account the installation declares is an access the
// conversion does not derive — that craft's stages run on the account they name
// today, and the derived key is that account — so it is the widening this
// comparison exists to find. It is the same change the account keys make, which
// policyAccountWidening already catches, and the runner reads the node's crafts
// for the layers a craft's tooling reaches (runner/poolchoice.go): a craft
// repointed through the craft keys alone must not be the one spelling of it that
// no gate reads.
func craftGrantDerived(lc *localcfg.Config, derived map[string]string, member, value string) bool {
	if lc == nil || value == "" {
		return false
	}
	if name, ok := strings.CutPrefix(member, "craft_credentials "); ok {
		return value == config.CredentialTypeClaudeOAuth && craftAccountNamed(lc, name)
	}
	if craft, ok := strings.CutPrefix(member, "crafts "); ok {
		craft, ok = strings.CutSuffix(craft, ".access")
		return ok && derived[craft] == value
	}
	return false
}

// craftDerivedAccesses is the access MC4's conversion derives for each craft of
// this config, by craft name (deriveCraftAccesses).
//
// It is asked of a clone whose crafts block is emptied rather than of the config
// itself: the conversion leaves a craft the owner has already written an access
// for exactly as it is (its own guard), so a config that carries one would hand
// back the operator's own value as the conversion's and exempt it. The
// credentials are cloned because the derivation appends the entries it derives
// to the slice it is handed (deriveCraftCredentials); the crafts block is the
// clone's own copy and the derivation's only other write.
func craftDerivedAccesses(lc *localcfg.Config) map[string]string {
	if lc == nil {
		return nil
	}
	clone := *lc
	clone.Crafts = config.Crafts{}
	clone.Credentials = slices.Clone(lc.Credentials)
	deriveCraftAccesses(&clone, deriveCraftCredentials(&clone))
	out := map[string]string{}
	for _, craft := range config.CraftNames {
		if access := clone.Crafts.Of(craft).Access; access != "" {
			out[craft] = access
		}
	}
	return out
}

// craftAccountNamed is whether the installation's own keys declare an account
// under a name.
func craftAccountNamed(lc *localcfg.Config, name string) bool {
	_, ok := lc.ClaudeAccounts[name]
	return ok
}

// policyCraftGrantValues is a node's grants keyed and spelled the way the
// publish diff spells them — the very lines whose change the operator reads
// there — so a sentence naming one names the text the diff above it shows. The
// blocks are the diff's own: a credential by its type, a pool by the members and
// the answers that decide who it is served to, a craft by its access alone, and
// the two the reconcile carries beside them — the cascade, member by member
// (credentialsGrantLines).
func policyCraftGrantValues(p *projectpolicy.Policy) map[string]string {
	out := map[string]string{}
	if p == nil {
		return out
	}
	for _, lines := range []map[string]string{
		craftCredentialLines(p), craftPoolLines(p), craftAccessLines(p),
		credentialsGrantLines(p),
	} {
		maps.Copy(out, lines)
	}
	return out
}

// credentialsGrantLines is the cascade's members as grants, keyed the way the
// diff spells them (credentialsText) and one key per member so a sentence names
// the member that moved rather than the block.
//
// The cascade is a grant because it decides how a run's calls go out when a
// credential is exhausted (D153): D142's two controls decide how much of the
// project's money a window admits, and the backoff's two decide how long a run
// waits. The two members R4 retired, `fallback` and `wait_threshold`, are not
// here: the chain of the routing table's entry replaced both, so this publish
// neither reports nor writes either. A member this publish removes is left out
// here and is not a widening (policyCraftWidening's own rule): it takes the
// statement away.
func credentialsGrantLines(p *projectpolicy.Policy) map[string]string {
	out := map[string]string{}
	if p == nil || p.Credentials == nil {
		return out
	}
	c := p.Credentials
	if c.Backoff != nil {
		if c.Backoff.Initial != "" {
			out["credentials backoff.initial"] = c.Backoff.Initial
		}
		if c.Backoff.Cap != "" {
			out["credentials backoff.cap"] = c.Backoff.Cap
		}
	}
	if c.StopAfterExhaustionPerWindow != nil {
		out["credentials stop_after_exhaustion_per_window"] = strconv.FormatBool(*c.StopAfterExhaustionPerWindow)
	}
	if c.ConcurrencyPerToken != nil {
		out["credentials concurrency_per_token"] = strconv.Itoa(*c.ConcurrencyPerToken)
	}
	return out
}

// policyAccountValues is a node's account-choice members, keyed the way the
// node's own document spells them, with the members it states nothing for left
// out. It is the node side of configAccountValues, and the two are one
// comparison: what this file states and what the publish would carry.
func policyAccountValues(p *projectpolicy.Policy) map[string]string {
	out := map[string]string{}
	if p == nil {
		return out
	}
	if p.DefaultClaudeAccount != "" {
		out["default_claude_account"] = p.DefaultClaudeAccount
	}
	for stage, account := range p.ClaudeAccountStages {
		if account != "" {
			out[stageAccountMember(stage)] = account
		}
	}
	return out
}

// loosening is this run's publish measured against the node it replaces, and it
// is empty for every run that publishes nothing: Migrate moves a version and
// derives the members the config states, and a member it derives is not a
// ceiling the operator's config states. The account-choice members and the
// craft grants are asked beside the ceilings (policyAccountWidening,
// policyCraftWidening) rather than through them, since neither a node's account
// nor its credentials, pools and accesses is a member settingsLoosens reads.
//
// A FIRST publish is the one publish with no node to measure against, and it is
// a widening by its own name rather than an empty comparison: the document it
// writes is what every run of the project is admitted by, chosen where none was,
// so its allow-list admits repositories nothing admitted before — M3's own
// reading of a first node (`policyReposRefusal`), which is what makes the first
// node the owner's to write. The comparison below cannot see that:
// settingsLoosens reads a member the node did not carry as no loosening, which
// is right when an operator edits a ceiling that is there and wrong when the
// ceiling is created. The entry is named here for that reason, and its Member is
// the node itself — looseningWhy words the first publish as the widening of the
// whole node, so it never prints the two empty values.
//
// It is what makes a first publish the owner's own step: the person's own
// answer rather than one a run carries, and a coding agent's session refused by
// the gate's own D1026 rule
// rather than admitted to the boundary every later run of the project is
// admitted by.
func (m *policyMigration) loosening() []policyCeiling {
	if m.firstPublish && m.pub != nil {
		return []policyCeiling{{Member: projectpolicy.PathShared()}}
	}
	if !m.writesNode() {
		return nil
	}
	old, new, err := m.judged()
	if err != nil {
		// What cannot be judged is a loosening of the whole node.
		return []policyCeiling{{Member: projectpolicy.PathShared()}}
	}
	return policyLooseningBetween(old, new, m.lc)
}

// judged is the two policies a write is judged between: the published node put
// through the release's own migrations with nothing from the local config, and
// what this run would write, derived members included (#5928).
func (m *policyMigration) judged() (old, new *projectpolicy.Policy, err error) {
	old = m.node
	if m.raw != nil {
		node, err := m.releaseNode()
		if err != nil {
			return nil, nil, err
		}
		if old, err = decodedNode(node); err != nil {
			return nil, nil, err
		}
	}
	switch {
	case m.pub != nil && m.pub.body != nil:
		new, err = decodedNode(m.pub.body)
	case m.pub != nil:
		new = m.pub.pol
	default:
		new, err = decodedNode(m.moved)
	}
	if err == nil && m.pub != nil && m.pub.pol != nil {
		// Not part of the node: the pin comparison reads them off the publisher's.
		new.SecretRuleRepos, new.SecretRulesUnread = m.pub.pol.SecretRuleRepos, m.pub.pol.SecretRulesUnread
	}
	return old, new, err
}

// releaseNode is the published node put through the release's own migrations,
// with nothing from the local config.
func (m *policyMigration) releaseNode() ([]byte, error) {
	node, err := releaseConstants(m.raw)
	if err != nil {
		return nil, err
	}
	if node, _, err = projectpolicy.Migrate(node); err != nil {
		return nil, err
	}
	patched, _, _, err := nodeGradeMigration(node, "", "")
	if err != nil {
		return nil, err
	}
	if patched != nil {
		node = patched
	}
	retired, changed, err := projectpolicy.RetireRelease2(node)
	if err != nil || !changed {
		return node, err
	}
	return retired, nil
}

func decodedNode(raw []byte) (*projectpolicy.Policy, error) {
	p, found, err := projectpolicy.Decode(raw)
	if err == nil && (!found || p == nil) {
		err = errors.New("the policy node is empty")
	}
	return p, err
}

// policyLooseningBetween is what a write of new over old loosens. The account
// keys, follow-up trust and grants are not ceilings, so their own comparisons
// are asked beside settingsLoosens (D2617).
func policyLooseningBetween(old, new *projectpolicy.Policy, lc *localcfg.Config) []policyCeiling {
	out := policyLoosening(old, new)
	out = append(out, policyAccountWidening(old, new)...)
	out = append(out, policyFollowupWidening(old, new)...)
	out = append(out, policyCraftWidening(old, new, lc)...)
	return append(out, unknownWidening(old, new)...)
}

// unknownWidening is one entry per top-level member that differs in a part no
// classifier reads: it counts as a loosening, so a new member fails closed.
func unknownWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if old == nil || new == nil {
		return nil
	}
	new = withoutAdmittedReach(old, new)
	old = withoutRemovedEngines(old, new)
	a, b := unreadByClassifiers(old, new), unreadByClassifiers(new, old)
	var out []policyCeiling
	for _, key := range slices.Sorted(maps.Keys(projectpolicy.KnownTopLevelKeys)) {
		if a[key] != b[key] {
			out = append(out, policyCeiling{Member: key})
		}
	}
	return out
}

// withoutRemovedEngines is old without the engines new lacks: a removal grants
// nothing, so it is no widening (owner, 2026-12-26). One new's pick or an
// extends in new still names is left in, so that write stays a difference.
func withoutRemovedEngines(old, new *projectpolicy.Policy) *projectpolicy.Policy {
	view := &localcfg.Config{Engines: new.Engines}
	if new.Engine != nil {
		view.Engine = *new.Engine
	}
	left := maps.Clone(old.Engines)
	for name := range old.Engines {
		if _, stays := new.Engines[name]; !stays && len(enginePointers(view, name)) == 0 {
			delete(left, name)
		}
	}
	if len(left) == len(old.Engines) {
		return old
	}
	if len(left) == 0 {
		left = nil
	}
	c := *old
	c.Engines = left
	return &c
}

// withoutAdmittedReach is new without the repositories the project's own
// accounts and Bitbucket token gained that the published allow_repos already
// admits: enrolment widened those, not this write (owner, 2026-12-22). Named
// accounts, and an account or block the node does not carry, stay strict.
func withoutAdmittedReach(old, new *projectpolicy.Policy) *projectpolicy.Policy {
	kept := func(was, now []string) []string {
		out := slices.DeleteFunc(slices.Clone(now), func(r string) bool {
			return !slices.Contains(was, r) && widenedAllowList(old.AllowRepos, []string{r}) == ""
		})
		if slices.Equal(was, out) {
			return was
		}
		return out
	}
	c := *new
	c.Accounts = maps.Clone(new.Accounts)
	for _, name := range []string{config.ProviderKeyAccount, config.AnthropicKeyAccount} {
		was, had := old.Accounts[name]
		now, has := new.Accounts[name]
		if had && has {
			now.AllowDataTo = kept(was.AllowDataTo, now.AllowDataTo)
			c.Accounts[name] = now
		}
	}
	if old.BitbucketToken != nil && new.BitbucketToken != nil {
		token := *new.BitbucketToken
		token.AllowRepos = kept(old.BitbucketToken.AllowRepos, token.AllowRepos)
		c.BitbucketToken = &token
	}
	return &c
}

// withoutEfforts is the catalog with no effort, and no craft left empty by that.
func withoutEfforts(cat config.Engines) config.Engines {
	out := maps.Clone(cat)
	for name, e := range out {
		crafts := maps.Clone(e.Crafts)
		for craft, c := range crafts {
			c.Effort = ""
			if c == (config.Craft{}) {
				delete(crafts, craft)
			} else {
				crafts[craft] = c
			}
		}
		if len(crafts) == 0 {
			crafts = nil
		}
		e.Crafts = crafts
		out[name] = e
	}
	return out
}

// unreadPools is the pools both sides name, without what the craft classifier
// reads, in name order.
func unreadPools(pools, other []config.Pool) []config.Pool {
	var out []config.Pool
	for _, pool := range pools {
		if slices.ContainsFunc(other, func(q config.Pool) bool { return q.Name == pool.Name }) {
			pool.Members, pool.Strategy, pool.Owner, pool.AllowedUsers, pool.LegacyOpen = nil, "", "", nil, false
			out = append(out, pool)
		}
	}
	slices.SortFunc(out, func(a, b config.Pool) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// unreadByClassifiers is p's members, normalised, with what a classifier reads
// cleared. other is the side it is compared with: a pool only one side has is
// the craft classifier's (added) or a narrowing (removed).
func unreadByClassifiers(p, other *projectpolicy.Policy) map[string]string {
	c := *p
	c.Budget = projectpolicy.Budget{}
	c.LandingPolicy, c.RunsPerTask = "", 0
	c.ImageEgress = nil
	// Which repository an image is for moves on most updates (D4850).
	c.ImageCatalog, c.ImageMap, c.RepoImages, c.WorkflowImages = nil, nil, nil, nil
	c.DefaultClaudeAccount, c.ClaudeAccountStages = "", nil
	c.Followup, c.CraftCredentials, c.BitbucketProjectPins, c.LocalRuns = nil, nil, nil, nil
	if p.Orchestrator != nil {
		o := *p.Orchestrator
		o.MaxRunning, o.BatchSize, o.SpawnPerMinute, o.SpawnPerHour, o.SpawnPerDay = 0, 0, 0, 0, 0
		o.DecisionModelPerClass = maps.Clone(o.DecisionModelPerClass)
		for _, class := range policy.DecisionClasses {
			delete(o.DecisionModelPerClass, class)
		}
		c.Orchestrator = &o
	}
	if p.Pause != nil {
		pause := *p.Pause
		pause.OnExhausted = slices.DeleteFunc(slices.Clone(pause.OnExhausted), func(step string) bool {
			_, _, ok := projectpolicy.ContinueStep(step)
			return ok
		})
		c.Pause = &pause
	}
	if p.Crafts != nil {
		crafts := *p.Crafts
		for _, craft := range []*config.Craft{&crafts.Coder, &crafts.Review, &crafts.SeniorReview, &crafts.SecurityReview, &crafts.MergeJudge, &crafts.TestSelector} {
			craft.Access, craft.Effort, craft.MaxOutputTokens = "", "", 0 // the craft classifiers read these
		}
		c.Crafts = nil
		if crafts != (config.Crafts{}) {
			c.Crafts = &crafts
		}
	}
	if p.Credentials != nil {
		cred := *p.Credentials
		cred.Backoff, cred.StopAfterExhaustionPerWindow, cred.ConcurrencyPerToken = nil, nil, nil
		c.Credentials = nil
		if jsonText(cred) != "" {
			c.Credentials = &cred
		}
	}
	c.Engines = withoutEfforts(p.Engines)
	c.CraftPools = unreadPools(p.CraftPools, other.CraftPools)
	if p.ModelRouting != nil {
		routed := *p.ModelRouting
		var theirs []config.Pool
		if other.ModelRouting != nil {
			theirs = other.ModelRouting.Pools
		}
		routed.Pools = unreadPools(routed.Pools, theirs)
		c.ModelRouting = &routed
	}
	var doc map[string]json.RawMessage
	b, err := json.Marshal(&c)
	if err == nil {
		err = json.Unmarshal(b, &doc)
	}
	out := map[string]string{}
	if err != nil {
		// Unequal on both sides of a comparison: fail closed.
		out["version"] = fmt.Sprintf("unreadable %p", p)
	}
	for key, v := range doc {
		out[key] = jsonText(v)
	}
	return out
}

// grantOnly is whether the whole of this publish's loosening is grants — the
// members D2617 names, which hand a run a credential, a pool or a model it did
// not hold — and nothing else: no ceiling raised, none removed, the model list
// not widened, and no account-choice member moved.
//
// It is the condition the terminal is waived on for a grant (D1542, D1552,
// F24). Adding the grants to loosening() is what puts them in front of the
// gate, which refuses them in a coding agent's session and on a managed
// project's --yes; what it must not do is put them in front of every
// installation's first `fugaro update` as a wait for a terminal, because the update door
// asks nothing for a grant: the diff above the line is what the operator reads,
// and a grant is a widening the owner's own command publishes. The account
// choice beside it is NOT this and keeps the confirmation: it has its own fence
// (D2097's door, and policyAccountWidening at a real terminal), and
// the switch command's waiver is the narrower accountChoiceOnly. So is a ceiling
// raised in the same publish, which is the separate decision D846 reserves for
// the project's own hand, and so is a widened follow-up trust, which waits for the
// terminal on the account choice's ground rather than the grant's: it is who
// may steer the project's work, not whose credential a run spends
// (policyFollowupWidening).
//
// A project's FIRST node is never this, whatever it carries, for
// accountChoiceOnly's reason: the node it writes is the whole of the project's
// policy, which is what the first publish's own sentence says and what its Typed
// class is about. So is a run with no node to compare against, which is the same
// case read from the other side.
func (m *policyMigration) grantOnly(loosening []policyCeiling) bool {
	if m.firstPublish || m.pub == nil || len(loosening) == 0 {
		return false
	}
	old, new, err := m.judged()
	return err == nil && len(policyLoosening(old, new)) == 0 && len(policyAccountWidening(old, new)) == 0 && len(policyFollowupWidening(old, new)) == 0 && len(effortWidening(old, new)) == 0 && len(craftMaxOutputWidening(old, new)) == 0 && len(unknownWidening(old, new)) == 0
}

// refuseGrantsInAnAgentSession is D2617's fence on this tail: a publish that
// carries a grant is refused in a coding agent's session whatever the gate said.
//
// It is D1552's fence and not a second one — the session is what refuses a
// widening, and not the step's class — extended from the ceilings to the grants
// this release's reconcile publishes (D2617, F24). The gate refuses this case
// itself wherever it stands in for the session, so what reaches here is a step
// the gate admitted; the fence is kept anyway, because a grant a coding agent
// queues in the local config is published by the owner's own next `fugaro
// update` and never by the session that wrote the file. It is asked before the
// diff is printed, so a session that is refused is told why and reads nothing
// it might take for the write.
func (m *policyMigration) refuseGrantsInAnAgentSession(c initflow.Conditions) error {
	if c.Agent == "" || !m.writesNode() || len(m.loosening()) == 0 {
		return nil
	}
	return &initflow.AgentError{Marker: c.Agent}
}

// accountChoiceOnly is whether the whole of this publish's loosening is the
// account-choice members — which account the project's stages go out on — and
// nothing else: no ceiling is raised, none is removed, the model list is not
// widened and no follow-up trust is widened (a widening of who may steer the
// project's work is not the choice this door was run to make). It is asked
// where a terminal is about to be required, and its one caller
// is the door whose own command the owner typed at their own terminal (D2097):
// for that door the account choice is the decision it was run to make, while a
// ceiling raised in the same publish is the separate one D846 reserves for the
// project's own hand and waits for a terminal.
//
// A craft grant carried in the same publish is not this either: a credential,
// a pool or an access the publish adds is the spending and egress grant itself
// (policyCraftWidening), and the door's own decision — which account the
// project's stages go out on — does not cover it, so that publish waits for a
// terminal.
//
// A project's FIRST node is never this, whatever it carries: the node it writes
// is the whole of the project's policy, which is what the first publish's own
// sentence says and what its Typed class is about. So is a run with no node to
// compare against, which is the same case read from the other side.
func (m *policyMigration) accountChoiceOnly(loosening []policyCeiling) bool {
	if m.firstPublish || m.pub == nil || len(loosening) == 0 {
		return false
	}
	old, new, err := m.judged()
	return err == nil && len(policyLoosening(old, new)) == 0 && len(policyCraftWidening(old, new, m.lc)) == 0 && len(policyFollowupWidening(old, new)) == 0 && len(unknownWidening(old, new)) == 0
}

// looseningWhy is the line a publish that loosens the node prints at a
// terminal: which member loosens, from what to what. A member the publish only
// takes entries from, or reorders with nothing dearer moved ahead, still waits
// for the terminal, and is named as a change.
//
// The first publish has no member to compare and no value to name on either
// side, so it says what it widens instead: the node written now is the one
// every run of the project is admitted by from here on.
func (m *policyMigration) looseningWhy(loosening []policyCeiling) string {
	if m.firstPublish {
		return fmt.Sprintf("this publishes the project's first policy node at %s: every run of the project is admitted by it", projectpolicy.PathShared())
	}
	old, new, err := m.judged()
	var loosens, changes []string
	for _, c := range loosening {
		switch {
		case err == nil && onlyTakesAway(old, new, c.Member):
			changes = append(changes, strings.Replace(c.Member, "craft_pools ", "pool ", 1))
		case c.Was == "" && c.Now == "":
			loosens = append(loosens, c.Member+" changed")
		default:
			loosens = append(loosens, fmt.Sprintf("%s %s -> %s", c.Member, c.Was, c.Now))
		}
	}
	var lines []string
	if len(loosens) > 0 {
		lines = append(lines, fmt.Sprintf("this publish loosens %s, which every run of the project is admitted by: %s", projectpolicy.PathShared(), strings.Join(loosens, "; ")))
	}
	if len(changes) > 0 {
		lines = append(lines, "policy changes: "+strings.Join(changes, ", "))
	}
	return strings.Join(lines, "\n")
}

// onlyTakesAway is whether new differs from old in member only by entries it no
// longer holds (accounts, pool members or routing sources) or by an order that
// moves none of them ahead of one it may not pass (heldIn). Any other
// difference, a dropped restriction included, is not. It chooses words only: no
// gate reads it.
func onlyTakesAway(old, new *projectpolicy.Policy, member string) bool {
	if name, ok := strings.CutPrefix(member, "craft_pools "); ok {
		i := slices.IndexFunc(new.CraftPools, func(p config.Pool) bool { return p.Name == name })
		return i >= 0 && poolsOnlyShrink(old.CraftPools, new.CraftPools[i:i+1], new.CraftCredentials)
	}
	switch member {
	case "accounts":
		for name, now := range new.Accounts {
			if was, held := old.Accounts[name]; !held || jsonText(was) != jsonText(now) {
				return false
			}
		}
		// A run holding a removed account (a project key is none) has no repository limit left where a stage names another (admitStageAccount).
		stages := policyAccountValues(new)
		// A project default of "default" moves no stage to another account; a stage's own key naming it does.
		if new.DefaultClaudeAccount == config.DefaultClaudeAccount {
			delete(stages, "default_claude_account")
		}
		for name := range old.Accounts {
			if _, kept := new.Accounts[name]; kept || name == config.DefaultClaudeAccount || config.AxisNonAccountValue(name) {
				continue
			}
			// Beside another named default, only a limit narrower than that of an account a stage names goes with it.
			_, named := new.Accounts[stages["default_claude_account"]]
			for _, stage := range stages {
				other, held := new.Accounts[stage]
				if stage != name && (!named || !held || widenedAllowList(old.Accounts[name].Reach(), other.Reach()) != "") {
					return false
				}
			}
		}
		return true
	case "model_routing":
		was, now := old.ModelRouting, new.ModelRouting
		return was != nil && now != nil && was.MigratedRelease == now.MigratedRelease &&
			poolsOnlyShrink(was.Pools, now.Pools, new.CraftCredentials) &&
			// A removed entry's models go to the next broader one, which may hold
			// more, and one of two with the same match had its models refused.
			slices.Equal(sortedMatches(was.Entries), sortedMatches(now.Entries)) &&
			!slices.ContainsFunc(now.Entries, func(e routing.Entry) bool {
				i := slices.IndexFunc(was.Entries, func(o routing.Entry) bool { return o.Match == e.Match })
				return !heldIn(was.Entries[i].Chain, e.Chain, chainCost(new, e.Chain))
			})
	}
	return false
}

func sortedMatches(t routing.Table) []string {
	var out []string
	for _, e := range t {
		out = append(out, e.Match)
	}
	slices.Sort(out)
	return out
}

// poolsOnlyShrink is whether every pool of now is one of was with, at most,
// fewer members, and no paid one moved ahead.
func poolsOnlyShrink(was, now []config.Pool, creds []config.Credential) bool {
	cost := func(member string) costRange { return memberCost(creds, member) }
	return !slices.ContainsFunc(now, func(p config.Pool) bool {
		i := slices.IndexFunc(was, func(o config.Pool) bool { return o.Name == p.Name })
		if i < 0 || !heldIn(was[i].Members, p.Members, cost) {
			return true
		}
		before := was[i]
		before.Members = p.Members
		return jsonText(before) != jsonText(p)
	})
}

// sourceCost is who pays for a source or a pool member, the dearest first.
type sourceCost int

const (
	costPaid     sourceCost = iota // a paid key, and whatever cannot be told
	costPerson                     // the subscriptions of one named person
	costShared                     // the project's shared subscriptions
	costLauncher                   // the launcher's own pool
)

// costRange is the dearest and the cheapest a source can turn out to be: a pool
// may hold a key beside subscriptions, and a launcher picks their own pool.
type costRange struct{ worst, best sourceCost }

func memberCost(creds []config.Credential, member string) costRange {
	if c, ok := config.CredentialNamed(creds, member); ok && c.Type == config.CredentialTypeClaudeOAuth {
		return costRange{costShared, costShared}
	}
	return costRange{costPaid, costPaid}
}

// poolCost is the cost of the pool of that name. The credentials service takes
// the members from craft_pools; who the pool belongs to is in model_routing.
func poolCost(p *projectpolicy.Policy, name string) costRange {
	named := func(q config.Pool) bool { return q.Name == name }
	i := slices.IndexFunc(p.CraftPools, named)
	if i < 0 {
		return costRange{costPaid, costPaid}
	}
	pool := p.CraftPools[i]
	projects := pool.LegacyOpen
	if j := slices.IndexFunc(p.ModelRouting.Pools, named); j >= 0 && p.ModelRouting.Pools[j].Principal != nil {
		projects = p.ModelRouting.Pools[j].Principal.Kind == config.PrincipalProject
	}
	subscription := costPerson
	if projects {
		subscription = costShared
	}
	out := costRange{subscription, costPaid}
	for _, m := range pool.Members {
		if memberCost(p.CraftCredentials, m).worst == costPaid {
			out.worst = costPaid
		} else {
			out.best = subscription
		}
	}
	return costRange{min(out.worst, out.best), out.best}
}

// chainCost is the cost of each source of chain in p. A written downgrade makes
// every order matter, because the order also decides which model serves.
func chainCost(p *projectpolicy.Policy, chain []routing.Source) func(routing.Source) costRange {
	downgrades := slices.ContainsFunc(chain, func(s routing.Source) bool { return s.Model != "" })
	return func(s routing.Source) costRange {
		switch {
		case downgrades:
			return costRange{costPaid, costPaid}
		case s.Kind == routing.KindPool:
			return poolCost(p, s.Pool)
		case s.Kind != routing.KindLauncherPool:
			return costRange{costPaid, costPaid}
		}
		// A launcher may designate any published pool with a principal, one with a key included.
		// shortcut: a key in any of them counts, whoever may use it, so "loosens" can be said too often, never too rarely.
		if slices.ContainsFunc(p.ModelRouting.Pools, func(q config.Pool) bool {
			return q.Principal != nil && len(q.Members) > 0 && poolCost(p, q.Name).worst == costPaid
		}) {
			return costRange{costPaid, costLauncher}
		}
		return costRange{costLauncher, costLauncher}
	}
}

// heldIn is whether was holds every item of now, and none moved ahead of one it
// may not pass: the first usable serves, so a new order can put a dearer one
// first. An item may pass only what costs others as much or more, and neither a
// paid key nor a person's pool may pass its own kind: it is another's.
//
// shortcut: two pools of one person count as two people's; compare the
// principals if "loosens" is said there too often.
func heldIn[T any](was, now []T, cost func(T) costRange) bool {
	at := func(n T) int {
		return slices.IndexFunc(was, func(w T) bool { return jsonText(w) == jsonText(n) })
	}
	for i, n := range now {
		if at(n) < 0 {
			return false
		}
		for _, passed := range now[i+1:] {
			mover, stood := cost(n).worst, cost(passed).best
			if at(passed) < at(n) && (mover < stood || mover == stood && mover <= costPerson) {
				return false
			}
		}
	}
	return true
}

// printPolicyPublishDiff is what the operator confirms: which members this
// publish changes, and — where the migration half is not already printing them
// — the allow-list entries and where they came from.
func printPolicyPublishDiff(w io.Writer, drift []policyDrift, sources map[string]string) {
	if len(drift) == 0 {
		return
	}
	fmt.Fprintf(w, "%s: the local config states what the node does not carry\n", projectpolicy.PathShared())
	printPolicyDrift(w, drift)
	if len(sources) > 0 {
		fmt.Fprintf(w, "  allow_repos is seeded from this machine's repositories: %s\n", entryListText(sources))
	}
}

// printFirstPublishDiff is printPolicyPublishDiff for a project whose node does
// not exist yet (#1656), and it is a renderer of its own because there is no
// published side to render: the drift is measured against an empty document, so
// every member's right-hand value is that document's zero rather than anything
// the project ever published, and the arrow would point at it — "per_run_usd: 5
// (this machine) -> 0 (published)" names a node nobody published, in the one
// confirmation the operator cannot check against a node they do not have. What
// is shown instead is what the node will carry, member by member; the members
// the config is silent about carry nothing in this node, so naming them would
// describe a write that does not happen.
func printFirstPublishDiff(w io.Writer, drift []policyDrift, sources map[string]string) {
	if len(drift) == 0 {
		return
	}
	fmt.Fprintf(w, "%s: this publish creates the node, carrying what the local config states\n", projectpolicy.PathShared())
	for _, d := range drift {
		if len(d.Lines) > 0 {
			printDriftLines(w, d)
			continue
		}
		if d.File == "" {
			fmt.Fprintf(w, "  %s differs\n", d.Member)
			continue
		}
		fmt.Fprintf(w, "  %s: %s\n", d.Member, d.File)
	}
	if len(sources) > 0 {
		fmt.Fprintf(w, "  allow_repos is seeded from this machine's repositories: %s\n", entryListText(sources))
	}
}

// printPolicyDrift is the three-way state of a publish: this machine's file, and
// the node as it stands now, member by member.
func printPolicyDrift(w io.Writer, drift []policyDrift) {
	for _, d := range drift {
		switch {
		case len(d.Lines) > 0:
			printDriftLines(w, d)
		case d.File == "" && d.Node == "":
			fmt.Fprintf(w, "  %s differs\n", d.Member)
		case d.File == "":
			fmt.Fprintf(w, "  %s: (not set in the config) -> %s\n", d.Member, d.Node)
		default:
			fmt.Fprintf(w, "  %s: %s (this machine) -> %s (published)\n", d.Member, d.File, d.Node)
		}
	}
}

// printDriftLines prints a member whose drift is its own lines rather than a
// File -> Node row: the accounts block, one count line per account (D3803).
func printDriftLines(w io.Writer, d policyDrift) {
	for _, line := range d.Lines {
		fmt.Fprintln(w, line)
	}
}

// printReseedDrift is printPolicyDrift for D854's re-seed, where the arrow points
// the other way: a publish writes this machine's values INTO the node, and a
// re-seed writes the node's values INTO this machine's file. The publish's
// wording on a re-seed would tell the operator their file is about to be
// published over the node — which is the one thing the re-seed exists to stop —
// when what the run does is the reverse.
func printReseedDrift(w io.Writer, drift []policyDrift) {
	for _, d := range drift {
		switch {
		case len(d.Lines) > 0:
			printDriftLines(w, d)
		case d.File == "" && d.Node == "":
			fmt.Fprintf(w, "  %s differs\n", d.Member)
		case d.File == "":
			fmt.Fprintf(w, "  %s: (not set in the config) re-seeded from %s (published)\n", d.Member, d.Node)
		case d.Node == "":
			fmt.Fprintf(w, "  %s: %s (this machine), which the published node does not carry\n", d.Member, d.File)
		default:
			fmt.Fprintf(w, "  %s: %s (this machine) re-seeded from %s (published)\n", d.Member, d.File, d.Node)
		}
	}
}

// entryListText is a sorted "a, b, c" of a source map's keys.
func entryListText(sources map[string]string) string {
	return strings.Join(slices.Sorted(maps.Keys(sources)), ", ")
}

// policyGenerationState is D854's third value: the generation this machine's
// config was written from, against the one the node carries now.
type policyGenerationState struct {
	recorded  string
	published string
}

func (s policyGenerationState) text() string {
	return fmt.Sprintf("%s recorded for this machine's config, %s published at %s", generationText(s.recorded), generationText(s.published), projectpolicy.PathShared())
}

// generationText is a generation as a sentence reads it. The value is the
// node's ETag — its own version marker, and the same string the write is
// conditional on (rtdb.PutIfMatch) — and an absent one is the state of every
// installation before its first publish of this release.
func generationText(g string) string {
	if g == "" {
		return "none"
	}
	return g
}

// policyGenerationRecord writes the generation the local config's policy keys
// are now written from, leaving every other byte of the file as it is
// (yamledit: this file is one a person edits by hand, and marshalling the whole
// struct would drop the comments and the order they chose). The file it
// replaces is backed up first and the write is atomic, the same triple the
// local config's own writer takes.
//
// It runs after the write landed, never before: the generation recorded is the
// one the node carries now — the one this machine's file was written from — and
// recording the one read before the write would leave the record pointing at an
// object that no longer exists, which the next run would read as another
// machine's publish.
func policyGenerationRecord(w io.Writer, path string, lc *localcfg.Config, gen string) error {
	return policyGenerationRecordOf(w, path, lc, gen, nil)
}

// policyGenerationRecordOf is policyGenerationRecord for a run that has just
// written a policy node, published being the node it wrote: the two edits ride
// on one write of the file, so the backup beside it is one and the file is
// replaced once (clearReconciledRemovals).
func policyGenerationRecordOf(w io.Writer, path string, lc *localcfg.Config, gen string, published *projectpolicy.Policy) error {
	if path == "" {
		return userErr("the published policy node's generation cannot be recorded: this installation has no local config file (a shared config has none)")
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return userErr("recording the published policy node's generation in %s: %v", path, err)
	}
	out, err := yamledit.SetScalar(old, []string{"policy_generation"}, gen)
	if err != nil {
		return userErr("recording the published policy node's generation in %s: %v", path, err)
	}
	out, cleared, err := clearReconciledRemovals(out, lc, published)
	if err != nil {
		return userErr("clearing the removals the published node no longer holds from %s: %v", path, err)
	}
	if out, err = followPublishedImages(out, published); err != nil {
		return userErr("writing the published workflow_images to %s: %v", path, err)
	}
	if !yamledit.Changed(old, out) {
		lc.PolicyGeneration = gen
		return nil
	}
	backup, err := backupConfigFile(path, time.Now())
	if err != nil {
		return userErr("backing up %s before recording the published policy node's generation: %v", path, err)
	}
	if err := localcfg.WriteConfigFile(path, out); err != nil {
		return userErr("recording the published policy node's generation in %s: %v", path, err)
	}
	fmt.Fprintf(w, "recorded the published policy node's generation in %s (backup at %s)\n", path, backup)
	for _, name := range cleared {
		fmt.Fprintf(w, "  node_removals %s cleared: the published node no longer holds it\n", name)
	}
	lc.PolicyGeneration = gen
	return nil
}

// followPublishedImages sets the workflow_images lines of src that the publish
// left out to the values it kept: a file recorded as written from the node with
// an older line in it would publish that line over the node next time.
func followPublishedImages(src []byte, published *projectpolicy.Policy) ([]byte, error) {
	if published == nil {
		return src, nil
	}
	var doc struct {
		WorkflowImages map[string]string `yaml:"workflow_images"`
	}
	if err := yamledit.SafeDecode(func() error { return yaml.Unmarshal(src, &doc) }); err != nil {
		return nil, err
	}
	for key, entry := range doc.WorkflowImages {
		if now := published.WorkflowImages[key]; now != "" && now != entry {
			var err error
			if src, err = yamledit.SetScalar(src, []string{"workflow_images", key}, now); err != nil {
				return nil, err
			}
		}
	}
	return src, nil
}

// clearReconciledRemovals is this machine's explicit-unset record with the
// names the node it has just published no longer holds taken out of it, in the
// file's own text and in the config this run holds (D2607, F22): a removal is a
// statement about the node and it is spent once the write has landed, so the
// record would otherwise make every publish after this one delete a name the
// node does not have. A record that names nothing left is the key's absence
// (NodeRemovals.IsZero), so the key goes with the last name.
//
// A name the published node STILL holds stays in the record: the write that was
// to delete it did not, and the record is what makes the next publish try
// again. published is nil for a run that published no node — a bare migration
// writes the node it migrated and reconciles nothing — and then nothing is
// cleared, because this run has no answer about any of the names.
func clearReconciledRemovals(src []byte, lc *localcfg.Config, published *projectpolicy.Policy) ([]byte, []string, error) {
	r := removedNames(lc)
	if r.IsZero() || published == nil {
		return src, nil, nil
	}
	creds := map[string]bool{}
	for _, c := range published.CraftCredentials {
		creds[c.Name] = true
	}
	pools := map[string]bool{}
	for _, p := range published.CraftPools {
		pools[p.Name] = true
	}
	crafts := map[string]bool{}
	for _, name := range config.CraftNames {
		if published.Crafts != nil && published.Crafts.Of(name) != (config.Craft{}) {
			crafts[name] = true
		}
	}
	// An entry this file states again is no longer removed.
	images, repoImages := map[string]bool{}, map[string]bool{}
	for _, name := range r.Images {
		images[name] = catalogHolds(published.ImageCatalog)(name) && !catalogHolds(lc.ImageCatalog)(name)
	}
	for _, key := range r.RepoImages {
		repoImages[key] = mapHolds(published.RepoImages)(key) && !mapHolds(lc.RepoImages)(key)
	}
	remaining := localcfg.NodeRemovals{}
	var cleared []string
	for _, l := range []struct {
		key, block string
		names      []string
		held       map[string]bool
		keep       *[]string
	}{
		{"craft_credentials", "craft_credentials", r.CraftCredentials, creds, &remaining.CraftCredentials},
		{"pools", "pools", r.Pools, pools, &remaining.Pools},
		{"crafts", "crafts", r.Crafts, crafts, &remaining.Crafts},
		{"images", "images", r.Images, images, &remaining.Images},
		{"repo_images", "repo_images", r.RepoImages, repoImages, &remaining.RepoImages},
	} {
		for _, name := range l.names {
			if l.held[name] {
				*l.keep = append(*l.keep, name)
				continue
			}
			cleared = append(cleared, l.block+" "+name)
		}
	}
	if len(cleared) == 0 {
		return src, nil, nil
	}
	if remaining.IsZero() {
		out, err := cutKey(src, []string{"node_removals"})
		if err != nil {
			return nil, nil, err
		}
		lc.NodeRemovals = nil
		return out, cleared, nil
	}
	var err error
	out := src
	for _, l := range []struct {
		key   string
		names []string
		held  map[string]bool
	}{
		{"craft_credentials", r.CraftCredentials, creds},
		{"pools", r.Pools, pools},
		{"crafts", r.Crafts, crafts},
		{"images", r.Images, images},
		{"repo_images", r.RepoImages, repoImages},
	} {
		for _, name := range l.names {
			if l.held[name] {
				continue
			}
			if out, err = yamledit.RemoveListItem(out, []string{"node_removals", l.key}, name); err != nil {
				// A hand-written flow collection cannot be spliced.
				if out, err = rewriteNodeRemovals(src, remaining); err != nil {
					return nil, nil, err
				}
				lc.NodeRemovals = &remaining
				return out, cleared, nil
			}
		}
	}
	lc.NodeRemovals = &remaining
	return out, cleared, nil
}

// rewriteNodeRemovals replaces the whole node_removals block with r.
func rewriteNodeRemovals(src []byte, r localcfg.NodeRemovals) ([]byte, error) {
	out, err := cutKey(src, []string{"node_removals"})
	for _, l := range []struct {
		key   string
		names []string
	}{{"craft_credentials", r.CraftCredentials}, {"pools", r.Pools}, {"crafts", r.Crafts}, {"images", r.Images}, {"repo_images", r.RepoImages}} {
		if err == nil && len(l.names) > 0 {
			out, err = yamledit.SetSequence(out, []string{"node_removals", l.key}, l.names)
		}
	}
	return out, err
}

// recordPublishedGeneration records the generation of the node a run has just
// written, in the local config file the run built that node from. Both doors
// take it — the policy stage after its write and `fugaro project policy publish`
// after its own — so the record follows every write and not only the stage's.
//
// The ETag is read back and checked against the document the run wrote before it
// is recorded: the write is conditional on the ETag the run read, and a writer
// that landed between it and this read holds the node now. Recording THAT
// generation would leave this machine's file claiming a node it never wrote,
// which is the one state D854 then cannot catch — the next edit of the file would
// look like this machine's own publish and would overwrite the newer node. So
// nothing is recorded, and the refusal says what happened and where the node is
// read.
//
// Every failure here happens AFTER the write landed, so every one of them says
// so: the caller reports it as the run's outcome, and a sentence that read as a
// publish that failed would hide the node this run moved — the operator would
// look for a write that is already there.
func recordPublishedGeneration(ctx context.Context, w io.Writer, db *rtdb.Client, lc *localcfg.Config, path string, payload []byte, published *projectpolicy.Policy) error {
	if path == "" {
		// A run that holds no local config file — the shared config has none, and
		// a config elsewhere was not built from this file — has nothing to record
		// the generation in, and the node it wrote is not refused for it.
		return nil
	}
	etag, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return fmt.Errorf("the policy node at %s was written, but the generation to record in %s could not be read back, so that config still names the generation from before this write — its next edit is refused as one made against a node that has moved, read what the node holds now with 'fugaro project policy show': %w",
			projectpolicy.PathShared(), path, err)
	}
	if !found {
		return userErr("the policy node at %s was written by this run and is gone now, so no generation was recorded in %s: another writer deleted the node after this publish landed. Nothing has to be put back in step — a project with no published policy reads nothing — and the next publish of one ('fugaro project policy publish') records its own generation",
			projectpolicy.PathShared(), path)
	}
	if !sameNode(raw, payload) {
		// The node holds a document other than the one this run wrote, so the
		// generation to record is not this run's to claim. What the next run
		// does with the record then depends on what the node carries against
		// what the config states — it records the generation when the two
		// agree, and offers the re-seed when they do not — and the sentence
		// says both rather than promising the refusal: the state this one
		// leaves is not always the state that refuses, and the operator who
		// went looking for a re-seed that never came is who it cost.
		return userErr("the policy node at %s was written and then changed again before the generation could be recorded in %s: another writer holds a different document there now, so nothing was recorded and the config still records the generation from before this write. The next %s compares this machine's config with the node it finds and records that node's generation when the node carries what the config states; when the node carries something else it refuses and offers to re-seed the file from the node instead. Read what the node holds now with 'fugaro project policy show'",
			projectpolicy.PathShared(), path, selfCommand()+" update")
	}
	return policyGenerationRecordOf(w, path, lc, etag, published)
}

// sameNode is whether two documents are the same node: the values they hold
// rather than the bytes they are spelled with, because the database is free to
// hand an object back with its keys in another order, a number spelled another
// way or a member it stores no value for gone entirely. A member the database
// stores no value for is not a member, and it stores none for three shapes: a
// null one, an empty object, and an empty list — an RTDB list is an object with
// numeric keys, so an empty list is an empty object and is pruned the same way.
// This machine's policy carries all three: budget.allowed_models is written
// null when the file names no models, and a publish from a config that lists no
// repository writes allow_repos as an empty list the database keeps no member
// for. Comparing the bytes would report every such publish as one another
// writer had moved, and the generation would never be recorded (#1658). Numbers
// are read into float64 on both sides (json.Unmarshal's default), those members
// are dropped, and objects are marshalled with sorted keys, so the two sides
// are compared as the values they are.
func sameNode(a, b []byte) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	ja, err := json.Marshal(dropAbsentMembers(x))
	if err != nil {
		return false
	}
	jb, err := json.Marshal(dropAbsentMembers(y))
	return err == nil && string(ja) == string(jb)
}

// dropAbsentMembers is a document with every object member the database stores
// no value for removed, recursively: a null one, an empty object, and an empty
// list (an RTDB list is an object with numeric keys, so an empty list is an
// empty object). A null inside a list is a value and is left alone: what the
// database drops is a member, not a position.
func dropAbsentMembers(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, m := range t {
			folded := dropAbsentMembers(m)
			if storesNoMember(folded) {
				continue
			}
			out[k] = folded
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, m := range t {
			out[i] = dropAbsentMembers(m)
		}
		return out
	default:
		return v
	}
}

// storesNoMember is whether the database keeps no value for a member holding v:
// null, an empty object, or an empty list.
func storesNoMember(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case map[string]any:
		return len(t) == 0
	case []any:
		return len(t) == 0
	}
	return false
}

// policyEmptyAllowListWarning is what a publish says before it writes a policy
// whose allow-list admits no repository, in doctor's own words (the
// allow-list-empty check): once that node is published, every run of the
// project stops before it starts. It is one function so the policy stage of
// `fugaro update` can say the same sentence when it makes the first publish
// (#1656, #1674), and it names the command that enrolls a repository, because a
// refusal that only said what was wrong would leave the operator to find the
// fix.
func policyEmptyAllowListWarning() string {
	return "the published policy admits no repository, so every run stops before it starts; run `fugaro project repos add provider/owner/name` to enroll one"
}

// confirmEmptyAllowList is the confirmation every publish that would write an
// allow-list admitting nothing takes before its first write: the warning below
// is what a person reads, and what answers for the write is the run's own
// answer to it (askConfirm) — the person at the terminal where --ask is not
// passed, the question where it is. Nothing is typed under it (T7,
// docs/no-prompt-policy). What confirms it is a person and nothing else:
// initflow.PersonAtTheTerminal — a real terminal, no coding agent's marker, and
// none of --ask, --non-interactive and --json — or, where the owner asked for
// the question back, --ask's own answer below. --yes is deliberately not a
// route (no door offers one for this step): the flag says "the ordinary steps",
// and writing a node that stops every run of the project is not one. So a
// session that can neither read the consequence nor be asked — a script's, a
// cron entry's, a coding agent's, or --non-interactive or --json at a real
// terminal — is refused, and an empty allow-list is never written on the
// operator's behalf by something that cannot have read it (#1674). The same
// wording is both the note and the refusal, so the two cannot drift.
func confirmEmptyAllowList(cmd *cobra.Command, lc *localcfg.Config, c initflow.Conditions) error {
	why := policyEmptyAllowListWarning()
	// A coding agent's session is refused before anything else, and
	// --non-interactive and --json with it: a terminal is not the question, the
	// person reading the consequence is, and a flag that says nobody is reading
	// (or an agent that can give itself a pty) must not stand in for one. Where
	// the command has --ask, that puts the question back, and askConfirm below
	// owns its refusal for a session that cannot answer it. Without this, a
	// script or a cron entry publishing a config that lists no repository would
	// write the node unasked, and every run of the project would stop from that
	// moment (#1674).
	if !c.Ask && !initflow.PersonAtTheTerminal(c) {
		return userErr("%s: %s", initflow.NeedsTerminal("the confirmation of this step"), why)
	}
	if c.Ask {
		fmt.Fprintf(cmd.OutOrStdout(), "⚠ CONFIRM (project %s): %s\n", safetext.Field(lc.Name), why)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "⚠ %s\n", why)
	}
	ok, err := askConfirm(cmd, "write an allow-list that admits no repository?")
	if err != nil {
		return err
	}
	if !ok {
		return userErr("%s", why)
	}
	return nil
}

// reseedPolicyKeys writes the published node's policy values back into the local
// config, one yamledit operation per member, and reports the members it could
// not write (hand) beside the ones it did (written).
//
// It is D854's remedy for a machine whose file is behind: the operator accepts
// the published node as what this machine's file is written from. What it can
// write is what one splice can express — a scalar, or a list taken item by item
// — and a member it cannot is named for the operator rather than skipped: a
// re-seed that recorded the generation while leaving a member behind would let
// the next publish overwrite the newer node with the older file, which is the
// whole of what D854 refuses.
//
// It edits the bytes its caller read (old), rather than reading the file itself:
// the write the caller ends with is guarded on exactly those bytes
// (writeFileAtomicGuarded), and a second read of the same file would be a splice
// made against contents the backup beside it does not hold.
//
// own is what this run's own local write changed in the two members it splices
// whole (ownReseedEdit): a run reached from such a write keeps the change its
// own command made and leaves out what that command removed, instead of writing
// the node's values over the reason the command ran.
func reseedPolicyKeys(old []byte, lc *localcfg.Config, p *projectpolicy.Policy, members []string, own reseedOwnEdit) (out []byte, written, hand []string) {
	out = old
	// apply is what the caller's own config learns from a splice that landed:
	// the members this re-seed writes are the published node's now, and a config
	// left stating the values the file no longer holds is one a stage re-planned
	// inside the same run — the rules stage's forget and re-plan is exactly that
	// — would read as drift and publish over the newer node the re-seed exists
	// to protect.
	set := func(member string, keyPath []string, value string, apply func()) {
		if value == "" {
			// A member the node leaves out is a key the file must drop, which
			// one splice cannot state without the value it would have to know.
			hand = append(hand, member)
			return
		}
		next, err := yamledit.SetScalar(out, keyPath, value)
		if err != nil {
			hand = append(hand, member)
			return
		}
		out = next
		apply()
		written = append(written, member)
	}
	setList := func(member string, keyPath []string, want, have []string, apply func()) {
		for _, item := range have {
			if slices.Contains(want, item) {
				continue
			}
			next, err := yamledit.RemoveListItem(out, keyPath, item)
			if err != nil {
				hand = append(hand, member)
				return
			}
			out = next
		}
		for _, item := range want {
			if slices.Contains(have, item) {
				continue
			}
			next, err := yamledit.AddListItem(out, keyPath, item)
			if err != nil {
				hand = append(hand, member)
				return
			}
			out = next
		}
		apply()
		written = append(written, member)
	}
	for _, member := range members {
		switch member {
		case "budget.mode":
			set(member, []string{"budget", "mode"}, p.Budget.Mode, func() { lc.Budget.Mode = p.Budget.Mode })
		case "budget.per_run_usd":
			set(member, []string{"budget", "per_run_usd"}, formatFloat(p.Budget.PerRunUSD), func() { lc.Budget.PerRunUSD = p.Budget.PerRunUSD })
		case "budget.max_run_tokens":
			set(member, []string{"budget", "max_run_tokens"}, fmt.Sprintf("%d", p.Budget.MaxRunTokens), func() { lc.Budget.MaxRunTokens = p.Budget.MaxRunTokens })
		case "budget.allowed_models":
			setList(member, []string{"budget", "allowed_models"}, p.Budget.AllowedModels, lc.Budget.AllowedModels, func() {
				lc.Budget.AllowedModels = slices.Clone(p.Budget.AllowedModels)
			})
		case "model_prices":
			// The block is the node's whole: a model the node does not price
			// leaves the file and one it does is rewritten from its own rates,
			// so no spelling of a rate the node dropped survives beside the
			// ones it carries — which is what makes the generation the caller
			// records afterwards honest, the file being the node's own on this
			// member. The entries this run's own write made or changed stay as
			// the file has them and the ones it removed stay out (own), because
			// that write's change is what the run is for: a re-seed that wrote
			// the node's block over it would lose the edit the command had just
			// written (#6950). A node that prices nothing is a member it leaves
			// out whole, which one splice cannot state (the block would have to
			// go), so the member is named rather than skipped, the rule above.
			if len(p.Prices) == 0 || slices.Contains(own.clash, member) {
				hand = append(hand, member)
				continue
			}
			next, err := setNodeModelPrices(out, p.Prices, own)
			if err != nil {
				hand = append(hand, member)
				continue
			}
			out = next
			lc.ModelPrices = modelPricesFromPolicy(p.Prices)
			for id, entry := range own.prices {
				lc.ModelPrices[id] = entry
			}
			for id := range own.dropPrices {
				delete(lc.ModelPrices, id)
			}
			written = append(written, member)
		case "model_routing":
			// The table is the node's whole too, block for block, written by
			// the writer that owns this key (localcfg.SetModelRouting, the
			// routing family's own write): a splice of the list one item at a
			// time cannot express the chains inside an entry, and an entry the
			// file states and the node does not has to leave for the record
			// below to be true. The admit lists are left out, as the seed that
			// carries the published table into a file with none leaves them:
			// the file never states them — every publish writes them from the
			// project's own allow list (admitChainSources) — so the node's
			// would be a shape no writer of this key produces. The entries this
			// run's own write made or changed are the table's as the file has
			// them and the ones it removed stay out, as the price block's are
			// (own, #6950). A node that routes nothing is a member it leaves
			// out whole, named rather than skipped as the price block is.
			if p.ModelRouting == nil || len(p.ModelRouting.Entries) == 0 || slices.Contains(own.clash, member) {
				hand = append(hand, member)
				continue
			}
			table := routing.Table(admitChainSources(p.ModelRouting.Entries, nil))
			for _, entry := range own.routes {
				if i := slices.IndexFunc(table, func(e routing.Entry) bool { return e.Match == entry.Match }); i >= 0 {
					table[i] = entry
					continue
				}
				table = append(table, entry)
			}
			table = slices.DeleteFunc(table, func(e routing.Entry) bool { return own.dropRoutes[e.Match] })
			next, err := localcfg.SetModelRouting(out, table)
			if err != nil {
				hand = append(hand, member)
				continue
			}
			out = next
			lc.ModelRouting = slices.Clone(table)
			written = append(written, member)
		case "followup":
			// The owner's follow-up trust is one block of two members, and this
			// re-seed writes both shapes a splice can express: the public switch
			// as the scalar it is, and the trusted list item by item (setList,
			// the same operation the model list uses). The switch is spliced
			// first so that a file with no block at all gets the mapping the
			// list is then added under; a node that carries no followup member
			// is nothing to splice — the row fires on a block the FILE states —
			// and it is named rather than skipped, the rule above.
			if p.Followup == nil {
				hand = append(hand, member)
				continue
			}
			next, err := yamledit.SetScalar(out, []string{"followup", "allow_public"}, strconv.FormatBool(p.Followup.AllowPublic))
			if err != nil {
				hand = append(hand, member)
				continue
			}
			out = next
			var have []string
			if lc.Followup != nil {
				have = lc.Followup.Trusted
			}
			setList(member, []string{"followup", "trusted"}, p.Followup.Trusted, have, func() {
				if lc.Followup == nil {
					lc.Followup = &config.Followup{}
				}
				// The clone is for the in-memory value's own sake: the members
				// this re-seed writes are the published node's now, and a stage
				// re-planned later in this run reads this config back.
				lc.Followup.Trusted = slices.Clone(p.Followup.Trusted)
				lc.Followup.AllowPublic = p.Followup.AllowPublic
			})
		case "landing_policy":
			set(member, []string{"landing_policy"}, string(p.LandingPolicy), func() { lc.LandingPolicy = p.LandingPolicy })
		case "orchestrator_runs_per_task":
			value := ""
			if p.RunsPerTask != 0 {
				// The file takes only what a person may write.
				value = strconv.Itoa(int(p.RunsPerTask.Effective()))
			}
			set(member, []string{member}, value, func() { lc.RunsPerTask = p.RunsPerTask.Effective() })
		case "orchestrator_deadlines":
			if lc.OrchestratorDeadlines == nil {
				continue
			}
			var node projectpolicy.OrchestratorDeadlines
			if p.OrchestratorDeadlines != nil {
				node = *p.OrchestratorDeadlines
			}
			file := *lc.OrchestratorDeadlines
			lc.OrchestratorDeadlines = &file
			for _, d := range []struct {
				name string
				file *string
				node string
			}{
				{"ready", &file.Ready, node.Ready}, {"running", &file.Running, node.Running},
				{"review", &file.Review, node.Review}, {"landing", &file.Landing, node.Landing},
			} {
				if *d.file != "" && *d.file != d.node {
					set(member, []string{member, d.name}, d.node, func() { *d.file = d.node })
				}
			}
		case "local_runs":
			// The node wins: splice what it states, and name what a splice
			// cannot take out of the file.
			node := p.LocalRuns
			if node == nil {
				node = &projectpolicy.LocalRuns{}
			}
			if lc.LocalRuns.Mode != "" && lc.LocalRuns.Mode != node.Mode {
				set(member, []string{"local_runs", "mode"}, string(node.Mode), func() { lc.LocalRuns.Mode = node.Mode })
			}
			for _, repo := range slices.Sorted(maps.Keys(lc.LocalRuns.Repos)) {
				if mode := node.Repos[repo]; mode != lc.LocalRuns.Repos[repo] {
					set(member, []string{"local_runs", "repos", repo}, string(mode), func() { lc.LocalRuns.Repos[repo] = mode })
				}
			}
		case "workflow_images":
			// Only the entries the two name differently are drift (policyMigrationForIn).
			next := maps.Clone(lc.WorkflowImages)
			for _, key := range slices.Sorted(maps.Keys(next)) {
				if entry, ok := p.WorkflowImages[key]; ok && entry != next[key] {
					set(member, []string{"workflow_images", key}, entry, func() { next[key] = entry })
				}
			}
			lc.WorkflowImages = next
		case "base_branch":
			set(member, []string{"base_branch"}, p.BaseBranch, func() { lc.SetBaseBranch(p.BaseBranch) })
		case "mobile", projectpolicy.MobileCrashReportsKey:
			// The block and the crash-report switch beside it are the node's own
			// and no config key carries either: the publish writes the node's
			// block back (MobileForPublish) and the switch's value back
			// (MobileCrashReportsForPublish), so there is nothing in this file
			// for a re-seed to bring in line, and sending the operator to a hand
			// edit for it would ask for a key the config has no place for.
		case "accounts", bitbucketTokenKey:
			// The same, for the blocks the publish DERIVES (bitbucket_token from
			// the inventory, D3911): no key of the local
			// config holds it, and the file already holds its sources —
			// claude_accounts, project_secrets and the repositories' own
			// providers. A hand edit cannot state a derived block, so a refusal
			// naming this member would send the operator to a key that does not
			// exist and stop the one command that is the whole upgrade (the
			// 2026-12-08 stall, R4b). The members above the accounts block in
			// this file's diff are spliced as usual, and the next publish derives
			// the block from the file the re-seed left.
		default:
			// The account-choice members — default_claude_account and each
			// claude_account_stages.<stage> — land here, and the refusal above
			// names them: this re-seed splices the members it has a shape for,
			// and these are the operator's own settings, which is why the local
			// config is their only store (the locLocal rows `fugaro settings set`
			// writes). An operator whose node carries an account this file does
			// not writes it back with that command and publishes it with
			// `fugaro project policy publish`, not by running `fugaro update`
			// again: the update refuses this file until a publish has landed
			// (publishPlanFor's generation check), so its message names the
			// publish rather than the run that would repeat the refusal.
			hand = append(hand, member)
		}
	}
	return out, written, hand
}

// nodeSetting is a member a machine behind the node adds to it: the value to
// write and how the decoded node takes it.
type nodeSetting struct {
	key string
	v   any
	set func()
}

// settingsTheNodeLacks is what the file states of the settings every publish
// keeps, where the node states nothing. No machine can have dropped one of them
// from the node, so nobody has published it yet. The node's value wins, field
// by field.
func settingsTheNodeLacks(lc *localcfg.Config, node *projectpolicy.Policy) []nodeSetting {
	// The publisher's own overlays, with the two sides exchanged.
	held := &localcfg.Config{LandingPolicy: node.LandingPolicy, RunsPerTask: node.RunsPerTask, OrchestratorDeadlines: node.OrchestratorDeadlines}
	if node.LocalRuns != nil {
		held.LocalRuns = localcfg.LocalRuns{Mode: node.LocalRuns.Mode, Repos: node.LocalRuns.Repos}
	}
	landing := held.LandingPolicyEffective(lc.LandingPolicy)
	runs := held.RunsPerTaskEffective(lc.RunsPerTask)
	deadlines := held.OrchestratorDeadlinesEffective(lc.OrchestratorDeadlines)
	local := localRunsForPublish(held, &projectpolicy.LocalRuns{Mode: lc.LocalRuns.Mode, Repos: lc.LocalRuns.Repos})
	var out []nodeSetting
	add := func(key string, v, was any, set func()) {
		if jsonText(v) != jsonText(was) {
			out = append(out, nodeSetting{key, v, set})
		}
	}
	add("landing_policy", landing, node.LandingPolicy, func() { node.LandingPolicy = landing })
	add("orchestrator_runs_per_task", runs, node.RunsPerTask, func() { node.RunsPerTask = runs })
	add("orchestrator_deadlines", deadlines, node.OrchestratorDeadlines, func() { node.OrchestratorDeadlines = deadlines })
	add("local_runs", local, node.LocalRuns, func() { node.LocalRuns = local })
	return out
}

// priceLeaf is one scalar of a model_prices entry, addressable by its path
// under the block.
type priceLeaf struct {
	path  []string
	value string
}

// nodePriceLeaves is the node's entry for one model as the scalars a splice
// writes, in the config's own key spelling: the two rates every entry states,
// each optional rate it carries, then its long-context tier's own three.
func nodePriceLeaves(p projectpolicy.Price) []priceLeaf {
	var out []priceLeaf
	add := func(path []string, v *float64) {
		if v != nil {
			out = append(out, priceLeaf{path: path, value: modelsPriceText(*v)})
		}
	}
	add([]string{"input_per_m"}, p.InputPerM)
	add([]string{"output_per_m"}, p.OutputPerM)
	add([]string{"cache_write_5m"}, p.CacheWrite5m)
	add([]string{"cache_write_1h"}, p.CacheWrite1h)
	add([]string{"cache_read"}, p.CacheRead)
	add([]string{"web_search_per_1k"}, p.WebSearchPer1k)
	if p.ImageTokens != nil {
		out = append(out, priceLeaf{path: []string{"image_tokens"}, value: strconv.FormatInt(*p.ImageTokens, 10)})
	}
	if t := p.LongContext; t != nil {
		out = append(out, priceLeaf{path: []string{"long_context", "above_input_tokens"}, value: strconv.FormatInt(t.AboveInputTokens, 10)})
		add([]string{"long_context", "input_per_m"}, t.InputPerM)
		add([]string{"long_context", "output_per_m"}, t.OutputPerM)
	}
	return out
}

// setNodeModelPrices replaces the file's model_prices block with the node's:
// every model the file prices and the node does not leaves, and every model the
// node prices is rewritten whole — the entry first taken out, then its own
// rates written — so no spelling of a rate the node dropped survives beside the
// ones it carries, which a leaf-wise set alone would leave behind. The entries
// own holds are not the node's to write: they are the change this run's own
// write made, and the file states them already, so they are left as they are;
// the ones it removed are left out even where the node prices them. Apart from
// those the block is the node's own when this returns, which is what the
// generation the caller records afterwards claims. The models the file prices
// are read from doc itself, so the edits are made against the bytes they land on
// rather than against a config the caller may have moved on from.
func setNodeModelPrices(doc []byte, node projectpolicy.Prices, own reseedOwnEdit) ([]byte, error) {
	have, err := modelPriceIDs(doc)
	if err != nil {
		return nil, err
	}
	kept := func(id string) bool {
		_, ok := own.prices[id]
		return ok
	}
	out := doc
	for _, id := range have {
		if _, ok := node[id]; ok || kept(id) {
			continue
		}
		next, err := yamledit.RemoveKey(out, []string{"model_prices", id})
		if err != nil {
			return nil, err
		}
		out = next
	}
	for _, id := range slices.Sorted(maps.Keys(node)) {
		if kept(id) || own.dropPrices[id] {
			continue
		}
		if slices.Contains(have, id) {
			next, err := yamledit.RemoveKey(out, []string{"model_prices", id})
			if err != nil {
				return nil, err
			}
			out = next
		}
		for _, leaf := range nodePriceLeaves(node[id]) {
			path := append([]string{"model_prices", id}, leaf.path...)
			next, err := yamledit.SetScalar(out, path, leaf.value)
			if err != nil {
				return nil, err
			}
			out = next
		}
	}
	return out, nil
}

// modelPriceIDs is the model IDs a document prices, sorted; a document with no
// block, or one written as something other than a mapping, prices none.
func modelPriceIDs(doc []byte) ([]string, error) {
	var top map[string]any
	if err := yaml.Unmarshal(doc, &top); err != nil {
		return nil, err
	}
	block, ok := top["model_prices"].(map[string]any)
	if !ok {
		return nil, nil
	}
	out := make([]string, 0, len(block))
	for id := range block {
		out = append(out, id)
	}
	slices.Sort(out)
	return out, nil
}

// modelPricesFromPolicy is the node's prices as the local config's own type, so
// a stage re-planned later in the same run reads the values the file now holds.
func modelPricesFromPolicy(ps projectpolicy.Prices) map[string]localcfg.ModelPrice {
	if len(ps) == 0 {
		return nil
	}
	out := make(map[string]localcfg.ModelPrice, len(ps))
	for id, p := range ps {
		mp := localcfg.ModelPrice{
			InputPerM: p.InputPerM, OutputPerM: p.OutputPerM,
			CacheWrite5m: p.CacheWrite5m, CacheWrite1h: p.CacheWrite1h,
			CacheRead: p.CacheRead, WebSearchPer1k: p.WebSearchPer1k,
			ImageTokens: p.ImageTokens,
		}
		if t := p.LongContext; t != nil {
			mp.LongContext = &localcfg.LongContext{AboveInputTokens: t.AboveInputTokens, InputPerM: t.InputPerM, OutputPerM: t.OutputPerM}
		}
		out[id] = mp
	}
	return out
}

// reseedOwnEdit is what this run's own local write changed in the two blocks a
// re-seed takes whole: the price entries and the routes the write made or
// changed, which the re-seed keeps as the file has them, and the ids and
// matches it took out of the block, which the re-seed leaves out. A re-seed
// reached from a local write is that write's own run and the change is the whole
// reason the command ran, so writing the node's values over it would lose it
// (#6950) — and the step that write owed stays owed, because the node carries
// the change only once a publish does.
type reseedOwnEdit struct {
	prices map[string]localcfg.ModelPrice
	routes routing.Table
	// The ids and matches the write took out of the block, which the node's own
	// entry for is left out of the file for.
	dropPrices map[string]bool
	dropRoutes map[string]bool
	// The members where the write edited an entry the file held behind the
	// node's: keeping it whole would publish its stale fields over newer ones,
	// so the member goes to the hand.
	clash []string
}

// pending is whether the write left the file stating something the node does
// not, or not stating something it does: the member the command wrote is not the
// node's until a publish carries it.
func (e reseedOwnEdit) pending() bool {
	return len(e.prices) > 0 || len(e.routes) > 0 || len(e.dropPrices) > 0 || len(e.dropRoutes) > 0
}

// ownReseedEdit reads what this run's own write changed, from the bytes it wrote
// over (before) and the config it left (now). A run with no such pair — every
// door but a command that wrote this file itself — has no edit of its own, and a
// pair it cannot read leaves every member to the node's value: the re-seed is
// then what it is for every other door.
func ownReseedEdit(before []byte, now *localcfg.Config, p *projectpolicy.Policy) reseedOwnEdit {
	var out reseedOwnEdit
	if before == nil || now == nil || p == nil {
		return out
	}
	was, err := localcfg.ParseJoined(before)
	if err != nil {
		return reseedOwnEdit{}
	}
	priced := modelPricesFromPolicy(p.Prices)
	for _, id := range slices.Sorted(maps.Keys(now.ModelPrices)) {
		entry := now.ModelPrices[id]
		if held, ok := was.ModelPrices[id]; ok && jsonText(held) == jsonText(entry) {
			continue // the write did not touch this entry
		}
		if stated, ok := priced[id]; ok && jsonText(stated) == jsonText(entry) {
			continue // the node states the same value already
		}
		if was.ModelPrices != nil && jsonText(priced[id]) != jsonText(was.ModelPrices[id]) {
			out.clash = append(out.clash, "model_prices")
		}
		if out.prices == nil {
			out.prices = map[string]localcfg.ModelPrice{}
		}
		out.prices[id] = entry
	}
	for _, id := range slices.Sorted(maps.Keys(was.ModelPrices)) {
		if _, ok := now.ModelPrices[id]; ok {
			continue
		}
		if _, ok := p.Prices[id]; !ok {
			continue // a model the node prices not is one the block drops anyway
		}
		if out.dropPrices == nil {
			out.dropPrices = map[string]bool{}
		}
		out.dropPrices[id] = true
	}
	var routed routing.Table
	if p.ModelRouting != nil {
		routed = admitChainSources(p.ModelRouting.Entries, nil)
	}
	for _, entry := range now.ModelRouting {
		if held, ok := routeEntry(was.ModelRouting, entry.Match); ok && jsonText(held) == jsonText(entry) {
			continue
		}
		if stated, ok := routeEntry(routed, entry.Match); ok && jsonText(stated) == jsonText(entry) {
			continue
		}
		if len(was.ModelRouting) > 0 {
			held, _ := routeEntry(was.ModelRouting, entry.Match)
			stated, _ := routeEntry(routed, entry.Match)
			if jsonText(held) != jsonText(stated) {
				out.clash = append(out.clash, "model_routing")
			}
		}
		out.routes = append(out.routes, entry)
	}
	for _, entry := range was.ModelRouting {
		if _, ok := routeEntry(now.ModelRouting, entry.Match); ok {
			continue
		}
		if _, ok := routeEntry(routed, entry.Match); !ok {
			continue
		}
		if out.dropRoutes == nil {
			out.dropRoutes = map[string]bool{}
		}
		out.dropRoutes[entry.Match] = true
	}
	return out
}

// routeEntry is the table's entry for a match, which is the entry the file and
// the node written out of it both name.
func routeEntry(t routing.Table, match string) (routing.Entry, bool) {
	for _, e := range t {
		if e.Match == match {
			return e, true
		}
	}
	return routing.Entry{}, false
}

// applyPolicyReseed is the accepted offer: the file is backed up and written
// with what the re-seed could splice, and a member it could not write is
// refused rather than skipped — a re-seed that recorded a generation while
// leaving a member behind would let the next publish overwrite the newer node
// with the older file, which is the whole of what D854 refuses. The spliced
// members are written even when the offer is refused, so the file is the node's
// own on everything but the members the refusal names; that is what makes the
// publish it recommends safe, since a publish builds the node from this file.
//
// The generation this file is now written from is the caller's to record and
// not this function's: the caller is the one that knows whether the node is
// still going to be written afterwards in the same run.
//
// before is the file this run's own write replaced, when the run is such a
// write's own (ownReseedEdit): the change it made is kept in the file rather
// than written over, and the second return says the file still states something
// the node does not, so the caller can leave the step that write owed owed
// instead of reporting it live.
func applyPolicyReseed(cmd *cobra.Command, path string, lc *localcfg.Config, p *projectpolicy.Policy, drift []policyDrift, before []byte) (written []string, pending bool, err error) {
	members := make([]string, 0, len(drift))
	for _, d := range drift {
		members = append(members, d.Member)
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return nil, false, userErr("re-seeding %s from the published policy node: %v", path, err)
	}
	own := ownReseedEdit(before, lc, p)
	out, written, hand := reseedPolicyKeys(old, lc, p, members, own)
	if len(hand) > 0 {
		// The members this re-seed could splice are written even though the
		// offer is refused, because the remedy the sentence below names for an
		// account key — `fugaro project policy publish` — builds the node from
		// this file: a spliced member dropped here is this file's older value
		// written back over the newer node the moment the operator follows that
		// advice, which is the overwrite D854 refuses, made by the sentence that
		// recommends the publish. What is left unwritten is named.
		//
		// The generation stays unrecorded — the caller returns on the error
		// below — because the file still differs from the node on the members
		// named: a record here would claim a baseline the file does not have,
		// and the next run's refusal is what carries the rest over.
		if err := writeFileAtomicGuarded(cmd, path, old, out); err != nil {
			return nil, false, err
		}
		// The remedy is per member, because the two kinds need different ones
		// and naming the wrong one leaves the operator where they started: a
		// value the node states and this file does not goes back by a hand edit
		// the update then re-seeds around, while an account-choice key has no
		// published value for a hand edit to put there — the local file is its
		// only store — and the command that writes it to the node is
		// `fugaro project policy publish` at the operator's own terminal. The
		// update is named only where it is the way out: run again over an
		// account key it refuses this same file (publishPlanFor), which is the
		// dead end this sentence exists not to send anyone into.
		//
		// The two are ordered where both are named, because that publish writes
		// every member this file states over the node's: run before the hand
		// edits, it puts this file's older values for them there, which is the
		// overwrite D854 refuses one round later — and it is why the members
		// written above are named in the refusal: they are what the publish no
		// longer carries back.
		accounts, rest := splitAccountChoices(hand)
		var remedies []string
		if len(rest) > 0 {
			remedies = append(remedies, fmt.Sprintf("put the published values of %s there by hand — a flow block rewritten as a block mapping is one an edit can reach — and run %s again",
				strings.Join(rest, ", "), selfCommand()+" update"))
		}
		if len(accounts) > 0 {
			publishing := "then publish it with `fugaro project policy publish` at your own terminal, which builds the node from this file and never consults the recorded generation"
			if len(rest) > 0 {
				publishing = "then, once this file states the node's own values for the members above, publish it with `fugaro project policy publish` at your own terminal — that command builds the node from this file, so run before those edits it would write this file's older values for them over the node's"
			}
			remedies = append(remedies, fmt.Sprintf("%s: an account choice is your own, and the local config is its only store — write the choice with `fugaro settings set default_claude_account <name>`, %s (%s is the upgrade, and its policy stage refuses this file until that publish has landed)",
				strings.Join(accounts, ", "), publishing, selfCommand()+" update"))
		}
		left := fmt.Sprintf("the published policy node's %s cannot be re-seeded into %s by one edit", strings.Join(hand, ", "), path)
		if len(written) > 0 {
			left += fmt.Sprintf(", so the node's own values for %s were written there and no generation was recorded", strings.Join(written, ", "))
		} else {
			left += ", so the file was left as it is"
		}
		return written, false, userErr("%s: %s", left, strings.Join(remedies, "; and "))
	}
	if err := writeFileAtomicGuarded(cmd, path, old, out); err != nil {
		return nil, false, err
	}
	return written, own.pending(), nil
}

// writeFileAtomicGuarded writes out over path with a backup of old beside it,
// and writes nothing at all when the re-seed changed nothing.
func writeFileAtomicGuarded(cmd *cobra.Command, path string, old, out []byte) error {
	if !yamledit.Changed(old, out) {
		return nil
	}
	backup, err := backupConfigFile(path, time.Now())
	if err != nil {
		return userErr("backing up %s before re-seeding it: %v", path, err)
	}
	if err := localcfg.WriteConfigFile(path, out); err != nil {
		return userErr("re-seeding %s from the published policy node: %v", path, err)
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s re-seeded from the published policy node (backup at %s)\n", path, backup)
	return nil
}

// cloneURLsToImport is the published node's clone_urls block when this machine's
// file states none of its own and there is a file to write it into, and nil
// otherwise (D842, D843, D844).
//
// The two nil halves are the two cases the design words: a file that states a
// block of its own is the operator's answer already, and a node that carries
// none is an installation that never had the block — no default is seeded into
// a file nobody wrote (D843). A run with no local config file at all (a shared
// config, a --config elsewhere) has nothing to write the block into, and the
// block stays in the node for a machine whose file can hold it.
func cloneURLsToImport(lc *localcfg.Config, node *projectpolicy.Policy, path string) map[string]string {
	if path == "" || lc == nil || lc.CloneURLs != nil || node == nil || len(node.CloneURLs) == 0 {
		return nil
	}
	return node.CloneURLs
}

// importPolicyNodeCloneURLs is D842/D844's migration: the clone_urls block moved
// out of the node and into the local config, and the first `fugaro update`
// after that release copies the node's entries into the file, so the operator
// has one place to change them and this command publishes it from then on.
//
// It writes the file with the triple every writer of it uses — the printed
// entries, a backup, an atomic write — and it asks nothing of its own: it is one
// step of a run the operator confirmed whole (initflow's own confirmation, which
// is what `fugaro update` shows the plan under), so a run that declines writes
// neither the file nor the node. A coding agent's session never reaches here at
// all, which the stage refuses on the way in (SD9).
//
// The entries are printed before the write and not after it: this is the
// migration that moves a block an operator could see only in the console into a
// file of their own, and a write they read afterwards is a write they cannot
// check against what it replaced.
func (m *policyMigration) importPolicyNodeCloneURLs(w io.Writer) error {
	if len(m.importCloneURLs) == 0 {
		return nil
	}
	old, err := localcfg.ReadConfigFile(m.path)
	if err != nil {
		return userErr("importing the published policy node's clone_urls block into %s: %v", m.path, err)
	}
	next := old
	for _, canonical := range slices.Sorted(maps.Keys(m.importCloneURLs)) {
		out, err := yamledit.SetScalar(next, []string{"clone_urls", canonical}, m.importCloneURLs[canonical])
		if err != nil {
			return userErr("%s cannot take the published policy node's clone_urls block in one edit: write the block in by hand, or set each entry with 'fugaro project clone-url set', then run %s again",
				m.path, selfCommand()+" update")
		}
		next = out
	}
	if !yamledit.Changed(old, next) {
		// The file already holds every entry — an earlier run of this update
		// wrote them and a later stage re-planned — so there is nothing to back
		// up, nothing to write and nothing to say.
		m.lc.CloneURLs = maps.Clone(m.importCloneURLs)
		return nil
	}
	fmt.Fprintf(w, "the published policy node carries the clone_urls block this machine's config file does not; importing it into %s:\n", m.path)
	for _, canonical := range slices.Sorted(maps.Keys(m.importCloneURLs)) {
		fmt.Fprintf(w, "  clone_urls %s: %s\n", canonical, m.importCloneURLs[canonical])
	}
	backup, err := backupConfigFile(m.path, time.Now())
	if err != nil {
		return userErr("backing up %s before importing the published policy node's clone_urls block: %v", m.path, err)
	}
	if err := localcfg.WriteConfigFile(m.path, next); err != nil {
		return userErr("importing the published policy node's clone_urls block into %s: %v", m.path, err)
	}
	m.lc.CloneURLs = maps.Clone(m.importCloneURLs)
	fmt.Fprintf(w, "imported into %s (backup at %s): the file is the block's source from now on, and `%s update` publishes it\n", m.path, backup, selfCommand())
	return nil
}

// formatFloat is a policy number as the yaml file spells it: no exponent, and
// no trailing zeroes ("5", never "5.000000").
func formatFloat(f float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.6f", f), "0"), ".")
}

// admitChainSources writes the project's allow_repos as the admit of every
// single-credential chain source: a credentials service older than the retired
// lists still gates a source by its admit, and the project's admission is what
// now governs it. Pool sources take none (RT2).
func admitChainSources(entries []routing.Entry, allow []string) []routing.Entry {
	out := make([]routing.Entry, len(entries))
	for i, e := range entries {
		e.Chain = slices.Clone(e.Chain)
		for j, s := range e.Chain {
			switch s.Kind {
			case routing.KindAnthropic, routing.KindProvider, routing.KindVertex:
				e.Chain[j].Admit = slices.Clone(allow)
			}
		}
		out[i] = e
	}
	return out
}

// recordPatchedGeneration is recordPublishedGeneration for a patch of the node
// read at etag: a file behind that node stays behind (D854).
func recordPatchedGeneration(ctx context.Context, w io.Writer, db *rtdb.Client, lc *localcfg.Config, path, etag string, payload []byte) error {
	if path == "" {
		return nil
	}
	file, err := localcfg.Load(path)
	if err != nil {
		return err
	}
	if file.PolicyGeneration != "" && file.PolicyGeneration != etag {
		return nil
	}
	return recordPublishedGeneration(ctx, w, db, lc, path, payload, nil)
}
