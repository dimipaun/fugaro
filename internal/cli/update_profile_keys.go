package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// update_profile_keys.go is plan task P2 of docs/job-model (F8): the retired
// job shape keys — secrets, allow_repos, claude_accounts, timeout_class — taken
// out of the published policy in place, with no version bump, so a run and a
// service of the release behind keep reading the node.
//
// It is a tail step and not a stage: it runs after the converge, over the node
// this run leaves behind, so a node an earlier release published with the keys
// loses them in place. It is the shape rewriteLayerRouting has (update_layer_routing.go):
// one reader against the node's own bytes, one guarded write, and no state of it
// may fail the update (the HARD RULE).
//
// job-model P4 added `provider` to the keys (config.RetiredJobShapeKeys),
// and removeUnnamedForgeDefaults, below, takes out the per-forge default
// job shapes it made necessary.
//
// removeRetiredLocalJobShapeKeys, below, is job-model P5: the same keys out of
// this machine's local config, which P2 left in place.

// The step's line and warnings, each a constant because a person reads them.
const (
	// jobShapeKeysStep is the name the step's own line is reported under.
	jobShapeKeysStep = "Removing retired policy keys"
	// jobShapeKeysLine is what a run that removed some says.
	jobShapeKeysLine = "removed %s from the published policy: no run of this release reads them"
	// localJobShapeKeysLine is what a run that removed some from the local
	// config says.
	localJobShapeKeysLine = "removed %s from the local config's job_shapes: no run reads them (backup at %s)"
	// localJobShapeKeysWarn is that removal's failure: the keys stay, ignored.
	localJobShapeKeysWarn = "the local config's job shapes keep %s, ignored: %s; no action needed"
	// jobShapeKeysWarn is the read's failure: the node still writes the keys.
	jobShapeKeysWarn = "the policy still writes %s, ignored: %s; no action needed"
	// jobShapeKeysWriteWarn is the write's failure. It may name a forge default,
	// which stays a live job shape, so it does not say "ignored".
	jobShapeKeysWriteWarn = "the policy still writes %s: writing it failed (%s); no action needed"
	// jobShapeKeysRecordWarn is the generation record's failure, after the write
	// landed: the removal stands and an update records the generation.
	jobShapeKeysRecordWarn = "removed %s from every job shape, but recording the generation failed (%s): fix that and run `fugaro update` again"
	// jobShapeKeysAgentWarn is a coding agent's session, which makes no cloud
	// writes; the command is interpolated so no message names it literally.
	jobShapeKeysAgentWarn = "the policy still writes %s: a coding agent's session makes no cloud writes. Run `%s update` in your own terminal"
)

// jobShapeKeysNames is config.RetiredJobShapeKeys as one person reads them.
func jobShapeKeysNames() string { return strings.Join(config.RetiredJobShapeKeys, ", ") }

// removeRetiredJobShapeKeys is the step: the retired job shape keys out of the
// published node, in place and undated. It asks nothing, it is the update
// door's alone, and it warns where it cannot write rather than failing the
// update — the keys it could not remove are ones this release still reads.
//
// It is a migration-only write that asks no role, as withoutEdit is: what it
// writes differs from what it read only by withoutRetiredJobShapeKeys' removals
// (TestUpdateRetiredJobShapeKeysWriteNothingElse), so it never carries an edit.
func (e *initEngine) removeRetiredJobShapeKeys(ctx context.Context) {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || o.planOnly || o.forget || o.printVars {
		return
	}
	// A project with no shared budget backend has no published node to rewrite:
	// the node is the database's, and doctor's policy-published check is where
	// the missing backend is said.
	if e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		r.warn(fmt.Sprintf(jobShapeKeysWarn, jobShapeKeysNames(), safetext.FieldErr(err)))
		return
	}
	// The one ownership question every writer into that database asks, before
	// anything is read out of it or written into it (budgetDBUnadopted): a
	// database that is not this installation's is not this step's to change.
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the policy was left as it is", selfCommand()+" update"); why != "" {
		r.warn(why)
		return
	}
	etag, found, raw, err := readPolicyNode(ctx, db, e.lc)
	if err != nil {
		r.warn(fmt.Sprintf(jobShapeKeysWarn, jobShapeKeysNames(), safetext.FieldErr(err)))
		return
	}
	if !found {
		return
	}
	out, removed, err := withoutRetiredJobShapeKeys(raw, e.forgeDefaultsGone)
	if err != nil {
		r.warn(fmt.Sprintf(jobShapeKeysWarn, jobShapeKeysNames(), safetext.FieldErr(err)))
		return
	}
	// Nothing to say on the second run over this installation: the node carries
	// none of the keys, so the step is a silent no-op after the removal.
	if len(removed) == 0 {
		return
	}
	names := strings.Join(removed, ", ")
	// Then the session: this step rewrites the published node, which is a cloud
	// write, and a coding agent's session makes none. The keys the node really
	// wrote are what the warning names — this release still reads them, so a
	// step that left them is not silent about it.
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" {
		r.warn(fmt.Sprintf(jobShapeKeysAgentWarn, names, selfCommand()))
		return
	}
	if err := db.PutIfMatch(ctx, projectpolicy.PathShared(), etag, out); err != nil {
		r.warn(fmt.Sprintf(jobShapeKeysWriteWarn, names, safetext.FieldErr(err)))
		return
	}
	// The write bumps the node's generation, and this machine's file records the
	// generation it was written from: a record left at the policy stage's own
	// generation — the one it read before this step rewrote the node — is a
	// difference the next update would report and record, a step that changes
	// nothing (`rewriteTheLayer` records its own write for the same reason). The
	// removal stands whatever the record does, so a failure here is a warning.
	if err := recordPatchedGeneration(ctx, r.w, db, e.lc, e.path, etag, out); err != nil {
		r.warn(fmt.Sprintf(jobShapeKeysRecordWarn, names, safetext.FieldErr(err)))
		return
	}
	fmt.Fprintf(r.w, jobShapeKeysLine+"\n", names)
}

// withoutRetiredJobShapeKeys is the node raw with every retired job shape key and
// every job shape of gone taken out, and the names of what went.
func withoutRetiredJobShapeKeys(raw json.RawMessage, gone []string) (json.RawMessage, []string, error) {
	out, removed, err := projectpolicy.RemoveRetiredJobShapeKeys(raw)
	if err != nil {
		return nil, nil, err
	}
	out, names, err := projectpolicy.RemoveJobShapes(out, gone)
	if err != nil {
		return nil, nil, err
	}
	for _, name := range names {
		removed = append(removed, "job_shapes."+name)
	}
	return out, removed, nil
}

// removeRetiredLocalJobShapeKeys is job-model P5's half of this step: the same
// retired keys out of every job shape of this machine's local config, in place.
// The loader already ignores them (config.RetiredJobShapeKeys), so the file
// is rewritten only so that it says what is read; a failure leaves them there,
// still ignored, and never fails the update.
func (e *initEngine) removeRetiredLocalJobShapeKeys() {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || e.lc == nil || e.path == "" {
		return
	}
	cur, err := localcfg.ReadConfigFile(e.path)
	if err != nil {
		return
	}
	pairs := retiredLocalJobShapeKeys(cur)
	if len(pairs) == 0 {
		return
	}
	var keys []string
	for _, k := range config.RetiredJobShapeKeys {
		if slices.ContainsFunc(pairs, func(p [2]string) bool { return p[1] == k }) {
			keys = append(keys, k)
		}
	}
	names := strings.Join(keys, ", ")
	if o.planOnly {
		r.warn(fmt.Sprintf(localJobShapeKeysWarn, names, "--plan-only writes nothing"))
		return
	}
	out := cur
	for _, p := range pairs {
		next, err := yamledit.RemoveKey(out, []string{"job_shapes", p[0], p[1]})
		if yamledit.ReasonOf(err) == yamledit.ReasonFlowCollection {
			next, err = rewriteFlowProfile(out, p[0])
		}
		if err != nil {
			r.warn(fmt.Sprintf(localJobShapeKeysWarn, names, oneLineCLI(err.Error())))
			return
		}
		out = next
	}
	backup, err := backupConfigFile(e.path, time.Now())
	if err == nil {
		err = localcfg.WriteConfigFile(e.path, out)
	}
	if err != nil {
		r.warn(fmt.Sprintf(localJobShapeKeysWarn, names, oneLineCLI(err.Error())))
		return
	}
	// The run's later write builds on e.old: left stale, it would take the
	// file as changed behind its back.
	e.reloadOld()
	fmt.Fprintf(r.w, localJobShapeKeysLine+"\n", names, backup)
}

// rewriteFlowProfile writes a job shape spelled as a flow mapping again as a block
// of the two keys a job shape still has: yamledit does not splice inside a flow
// collection, and those two are all a job shape the loader accepts can hold
// beside the retired keys, so nothing but the flow's own spelling is lost.
func rewriteFlowProfile(src []byte, name string) ([]byte, error) {
	lc, err := localcfg.ParseJoined(src)
	if err != nil {
		return src, err
	}
	pr := lc.JobShapes[name]
	out, err := yamledit.RemoveKey(src, []string{"job_shapes", name})
	kept := false
	for _, kv := range [][2]string{{"cpu", strconv.Itoa(pr.CPU)}, {"memory", pr.Memory}} {
		if err != nil {
			return src, err
		}
		if kv[1] != "" && kv[1] != "0" {
			out, err = yamledit.SetScalar(out, []string{"job_shapes", name, kv[0]}, kv[1])
			kept = true
		}
	}
	if err == nil && !kept {
		// A job shape of retired keys alone still names a job shape a workflow may select.
		out, err = yamledit.SetEmptyMapping(out, []string{"job_shapes", name})
	}
	if err != nil {
		return src, err
	}
	return out, nil
}

// retiredLocalJobShapeKeys is every (job shape, key) pair of the document's
// job_shapes block that holds a retired key, in the file's order. The struct no
// longer carries them, so they are read off the YAML itself.
func retiredLocalJobShapeKeys(src []byte) [][2]string {
	var root yaml.Node
	if yaml.Unmarshal(src, &root) != nil || len(root.Content) == 0 {
		return nil
	}
	doc := root.Content[0]
	var profiles *yaml.Node
	for i := 0; i+1 < len(doc.Content); i += 2 {
		if doc.Content[i].Value == "job_shapes" {
			profiles = doc.Content[i+1]
		}
	}
	if profiles == nil || profiles.Kind != yaml.MappingNode {
		return nil
	}
	var out [][2]string
	for i := 0; i+1 < len(profiles.Content); i += 2 {
		pr := profiles.Content[i+1]
		if pr.Kind != yaml.MappingNode {
			continue
		}
		for j := 0; j+1 < len(pr.Content); j += 2 {
			if k := pr.Content[j].Value; slices.Contains(config.RetiredJobShapeKeys, k) {
				out = append(out, [2]string{profiles.Content[i].Value, k})
			}
		}
	}
	return out
}

// forgeDefaultKeptLine is the line for a per-forge default a workflow still
// names: it stays until those workflows name another job shape.
const forgeDefaultKeptLine = "kept job_shapes.%s: named by %s; no action needed"

// forgeDefaultBusyLine is said for a forge default kept because a run may still
// be on its job; it harms nothing, and any later update removes it.
const forgeDefaultBusyLine = "kept job_shapes.%s: %s; no action needed"

// removeUnnamedForgeDefaults is job-model P4's: a per-forge default job shape
// (`standard-<provider>`, D2310) out of the local config when no workflow of
// the project names it. A job shape serves every forge now, so `standard` is the
// default of every repository and the other one is a second job nobody chose.
//
// Which workflows name it is read from each enrolled repository's default
// branch, never a checkout: a repository that cannot be read may name it, so
// the job shape is kept and the unread repository named. The node loses the
// same job shapes in the tail step (removeRetiredJobShapeKeys), which a publish
// does not do: job shapes are no member the policy stage compares.
// It returns what it removed from the local config, so the caller can put it
// back.
func (e *initEngine) removeUnnamedForgeDefaults(ctx context.Context) map[string]config.JobShape {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || e.lc == nil {
		return nil
	}
	var defaults []string
	for _, p := range config.Providers {
		name := projectpolicy.DefaultJobShapeName + "-" + p
		_, local := e.lc.JobShapes[name]
		published := false
		if node := o.publishedPolicy; node != nil {
			_, published = node.JobShapes[name]
		}
		if local || published {
			defaults = append(defaults, name)
		}
	}
	if len(defaults) == 0 {
		return nil
	}
	views, unexpanded := enrolledRepos(ctx, enrolledIn{LC: e.lc, Reads: &e.reposState, ExtraPaths: updateExtraPaths, InRun: true, PublishedLayer: true})
	users := forgeDefaultUsers(views, defaults)
	// A pattern nobody expanded is repositories nobody read, which may name it.
	for _, pat := range unexpanded {
		for _, name := range defaults {
			users[name] = append(users[name], pluginwire.Printable(pat)+" (unread)")
		}
	}
	var live []infra.LiveProjectJob
	liveWhy := ""
	if e.c == nil {
		if c, err := newInitClients(ctx, e.lc); err != nil {
			liveWhy = "its jobs could not be read"
		} else {
			e.c = c
		}
	}
	for _, list := range []func(context.Context, *infra.Clients, string, string) ([]infra.LiveProjectJob, bool, string){infra.LiveProfileJobs, infra.LiveProjectJobs} {
		if liveWhy != "" {
			break
		}
		jobs, answered, _ := list(ctx, e.c, r.gcpProject, e.lc.Region)
		if !answered {
			liveWhy = "its jobs could not be read"
		}
		live = append(live, jobs...)
	}
	removed := map[string]config.JobShape{}
	for _, name := range defaults {
		if len(users[name]) > 0 {
			r.warn(fmt.Sprintf(forgeDefaultKeptLine, name, nameList(users[name], withheldLineMax-len(forgeDefaultKeptLine)-len(name))))
			continue
		}
		why := liveWhy
		if why == "" {
			why = e.forgeDefaultBusy(ctx, name, live)
		}
		if why != "" {
			r.warn(fmt.Sprintf(forgeDefaultBusyLine, name, why))
			continue
		}
		e.forgeDefaultsGone = append(e.forgeDefaultsGone, name)
		if pr, ok := e.lc.JobShapes[name]; ok {
			removed[name] = pr
			delete(e.lc.JobShapes, name)
		}
	}
	return removed
}

// forgeDefaultBusy is why a forge default stays while a run may be on one of
// its jobs, "" when none is: the credentials service re-reads the node's
// job shapes on every call, so removing the job shape would refuse that run's next
// call. A read that fails keeps it too.
func (e *initEngine) forgeDefaultBusy(ctx context.Context, name string, live []infra.LiveProjectJob) string {
	for _, j := range live {
		if j.Profile != name {
			continue
		}
		busy, read, _ := infra.JobInFlight(ctx, e.c, e.r.gcpProject, j.Region, j.Name)
		if !read {
			return "its jobs could not be read"
		}
		if busy {
			return "a run is on " + j.Name
		}
	}
	return ""
}

// forgeDefaultUsers is, per job shape name, the workflows that name it as
// "<repository> (<workflow>)", and every unread repository as
// "<repository> (unread)": a repository update cannot read may name it.
func forgeDefaultUsers(views []repoView, names []string) map[string][]string {
	out := map[string][]string{}
	for _, v := range views {
		if !v.Read() || v.Cfg == nil {
			for _, name := range names {
				out[name] = append(out[name], pluginwire.Printable(v.Repo)+" (unread)")
			}
			continue
		}
		for _, w := range slices.Sorted(maps.Keys(v.Cfg.Workflows)) {
			if name := v.Cfg.Workflows[w].JobShape; slices.Contains(names, name) {
				out[name] = append(out[name], pluginwire.Printable(v.Repo)+" ("+pluginwire.Printable(w)+")")
			}
		}
	}
	return out
}
