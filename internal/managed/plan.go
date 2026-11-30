// Package managed is the managed-project apply path: the gate a plan written
// in a managed project passes before anything is applied (the plan's Task
// 1.0), and the steps that follow it.
//
// The gate is deterministic, and it is the whole of the decision. tf.Guard
// refuses a plan that would delete or replace anything the owner's own list
// does not name; the managed instantiation of tf.Cover refuses a plan outside
// the resource types, the grants, the roles and the attributes a managed
// project admits (design D61) — and, for a delete or a replace, it refuses the
// resource the change removes or creates unless that resource is one the
// allowlist admits, so an address on the owner's list never admits a resource
// nothing judged (D72/D74 — design rows, not a task number: the plan carries
// no task of its own for this rule). D1545 makes the managed gate audit-only
// for content: a refusal about WHAT a plan contains is recorded and warned
// rather than stopped (Verdict.Warnings), while the integrity refusals — the
// plan's own shape (D1549) and a removal of a data-bearing or unclassified
// type (D1551) — still refuse. The model's review is not part of it: it is
// advisory, recorded, and can only ever add a refusal (D60).
package managed

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The two gates, as a refusal records which half of the gate refused it.
const (
	guardGate = "guard"
	coverGate = "cover"
	// costGate is the cost list's (Task 1.3): the blocked attributes a plan
	// states, which tf.ManagedCostRefusals reads. The verdict is where they
	// are recorded — a blocked entry is a warning D1545 does not stop a plan
	// for, a flag-only entry is a Flag — and nothing else consumes them:
	// Task 3.1's apply reaches them only through Gate.
	costGate = "cost"
)

// Cover is the scope-and-attribute gate a plan in a managed project runs
// behind: the managed-project instantiation of tf.Cover, whose own fields are
// the GCP projects the plan's resources may live in, the IAM members the
// review listed, the region, the buckets, the registry and the billing account
// the review showed (internal/infra/tf/cover.go:127-154). Gate does not
// restate them, and that is the point: the cover a managed apply hands Gate is
// the instantiation, so Task 1.1's managed allowlist replaces the
// installation's without this file changing. tf.Cover satisfies this interface
// today, and the tests below use it for the paths that need no managed list.
//
// A nil Cover refuses every plan (see Spec.Cover): a gate whose second half
// was left out must not admit.
type Cover interface {
	NotCovered(p *tf.Plan, imports []tf.ImportKey) []string
}

// Spec is the managed project a plan is judged for, and what the gate judges
// it with.
//
// The region, the buckets, the registry and the billing account the review
// showed — and the GCP projects the plan's resources may live in — are the
// Cover's own inputs, because they are tf.Cover's (cover.go:127-154); the
// Spec carries the cover rather than restating them. Project and GCPProject
// are the managed project's own names, and Gate uses them to say which
// project's gate it was when Gate itself refuses or cannot read the plan.
type Spec struct {
	// Project is the managed Fugaro project's name, GCPProject its GCP
	// project ID.
	Project, GCPProject string
	// Cover is the scope-and-attribute gate of that project. A nil Cover
	// refuses every plan: a managed plan is admitted by the managed cover, or
	// by nothing.
	Cover Cover
	// AllowDelete is the owner's delete list: for each address they approved,
	// the identity of the object that was at it when they approved it (tf.
	// DeleteEntry, plan Task 6.3). It comes from the owner-written list at the
	// root of the project's runs bucket, read fail-closed by the caller
	// (infra/managed.AllowDelete), and never from the applying command's own
	// arguments: in a managed project an address the applying session passed is
	// refused rather than honoured, whatever the owner's list says (D72/D74,
	// and infra/managed.GuardAllowList is where that is enforced). An empty
	// list allows no delete and no replace at all, and so does an entry whose
	// identity is not the one the plan removes.
	//
	// Gate hands the same list to both halves of the gate (tf.GuardEntries and
	// the cover, which is told it through tf.Deletable), so the two cannot be
	// given different ones, and it is one half of the decision rather than the
	// whole of it: the resource is judged whatever its address is on this list
	// (D72/D74).
	AllowDelete []tf.DeleteEntry
	// Removal is what a removal this plan makes is judged with beside the plan:
	// the roster of recorded member removals and the jobs an execution is
	// running on (tf.RemovalFacts, D3454/D3450). It is the whole of what D3427's
	// rule reads beyond the plan itself, and BOTH halves of the gate are given
	// this one value — the guard through guardManaged below, the cover through
	// tf.Deletable's WithRemovalFacts — because two readings of one rule are two
	// rules (tf's TestCoverAndGuardAgree).
	//
	// It is not AllowDelete's replacement: since DG1a nothing an entry admits
	// stands between a recreatable removal and the apply, and no entry admits an
	// irreplaceable one, so what the facts change is only which removals D3430's
	// class refuses.
	//
	// A caller that produces neither fact passes the zero value, which is the
	// fail-closed direction: no grant to a person is admitted and no removal is
	// deferred.
	Removal tf.RemovalFacts
	// Upgrade is the replaces this program's own installation upgrade makes of
	// grants an earlier release wrote, by address, computed out of THIS plan by
	// the caller's own matcher and never from a session's arguments
	// (infra.LauncherGrantUpgrade, the one caller): a launcher's condition is
	// ForceNew, so every installation not re-applied since that condition last
	// changed plans one replace per launcher who is not an operator, and a gate
	// that did not know them would refuse the upgrade `fugaro update` is the
	// whole of (CLAUDE.md).
	//
	// The caller's matcher is a reading of this plan and not an approval of an
	// address: it compares both sides of the change — the condition and its
	// title, the role, the member and the bucket — before naming it, so the
	// list holds changes this program itself wrote (the owner's entries above
	// are the other shape, and are bound to the object they approved). Each
	// one's create half is judged beside it, as the create it is
	// (Spec.notCovered), and its removal half is the caller's reading.
	Upgrade []string
	// Imports are the import blocks the root's discovery wrote: an import is
	// admitted only when its address and ID are exactly one of them
	// (tf.Cover.NotCovered's own rule), so a stale imports.tf.json or a hand
	// edit in the workdir never adopts something discovery did not check.
	Imports []tf.ImportKey
	// TF is the terraform the saved plan is read with (tf.TF.Show). A nil TF
	// reads nothing, and a plan that cannot be read is never applied.
	TF *tf.TF
}

// Verdict is what the gate decided about one plan. OK is true only when the
// guard's refusals and the cover's integrity half are both empty: D1545 makes
// the managed gate audit-only for content, so a content refusal (the cover's
// type and grant tables, the delete rule's own reasons for a type D1551 takes)
// and a blocked cost attribute are recorded in Warnings and never stop a plan.
// Refusals carries every refusal that does stop it — the guard's first, the
// cover's integrity half after it — each with the gate that made it, the
// address and the rule's own words for why.
//
// A Verdict is not bound to the plan's bytes: it says nothing about which file
// it judged. Task 3.1 must hash the saved plan at gate time and re-check that
// hash at apply, or a plan swapped in between is applied on this verdict.
//
// There is no "apply anyway", here or in the caller: the only action a false
// verdict permits is to fall back to a confirmation, which in the session a
// managed apply runs in means the step does not proceed.
type Verdict struct {
	OK       bool
	Refusals []Refusal
	// Warnings are the findings the gate recorded and did not refuse on
	// (D1545): the guard's content removals (a delete or a replace of a
	// classified, non-data-bearing type no list admits), the cover's content
	// refusals (the type and grant tables), the cost list's blocked attributes,
	// and the budget-evidence warning of a project whose creation fact records
	// no amount (enable.go). They never affect OK, and they are not dropped:
	// every command the gate stands in for — `fugaro managed apply` included,
	// since the ruling of 2026-11-11 — records them in the audit record and
	// prints them (D1025), and a command that refuses the plan for an integrity
	// rule records them beside the rules that refused (ConvergeRefusedWithWarnings).
	Warnings []Refusal
	// Flags are the findings of entries that only flag (Task 1.3, D62): recorded
	// here for whoever confirms, from the cost list's non-blocking findings. They
	// never affect OK.
	Flags []Refusal
	// Changes counts what the plan the verdict is about changes, for the
	// question a person is asked before the apply (Request.Ask). It never
	// affects OK.
	Changes Changes
	// Listable is the addresses a new entry in the owner's delete list would
	// admit, and it is EMPTY, always: no entry of any list admits a removal
	// since DG1a — a recreatable one needs no entry, an irreplaceable one no
	// entry can clear (D3427) — so the gate assigns it nothing and every reader
	// of it (Request.advice) is silent about the list by construction. The field
	// retires with the list itself (DG1b/DG1c); until then it is the shape a
	// caller reads, and the empty value is the one it must read.
	Listable []string
}

// RefusedOnlyForRemovals is whether every refusal in this verdict is about one
// of the addresses in admits — the removals a caller's own delete approval
// would clear there (tf.Listable) — and was made by the rule that refuses
// removals, so the plan's refusals are the removals themselves and nothing
// else.
//
// It is what a caller asks before telling its reader that their own
// --allow-delete admits what the gate refused (internal/cli's gateDeleteLeft):
// that flag shapes the installation, so the gate stands down for the run that
// passes it and nothing judges the plan again. Offering it for a plan a refusal
// outside admits stands in would therefore be offering a command that applies
// the very change that rule refused, with no rule left to read it — the flag a
// person runs is the delete rule's own way past the delete rule, and not a way
// past any other.
//
// The address alone is not the whole of the question, and the gates are asked
// beside it. BOTH halves of the delete rule refuse a removal and they refuse it
// as one fact — the guard because the owner's list does not hold it, the cover
// because "actions delete" is outside what a run announces — so a caller that
// asked for the guard's lines alone would never offer the command for a plan
// whose only refusal is a removal: every one of them carries the cover's line
// beside it, and the flag clears both, since the run that passes it asks
// neither. What the flag does NOT clear is the cost list's line, and a replace
// is where the two meet: one address carrying a delete and a create, refused by
// the delete rule for the removal and by the cost list for what the create half
// states (tf.ManagedCosts bills a change that creates). That address is on
// admits, so an address-only test would offer the owner the command for a plan
// whose create half the flag applies unjudged — the very failure this exists to
// prevent. The cost list's line is therefore not one of these, however the
// address matches.
//
// A refusal with no address is not one of them either: a gate that refused the
// plan rather than a change of it refused something no list entry is about.
//
// It says nothing about whether the flag clears the removals it did refuse: an
// address is on admits when tf.Listable put it there, and a caller that fills
// admits from anything else has to ask what the flag reaches itself.
func (v Verdict) RefusedOnlyForRemovals(admits []string) bool {
	if len(v.Refusals) == 0 {
		return false
	}
	for _, r := range v.Refusals {
		if r.Address == "" || !slices.Contains(admits, r.Address) {
			return false
		}
		if r.Gate != guardGate && r.Gate != coverGate {
			return false
		}
	}
	return true
}

// Changes counts a plan's managed resource changes by kind: a replace is one
// change (delete and create of one address), and an import is counted beside
// whatever else the change does.
type Changes struct {
	Create, Update, Replace, Delete, Import int
}

// countChanges is the Changes of a plan.
func countChanges(p *tf.Plan) Changes {
	var c Changes
	for _, rc := range p.ResourceChanges {
		if rc.Mode != "managed" {
			continue
		}
		if rc.Change.Importing != nil {
			c.Import++
		}
		acts := rc.Change.Actions
		switch {
		case slices.Contains(acts, "delete") && slices.Contains(acts, "create"):
			c.Replace++
		case slices.Contains(acts, "create"):
			c.Create++
		case slices.Contains(acts, "delete"):
			c.Delete++
		case slices.Contains(acts, "update"):
			c.Update++
		}
	}
	return c
}

// costFindings is tf.ManagedCosts; a variable only so a test can supply a
// flag-only finding, which no entry of the real list produces.
var costFindings = tf.ManagedCosts

// guardManaged is tf.GuardManaged: the managed apply's delete rule as DG1a
// leaves it, which is rule 1 alone (tf.removalRefusal, D3427) — a recreatable
// removal passes with no delete-list entry, an irreplaceable one is refused in
// one sentence naming no flag, and a recreatable one a run is executing on is
// left to a later update (D3450). It refuses or it admits, and it warns about
// nothing: D1545's warned half of this gate was the delete list's own removals,
// and rule 1 has no such answer about one. A variable only so a test can make
// it refuse in words the real guard never writes.
//
// Spec.Upgrade's addresses are read beside the facts, and only there: those are
// replaces the caller matched out of this plan rather than an approval of
// anything at an address (Spec.Upgrade). The owner's delete list is no longer
// an input of this half of the gate at all; it stays in Spec until the list
// itself retires (DG1b/DG1c).
var guardManaged = func(p *tf.Plan, facts tf.RemovalFacts, upgrade []string) (refused, warned []string) {
	return tf.GuardManaged(p, facts, upgrade)
}

// Refusal is one refusal of one address: the gate that made it, the address it
// is about, and the rule's own words for why — the actions the guard would
// take ("delete", "delete, create") or the cover's reason. Address is empty
// for a refusal that is about the plan rather than about one address, which is
// how the guard refuses a plan it cannot read at all.
type Refusal struct {
	Gate    string
	Address string
	Why     string
}

// RuleLines is a verdict's refusals or its warnings as the rules that fired,
// one per item, in the gate's own gate/address/why shape: what a Converge
// carries (converge.go), what a refusal sentence names after NotConverged, what
// a command prints when the gate warned, and what the audit record holds. It is
// here, beside the type it reads, so the record's rules and the record's
// warnings are rendered by one function — a command that shaped its own would
// be the second rendering of a finding to keep in step with the first — and
// this package bounds them where they are rendered: a rule can quote a plan,
// and a plan is not this program's text.
func RuleLines(refs []Refusal) []string {
	rules := make([]string, 0, len(refs))
	for _, ref := range refs {
		why := ref.Gate + ": " + ref.Why
		if ref.Address != "" {
			why = ref.Gate + ": " + ref.Address + " — " + ref.Why
		}
		rules = append(rules, why)
	}
	return rules
}

// Gate is a managed apply's first step: it reads the saved plan at planPath
// and judges it with both deterministic gates, the guard first and the cover
// second, in that order — what a plan would delete or replace is decided
// before anything else is asked about it.
//
// Every check always runs, so the verdict carries every finding rather than the
// first: the guard's refused and warned removals, the cover's integrity and
// content refusals, and the cost list's blocked attributes (Task 1.3, owned
// here: the verdict is the only place a block bites). D1545 splits them the one
// way: the guard's refusals and the cover's integrity half are the plan's
// Refusals and OK is false when either is non-empty; the guard's warned
// removals, the cover's content refusals and the cost list's blocked attributes
// are the plan's Warnings and never affect OK. That split is the gate's; what a
// warning MEANS is the caller's, and every command in the set answers the way
// the ruling of 2026-11-11 says: the plan is applied with the findings in the
// record of it (apply.go's gateAndApply, which records them on the refusal it
// returns too). Nothing here applies anything — Gate reads a plan and returns,
// and applying the saved plan is a separate step with its own caller (Tasks 3.1
// and 3.2).
//
// A plan that cannot be read is an error, never a verdict: the caller must not
// read "no verdict" as "admitted", and a returned Verdict is zero-valued
// (OK false) in that case as well.
func Gate(ctx context.Context, planPath string, spec Spec) (Verdict, error) {
	plan, err := spec.read(ctx, planPath)
	if err != nil {
		return Verdict{}, err
	}
	v := Verdict{Changes: countChanges(plan)}
	// The guard's two answers, each carried to its own half of the verdict:
	// what it refuses stops the plan, and what it warns about is recorded
	// beside the rest. An empty message is still a refusal — the slices, and
	// not the parsed refusals, are what OK is read off (the fail-closed rule
	// this gate has always kept).
	refused, warned := guardManaged(plan, spec.Removal, spec.Upgrade)
	if len(refused) > 0 {
		v.Refusals = append(v.Refusals, refusals(guardGate, refused)...)
	}
	// Listable is empty since DG1a, and it is assigned nowhere: rule 1 admits a
	// recreatable removal without any entry, so there is no address a new entry
	// would clear, and a refusal that pointed its reader at the owner's list
	// would be an instruction to no effect (D3427). The field, tf.ListableEntries
	// and the advice built from them retire with the list itself (DG1b/DG1c).
	v.Warnings = append(v.Warnings, refusals(guardGate, warned)...)
	// The cover's own two halves (D1545): the integrity refusals are the
	// plan's, and the content ones are recorded and warned.
	integrity, content := spec.notCoveredSplit(plan)
	v.Refusals = append(v.Refusals, refusals(coverGate, integrity)...)
	v.Warnings = append(v.Warnings, refusals(coverGate, content)...)
	// The cost list is a third check on the same plan, run whatever the cover
	// said: its findings are the plan's own words about what it states, and a
	// cover that admits a plan says nothing about what it costs. A blocked
	// attribute is recorded and warned (D1545) and only a flag-only finding is
	// left in Flags for whoever confirms.
	var costFlagged []string
	for _, f := range costFindings(plan) {
		if f.Block {
			v.Warnings = append(v.Warnings, refusals(costGate, []string{f.String()})...)
		} else {
			costFlagged = append(costFlagged, f.String())
		}
	}
	v.Flags = refusals(costGate, costFlagged)
	// Fail closed on the two lists themselves, not on the refusals they were
	// turned into: a gate that returned a line with no readable words in it
	// refuses all the same.
	v.OK = len(refused) == 0 && len(integrity) == 0
	return v, nil
}

// read is the saved plan, or why there is none: a gate that read nothing has
// nothing to admit.
func (s Spec) read(ctx context.Context, planPath string) (*tf.Plan, error) {
	if s.TF == nil {
		return nil, errors.New("no terraform to read the saved plan with")
	}
	if planPath == "" {
		return nil, errors.New("no saved plan file to read")
	}
	p, err := s.TF.Show(ctx, planPath)
	if err != nil {
		return nil, fmt.Errorf("reading the saved plan %s of %s: %w", safetext.Field(planPath), s.what(), safetext.FieldErr(err))
	}
	return p, nil
}

// notCovered is the scope-and-attribute gate's own list, whole, and a refusal
// when there is no cover at all: a managed plan is admitted by the managed
// cover of the project's own allowlist, or by nothing. It is notCoveredSplit's
// two halves in one list, so the two cannot drift; what Gate reads is the
// split, because the two halves are not the same answer (D1545).
func (s Spec) notCovered(p *tf.Plan) []string {
	integrity, content := s.notCoveredSplit(p)
	return append(integrity, content...)
}

// notCoveredSplit is notCovered with D1545's two kinds told apart: the cover's
// content refusals, which the gate now records and warns, in content, and the
// integrity refusals (D1549) that still refuse, in integrity. The question is
// asked of whatever cover is here (splitCover): the managed cover, the review's
// own tf.Cover and internal/cli's stepCover all answer NotCoveredSplit, and one
// that knows neither keeps its whole answer as integrity, because the
// fail-closed direction is to refuse something that might have been content.
//
// The facts a removal is judged with go to the cover beside the plan, through
// tf.Deletable: the SAME value Gate hands the guard (Spec.Removal), so the two
// halves of the gate cannot be given different ones — a removal refused by one
// of them and admitted by the other is exactly the plan this rule exists to
// refuse, and tf's TestCoverAndGuardAgree is what holds the two to one answer.
// The owner's delete list goes beside them (WithDeleteEntries) and no rule of
// the managed cover reads it any more (DG1a).
//
// A cover that cannot be told the facts judges no removal by its class, so
// nothing but the guard stands between a recreatable removal and an unread
// resource: unjudgedDeletes refuses that case rather than letting the address
// alone admit it.
func (s Spec) notCoveredSplit(p *tf.Plan) (integrity, content []string) {
	if s.Cover == nil {
		return []string{"no cover: a managed plan is admitted by the managed cover of " + s.what() + ", or by nothing"}, nil
	}
	// The upgrade's own replaces are asked as the creates they make
	// (tf.WithoutRemovals): the cover refuses a change carrying a delete as one
	// fact and reads nothing inside it, and what has to be judged about such a
	// change is the half that grants access — the other half is the caller's
	// own reading (Spec.Upgrade). A plan with no upgrade is asked as it is.
	judged := tf.WithoutRemovals(p, s.Upgrade)
	if d, ok := s.Cover.(tf.Deletable); ok {
		// The split is asked of the value WithDeleteEntries returned and not of
		// s.Cover: the cover that judged the delete list is the value that must
		// tell the two kinds apart, or a cover that dropped the list on the way
		// back could warn about a removal nothing was told about. A cover that
		// is NOT Deletable is asked the same question, and by the same helper:
		// the cover the run's own review hands the gate is one of those
		// (internal/cli's stepCover, which implements NotCovered alone), and
		// refusing to ask it would have made every content refusal of
		// `fugaro update` an integrity one — the whole task, inert.
		return splitCover(d.WithDeleteEntries(s.AllowDelete).WithRemovalFacts(s.Removal), judged, s.Imports)
	}
	integrity, content = splitCover(s.Cover, judged, s.Imports)
	return append(integrity, s.unjudgedDeletes(p)...), content
}

// splitCover asks a cover for its two halves (D1545), falling back to its whole
// answer as integrity for a cover that cannot tell them apart — the fail-closed
// direction is to refuse something that might have been content. It is a
// function and not a method so the same question is asked of the value
// WithDeleteEntries returned and of the cover itself: the managed cover answers
// through tf.ManagedCover.NotCoveredSplit, the review's own through
// tf.Cover.NotCoveredSplit, and a cover that knows neither keeps its whole
// answer as integrity exactly as it did before the split existed.
func splitCover(c Cover, p *tf.Plan, imports []tf.ImportKey) (integrity, content []string) {
	if split, ok := c.(interface {
		NotCoveredSplit(*tf.Plan, []tf.ImportKey) ([]string, []string)
	}); ok {
		return split.NotCoveredSplit(p, imports)
	}
	return c.NotCovered(p, imports), nil
}

// unjudgedDeletes lists every delete or replace of an address the owner's list
// names, for the cover that cannot be told the list and so cannot judge the
// resource: the address is the one thing that is not a judgement of it, and a
// cover that admits every delete would otherwise have a listed one admitted
// with nothing reading the resource at all. Fail closed, and named: a delete
// the owner approved still needs the resource it removes to be one a managed
// plan may carry.
//
// An entry is tested by its address alone here, and not by Approves: the cover
// that cannot be told the list is judging the resource, and an entry bound to
// another object is already refused by the guard (tf.GuardEntries) whatever
// this cover says — reading the address is the more fail-closed of the two,
// and it is the same set of addresses as before Task 6.3.
func (s Spec) unjudgedDeletes(p *tf.Plan) []string {
	if p == nil {
		return nil
	}
	named := func(address string) bool {
		return slices.ContainsFunc(s.AllowDelete, func(e tf.DeleteEntry) bool { return e.Address == address })
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		if slices.Contains(rc.Change.Actions, "delete") && named(rc.Address) {
			out = append(out, safetext.Field(rc.Address)+" (a delete or a replace of an address on the owner's delete list, and the cover this gate was handed cannot be told the list, so the resource is not judged: the address alone never admits one)")
		}
	}
	return out
}

// what names the project in the refusals and errors Gate writes itself. Both
// halves are bounded (safetext.Field): they reach this Spec from a marker read
// and from a configuration, and this is the text of a refusal a person reads.
func (s Spec) what() string {
	switch {
	case s.Project != "" && s.GCPProject != "":
		return safetext.Field(s.Project) + " (" + safetext.Field(s.GCPProject) + ")"
	case s.Project != "":
		return safetext.Field(s.Project)
	case s.GCPProject != "":
		return safetext.Field(s.GCPProject)
	}
	return "this project"
}

// refusals turns a gate's own list into the verdict's: one Refusal per item.
// The guard's items arrive one per change already — the guard's own header (a
// summary line over the addresses, which the guard used to write and a caller
// used to strip) is no longer written, since the guard now returns the refused
// changes as a list — so the verdict carries the fact per address rather than
// the guard's summary of it. An item of the shape both gates write a refused
// change in, "<address> (<why>)" — the guard with the plan actions it would
// take, the cover with the rule that refused it — is carried as its address and
// its why, and so is the guard's own line with a reason beside the actions,
// "<address> (<actions>): <why>" (the moved object's, and the entries rule's).
// The two are told apart by the actions between the parentheses and the ": "
// (tf.ActionsText) and not by the item's last character, since a why may end in
// ")". Any other item (a gate that refused without listing an address, a plan
// it could not read at all) is carried whole rather than dropped: a refusal
// nobody can read is still a refusal.
//
// Each item is one refusal however many lines it holds, and each part of it is
// bounded: an address and the actions beside it are read out of a plan, and
// each is one safetext.Field, so neither may add a line, a control or a bidi
// override to the refusal a person reads; a rule's own words are carried by
// refusalWhy, which keeps them whole up to refusalWhyMax — because the sentence
// a removal is refused in PRINTS the identity of the object the plan removes
// for its reader to approve (tf.Approves), and a why cut at safetext.FieldMax
// falls in the middle of that identity. That wider bound is the one the
// SENTENCE is given (tf.RemovalRuleWhy): a removal rule's own words, whichever
// of the two list-judging gates wrote them — and not the gate, because both of
// them write lines that are not a removal rule's sentence as well (the cover's
// action_reason line, its provider and mode reasons), and those are the plan's
// own text with no identity in them.
func refusals(gate string, items []string) []Refusal {
	var out []Refusal
	for _, item := range items {
		item = strings.TrimSpace(item)
		if strings.TrimSpace(safetext.Field(item)) == "" {
			continue
		}
		// The first " (" is the one the gates write: a Terraform address holds
		// no parenthesis, while a rule's own words may.
		if i := strings.Index(item, " ("); i >= 0 {
			addr := safetext.Field(item[:i])
			// The two shapes are told apart by WHAT sits between the address's
			// parentheses and the ": " — the guard's actions, and only the
			// guard's (tf.ActionsText) — rather than by the item's last
			// character. An item that ends in ")" is not always a cover's
			// wrapper: a guard's why may end in ")" itself, and the entries
			// rule's does (tf.Approves), so reading the suffix first took that
			// item's actions as its why and cut the sentence's last character
			// off with them. The suffix is still what a cover's item is, and
			// the fallback below keeps carrying it as its content.
			if j := strings.Index(item[i:], "): "); j >= 0 && tf.ActionsText(item[i+2:i+j]) {
				out = append(out, Refusal{Gate: gate, Address: addr, Why: safetext.Field(item[i+2:i+j]) + ": " + refusalWhy(item[i+j+3:])})
				continue
			}
			if strings.HasSuffix(item, ")") {
				out = append(out, Refusal{Gate: gate, Address: addr, Why: refusalWhy(item[i+2 : len(item)-1])})
				continue
			}
		}
		out = append(out, Refusal{Gate: gate, Why: refusalWhy(item)})
	}
	return out
}

// refusalWhyMax is the most of one list-judging gate's Why a verdict carries:
// what one removal rule prints — the identity of the object the plan removes
// (tf.RemovalIdentityPrintMax) and the listing of the entries at the address
// (safetext.FieldListMax entries of safetext.FieldMax) — with room for the
// rule's own words around them.
const refusalWhyMax = tf.RemovalIdentityPrintMax + safetext.FieldListMax*safetext.FieldMax + 4096

// refusalWhy is one rule's own words as the verdict carries them: whole, when
// they are one of the removal rules' sentences and fit refusalWhyMax, and
// safetext.Field's bounded line — cut, with its own marker — otherwise.
//
// The question it asks is tf.RemovalRuleWhy's: is this why a removal rule's
// own sentence? Whole and not cut for one, because it PRINTS the identity of
// the object the plan removes for the person who can approve it: the owner
// copies it into fugaro allow-delete, and the entry they record has to be byte
// for byte what the refusal showed (tf.DeleteEntry). safetext.Field would cut
// the sentence at its own FieldMax, and the sentence a removal is refused in is
// longer than that before the identity is reached — the entries rule names
// every entry at the address first (tf.Approves) — so the cut falls in the
// middle of the identity, which is the one part of the sentence its reader has
// to have: an identity printed to a prefix is an approval of nothing, and every
// later apply would refuse the same removal with the same sentence (a loop that
// cannot close).
//
// Asked of the sentence and not of the gate that wrote it, which is the review
// finding that split the two apart: both gates that judge a change against the
// owner's delete list write lines that are not one of those sentences — the
// cover's action_reason line and its provider, mode and "no actions" reasons,
// the image and provider strings of tf.managedConfiguration — and those carry
// the plan's own text and name an identity nowhere, so handing them the wider
// bound echoed plan-authored text up to 22.5 kB per refusal line, over however
// many lines the plan writes, for no reader who needed it. A gate is not a
// sentence.
//
// The bound is not given up, it is placed where the parts are: each identity is
// bounded by the rule that prints it (tf.RemovalIdentityPrintMax, and a longer
// one is refused rather than printed) and a listing is bounded twice over
// (safetext.FieldListLine), so a why of these rules fits refusalWhyMax, and one
// of theirs that does not is not one of their sentences and is cut, with Field's
// marker, rather than printed unbounded.
//
// Every other why — another gate's, and a line either of these two writes
// without a rule's words in it — is one safetext.Field, which is the bound it
// had before the removal rules were let past it. The wider bound is for the
// identity, not for a gate and not for a rule's name.
func refusalWhy(why string) string {
	if !tf.RemovalRuleWhy(why) {
		return safetext.Field(why)
	}
	if w := safetext.FieldUncut(why); utf8.RuneCountInString(w) <= refusalWhyMax {
		return w
	}
	return safetext.Field(why)
}
