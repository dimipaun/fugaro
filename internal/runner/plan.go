package runner

import (
	"errors"
	"fmt"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rigor"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// planStep is one step of the run's loop after implement, with its rounds
// decided.
type planStep struct {
	Kind recipe.StepKind
	// Rounds is the step's rounds: F6's precedence where one of the layers
	// above the mode set a number, the mode's own row (rigor.DefaultRounds,
	// rigor.AdversarialDefault for level 3) where none did. The recipe's
	// bounds are what holds it.
	Rounds int
	// Precedence is the number F6's precedence agreed on, and 0 when nothing
	// set one — the layers above the mode, the recipe's max_rounds and the
	// task's override all having said nothing. The review step keeps it
	// because the mode's row is read again on every round (reviewRounds): a
	// mode a run raises between rounds supplies the rounds from then on, and
	// never reaches back to the ones already spent (D22).
	Precedence int
	// Bounce is review: {bounce: first_line} (recipe.Step.Bounce), copied
	// from the step: the senior review's, or the bounce the resolver inserts
	// level 3 with (O7).
	Bounce bool
	// FirstRounds is the plan's first-line rounds, copied onto the review
	// step when it bounces: 0 when the plan has no first_line step (level 1
	// off, or a recipe with no step for it and no insertion). A bounce with
	// FirstRounds == 0 behaves like a plain review step: there is no cheap
	// loop to bounce back to.
	FirstRounds int
	// HandOver is review: {hand_over: true} (recipe.Step.HandOver), copied
	// from the step: the senior loop ends the run at that review with the
	// round's verdict recorded, and buys no fix round after it — the
	// escalation's escalate recipe, which spends one coder pass and one
	// review and leaves what the review found to whoever reads the verdict
	// (E5). The parser admits the key on a review step alone.
	HandOver bool
}

// resolveLevels decides the run's three review levels (config.ResolveLevels,
// L3.1) and writes every level that runs into the run's own configuration, so
// the model a level names is the model its stage pins. It runs inside
// resolvePolicy, after applyRouting: the switch rewrites the pins a level is
// read off exactly as it rewrites the role slots, and level 1's answer is the
// coder's model, so the resolution has to see the IDs the switch left.
//
// The launcher resolves the same levels before it writes a task (L3.2), and
// this is the run's own half of it: a task written straight to the runs
// bucket, or replayed from an older one, meets the same refusals here — the
// owner's floor, the allowed_models list, the same-model rule, the
// provider-effort rule and the closed effort set (G1, D721, D725).
//
// The levels the run's own request forces on above the owner's floor are part
// of this resolution (securityForcedLevels, SC10, D1517): the task's
// `security: true` and the layer's always_level_3 are read here rather than
// after the run is under way, so the plan bootstrap builds already carries the
// adversarial step and nothing about the run changes under the agent's feet.
// A mode: review recipe is the one run the request cannot hold — the level has
// no step to run in — and there the force is dropped with a warning rather
// than failing the run (securityForcedLevels).
//
// A run with no mode resolves nothing: the mode is the resolver's first
// layer, and rigor.Known is false only for a run that never resolved one at
// all (a hand-built one; every real run's bootstrapRigor answers).
func (r *run) resolveLevels() error {
	levels, err := r.resolveLevelsForcing(r.securityForcedLevels())
	if err != nil {
		return err
	}
	r.levels = levels
	return nil
}

// resolveLevelsForcing is resolveLevels with levels forced on above the owner's
// floor. It is both halves of level 3's forcing: resolveLevels' own resolution
// of a run that asks for it (securityForcedLevels, SC10) and the security
// escalation's re-resolution (security.go, D1507), where the run's diff matched
// a row of the list in force. Both require level 3 of the run exactly as the
// owner's floor requires a level — the same input, so the same refusals and the
// same Inserted answer, and the runner's plan then carries the step. They
// differ in when they are taken and in what happens to a refusal: bootstrap
// fails the run (the launcher is still there to be told), a seam warns and
// leaves the levels where they are (F9).
//
// A forced level is raise-only (D1517): the layers' off-switches for it are
// cleared rather than allowed to defeat it (forcedLevelsAreRaiseOnly below).
//
// It resolves and returns; it does not write the run's levels. A caller that
// cannot go on with the answer — a refusal the floor's own requirement met, a
// plan that would not hold it — leaves the run's levels where they are, which
// is what "the escalation never fails the run" needs (F9). force is nil for
// every run that asks for no level, which is then byte-for-byte the resolution
// this function had before either forcing existed.
func (r *run) resolveLevelsForcing(force []policy.Level) (config.Levels, error) {
	mode := r.reachedRigor()
	if !rigor.Known(mode) {
		return config.Levels{}, nil
	}
	// A shadow run resolves against the champion's coder: level 1's own
	// answer is read off the coder's model (Agent.FirstLineOn), and the two
	// arms' stage sets have to be the same one or their records are not
	// comparable (D555). applyLevels resolves against the run's own
	// configuration, which after applyChallenger is the arm's, so the coder
	// is put back for the call and restored after it.
	arm := ""
	if r.shadow {
		arm, r.cfg.Agent.Models.Coder = r.cfg.Agent.Models.Coder, r.championCoder
	}
	in := config.LevelInputs{
		Mode:           mode,
		Floor:          r.policy.ReviewFloorFor(mode, r.layersRigor),
		Task:           r.spec.ReviewLevels,
		Recipe:         r.rcp,
		CatalogDefault: r.derived,
	}
	if len(force) > 0 {
		// Cloned: ReviewFloor hands out the policy's own slice, and appending
		// to it would write the forced levels into the merged policy.
		in.Floor = append(slices.Clone(in.Floor), force...)
		in.Config, in.Task = r.forcedLevelsAreRaiseOnly()
	}
	levels, warns, err := r.applyLevels(in)
	if r.shadow {
		r.cfg.Agent.Models.Coder = arm
		if levels.L1.On && levels.L1.Model == r.championCoder {
			// The level's model was the coder's own default, so it is this
			// arm's coder: level 1 runs in the coder's slot, and the arm's
			// coder is the challenger.
			r.setLevelModel(policy.LevelL1, arm)
		}
	}
	for _, w := range warns {
		r.d.Log.Warn("review levels: "+w.Message, "level", string(w.Level))
	}
	if err != nil {
		return config.Levels{}, fmt.Errorf("review levels: %w", err)
	}
	return levels, nil
}

// forcedLevelsAreRaiseOnly is the configuration and the task block with review
// level 3's off-switch cleared, for a forced resolution: the run's own request
// that it be at the strongest level (securityForcedLevels, SC10) and the
// escalation's re-resolution when its diff matched (security.go) alike.
//
// The forced level is raise-only — D1517's rule for the request and for the
// escalation's row alike, and the reason `security: false` changes nothing — so
// a layer's `none` for level 3 is not a veto on it. D722 refuses a floored level
// a layer turned off, and that refusal is the launcher's: it is raised where the
// person who wrote the task can still be told to fix it. A forced resolution is
// not that refusal: at the escalation's seams the launcher is gone and the run's
// own classification is what decides (D1510), and the run's own request is the
// one statement that only turns the level on, so the switch is cleared rather
// than allowed to defeat a requirement the owner's list made. The escalation
// says so where it can be read: in the log and in the record's own member
// (security.go).
func (r *run) forcedLevelsAreRaiseOnly() (*config.Config, *config.ReviewLevels) {
	cfg := *r.cfg
	cfg.Agent.Levels.L3 = levelThreeNotOff(cfg.Agent.Levels.L3)
	task := r.spec.ReviewLevels
	if task == nil {
		return &cfg, nil
	}
	block := *task
	block.L3 = levelThreeNotOff(block.L3)
	return &cfg, &block
}

// levelThreeOff reports whether a layer's level 3 block writes the level's
// off-switch: `none: true`, or the literal `model: none`, which config's own
// levelOff reads the same way.
func levelThreeOff(l *config.LevelSetting) bool {
	return l != nil && (l.Off || l.Model == config.NoneModel)
}

// levelThreeNotOff is l with that switch cleared, and l itself when it was not
// off, so a layer that named the level a model still names it.
func levelThreeNotOff(l *config.LevelSetting) *config.LevelSetting {
	if !levelThreeOff(l) {
		return l
	}
	out := *l
	out.Off = false
	if out.Model == config.NoneModel {
		out.Model = ""
	}
	return &out
}

// buildPlan derives the run's plan from its recipe and the levels it has
// resolved and writes it to the run. It is the one place the plan is built, so
// the escalation's rebuild (security.go) and bootstrap's first build cannot
// drift apart.
func (r *run) buildPlan() error {
	plan, err := r.planFor(r.levels)
	if err != nil {
		return err
	}
	r.setPlan(plan)
	return nil
}

// setPlan commits a plan to the run and writes it to the record: the plan the
// runner runs and the plan a reader sees are one plan, and the second of them is
// the only place a level's cap survives — the resolution that produced it reads
// the recipe's text, the run's configuration and the mode, none of which the
// record keeps, so nothing else can replay it (V1.3). The escalation's rebuild
// (security.go) commits through here for that reason.
func (r *run) setPlan(plan []planStep) {
	r.plan = plan
	r.rec.Plan = planRecordOf(plan)
}

// planRecordOf is the plan as the record carries it. A plan of no steps records
// nothing rather than an empty block: the field is absent for a run that built
// none, so a reader cannot tell an empty plan from an unread one, and an empty
// plan is not a state the runner reaches — a recipe always holds at least the
// review step (recipe.Parse).
func planRecordOf(plan []planStep) *runstore.PlanRecord {
	if len(plan) == 0 {
		return nil
	}
	steps := make([]runstore.PlanStepRecord, 0, len(plan))
	for _, st := range plan {
		steps = append(steps, runstore.PlanStepRecord{Kind: string(st.Kind), Rounds: st.Rounds})
	}
	return &runstore.PlanRecord{Steps: steps}
}

// refreshPlanRounds rewrites the plan block's level 2 and level 3 rounds where
// the mode supplies them. setPlan writes the block once, at bootstrap, but a
// senior or an adversarial round is spent under the number the mode the run has
// reached supplies *then* (reviewRounds, adversarialRounds, D22), so a mode a
// round raises leaves the block behind: the loop would run up to five senior
// rounds at Critical while the record said Pro's three, and a reader would be
// shown a cap nobody ran under — `fugaro diagnose` printing "level l2: 5 of 3
// rounds" and the Run screen's bar drawn at 166.7% against a mark the level was
// never given (V1.3).
//
// It is called at every moment that raised the level (recordRigor) and nowhere
// else: a moment that resolves the level the run has already reached moves
// nothing. The step's own precedence is kept — a number a layer, the recipe or
// the task set is not the mode's to move — and level 1's step is left alone,
// because the first-line loop spends the plan's own st.Rounds and never re-reads
// the mode (runner.go, firstLine).
func (r *run) refreshPlanRounds() {
	if len(r.plan) == 0 {
		return
	}
	for i, st := range r.plan {
		switch st.Kind {
		case recipe.StepReview:
			r.plan[i].Rounds = r.reviewRounds(st)
		case recipe.StepAdversarial:
			r.plan[i].Rounds = r.adversarialRounds(st)
		}
	}
	r.rec.Plan = planRecordOf(r.plan)
}

// planFor is the plan the run's levels make of its recipe, checked. levels is
// a parameter rather than r.levels because the escalation builds a candidate
// plan from levels it has not committed to yet: a plan that does not hold them
// must leave the run's own plan untouched.
func (r *run) planFor(levels config.Levels) ([]planStep, error) {
	plan := planOf(r.rcp, levels, planAgent(r.cfg, r.reachedRigor()), r.spec.Overrides.ReviewRounds, r.reachedRigor())
	if err := checkPlan(r.rcp, levels, plan); err != nil {
		return nil, err
	}
	return plan, nil
}

// planAgent is the run's agent block as the plan reads its round numbers off
// it. A repository's round knob the project layer says nothing about is kept
// unjudged by the merge (RT1), so its baseline is the mode's own row and the
// tighter of the two stands (R3, R20, RT2): where the row is the higher number
// the repository's value stands down, and the plan then takes the row exactly
// as it takes it for a layer that wrote nothing — the step records the mode as
// the one that decided (Precedence 0), so a mode a round raises supplies the
// rounds remaining (reviewRounds, D22).
func planAgent(cfg *config.Config, mode rigor.Rigor) config.Agent {
	a := cfg.Agent
	a.FirstLineRounds = config.TightenRounds(cfg, "agent.first_line_rounds", a.FirstLineRounds, rigor.DefaultRounds(mode).Inner)
	a.ReviewRounds = config.TightenRounds(cfg, "agent.review_rounds", a.ReviewRounds, rigor.DefaultRounds(mode).Senior)
	a.AdversarialRounds = config.TightenRounds(cfg, "agent.adversarial_rounds", a.AdversarialRounds, rigor.AdversarialDefault(mode))
	return a
}

// stepLevel is which review level a step kind belongs to, false for a kind no
// level owns: a check step is the gate (gate.go), a digest step is the
// runner's own work (digest.go), and a mode: artifact recipe's plan and render
// are artifactHasPlan's.
func stepLevel(k recipe.StepKind) (policy.Level, bool) {
	switch k {
	case recipe.StepFirstLine:
		return policy.LevelL1, true
	case recipe.StepReview:
		return policy.LevelL2, true
	case recipe.StepAdversarial:
		return policy.LevelL3, true
	}
	return "", false
}

// levelOn is whether a resolved level runs.
func levelOn(levels config.Levels, l policy.Level) bool { return resolvedLevel(levels, l).On }

// levelStep is stepLevel's inverse: the recipe step a review level runs in, ""
// for a level the plan has no step for.
func levelStep(l policy.Level) recipe.StepKind {
	switch l {
	case policy.LevelL1:
		return recipe.StepFirstLine
	case policy.LevelL2:
		return recipe.StepReview
	case policy.LevelL3:
		return recipe.StepAdversarial
	}
	return ""
}

// recipeHasStep reports whether the recipe carries a step of kind.
func recipeHasStep(rcp *recipe.Recipe, kind recipe.StepKind) bool {
	if rcp == nil || kind == "" {
		return false
	}
	for _, s := range rcp.Steps {
		if s.Kind == kind {
			return true
		}
	}
	return false
}

// planRecipe is the recipe's steps as the run's resolved levels leave them: a
// level that does not run has its step dropped (L2.1's O7), and a level that
// runs and the recipe has no step for is inserted in the level's fixed place —
// level 1 before the review step, level 3 after it with bounce: first_line
// (ResolvedLevel.Inserted).
//
// A recipe that is not the loop is taken as written. A mode: review recipe
// allows exactly one review step and nothing else (recipe.Parse), so level 2's
// step is the one such a recipe carries however the mode's own row reads, and
// there is nowhere for level 1 or level 3 to join; dropping the review step
// instead would leave the plan with no review at all, which checkPlan refuses.
//
// A rebase recipe is taken as written for the same reason, one step further:
// its one step is the whole run (recipe.order refuses it beside any other), so
// there is no loop for a level to join and no review step for one to be held
// to — the branch it pushes is reviewed by a run of its own (G13, D2043).
//
// Neither level's step is inserted into a recipe whose review hands the run
// over (recipe.Step.HandOver, E5). After that review level 3's step is one the
// run would never walk — the recipe's own grammar refuses the pair outright
// ("hand_over ends the run at the review: no adversarial step may follow it",
// recipe.Parse), which an insert must not undo — and before it level 1's step
// is the inner loop such a recipe is defined without: one coding pass, one
// review pass of the model the recipe names, which is what the escalation's
// `escalate` is for on every mode, Critical included (where level 3's step is
// otherwise inserted by default) and with agent.first_line_review on (where
// level 1's is).
//
// Level 1's step is not inserted into a recipe that begins with the runner's
// own step either (digest, commit_reports): no coder wrote its files, finalize
// discards every fix, and the cheap loop's fix rounds would spend the clock the
// one senior review needs (#7121). Where level 2 is off (POC) the step stays:
// it is then the only review the run has.
func planRecipe(rcp *recipe.Recipe, levels config.Levels) []recipe.Step {
	if rcp.Mode != recipe.ModeImplement || recipe.UsesRebase(rcp) {
		return rcp.Steps
	}
	out := make([]recipe.Step, 0, len(rcp.Steps)+2)
	if levelOn(levels, policy.LevelL1) && resolvedLevel(levels, policy.LevelL1).Inserted && !recipe.UsesHandOver(rcp) && !(levelOn(levels, policy.LevelL2) && (recipe.UsesDigest(rcp) || recipe.UsesCommitReports(rcp))) {
		out = append(out, recipe.Step{Kind: recipe.StepFirstLine})
	}
	for _, s := range rcp.Steps {
		if lv, ok := stepLevel(s.Kind); ok && !levelOn(levels, lv) {
			continue
		}
		out = append(out, s)
	}
	if levelOn(levels, policy.LevelL3) && resolvedLevel(levels, policy.LevelL3).Inserted && !recipe.UsesHandOver(rcp) {
		out = append(out, recipe.Step{Kind: recipe.StepAdversarial, Bounce: true})
	}
	return out
}

// planOf turns the recipe and the run's resolved levels into the run's plan
// (docs/recipes/spec.md §6). Rounds come from the task's override, else the
// step's max_rounds, else agent.*, else the mode's own row (rigor.DefaultRounds,
// and rigor.AdversarialDefault for level 3) — a default the four layers above
// it set another number against, up or down, within the recipe's bounds, the
// repository's own number excepted: the project layer saying nothing about it,
// that one is judged against the row before it arrives (planAgent, R20, RT2)
// (the owner's ruling of 2026-10-31, which answers O3).
func planOf(rcp *recipe.Recipe, levels config.Levels, a config.Agent, reviewOverride *int, mode rigor.Rigor) []planStep {
	defaults := rigor.DefaultRounds(mode)
	var out []planStep
	var firstRounds int
	for _, s := range planRecipe(rcp, levels) {
		switch s.Kind {
		case recipe.StepFirstLine:
			set := a.FirstLineRounds
			if s.MaxRounds > 0 {
				set = s.MaxRounds
			}
			n := setRounds(set, defaults.Inner, recipe.MaxFirstLineRounds)
			firstRounds = n
			out = append(out, planStep{Kind: s.Kind, Rounds: n, Precedence: set})
		case recipe.StepReview:
			set := a.ReviewRounds
			if s.MaxRounds > 0 {
				set = s.MaxRounds
			}
			if reviewOverride != nil {
				set = *reviewOverride
			}
			out = append(out, planStep{Kind: s.Kind, Rounds: setRounds(set, defaults.Senior, recipe.MaxReviewRounds), Precedence: set, Bounce: s.Bounce, FirstRounds: firstRounds, HandOver: s.HandOver})
		case recipe.StepAdversarial:
			// Level 3's number is its own knob and the mode's own default for
			// the step (rigor.AdversarialDefault): the senior review's rounds
			// are not a fallback for it, since a mode's row is two numbers and
			// only one of them is the senior review's.
			//
			// The bound is recipe.MaxReviewRounds, and it is the recipe's own:
			// the parser applies that limit to every step but first_line
			// (recipe.parse), so a max_rounds an adversarial step carries is
			// never above the number setRounds holds it inside. A bound of its
			// own here would have to move with the parser's, and a smaller one
			// would clamp a step the recipe accepted in silence.
			set := a.AdversarialRounds
			if s.MaxRounds > 0 {
				set = s.MaxRounds
			}
			out = append(out, planStep{Kind: s.Kind, Rounds: setRounds(set, rigor.AdversarialDefault(mode), recipe.MaxReviewRounds), Precedence: set, Bounce: s.Bounce, FirstRounds: firstRounds})
		case recipe.StepRebase:
			// One round, and the round is the step: the conflicts are the only
			// work a model is asked about, and the step either finishes the run
			// or ends it refused (rebase.go). No knob reaches it — a rebase
			// recipe carries no options (recipe.order) — so the plan's number is
			// the one the runner runs, and what it bounds is a stage, not a loop.
			out = append(out, planStep{Kind: s.Kind, Rounds: 1})
		}
	}
	return out
}

// setRounds is one step's rounds: the number a layer above the mode set, or
// the mode's own row where none did, held inside the recipe's bound. 0 is the
// layers' "unset" — config.Validate refuses 0 nowhere but reads it as "the mode
// supplies this", and recipe.Step.MaxRounds uses 0 the same way — so a step
// whose set is 0 takes the mode's number and never runs no rounds at all, which
// checkPlan would refuse. A repository's number the project layer says nothing
// about arrives here already judged against the row (planAgent, R20, RT2), so 0
// is also what a number the row outbid reads as.
func setRounds(set, modeDefault, bound int) int {
	if set == 0 {
		set = modeDefault
	}
	return min(set, bound)
}

// reviewRounds is the rounds the next senior round is spent under: the number a
// layer, the recipe or the task set, or — where none of them did — the senior
// row of the mode the run has reached *now*. It is read on every round rather
// than fixed with the plan, because D22 resolves the mode again after each
// round that changed the tree: a mode a run raises between rounds supplies the
// rounds that remain and never reaches back to the ones already spent.
func (r *run) reviewRounds(st planStep) int {
	return setRounds(st.Precedence, rigor.DefaultRounds(r.reachedRigor()).Senior, recipe.MaxReviewRounds)
}

// adversarialRounds is reviewRounds for level 3's step: the mode's own
// adversarial default where nothing above it set a number, read again on every
// round for the same reason.
func (r *run) adversarialRounds(st planStep) int {
	return setRounds(st.Precedence, rigor.AdversarialDefault(r.reachedRigor()), recipe.MaxReviewRounds)
}

// requiredSteps are the loop steps a plan must carry, in order: the steps
// planRecipe built for the run's levels, with the kinds a planStep can be
// built from. A check step is the gate and a digest step the runner's own
// work, so neither is a step a plan could drop.
func requiredSteps(rcp *recipe.Recipe, levels config.Levels) []recipe.StepKind {
	var out []recipe.StepKind
	for _, s := range planRecipe(rcp, levels) {
		if _, ok := stepLevel(s.Kind); ok {
			out = append(out, s.Kind)
		}
	}
	return out
}

// checkLevelSteps is the contract planRecipe reads and cannot check: a level
// that runs and whose recipe has no step for it must be marked Inserted, or
// planRecipe leaves it out of the plan — and out of requiredSteps with it,
// since that walks planRecipe too — and checkPlan's comparison of the two
// would agree with itself. The level would then be one the launcher's gates
// promised and the run never held, which is what this file's guard exists to
// prevent.
//
// config.levels.inserts sets it for exactly this case, and nothing else in the
// run knows which step a level runs in: a resolution that stopped setting it
// would corrupt the plan in silence.
func checkLevelSteps(rcp *recipe.Recipe, levels config.Levels) error {
	if recipe.UsesRebase(rcp) {
		// A rebase recipe runs no level's step: the run puts a branch back on
		// its base and reviews nothing, and the levels are resolved above it
		// for the model configuration alone (a resolution is what writes the
		// run's own agent.* block). Every level would otherwise read as one the
		// plan dropped, which is the state this guard exists to refuse.
		return nil
	}
	for _, l := range []policy.Level{policy.LevelL1, policy.LevelL2, policy.LevelL3} {
		if !levelOn(levels, l) || resolvedLevel(levels, l).Inserted {
			continue
		}
		if kind := levelStep(l); recipeHasStep(rcp, kind) {
			continue
		}
		return fmt.Errorf("level %s is on and the recipe has no %s step for it, but the level is not marked inserted, so the plan would drop it", levelNames[l], levelStep(l))
	}
	return nil
}

// checkPlan refuses a plan that would silently drop a step the run's resolved
// levels require. The plan is what runs, so a step planRecipe built and planOf
// lost would be a review level the launcher's gates promised and the run never
// held — the outcome the recipe's own review step and the adversarialSince gate
// exist to prevent. It is a guard rather than a rule: planOf walks planRecipe's
// steps itself, and the comparison is what keeps the two from drifting apart.
//
// A plan with no review step at all is refused for the same reason the rule has
// always had — a run never skips the senior review it resolved, and every level
// that ran decided readiness on a round somebody held. A plan whose last step
// runs no rounds is refused because that is the same drop, one step later: the
// step is in the plan and never runs.
func checkPlan(rcp *recipe.Recipe, levels config.Levels, plan []planStep) error {
	if err := checkLevelSteps(rcp, levels); err != nil {
		return err
	}
	required := requiredSteps(rcp, levels)
	if len(required) == 0 {
		// A rebase recipe's plan is the rebase step and nothing else
		// (planRecipe takes such a recipe as written, and recipe.order leaves
		// it one step): it reviews nothing, so no level has a step here and
		// the review rule below does not apply to it. What is checked is that
		// the plan is still the one step the recipe named.
		if recipeHasStep(rcp, recipe.StepRebase) {
			if len(plan) != 1 || plan[0].Kind != recipe.StepRebase || plan[0].Rounds < 1 {
				return fmt.Errorf("a rebase recipe's plan is the rebase step alone and one round of it, got %d step(s): the run would put the branch on its base and do nothing more, or nothing at all", len(plan))
			}
			return nil
		}
		return errors.New("the plan has no review step at all: every review level the run resolved is off, so nothing would decide whether the pull request is ready")
	}
	if len(plan) == 0 {
		return fmt.Errorf("the plan has no steps and the run's levels require %d, so the run would skip one of them", len(required))
	}
	if n := len(plan); plan[n-1].Rounds < 1 {
		return fmt.Errorf("the plan's last step (%s) runs no rounds, so the run would skip it", plan[n-1].Kind)
	}
	if len(plan) != len(required) {
		return fmt.Errorf("the plan has %d step(s) and the run's levels require %d, so the run would skip one of them", len(plan), len(required))
	}
	for i, k := range required {
		if plan[i].Kind != k {
			return fmt.Errorf("the plan's step %d is %s where the run's levels require %s, so the run would skip it", i+1, plan[i].Kind, k)
		}
	}
	return nil
}
