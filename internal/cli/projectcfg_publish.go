package cli

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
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
	// ConvergeRead names the keys a converge read from the cloud in this run;
	// a conflict under one resolves to ours (R5). One of rosterKeys is ours always.
	ConvergeRead map[string]bool
	// RosterUnread is a converge that could not read the roster: it holds the
	// installation's lists, which may be older than the published ones, so those stay.
	RosterUnread bool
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
	// Conflict is the conflict a dry run met: the write it is due would be
	// refused.
	Conflict error
	// Refused is the address a dry run met that the publish refuses, whether or
	// not a write is due: only Pending says that one is.
	Refused error
	// Merged is the document the bucket holds, or would hold, after the publish.
	Merged []byte
	// Published is the document the bucket held when it was read, nil with none.
	Published []byte
	// LostBase is the published generation where the recorded base is gone and
	// this machine's settings equal the published ones, else 0.
	LostBase int64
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
	if o.RosterUnread {
		// The record takes the published lists; the run still applies the installation's.
		defer func(t localcfg.Terraform) { lc.Terraform.Operators, lc.Terraform.Admins = t.Operators, t.Admins }(lc.Terraform)
	}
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
		if theirs, err = withoutDocumentLocalKeys(theirs, warn); err != nil {
			return res, gen, false, userErr("nothing was published: the published project config: %v", err)
		}
		if err := checkProjectDocument(theirs, a); err != nil {
			// What the published document says is unvalidated text: the reason
			// is never echoed, except the ones that carry no value of it.
			return res, gen, false, userErr("nothing was published: the published project config%s", publishedProjectWhy(err))
		}
	}

	res.Published = theirs
	// What is published is compared by its own bytes, and merged by the names
	// this command reads.
	published := theirs
	if theirs, _, err = withoutTopLevel(currentProject(theirs), retiredProjectKey); err != nil {
		return res, gen, false, userErr("nothing was published: the published project config: %v", err)
	}
	// base is what this machine last published or pulled; resolution is how a
	// key that differs on both sides is settled when no flag did it.
	var base []byte
	var baseGen int64
	baseBad, lost := false, false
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
		var perr error
		baseGen, perr = strconv.ParseInt(lc.ProjectConfigGeneration, 10, 64)
		if perr != nil {
			return res, gen, false, userErr("nothing was published: project_config_generation %q is not a generation; run fugaro config pull", lc.ProjectConfigGeneration)
		}
		base, err = b.ReadGeneration(ctx, infra.ProjectConfigObject, baseGen)
		switch {
		case errors.Is(err, blobx.ErrNotExist):
			// Judged below, once this machine's side is read (#7224).
			base, lost = theirs, true
		case err != nil:
			return res, gen, false, bucketErr("gs://"+a.Bucket, "reading "+infra.ProjectConfigObject+" at generation "+lc.ProjectConfigGeneration, err)
		}
		base, _, _ = renamedProjectConfig(base) // history, as cfgSession.base
		baseBad = checkProjectDocument(base, a) != nil
	}

	if base, err = withoutDocumentLocalKeys(base, nil); err != nil {
		return res, gen, false, userErr("nothing was published: the base project config: %v", err)
	}
	ours, err := projectOurs(lc, o.OptIn, base)
	if err != nil {
		return res, gen, false, err
	}
	if hasAnchorsOrTags(ours) {
		warn("not publishing the project config: it uses YAML anchors or tags; write the values out")
		res.Skipped = true
		return res, gen, false, nil
	}
	// What this machine would publish by itself is judged first: a document
	// teammates would refuse is a warning and the converge goes on, as the
	// shared config always did.
	if err := checkProjectDocument(ours, a); err != nil {
		warn("not publishing the project config: " + err.Error())
		res.Skipped = true
		return res, gen, false, nil
	}
	if exists {
		if theirs, err = withRosterLists(ours, theirs, o.ConvergeRead); err != nil {
			return res, gen, false, userErr("nothing was published: %v", err)
		}
	}
	stated := ours // what lc holds, before the published access lists go in
	if exists && o.RosterUnread {
		if ours, err = withRosterLists(theirs, ours, allRosterKeys); err != nil {
			return res, gen, false, userErr("nothing was published: %v", err)
		}
	}
	// A lost base is harmless only where this machine has nothing of its own to
	// send; otherwise nothing says whose value is newer.
	if lost {
		if changes, derr := configmerge.Diff(theirs, ours); derr != nil || len(changes) > 0 {
			return res, gen, false, userErr("nothing was published: the bucket no longer holds generation %d, the base of this change; run fugaro config pull", baseGen)
		}
		res.LostBase = gen
	}
	if baseGen > 0 && !lost {
		theirs = guardMovedKeys(ctx, b, baseGen, base, ours, theirs, warn)
		// apply settles this before its first step; a write since is settled here.
		if resolve.All == configmerge.SideOurs {
			if ours, err = withPublishedAccess(base, ours, theirs, resolve, false, cmp.Or[io.Writer](o.Out, io.Discard)); err != nil {
				return res, gen, false, userErr("nothing was published: %s", pluginwire.Printable(oneLineCLI(err.Error())))
			}
		}
	}
	var merged []byte
	if !exists {
		if merged, err = projectFirstDocument(ctx, b, a, ours, o); err != nil {
			return res, gen, false, fmt.Errorf("nothing was published: %w", err)
		}
	} else if merged, err = mergeProject(base, ours, theirs, resolve, o.Out, baseBad, o.ConvergeRead, false); err != nil {
		if o.DryRun && errors.As(err, new(*projectConflictError)) {
			res.Pending, res.Conflict = true, err
			return res, gen, false, nil
		}
		return res, gen, false, fmt.Errorf("nothing was published: %w", err)
	}
	// theirs may hold the retired grades a release behind published: the merge
	// keeps a key only theirs added, so it is cut from the result as well.
	if merged, _, err = withoutTopLevel(merged, retiredProjectKey); err != nil {
		return res, gen, false, userErr("nothing was published: %v", err)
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
		changes, derr := configmerge.Diff(published, merged)
		if derr != nil {
			return res, gen, false, userErr("nothing was published: %v", derr)
		}
		same = len(changes) == 0
	}
	refused := checkRecordedAddress(ctx, lc, merged, a, warn, rollbackFix(ctx, b, lc.ProjectConfigGeneration, gen))
	if refused != nil {
		refused = fmt.Errorf("nothing was published: %w", refused)
	}
	if o.DryRun {
		res.Pending, res.Refused = !same, refused
		return res, gen, false, nil
	}
	if refused != nil {
		return res, gen, false, refused
	}
	if same {
		res.Generation = gen
		return res, gen, false, recordProjectConfig(lc, stated, merged, gen, o.Out)
	}
	if o.AtGeneration != 0 && exists && gen != o.AtGeneration {
		res.Moved = true
		return res, gen, false, nil
	}
	projectPublishRace(ctx, b)
	var newGen int64
	if exists {
		newGen, err = b.ReplaceIfType(ctx, infra.ProjectConfigObject, merged, "application/yaml", gen, published)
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
	if err := recordProjectConfig(lc, stated, merged, newGen, o.Out); err != nil {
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
	full, err := legacy.Marshal()
	if err != nil {
		return nil, err
	}
	theirs, err := projectHalf(full)
	if err != nil {
		return nil, err
	}
	res := configmerge.Resolution{All: configmerge.SideOurs}
	if o.OptIn == "" {
		res.Keys = map[string]configmerge.Side{"batch.opt_in": configmerge.SideTheirs}
	}
	return mergeProject([]byte("{}\n"), ours, theirs, res, nil, false, nil, false)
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
	return fmt.Sprintf("another publisher changed %s%s too; settle with fugaro apply --ours or --theirs", strings.Join(keys, ", "), more)
}

// mergeProject merges and settles the conflicts as resolve says. Conflicts it
// cannot settle are printed to out, key by key with base, ours and theirs, and
// returned as an error: nothing is written on one. A base that is not a valid
// document is unvalidated text, so its values are hidden.
//
// read names the keys a converge read from the cloud in this run: a conflict
// under one resolves to ours (R5). A moved key the base lacks that both sides
// hold with different values resolves to theirs, the value this machine had
// listed (R15). A --ours or --theirs naming the key comes first.
//
// A bare `workflow_images:` is `{}`, and a side that dropped the base's whole map
// removed its entries, so the two sides merge entry by entry; the result never holds an empty map, which
// would take every machine's entries off the policy node.
func mergeProject(base, ours, theirs []byte, resolve configmerge.Resolution, out io.Writer, hideBase bool, read map[string]bool, pull bool) ([]byte, error) {
	// A retired key one side still holds, or changed, is no conflict.
	for _, side := range []*[]byte{&base, &ours, &theirs} {
		cut, _, err := withoutTopLevel(*side, retiredProjectKey)
		if err == nil {
			cut, err = withoutRetiredBatchFacts(cut)
		}
		if err != nil {
			return nil, userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
		}
		*side = cut
	}
	const images = "workflow_images"
	baseHas := projectKeyNodes(base)[images] != nil
	for _, side := range []*[]byte{&base, &ours, &theirs} {
		n := projectKeyNodes(*side)[images]
		if n == nil && (!baseHas || side == &base) || n != nil && n.Tag != "!!null" {
			continue
		}
		filled, err := setTopLevelKey(*side, images, &yaml.Node{Kind: yaml.MappingNode, Style: yaml.FlowStyle}, "")
		if err != nil {
			return nil, userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
		}
		*side = filled
	}
	merged, err := mergeProjectKeys(base, ours, theirs, resolve, out, hideBase, read, pull)
	if err == nil {
		merged, err = oneModelForm(merged, ours, theirs, resolve, out, read)
	}
	if err != nil {
		return nil, err
	}
	return withoutEmptyImages(merged)
}

// withoutEmptyImages cuts a workflow_images that holds no entry.
func withoutEmptyImages(doc []byte) ([]byte, error) {
	const images = "workflow_images"
	if n := projectKeyNodes(doc)[images]; n == nil || n.Tag != "!!null" && (n.Kind != yaml.MappingNode || len(n.Content) > 0) {
		return doc, nil
	}
	doc, _, err := withoutTopLevel(doc, func(k string) bool { return k == images })
	return doc, err
}

// printKept lists where a pulled document still differs from the published one:
// the next publish meets no conflict there, so nothing later says it. A
// list shows each item it adds or drops, which one capped line could hide.
func printKept(out io.Writer, theirs, merged []byte) error {
	theirs, err := withoutEmptyImages(theirs)
	if err != nil {
		return userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	_, theirs = matchCacheSpellings(theirs, merged, theirs)
	changes, err := configmerge.Diff(theirs, merged)
	if err != nil {
		return userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	if len(changes) > 0 {
		fmt.Fprintln(out, "kept from this machine; the next publish sends:")
	}
	for _, c := range changes {
		line := func(format, v string) {
			fmt.Fprintln(out, cappedLine("  "+pluginwire.Printable(c.ShownKey()+": "+fmt.Sprintf(format, v))))
		}
		for _, v := range c.Gained {
			line("adds %s", v)
		}
		for _, v := range c.Lost {
			line("removes %s", v)
		}
		if len(c.Gained)+len(c.Lost) == 0 {
			line(string(c.Kind)+" %s", diffValues(c))
		}
	}
	return nil
}

// oneModelForm settles each craft the merge left with both a model from one side
// and a models list from the other, which no reader accepts: the published form
// stays where that side was chosen, else this machine's.
func oneModelForm(merged, ours, theirs []byte, resolve configmerge.Resolution, out io.Writer, read map[string]bool) ([]byte, error) {
	at := func(n *yaml.Node, path ...string) *yaml.Node {
		for _, key := range path {
			n = mappingChildNode(n, key)
		}
		return n
	}
	// An empty or null list decodes as none.
	sets := func(craft *yaml.Node, key string) bool {
		n := at(craft, key)
		return n != nil && n.Tag != "!!null" && (n.Kind != yaml.SequenceNode || len(n.Content) > 0)
	}
	var docs [3]yaml.Node
	for i, data := range [][]byte{merged, ours, theirs} {
		if err := yaml.Unmarshal(data, &docs[i]); err != nil {
			return nil, userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
		}
		if len(docs[i].Content) != 1 {
			return merged, nil
		}
	}
	root := docs[0].Content[0]
	blocks := [][]string{{"crafts"}}
	if engines := at(root, "engines"); engines != nil {
		for i := 0; i+1 < len(engines.Content); i += 2 {
			blocks = append(blocks, []string{"engines", engines.Content[i].Value, "crafts"})
		}
	}
	changed := false
	for _, block := range blocks {
		for _, name := range config.CraftNames {
			path := append(slices.Clone(block), name)
			craft := at(root, path...)
			if !sets(craft, "model") || !sets(craft, "models") {
				continue
			}
			side := resolve.All
			if read[path[0]] {
				side = configmerge.SideOurs
			}
			for _, key := range []string{"model", "models"} {
				if s, ok := resolve.Keys[configmerge.Conflict{Path: append(slices.Clone(path), key)}.Key()]; ok {
					side = s
				}
			}
			chosen, whose := docs[1].Content[0], "this machine's"
			if side == configmerge.SideTheirs {
				chosen, whose = docs[2].Content[0], "the published"
			}
			kept, dropped := "model", "models"
			if sets(at(chosen, path...), "models") {
				kept, dropped = dropped, kept
			}
			for i := 0; i+1 < len(craft.Content); i += 2 {
				if craft.Content[i].Value == dropped {
					craft.Content = slices.Delete(craft.Content, i, i+2)
					break
				}
			}
			changed = true
			if out != nil {
				shown := configmerge.Conflict{Path: path}.ShownKey()
				fmt.Fprintln(out, cappedLine(pluginwire.Printable(fmt.Sprintf("%s: kept %s %s, not the other side's %s", shown, whose, kept, dropped))))
			}
		}
	}
	if !changed {
		return merged, nil
	}
	return configmerge.Marshal(&docs[0])
}

// mergeProjectKeys is mergeProject over documents whose maps are ready to merge.
func mergeProjectKeys(base, ours, theirs []byte, resolve configmerge.Resolution, out io.Writer, hideBase bool, read map[string]bool, pull bool) ([]byte, error) {
	// A working copy with no change of its own takes the published bytes whole,
	// comments and spelling included (R1, R6).
	mbase, mtheirs := matchCacheSpellings(base, ours, theirs)
	if mine, derr := configmerge.Diff(mbase, ours); derr == nil && len(mine) == 0 {
		return theirs, nil
	}
	r, err := configmerge.Merge3(mbase, ours, mtheirs)
	if err != nil {
		return nil, userErr("%s", pluginwire.Printable(oneLineCLI(err.Error())))
	}
	if len(r.Conflicts) == 0 {
		return r.Merged, nil
	}
	resolve.Keys = maps.Clone(resolve.Keys)
	if resolve.Keys == nil {
		resolve.Keys = map[string]configmerge.Side{}
	}
	firstShared, baseKeys := map[string]bool{}, projectKeyNodes(base)
	for _, c := range r.Conflicts {
		if _, set := resolve.Keys[c.Key()]; set {
			continue
		}
		switch {
		case read[c.Path[0]]:
			resolve.Keys[c.Key()] = configmerge.SideOurs
		case movedKeys[c.Path[0]] && baseKeys[c.Path[0]] == nil && c.Ours != "" && c.Theirs != "":
			resolve.Keys[c.Key()] = configmerge.SideTheirs
			firstShared[c.Key()] = true
		}
	}
	merged, err := configmerge.Resolve(r, resolve)
	if err == nil {
		fate := "not published"
		if pull {
			fate = "replaced"
		}
		for _, c := range r.Conflicts {
			side := resolve.All
			if s, ok := resolve.Keys[c.Key()]; ok {
				side = s
			}
			switch {
			case out == nil:
			case firstShared[c.Key()]:
				fmt.Fprintln(out, cappedLine(pluginwire.Printable(fmt.Sprintf("kept the published %s; this machine's %s was %s", c.ShownKey(), c.Ours, fate))))
			case side == configmerge.SideTheirs:
				fmt.Fprintf(out, "kept the published %s\n", cappedLine(pluginwire.Printable(c.ShownKey())))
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
		keys[i] = c.ShownKey()
	}
	return nil, &projectConflictError{keys: keys}
}

// cacheDims are the cache prices a model_prices row may spell three ways: the
// old name and its _mult alias (a multiplier of input_per_m) or _per_m (dollars
// per million tokens).
var cacheDims = []string{"cache_read", "cache_write_5m", "cache_write_1h"}

// matchCacheSpellings respells base's and theirs' model_prices rows onto the
// spelling this file uses for each row and dimension, so the key-level merge
// holds one spelling of one price (R6). The file is never respelt: a dimension
// the file does not hold takes theirs' spelling. A value that cannot convert
// (a per-million price with no positive input_per_m) is left, for the
// document's own check to name.
func matchCacheSpellings(base, ours, theirs []byte) ([]byte, []byte) {
	want := map[string]map[string]string{}
	oursRows := priceRows(ours)
	for model, row := range priceRows(theirs) {
		want[model] = map[string]string{}
		for _, d := range cacheDims {
			if sp, _, ok := cacheSpelling(row, d); ok {
				want[model][d] = sp
			}
		}
	}
	for model, row := range oursRows {
		if want[model] == nil {
			want[model] = map[string]string{}
		}
		for _, d := range cacheDims {
			if sp, _, ok := cacheSpelling(row, d); ok {
				want[model][d] = sp
			}
		}
	}
	return respellCache(base, want, oursRows), respellCache(theirs, want, oursRows)
}

// priceRows maps each model_prices row of a document to its mapping node.
func priceRows(data []byte) map[string]*yaml.Node {
	out := map[string]*yaml.Node{}
	mp := projectKeyNodes(data)["model_prices"]
	if mp == nil || mp.Kind != yaml.MappingNode {
		return out
	}
	for i := 0; i+1 < len(mp.Content); i += 2 {
		if mp.Content[i+1].Kind == yaml.MappingNode {
			out[mp.Content[i].Value] = mp.Content[i+1]
		}
	}
	return out
}

// cacheSpelling is the suffix a row spells dimension d with ("", "_mult" or
// "_per_m") and the index of its key.
func cacheSpelling(row *yaml.Node, d string) (string, int, bool) {
	for _, sp := range []string{"", "_mult", "_per_m"} {
		if k := pairAt(row, d+sp); k >= 0 {
			return sp, k, true
		}
	}
	return "", 0, false
}

func respellCache(data []byte, want map[string]map[string]string, oursRows map[string]*yaml.Node) []byte {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return data
	}
	root := doc.Content[0]
	i := pairAt(root, "model_prices")
	if i < 0 || root.Content[i+1].Kind != yaml.MappingNode {
		return data
	}
	changed := false
	rows := root.Content[i+1].Content
	for j := 0; j+1 < len(rows); j += 2 {
		model, row := rows[j].Value, rows[j+1]
		if row.Kind != yaml.MappingNode {
			continue
		}
		input := 0.0
		if k := pairAt(row, "input_per_m"); k >= 0 {
			input, _ = strconv.ParseFloat(row.Content[k+1].Value, 64)
		}
		for _, d := range cacheDims {
			to, ok := want[model][d]
			from, k, has := cacheSpelling(row, d)
			if !ok || !has || from == to {
				continue
			}
			v, err := strconv.ParseFloat(row.Content[k+1].Value, 64)
			if err != nil {
				continue
			}
			switch {
			case from == "_per_m" && input > 0:
				v /= input
			case to == "_per_m" && input > 0:
				v *= input
			case from == "_per_m" || to == "_per_m":
				continue
			}
			text := strconv.FormatFloat(v, 'g', -1, 64)
			// The file's own text for an equal price, so float noise in the
			// conversion never reads as a change.
			if or := oursRows[model]; or != nil {
				if _, ok2, has2 := cacheSpelling(or, d); has2 {
					if ov, err := strconv.ParseFloat(or.Content[ok2+1].Value, 64); err == nil && math.Abs(ov-v) <= 1e-9*math.Max(1, math.Abs(ov)) {
						text = or.Content[ok2+1].Value
					}
				}
			}
			row.Content[k].Value = d + to
			row.Content[k+1].Value, row.Content[k+1].Tag, row.Content[k+1].Style = text, "", 0
			changed = true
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
	key := pluginwire.Printable(c.ShownKey())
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

// projectOurs is this machine's side of the merge: the project half of its
// file, as written (R2). The converge's own edits (R19) are made to those bytes:
// the registry host it derives, the batch block's retired facts, and the opt-in fact
// a writer of it passes. The top-level keys of the base this release does not
// know are carried at the end, so a key a newer release wrote is never read as
// a deletion here (R16). A config with no file (a job's) is marshalled.
func projectOurs(lc *localcfg.Config, optIn string, base []byte) ([]byte, error) {
	path := policyConfigPath(lc)
	var data []byte
	if path == "" {
		var err error
		if data, err = lc.Marshal(); err != nil {
			return nil, err
		}
	} else {
		project, _, err := localcfg.ReadConfigHalves(path)
		if err != nil {
			return nil, userErr("reading %s: %v", path, err)
		}
		data = project
	}
	data, err := projectHalf(data)
	if err != nil {
		return nil, err
	}
	if path != "" {
		if data, err = withMemoryChanges(data, path, lc); err != nil {
			return nil, err
		}
	}
	top := projectKeyNodes(data)
	if _, ok := top["registry_host"]; !ok {
		if host, herr := infra.RegistryHost(lc); herr == nil && host != "" {
			if data, err = yamledit.SetScalar(data, []string{"registry_host"}, host); err != nil {
				return nil, err
			}
		}
	}
	if b, ok := top["batch"]; ok && b.Kind == yaml.MappingNode {
		// A teammate's file must never be handed a retired fact (R10).
		if data, err = withoutRetiredBatchFacts(data); err != nil {
			return nil, err
		}
		if optIn != "" {
			if data, err = yamledit.SetScalar(data, []string{"batch", "opt_in"}, optIn); err != nil {
				return nil, err
			}
		}
	}
	// A local key or stamp the in-memory config carried in (withMemoryChanges
	// sets whole blocks, credentials_service with its repo_claim_deployed_at)
	// never reaches the bucket (R3).
	if data, err = withoutDocumentLocalKeys(data, nil); err != nil {
		return nil, err
	}
	// The retired blocks are fugaro update's to take out of this file; a
	// copy in the bucket would be pulled back into every teammate's file.
	if data, _, err = withoutTopLevel(data, retiredProjectKey); err != nil {
		return nil, err
	}
	return withBaseUnknownKeys(data, base), nil
}

// withoutRetiredBatchFacts cuts the keys the batch block no longer carries.
func withoutRetiredBatchFacts(doc []byte) ([]byte, error) {
	b := projectKeyNodes(doc)["batch"]
	if b == nil || b.Kind != yaml.MappingNode {
		return doc, nil
	}
	for _, fact := range localcfg.RetiredBatchFacts {
		if pairAt(b, fact) < 0 {
			continue
		}
		var err error
		if doc, err = cutKey(doc, []string{"batch", fact}); err != nil {
			return nil, err
		}
	}
	return doc, nil
}

// retiredProjectKey is a top-level key no publish carries, from this file or
// from the base: the bucket document a release behind wrote may still hold one.
func retiredProjectKey(k string) bool {
	return k == "model_grades" || k == localcfg.RetiredEscalationKey
}

// withMemoryChanges sets in data, whole, each project key whose value in lc
// differs from the file's: a converge that changed lc and publishes before it
// writes the file publishes what it holds, and every other line keeps its bytes.
func withMemoryChanges(data []byte, path string, lc *localcfg.Config) ([]byte, error) {
	file, err := localcfg.Load(path)
	if err != nil {
		return data, nil
	}
	fileData, err1 := file.Marshal()
	memData, err2 := lc.Marshal()
	if err1 != nil || err2 != nil {
		return data, nil
	}
	have, want, nodes := projectKeyTexts(fileData), projectKeyTexts(memData), projectKeyNodes(memData)
	for key, text := range want {
		if have[key] == text {
			continue
		}
		if data, err = setTopLevelKey(data, key, nodes[key], text); err != nil {
			return nil, err
		}
	}
	for key := range have {
		if _, ok := want[key]; !ok {
			if data, err = cutKey(data, []string{key}); err != nil {
				return nil, err
			}
		}
	}
	return data, nil
}

// projectHalf is a joined config's project half: the local keys and the
// derived ones are cut out by their lines, every other byte kept, unless
// SplitLocal or withoutTopLevel has to re-render.
func projectHalf(joined []byte) ([]byte, error) {
	project, _, err := localcfg.SplitLocal(joined, localcfg.IsLocalKey)
	if err != nil {
		return nil, err
	}
	if project, _, err = withoutTopLevel(project, localcfg.NeverWritten); err != nil {
		return nil, err
	}
	if len(project) == 0 {
		project = []byte("{}\n")
	}
	return project, nil
}

func pairAt(m *yaml.Node, key string) int {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return i
		}
	}
	return -1
}

// withBaseUnknownKeys appends the base's top-level keys this release does not
// know and data lacks, rendered after data's own bytes.
func withBaseUnknownKeys(data, base []byte) []byte {
	var from yaml.Node
	if yaml.Unmarshal(base, &from) != nil || len(from.Content) != 1 || from.Content[0].Kind != yaml.MappingNode {
		return data
	}
	have := projectKeyNodes(data)
	tail := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for i := 0; i+1 < len(from.Content[0].Content); i += 2 {
		k := from.Content[0].Content[i].Value
		if _, known := localcfg.KeyHome(k); known || retiredProjectKey(k) || localcfg.RenamedKey(k) {
			continue
		}
		if _, ok := have[k]; ok {
			continue
		}
		tail.Content = append(tail.Content, from.Content[0].Content[i], from.Content[0].Content[i+1])
	}
	if len(tail.Content) == 0 {
		return data
	}
	rendered, err := yaml.Marshal(tail)
	if err != nil {
		return data
	}
	out := append([]byte{}, data...)
	if len(out) > 0 && out[len(out)-1] != '\n' {
		out = append(out, '\n')
	}
	return append(out, rendered...)
}

// withoutTopLevel cuts the top-level keys drop accepts out of a document, by
// their lines where that is safe, and names them. A shape the line cut refuses
// re-renders the whole document (renderedWithout: yaml.Marshal's indent). A
// document that does not parse is returned as it is, for its read to refuse.
func withoutTopLevel(data []byte, drop func(string) bool) ([]byte, []string, error) {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return data, nil, nil
	}
	var names []string
	for i := 0; i+1 < len(doc.Content[0].Content); i += 2 {
		if k := doc.Content[0].Content[i].Value; drop(k) {
			names = append(names, k)
		}
	}
	if len(names) == 0 {
		return data, nil, nil
	}
	out := data
	for _, k := range names {
		var err error
		if out, err = yamledit.RemoveKey(out, []string{k}); err != nil {
			// A shape the splice refuses (a tagged key) is still
			// cut: the fence never lets a local key through.
			out, err := renderedWithout(&doc, func(path []string) bool { return len(path) == 1 && drop(path[0]) })
			return out, names, err
		}
	}
	return out, names, nil
}

// renderedWithout is doc re-rendered without the pairs drop names by path.
// yaml re-emits some folded scalars with another value: those go literal, and
// a render that still changes a value is refused.
func renderedWithout(doc *yaml.Node, drop func(path []string) bool) ([]byte, error) {
	var cut func(m *yaml.Node, path []string)
	cut = func(m *yaml.Node, path []string) {
		var kept []*yaml.Node
		for i := 0; i+1 < len(m.Content); i += 2 {
			p := append(slices.Clone(path), m.Content[i].Value)
			if drop(p) {
				continue
			}
			if m.Content[i+1].Kind == yaml.MappingNode {
				cut(m.Content[i+1], p)
			}
			kept = append(kept, m.Content[i], m.Content[i+1])
		}
		m.Content = kept
	}
	cut(doc.Content[0], nil)
	var want any
	if err := yamledit.SafeDecode(func() error { return doc.Decode(&want) }); err != nil {
		return nil, errNoReadBack
	}
	for _, restyle := range []bool{false, true} {
		if restyle {
			literalFolded(doc)
		}
		var got any
		if out, err := yaml.Marshal(doc); err == nil && yamledit.SafeDecode(func() error { return yaml.Unmarshal(out, &got) }) == nil && localcfg.SameValues(got, want) {
			return out, nil
		}
	}
	return nil, errNoReadBack
}

var errNoReadBack = errors.New("the project config would not read back as written without its local keys")

func literalFolded(n *yaml.Node) {
	if n.Style&yaml.FoldedStyle != 0 {
		n.Style = n.Style&^yaml.FoldedStyle | yaml.LiteralStyle
	}
	for _, c := range n.Content {
		literalFolded(c)
	}
}

// bucketLocalKey is a key no published document may carry: a local one, a
// derived one, or the local sub-field of credentials_service (R3).
func bucketLocalKey(k string) bool { return localcfg.IsLocalKey(k) || localcfg.NeverWritten(k) }

// withoutDocumentLocalKeys drops what R3 says a document read from the bucket
// never carries into this machine, and warns once naming it.
func withoutDocumentLocalKeys(data []byte, warn func(string)) ([]byte, error) {
	out, names, err := withoutTopLevel(data, bucketLocalKey)
	if err != nil {
		return nil, err
	}
	if cs := projectKeyNodes(out)["credentials_service"]; cs != nil && cs.Kind == yaml.MappingNode && pairAt(cs, "repo_claim_deployed_at") >= 0 {
		names = append(names, "credentials_service.repo_claim_deployed_at")
		if o, err := yamledit.RemoveKey(out, []string{"credentials_service", "repo_claim_deployed_at"}); err == nil {
			out = o
		} else {
			var doc yaml.Node
			if err := yaml.Unmarshal(out, &doc); err != nil {
				return nil, errNoReadBack
			}
			if out, err = renderedWithout(&doc, func(p []string) bool {
				return len(p) == 2 && p[0] == "credentials_service" && p[1] == "repo_claim_deployed_at"
			}); err != nil {
				return nil, err
			}
		}
	}
	if len(names) > 0 && warn != nil {
		warn(fmt.Sprintf("the published project config holds %s, which stays on each machine: ignored (fugaro config rollback removes it)", strings.Join(names, ", ")))
	}
	return out, nil
}

// hasAnchorsOrTags is whether a document uses YAML anchors, aliases or explicit
// tags, which the published document's check refuses (F19).
func hasAnchorsOrTags(data []byte) bool {
	var doc yaml.Node
	if yaml.Unmarshal(data, &doc) != nil {
		return false
	}
	var walk func(n *yaml.Node) bool
	walk = func(n *yaml.Node) bool {
		if n.Anchor != "" || n.Kind == yaml.AliasNode || (n.Style&yaml.TaggedStyle != 0) {
			return true
		}
		for _, c := range n.Content {
			if walk(c) {
				return true
			}
		}
		return false
	}
	return walk(&doc)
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

// publishedProjectWhy ends a refusal of the published project config: the
// reason and what fixes it.
func publishedProjectWhy(err error) string {
	old := new(config.OldNameError)
	switch {
	case errors.As(err, &old):
		return ": " + old.Error() + "; fugaro config rollback restores a valid one"
	case errors.Is(err, localcfg.ErrOldJobShapes):
		return ": " + localcfg.ErrOldJobShapes.Error()
	case errors.Is(err, errProjectNewer):
		return " " + err.Error() + "; fugaro config rollback restores a valid one"
	}
	return " is invalid; fugaro config rollback restores a valid one"
}

// withoutUnknownKeys drops the top-level keys Config does not have, except an
// old key name, which the read must refuse. A document that does not parse is returned as it is, for the read to
// refuse.
func withoutUnknownKeys(data []byte) []byte {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return data
	}
	root := doc.Content[0]
	kept := root.Content[:0:0]
	for i := 0; i+1 < len(root.Content); i += 2 {
		if _, known := localcfg.KeyHome(root.Content[i].Value); known || localcfg.RenamedKey(root.Content[i].Value) {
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

// recordProjectConfig writes merged, the document the bucket holds, as the
// file's project half byte for byte, unless a key it must not hold is cut (by
// lines, or by re-rendering) or keepNeverWritten reinserts one. It keeps this
// machine's local half and records the generation (R1, R2). A local key the
// file still held moves to the local half on the way (R4). A file that cannot
// be found is not an error: a run with no local file has nothing to record in.
func recordProjectConfig(lc *localcfg.Config, ours, merged []byte, gen int64, w io.Writer) error {
	path := policyConfigPath(lc)
	if path == "" {
		return nil
	}
	prev, local, err := localcfg.ReadConfigHalves(path)
	if err != nil {
		return userErr("recording the published project config in %s: %v", path, err)
	}
	oldLocal := local
	if gen > 0 {
		// yamledit writes no key into an empty flow mapping.
		if len(local) == 0 {
			local = fmt.Appendf(nil, "project_config_generation: %q\n", strconv.FormatInt(gen, 10))
		} else if local, err = yamledit.SetScalar(local, []string{"project_config_generation"}, strconv.FormatInt(gen, 10)); err != nil {
			return userErr("recording the published project config's generation in %s: %v", path, err)
		}
	}
	cut, err := withoutDocumentLocalKeys(merged, nil)
	if err != nil {
		return userErr("recording the published project config in %s: %v", path, err)
	}
	// The bucket's copy of the retired grades (a release behind wrote it)
	// never lands: the file's own block, kept below, is update's to migrate.
	if cut, _, err = withoutTopLevel(cut, retiredProjectKey); err != nil {
		return userErr("recording the published project config in %s: %v", path, err)
	}
	project := keepNeverWritten(prev, cut)
	if !bytes.Equal(prev, project) || !bytes.Equal(oldLocal, local) {
		// A record of the generation alone is bookkeeping and is not backed up;
		// a change to the project half is what the backup is for.
		backup := ""
		if !bytes.Equal(prev, project) {
			if backup, err = backupConfigFile(path, time.Now()); err != nil {
				return userErr("backing up %s before recording the published project config: %v", path, err)
			}
		}
		if err := localcfg.WriteConfigHalves(path, project, local); err != nil {
			return userErr("recording the published project config in %s: %v", path, err)
		}
		if w != nil && backup != "" && projectKeysMoved(prev, project) {
			fmt.Fprintf(w, "recorded the published project config in %s (backup at %s)\n", path, backup)
		}
	}
	if gen > 0 {
		lc.ProjectConfigGeneration = strconv.FormatInt(gen, 10)
		// The merged keys move with the generation: a later publish of lc would
		// else read its old values as new edits, and write them over the merge.
		if moved := movedProjectKeys(ours, merged); len(moved) > 0 {
			fresh, err := localcfg.Load(path)
			if err != nil {
				return userErr("reading back the published project config in %s: %v", path, err)
			}
			lc.TakeProjectKeys(fresh, moved)
		}
	}
	return nil
}

// movedProjectKeys is the project's top-level keys whose values differ.
func movedProjectKeys(old, doc []byte) []string {
	a, b := projectKeyTexts(old), projectKeyTexts(doc)
	var keys []string
	for k := range a {
		if _, ok := b[k]; !ok {
			keys = append(keys, k)
		}
	}
	for k, v := range b {
		if was, ok := a[k]; !ok || was != v {
			keys = append(keys, k)
		}
	}
	return keys
}

// keepNeverWritten puts back into project the derived keys the file already
// held (bucket_url for a fixture bucket, registry for the legacy images): no
// document carries them, and dropping one would change what the next read
// computes (R10). The retired grades go back too, for update to migrate. Each
// goes where it was (else at the end), re-rendered without the comments around
// it, so project is then no longer the document's bytes.
func keepNeverWritten(prev, project []byte) []byte {
	var doc yaml.Node
	if yaml.Unmarshal(prev, &doc) != nil || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return project
	}
	pm := doc.Content[0]
	out := project
	for i := 0; i+1 < len(pm.Content); i += 2 {
		// The retired grades stay in the file, unpublished, until update
		// migrates them: a publish that cut them would lose them.
		if k := pm.Content[i].Value; !localcfg.NeverWritten(k) && !retiredProjectKey(k) {
			continue
		}
		// Rendered bare: the comments around it stay where project has them.
		pm.Content[i].HeadComment, pm.Content[i].FootComment = "", ""
		for n := pm.Content[i+1]; n != nil; {
			n.FootComment = ""
			if len(n.Content) == 0 {
				break
			}
			n = n.Content[len(n.Content)-1]
		}
		rendered, err := yaml.Marshal(&yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", Content: []*yaml.Node{pm.Content[i], pm.Content[i+1]}})
		if err != nil {
			continue
		}
		// In the place it had, after the key before it: a write that moved it
		// would read as a change to the next converge.
		after := ""
		if i >= 2 {
			after = pm.Content[i-2].Value
		}
		next := insertPairAfter(out, after, rendered)
		if bytes.Equal(next, out) && retiredProjectKey(pm.Content[i].Value) && blockMapping(out) {
			// insertPairAfter keeps only what reads back as plain data; a grades
			// block that does not still holds what update migrates, so it goes
			// at the end as it is rather than being lost. Not after a flow
			// mapping: a reader ignores text after one.
			next = bytes.Clone(out)
			if len(next) > 0 && next[len(next)-1] != '\n' {
				next = append(next, '\n')
			}
			next = append(next, rendered...)
		}
		out = next
	}
	return out
}

// insertPairAfter puts a rendered top-level pair into data on the line after
// the pair whose key is after ("" for the top), or at the end when after is
// not there. The result must read back as data's values and the pair's; data
// comes back unchanged only when no placement does.
// blockMapping is whether data is one top-level mapping in block style.
func blockMapping(data []byte) bool {
	var doc yaml.Node
	return yaml.Unmarshal(data, &doc) == nil && len(doc.Content) == 1 &&
		doc.Content[0].Kind == yaml.MappingNode && doc.Content[0].Style&yaml.FlowStyle == 0
}

func insertPairAfter(data []byte, after string, pair []byte) []byte {
	lines := bytes.SplitAfter(data, []byte("\n"))
	var doc yaml.Node
	line := localcfg.ClosingCommentLine(lines) + 1 // appended: above the closing comment block
	if yaml.Unmarshal(data, &doc) == nil && len(doc.Content) == 1 && doc.Content[0].Kind == yaml.MappingNode && doc.Content[0].Style&yaml.FlowStyle == 0 {
		m := doc.Content[0]
		next := -1
		switch j := pairAt(m, after); {
		case after == "" && len(m.Content) > 0:
			next = 0
		case j >= 0 && j+2 < len(m.Content):
			next = j + 2
		}
		if next >= 0 && m.Content[next].Column == 1 && m.Content[next].Line >= 1 && m.Content[next].Line <= len(lines) {
			line = m.Content[next].Line
			// Above the next key's own comment lines, which stay with it.
			for line > 1 && bytes.HasPrefix(lines[line-2], []byte("#")) {
				line--
			}
		}
	}
	var out []byte
	inserted := false
	for k, l := range lines {
		if k == line-1 {
			if k == 0 && bytes.HasPrefix(l, []byte("\ufeff")) {
				out = append(out, "\ufeff"...)
				l = l[len("\ufeff"):]
			}
			if len(out) > 0 && out[len(out)-1] != '\n' && string(out) != "\ufeff" {
				out = append(out, '\n')
			}
			out = append(out, pair...)
			inserted = true
		}
		out = append(out, l...)
	}
	if !inserted {
		if len(out) > 0 && out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
		out = append(out, pair...)
	}
	// The result must read back as data's values and the pair's; else the pair
	// at the very end, else data re-rendered with it.
	var want map[string]any
	if yamledit.SafeDecode(func() error { return yaml.Unmarshal(data, &want) }) != nil ||
		yamledit.SafeDecode(func() error { return yaml.Unmarshal(pair, &want) }) != nil {
		return data
	}
	end := append(bytes.Clone(data), pair...)
	if len(data) > 0 && data[len(data)-1] != '\n' {
		end = append(append(bytes.Clone(data), '\n'), pair...)
	}
	for _, cand := range [][]byte{out, end, rerenderedWith(data, pair)} {
		var got map[string]any
		if cand != nil && yamledit.SafeDecode(func() error { return yaml.Unmarshal(cand, &got) }) == nil && localcfg.SameValues(got, want) {
			return cand
		}
	}
	return data
}

func rerenderedWith(data, pair []byte) []byte {
	var d, p yaml.Node
	if yaml.Unmarshal(data, &d) != nil || yaml.Unmarshal(pair, &p) != nil || len(d.Content) != 1 || len(p.Content) != 1 || d.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	d.Content[0].Style = 0
	d.Content[0].Content = append(d.Content[0].Content, p.Content[0].Content...)
	out, err := yaml.Marshal(&d)
	if err != nil {
		return nil
	}
	return out
}

// projectKeysMoved is whether a write changes a project key's value, not just
// the bytes it is spelled in.
func projectKeysMoved(old, doc []byte) bool {
	return len(movedProjectKeys(old, doc)) > 0
}

// setTopLevelKey sets one top-level key to node. A scalar is set in place when
// the splice reads back as the same value, which keeps the key's line and
// comments; any other value, and a scalar that would change type, replaces the
// key whole, appended at the end.
func setTopLevelKey(src []byte, key string, node *yaml.Node, text string) ([]byte, error) {
	if node.Kind == yaml.ScalarNode {
		if out, err := yamledit.SetScalar(src, []string{key}, node.Value); err == nil && topKeyTexts(out)[key] == text {
			return out, nil
		}
	}
	out := src
	if _, present := topKeyTexts(src)[key]; present {
		var err error
		if out, err = cutKey(src, []string{key}); err != nil {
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
	set := append(out[:len(out):len(out)], entry...)
	if projectKeyNodes(set)[key] != nil {
		return set, nil
	}
	// Text after a flow root is not read: the key goes in through a re-render,
	// of one whole document, so a second one is never dropped.
	var doc, more yaml.Node
	dec := yaml.NewDecoder(bytes.NewReader(out))
	if dec.Decode(&doc) != nil || !errors.Is(dec.Decode(&more), io.EOF) || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return nil, errNoReadBack
	}
	root := doc.Content[0]
	root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: key}, node)
	return renderedWithout(&doc, func([]string) bool { return false })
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
		if home, ok := localcfg.KeyHome(key); !ok || home != localcfg.HomeProject || localcfg.NeverWritten(key) {
			continue
		}
		if b, err := yaml.Marshal(n); err == nil {
			out[key] = strings.TrimSpace(string(b))
		}
	}
	return out
}
