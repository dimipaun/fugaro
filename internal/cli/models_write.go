package cli

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// This file is the shared half of the three models writes: the selected
// document, the strict read-back of the edited bytes, the refusal a splice
// cannot make, and the read of which repositories pin a model (D780, D789,
// D790). `models add` and `models rm` edit the selected local project config
// and nothing else; `models use` edits a repository's own fugaro.yaml in its
// working tree. All three go through applySettingsEdit, so the diff, the
// confirmation, the coding-agent-session fence, the backup and the atomic
// write are that file's one copy of each (settings plan F4).

// modelsLocalFile is the selected local project config and the file it lives
// in: what `models add` and `models rm` edit. A project selected from a layer
// and with no file of its own has nothing to edit, which is a refusal and not
// an empty edit.
func modelsLocalFile() (localcfg.Selection, *localcfg.Config, error) {
	return settingsLocalFile("models add and models rm")
}

// modelsEditLocal is one edit of the selected local project config, checked and
// written. The bytes are the caller's: it read Old and produced New. This
// helper supplies the two fields of the edit its caller cannot know — the
// selected file's path, and that the document is that file, outside every
// repository, which is the half of the coding-agent fence (SD9) — and leaves
// the classification to the caller, whose Typed and TypedWhy carry D846: the
// widening halves of an edit are the owner's own step, refused in a coding
// agent's session and asked nothing at the owner's terminal (D1552), and the
// tightening ones are neither.
func modelsEditLocal(cmd *cobra.Command, lc *localcfg.Config, sel localcfg.Selection, e settingsEdit) error {
	e.Path, e.Kind = sel.Path, settingsDocLocal
	if yamledit.Changed(e.Old, e.New) {
		after, err := modelsReparseLocal(sel.Path, e.New)
		if err != nil {
			return err
		}
		// The price table is built from the edited bytes, with the builder every
		// pricing surface uses: a claim the catalog refuses, or a model_prices
		// entry the compile cannot express, is refused here rather than written
		// into a file that would refuse every launch (design D5).
		if _, _, err := priceTable(after, budgetNow()); err != nil {
			return userErr("the project config this would write does not price its models: %v", err)
		}
	}
	return applySettingsEdit(cmd, lc, e)
}

// modelsReparseLocal holds the edited bytes against the strict loader the
// command's own read used, and answers the config they decode to.
func modelsReparseLocal(path string, next []byte) (*localcfg.Config, error) {
	after, err := localcfg.Parse(next)
	if err != nil {
		return nil, userErr("%s would not read back after the edit: %v", path, err)
	}
	return after, nil
}

// modelsSpliceRefusal is the refusal yamledit itself makes, in the owner's
// words: the editor will not splice into a flow collection, a mapping that
// carries a merge key or a tab-indented block, and a models write must never
// fall back to a re-marshalled document, which would drop the comments and the
// key order of everything it does not touch (D790). The second result is false
// for an error this package did not produce.
func modelsSpliceRefusal(path string, err error) (error, bool) {
	reason := yamledit.ReasonOf(err)
	if reason == "" {
		return err, false
	}
	return userErr("%s cannot be changed by one edit (%s), and this command keeps every comment and key order it does not touch, so it wrote nothing: write the entry in by hand, or put that block in block style — one item per line — and repeat the command", path, reason), true
}

// modelsRefuseVariant is the refusal a ":" variant gets from every models
// write, in one sentence: the suffix is another price and another routing, and
// no file these commands carry holds one.
func modelsRefuseVariant(id string) error {
	return userErr("%s is a variant (a \":\" suffix is another price and routing): name the plain vendor/model ID, which is what a config carries", config.CodeSpan(id))
}

// modelsRoleBackground is the third key agent.models has. It is a literal and
// not a config.Role: background has no launch role of its own (ModelFor folds
// it into the coder's, and EffectiveBackground is what a background request
// actually reaches), so it is named here as the one key the file writes.
const modelsRoleBackground = "background"

// modelsRoleVision is the fourth key agent.models has, and a literal for the
// background key's reason: no stage is the vision one either (a run's coder
// stages run the slot only where the task names an image their own model cannot
// read, D2000, D2017), so the slot has no config.Role to be spelled with.
const modelsRoleVision = "vision"

// modelsRoleNames are the four keys agent.models has, in the order every
// surface lists them: what `models use` may name (spec §6).
var modelsRoleNames = []string{string(config.RoleCoder), string(config.RoleReviewer), modelsRoleBackground, modelsRoleVision}

// modelsRoleModel is the model a fugaro.yaml pins for one of those keys.
// ModelFor folds background into the coder — reading a file's own
// agent.models.background through it would report a coder pin a second time —
// and answers the coder's model for any role it does not know, so both of the
// keys that are not roles are read directly.
func modelsRoleModel(a config.Agent, role string) string {
	switch role {
	case modelsRoleBackground:
		return a.Models.Background
	case modelsRoleVision:
		return a.VisionModel()
	}
	return a.ModelFor(config.Role(role))
}

// modelsPin is one repository and role whose file names a model.
type modelsPin struct {
	Repo string
	Role string
}

// projectCheckoutConfigs is this project's repositories whose own fugaro.yaml
// this machine can read, as the configs they resolve to — over the project layer
// the last cloud read cached, exactly as a run's own file resolves — and the
// repositories it cannot read: one with no checkout here, one whose file does
// not parse, one whose origin it cannot trust. Reading them out of the map
// rather than the map itself is what keeps every caller's order the repository
// names' own (slices.Sorted(maps.Keys(...))), so two reads of one project cannot
// disagree about the order they name them in.
//
// Three writes ask it about a name a repository's own file selects: `models add`
// and `models rm` about a pinned model, and `project profile rm` about a
// workflow's job_profile. None of the three can be answered from the project's
// config alone, and all three report the second list rather than assuming the
// unreadable repositories select nothing.
func projectCheckoutConfigs(lc *localcfg.Config) (map[string]*config.Config, []string) {
	cfgs, _, unseen := projectCheckoutResolved(lc)
	return cfgs, unseen
}

// projectCheckoutResolved is projectCheckoutConfigs with the resolution each
// config resolved to: the source of every key a layer set (MG2, F49).
func projectCheckoutResolved(lc *localcfg.Config) (map[string]*config.Config, map[string]*config.Resolution, []string) {
	out, resolved, _, _, unseen := readCheckoutConfigs(lc)
	return out, resolved, unseen
}

// projectCheckoutWritten is the same read as projectCheckoutResolved with each
// repository's file as it is written beside it: the routing migration is the one
// caller that has to see a lifted key, because it is the step that moves those
// keys into the project's table, and every resolved config drops them (R21).
// The maps are keyed alike and hold the same repositories — a file this machine
// cannot read is in none of them — and rawAuth is the retired `agent.auth` each
// file writes, which is the one key the migration reads from the raw document
// and not from the resolved config (D3761, F25).
func projectCheckoutWritten(lc *localcfg.Config) (map[string]*config.Config, map[string]*config.Resolution, map[string]*config.Config, map[string]string, []string) {
	return readCheckoutConfigs(lc)
}

// readCheckoutConfigs is the one read behind the two above: each of the
// project's repositories whose own fugaro.yaml this machine can read, resolved
// over the project layer, as the file writes it, the resolution, the retired
// `agent.auth` the file writes, and the repositories it cannot read.
func readCheckoutConfigs(lc *localcfg.Config) (map[string]*config.Config, map[string]*config.Resolution, map[string]*config.Config, map[string]string, []string) {
	checkouts, err := localcfg.LoadCheckouts(os.Getenv)
	if err != nil {
		checkouts = localcfg.EmptyCheckouts()
	}
	remembered := map[string]string{}
	for _, c := range checkouts.ProjectCheckouts(lc.Name) {
		remembered[localcfg.CheckoutIdentity{Provider: c.Provider, Repo: c.Repo}.Key()] = checkoutPath(c)
	}
	layer := modelsLayer(lc.Name)
	out := map[string]*config.Config{}
	resolved := map[string]*config.Resolution{}
	written := map[string]*config.Config{}
	rawAuth := map[string]string{}
	var unseen []string
	for _, name := range slices.Sorted(maps.Keys(lc.Repos)) {
		dir := remembered[checkoutKeyFor(name, remembered)]
		if dir == "" {
			unseen = append(unseen, name)
			continue
		}
		data, err := readFugaroYAML(filepath.Join(dir, "fugaro.yaml"))
		if err != nil {
			unseen = append(unseen, name)
			continue
		}
		// The migration moves the retired keys, so it reads them.
		cfg, res, ps := config.ResolveKeepingRetired(data, layer)
		if len(ps) > 0 {
			unseen = append(unseen, name)
			continue
		}
		out[name] = cfg
		resolved[name] = res
		// The retired `agent.auth` the file writes, read from the document and
		// not from the resolved config: the field goes (D3761, F25), so the
		// migration's old value has to come from the bytes.
		rawAuth[name] = config.RetiredAuthOf(data)
		// The file as it is written, beside the resolved config: the strict
		// decode a resolved config never is. A file this read refuses is one the
		// read above refuses too, so the two maps hold the same repositories.
		if asWritten, ok := config.RepoOf(data); ok {
			written[name] = asWritten
		}
	}
	return out, resolved, written, rawAuth, unseen
}

// modelsModelPinned is the repositories whose fugaro.yaml pins id in one of the
// four roles, and the repositories this machine cannot read. `models add` reads
// the first to decide whether to name `models use` as the way to use the model,
// and `models rm` warns about both.
func modelsModelPinned(lc *localcfg.Config, id string) (pins []modelsPin, unseen []string) {
	cfgs, unseen := projectCheckoutConfigs(lc)
	for _, name := range slices.Sorted(maps.Keys(cfgs)) {
		for _, role := range modelsRoleNames {
			if modelsRoleModel(cfgs[name].Agent, role) == id {
				pins = append(pins, modelsPin{Repo: name, Role: role})
			}
		}
	}
	return pins, unseen
}

// sortedRepoNames is the project's recorded repositories, sorted: the order
// every surface names them in, so two reads of one config cannot disagree.
func sortedRepoNames(lc *localcfg.Config) []string {
	return slices.Sorted(maps.Keys(lc.Repos))
}

// modelsPinsSentence is those pins in words, one clause per repository and
// role, so two surfaces that have to name the same break describe it the same
// way.
func modelsPinsSentence(pins []modelsPin) string {
	parts := make([]string, 0, len(pins))
	for _, p := range pins {
		parts = append(parts, fmt.Sprintf("%s (%s)", p.Repo, p.Role))
	}
	return strings.Join(parts, ", ")
}
