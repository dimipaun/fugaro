package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"google.golang.org/api/option"
	"google.golang.org/api/storage/v1"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// configPin is what an update read at its plan: the generation and bytes of
// each published document, which its stages apply whatever is published after
// (R6). A document nobody published has generation 0.
type configPin struct {
	layerGen, projectGen int64
	layer, project       []byte
	// projectPulled: project is the generation this machine last pulled, not
	// the one the bucket holds, which is a newer version (R21).
	projectPulled bool
	lease         *infra.UpdateLease
}

type configPinKey struct{}

// publishedBatch is the batch block of the published project document, or why
// there is none to read.
type publishedBatch struct {
	block *localcfg.Batch
	why   string
}

// batchOptIn is the block whose opt-in this run acts on: the published one an
// update pinned, or setup and apply read (readBatchOptIn), so that a machine with a
// stale file moves neither the service's switch nor the compute root's grants, and
// this machine's own where none is published. why is a published document that could not be read.
func (e *initEngine) batchOptIn() (b *localcfg.Batch, why string) {
	if p := e.r.pubBatch; p != nil {
		return p.block, p.why
	}
	return e.lc.Batch, ""
}

func readPublishedBatch(d *cfgDoc, pin *configPin, a SharedAnchor) *publishedBatch {
	// What was pulled last may hold an opt-in that has since been withdrawn.
	if pin.projectPulled || pin.projectGen == 0 {
		return &publishedBatch{why: "the published project config" + publishedProjectWhy(checkProjectDocument(d.theirs, a))}
	}
	pub, err := parseProjectDoc(pin.project, a)
	if err != nil {
		return &publishedBatch{why: "the published project config" + publishedProjectWhy(err)}
	}
	return &publishedBatch{block: pub.Batch}
}

// readBatchOptIn reads the published opt-in for a door that pins nothing, which
// is setup and apply. An agent session's is in the view setProject read.
func (r *initRun) readBatchOptIn(ctx context.Context, lc *localcfg.Config) {
	if r.pubBatch != nil || lc == nil || fakeEndpointsOnGS(lc, lc.BucketURL()) {
		return
	}
	s, err := cfgSessionFor(ctx, lc)
	if err != nil {
		r.pubBatch = &publishedBatch{why: oneLineCLI(err.Error())}
		return
	}
	defer s.b.Close()
	d := s.project
	if d == nil {
		return
	}
	if r.agentPub != nil {
		d.theirs, d.exists, d.gen = r.agentData, true, r.agentGen
	} else if err := s.read(ctx, d); err != nil {
		r.pubBatch = &publishedBatch{why: oneLineCLI(err.Error())}
		return
	}
	if d.exists && d.gen != 0 {
		r.pubBatch = readPublishedBatch(d, &configPin{projectGen: d.gen, project: d.theirs}, s.anchor)
	}
}

func withConfigPin(ctx context.Context, p *configPin) context.Context {
	if p == nil {
		return ctx
	}
	return context.WithValue(ctx, configPinKey{}, p)
}

func configPinFrom(ctx context.Context) *configPin {
	p, _ := ctx.Value(configPinKey{}).(*configPin)
	return p
}

// pinMovedLine is what a publish says when the bucket moved past the pin: the
// update writes nothing and re-merges nothing, and the step stays owed (R27).
const pinMovedLine = "the project config changed in the bucket during this update, so yours was not published; run fugaro update again"

// pinMovedTodo is that step in the closing To do list.
const pinMovedTodo = "run `fugaro update` again: your project config change is not published"

// moveForward records the generation a publish just wrote as the pin.
func (p *configPin) moveForward(ctx context.Context, res projectPublishResult, warn func(string)) {
	if p == nil || !res.Written || res.Generation == 0 {
		return
	}
	p.projectGen, p.project = res.Generation, res.Merged
	if err := p.lease.Pin(ctx, map[string]int64{docProject: res.Generation}); err != nil && warn != nil {
		warn(fmt.Sprintf("the update lease does not record project generation %d: %v", res.Generation, err))
	}
}

// layerForward moves the layer pin onto what this update just published, so a
// later stage applies it and not the bytes the plan read.
func (p *configPin) layerForward(gen int64, data []byte) {
	if p != nil && p.layerGen != 0 && gen != 0 {
		p.layerGen, p.layer = gen, data
	}
}

// pinConfig reads both published documents once, at the update's plan, and
// refuses a document this machine changed against the bucket's (R6). A read
// that fails or a document that fails its checks is named and not pinned: the
// stages that read it say what is wrong, and the update is not the one to stop.
// In an agent session the project document is the view setProject read.
func (r *initRun) pinConfig(ctx context.Context) error {
	lc := r.lc
	if fakeEndpointsOnGS(lc, lc.BucketURL()) {
		return nil
	}
	s, err := cfgSessionFor(ctx, lc)
	if err != nil {
		r.pubBatch = &publishedBatch{why: oneLineCLI(err.Error())}
		r.warn("config generations not pinned: " + cappedLine(oneLineCLI(err.Error())))
		return nil
	}
	defer s.b.Close()
	pin := &configPin{lease: r.lease}
	pins := map[string]int64{}
	agent := agentMarker(os.Getenv, r.stdinTerminal()) != ""
	for _, d := range s.docs("") {
		if agent && d.name == docLayer {
			// The agent's bucket_url is its own: its stages read the layer as before.
			if data, err := agentReposRead(ctx, lc); err == nil {
				fillFromPublished(lc, data, 0)
			}
			continue
		}
		if d.name == docProject && r.agentPub != nil {
			d.theirs, d.exists, d.gen = r.agentData, true, r.agentGen
		} else if err := s.read(ctx, d); err != nil {
			if d.name == docProject {
				r.pubBatch = &publishedBatch{why: oneLineCLI(err.Error())}
			}
			r.warn("config generations not pinned: " + cappedLine(oneLineCLI(err.Error())))
			continue
		}
		if !d.exists || d.gen == 0 {
			continue
		}
		if err := r.pinDoc(ctx, s, d, pin); err != nil {
			return err
		}
		if d.name == docProject {
			r.pubBatch = readPublishedBatch(d, pin, s.anchor)
		}
		pins[d.name] = pinGen(pin, d.name)
	}
	maps.DeleteFunc(pins, func(_ string, g int64) bool { return g == 0 })
	r.pin = pin
	if len(pins) == 0 {
		return nil
	}
	r.res.ConfigGenerations = pins
	fmt.Fprintf(r.w, "config pinned: %s\n", pinWords(pins))
	if err := r.lease.Pin(ctx, pins); err != nil {
		var lost *infra.UpdateLeaseLostError
		if errors.As(err, &lost) {
			return err
		}
		r.warn(cappedLine(oneLineCLI(err.Error())))
	}
	if r.agentPub != nil {
		if keys := unpublishedProjectKeys(r.agentFile, r.agentPub); len(keys) > 0 {
			fmt.Fprintln(r.w, cappedLine(fmt.Sprintf("unpublished project keys (%s) wait for the owner's own fugaro update", conflictKeys(keys))))
		}
	}
	return nil
}

// fillFromPublished gives lc's entries the git provider the published repo
// settings state, where nothing on this machine states one. The settings are kept
// as any read of them keeps them, so a stage that loads the config again fills it
// the same way. They are not judged here: every reader of the cache parses them.
func fillFromPublished(lc *localcfg.Config, data []byte, gen int64) {
	if len(data) == 0 || localcfg.LayerProvider(os.Getenv, lc.Name, lc.GCPProject) != "" {
		return
	}
	_ = localcfg.SaveReposCache(os.Getenv, lc.Name, localcfg.SharedCacheEntry{GCPProject: lc.GCPProject, Bucket: "fugaro-runs-" + lc.GCPProject, Generation: gen, CheckedAt: time.Now(), YAML: string(data)})
	fillFromLayer(lc)
}

func pinGen(p *configPin, doc string) int64 {
	if doc == docLayer {
		return p.layerGen
	}
	return p.projectGen
}

func pinWords(pins map[string]int64) string {
	var out []string
	for _, doc := range []string{docLayer, docProject} {
		if g, ok := pins[doc]; ok {
			out = append(out, doc+" generation "+strconv.FormatInt(g, 10))
		}
	}
	return strings.Join(out, ", ")
}

// pinDoc judges one document read at d.gen and pins it when it is valid. A
// project document of a newer version is pinned at the generation this machine
// last pulled (R21). An owner's session also merges its working copy against
// the document, and a key changed on both sides refuses the update.
func (r *initRun) pinDoc(ctx context.Context, s *cfgSession, d *cfgDoc, pin *configPin) error {
	if d.name == docProject {
		if err := checkProjectDocument(d.theirs, s.anchor); err != nil {
			if !errors.Is(err, errProjectNewer) {
				r.warn("not pinned: the published project config" + publishedProjectWhy(err))
				return nil
			}
			base, known, rerr := s.base(ctx, d)
			if rerr != nil || !known {
				r.warn("the published project config " + err.Error() + "; none was pulled to apply")
				return nil
			}
			gen, _ := strconv.ParseInt(d.baseGen, 10, 64)
			pin.projectGen, pin.project, pin.projectPulled = gen, base, true
			r.warn("the published project config " + err.Error() + "; this update applies the generation last pulled")
			return nil
		}
	} else if err := s.check(d, d.theirs); err != nil {
		r.warn("not pinned: " + cappedLine(err.Error()))
		return nil
	}
	if d.name == docLayer {
		// Before the project config is compared: its entries leave out what this says.
		fillFromPublished(r.lc, d.theirs, d.gen)
	}
	if r.agentPub == nil {
		if _, err := s.planRead(ctx, r.withoutRosterClash(ctx, s, d), configmerge.Resolution{}, io.Discard); err != nil {
			var ce *pullConflictError
			if errors.As(err, &ce) {
				return userErr("%s", cappedLine(fmt.Sprintf("%s changed here and in the bucket (%s); run fugaro config pull", d.name, conflictKeys(ce.keys))))
			}
			// Anything else the merge refuses is this machine's own document, which
			// the stage that publishes it names; what was read is still the pin.
		}
	}
	if d.name == docLayer {
		pin.layerGen, pin.layer = d.gen, d.theirs
	} else {
		pin.projectGen, pin.project = d.gen, d.theirs
	}
	return nil
}

// rosterDecides is whether the installation has a roster, which settles
// rosterKeys later in the same update.
func rosterDecides(lc *localcfg.Config) bool { return lc.Budget != nil && lc.Budget.RTDBURL != "" }

// withoutRosterClash is d as the pin compares it: where the roster decides, a list
// of rosterKeys changed on both sides is no conflict, and refusing it would stop
// every later update, which is the run that settles it.
func (r *initRun) withoutRosterClash(ctx context.Context, s *cfgSession, d *cfgDoc) *cfgDoc {
	if d.name != docProject || !rosterDecides(r.lc) {
		return d
	}
	base, known, err := s.base(ctx, d)
	if err != nil || !known {
		return d // planRead names the fault, and takes the published side with no base
	}
	ours, err := s.workingCopy(d, base)
	if err != nil {
		return d
	}
	theirs, err := withRosterLists(ours, currentProject(d.theirs), allRosterKeys)
	if err != nil {
		return d
	}
	compared := *d
	compared.theirs = theirs
	return &compared
}

// readAgentView reads the project document of the default runs bucket for an
// agent session (R28). The bucket is the anchor's and never the file's
// bucket_url or runs_bucket, which the agent can edit; the client is the one
// that honours endpoints.storage, like the managed read's. found is false when
// the bucket holds no document.
func readAgentView(ctx context.Context, lc *localcfg.Config) (pub *localcfg.Config, gen int64, data []byte, found bool, err error) {
	bucket := "fugaro-runs-" + lc.GCPProject
	svc, err := agentViewStorage(ctx, lc)
	if err != nil {
		return nil, 0, nil, false, err
	}
	o, data, err := defaultBucketObject(ctx, svc, lc, infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil || o == nil {
		return nil, 0, nil, false, err
	}
	pub, err = parseProjectDoc(data, SharedAnchor{Name: lc.Name, GCPProject: lc.GCPProject, Bucket: bucket, ImageSource: lc.ImageSource})
	if err != nil {
		if errors.Is(err, errProjectNewer) {
			return nil, 0, nil, false, err
		}
		if errors.Is(err, localcfg.ErrOldJobShapes) {
			return nil, 0, nil, false, localcfg.ErrOldJobShapes
		}
		if old := new(config.OldNameError); errors.As(err, &old) {
			return nil, 0, nil, false, old
		}
		// The published text is unvalidated: no part of it is echoed.
		return nil, 0, nil, false, errors.New("it is invalid")
	}
	agentViewWriters.Store(bucket+"#"+strconv.FormatInt(o.Generation, 10), o.Metadata["fugaro-version"])
	return pub, o.Generation, data, true, nil
}

// agentViewWriters holds the fugaro-version of each generation readAgentView
// read, from the same object read, so the view asks no second call.
var agentViewWriters sync.Map

// agentViewWriter is the fugaro-version of a generation of lc's project
// document, "" when it is not known. A seam for tests.
var agentViewWriter = func(lc *localcfg.Config, gen int64) string {
	v, _ := agentViewWriters.Load("fugaro-runs-" + lc.GCPProject + "#" + strconv.FormatInt(gen, 10))
	s, _ := v.(string)
	return s
}

// keepMovedKeys is the keep of WithPublished for a document of gen: while the
// bucket's generation was written before moveRelease, or by a writer nobody
// can name, the view keeps the keys that release made shared from the file
// where the document lacks them (R17).
func keepMovedKeys(lc *localcfg.Config, gen int64) func(string) bool {
	if !writtenBeforeMove(agentViewWriter(lc, gen)) {
		return nil
	}
	return func(k string) bool { return movedKeys[k] }
}

// agentViewRead is a test seam over readAgentView, for the tests whose world has
// no storage to read.
var agentViewRead = readAgentView

// agentViewStorage is the storage client of the view's read. It honours
// endpoints.storage as every converge client does, and asks nothing of the
// other endpoints, so a fake world without them is not refused for it.
func agentViewStorage(ctx context.Context, lc *localcfg.Config) (*storage.Service, error) {
	e := lc.Endpoints
	if e.NoAuth && e.Storage == "" {
		return nil, errors.New("endpoints: no_auth is set but the storage endpoint is not")
	}
	opts, err := gcp.RetryReads(ctx, e.NoAuth, doctorAPIOpts(lc, "")...)
	if err != nil {
		return nil, err
	}
	return storage.NewService(ctx, append(opts, option.WithEndpoint(e.Storage))...)
}

// pullAgentView is the overlay setProject makes in a coding agent's session
// (D4105, R28): lc takes the project keys the owner published and keeps its own
// personal ones, in place, so the pointer every caller already holds is the
// view. A failed read is held for the door and the stage loop to refuse.
func (r *initRun) pullAgentView(lc *localcfg.Config) {
	if r.agentPub != nil && r.lc == lc {
		return // already overlaid in place: the file's own copy is the first one
	}
	r.agentPub, r.agentFile, r.agentData, r.agentGen, r.agentViewErr, r.agentNoDoc = nil, nil, nil, 0, nil, false
	if lc == nil || lc.GCPProject == "" || agentMarker(os.Getenv, r.stdinTerminal()) == "" {
		return
	}
	ctx := context.Background()
	if r.cmd != nil {
		ctx = r.cmd.Context()
	}
	fillFromLayer(lc)
	pub, gen, data, found, err := agentViewRead(ctx, lc)
	switch {
	case err != nil:
		r.agentViewErr = viewReadErr(err, "run it in your own terminal")
	case !found:
		r.agentNoDoc = true
	default:
		file := *lc
		r.agentFile, r.agentPub, r.agentData, r.agentGen = &file, pub, data, gen
		*lc = *lc.WithPublished(pub, keepMovedKeys(lc, gen))
		noteAgentAddress(&file, lc, r.screen)
	}
}

// viewReadErr refuses an unreadable view in one line of at most 140 characters:
// the cause is cut, never the fix.
func viewReadErr(err error, fix string) error {
	head, tail := "the published project config could not be read (", "); "+fix
	room := 140 - len(head) - len(tail)
	cause := []rune(oneLineCLI(err.Error()))
	if len(cause) > room {
		cause = append(cause[:room-3], '.', '.', '.')
	}
	return userErr("%s%s%s", head, string(cause), tail)
}

// agentPolicyView builds an agent session's node from the project keys the owner
// published, in place, and names its own unpublished ones (D4104, D4105).
func agentPolicyView(ctx context.Context, lc *localcfg.Config, w io.Writer) error {
	if lc.GCPProject == "" {
		return nil
	}
	fillFromLayer(lc)
	pub, gen, _, found, err := agentViewRead(ctx, lc)
	if err != nil {
		return viewReadErr(err, "run it in your own terminal")
	}
	if !found {
		return nil
	}
	if keys := unpublishedProjectKeys(lc, pub); len(keys) > 0 {
		fmt.Fprintln(w, cappedLine(fmt.Sprintf("unpublished project keys (%s) wait for the owner's fugaro apply", conflictKeys(keys))))
	}
	file := *lc
	*lc = *lc.WithPublished(pub, keepMovedKeys(lc, gen))
	noteAgentAddress(&file, lc, func() io.Writer { return os.Stderr })
	return nil
}

// unpublishedProjectKeys names the project keys the file holds that differ from
// the published document: the agent's own, waiting for the owner.
func unpublishedProjectKeys(file, pub *localcfg.Config) []string {
	a, err1 := file.Marshal()
	b, err2 := pub.Marshal()
	if err1 != nil || err2 != nil {
		return nil
	}
	ta, tb := projectKeyTexts(a), projectKeyTexts(b)
	var keys []string
	for k, v := range ta {
		if k != "version" && tb[k] != v {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	return keys
}

// agentMinimalWrite is the local config an agent session writes: the file's own
// bytes with only the keys this stage changed against the pulled view set (R28),
// so the agent's unpublished project keys stay in the file for the owner.
func (r *initRun) agentMinimalWrite(old, next []byte) ([]byte, error) {
	cur, err := localcfg.ParseJoined(old)
	if err != nil {
		return nil, userErr("%v", err)
	}
	fillFromLayer(cur) // so the base strips what next (a filled config's text) strips
	base, err := r.agentViewOf(cur).Marshal()
	if err != nil {
		return nil, err
	}
	have, want, nodes := topKeyTexts(base), topKeyTexts(next), projectKeyNodes(next)
	viewNodes, fileNodes := projectKeyNodes(base), projectKeyNodes(old)
	out := old
	for _, key := range slices.Sorted(maps.Keys(want)) {
		if have[key] == want[key] {
			continue
		}
		node := keepFileEntries(nodes[key], viewNodes[key], fileNodes[key])
		if out, err = setTopLevelKey(out, key, node, want[key]); err != nil {
			return nil, userErr("writing %s: %v", key, err)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(have)) {
		if _, kept := want[key]; kept {
			continue
		}
		if out, err = cutKey(out, []string{key}); err != nil {
			return nil, userErr("removing %s: %v", key, err)
		}
	}
	return out, nil
}

// keepFileEntries is the node agentMinimalWrite writes for one changed member:
// the stage's own node with the entries the file holds that the pulled view does
// not, so a mapping the run changed — repos among them — keeps the agent's
// unpublished ones (R28). A node that is not a mapping, and one the file adds
// nothing to, is answered as it is.
func keepFileEntries(stage, view, file *yaml.Node) *yaml.Node {
	if stage == nil || stage.Kind != yaml.MappingNode || file == nil || file.Kind != yaml.MappingNode {
		return stage
	}
	seen := map[string]bool{}
	if view != nil && view.Kind == yaml.MappingNode {
		for i := 0; i+1 < len(view.Content); i += 2 {
			seen[view.Content[i].Value] = true
		}
	}
	for i := 0; i+1 < len(stage.Content); i += 2 {
		seen[stage.Content[i].Value] = true
	}
	var kept []*yaml.Node
	for i := 0; i+1 < len(file.Content); i += 2 {
		if !seen[file.Content[i].Value] {
			kept = append(kept, file.Content[i], file.Content[i+1])
		}
	}
	if len(kept) == 0 {
		return stage
	}
	out := *stage
	out.Content = append(slices.Clone(stage.Content), kept...)
	return &out
}

// topKeyTexts maps every top-level key of a document, whatever its class, to
// its value as text.
func topKeyTexts(data []byte) map[string]string {
	out := map[string]string{}
	for key, n := range projectKeyNodes(data) {
		if b, err := yaml.Marshal(n); err == nil {
			out[key] = strings.TrimSpace(string(b))
		}
	}
	return out
}
