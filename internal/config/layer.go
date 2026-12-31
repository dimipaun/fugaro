package config

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// The project layer (docs/layered-config/spec.md): one object per project
// in the runs bucket, published by fugaro config publish, holding the
// defaults and the workflow templates of every repository of the project.
const (
	// ReposKey is the project layer's object in the runs bucket.
	ReposKey = "fugaro/project-repos.yaml"
	// ReposMaxBytes caps the object, as the shared config is capped.
	ReposMaxBytes = 64 << 10
	// ImplicitWorkflow is the workflow a fugaro.yaml with no workflows:
	// gets from its template.
	ImplicitWorkflow = "default"
	// maxTemplateDescription bounds a template's description.
	maxTemplateDescription = 200
)

// buildsPrefix is where everything a build reads out of the runs bucket
// lives, one directory per writer: the per-repository copies
// (ReposCopyKey) and the catalog's Dockerfiles (CatalogDockerfileKey). The
// build and check accounts hold their grants conditioned on it, so a key
// outside it is one they cannot read.
const buildsPrefix = "builds/"

// ReposCopyKey is the per-repository copy of the project layer, under the
// build account's own prefix, which the daily image check and Cloud Build
// read (decision L4).
func ReposCopyKey(slug string) string { return buildsPrefix + slug + "/project-repos.yaml" }

// ReposAnchor is what a project layer must name: the project and GCP
// project of the repository (or local config) it is read for. An empty
// field is not checked.
type ReposAnchor struct{ Project, GCPProject string }

// ProjectRepos is a parsed, validated project layer.
type ProjectRepos struct {
	Version         int                 `yaml:"version"`
	Project         string              `yaml:"project"`
	GCPProject      string              `yaml:"gcp_project"`
	Defaults        LayerDefaults       `yaml:"defaults"`
	Templates       map[string]Template `yaml:"templates"`
	DefaultTemplate string              `yaml:"default_template"`

	// ClaudeModels are the Claude model IDs a project layer adds to the
	// owner's routes: provider name -> explicit "anthropic/<id>" entries
	// (config.ApplyClaudeClaims). A top-level key on purpose: it is a
	// route entry, not a fugaro.yaml key, so a repository cannot write it
	// (Resolve merges only defaults: into the repository's tree, with
	// KnownFields).
	ClaudeModels map[string][]string `yaml:"claude_models"`

	// Governance is the project's governance: block (docs/task-governance).
	// A top-level key on purpose, like ClaudeModels and for a sharper reason:
	// the defaults: overlay is replace-not-tighten (resolve.go), so a
	// governance: under defaults: would let a repository's own block replace
	// the project's value with a looser one instead of tightening it. Read
	// here, the two meet only in the merge (internal/policy), which only ever
	// takes the tighter — which is the whole of "the project layer sets them,
	// a repository may only tighten" (D331). It is the one layer that may
	// loosen Fugaro's own defaults (policy.Governance.WithDefaults).
	Governance *Governance `yaml:"governance"`

	// AB is the project's model A/B block (docs/model-ab-testing, D550). A
	// top-level key on purpose, like Governance and for the same reason: the
	// defaults: overlay is replace-not-tighten (resolve.go), so an ab: under
	// defaults: would let a repository's own block replace the owner's
	// choices instead of only tightening them. Read here, the two meet only
	// in the merge (internal/policy), which takes the lower rate and nothing
	// else of the block from the repository: a repository may only opt out
	// (D556).
	AB *AB `yaml:"ab"`

	// Jobs is the project's jobs: block (R13): the installation's two
	// scheduled jobs and whether each is stopped. A top-level key on purpose,
	// like Governance and AB and for the same reason: the defaults: overlay is
	// replace-not-tighten (resolve.go), so a jobs: under defaults: could be
	// replaced by a repository's own value. A repository's fugaro.yaml has no
	// such key at all, and its decoding refuses unknown fields, so the two
	// never meet: the only value in play is the operator's, and paused: false
	// — the loosening direction — is theirs alone, which is what a schedule
	// the project runs should be.
	Jobs *Jobs `yaml:"jobs"`

	// Security is the project's security: block (docs/security-classification,
	// D1501): the rows every repository of the project treats as
	// security-sensitive, and the layer's own always_level_3. A top-level key
	// on purpose, like Governance and AB and for their reason: the defaults:
	// overlay is replace-not-tighten (resolve.go), so a security: under
	// defaults: would let a repository's own block replace the project's rows,
	// and a repository dropping a row the project wrote is the one direction
	// D1506 forbids. Read here, the layer's rows and the repository's meet only
	// in the union, which keeps the project's first.
	Security *LayerSecurity `yaml:"security"`

	// Preflight is the project's commands that must pass before a run's first
	// agent stage (docs/preflight/spec.md). A top-level key on purpose: under
	// defaults: a repository's list would replace it, and a repository may only
	// add (Config.Preflight).
	Preflight []string `yaml:"preflight"`

	// Env is the project's plain settings, by variable name: every workflow of
	// every repository gets them (Workflow.Env). A top-level key on purpose:
	// under defaults: a repository's own value would replace it.
	Env map[string]string `yaml:"env"`

	// HadModelGrades: the text wrote defaults.model_grades, which the parse
	// dropped; callers name it so the file gets updated.
	HadModelGrades bool `yaml:"-"`

	// Raw is the exact text, SHA256 its hex sha256.
	Raw    []byte `yaml:"-"`
	SHA256 string `yaml:"-"`
	// tree is the text as Resolve merges it (nodeTree).
	tree map[string]any
	// ignored is each key the layer wrote and the read dropped (D4643,
	// D5097); Resolve names them beside a repository's own.
	ignored []IgnoredKeyNote
}

// Applies reports whether l is the layer in force for a fugaro.yaml that
// names project as its project: and gcpProject as its gcp_project: — the
// two keys read leniently out of the file (ProjectOf, GCPProjectOf), which
// are the same two a ReposAnchor is built from. Nothing but a file that
// names both of the layer's own applies: a file that writes neither, or
// one of them, keeps the layer's rows out of what a run resolves
// (docs/layered-config/spec.md §8).
//
// It is the one spelling of the rule, so that no reader can report a
// layer's rows in force on a file a run would resolve without them: the
// runner's ResolveConfig decides its Applied with it, and the two CLI
// readers that hold a repository's bytes and a cached layer read by
// project name (internal/cli's security paths and its security check)
// ask it before they resolve the file over that layer.
func (l *ProjectRepos) Applies(project, gcpProject string) bool {
	return l != nil && project == l.Project && gcpProject == l.GCPProject
}

// Jobs is the project layer's jobs: block (R13): the installation's two
// scheduled jobs, and whether each is stopped. Every field is a pointer
// because each job has its own default — the reports job pauses where the
// layer says nothing, the catalog check runs (D3444) — and the zero value of a
// bool says the opposite of one of them. Which default belongs to which job is
// jobPaused's, in one place, because "the layer wrote nothing" and "the layer
// wrote false" are one bool apart.
type Jobs struct {
	// Reports is the reports job: the project's one writer of reports/ in the
	// runs bucket (R12's module, R11's code). Fugaro before 0.22.0 refuses
	// the key (jobsSince in internal/cli, the constant its gates judge the
	// job image against).
	Reports *JobState `yaml:"reports"`
	// CatalogCheck is the project's catalog check job, scheduled since 0.18.0
	// (D1148), and running where the layer says nothing (D3444). It is the job
	// whose own operator note offered a `gcloud scheduler jobs resume` that did
	// not stick: paused was a Terraform variable with no field in
	// CatalogCheckSpec for a run to set it from, so the next fugaro update
	// applied the module's true again.
	CatalogCheck *JobState `yaml:"catalog_check"`
}

// JobState is one scheduled job's own settings.
type JobState struct {
	// Paused stops the job's Cloud Scheduler job. Which value silence means is
	// each job's own (jobPaused): a project that runs the reports job deploys
	// its schedule stopped, and one that publishes a catalog deploys the
	// catalog check running, so the nightly rebuild needs no operator edit
	// (D3444). Stopping a schedule or starting one is the operator's own edit
	// of the layer file either way: `fugaro settings set` refuses both keys
	// (the generic path writes its allowlist and nothing else), so the file is
	// written by hand and `fugaro update` is what publishes it and applies it.
	Paused *bool `yaml:"paused"`
}

// LayerSecurity is the project layer's security: block (docs/security-
// classification, D1501): the rows every repository of the project treats as
// security-sensitive, and the switch that puts every run of the project at
// level 3. Fugaro before 0.22.0 refuses the key, in every repository of the
// project: the layer is decoded strictly by every release, so an older job
// image dies at bootstrap on the key alone.
//
// The rows are sensitivity.Pattern, the type the repository's own security:
// block carries (config.Security): a row is written, validated and read the
// same way in either layer, so a project's row moves to a repository's file
// unchanged and neither layer has a rule the other lacks (D1500, D1502). They
// are judged by validateSecurity, the one function both blocks go through.
//
// AlwaysLevel3 is the block's one member a repository may not write: a
// repository's security: block is the rows and nothing else, so a file that
// writes it is refused by the decoder and by the published schema. That is
// deliberate. "Everything this repository touches is security-sensitive" is a
// whole-repository statement about a shared project, and it is the statement
// D1503 refuses to let a `**` pattern hide inside a glob — a repository that
// could write it would be answering a project's control from below.
type LayerSecurity struct {
	// Patterns are the project's rows: a name, a doublestar glob relative to
	// the repository root, and the category the paths it matches are labelled
	// with. Each row is validated by sensitivity.Pattern.Validate, at load and
	// at its own index (D1502, F21): a glob the matcher cannot read or a
	// category outside the seven-value vocabulary is a configuration error
	// rather than a rule that silently never fires.
	Patterns []sensitivity.Pattern `yaml:"patterns"`
	// AlwaysLevel3 puts every run of the project at level 3, whatever paths it
	// changed (D1517). It only ever turns the level on: false and an absent
	// key are the same statement, and there is no value that asks for less.
	AlwaysLevel3 bool `yaml:"always_level_3"`
}

// ReportsPaused is the reports job's own state: the value the layer wrote, and
// true (paused) wherever it wrote none — no jobs: block, no reports: block, no
// paused: key, and no layer at all. It is nil-safe in both hops, so a caller
// holding no layer file reads the default.
func (l *ProjectRepos) ReportsPaused() bool {
	return jobPaused(l, true, func(j *Jobs) *JobState { return j.Reports })
}

// CatalogCheckPaused is the catalog check job's own state: the value the layer
// wrote, and false (running) wherever it wrote none (D3444), so a project that
// publishes a catalog gets its nightly rebuild with nothing written about it.
// An operator who wants it off writes jobs.catalog_check.paused: true, which
// this reads like every other value the layer states.
func (l *ProjectRepos) CatalogCheckPaused() bool {
	return jobPaused(l, false, func(j *Jobs) *JobState { return j.CatalogCheck })
}

// jobPaused reads one job's paused out of a layer that may be absent at any of
// the three hops, taking the job's own default where the layer is silent: the
// default is a fact of one place rather than of each caller, because "the layer
// wrote nothing" and "the layer wrote false" are one bool apart and which of
// them a job takes is a decision about that job (D3444).
func jobPaused(l *ProjectRepos, def bool, job func(*Jobs) *JobState) bool {
	if l == nil || l.Jobs == nil {
		return def
	}
	st := job(l.Jobs)
	if st == nil || st.Paused == nil {
		return def
	}
	return *st.Paused
}

// LayerDefaults are the project-wide values of the repository keys the
// project layer may set (scope project). Rigor is the third since 0.11.0:
// default is the mode a repository that writes none takes, and areas are
// rules that stay in effect beside the repository's own (D20c).
type LayerDefaults struct {
	Git      LayerGit      `yaml:"git"`
	Agent    LayerAgent    `yaml:"agent"`
	Rigor    LayerRigor    `yaml:"rigor"`
	Planning LayerPlanning `yaml:"planning"`
}

// LayerPlanning is defaults.planning (docs/contract-first-decoupling, D1813):
// the same key a repository's own planning: block carries, because either
// layer may set it.
type LayerPlanning struct {
	Decoupling *bool `yaml:"decoupling"`
}

// SetsPlanning reports whether the layer's text writes defaults.planning, at
// any value: a runner before planningSince decodes the layer with KnownFields,
// so the key alone is what it refuses, and LayerPlanning's zero value cannot
// tell an absent block from one written with decoupling: true — and the skew
// gate judges both files by the key, not by the value.
func (l *ProjectRepos) SetsPlanning() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	_, ok := d["planning"]
	return ok
}

// SetsRigor reports whether the layer's text writes defaults.rigor, at any
// value: a runner before 0.11.0 decodes the layer with KnownFields, so the key
// alone is what it refuses, and LayerRigor's zero value cannot tell an empty
// block from none.
func (l *ProjectRepos) SetsRigor() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	_, ok := d["rigor"]
	return ok
}

// SetsRigorLevel reports whether the layer's text writes the `level:` key of
// one of its defaults.rigor.areas rules, at any value. It is SetsRigor's
// question one key deeper, read from the tree for that method's reason and one
// of its own: rigor.Area.UnmarshalYAML folds `level:` and the `mode:` every
// release reads into the rule's level, so the parsed rules cannot say which
// spelling the layer wrote, while a runner older than rigorSpellingSince
// refuses `level:` as a field it does not know in a layer it decodes with
// KnownFields — and this key reaches every repository of the project at once,
// because the layer is.
//
// The scalar shorthand has no half here: LayerRigor is a plain struct with no
// unmarshaler, so `defaults.rigor: critical` is a value no release reads, and
// the shorthand is the repository's own file's alone (config.Rigor).
func (l *ProjectRepos) SetsRigorLevel() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	return rigorAreaLevelWritten(d["rigor"])
}

// SetsRigorMembers reports whether the layer's text writes what LD4 adds to
// its rigor block: a `members:` key of one of its defaults.rigor.areas rules,
// or a key of the per-repository `defaults.rigor.repos` map beside them, at any
// value. It is SetsRigorLevel's question asked of the two keys that ship with
// the same release, and it is read from the tree for that method's reason:
// rigor.Area.UnmarshalYAML folds `members` into the parsed rule, so the parsed
// areas cannot say whether the key was written, while a runner older than
// rigorMembersSince (internal/cli, the constant its gates judge the job image
// against) refuses it as a field it does not know, in a layer it decodes with
// KnownFields — and both keys reach every repository of the project at once,
// because the layer is.
//
// The map's empty spelling counts, as it does for SetsJobs: `repos: {}` is a
// line an older runner's decoder refuses exactly as a populated one, and the
// parsed map cannot tell the two apart. An area's empty members list does not
// reach this question: an area that names no member is refused at load
// (Area.ValidateProject), so a layer a gate ever sees writes members with a
// repository in it or writes no members at all.
func (l *ProjectRepos) SetsRigorMembers() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	return rigorMembersWritten(d["rigor"])
}

// SetsLevelsNoneModel reports whether the layer's text names a review level's
// model with the literal none (NoneModel), the level's own switch written the
// other way. It reads the tree and not the parsed defaults.agent.levels, which
// the decode and validate fold the literal out of, for the reason SetsRigor
// reads its own: the question is what the text says, and the gate needs it
// because a runner older than noneModelSince reads the literal as a model ID
// rather than skipping the level.
func (l *ProjectRepos) SetsLevelsNoneModel() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	return levelsNoneModel(d["agent"])
}

// SetsVision reports whether the layer's text writes
// defaults.agent.models.vision, at any value: a runner older than visionSince
// (internal/cli) decodes the layer with KnownFields, so the key alone is what
// it refuses, and LayerAgent's own value cannot tell a blank pin from none. It
// reads the tree and not the parsed defaults for SetsRigor's reason, and it
// answers true for the key written as a null leaf, which SetsDefault would
// not: an older decoder refuses `models: { vision: }` exactly as it refuses a
// model ID.
func (l *ProjectRepos) SetsVision() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	return visionKey(d["agent"])
}

// SetsMergeJudgeCraft reports whether the layer's text writes
// defaults.agent.crafts.merge-judge, at any value: a runner that decodes the layer with KnownFields refuses the key alone,
// and the block's own value cannot tell an empty one from none. It reads the tree and not the parsed defaults for SetsVision's
// reason: an older decoder refuses `merge-judge: {}` exactly as it refuses a
// block naming a model and an access, and the parsed block would answer for
// neither.
//
// It is the layer's half of the key's gate and the one that reaches further: a
// layer carrying the key is a layer every repository of the project whose job
// image predates the release fails at bootstrap on, which is why the gate
// reads it whether or not the repository's own file writes the craft.
func (l *ProjectRepos) SetsMergeJudgeCraft() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	return mergeJudgeCraftKey(d["agent"])
}

// SetsABRepos reports whether the layer's text writes ab.repos, at any value
// (D3297): a runner or CLI before L8 decodes the layer with KnownFields and
// refuses the member whatever it says, and an empty map's zero value cannot
// tell an empty block from none, so the key being written is what the launch's
// abReposSince gate (internal/cli/recipes_skew.go) judges the job image
// against. The key sits in the top-level ab: block beside the rest of the
// block, and the tree is read for that reason.
func (l *ProjectRepos) SetsABRepos() bool {
	if l == nil {
		return false
	}
	a, _ := l.tree["ab"].(map[string]any)
	_, ok := a["repos"]
	return ok
}

// SetsGovernance reports whether the layer's text writes governance:, at any
// value: a runner before governanceSince decodes the layer with KnownFields,
// so the key alone is what it refuses, and Governance's zero value cannot
// tell an empty block from none. The key is top-level, not under defaults:
// (TestProjectLayerGovernanceIsTopLevel), so the tree is read at the root.
func (l *ProjectRepos) SetsGovernance() bool {
	if l == nil {
		return false
	}
	_, ok := l.tree["governance"]
	return ok
}

// SetsJobs reports whether the layer's text writes jobs:, at any value: a
// runner before jobsSince (internal/cli) decodes the layer with KnownFields, so
// the key alone is what it refuses, and Jobs' zero value cannot tell an empty
// block from none. It is what the gates judge the job images against. The key is
// top-level, not under defaults: (TestProjectLayerJobsIsTopLevel), like
// governance: and for the same reason: the block is a policy the project sets
// for every one of its repositories rather than a default a branch may replace.
func (l *ProjectRepos) SetsJobs() bool {
	if l == nil {
		return false
	}
	_, ok := l.tree["jobs"]
	return ok
}

// SetsSecurity reports whether the layer's text writes security:, at any
// value: a runner before securitySince (internal/cli) decodes the layer with
// KnownFields, so the key alone is what it refuses, and Security's zero value
// cannot tell an empty block from none. It is what the gates judge the job
// images against. The key is top-level, not under defaults:
// (TestProjectLayerSecurityIsInTheTopKeyAllowList), like jobs: and for the same
// reason: the block is a policy the project sets for every one of its
// repositories rather than a default a branch may replace (D1501).
func (l *ProjectRepos) SetsSecurity() bool {
	if l == nil {
		return false
	}
	_, ok := l.tree["security"]
	return ok
}

// SetsStopFraction reports whether the layer's text writes
// defaults.agent.review_stop_fraction, at any value: a runner before
// stopFractionSince (internal/cli) decodes the layer with KnownFields, so the
// key alone is what it refuses, and SetsDefault cannot answer it — a layer that
// writes the key as null writes it and asks for nothing, which is the one case
// a resolved-value test would read as no key at all (SetsSecurity's own case:
// "an explicit null, which decodes to no block at all, is refused exactly like
// a full one"). It is what the gates judge the job images against, beside the
// repository's half (setsStopFraction), and it is the layer's because that
// refusal reaches every repository of the project.
func (l *ProjectRepos) SetsStopFraction() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	a, _ := d["agent"].(map[string]any)
	_, ok := a["review_stop_fraction"]
	return ok
}

// SetsWorkspaceBeat reports whether the layer's text writes
// defaults.agent.workspace_beat, at any value: the layer's half of the
// keep-warm beat's switch, judged as the key being written for
// SetsStopFraction's reason — a runner before workspaceBeatSince
// (internal/cli) decodes the layer with KnownFields and refuses the key
// whatever it says, and a layer writing it `true`, the default, is the same
// line to that decoder as one writing `false`. It is what the gates judge the
// job images against, beside the repository's half (setsWorkspaceBeat), and it
// is the layer's because that refusal reaches every repository of the project.
func (l *ProjectRepos) SetsWorkspaceBeat() bool {
	if l == nil {
		return false
	}
	d, _ := l.tree["defaults"].(map[string]any)
	a, _ := d["agent"].(map[string]any)
	_, ok := a["workspace_beat"]
	return ok
}

// SetsDefault reports whether the layer's text writes a fugaro.yaml key under
// defaults:, at any value — its own, or the nearest ancestor the text writes,
// because a list is one key (Resolution.Sources' own rule: rigor.areas is set
// by its list, not by each rule's mode).
//
// The text answers it, not LayerDefaults: the decoded fields cannot tell an
// unset key from one written with the type's zero value — agent.review_rounds:
// 0 and agent.model: "" decode to the same fields as keys the layer never
// wrote — so a reader that took the zero for a value would print a 0 or a
// blank for a key the layer does not set.
func (l *ProjectRepos) SetsDefault(key string) bool {
	if l == nil {
		return false
	}
	cur, ok := l.tree["defaults"]
	if !ok || cur == nil {
		return false
	}
	for _, part := range strings.Split(key, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			// The text writes a leaf here and the path goes on, so the answer
			// is whether a list sits at it: a list is one key, and a scalar has
			// no keys under it.
			return listUnderLeaf(cur)
		}
		next, ok := m[part]
		if !ok || next == nil {
			return false
		}
		cur = next
	}
	return true
}

// listUnderLeaf answers the walk's leaf case: the path reached a value that is
// not a mapping and goes on past it, which only a list survives — a list is one
// key, so `defaults.rigor.areas.name` is set by the list `areas` writes
// (Resolution.Sources' own rule), where a scalar has no keys under it at all.
//
// The value is a *yaml.Node and not a decoded Go value, because that is what
// nodeTree keeps every non-mapping as — a copy of the node, so marshalling
// writes back the text and tag it was written with. A null is nil there and
// never reaches this, so the kind is what tells a list from a scalar.
func listUnderLeaf(v any) bool {
	n, ok := v.(*yaml.Node)
	return ok && n.Kind != yaml.ScalarNode
}

// LayerRigor is defaults.rigor: default and areas are the two keys the
// repository's own rigor: block carries, because either layer may set either
// of them (docs/repo-settings.md §5), and repos is the project layer's alone:
// the level one repository of the project runs at, which only a layer that
// speaks for more than one repository can state.
type LayerRigor struct {
	Default rigor.Rigor            `yaml:"default"`
	Areas   []rigor.Area           `yaml:"areas"`
	Repos   map[string]rigor.Rigor `yaml:"repos"`
}

// RigorRepoNamesOf are the repository names l's rigor block states, sorted and
// without repeats: every member of every area and every key of the per-repo
// map (LD4). It is what a reader that judges those names against something
// outside the layer needs — `fugaro doctor` asks the published allow_repos
// whether it admits them — and nothing about the names' shape is checked here:
// the layer's own validation refuses a name that is not owner/name, and
// whether the name is a repository of the project is the policy's answer, not
// a file's.
func RigorRepoNamesOf(l *ProjectRepos) []string {
	if l == nil {
		return nil
	}
	r := l.Defaults.Rigor
	seen := make(map[string]bool, len(r.Repos))
	for name := range r.Repos {
		seen[name] = true
	}
	for _, a := range r.Areas {
		for _, m := range a.Members {
			seen[m.Repo] = true
		}
	}
	if len(seen) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(seen))
}

// LayerGit is defaults.git.
type LayerGit struct {
	Provider string  `yaml:"provider"`
	PR       LayerPR `yaml:"pr"`
}

// LayerPR is defaults.git.pr.
type LayerPR struct {
	Labels      []string `yaml:"labels"`
	EarlyDraft  *bool    `yaml:"early_draft"`
	Checkpoints *bool    `yaml:"checkpoints"`
	// See PRSettings: a repository's own value replaces either.
	TitlePattern        string `yaml:"title_pattern,omitempty"`
	TitleFallbackPrefix string `yaml:"title_fallback_prefix,omitempty"`
}

// LayerAgent is defaults.agent.
type LayerAgent struct {
	Model           string     `yaml:"model"`
	Models          ModelRoles `yaml:"models"`
	ReviewRounds    int        `yaml:"review_rounds"`
	MaxBudgetUSD    float64    `yaml:"max_budget_usd"`
	FirstLineReview string     `yaml:"first_line_review"`
	FirstLineRounds int        `yaml:"first_line_rounds"`
	// WorkspaceBeat is the project's answer to whether a run keeps its
	// workspace's credentials service warm (R10, D2985); a repository's own
	// value replaces it. Unset means on (config.Agent.WorkspaceBeatOn).
	// Fugaro before 0.27.0 refuses the key (strict decoder), in every
	// repository of the project, which is what the launch's own gate judges
	// the job image on (internal/cli's workspaceBeatSince).
	WorkspaceBeat *bool `yaml:"workspace_beat"`
	// Levels is the project-wide per-level review block (L1.3, D722): the
	// same config.ReviewLevels a repository's agent.levels and a task's
	// review_levels carry. The merge is per key (resolve.go's overlay), so
	// the project's l1 survives a repository that pins l2, and neither is
	// replaced whole by the other.
	Levels ReviewLevels `yaml:"levels"`
	// AdversarialRounds is the project's review level 3 round count; a
	// repository's own value replaces it.
	AdversarialRounds int `yaml:"adversarial_rounds"`
	// ReviewStopFraction is the project's share of the run's time budget after
	// which the review loop starts no further round (config.Agent.
	// ReviewStopFraction, the owner's ruling of 2026-11-08); a repository's own
	// value replaces it. The project layer is where a share that suits every
	// repository of a project belongs, since it is the layer that knows the
	// workflows' timeouts. Fugaro before 0.22.0 refuses the key (strict
	// decoder), in every repository of the project, which is what the launch's
	// own gate judges the job image on (internal/cli's stopFractionSince).
	ReviewStopFraction float64 `yaml:"review_stop_fraction"`
	Recipe             string  `yaml:"recipe"`
	// Crafts sets each craft's model and access for every repository of the
	// project (docs/model-crafts/spec.md §3). Only a craft's model may be set
	// here: an access names a credential or a pool, and this layer file is
	// writable by anyone who can write the runs bucket — the reason
	// config.Scopes refuses it here, the same one agent.oauth_token carries —
	// a launcher who could write the file otherwise choosing the credential a
	// run goes out on. A craft's access is set in the local config and the
	// policy node, both written by the owner alone.
	Crafts Crafts `yaml:"crafts"`
}

// Template is a named workflow template (scope template).
type Template struct {
	Description string       `yaml:"description"`
	Base        string       `yaml:"base"`
	Image       Image        `yaml:"image"`
	Commands    Commands     `yaml:"commands"`
	Cache       []CacheEntry `yaml:"cache"`
	Resources   Resources    `yaml:"resources"`
	Timeouts    Timeouts     `yaml:"timeouts"`
	Rebuild     Rebuild      `yaml:"rebuild"`
	// Secrets is workflows.*.secrets through this template (scope
	// InTemplate|InRepo): the names a shared workflow needs, mapped to the
	// variables the job exports them as. The layer only declares the name;
	// the value stays in the owner's Secret Manager entries, and the
	// workflow_secrets rule decides which repository may fetch it. A
	// repository's own file replaces the list whole, as every list does.
	Secrets []Secret `yaml:"secrets"`
	// Publications is workflows.*.publications through this template.
	Publications []Publication `yaml:"publications"`
	// Inputs is workflows.*.inputs through this template (scope
	// InTemplate|InRepo): the caps a launcher may attach to a run of the
	// workflows that start from it.
	Inputs Inputs `yaml:"inputs"`
	// Checkout is workflows.*.checkout's value through this template. The key
	// retires (D3440): it still loads and validation still judges it, but the
	// runner fetches a usable bake or clones, so ParseProjectRepos drops it
	// from the tree Resolve merges and it decides nothing downstream.
	Checkout string `yaml:"checkout,omitempty"`
	// Env is this template's plain settings, over the project's name by name.
	Env map[string]string `yaml:"env"`
}

// HasExecutable reports whether the template sets a key that runs as shell
// (ExecutableKeys), or a plain env: value, which decides what a command loads
// and where it sends a password. Image.SkipBuildScripts is deliberately not one of
// these: true is the safe setting (it skips third-party install/build
// scripts), so a template whose only setting is skip_build_scripts: true
// must not count as executable on its own; only a change to the value
// (true -> false, or a true removed) is gated, through the direct
// executableChanges key comparison in internal/cli/config_publish.go, not
// through this method.
func (p Template) HasExecutable() bool {
	if slices.ContainsFunc(p.Cache, func(c CacheEntry) bool { return c.Warm != "" }) {
		return true
	}
	return len(p.Env) > 0 || len(p.Publications) > 0 || p.Commands.Build != "" || p.Commands.Test != "" || p.Commands.Lint != "" || p.Commands.Fix != "" ||
		p.Commands.Render != "" || p.Commands.Probe != "" ||
		p.Commands.RerunFailed != nil || len(p.Image.Apt) > 0 || len(p.Image.Setup) > 0 || len(p.Image.Tools) > 0
}

// LayerSum is the hex sha256 of a project layer's text.
func LayerSum(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

var layerTopKeys = []string{"version", "project", "gcp_project", "defaults", "templates", "default_template", "claude_models", "governance", "ab", "jobs", "security", "preflight", "env"}

// CodeUnknownKey is the Code of a layer key this release does not read: a
// mistake, or a newer release's.
const CodeUnknownKey = "unknown_key"

// layerReserved are keys a later release defines; this one refuses them
// with a message saying so.
var layerReserved = map[string]string{
	"environments": "the image catalog (named environments) arrives with the single base image (docs/layered-config/spec.md, Phase 2); this release refuses it",
	"extends":      "templates do not extend each other in this release",
}

// tokenRE is pluginwire.TokenRE: a match in the layer is refused, key or value.
var tokenRE = pluginwire.TokenRE

// showKey is a key of the layer as an error may print it: a credential in
// it redacted, control and formatting characters escaped.
func showKey(k string) string {
	return pluginwire.Printable(tokenRE.ReplaceAllString(k, "<credential>"))
}

// badRune reports a character no project layer value holds: a control
// character other than tab and newline, an invisible formatting (bidi)
// character, a line or paragraph separator or invalid UTF-8.
func badRune(r rune) bool {
	return (unicode.IsControl(r) && r != '\t' && r != '\n') || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' || r == utf8.RuneError
}

// badKeyRune is badRune for keys, which hold no tab or newline either.
func badKeyRune(r rune) bool { return r == '\t' || r == '\n' || badRune(r) }

// ParseProjectRepos parses and validates a project layer. Anyone holding
// objectAdmin on the runs bucket can write it, so, like the shared config,
// it refuses (never repairs) anything off: over ReposMaxBytes, more than
// one document, anchors, aliases, merge keys, tags, repeated keys, unknown
// or reserved keys, a key outside its scope, a credential-shaped value, a
// project or GCP project other than a's, and invalid values.
func ParseProjectRepos(data []byte, a ReposAnchor) (*ProjectRepos, []Problem) {
	if len(data) > ReposMaxBytes {
		return nil, []Problem{{Message: fmt.Sprintf("is over the %d KiB limit", ReposMaxBytes>>10)}}
	}
	if ReadsOldNames() {
		renamed, err := RenameReposKeys(data)
		if old := new(OldNameError); errors.As(err, &old) && old.Both {
			return nil, []Problem{{Message: err.Error()}}
		}
		// Any other form it cannot rename is one the checks below refuse.
		data = renamed
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, []Problem{{Message: "is empty"}}
		}
		return nil, safeProblems(err)
	}
	var more yaml.Node
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return nil, []Problem{{Message: "holds more than one YAML document"}}
	}
	if len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, []Problem{{Message: "is not a YAML mapping"}}
	}
	if p := layerShape(doc.Content[0]); p != nil {
		return nil, []Problem{*p}
	}
	// layerShape refused anchors, tags and keys other than strings, so the
	// tree is the text, node for node.
	tree, ps0 := docTree(&doc)
	if len(ps0) > 0 {
		return nil, ps0
	}
	// The retired grades fold away before the scope check and the strict
	// decode (D4577); fugaro update has already turned them into engines.
	decoded, hadGrades := data, false
	var retired []string
	if d, ok := tree["defaults"].(map[string]any); ok {
		if _, had := d["model_grades"]; had {
			delete(d, "model_grades")
			hadGrades, retired = true, append(retired, "model_grades")
			var err error
			if decoded, _, err = dropRetiredGradesBytes(data, "defaults", "model_grades"); err != nil {
				return nil, retiredGradesProblem("defaults.model_grades", err)
			}
		}
	}
	// A craft's effort, output limit and model list are the local config's alone: dropped
	// from the tree before the scope check, never refused.
	var ignored []IgnoredKeyNote
	if d, ok := tree["defaults"].(map[string]any); ok {
		ignored = dropCraftKeys(d, "defaults.")
		// An engine's one home is the local config (D5090): the two blocks an
		// earlier release wrote here are cut whole, whatever they hold, so no
		// catalog rule can refuse the file for them (D5097).
		var cut []string
		for _, key := range []string{"engines", "engine"} {
			if _, had := d[key]; !had {
				continue
			}
			delete(d, key)
			cut, retired = append(cut, key), append(retired, key)
			ignored = append(ignored, IgnoredKeyNote{Path: "defaults." + key, Why: "defaults." + key + " is ignored: " + retiredEngineFix[key]})
		}
		if len(cut) > 0 {
			// A cut that fails leaves the bytes as they were, and the strict
			// decode then refuses the file for the block.
			decoded, _ = cutLayerDefaultsKeys(decoded, cut...)
		}
	}
	var ps []Problem
	for _, k := range sortedKeys(tree) {
		if msg, ok := layerReserved[k]; ok {
			ps = append(ps, Problem{Path: k, Message: msg, Code: CodeUnknownKey})
		} else if now, ok := renamedLayerKeys[k]; ok {
			ps = append(ps, Problem{Path: k, Message: "is now " + now + ": run fugaro update", Code: CodeRenamedKey})
		} else if !slices.Contains(layerTopKeys, k) {
			ps = append(ps, Problem{Path: showKey(k), Message: "is not a project layer key (" + strings.Join(layerTopKeys, ", ") + ")", Code: CodeUnknownKey})
		}
	}
	if d, ok := tree["defaults"].(map[string]any); ok {
		// A craft's skill list is judged before the scope check (R2): the two
		// crafts that make one narrow call have no scope row, so their lists are
		// refused in R2's words and cut from the tree, and the scope check below
		// reports neither of them as a key the layer does not know.
		ps = append(ps, layerCraftSkillProblems(d)...)
		ps = append(ps, scopeProblems("defaults", "", d, InProject)...)
	}
	if prs, ok := tree["templates"].(map[string]any); ok {
		for _, name := range sortedKeys(prs) {
			// A null template (templates: {name:}) would decode as a valid
			// empty Template, usable as default_template, with no scope
			// check ever run on it; Resolve's own tree has no such template
			// (null, not a mapping), so it would then refuse to find a
			// template ParseProjectRepos just accepted. Fail closed instead.
			if prs[name] == nil {
				ps = append(ps, Problem{Path: "templates." + showKey(name), Message: "must be a mapping of template keys, not null"})
				continue
			}
			if p, ok := prs[name].(map[string]any); ok {
				q := maps1(p)
				delete(q, "description")
				ps = append(ps, scopeProblems("templates."+showKey(name), "workflows.*", q, InTemplate)...)
			}
		}
	}
	ps = append(ps, valueProblems("", doc.Content[0])...)
	// The decoder drops a null list item, which would drop a check in silence.
	// The decoder's own refusal of a non-list names no key.
	if items := mappingValue(doc.Content[0], "preflight"); items != nil && items.ShortTag() != "!!null" {
		if items.Kind != yaml.SequenceNode {
			ps = append(ps, Problem{Path: "preflight", Message: "must be a list of commands"})
			items = &yaml.Node{}
		}
		for i, v := range items.Content {
			if v.ShortTag() == "!!null" {
				ps = append(ps, Problem{Path: fmt.Sprintf("preflight[%d]", i), Message: "must be a non-empty command"})
			}
		}
	}
	ps = append(ps, plainEnvShapeProblems("env", mappingValue(doc.Content[0], "env"))...)
	if prs := mappingValue(doc.Content[0], "templates"); prs != nil && prs.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(prs.Content); i += 2 {
			ps = append(ps, plainEnvShapeProblems("templates."+showKey(prs.Content[i].Value)+".env", mappingValue(prs.Content[i+1], "env"))...)
		}
	}
	if len(ps) > 0 {
		return nil, ps
	}
	// R3's rule is the layer's own, judged on its tree before the decode (F9):
	// a version-2 layer refuses a string in a template's six command keys and a
	// version-1 layer refuses a list there. An unsupported version is left to
	// validateLayer, which refuses it once.
	if v, ok := VersionOf(data); ok && layerVersionSupported(v) {
		if ps := layerCommandShapeProblems(doc.Content[0], v); len(ps) > 0 {
			return nil, ps
		}
	}
	var l ProjectRepos
	strict := yaml.NewDecoder(bytes.NewReader(decoded))
	strict.KnownFields(true)
	if err := strict.Decode(&l); err != nil {
		return nil, strictProblems(data, decoded, retired, err)
	}
	// Before validation: a dropped key is never judged (D4634).
	l.HadModelGrades = hadGrades
	clearLocalCraftKeys(&l.Defaults)
	if ps := validateLayer(&l, a); len(ps) > 0 {
		return nil, ps
	}
	if ps := rawTextProblems(data); len(ps) > 0 {
		return nil, ps
	}
	// A template's checkout retires with the repository's (D3440), every kind
	// of it (IM1, F9): the key decides nothing, so all three are dropped
	// from the tree Resolve merges (Templates still carries the key, so the
	// layer decodes what a person wrote), and it names no note, the layer
	// being the project's own document.
	if prs, ok := tree["templates"].(map[string]any); ok {
		for _, name := range sortedKeys(prs) {
			p, ok := prs[name].(map[string]any)
			if !ok {
				continue
			}
			if v, ok := p["checkout"]; ok && (scalarText(v) == CheckoutBaked || scalarText(v) == CheckoutClone || scalarText(v) == CheckoutShared) {
				delete(p, "checkout")
			}
		}
	}
	l.Raw, l.SHA256, l.tree, l.ignored = slices.Clone(data), LayerSum(data), tree, ignored
	return &l, nil
}

// retiredEngineFix is what to run instead, per retired defaults key.
var retiredEngineFix = map[string]string{
	"engines": "define engines with `fugaro engines set`",
	"engine":  "pick an engine with `fugaro engines use`",
}

// strictProblems is the strict decode's refusal, err, with the file's line
// numbers. decoded lacks the retired blocks, so its lines are not the file's:
// the file itself is decoded again and its refusals of those blocks left out.
func strictProblems(data, decoded []byte, retired []string, err error) []Problem {
	ps := safeProblems(err)
	if bytes.Equal(data, decoded) {
		return ps
	}
	var l ProjectRepos
	strict := yaml.NewDecoder(bytes.NewReader(data))
	strict.KnownFields(true)
	fileErr := strict.Decode(&l)
	if fileErr == nil {
		return ps
	}
	var own []Problem
	for _, p := range safeProblems(fileErr) {
		if !slices.ContainsFunc(retired, func(key string) bool {
			return p.Message == fmt.Sprintf("field %s not found in type %T", key, l.Defaults)
		}) {
			own = append(own, p)
		}
	}
	if len(own) == 0 {
		return ps
	}
	return own
}

// layerNewestVersion is the newest project layer version this release reads. A
// file above it was written by a newer Fugaro, and the refusal names that
// release rather than a version its author cannot write.
const layerNewestVersion = 2

// layerVersionSupported is whether this release reads a project layer at
// version v: 1, whose template commands are strings, or 2, whose are lists (R4).
// The layer carries its own version and has no conversion chain (F1), so this
// is not fugaro.yaml's SupportedVersions, and it is the one place the layer's
// support is recorded.
func layerVersionSupported(v int) bool { return v == 1 || v == layerNewestVersion }

// layerCommandShapeProblems is R3's rule on the project layer's own tree (F9):
// a version-2 layer refuses a string in a template's six command keys, and a
// version-1 layer refuses a list there, naming version: 2. It walks the
// layer's templates and reuses commandShapeProblems, the repository file's own
// six-key rule (commands.go), so one rule judges both documents — and, like
// the repository's, it is checked on each file's own tree before any merge,
// never in the decoder, which accepts both shapes (F9, R3).
func layerCommandShapeProblems(root *yaml.Node, version int) []Problem {
	prs := mappingValue(root, "templates")
	if prs == nil {
		return nil
	}
	if prs = deref(prs); prs.Kind != yaml.MappingNode {
		return nil
	}
	var ps []Problem
	for i := 0; i+1 < len(prs.Content); i += 2 {
		name, p := deref(prs.Content[i]), deref(prs.Content[i+1])
		if p.Kind != yaml.MappingNode {
			continue
		}
		ps = append(ps, commandShapeProblems("templates."+showKey(name.Value)+".commands", mappingValue(p, "commands"), version)...)
		ps = append(ps, cacheWarmShapeProblems("templates."+showKey(name.Value), p, version)...)
	}
	return ps
}

// safeProblems is yamlProblems with every message through showKey: yaml.v3
// echoes alias and anchor names, which are the writer's text.
func safeProblems(err error) []Problem {
	ps := yamlProblems(err)
	for i := range ps {
		ps[i].Message = showKey(ps[i].Message)
		if strings.Contains(ps[i].Message, " not found in type ") {
			ps[i].Code = CodeUnknownKey
		}
	}
	return ps
}

// blockHeaderRE matches a line ending in a block scalar indicator (| or >,
// with an optional chomping +/- and an optional explicit indentation digit,
// in either order: the YAML spec allows both "|-2" and "|2-"), right after
// the ':' or '-' that introduces it: the header line that opens a literal
// or folded scalar's body. Applied to a line with any trailing comment
// already stripped. The digit, wherever it falls, lands in one of the two
// capture groups (whichever alternative matched); the other is "".
var blockHeaderRE = regexp.MustCompile(`(?:^|[:-])\s*[|>](?:[+-]([1-9])?|([1-9])[+-]?)?\s*$`)

// commentStart returns the index of the '#' that starts line's comment, or
// -1 for none: a '#' at the start of the line or after whitespace, outside
// single or double quotes. A quote left open at line's end (a multi-line
// flow scalar) is not tracked across lines, so a '#' inside one is rarely,
// not never, missed as a comment.
func commentStart(line string) int {
	var inSingle, inDouble bool
	for i := 0; i < len(line); i++ {
		switch c := line[i]; {
		case inSingle:
			inSingle = c != '\''
		case inDouble:
			if c == '\\' {
				i++
			} else {
				inDouble = c != '"'
			}
		case c == '\'':
			inSingle = true
		case c == '"':
			inDouble = true
		case c == '#' && (i == 0 || line[i-1] == ' ' || line[i-1] == '\t'):
			return i
		}
	}
	return -1
}

// indentOf is the count of leading spaces of line (YAML indentation is
// never a tab).
func indentOf(line string) int { return len(line) - len(strings.TrimLeft(line, " ")) }

// block scalar body-tracking states for rawTextProblems.
const (
	bodyNone     = iota // not inside a block scalar's body
	bodyAwaiting        // inside one, but its content indent isn't known yet
	bodyKnown           // inside one, content indent known
)

// rawTextProblems scans the whole text, comments and directives included,
// which the node walk never sees (valueProblems already ran over every key
// and value the node walk does see). A directive (a line starting at
// column 0 with %, YAML's own rule) and a line's comment, if any, get the
// key rule, which holds no tab either; the rest of the line gets the value
// rule. A block scalar's body (opened by a line matching blockHeaderRE) is
// never split at '#': a literal or folded scalar reads its body as plain
// text, a '#' in it starts no comment. But YAML's own rule for where that
// body actually is is "at or past the indentation of its first non-blank
// line (or the header's own explicit digit, header indent + N)", not
// merely "more indented than the header": a line indented more than the
// header but less than the body's real content indent is a real,
// standalone comment, not body text, the same as yaml.v3 itself reads it.
// Getting the content indent wrong by using the header's indent alone (an
// earlier version of this function did) wrongly widens the body and skips
// tokenRE and badKeyRune on a line that is, in fact, a comment: a
// credential or a tab there would go unrefused. A body line still runs
// tokenRE and badRune (never badKeyRune: a tab is fine in a value), so a
// credential or any other control/bidi character in one is still caught,
// just without the "(in a comment or directive)" wording, since it is not
// one. It reports the line only, never the text.
func rawTextProblems(data []byte) []Problem {
	var ps []Problem
	text := strings.TrimPrefix(string(data), "\ufeff")
	state := bodyNone
	headerIndent, contentIndent := 0, 0
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		blank := strings.TrimSpace(line) == ""
		if state == bodyAwaiting && !blank {
			if ind := indentOf(line); ind > headerIndent {
				state, contentIndent = bodyKnown, ind
			} else {
				state = bodyNone // the header's scalar is empty
			}
		}
		if state == bodyKnown {
			if blank {
				continue
			}
			if indentOf(line) < contentIndent {
				state = bodyNone // dedented out of the body
			} else {
				switch {
				case tokenRE.MatchString(line):
					ps = append(ps, Problem{Line: i + 1, Message: "holds a credential-shaped string (in a comment or directive); nothing in the project layer is secret, and secrets are never published"})
				case strings.ContainsFunc(line, badRune):
					ps = append(ps, Problem{Line: i + 1, Message: "holds a control or invisible formatting character"})
				}
				continue
			}
		}
		if tokenRE.MatchString(line) {
			ps = append(ps, Problem{Line: i + 1, Message: "holds a credential-shaped string (in a comment or directive); nothing in the project layer is secret, and secrets are never published"})
			continue
		}
		strict, loose := "", line
		switch c := commentStart(line); {
		case strings.HasPrefix(line, "%"):
			strict, loose = line, ""
		case c >= 0:
			strict, loose = line[c:], line[:c]
		}
		switch {
		case strings.ContainsFunc(strict, badKeyRune):
			ps = append(ps, Problem{Line: i + 1, Message: "holds a control or invisible formatting character (in a comment or directive)"})
		case strings.ContainsFunc(loose, badRune):
			ps = append(ps, Problem{Line: i + 1, Message: "holds a control or invisible formatting character"})
		}
		if m := blockHeaderRE.FindStringSubmatch(loose); m != nil {
			headerIndent = indentOf(line)
			if digit := m[1] + m[2]; digit != "" {
				n, _ := strconv.Atoi(digit)
				state, contentIndent = bodyKnown, headerIndent+n
			} else {
				state = bodyAwaiting
			}
		}
	}
	return ps
}

func maps1(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// scopeProblems walks m, the layer's block at prefix, whose keys are the
// fugaro.yaml keys under repoPrefix, and reports every key that layer may
// not set or that does not exist.
func scopeProblems(prefix, repoPrefix string, m map[string]any, layer Scope) []Problem {
	var ps []Problem
	for _, k := range sortedKeys(m) {
		path, key := prefix+"."+showKey(k), k
		if repoPrefix != "" {
			key = repoPrefix + "." + k
		}
		key = starWorkflow(key)
		row, isRow := scopeRow(key)
		sub, isMap := m[k].(map[string]any)
		switch {
		case isRow && row.In&layer == 0:
			ps = append(ps, Problem{Path: path, Message: fmt.Sprintf("%s may only be set in: %s (%s); the project layer may not set it", row.Key, row.In, row.Why)})
		case isRow && row.Retired&layer != 0:
			// A retired key is refused in the document it is retired in (X2):
			// a layer is the project's own and has no branch, so there is no
			// ref on which it is merely ignored, and the sentence is the row's
			// own — the routing table and pools that replace it, and the
			// `fugaro update` that migrates it.
			ps = append(ps, Problem{Path: path, Message: row.RetiredWhy, Code: CodeRetiredRefused})
		case isRow:
		case isMap && isBlock(key):
			ps = append(ps, scopeProblems(path, key, sub, layer)...)
		case isBlock(key):
			ps = append(ps, Problem{Path: path, Message: "is a block of fugaro.yaml keys, so it must be a mapping of them"})
		default:
			ps = append(ps, Problem{Path: path, Message: "is not a fugaro.yaml key the project layer knows", Code: CodeUnknownKey})
		}
	}
	return ps
}

// valueProblems walks the layer's nodes and refuses every key and value
// shaped like a credential or holding a control or formatting character,
// and any node it does not know (fail closed). Neither the credential nor
// the character is printed back.
func valueProblems(path string, n *yaml.Node) []Problem {
	join := func(k string) string {
		if path == "" {
			return showKey(k)
		}
		return path + "." + showKey(k)
	}
	const secret = "nothing in the project layer is secret, and secrets are never published"
	var ps []Problem
	switch n.Kind {
	case yaml.ScalarNode:
		switch {
		case tokenRE.MatchString(n.Value):
			ps = append(ps, Problem{Path: path, Line: n.Line, Message: "holds a value shaped like a credential; " + secret})
		case strings.ContainsFunc(n.Value, badRune):
			ps = append(ps, Problem{Path: path, Line: n.Line, Message: "holds a control or invisible formatting character"})
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i], n.Content[i+1]
			switch {
			case tokenRE.MatchString(k.Value):
				ps = append(ps, Problem{Path: path, Line: k.Line, Message: "has a key shaped like a credential; " + secret})
			case strings.ContainsFunc(k.Value, badKeyRune):
				ps = append(ps, Problem{Path: path, Line: k.Line, Message: "has a key \"" + showKey(k.Value) + "\" holding a control or invisible formatting character"})
			default:
				ps = append(ps, valueProblems(join(k.Value), v)...)
			}
		}
	case yaml.SequenceNode:
		for i, e := range n.Content {
			ps = append(ps, valueProblems(fmt.Sprintf("%s[%d]", path, i), e)...)
		}
	default:
		ps = append(ps, Problem{Path: path, Line: n.Line, Message: "holds a YAML node the project layer does not know"})
	}
	return ps
}

// layerShape refuses anchors, aliases, explicit tags, merge keys, keys that
// are not strings (1:, null:, true:, which would decode as other types and
// slip past the checks of the decoded tree) and repeated keys anywhere, and a
// value nested past layerMaxDepth.
func layerShape(n *yaml.Node) *Problem { return layerShapeAt(n, 0) }

// layerMaxDepth is how deep a project layer may nest. Its own keys stop well
// short of it; a file under the size cap can nest thousands deep, and a
// render of that allocates gigabytes.
const layerMaxDepth = 32

func layerShapeAt(n *yaml.Node, depth int) *Problem {
	if depth > layerMaxDepth {
		return &Problem{Line: n.Line, Message: fmt.Sprintf("nests deeper than %d levels", layerMaxDepth)}
	}
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return &Problem{Line: n.Line, Message: "uses a YAML anchor or alias, which the project layer refuses"}
	}
	if n.Style&yaml.TaggedStyle != 0 {
		return &Problem{Line: n.Line, Message: fmt.Sprintf("uses an explicit YAML tag %q, which the project layer refuses", showKey(n.Tag))}
	}
	if n.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			switch {
			case k.Kind != yaml.ScalarNode:
				return &Problem{Line: k.Line, Message: "has a key that is not a plain value"}
			case k.Value == "<<" || k.Tag == "!!merge":
				return &Problem{Line: k.Line, Message: "uses a YAML merge key <<, which the project layer refuses"}
			case k.Tag != "!!str":
				return &Problem{Line: k.Line, Message: fmt.Sprintf("has the key %q, which YAML reads as %s, not a string; quote it", tokenRE.ReplaceAllString(k.Value, "<credential>"), showKey(strings.TrimPrefix(k.Tag, "!!")))}
			case seen[k.Value]:
				return &Problem{Line: k.Line, Message: fmt.Sprintf("repeats the key %q", tokenRE.ReplaceAllString(k.Value, "<credential>"))}
			}
			seen[k.Value] = true
		}
	}
	for _, c := range n.Content {
		if p := layerShapeAt(c, depth+1); p != nil {
			return p
		}
	}
	return nil
}

func validateLayer(l *ProjectRepos, a ReposAnchor) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	if !layerVersionSupported(l.Version) {
		if l.Version > layerNewestVersion {
			// A newer release wrote this file, so its shape is that release's to
			// read: the owner upgrades instead of downgrading a document whose
			// keys this binary does not know (the reader-first rule, D3422).
			add("version", "is %d, newer than the %d this release reads: brew upgrade dimipaun/tap/fugaro", l.Version, layerNewestVersion)
		} else {
			add("version", "must be 1 or 2")
		}
	}
	switch {
	case !ProjectNameRE.MatchString(l.Project):
		add("project", "must be a project name")
	case a.Project != "" && l.Project != a.Project:
		add("project", "is %q, but it is read for project %q", l.Project, a.Project)
	}
	switch {
	case !GCPProjectRE.MatchString(l.GCPProject):
		add("gcp_project", "must be a GCP project ID")
	case a.GCPProject != "" && l.GCPProject != a.GCPProject:
		add("gcp_project", "is %q, but it is read for GCP project %q", l.GCPProject, a.GCPProject)
	}
	d := l.Defaults
	if d.Git.Provider != "" && !slices.Contains(Providers, d.Git.Provider) {
		add("defaults.git.provider", "must be one of %s", strings.Join(Providers, ", "))
	}
	ps = append(ps, titleRuleProblems("defaults.git.pr", d.Git.PR.TitlePattern, d.Git.PR.TitleFallbackPrefix)...)
	ag := d.Agent
	if ag.ReviewRounds != 0 && (ag.ReviewRounds < 1 || ag.ReviewRounds > 10) {
		add("defaults.agent.review_rounds", "must be between 1 and 10")
	}
	if ag.FirstLineReview != "" && !slices.Contains([]string{FirstLineAuto, FirstLineOn, FirstLineOff}, ag.FirstLineReview) {
		add("defaults.agent.first_line_review", "must be one of auto, on, off")
	}
	if ag.FirstLineRounds != 0 && (ag.FirstLineRounds < 1 || ag.FirstLineRounds > MaxFirstLineRounds) {
		add("defaults.agent.first_line_rounds", "must be between 1 and %d", MaxFirstLineRounds)
	}
	if ag.AdversarialRounds != 0 && (ag.AdversarialRounds < 1 || ag.AdversarialRounds > 10) {
		add("defaults.agent.adversarial_rounds", "must be between 1 and 10")
	}
	// A layer has no "unset" for this key: it is a scalar that replaces whole
	// (resolve.go), so a project layer's number is the base a repository's
	// replaces, and there is no third state to admit beside 0 and the range.
	// A not-a-number is refused here as the repository's half refuses it
	// (validate.go): `.nan` compares false against both ends of the range, so
	// a range test alone would admit it and the run would then read it as the
	// default (Budget.stopAt), which is a mistake the author could not see.
	if ag.ReviewStopFraction != 0 && (math.IsNaN(ag.ReviewStopFraction) || ag.ReviewStopFraction < 0 || ag.ReviewStopFraction > 1) {
		add("defaults.agent.review_stop_fraction", "must be greater than 0 and at most 1")
	}
	ps = append(ps, levelProblems("defaults.agent.levels", &ag.Levels)...)
	if ag.Recipe != "" && !recipe.NameRE.MatchString(ag.Recipe) {
		add("defaults.agent.recipe", "must be a recipe name")
	}
	if badUSD(ag.MaxBudgetUSD) {
		add("defaults.agent.max_budget_usd", "must be a finite number, not negative")
	}
	ps = append(ps, validateRigor("defaults.rigor", d.Rigor.Default, d.Rigor.Areas, d.Rigor.Repos, true)...)
	ps = append(ps, validateGovernance("governance", l.Governance)...)
	ps = append(ps, validateAB("ab", l.AB)...)
	for i, run := range l.Preflight {
		if strings.TrimSpace(run) == "" {
			add(fmt.Sprintf("preflight[%d]", i), "must be a non-empty command")
		}
	}
	ps = append(ps, PlainEnvProblems("env", l.Env)...)
	if l.Security != nil {
		// The project's rows, by the rules the repository's own are judged by:
		// one function, two blocks (D1502, D1506). always_level_3 is a bool and
		// has nothing to refuse.
		ps = append(ps, validateSecurity("security", l.Security.Patterns)...)
	}
	for _, p := range validateAgentModels(Agent{Model: ag.Model, Models: ag.Models, Crafts: ag.Crafts}) {
		p.Path = "defaults." + p.Path
		ps = append(ps, p)
	}
	for _, name := range sortedKeys(l.Templates) {
		p := "templates." + showKey(name)
		if !ProjectNameRE.MatchString(name) {
			add(p, "a template name must be 1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit")
		}
		ps = append(ps, validateTemplate(p, l.Templates[name])...)
	}
	// Across templates too: one template's publication secret must reach no agent.
	secrets, pubs := map[string][]Secret{}, map[string][]Publication{}
	for name, pr := range l.Templates {
		secrets[name], pubs[name] = pr.Secrets, pr.Publications
	}
	ps = append(ps, publicationSecretOverlaps("templates", secrets, pubs)...)
	for _, name := range sortedKeys(l.ClaudeModels) {
		p := "claude_models." + showKey(name)
		if !providerNameRE.MatchString(name) {
			add(p, "a provider name must match %s", providerNameRE)
		}
		ids := l.ClaudeModels[name]
		if len(ids) == 0 {
			add(p, "must list at least one Claude model ID (an explicit anthropic/<id>)")
			continue
		}
		for i, m := range ids {
			// Two rules, because a claim is appended to a route's own models
			// (ApplyClaudeClaims) and the merged entry is judged by both:
			// CheckClaudeClaim (a claim is one explicit anthropic/<id>, never
			// a pattern, a bare claude-* spelling, a ":" or "[1m]" variant,
			// or another provider's model) and CheckModelPattern, the rule a
			// route entry is judged by -- which the gateway's routes apply
			// again (CheckModelPattern's invariant: a config that validates
			// here always starts there). The claim rule alone holds no
			// length bound, so without the second check an over-long ID would
			// be accepted here, merged into the route, and then refuse to
			// start every run whose job carries that route.
			at := fmt.Sprintf("%s[%d]", p, i)
			if msg := CheckClaudeClaim(m); msg != "" {
				add(at, "%s", msg)
				continue
			}
			if msg := CheckModelPattern(m); msg != "" {
				add(at, "%s", msg)
			}
		}
	}
	if l.DefaultTemplate != "" {
		if _, ok := l.Templates[l.DefaultTemplate]; !ok {
			names := sortedKeys(l.Templates)
			for i, n := range names {
				names[i] = showKey(n)
			}
			add("default_template", "names %q, which is not one of templates: (%s)", showKey(l.DefaultTemplate), strings.Join(names, ", "))
		}
	}
	return ps
}

// validateTemplate checks what a template sets; what it leaves out the
// repository may set, and Validate checks the merged workflow.
func validateTemplate(p string, pr Template) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	if utf8.RuneCountInString(pr.Description) > maxTemplateDescription || strings.ContainsFunc(pr.Description, badKeyRune) {
		add(p+".description", "must be one line of at most %d characters, with no control or formatting characters", maxTemplateDescription)
	}
	if pr.Base != "" {
		add(p+".base", legacyBaseMessage, MigrationDoc)
	}
	ps = append(ps, validateImage(p, Workflow{Base: pr.Base, Image: pr.Image})...)
	if pr.Checkout != "" {
		ps = append(ps, validateCheckout(p, Workflow{Base: pr.Base, Image: pr.Image, Checkout: pr.Checkout})...)
	}
	if rf := pr.Commands.RerunFailed; rf != nil {
		if strings.TrimSpace(rf.Command) == "" {
			add(p+".commands.rerun_failed.command", "is required")
		}
		if !strings.Contains(rf.Each, "{id}") {
			add(p+".commands.rerun_failed.each", "must contain {id}")
		}
	}
	// A template's test may be a list of shards at version 2 (docs/test-shards
	// T2): the same rules a workflow's shards are held to (R2), one function
	// judging both.
	ps = append(ps, validateShards(p+".commands.test", pr.Commands.Shards)...)
	ps = append(ps, validateBuildShards(p+".commands.build", pr.Commands.BuildShards)...)
	for i, ce := range pr.Cache {
		ps = append(ps, validateCacheEntry(fmt.Sprintf("%s.cache[%d]", p, i), ce)...)
	}
	if pr.Resources.CPU < 0 {
		add(p+".resources.cpu", "must not be negative (0 leaves it unset, filled in from the workflow's own default later)")
	}
	if m := pr.Resources.Memory; m != "" && !memoryRE.MatchString(m) {
		add(p+".resources.memory", "must look like 512Mi or 16Gi")
	}
	t := pr.Timeouts
	for _, d := range []struct {
		name string
		v    Duration
	}{{"total", t.Total}, {"stage", t.Stage}, {"verify", t.Verify}, {"render", t.Render}, {"finalize_reserve", t.FinalizeReserve}} {
		if d.v.Set && d.v.Duration <= 0 {
			add(p+".timeouts."+d.name, "must be positive")
		}
	}
	ps = append(ps, validateWorkflowSecrets(p, pr.Secrets)...)
	ps = append(ps, validatePublications(p, pr.Publications)...)
	ps = append(ps, PlainEnvProblems(p+".env", pr.Env)...)
	ps = append(ps, templateEnvClashes(p, pr)...)
	ps = append(ps, validateInputs(p+".inputs", pr.Inputs)...)
	r := pr.Rebuild
	if r.Check == "" {
		r.Check = "daily"
	}
	return append(ps, validateRebuild(p+".rebuild", r)...)
}

// cutLayerDefaultsKeys is a layer's bytes without the keys of its defaults.
// CutLayerKeys renders only what layerShape vetted, and data can be the grades
// drop's re-render, not the file: the shape is checked here, and bytes that
// fail it come back as they are.
func cutLayerDefaultsKeys(data []byte, keys ...string) ([]byte, error) {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return data, err
	}
	if len(doc.Content) == 1 {
		if p := layerShape(doc.Content[0]); p != nil {
			return data, errors.New(p.Message)
		}
	}
	paths := make([][]string, len(keys))
	for i, key := range keys {
		paths[i] = []string{"defaults", key}
	}
	out, _, err := CutLayerKeys(data, paths...)
	return out, err
}

// CutLayerKeys is a layer's bytes without the keys at paths, and whether the
// document had to be rendered. The keys are spliced out of the text so the
// rest reads as written: a plain re-render changes a folded scalar's value,
// and a template command that moved would be an executable change nobody made.
//
// A splice can leave a block's tail behind as live YAML, so the spliced bytes
// are trusted only if they pass the shape check the file passed and read back
// as the document without the keys. Otherwise the writers' own renderer
// renders the tree parsed from data with the keys deleted: data is what
// layerShape vetted, and nothing derived from a splice is ever decoded
// unguarded or rendered. A second document, which a render would drop, is
// refused.
func CutLayerKeys(data []byte, paths ...[]string) (out []byte, rendered bool, err error) {
	var doc, more yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&doc); err != nil || len(doc.Content) == 0 {
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return data, false, err
	}
	if err := dec.Decode(&more); !errors.Is(err, io.EOF) {
		return data, false, errors.New("holds more than one YAML document")
	}
	out, cutErr := data, error(nil)
	for _, path := range paths {
		m := doc.Content[0]
		for _, k := range path[:len(path)-1] {
			m = mappingChild(m, k)
		}
		if m == nil {
			continue
		}
		held := false
		for i := 0; i+1 < len(m.Content); i += 2 {
			if m.Content[i].Value == path[len(path)-1] {
				m.Content, held = slices.Delete(m.Content, i, i+2), true
				break
			}
		}
		if held && cutErr == nil {
			out, cutErr = yamledit.RemoveKey(out, path)
		}
	}
	if cutErr == nil && splicedReadsAs(out, &doc) {
		return out, false, nil
	}
	if out, err = configmerge.Marshal(&doc); err != nil {
		return data, false, err
	}
	return out, true, nil
}

// splicedReadsAs is whether spliced bytes are a document of the layer's shape
// holding exactly what want holds.
func splicedReadsAs(spliced []byte, want *yaml.Node) bool {
	var node yaml.Node
	if yaml.Unmarshal(spliced, &node) != nil || len(node.Content) != 1 || layerShape(node.Content[0]) != nil {
		return false
	}
	var got, held any
	read := yamledit.SafeDecode(func() error { return node.Decode(&got) })
	return read == nil && want.Decode(&held) == nil && reflect.DeepEqual(got, held)
}

// clearLocalCraftKeys zeroes what the tree drop took, or what leaves the crafts
// for the join, from the decoded defaults, so no reader of the struct meets a
// value the layer was not allowed to write or a list that is not the crafts'.
func clearLocalCraftKeys(d *LayerDefaults) {
	c := &d.Agent.Crafts
	for _, cr := range []*Craft{&c.Coder, &c.Review, &c.SeniorReview, &c.SecurityReview, &c.MergeJudge, &c.TestSelector} {
		cr.Effort, cr.MaxOutputTokens, cr.Models = "", 0, ""
		// The skill lists are the join's, read from the layer's own tree
		// (tightenCraftSkills, F8): judged above, they leave the crafts here.
		cr.Skills = ""
	}
}
