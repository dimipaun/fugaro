package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/task"
)

// layerAnnounceKeys are config.ExecutableKeys' run-time keys: what the
// launched job itself executes, in its own container. image.apt and
// image.setup are the catalog's other executable keys, but they are
// image-time, not run-time: per docs/layered-config/spec.md §11 (decision
// L7, option A, the row this release ships), the line fugaro run prints is
// `commands: from template <p> (project layer gen <n>)` — commands only.
// image.apt/image.setup run later, in Cloud Build, the next time the
// image is rebuilt (fugaro image build/refresh or the daily check job),
// never as part of this launch, so a launch never announces them. A template's
// env is a setting and not a command, so it is not announced either.
var layerAnnounceKeys = []string{"commands.build", "commands.test", "commands.lint", "commands.fix", "commands.render", "commands.probe", "commands.preflight", "commands.rerun_failed", "cache.warm", "publications"}

// readCheckoutFugaroYAML is readFugaroYAML; a test seam, so a read
// failure's exact text can be controlled without touching the filesystem.
var readCheckoutFugaroYAML = readFugaroYAML

// embedProjectLayer puts the project layer that applies to the task's
// repository into spec (decisions L8, L9, L13). In the repository's
// checkout, it is the one findLayer finds for its fugaro.yaml. Outside one
// (fugaro run --repo, and every follow-up launch, which never has a
// checkout of its own either: decision L15, it already re-reads the base
// branch's file, so it resolves against today's project), it is the
// installation's own, which the runner applies only to a fugaro.yaml at the
// ref that names it. Once a project layer is published, every such launch
// therefore carries project_layer and is gated by layeredSince, even for a
// repository whose own fugaro.yaml has no gcp_project: (or could not be
// read here): the installation's own project/gcp_project anchors it
// regardless (design §10's rollout order assumes this). It returns the
// bytes it resolved the layer against (the checkout's fugaro.yaml, or the
// installation's synthetic anchor), which the caller passes to
// announceProjectLayer once spec.ProjectLayer is final: createTask may
// still swap it for a repeated --run-id's stored one (repeatTaskBytes), so
// this prints no summary of which layer it is itself — only how the
// resolution went (a read failure worth knowing about, a cached copy
// standing in).
func embedProjectLayer(ctx context.Context, env *cloudEnv, spec *task.Spec, warn io.Writer) ([]byte, error) {
	var data []byte
	root := checkoutRoot(ctx, spec.Repo)
	if root != "" {
		var rerr error
		if data, rerr = readCheckoutFugaroYAML(filepath.Join(root, "fugaro.yaml")); rerr != nil {
			// os.ErrNotExist is the ordinary case of a checkout with no
			// fugaro.yaml yet: checkoutParse (cloud.go) already treats that
			// the same as "no checkout at all", silently. Only a real
			// problem (permission denied, a directory, ...) is worth a note.
			if !errors.Is(rerr, os.ErrNotExist) {
				fmt.Fprintf(warn, "note: could not read %s (%s); resolving the project layer against the installation's own project instead\n",
					filepath.Join(root, "fugaro.yaml"), oneLineCLI(rerr.Error()))
			}
			data = nil
		}
	}
	if data == nil {
		data = []byte(fmt.Sprintf("version: 1\nproject: %s\ngcp_project: %s\n", env.lc.Name, env.lc.GCPProject))
	}
	// Every first-run launch of a checked-out repository already resolves
	// this same root's project layer once, through checkoutConfig
	// (newSpec's repoSlug calls it to tell the git provider): reuse that
	// bucket read instead of repeating it here. cachedProjectLayer only
	// ever returns a determinate answer (cacheProjectLayer drops an
	// Unknown one) resolved under env.lc's own exact scope (layerCacheScope:
	// its name, GCP project and bucket URL), never one resolved under a
	// different or absent project selection, so reusing it here is exactly
	// as safe as resolving fresh with env.lc.
	fl, ok := foundLayer{}, false
	if root != "" {
		fl, ok = cachedProjectLayer(ctx, root, env.lc)
	}
	if !ok {
		var err error
		// layerOptions{} is strict (Lenient defaults to false): decision
		// L16 says launches are strict, never lenient like
		// validate/doctor. A bucket that cannot be read must fail the
		// launch, not silently launch without a layer a full fugaro.yaml
		// may depend on for its defaults.
		fl, err = findLayer(ctx, os.Getenv, data, env.lc, layerOptions{}, time.Now())
		if err != nil {
			return data, err
		}
		if root != "" {
			cacheProjectLayer(ctx, root, env.lc, fl)
		}
	}
	l := fl.Layer
	if l != nil {
		if fl.Note != "" {
			fmt.Fprintln(warn, "note: "+fl.Note) // a cached copy stood in
		}
		spec.ProjectLayer = &task.ProjectLayer{SHA256: l.SHA256, Generation: fl.Generation, YAML: string(l.Raw)}
	}
	// B3's early refusal (D4033): a workflow secret the project's allow-list
	// leaves this repository out of refuses the launch here, before the run is
	// placed. It runs with or without a layer — a repository's own fugaro.yaml
	// declares a secret today — and a launcher that cannot judge it (no
	// checkout, no readable record) skips it with one line: the credentials
	// service still refuses at run time.
	if err := checkLaunchWorkflowSecrets(ctx, env, data, l, root != "", spec, warn); err != nil {
		return data, err
	}
	// The skill set pins here because every launch that resolves a layer
	// passes here, and retry and resume, which keep their pin, do not (F22).
	if err := pinProjectSkills(ctx, env, spec, warn); err != nil {
		return data, err
	}
	return data, nil
}

// announceProjectLayer prints the project-layer summary line and, when the
// launched workflow's commands came from a template, the L7 commands line,
// for spec's FINAL project layer: whatever createTask (run.go) left it as,
// not necessarily what embedProjectLayer most recently resolved. A repeated
// --run-id has createTask adopt the stored task's project layer
// (have.ProjectLayer) when the bucket was republished since the first
// launch, and announcing the freshly re-resolved one here instead would
// describe a launch that did not happen: the stored task (and the --json
// report) are what the run actually carries. data is the bytes
// embedProjectLayer resolved against (the checkout's fugaro.yaml, or the
// installation's synthetic anchor): the same bytes either way, since only
// the project layer itself can be swapped out from under them.
func announceProjectLayer(warn io.Writer, spec *task.Spec, data []byte) {
	pl := spec.ProjectLayer
	if pl == nil {
		return
	}
	project, _ := config.ProjectOf(data)
	gcp, _ := config.GCPProjectOf(data)
	l, ps := config.ParseProjectRepos([]byte(pl.YAML), config.ReposAnchor{Project: project, GCPProject: gcp})
	if len(ps) > 0 {
		return // already validated when first embedded or first stored
	}
	fmt.Fprintf(warn, "project layer: %s generation %d (sha256 %s)\n", l.Project, pl.Generation, shortSHA(pl.SHA256))
	announceTemplateCommands(warn, data, l, spec.Workflow, pl.Generation)
}

// announceTemplateCommands prints the L7 launch line for every template that
// one of the launched workflow's run-time keys (layerAnnounceKeys) came
// from: one line per template, naming which of its keys apply, so a launcher
// sees which template commands run from the bucket. The project's own preflight
// runs from there too and is not announced. When the
// checkout's fugaro.yaml can't be resolved locally against the layer (ps
// non-empty: data and l disagree on something Resolve checks, or the
// workflow can't be selected), the task still carries the layer
// (embedProjectLayer already set spec.ProjectLayer before calling this), so
// this prints a note instead of silently announcing nothing: the runner
// resolves it for real at launch regardless of what could be told here.
func announceTemplateCommands(warn io.Writer, data []byte, l *config.ProjectRepos, workflow string, generation int64) {
	note := func(why string) {
		fmt.Fprintf(warn, "note: could not tell locally which template workflow %s would use (%s); project layer %s generation %d still applies, and the runner resolves it at launch\n",
			workflow, why, l.Project, generation)
	}
	cfg, res, ps := config.Resolve(data, l)
	if len(ps) != 0 {
		note(oneLineCLI(layerProblemsText(ps)))
		return
	}
	name, wf, err := cfg.SelectWorkflow(workflow)
	if err != nil {
		note(oneLineCLI(err.Error()))
		return
	}
	var order []string
	keys := map[string][]string{}
	for _, key := range layerAnnounceKeys {
		// SourceOf falls back to the cache list's own source, so a template
		// list with no warm in it must not announce one.
		if key == "cache.warm" && !slices.ContainsFunc(wf.Cache, func(c config.CacheEntry) bool { return c.Warm != "" }) {
			continue
		}
		src := res.SourceOf("workflows." + name + "." + key)
		if !strings.HasPrefix(src, "template ") {
			continue
		}
		if _, ok := keys[src]; !ok {
			order = append(order, src)
		}
		keys[src] = append(keys[src], strings.TrimPrefix(key, "commands."))
	}
	for _, src := range order {
		fmt.Fprintf(warn, "commands: from %s (%s; project layer generation %d)\n", src, strings.Join(keys[src], ", "), generation)
	}
}
