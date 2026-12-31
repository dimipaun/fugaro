package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/task"
)

// The STATE vocabulary is closed (D851): a consumer branches on the column,
// which is the only reason it exists. The words are the ones the rigor design
// uses too, so `settings`, `rigor show`, `config repos` and `doctor` say the
// same thing about the same state.
const (
	stateOK      = "ok"
	stateUnknown = "unknown (no checkout on this machine)"
)

// staleState is the cached copy's state, with its age, and unreadState is the
// state of a layer that was not read, with the reason. The two that carry text
// are built here rather than concatenated at each use: a constant holding a
// trailing space would need a second value beside it for every reader that
// wants the word alone, and one `+` with an empty reason would put the space in
// the document.
func staleState(d time.Duration) string { return "stale " + humanAge(d) }
func unreadState(reason string) string  { return "unread: " + reason }

// updateCheckKey is the one key the environment sets (spec §2.2: env overrides
// local, and today only update_check has both). FUGARO_NO_UPDATE_CHECK is the
// variable updatewarn.go reads to turn the check off, so the read names the
// same one.
const updateCheckKey = "update_check"

// setting is one row of the read: a key in one scope, the value a run gets,
// the layer that decided it, the built-in default and the state of the read.
type setting struct {
	Key     string
	Scope   string
	Value   string
	Wins    string
	Default string // the DEFAULT column as it prints
	// DefaultValue and DefaultUnset are the two halves the JSON document
	// keeps apart: a consumer branches on which one is set.
	DefaultValue string
	DefaultUnset string
	Source       string
	State        string
	// Sensitive rows carry the set/unset fact and never the value.
	Sensitive bool
	// Writable is whether the generic path writes the key, Owner is the command
	// that writes the key — `fugaro settings set` where the generic path writes
	// it, and for a key it does not, the sentence naming the command that
	// carries the file the key is stated in (settingsOwnerCommands, D1178) —
	// and TargetLayer is the layer a write with no --layer lands in. The empty
	// string is the case the refusal blanks: a row naming the default token
	// whose write refuses it, so neither `settings set` nor a file carries it
	// (the map spellings' literal `*`, the sensitive rows). They are the answer
	// a consumer draws an edit from, and the write's own answer rather than a
	// second list beside it (D1102).
	Writable    bool
	Owner       string
	TargetLayer string
	// Pending says what has yet to apply the value, where the project does not run
	// it yet.
	Pending string
	Levels  []level
}

// level is one layer that sets a key, for --why: the value it holds and
// whether it won.
type level struct {
	Layer   string
	Value   string
	Outcome string
	// File is the base name of the file a local level was read from: the
	// text line names it, the --json layer stays `local` (R7).
	File string
}

// matches is the --grep test: the pattern, unanchored, against the key and
// then against each rendered column (spec §2.6).
func (s setting) matches(re *regexp.Regexp) bool {
	for _, text := range []string{s.Key, s.Value, s.Wins, s.Default, s.State, s.Scope} {
		if re.MatchString(text) {
			return true
		}
	}
	return false
}

// settingsNow is the clock the read times its layers with. A seam, like
// doctorNow and lsNow: a test pins a duration exactly rather than racing one.
//
// It is a package-level variable rather than a field of settingsRead because
// the test that needs it drives the command itself — execute builds the read,
// so there is no seam to hand a clock to. That is also what a test replacing it
// has to respect: the value is the package's, one at a time, as doctorNow's and
// lsNow's are, so such a test must not be parallel.
var settingsNow = time.Now

// settingsCloudLayers is the read's cloud half: the published policy node and
// the Realtime Database's caps (spec §2.7), read by settings_cloud.go. It is the
// one place a read leaves this machine — the shared config's refresh is not on
// this path — and --offline is the gate in front of it, so the flag's promise —
// no database — is a property of the read and not of a comment.
//
// It is a variable rather than a plain call for the same reason settingsNow is:
// it is the seam a test holds the read's only cloud call by
// (TestSettingsOfflineReadsNoCloudLayer), and the read's answer for a cloud that
// cannot be reached is a state on the row, so the seam's error is the one
// failure that ends the read rather than a note.
var settingsCloudLayers = readCloudLayers

// settingsRead is one run of the read: the documents it read, the clock it
// read them at, and what each of them cost.
type settingsRead struct {
	project string
	now     time.Time

	local     *localcfg.Config
	localPath string
	localTree map[string]any
	localMS   int64

	layer    *config.ProjectRepos
	layerAge time.Duration
	layerMS  int64

	// layerSide is the layer half of the cloud read (settings_layer.go): this
	// machine's own layer file and the published object it is compared with.
	// The layer's rows read the file (spec §2.2), the comparison is what claims
	// `unpublished`, and the project source prints what it found. The zero value
	// is a layer side that did not run, which is --offline — the flag reads no
	// published value, so it can neither compare nor claim — and a read that
	// names no project config at all, which has no installation to read a layer
	// from. An installation that has no budget backend still reads it: the
	// object is in a bucket, and a bucket needs no Firebase.
	layerSide layerSide

	repos []repoRead

	// policy and caps are the two cloud layers, each carrying its own state:
	// one source that cannot be read says nothing about the other. drift is the
	// keys the published node does not carry what the local config says.
	policy cloudLayer
	caps   cloudLayer
	// phones is the phone-access switch, in the caps' database and read apart.
	phones        cloudLayer
	phonesPending string
	drift         map[string]bool
	node          *projectpolicy.Policy // nil when the node was not read
}

// repoRead is one repository scope: its fugaro.yaml resolved, or the reason it
// was not.
type repoRead struct {
	name   string
	config *config.Config
	res    *config.Resolution
	state  string
	// version is the version the file's own bytes carry, which the read needs
	// for the one shape the two versions read as the same string below the
	// decoder: a command (R5). A file carrying no version has none, and reads
	// as the version-1 file the loader would refuse it as.
	version int
	ms      int64
}

// readMS is what a layer's read cost, as the document's duration_ms. A layer
// that was read reports at least 1ms: every read here is of a local file, which
// finishes inside a millisecond, and truncating one to 0 would make "read, and
// fast" indistinguishable from "never read", which is the one thing 0 is
// reserved for.
func readMS(d time.Duration) int64 {
	if d < time.Millisecond {
		return 1
	}
	return d.Milliseconds()
}

// readSettings reads the offline layers: the local config, the project layer's
// cache, this machine's remembered checkouts and the environment. It reads no
// bucket and no database, so it cannot be refused by one; with --offline it
// does not reach for one either, because the flag skips settingsCloudLayers,
// the read's only cloud call.
func readSettings(ctx context.Context, o settingsOptions, now time.Time) (*settingsRead, error) {
	r := &settingsRead{now: now}
	in := localcfg.SelectInput{
		Config:     o.config,
		Project:    o.project,
		EnvProject: os.Getenv("FUGARO_PROJECT"),
		EnvConfig:  os.Getenv("FUGARO_CONFIG"),
		Getenv:     os.Getenv,
		Terminal:   processTerminal(),
	}
	t := settingsNow()
	sel, lc, err := selectSettingsProject(ctx, in)
	r.localMS = readMS(settingsNow().Sub(t))
	if err != nil {
		return nil, userErr("%w", err)
	}
	r.local, r.localPath = lc, sel.Path
	r.localTree = localWritten(sel.Path)
	r.project = sel.Name
	if lc != nil && lc.Name != "" {
		r.project = lc.Name
	}
	if r.project == "" {
		return nil, userErr("no project is selected: set $FUGARO_PROJECT or $FUGARO_CONFIG, or run fugaro setup")
	}
	t = settingsNow()
	r.readLayerCache()
	r.layerMS = readMS(settingsNow().Sub(t))
	if err := r.readRepos(o); err != nil {
		return nil, err
	}
	if o.offline {
		// The flag's promise is that every cloud row reads `unread: offline`
		// rather than disappearing, so the table keeps its shape (spec §2.6):
		// the two layers are marked here, where the flag is, and the read above
		// never reaches for one.
		r.unreadCloud("offline")
	} else if err := settingsCloudLayers(ctx, r, o); err != nil {
		return nil, err
	}
	return r, nil
}

// localWritten is the local config file's own text, decoded into the tree the
// read asks whether a key is written in. The decoded Config cannot answer it:
// the loader fills a key the file leaves out with the value the installation
// runs with (localcfg.Parse sets max_parallel and build.machine_type), so a
// field holding a value is not evidence the file set the key — and a field
// left at its zero value is not evidence either, because the read cannot tell
// `review_rounds: 0` from a key the file never wrote. A file that cannot be
// read is an empty tree, which answers "written nowhere": a row then prints
// its default rather than claiming a layer that was never read.
func localWritten(path string) map[string]any {
	data, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return nil
	}
	var tree map[string]any
	if err := yaml.Unmarshal(data, &tree); err != nil {
		return nil
	}
	return tree
}

// readLayerCache reads the project layer the last cloud read cached. A cache
// that is absent leaves the layer unread rather than empty: the layer's rows
// then print their defaults, and nothing claims the layer says otherwise.
func (r *settingsRead) readLayerCache() {
	e, ok := localcfg.LoadReposCache(os.Getenv, r.project)
	if !ok || r.local != nil && e.GCPProject != r.local.GCPProject {
		return
	}
	l, ps := config.ParseProjectRepos([]byte(e.YAML), config.ReposAnchor{Project: r.project, GCPProject: e.GCPProject})
	if len(ps) > 0 {
		return
	}
	r.layer = l
	r.layerAge = r.now.Sub(e.CheckedAt)
}

// readRepos resolves the repositories this read covers: the one --repo names,
// or every one --all-repos names, each from the checkout this machine
// remembers for it. A repository with no checkout on this machine is
// `unknown (no checkout on this machine)`: its fugaro.yaml was not read, and
// its row is not guessed.
func (r *settingsRead) readRepos(o settingsOptions) error {
	if o.repo == "" && !o.allRepos {
		return nil
	}
	checkouts, err := localcfg.LoadCheckouts(os.Getenv)
	if err != nil {
		checkouts = localcfg.EmptyCheckouts()
	}
	remembered := map[string]string{}
	for _, c := range checkouts.ProjectCheckouts(r.project) {
		remembered[localcfg.CheckoutIdentity{Provider: c.Provider, Repo: c.Repo}.Key()] = checkoutPath(c)
	}
	names := []string{}
	if o.repo != "" {
		names = append(names, o.repo)
	} else {
		for _, c := range checkouts.ProjectCheckouts(r.project) {
			names = append(names, c.Repo)
		}
		if r.local != nil {
			for name := range r.local.Repos {
				if !slices.Contains(names, name) {
					names = append(names, name)
				}
			}
		}
		// One name, one row: two providers remembering one owner/name would
		// otherwise list the repository twice, and both rows would read the
		// same checkout.
		slices.Sort(names)
		names = slices.Compact(names)
	}
	for _, name := range names {
		t := settingsNow()
		rr := r.readRepo(name, remembered[checkoutKeyFor(name, remembered)])
		rr.ms = readMS(settingsNow().Sub(t))
		r.repos = append(r.repos, rr)
	}
	return nil
}

// readRepo resolves one repository scope from the checkout this machine
// remembers for it. The remembered path is the checkout's directory, so the
// file read is the fugaro.yaml inside it. A checkout the machine remembers but
// cannot read is `unread: <reason>`, not `unknown`: the two say different
// things, and a reader that cannot tell them apart would take a broken
// checkout for one that was never made.
func (r *settingsRead) readRepo(name, dir string) repoRead {
	rr := repoRead{name: name, state: stateUnknown}
	if dir == "" {
		return rr
	}
	data, err := readFugaroYAML(filepath.Join(dir, "fugaro.yaml"))
	if err != nil {
		rr.state = unreadState(err.Error())
		return rr
	}
	rr.version, _ = config.VersionOf(data)
	cfg, res, ps := config.Resolve(data, r.layer)
	if len(ps) > 0 {
		// String, not Message: the message alone says "is "", but the
		// project layer given is …" with nothing saying which key of the
		// file it is about.
		rr.state = unreadState(ps[0].String())
		return rr
	}
	rr.config, rr.res, rr.state = cfg, res, stateOK
	return rr
}

// checkoutKeyFor is the remembered entry's key for a repository named by its
// owner/name: the document is keyed "<provider>/<owner>/<name>", and the
// provider is the one the entry itself carries, so a lookup tries the key of
// every entry whose owner/name is the one asked for. Two providers can remember
// one owner/name — the same repository cloned from GitHub and from Bitbucket —
// so the keys are sorted and the first is the answer: reading them out of the
// map would give one read a different checkout than the next, and the row would
// print the state of a directory the read did not choose.
func checkoutKeyFor(name string, remembered map[string]string) string {
	keys := make([]string, 0, 1)
	for key := range remembered {
		if strings.HasSuffix(key, "/"+name) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return ""
	}
	slices.Sort(keys)
	return keys[0]
}

// checkoutPath is the path a remembered repository was last seen in.
func checkoutPath(c localcfg.CheckoutRepo) string {
	if len(c.Paths) == 0 {
		return ""
	}
	return c.Paths[len(c.Paths)-1].Path
}

// rows builds the read's rows: one per (key, scope). The project scope is
// always read; a repository scope is added for each repository the flags name.
func (r *settingsRead) rows(keys map[string]bool, o settingsOptions) []setting {
	out := []setting{}
	for _, row := range settings.Rows() {
		if keys != nil && !keys[row.Key] {
			continue
		}
		if !layerSelected(row, o.layer) {
			continue
		}
		out = append(out, r.projectRow(row))
		for _, repo := range r.repos {
			out = append(out, r.repoRow(row, repo))
		}
	}
	return out
}

// layerSelected reports whether --layer keeps a row: the flag restricts the
// layers read, and a row none of whose layers is read is left out.
func layerSelected(row settings.Row, want []string) bool {
	if len(want) == 0 {
		return true
	}
	for _, l := range want {
		if l == settings.LayerDefault || slices.Contains(row.Layers, l) {
			return true
		}
	}
	return false
}

// settingsOwnerCommands is the read's own table (D1178): what the owner column
// prints, one entry per owner token the registry uses. It is a second table
// rather than settingsFamilyCommands because that map answers the *write*'s
// refusal and points a refused key at its family (settings_set.go): its words
// are those families' bare names, and it carries no entry for the default owner
// at all, so a read resolved through it printed nothing for every key the
// generic path writes — the hole F11 was. Widening it is not the repair, and
// what it is asked is why: a token added to that map for the read's sake is a
// token a write is then refused for, and this table also owes words for tokens
// the write answers nothing about. The two keys F11 was written about are
// history — `config` owned `max_parallel` and `setup` owned `update_check` until
// this task moved both to the default owner, which the generic path already
// carried. The design's cost for the second table is the one thing to keep in
// step: TestSettingsOwnerStringsAreAClosedVocabulary resolves every entry here
// against the command tree and fails on a token the registry has and this table
// does not.
//
// The default owner names the generic writer, and every family that has a
// command names it. The families whose keys are the converge's own do not: what
// a person can run for them is `fugaro setup` or `fugaro update`, so their
// entries carry the sentence the design asks for rather than a command name a
// reader would take for the key's own editor and that would not write the key
// (spec §4). It is display text and no rule reads it.
//
// An entry names a command of this binary's tree, and where that command is not
// the key's own editor the sentence says what it does with the file the key is
// stated in. The two file tokens are the whole of that shape, one per file a
// settings key is stated in and no command edits key by key, and each names the
// command that carries the file rather than the one that applies it afterwards:
// `fugaro config publish` carries the project layer (D1515 — that row's keys are
// edited in the file) and `fugaro config init` writes the repository's own
// `fugaro.yaml`. The machine's own config was the third until R1: its last rows,
// the two nudge thresholds, are `settings set`'s now (D2603), and a token whose
// rows have all moved is a sentence no reader reads. One token may not span two
// files: its sentence would be true of some of its rows, which is what `config`'s
// was for the six orchestrator rows and the two nudge thresholds until they moved
// to the owners that carry them.
//
// `settings block` is the token of the rows that are blocks rather than settings
// (settings.IsBlock, W2 of docs/config-ownership): `governance.stage_timeout`
// holds a stage's own bound and has no value of its own, so the write refuses the
// block's spelling and its row may not name the generic writer bare (D1178, F13)
// — the read prints `writable: false` beside an owner, and the owner has to be
// the sentence that is true of the block: `settings set` writes the settings it
// holds, one at a time. The registry's row names the token (ownerBlockToken) and
// this table is where it becomes those words.
//
// `project policy` is that shape's third entry and not a file's: the orchestrator
// block is stated in the machine's own config like the two nudge thresholds
// beside it, and what its sentence names is the command that carries it from
// there to the node every run of the project is held to (buildProjectPolicy
// copies lc.Orchestrator into it). It is a token of its own rather than `project`
// because that token is a family of the write's map: a row naming it is refused
// by name of `fugaro project`, and the read prints the bare command D1178 asks a
// sentence in place of, for keys no `fugaro project` subcommand edits.
var settingsOwnerCommands = map[string]string{
	"settings set":      "fugaro settings set",
	"settings block":    "fugaro settings set, which writes the settings the block holds",
	"models":            "fugaro models",
	"rigor":             "fugaro rigor set",
	"rigor floor":       "fugaro rigor floor",
	"rigor security":    "fugaro rigor security",
	"accounts":          "fugaro accounts",
	"secrets":           "fugaro secrets",
	"project":           "fugaro project",
	"engines":           "fugaro engines",
	"workspace":         "fugaro workspace",
	"image map":         "fugaro image map",
	"project clone-url": "fugaro project clone-url",
	"project binaries":  "fugaro project binaries",
	"setup":             "fugaro setup, which writes the installation's own facts",
	"update":            "fugaro update, which writes the installation's own generations",
	"budget":            "fugaro setup, which writes the installation's own budget backend",
	"config":            "fugaro config publish, which carries the layer file the key is stated in",
	"config env":        "fugaro config env",
	"config init":       "fugaro config init, which writes the repository's own file",
	"hand edit":         "fugaro validate, which checks a hand edit of fugaro.yaml",
	// The keys the routing table replaced (MG4 of
	// docs/model-credentials-routing/): a craft's access, a grade's access and
	// the cascade's two retired members. The word is the write's own — its
	// refusal is built from the same token — so the pair the console draws,
	// `written by <owner>, not by the generic path`, names the command that
	// writes what replaced the key rather than one that refuses it.
	"routing": "fugaro routing set",
}

// settingsOwnerDefaultToken is the registry's owner for a key no family and no
// file has claimed: the generic path's, when its allowlist carries the key.
const settingsOwnerDefaultToken = "settings set"

// projectRow is the key at the project scope: the layer file, the local config
// or the environment, whichever decides.
func (r *settingsRead) projectRow(row settings.Row) setting {
	// Writable is the write's own decision, asked of the write (D1102): it is
	// the same function `settings set` refuses with, so a row the read offers
	// an edit for is a row the write accepts. The allowlist alone is not that
	// answer — spec §4.4 hands the generic path the `agent.` block whole, and
	// `agent.model` is inside it while the models family owns the row — and a
	// row with a varying segment is a map entry the write refuses whatever
	// list carries it.
	_, writeErr := settingsWriteRow(row.Key)
	// The owner is asked of the write as well (D1178): the default token means
	// "`settings set` writes it", so a row the write refuses may not carry it —
	// `fugaro settings set` beside `writable: false` says in one breath that the
	// command writes the key and that it does not, and the console draws exactly
	// that pair as `written by fugaro settings set, not by the generic path`. A
	// family's token and the file-carriers' (`config`, `config init`) are
	// untouched by this: their rows are refused by the
	// generic path and name the command that does write them. The rows left
	// naming nothing are the map spellings, whose literal `*` the write refuses
	// while it writes their concrete spellings (`layer.templates.*.base` against
	// `layer.templates.java.base`), and the sensitive rows the generic path
	// carries under another name.
	owner := settingsOwnerCommands[row.Owner]
	if writeErr != nil && row.Owner == settingsOwnerDefaultToken {
		owner = ""
	}
	var localFile string
	s := setting{
		Key:          row.Key,
		Scope:        "project",
		Wins:         settings.LayerDefault,
		Default:      defaultText(row),
		DefaultValue: row.Default.Value,
		DefaultUnset: row.Default.Unset,
		Source:       row.Default.Const,
		State:        stateOK,
		Sensitive:    row.Sensitive,
		Writable:     writeErr == nil,
		Owner:        owner,
		TargetLayer:  settingsDefaultLayer(row),
	}
	switch {
	case strings.HasPrefix(row.Key, "layer."):
		// The layer's own keys read this machine's layer file, which is the
		// layer's one writer and the store of every one of them (spec §2.2),
		// and the published object when there is no file to read; a value read
		// from a cache instead keeps that copy's age, which is what `stale
		// <age>` is about (settings_layer.go).
		l, age := r.layers()
		if l != nil {
			if v, path, ok := valueAtPath(l, strings.TrimPrefix(row.Key, "layer.")); ok {
				s.Value, s.Wins = v, settings.LayerProject
				if v, ok := settingsLayerCommandValue(l, row.Key, path); ok {
					s.Value = v
				}
				if age > 0 {
					s.State = staleState(age)
				}
			}
		}
	case row.Key == updateCheckKey && os.Getenv(noUpdateCheckEnv) == "1":
		// The one key the environment sets, and it is read before the local
		// file because that is the order a run gets (spec §2.2): the switch
		// below would take the local config's update_check otherwise, and the
		// row would say a run checks for updates when its process turns the
		// check off.
		s.Value, s.Wins = "false", settings.LayerEnv
	case settingsLocalWins(row) && r.local != nil:
		// The file's text says whether the local config writes the key, and
		// the decoded config says what it writes: the struct is filled by
		// the loader, so it holds a value for keys the file never wrote
		// (localWritten). A key the file leaves out is the default's, not
		// local's, and `--changed` then lists only the keys a layer decided.
		if _, ok := valueAt(r.localTree, localPath(row.Key)); ok {
			if v, ok := valueAt(r.local, localPath(row.Key)); ok {
				s.Value, s.Wins = v, settings.LayerLocal
				localFile = r.localFileOf(row.Key)
			}
		}
	case settingsStatedInTheLayer(row):
		// The layer's defaults: are the project level of a fugaro.yaml key
		// (spec §2.2), so the project scope reports the value a run gets from
		// them rather than the key's built-in default. Two answers from two
		// places: the text says whether the layer writes the key at all
		// (SetsDefault), and the decoded block says what it writes — the
		// fields alone cannot tell `review_rounds: 0` from an unset key.
		//
		// The layer is r.layers()'s, the one the `layer.` rows above read:
		// this machine's file, else the published object, else the cached copy
		// whose state is the cache's — the defaults a run gets and the layer's
		// own spelling of the key are one answer, so they cannot be read from
		// two layers.
		if l, age := r.layers(); l != nil && l.SetsDefault(row.Key) {
			if v, ok := valueAt(l, "defaults."+row.Key); ok {
				s.Value, s.Wins = v, settings.LayerProject
				if age > 0 {
					s.State = staleState(age)
				}
				// The row reads the file where the file is the layer, so the
				// drift the file's twin row prints is this row's too: the value
				// is the file's and the published layer does not carry it, so no
				// run gets it until the next update (spec §2.5) — the same
				// comparison, per key, and not one it may answer `ok` for while
				// `layer.defaults.<key>` beside it answers `unpublished`.
				if r.layerSide.values["layer.defaults."+row.Key] {
					s.State = stateUnpublished
				}
			}
		}
	}
	if s.Wins == settings.LayerDefault {
		// A key no layer sets prints what its default says, and never a
		// blank: a blank would read as "off".
		s.Value = valueOrDefault(s)
	}
	if row.Sensitive {
		s.Value = sensitiveText(s.Value, s.Wins)
	}
	if s.Wins != settings.LayerDefault {
		s.Levels = append(s.Levels, level{Layer: s.Wins, Value: s.Value, Outcome: "wins", File: localFile})
	}
	return r.cloudProjectRow(s, row)
}

// repoRow is the key at a repository scope. A key of fugaro.yaml is resolved
// through config.Resolve, so the layer that decided it is the resolution's own
// answer and not a second ordering written here; every other key is the
// project scope's, because no repository file carries it.
func (r *settingsRead) repoRow(row settings.Row, repo repoRead) setting {
	s := r.projectRow(row)
	s.Scope = "repo:" + repo.name
	s.Levels = nil
	if repo.state != stateOK {
		// A repository that was not read still answers every key it has no
		// store of its own for: the row is the project scope's, which already
		// carries the ceiling the published node clamps it by (cloudProjectRow)
		// and the caps the database holds. What the repository adds is its
		// state, and that it says nothing about the database's own keys: a
		// checkout that is missing or refused does not make kill.global.on
		// unknown, and those rows keep the state their own layer answered.
		//
		// The ceiling is not applied again here: the row already carries the
		// answer projectRow gave it, at the scope the ceiling belongs to.
		// nodeCeiling is the Tighten family's rule, and calling it here reads a
		// key the node sets no ceiling for — budget.max_run_tokens is Replace —
		// as the node's value with WINS policy, which no run gets.
		if !settingsCapsKey(row.Key) {
			s.State = repo.state
		}
		return r.localRunsRepoRow(s, row, repo)
	}
	if row.Key == "local_runs.mode" {
		return r.localRunsRepoRow(s, row, repo)
	}
	if !isYAMLKey(row) || repo.config == nil {
		return s
	}
	v, path, ok := valueAtPath(repo.config, row.Key)
	if !ok {
		return s
	}
	s.Value = v
	// The resolution is asked about the path the read actually took: the
	// registry names a varying segment with * (workflows.*.commands.test) and
	// Sources is keyed by real workflow names, so looking the key up as
	// written found nothing and the row printed its default while the
	// checkout set the key. Its answer is the level a run resolves the key
	// at — a layer of settings.Layers, or `template <name>` when one of the
	// layer's templates supplied the value, the spelling config.SourceTemplate
	// holds and WINS prints (spec §2.2).
	s.Wins = repo.res.SourceOf(path)
	if s.Wins == settings.LayerDefault && (v == "" || s.DefaultValue == "") {
		// A key no layer sets prints what a run gets for it, which is the
		// resolved value: config.Resolve has already applied the defaults, so
		// the registry's own text is only what that value is supposed to be,
		// and the two can only differ if the registry and applyDefaults part
		// company, which TestRegistryDefaultsMatchApplyDefaults reddens. What
		// is left to the registry is a row whose default is a decision rather
		// than a value — the resolution left the sentinel its sentence is
		// about, and printing that sentinel would read as a value a layer
		// wrote — and a value that renders empty, which prints the default
		// rather than a blank (spec §2.3). The project scope answers the same
		// key the same way.
		s.Value = valueOrDefault(s)
	}
	if v, ok := settingsRepoCommandValue(r, repo, row.Key, path); ok {
		s.Value = v
	}
	if row.Sensitive {
		s.Value = sensitiveText(v, s.Wins)
	}
	if s.Wins != settings.LayerDefault {
		s.Levels = append(s.Levels, level{Layer: s.Wins, Value: s.Value, Outcome: "wins"})
	}
	if settingsFollowupKey(row.Key) {
		// The repository's own file is the first of the three stores a run
		// reads this key from, and the resolution above is that answer (R3 of
		// docs/project-wide-repo-keys). A file that writes the key wins whole —
		// including a list it empties, which trusts nobody — and a file that
		// writes nothing leaves the node's answer to stand, so the row is
		// decided once more here, over what the resolution gave.
		//
		// The node is the file's fall-through and not a clamp over it, which is
		// what nodeCeiling would read it as: the node carries the same block
		// only because `fugaro update` published this machine's copy of it, so
		// letting it decide a key the file set would report the file's level as
		// losing to a value the file itself wrote.
		return r.followupRow(s, row, s.Wins, s.Value)
	}
	return r.nodeCeiling(s, row)
}

// localRunsRepoRow is local_runs.mode as the published node holds this
// repository to it: the project's mode, tightened by the repository's entry.
func (r *settingsRead) localRunsRepoRow(s setting, row settings.Row, repo repoRead) setting {
	if row.Key != "local_runs.mode" || r.node == nil {
		return s
	}
	var provider string
	if repo.config != nil {
		provider = repo.config.Git.Provider
	}
	if provider == "" && r.local != nil {
		provider = r.local.Repos[repo.name].Provider
	}
	if provider == "" {
		provider = "github"
	}
	mode := string(r.node.LocalRunsFor(provider + "/" + task.ASCIILower(repo.name)))
	s.Value, s.Wins = mode, settings.LayerPolicy
	s.Levels = []level{{Layer: settings.LayerPolicy, Value: mode, Outcome: "wins"}}
	return s
}

// settingsCommandRow is the leaf of a command key a registry row names — one of
// the command keys R5 renders as the list it is written as — and "" for every
// other row. The row is the registry's, so it spells the name with the
// pattern's `*`, and settingsCommandLeaf reads it exactly as it reads a
// concrete path.
func settingsCommandRow(key string) string {
	leaf, ok := settingsCommandLeaf(strings.Split(strings.TrimPrefix(key, "layer."), "."))
	if !ok {
		return ""
	}
	return leaf
}

// settingsCommandJSON is a version-2 command as the read prints it (R5): the
// JSON array of its lines, a one-item list included, which is the text
// `settings set` reads back as the same list. An empty list prints `[]` — the
// value D3954 gives the four commands a version-2 workflow may clear — and
// never the null a nil slice would encode as. HTML escaping is off, so a
// command's own `&&` prints as the two characters a person wrote rather than
// as an escape they have to decode.
func settingsCommandJSON(items []string) string {
	if items == nil {
		items = []string{}
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(items); err != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// settingsCommandValue is a version-2 command as the read prints it, whichever
// shape its key takes: a sharded test is the JSON array of its shards (R9,
// D3972) — the text a person reads and the console draws, and the value
// `settings set` refuses to write over — and every other command, and a
// shardless test, is the JSON array of its lines (R5). A sharded test has no
// Items entry, so its fallback string is only the whole-suite text a reader
// that never learned shards runs; the read shows the shards themselves.
func settingsCommandValue(leaf string, c config.Commands) string {
	if leaf == "test" && len(c.Shards) > 0 {
		return settingsShardJSON(c.Shards)
	}
	if leaf == "build" && len(c.BuildShards) > 0 {
		return settingsShardJSON(c.BuildShards)
	}
	return settingsCommandJSON(c.Items(leaf))
}

// settingsShardJSON is a sharded test as the read prints it (R9, D3972): the
// JSON array of the decoded shards, each its name, run, conditions and own
// rerun syntax. HTML escaping is off, as it is for a command's lines.
func settingsShardJSON(shards []config.Shard) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(shards); err != nil {
		return ""
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// settingsRepoCommandValue is the text the read prints for a command at a
// repository scope, and whether it prints it as one: a row that names one of
// the command keys (settingsCommandRow), and a value the document that
// set it writes at version 2 (R5). That document is the repository's own file,
// or the project layer's template the resolution took the value from — the two
// are one question here because a one-item list and a version-1 string are the
// same text below the decoder (F6), and only the file's own version tells them
// apart. A value no layer set is nobody's list: the row prints its default.
func settingsRepoCommandValue(r *settingsRead, repo repoRead, rowKey, path string) (string, bool) {
	leaf := settingsCommandRow(rowKey)
	if leaf == "" {
		return "", false
	}
	src := repo.res.SourceOf(path)
	if src == config.SourceDefault {
		return "", false
	}
	version := repo.version
	if config.IsLayerSource(src) {
		if r.layer == nil {
			return "", false
		}
		version = r.layer.Version
	}
	if version < 2 {
		return "", false
	}
	parts := strings.Split(path, ".")
	if len(parts) != 4 || parts[0] != "workflows" {
		return "", false
	}
	wf, ok := repo.config.Workflows[parts[1]]
	if !ok {
		return "", false
	}
	return settingsCommandValue(leaf, wf.Commands), true
}

// settingsLayerCommandValue is settingsRepoCommandValue for the project scope:
// a template's command, at the version the layer file itself is written at.
func settingsLayerCommandValue(l *config.ProjectRepos, rowKey, path string) (string, bool) {
	leaf := settingsCommandRow(rowKey)
	if leaf == "" || l.Version < 2 {
		return "", false
	}
	parts := strings.Split(path, ".")
	if len(parts) != 4 || parts[0] != "templates" {
		return "", false
	}
	p, ok := l.Templates[parts[1]]
	if !ok {
		return "", false
	}
	return settingsCommandValue(leaf, p.Commands), true
}

// localPath is the path a local row's key takes into the local config file:
// the key itself, or the key without the local. prefix the two keys whose bare
// name a fugaro.yaml key already uses carry (SD6: the local file's version is
// its own format's, the fugaro.yaml version is the repository's schema's). The
// `layer.` rows take the same strip for the same reason.
func localPath(key string) string {
	return strings.TrimPrefix(key, settings.LocalPrefix)
}

// isYAMLKey reports whether a row is a fugaro.yaml key: only config.Scopes'
// layers belong to a repository file.
func isYAMLKey(row settings.Row) bool {
	for _, l := range row.Layers {
		switch l {
		case settings.LayerRepo, settings.LayerTemplate, settings.LayerFlag:
			return true
		}
	}
	return false
}

// settingsStatedInTheLayer reports whether the project layer's own file states
// the key under its `defaults:` block, which is the form `fugaro update` writes
// there and the form the layer's text is asked about. It is isYAMLKey's
// question widened by one layer: a key whose layers are the project's alone is
// still a fugaro.yaml key — `agent.models.vision` and the slots beside it are
// written into `layer.defaults.agent.models.*` by `fugaro models use` and
// stated nowhere else — and asking only for the repository's layers printed the
// key's default for a value the layer sets (#6732).
//
// The two questions stay apart: a repository's own file may not carry one of
// these (config.Scopes says InProject), so repoRow keeps answering them from
// the project scope with isYAMLKey rather than reading the checkout's file.
func settingsStatedInTheLayer(row settings.Row) bool {
	return isYAMLKey(row) || slices.Contains(row.Layers, settings.LayerProject)
}

// settingsLocalWins reports whether this machine's config is a value a run gets
// for a row, which is what the local layer of a row means. The budget ceiling is
// one — the local file holds the cap the deployed job carries — and the followup
// block is not (R3 of docs/project-wide-repo-keys): a run reads that block out of
// the published node, and the local file is only what `fugaro update` publishes
// there, so a local value that differs from the node is the STATE `unpublished`
// and never the value (settings_cloud.go's followupRow).
func settingsLocalWins(row settings.Row) bool {
	return slices.Contains(row.Layers, settings.LayerLocal) && !settingsFollowupKey(row.Key)
}

// sensitiveText is what a sensitive row prints in place of its value: the
// set/unset fact, and nothing a consumer could mistake for the value.
func sensitiveText(value, wins string) string {
	if wins == settings.LayerDefault || value == "" {
		return "unset"
	}
	return "set"
}

// valueOrDefault is the VALUE a row prints when no layer decides it: the
// default value, or the sentence saying what unset means. It is the one place
// the two are chosen between, so the project and repository scopes cannot
// answer a key differently — the repository scope printed the DEFAULT column's
// own text (`4 (config.DefaultCPU)`) where the project scope printed `4`.
func valueOrDefault(s setting) string {
	if s.DefaultValue != "" {
		return s.DefaultValue
	}
	return s.DefaultUnset
}

// defaultText is the DEFAULT column: the value with the constant that holds
// it, or the "unset means" sentence.
func defaultText(row settings.Row) string {
	if row.Default.Unset != "" {
		return row.Default.Unset
	}
	if row.Default.Const != "" {
		return row.Default.Value + " (" + row.Default.Const + ")"
	}
	return row.Default.Value
}

// humanAge renders a cache's age the way the state column prints it.
func humanAge(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%ds", int(d.Seconds()))
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%dh", int(d.Hours()))
}

// valueAt reads a dotted path out of a decoded document and renders it the way
// the read prints it. It is the one reader every offline layer goes through:
// the registry's keys are the documents' own yaml paths, so no layer needs a
// reader of its own (F6).
func valueAt(doc any, path string) (string, bool) {
	v, _, ok := valueAtPath(doc, path)
	return v, ok
}

// valueAtPath is valueAt with the path it took. "*" matches any map key or list
// index, and the first one in sorted order is used, so two reads of one
// document agree; the concrete path names the entry the walk stepped into, so a
// reader with a second question about the same value — repoRow asks the
// resolution which layer set it — asks it about the key it read rather than
// about the pattern.
func valueAtPath(doc any, path string) (string, string, bool) {
	v := reflect.ValueOf(doc)
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return "", "", false
		}
		v = v.Elem()
	}
	concrete := ""
	for _, part := range strings.Split(path, ".") {
		var step string
		v, step = stepInto(v, part)
		if !v.IsValid() {
			return "", "", false
		}
		switch {
		case strings.HasPrefix(step, "["):
			concrete += step
		case concrete == "":
			concrete = step
		default:
			concrete += "." + step
		}
	}
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return "", "", false
		}
		v = v.Elem()
	}
	return renderValue(v), concrete, true
}

// stepInto is one path element: a struct's field by yaml tag, a map's value by
// key, or a list's first element. It answers the name the walk took as well as
// the value: the field's tag, the map's key, or the list index.
func stepInto(v reflect.Value, part string) (reflect.Value, string) {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return reflect.Value{}, ""
		}
		v = v.Elem()
	}
	switch v.Kind() {
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			tag := strings.Split(t.Field(i).Tag.Get("yaml"), ",")[0]
			if tag == part {
				return v.Field(i), tag
			}
		}
	case reflect.Map:
		if part == "*" {
			keys := v.MapKeys()
			if len(keys) == 0 {
				return reflect.Value{}, ""
			}
			slices.SortFunc(keys, func(a, b reflect.Value) int {
				return strings.Compare(fmt.Sprint(a.Interface()), fmt.Sprint(b.Interface()))
			})
			return v.MapIndex(keys[0]), fmt.Sprint(keys[0].Interface())
		}
		// A path element is text, so a map is addressable only by a string
		// key: every map the config types carry is one — map[string]Workflow
		// and map[rigor.Rigor]float64 alike, and the second is a named string
		// type a comparison of the two types would refuse. A map keyed by
		// anything else is not addressable by a path, and says so by returning
		// the invalid value rather than guessing at a rendering of its key.
		kt := v.Type().Key()
		if kt.Kind() != reflect.String {
			return reflect.Value{}, ""
		}
		key := reflect.ValueOf(part).Convert(kt)
		return v.MapIndex(key), part
	case reflect.Slice, reflect.Array:
		if v.Len() == 0 {
			return reflect.Value{}, ""
		}
		// A list is one key (Resolution.SourceOf's own rule), so the index is
		// written the way a path spells one and the resolution ignores it.
		return v.Index(0), "[0]"
	}
	return reflect.Value{}, ""
}

// renderValue is a leaf as the read prints it: a list joins with ", ", a bool
// is true or false, and everything else is its own text. A map or a struct has
// no text of its own and renders as its JSON: refusing such a key instead is
// not open to the read, because the registry requires a row for every field of
// the config types (TestRegistryCoversEveryConfigField) and four of them are
// maps — layer.claude_models, base_images, review_floor and
// layer.ab.exchange_rate, whose values are lists and numbers. A k=v join of
// those would be ambiguous
// about where one value ends; JSON is not, and it sorts the keys, so two reads
// of one document print the same text.
func renderValue(v reflect.Value) string {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return ""
		}
		v = v.Elem()
	}
	// A value that renders itself does: config.Duration is a struct whose own
	// string form is the one a fugaro.yaml writes and reads back and the one
	// `fugaro config show` prints, where the fields marshalled are the two
	// members of the wrapper (a timeout read `{"Duration":5400000000000,
	// "Set":true}`).
	if s, ok := v.Interface().(fmt.Stringer); ok {
		return s.String()
	}
	switch v.Kind() {
	case reflect.Slice, reflect.Array:
		parts := make([]string, 0, v.Len())
		for i := range v.Len() {
			parts = append(parts, renderValue(v.Index(i)))
		}
		return strings.Join(parts, ", ")
	case reflect.Map, reflect.Struct:
		b, err := json.Marshal(v.Interface())
		if err != nil {
			return ""
		}
		return string(b)
	}
	return fmt.Sprint(v.Interface())
}

// localFileOf is the base name of the file a local row's key is read from: a
// local key lives in <project>.local.yaml, every other key in <project>.yaml.
func (r *settingsRead) localFileOf(key string) string {
	p := localPath(key)
	top, _, _ := strings.Cut(p, ".")
	if localcfg.IsLocalKey(top) || localcfg.IsLocalKey(p) {
		return filepath.Base(localcfg.LocalHalfPath(r.localPath))
	}
	return filepath.Base(r.localPath)
}
