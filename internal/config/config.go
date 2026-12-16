// Package config loads and validates a repository's fugaro.yaml (design §5.1).
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/orchestrator/sensitivity"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/rigor"
)

// Config is a parsed fugaro.yaml.
type Config struct {
	Version int `yaml:"version"`
	// Project is the Fugaro project this repository belongs to
	// (ProjectNameRE). Validate requires it; the runner refuses a job of
	// another project.
	Project string `yaml:"project,omitempty"`
	// GCPProject is the GCP project of the installation this repository
	// belongs to (GCPProjectRE); optional. Never derived from Project.
	GCPProject string `yaml:"gcp_project,omitempty"`
	// Profile names the project layer's profile of the implicit workflow
	// (ImplicitWorkflow), for a file with no workflows:. "" is the
	// project's default_profile. Binaries before 0.6.0 refuse the key.
	Profile string `yaml:"profile,omitempty"`
	Git     Git    `yaml:"git"`
	Agent   Agent  `yaml:"agent"`
	// Budget is the repository's cost and model policy. It can only
	// tighten the owner's ceiling (the project config); see Policy.
	Budget    *Budget             `yaml:"budget,omitempty"`
	Workflows map[string]Workflow `yaml:"workflows"`
	// Governance is the repository's stage budgets, review ratio and fan-out
	// cap (docs/task-governance/spec.md §2, §5). A file that writes no
	// governance: block sets none: Fugaro's own defaults are the ceiling a
	// run starts under, and a repository may only tighten them (D331). Like
	// Rigor the pointer is what keeps an absent block out of the resolved
	// config's hash, which SHA256 takes over this struct.
	Governance *Governance `yaml:"governance,omitempty" json:"governance,omitempty"`
	// AB is the repository's A/B opt-out (docs/model-ab-testing, D556): a
	// file that writes no ab: block sets nothing, and one that writes it may
	// carry ab.rate: 0 alone — the block is otherwise the project layer's,
	// because a repository author could name a challenger model and send
	// that repository's code to a provider the owner opened only to others
	// (D556, F18). Validate is where a file that writes more is refused. The
	// pointer is what keeps an absent block out of the resolved config's
	// hash, as Governance's does.
	AB       *AB      `yaml:"ab,omitempty" json:"ab,omitempty"`
	Followup Followup `yaml:"followup"`
	// Rigor is the repository's rigor mode and its named area rules
	// (docs/rigor-modes/spec.md, reconciliation D20): how much cost a run
	// accepts to reduce risk. A file that writes no rigor: block sets none —
	// this is a default, not a floor, and a project layer's
	// defaults.rigor.default is what a repository that writes none takes.
	// The json tag is what keeps an absent block out of the resolved
	// config's hash: SHA256 marshals this struct (resolve.go), and a
	// pointer with no json name would write a null key into every file
	// that writes none, moving the hash of a file that did not change.
	Rigor *Rigor `yaml:"rigor,omitempty" json:"rigor,omitempty"`
	// Security is what this repository itself calls security-sensitive
	// (docs/security-classification, D1500, D1501): the rows a run matches the
	// paths it changed against to decide whether the change reaches the
	// adversarial review level. The block is optional and additive — a run's
	// list is the engine's floor, then the project layer's rows, then these,
	// and a repository can only ever say that more is sensitive, never less
	// (D1506). Like Rigor the pointer is what keeps an absent block out of the
	// resolved config's hash: SHA256 marshals this struct (resolve.go), and a
	// pointer with no json name would write a null key into every file that
	// writes none, moving the hash of a file that did not change.
	Security *Security `yaml:"security,omitempty" json:"security,omitempty"`
	// Planning is the repository's planning: block (docs/contract-first-decoupling,
	// D1813). A file that writes none keeps it nil — what the pass defaults to
	// is Planning.DecouplingOn's answer, not a block applyDefaults writes — so
	// the json tag keeps an absent block out of the resolved config's hash the
	// way Rigor's does, and names the block on the wire when one is written.
	Planning *Planning `yaml:"planning,omitempty" json:"planning,omitempty"`
	// ModelGrades is the escalation ladder's two model grades (docs/outer-
	// loop-escalation E2, D2039): the model each grade runs and the credential
	// or pool its calls go out on. The project layer's defaults.model_grades
	// is what a repository that writes none takes, and a repository's own
	// block may name a grade, which no layer of a run's merge reads — a grade
	// is a model choice the project owns (G3).
	//
	// Like Rigor the pointer is what keeps an absent block out of the resolved
	// config's hash: SHA256 marshals this struct (resolve.go), and a pointer
	// with no json name would write a null key into every file that writes
	// none, moving the hash of a file that did not change.
	ModelGrades *ModelGrades `yaml:"model_grades,omitempty" json:"model_grades,omitempty"`

	// Layer is the project layer Resolve resolved this config over, nil
	// for none. It is never part of the file or of SHA256: a consumer that
	// holds a resolved config (an image build) passes it on.
	Layer *ProjectLayer `yaml:"-" json:"-"`
	// RepoRigor is the rigor: block the repository's own file wrote, before
	// the project layer's defaults.rigor merged over it, nil when the file
	// wrote none or wrote an explicit null (`rigor:`, which decodes to a nil
	// block). Like Layer it is never part of the file or of SHA256, and
	// it exists because the project layer's area rules stay in effect beside
	// the repository's rather than being replaced by them (D20c: the two
	// lists are a union), which RigorConfig reads.
	RepoRigor *Rigor `yaml:"-" json:"-"`
	// RepoRigorSet is whether the repository's own file wrote the rigor: key
	// at all, at any value: RepoRigor cannot answer for an explicit null, and
	// the two questions are different ones — what the block says (RepoRigor,
	// which RigorConfig reads) and whether the key is there (this, which the
	// image-skew gates read, because a runner older than rigorSince decodes
	// the file with KnownFields and refuses it on the key alone). Like
	// RepoRigor it is never part of the file or of SHA256.
	RepoRigorSet bool `yaml:"-" json:"-"`
	// RepoRigorLevelSet is whether the repository's own file writes the
	// `level:` key of one of its rigor area rules: the spelling this release
	// adds beside the `mode:` every release reads (rigor.Area's UnmarshalYAML
	// folds the two into the rule's level, so the parsed rules cannot answer
	// this). It is the question RepoRigorSet asks, one key deeper, because a
	// runner older than rigorSpellingSince refuses `level:` as a field it does
	// not know in a file it decodes with KnownFields. Like the fields above it
	// is never part of the file or of SHA256.
	RepoRigorLevelSet bool `yaml:"-" json:"-"`
	// RepoRigorScalarSet is whether the repository's own file writes the rigor:
	// key as a scalar — the shorthand `rigor: critical`, which says what a
	// block carrying only default says. Rigor cannot answer it: the two forms
	// decode to the same block, while a runner older than rigorSpellingSince
	// refuses the scalar outright ("cannot unmarshal !!str into config.Rigor").
	// Like the fields above it is never part of the file or of SHA256.
	RepoRigorScalarSet bool `yaml:"-" json:"-"`
	// RepoGovernanceSet is whether the repository's own file wrote the
	// governance: key at all, at any value, the question RepoRigorSet answers
	// for rigor: Governance cannot answer for an explicit null (`governance:`,
	// which decodes to a nil block), and a runner older than governanceSince
	// refuses the key alone. Like the fields above it is never part of the
	// file or of SHA256.
	RepoGovernanceSet bool `yaml:"-" json:"-"`
	// RepoGitAuthorSet is whether the repository's own file wrote the
	// git.author key at all, at any value: the question RepoRigorSet answers
	// for rigor:, and Git.Author cannot answer it — the key written empty
	// (`git.author:`) decodes to the same GitAuthorFugaro as the key being
	// absent, and the key written `fugaro` decodes to the same value as that
	// key absent too, while a runner older than gitAuthorSince refuses the key
	// itself. Like the fields above it is never part of the file or of
	// SHA256.
	RepoGitAuthorSet bool `yaml:"-" json:"-"`
	// RepoSecuritySet is whether the repository's own file wrote the
	// security: block at all, at any value: the question RepoRigorSet answers
	// for rigor:, and Security cannot answer it — the key written empty
	// (`security: {}`) decodes to a block with no rows and an explicit null
	// (`security:`) decodes to a nil block, both of which are the same line to
	// a runner older than securitySince, which decodes the file with
	// KnownFields and refuses the key alone. Like the fields above it is never
	// part of the file or of SHA256.
	RepoSecuritySet bool `yaml:"-" json:"-"`
	// RepoLevelsNoneModelSet is whether the repository's own file names a
	// review level's model with the literal none (NoneModel), which is the
	// level's own switch written the other way. The question the fields above
	// ask is asked again here for the same kind of reader: the resolved
	// agent.levels block cannot answer it, because LevelSetting.validate folds
	// the literal into Off and a level written that way resolves exactly as
	// one that wrote `none: true`, while a runner older than noneModelSince
	// reads the literal as a model ID. Like the fields above it is never part
	// of the file or of SHA256.
	RepoLevelsNoneModelSet bool `yaml:"-" json:"-"`
	// RepoPlanningSet is whether the repository's own file wrote the
	// planning: key at all, at any value, the question RepoRigorSet answers
	// for rigor:. Planning cannot answer for an explicit null (`planning:`,
	// which decodes to a nil block), and a runner older than planningSince
	// refuses the key alone. Like the fields above it is never part of the
	// file or of SHA256.
	RepoPlanningSet bool `yaml:"-" json:"-"`
	// RepoStopFractionSet is whether the repository's own file wrote the
	// agent.review_stop_fraction key at all, at any value: the question
	// RepoRigorSet answers for rigor:, and Agent.ReviewStopFraction cannot
	// answer it — the key written 0 (`review_stop_fraction: 0`, which resolves
	// to the default) decodes to the same field as the key being absent, and a
	// runner older than stopFractionSince refuses the key itself, whatever it
	// says (internal/cli). Like the fields above it is never part of the file
	// or of SHA256.
	RepoStopFractionSet bool `yaml:"-" json:"-"`
	// RepoWorkspaceBeatSet is whether the repository's own file wrote the
	// agent.workspace_beat key at all, at any value: the question
	// RepoRigorSet answers for rigor:, and Agent.WorkspaceBeat cannot answer
	// it — the key written true (the default) decodes to the same answer as
	// the key being absent once WorkspaceBeatOn is read, and a runner older
	// than workspaceBeatSince refuses the key itself, whatever it says
	// (internal/cli). Like the fields above it is never part of the file or
	// of SHA256.
	RepoWorkspaceBeatSet bool `yaml:"-" json:"-"`
	// RepoTriageSet is whether the repository's own file wrote the
	// agent.triage key at all, at any value: the question RepoRigorSet answers
	// for rigor:, and Agent.Triage cannot answer it — the key written true
	// decodes to a pointer that is not nil, so it could, but a runner older
	// than triageSince refuses the key itself, whatever it says
	// (internal/cli). Like the fields above it is never part of the file or of
	// SHA256.
	RepoTriageSet bool `yaml:"-" json:"-"`
	// RepoReviewAgainstTaskSet is whether the repository's own file wrote the
	// agent.review_against_task key at all, at any value: the question
	// RepoRigorSet answers for rigor:, and Agent.ReviewAgainstTask can answer
	// neither half of it — the key written false and the key absent both read
	// off, and a runner older than reviewSpecSince refuses the key itself,
	// whatever it says (internal/cli). The gates that judge a job image read
	// this, and the runner's own answer to whether the check runs reads the
	// value (ReviewAgainstTaskOn). Like the fields above it is never part of the
	// file or of SHA256.
	RepoReviewAgainstTaskSet bool `yaml:"-" json:"-"`
	// RepoVisionSet is whether the repository's own file wrote the
	// agent.models.vision key at all, at any value: the question RepoRigorSet
	// answers for rigor:, and Agent.VisionModel cannot answer it — the key
	// written blank (`vision: ""`, which asks for no slot) decodes to the same
	// empty string as the key being absent, and a runner older than
	// visionSince refuses the key itself, whatever it says (internal/cli).
	// Like the fields above it is never part of the file or of SHA256.
	RepoVisionSet bool `yaml:"-" json:"-"`
	// RepoMergeJudgeCraftSet is whether the repository's own file wrote the
	// agent.crafts.merge-judge key at all, at any value: the question
	// RepoVisionSet answers for agent.models.vision, and Agent.Crafts cannot
	// answer it — the block written empty (`merge-judge: {}`, which sets
	// neither half and so inherits both) decodes to the same zero Craft as the
	// key being absent, and a runner older than mergeJudgeSince refuses the key
	// itself, whatever it says (internal/cli). The other four crafts are not
	// read here: their keys are 0.24.0's, so an older runner's decoder knows
	// them, and only this one is the key that has to be judged. Like the fields
	// above it is never part of the file or of SHA256.
	RepoMergeJudgeCraftSet bool `yaml:"-" json:"-"`
	// RepoWorkflowABSet is the workflows of the repository's own file whose
	// text writes an ab: key, at any value: the question RepoRigorSet answers
	// for rigor:, asked once per workflow because the key is one per workflow
	// (workflows.<name>.ab, the ask for an A/B reviewer arm, O12 of
	// docs/review-levels-ab-jobmax), and Workflow.AB cannot answer it — an
	// explicit null (`ab:`, which decodes to no block at all) is the same line
	// to a runner older than workflowABSince as a full block, since the file is
	// decoded whole with KnownFields and the key alone is what that decoder
	// refuses, exactly as setsSecurity's null is. It is the names and not a
	// bool because each gate names the keys it refuses (internal/cli's
	// workflowABNames), and it is sorted so the same file always answers the
	// same list. Like the fields above it is never part of the file or of
	// SHA256.
	RepoWorkflowABSet []string `yaml:"-" json:"-"`
}

// Planning is fugaro.yaml's planning: block and the project layer's
// defaults.planning (docs/contract-first-decoupling, D1813): what the
// planning pass the user's own agent follows may do before a task graph is
// launched. Both layers may set its keys, and the narrowest one that does
// wins — these are preferences, not bounds.
type Planning struct {
	// Decoupling turns the dependency-breaking pass on or off. On, the
	// planning skill asks of each dependency edge whether a contract task
	// could break it and writes the contract, integration and change nodes
	// into the graph artifact; off, it plans the edge as it always did. Unset
	// means on (DecouplingOn, from DefaultPlanningDecoupling); the pass adds
	// no spend path of its own — its
	// tasks are ordinary tasks under the same caps and the same go-ahead rule
	// (D1820) — so the switch is a preference and not a budget.
	Decoupling *bool `yaml:"decoupling"`
}

// DecouplingOn reports whether the pass runs for this repository: true unless
// a layer set planning.decoupling false. It is nil-safe in both hops, so a
// caller holding no planning: block — and no config at all — reads the
// default rather than a blank.
func (p *Planning) DecouplingOn() bool { return p == nil || p.Decoupling == nil || *p.Decoupling }

// Rigor is fugaro.yaml's rigor: block and the project layer's defaults.rigor
// (D20): the level a repository runs at when nothing narrower decides, and
// the named area rules that decide it from the paths a run touches. Both
// keys may be set in either layer (docs/project-layer.md §5).
type Rigor struct {
	// Default is the level this layer sets; "" sets none, so a layer below
	// decides (the built-in default is rigor.Default, D19). A narrower layer
	// may set a *lower* level than a wider one (D21): this is a default, and a
	// project that wants a floor says so with a floor.
	Default rigor.Rigor `yaml:"default,omitempty"`
	// Areas are this layer's area rules (D20c). A rule sets the level for the
	// paths it matches; the repository's list and the project layer's are
	// both in effect, never one replacing the other (the merge rule §4
	// otherwise gives a list), which is RepoRigor's reason to exist.
	Areas []rigor.Area `yaml:"areas,omitempty"`
}

// rigorBlockKeys are the keys the block form accepts, the set
// UnmarshalYAML refuses anything else by (the strict decoder's own job for
// every other block: a type with an unmarshaler opts out of Decoder.KnownFields).
var rigorBlockKeys = map[string]bool{"default": true, "areas": true}

// UnmarshalYAML reads the block form (default:, areas:) and the scalar
// shorthand, `rigor: critical`, which says the same thing as a block carrying
// only default (D20; reconciliation item 8's shorthand half, the owner's
// ruling of 2026-11-18).
//
// One way to write a thing is usually the better rule, and the shorthand is the
// exception for the same reason the block has a default at all: the level a
// repository runs at is the whole of what most repositories have to say, and
// making them write four lines of block for it is what the block's own name
// exists to avoid. The block stays for the repositories that also name areas.
func (r *Rigor) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		lvl, ok := rigor.Parse(node.Value)
		if !ok {
			return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: rigor must be one of %s", node.Line, rigor.RigorList())}}
		}
		*r = Rigor{Default: lvl}
		return nil
	}
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: rigor must be one of %s, or a mapping of default and areas", node.Line, rigor.RigorList())}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if k := node.Content[i]; !rigorBlockKeys[k.Value] {
			return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, rigorType)}}
		}
	}
	type plain Rigor // no methods: decodes the fields without recursing into this one
	var v plain
	if err := node.Decode(&v); err != nil {
		return err
	}
	*r = Rigor(v)
	return nil
}

// rigorType is Rigor's own type name, for the unknown-field refusal above:
// UnmarshalYAML builds the message yaml.v3's strict mode would have built.
var rigorType = reflect.TypeOf(Rigor{})

// Security is fugaro.yaml's security: block (D1500): this repository's own
// list of named patterns. It is one block whose list is security.patterns and
// not the key being the list itself, because the same block carries one
// non-pattern member in the project layer — always_level_3 (D1517) — and a
// repository's block and a project's have to be the same shape for a reader to
// move a row from one to the other.
type Security struct {
	// Patterns are this layer's rows: a name, a doublestar glob relative to
	// the repository root, and the category the paths it matches are labelled
	// with. Each row is validated by sensitivity.Pattern.Validate, in one
	// place and at load (D1502, F21) — so a glob the matcher cannot read is a
	// configuration error rather than a rule that silently never fires, and
	// `*` or `**` is refused, because "everything is sensitive" is the
	// project's always_level_3 setting and not a pattern (D1503).
	Patterns []sensitivity.Pattern `yaml:"patterns,omitempty"`
}

// RigorConfig is the rigor configuration a resolved config stands for: the
// project layer's defaults.rigor and the repository's own rigor: block, kept
// apart because both area lists are in effect at once (D20c). It is what
// internal/rigor's one resolver reads, and it is built here rather than in
// the resolver so that package never has to know about this one.
func (c *Config) RigorConfig() rigor.Config {
	out := c.ProjectRigor()
	if r := c.RepoRigor; r != nil {
		out.Repo, out.RepoAreas, out.RepoBlock = r.Default, r.Areas, true
	}
	return out
}

// ProjectRigor is the project layer's half alone: defaults.rigor.default,
// its areas and its per-repository map, with the repository's rigor: block
// left out. It is what a run
// falls back to when the base branch's own fugaro.yaml cannot be read
// (internal/runner, D25): the layer came with the task and is no branch's, so
// it is the one part of the configuration that is still true when no branch
// could be asked, and falling back to the checked-out ref's own value instead
// would let the branch under review set its own mode.
func (c *Config) ProjectRigor() rigor.Config {
	var out rigor.Config
	if c.Layer != nil {
		out.Project, out.ProjectAreas = c.Layer.Defaults.Rigor.Default, c.Layer.Defaults.Rigor.Areas
		out.ProjectRepos = c.Layer.Defaults.Rigor.Repos
	}
	return out
}

// Budget modes, as the project config spells them. Two, since the word that
// was the third is not a mode any more (D3009).
const (
	BudgetObserve = policy.ModeObserve
	BudgetEnforce = policy.ModeEnforce
)

// Budget is fugaro.yaml's budget: block. Every key is optional; a key left
// out sets no policy. The model prices are not settable here (a repository
// that could set prices could set them to zero).
type Budget struct {
	Mode      string  `yaml:"mode"`        // observe | enforce; "" sets none, which the run reads as observe
	PerRunUSD float64 `yaml:"per_run_usd"` // 0 sets none; enforce needs a cap only after the merge
	// AllowedModels bounds the models the run may choose, explicit IDs
	// only; nil sets none, and an empty list is invalid.
	AllowedModels []string `yaml:"allowed_models"`
	// PerDayUSD is the repository's cap per UTC day, in dollars; 0 sets
	// none. The runner enforces it client-side against the repository's day
	// counter; the owner's database cap is separate and lower values win.
	PerDayUSD float64 `yaml:"per_day_usd"`
}

// Governance is fugaro.yaml's governance: block (docs/task-governance/spec.md
// §2, §5): what a run may spend on one stage, how much review it accepts, and
// how far one stage may fan out. Every key is optional, and every one of them
// is a bound whose smaller value is the stricter one, which is what makes the
// merge a single rule (internal/policy).
//
// One key is enforced today: the runner bounds a stage by stage_timeout and
// stops the run with a checkpoint report when the stage runs out (T7.6). The
// rest are what the gateway reads in a later task (T7.2), and until then a
// file that writes one of them says what its runs will be held to. A key left
// out, written as null, or written as 0 takes Fugaro's default — see
// ee/governance's Defaults, which is the one place they are decided (a build
// that links no ee/ features ships none of them, D522).
//
// The stages are the run's three spend stages. An artifact run's plan and
// render steps have no governance budget, so neither sub-block has a key for
// them: a file that writes one is refused as an unknown key rather than
// accepted and ignored.
type Governance struct {
	// ReviewRatio is N, the ratio guardrail: review calls above N x the
	// implement stage's calls stop the stage. ReviewFloorCalls is the count
	// below which the ratio does not apply, so a short implementation is
	// still reviewed.
	ReviewRatio      int64 `yaml:"review_ratio"`
	ReviewFloorCalls int64 `yaml:"review_floor_calls"`
	// MaxSubagents is the most distinct sub-agents one stage may start.
	MaxSubagents int64 `yaml:"max_subagents"`
	// StageBudget, StageTokens and StageTimeout bound one stage each.
	StageBudget  StageBudget  `yaml:"stage_budget"`
	StageTokens  StageTokens  `yaml:"stage_tokens"`
	StageTimeout StageTimeout `yaml:"stage_timeout"`
	// Tiers are what a run of each tier is expected to cost and take, and how
	// far one of its stages may fan out (G§3, D330). A tier is an expectation
	// and never a cap: the deployed per-run cap stays the ceiling, and an
	// expected_usd above it is an expectation the run still stops at the cap
	// for (G6).
	Tiers GovernanceTiers `yaml:"tiers"`
}

// GovernanceTiers is governance.tiers: the expectations of the four tiers of
// the vocabulary (internal/tier). The tiers are named one by one rather than
// held in a map, so a tier name outside the vocabulary is an unknown key the
// strict decoder refuses rather than a map entry nothing checks.
type GovernanceTiers struct {
	Trivial TierLimits `yaml:"trivial"`
	Small   TierLimits `yaml:"small"`
	Medium  TierLimits `yaml:"medium"`
	Large   TierLimits `yaml:"large"`
}

// TierLimits is one tier's block. Every key is optional; a key left out,
// written as null or written as 0 takes Fugaro's default for that tier
// (ee/governance's Defaults). None of the three is a cap: the per-run cap
// stays the ceiling whatever a tier says (G6).
type TierLimits struct {
	// ExpectedUSD is what a run of this tier is expected to cost; it is an
	// expectation, not a ceiling, so a value above the deployed per-run cap is
	// read and the run still stops at the cap.
	ExpectedUSD float64 `yaml:"expected_usd"`
	// ExpectedMinutes is what a run of this tier is expected to take.
	ExpectedMinutes int64 `yaml:"expected_minutes"`
	// MaxSubagents is the most distinct sub-agents one stage of a run of this
	// tier may start, concurrently or in total.
	MaxSubagents int64 `yaml:"max_subagents"`
}

// Policy is one tier's block as the merge reads it.
func (t TierLimits) Policy() policy.TierExpectation {
	return policy.TierExpectation{
		ExpectedUSD:     t.ExpectedUSD,
		ExpectedMinutes: t.ExpectedMinutes,
		MaxSubagents:    t.MaxSubagents,
	}
}

// Policy is the block as the merge reads it.
func (t GovernanceTiers) Policy() policy.TierExpectations {
	return policy.TierExpectations{
		Trivial: t.Trivial.Policy(),
		Small:   t.Small.Policy(),
		Medium:  t.Medium.Policy(),
		Large:   t.Large.Policy(),
	}
}

// StageBudget is a stage's share of the run's budget, as a fraction: of the
// per-run cap for Implement and Review (review counts the first-line and the
// senior review together), and of the implement stage's own budget for Fix
// (G§2, "a fraction of implementation budget"). A fraction of 1 or more is
// refused: the per-run cap stays the ceiling whatever a stage is given (G6).
type StageBudget struct {
	Implement float64 `yaml:"implement"`
	Review    float64 `yaml:"review"`
	Fix       float64 `yaml:"fix"`
}

// StageTokens is a stage's token ceiling, in tokens.
type StageTokens struct {
	Implement int64 `yaml:"implement"`
	Review    int64 `yaml:"review"`
	Fix       int64 `yaml:"fix"`
}

// StageTimeout is a stage's own wall-clock ceiling. The run's own
// timeouts.stage still bounds it (T7.6).
type StageTimeout struct {
	Implement Duration `yaml:"implement"`
	Review    Duration `yaml:"review"`
	Fix       Duration `yaml:"fix"`
}

// Policy is the block as the merge reads it. A nil receiver (a file that
// writes no governance: block) is the zero policy.Governance, which sets no
// limit and so leaves the ceiling alone.
func (g *Governance) Policy() policy.Governance {
	if g == nil {
		return policy.Governance{}
	}
	return policy.Governance{
		ReviewRatio:      g.ReviewRatio,
		ReviewFloorCalls: g.ReviewFloorCalls,
		MaxSubagents:     g.MaxSubagents,
		StageBudget: policy.StageBudget{
			Implement: g.StageBudget.Implement, Review: g.StageBudget.Review, Fix: g.StageBudget.Fix},
		StageTokens: policy.StageTokens{
			Implement: g.StageTokens.Implement, Review: g.StageTokens.Review, Fix: g.StageTokens.Fix},
		StageTimeout: policy.StageTimeout{
			Implement: g.StageTimeout.Implement.Duration, Review: g.StageTimeout.Review.Duration,
			Fix: g.StageTimeout.Fix.Duration},
		Tiers: g.Tiers.Policy(),
	}
}

// Followup says who can steer a follow-up run on a Fugaro pull request
// (design §4.4, §6.1). A follow-up agent runs with the workflow's secrets
// and the model credential, so only the listed accounts' PR comments reach
// it. The zero value trusts no comment and refuses public repositories.
type Followup struct {
	// Trusted are the account IDs whose PR comments a follow-up acts on:
	// on GitHub the numeric user ID, on Bitbucket the account_id. Both
	// survive a rename, unlike a login or a nickname.
	Trusted []string `yaml:"trusted" json:"trusted"`
	// AllowPublic lets a follow-up run on a public repository, where
	// anyone can comment.
	AllowPublic bool `yaml:"allow_public" json:"allow_public"`
}

// GitAuthorFugaro and GitAuthorLauncher are the two values git.author may
// take: "fugaro" is a run's own identity authoring its commits, and
// "launcher" is the person who launched it (D604, D606). "" is neither of
// them and means the same as GitAuthorFugaro — the key absent, which is what
// every file written before the key said.
const (
	GitAuthorFugaro   = "fugaro"
	GitAuthorLauncher = "launcher"
)

// GitAuthors is git.author's closed vocabulary, the sentence a misspelling
// reads (Validate) and the list schemas/fugaro.schema.json's enum mirrors.
// The empty value is not in it: a file that spells it out is the key absent,
// and is accepted as such.
var GitAuthors = []string{GitAuthorFugaro, GitAuthorLauncher}

// Git describes the repository's git provider and pull request settings.
type Git struct {
	Provider   string     `yaml:"provider"`
	BaseBranch string     `yaml:"base_branch"`
	PR         PRSettings `yaml:"pr"`
	// Author is who a run's commits are authored by: GitAuthorLauncher, the
	// person who launched it as a stated claim (D604), or GitAuthorFugaro,
	// the run's own identity — the same as the key being absent, which is
	// what every repository has today (D606). It is the repository's own
	// opt-in and no other layer sets it: Scopes gives it InRepo alone, so a
	// project layer or a profile that writes it is refused for being out of
	// scope, and a repository decides for itself whose name goes into its
	// history.
	//
	// It selects a behaviour and mints no identity: the launcher fills the
	// address from its own local identity and writes it into the task
	// (internal/task's Spec.Author), which is what a fugaro at the release
	// that reads this key does with it (fugaro.yaml's git.author is gated on
	// gitAuthorSince, and the field on authorSince, in internal/cli).
	//
	// The json tag is what keeps an absent key out of the resolved config's
	// hash, as Rigor's and Governance's are: SHA256 marshals this struct
	// (resolve.go), so a string with no json name would write author: "" into
	// every repository's config and move the hash — and so the derived image —
	// of a file that did not change.
	Author string `yaml:"author,omitempty" json:"author,omitempty"`
}

// PRSettings are applied to every pull request Fugaro opens.
//
// Labels and Reviewers are applied only when a pull request is made ready:
// a draft carries neither (design §4.2a).
type PRSettings struct {
	Labels    []string `yaml:"labels"`
	Reviewers []string `yaml:"reviewers"`
	// EarlyDraft opens the draft pull request at the first checkpoint push;
	// false opens it only at finalize. A stage's own verify covers the change
	// since the last passing one and not the branch (TV2,
	// docs/in-run-targeted-verify), so with checkpoints off nothing opens it
	// before finalize. Unset means true (applyDefaults).
	EarlyDraft *bool `yaml:"early_draft"`
	// Checkpoints pushes a first run's new commits to its branch while a
	// stage runs, fast-forward only, so a container that dies keeps its
	// committed work. It is commit-triggered: a push within about a minute
	// of a commit (poll about 10 s, quiet 5 s, at most one push a minute),
	// at once at stage boundaries, with a 3-minute retry after a failure.
	// Independent of early_draft. Unset means true (see CheckpointsOn).
	Checkpoints *bool `yaml:"checkpoints"`
}

// EarlyDraftOn reports whether the draft pull request opens at the first
// checkpoint push rather than at finalize: true unless git.pr.early_draft is
// false. With checkpoints off it opens at finalize: a stage's own verify is
// no proof of the branch, so nothing else opens it earlier.
func (p PRSettings) EarlyDraftOn() bool { return p.EarlyDraft == nil || *p.EarlyDraft }

// CheckpointsOn reports whether a first run pushes its new commits while a
// stage runs: true unless git.pr.checkpoints is false.
func (p PRSettings) CheckpointsOn() bool { return p.Checkpoints == nil || *p.Checkpoints }

// Agent configures the Claude Code agent.
type Agent struct {
	Model        string  `yaml:"model"`
	ReviewRounds int     `yaml:"review_rounds"`
	MaxBudgetUSD float64 `yaml:"max_budget_usd"`
	Instructions string  `yaml:"instructions"`
	Review       string  `yaml:"review"`
	// Models picks a model per stage role; a role left out uses Model.
	Models ModelRoles `yaml:"models"`
	// Crafts picks each craft's model and access, the credential or pool its
	// calls go out on (docs/model-crafts/spec.md §3). It is additive: the keys
	// above keep their meaning until `fugaro update` migrates an installation
	// to this one and removes them (reconciliation MC4). A craft left out
	// inherits the craft it follows (Crafts.Inherited), and a craft whose
	// access it does not name takes the project's, which no repository file
	// can see.
	Crafts Crafts `yaml:"crafts"`
	// MaxOutputTokens limits one call's output per role; 0 is no limit.
	MaxOutputTokens RoleTokens `yaml:"max_output_tokens"`
	// MaxRunTokens limits a whole run's tokens; 0 is none. It can only
	// tighten the project's ceiling and the default branch's value.
	MaxRunTokens int64 `yaml:"max_run_tokens"`
	// FirstLineReview is whether a review by the coder's own model comes
	// before the senior review: auto (on only when a provider serves the
	// coder and not the reviewer), on or off.
	FirstLineReview string `yaml:"first_line_review"`
	// FirstLineRounds bounds the first-line review/fix cycles, apart from
	// ReviewRounds.
	FirstLineRounds int `yaml:"first_line_rounds"`
	// Levels holds each review level's own settings (L1.3, D722): which
	// model runs it, at which effort, whether it runs at all, and what it is
	// asked to focus on. It is config.ReviewLevels — the block the task's
	// review_levels carries and the project layer's defaults.agent.levels
	// carries again — so a setting means one thing wherever it is written.
	//
	// A nil level says nothing about it and leaves it to the layer below,
	// which is not the same as a level that is off (LevelSetting.Off, the
	// `none` key). The resolver (L3.1) reads the block as: levels.l2.model
	// wins over models.reviewer, levels.l1.model defaults to the coder's
	// model, and an explicit l1 entry — none or not — wins over
	// first_line_review.
	Levels ReviewLevels `yaml:"levels"`
	// AdversarialRounds is review level 3's round count: 1 to 10, unset (0)
	// meaning the run's rigor mode supplies it (rigor.AdversarialDefault,
	// the mode's own senior row). It is the level's one round knob — the
	// review of #1522 asked for exactly one, so the count is not a key of
	// each level — and a default rather than a ceiling, like ReviewRounds
	// and FirstLineRounds: a number the project layer says nothing about is
	// judged against the mode's own row, and the tighter of the two stands
	// (R20, RT2), inside the recipe's own bound of 10.
	AdversarialRounds int `yaml:"adversarial_rounds"`
	// ReviewStopFraction is the share of the run's total time budget after
	// which the review loop starts no further review or fix round and goes to
	// finalize (the owner's ruling of 2026-11-08): greater than 0 and at most
	// 1, unset (0) meaning DefaultReviewStopFraction. It is the stop rule's
	// time half — the other is the mode's rounds — and it is a fraction rather
	// than a duration because the budget it is a share of is the workflow's
	// own timeouts.total, which a project or a repository sets per workflow
	// (docs/in-job-review/reconciliation.md finding 20). A value of 1 stops
	// the loop only when the whole budget is spent, which is what a repository
	// that wants the old behaviour writes. Binaries before 0.22.0 refuse the
	// key (strict decoder), whatever it says, which is what the launch's own
	// gate judges the job image on (internal/cli's stopFractionSince).
	ReviewStopFraction float64 `yaml:"review_stop_fraction"`
	// Triage is whether the run's triage stage runs — the judge that weighs a
	// review round's findings before the fix round takes them (D1851) — where
	// the stage's own table has it at all: true, false, or nil for the
	// default, which is on. It is a pointer for the reason Layer.ABRate is
	// one: the key's absence and `triage: false` are two answers, and the
	// field cannot tell them apart otherwise.
	//
	// The stage is Startup's and Pro's alone (TriageOn, D1851), so `true`
	// turns nothing on in POC, Critical or Hotfix: there is no mode a key puts
	// the stage back into, and the switch can only ever take it away. The
	// repository is the only layer that may name it — config.Scopes gives the
	// key InRepo and nothing else, the refusal agent.compression carries, so a
	// project layer or a profile (the same launcher-writable bucket object)
	// cannot, and a task's own embedded layer cannot put the stage back after
	// the base branch turned it off. The owner's published policy node is the
	// other home (policy.Layer.Triage, merged tighter-only), read beside this
	// key from the base branch and never from the checkout. Binaries before
	// 0.23.0 refuse the key (strict decoder), whatever it says, which is what
	// the launch's own gate judges the job image on (internal/cli's
	// triageSince).
	Triage *bool `yaml:"triage,omitempty" json:"Triage,omitempty"`
	// ReviewAgainstTask is whether every review stage is given the task the
	// pull request was written for and asked whether the change does what it
	// asks (docs/review-against-task/): true, false, or nil for the default,
	// which is on. It is a pointer for Triage's reason: the key's absence and
	// `review_against_task: false` are two answers, and the field cannot tell
	// them apart otherwise.
	//
	// The repository is the only layer that may name it — config.Scopes gives
	// the key InRepo and nothing else, Triage's own refusal, so a project layer
	// or a profile (the same launcher-writable bucket object) cannot, and a
	// task's own embedded layer cannot turn the check off after the base branch
	// turned it on. The value is read from the **base** configuration and never
	// from the run's branch (R7), so a run's own agent cannot switch off the
	// review of its own work; a nil base configuration counts as on, the strict
	// direction. The owner's published policy node is the other home
	// (policy.Layer.ReviewAgainstTask, where `true` forces the check on and
	// `false` is a project-wide default off, D2935), read beside this key as a
	// separate gate. Binaries before 0.27.0 refuse the key (strict decoder),
	// whatever it says, which is what the launch's own gate judges the job
	// image on (internal/cli's reviewSpecSince).
	ReviewAgainstTask *bool `yaml:"review_against_task,omitempty" json:"ReviewAgainstTask,omitempty"`
	// WorkspaceBeat is whether a run that routed a kind of credential to its
	// workspace's credentials service keeps that service warm (R10, D2985):
	// true, false, or nil for the default, which is on. It is a pointer for
	// Triage's reason: the key's absence and `workspace_beat: false` are two
	// answers, and the field cannot tell them apart otherwise.
	//
	// The beat is the run's own (creds.WorkspaceBeatSetting, C2 carries the
	// key's spelling): the run posts a keep-warm request to the workspace's
	// service at the slip beat's cadence, so a service scaled to zero between
	// the calls the run pays for is warm when the next one arrives. Turning it
	// off is the owner's own doubt of D2985 rather than a safety setting — a
	// run that sends no beat is slower at a call, not less correct — so the
	// project layer and the repository both carry it, as they carry the run's
	// other behaviour keys. Binaries before 0.27.0 refuse the key (strict
	// decoder), whatever it says, which is what the launch's own gate judges
	// the job image on (internal/cli's workspaceBeatSince).
	WorkspaceBeat *bool `yaml:"workspace_beat,omitempty" json:"WorkspaceBeat,omitempty"`
	// Recipe names the task loop that follows implement
	// (docs/recipes/spec.md): a recipe in .fugaro/recipes/, the project's,
	// or the catalog's. "" is default. fugaro run --recipe wins over it.
	// Binaries before 0.5.0 refuse the key.
	Recipe string `yaml:"recipe"`
	// OAuthToken names the Claude account (claude_accounts in the local
	// config, ClaudeAccountNameRE) this workflow's subscription stages use;
	// "" is the repository's default account, the existing claude-oauth-token
	// secret (docs/named-oauth-tokens/spec.md). fugaro run --token wins
	// over it. A name must still be allowed for this repository
	// (AllowedClaudeAccounts), checked at launch, not here: Validate checks
	// the name's shape, and refuses the reserved name. Repo and override scope
	// only (Scopes): neither the project layer nor a profile may set it
	// (design §3 T2). A binary before 0.6.5 refuses the key (strict decoder).
	OAuthToken string `yaml:"oauth_token,omitempty" json:"OAuthToken,omitempty"`
	// Compression names the context-compression proxy this workflow's model
	// calls route through: "" (off, the default) or "headroom"
	// (docs/headroom-compression/spec.md). Reserved and refused (the plan's
	// P11): Validate knows the key and refuses every value with "not yet
	// implemented" rather than leaving a repository that tries it with a
	// strict-parse unknown-field error, so no run ever has the key set and
	// nothing reads this field yet. The lift is a later change that admits
	// "headroom" here and in schemas/fugaro.schema.json together. Once
	// implemented it is also refused together with a Vertex run — an ordinary
	// Validate rule (P9), since Resolve calls Validate on
	// the merged config, not on one raw file. The budget-gateway requirement
	// cannot live here, because no fugaro.yaml resolution knows the
	// installation's ceiling; the runner's bootstrap checks that instead.
	// Repo and override scope only (Scopes), for the reason agent.oauth_token
	// is: the project layer and a profile are the same launcher-writable
	// bucket object. Binaries before this key's release refuse it outright.
	Compression string `yaml:"compression,omitempty" json:"Compression,omitempty"`
}

// TriageOn reports whether the run's triage stage runs under mode: never in a
// mode whose own table has no such stage, and otherwise unless the repository
// wrote agent.triage: false. The two halves are one answer because the key is
// a switch and not a schedule (D1851): triage is Startup's and Pro's alone, so
// no repository file and no policy node can put the stage back into POC,
// Critical or Hotfix — the ceiling can only take it away.
//
// It is the rule in one place for the readers that have to agree on it: the
// runner's loop (which makes the call), `fugaro validate` and the launch's own
// report of what a run will do. The agent's own field is where the
// repository's answer lands (Resolve); the policy node's arrives beside it as
// policy.Effective.TriageOff, which the runner merges — a true there is not a
// way to put the stage back either.
func (a Agent) TriageOn(mode rigor.Rigor) bool {
	if !TriageMode(mode) {
		return false
	}
	return a.Triage == nil || *a.Triage
}

// WorkspaceBeatOn reports whether this run keeps its workspace's credentials
// service warm (R10, D2985): true unless agent.workspace_beat is false. The
// key is the run's own switch and nothing else decides it — no policy node and
// no ceiling carries it — because the beat's absence costs a cold start at a
// call and never a credential.
func (a Agent) WorkspaceBeatOn() bool { return a.WorkspaceBeat == nil || *a.WorkspaceBeat }

// ReviewAgainstTaskOn reports whether the repository's own configuration has
// every review stage checked against the task the pull request was written for
// (docs/review-against-task/, R7): false only when the key is written false,
// and true when it is absent — the default the spec asks for (§1).
//
// It is the repository's half of the answer and not the whole of it. The
// owner's published policy node arrives beside it as the runner's ceiling
// (RA8a), which reads this field as one gate of two: a published true forces
// the check on whatever this says, and a published false is a project-wide
// default off that this field's true overrides (D2935). The reader that has to
// agree on that order is internal/runner's reviewAgainstTaskOn; this method is
// what it asks for the file's own value, so no second reading of the pointer
// exists.
func (a Agent) ReviewAgainstTaskOn() bool {
	return a.ReviewAgainstTask == nil || *a.ReviewAgainstTask
}

// TriageMode reports whether mode is one of the two modes the triage stage
// runs in at all (D1851): Startup and Pro. The stage weighs the findings of a
// review round against what the task asked for, which is work the two modes
// that spend review rounds on a run's own output want and the others do not —
// POC and Critical judge findings by the mode's own table, and Hotfix's table
// blocks the ones the judge could move.
func TriageMode(mode rigor.Rigor) bool {
	return mode == rigor.Startup || mode == rigor.Pro
}

// First-line review settings (Agent.FirstLineReview).
const (
	FirstLineAuto = "auto"
	FirstLineOn   = "on"
	FirstLineOff  = "off"
)

// MaxFirstLineRounds is the most first-line review rounds a run may have.
const MaxFirstLineRounds = 3

// DefaultReviewStopFraction is the share of its time budget a run spends before
// it starts no further review or fix round, for a repository that configures
// none (config.Agent.ReviewStopFraction): four fifths, so the last fifth — the
// finalize reserve included — is what writes the record, opens the pull request
// and pushes it. It is a constant here and not in internal/rigor because it is
// a property of the run's budget rather than of a mode: every mode stops
// starting rounds at the same point, and only what each mode does with what is
// left differs (rigor.BlocksAtStop).
const DefaultReviewStopFraction = 0.8

// FirstLineOn reports whether the run has a first-line review: on, or auto
// with a coder a provider serves and a reviewer none does (an Anthropic
// coder gets none: same family, little to gain, a real cost).
func (a Agent) FirstLineOn(providers map[string]ModelProvider) bool {
	switch a.FirstLineReview {
	case FirstLineOn:
		return true
	case FirstLineOff:
		return false
	}
	return claimed(providers, a.ModelFor(RoleCoder)) && !claimed(providers, a.ModelFor(RoleReviewer))
}

// ModelRoles are the models of the stage roles.
type ModelRoles struct {
	Coder      string `yaml:"coder"`      // implement and fix
	Reviewer   string `yaml:"reviewer"`   // review
	Background string `yaml:"background"` // Claude Code's small background requests
	// Vision is the model a stage runs instead when its own model cannot read
	// an image (D2000, D2002, D2004). It is not a role: no stage is the vision
	// one, and the slot never falls back to agent.model, because a text-only
	// coder is exactly the model that must not answer an image. What makes a
	// model able to read one is its price row's image rate, so the slot carries
	// no flag of its own.
	//
	// The json tag is what Config.SHA256 hashes: a field without one changes
	// every configuration hash in the installation, for a key most files do not
	// set (the Agent.JobProfile precedent).
	Vision string `yaml:"vision" json:"vision,omitempty"`
	// Diagnose is the model a local diagnosis runs on (`fugaro troubleshoot`,
	// D1607). It is not a run's role either: no stage is the diagnose one, the
	// slot never falls back to agent.model — a diagnosis explains a failure
	// rather than doing a task, and what a repository runs its stages on is not
	// the model a person wants reading their log — and nothing applies a
	// default to it, because the built-in one (DefaultDiagnoseModel) is read by
	// the command that runs the diagnosis, so a file that writes no such key
	// keeps the configuration hash it had. The json tag is Vision's, for
	// Vision's reason.
	Diagnose string `yaml:"diagnose" json:"diagnose,omitempty"`
}

// RoleTokens is a per-call output limit for each role.
type RoleTokens struct {
	Coder    int64 `yaml:"coder"`
	Reviewer int64 `yaml:"reviewer"`
}

// Role is what a stage does, and so which model and limit it gets.
type Role string

const (
	RoleCoder    Role = "coder"
	RoleReviewer Role = "reviewer"
)

// StageRole is the role of a stage: implement, fix and review_first (the
// first-line review) are the coder, review (the senior one), adversarial
// (level 3's) and triage (the judge that weighs a review round's findings,
// D1851) the reviewer. An unknown stage is the coder.
//
// triage is the reviewer's for the reason MixedStageModel gives it the senior
// reviewer's model (D1848) and not a second answer beside that one: the role
// is what the runner's own ladder takes the stage's model, its output limit
// and its managed-settings role from (stageRole and stageModel,
// internal/runner), so a stage whose role said coder would be judged by rung 4
// on the coder's model — a provider model in a mixed run — and refused there
// as a stage the account cannot serve, while the launch, reading
// MixedStageModel, had admitted it.
func StageRole(stage string) Role {
	switch stage {
	case "review", "adversarial", "triage":
		return RoleReviewer
	}
	return RoleCoder
}

// IsReviewStage reports whether a stage reviews a change: the senior review,
// the first-line one and level 3's adversarial one. All three are handed the
// built review input (runner.reviewPromptWithInput) and all three are
// restricted the same way; they differ in whose model they run on, which is
// StageRole's business, not this one's.
func IsReviewStage(stage string) bool {
	return stage == "review" || stage == "review_first" || stage == "adversarial"
}

// IsResumableStage reports whether stage is one a resumed run can enter: the
// runner's two work stages, the review stages and the triage that follows one.
// The work and review stages are those whose whole state is what a pause record
// names — the session the branch was worked in, the checkout at the commit it
// pushed and the pull request's own diff — so entering one again carries the
// paused stage on rather than starting it afresh (R18). Triage is here for the
// same reason read one step out: its input is the review round's verdict and not
// a record, so the resumed run re-enters the review loop the pause was taken in,
// re-reads the branch and re-runs the triage on the round it buys — the paused
// work is carried on rather than started afresh, which is what a pause in it
// would otherwise cost. It is here and not in the runner so that the runner's own
// resumeStage and the credentials service's pause line cannot disagree about
// which stages a pause may return to: a stage that is not one of these is a pause
// this image could not pick up, whichever side reads the record.
func IsResumableStage(stage string) bool {
	return stage == "implement" || stage == "fix" || IsReviewStage(stage) || stage == "triage"
}

// ModelFor is the model of role r: models.<role>, else agent.model (a task's
// model override is applied to Models.Coder). "" means Claude Code's default.
func (a Agent) ModelFor(r Role) string {
	m := a.Models.Coder
	if r == RoleReviewer {
		m = a.Models.Reviewer
	}
	if m == "" {
		return a.Model
	}
	return m
}

// VisionModel is the model of the vision slot, "" when the run names none. It
// never falls back to agent.model: the slot is read exactly when a stage's own
// model cannot read an image, and the model that cannot is the one the fallback
// would answer with (D2003).
func (a Agent) VisionModel() string { return a.Models.Vision }

// MaxOutputFor is role r's per-call output limit, 0 for none.
func (a Agent) MaxOutputFor(r Role) int64 {
	if r == RoleReviewer {
		return a.MaxOutputTokens.Reviewer
	}
	return a.MaxOutputTokens.Coder
}

// PinnedModels are the four models a run under a budget charges through the
// gateway: the coder's, the reviewer's, the background model's and the vision
// model's, in the order PinPaths names them. An empty name is one the config
// pins to nothing (the agent's own default), so callers that judge a pin keep
// the empty entry rather than dropping it.
func (a Agent) PinnedModels() []string {
	return []string{a.ModelFor(RoleCoder), a.ModelFor(RoleReviewer), a.Models.Background, a.VisionModel()}
}

// Workflow is one buildable unit of the repository, such as a server or a web app.
type Workflow struct {
	// Profile names the project layer's profile this workflow starts from;
	// the workflow's own keys override it field by field. "" is none.
	// Binaries before 0.6.0 refuse the key.
	Profile string `yaml:"profile,omitempty"`
	// JobProfile names the project policy's job profile
	// (projectpolicy.Profile, design project-centric §4.1) this workflow
	// runs on: the Cloud Run job's shape — its provider, cpu, memory, task
	// timeout, secret mounts and admission list — selected by name from the
	// published policy. "" is the default, DefaultJobProfile.
	//
	// It is job_profile and NOT profile: profile: has named the project
	// layer's workflow template since 0.6.0 (internal/config/layer.go's
	// Profiles), and one key cannot carry both meanings — a layered
	// repository's `profile: server` would then also have to be a policy
	// profile called server, and `fugaro project policy publish` would
	// refuse every installation that uses a layer profile. The design's
	// §4.1 writes the selection as `workflows.<name>.profile`; this release
	// spells it job_profile, and the design needs the same one-word
	// correction (flagged for the plan's task 3.1 review).
	//
	// The json tag is what Config.SHA256 hashes: a field without one changes
	// every configuration hash in the installation — the goldens of
	// TestNoPolicyIsM9aBehaviour and TestCeilingOnlyPolicyGolden among them —
	// for a key most files do not set. It is omitempty, like every other
	// optional key here (the Agent.OAuthToken precedent).
	JobProfile string `yaml:"job_profile,omitempty" json:"job_profile,omitempty"`
	// Base is removed in 0.7.0: kept so Validate can refuse it with the
	// migration (MigrationDoc). Read the workflow's base kind through
	// BaseKind, which always returns BaseKind now.
	Base       string `yaml:"base"`
	Image      Image  `yaml:"image"`
	Dockerfile string `yaml:"dockerfile"`
	// ImageName names one entry of the project's image catalog (spec
	// project-image-catalog §Repo configuration item 2, D1155): the
	// repository pins that entry, and the tag-cover rule does not run for it.
	// It is one of the repository's catalog references, and a repository that
	// also sets its own image: or dockerfile: is refused (validateCatalogRef).
	//
	// It is image_name and NOT image:, which has named the build-customisation
	// block since 0.6.0 (F2): one key cannot carry both meanings, and a
	// spelled-apart name is what lets a repository's override and a catalog
	// reference be told apart in a refusal that names both.
	//
	// The json tags are what Config.SHA256 hashes (resolve.go): a file that
	// names no catalog entry must hash exactly as it did before the keys
	// existed, which omitempty is what gives.
	ImageName string `yaml:"image_name,omitempty" json:"image_name,omitempty"`
	// Needs lists the tags a job of this workflow needs (spec
	// project-image-catalog §Repo configuration item 3, D1155): the selection
	// picks the catalog entry with the fewest tags that covers every one of
	// them, over the union of the job's repositories (reconciliation §3.1).
	// A repository that names both an entry and tags pins the entry; the tags
	// are then only checked to warn (D1146).
	Needs     []string     `yaml:"needs,omitempty" json:"needs,omitempty"`
	Commands  Commands     `yaml:"commands"`
	Cache     []CacheEntry `yaml:"cache"`
	Secrets   []Secret     `yaml:"secrets"`
	Resources Resources    `yaml:"resources"`
	Timeouts  Timeouts     `yaml:"timeouts"`
	Rebuild   Rebuild      `yaml:"rebuild"`
	// Checkout is the retired clone/baked mode (D3440). It still loads: the
	// strict decoder reads it, and Validate still judges it, so a value that is
	// not one of the kinds is refused (validateCheckout). Resolve then drops it
	// from the merged tree (dropIgnoredKeys) and names it in the one warning
	// (IgnoredWorkflowKeys), so it decides nothing — the runner fetches a
	// usable baked copy or clones into a fresh directory, and whether to bake is
	// bake_repos' project-level answer. A workflow that writes no checkout
	// resolves to baked (applyDefaults; design generic-tool.md §2).
	Checkout string `yaml:"checkout,omitempty"`
	// wroteCheckout and wroteResources answer whether the repository's file
	// wrote the retired key and the resolution dropped it (IM1, F9): the one
	// warning names them beside the keys the workflow still carries. Resolve is
	// the only writer (setRepoOwn) and no decoder fills them — a workflow
	// decoded from the wire carries neither, so the warning they feed is built
	// where a file is resolved, which is where every caller prints it.
	wroteCheckout  bool
	wroteResources bool
	// Inputs caps what a launcher may attach to a run of this workflow
	// (design artifact-runs.md §4). Binaries before 0.8.0 refuse the key.
	Inputs Inputs `yaml:"inputs"`
	// AB is the A/B reviewer arm this workflow asks for (WorkflowAB, the
	// owner's ruling of 2026-11-16, docs/review-levels-ab-jobmax O12): the
	// review level a second run replays over this workflow's champion.
	//
	// It is a workflow key and not a top-level one, and the launch that
	// asks for the arm is fugaro run's own: an arm at a review slot is a
	// second run of the workflow's own review, and no CLI flag asks for it,
	// so a file that writes the key asks for it on every launch of that
	// workflow and a file that writes none is every workflow today. The
	// json tag is what Config.SHA256 hashes, so it is omitempty like every
	// other key a file may leave out: a file that asks for no arm hashes
	// exactly as it did before the key existed.
	AB *WorkflowAB `yaml:"ab,omitempty" json:"ab,omitempty"`
}

// Checkout values of a workflow (design generic-tool.md §2, G3;
// checkout: shared is design forge-authorship-images/shared-images.md §6,
// route A).
const (
	CheckoutBaked = "baked"
	CheckoutClone = "clone"
	// CheckoutShared runs a shared dependency-layer image — one image per
	// resolved dependency set, holding no repository's source — and clones
	// the repository's own source at launch. The kind exists because such
	// a job must be clone-shaped while still declaring the dependency-layer
	// keys a build honors, which the retired mode once refused.
	CheckoutShared = "shared"
)

// BaseKind is the base kind w builds on: always BaseKind, the one Fugaro
// base. A non-empty w.Base is a removed legacy value, refused by Validate.
func (w Workflow) BaseKind() string {
	return BaseKind
}

// DefaultJobProfile is the project policy profile a workflow that names none
// runs on (design project-centric §4.1). It is the one profile a published
// policy must define: internal/projectpolicy refuses a policy that carries a
// profiles block without it.
const DefaultJobProfile = "standard"

// JobProfileOrDefault is the policy profile w runs on: w.JobProfile, or
// DefaultJobProfile when it names none. One accessor, so the default cannot
// differ between the readers of the selection.
//
// A workflow that names no profile has nothing for the policy to refuse:
// internal/runner's checkJobProfile refuses an explicit name the published
// policy does not define (a policy that carries a profiles block must define
// the default, so the default is always defined where profiles exist, and a
// policy with no profiles block is one this release applies nothing from), and
// it reads the *default* through this accessor to compare it with the profile
// of the Cloud Run job the run is in. The readers that do need the default —
// that comparison, and the job layout Task 3.2 builds, which makes one Cloud
// Run job and one job service account per (profile, provider, account) — read
// it here, so the default is spelled in one place.
func (w Workflow) JobProfileOrDefault() string {
	if w.JobProfile == "" {
		return DefaultJobProfile
	}
	return w.JobProfile
}

// CatalogEntryOrDefault is the catalog entry w runs on when it names no entry
// of its own: w.ImageName, or the project's default entry. A workflow the
// project's workflow_images map points at another entry is named by that entry
// at the launch that reads the map; this is the config's own answer, for a
// reader that holds no policy (the warning below).
func (w Workflow) CatalogEntryOrDefault() string {
	if w.ImageName == "" {
		return DefaultCatalogEntry
	}
	return w.ImageName
}

// IgnoredWorkflowKeys is IM1's one warning (F9, R3): the retired workflow keys
// w still writes, decoded and ignored, in one line naming the job profile and
// the catalog entry the workflow runs on, and the remedy. It is catalog's
// IgnoredRepoKeys reworded, so `fugaro validate`, `fugaro update` and a run's
// own report print one sentence and never two.
//
// `checkout:` and `resources:` are the two the resolution drops off the
// workflow rather than leaving on it (dropIgnoredKeys), so whether the file
// wrote one is read from the flags setRepoOwn stamps: all five keys earn the
// one line (F9), not the three the workflow still carries. `rebuild:` is a
// retired key although it describes no image: it asks for a per-repository
// image to be rebuilt on a schedule, and a job that runs none has nothing for
// the rebuild to reach (D1900). The keys this file's own validation still
// judges are not refused here: the warning is about what the job ignores, and
// the file as written is judged where it stands.
func IgnoredWorkflowKeys(w Workflow) []string {
	var keys []string
	if !w.Image.IsZero() {
		keys = append(keys, "image:")
	}
	if w.Dockerfile != "" {
		keys = append(keys, "dockerfile:")
	}
	if w.wroteCheckout {
		keys = append(keys, "checkout:")
	}
	if w.wroteResources {
		keys = append(keys, "resources:")
	}
	if rebuildWritten(w.Rebuild) {
		keys = append(keys, "rebuild:")
	}
	if len(keys) == 0 {
		return nil
	}
	return []string{fmt.Sprintf(
		"retired keys ignored: %s — profile %s, entry %s; add it with `fugaro image add`",
		strings.Join(keys, ", "), w.JobProfileOrDefault(), w.CatalogEntryOrDefault())}
}

// rebuildWritten reports whether a workflow's rebuild: asks for anything the
// daily image check would act on. The block is compared with its own defaults
// rather than read as a whole, because a resolved workflow carries the
// defaults whether or not the file wrote them (applyDefaults): what this
// answers is "did a person write this key", which is what the warning is
// about.
func rebuildWritten(r Rebuild) bool {
	def := Rebuild{}.Defaults()
	return (r.Check != "" && r.Check != def.Check) ||
		(r.MaxAge.Set && r.MaxAge.Duration != def.MaxAge.Duration) ||
		(r.Lockfiles != nil && !*r.Lockfiles) ||
		(r.Base != nil && !*r.Base) ||
		len(r.Paths) > 0
}

// Rebuild says when the daily image check rebuilds the workflow's image
// (design §7.2). A change to image:, dockerfile: (or the file it names), base
// or image.setup always rebuilds, and can't be turned off: it makes the image
// wrong, not just stale.
type Rebuild struct {
	Check     string   `yaml:"check"`     // daily | off (off: rebuilt only by fugaro image build)
	MaxAge    Duration `yaml:"max_age"`   // rebuild an image older than this; 0 turns the age trigger off
	Lockfiles *bool    `yaml:"lockfiles"` // rebuild when a cache key file changed on the base branch
	Base      *bool    `yaml:"base"`      // rebuild when the base image's digest moved
	Paths     []string `yaml:"paths"`     // globs; a change under one on the base branch forces a rebuild
}

// DefaultMaxAge bounds how long a base image's security fixes wait until a
// published base image moves under the base trigger.
const DefaultMaxAge = 14 * 24 * time.Hour

// Defaults returns r with every field it leaves unset filled in: a daily
// check, a 14-day age limit, both the lockfile and base triggers on, and no
// extra paths. An explicit max_age of 0 is kept.
func (r Rebuild) Defaults() Rebuild {
	if r.Check == "" {
		r.Check = "daily"
	}
	if !r.MaxAge.Set {
		r.MaxAge = Duration{Duration: DefaultMaxAge, Set: true}
	}
	if r.Lockfiles == nil {
		t := true
		r.Lockfiles = &t
	}
	if r.Base == nil {
		t := true
		r.Base = &t
	}
	if r.Paths == nil {
		r.Paths = []string{}
	}
	return r
}

// Image customizes the workflow's generated derived image (design §7.2). The
// zero value means the base image's defaults.
type Image struct {
	// Node is removed in 0.7.0: kept so Validate can refuse it with the
	// migration (MigrationDoc).
	Node string `yaml:"node"`
	// JDK is removed in 0.7.0: kept so Validate can refuse it with the
	// migration (MigrationDoc).
	JDK   string   `yaml:"jdk"`
	Apt   []string `yaml:"apt"`   // extra system packages, installed as root
	Setup []string `yaml:"setup"` // extra RUN steps, run as fugaro in /work/repo after the warm-up
	// SkipBuildScripts makes a Node dependency warm-up (detected by content,
	// not by base kind: design base-image.md §4, decision B8) install
	// without running package lifecycle or build scripts, leaving those
	// builds to the workflow's build command (design §7.2).
	SkipBuildScripts bool `yaml:"skip_build_scripts"`
	// Tools are mise tools, name to version, written to the image's global
	// mise config for a repository without a mise config of its own (design
	// base-image.md section 4). The Fugaro base only.
	Tools MiseTools `yaml:"tools"`
	// KeyFiles are repository-relative paths — a file or a directory — the
	// dependency install reads and the lockfiles do not carry: the early
	// layer of the derived image checks them out before the source layer,
	// and a change to one of them rebuilds the image, exactly as a lockfile
	// change does (design §7.2). A repository that patches dependencies at
	// install time (patch-package, a vendored toolchain) declares them here;
	// validateImage refuses anything that could leave the repository or
	// match more than the path it names.
	//
	// The json tag keeps an absent key out of the resolved config's hash, as
	// Author's does: without it every repository's hash would gain
	// "KeyFiles":null and move.
	KeyFiles []string `yaml:"key_files" json:"key_files,omitempty"`
}

// IsZero reports whether the image block sets nothing.
func (i Image) IsZero() bool {
	return i.Node == "" && i.JDK == "" && len(i.Apt) == 0 && len(i.Setup) == 0 && !i.SkipBuildScripts && len(i.Tools) == 0 &&
		len(i.KeyFiles) == 0
}

// Commands are the repository's build and test commands, run through `sh -c`.
type Commands struct {
	Build string `yaml:"build"`
	Test  string `yaml:"test"`
	// Lint runs as the check step's gate command (design generic-tool
	// §1, G10); "" means the recipe may not name a check step over lint.
	Lint string `yaml:"lint"`
	// Fix is the check step's autofix command; it needs Lint, since the
	// gate runs fix, then lint, to judge whether the fix worked.
	Fix string `yaml:"fix"`
	// Render is a mode: artifact recipe's render command (design
	// artifact-runs.md §3): repository text, run once, in the checkout, as
	// the agent's user. "" means no recipe with a render step may run
	// against this workflow: the runner refuses one whose workflow leaves
	// it empty.
	Render string `yaml:"render"`
	// Probe is the artifact recipe's optional check on what it rendered:
	// one command, given the outputs directory and the names in its
	// environment. "" means the recipe's outputs.probe must be none.
	Probe       string       `yaml:"probe"`
	RerunFailed *RerunFailed `yaml:"rerun_failed"`
	Reports     []string     `yaml:"reports"`
	// Shards is test written as a list of shards at version 2 (test-shards
	// R1): each a named command run when its changed paths or launcher
	// variables match. It is nil for the list-of-lines form, which Test
	// carries alone. The field is never written by fugaro.yaml's decoder
	// directly — Commands.UnmarshalYAML sets it from the test node — so its
	// yaml tag is "-"; json omits it when nil, keeping a config without
	// shards hashing as it always has.
	Shards []Shard `yaml:"-" json:"Shards,omitempty"`
	// BuildShards is build written as a list of shards at version 2, set the
	// same way as Shards; Build then holds every shard joined, so a reader
	// that sees only Build never builds less.
	BuildShards []Shard `yaml:"-" json:"BuildShards,omitempty"`
	// items is the six commands as written before the join (Items): the list
	// of lines at version 2. It is nil for a version-1 file and for a command
	// written as a string, whose one item Items reads from the joined field.
	items map[string][]string
}

// RerunFailed builds a command that reruns specific tests: Command followed by
// Each once per failed test, with {id} replaced by the shell-quoted test ID.
type RerunFailed struct {
	Command string `yaml:"command" json:"command"`
	Each    string `yaml:"each" json:"each"`
}

// The values a cache entry's rollover may name (R2). An absent rollover means
// CacheRolloverMonth; CacheRolloverNone turns the period off.
const (
	CacheRolloverWeek  = "week"
	CacheRolloverMonth = "month"
	CacheRolloverNone  = "none"
)

// CacheEntry is a content-addressed dependency cache (restored and written back in M4).
type CacheEntry struct {
	Key   []string `yaml:"key"`
	Paths []string `yaml:"paths"`
	// Rollover is how often the entry's key rolls over: week, month or none.
	// "" is absent, which means month (RolloverOrDefault).
	Rollover string `yaml:"rollover"`
	// Warm is the one command that fetches what the entry holds, run on a miss
	// before the first stage; a 0 exit writes the archive. "" is unset.
	Warm WarmCommand `yaml:"warm"`
	// Shards names the test shards that use the entry: it is restored just
	// before the first of them runs, not at bootstrap. Nil restores at bootstrap.
	Shards []string `yaml:"shards"`
}

// WarmCommand is a cache entry's warm as the runner runs it: the joined text of
// the command-lists decoder (a string at version 1, a list at version 2).
type WarmCommand string

func (w *WarmCommand) UnmarshalYAML(node *yaml.Node) error {
	items, err := commandItems(node)
	if err != nil {
		return err
	}
	*w = WarmCommand(joinCommand(items))
	return nil
}

// RolloverOrDefault answers the entry's rollover with its default applied: an
// entry that sets none rolls over monthly (R2).
func (c CacheEntry) RolloverOrDefault() string {
	if c.Rollover == "" {
		return CacheRolloverMonth
	}
	return c.Rollover
}

// Secret maps a logical secret name to the environment variable it is exposed
// as, and says whether the value should reach the run as a file rather than as
// the variable's own content (D3327).
//
// File is the repository's declaration that the value is one a tool insists on
// reading from a path (a credential file rather than an environment variable).
// The variable named by Env is set all the same and receives the path the value
// was written to, which is why a file secret names its Env exactly as an
// ordinary one does. It changes nothing about what the run may reach: a file is
// treated as the environment secret it stands in for — present for a coding
// run's stages, never written in an independent review run, removed at run end
// (F19, G3; the writing half is IS2's, internal/runner).
type Secret struct {
	Name string `yaml:"name"`
	Env  string `yaml:"env"`
	File bool   `yaml:"file"`
}

// AnthropicSecret is the logical secret that holds the Anthropic API key. It
// is the one secret a job may go without: it is mounted whenever the secret
// has a version, and a run whose models all route through providers needs
// none (design docs/project-centric/spec.md §6.1).
const AnthropicSecret = "anthropic-api-key"

// MissingAnthropicKey is what a call that needs Anthropic gets when no key is
// stored: the gateway refuses the call with it, and the agent's environment
// refuses to start without one in the one case where the gateway can't say so
// (the budget is off: there is no gateway, and every call goes to Anthropic).
// One text, so
// the two cannot say different things, and both name the fix that actually
// works: store a key and rerun `fugaro update` (the mount is planned at
// deploy), or route the model through a provider.
//
// The third sentence is the SHARED PROJECT JOB's, whose mount is not this
// remedy's to restore: a profile whose switch is on mounts no Anthropic key at
// all (config.SharedJobServedClasses, B5.7), so a run of one cannot be fixed
// from a checkout's secrets and a re-apply of its root — the credential it is
// served with is the installation's credentials service's to hand it, and what
// the service holds for the project is the key `fugaro creds set` stores.
// Saying so is the difference between a reader who fixes the run and one who
// reruns the same update twice.
const MissingAnthropicKey = "no Anthropic API key is stored, so this call cannot go to Anthropic: store one with `fugaro secrets set anthropic-api-key` and rerun fugaro update, or route the model through a provider. A run on a shared project job mounts no key of its own where its profile is served by the credentials service: there the key the service hands back is the project's own (`fugaro creds set anthropic-api-key`), and a job of a profile the service does not serve yet is put on it from one of the profile's repositories (`fugaro update` in its checkout)"

// BitbucketSecret is the logical secret that holds a Bitbucket credential:
// normally a repository access token, issued for one repository and unusable
// for any other, though an operator who holds one workspace or project access
// token instead stores that one for the project (docs/git-providers.md). It is
// the one reserved name D2's project-scope default leaves out, so
// `fugaro secrets set` and init's secrets stage store it in the repository's
// own copy unless the owner's local config allow-lists a repository for it
// (config.PerRepositorySecret, owner ruling of 2026-10-15; the workspace or
// project token is D461/D464 of 2026-10-27).
const BitbucketSecret = "bitbucket-token"

// BitbucketTokenSep is the separator of the bundle's Bitbucket token FAMILY
// (D2350): a DOUBLED dash between the legacy key and the token's name, so that
// the family's keys are a spelling the account-name rule cannot produce (R13).
// A single dash would spell claude-oauth-token-bitbucket-token-ci, which is a
// legal account today, and admitting one name in two families is exactly what
// the loader refuses a document over.
const BitbucketTokenSep = "--"

// BitbucketTokenPrefix is what every key of the family starts with.
const BitbucketTokenPrefix = BitbucketSecret + BitbucketTokenSep

// ValidBitbucketTokenName reports whether name is a name a Bitbucket token of
// the family may have. It is the rule a Claude account's name is held to — the
// regex AND MaxClaudeAccountNameLen, which the regex alone does not carry — and
// it is deliberately that rule rather than a second one: one name shape for
// every name this platform derives, and a whole-key length the published schema
// can state as a single number.
func ValidBitbucketTokenName(name string) bool {
	return len(name) <= MaxClaudeAccountNameLen && ClaudeAccountNameRE.MatchString(name)
}

// BitbucketTokenKey answers the bundle key of the Bitbucket token named name:
// config.BitbucketSecret, the doubled dash and the name (D2350, R13). "" is a
// name the family may not hold, which is a refusal and never a key that falls
// back to the legacy credential's.
//
// The key is the token's NAME everywhere the platform speaks of it (R5), never
// the bare suffix: the suffix would be a name the model account family could
// also spell, and one name meaning two credentials is what the audit line
// cannot survive.
func BitbucketTokenKey(name string) string {
	if !ValidBitbucketTokenName(name) {
		return ""
	}
	return BitbucketTokenPrefix + name
}

// BitbucketTokenAccount reads a name back out of a member of the family's
// bundle key, which is BitbucketTokenKey's inverse. ok=false is a key that is
// not one of the family's — the legacy key among them, which is its own
// credential and not a member with an empty name.
func BitbucketTokenAccount(key string) (string, bool) {
	name, found := strings.CutPrefix(key, BitbucketTokenPrefix)
	if !found || !ValidBitbucketTokenName(name) {
		return "", false
	}
	return name, true
}

// ReservedSecrets are the logical secret names the platform itself mounts,
// mapped to the variable each one becomes. A workflow's secrets may not
// reuse them (design §5.1, §6.1).
var ReservedSecrets = map[string]string{
	BitbucketSecret:    "FUGARO_BITBUCKET_TOKEN",
	GitHubAppKeySecret: "FUGARO_GITHUB_APP_PRIVATE_KEY",
	ClaudeOAuthToken:   "CLAUDE_CODE_OAUTH_TOKEN",
	AnthropicSecret:    "ANTHROPIC_API_KEY",
}

// CodexOAuthToken is reserved for the Codex harness's OAuth credential but is
// deliberately NOT in ReservedSecrets: this map is the names the platform
// itself *mounts*, each with the variable it becomes, and nothing mounts a
// Codex credential yet. What the name needs now is to be refused wherever a
// secret name is accepted or written (CodexOAuthSecret), which is a different
// question from this one — and an entry here would claim a mount, a project
// job variable and a project-scope default that do not exist.

// Resources are the task resources for the workflow's job. The backend checks them against its own limits (Cloud Run: gcp.CheckResources).
type Resources struct {
	CPU    int    `yaml:"cpu"`
	Memory string `yaml:"memory"`
}

// DefaultProfileTimeoutClass is the task timeout class a profile that names
// none is read and written with. Six hours is the class the docs, the fixtures
// and every profile an operator has carry, and it is the value internal/cli's
// defaultProfileTimeoutClass writes where `fugaro update` creates a profile.
//
// It exists because the key is on its way out and a profile must not stop
// stating it before the release that reads profiles without it (F8, F22 —
// docs/job-model/reconciliation.md): release N writes timeout_class for every
// profile it publishes, so a release N−1 reader — whose validTimeoutClass
// refuses a profile naming no class — validates the policy of an installation
// that has not updated.
const DefaultProfileTimeoutClass = "6h"

// JobProfile is the shape of one project job (design project-centric §4.1):
// what Cloud Run fixes per job and one workflow's selection picks by name.
// It is declared once, here, and carried in two documents — the operator's
// config file (localcfg.Config.Profiles) and the project policy
// (projectpolicy.Profile, which embeds this type) — so the two cannot drift.
//
// A profile is cpu and memory (docs/job-model/spec.md item 1). The other five
// keys are retired: timeout_class, provider, secrets, allow_repos and
// claude_accounts describe the job per (profile, provider, account) that this
// shape grew around, and the job becomes (profile, catalog entry) with the
// run's own timeouts.total as the bound. Until that switch lands this release
// still reads the provider (it names the job and the git credential the job
// holds) and the class (the job's task timeout) — and it keeps WRITING all
// five at their current or default values for as long as a release N−1 reader
// is out there, which is what WithRetiredDefaults is for.
//
// CPU and Memory are the same two fields Resources carries, and Cloud Run's
// own limits are checked against them (internal/backend/gcp.CheckResources):
// a profile naming a job the API would refuse must be refused here, where the
// operator can see it. TimeoutClass is the task timeout, a duration in Go
// syntax ("90m", "6h") through the same spelling timeouts.total uses; it
// becomes the job's task timeout — plus backend.TaskTimeoutSlack, the same
// sum internal/infra deploys the job with — so Cloud Run's 168h ceiling
// applies to the sum, which is what projectpolicy.validTimeoutClass bounds.
// A profile that names none is not refused: it reads and writes
// DefaultProfileTimeoutClass.
// Secrets are logical secret NAMES the job mounts, never values — the policy
// node is readable by every run token. AllowRepos is the profile's admission
// list (design §4.1): the key absent means the project's allow_repos applies,
// and a key written with no repository under it is refused (localcfg, from
// allowReposWritten) rather than read as the same statement — a blank list
// would widen the profile to the project's enrollment, and admission is the one
// thing a profile's list must never widen.
//
// The provider is not optional (finding 4): one job serves one provider,
// because the provider is part of the slug, the job's identity and the git
// credential the job holds.
type JobProfile struct {
	Provider     string   `yaml:"provider" json:"provider"`
	CPU          int      `yaml:"cpu" json:"cpu"`
	Memory       string   `yaml:"memory" json:"memory"`
	TimeoutClass string   `yaml:"timeout_class" json:"timeout_class"`
	Secrets      []string `yaml:"secrets,omitempty" json:"secrets,omitempty"`
	AllowRepos   []string `yaml:"allow_repos,omitempty" json:"allow_repos,omitempty"`
	// ClaudeAccounts are the Claude accounts this profile serves, by name
	// ("default" for the unnamed claude-oauth-token, or a name of the local
	// config's claude_accounts block). An empty list is the profile that
	// serves no account, which is every profile today.
	//
	// It is a NEW field rather than a secrets: entry, and that is the point
	// (design project-named-oauth-tokens §4.1, D4): a Claude OAuth token is
	// never something an operator lists among a profile's mounts — the
	// secrets: refusal for one stays in force, unchanged
	// (projectpolicy's isClaudeOAuthSecret) — and the deployer adds the one
	// mount an account's job carries. So this field names an ACCOUNT, and the
	// job it selects is one per (profile, provider, account): the account
	// decides which job a run lands on, and the job's own service account is
	// the only thing that may read that account's token (D2).
	//
	// What it does not say is which repositories the token may be used by:
	// that is the account's own allow_data_to in the local config, and the
	// policy's accounts.<name>.allow_repos derived from it. A profile that
	// names an account admits only repositories that account covers, which
	// publish and `fugaro update` refuse to violate (§4.1's subset rule).
	ClaudeAccounts []string `yaml:"claude_accounts,omitempty" json:"claude_accounts,omitempty"`
	// allowReposWritten records that the document gave allow_repos at all. It
	// exists because a key written with nothing under it (`allow_repos:`, or
	// `~`, with every entry commented out) decodes to the same nil slice as an
	// absent key, and the two mean opposite things here: absent is "the
	// project's allow_repos applies", written is a list the operator wrote and
	// left empty. Only the mapping node can tell them apart (UnmarshalYAML),
	// the way ModelProvider.allowDataToWritten does for allow_data_to.
	allowReposWritten bool
}

// jobProfileType is JobProfile's own type name, for the unknown-field refusal
// below: UnmarshalYAML has to build the message yaml.v3's strict mode would
// have built, and that mode names the type it was decoding into.
var jobProfileType = reflect.TypeOf(JobProfile{})

// jobProfileKeys are the yaml keys a profiles entry accepts, read from the
// struct's own tags so a new field is picked up without a second list (the
// same thing providerKeys does for a providers entry).
var jobProfileKeys = func() map[string]bool {
	out := map[string]bool{}
	t := reflect.TypeOf(JobProfile{})
	for i := range t.NumField() {
		if tag, _, _ := strings.Cut(t.Field(i).Tag.Get("yaml"), ","); tag != "" && tag != "-" {
			out[tag] = true
		}
	}
	return out
}()

// UnmarshalYAML decodes one profiles entry, and refuses a key it does not know.
// That second job is normally the decoder's own (Decoder.KnownFields), but
// known fields are a property of a Decoder while decoding through a Node — the
// only way to see a key that was written with nothing under it — is always
// lenient, so the check is repeated here, with the same message.
func (p *JobProfile) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.MappingNode {
		return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: a profile must be a mapping of field to value", node.Line)}}
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if k := node.Content[i]; !jobProfileKeys[k.Value] {
			return &yaml.TypeError{Errors: []string{fmt.Sprintf("line %d: field %s not found in type %s", k.Line, k.Value, jobProfileType)}}
		}
	}
	type plain JobProfile // no methods: decodes the fields without recursing into this one
	var v plain
	if err := node.Decode(&v); err != nil {
		return err
	}
	// The profile is read with the retired keys at their default values: a
	// reader of this config takes the class straight off it (internal/infra's
	// ProjectJobs parses it to build the job, internal/cli's launcher to override
	// its timeout), so a profile that names none must not read as "" — and the
	// node this config publishes carries what a release N−1 reader needs.
	*p = JobProfile(v).WithRetiredDefaults()
	// A null value is short-circuited by yaml.v3 before any unmarshaler sees
	// it, so the key's presence is read off the node itself: written with
	// nothing under it is not the same state as absent.
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == "allow_repos" {
			p.allowReposWritten = true
			break
		}
	}
	return nil
}

// AllowReposWritten reports whether the document gave allow_repos at all, so a
// reader can refuse a written list with nothing in it instead of reading it as
// the absent key (localcfg, and projectpolicy's node-side check for the same
// value written as JSON).
func (p JobProfile) AllowReposWritten() bool { return p.allowReposWritten }

// WithRetiredDefaults returns the profile with the retired keys at the values
// this release writes for a release N−1 reader (F8, F22). One key needs a
// value put back: timeout_class, which DefaultProfileTimeoutClass fills when
// the profile names none. The other four need nothing — provider is still
// required by release N's reader,
// so it is written at the value the profile names — and the three lists'
// absence IS their default, because the node refuses a list written with
// nothing in it.
func (p JobProfile) WithRetiredDefaults() JobProfile {
	if p.TimeoutClass == "" {
		p.TimeoutClass = DefaultProfileTimeoutClass
	}
	return p
}

// Timeouts bound a run (design §4.5).
type Timeouts struct {
	Total  Duration `yaml:"total"`
	Stage  Duration `yaml:"stage"`
	Verify Duration `yaml:"verify"`
	// Render bounds the render step alone (design artifact-runs.md §3);
	// unset means min(verify, total - finalize_reserve), computed in
	// applyDefaults beside the other three. The run's own deadline caps it
	// further.
	Render          Duration `yaml:"render"`
	FinalizeReserve Duration `yaml:"finalize_reserve"`
}

// The ceilings and defaults of a workflow's inputs: block (design
// artifact-runs.md §4, P6). MaxFiles, MaxBytes (per file) and MaxTotalBytes
// (the whole set) are what fugaro.yaml may ask for; a written 0 means the
// default, which the accessors below apply, so Validate can still tell a
// cap the file wrote from one it left out.
const (
	MaxInputFiles      = 64
	MaxInputBytes      = int64(1) << 30
	MaxInputTotalBytes = int64(4) << 30

	DefaultInputFiles      = 16
	DefaultInputBytes      = int64(256) << 20
	DefaultInputTotalBytes = int64(1) << 30
)

// Inputs caps what a launcher may attach to a run of this workflow: the same
// shape as a recipe's outputs block, with the launcher on the other side of
// the wire (design artifact-runs.md §4).
type Inputs struct {
	MaxFiles      int   `yaml:"max_files"`       // 0 means DefaultInputFiles
	MaxBytes      int64 `yaml:"max_bytes"`       // 0 means DefaultInputBytes; PER FILE
	MaxTotalBytes int64 `yaml:"max_total_bytes"` // 0 means DefaultInputTotalBytes; THE WHOLE SET
}

// MaxFileCount is how many files may be attached: MaxFiles, or
// DefaultInputFiles when the workflow did not write it.
func (i Inputs) MaxFileCount() int {
	if i.MaxFiles <= 0 {
		return DefaultInputFiles
	}
	return i.MaxFiles
}

// MaxFileBytes is the most one attached file may hold: MaxBytes, or
// DefaultInputBytes when the workflow did not write it.
func (i Inputs) MaxFileBytes() int64 {
	if i.MaxBytes <= 0 {
		return DefaultInputBytes
	}
	return i.MaxBytes
}

// MaxSetBytes is the most the whole set may hold: MaxTotalBytes, or
// DefaultInputTotalBytes when the workflow did not write it. The memory
// rule counts this beside the output set's doubled staging copy
// (runner.RecipeGateProblems).
func (i Inputs) MaxSetBytes() int64 {
	if i.MaxTotalBytes <= 0 {
		return DefaultInputTotalBytes
	}
	return i.MaxTotalBytes
}

// Duration is a time.Duration written in Go syntax, such as "90m" or "1h30m",
// optionally led by whole days, as in "14d" or "1d12h". Set records that the
// file gave a value, so an explicit 0 differs from an omitted field.
type Duration struct {
	time.Duration
	Set bool
}

var daysRE = regexp.MustCompile(`^([0-9]+)d(.*)$`)

// ParseDuration parses a duration the way fugaro.yaml writes one: Go syntax
// such as "90m" or "1h30m", optionally led by whole days, as in "14d" or
// "1d12h". It is the one parser for that spelling, so a duration accepted in
// one document is accepted in every document: the project policy's
// profile timeout_class is held to it too (projectpolicy.validTimeoutClass),
// where bare time.ParseDuration would refuse a "14d" the same installation
// accepts for timeouts.total.
func ParseDuration(s string) (time.Duration, error) {
	var days time.Duration
	rest, hasDays := s, false
	if m := daysRE.FindStringSubmatch(rest); m != nil {
		count, err := strconv.Atoi(m[1])
		// The rest must be unsigned: 1d-5h is not 19h.
		if err != nil || count > 36500 || strings.HasPrefix(m[2], "-") || strings.HasPrefix(m[2], "+") {
			return 0, fmt.Errorf("invalid duration %q (days lead an unsigned duration, as in 14d or 1d12h)", s)
		}
		days, rest, hasDays = time.Duration(count)*24*time.Hour, m[2], true
	}
	var v time.Duration
	if rest != "" || !hasDays {
		var err error
		if v, err = time.ParseDuration(rest); err != nil {
			return 0, fmt.Errorf("invalid duration %q (use Go syntax such as 90m or 1h30m, or days such as 14d)", s)
		}
	}
	return days + v, nil
}

// UnmarshalYAML parses a Go duration string, with an optional day count.
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	v, err := ParseDuration(n.Value)
	if err != nil {
		return fmt.Errorf("line %d: %w", n.Line, err)
	}
	d.Duration, d.Set = v, true
	return nil
}

// MarshalYAML writes the duration as UnmarshalYAML reads it, such as
// 1h30m0s, so a resolved config prints (fugaro config show) and re-reads
// as written.
func (d Duration) MarshalYAML() (any, error) { return d.Duration.String(), nil }

// Problem is one reason a fugaro.yaml is invalid.
type Problem struct {
	Path    string `json:"path,omitempty"`
	Line    int    `json:"line,omitempty"`
	Message string `json:"message"`
	// Code names a problem a caller may act on, so it need not read the
	// message; "" for the rest. It is not part of the JSON output.
	Code string `json:"-"`
}

// CodeProjectRequired is the Code of the problem of a fugaro.yaml with no
// project:.
const CodeProjectRequired = "project_required"

// String formats a Problem for human-readable output, such as `fugaro validate`'s
// default (non-JSON) mode.
func (p Problem) String() string {
	switch {
	case p.Path != "" && p.Line > 0:
		return fmt.Sprintf("%s (line %d): %s", p.Path, p.Line, p.Message)
	case p.Path != "":
		return p.Path + ": " + p.Message
	case p.Line > 0:
		return fmt.Sprintf("line %d: %s", p.Line, p.Message)
	default:
		return p.Message
	}
}

// Parse decodes fugaro.yaml strictly, applies defaults and validates the result.
// It returns either a config or the problems that prevented one.
func Parse(data []byte) (*Config, []Problem) {
	c, _, ps := Resolve(data, nil)
	return c, ps
}

// AgentOf reads the agent block out of a fugaro.yaml's own bytes, and says
// whether the file could be read at all.
//
// It is the repository's own block: both keys it carries are repository-scope
// (docs/named-oauth-tokens/spec.md T2 for agent.oauth_token, which no project
// layer may name, and layered-config.md for the agent's retired auth, whose
// layer a caller merges itself), so the file's bytes are the whole answer here
// and a file that
// needs a layer for something else still says what it says — which is why this
// reads the plain, strict decode and not Resolve, and why internal/cli can
// judge a launch on the fugaro.yaml at the ref the run checks out without
// resolving that run's whole config. Everything else is exactly as written.
//
// ok is false for bytes this Fugaro cannot read as a fugaro.yaml at all (a
// decode the strict reader refuses, an unknown field, a duplicate key): that is
// "cannot tell", which is not the same answer as "names no account" — and it is
// the answer a run whose own file is one of those gets too, since the runner
// resolves that same file with the same strict decode inside the job.
//
// The lifted keys (config.LiftedKeys) are the one thing here that is not
// exactly as written: they are dropped, as Resolve drops them, so a file whose
// agent block names a model the project owns reads the same here as it does in
// a run (R21). It is the same drop, on the same list — a file that has been
// migrated reads byte for byte as before.
func AgentOf(data []byte) (Agent, bool) {
	// The tree below is built from the bytes the version upgrade left, not
	// from the file's own (D3422).
	up, ps := upgradeVersion(data)
	if len(ps) > 0 {
		return Agent{}, false
	}
	c, ps := decodeBytes(up)
	if c == nil || len(ps) > 0 {
		return Agent{}, false
	}
	// The lifted keys are dropped here too, and this is the one reader of a
	// repository's file that never goes through Resolve (F25, R21): the block
	// handed back is the one a run uses, without the models a repository may no
	// longer choose, so a launcher judging a file at a ref it never checks out
	// cannot honour a key that file's own resolution drops.
	var doc yaml.Node
	if err := yaml.Unmarshal(up, &doc); err != nil {
		return Agent{}, false
	}
	tree, ps := docTree(&doc)
	if len(ps) > 0 {
		return Agent{}, false
	}
	cur := tree
	if dropped, notes := dropLiftedKeys(cur); len(notes) > 0 {
		cur = dropped
		if c, ps = decodeTree(cur); len(ps) > 0 {
			return Agent{}, false
		}
	}
	// The retired keys are dropped here too (X2): release 2 reads the agent's
	// auth and agent.oauth_token as ignored, so a launcher judging a file at a ref it
	// never checks out — and a run of any ref but the default branch — honours
	// neither.
	if dropped, notes := dropRetiredKeys(cur); len(notes) > 0 {
		if c, ps = decodeTree(dropped); len(ps) > 0 {
			return Agent{}, false
		}
	}
	return c.Agent, true
}

// RepoOf reads a fugaro.yaml's own bytes as the file writes them — the strict
// decode of the repository layer alone, with no defaults, no project layer and
// no key dropped — and says whether the file could be read at all.
//
// It is the one reader of a file's own text that honours the lifted keys, and
// the migration of those keys is why it exists (MG2, R21): Resolve and every
// reader built on it drop them, so a caller that has to MOVE a lifted key needs
// the value the file still writes. Every other reader wants what a run holds,
// which is a resolved config.
//
// ok is false for bytes this Fugaro cannot read as a fugaro.yaml at all — the
// strict decode's own refusal, an unknown field, a duplicate key — exactly as
// AgentOf and SecurityOf answer. The config is as written and is not validated:
// a file a run would refuse at load is a file no run of this repository exists
// for, and the lifted keys are still decoded by this release, so a caller reads
// a value rather than a refusal.
func RepoOf(data []byte) (*Config, bool) {
	c, ps := decodeRepo(data)
	if c == nil || len(ps) > 0 {
		return nil, false
	}
	return c, true
}

// decodeRepo decodes a fugaro.yaml, without defaults or validation: the
// repository layer alone, with today's line-numbered errors. The file's
// version is read first, so an older file is lifted to CurrentVersion in
// memory before the strict decode and a newer one is refused (D3422); a caller
// that has already upgraded the bytes calls decodeBytes instead.
func decodeRepo(data []byte) (*Config, []Problem) {
	up, ps := upgradeVersion(data)
	if len(ps) > 0 {
		return nil, ps
	}
	return decodeBytes(up)
}

// decodeBytes is the strict decode of a fugaro.yaml already at CurrentVersion.
func decodeBytes(data []byte) (*Config, []Problem) {
	// The retired agent auth key is dropped before the strict decode (RA20, F12):
	// the field is gone, so a document that still writes the key would be
	// refused here as an unknown field, and every caller of this decode —
	// resolve, AgentOf, RepoOf and SecurityOf (the credentials service's
	// workflow secrets and cli/security.go) — would refuse a file the migration
	// has not yet rewritten.
	dropped, ps := dropRetiredAuthBytes(data)
	if len(ps) > 0 {
		return nil, ps
	}
	data = dropped
	var c Config
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, []Problem{{Message: "file is empty"}}
		}
		return nil, yamlProblems(err)
	}
	// The strict decode reads 123 or true as the string "123"; a project
	// name is a YAML string, as ProjectOf (which the runner and the CLI
	// use) insists, so the two cannot disagree about a file.
	if _, err := ProjectOf(data); err != nil {
		return nil, []Problem{problemFromYAML(err.Error())}
	}
	if _, err := GCPProjectOf(data); err != nil {
		return nil, []Problem{problemFromYAML(err.Error())}
	}
	return &c, nil
}

var yamlLineRE = regexp.MustCompile(`^(?:yaml: )?line (\d+): (.*)$`)

func yamlProblems(err error) []Problem {
	var te *yaml.TypeError
	if errors.As(err, &te) {
		ps := make([]Problem, 0, len(te.Errors))
		for _, msg := range te.Errors {
			ps = append(ps, problemFromYAML(msg))
		}
		return ps
	}
	return []Problem{problemFromYAML(err.Error())}
}

// yamlValueRE is the quoted value yaml.v3 puts in a type error ("cannot
// unmarshal !!str `abc...` into config.Agent"). The tag before it is not
// always !!word: an explicit tag (!<tag:x,...>) stands in its own text, a
// fugaro.yaml's own, so it is stripped the same way. yaml.v3 percent-decodes
// a verbatim tag, so that text can itself hold a space (not just a control
// or bidi character showKey alone would catch), which is why the tag group
// is .+? (any character, lazily), not \S+: a fugaro.yaml may be somebody
// else's, so an error names the key and the type wanted, never what was
// there, whatever the tag looks like. The value group is greedy (.*, not
// .*?): a tag can also decode to text that itself contains "` into " (say,
// !<tag:x%20%60y%60%20into%20z>, decoding to "tag:x `y` into z"), and a
// lazy value group would stop at that first, fake "` into " inside the
// tag, leaving the real value past it unstripped. Greedy instead matches
// through to the last "` into " in the message, which is always the real
// one: the type name after it is ours, never the writer's, so it never
// itself contains that text.
var yamlValueRE = regexp.MustCompile("(?s)(cannot unmarshal .+?) `.*` into ")

func problemFromYAML(msg string) Problem {
	msg = yamlValueRE.ReplaceAllString(msg, "$1 into ")
	// An explicit tag's text is the writer's own and can hold anything a
	// YAML tag allows, including an escape sequence or a bidi override
	// character; showKey escapes it like any other untrusted text.
	msg = showKey(msg)
	if m := yamlLineRE.FindStringSubmatch(msg); m != nil {
		line, _ := strconv.Atoi(m[1])
		return Problem{Line: line, Message: m[2]}
	}
	return Problem{Message: strings.TrimPrefix(msg, "yaml: ")}
}

// SelectWorkflow returns the named workflow, or the only one when name is empty.
func (c *Config) SelectWorkflow(name string) (string, Workflow, error) {
	names := sortedKeys(c.Workflows)
	if name == "" {
		if len(names) == 1 {
			return names[0], c.Workflows[names[0]], nil
		}
		return "", Workflow{}, fmt.Errorf("fugaro.yaml defines %d workflows; pick one of %s", len(names), strings.Join(names, ", "))
	}
	w, ok := c.Workflows[name]
	if !ok {
		return "", Workflow{}, fmt.Errorf("fugaro.yaml has no workflow %q (have %s)", name, strings.Join(names, ", "))
	}
	return name, w, nil
}

func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}
