package cli

import (
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/settings"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// `fugaro project job-shape`: the project's job shapes, which are the shapes
// its Cloud Run jobs are deployed as — one job per (job shape, catalog entry),
// with the job shape's cpu and memory on it (docs/job-model/spec.md item 1). The block lives in the operator's own config, reaches
// a run through the published policy, and is deployed by `fugaro update`
// (spec §5, row G6).
//
// The file is the whole of what these commands write, and they write it through
// the one editor and the one write path (settings plan F4): yamledit splices
// the keys it changes and keeps every comment and every other byte, and
// applySettingsEdit carries the diff, the coding-agent-session refusal, the
// backup and the atomic write. A job shape this door writes is held to the rules
// the publisher itself applies to the job shapes it publishes
// (projectpolicy.CheckJobShapes over the accounts the same config derives, and
// CheckBitbucketProfileRepos over the token it derives), so a job shape the next
// publish would refuse cannot be written here. That is parity with the
// publisher, not with `fugaro update` as a whole: the deployer holds each job
// it builds to rules of its own on top of these — a secret a job mounts has to
// be one project_secrets stores project-wide, and only the local config can
// answer that — and refuses them there, where the job is built.

func newProjectJobShapeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "job-shape",
		Short: "The project's job shapes: the shapes its jobs are deployed as",
		Args:  cobra.NoArgs,
	}
	cmd.AddCommand(newProjectJobShapeLsCmd(), newProjectJobShapeShowCmd(),
		newProjectJobShapeAddCmd(), newProjectJobShapeSetCmd(), newProjectJobShapeRmCmd())
	return cmd
}

type projectJobShapeReadOptions struct {
	json bool
}

func newProjectJobShapeLsCmd() *cobra.Command {
	var o projectJobShapeReadOptions
	cmd := &cobra.Command{
		Use:   "ls [--json]",
		Short: "List this project's job shapes, and the jobs each one maps to",
		Long: "List the job shapes this project's own config defines.\n\n" +
			"Each line is one job shape: the Cloud Run shape its job is deployed as. The line after it says which jobs it maps to.\n\n" +
			"A config with no job_shapes: block defines none, and a policy built from it\n" +
			"sets no job shape at all — every workflow then runs on the job its own\n" +
			"environment names.\n\n" +
			"The read is offline: it opens this machine's project config and nothing else.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runProjectJobShapeLs(cmd, o.json) },
	}
	cmd.Flags().BoolVar(&o.json, "json", false, "print machine-readable output")
	return cmd
}

func newProjectJobShapeShowCmd() *cobra.Command {
	var o projectJobShapeReadOptions
	cmd := &cobra.Command{
		Use:   "show [NAME] [--json]",
		Short: "Show one job shape of this project",
		Long: "Show one job shape of this project's own config, with the jobs it maps to.\n\n" +
			"Without NAME it shows standard, the job shape every workflow that names none\n" +
			"runs on (a policy that carries job shapes must define it, which is why a\n" +
			"config that sets no job shape at all is refused here rather than shown empty).\n\n" +
			"The read is offline: it opens this machine's project config and nothing else.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) == 1 {
				name = args[0]
			}
			return runProjectJobShapeShow(cmd, name, o.json)
		},
	}
	cmd.Flags().BoolVar(&o.json, "json", false, "print machine-readable output")
	return cmd
}

type projectJobShapeAddOptions struct {
	cpu    int
	memory string
	yes    bool
}

func newProjectJobShapeAddCmd() *cobra.Command {
	var o projectJobShapeAddOptions
	cmd := &cobra.Command{
		Use:   "add NAME --cpu N --memory M",
		Short: "Define a job shape: the shape a workflow's job is deployed as",
		Long: "Define a job shape in this project's own config.\n\n" +
			"The two values are the job's whole shape and both are required: a job shape\n" +
			"missing one of them describes no job at all. A job shape serves every forge.\n\n" +
			"The job shape is checked against the same rules the publisher applies to the\n" +
			"published policy, so what it writes is what `fugaro update` will deploy: the\n" +
			"name and the Cloud Run shape of cpu and memory. A config that\n" +
			"carries a job_shapes: block must define standard, which is the job shape every\n" +
			"workflow that names none runs on.\n\n" +
			"The block reaches a run through the published policy, so the change is\n" +
			"deployed by `fugaro update`, which publishes it and deploys the jobs.\n\n" +
			"Only the keys it writes are rewritten: every comment and every other key of\n" +
			"the file is kept.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runProjectJobShapeAdd(cmd, args[0], &o) },
	}
	f := cmd.Flags()
	f.IntVar(&o.cpu, "cpu", 0, "the vCPUs the job's Cloud Run task gets")
	f.StringVar(&o.memory, "memory", "", "the memory the job's task gets, for example 4Gi")
	return cmd
}

func newProjectJobShapeSetCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "set NAME KEY VALUE",
		Short: "Change one key of one job shape",
		Long: "Change one key of one job shape in this project's own config.\n\n" +
			"KEY is one of the job shape's own keys — cpu, memory — and VALUE is\n" +
			"what it becomes.\n\n" +
			"Every other key and every comment of the file is kept. The edited block is\n" +
			"held to the rules the publisher applies to the published policy, so a job shape\n" +
			"this writes is one `fugaro update` publishes.",
		Args: cobra.ExactArgs(3),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runProjectJobShapeSet(cmd, args[0], args[1], args[2])
		},
	}
	return cmd
}

func newProjectJobShapeRmCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rm NAME",
		Short: "Remove a job shape no workflow selects",
		Long: "Remove a job shape from this project's own config.\n\n" +
			"The removal is refused while a workflow this machine can read selects the\n" +
			"job shape: a workflow whose job_shape the published policy does not define\n" +
			"has every run refused at start, one run at a time, at the launcher rather\n" +
			"than here. Change the workflow's job_shape first, then remove the job shape.\n\n" +
			"A repository this machine holds no checkout for cannot be read, so it is\n" +
			"named as unread rather than assumed: a workflow of one may still select the\n" +
			"job shape, and its next run says so.\n\n" +
			"Removing the last job shape takes the job_shapes: block with it, which is how a\n" +
			"config says it sets no job shape at all. Only the keys it removes are\n" +
			"rewritten: every comment and every other key of the file is kept.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runProjectJobShapeRm(cmd, args[0]) },
	}
	return cmd
}

// projectJobShapeEntry is one job shape of the read's document.
type projectJobShapeEntry struct {
	Name   string `json:"name"`
	CPU    int    `json:"cpu"`
	Memory string `json:"memory"`
	// Jobs is the jobs the job shape maps to, in the words the text form prints:
	// one per (job shape, catalog entry), the key the deployer names a job by.
	Jobs string `json:"jobs"`
}

type projectJobShapeDoc struct {
	// Path is the file the job shapes were read from, "" when this machine holds
	// no config file for the selected project.
	Path      string                 `json:"path"`
	JobShapes []projectJobShapeEntry `json:"job_shapes"`
}

// projectJobShapeEntryOf is one job shape in the read's own terms: the config's
// carrier, copied whole into the document.
func projectJobShapeEntryOf(name string, pr projectpolicy.JobShape) projectJobShapeEntry {
	return projectJobShapeEntry{
		Name:   name,
		CPU:    pr.CPU,
		Memory: pr.Memory,
		Jobs:   jobShapeJobsText(name),
	}
}

func runProjectJobShapeLs(cmd *cobra.Command, jsonOut bool) error {
	sel, lc, err := settingsReadSelection(settingsWriteOptions{})
	if err != nil {
		return err
	}
	profiles := policyJobShapes(lc)
	if jsonOut {
		doc := projectJobShapeDoc{Path: sel.Path, JobShapes: []projectJobShapeEntry{}}
		for _, name := range slices.Sorted(maps.Keys(profiles)) {
			doc.JobShapes = append(doc.JobShapes, projectJobShapeEntryOf(name, profiles[name]))
		}
		return writeJSON(cmd.OutOrStdout(), doc)
	}
	return writeProjectJobShapeLines(cmd.OutOrStdout(), sel.Path, profiles)
}

func runProjectJobShapeShow(cmd *cobra.Command, name string, jsonOut bool) error {
	sel, lc, err := settingsReadSelection(settingsWriteOptions{})
	if err != nil {
		return err
	}
	if name == "" {
		name = projectpolicy.DefaultJobShapeName
	}
	pr, ok := lc.JobShapes[name]
	if !ok {
		return userErr("%s defines no job shape %q: it defines %s (fugaro project job-shape ls lists them)", projectJobShapeWhere(sel.Path), name, projectJobShapeDefined(lc))
	}
	profile := projectpolicy.JobShape{JobShape: pr}
	if jsonOut {
		return writeJSON(cmd.OutOrStdout(), projectJobShapeDoc{Path: sel.Path, JobShapes: []projectJobShapeEntry{projectJobShapeEntryOf(name, profile)}})
	}
	writeProjectJobShapeLine(cmd.OutOrStdout(), name, profile)
	return nil
}

// writeProjectJobShapeLines is the read's text form: one pair of lines per
// job shape, in name order, in the same words `project policy show` prints the
// published block in — one reader, one spelling.
func writeProjectJobShapeLines(out io.Writer, path string, profiles map[string]projectpolicy.JobShape) error {
	fmt.Fprintf(out, "job shapes %s:\n", projectJobShapeWhere(path))
	for _, name := range slices.Sorted(maps.Keys(profiles)) {
		writeProjectJobShapeLine(out, name, profiles[name])
	}
	if len(profiles) == 0 {
		fmt.Fprintln(out, "  no job shape: this config sets no job_shapes block, so a policy built from it defines none and every workflow runs on the job its own environment names")
	}
	return nil
}

func writeProjectJobShapeLine(out io.Writer, name string, pr projectpolicy.JobShape) {
	fmt.Fprintf(out, "  job shape %s: %s\n", name, jobShapeText(pr))
	fmt.Fprintf(out, "  job shape %s jobs: %s\n", name, jobShapeJobsText(name))
}

// projectJobShapeWhere names the file a read read, for a sentence or a header: a
// project selected from a layer and with no file of its own has no job shapes for
// this command to show, and saying which file it looked for is the whole of the
// help such a read can give.
func projectJobShapeWhere(path string) string {
	if path == "" {
		return "this machine's config for the selected project (no file of its own)"
	}
	return path
}

// projectJobShapeDefined names the job shapes a config does define, for a refusal
// that has to say where to look instead.
func projectJobShapeDefined(lc *localcfg.Config) string {
	names := slices.Sorted(maps.Keys(lc.JobShapes))
	if len(names) == 0 {
		return "none at all (it sets no job_shapes block)"
	}
	return strings.Join(names, ", ")
}

func runProjectJobShapeAdd(cmd *cobra.Command, name string, o *projectJobShapeAddOptions) error {
	if missing := projectJobShapeAddMissing(cmd, o); len(missing) > 0 {
		return userErr("%s missing: a job shape needs --cpu and --memory",
			strings.Join(missing, ", "))
	}
	sel, lc, err := settingsLocalFile("project job-shape add")
	if err != nil {
		return err
	}
	if err := projectpolicy.ValidJobShapeName(name); err != nil {
		return userErr("%v", err)
	}
	if _, exists := lc.JobShapes[name]; exists {
		return userErr("job_shapes.%s is already defined in %s, and this command defines a job shape: it would rewrite the whole shape, where `fugaro project job-shape set %s KEY VALUE` changes one key of it", name, sel.Path, name)
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next := old
	for _, kv := range [][2]string{
		{"cpu", strconv.Itoa(o.cpu)},
		{"memory", o.memory},
	} {
		if next, err = projectJobShapeScalar(sel.Path, next, []string{"job_shapes", name, kv[0]}, kv[1]); err != nil {
			return err
		}
	}
	e := settingsEdit{
		Old:  old,
		New:  next,
		What: fmt.Sprintf("define job shape %s in %s: cpu %d, memory %s; every workflow that selects it runs on its job", name, sel.Path, o.cpu, o.memory),
		Command: fmt.Sprintf("fugaro project job-shape add %s --cpu %d --memory %s",
			name, o.cpu, o.memory),
		Yes: o.yes,
	}
	if err := projectConfigEditLocal(cmd, lc, sel, e); err != nil {
		return err
	}
	workspaceHandoff(cmd, old, next)
	return nil
}

// projectJobShapeAddMissing is the flags `project job-shape add` was given none of,
// in the order the command's own help names them.
func projectJobShapeAddMissing(cmd *cobra.Command, o *projectJobShapeAddOptions) []string {
	var missing []string
	for _, f := range []struct {
		name  string
		given bool
	}{
		{"--cpu", cmd.Flags().Changed("cpu") && o.cpu > 0},
		{"--memory", o.memory != ""},
	} {
		if !f.given {
			missing = append(missing, f.name)
		}
	}
	return missing
}

func runProjectJobShapeSet(cmd *cobra.Command, name, key, value string) error {
	sel, lc, err := settingsLocalFile("project job-shape set")
	if err != nil {
		return err
	}
	if _, ok := lc.JobShapes[name]; !ok {
		return userErr("%s defines no job shape %q: it defines %s; `fugaro project job-shape add %s --cpu ... --memory ...` defines one", projectJobShapeWhere(sel.Path), name, projectJobShapeDefined(lc), name)
	}
	key, err = projectJobShapeKey(key)
	if err != nil {
		return err
	}
	if key == "cpu" {
		if _, err := strconv.Atoi(value); err != nil {
			return userErr("cpu is a whole number of vCPUs the job's Cloud Run task gets, and %s is not one: name the number, for example 2", config.CodeSpan(value))
		}
	}
	at := []string{"job_shapes", name, key}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next, err := projectJobShapeScalar(sel.Path, old, at, value)
	if err != nil {
		return err
	}
	e := settingsEdit{
		Old:     old,
		New:     next,
		What:    fmt.Sprintf("set job_shapes.%s.%s to %s in %s", name, key, config.CodeSpan(value), sel.Path),
		Command: fmt.Sprintf("fugaro project job-shape set %s %s %s", name, key, value),
	}
	if err := projectConfigEditLocal(cmd, lc, sel, e); err != nil {
		return err
	}
	workspaceHandoff(cmd, old, next)
	return nil
}

// projectJobShapeKeysPrefix is the registry's own spelling of the keys one
// job shape carries (`job_shapes.*.<key>`), which is the block the settings read
// prints. The file spells the same block `job_shapes.<name>.<key>`, and the
// vocabulary is the same one: a key this command writes is a key the registry
// has a row for.
const projectJobShapeKeysPrefix = "job_shapes.*."

// projectJobShapeKey is the key a `set` names, in the registry's spelling:
// everything else is refused with the list of what a job shape has, taken from
// the registry rather than respelled here, so a key added to config.JobShape
// without a row cannot be written by a second list that drifted from it.
func projectJobShapeKey(key string) (string, error) {
	names := projectJobShapeKeyNames()
	if slices.Contains(names, key) {
		return key, nil
	}
	return "", userErr("a job shape has no key %s: it carries %s, one job's whole shape (what the registry's rows for this block name, and what `fugaro project job-shape ls` prints)", config.CodeSpan(key), strings.Join(names, ", "))
}

func projectJobShapeKeyNames() []string {
	var out []string
	for _, r := range settings.Rows() {
		if k, ok := strings.CutPrefix(r.Key, projectJobShapeKeysPrefix); ok && k != "" && !strings.Contains(k, ".") {
			out = append(out, k)
		}
	}
	return out
}

// projectJobShapeList is a comma-separated value as the list it names. An empty
// value is no list at all, which is what removes the key.
func projectJobShapeList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// projectJobShapeScalar is one scalar key of one job shape, written by the editor:
// the splice refusal is the one place a file the editor cannot edit is
// explained.
func projectJobShapeScalar(path string, src []byte, at []string, value string) ([]byte, error) {
	out, err := yamledit.SetScalar(src, at, value)
	return workspaceEditResult(path, out, err)
}

func runProjectJobShapeRm(cmd *cobra.Command, name string) error {
	sel, lc, err := settingsLocalFile("project job-shape rm")
	if err != nil {
		return err
	}
	if _, ok := lc.JobShapes[name]; !ok {
		return userErr("%s defines no job shape %q: it defines %s", projectJobShapeWhere(sel.Path), name, projectJobShapeDefined(lc))
	}
	users, unseen := projectJobShapeUsers(lc, name)
	if len(users) > 0 {
		return userErr("job shape %s is selected by %s, and a workflow whose job_shape the published policy does not define has every run refused at start (the policy is checked again at each launch, so the miss is one run at a time): change that workflow's job_shape first, publish with fugaro update, and remove the job shape after; nothing was written",
			name, strings.Join(users, ", "))
	}
	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next, err := yamledit.RemoveKeyWithOptions(old, []string{"job_shapes", name}, yamledit.RemoveOptions{DropEmptyParents: true})
	if next, err = workspaceEditResult(sel.Path, next, err); err != nil {
		return err
	}
	e := settingsEdit{
		Old:     old,
		New:     next,
		What:    fmt.Sprintf("remove job shape %s from %s: nothing selects it, so no run reads it; removing the last job shape takes the job_shapes: block with it, and a config with no block sets no job shape at all", name, sel.Path),
		Command: "fugaro project job-shape rm " + name,
	}
	if err := projectConfigEditLocal(cmd, lc, sel, e); err != nil {
		return err
	}
	workspaceHandoff(cmd, old, next)
	if len(unseen) > 0 {
		fmt.Fprintf(cmd.OutOrStdout(), "unread here: %s — no checkout this machine can read, so a workflow of one of them may still select job shape %s, and its next run says so if one does\n",
			strings.Join(unseen, ", "), name)
	}
	return nil
}

// projectConfigEditLocal is one edit of the selected local project config,
// checked and written: the strict loader the file itself is read with, and then
// the job shapes rule the publisher applies to the block the policy carries
// (projectJobShapeCheck). Both of this group's write families call it — `project
// routing` needs only the loader, and the job shapes half is a no-op for a config
// that carries no job_shapes block — so one door is the whole of what they write
// through, and a job shape written here cannot be one `fugaro update` refuses.
func projectConfigEditLocal(cmd *cobra.Command, lc *localcfg.Config, sel localcfg.Selection, e settingsEdit) error {
	e.Path, e.Kind = sel.Path, settingsDocLocal
	if yamledit.Changed(e.Old, e.New) {
		after, err := modelsReparseLocal(sel.Path, e.New)
		if err != nil {
			return err
		}
		if err := projectJobShapeCheck(sel.Path, after); err != nil {
			return err
		}
	}
	return applySettingsEdit(cmd, lc, e)
}

// projectJobShapeCheck holds the edited config to the rules the publisher
// applies to the same blocks, over the two blocks the same file derives: the
// job shapes a policy carries must define standard, name a known provider, be a
// Cloud Run shape, carry a timeout within the ceiling, admit only repositories
// their own provider's patterns reach and only accounts the policy defines
// (projectpolicy.validJobShapes, reached here through CheckJobShapes) — and a
// job shape that mounts the Bitbucket token must admit only what that token's
// block admits, which is the half of the rule that is a property of the two
// blocks together (CheckBitbucketProfileRepos, over the token
// DeriveBitbucketTokenFor answers, exactly as buildProjectPolicy derives the pair
// and checkPolicyBytes judges the node). Both halves are the publisher's own
// functions rather than a second copy of the rule, and both are asked in the
// order the node's decoder asks them. A config that sets no job_shapes block sets
// no job shape at all, and there is nothing to check.
//
// The typed Bitbucket tokens (R5) are the one block checked before that guard,
// because the rule they are held to is not a property of the job_shapes: a
// bitbucket_tokens record the node cannot carry is one every reader of the node
// refuses, and DeriveBitbucketTokens is the publisher's own sentence about it,
// asked here so the edit that wrote the record is where the operator reads it.
// The identities the entries carry (R12) are not a rule — an entry with no
// identity is what a repository token has (R14) — so the check derives them
// without them.
func projectJobShapeCheck(path string, lc *localcfg.Config) error {
	if _, err := projectpolicy.DeriveBitbucketTokens(lc.BitbucketTokens, nil); err != nil {
		return userErr("%s would not publish as a policy: %v", path, err)
	}
	if len(lc.JobShapes) == 0 {
		return nil
	}
	err := projectpolicy.CheckJobShapes(policyJobShapes(lc))
	if err == nil {
		_, err = projectpolicy.DeriveBitbucketTokenFor(lc.PolicyRepos(), lc.ProjectSecrets)
	}
	if err != nil {
		return userErr("%s would not publish as a policy: %v", path, err)
	}
	return nil
}

// projectJobShapeUsers is the workflows of this project's repositories whose own
// fugaro.yaml selects the job shape, as "<repository> (<workflow>)" each, and the
// repositories this machine cannot read. It is the checkout scan `models rm`
// makes for a pinned model, asked about a job shape: both are a name a
// repository's own file selects, and neither can be answered from the project's
// config alone.
//
// A workflow that names no job shape is not a user of any: it runs on standard,
// which the check above refuses to leave the block without, and a config that
// carries no block at all has no run to refuse.
func projectJobShapeUsers(lc *localcfg.Config, name string) (users, unseen []string) {
	cfgs, unreadable := projectCheckoutConfigs(lc)
	unseen = unreadable
	for _, repo := range slices.Sorted(maps.Keys(cfgs)) {
		cfg := cfgs[repo]
		for _, w := range slices.Sorted(maps.Keys(cfg.Workflows)) {
			if cfg.Workflows[w].JobShape == name {
				users = append(users, fmt.Sprintf("%s (%s)", repo, w))
			}
		}
	}
	return users, unseen
}
