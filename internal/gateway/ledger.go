package gateway

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/pricing"
)

// How a call was priced and settled, as the log line says.
const (
	pricedTable    = "table"    // the serving model's rates
	pricedMax      = "max"      // an unknown serving model: the table's maximum rates
	pricedSurprise = "surprise" // a dimension the request didn't allow: maximum rates × SurpriseMultiplier
	pricedTier     = "tier"     // a service tier no one prices: the rates the call was priced at × ConservativeTierMultiplier, floored by the provider's report on a partial call
	pricedReported = "reported" // the cost the provider reported for a complete call, plus the route's fee: what a provider call settles at (D2640)

	settledUsage    = "usage"    // the usage a complete response reported
	settledPartial  = "partial"  // input and cache from message_start, plus the reserved output
	settledReserved = "reserved" // the full reservation: the gateway couldn't tell
	settledZero     = "zero"     // an upstream error status, or nothing was sent
)

// haltedMessage is the refusal every call gets once the run halted.
func (s *Server) haltedMessage() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.haltMsg, s.halt != nil
}

// refusalNow is the sentence this call is refused with before anything of it
// is read, and whether there is one: the run's own halt, which refuses every
// call of every stage, or a stage limit's stop, which refuses the stage it
// stopped and nothing else (T7.2). The two are read in that order because a
// run-wide halt is the wider one: after a cap halt even the checkpoint stage
// is refused, and after a stage stop only the stopped stage is.
//
// A call that arrives with no stage running is refused by the stage it has no
// stage to belong to (handleMessages' own "no stage is running"), so the stop
// reads the name of the stage that is there.
func (s *Server) refusalNow() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.halt != nil {
		return s.haltMsg, true
	}
	return s.stoppedStageLocked()
}

// stoppedStageLocked is refusalNow's stage half: the sentence a stopped
// stage's calls are refused with, and whether the running stage is the
// stopped one. The caller holds s.mu.
func (s *Server) stoppedStageLocked() (string, bool) {
	if s.stoppedStage == "" || s.stage == nil || s.stage.st.Name != s.stoppedStage {
		return "", false
	}
	return s.stageStopMsg, true
}

// reserve holds w for a call, and returns 0. In enforce mode a call whose
// worst case can't fit under the cap even with nothing else in flight
// (used + w > cap) is refused with 403 and halts the run: it and every
// later call get the halt's message. A call that would fit but for other
// calls' reservations, which over-count what those calls will cost, is
// refused with a retryable 429 and no halt: the cap may well hold once
// they settle. In observe mode a call is counted and logged instead,
// never refused.
//
// A stage limit decides first (T7.2): it is the tighter bound, its stage
// budget being a fraction of the cap this reserve enforces, and the stop it
// leaves is the stopped stage's own, never a run-wide halt (stageLimitLocked).
func (s *Server) reserve(ctx context.Context, st *stageState, w pricing.Micros) (refusal string, status int) {
	s.mu.Lock()
	msg, status := s.stageLimitLocked(st, w)
	s.mu.Unlock()
	if status != 0 {
		return msg, status
	}
	if s.o.Lease != nil {
		return s.reserveLease(ctx, st, w)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.halt != nil {
		return s.haltMsg, http.StatusForbidden
	}
	over := s.o.Cap > 0 && satAdd(s.used, w) > s.o.Cap
	if over || (s.o.Mode == Observe && s.wouldHalted) {
		if s.o.Mode == Enforce && st.side {
			s.log.Warn("budget: side call refused", "stage", st.st.Name,
				"cap_micros", int64(s.o.Cap), "used_micros", int64(s.used), "needed_micros", int64(w))
			return fmt.Sprintf("fugaro: the run cap %s cannot hold this call (%s spent)", dollars(s.o.Cap), dollars(s.used)), http.StatusForbidden
		}
		if s.o.Mode == Enforce {
			h := Halt{
				Reason: "run_cap",
				Detail: fmt.Sprintf("run cap %s reached (%s spent, %s needed)", dollars(s.o.Cap), dollars(s.used), dollars(w)),
				At:     time.Now().UTC(),
			}
			s.haltMsg = fmt.Sprintf("fugaro: budget halted: run cap %s reached (%s spent)", dollars(s.o.Cap), dollars(s.used))
			if s.used == 0 {
				// Nothing was spent, so the cap wasn't "reached": the call
				// alone is bigger than it.
				h.Detail = fmt.Sprintf("run cap %s cannot hold a call that needs up to %s (nothing spent)", dollars(s.o.Cap), dollars(w))
				s.haltMsg = fmt.Sprintf("fugaro: budget halted: run cap %s cannot hold a call that needs up to %s", dollars(s.o.Cap), dollars(w))
			}
			s.haltLocked(h, s.haltMsg, st.st.Name, true)
			return s.haltMsg, http.StatusForbidden
		}
		s.wouldHalted = s.wouldHalted || !st.side
		st.rep.WouldHalt++
		s.log.Warn("budget: would halt (observe)", "stage", st.st.Name,
			"cap_micros", int64(s.o.Cap), "used_micros", int64(s.used), "reserved_micros", int64(s.reserved), "needed_micros", int64(w))
	} else if s.o.Mode == Enforce && s.o.Cap > 0 && satAdd(satAdd(s.used, s.reserved), w) > s.o.Cap {
		st.rep.Waited++
		s.log.Info("budget: call waits for calls in flight", "stage", st.st.Name,
			"cap_micros", int64(s.o.Cap), "used_micros", int64(s.used), "reserved_micros", int64(s.reserved), "needed_micros", int64(w))
		return "fugaro: the run's budget is held by calls still in flight; retry shortly", http.StatusTooManyRequests
	}
	s.reserved = satAdd(s.reserved, w)
	s.checkLocked()
	return "", 0
}

// stageLimitLocked is the stage limit's decision on a call about to reserve w,
// and it is asked before the cap's own arithmetic (T7.2). A stage limit is
// tighter than the cap by construction -- a stage budget is a fraction of it --
// so the call the limit refuses is a call the cap would have admitted, and the
// reason the run records has to be the stage's.
//
// A limit that stops is a stop of the stage the call belongs to, and nothing
// wider: s.halt stays nil, so the runner's next stage -- the checkpoint call
// T7.2 leaves admissible -- is served as any stage is. The stop is delivered on
// Halted() exactly once, as a halt is, because the runner's halt watcher is
// what records it and stops the agent (T7.3 turns it into a checkpoint); a
// second delivery, from a later run-wide halt, would panic on the closed
// channel (deliverLocked).
//
// In observe mode the stop is counted and logged instead, exactly as the cap's
// would-halt is: observe is the mode a repository runs under to see what
// enforcing would do to it, so a limit that refused there would be enforcing in
// the one mode that promises it never does. Nothing is stopped, nothing is
// delivered, and st.rep.WouldHalt is the figure a reader of the stage's report
// counts those calls by (the cap's would-halts are in the same field).
//
// The caller holds s.mu.
func (s *Server) stageLimitLocked(st *stageState, w pricing.Micros) (string, int) {
	l := s.o.StageLimit
	if l == nil {
		return "", 0
	}
	if msg, stopped := s.stoppedStageLocked(); stopped {
		// The backstop: a call that read no refusal of its own -- one that
		// passed ServeHTTP before the stage was stopped -- is refused by the
		// stop like every other call of the stopped stage.
		return msg, http.StatusForbidden
	}
	dec := l.Stop(StageLimitView{
		Stage:  st.st,
		Report: st.rep,
		Ended:  s.ended,
		Ledger: s.ledgerLocked(),
		Needed: w,
	})
	if dec.Reason == "" {
		return "", 0
	}
	if s.o.Mode == Observe {
		st.rep.WouldHalt++
		s.log.Warn("budget: stage would stop (observe)", "stage", st.st.Name,
			"reason", logValue(dec.Reason), "detail", logValue(dec.Detail))
		return "", 0
	}
	h := Halt{Reason: dec.Reason, Scope: "run", Detail: dec.Detail, At: time.Now().UTC()}
	if st.side {
		s.log.Warn("budget: side call refused", "stage", st.st.Name, "reason", logValue(dec.Reason), "detail", logValue(dec.Detail))
		return "fugaro: " + haltText(h), http.StatusForbidden
	}
	msg := "fugaro: budget halted: " + haltText(h)
	s.stoppedStage, s.stageStopMsg = st.st.Name, msg
	s.deliverLocked(h)
	s.log.Warn("budget: stage stopped", "stage", st.st.Name, "reason", logValue(dec.Reason), "detail", logValue(dec.Detail))
	return msg, http.StatusForbidden
}

// charge is how a call settles.
type charge struct {
	amount       pricing.Micros
	unreconciled pricing.Micros
	model        string // the serving model, for ByModel
	unparsed     bool   // a 2xx settled at its reservation
	tokens       int64  // reported tokens
	sent         bool   // the call reached the upstream (it counts as a call)
	// streamCut is which end ended a streamed 2xx before its terminal event
	// (the closed set in forward.go), or "" for a whole stream: the model
	// never finished its answer, whatever the call settled as. It is not
	// unparsed and not a violation. StageReport.StreamsCut counts only the
	// upstream's cuts, the lost answer a runner retries a stage for; every
	// cut is logged with its side.
	streamCut string
	violation string // a surprise pricing dimension
	// serviceTier is the usage.service_tier value the response reported and
	// the call was charged conservatively for, as a message shows it
	// (`"priority"`, `12` for a value that isn't a string). It is recorded
	// on the stage and in the call log, and it is not a violation: the
	// provider's own answer, not the agent's request, is where it came
	// from, and the conservative charge is what bounds it. "" for every
	// call the table priced, the standard tier included.
	serviceTier string
	route       string         // the provider route the call went to; "" is Anthropic
	reported    pricing.Micros // the cost the provider reported: what a complete call on a provider route settles at, and the figure the split and the band are over
	// hasReport says `reported` above is a figure the gateway records, and is
	// what the per-model report split and the band are over (F7, D2650). It
	// is set by recordReport, with `reported` itself and nowhere else, so the
	// three agree by construction: a stage's ReportedBy is its Reported model
	// by model, and its band is over exactly the calls its report is over.
	hasReport bool
	// tableLo and tableHi are what the price table would have charged this
	// call at the cheapest and dearest end of the row it was priced at, with
	// no route fee and no multiple either (D2650, SA1.6): the multiple the
	// charge carries is what an estimate adds at a tier the table does not
	// price (F12), and a band that carried it would put every reported call
	// of such a tier below its own band. They are taken over the usage the
	// report is over, never the reserved output a partial call is charged
	// for: the provider never produced that output, and pricing it into the
	// band would put the call's report below the band for good. hasRow says
	// the call has both ends: it is a call whose row the table knows, which a
	// call priced at the table's maximum has only when its pin is known
	// (RS7). A call with neither end is in no band and no drift alarm.
	tableLo, tableHi pricing.Micros
	hasRow           bool
	// agentID is Claude Code's x-claude-code-agent-id for this call: the
	// sub-agent that made it, or "" for the main session. The stage's
	// report counts the distinct ones.
	agentID string
	// tier is the credentials service's tier for this call (TierA, TierB,
	// TierC), read off the answer that served it (C1.15); "" for every call
	// that did not go through the service, which settles as it always did.
	// It decides whether the call is notional or money (C1.16, D140).
	tier string
	// chain is the answer the credentials service wrote for this call (C1,
	// contract-table.md): the source that served, whether it was a fallback,
	// and the model that served. Its zero -- a call the service did not answer
	// -- leaves the call settling exactly as it did before the member existed.
	//
	// **Nothing fills it yet.** The members are response headers the service
	// writes only to a caller that sent the stage header, and both the read and
	// the option that turns it on are CS2's (chainwire.go, Options.ChainServed):
	// CS2 fills this field where it reads the answer, in forward.go beside the
	// serviceAnswer call that already reads the tier. Every call this tree
	// serves today therefore carries a zero here and settles exactly as it did
	// before, and the chain tests are the only callers that fill one.
	//
	// **What the ledger does with a filled one (CS8, D140), and what it does
	// not.** The rows and the fallback money are the ledger's own: a settled
	// call's model rows, its per-stage report split and band and the run's
	// last-settled model follow the SERVED model and not the name the response
	// body claims in place of it (a source entry may name a model -- a written
	// downgrade -- and a route's spelling differs from the canonical one, CS3,
	// so the body carries the model the agent asked for and only the answer says
	// which model served), and a fallback a metered source paid for is real
	// money, charged, held to the caps and counted into fallbackUSD like any
	// other key call, which is what Cost.FallbackUSD reports. The AMOUNT is not
	// the ledger's: it is the figure forward.go's fromUsage priced, and pricing
	// the call at the served model's rates, band and pinSpelling is the other
	// half of this same member -- CS2's, in CS2's forward.go, because the answer
	// is only in hand after serviceAnswer and fromUsage runs with it.
	//
	// The two halves must land together, which is why this comment names the
	// coupling: an amount priced at the model the body named, filed under the
	// row of the model that served, would put one model's price under another
	// model's name and take its band from a row the call was never charged at.
	// The answer is zero until CS2 prices by it, so no call can be filed that
	// way today, and fromUsage taking `serving` from this member -- one line,
	// where it reads t.model now -- is what keeps it so.
	chain ChainAnswer
	// usage is the call's reported token counts as the gateway priced them,
	// which is what the run's cache totals are summed from and what its
	// per-model token counts are keyed by (G1.2). The counts are the call's
	// own, whatever served it: the call a switch follows is as often an
	// ordinary one as a tier A one, and the cache reads here are what the
	// switch's cache-miss cost is estimated from (F24). The cache writes keep
	// their 5m and 1h TTLs apart -- a response that reported one unsplit count
	// is booked at the dearest write the request allowed (usageAcc.usage) --
	// which is the split the run's record answers design §3's prompt-caching
	// risk with (a compressed session's cache prefix can change, turning cheap
	// reads into dearer writes).
	usage pricing.Usage
	// pricedModel is the model the gateway priced this call under: the model
	// the request named, which the gateway admitted as a pin and charged the
	// table's rates for. It is what the per-model token counts are keyed by,
	// and it is not the charge's `model`, which is the serving model an
	// upstream response named: that is the upstream's claim, and it may be a
	// snapshot of the pin or another model entirely. The dollars follow the
	// claim (that is where the money went); the counts a repricing of the run
	// reads back follow the run's own choice.
	pricedModel string
	// usageRead is true for a call whose usage this gateway read (its report,
	// complete or partial). A call that settled with no usage -- one that
	// never reached the upstream, a relayed model or provider error, a
	// redirect, a 2xx whose usage did not parse -- says nothing about what
	// the run had cached, and that is not zero (F24).
	usageRead bool
}

// servedModel is the model this call is accounted by: the canonical id the
// credentials service's answer named, which is the model that actually served
// it, or the response's own claim for every call the service did not answer
// (CS8, C1's X-Fugaro-Model).
//
// The answer wins and the body's claim does not, which is the whole reason the
// member travels on the answer: a source entry may name a model (a written
// downgrade) and a route's own spelling differs from the canonical one (CS3),
// and the answer is where the model the call was really sent to is written
// down. Pricing the call by the name the body carries would charge the model
// the agent asked for while another model answered.
//
// It names the model the call is FILED under: the model rows, the per-stage
// report split and band, and the run's last-settled model. The rates the amount
// was taken at are decided in forward.go's fromUsage, which must take its
// serving model from this same member (CS2) -- the ledger is handed an amount
// and cannot reprice it -- and charge.chain's comment carries why the two land
// together.
func (c charge) servedModel() string {
	if c.chain.Model != "" {
		return c.chain.Model
	}
	return c.model
}

// recordReport takes the provider's own figure for this call into the charge,
// with the two ends of the row the call's band is taken from (F7, D2650,
// SA1.6). It is one function because the three figures must be over the same
// calls: `reported` is the run's comparison total, the split by serving model
// and the band are what a reader puts beside it, and a report recorded where
// `reported` is not (a route that reports no cost, a partial call the report
// does not floor) would leave the split and the band describing calls the
// run's own report total leaves out.
//
// The band is the row's own charge, with no route fee and no multiple: the
// conservative tier and surprise multiples are what a charge adds to an
// estimate (F12), and a band that carried them would sit above the report of
// every call at a tier the table does not price -- doubled on a flat-ended
// row, which is where the drift alarm reads it.
//
// u is the usage the report is over: a partial call is charged for the output
// it reserved, but the provider reported on what it sent, and a band over the
// reserved output would sit above the report by the output that never came.
func (c *charge) recordReport(rep pricing.Micros, lo, hi pricing.Rates, u pricing.Usage, haveRow bool) {
	c.reported, c.hasReport = rep, true
	c.hasRow = haveRow
	if haveRow {
		c.tableLo, c.tableHi = lo.Cost(u), hi.Cost(u)
	}
}

// settle releases a call's reservation w and charges it. An amount above
// w is charged whole and counted as overrun.
//
// A tier-A call is charged as notional (C1.16, D140): it is what the run's
// subscription paid, not money, so it never enters the ledger's spend, the
// stage's Used, an overrun or the by-tier split, and no cap can be reached
// by it. It is still counted — the calls, the tokens, the model split and
// the total figure are what a reader wants of an OAuth run — which is what
// distinguishes it from a call that was not charged at all.
func (s *Server) settle(st *stageState, w pricing.Micros, c charge) {
	s.mu.Lock()
	defer s.mu.Unlock()
	// The model this call's rows, its report split and band and the run's
	// last-settled model follow: the credentials service's answer when it named
	// one, the response's own claim otherwise (CS8, C1's X-Fugaro-Model). The
	// amount charged is the figure forward.go priced, not one taken here.
	served := c.servedModel()
	if st.side && s.o.Lease != nil {
		s.sideReserved -= w
	}
	s.reserved -= w
	if s.reserved < 0 { // never: every settle matches one reserve
		s.log.Error("budget: a settle released more than was reserved", "stage", st.st.Name, "reserved_micros", int64(s.reserved), "released_micros", int64(w))
		s.reserved = 0
	}
	real := c.tier != TierA
	if real {
		s.used = satAdd(s.used, c.amount)
		// What a fallback spent, when a metered source paid for it (C1, CS8,
		// D140): a paid fallback is settled against the caps as any key call
		// -- it is in used above, in its stage's Used and in every overrun it
		// caused, exactly like the call it fell back from -- and this is the
		// part of that money that bought a source other than the chain's
		// first, which Cost.FallbackUSD reports. It is real money and only
		// real money: a fallback a subscription served is notional, is in
		// notional above, and is in no fallback figure at all, because no
		// dollar of it was paid (P12).
		if c.chain.Fallback {
			s.fallbackUSD = satAdd(s.fallbackUSD, c.amount)
		}
	} else {
		s.notional = satAdd(s.notional, c.amount)
	}
	var over pricing.Micros
	if real && c.amount > w {
		over = c.amount - w
		s.overrun = satAdd(s.overrun, over)
	}
	// The last call's cache reads and model, for the estimate a switch
	// carries (F24): the next call's answer may say it moved credentials,
	// and what that costs is this call's cached context re-read on the new
	// tier. Only a call that reported usage speaks for the run's cache: a
	// call that settled with none at all leaves the figure unknown, which is
	// not zero -- the call before it may well have read a cached context,
	// and a switch after it must record itself unmeasured rather than as a
	// miss that cost nothing (F24).
	// A side call leaves the last-call cache state to the stage it runs
	// beside.
	if c.usageRead {
		if !st.side {
			s.lastCacheRead, s.lastCacheKnown = c.usage.CacheRead, true
		}
		// The run's cache totals are of the calls whose usage was read, for
		// the same reason the switch estimate is: a call that reported none
		// says nothing about what the run had cached, and adding its zero
		// would read as a cache that did nothing (P12, F24).
		s.cacheRead = int64(satAdd(pricing.Micros(s.cacheRead), pricing.Micros(c.usage.CacheRead)))
		s.cacheWrite = int64(satAdd(pricing.Micros(s.cacheWrite), pricing.Micros(c.usage.CacheWrite5m+c.usage.CacheWrite1h)))
		// The run's token counts by the model the gateway priced this call
		// under, which its record carries so `fugaro estimate` can price the
		// run's usage again on another model (G1.2, F8). The same gate, the
		// same calls and the same place as the totals above, and deliberately
		// so: summed here rather than into a stage's report, a call that
		// settles after its stage's report was taken is in the run's figures
		// either way, and the per-model sums and the cache totals stay the
		// same tokens counted two ways.
		s.modelTokens[c.pricedModel] = addUsage(s.modelTokens[c.pricedModel], c.usage)
	} else if !st.side {
		s.lastCacheRead, s.lastCacheKnown = 0, false
	}
	if !st.side {
		s.lastModel = served
	}
	r := &st.rep
	if c.sent {
		r.Calls++
	}
	// A call the gateway couldn't send still names an agent that asked for
	// it, and a sub-agent is spawned whether or not its call left.
	if c.agentID != "" {
		if _, seen := st.agents[c.agentID]; !seen {
			st.agents[c.agentID] = struct{}{}
			r.Agents = len(st.agents)
		}
	}
	if real {
		r.Used = satAdd(r.Used, c.amount)
		if c.amount > 0 && (c.tier == TierB || c.tier == TierC) {
			r.ByTier[c.tier] = satAdd(r.ByTier[c.tier], c.amount)
		}
	} else {
		r.Notional = satAdd(r.Notional, c.amount)
		if c.amount > 0 {
			r.NotionalBy[served] = satAdd(r.NotionalBy[served], c.amount)
		}
	}
	if c.amount > 0 {
		r.ByModel[served] = satAdd(r.ByModel[served], c.amount)
		if c.route != "" {
			r.ByRoute[c.route] = satAdd(r.ByRoute[c.route], c.amount)
		}
	}
	if c.usageRead {
		// The stage's tokens by the model that served the calls, so a
		// reader's row for a model carries its dollars and its tokens
		// together (F25). It is the same gate as Tokens and as the run's own
		// per-model counts: a call whose usage the gateway could not read
		// contributed no tokens anywhere.
		r.TokensBy[served] = addUsage(r.TokensBy[served], c.usage)
	}
	r.Reported = satAdd(r.Reported, c.reported)
	// The per-model report and the table's band are over the calls the
	// gateway recorded a report for, and a call it recorded none for is
	// counted instead (F7, D2650): the two answer what the providers said
	// their calls cost and what the table predicts for those same calls, so a
	// call the table settled itself has no provider figure to put beside it,
	// and a call whose response carried one the gateway does not record --
	// one the Anthropic upstream served, a partial call no report floors --
	// is in no split the run's own report total carries either. Only a call
	// the gateway sent can be counted, which is the gate Calls has too.
	if c.hasReport {
		r.ReportedBy[served] = satAdd(r.ReportedBy[served], c.reported)
		if c.hasRow {
			r.TableLoBy[served] = satAdd(r.TableLoBy[served], c.tableLo)
			r.TableHiBy[served] = satAdd(r.TableHiBy[served], c.tableHi)
		}
	} else if c.sent {
		r.UnreportedCalls++
	}
	// The run's own figures are kept here rather than summed from the
	// stages' reports: a call that settles after its stage's report was
	// taken is in these and in no report at all (F24).
	if c.hasReport {
		s.reportedBy[served] = satAdd(s.reportedBy[served], c.reported)
		if c.hasRow {
			s.tableLoBy[served] = satAdd(s.tableLoBy[served], c.tableLo)
			s.tableHiBy[served] = satAdd(s.tableHiBy[served], c.tableHi)
		}
	} else if c.sent {
		s.unreportedCalls++
	}
	r.Unreconciled = satAdd(r.Unreconciled, c.unreconciled)
	r.Overrun = satAdd(r.Overrun, over)
	if c.unparsed {
		r.UsageUnparsed++
	}
	if c.streamCut == cutUpstream {
		r.StreamsCut++
	}
	r.Tokens = int64(satAdd(pricing.Micros(r.Tokens), pricing.Micros(c.tokens)))
	if c.violation != "" && !contains(r.Violations, c.violation) {
		r.Violations = append(r.Violations, c.violation)
	}
	if c.serviceTier != "" {
		// Recorded the way a violation is, field and value, so a reader can
		// tell the two apart at a glance: this one was charged, not refused.
		r.ServiceTiers.Add("usage.service_tier " + c.serviceTier)
	}
	if over > 0 {
		s.log.Warn("budget: call cost more than its reservation", "stage", st.st.Name, "model", logValue(served),
			"reserved_micros", int64(w), "charged_micros", int64(c.amount), "overrun_micros", int64(over))
	}
	s.checkLocked()
}

// settleProbe charges a probe the credentials service made while answering
// this run's call (C1.12), by the tier the probe was made on (C1.16): a
// probe on tier A is notional, a probe on any other tier is money, exactly as
// the call that owed it settles.
//
// It is not a settle: there is no reservation to release. A probe is made
// inside the service's answer to one client request, and that request's own
// reservation is what covers the service's work (C1.11) — the probe is a
// second upstream call inside it, so the run pays for it over and above what
// the request reserved and the amount is charged whole rather than against
// w. The overrun bookkeeping is left alone for the same reason: an overrun is
// a reservation the call outgrew, and this is not a reservation.
//
// It leaves the last call's cache state untouched too (F24): what the run had
// cached is the answering call's own usage, and a probe -- a minimal call the
// service built, whose answer is closed unread -- says nothing about it.
func (s *Server) settleProbe(st *stageState, tier, model string, amount pricing.Micros) {
	if amount <= 0 || tier == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	real := tier != TierA
	if real {
		s.used = satAdd(s.used, amount)
	} else {
		s.notional = satAdd(s.notional, amount)
	}
	r := &st.rep
	r.Calls++ // it is a call: it reached the upstream and somebody paid for it
	if real {
		r.Used = satAdd(r.Used, amount)
		if tier == TierB || tier == TierC {
			r.ByTier[tier] = satAdd(r.ByTier[tier], amount)
		}
	} else {
		r.Notional = satAdd(r.Notional, amount)
		r.NotionalBy[model] = satAdd(r.NotionalBy[model], amount)
	}
	r.ByModel[model] = satAdd(r.ByModel[model], amount)
	// A probe carries no report -- the service closes its answer unread --
	// so it is one of the calls the run's report is not over (F7). It is
	// counted where every other call that carried none is, so that the
	// record's own call count, its reports and this figure agree.
	r.UnreportedCalls++
	s.unreportedCalls++
	s.log.Info("budget: a probe settled", "stage", st.st.Name, "tier", tier,
		"model", logValue(model), "micros", int64(amount), "notional", !real)
	s.checkLocked()
}

// SwitchCost is what one credential switch is estimated to cost (F24,
// D140): the cache the last call had already read, re-read as a miss on the
// tier that answered it. It is a figure about the switch, never about a
// call, and the run records it beside the switch.
type SwitchCost struct {
	// USD is the estimate: (the cached input tokens of the last call) ×
	// (the input rate − the cache-read rate) of the model that call was
	// served by. Zero when Unmeasured.
	USD float64
	// Unmeasured says this gateway cannot estimate the miss, and is what
	// the record shows in place of a figure: the call is moving to tier C,
	// where Claude's cache behaviour through the provider is unmeasured
	// (F24, Checks 46 and 50); or the last call's model has no price in
	// the run's table; or no call has reported usage yet, so what the miss
	// would re-read is not known. A zero would read as free.
	Unmeasured bool
}

// switchCost estimates what moving to tier costs, from the last settled
// call's cache reads (F24). tier is the tier that answered: the new one.
//
// The rate is the run's own price table's row for the model that call was
// served by, which is the same list price on tiers A and B (the credential
// changes, the model does not). It is an estimate and says so: the miss is
// what the cached context costs at the input rate instead of the cache-read
// rate, and the calls that follow it are not in it.
func (s *Server) switchCost(tier string) SwitchCost {
	if tier == TierC {
		return SwitchCost{Unmeasured: true}
	}
	s.mu.Lock()
	model, tokens, known := s.lastModel, s.lastCacheRead, s.lastCacheKnown
	s.mu.Unlock()
	if !known {
		return SwitchCost{Unmeasured: true}
	}
	m, ok := s.o.Prices.Lookup(model)
	if !ok {
		return SwitchCost{Unmeasured: true}
	}
	// µ$ per cached token: what reading it costs as a miss rather than as a
	// hit. A table whose cache-read rate is at or above its input rate (both
	// are validated on their own, so it can be) is a miss that costs
	// nothing, which is what the arithmetic says and not a floor to argue
	// with. The result is an estimate in µ$, the unit the ledger counts in.
	per := m.Rates.InputPerM * (1 - m.Rates.CacheRead)
	u := float64(tokens) * per
	switch {
	case u <= 0:
		return SwitchCost{}
	case u >= math.MaxInt64:
		u = math.MaxInt64
	}
	return SwitchCost{USD: pricing.Micros(math.Round(u)).USD()}
}

func (s *Server) checkLocked() {
	if s.onLedger != nil {
		s.onLedger(s.ledgerLocked(), s.overrun)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// MaxServiceTiers is how many distinct service tier names a stage report, and
// the run record built from its reports, name before the rest are counted in
// one "+N more" entry.
const MaxServiceTiers = 8

// ServiceTierSet is the usage.service_tier values a stage's responses
// reported that the table has no multiplier for ("priority" among them), each
// recorded once, first first.
//
// A tier the table does not price no longer ends its stage (design §6.1): the
// call is charged conservatively and the stage goes on, so a provider that
// answered a different tier on every call would otherwise grow the stage
// report, and the run record built from it, with the call count. List bounds
// what those carry: the first MaxServiceTiers distinct names, then one
// "+N more" entry standing for the distinct names beyond them. The set itself
// keeps every name it has seen -- a count of distinct values cannot be kept
// without them, and a name per call the run paid for is nothing beside the
// call -- while what a reader, a log line and the stored record pay for is
// what List prints.
type ServiceTierSet struct {
	names []string
	seen  map[string]struct{}
}

// Add records one tier name, once.
func (s *ServiceTierSet) Add(name string) {
	if _, dup := s.seen[name]; dup {
		return
	}
	if s.seen == nil {
		s.seen = make(map[string]struct{}, MaxServiceTiers)
	}
	s.seen[name] = struct{}{}
	s.names = append(s.names, name)
}

// Merge adds every name o saw, in o's own order: a run's record is the union
// of its stages' reports, and the count the "+N more" entry stands for is of
// distinct values across them all.
func (s *ServiceTierSet) Merge(o ServiceTierSet) {
	for _, name := range o.names {
		s.Add(name)
	}
}

// List is what a report, a log line and the record carry: the first
// MaxServiceTiers distinct names, then one "+N more" entry when further
// distinct names were seen, N of them. The entry is not a tier name and
// cannot be mistaken for one: every name recorded is "usage.service_tier"
// and a value.
func (s *ServiceTierSet) List() []string {
	if len(s.names) <= MaxServiceTiers {
		return slices.Clone(s.names)
	}
	out := make([]string, 0, MaxServiceTiers+1)
	out = append(out, s.names[:MaxServiceTiers]...)
	return append(out, fmt.Sprintf("+%d more", len(s.names)-MaxServiceTiers))
}

// clone is the copy a report hands out, so a stage that goes on recording
// tiers cannot change a report a reader already holds.
func (s ServiceTierSet) clone() ServiceTierSet {
	out := ServiceTierSet{names: slices.Clone(s.names)}
	if len(s.seen) > 0 {
		out.seen = make(map[string]struct{}, len(s.seen))
		for name := range s.seen {
			out.seen[name] = struct{}{}
		}
	}
	return out
}

// dollars formats µ$ as "$12.34", with more digits below a cent so a
// small cap isn't printed as $0.00.
func dollars(m pricing.Micros) string {
	if m > 0 && m.USD() < 0.01 {
		return strings.TrimRight(fmt.Sprintf("$%.6f", m.USD()), "0")
	}
	return fmt.Sprintf("$%.2f", m.USD())
}

// satAdd adds two amounts, saturating at the largest Micros; negative
// amounts count as 0.
func satAdd(a, b pricing.Micros) pricing.Micros {
	a, b = max(a, 0), max(b, 0)
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

// addUsage adds two reported counts, kind by kind, saturating at the largest
// int64 the way satAdd does for money: a stage's per-model sum is bounded,
// never wrapped.
func addUsage(a, b pricing.Usage) pricing.Usage {
	add := func(x, y int64) int64 { return int64(satAdd(pricing.Micros(x), pricing.Micros(y))) }
	return pricing.Usage{
		Input:        add(a.Input, b.Input),
		CacheWrite5m: add(a.CacheWrite5m, b.CacheWrite5m),
		CacheWrite1h: add(a.CacheWrite1h, b.CacheWrite1h),
		CacheRead:    add(a.CacheRead, b.CacheRead),
		Output:       add(a.Output, b.Output),
		WebSearches:  add(a.WebSearches, b.WebSearches),
	}
}

// satMul multiplies an amount by n ≥ 0, saturating.
func satMul(a pricing.Micros, n int64) pricing.Micros {
	a, n = max(a, 0), max(n, 0)
	if a == 0 || n == 0 {
		return 0
	}
	if int64(a) > math.MaxInt64/n {
		return math.MaxInt64
	}
	return a * pricing.Micros(n)
}
