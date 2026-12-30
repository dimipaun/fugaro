package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	managedmode "github.com/dimipaun/fugaro/internal/managed"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The managed gate as `fugaro settings set` and `fugaro settings unset` read it
// (the managed plan's §2 settings handoff row, D1012, D1018).
//
// Why these two commands call the gate at all. What they write is this
// machine's own file — the local project config, the local project layer file,
// or a repository's fugaro.yaml — and the write path has always refused a
// coding agent's session everything outside the repository (SD9, S4.2 step 4):
// `--layer local` and `--layer project` write the config home, and a typed edit
// is refused even at `--layer repo`. In a managed project the project's own
// gate answers that question per step instead, so a session that writes a
// registry key whose effect the document shows is admitted, and the owner gets
// a record of which key was written, by which rules, and against which bytes.
//
// Which rules are this command's own, and which it deliberately does not
// restate. The registry (spec §4.4) and the layer a key may be set in are the
// command's own checks, asked before the gate is (settingsWriteRow,
// settingsResolveTarget), and they are named among the rules that passed
// because a record has to say what was judged. The reserved keys are the gate's
// own rule, in config publish's own words.
//
// What a coding agent's session may write here is the whole registry but two
// directions (D3425 as amended, AG3): it may not RAISE A BUDGET and it may not
// WIDEN allow_data_to. Everything else — a tightening of either, a review round
// turned down, a mode's rigor lowered — is a write the session makes on its own.
// The class is not computed here. It is the command's own classification
// (settingsAgentKeepRefusal), passed in as the sentence the refusal prints, so
// the fence (settings_write.go) and this gate refuse in one voice and neither
// can drift from the other: settingsKeepRule judges the sentence it was handed.
//
// The two directions are kept for a reason a plan gate can state: a budget is
// what stops a run, and allow_data_to is which account a run's prompt may
// reach — a session that widens either spends or discloses on the owner's
// behalf, and neither is a decision the session is making about its own work.
// D3425 keeps exactly those two and no more.
//
// What remains refused whole is the keys that carry a VALUE a session has no
// business entering (settingsReservedRuns): `credentials.*`, `clone_urls` and
// `agent.oauth_token`. They were config publish's five runs until this task;
// the two cap runs left the list because a rule that refuses `budget.*` whole
// cannot tell a raise from a tightening, which is now the keep rule's job.
//
// Two rules that could not fire here, and are therefore absent rather than
// restated. (1) The rigor floors and `review_floor`: those rows belong to
// another family (D853), so settingsWriteRow refuses them before any document
// exists. (2) The registry's own keys: settingsWriteRow knows them and
// settingsResolveTarget knows the layer, so a key nobody decided about is
// refused before the gate is asked.
//
// The executable keys are NOT one of those: the project layer's templates carry
// them (`layer.templates.*.commands.*`, `layer.templates.*.image.apt`,
// `layer.templates.*.image.setup`), and a `--layer project` write is exactly a
// document this gate judges. So spec §4.2's executable-key guard belongs here,
// and settingsTemplatesRule is it: every key of the project layer's templates
// block is refused, whatever the command line says, because a template is where
// a build script, an apt package or a command lives. This is the one place
// AG3's "every key" is narrower than it reads: `--executable-changes` stays a
// person's (D3455), so the block it guards stays a person's too.
//
// A rule named among the ones that passed is a claim that it ran and could
// have failed, and an owner auditing a record reads it as one — so a rule that
// can never fire is worse than an absent one, which is the reason M3 gives for
// the same omission on its own path.
//
// Which config the questions are asked about is part of the boundary too.
// settingsManagedStep admits nothing unless the selected config is this
// installation's own file (`localcfg.ProjectPath`): a session that aims
// `--config` at a file it wrote would otherwise choose the installation whose
// marks are read, and the gcpProject a mark read is asked about may never come
// from content the session can write (spec §1, spec §7).
//
// Why the gate judges the edit's ordinary form and not the widening one. The
// edit's Typed form is the form no session writes and the owner's own hand
// keeps, and it stays the fence's (settings_write.go): nothing here touches it.
// An edit the gate admitted without noticing the widening form would still be
// refused by the fence, because the fence decides `Typed` on its own (D1026's
// rule is asked there and is not restated here), and an edit whose direction
// the fence refuses is refused before the gate is reached at all.
//
// Why a repository-scoped ordinary write reads nothing in a coding agent's
// session. The fence does not apply inside a repository (`--layer repo` writes
// a file an agent could edit anyway, unless the edit is the typed one), so
// there is no refusal for the gate to stand in for and no mark is read: the
// ordinary repository edit keeps exactly the behaviour it has, pays for
// nothing, and cannot be turned into a refusal by a transient Storage or
// Resource Manager failure (M6's review of 2026-11-03, item 2). The one
// repository write that DOES read them is a keep write: a repository's own
// fugaro.yaml can raise `agent.max_budget_usd` as much as the layer can, and a
// refusal an agent reads there is worth the read (settingsGateAsks).
//
// Why the OWNER's own terminal reads now, where it read nothing before. The
// gate's second job is the owner's ruling of 2026-11-01 — a managed project
// takes no confirmation prompt, which is the whole point of a managed project —
// and the write's own y/N was the question the gate stood in for. That y/N is
// gone (D1540) and the terminal it was asked at is not, so the read is made
// where the write is the owner's own: a real terminal, which is the condition
// the prompt had, or --ask, which puts that one question back (D1544). A run
// with neither writes without asking anything and has no question for the gate
// to stand in for, so it pays for no read either. The aim is the write's own
// condition, asked once, in settingsGateReads.

// settingsGateMarker is the coding agent's session this command was run in, ""
// for a person at a terminal. It is read once per command, here, so the two
// places that ask "is the gate this command's business" cannot disagree.
func settingsGateMarker(terminal bool) string { return agentMarker(os.Getenv, terminal) }

// settingsWriteOwnTerminal is the caller's half of whether the gate is read for
// this write: a real terminal. It is read from the command the caller is
// already holding (its own stdin), so the two answers cannot disagree.
func settingsWriteOwnTerminal(cmd *cobra.Command) bool {
	return stdinIsTerminal(cmd.InOrStdin())
}

// settingsGateReads is whether the gate is read for one write a command is
// about to make: the write's own question, put once, in the one place every
// caller asks it. It was `settingsAsk(cmd, o.yes) || o.ask` — "a real terminal
// and no --yes", the condition the write's y/N was asked under — while that
// y/N was the question the gate stood in for; the y/N is gone (D1540) but the
// condition is not, because it is the same question (whose word is this step
// made on? a person at their own terminal, or the flag that puts the question
// back) and a read made anywhere else is one this write does not need.
//
// ownerOnly is the class the terminal term does not cover: the step the gate
// refuses outright, whose door D1552 and D1555 name as the owner's own terminal
// and no session. `settings set` and `settings unset` have no such class left —
// the allowlist that was one is the publish door's now, and the keep rule is
// asked at the fence before the gate is reached — so they pass false, and a
// caller that has one still reads the marks for it at its own terminal.
// Reading the marks for one of those at that terminal is what takes the door
// away: the gate answers the person standing there with the refusal it keeps
// for a session, so the step is written only by the flag that answers for it
// and never by the terminal the two decisions name. Skipping the read opens
// nothing to a session, which is refused at the fence whatever --yes says.
//
// --ask reads the marks whatever the class is: the flag's question is decided
// where the marks are (askDecide), so the read it needs is the one this
// function answers for, and a widening a managed project's gate refuses to the
// flag is the refusal the flag met before this row existed.
func settingsGateReads(cmd *cobra.Command, yes, ask, ownerOnly bool) bool {
	return (settingsWriteOwnTerminal(cmd) && !yes && !ownerOnly) || ask
}

// settingsGateAsks reports whether one edit is one made on the owner's own
// word — the coding agent's refusal SD9 makes, or the write a person at a
// terminal (or one --ask) is making. applySettingsEdit reads exactly this
// condition, and a gate consulted anywhere else would be reading marks for a
// write this condition does not cover (D1025).
//
// keep and reserved are the two classes that make a repository write the
// exception it is (AG3): a session's ordinary repo write is admitted with no
// mark read, but a keep write — one that raises a budget or widens
// allow_data_to — or a reserved one — a key that carries a secret or a token,
// which the session's fence admits and this gate refuses — is one the session
// may not make, so the gate is asked about it and the session reads the gate's
// own rule rather than only the fence's sentence.
func settingsGateAsks(marker string, asks bool, kind settingsDocKind, keep, reserved bool) bool {
	if marker != "" {
		return kind != settingsDocRepo || keep || reserved
	}
	return asks
}

// settingsConfigIsTheProjects reports whether one settings write's selected
// config is the project's own file — the path this installation derives from
// its config home, and not a path the command line aimed somewhere else.
//
// Why a path and not the config's content. Everything this gate reads hangs
// off the selected config: its gcp_project is the project the marks are read
// about, and its name is the layer file the write lands in. Both `--config`
// and $FUGARO_CONFIG let the caller name that file, and a coding agent's
// session can write a file inside the repository it is working in — so a
// session-chosen path is a session-chosen project, and the read would be asked
// about an installation the content of the task picked (spec §1: the read's
// verdict rests entirely on the gcpProject it is handed, which every caller
// takes from the installation's own trusted configuration; spec §7: never from
// a file in the repository).
//
// A path that cannot be derived at all — a name that is not a project name, a
// config home that cannot be read — is not the project's own file either, and
// the caller refuses on the same answer rather than on a second one.
//
// The comparison is over the paths made absolute rather than over the two
// strings as they were written, so the file's own spelling with a redundant
// segment (`/x/./aurora.yaml`) is the file it names: a guard that refused the
// right file over how it was typed would refuse an edit a person is entitled to.
// A symlinked or otherwise different spelling is still refused, which is the
// fail-closed direction — this program compares names, and a name it cannot
// prove is the project's own is not the project's own.
//
// What this does NOT decide is which config home is trusted. That path is
// derived from the environment the command runs in (XDG_CONFIG_HOME, else
// HOME), which every selection in this CLI already reads — `$FUGARO_CONFIG` and
// `$FUGARO_PROJECT` are env-derived too — so a session that redirects the whole
// config home selects another installation the same way it can select one with
// `--config`. This guard narrows which FILE inside that home may be the
// installation, which is the half the design's own read can check; the wider
// question (a trusted home for a session) is D1027's recorded residual.
func settingsConfigIsTheProjects(selPath, project string) bool {
	if selPath == "" {
		return false
	}
	own, err := localcfg.ProjectPath(os.Getenv, project)
	if err != nil {
		return false
	}
	picked, err := filepath.Abs(selPath)
	if err != nil {
		return false
	}
	target, err := filepath.Abs(own)
	if err != nil {
		return false
	}
	return picked == target
}

// settingsWriteGate reads the two marks for one settings write and answers the
// gate every command in the set calls. It is M6's ONE helper, read and called
// here, and this function is only the ways of not being able to ask, each of
// which leaves the zero gate behind — a gate that refuses nothing and records
// nothing, so the session keeps this command's own refusal, the sentence it
// read before this row landed.
//
// That is why the error readManagedGate may answer is folded into the zero gate
// here rather than returned: a session that is refused anyway must not learn
// which read broke, which endpoint carries it or what the Storage or Resource
// Manager error said (config_publish_managed.go's own reason for the same
// answer). A no_auth installation that names no storage or Resource Manager
// endpoint has no cloud to read the marks from at all, so no call is attempted.
func settingsWriteGate(ctx context.Context, lc *localcfg.Config, marker, subcommand string) managedGate {
	if lc.Endpoints.NoAuth && (lc.Endpoints.Storage == "" || lc.Endpoints.ResourceManager == "") {
		return managedGate{}
	}
	s, err := storage.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Storage)...)
	if err != nil {
		return managedGate{}
	}
	c, err := crm.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.ResourceManager)...)
	if err != nil {
		return managedGate{}
	}
	g, err := readManagedGate(ctx, managedGateEnv{lc: lc, s: s, crm: c}, managedGateFacts{
		Subcommand:  subcommand,
		Argv:        os.Args[1:],
		Declined:    "nothing was written",
		AgentMarker: marker,
		// The whole-project inventory (D59) is `fugaro managed apply`'s read
		// and is not consulted here: a command that has none passes false,
		// which is the documented answer for it (managedGateFacts). This
		// command's gate holds no budget database either, so the ownership
		// question D1017 asks is not asked on this path.
		InventoryFallback: false,
	})
	if err != nil || !g.managed {
		return managedGate{}
	}
	return g
}

// settingsManagedStep is the whole of one command's call of the gate: read,
// judge, admit. It answers the value the step is decided under (the zero value
// is "not managed", which keeps today's refusal), the gate
// itself — whose recorded call the caller makes after its write, and whose zero
// value records nothing — and the gate's own refusal, in the gate's own words,
// when the gate refused the document.
//
// It is `accounts add`'s accountsAddGate in this command's own terms, and the
// three answers are the same three for the same reasons. What differs is when
// it is asked at all (settingsGateAsks, read once here, over the caller's own
// settingsWriteOwnTerminal), which document it judges, and that it admits
// nothing unless
// `selPath` is the selected project's own config file
// (settingsConfigIsTheProjects).
func settingsManagedStep(ctx context.Context, lc *localcfg.Config, selPath string, target settingsTarget, key string, keep string, reserved bool, old, newData []byte, subcommand string, asks bool) (initflow.Managed, managedGate, error) {
	marker := settingsGateMarker(processTerminal())
	if lc == nil || !settingsGateAsks(marker, asks, target.kind, keep != "", reserved) {
		return initflow.Managed{}, managedGate{}, nil
	}
	if !settingsConfigIsTheProjects(selPath, lc.Name) {
		// The config the command selected is not this installation's own file,
		// so the project the marks would be read about is one the session
		// chose. Nothing is read and nothing is recorded: the answer is "not
		// managed", and the session keeps this command's own refusal — the
		// sentence it read before this row landed.
		return initflow.Managed{}, managedGate{}, nil
	}
	gate := settingsWriteGate(ctx, lc, marker, subcommand)
	if !gate.managed {
		// No installation to read, a mark that did not answer or a client that
		// cannot be built: the project is not one this program can prove is
		// managed, so the session keeps this command's refusal and nothing is
		// recorded.
		return initflow.Managed{}, managedGate{}, nil
	}
	conv := settingsManagedVerdict(ctx, &gate, marker, target, key, keep, old, newData)
	m, err := gate.admit(ctx, conv)
	if err == nil {
		return m, gate, nil
	}
	if errors.Is(err, managedmode.ErrNotConverged) {
		// The gate's own sentence, whole and unwrapped: the session reads which
		// rule refused, and errors.Is still finds the gate's refusal inside it.
		// It is a user error and not a failure of this program — the session
		// asked for an edit the project's gate does not admit — and the record
		// of the refusal was written by admit, before it returned.
		return m, gate, &ExitError{Code: ExitUserError, Err: err}
	}
	// The second read did not answer, immediately before the write: a mark that
	// cannot be read is not a permission, and the session keeps this command's
	// own refusal.
	return initflow.Managed{}, managedGate{}, nil
}

// settingsManagedVerdict judges the document one settings write would land,
// with this command's rules, and answers the verdict the gate decides the
// session's write under.
//
// The document is the bytes the write would put in the file (D1022's digest is
// taken from them), judged against the bytes the file holds now — and it is the
// SAME read the write is conditioned on: applySettingsEdit re-reads the file and
// refuses to write unless it is still byte for byte what the caller read here,
// so the document judged and the document applied are one artifact rather than
// two that happened to agree at different moments (M6's review, item 3).
func settingsManagedVerdict(ctx context.Context, g *managedGate, marker string, target settingsTarget, key string, keep string, old, newData []byte) managedmode.Converge {
	var applied, refused []string
	judge := func(rule, refusal string) {
		if refusal == "" {
			applied = append(applied, rule)
			return
		}
		refused = append(refused, refusal)
	}
	judge(settingsRegistryRule, "")
	judge(settingsLayerRule, "")
	if marker != "" {
		// What a coding agent's session may not write is the keep class and
		// nothing else (D3425 as amended): the caller classified the write and
		// handed in the sentence, so the rule a session reads is the sentence
		// its own command would have printed. A person at a real terminal (no
		// marker: agentMarker) is the project's owner, and the rules below
		// still apply to that person's write.
		judge(settingsKeepRule, keep)
	}
	if target.kind == settingsDocLayer {
		// The project layer's own rule: `layer.templates.*` is a row whose only
		// store is that file. Judged anywhere else it would name a check that
		// never ran, for the reason the stale rule is written into the record
		// only where it ran.
		judge(settingsTemplatesRule, settingsTemplatesRefusal(key))
	}
	judge(settingsReservedRule, settingsReservedRefusal(key))
	if target.kind == settingsDocLayer {
		// D854's subject is this machine's own layer file and no other
		// document: a repository's fugaro.yaml and the local project config are
		// not copies of the published layer, so a rule about that file would
		// name a check that never ran for them. It is written into the record
		// only where it ran, for the reason config publish's own admission does
		// the same.
		judge(settingsStaleRule, settingsStaleRefusal(ctx, g))
	}
	judge(settingsUnjudgedRule, settingsUnjudgedRefusal(old, newData, target.keyPath))
	if len(refused) > 0 {
		return managedmode.ConvergeRefused(newData, refused)
	}
	return managedmode.ConvergeAdmitted(newData, applied)
}

// The rules, in the words the refusal and the audit record carry. Each is a
// constant because two readers grep for the same text: the session reads the
// rule that refused (D1023), and the owner reads it again, months later, in the
// record of a run they did not watch (D1014). Each names where it is written
// down, so an owner comparing a refusal against the design finds the section it
// came from.
const (
	// settingsRegistryRule and settingsLayerRule are the command's own checks,
	// asked before the gate is and named here so the record says what was
	// judged. They cannot fail at this point — settingsWriteRow and
	// settingsResolveTarget have already refused otherwise, in their own words,
	// before a document existed — and they are constants rather than functions
	// for exactly that reason.
	settingsRegistryRule = "the key is one the settings registry knows and this path writes (spec §4.4)"
	settingsLayerRule    = "the key may be set at the layer this write lands in (the registry's Layers, spec §4.2 step 2)"
	// settingsKeepRule is what a coding agent's session may not write (D3425
	// as amended): a write that raises a budget, one that widens allow_data_to,
	// or one that puts more of the project's runs into the A/B sampling — the
	// three directions whose spend is the owner's. It is asked of every write a
	// session makes through this gate, at every layer, and its refusal is the
	// caller's own sentence — settingsAgentKeepRefusal's or
	// settingsSamplingRefusal's, which is the same sentence the write path's
	// fence prints where no gate is read, so the two doors say one thing.
	settingsKeepRule = "the write raises no budget and widens no allow_data_to, the directions a coding agent's session may not make (D3425)"
	// settingsTemplatesRule is spec §4.2's executable-key guard over the project
	// layer's templates block. The keys it protects are the ones that run as
	// shell — a build script, an apt package, a command — and they are
	// reachable only through a template, which is why the rule is written over
	// the block rather than over a list of key names a later release could
	// grow past. It is the one settings class the agent's reach does not cover
	// besides the keep rule, and for D3455's reason: `--executable-changes` is
	// a person's word, and a template is where the code that word is about
	// lives.
	settingsTemplatesRule = "the write is no key of the project layer's templates, which carry the keys that run as shell (spec §4.2)"
	// settingsReservedRule is the plan's §2 settings row for the keys that
	// carry a value rather than a bound: a secret or a token no coding agent's
	// session writes, whatever the registry says about them (spec §4.2, and
	// D3425's "entering any secret or token value"). The cap runs the row used
	// to carry whole — budget.* and governance.* — are settingsKeepRefusal's
	// now, which refuses the direction that matters and admits the tightening
	// an agent may make.
	settingsReservedRule = "the write is no reserved key (credentials.*, clone_urls, agent.oauth_token)"
	// settingsStaleRule is D854 over this machine's own layer file. Its
	// refusal is config publish's own sentence rather than one written here
	// (layerStaleRule), so the two doors the owner may reach a stale copy
	// through refuse it in the same words; this is the name the admission's
	// record carries.
	settingsStaleRule = "this machine's layer file was written from the published layer's generation (D854)"
	// settingsUnjudgedRule is §4.1 rule 2's fail-closed half: every member of
	// the document no rule above judges is unchanged in the bytes written.
	settingsUnjudgedRule = "every member of the document that no rule of this gate judges is unchanged (spec §4.1 rule 2)"
)

// settingsManagedKeys is the list the settings door's allowlist WAS (D1027):
// the two review-round keys a coding agent's session was admitted, and nothing
// else. D3425 as amended lifted that allowlist — a session may write every key
// now except the keep class and a template — so what is left of it here is the
// PUBLISH door's list (config_publish_managed.go, its own admission), which
// AG4b lifts in its turn. It is kept as one var because the two doors read one
// vocabulary of keys, and the sentence the publish door refuses with names it.
var settingsManagedKeys = []string{
	"layer.defaults.agent.review_rounds",
	"layer.defaults.agent.adversarial_rounds",
}

// settingsManagedAdmits reports whether key is one the allowlist names. The
// comparison is the registry's own wildcard matcher and not string equality,
// because the list holds names as the registry spells them: an entry the owner
// adds with a `*` — the spelling every wildcard row has (D1161) — matches the
// concrete key a command line carries, where an equality test would refuse that
// key forever with a sentence naming a pattern nobody can type.
func settingsManagedAdmits(key string) bool {
	for _, k := range settingsManagedKeys {
		if k == key || settingsPatternMatch(k, key) {
			return true
		}
	}
	return false
}

// settingsTemplatesRefusal is the executable-key refusal over the project
// layer's templates block: every key under it, or "".
//
// The block is refused whole rather than key by key. A template is one unit —
// `default_template` names one and a repository selects one — and the keys that
// run as shell are inside it beside the template's scope, its cache paths and
// its timeouts, so a rule that admitted the template's harmless members would
// be a rule that admitted the block's own name and then had to be right about
// every member a later release adds to it. `HasExecutable` (SD4) makes the
// same call from the other side.
func settingsTemplatesRefusal(key string) string {
	if !strings.HasPrefix(key, "layer.templates.") {
		return ""
	}
	return ruleSaid(settingsTemplatesRule, fmt.Sprintf("the project layer's %s is a template key, and a template is where a build script, an apt package and a command live beside the scope of every repository that uses it: no coding agent's session writes one, whatever the command line says, and the project's owner writes it at their own terminal", safetext.Field(key)))
}

// settingsRounds is a round count as a number, false for anything this rule
// cannot read as one: a value the loader would refuse anyway, and the empty
// string an unset or a removed key leaves.
func settingsRounds(raw string) (float64, bool) {
	if raw == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(raw, 64)
	return n, err == nil
}

// settingsFloorBaseRow is the number of rounds a run can spend today for the
// key at keyPath: the layer's own value where it sets one, else the STRICTEST
// mode's row for the loop that key counts. A layer value pins the count, but
// with none set every run takes its rounds from the mode it resolves, and that
// mode is not this layer's to know: `--rigor critical`, an area match, a
// reached rigor (D22) and a repository's own `rigor.default` all resolve higher
// than the layer's mode, and the checkouts are not part of this write. So the
// base is the highest row, and a session that writes a lower number into a
// layer that sets none is refused. The text beside it is what the refusal
// names.
//
// The row is the caller's, because a mode's row counts two loops and they are
// not the same number: the senior review runs rigor.Rounds.Senior times where
// the first-line review runs .Inner (critical is 3 and 5). The publish door
// judges defaults.agent.first_line_rounds beside the senior keys and passes
// that loop's own row, which a base taken from the wrong one would judge
// against a number no run spends.
func settingsFloorBaseRow(old []byte, keyPath []string, row int) (float64, string) {
	if raw := settingsValueIn(old, keyPath); raw != "" {
		// Zero is no number here: the layer's own reader treats a 0 round count
		// as unset and lets the mode's row decide (config's validator fires only
		// for a non-zero value that is out of range), so a base of 0 would admit
		// the write that takes a run from the mode's row down to one round.
		if n, ok := settingsRounds(raw); ok && n > 0 {
			return n, raw
		}
	}
	return float64(row), fmt.Sprintf("%d (the strictest mode's row)", row)
}

// settingsReservedRuns are the runs this door still refuses whole: the keys
// that carry a VALUE a session has no business entering, which is D3425's
// "entering any secret or token value". They are config publish's own list
// (layerReservedRuns) minus the two cap runs — `budget.*` and `governance.*` —
// which are settingsAgentKeepRefusal's now: a raise of one is a keep write, a
// tightening is a write an agent may make, and a rule that refused the run
// whole could not tell the two apart.
var settingsReservedRuns = [][]string{
	{"credentials", "*"},
	{"clone_urls"},
	{"agent", "oauth_token"},
}

// settingsReservedRefusal is the reserved run a written key hits, or "".
//
// The comparison is over the key as the command line spelled it and not over
// the registry's pattern: `settings set agent.oauth_token` is refused for the
// `agent.oauth_token` run, and the project layer's
// `layer.defaults.agent.oauth_token` is refused for the same run one word
// deeper — the run is matched anywhere in the path, exactly as it is for a
// published document.
func settingsReservedRefusal(key string) string {
	run := layerReservedRunIn(settingsReservedRuns, strings.Split(key, "."))
	if len(run) == 0 {
		return ""
	}
	return ruleSaid(settingsReservedRule, fmt.Sprintf("%s is a key no coding agent's session writes, whatever the registry says about it: the project's owner writes it at their own terminal", safetext.Field(strings.Join(run, "."))))
}

// settingsLayerReservedRefusal is settingsReservedRefusal over the runs the
// PROJECT LAYER's own door refuses (layerReservedRuns): the list `fugaro
// config publish` reads, two runs wider than the settings door's — `budget.*`
// and `governance.*`. The settings door hands those two to its keep rule,
// because a session may tighten a cap and may not raise one; the layer file is
// no document of a session's at all, so its door refuses the run whole, exactly
// as the publish door does and in its words.
//
// Two doors, two lists: `settings set --layer repo` writes a checkout's file,
// where a cap's direction is the whole question, and `settings set --layer
// project` writes the file every repository of the project runs under.
//
// The one direction the layer door hands back instead of refusing is a write of
// 0, which is `unset` spelled as a write (D1540): that is the keep class's
// sentence wherever it lands, and settingsLayerReservedGate is where the two
// lists meet.
func settingsLayerReservedRefusal(key string) string {
	run := layerReservedRunIn(layerReservedRuns, strings.Split(key, "."))
	if len(run) == 0 {
		return ""
	}
	return ruleSaid(settingsReservedRule, fmt.Sprintf("%s is a key no coding agent's session writes, whatever the registry says about it: the project's owner writes it at their own terminal", safetext.Field(strings.Join(run, "."))))
}

// settingsStaleRefusal is D854 over this machine's layer file, or "".
//
// It is doctor's own state and doctor's own sentence (layerStaleRule, read from
// config_publish_managed.go so neither door invents its own), asked the way
// config publish asks it: the published object read out of the installation's
// own bucket, then the local file's recorded generation against the object's,
// with the two causes a difference has told apart by the record. Only the stale
// cause refuses — a local edit on top of the published generation is exactly
// what a settings write IS, and a file with no recorded generation is one this
// machine has never published.
//
// A published object that cannot be read or decoded is a refusal rather than a
// predecessor of nothing: measured against nothing every local file counts as
// unchanged, so the rule an owner audits would have run without ever being able
// to fail. Same answer, same reason, as config publish's own read.
func settingsStaleRefusal(ctx context.Context, g *managedGate) string {
	lc := g.env.lc
	b, err := blobx.Open(ctx, lc.BucketURL())
	if err != nil {
		return "the published project layer could not be read (" + oneLineCLI(err.Error()) + "), so whether this machine's layer file was written from it cannot be judged, and the project's owner makes this change at their own terminal"
	}
	defer b.Close()
	data, gen, err := b.ReadMaxStrict(ctx, config.ReposKey, config.ReposMaxBytes)
	var prev *config.ProjectRepos
	switch {
	case err == nil:
		l, ps := config.ParseProjectRepos(data, config.ReposAnchor{Project: lc.Name, GCPProject: lc.GCPProject})
		if len(ps) > 0 {
			return fmt.Sprintf("the published project layer is not a layer this program can read (%d problem(s)), so whether this machine's layer file was written from it cannot be judged, and the project's owner republishes it at their own terminal", len(ps))
		}
		prev = l
	case errors.Is(err, blobx.ErrNotExist):
		// Nothing is published yet: this machine's file has no predecessor to
		// have been written from, which is the ordinary first publish.
		return ""
	default:
		return "the published project layer could not be read (" + oneLineCLI(err.Error()) + "), so whether this machine's layer file was written from it cannot be judged, and the project's owner makes this change at their own terminal"
	}
	return layerStaleRule(lc, prev, gen)
}

// settingsUnjudgedRefusal is the rule that closes this gate over every member
// of the document no rule above reads (spec §4.1 rule 2, M6's review of
// 2026-11-03 item 5).
//
// Why the question is asked of the two whole documents and not of a list of
// members. The rules above judge ONE key, and a gate that judged only what
// somebody remembered to write down is a gate a session steps around with an
// editor that splices one byte somewhere else: the entry pair (G1) rewrites a
// whole block, `yamledit` splices text rather than re-emitting the document,
// and a document a later release teaches a new key is one nobody wrote a rule
// for. What is compared is the two documents minus the key under judgement —
// the member masked out of both sides — so a byte moved anywhere else is a
// refusal, named, rather than a change that travelled in beside the one that
// was admitted.
//
// The comparison is over the two documents and never over the two files: the
// bytes are compared by their meaning as YAML, so a re-indent or a re-ordered
// key that `yamledit` produced is not a change, which is the same reason config
// publish compares member maps and not documents.
//
// A pair this walk cannot read is a refusal and not a pass. That is the
// fail-closed direction every read of this gate falls in: a document nobody can
// compare is a document whose other members nobody judged.
func settingsUnjudgedRefusal(old, next []byte, keyPath []string) string {
	was, ok := settingsMaskedDocument(old, keyPath)
	if !ok {
		return ruleSaid(settingsUnjudgedRule, "the document this write starts from cannot be read as one this gate compares, so no member of it was judged")
	}
	now, ok := settingsMaskedDocument(next, keyPath)
	if !ok {
		return ruleSaid(settingsUnjudgedRule, "the document this write would leave cannot be read as one this gate compares, so no member of it was judged")
	}
	if reflect.DeepEqual(was, now) {
		return ""
	}
	return ruleSaid(settingsUnjudgedRule, fmt.Sprintf("this write would change a member of the document other than %s, and no rule of this gate reads it: a coding agent's session writes what these rules judged, so the project's owner makes that change at their own terminal", safetext.Field(strings.Join(keyPath, "."))))
}

// settingsMaskedDocument is one document as the value this gate compares, with
// the key under judgement taken out of it. A document that is not one YAML
// mapping is not compared, which the caller refuses.
func settingsMaskedDocument(data []byte, keyPath []string) (any, bool) {
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, false
	}
	if _, ok := doc.(map[string]any); !ok {
		return nil, false
	}
	settingsMaskPath(doc, keyPath)
	return doc, true
}

// settingsMaskPath removes the key at path from the parsed document, and does
// nothing when the document does not carry it: a write that ADDS a key leaves
// the old side without it, which is exactly the comparison the rule wants.
//
// It takes the empty mappings the walk left behind with it, and that is what
// makes the rule about the key and not about the path to it: `settings set
// layer.defaults.agent.review_rounds` on a layer that has no `defaults:` block
// adds `defaults:` and `agent:` to reach the key, and a mapping this edit
// created to hold one judged key is not a second member the document carries —
// an empty one means exactly what an absent one means. A mapping that was
// already there and is not empty is untouched, so a member that really changed
// still differs between the two sides.
func settingsMaskPath(doc any, path []string) {
	cur, ok := doc.(map[string]any)
	if !ok || len(path) == 0 {
		return
	}
	seg := path[0]
	if len(path) == 1 {
		delete(cur, seg)
		return
	}
	next, ok := cur[seg].(map[string]any)
	if !ok {
		return
	}
	settingsMaskPath(next, path[1:])
	if len(next) == 0 {
		delete(cur, seg)
	}
}
