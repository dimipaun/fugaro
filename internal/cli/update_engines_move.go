package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// The repos file's engines, moved into the local config by `fugaro update`
// (docs/engines-one-home, D5092). Releases 0.44.0 to 0.48.0 wrote
// defaults.engines and defaults.engine into the repos file, which no publish
// reads; the policy node is built from the local config alone. The local config
// is written first and the repos file cut second, so a run that stops between
// the two holds every engine twice. The one exception is a file the published
// layer replaces (own): stopped between that write and the config save, its
// engines are in the file's backup alone, which a line named with that write.

var (
	reposEnginesKey = []string{"defaults", "engines"}
	reposEngineKey  = []string{"defaults", "engine"}
)

const (
	enginesMoveNone   = "the repos file holds no engines"
	enginesMoveAgent  = "the repos file's engines were not moved: the owner's own fugaro update moves them"
	enginesMoveStale  = "the repos file's engines were not moved: the published repo settings changed them too"
	enginesMoveNoBase = "the repos file's engines were not moved: the repo settings this file was written from did not read"
	enginesMoveOwner  = "the repos file holds engines: the owner's own fugaro update moves them"
	enginesNotMoved   = "the repos file's engines were not moved: "
	// enginesMergeInvalid is mergeRefusal's why whose fix is the problem itself.
	enginesMergeInvalid = "the merged config is invalid"

	enginesFromLocal     = "this machine's config"
	enginesFromPublished = "the published project config"
)

// reposEngines is the two blocks as one repos document states them, read raw
// so the read outlives the layer's own fields (T4 retires them).
type reposEngines struct {
	engines config.Engines
	pick    config.LayerEngine
	// found: the document holds either key; hasEngines and hasPick say which.
	found, hasEngines, hasPick bool
	// bad is why a block that is there, or the document, does not read.
	bad string
	// nodes are the two blocks as written, which is what the layer's merge
	// compares.
	nodes [2]*yaml.Node
	// noDefaults: the document reads and states no defaults; emptyDefaults:
	// it states one with no member.
	noDefaults, emptyDefaults bool
	// defaults is the document's defaults as written, nil for no key.
	defaults *yaml.Node
}

func readReposEngines(data []byte) reposEngines {
	var out reposEngines
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		out.bad = err.Error()
		return out
	}
	if len(doc.Content) != 1 {
		return out
	}
	defaults := mappingChildNode(doc.Content[0], "defaults")
	// A hand-written `defaults:` with no value is both.
	out.defaults = defaults
	out.noDefaults = defaults == nil || defaults.Tag == "!!null"
	out.emptyDefaults = defaults != nil && len(defaults.Content) == 0
	for i, b := range []struct {
		key  string
		into any
		has  *bool
	}{{"engines", &out.engines, &out.hasEngines}, {"engine", &out.pick, &out.hasPick}} {
		block := mappingChildNode(defaults, b.key)
		if block == nil {
			continue
		}
		out.found, *b.has, out.nodes[i] = true, true, block
		if err := yamledit.SafeDecode(func() error { return block.Decode(b.into) }); err != nil {
			out.bad = "defaults." + b.key + ": " + err.Error()
			// A type error's first line names no error: its own lines do.
			if te := new(yaml.TypeError); errors.As(err, &te) {
				out.bad = "defaults." + b.key + ": " + strings.Join(te.Errors, "; ")
			}
		}
	}
	return out
}

// enginesMovePlan is one read of where the two keys are.
type enginesMovePlan struct {
	path string
	// src is the document that holds the keys: the local repos file, or the
	// published layer when this machine has no file of its own (F22).
	src []byte
	// was is the local repos file as read, nil for none: the cut is written
	// only over these bytes.
	was    []byte
	seeded bool
	// record is the layer generation the local config takes with the move: the
	// one src is written from, where the config records none. Without it the
	// layer stage refuses a file that differs from the published one.
	// It is saved only after the file it describes is written.
	record string
	found  reposEngines
	// stale is the line for a file whose engines cannot be cut here: the
	// published layer changed them since the generation this file was written
	// from, and so did the file, so the cut would conflict in the layer
	// stage's merge; or that generation does not read.
	stale string
	// backup is the copy of the file made before this run first wrote it.
	backup string
	// own: the published layer holds no engines, and the engines moved are
	// this file's: the file is replaced by that layer, or both blocks are cut
	// whole, so what is not moved is left in the backup.
	own bool
	// drops: the layer's merge drops this file's engines, which the base held
	// and the published layer removed. One added here it keeps.
	drops bool
	// noDefaults: the published layer states no defaults.
	noDefaults bool
	// nullDefaults is the published layer's defaults where it is written with
	// no value: the layer's merge tells that from no key.
	nullDefaults *yaml.Node
	// baseDefaults: the published layer states no defaults and this file's are
	// still the ones it was written from, so uncut they give way to the removal.
	baseDefaults bool
}

type enginesMoveStage struct{ e *initEngine }

func newEnginesMoveStage(e *initEngine) *enginesMoveStage { return &enginesMoveStage{e: e} }

func (enginesMoveStage) Name() string     { return initflow.EnginesMove }
func (enginesMoveStage) SelfConfirming()  {}
func (enginesMoveStage) LocalUnderAgent() {}

func (enginesMoveStage) Left() initflow.Left {
	return promptLeft(initflow.EnginesMove, "run the command below: it asks you nothing and moves the engines into your own config file", "update")
}

// plan is read at every call and never kept: the repos-move stage renames the
// file and the lift stage writes it, both between the preview and this apply.
func (s *enginesMoveStage) plan(ctx context.Context) *enginesMovePlan {
	lc := s.e.lc
	if lc == nil || s.e.path == "" {
		return nil
	}
	if _, err := os.Stat(s.e.path); err != nil {
		return nil
	}
	path, err := localcfg.ReposFile(os.Getenv, lc.Name)
	if err != nil {
		return nil
	}
	p := &enginesMovePlan{path: path}
	local, lerr := readReposFile(path)
	if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
		p.found.bad = oneLineCLI(lerr.Error())
		return p
	}
	var (
		pub       []byte
		gen       int64
		pubExists bool
	)
	if projectLayerBucketNote(lc) == "" {
		if data, g, ok, err := pinnedLayerRead(withConfigPin(ctx, s.e.r.pin), lc, recordReadURL(lc)); err == nil && ok {
			pub, gen, pubExists = currentRepos(data), g, true
		}
	}
	recorded, rerr := strconv.ParseInt(lc.LayerGeneration, 10, 64)
	hasRecord := lc.LayerGeneration != "" && rerr == nil
	if lerr != nil || (pubExists && isLayerShell(lc, local) && !layerShellFromPublished(lc, local, pubExists, gen)) {
		if !pubExists {
			return nil
		}
		p.src, p.was, p.seeded, p.record = pub, local, true, strconv.FormatInt(gen, 10)
		p.found = readReposEngines(pub)
		return s.vetted(p)
	}
	p.src, p.was, p.found = local, local, readReposEngines(local)
	if !p.found.found || !pubExists {
		return s.vetted(p)
	}
	theirs := readReposEngines(pub)
	p.noDefaults = theirs.noDefaults
	if theirs.noDefaults {
		p.nullDefaults = theirs.defaults
	}
	switch {
	case bytes.Equal(local, pub):
		// The file is the published layer, whatever generation it records.
		p.record = strconv.FormatInt(gen, 10)
	case hasRecord && recorded != gen && gen != 0:
		switch base := s.layerAt(ctx, recorded); {
		case base == nil:
			switch {
			case !theirs.found:
			case unrecordedLayerDiffers(lc, local, pub) == nil:
				// Same settings: the move goes on over the published generation,
				// and the layer stage publishes the cut file where it differs (#7224).
				p.record = strconv.FormatInt(gen, 10)
			default:
				p.stale = enginesMoveNoBase
			}
		case bytes.Equal(base, local):
			// A file still at the layer it was written from has nothing of
			// its own: the layer stage takes the published one whole, so the
			// file is written from it (F22) and its engines are the ones to
			// move. Where it holds none any more, this file's still move, and
			// nothing is cut from a layer a teammate may have emptied.
			p.src, p.seeded, p.record = pub, true, strconv.FormatInt(gen, 10)
			if p.own, p.drops = !theirs.found, !theirs.found; !p.own {
				p.found = theirs
			}
		case !theirs.found:
			// The published layer holds no engines. Where the keys the cut
			// takes are the whole difference between the base and it, the cut
			// really has the published layer's shape and may record its
			// generation: the layer stage reads the shell a cut to the anchors
			// leaves as this machine's own by it, and not as the file to seed
			// the published layer back over (#7146). Any other difference —
			// something a teammate published this machine never saw — keeps the
			// record, and with it the merge D4091 publishes through.
			p.own, p.drops = true, readReposEngines(base).hasEngines
			p.baseDefaults = theirs.noDefaults && configmerge.NodeEqual(readReposEngines(base).defaults, p.found.defaults)
			if enginesMoveCutIsTheLayer(base, pub, p.noDefaults, p.baseDefaults) {
				p.record = strconv.FormatInt(gen, 10)
			}
		default:
			// The layer stage's merge conflicts only where the published
			// side changed the engines since the base, as that merge reads a
			// change: a reordered block is one.
			was := readReposEngines(base)
			if !configmerge.NodeEqual(theirs.nodes[0], was.nodes[0]) || !configmerge.NodeEqual(theirs.nodes[1], was.nodes[1]) {
				p.stale = enginesMoveStale
			}
		}
	}
	return s.vetted(p)
}

// enginesMoveCutIsTheLayer reports whether the keys this move's cut takes are
// the whole difference between the layer a file records (base) and the one
// published now (pub): nothing else of a teammate's is in either, so recording
// the published generation loses none of their changes, the merge the layer
// stage would run having nothing of theirs to keep. The defaults the cut takes
// with the engines are taken here as Apply takes them, and the two documents
// are compared by what they hold: the cut and the published object are two
// writers' renderings.
func enginesMoveCutIsTheLayer(base, pub []byte, noDefaults, baseDefaults bool) bool {
	cut, _, err := config.CutLayerKeys(base, reposEnginesKey, reposEngineKey)
	if err != nil {
		return false
	}
	if noDefaults && (baseDefaults || readReposEngines(cut).emptyDefaults) {
		if cut, _, err = config.CutLayerKeys(cut, []string{"defaults"}); err != nil {
			return false
		}
	}
	var cutDoc, pubDoc yaml.Node
	if yaml.Unmarshal(cut, &cutDoc) != nil || yaml.Unmarshal(pub, &pubDoc) != nil {
		return false
	}
	return len(cutDoc.Content) == 1 && len(pubDoc.Content) == 1 && configmerge.NodeEqual(cutDoc.Content[0], pubDoc.Content[0])
}

// vetted marks a plan whose document the layer refuses: the stage edits only
// what the layer stage would publish, and that stage's own refusal follows as
// it always did. The retired keys are update's own to take out.
func (s *enginesMoveStage) vetted(p *enginesMovePlan) *enginesMovePlan {
	if !p.found.found || p.found.bad != "" {
		return p
	}
	if _, ps := projectLayerProblems(p.src, s.e.lc); len(ps) > 0 {
		if _, retired := onlyRetiredPaths(ps); !retired {
			p.found.bad = layerProblemsText(ps)
		}
	}
	return p
}

// layerAt is the published layer at generation gen, nil when it does not read.
func (s *enginesMoveStage) layerAt(ctx context.Context, gen int64) []byte {
	b, err := openRecordBucket(ctx, recordReadURL(s.e.lc))
	if err != nil {
		return nil
	}
	defer b.Close()
	rctx, cancel := context.WithTimeout(ctx, layerBucketTimeout)
	defer cancel()
	data, err := readBaseGeneration(rctx, b, config.ReposKey, gen)
	if err != nil {
		return nil
	}
	return data
}

// todo is what the stage says it will do: nothing in a coding agent's session
// (D5100), and nothing for a file it will leave.
func (s *enginesMoveStage) todo(p *enginesMovePlan, detail string) string {
	switch {
	case agentMarker(os.Getenv, s.e.r.stdinTerminal()) != "":
		return enginesMoveOwner
	case p.found.bad != "":
		// Short: the step list adds its own words after a detail.
		r := []rune(pluginwire.Printable("the repos file's engines stay there: " + oneLineCLI(p.found.bad)))
		return string(r[:min(len(r), 90)])
	case p.stale != "":
		return "the repos file's engines are not moved in this run"
	}
	return detail
}

func (p *enginesMovePlan) idle() bool {
	return p == nil || (!p.found.found && p.found.bad == "")
}

func (s *enginesMoveStage) Check(ctx context.Context) (initflow.Status, error) {
	p := s.plan(ctx)
	if p.idle() {
		return initflow.Status{State: initflow.Done, Detail: enginesMoveNone}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: s.todo(p, "the repos file holds engines: this run moves them into the local config")}, nil
}

func (s *enginesMoveStage) Plan(ctx context.Context, _ initflow.Env) (initflow.Plan, error) {
	p := s.plan(ctx)
	if p.idle() {
		return initflow.Plan{NothingToDo: true, Detail: enginesMoveNone}, nil
	}
	return initflow.Plan{Detail: s.todo(p, "move defaults.engines and defaults.engine from the repos file into the local config")}, nil
}

func (enginesMoveStage) Verify(context.Context) error { return nil }

// Apply never fails the run: whatever it cannot move stays in the repos file,
// where the next update finds it, and the line says the real cause.
func (s *enginesMoveStage) Apply(ctx context.Context, _ initflow.Env) (initflow.Outcome, error) {
	r := s.e.r
	p := s.plan(ctx)
	if p.idle() {
		return initflow.Outcome{Detail: enginesMoveNone}, nil
	}
	left := func(line string) (initflow.Outcome, error) {
		line = enginesLine(line)
		r.warn(line)
		return initflow.Outcome{Warned: true, Detail: line}, nil
	}
	switch {
	case agentMarker(os.Getenv, r.stdinTerminal()) != "":
		r.noteShown(enginesMoveAgent)
		return initflow.Outcome{Detail: enginesMoveAgent}, nil
	case p.found.bad != "":
		return left(enginesNotMoved + oneLineCLI(p.found.bad))
	case p.stale != "":
		return left(p.stale)
	}
	old, err := localcfg.ReadConfigFile(s.e.path)
	if err != nil {
		return left(enginesNotMoved + oneLineCLI(err.Error()))
	}
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return left(enginesNotMoved + oneLineCLI(err.Error()))
	}
	pub, note, invalid := s.publishedProject(ctx)
	if note != "" {
		r.warn(enginesLine(note))
	}
	unrouted, unread := s.unrouted(ctx)
	if unread != "" {
		line := enginesLine("the engines stay in the repos file: reading the policy node: " + unread)
		r.warn(line)
		return initflow.Outcome{Warned: true, Detail: line}, nil
	}
	mv := mergeReposEngines(cur, pub, p.found, unrouted)
	next := *cur
	next.Engines, next.Engine = mv.engines, mv.pick
	if p.record != "" {
		next.LayerGeneration = p.record
	}
	data, err := next.Marshal()
	if err == nil {
		_, err = localcfg.Parse(data)
	}
	if err != nil {
		return left(enginesNotMoved + oneLineCLI(err.Error()))
	}
	// Where the published layer replaces this file, what is not moved is not
	// in it afterwards.
	named := func(line string) string {
		switch {
		case !p.own:
		case p.backup != "":
			// The longer fix was fitted under the cap with its own head.
			if l, ok := mv.backedUp[line]; ok {
				return l
			}
			line = strings.Replace(line, "stays in the repos file", "is only in the backup", 1)
		default:
			line = strings.Replace(line, "stays in the repos file", "is not moved", 1)
		}
		return enginesLine(line)
	}
	// Engines the layer's merge drops are in this file no longer either way,
	// with no line. They are cut here, where the backup is named.
	if len(mv.cut) == 0 && !p.drops {
		// No merge is tried here, so nothing else of this stage names it.
		if invalid != "" {
			why, fix, found := strings.Cut(invalid, "; ")
			if found {
				fix = "; " + fix
			}
			r.warn(enginesLine("the published project config"+why, fix))
		}
		for _, line := range mv.named {
			r.warn(named(line))
		}
		return initflow.Outcome{Warned: true, Detail: "left the engines in the repos file"}, nil
	}
	if note == "" {
		why, fix, untried, merged := s.mergeRefusal(ctx, &next)
		if merged != nil {
			// Over a base this machine left alone, that merge takes a teammate's
			// value: one it does not leave was not kept.
			after := *cur
			after.Engines, after.Engine = merged.Engines, merged.Engine
			left := mergeReposEngines(&after, pub, p.found, unrouted).kept
			mv.named = slices.DeleteFunc(mv.named, func(l string) bool { return slices.Contains(mv.kept, l) && !slices.Contains(left, l) })
		}
		if untried != "" {
			r.warn(enginesLine("the project config's merge was not tried, so the engines moved without it: " + untried))
		}
		if why != "" {
			head := "the engines wait in the repos file: " + why
			line := enginesLine(head, fix)
			if why == enginesMergeInvalid || fix != "" && len([]rune(head+fix)) > enginesLineMax {
				// The cap would cut the cause to keep the fix: the fix has its own line.
				line = enginesLine(head)
				defer r.warn(enginesLine(strings.TrimLeft(fix, ";: ")))
			}
			r.warn(line)
			return initflow.Outcome{Warned: true, Detail: line}, nil
		}
	}
	if p.own {
		// A block cut in part conflicts in the layer's merge with a published
		// side that holds none of it.
		mv.cut = [][]string{reposEnginesKey, reposEngineKey}
	}
	cut, rendered, cutErr := config.CutLayerKeys(p.src, mv.cut...)
	if cutErr == nil && p.noDefaults && (p.baseDefaults || readReposEngines(cut).emptyDefaults) {
		// An empty defaults against a layer a teammate's last engines rm left
		// with none is a conflict in the layer's merge; none is what they wrote.
		var again bool
		cut, again, cutErr = config.CutLayerKeys(cut, []string{"defaults"})
		rendered = rendered || again
		if cutErr == nil {
			cut = withNullDefaults(cut, p.nullDefaults)
		}
	}
	if p.seeded {
		// The file first, whole: a run that stops after this holds the
		// published layer under an older record, which the next one reads as
		// the same layer. Recorded first, an unwritten file would be published
		// over the layer it was never merged with.
		if line := s.writeReposFile(p, p.src); line != "" {
			// The layer stage planned from the file as the preview read it.
			if s.e.layer != nil {
				s.e.layer.forget()
			}
			r.warn(line)
			return initflow.Outcome{Warned: true, Detail: line}, nil
		}
	}
	// Said with the write: a run that stops before the config is saved leaves
	// these engines in the backup alone, and the next one finds none to name.
	backupSaid := p.seeded && p.own && p.backup != ""
	if backupSaid {
		r.noteShown(enginesLine("the repos file as it was is in " + filepath.Base(p.backup)))
	}
	if !reflect.DeepEqual(cur.Engines, next.Engines) || !reflect.DeepEqual(cur.Engine, next.Engine) || cur.LayerGeneration != next.LayerGeneration {
		if err := userSave(r.stageDetail(), s.e.path, old, &next); err != nil {
			return left(enginesNotMoved + oneLineCLI(err.Error()))
		}
	}
	s.e.lc.Engines, s.e.lc.Engine = next.Engines, next.Engine
	s.e.lc.ProjectConfigGeneration = next.ProjectConfigGeneration
	if p.record != "" {
		s.e.lc.LayerGeneration = p.record
	}
	s.e.reloadOld()
	switch {
	case cutErr != nil:
		r.warn(enginesLine("the repos file keeps a copy of the moved engines: " + oneLineCLI(cutErr.Error())))
	case yamledit.Changed(p.was, cut):
		if line := s.writeReposFile(p, cut); line != "" {
			r.warn(line)
		}
	}
	switch {
	case p.backup == "":
	case rendered && cutErr == nil:
		r.warn(enginesLine("the repos file was written again from its parsed form", "; the file as it was is in "+filepath.Base(p.backup)))
	case !backupSaid:
		r.noteShown(enginesLine("the repos file as it was is in " + filepath.Base(p.backup)))
	}
	// Both stages planned in the preview pass, from the files as they were.
	s.e.policy.forget()
	if s.e.layer != nil {
		s.e.layer.forget()
	}
	for _, line := range mv.moved {
		r.noteShown(enginesLine(line))
	}
	for _, line := range mv.named {
		r.warn(named(line))
	}
	if len(mv.picks) > 0 {
		r.noteShown(enginesPicksLine(mv.picks))
	}
	n := len(mv.moved)
	if n == 0 && p.own && p.backup != "" {
		return initflow.Outcome{Changed: true, Warned: true, Detail: "left the engines no route serves in the repos file's backup", Summary: "backed up the unrouted engines"}, nil
	}
	return initflow.Outcome{Changed: true, Warned: len(mv.named) > 0, Detail: fmt.Sprintf("moved %d engine %s into the local config", n, plural(n, "entry", "entries")),
		Summary: fmt.Sprintf("moved %d engine %s", n, plural(n, "entry", "entries"))}, nil
}

// withNullDefaults is doc, which states no defaults, with the key written as
// null writes it; doc itself when null is nil.
// shortcut: the key is added as a last line, so a document that does not read
// back as itself plus the key (a flow-style root) is returned as it is and
// conflicts as before; render it if such a layer turns up.
func withNullDefaults(doc []byte, null *yaml.Node) []byte {
	if null == nil {
		return doc
	}
	out := slices.Clone(doc)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	out = append(out, strings.TrimSpace("defaults: "+null.Value)+"\n"...)
	var was, now yaml.Node
	if yaml.Unmarshal(doc, &was) != nil || yaml.Unmarshal(out, &now) != nil || len(was.Content) != 1 || len(now.Content) != 1 {
		return doc
	}
	want := was.Content[0]
	want.Content = append(want.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "defaults"}, null)
	if !configmerge.NodeEqual(now.Content[0], want) {
		return doc
	}
	return out
}

func enginesPicksLine(picks []string) string {
	return enginesLine(strings.Join(picks, ", "), ": once on the policy node, a repository's next run starts on its engine")
}

// enginesModelShownRE is the characters a model a line prints may hold: the
// ones real model IDs carry, and none a shell reads (D5171).
var enginesModelShownRE = regexp.MustCompile(`^[A-Za-z0-9._:/@\[\]+-]+$`)

// enginesLineMax leaves a line room for the word it is printed behind, so the
// whole of it stays within 140 characters.
const enginesLineMax = 140 - len("fugaro update: ")

// enginesLine is a line of this stage as a person reads it: the names in it
// come from a file, and the cap cuts head, never the fix that ends the line.
// Every fix of this stage fits at the longest legal names.
func enginesLine(head string, fix ...string) string {
	h, f := []rune(pluginwire.Printable(head)), []rune(pluginwire.Printable(strings.Join(fix, "")))
	if len(f) > enginesLineMax-3 {
		h, f = append(h, f...), nil
	}
	if room := enginesLineMax - len(f); len(h) > room {
		h = append(h[:room-3], []rune("...")...)
	}
	return string(h) + string(f)
}

// writeReposFile writes next as the repos file and returns the line to say
// when it did not. The file is not locked, so one edited since the stage read
// it is left; the file as this run found it is backed up before its first
// write. A cut left unwritten loses nothing: the keys are in both files, and
// the next update, which finds them equal, cuts them again.
func (s *enginesMoveStage) writeReposFile(p *enginesMovePlan, next []byte) string {
	now, err := readReposFile(p.path)
	if errors.Is(err, fs.ErrNotExist) {
		now, err = nil, nil
	}
	if err != nil || !bytes.Equal(now, p.was) {
		return enginesLine("the repos file changed during the update and was left as it is")
	}
	if bytes.Equal(now, next) {
		return ""
	}
	if err = os.MkdirAll(filepath.Dir(p.path), 0o700); err == nil && now != nil && p.backup == "" {
		p.backup, err = backupFile(p.path, now, time.Now())
	}
	if err == nil {
		err = writeFileAtomic(p.path, next)
	}
	if err != nil {
		return enginesLine("the repos file was not written: " + oneLineCLI(err.Error()))
	}
	p.was = next
	return ""
}

// publishedProject is the bucket's project file, read as the publish reads it
// (D5098): the update's pinned bytes, else the object. nil with no note is a
// project that has published none, or one whose document is invalid, which says
// why: the merge's probe refuses that one itself.
func (s *enginesMoveStage) publishedProject(ctx context.Context) (_ *localcfg.Config, note, invalid string) {
	lc := s.e.lc
	a := s.anchor()
	if lc.RunsBucketName() != a.Bucket || fakeEndpointsOnGS(lc, lc.BucketURL()) {
		return nil, "", ""
	}
	const unread = "the published project config could not be read, so the engines moved without it: "
	var data []byte
	if pin := s.e.r.pin; pin != nil && pin.projectGen != 0 {
		data = pin.project
	} else {
		b, err := sharedBucketOpener(ctx, lc.BucketURL())
		if err != nil {
			return nil, unread + oneLineCLI(err.Error()), ""
		}
		defer b.Close()
		data, _, err = b.ReadMaxStrict(ctx, infra.ProjectConfigObject, projectConfigMaxBytes)
		if errors.Is(err, blobx.ErrNotExist) {
			return nil, "", ""
		}
		if err != nil {
			return nil, unread + oneLineCLI(err.Error()), ""
		}
	}
	pub, err := parseProjectDoc(data, a)
	if err != nil {
		// It read, so this is not D5098's failed read: the publish refuses
		// it too, and the probe makes the engines wait with that cause.
		return nil, "", publishedProjectWhy(err)
	}
	return pub, "", ""
}

func (s *enginesMoveStage) anchor() SharedAnchor {
	lc := s.e.lc
	return SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: "fugaro-runs-" + lc.GCPProject, ImageSource: lc.ImageSource}
}

// mergeRefusal is why the project file's publish would refuse this machine's
// config once it holds the moved engines, "" when it would not: the publish's
// own merge, run dry before either file is written. A conflict or an invalid
// merged document there would stop this update and every later one with the
// repos file already cut. Left alone, this run's publish takes the published
// side and moves the base, so the next update's move meets no conflict and
// the line hands over no command. Any other refusal ends in the publish's own
// fix, which is kept. untried is why the merge could not be run at all, which
// is no refusal. merged is the document that merge leaves, nil when it left
// none or it does not read.
func (s *enginesMoveStage) mergeRefusal(ctx context.Context, next *localcfg.Config) (why, fix, untried string, merged *localcfg.Config) {
	probe := *s.e.lc
	dry := func() (projectPublishResult, error) {
		return publishProjectConfig(withConfigPin(ctx, s.e.r.pin), &probe, projectPublishOptions{
			DryRun: true, Out: io.Discard, Resolve: s.e.r.o.layerMerge, ConvergeRead: s.e.r.convergeRead, RosterUnread: s.e.r.rosterUnread})
	}
	// A lost base is judged without the moved engines: where the settings are
	// otherwise equal, next records the published generation, or the engines
	// read as a difference here and at this run's publish (#7224).
	if was, err := dry(); err == nil && was.LostBase != 0 {
		next.ProjectConfigGeneration = strconv.FormatInt(was.LostBase, 10)
		probe.ProjectConfigGeneration = next.ProjectConfigGeneration
	}
	probe.Engines, probe.Engine = next.Engines, next.Engine
	res, err := dry()
	if err == nil && res.Refused != nil {
		// Whole: the command that repairs it ends the line.
		why = strings.TrimPrefix(res.Refused.Error(), "nothing was published: ")
		if i := strings.LastIndex(why, "; "); i > 0 {
			why, fix = why[:i], why[i:]
		}
		return why, fix, "", nil
	}
	switch {
	case err != nil:
		why, refused := strings.CutPrefix(oneLineCLI(err.Error()), "nothing was published: ")
		if !refused {
			// Every refusal of the publish starts that way. Anything else is
			// the bucket not answering, D5098's failed read: the move goes on
			// only where the file this update read from the bucket is the one
			// this machine recorded, so the merge had nothing to conflict with
			// at the plan. Over any other, a conflict moved past stops this
			// update's publish and the plan of every later one.
			if pin := s.e.r.pin; pin != nil && pin.projectGen != 0 && !pin.projectPulled && strconv.FormatInt(pin.projectGen, 10) == s.e.lc.ProjectConfigGeneration {
				return "", "", why, nil
			}
			return why, "", "", nil
		}
		if rest, ok := strings.CutPrefix(why, "the merged project config is invalid: "); ok {
			return enginesMergeInvalid, strings.Trim(strings.TrimPrefix(rest, "the project config is not valid: "), `"`), "", nil
		}
		// A rollback would undo the newer document: the fix is the upgrade.
		if i := strings.Index(why, ": brew upgrade"); i > 0 && strings.Contains(why, errProjectNewer.Error()) {
			return why[:i], ": brew upgrade dimipaun/tap/fugaro", "", nil
		}
		if i := strings.LastIndex(why, "; "); i > 0 {
			why, fix = why[:i], why[i:]
		}
		return why, fix, "", nil
	case res.Pending && res.Merged == nil:
		return "the published project config changed the same keys", "", "", nil
	case res.Merged != nil:
		merged, _ = parseProjectDoc(res.Merged, s.anchor())
	}
	return "", "", "", merged
}

// unrouted says whether the table the node will hold matches no entry for a
// model (D5102): the one the policy stage publishes, or the node's own where
// that stage publishes none or this machine's file is behind the node, whose
// table then stands. unread is why no table could be asked: an engine moved
// on a guess would stop every later update at the publish. With no table
// nothing is routed and every model is served as it was,
// EngineRoutingProblems' own gate.
func (s *enginesMoveStage) unrouted(ctx context.Context) (ask func(model string) bool, unread string) {
	var table *projectpolicy.ModelRouting
	// An installation with no database, or one that is not this project's,
	// has no node: this run publishes no engine.
	if s.e.policy != nil && !policyNodeUnreachable(s.e.lc) {
		var notOurs *policyMigrationNotOurs
		switch m, published, err := s.e.policy.plan(ctx); {
		case errors.As(err, &notOurs):
		case err != nil:
			return nil, oneLineCLI(err.Error())
		case m == nil && published:
			node, err := s.publishedNode(ctx)
			if err != nil {
				return nil, oneLineCLI(err.Error())
			}
			table = node.ModelRouting
		case m != nil && m.node != nil && (m.waits || m.recorded != "" && m.recorded != m.etag):
			table = m.node.ModelRouting
		case m != nil:
			// An engine moved into the file states its model, which no kept
			// route answers for (keptRoutes).
			var bare *projectpolicy.Policy
			if m.node != nil {
				bare = &projectpolicy.Policy{ModelRouting: m.node.ModelRouting, CraftPools: m.node.CraftPools}
			}
			table = modelRoutingForPublish(s.e.r.routingForPublish(s.e.lc), bare, nil, nil)
		default:
			table = modelRoutingForPublish(s.e.r.routingForPublish(s.e.lc), nil, nil, nil)
		}
	}
	return func(model string) bool {
		// One engine of one craft at a time: the check names a model once, at
		// the first engine that runs it (F27).
		one := &projectpolicy.Policy{ModelRouting: table, Engines: config.Engines{
			"e": {Crafts: map[string]config.Craft{config.CraftNames[0]: {Model: model}}},
		}}
		return len(one.EngineRoutingProblems()) > 0
	}, ""
}

// publishedNode is the policy node as published, carried forward: this stage
// runs before the one that migrates it.
func (s *enginesMoveStage) publishedNode(ctx context.Context) (*projectpolicy.Policy, error) {
	lc, db, err := budgetDBFor(ctx, s.e.lc)
	if err != nil {
		return nil, err
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil, err
	}
	if !found {
		return &projectpolicy.Policy{}, nil
	}
	p, _, err := projectpolicy.DecodeCarriedForward(raw)
	if err != nil || p == nil {
		return nil, cmp.Or(err, errors.New("the policy node is empty"))
	}
	return p, nil
}

// enginesMerge is the local config's engines after the move and what to say.
type enginesMerge struct {
	engines config.Engines
	pick    config.LayerEngine
	// cut is the repos file's keys that moved; what stays is not in it.
	cut [][]string
	// moved is one line per engine and per pick that left the repos file,
	// named one per value that lost, stayed or was dropped, and picks the pick
	// members the node now carries (D5096).
	moved, named, picks []string
	// backedUp is an unrouted engine's line in named, as it reads where the
	// engine is left in the repos file's backup alone.
	backedUp map[string]string
	// kept is the lines in named that say this machine's value was kept.
	kept []string
}

// mergeReposEngines merges the repos file's engines into the local config's by
// D5098, member by member: the local file's value wins, else the published
// project file's, which is then written locally so the policy stage's merge
// meets equal values, else the repos file's. pub is nil when no project file
// is published. An engine either file's engines_removed names is not moved
// and is cut all the same (D5156): a stale repos file is how one comes back.
// What names it is dropped, and nothing else is.
func mergeReposEngines(local, pub *localcfg.Config, repos reposEngines, unrouted func(string) bool) *enginesMerge {
	if pub == nil {
		pub = &localcfg.Config{}
	}
	out := &enginesMerge{engines: maps.Clone(local.Engines), pick: local.Engine, backedUp: map[string]string{}}
	if out.engines == nil {
		out.engines = config.Engines{}
	}
	out.pick.Repos = maps.Clone(local.Engine.Repos)
	lost := func(key, kept, from, dropped string) {
		if dropped != "" && dropped != kept {
			out.named = append(out.named, fmt.Sprintf("%s: kept %s from %s, not the repos file's %s", key, kept, from, dropped))
			if from == enginesFromLocal {
				out.kept = append(out.kept, out.named[len(out.named)-1])
			}
		}
	}
	// pick3 is D5098 for one string member.
	pick3 := func(key, l, p, r string) string {
		switch {
		case l != "":
			lost(key, l, enginesFromLocal, r)
			return l
		case p != "":
			lost(key, p, enginesFromPublished, r)
			return p
		}
		return r
	}

	// An engine stays when a model the repos file would give it has no routing
	// entry, and so does every engine that extends one that stays (D5102).
	stay := map[string]bool{}
	names := slices.Sorted(maps.Keys(repos.engines))
	extends := func(name string) string {
		return cmp.Or(local.Engines[name].Extends, pub.Engines[name].Extends, repos.engines[name].Extends)
	}
	// The value is tested, not the key: `deep: false` removes nothing. An engine
	// a file states is not removed by a list (D5164); this file's own list still
	// holds against the bucket's statement, a removal not yet published.
	removed := func(name string) bool {
		_, stated := local.Engines[name]
		_, theirs := pub.Engines[name]
		return !stated && (local.EnginesRemoved[name] || pub.EnginesRemoved[name] && !theirs)
	}
	// An engine that extends a removed one moves flattened (owner, 2026-12-26):
	// it takes what extends carried, the parent's model, with its list, and
	// effort craft by craft under its own (engine.Lineup), so it runs the models
	// it ran and names no engine that is gone. flat is the parent each such
	// engine had.
	flat := map[string]string{}
	repos.engines = maps.Clone(repos.engines)
	for _, name := range names {
		base := extends(name)
		if removed(name) || !removed(base) {
			continue
		}
		e := repos.engines[name]
		crafts := map[string]config.Craft{}
		for cn, c := range repos.engines[base].Crafts {
			crafts[cn] = config.Craft{Model: c.Model, Models: c.Models, Effort: c.Effort}
		}
		for cn, c := range e.Crafts {
			if c.Model == "" {
				c.Model, c.Models = crafts[cn].Model, crafts[cn].Models
			}
			c.Effort = cmp.Or(c.Effort, crafts[cn].Effort)
			crafts[cn] = c
		}
		e.Extends, e.Crafts = "", nil
		if len(crafts) > 0 {
			e.Crafts = crafts
		}
		repos.engines[name], flat[name] = e, base
	}
	for _, name := range names {
		if removed(name) {
			continue
		}
		for _, craft := range slices.Sorted(maps.Keys(repos.engines[name].Crafts)) {
			model := repos.engines[name].Crafts[craft].Model
			if model == "" || local.Engines[name].Crafts[craft].Model != "" || pub.Engines[name].Crafts[craft].Model != "" {
				continue
			}
			if unrouted(model) {
				stay[name] = true
				// Neither was validated, and the line ends in an instruction.
				engine, arg, shown := "an engine", "NAME", "its model"
				if config.EngineNameRE.MatchString(name) {
					engine, arg = "engine "+name, name
				}
				if config.ModelIDProblem(model) == "" && enginesModelShownRE.MatchString(model) {
					shown = model
				}
				why := ": no routing entry matches " + shown
				line := enginesLine(engine+" stays in the repos file"+why, "; add one with fugaro routing")
				out.named = append(out.named, line)
				out.backedUp[line] = enginesLine(engine+" is only in the backup"+why, "; add one, then fugaro engines set "+arg)
				break
			}
		}
	}
	for again := true; again; {
		again = false
		for _, name := range names {
			if base := extends(name); !stay[name] && stay[base] {
				stay[name], again = true, true
				out.named = append(out.named, fmt.Sprintf("engine %s stays in the repos file: it extends %s, which is not moved", name, base))
			}
		}
	}
	// A removed parent stays in the repos file while a child waits there: cut,
	// the child could never take its crafts. It is named when it is cut.
	keep := map[string]bool{}
	for _, name := range names {
		switch base, child := flat[name], "engine "+safetext.Field(name); {
		case removed(name), base == "":
		case stay[name]:
			keep[base] = true
		case slices.Contains(names, base):
			out.named = append(out.named, fmt.Sprintf("%s holds the crafts of %s, which was removed", child, safetext.Field(base)))
		default:
			out.named = append(out.named, fmt.Sprintf("%s no longer extends %s, which was removed", child, safetext.Field(base)))
		}
	}
	for _, name := range names {
		if !removed(name) || keep[name] {
			continue
		}
		// The name was not validated, and the line ends in a command.
		engine, arg := "a removed engine", "NAME"
		if config.EngineNameRE.MatchString(name) {
			engine, arg = "removed engine "+safetext.Field(name), safetext.Field(name)
		}
		out.named = append(out.named, enginesLine(engine+" is not moved", ": fugaro engines set "+arg))
	}

	for _, name := range names {
		if stay[name] || removed(name) {
			continue
		}
		l, inLocal := local.Engines[name]
		p, inPub := pub.Engines[name]
		r := repos.engines[name]
		at := "engines." + name
		e := config.Engine{
			Description: pick3(at+".description", l.Description, p.Description, r.Description),
			Extends:     pick3(at+".extends", l.Extends, p.Extends, r.Extends),
			Strength:    l.Strength,
		}
		if e.Strength == nil {
			e.Strength = cmp.Or(p.Strength, r.Strength)
		}
		if r.Strength != nil && *e.Strength != *r.Strength {
			from := enginesFromLocal
			if l.Strength == nil {
				from = enginesFromPublished
			}
			lost(at+".strength", strconv.Itoa(*e.Strength), from, strconv.Itoa(*r.Strength))
		}
		crafts := map[string]config.Craft{}
		for _, cn := range slices.Sorted(maps.Keys(mergedKeys(l.Crafts, p.Crafts, r.Crafts))) {
			c, stated := l.Crafts[cn]
			if !stated {
				c = p.Crafts[cn]
			}
			rc := r.Crafts[cn]
			cat := at + ".crafts." + cn
			own := c.Model
			c.Model = pick3(cat+".model", l.Crafts[cn].Model, p.Crafts[cn].Model, rc.Model)
			if l.Crafts[cn].Model == "" {
				c.Models = p.Crafts[cn].Models
			}
			// None of the three was validated: only known values make a
			// command a person is told to run.
			knownCraft := slices.Contains(config.CraftNames, cn)
			switch known := config.EngineNameRE.MatchString(name) && knownCraft && config.ValidEffort(rc.Effort); {
			case rc.Effort == "":
			case known:
				out.named = append(out.named, enginesLine(cat+".effort in the repos file is not moved", fmt.Sprintf(": run fugaro engines set %s --effort %s=%s", name, cn, rc.Effort)))
			default:
				out.named = append(out.named, enginesLine(cat+".effort in the repos file is not moved"))
			}
			if rc.Models != "" {
				out.named = append(out.named, enginesLine(cat+".models in the repos file is not moved", ": set it in the local config"))
			}
			if rc.Access != "" {
				access := "a craft's access"
				if config.EngineNameRE.MatchString(name) && knownCraft {
					access = cat + ".access"
				}
				out.named = append(out.named, enginesLine(access+" in the repos file is not moved", ": route its model with fugaro routing set"))
			}
			switch {
			case rc.MaxOutputTokens == 0:
			case knownCraft:
				out.named = append(out.named, enginesLine(cat+".max_output_tokens in the repos file is not moved", ": set crafts."+cn+".max_output_tokens in the local config"))
			default:
				out.named = append(out.named, enginesLine(cat+".max_output_tokens in the repos file is not moved"))
			}
			// The loader refuses this pair (D5101), and a run drops the effort.
			if provider, _, ok := config.ProviderFor(local.Providers, c.Model); ok && c.Effort != "" && own == "" {
				out.named = append(out.named, enginesLine(cat+".effort ("+c.Effort+") is dropped", ": provider "+provider+" serves "+c.Model+" with no thinking"))
				c.Effort = ""
			}
			if c != (config.Craft{}) {
				crafts[cn] = c
			}
		}
		if len(crafts) > 0 {
			e.Crafts = crafts
		}
		// An empty engine would load here, but the database prunes an empty
		// object, and the node's pick would then name no engine.
		if flat[name] != "" && reflect.DeepEqual(e, config.Engine{}) {
			e.Description = "extended " + flat[name]
		}
		if inLocal || inPub || !reflect.DeepEqual(e, config.Engine{}) {
			out.engines[name] = e
		}
		out.moved = append(out.moved, fmt.Sprintf("engine %s moved from the repos file into the local config", name))
	}
	switch {
	case !repos.hasEngines:
	case len(stay) == 0:
		out.cut = append(out.cut, reposEnginesKey)
	default:
		for _, name := range names {
			if !stay[name] && !keep[name] {
				out.cut = append(out.cut, append(slices.Clone(reposEnginesKey), name))
			}
		}
	}
	if len(out.engines) == 0 {
		out.engines = local.Engines
	}

	// The pick, the same way; a member that names an engine that stays, stays.
	kept := false
	var pickCut [][]string
	movePick := func(key []string, shown, value string) {
		pickCut = append(pickCut, append(slices.Clone(reposEngineKey), key...))
		out.picks = append(out.picks, shown)
		out.moved = append(out.moved, fmt.Sprintf("%s (%s) moved from the repos file into the local config", shown, value))
	}
	stays := func(shown, engine string) {
		kept = true
		out.named = append(out.named, fmt.Sprintf("%s stays in the repos file: it names %s, which is not moved", shown, engine))
	}
	// A member that names an engine that is not moved is cut and not moved.
	dropped := func(shown, engine string) {
		out.named = append(out.named, fmt.Sprintf("%s is not moved: it names %s, which was removed", safetext.Field(shown), safetext.Field(engine)))
	}
	if d := repos.pick.Default; d != "" {
		switch {
		case stay[d]:
			stays("engine.default", d)
		case removed(d):
			dropped("engine.default", d)
			pickCut = append(pickCut, append(slices.Clone(reposEngineKey), "default"))
		default:
			out.pick.Default = pick3("engine.default", local.Engine.Default, pub.Engine.Default, d)
			movePick([]string{"default"}, "engine.default", out.pick.Default)
		}
	}
	reposKept := false
	var reposCut [][]string
	for _, repo := range slices.Sorted(maps.Keys(repos.pick.Repos)) {
		shown := "engine.repos." + repo
		name := repos.pick.Repos[repo]
		if stay[name] {
			stays(shown, name)
			reposKept = true
			continue
		}
		if removed(name) {
			dropped(shown, name)
			reposCut = append(reposCut, append(slices.Clone(reposEngineKey), "repos", repo))
			continue
		}
		if out.pick.Repos == nil {
			out.pick.Repos = config.EngineRepos{}
		}
		out.pick.Repos[repo] = pick3(shown, local.Engine.Repos[repo], pub.Engine.Repos[repo], repos.pick.Repos[repo])
		out.picks = append(out.picks, shown)
		out.moved = append(out.moved, fmt.Sprintf("%s (%s) moved from the repos file into the local config", shown, out.pick.Repos[repo]))
		reposCut = append(reposCut, append(slices.Clone(reposEngineKey), "repos", repo))
	}
	switch {
	case reposKept:
		kept = true
		pickCut = append(pickCut, reposCut...)
	case len(reposCut) > 0:
		pickCut = append(pickCut, append(slices.Clone(reposEngineKey), "repos"))
	}
	if areas := repos.pick.Areas; len(areas) > 0 {
		if i := slices.IndexFunc(areas, func(a config.EngineArea) bool { return stay[a.Engine] }); i >= 0 {
			stays("engine.areas", areas[i].Engine)
		} else if areas = slices.DeleteFunc(slices.Clone(areas), func(a config.EngineArea) bool {
			if removed(a.Engine) {
				dropped(strings.TrimSpace("engine.areas rule "+cmp.Or(a.Name, a.Match)), a.Engine)
			}
			return removed(a.Engine)
		}); len(areas) == 0 {
			pickCut = append(pickCut, append(slices.Clone(reposEngineKey), "areas"))
		} else {
			// The list moves whole: its order is the answer (D4135). A stated
			// empty list is an answer too, the clear of every rule.
			from := ""
			switch {
			case local.Engine.Areas != nil:
				from = enginesFromLocal
			case pub.Engine.Areas != nil:
				out.pick.Areas, from = slices.Clone(pub.Engine.Areas), enginesFromPublished
			default:
				out.pick.Areas = slices.Clone(areas)
			}
			if from != "" && !reflect.DeepEqual(out.pick.Areas, areas) {
				out.named = append(out.named, fmt.Sprintf("engine.areas: kept the list from %s; the repos file's is dropped", from))
				if from == enginesFromLocal {
					out.kept = append(out.kept, out.named[len(out.named)-1])
				}
			}
			pickCut = append(pickCut, append(slices.Clone(reposEngineKey), "areas"))
			out.picks = append(out.picks, "engine.areas")
			out.moved = append(out.moved, "engine.areas moved from the repos file into the local config")
		}
	}
	if !kept {
		pickCut = [][]string{reposEngineKey}
	}
	if repos.hasPick {
		out.cut = append(out.cut, pickCut...)
	}
	return out
}

// mergedKeys is the union of the three maps' keys.
func mergedKeys(ms ...map[string]config.Craft) map[string]bool {
	out := map[string]bool{}
	for _, m := range ms {
		for k := range m {
			out[k] = true
		}
	}
	return out
}
