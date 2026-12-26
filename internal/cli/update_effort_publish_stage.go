package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// effortHeldInUpdate is the hold the policy stage runs under: the images and
// the credentials service are replaced after it, so a craft effort is the
// effort stage's to publish once they are.
const effortHeldInUpdate = "the images and the credentials service move after the policy"

const effortPublishWhat = "this puts the local config's craft efforts, limits, model lists, test selector and effort-only engines on the published policy"

// statesEffort is whether the local config writes any member the hold covers: a
// craft effort, output limit (R9) or model list, or the test-selector craft. A config with
// none never reads the cloud.
func statesEffort(lc *localcfg.Config) bool {
	if lc.Crafts.TestSelector != (config.Craft{}) {
		return true
	}
	for _, name := range config.CraftNames {
		if c := lc.Crafts.Of(name); c.Effort != "" || c.MaxOutputTokens != 0 || c.Models != "" {
			return true
		}
	}
	for _, e := range lc.Engines {
		for _, c := range e.Crafts {
			if c.Effort != "" {
				return true
			}
		}
	}
	return false
}

// effortHold is why a craft effort, output limit or model list may not reach the node yet, "" when it may:
// a catalog image built by an older release, or a credentials service that runs
// one, refuses a node that carries it. An image whose release is unknown is not
// older (the catalog stage names what it could not judge).
func effortHold(ctx context.Context, st *imagesStage) string {
	ver := releaseVersion()
	if ver == "" {
		// A development build never moves the service, so an older one keeps
		// refusing the node.
		return credentialsDevBuildHeld
	}
	if rel, _, ok := installationServiceRelease(st.e.lc); ok {
		if imagePredates(rel, ver) {
			return fmt.Sprintf("the credentials service runs %s", rel)
		}
	} else if _, named := installationServiceImageOf(st.e.lc); named {
		st.e.r.warn("could not read the credentials service release from its image; publishing it anyway")
	}
	if set := st.staleCatalog(ctx, false); set.any() {
		return fmt.Sprintf("%d catalog %s this release", len(set.entries), plural(len(set.entries), "image predates", "images predate"))
	}
	return ""
}

// decideEffortHold settles the hold for a publish made outside the update's own
// stages (`project policy publish`, `config publish`), which every node publish
// shares through publishedCrafts and publishedEngines. A hold already settled
// by the caller stands.
func decideEffortHold(ctx context.Context, lc *localcfg.Config) {
	if _, decided := lc.EffortHold(); decided {
		return
	}
	why := ""
	if statesEffort(lc) {
		why = effortHold(ctx, &imagesStage{e: &initEngine{lc: lc, r: &initRun{o: &initOptions{}, w: io.Discard}}})
	}
	lc.SetEffortHold(why)
}

// effortPublishPlan is one read of the node and what this run would change in
// it: only the crafts' and the engines' efforts and the crafts' limits and lists, never the members the policy
// stage and the stages after it own.
type effortPublishPlan struct {
	lc      *localcfg.Config
	db      *rtdb.Client
	etag    string
	raw     json.RawMessage
	why     string
	crafts  *config.Crafts
	engines config.Engines
	body    []byte
	wroteIt bool
}

func (p *effortPublishPlan) owed() bool { return p.body != nil }

// effortPublishSkip is a reason this run leaves the node as it is.
type effortPublishSkip struct {
	reason string
	undone bool
}

func (e *effortPublishSkip) Error() string { return e.reason }

// effortPublishStage puts the local config's craft efforts on the node once the
// catalog and the credentials stages have made every reader current: an older
// reader refuses a node that carries one (D4644), so the policy stage holds
// them back and this is the only point of an update at which they go out.
//
// It is a patch of two members under the ETag it read, not a second run of the
// policy stage: that stage rebuilds the node from the config, which would put
// back what the stages after it took off.
type effortPublishStage struct {
	e *initEngine
	p *effortPublishPlan
	// said holds the engines already named: an update reads the node more
	// than once, and a repeated warning draws a second, counted line.
	said map[string]bool
}

func newEffortPublishStage(e *initEngine) *effortPublishStage { return &effortPublishStage{e: e} }

func (effortPublishStage) Name() string    { return initflow.EffortPublish }
func (effortPublishStage) SelfConfirming() {}

func (effortPublishStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.EffortPublish, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}
}

func (s *effortPublishStage) read(ctx context.Context) (*effortPublishPlan, error) {
	lc := s.e.lc
	if !statesEffort(lc) {
		return nil, &effortPublishSkip{reason: "no craft effort, output limit, model list or test selector craft in the local config"}
	}
	if agentMarker(os.Getenv, s.e.r.stdinTerminal()) != "" {
		return nil, &effortPublishSkip{reason: credentialsSessionHeld, undone: true}
	}
	if why := rulesUnavailable(lc); why != "" {
		return nil, &effortPublishSkip{reason: why, undone: true}
	}
	lc, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, err
	}
	if why := budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "this stage publishes no effort there", s.e.r.o.doorProgram()); why != "" {
		return nil, &effortPublishSkip{reason: why, undone: true}
	}
	etag, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, &effortPublishSkip{reason: "no policy is published"}
	}
	node, ok, err := projectpolicy.Decode(raw)
	if err != nil || !ok || node == nil {
		// The preview reads a node the policy stage has not yet migrated.
		return nil, &effortPublishSkip{reason: "the published policy is another version: the policy stage rewrites it first"}
	}
	for _, name := range slices.Sorted(maps.Keys(lc.Engines)) {
		// An edit down to efforts reads the same as another machine's model,
		// so the models stay and the person is told (D5160). An engine this
		// stage itself added has none to keep.
		if ne, onNode := node.Engines[name]; onNode && effortOnlyEngine(lc.Engines[name]) && !effortOnlyEngine(ne) && !s.said[name] {
			if s.said == nil {
				s.said = map[string]bool{}
			}
			s.said[name] = true
			s.e.r.warn(fmt.Sprintf("engine %s keeps its published models; replace them with `%s engines set`", name, selfCommand()))
		}
	}
	p := &effortPublishPlan{lc: lc, db: db, etag: etag, raw: raw}
	p.why = effortHold(ctx, s.e.images)
	lc.SetEffortHold(p.why)
	crafts, engines := effortsOnto(node, publishedCrafts(lc, node), publishedEnginesCatalog(lc, node))
	if p.why != "" {
		return p, nil
	}
	p.crafts, p.engines = crafts, engines
	body := []byte(raw)
	if crafts != nil && !sameEncoding(crafts, node.Crafts) {
		if body, err = patchPolicyJSON(body, "crafts", crafts); err != nil {
			return nil, userErr("writing the crafts' efforts, limits and lists into %s: %v", projectpolicy.PathShared(), err)
		}
		p.body = body
	}
	if engines != nil && !sameEncoding(engines, node.Engines) {
		if body, err = patchPolicyJSON(body, "engines", engines); err != nil {
			return nil, userErr("writing the engines' efforts into %s: %v", projectpolicy.PathShared(), err)
		}
		p.body = body
	}
	if p.body != nil {
		// The next update reads the node strictly and refuses a craft whose
		// model no entry routes, so it is never written.
		after, err := decodedNode(p.body)
		if err != nil {
			return nil, userErr("the policy this stage would write does not read back: %v; nothing was written", err)
		}
		if problems, _ := after.ModelRoutingProblems(); len(problems) > 0 {
			return nil, &effortPublishSkip{reason: enginesLine(problems[0].Path+": "+problems[0].Message, "; fix it with fugaro routing"), undone: true}
		}
	}
	if p.body != nil && (!s.e.r.stdinTerminal() || s.e.r.cmd != nil && boolFlag(s.e.r.cmd, "json")) {
		after, err := decodedNode(p.body)
		if err != nil || len(policyLooseningBetween(node, after, lc)) > 0 {
			return nil, &effortPublishSkip{reason: "a raised craft effort or limit, a model list, a new engine or a test selector change needs a terminal: run " + selfCommand() + " update at one", undone: true}
		}
	}
	return p, nil
}

func publishedEnginesCatalog(lc *localcfg.Config, node *projectpolicy.Policy) config.Engines {
	cat, _ := publishedEngines(lc, node)
	return cat
}

func sameEncoding(a, b any) bool {
	x, _ := json.Marshal(a)
	y, _ := json.Marshal(b)
	return string(x) == string(y)
}

// effortsOnto is the node's crafts and engines with only the efforts, and the
// crafts' output limits and model lists, taken from the published merge (want): a
// model or an access in want that the node does not carry yet is the policy
// stage's to publish, so none of it is copied, nor a list of another model's.
// The test-selector craft is the exception:
// the policy stage holds its whole block, so it is taken whole. So is an engine
// of efforts alone the node lacks: the policy stage leaves it out under the hold.
func effortsOnto(node *projectpolicy.Policy, want *config.Crafts, wantEngines config.Engines) (*config.Crafts, config.Engines) {
	var crafts *config.Crafts
	if want != nil {
		out := config.Crafts{}
		if node.Crafts != nil {
			out = *node.Crafts
		}
		for _, name := range config.CraftNames {
			w, c := want.Of(name), out.Of(name)
			if w.Effort != "" {
				c.Effort = w.Effort
			}
			if w.MaxOutputTokens != 0 {
				c.MaxOutputTokens = w.MaxOutputTokens
			}
			if w.Models != "" && w.Model == c.Model {
				c.Models = w.Models
			}
			if name == config.CraftTestSelector && w != (config.Craft{}) {
				c = w
			}
			out = withCraft(out, name, c)
		}
		if out != (config.Crafts{}) {
			crafts = &out
		}
	}
	var engines config.Engines
	if len(node.Engines) > 0 {
		engines = make(config.Engines, len(node.Engines))
		for name, ne := range node.Engines {
			if we, ok := wantEngines[name]; ok {
				cs := maps.Clone(ne.Crafts)
				for cn, wc := range we.Crafts {
					if wc.Effort == "" {
						continue
					}
					if cs == nil {
						cs = map[string]config.Craft{}
					}
					c := cs[cn]
					c.Effort = wc.Effort
					cs[cn] = c
				}
				ne.Crafts = cs
			}
			engines[name] = ne
		}
	}
	for name, we := range wantEngines {
		if _, onNode := node.Engines[name]; onNode || !effortOnlyEngine(we) {
			continue
		}
		if engines == nil {
			engines = config.Engines{}
		}
		engines[name] = we
	}
	return crafts, engines
}

func (s *effortPublishStage) skipOf(err error) (*effortPublishSkip, bool) {
	var skip *effortPublishSkip
	return skip, errors.As(err, &skip)
}

func (s *effortPublishStage) Check(ctx context.Context) (initflow.Status, error) {
	p, err := s.read(ctx)
	if skip, ok := s.skipOf(err); ok {
		return initflow.Status{State: initflow.Skipped, Detail: skip.reason, Undone: skip.undone}, nil
	}
	if err != nil {
		return initflow.Status{}, err
	}
	switch {
	case p.why != "":
		return initflow.Status{State: initflow.Skipped, Detail: "craft efforts, limits, model lists and the test selector stay local: " + p.why + "; they publish once it clears"}, nil
	case p.owed():
		return initflow.Status{State: initflow.Todo, Detail: "the local config's craft efforts, limits, model lists, test selector or an effort-only engine are not on the published policy"}, nil
	}
	return initflow.Status{State: initflow.Done, Detail: "the published policy carries the craft efforts, limits, model lists, test selector and effort-only engines"}, nil
}

func (s *effortPublishStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	p, err := s.read(ctx)
	if skip, ok := s.skipOf(err); ok {
		return initflow.Plan{NothingToDo: true, Detail: skip.reason}, nil
	}
	if err != nil {
		return initflow.Plan{}, err
	}
	if !p.owed() {
		return initflow.Plan{NothingToDo: true}, nil
	}
	return initflow.Plan{Detail: "publish the local config's craft efforts, limits, model lists and test selector"}, nil
}

func (s *effortPublishStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	p, err := s.read(ctx)
	if skip, ok := s.skipOf(err); ok {
		return initflow.Outcome{Detail: skip.reason}, nil
	}
	if err != nil {
		return initflow.Outcome{}, err
	}
	if !p.owed() {
		return initflow.Outcome{}, nil
	}
	cmd := s.e.r.cmd
	if err := s.e.r.asking(func() error {
		return confirmOwnWrite(cmd, p.lc, s.e.r.conditions(), s.e.r.gateStandsIn(), env.Yes, effortPublishWhat)
	}); err != nil {
		return initflow.Outcome{}, err
	}
	if err := p.db.PutIfMatch(ctx, projectpolicy.PathShared(), p.etag, json.RawMessage(p.body)); err != nil {
		if errors.Is(err, rtdb.ErrPrecondition) {
			return initflow.Outcome{Detail: fmt.Sprintf("the policy at %s changed during this update, so no effort, limit or list was published: run %s again", projectpolicy.PathShared(), selfCommand()+" update")}, nil
		}
		return initflow.Outcome{}, dbErr(p.lc, err, true)
	}
	p.wroteIt, s.p = true, p
	if err := recordPatchedGeneration(ctx, cmd.OutOrStdout(), p.db, p.lc, s.e.path, p.etag, p.body); err != nil {
		return initflow.Outcome{}, err
	}
	return initflow.Outcome{Changed: true, Detail: "published the craft efforts, limits, model lists and test selector"}, nil
}

func (s *effortPublishStage) Verify(ctx context.Context) error {
	if s.p == nil || !s.p.wroteIt {
		return nil
	}
	_, found, raw, err := readPolicyNode(ctx, s.p.db, s.p.lc)
	if err != nil {
		return err
	}
	if !found {
		return errors.New("the policy node is gone, though this run rewrote it")
	}
	node, ok, err := projectpolicy.Decode(raw)
	if err != nil || !ok {
		return fmt.Errorf("reading back the policy node (found=%v): %v", ok, err)
	}
	if s.p.crafts != nil && !sameEncoding(s.p.crafts, node.Crafts) || s.p.engines != nil && !sameEncoding(s.p.engines, node.Engines) {
		return errors.New("the policy node does not carry the efforts, limits and lists this run wrote")
	}
	return nil
}
