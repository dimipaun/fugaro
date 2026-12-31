package cli

// fugaro runs show and the chain block it shares with diagnose
// (docs/run-limit-carry-over L6, spec §7, D1055, D1056): for one run, the chain
// it belongs to, each dimension's limit, used and remaining, the layer each
// limit's source names, and whether the chain is enforced. A halted run's first
// question is how much is left (D1055), so diagnose prints the same block
// beside the halt — this file holds the one reading both commands make.
//
// The block is the shape L7's launch reply carries as `chain` and `limits[]`
// (D1056), so ChainLimits and ChainLimit are the two commands' one definition of
// it: a consumer that reads the document a launch answered and the document
// `runs show --json` prints is reading the same members.
//
// The file holds the message block both commands print as well
// (docs/run-messages, RM10): the run's own account of every message it saw,
// which `runs show` reads off the record alone and a diagnosis cross-checks
// against the message objects under tokens/.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/runindex"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

// runsShowDocVersion is the version of the document `runs show --json` prints
// (schemas/runs-show.schema.json): members are only ever added within it, so a
// renamed or re-meant member is a new member under a new name.
const runsShowDocVersion = 1

// ChainLimits is one run's chain as both commands print it: the run that began
// the chain, how many runs the link reached, whether the figures are the budget
// database's (D1046) and one row per dimension the chain bounds.
//
// The chain's id is the *root* run (D1045) and not the run being shown: the
// limit lives in the root launch's stored task and the spend is the whole
// chain's, so a reader that named the shown run would be reading a chain of one
// — the shortening D1047 forbids.
type ChainLimits struct {
	// Chain is the root run id, and empty for the one read that stopped at a
	// gap: the run that began the chain is behind a hop the bucket no longer
	// holds anything under, so its id was never read (runstore.Chain).
	Chain string `json:"chain"`
	// RunCount is how many runs of the chain the link reached, the shown run
	// among them. A chain of one is the ordinary shape of a first run.
	RunCount int `json:"run_count"`
	// Enforced is whether the money and token figures are the budget
	// database's. It is false when the installation's budget is off, where the
	// records are the figures and the chain is a report and not a stop (D1046,
	// T10).
	Enforced bool `json:"enforced"`
	// LimitsRead is whether the chain's limit was read at all: the figure lives
	// in the stored task of the run that began the chain, and the bucket ages a
	// run's objects out, so a chain whose root is older than that window has no
	// limit left to read. It is what tells an empty Limits apart from a chain
	// that bounds nothing — an empty array under a false one says the limit is
	// unknown, not that the chain is unbounded: read for each other, a chain
	// whose limit is unknown becomes a chain nothing bounds, which is what the
	// dimension-level null of an unmeasured figure prevents one level down
	// (D1051).
	LimitsRead bool `json:"limits_read"`
	// Limits are the dimensions the chain's own limit bounds, in the order
	// every message about them reads: dollars, tokens, wall time, review
	// rounds. A dimension the chain sets no figure for is absent rather than
	// present at zero: nothing bounds it. Empty under a true LimitsRead is a
	// chain that bounds none of the four.
	Limits []ChainLimit `json:"limits"`
}

// ChainLimit is one dimension of a chain's limit: the figure, what the chain
// has spent of it, what is left, and the layer the figure came from.
//
// Every amount is in the dimension's own unit (runstore.Amount) — micro-dollars
// for the money, the unit the ledger, the caps and every other document count
// in, whole tokens, seconds for the wall time and a count for the rounds — so a
// consumer reads `dimension` and knows what the number is. The three amounts are
// the engine's own figures and are never converted here: the launch reply
// carries this same block (D1056), and a conversion in one document and not the
// other is the drift the shared shape exists to prevent.
//
// Used and Remaining are absent together and only for a dimension the chain does
// not measure: with the budget off no run record carries a token total, so that
// dimension is reported unmeasured rather than approximated (D1051, F8), and a
// zero there would say the chain spent nothing.
type ChainLimit struct {
	Dimension runstore.Dimension `json:"dimension"`
	Limit     runstore.Amount    `json:"limit"`
	Used      *runstore.Amount   `json:"used"`
	Remaining *runstore.Amount   `json:"remaining"`
	// Source is the policy layer the figure came from, and for a chain limit
	// that layer is always the chain's own — policy.SourceChain (F4, D1055).
	//
	// It is deliberately not read off the shown run's record. The record's
	// Sources name the layer that set each *merge* key, and the dollar key is
	// also the repository's own per-run cap: a repository that sets
	// budget.per_run_usd in its fugaro.yaml writes `branch` there, so a row
	// read that way labels the chain's figure with a layer the figure did not
	// come from — the failure F4 exists to prevent (spec §2). A chain's limit
	// is the root launch's own figure (D1041) and only the launch's `--max-*`
	// flags write it, so the layer is the chain's wherever the record was
	// written and whatever else the record's merge named.
	Source string `json:"source"`
}

// MessagesDoc is the run's message channel as both commands print it
// (docs/run-messages F13, F24, F25): whether the run reads messages at all, the
// format and flags its runner knows, and one entry per message in number order.
//
// The entries are what the run's record states, and the record is written by
// the run: the agent the run ran can rewrite it, so a fate here is the run's
// account of itself and not proof (F20, F13). A diagnosis reads the message
// objects beside the record and shows a message the record never mentions as
// one the run never read (F18); `runs show` reads the record alone and never
// looks under tokens/.
type MessagesDoc struct {
	// Accepting is whether the run reads messages. False is the run whose
	// recipe has no coder stage — nothing would carry a message (F24) — and
	// the run whose record carries no block at all, which is a runner that
	// predates the channel and which `fugaro tell` refuses (F9).
	Accepting bool `json:"accepting"`
	// Format is the highest message format the run's runner reads, which a
	// sender writes into the message it sends (F25). Zero is the record that
	// carries no block: no runner wrote a format, and a sender has none to
	// agree with.
	Format int `json:"format"`
	// Flags are the flags the run's runner honours, absent when it honours
	// none. A sender refuses a flag the run does not list rather than sending
	// one the runner would read as ordinary text (F25).
	Flags []string `json:"flags,omitempty"`
	// Messages is one entry per message, in number order. Empty is a run that
	// reads messages and received none, which is not the same run as one whose
	// record carries no block: Accepting tells those apart.
	Messages []MessageFate `json:"messages"`
	// Truncated says the list is short: the channel holds a bounded number of
	// messages, so a record with more entries than that — one a hand wrote, no
	// runner ever writing past the cap (F12) — is printed up to the bound and
	// flagged here, and a diagnosis stops a few numbers past it for the same
	// reason. Absent on every list that is the whole of what was read.
	Truncated bool `json:"truncated,omitempty"`
}

// MessageFate is one message as both commands print it: the number, the fate
// the run's record gives it, who that record says sent it and what became of
// it — and, in a diagnosis, what the message object and the code host still say
// about it.
//
// Every member but Seq, Recorded and the record's own is absent when nothing
// answered it: a message the record never mentions has no fate to show (F18),
// and a message whose object the bucket has reaped has no text (F11).
type MessageFate struct {
	// Seq is the number the message object's own name carries and the record's
	// entry names. It is the identity a later stage, the record and the
	// copy-paste line all use.
	Seq int `json:"seq"`
	// State is the fate the record states — delivered, undelivered, refused or
	// missing (runmsg.State), as the run recorded it. Empty for a message the
	// record does not mention, which a diagnosis shows as never read (F18);
	// Recorded is the member that tells the two apart without reading the
	// words.
	State runmsg.State `json:"state,omitempty"`
	// Recorded is whether the run's record mentions this number at all. False
	// is a message object the run never wrote down: it reached no stage, and
	// the run may not have read it either (F18).
	Recorded bool `json:"recorded"`
	// SentAt, SentBy, Flags, Stage, DeliveredAt and Reason are the record's own
	// fields, redacted like every other string a command reads off the record:
	// the agent the run ran can rewrite them (F20, F13).
	SentAt      *time.Time `json:"sent_at,omitempty"`
	SentBy      string     `json:"sent_by,omitempty"`
	Flags       []string   `json:"flags,omitempty"`
	Stage       string     `json:"stage,omitempty"`
	DeliveredAt *time.Time `json:"delivered_at,omitempty"`
	Reason      string     `json:"reason,omitempty"`
	// Object is whether the message object is still under
	// tokens/<slug>/<run>/messages/, read by a diagnosis and never by
	// `runs show` — nil is "this document did not look", never "there is
	// none". The object is the one part of a message a run cannot have written
	// (D2941), so it is what a fate is cross-checked against (F18, F20).
	Object *bool `json:"object,omitempty"`
	// Expired is a message the record names as undelivered whose object the
	// bucket has reaped after its seven days (F11): the fate survives in the
	// record, the text does not, and there is nothing left to send again.
	Expired bool `json:"text_expired,omitempty"`
	// OverCap is a number past the ones a run reads (F12): a 21st object,
	// which a launcher can write by hand and no runner ever reads.
	OverCap bool `json:"over_cap,omitempty"`
	// Text is the object's own words, redacted, for a message that never
	// reached the agent: an undelivered one, a number the record does not
	// mention, and a hole the run walked past that an object has since filled.
	// Empty for one that did reach a stage, for one whose object is gone, and
	// for a number no run reads.
	Text string `json:"text,omitempty"`
	// Line is the command that sends this message again, built by a diagnosis
	// from the object's own text and the open pull request of the run's branch
	// (F19) — never from anything under runs/, which the run's agent can write.
	Line string `json:"line,omitempty"`
	// LineNote is why Line carries no pull-request number: the code host could
	// not be asked, or has no open pull request on the run's branch, and a
	// number taken from anywhere else would aim the pasted command at whatever
	// it found (F19).
	LineNote string `json:"line_note,omitempty"`
}

// ptrBool is a bool's address, for the member whose absence and whose false
// mean different things: MessageFate.Object is nil for a document that did not
// look under tokens/ and false for one that looked and found nothing.
func ptrBool(v bool) *bool { return &v }

// messagesOf is rec's messages block for the two commands' documents: the
// record's own order, bounded at runmsg.MaxMessages — the channel's own cap,
// above which no runner writes an entry and a hand-edited record may — and with
// every string redacted, since the record is an object a hand and the run's own
// agent can both edit. nil for a record that carries no block, so the member is
// absent rather than an empty one and a run whose runner predates the channel
// prints exactly as it did.
func messagesOf(rec *runstore.Record, red func(string) string) *MessagesDoc {
	if rec == nil || rec.Messages == nil {
		return nil
	}
	src := rec.Messages
	doc := &MessagesDoc{Accepting: src.Accepting, Format: src.Format, Flags: redactAll(src.Flags, red), Messages: []MessageFate{}}
	for i, d := range src.Messages {
		if i == runmsg.MaxMessages {
			// A record with more entries than the channel holds is one a hand
			// wrote; the list stops here and says so rather than printing an
			// unbounded one (F12).
			doc.Truncated = true
			break
		}
		doc.Messages = append(doc.Messages, MessageFate{
			Seq: d.Seq, State: runmsg.State(red(string(d.State))), Recorded: true,
			SentAt: d.SentAt, SentBy: red(d.SentBy), Flags: redactAll(d.Flags, red),
			Stage: red(d.Stage), DeliveredAt: d.DeliveredAt, Reason: red(d.Reason),
		})
	}
	return doc
}

// messageLine is one message's fate as both commands print it: the number, the
// fate the record gives it, the stage it reached and the flags it carried, who
// the record says sent it, and the record's own reason where it carries one.
// Every part goes through oneLine: it is the record's bytes, which the run's
// own agent and a hand can both write.
func messageLine(f MessageFate) string {
	var b strings.Builder
	fmt.Fprintf(&b, "#%d %s", f.Seq, messageFate(f))
	if f.Stage != "" {
		fmt.Fprintf(&b, " in %s", oneLine(f.Stage))
	}
	if f.SentBy != "" {
		fmt.Fprintf(&b, " by %s", oneLine(f.SentBy))
	}
	if len(f.Flags) > 0 {
		fmt.Fprintf(&b, " (%s)", oneLine(strings.Join(f.Flags, ", ")))
	}
	if f.Reason != "" {
		fmt.Fprintf(&b, ": %s", oneLine(f.Reason))
	}
	return b.String()
}

// messageFate words one message's fate. A number the record does not mention is
// the one a diagnosis read off a message object the run never wrote down
// (F18), and a number past the cap is one no run reads however it was written
// (F12); both are "never read" and the rest of the line says which.
func messageFate(f MessageFate) string {
	switch {
	case f.OverCap:
		return "never read: over the cap"
	case !f.Recorded:
		return "never read: the run's record does not mention it"
	case f.State == "":
		// A record a hand edited may carry an entry with no fate at all; it is
		// printed rather than dropped, and it is not read as a fate the
		// vocabulary has.
		return "no fate recorded"
	}
	return string(f.State)
}

// writeMessages prints the message block, the way both commands print it:
// whether the run reads messages at all, then one line per message in number
// order, and under it whatever a diagnosis read back from the object — the
// text, and the command that sends the message again.
func writeMessages(w io.Writer, m *MessagesDoc) error {
	if m == nil {
		return nil
	}
	fmt.Fprintf(w, "\nMessages (as the run recorded them)\n")
	if !m.Accepting {
		if m.Format == 0 {
			fmt.Fprintf(w, "  this run reads no messages: its record carries none of the block a run that reads them writes\n")
		} else {
			fmt.Fprintf(w, "  this run reads no messages: accepting false in the run's record\n")
		}
	}
	for _, f := range m.Messages {
		fmt.Fprintf(w, "  %s\n", messageLine(f))
		if f.Text != "" {
			// The text is the person's own words, so it goes through multiLine
			// and every line of it sits under the word: a message of several
			// lines must read as one message.
			fmt.Fprintf(w, "    text:\n")
			for line := range strings.SplitSeq(strings.TrimRight(multiLine(f.Text), "\n"), "\n") {
				fmt.Fprintf(w, "      %s\n", line)
			}
		}
		if f.Line != "" {
			// Not oneLine: a text of several lines stays one shell word across
			// them, and a line whose newlines were escaped is a command that
			// sends different words than the message held.
			fmt.Fprintf(w, "    %s\n", multiLine(f.Line))
		}
		if f.LineNote != "" {
			fmt.Fprintf(w, "    no --pr: %s\n", multiLine(f.LineNote))
		}
		if f.Expired {
			fmt.Fprintf(w, "    text expired: the message object is gone after the bucket's seven days, so there is nothing left to send again\n")
		}
	}
	if m.Accepting && len(m.Messages) == 0 {
		fmt.Fprintf(w, "  no message reached this run\n")
	}
	// A short list says it is short: the difference between a list of every
	// message and a list that stopped at a bound is the difference between a
	// run that was sent two messages and one that was sent a thousand.
	if m.Truncated {
		fmt.Fprintf(w, "  … more messages are there than are listed: a run reads at most %d of them\n", runmsg.MaxMessages)
	}
	return nil
}

// messageResendLine is the command that sends a message again (F19): `fugaro
// run --repo <owner/name> -- '<text>'`, with `--pr N` when the run's branch has
// an open pull request, so the text steers that pull request and not whatever
// checkout the line is pasted in. The text is the message object's own and
// stands after `--`, quoted, so a text that begins with `-` is never read as a
// flag; the repository is this machine's own name for the run's slug, and the
// number comes from the code host — neither from the run's record, which the
// run's own agent can rewrite (F19, F20).
func messageResendLine(repo string, pr int, text string) string {
	line := "fugaro run"
	if pr > 0 {
		line += " --pr " + strconv.Itoa(pr)
	}
	return line + " --repo " + shellword.Quote(repo) + " -- " + shellword.Quote(text)
}

type runsShowOptions struct {
	cloud  cloudOptions
	repo   string
	asJSON bool
}

func newRunsShowCmd() *cobra.Command {
	var o runsShowOptions
	cmd := &cobra.Command{
		Use:   "show RUN",
		Short: "Show a run's chain and what is left of its limits",
		Long: "Show the chain RUN (a run ID, <repo-slug>/<run-id>, or the last four or\n" +
			"more characters of a run ID) belongs to: the run that began it, each\n" +
			"dimension's limit, what the chain has used of it and what is left, the layer\n" +
			"each limit's source names, and whether the chain is ENFORCED or UNENFORCED.\n" +
			"The run's own status, its outcome and the pull request it is on are printed\n" +
			"too, and the halt of a halted run.\n\n" +
			"A chain is the unit of work whose runs share one limit (D1045): the limit is the\n" +
			"figure the run that began the chain was launched with, and what has been used is\n" +
			"read off the chain's runs — the dollars and tokens from the budget database's\n" +
			"per-run ledgers, the wall time and review rounds from the run records. With the\n" +
			"budget off there is no ledger, the records are the figures, the chain is marked\n" +
			"UNENFORCED, and the token dimension is reported unmeasured rather than\n" +
			"approximated.\n\n" +
			"The wall-time and review-round limits are advisory: no rule enforces them.\n\n" +
			"The bucket ages a run's objects out, so a chain older than that window has a\n" +
			"root whose stored task is gone: the chain itself is still shown and its limit is\n" +
			"reported as one that could not be read (limits_read false) rather than as a chain\n" +
			"that bounds nothing (limits_read true, an empty limits).\n\n" +
			"--json prints {version, repo, run, status, outcome, pr, chain, run_count,\n" +
			"enforced, limits_read, limits[], halt, waits_on[], superseded[], bumped[]}: status is the run as runs ls judges\n" +
			"it, outcome the record's ending (absent while the run is going) and pr the\n" +
			"pull request the run is on (absent when there is none), each limit a\n" +
			"{dimension, limit, used, remaining, source} whose amounts are in the\n" +
			"dimension's own unit: micro-dollars for the money — the unit the budget\n" +
			"database and the rest of the CLI's documents count it in — whole tokens,\n" +
			"seconds and a count.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runRunsShow(cmd, &o, args[0]) },
	}
	f := cmd.Flags()
	f.StringVar(&o.repo, "repo", "", "the repository RUN belongs to (owner/name, or a path inside its checkout; needed only for a bare run ID)")
	f.BoolVar(&o.asJSON, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func runRunsShow(cmd *cobra.Command, o *runsShowOptions, ref string) error {
	ctx := cmd.Context()
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	// repoArg is the one resolver of a --repo value, and this flag is documented
	// as taking a path: `--repo .` in a checkout names that checkout's
	// repository, and a path that resolves to nothing is refused naming the
	// flag. Without it the path would be read as part of a run reference.
	if o.repo, err = repoArg(ctx, o.cloud, o.repo); err != nil {
		return err
	}
	// artifactsRun is the run resolver every command that takes RUN and --repo
	// uses: --repo names the repository a bare run ID belongs to, and a RUN that
	// already carries a slug has to agree with it.
	s, err := artifactsRun(ctx, env, ref, o.repo, resolveRunOpts(cmd, o.asJSON))
	if err != nil {
		return err
	}
	warn := cmd.ErrOrStderr()
	// The run's three objects are read the way `runs ls` reads them (readRun),
	// so the status below is the listing's own judgement of the run and not a
	// second reading of the record.
	objs, err := readRun(ctx, env, s.Slug(), s.RunID())
	if err != nil {
		return err
	}
	if objs.warning != "" {
		fmt.Fprint(warn, objs.warning)
	}
	rec := objs.in.Record
	repo, err := showRunRepo(ctx, env, s, rec)
	if err != nil {
		return err
	}
	// The role check (plan task RS6a) reads the run's own repository, which the
	// record or the stored task names (showRunRepo) and the slug's derived
	// provider turns canonical, and it runs before anything is printed. A run
	// whose repository this machine cannot name is judged at project scope
	// rather than let through (requireProjectAccess).
	if canonical, ok := accessRunRepo(s.Slug(), repo); ok {
		if err := requireAccess(ctx, env, accesslib.ActionViewRepo, canonical, "nothing was read"); err != nil {
			return err
		}
	} else if err := requireProjectAccess(ctx, env, accesslib.ActionViewRepo, s.Slug(), "nothing was read"); err != nil {
		return err
	}
	// The execution is followed only after the role check: the run's status is
	// the backend's own answer about its execution (runview.Join), and nothing
	// the backend holds is read for a caller who may not see the run.
	if err := followExecution(ctx, env, &objs, nil, false, func(f string, a ...any) { fmt.Fprintf(warn, f, a...) }); err != nil {
		return err
	}
	row := runview.Join(objs.in, env.prices(nil), lsNow())
	lim, err := chainLimitsOf(ctx, env, s.Slug(), s.RunID(), warn)
	if err != nil {
		return err
	}
	red := agent.RedactFunc(cliSecrets(os.Getenv))
	doc := runsShowDoc{Version: runsShowDocVersion, Repo: repo, Run: s.Slug() + "/" + s.RunID(),
		Status: row.Status, Outcome: shownOutcome(row), PR: row.PR, ChainLimits: *lim,
		Messages: messagesOf(rec, red), Verify: verifyOf(rec, red)}
	if rec != nil {
		doc.StageEfforts = rec.StageEfforts
		doc.StageMaxOutput = rec.StageMaxOutput
		doc.Publications = publicationsOf(rec, red)
		doc.InheritedVerify = inheritedVerifyOf(rec, red)
		doc.showInherited = runner.ShownInherited(rec, rec.Verify) != nil
		doc.WaitsOn, doc.Bumped = waitsOnOf(rec, red), bumpedOf(rec, red)
		doc.Superseded = supersededOf(ctx, env, s, row.PR, rec, red, warn)
	}
	// A paused run's cause is on the credentials service's own node and nowhere
	// the runs bucket holds (contract-pause, C3), so the node is read here, once,
	// for the run that ended paused and no other. The cause is the service's
	// text, redacted like every other string this command prints.
	if row.Status == string(runstore.StatusPaused) {
		pauses := pauseFactsFor(ctx, env, func(format string, a ...any) { fmt.Fprintf(warn, format, a...) })
		if fact, ok := pauses(s.Slug(), s.RunID()); ok && (fact.why != "" || !fact.resumeAt.IsZero()) {
			p := &PausedRun{Why: red(fact.why)}
			if !fact.resumeAt.IsZero() {
				at := fact.resumeAt
				p.ResumeAt = &at
			}
			doc.Pause = p
		}
	}
	if rec != nil && rec.Halt != nil {
		// The halt's own sentence is the run's text, redacted the way diagnose
		// redacts every string it prints.
		h := *rec.Halt
		h.Detail = red(h.Detail)
		doc.Halt = &h
	}
	if o.asJSON {
		return writeJSON(cmd.OutOrStdout(), doc)
	}
	return printRunsShow(cmd.OutOrStdout(), &doc)
}

// runsShowDoc is the document `runs show --json` prints. The chain block is
// embedded, so the members a consumer branches on are the block's own and the
// two commands cannot spell them differently (D1056).
//
// Run and Repo name the run the command was asked about the way the CLI's other
// documents do — `run` is <storage-slug>/<run-id> and `repo` the repository's
// own name (runview.Row, launchResult) — while the chain block's own `chain` is
// a bare run id, the chain being one repository's runs (D1045).
type runsShowDoc struct {
	Version int    `json:"version"`
	Repo    string `json:"repo"`
	Run     string `json:"run"`
	// Status is the run as `runs ls` judges it (runview.Join over the run's
	// objects and the backend's execution): the listing's own status string —
	// `running`, `succeeded`, `failed`, `halted`, `cancelled`, `infra_error`
	// for a run whose execution ended without a final record, and the rest of
	// runview's vocabulary. It is the listing's own reading of the run and not
	// a second one, so the command and the listing can never disagree about
	// the same run (F7, D3648).
	Status string `json:"status"`
	// Outcome is the record's own `outcome` — `ready`, `draft`, `none`,
	// `reviewed` or `artifacts` — and is absent while the run is going: only a
	// terminal run has an ending to report, and an outcome on a running one
	// would be a claim about work not yet finished (D3648).
	Outcome string `json:"outcome,omitempty"`
	// PR is the pull request the run is on, absent when there is none: the
	// record's own number, else the launching task's for a follow-up known
	// before its run (runview.Row.PR).
	PR int `json:"pr,omitempty"`
	ChainLimits
	// Halt is the halt of a halted run, absent for a run that was not halted.
	Halt *runstore.Halt `json:"halt,omitempty"`
	// Pause is what the credentials service recorded when it suspended this run
	// (contract-pause, C3): the instant it resumes the chain at and the cause it
	// named, one short closed line. Absent for a run that is not paused, for one
	// whose pause could not be read, and for a pause that carries neither an
	// instant nor a cause. A halted-for-credential run's cause rides its Halt
	// Detail instead (runstore.HaltNoCredential).
	Pause *PausedRun `json:"pause,omitempty"`
	// Messages is the run's message channel as its own record states it
	// (F13): whether the run reads messages, the format and flags its runner
	// knows, and one entry per message. Absent for a record that carries no
	// block, which is a run whose runner predates the channel. What the
	// message objects under tokens/ still hold is not here: this command reads
	// the record, and `fugaro diagnose` is the one that cross-checks the two
	// (F18, F20).
	Messages *MessagesDoc `json:"messages,omitempty"`
	// Verify is the run's verify records (verify.Record), in the order the run
	// made them: each `fugaro verify` invocation with its kind, head, result,
	// counts and — for a scoped launch — the scope_filter its tests ran under
	// (S3, docs/test-level-selection/verify-scope.md). Absent for a record
	// carrying no verify records, which is every run that never called the
	// wrapper and every review class run, so such a document prints exactly as
	// it did. Every string is redacted like a diagnosis's: the record is a file
	// the run's own agent can rewrite.
	Verify []verify.Record `json:"verify,omitempty"`
	// InheritedVerify is the record's own, redacted the same way: the earlier
	// run's passed test the run trusted. Absent when it inherited none.
	InheritedVerify *runstore.InheritedVerify `json:"inherited_verify,omitempty"`
	showInherited   bool                      // it stands for the head the run reports
	// StageEfforts is the record's own, absent when no stage had one.
	StageEfforts map[string]string `json:"stage_efforts,omitempty"`
	// StageMaxOutput is the record's own, absent when none was recorded.
	StageMaxOutput map[string]int64 `json:"stage_max_output,omitempty"`
	// Publications is what the run published, as its record states it, every
	// string redacted like Verify's. Absent for a run that published nothing.
	Publications []runstore.Publication `json:"publications,omitempty"`
	// WaitsOn and Bumped are the record's own, redacted the same way: the
	// upstreams the run built on and the prerelease pins it replaced.
	WaitsOn []runstore.WaitsOn `json:"waits_on,omitempty"`
	Bumped  []runstore.Bump    `json:"bumped,omitempty"`
	// Superseded is read off the upstreams' records now, not this run's.
	Superseded []SupersededPin `json:"superseded,omitempty"`
}

// SupersededPin is a waits_on version whose upstream now holds another, By.
type SupersededPin struct {
	Publication string `json:"publication"`
	Version     string `json:"version"`
	By          string `json:"by"`
}

// PausedRun is what `runs show` prints about a run the credentials service
// suspended (contract-pause, C3): the instant the service resumes the chain at,
// and the cause it named — the credential's name, the upstream status and the
// reset source, one short closed line and never a value. Each is absent when the
// pause's own node does not carry it.
type PausedRun struct {
	ResumeAt *time.Time `json:"resume_at,omitempty"`
	Why      string     `json:"why,omitempty"`
}

// showRunRepo is the repository the run being shown belongs to, as a person
// reads it (owner/name): the name its own record carries, which a row of
// `runs ls` prints, and the name in its stored task for a run the bucket has no
// record of yet — a run still in flight. It is never the storage slug, which is
// part of the document's own `run` beside the run id.
func showRunRepo(ctx context.Context, env *cloudEnv, s *runstore.Store, rec *runstore.Record) (string, error) {
	if rec != nil && rec.Repo != "" {
		return rec.Repo, nil
	}
	spec, err := readTask(ctx, env, s.Slug(), s.RunID())
	if err != nil {
		return "", err
	}
	return spec.Repo, nil
}

// shownOutcome is the outcome the document prints: the record's own ending, and
// absent while the run is going. A run whose record settled carries the outcome
// the record states; a running one has no ending to report, so its outcome is
// left out however a partial record reads (runsShowDoc.Outcome, D3648).
func shownOutcome(row runview.Row) string {
	if !row.Terminal {
		return ""
	}
	return row.Outcome
}

// showStatusLine words the one line `runs show` prints for a person: the status
// `runs ls` judges the run by, then, in parentheses, the outcome the record
// states and the pull request the run is on — each part only when there is one,
// so a running run prints its status alone and a run on no pull request adds no
// number.
func showStatusLine(status, outcome string, pr int) string {
	line := status
	var extra []string
	if outcome != "" {
		extra = append(extra, "outcome: "+outcome)
	}
	if pr > 0 {
		extra = append(extra, "PR #"+strconv.Itoa(pr))
	}
	if len(extra) > 0 {
		line += " (" + strings.Join(extra, ", ") + ")"
	}
	return line
}

// chainLimitsOf reads the chain run id of slug belongs to and what is left of
// its limits (D1046, D1047): the link followed one record at a time, the limit
// out of the stored task of the run that began it, and what has been used out
// of the budget database's ledgers and the records. Every row's source is the
// chain layer's own name, because the figure beside it is the root launch's
// own and no run record is consulted for it (ChainLimit.Source, F4, D1055).
//
// A read that stopped at a gap is a warning and a block with what was read:
// the bucket ages a run's objects out together, so a chain older than its
// window has a hop with nothing under it, and what the runs still reached spent
// is a fact about them whatever the hop held (ResolveChain, D1049). Every other
// failed read is the command's own failure: a chain whose spend cannot be
// established is a chain this answer would have to invent.
func chainLimitsOf(ctx context.Context, env *cloudEnv, slug, id string, warn io.Writer) (*ChainLimits, error) {
	if warn == nil {
		warn = io.Discard
	}
	chain, err := chainRead(ctx, env, slug, id)
	switch {
	case errors.Is(err, runstore.ErrChainGap):
		fmt.Fprintf(warn, "warning: %v; what is shown is what the run's own objects still hold\n", err)
	case err != nil:
		return nil, userErr("run %s/%s: the chain it is in cannot be read (%v), so what is left of its limits cannot be established", slug, task.ShortRun(id), err)
	}
	out := &ChainLimits{Limits: []ChainLimit{}}
	if chain == nil {
		// The budget is off and the records stop partway through, so there is
		// no figure at all: the runs the link still reaches are a lower bound
		// of the chain's spend, and a lower bound read as the figure is the
		// shortening ErrChainGap exists to prevent.
		return out, nil
	}
	out.Chain, out.RunCount, out.Enforced = chain.Root, len(chain.Runs), chain.Enforced
	if chain.Root == "" {
		// A gap with a ledger to charge the hop in: the runs read are answered
		// but the run that began the chain is behind the hop, so the limit the
		// figures would be counted against was never read.
		return out, nil
	}
	spec, err := readTask(ctx, env, slug, chain.Root)
	switch {
	case errors.Is(err, runstore.ErrNotFound):
		// The run that began the chain has no stored task left — the bucket ages
		// a run's objects out — so the limit is unknown rather than absent: the
		// chain is not one that bounds nothing, and LimitsRead says which of the
		// two an empty Limits is. A launcher reads the same missing object as
		// "nothing is inherited" for the launch it is writing, where a bound it
		// cannot read is no bound at all; a reader has no launch to bound and
		// must not answer the same way.
		return out, nil
	case err != nil:
		return nil, err
	}
	out.LimitsRead = true
	for _, d := range chainDimensions() {
		limit, limited := chainLimitAmount(spec.Overrides, d)
		if !limited {
			continue
		}
		row := ChainLimit{Dimension: d, Limit: limit, Source: policy.SourceChain}
		if used := chain.Used(d); used.Measured {
			amount, left := used.Amount, chain.Remaining(limit, d).Amount
			row.Used, row.Remaining = &amount, &left
		}
		out.Limits = append(out.Limits, row)
	}
	return out, nil
}

// printRunsShow prints the document for a person: the run, its chain and its
// limits, and the halt of a halted run.
func printRunsShow(w io.Writer, doc *runsShowDoc) error {
	fmt.Fprintf(w, "Run:      %s\n", oneLine(doc.Run))
	fmt.Fprintf(w, "Repo:     %s\n", oneLine(doc.Repo))
	fmt.Fprintf(w, "Status:   %s\n", oneLine(showStatusLine(doc.Status, doc.Outcome, doc.PR)))
	// A paused run says when it comes back and, when the credentials service
	// named one, why it went (C3): the same sentence `fugaro diagnose` prints.
	if p := doc.Pause; p != nil {
		fact := pauseFact{why: p.Why}
		if p.ResumeAt != nil {
			fact.resumeAt = *p.ResumeAt
		}
		if line := pauseLine(fact); line != "" {
			fmt.Fprintf(w, "Paused:   %s\n", oneLine(line))
		}
	}
	for _, u := range doc.WaitsOn {
		fmt.Fprintf(w, "Waits on: %s#%d (publication %s %s)\n",
			safetext.Field(u.Repo), u.PR, safetext.Field(u.Publication), safetext.Field(u.Version))
	}
	for _, p := range doc.Superseded {
		fmt.Fprintf(w, "Superseded: %s %s by %s\n", safetext.Field(p.Publication), safetext.Field(p.Version), safetext.Field(p.By))
	}
	if err := writeChainLimits(w, &doc.ChainLimits); err != nil {
		return err
	}
	if h := doc.Halt; h != nil {
		line := fmt.Sprintf("Halted:   %s (%s) at %s", h.Reason, h.Scope, h.At.UTC().Format(time.RFC3339))
		if h.Detail != "" {
			line += ": " + h.Detail
		}
		fmt.Fprintf(w, "%s\n", oneLine(line))
	}
	if err := writeVerify(w, doc.Verify); err != nil {
		return err
	}
	if doc.showInherited {
		fmt.Fprintf(w, "\nInherited tests\n")
		writeInherited(w, doc.InheritedVerify)
	}
	if len(doc.Publications) > 0 {
		fmt.Fprintf(w, "\nPublications\n")
		for _, line := range runner.PublicationLines(doc.Publications, safetext.Field) {
			fmt.Fprintf(w, "  %s\n", line)
		}
	}
	return writeMessages(w, doc.Messages)
}

// publicationsOf is rec's publications, redacted: the record is a file the
// run's job wrote.
func publicationsOf(rec *runstore.Record, red func(string) string) []runstore.Publication {
	out := slices.Clone(rec.Publications)
	for i := range out {
		p := &out[i]
		p.Name, p.Version, p.Commit, p.Reason = red(p.Name), red(p.Version), red(p.Commit), red(p.Reason)
		p.Status = runstore.PublicationStatus(red(string(p.Status)))
	}
	return out
}

// waitsOnOf is rec's waits_on, redacted like publicationsOf.
func waitsOnOf(rec *runstore.Record, red func(string) string) []runstore.WaitsOn {
	out := slices.Clone(rec.WaitsOn)
	for i := range out {
		u := &out[i]
		u.Repo, u.Publication, u.Version, u.Run = red(u.Repo), red(u.Publication), red(u.Version), red(u.Run)
	}
	return out
}

// maxSupersededChecks caps the waits_on entries supersededOf works through:
// each may cost reads, and the job writes the list.
const maxSupersededChecks = 20

// supersededOf is rec's pins whose upstream holds another version now (D5502),
// redacted like waitsOnOf. An upstream it cannot read, or this caller has no
// role in, adds nothing: the note is a courtesy. pr is the pull request s's
// run is on.
func supersededOf(ctx context.Context, env *cloudEnv, s *runstore.Store, pr int, rec *runstore.Record, red func(string) string, warn io.Writer) []SupersededPin {
	ctx = withoutCheckout(ctx)
	waits := rec.WaitsOn
	if n := len(waits) - maxSupersededChecks; n > 0 {
		waits = waits[:maxSupersededChecks]
		fmt.Fprintf(warn, "note: checked %d waits_on versions for a newer one; %d more were not checked\n", maxSupersededChecks, n)
	}
	// upstreamRecord's own warning is about a daemon's waiting dependents.
	view := &orchestratorRunView{bucket: env.bucket.Bucket, env: env, warn: io.Discard}
	mayRead := map[string]bool{}
	type upstream struct{ repo, run string }
	records := map[upstream]*runstore.Record{}
	later := sync.OnceValue(func() []runstore.Bump { return laterBumps(ctx, env, s, pr) })
	var out []SupersededPin
	for _, u := range waits {
		replaced := func(b runstore.Bump) bool { return b.Name == u.Publication && b.From == u.Version }
		if slices.ContainsFunc(rec.Bumped, replaced) {
			continue
		}
		may, judged := mayRead[u.Repo]
		if !judged {
			may = mayReadUpstream(ctx, env, u.Repo)
			mayRead[u.Repo] = may
		}
		if !may {
			continue
		}
		key := upstream{u.Repo, u.Run}
		up, read := records[key]
		if !read {
			// An error leaves up nil, which adds nothing below.
			up, _ = view.upstreamRecord(ctx, u.Repo, []string{u.Run})
			records[key] = up
		}
		// A ready run older than the pin's own supersedes nothing.
		if up == nil || up.RunID < u.Run {
			continue
		}
		p, found, err := up.FindPublication(u.Publication)
		if err != nil || !found || p.Version == u.Version ||
			p.Status != runstore.PublicationPublished && p.Status != runstore.PublicationReused ||
			slices.ContainsFunc(later(), replaced) {
			continue
		}
		out = append(out, SupersededPin{Publication: red(u.Publication), Version: red(u.Version), By: red(p.Version)})
	}
	return out
}

// mayReadUpstream reports whether this caller has a role in the upstream repo.
func mayReadUpstream(ctx context.Context, env *cloudEnv, repo string) bool {
	slug, err := env.repoSlug(ctx, repo, checkoutOf(ctx, repo))
	if err != nil {
		return false
	}
	canonical, ok := accessRunRepo(slug, repo)
	return ok && requireAccess(ctx, env, accesslib.ActionViewRepo, canonical, "nothing was read") == nil
}

// prEntries is the run index's entries of pull request pr of the repository slug.
func prEntries(ctx context.Context, env *cloudEnv, slug string, pr int) ([]runindex.Entry, error) {
	idx, err := runIndexReader(ctx, env)
	if err != nil {
		return nil, err
	}
	page, err := idx.List(ctx, runindex.Filter{Slugs: []string{slug}, PR: pr})
	return page.Entries, err
}

// laterBumps is what the runs after s's on pull request pr replaced.
//
// shortcut: read off the run index alone, so a bump shows after the next fold
// (15 minutes); read the runs themselves if that ever misleads.
func laterBumps(ctx context.Context, env *cloudEnv, s *runstore.Store, pr int) []runstore.Bump {
	if pr <= 0 {
		return nil
	}
	// An error leaves none: the note is a courtesy.
	entries, _ := prEntries(ctx, env, s.Slug(), pr)
	var out []runstore.Bump
	for _, e := range entries {
		if e.Record != nil && e.RunID > s.RunID() {
			out = append(out, e.Record.Bumped...)
		}
	}
	return out
}

// bumpedOf is rec's bumped, redacted like publicationsOf.
func bumpedOf(rec *runstore.Record, red func(string) string) []runstore.Bump {
	out := slices.Clone(rec.Bumped)
	for i := range out {
		b := &out[i]
		b.Name, b.From, b.To, b.By = red(b.Name), red(b.From), red(b.To), red(b.By)
	}
	return out
}

// verifyOf is rec's verify records for the document: a copy with the strings
// the record carries redacted the way a diagnosis redacts them (Warning,
// Failed, Flaky and the scope filter), since the record is a file the run's own
// agent can rewrite. nil for a record that carries no verify records, so the
// member is absent rather than an empty list.
func verifyOf(rec *runstore.Record, red func(string) string) []verify.Record {
	if rec == nil || len(rec.Verify) == 0 {
		return nil
	}
	out := slices.Clone(rec.Verify)
	for i := range out {
		out[i].Warning, out[i].ScopeFilter = red(out[i].Warning), red(out[i].ScopeFilter)
		out[i].Failed, out[i].Flaky = redactAll(out[i].Failed, red), redactAll(out[i].Flaky, red)
		if s := out[i].TestSelection; s != nil {
			sel := *s
			sel.Files = redactAll(sel.Files, red)
			out[i].TestSelection = &sel
		}
	}
	return out
}

// inheritedVerifyOf is rec's inherited test, redacted like verifyOf.
func inheritedVerifyOf(rec *runstore.Record, red func(string) string) *runstore.InheritedVerify {
	if rec.InheritedVerify == nil {
		return nil
	}
	iv := *rec.InheritedVerify
	iv.RunID, iv.HeadSHA, iv.Flaky = red(iv.RunID), red(iv.HeadSHA), redactAll(iv.Flaky, red)
	return &iv
}

// writeInherited prints the test an earlier run made of the head the run
// reports, naming that run, and its flaky tests.
func writeInherited(w io.Writer, iv *runstore.InheritedVerify) {
	count := runner.Plural(iv.Tests, "test")
	if sel := runner.InheritedSelection(iv); sel != "" {
		count += ", " + sel
	}
	fmt.Fprintf(w, "  passed on %s (from run %s, verify #%d), %s\n", shortGitHead(iv.HeadSHA),
		oneLine(task.ShortRun(iv.RunID)), iv.N, count)
	for _, n := range iv.Flaky {
		fmt.Fprintf(w, "  flaky:  %s\n", oneLine(n))
	}
}

// writeVerify prints the run's verify records, the way `runs show` prints them:
// one line per `fugaro verify` invocation (its own Summary), and under it the
// scope_filter a scoped launch's tests ran under (S3) and the shards a sharded
// workflow's tests ran, each with why, the skipped ones and the launch's
// variables (R10). "" for a run with no records, which is every run that never
// called the wrapper.
func writeVerify(w io.Writer, recs []verify.Record) error {
	if len(recs) == 0 {
		return nil
	}
	fmt.Fprintf(w, "\nVerify (as the run recorded them)\n")
	for _, r := range recs {
		fmt.Fprintf(w, "  %s\n", oneLine(r.Summary()))
		if r.ScopeFilter != "" {
			fmt.Fprintf(w, "    scoped: %s\n", oneLine(r.ScopeFilter))
		}
		if s := runner.ShardSummary(r, oneLine); s != "" {
			fmt.Fprintf(w, "    shards: %s\n", s)
		}
		if e := runner.ShardEnvText(r, oneLine); e != "" {
			fmt.Fprintf(w, "    shard env: %s\n", e)
		}
	}
	return nil
}

// chainBlock is the chain and its limits as diagnose prints them: the blocks of
// a diagnosis are strings and not a written stream, so the block is rendered
// into one — by writeChainLimits, so that both commands print one table.
func chainBlock(lim *ChainLimits) string {
	if lim == nil {
		return ""
	}
	var b strings.Builder
	// A strings.Builder's writes cannot fail; writeChainLimits' own failure is
	// the writer's, and this one has none to report.
	_ = writeChainLimits(&b, lim)
	return b.String()
}

// writeChainLimits prints the chain and its limits, the way both commands print
// them: the chain's id and whether it is enforced, then one row per dimension
// it bounds. A chain that bounds nothing prints the line that says so rather
// than an empty table, a chain whose limit could not be read prints that
// instead — the two are different answers and the flag is what tells them
// apart — and a chain whose root is behind a gap prints why.
func writeChainLimits(w io.Writer, lim *ChainLimits) error {
	word := "ENFORCED"
	if !lim.Enforced {
		word = "UNENFORCED"
	}
	switch {
	case lim.Chain != "":
		fmt.Fprintf(w, "Chain:    %s (%d runs, %s)\n", lim.Chain, lim.RunCount, word)
	case lim.RunCount > 0:
		fmt.Fprintf(w, "Chain:    the run that began it is behind a link the bucket no longer holds (%d runs read, %s)\n", lim.RunCount, word)
	default:
		fmt.Fprintf(w, "Chain:    the chain's records stop at a link the bucket no longer holds, so its limits cannot be read\n")
	}
	if len(lim.Limits) == 0 {
		switch {
		case lim.Chain != "" && !lim.LimitsRead:
			// The chain line above stops at the id; what is missing is the
			// limit itself, and saying "bounds none" here would answer the
			// opposite question (the bucket ages a run's objects out, so this
			// is an ordinary state of an old chain, not an error).
			fmt.Fprintf(w, "Limits:   the chain's limit could not be read: the run that began it has no stored task left, so what bounds this chain is unknown and not nothing\n")
		case lim.Chain != "":
			fmt.Fprintf(w, "Limits:   this chain bounds none of the four dimensions\n")
		}
		return nil
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "DIMENSION\tLIMIT\tUSED\tREMAINING\tSOURCE")
	advisory := false
	for _, l := range lim.Limits {
		used, left := "unmeasured", "unmeasured"
		if l.Used != nil {
			used = chainAmountText(l.Dimension, *l.Used)
		}
		if l.Remaining != nil {
			left = chainAmountText(l.Dimension, *l.Remaining)
		}
		// Three cells are figures this file computed and one is the dimension
		// enum; the source is a policy layer's name, the one piece of text
		// here this view did not build, so it goes through cellOneLine the way
		// every name in a table does (safetext.go): a tab stays inside the
		// cell instead of opening a column of its own.
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", l.Dimension, chainAmountText(l.Dimension, l.Limit), used, left, cellOneLine(l.Source))
		advisory = advisory || l.Dimension == runstore.Time || l.Dimension == runstore.ReviewRounds
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	if advisory {
		// Spec §4: the two record-backed dimensions have no rule behind them,
		// chain-scoped or per run, so they are a report beside the money.
		fmt.Fprintln(w, "Note:     the wall-time and review-round limits are advisory: they are read off the run records and no rule enforces them")
	}
	return nil
}
