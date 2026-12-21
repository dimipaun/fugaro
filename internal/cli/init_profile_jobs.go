package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// profileJobReadTimeout bounds each cloud read the skip makes, so an update
// never hangs on one.
var profileJobReadTimeout = 45 * time.Second

// profileJobReads is what the converge learned about the profile jobs' images,
// read once per run: refinedJobs runs up to four times in one update.
type profileJobReads struct {
	mu      sync.Mutex
	read    map[string]bool // entries whose build record was read
	unbuilt map[string]bool
	err     error // a failed record read, sticky: later calls plan as today too
	listed  bool
	live    map[string]bool // Ready profile jobs, by name
	// listErr is a listing that failed for any reason but a disabled API: the
	// jobs stay planned.
	listErr error
	// named is every entry whose unbuilt image a line has already named.
	named map[string]bool
	// warned is the read-failure lines already said this run.
	warned map[string]bool
	// skipped is the profile jobs the converge left out of the plan.
	skipped map[string]bool
}

// nameUnbuiltOnce reports whether this is the first line of the run to name the
// entry's missing build.
func (r *initRun) nameUnbuiltOnce(entry string) bool {
	p := &r.profileReads
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.firstNaming(entry)
}

func (p *profileJobReads) firstNaming(entry string) bool {
	if p.named[entry] {
		return false
	}
	if p.named == nil {
		p.named = map[string]bool{}
	}
	p.named[entry] = true
	return true
}

// skipUnbuiltProfileJobs removes from the spec every profile job whose image
// no build has produced and which Cloud Run does not report Ready: a job
// planned over a missing image fails the whole apply, and the build needs the
// repository the failed apply would have enrolled. A Ready job stays whatever
// its record says, so a converge never takes a working job out of the plan. A
// failed read plans the jobs as today.
func (r *initRun) skipUnbuiltProfileJobs(ctx context.Context, c *infra.Clients, lc *localcfg.Config, spec infra.InstallationSpec) infra.InstallationSpec {
	var entries []string
	for _, j := range spec.ProfileJobs {
		if e := j.Env[infra.ImageNameEnv]; e != "" && !slices.Contains(entries, e) {
			entries = append(entries, e)
		}
	}
	if len(entries) == 0 || lc == nil {
		return spec
	}
	slices.Sort(entries)
	p := &r.profileReads
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.err == nil {
		var fresh []string
		for _, e := range entries {
			if !p.read[e] {
				fresh = append(fresh, e)
			}
		}
		if len(fresh) > 0 {
			rctx, cancel := context.WithTimeout(ctx, profileJobReadTimeout)
			var pub *config.Catalog
			if r.o.publishedPolicy != nil {
				pub = r.o.publishedPolicy.ImageCatalog
			}
			prebuilt := jobModelPrebuiltEntries(lc, pub)
			got, err := unbuiltCatalogEntries(rctx, lc, pub, fresh)
			cancel()
			if p.read == nil {
				p.read, p.unbuilt = map[string]bool{}, map[string]bool{}
			}
			switch {
			case errors.Is(err, errNoRecords):
				// No build record can exist, but a prebuilt image needs none.
				got, err = slices.DeleteFunc(slices.Clone(fresh), func(e string) bool { return prebuilt[e] }), nil
			case err != nil:
				p.err = err
			}
			if err == nil {
				for _, e := range fresh {
					p.read[e] = true
				}
				for _, e := range got {
					p.unbuilt[e] = true
				}
			}
		}
	}
	if p.err != nil {
		r.warnOnce(fmt.Sprintf("image of %s not read (%s); its jobs are planned", entryAndMore(entries), capCause(p.err)))
		return spec
	}
	var drop []string
	for name, j := range spec.ProfileJobs {
		if p.unbuilt[j.Env[infra.ImageNameEnv]] {
			drop = append(drop, name)
		}
	}
	if len(drop) == 0 {
		return spec
	}
	if !p.listed {
		lctx, cancel := context.WithTimeout(ctx, profileJobReadTimeout)
		jobs, _, err := infra.ProfileJobsListing(lctx, c, lc.GCPProject, lc.Region)
		cancel()
		p.listed, p.listErr, p.live = true, err, map[string]bool{}
		for _, j := range jobs {
			if j.Ready {
				p.live[j.Name] = true
			}
		}
	}
	if p.listErr != nil {
		r.warnOnce(fmt.Sprintf("jobs of %s not listed (%s); planned", entryAndMore(entries), capCause(p.listErr)))
		return spec
	}
	jobs := maps.Clone(spec.ProfileJobs)
	slices.Sort(drop)
	for _, name := range drop {
		if p.live[name] {
			continue
		}
		entry := jobs[name].Env[infra.ImageNameEnv]
		delete(jobs, name)
		if p.skipped == nil {
			p.skipped = map[string]bool{}
		}
		p.skipped[name] = true
		if !p.firstNaming(entry) {
			continue
		}
		e := pluginwire.Printable(entry)
		r.warn(fmt.Sprintf("image %s not built: run %s image build %s, then update", e, selfCommand(), e))
	}
	spec.ProfileJobs = jobs
	return spec
}

// skippedProfileJob reports whether the converge left this profile job out
// because its image is not built.
func (r *initRun) skippedProfileJob(name string) bool {
	p := &r.profileReads
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.skipped[name]
}

// entryAndMore names the first entry and how many more there are, so a
// warning stays one short line whatever the catalog holds.
func entryAndMore(entries []string) string {
	if len(entries) < 2 {
		return pluginwire.Printable(strings.Join(entries, ""))
	}
	return fmt.Sprintf("%s and %d more", pluginwire.Printable(entries[0]), len(entries)-1)
}

// capCause is the first line of err, cut to 40 characters.
func capCause(err error) string {
	c := []rune(oneLineCLI(err.Error()))
	if len(c) > 40 {
		return string(c[:39]) + "…"
	}
	return string(c)
}

// warnOnce says a read failure once per run: refinedJobs runs up to four
// times and each call meets the same sticky failure.
func (r *initRun) warnOnce(msg string) {
	p := &r.profileReads
	if p.warned == nil {
		p.warned = map[string]bool{}
	}
	if p.warned[msg] {
		return
	}
	p.warned[msg] = true
	r.warn(msg)
}

// deleteFailedCreateLeftovers deletes, before the plan, the Cloud Run object a
// failed create left behind for a job the document declares: it has no state
// row, is not Ready and has no execution on it, so the plan would create it
// over the leftover and meet a 409. An agent session deletes it too, by the
// owner's ruling: it is the orphan of a failed create, nothing ever ran on it.
// Any failed read or delete warns with its cause and the plan goes on as today.
func (r *initRun) deleteFailedCreateLeftovers(ctx context.Context, c *infra.Clients, t *tf.TF, spec infra.InstallationSpec) {
	if r.leftoversDone || len(spec.ProfileJobs) == 0 || c == nil || c.Run == nil {
		return
	}
	r.leftoversDone = true
	ctx, cancel := context.WithTimeout(ctx, profileJobReadTimeout)
	defer cancel()
	st, err := t.ShowState(ctx)
	if err != nil {
		r.warn(fmt.Sprintf("leftover jobs of a failed create not checked (%s)", capCause(err)))
		return
	}
	jobs, _, err := infra.ProfileJobsListing(ctx, c, spec.Project, spec.Region)
	if err != nil {
		r.warn(fmt.Sprintf("leftover jobs of a failed create not checked (%s)", capCause(err)))
		return
	}
	// A real update's state always holds rows: none means this read is of
	// another prefix or a migration, and nothing may be judged "not in state".
	if len(st.Addresses()) == 0 {
		return
	}
	inState := infra.ProfileJobsInState(st.Addresses())
	removed := 0
	for _, j := range jobs {
		if _, declared := spec.ProfileJobs[j.Name]; !declared || !j.Failed || slices.Contains(inState, j.Name) || j.Profile == "" || j.Entry == "" {
			continue
		}
		has, read, why := infra.JobHasExecutions(ctx, c, spec.Project, j.Region, j.Name)
		if !read {
			r.warn(fmt.Sprintf("job %s: executions not read (%s), so it stays", j.Name, capCause(errors.New(why))))
			continue
		}
		if has {
			continue
		}
		if _, err := c.Run.Projects.Locations.Jobs.Get("projects/" + spec.Project + "/locations/" + j.Region + "/jobs/" + j.Name).Context(ctx).Do(); isNotFound(err) {
			continue
		}
		want := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProfile: j.Profile, gcp.LabelEntry: j.Entry}
		if err := deleteOrphanedJob(ctx, c, spec.Project, j.Region, j.Name, want); err != nil {
			r.warn(fmt.Sprintf("job %s: leftover not deleted (%s)", j.Name, capCause(err)))
			continue
		}
		removed++
	}
	if removed > 0 {
		fmt.Fprintf(r.w, "removed %d leftover %s of a failed create\n", removed, plural(removed, "job", "jobs"))
	}
}
