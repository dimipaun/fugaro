package tf

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/safetext"
)

// knownActions are the plan actions terraform reports. Any other one is
// refused, so an action a later terraform adds can't slip past the guard.
var knownActions = map[string]bool{
	"no-op": true, "create": true, "read": true, "update": true, "delete": true, "forget": true,
}

// ActionsText reports whether s is the text guardWith writes for a change's
// actions: a comma-joined list of the plan actions terraform reports, the same
// words knownActions holds joined the same way.
//
// It exists so a reader of a guard refusal can tell the two shapes that refusal
// is written in apart by the actions rather than by the item's last character:
// the guard writes "<address> (<actions>): <why>" and a cover writes
// "<address> (<why>)", and a why may itself end in ")" — the entries rule's
// does (tf.Approves) — so an item that ends in ")" is not always a cover's
// wrapper (internal/managed's refusals). The one list of action names stays
// here, so the two cannot drift about what an actions text is.
func ActionsText(s string) bool {
	if s == "" {
		return false
	}
	for _, a := range strings.Split(s, ", ") {
		if !knownActions[a] {
			return false
		}
	}
	return true
}

// irreplaceableAdvice is Guard's second sentence when its refusal carries an
// irreplaceable removal (D3431): which of the plan's removals `update` never
// makes. It names no flag, because no flag admits one — the class is the whole
// of the rule (D3430), and the removal exists only in its own command.
const irreplaceableAdvice = "update never deletes an irreplaceable resource"

// AllowDeleteAdvice is the sentence a refusal ends with for the readers the
// owner's own delete list still serves: `fugaro allow-delete`'s record and the
// managed apply's own list (managed.DeleteAdvice), which name the addresses
// they hold. It is a value rather than a line inside a format string so that a
// caller for whom it is false passes its own sentence instead of adding a
// second refusal beside this one.
//
// No command's guard reads it any more (DG2): a plan's removals are judged by
// what they delete and never by a list a session passes, so the sentence went
// with `--allow-delete` (D3431). It stays until the list itself does (DG1b,
// DG1c), which is what still writes and reads the entries this names.
const AllowDeleteAdvice = "Name an address with --allow-delete only if deleting it is intended"

// GuardWith is the refusal GuardEntries and the managed apply's list write with
// the advice chosen by the caller, because for a managed project the sentence
// above is false and dangerous: a managed project's apply takes no such flag —
// the addresses come from the owner-written list the read is fail-closed on
// (D72/D74) — so a refusal that told its reader to pass one would be an
// instruction the session it refuses would follow.
//
// allowDeleteJudge's rule is the whole of it, and no command's guard builds one
// any more (DG2). It stays for the delete list's own readers (DG1b, DG1c).
func GuardWith(p *Plan, allowDelete []string, advice string) error {
	return guardWith(p, advice, allowDeleteJudge(allowDelete))
}

// allowDeleteJudge is the rule this package's own list-based refusals judge a
// removal by: the list names the address, and nothing else. It is one function
// because Refused asks the same question of the same walk, and a refusal and
// the addresses it lists may not be built from two readings of one plan.
func allowDeleteJudge(allowDelete []string) judge {
	return func(rc ResourceChange) verdict {
		return verdict{ok: slices.Contains(allowDelete, rc.Address)}
	}
}

// Refused is the addresses Guard refuses for this plan and these facts, in the
// plan's order and one per refused change: the same walk Guard's own text is
// built from, for a caller that prints a shorter list than Guard does — a
// person at a terminal reads five addresses and a pointer at the log, while
// Guard's refusal names every one (the owner's feedback of 2026-11-24).
//
// The addresses are the plan's own, unbounded, for the caller to print: the
// caller bounds them where it writes them, as every printer of a plan's words
// must (safetext).
func Refused(p *Plan, facts RemovalFacts) []string {
	_, _, at := guardClasses(p, facts)
	return at
}

// guardHead is the first sentence of a refusal, Guard's and GuardManaged's
// alike: how many changes it refuses, that an action it does not know is one
// of them, and that nothing was applied.
func guardHead(n int) string {
	return fmt.Sprintf("the plan would delete or replace %d resource(s), or do something the guard doesn't know; nothing was applied", n)
}

// Guard refuses a plan whose removals an apply cannot put back — a delete, or
// a replace in either order (["delete","create"] or ["create","delete"]), of a
// resource RemovalClass calls irreplaceable (D3430) — and a change with no
// actions or an action it does not know, which is the fail-closed direction.
// A recreatable removal passes with no list and no flag: what decides is what
// the change deletes, never the fact that it deletes (D3427, D3431).
//
// It refuses nothing else. A removal left for a later update — a job, or the
// service account a job runs as, that an execution is in flight on (D3450) —
// is not one of its refusals: Deferred names it, and the caller skips the root
// it belongs to rather than failing. forget destroys nothing and passes, as it
// does through every gate.
//
// The refusal is two sentences: how much is refused and that nothing was
// applied, and — when an irreplaceable removal is among them — that `update`
// never deletes one. Each refused change is then one line of the plan's own
// words, "<address> (<actions>): <why>", bounded field by field (safetext).
func Guard(p *Plan, facts RemovalFacts) error {
	refused, _, _ := guardClasses(p, facts)
	if len(refused) == 0 {
		return nil
	}
	advice := ""
	if slices.ContainsFunc(refused, func(item string) bool { return strings.HasSuffix(item, irreplaceableRemovalReason) }) {
		advice = irreplaceableAdvice
	}
	if advice == "" {
		return fmt.Errorf("%s:\n  %s", guardHead(len(refused)), strings.Join(refused, "\n  "))
	}
	return fmt.Errorf("%s. %s:\n  %s", guardHead(len(refused)), advice, strings.Join(refused, "\n  "))
}

// Deferred is the removals Guard leaves for a later update (D3450): one line
// per removal of a job, or of the service account a job runs as, that an
// execution is in flight on. An empty answer is a plan nothing defers, which
// is every plan whose removals no run reaches.
//
// It is Guard's own walk with the other half of its answer, so a removal can
// never be deferred by one reading of a plan and refused by another; the lines
// are the reason a caller prints when it skips the root, and they name the job
// the execution is on.
func Deferred(p *Plan, facts RemovalFacts) []string {
	_, deferred, _ := guardClasses(p, facts)
	return deferred
}

// guardClasses is the class walk Guard, Deferred and Refused share: the
// removals an apply cannot put back, and the ones a run in flight leaves to a
// later update, in the plan's order. Both are the plan's own words in the shape
// every refusal of this package is written in, bounded field by field, and a
// nil plan is the one refusal "guard: no plan" — the line guardWith has always
// written, so a caller that carries it whole is unchanged.
//
// refusedAt is the address behind each refused item, in the same order and one
// per item — "" for the nil plan's one item, which names none. It is read off
// the walk rather than parsed back out of an item, for guardWalk's reason: an
// item's address and its actions are both the plan's words, and nothing about
// them says where the first ends.
func guardClasses(p *Plan, facts RemovalFacts) (refused, deferred, refusedAt []string) {
	if p == nil {
		return []string{"guard: no plan"}, nil, []string{""}
	}
	for _, rc := range p.ResourceChanges {
		acts := rc.Change.Actions
		addr, said := safetext.Field(rc.Address), safetext.Field(strings.Join(acts, ", "))
		if len(acts) == 0 {
			refused, refusedAt = append(refused, addr+" (no actions)"), append(refusedAt, rc.Address)
			continue
		}
		if slices.ContainsFunc(acts, func(a string) bool { return !knownActions[a] }) {
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s)", addr, said)), append(refusedAt, rc.Address)
			continue
		}
		if !slices.Contains(acts, "delete") {
			continue
		}
		if RemovalClass(rc, facts.People) == ClassIrreplaceable {
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s): %s", addr, said, irreplaceableRemovalReason)), append(refusedAt, rc.Address)
			continue
		}
		if why := inFlightRemovalReason(rc, facts.InFlight); why != "" {
			deferred = append(deferred, fmt.Sprintf("%s (%s): %s", addr, said, why))
		}
	}
	return refused, deferred, refusedAt
}

// GuardEntries is the managed apply's own delete rule: an entries list holds,
// for each approved address, the identity of the object that was there when
// the owner approved it, and a removal is admitted only when the entry's
// identity is the identity of the object the plan removes (Approves) — so an
// address that is listed for one object is not an approval of another one that
// a later plan carries at it (design §6 item 5, plan Task 6.3).
//
// It is the owner-written list and nothing else (fugaro/allow-delete.json).
// No command line reads it, and no session's flag stands beside it: the list
// and the command that writes it retire (DG1b, DG1c), and until they do this
// is what the managed apply is guarded by.
//
// Everything else is the walk GuardManaged and Guard share: the same threshold
// for what is a removal, the same refusal of a moved object whatever the list
// says, and the same items — the entry's own answer is added as the reason
// beside the actions, so the person reads what the plan removes.
func GuardEntries(p *Plan, entries []DeleteEntry, advice string) error {
	return guardWith(p, advice, func(rc ResourceChange) verdict {
		ok, why := Approves(entries, rc)
		return verdict{ok: ok, why: why}
	})
}

// verdict is what one removal's rule answers about a change that removes an
// object: whether the list the caller holds admits it (ok), the reason to print
// beside the change's actions when it does not (why, "" for the list's own "the
// address is not on it" — the item shape Guard has always written for that
// case), and whether nothing admitted it but it is TAKEN rather than refused
// (warn, which D1545 sets for a content removal the managed gate now records
// and warns about instead of stopping).
type verdict struct {
	ok   bool
	why  string
	warn bool
}

// judge is one removal's rule: what it answers about a change that removes an
// object. GuardEntries builds one over the owner's list and GuardManaged builds
// the one D1545 and D1551 leave the managed apply.
type judge func(rc ResourceChange) verdict

// guardWith is the refusal GuardEntries writes, over guardWalk's own refusals:
// the head and the caller's advice wrapped around them, unchanged; a nil plan is
// the one refusal guardWalk does not wrap.
func guardWith(p *Plan, advice string, judges judge) error {
	if p == nil {
		return errors.New("guard: no plan")
	}
	refused, _, _ := guardWalk(p, judges)
	if len(refused) == 0 {
		return nil
	}
	head := guardHead(len(refused))
	if advice == "" {
		return fmt.Errorf("%s:\n  %s", head, strings.Join(refused, "\n  "))
	}
	return fmt.Errorf("%s. %s:\n  %s", head, advice, strings.Join(refused, "\n  "))
}

// guardWalk is the walk GuardEntries and GuardManaged share, and the one
// GuardManaged reads for both of its answers: every removal the judges refuse,
// and — beside them — the ones a judge neither admits nor refuses but takes
// with a warning (verdict.warn, D1545). The refused items are the plan's own
// words in the shapes Guard has always written: "<addr> (<actions>)" for a
// removal no list names, and "<addr> (<actions>): <why>" when a rule gives a
// reason. A warned item is written in those same two shapes, so a reader parses
// it exactly as a refusal and only its half of the answer says which it is. A
// nil plan is one refusal, "guard: no plan", and no warnings.
//
// refusedAt is the address behind each refused item, in the same order and one
// per item — "" for the nil plan's one item, which names none. It is what a
// caller that prints a shorter list than the items use (Refused), and it is
// read off the walk rather than parsed back out of an item: an item's address
// and its actions are both the plan's words, and nothing about them says where
// the first ends.
func guardWalk(p *Plan, judges judge) (refused, warned, refusedAt []string) {
	if p == nil {
		return []string{"guard: no plan"}, nil, []string{""}
	}
	for _, rc := range p.ResourceChanges {
		acts := rc.Change.Actions
		// The address and the actions are the plan's words, and a plan is
		// read out of a root someone else may have written: each is one
		// bounded field (safetext.Field) wherever it is printed, so neither
		// can add a line, a control or a bidi override to this refusal. An
		// ordinary address and action are unchanged by it.
		//
		// The bound is safetext.FieldMax, and for the ADDRESS of an entry the
		// owner's delete list approves (tf.Approves) it is the one part of this
		// loop that is not paste-exact: an address longer than that is printed
		// cut, with Field's own marker, so the entry recorded from what the
		// refusal showed names nothing the plan carries and the delete stays
		// refused — the fail-closed direction, and the reason the identity half
		// of the same line is printed uncut instead (identityText) while this
		// half is not. A managed root is the owner's own root, so the depth of
		// addresses in it is theirs to write; the limit is recorded in
		// docs/managed-projects/spec.md §6 item 5 beside the identity's own.
		addr, said := safetext.Field(rc.Address), safetext.Field(strings.Join(acts, ", "))
		if len(acts) == 0 {
			refused, refusedAt = append(refused, addr+" (no actions)"), append(refusedAt, rc.Address)
			continue
		}
		if unknown := slices.IndexFunc(acts, func(a string) bool { return !knownActions[a] }); unknown >= 0 {
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s)", addr, said)), append(refusedAt, rc.Address)
			continue
		}
		if !slices.Contains(acts, "delete") {
			continue
		}
		r := judges(rc)
		switch {
		case r.ok && removesUnderAnotherAddress(rc):
			// A listed address names what may be removed at that address,
			// never an object moved there from another one.
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s): %s", addr, said, movedRemovalReason(rc))), append(refusedAt, rc.Address)
		case r.ok:
		case r.warn && !removesUnderAnotherAddress(rc):
			// Nothing admits this removal, and it is a content one D1545 takes
			// rather than refuses — a delete or a replace of a classified,
			// non-data-bearing type (D1551): recorded and warned, not stopped.
			// It is written in the same two shapes a refusal is: the actions
			// alone when no list names the address, and the actions with the
			// delete rule's own sentence beside them when a list does name it
			// and its entry does not approve the object the plan removes (an
			// entry bound to another object, a before view that identifies
			// nothing). The sentence is the reader's — it is what the owner has
			// to change — and the cover writes it for the same removal too, so
			// the two halves of the gate say one thing about one change.
			item := fmt.Sprintf("%s (%s)", addr, said)
			if r.why != "" {
				item = fmt.Sprintf("%s (%s): %s", addr, said, r.why)
			}
			warned = append(warned, item)
		case r.why == "":
			// The list does not name this address: the item Guard has always
			// written, with the actions and nothing beside them.
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s)", addr, said)), append(refusedAt, rc.Address)
		case removesUnderAnotherAddress(rc):
			// The list names this address, and the object the change removes
			// is not the one it was bound to — and it was moved here from
			// another address (or the plan says the move has no target). The
			// item about that change is the moved-object one, exactly as the
			// managed cover prints it (managed_cover.go), and not the list's
			// own sentence about the identity it holds: the two items are
			// about one change, and a reader who saw the cover's reason and
			// this one would be reading two rules for it. Approves' sentence
			// is still the refusal for a listed address whose entry was bound
			// to another object and whose removal was not moved (below).
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s): %s", addr, said, movedRemovalReason(rc))), append(refusedAt, rc.Address)
		default:
			refused, refusedAt = append(refused, fmt.Sprintf("%s (%s): %s", addr, said, r.why)), append(refusedAt, rc.Address)
		}
	}
	return refused, warned, refusedAt
}

// InFlightJob is one Cloud Run job this installation has an execution in
// flight on, as a caller that read it hands it to the gate: the job's name, and
// the service account ID its executions run as ("" when the caller does not
// know it).
//
// It is an input and never something either gate reads. A gate is a function of
// a plan and its caller's facts, and "is a run executing on this job" is a
// question for Cloud Run — the one whole-root retirement already asks
// (infra.InFlightJobs, F38) and the one this rule defers on (D3450).
type InFlightJob struct {
	Name    string
	Account string
}

// RemovalFacts is what a removal is judged with beside the plan: the two facts
// D3430's class reads that no plan carries.
//
// People is the roster of members whose removal is recorded (D3454): the
// membership commands write it when they revoke what they can reach (DG5), and
// RemovalClass reads it for an IAM grant to anybody who is not one of Fugaro's
// own service accounts. InFlight are the jobs an execution is running on
// (D3450). Empty is the fail-closed direction for both: no grant to a person is
// admitted and no removal is deferred.
//
// Both halves of the gate are given the SAME value — the guard's judge and the
// cover's walk — so one removal cannot be refused by one of them and admitted
// by the other (internal/managed's Spec carries it, beside AllowDelete).
type RemovalFacts struct {
	People   []string
	InFlight []InFlightJob
}

// irreplaceableRemovalReason is what the gate refuses an irreplaceable removal
// with: one sentence, and no flag in it. No flag admits a removal of that class
// (D3430's table), so a sentence naming one would be an instruction the session
// it refuses could follow to no effect. The address and the actions stand
// beside it in both halves' items, which is where its reader learns what is
// going.
const irreplaceableRemovalReason = "an irreplaceable removal: an apply cannot put it back"

// removalRefusal is rule 1 of the managed gate (D3427, D3430): what a removal
// DELETES decides it — not the fact that it is a delete, and not the owner's
// delete list — and it answers "" when the removal is admitted.
//
// Two facts about the change refuse one, and neither is a list:
//
//   - the class RemovalClass gives it — which reads the type, the member an IAM
//     grant names and the workspace account — is ClassIrreplaceable: an apply
//     cannot put the object back, so no plan of this program removes it and no
//     entry of any list admits one;
//   - the removal is recreatable and a run is executing on the job it removes,
//     or on the account that job runs as (D3450): deleting either takes the run
//     with it, so the removal is left to a later update, as whole-root
//     retirement leaves it (F38/F42).
//
// It is ONE function because BOTH halves of the gate read it — the cover's walk
// and GuardManaged's judge. Two readings of one rule are two rules, and a
// removal refused by one half and admitted by the other is the plan this gate
// exists to keep out (TestCoverAndGuardAgree).
func removalRefusal(rc ResourceChange, facts RemovalFacts) string {
	if RemovalClass(rc, facts.People) == ClassIrreplaceable {
		return irreplaceableRemovalReason
	}
	return inFlightRemovalReason(rc, facts.InFlight)
}

// inFlightRemovalReason is D3450's deferral in the words whole-root retirement
// already uses for the same fact (internal/cli's retire step): the removal is
// not refused for ever, it is left to the update that runs once the execution
// on the job has finished. "" when no execution in flight reaches this removal.
func inFlightRemovalReason(rc ResourceChange, inFlight []InFlightJob) string {
	name := inFlightRemoval(rc, inFlight)
	if name == "" {
		return ""
	}
	return InFlightReason(InFlightJob{Name: name})
}

// InFlightReason is why one job an execution is in flight on leaves a removal
// for a later update, in the words whole-root retirement already uses for the
// same fact. It is exported for the caller that skips the root and prints one
// line about it: the line names the job and not the address, because the job is
// what its reader has to wait for.
func InFlightReason(j InFlightJob) string {
	return "a run is executing on " + safetext.Field(j.Name) + ", and a later update removes it once that run has finished"
}

// inFlightRemoval is the job whose execution in flight defers rc's removal, ""
// when none does: the job the plan removes, by its own name, and the service
// account such a run runs as, by the account ID the removal takes away — a job
// runs as "some-id@project.iam.gserviceaccount.com" and an account's own
// account_id is that same "some-id".
//
// A removal of anything else is not deferred: an execution in flight is a fact
// about a job and its identity, and removing another object of the same plan
// takes neither with it.
func inFlightRemoval(rc ResourceChange, inFlight []InFlightJob) string {
	if len(inFlight) == 0 {
		return ""
	}
	before := rc.Change.Before
	switch {
	case rc.Type == "google_cloud_run_v2_job":
		name := str(before["name"])
		for _, j := range inFlight {
			if name != "" && j.Name == name {
				return j.Name
			}
		}
	case rc.Type == "google_service_account":
		id := str(before["account_id"])
		for _, j := range inFlight {
			if id != "" && j.Account == id {
				return j.Name
			}
		}
	}
	return ""
}

// GuardManaged is the managed apply's delete rule as D3427 leaves it: rule 1
// (removalRefusal) is the whole of it. A removal DG0's class calls recreatable
// passes with no delete-list entry — nothing stands between it and the apply —
// and an irreplaceable one is refused in one sentence naming no flag. A
// recreatable removal of a job, or of the account a job runs as, is refused
// while a run is executing on it and left to a later update.
//
// It no longer reads the owner's delete list, and that is the rule rather than
// a dropped reading of one: no entry admits a removal of either class — an
// irreplaceable one because an apply cannot put the object back whatever a
// person approves, a recreatable one because nothing needs admitting. The list,
// and the callers' reading of it, retire with it (DG1b, DG1c).
//
// addresses is Spec.Upgrade's: the replaces this program's own installation
// upgrade makes of a grant an earlier release wrote, computed out of THIS plan
// by the caller's own matcher and never from a session's arguments
// (infra.LauncherGrantUpgrade). They are admitted before rule 1 reads the
// class, because such a replace's removal half is a grant to a person —
// irreplaceable by member (D3430) — that the SAME change writes again: an
// upgrade `fugaro update` is the whole of may not be refused for the class of a
// grant it re-creates.
//
// It warns about nothing any more. The warned half of D1545's split was the
// delete list's own removals, and rule 1 has no such answer about one: a
// removal is admitted, refused, or left for a later update. The mechanism stays
// in the walk until guard.go is rewritten (DG2, which retires the list's own
// rules and the flags that read them).
//
// A nil plan is one refusal, "guard: no plan", and no warnings — the same one
// line guardWith has always written, so a caller that carries it whole is
// unchanged.
func GuardManaged(p *Plan, facts RemovalFacts, addresses []string) (refused, warned []string) {
	refused, warned, _ = guardWalk(p, func(rc ResourceChange) verdict {
		if slices.Contains(addresses, rc.Address) {
			return verdict{ok: true}
		}
		if why := removalRefusal(rc, facts); why != "" {
			return verdict{why: why}
		}
		return verdict{ok: true}
	})
	return refused, warned
}

// WithoutRemovals is the plan with the removal half of each change at addrs
// taken out: what a delete takes away, and what a replace takes away before it
// makes another. What the same change CREATES stays in, as the create it is,
// and that is the whole reason this exists — the cover refuses a change that
// carries a delete as one fact ("actions delete, create") and never reads the
// half that creates (tf.Cover.NotCovered), so a caller asking whether
// everything a plan does BESIDES the removals a list approves is judged has to
// ask about that create itself.
//
// addrs are the addresses a delete approval reaches (infra.RetireAllowDelete
// for a retirement's own set), and a change at any other address is kept as the plan carries it. The
// result is a question asked of a plan a caller already holds and never a
// document to digest: it shares the changes it keeps.
func WithoutRemovals(p *Plan, addrs []string) *Plan {
	if p == nil {
		return nil
	}
	out := *p
	out.ResourceChanges = nil
	for _, rc := range p.ResourceChanges {
		if !slices.Contains(addrs, rc.Address) {
			out.ResourceChanges = append(out.ResourceChanges, rc)
			continue
		}
		if !slices.Contains(rc.Change.Actions, "create") {
			continue
		}
		rc.Change = Change{Actions: []string{"create"}, After: rc.Change.After,
			AfterUnknown: rc.Change.AfterUnknown, Importing: rc.Change.Importing}
		out.ResourceChanges = append(out.ResourceChanges, rc)
	}
	return &out
}

// ListableEntries left with rule 1 (DG1a). It answered the addresses a new
// entry of the owner's delete list would admit, which is what the sentence a
// managed refusal ends with offered (managed.DeleteAdvice): under rule 1 no
// entry admits a removal — an irreplaceable one is refused for what it deletes
// and a recreatable one is admitted already — so there is no address to offer
// and no advice to give, and a refusal that named one would name a way past
// that does not work. What replaces the advice for the one removal a person can
// still act on — an IAM grant to somebody the roster does not record (D3454) —
// is the membership command's own (DG5), and the delete list, its entry rule
// and DeleteAdvice retire with it (DG1b, DG1c).

// removesUnderAnotherAddress: a change whose actions remove an object (a
// delete, or a replace in either order) is listed by its own address, but the
// object it removes is the one in before — and with a moved block that object
// was at previous_address. `moved { from = A, to = B }` with B in neither the
// state nor the configuration plans address=B, previous_address=A,
// actions=[delete], action_reason=delete_because_no_move_target, with A's
// object in before: an approval of B would delete A. So the delete rule refuses
// a removal whose previous_address is set and differs from its address, and
// one whose reason is delete_because_no_move_target on its own, so either
// signal alone refuses it. A deposed object of the address keeps its address
// and is the address's own; it is judged on its own before like any other.
func removesUnderAnotherAddress(rc ResourceChange) bool {
	return (rc.PreviousAddress != "" && rc.PreviousAddress != rc.Address) ||
		rc.ActionReason == "delete_because_no_move_target"
}

// movedRemovalReason is the refusal removesUnderAnotherAddress gives.
func movedRemovalReason(rc ResourceChange) string {
	from := rc.PreviousAddress
	if from == "" || from == rc.Address {
		from = "another address"
	}
	return "the object it removes was moved here from " + safetext.Field(from) + " (" + safetext.Field(orNone(rc.ActionReason)) + "), and the delete list names addresses, not moved objects"
}

func orNone(s string) string {
	if s == "" {
		return "no action_reason"
	}
	return s
}
