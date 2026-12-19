package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

const (
	// projectConfigMaxBytes caps the project document, read and written. The
	// shared file's 64 KiB held a projection; this one holds every project key
	// (credential names, routes, the model tables), and a bound is what keeps a
	// bloated document from locking the next publish out.
	projectConfigMaxBytes = 256 << 10
	// projectConfigTries is how often a publish re-reads, re-merges and writes
	// again when the bucket moves under it (R3).
	projectConfigTries = 3
)

// projectPublishRace is a test seam between the read a publish merges and the
// conditional write that follows it.
var projectPublishRace = func(context.Context, *blobx.Bucket) {}

// projectPublishOptions are the inputs of publishProjectConfig that are not
// the config itself.
type projectPublishOptions struct {
	// OptIn is the batch opt-in fact a writer of it passes (R24), "" for every
	// other publish: it is ours, so the merge carries it like any key.
	OptIn string
	// Resolve settles the keys changed on both sides, as --ours and --theirs
	// say. The zero value resolves none.
	Resolve configmerge.Resolution
	// AtGeneration, when set, makes the publish conditional on the bucket still
	// holding that generation: a moved bucket writes nothing and the result says
	// so, for an update that pinned it (R25).
	AtGeneration int64
	// DryRun judges the publish and writes nothing, here or there.
	DryRun bool
	// Warn and Out receive what the publish set aside and the lines it prints.
	Warn func(string)
	Out  io.Writer
}

// projectPublishResult says what a publish did.
type projectPublishResult struct {
	// Written is whether the bucket's object was written.
	Written bool
	// Generation is the object's generation after the publish, 0 on a backend
	// with none.
	Generation int64
	// AgentMarker is set when the session is a coding agent's: nothing was
	// read or written (R10, D4103).
	AgentMarker string
	// Skipped is set when the installation publishes no document: a runs
	// bucket of another name, or fake endpoints.
	Skipped bool
	// Moved is set when AtGeneration was given and the bucket was past it.
	Moved bool
	// Pending is a dry run's answer: a write is due.
	Pending bool
	// Merged is the document the bucket holds, or would hold, after the publish.
	Merged []byte
}

// projectAgentLine is the one line an agent session's publish prints.
func projectAgentLine(marker string) string {
	return fmt.Sprintf("project config not published (%s is set): run %s update --publish-config in your own terminal", marker, selfCommand())
}

// publishProjectConfig publishes ProjectPart of the local config as
// fugaro/project-config.yaml by merging against what the bucket holds (D4092,
// R1, R2, R3, R7, R13). The merge base is the object at the generation this
// machine recorded; a conflict, a refused document and a document over the
// cap write nothing, to the bucket or to the working copy.
//
// The session check lives here, the one function every path ends in, and
// reads the process's own input: no caller is told whether it is an agent's
// (R10).
func publishProjectConfig(ctx context.Context, lc *localcfg.Config, o projectPublishOptions) (projectPublishResult, error) {
	var res projectPublishResult
	if m := agentMarker(os.Getenv, stdinIsTerminal(os.Stdin)); m != "" {
		res.AgentMarker = m
		return res, nil
	}
	a := SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: "fugaro-runs-" + lc.GCPProject, ImageSource: lc.ImageSource}
	if lc.RunsBucketName() != a.Bucket || fakeEndpointsOnGS(lc, lc.BucketURL()) {
		res.Skipped = true
		return res, nil
	}
	b, err := sharedBucketOpener(ctx, lc.BucketURL())
	if err != nil {
		return res, err
	}
	defer b.Close()
	ctx = publishContext(ctx, lc)
	pin := configPinFrom(ctx)
	if pin != nil && o.AtGeneration == 0 {
		o.AtGeneration = pin.projectGen
	}
	var last int64
	for try := 0; try < projectConfigTries; try++ {
		var retry bool
		res, last, retry, err = publishProjectOnce(ctx, b, lc, a, o)
		if !retry {
			if err == nil {
				pin.moveForward(ctx, res, o.Warn)
				if res.Written {
					mirrorPublished(ctx, os.Stderr, lc, creds.ConfigMirrorProject, res.Generation)
				}
			}
			return res, err
		}
	}
	return res, userErr("nothing was published: another publisher changed the project config %d times in a row (generation %d); run this again", projectConfigTries, last)
}

// publishProjectOnce is one read, merge and write. retry says the write lost
// a race and the caller should read again; seen is the generation it read.
func publishProjectOnce(ctx context.Context, b *blobx.Bucket, lc *localcfg.Config, a SharedAnchor, o projectPublishOptions) (res projectPublishResult, seen int64, retry bool, err error) {
	warn := func(m string) {
		if o.Warn != nil {
			o.Warn(m)
		}
	}
	theirs, gen, rerr := b.ReadMaxStrict(ctx, infra.ProjectConfigObject, projectConfigMaxBytes)
	exists := true
	switch {
	case errors.Is(rerr, blobx.ErrNotExist):
		exists = false
	case errors.Is(rerr, blobx.ErrTooLarge):
		return res, 0, false, userErr("nothing was published: %s is over %d KiB; fugaro config rollback restores one that is not", infra.ProjectConfigObject, projectConfigMaxBytes>>10)
	case rerr != nil:
		return res, 0, false, bucketErr("gs://"+a.Bucket, "reading "+infra.ProjectConfigObject, rerr)
	}
	seen = gen
	if exists {
		if err := checkProjectDocument(theirs, a); err != nil {
			// What the published document says is unvalidated text: the reason
			// is never echoed, except the one that carries no value of it.
			why := "is invalid"
			if errors.Is(err, errProjectNewer) {
				why = err.Error()
			}
			return res, gen, false, userErr("nothing was published: the published project config %s; fugaro config rollback restores a valid one", why)
		}
	}

	// base is what this machine last published or pulled; resolution is how a
	// key that differs on both sides is settled when no flag did it.
	var base []byte
	baseBad := false
	resolve := o.Resolve
	switch {
	case !exists:
		base = []byte("{}\n")
	case gen == 0:
		// A backend with no generations has no base (R17): this machine's keys
		// win, and what only the bucket holds stays.
		base = []byte("{}\n")
		resolve = configmerge.Resolution{All: configmerge.SideOurs}
		warn("the runs bucket keeps no object generations: the project config is merged without a base")
	case lc.ProjectConfigGeneration == "":
		// The first publish into an object another machine created (R7): the
		// published keys win, this machine's differing values are listed.
		base = []byte("{}\n")
		resolve = configmerge.Resolution{All: configmerge.SideTheirs}
	default:
		baseGen, perr := strconv.ParseInt(lc.ProjectConfigGeneration, 10, 64)
		if perr != nil {
			return res, gen, false, userErr("nothing was published: project_config_generation %q is not a generation; run fugaro config pull", lc.ProjectConfigGeneration)
		}
		base, err = b.ReadGeneration(ctx, infra.ProjectConfigObject, baseGen)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
			return res, gen, false, userErr("nothing was published: the bucket no longer holds generation %d, the base of this change; run fugaro config pull", baseGen)
		case err != nil:
			return res, gen, false, bucketErr("gs://"+a.Bucket, "reading "+infra.ProjectConfigObject+" at generation "+lc.ProjectConfigGeneration, err)
		}
		baseBad = checkProjectDocument(base, a) != nil
	}

	ours, err := projectOurs(lc, o.OptIn, base)
	if err != nil {
		return res, gen, false, err
	}
	// What this machine would publish by itself is judged first: a document
	// teammates would refuse is a warning and the converge goes on, as the
	// shared config always did.
	if err := checkProjectDocument(ours, a); err != nil {
		warn("not publishing the project config: " + err.Error())
		res.Skipped = true
		return res, gen, false, nil
	}
	var merged []byte
	if !exists {
		if merged, err = projectFirstDocument(ctx, b, a, ours, o); err != nil {
			return res, gen, false, err
		}
	} else if merged, err = mergeProject(base, ours, theirs, resolve, o.Out, baseBad); err != nil {
		if o.DryRun && errors.As(err, new(*projectConflictError)) {
			res.Pending = true
			return res, gen, false, nil
		}
		return res, gen, false, err
	}
	if len(merged) > projectConfigMaxBytes {
		return res, gen, false, userErr("nothing was published: the project config is %d bytes, over the %d KiB limit", len(merged), projectConfigMaxBytes>>10)
	}
	// The merge result is judged like any publish: two documents that are each
	// valid can merge into one that is not.
	if err := checkProjectDocument(merged, a); err != nil {
		return res, gen, false, userErr("nothing was published: the merged project config is invalid: %s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	res.Merged = merged
	same := false
	if exists {
		changes, derr := configmerge.Diff(theirs, merged)
		if derr != nil {
			return res, gen, false, userErr("nothing was published: %v", derr)
		}
		same = len(changes) == 0
	}
	if o.DryRun {
		res.Pending = !same
		return res, gen, false, nil
	}
	if same {
		res.Generation = gen
		return res, gen, false, recordProjectConfig(lc, ours, merged, gen, o.Out)
	}
	if o.AtGeneration != 0 && exists && gen != o.AtGeneration {
		res.Moved = true
		return res, gen, false, nil
	}
	projectPublishRace(ctx, b)
	var newGen int64
	if exists {
		newGen, err = b.ReplaceIfType(ctx, infra.ProjectConfigObject, merged, "application/yaml", gen, theirs)
	} else {
		newGen, err = b.Create(ctx, infra.ProjectConfigObject, merged, "application/yaml")
	}
	switch {
	case errors.Is(err, blobx.ErrConflict), errors.Is(err, blobx.ErrExists):
		if o.AtGeneration != 0 {
			res.Moved = true
			return res, gen, false, nil
		}
		return res, gen, true, nil
	case errors.Is(err, blobx.ErrForbidden):
		return res, gen, false, operatorWriteErr(lc.BucketURL(), infra.ProjectConfigObject, err)
	case err != nil:
		return res, gen, false, remote(fmt.Errorf("nothing was published: writing %s: %w", infra.ProjectConfigObject, err))
	}
	res.Written, res.Generation = true, newGen
	if err := recordProjectConfig(lc, ours, merged, newGen, o.Out); err != nil {
		return res, gen, false, fmt.Errorf("the project config was published, and this step failed after it: %w", err)
	}
	return res, gen, false, nil
}

// projectFirstDocument is the document this machine creates when the bucket
// holds none: its working copy, unioned with the legacy shared config as
// today's merge does (R7). A key both hold with different values is this
// machine's, except the batch opt-in fact, which the legacy copy's own value
// wins unless this publish writes it (R26).
func projectFirstDocument(ctx context.Context, b *blobx.Bucket, a SharedAnchor, ours []byte, o projectPublishOptions) ([]byte, error) {
	legacy, _, err := readShared(ctx, b, a)
	if err != nil {
		return nil, err
	}
	if legacy == nil {
		return ours, nil
	}
	theirs, err := legacy.ProjectPart().Marshal()
	if err != nil {
		return nil, err
	}
	res := configmerge.Resolution{All: configmerge.SideOurs}
	if o.OptIn == "" {
		res.Keys = map[string]configmerge.Side{"batch.opt_in": configmerge.SideTheirs}
	}
	return mergeProject([]byte("{}\n"), ours, theirs, res, nil, false)
}

// projectConflictError is a merge that left keys unresolved.
type projectConflictError struct{ keys []string }

func (e *projectConflictError) Error() string {
	keys := e.keys
	more := ""
	if len(keys) > 5 {
		more = fmt.Sprintf(" and %d more", len(keys)-5)
		keys = keys[:5]
	}
	return fmt.Sprintf("nothing was published: another publisher changed %s%s too; settle with --ours or --theirs", strings.Join(keys, ", "), more)
}

// mergeProject merges and settles the conflicts as resolve says. Conflicts it
// cannot settle are printed to out, key by key with base, ours and theirs, and
// returned as an error: nothing is written on one. A base that is not a valid
// document is unvalidated text, so its values are hidden.
func mergeProject(base, ours, theirs []byte, resolve configmerge.Resolution, out io.Writer, hideBase bool) ([]byte, error) {
	r, err := configmerge.Merge3(oldCacheNames(base), ours, oldCacheNames(theirs))
	if err != nil {
		return nil, userErr("nothing was published: %s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	if len(r.Conflicts) == 0 {
		return r.Merged, nil
	}
	merged, err := configmerge.Resolve(r, resolve)
	if err == nil {
		if out != nil && resolve.All == configmerge.SideTheirs {
			for _, c := range r.Conflicts {
				fmt.Fprintf(out, "kept the published %s\n", cappedLine(pluginwire.Printable(c.Key())))
			}
		}
		return merged, nil
	}
	left := unresolvedConflicts(r.Conflicts, resolve)
	if out != nil {
		for _, c := range left {
			fmt.Fprintln(out, projectConflictLine(c, hideBase))
		}
	}
	keys := make([]string, len(left))
	for i, c := range left {
		keys[i] = c.Key()
	}
	return nil, &projectConflictError{keys: keys}
}

// oldCacheNames rewrites the model_prices rows of a published document that
// 0.42.0 and 0.42.1 wrote under the per-million or _mult cache keys onto the old
// names, which the document keeps (D2646): the key-level merge would otherwise
// hold two spellings of one price. A row that cannot fold (a per-million price
// with no positive input_per_m, or the old key already there) is left, and the
// document's own check names it.
func oldCacheNames(data []byte) []byte {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return data
	}
	changed := false
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "model_prices" || root.Content[i+1].Kind != yaml.MappingNode {
			continue
		}
		rows := root.Content[i+1].Content
		for j := 0; j+1 < len(rows); j += 2 {
			if rows[j+1].Kind == yaml.MappingNode && foldRowToOldNames(rows[j+1]) {
				changed = true
			}
		}
	}
	if !changed {
		return data
	}
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return data
	}
	return out
}

func foldRowToOldNames(row *yaml.Node) bool {
	field := func(key string) (int, bool) {
		for k := 0; k+1 < len(row.Content); k += 2 {
			if row.Content[k].Value == key {
				return k, true
			}
		}
		return 0, false
	}
	input := 0.0
	if k, ok := field("input_per_m"); ok {
		input, _ = strconv.ParseFloat(row.Content[k+1].Value, 64)
	}
	changed := false
	for _, old := range []string{"cache_read", "cache_write_5m", "cache_write_1h"} {
		if _, has := field(old); has {
			continue
		}
		if k, ok := field(old + "_mult"); ok {
			row.Content[k].Value = old
			changed = true
		} else if k, ok := field(old + "_per_m"); ok && input > 0 {
			v, err := strconv.ParseFloat(row.Content[k+1].Value, 64)
			if err != nil {
				continue
			}
			row.Content[k].Value = old
			row.Content[k+1].Value = strconv.FormatFloat(v/input, 'g', -1, 64)
			row.Content[k+1].Tag = ""
			changed = true
		}
	}
	return changed
}

func cappedLine(s string) string {
	if r := []rune(s); len(r) > 140 {
		return string(r[:137]) + "..."
	}
	return s
}

// projectConflictLine is one key changed on both sides, with its three values
// on a line that fits 140 characters. The published value is a validated
// document's, the base's only when it is valid too.
func projectConflictLine(c configmerge.Conflict, hideBase bool) string {
	const hidden = "(hidden: the published document is invalid)"
	key := pluginwire.Printable(c.Key())
	shown, left := 3, 140-len([]rune(key))-len(":  base , yours , published ")-4
	if hideBase {
		shown, left = shown-1, left-len(hidden)
	}
	room := max(8, left/shown)
	show := func(v string) string {
		if v == "" {
			return "(none)"
		}
		if r := []rune(pluginwire.Printable(v)); len(r) > room {
			return string(r[:room-3]) + "..."
		}
		return pluginwire.Printable(v)
	}
	base := hidden
	if !hideBase {
		base = show(c.Base)
	}
	return fmt.Sprintf("  %s: base %s, yours %s, published %s", key, base, show(c.Ours), show(c.Theirs))
}

// projectOurs is this machine's side of the merge: the project keys of its
// config, with the top-level keys of the base this release does not know
// carried through as they are, so a key a newer release wrote is never read as
// a deletion here (R13).
func projectOurs(lc *localcfg.Config, optIn string, base []byte) ([]byte, error) {
	src := *lc
	if src.RegistryHost == "" {
		if host, err := infra.RegistryHost(lc); err == nil {
			src.RegistryHost = host
		}
	}
	part := src.ProjectPart()
	if part.Batch != nil {
		batch := *part.Batch
		// The Secret Manager mounts are retired (R10): the update drops them from
		// the machine's file after this document is built, and a teammate's
		// bootstrap must never be handed one.
		batch.Secrets = nil
		if optIn != "" {
			batch.OptIn = optIn
		}
		part.Batch = &batch
	}
	data, err := part.Marshal()
	if err != nil {
		return nil, err
	}
	var ours, from yaml.Node
	if err := yaml.Unmarshal(data, &ours); err != nil || len(ours.Content) != 1 {
		return data, err
	}
	if err := yaml.Unmarshal(base, &from); err != nil || len(from.Content) != 1 || from.Content[0].Kind != yaml.MappingNode {
		return data, nil
	}
	root := ours.Content[0]
	for i := 0; i+1 < len(from.Content[0].Content); i += 2 {
		if _, known := localcfg.ProjectKeyOf(from.Content[0].Content[i].Value); !known {
			root.Content = append(root.Content, from.Content[0].Content[i], from.Content[0].Content[i+1])
		}
	}
	return yaml.Marshal(&ours)
}

// errProjectNewer marks a document written by a newer release.
var errProjectNewer = errors.New("is a newer version")

// checkProjectDocument is the read of the project document (R13): the keys the
// release does not know are set aside first (Parse decodes strictly, and a
// newer release's key is not this one's to refuse), then every check the
// shared config's read makes, less only what the document may carry.
func checkProjectDocument(data []byte, a SharedAnchor) error {
	if len(data) > projectConfigMaxBytes {
		return fmt.Errorf("it is %d bytes, over the %d KiB limit", len(data), projectConfigMaxBytes>>10)
	}
	if top, err := sharedTopLevel(data); err == nil {
		if v, err := strconv.Atoi(top["version"]); err == nil && v > localcfg.ConfigVersion {
			return fmt.Errorf("%w (%d): brew upgrade dimipaun/tap/fugaro", errProjectNewer, v)
		}
	}
	_, err := parseSharedDoc(withoutUnknownKeys(data), a, true)
	return err
}

// withoutUnknownKeys drops the top-level keys no row of localcfg.ProjectKeys
// names. A document that does not parse is returned as it is, for the read to
// refuse.
func withoutUnknownKeys(data []byte) []byte {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return data
	}
	root := doc.Content[0]
	kept := root.Content[:0:0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if _, known := localcfg.ProjectKeyOf(root.Content[i].Value); known {
			kept = append(kept, root.Content[i], root.Content[i+1])
		}
	}
	if len(kept) == len(root.Content) {
		return data
	}
	root.Content = kept
	out, err := yaml.Marshal(&doc)
	if err != nil {
		return data
	}
	return out
}

// recordProjectConfig writes the merged project keys back into the working
// copy and records the generation they are written from (R1, R2): key by key
// through yamledit, never touching a personal key, backing the file up first.
// A working copy that already holds them is not written. A file that cannot
// be found is not an error: a run with no local file has nothing to record in.
func recordProjectConfig(lc *localcfg.Config, ours, merged []byte, gen int64, w io.Writer) error {
	path := policyConfigPath(lc)
	if path == "" {
		return nil
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return userErr("recording the published project config in %s: %v", path, err)
	}
	out, err := projectWriteBack(old, ours, merged)
	if err != nil {
		return userErr("recording the published project config in %s: %v", path, err)
	}
	keysMoved := yamledit.Changed(old, out)
	if gen > 0 {
		value := strconv.FormatInt(gen, 10)
		if out, err = yamledit.SetScalar(out, []string{"project_config_generation"}, value); err != nil {
			return userErr("recording the published project config's generation in %s: %v", path, err)
		}
	}
	if yamledit.Changed(old, out) {
		// A record of the generation alone is bookkeeping and is not backed up;
		// a change to the keys is what the backup is for.
		backup := ""
		if keysMoved {
			var err error
			if backup, err = backupConfigFile(path, time.Now()); err != nil {
				return userErr("backing up %s before recording the published project config: %v", path, err)
			}
		}
		if err := localcfg.WriteConfigFile(path, out); err != nil {
			return userErr("recording the published project config in %s: %v", path, err)
		}
		if w != nil && backup != "" {
			fmt.Fprintf(w, "recorded the published project config in %s (backup at %s)\n", path, backup)
		}
	}
	if gen > 0 {
		lc.ProjectConfigGeneration = strconv.FormatInt(gen, 10)
	}
	return nil
}

// projectWriteBack brings the project keys of the file old to those of merged:
// a changed key is set (a scalar in place, any other value replaced whole), a
// key merged away is removed, and a key of another class, or one this release
// does not know, is left as the file has it. The result is read back and held
// to merged before it is returned, so a splice that did not land is an error
// and not a silent drift.
func projectWriteBack(old, ours, merged []byte) ([]byte, error) {
	cur, err := localcfg.Parse(old)
	if err != nil {
		return nil, err
	}
	curData, err := cur.ProjectPart().Marshal()
	if err != nil {
		return nil, err
	}
	// Both sides are read through Parse, so a value the reader normalizes is not
	// taken for a change, and the read-back below compares like with like.
	norm, err := localcfg.Parse(withoutUnknownKeys(merged))
	if err != nil {
		return nil, fmt.Errorf("the merged keys do not parse: %w", err)
	}
	normData, err := norm.ProjectPart().Marshal()
	if err != nil {
		return nil, err
	}
	have, want := projectKeyTexts(curData), projectKeyTexts(normData)
	nodes := projectKeyNodes(normData)
	// A key the file lacks and the merge left as this machine derived it (the
	// registry host a publish fills in) is the machine's own value, not one a
	// teammate published: the file does not grow it.
	mine := projectKeyTexts(ours)
	for key, text := range want {
		if _, inFile := have[key]; !inFile && mine[key] == text {
			delete(want, key)
		}
	}
	out := old
	for key, text := range want {
		if have[key] == text {
			continue
		}
		if out, err = setTopLevelKey(out, key, nodes[key], text); err != nil {
			return nil, err
		}
	}
	for key := range have {
		if _, kept := want[key]; kept {
			continue
		}
		if out, err = yamledit.RemoveKey(out, []string{key}); err != nil {
			return nil, err
		}
	}
	after, err := localcfg.Parse(out)
	if err != nil {
		return nil, fmt.Errorf("the merged keys do not read back: %w", err)
	}
	afterData, err := after.ProjectPart().Marshal()
	if err != nil {
		return nil, err
	}
	got := projectKeyTexts(afterData)
	for key, text := range want {
		if got[key] != text {
			return nil, fmt.Errorf("%s did not read back as merged", key)
		}
	}
	for key := range got {
		if _, ok := want[key]; !ok && have[key] == "" {
			continue
		}
		if _, ok := want[key]; !ok {
			return nil, fmt.Errorf("%s was not removed", key)
		}
	}
	return out, nil
}

// setTopLevelKey sets one top-level key to node. A scalar is set in place when
// the splice reads back as the same value, which keeps the key's line and
// comments; any other value, and a scalar that would change type, replaces the
// key whole, appended at the end.
func setTopLevelKey(src []byte, key string, node *yaml.Node, text string) ([]byte, error) {
	if node.Kind == yaml.ScalarNode {
		if out, err := yamledit.SetScalar(src, []string{key}, node.Value); err == nil && projectKeyTexts(out)[key] == text {
			return out, nil
		}
	}
	out := src
	if _, present := projectKeyTexts(src)[key]; present {
		var err error
		if out, err = yamledit.RemoveKey(src, []string{key}); err != nil {
			return nil, err
		}
	}
	entry, err := yaml.Marshal(&yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node}})
	if err != nil {
		return nil, err
	}
	if len(out) > 0 && !bytes.HasSuffix(out, []byte("\n")) {
		out = append(out[:len(out):len(out)], '\n')
	}
	return append(out[:len(out):len(out)], entry...), nil
}

// projectKeyNodes maps each top-level key of a document to its value node.
func projectKeyNodes(data []byte) map[string]*yaml.Node {
	out := map[string]*yaml.Node{}
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return out
	}
	root := doc.Content[0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		out[root.Content[i].Value] = root.Content[i+1]
	}
	return out
}

// projectKeyTexts maps each top-level key of a document that is the project's
// to its value as text, the form two documents are compared by.
func projectKeyTexts(data []byte) map[string]string {
	out := map[string]string{}
	for key, n := range projectKeyNodes(data) {
		if row, ok := localcfg.ProjectKeyOf(key); !ok || row.Class != localcfg.ClassProject {
			continue
		}
		if b, err := yaml.Marshal(n); err == nil {
			out[key] = strings.TrimSpace(string(b))
		}
	}
	return out
}
