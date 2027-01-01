package cli

// Bulk `fugaro project repos add` (docs/repos-add-bulk, R1-R6): several names
// or patterns enrolled behind one plan, nothing asked, one local write and
// one run of the stages. A single exact name still takes the converge path.

import (
	"context"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/apply"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// bulkRunStages is the one run of the stages a batch makes; a seam so a test
// counts it.
var bulkRunStages = reposEnrolmentRunStages

// isBulkEnrol reports whether the arguments ask for a batch: more than one, or
// any pattern (R1).
func isBulkEnrol(args []string) bool {
	return len(args) > 1 || strings.Contains(args[0], "*")
}

// bulkListed is one repository a pattern listed, with its Bitbucket project.
type bulkListed struct{ canonical, key, uuid string }

func runProjectReposEnrollBulk(cmd *cobra.Command, o *projectReposOptions, args []string) error {
	ctx := cmd.Context()
	out := cmd.OutOrStdout()
	if slices.Contains(args, "*") {
		return userErr("%s", starEnrolRefusal)
	}
	// F12: a remote fugaro.yaml read is refused in an agent's session, so the
	// batch is refused before it lists or reads anything.
	if agentMarker(os.Getenv, processTerminal()) != "" {
		return userErr("a coding agent's session may not enrol several repositories: run this in your own terminal window")
	}
	lc, db, _, err := openProjectBudget(ctx, o.cloud, "nothing was enrolled")
	if err != nil {
		return err
	}
	if err := refuseSessionEnrolment(lc); err != nil {
		return err
	}
	if err := accessGateProject(ctx, lc, db, "nothing was enrolled", "enrolling repositories"); err != nil {
		return err
	}
	if err := requirePolicyRules(ctx, db, lc); err != nil {
		return err
	}
	node, err := reposEnrolmentPolicyNode(ctx, lc, db)
	if err != nil {
		return err
	}
	if node == nil {
		return userErr("no policy is published for project %s: run `fugaro project policy publish` first", pluginwire.Printable(lc.Name))
	}
	warnUnknownPolicyKeys(cmd.ErrOrStderr(), node)
	var named, patterns []string
	for _, a := range args {
		c, err := canonicalEnrolArg(lc, node, a)
		if err != nil {
			return err
		}
		if !strings.Contains(c, "*") {
			named = append(named, c)
			continue
		}
		segs := strings.Split(c, "/")
		switch {
		case segs[0] == gitprov.KindGitHub:
		case segs[0] == providerBitbucket && !strings.Contains(segs[1], "*"):
		case segs[0] == providerBitbucket || strings.Contains(segs[0], "*"):
			return userErr("%s names no one Bitbucket workspace: write it as bitbucket/<ws>/*", pluginwire.Printable(c))
		default:
			return userErr("%s: only GitHub and Bitbucket repositories can be listed by a pattern", pluginwire.Printable(c))
		}
		patterns = append(patterns, c)
	}
	path, local, old, err := catalogConfig(ctx, o.cloud)
	if err != nil {
		return err
	}
	listed, malformed, projects, notAdmitted, err := bulkList(ctx, lc, node, patterns)
	if err != nil {
		return err
	}
	wsKeys := map[string][]string{}
	for ws, ps := range projects {
		for _, p := range ps {
			wsKeys[ws] = append(wsKeys[ws], p.Key)
		}
	}
	if u := local.UnresolvedExclusions(wsKeys); len(u) > 0 {
		return userErr("%s", bulkUnresolvedMsg(u[0]))
	}
	var notes []string
	newUUIDs := map[string]string{}
	for _, e := range local.ExcludeRepos {
		ws, key, ok := localcfg.ProjectForm(e)
		if !ok {
			continue
		}
		for _, p := range projects[ws] {
			switch rec := local.ExcludeProjectUUIDs[e]; {
			case rec == "" && strings.EqualFold(p.Key, key):
				newUUIDs[e] = p.UUID
			case rec != "" && strings.EqualFold(rec, p.UUID) && !strings.EqualFold(p.Key, key):
				notes = append(notes, fmt.Sprintf("exclude_repos: %s matches project %s by its UUID: write its new key", pluginwire.Printable(e), pluginwire.Printable(p.Key)))
			}
		}
	}
	// Exclusions apply to what a pattern listed, before anything is read (R6).
	matched := map[string]int{}
	excluded := 0
	candidates := map[string]bool{}
	for _, l := range listed {
		if e, ok := local.Excluded(l.canonical, l.key, l.uuid); ok {
			matched[e]++
			excluded++
			continue
		}
		candidates[l.canonical] = false
	}
	for _, n := range named {
		candidates[n] = true
	}
	if excluded > 0 {
		var parts []string
		for _, e := range slices.Sorted(maps.Keys(matched)) {
			parts = append(parts, fmt.Sprintf("%s (%d)", pluginwire.Printable(e), matched[e]))
		}
		notes = append(notes, bulkEntriesNote(fmt.Sprintf("excluded %d listed repositories: ", excluded), parts))
	}
	var unmatched []string
	for _, e := range local.ExcludeRepos {
		if matched[e] == 0 && bulkJudged(e, patterns, projects) {
			unmatched = append(unmatched, pluginwire.Printable(e))
		}
	}
	if len(unmatched) > 0 {
		notes = append(notes, bulkEntriesNote("exclude_repos entries that matched nothing: ", unmatched))
	}
	if notAdmitted > 0 {
		notes = append(notes, fmt.Sprintf("%d listed repositories are not on the allow-list: `fugaro project repos add <name> --allow-list-only` admits one", notAdmitted))
	}

	var lines []initflow.RepoLine
	for _, m := range malformed {
		lines = append(lines, bulkRepoLine(m, initflow.RepoSkipped, bulkMalformedDetail))
	}
	var toRead []string
	admits := newBBProjects(lc)
	// The listing already says each repository's project. Asking again would
	// spend the lookup budget on the same ones every run.
	for _, l := range listed {
		if l.uuid != "" {
			admits.seed(l.canonical, projectpolicy.RepoProject{Key: l.key, UUID: l.uuid})
		}
	}
	// A repository already enrolled is never asked about: the service's
	// lookup budget would go on them every run.
	for c, named := range candidates {
		if _, ownerName, _ := strings.Cut(c, "/"); named || configRepoKey(local, ownerName) == "" {
			admits.Want(node.AllowRepos, c)
		}
	}
	for _, c := range slices.Sorted(maps.Keys(candidates)) {
		provider, ownerName, _ := strings.Cut(c, "/")
		var by string
		var lookup error
		if candidates[c] {
			by, lookup = admittingEntry(ctx, admits, node.AllowRepos, node.BitbucketProjectPins, c)
		}
		var shared bool
		if lookup == nil && (!candidates[c] || by != "") && configRepoKey(local, ownerName) == "" {
			shared, lookup = infra.SharedRepoIn(ctx, admits, node, provider, ownerName)
		}
		switch {
		case lookup != nil:
			lines = append(lines, bulkRepoLine(c, initflow.RepoUnread, oneLineCLI(lookup.Error())))
		case candidates[c] && by == "":
			lines = append(lines, bulkRepoLine(c, initflow.RepoSkipped, bulkNotAdmittedDetail))
		case configRepoKey(local, ownerName) != "":
			lines = append(lines, bulkRepoLine(c, initflow.RepoDone, "already enrolled"))
		case !shared:
			lines = append(lines, bulkRepoLine(c, initflow.RepoSkipped, bulkOwnRootDetail))
		default:
			toRead = append(toRead, c)
		}
	}
	if len(patterns) > 0 {
		fmt.Fprintln(cmd.ErrOrStderr(), bulkCountLine(patterns, excluded+len(candidates), excluded, len(candidates)-len(toRead), len(toRead)))
	}
	plans, more, err := bulkReadPlans(ctx, cmd.ErrOrStderr(), lc, db, node, path, local, old, toRead, *o.noApply, admits)
	if err != nil {
		return err
	}
	lines = append(lines, more...)
	slices.SortFunc(lines, func(a, b initflow.RepoLine) int { return strings.Compare(a.Repo, b.Repo) })
	for _, n := range notes {
		fmt.Fprintln(out, n)
	}
	printBulkLines(out, lines)
	if len(plans) == 0 {
		for _, ln := range lines {
			if ln.State == initflow.RepoSkipped || ln.State == initflow.RepoUnread {
				return userErr("nothing was enrolled: see the lines above")
			}
		}
		// notAdmitted counts the whole workspace, so it explains only an
		// empty match: not one that was all excluded or already enrolled.
		if notAdmitted > 0 && len(listed) == 0 {
			return userErr("nothing was enrolled: no listed repository is on the allow-list; `--allow-list-only` admits one")
		}
		return nil
	}
	imageMap, imageNew := bulkImageMap(plans)
	bulkPlanPrint(out, lc, plans, imageNew, newUUIDs)
	// Said, never asked (docs/no-prompt-policy); an agent's session was refused above.
	fmt.Fprintln(out, bulkEnrolmentNote(*o.noApply))
	next := *local
	next.Repos = maps.Clone(local.Repos)
	if next.Repos == nil {
		next.Repos = map[string]localcfg.Repo{}
	}
	for _, p := range plans {
		next.Repos[p.localKey] = p.entry
	}
	if len(imageNew) > 0 {
		next.WorkflowImages = imageMap
	}
	if len(newUUIDs) > 0 {
		next.ExcludeProjectUUIDs = maps.Clone(local.ExcludeProjectUUIDs)
		if next.ExcludeProjectUUIDs == nil {
			next.ExcludeProjectUUIDs = map[string]string{}
		}
		maps.Copy(next.ExcludeProjectUUIDs, newUUIDs)
	}
	if err := userSave(out, path, old, &next); err != nil {
		return err
	}
	after, err := localcfg.Load(path)
	if err != nil {
		return userErr("reading back %s: %v", safetext.Field(path), err)
	}
	names, err := chainSteps(reposEnrolmentChanges())
	if err != nil {
		return err
	}
	names = slices.DeleteFunc(names, func(n string) bool { return n == initflow.Repository })
	queued, err := chainSave(after, reposEnrolmentChanges(), names)
	if err != nil {
		return err
	}
	if *o.noApply {
		chainSavedLine(out, names)
	} else if err := bulkStages(ctx, cmd, after, path, old, queued, names); err != nil {
		return err
	}
	done := make([]initflow.RepoLine, 0, len(plans))
	for _, p := range plans {
		done = append(done, bulkRepoLine(p.canonical, initflow.RepoDone, "enrolled"))
	}
	printBulkLines(out, done)
	var entries []string
	for _, p := range plans {
		for _, e := range p.imageEntries {
			if !slices.Contains(entries, e) {
				entries = append(entries, e)
			}
		}
	}
	if len(entries) > 0 {
		fmt.Fprintf(out, "the one step left is the first image build: `%s`\n", pluginwire.Printable(enrolBuildCommands(entries)))
	}
	return nil
}

// starEnrolRefusal is the refusal of `*` as a repository to enrol (D2404).
const starEnrolRefusal = "`*` is not a repository to enrol: `fugaro project repos add * --allow-list-only` writes the wide allow-list entry"

// bulkList lists the patterns: GitHub through the App's installation, each
// Bitbucket workspace once through the service (R4). projects is each listed
// workspace's projects; notAdmitted counts listed names allow_repos does not
// admit.
func bulkList(ctx context.Context, lc *localcfg.Config, node *projectpolicy.Policy, patterns []string) ([]bulkListed, []string, map[string][]creds.PersonCheckBitbucketProject, int, error) {
	var out []bulkListed
	var malformed []string
	projects := map[string][]creds.PersonCheckBitbucketProject{}
	notAdmitted := 0
	if len(patterns) == 0 {
		return nil, nil, projects, 0, nil
	}
	pc, err := appPersonCheck(lc)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	// proj is zero off Bitbucket, where no project pattern matches anyway.
	matches := func(c string, proj projectpolicy.RepoProject) bool {
		return slices.ContainsFunc(patterns, func(p string) bool {
			return projectpolicy.MatchRepo(p, c) || projectpolicy.MatchProjectPattern(p, node.BitbucketProjectPins, c, proj)
		})
	}
	if slices.ContainsFunc(patterns, func(p string) bool { return strings.HasPrefix(p, gitprov.KindGitHub+"/") }) {
		appID, ok := projectGitHubAppID(lc, "")
		if !ok {
			return nil, nil, nil, 0, userErr("a GitHub pattern needs one GitHub App ID: set repos.<owner/name>.github_app_id on one repository")
		}
		names, err := pc.Repositories(ctx, appID)
		if err != nil {
			return nil, nil, nil, 0, bulkListErr(err)
		}
		for _, n := range names {
			c, err := projectpolicy.Canonical(gitprov.KindGitHub, n)
			if err != nil || !matches(c, projectpolicy.RepoProject{}) {
				continue
			}
			if !projectpolicy.AdmitRepo(node.AllowRepos, c) {
				notAdmitted++
				continue
			}
			out = append(out, bulkListed{canonical: c})
		}
	}
	for _, p := range patterns {
		segs := strings.Split(p, "/")
		if segs[0] != providerBitbucket {
			continue
		}
		ws := segs[1]
		if _, done := projects[ws]; done {
			continue
		}
		ps, n, err := pc.BitbucketRepositories(ctx, ws)
		if err != nil {
			return nil, nil, nil, 0, bulkListErr(err)
		}
		projects[ws], notAdmitted = ps, notAdmitted+n
		for _, proj := range ps {
			in := projectpolicy.RepoProject{Key: proj.Key, UUID: proj.UUID}
			for _, c := range proj.Repositories {
				// The service is a separate binary: its names are checked, not trusted.
				if got, err := projectpolicy.Canonical(providerBitbucket, strings.TrimPrefix(c, providerBitbucket+"/")); err != nil || got != c {
					if matches(c, in) {
						malformed = append(malformed, c)
					}
					continue
				}
				if matches(c, in) {
					out = append(out, bulkListed{canonical: c, key: proj.Key, uuid: proj.UUID})
				}
			}
		}
	}
	return out, malformed, projects, notAdmitted, nil
}

// bulkListErr is a listing refusal. An older service refuses the new kind as
// an unknown check or, decoding strictly, as a malformed body (F15).
func bulkListErr(err error) error {
	line := personCheckLine(err)
	if strings.Contains(line, "names no check this route answers") || strings.Contains(line, "not one JSON object of this route's fields") {
		return userErr("the credentials service is too old to list repositories: run `fugaro update`")
	}
	return userErr("the repositories were not listed: %s", cutRunes(line, 90))
}

// bulkJudged reports whether an exclusion falls in what this run listed, so an
// entry for another workspace is not called a typo.
func bulkJudged(entry string, patterns []string, projects map[string][]creds.PersonCheckBitbucketProject) bool {
	if ws, _, ok := localcfg.ProjectForm(entry); ok {
		_, listed := projects[ws]
		return listed
	}
	e := strings.Split(entry, "/")
	for _, p := range patterns {
		s := strings.Split(p, "/")
		if (config.MatchSegment(e[0], s[0]) || config.MatchSegment(s[0], e[0])) && (config.MatchSegment(e[1], s[1]) || config.MatchSegment(s[1], e[1])) {
			return true
		}
	}
	return false
}

// bulkReadPlans reads the repositories one at a time, a line each on warn, and
// builds each one's enrolment; a repository that cannot be enrolled gets its line instead.
func bulkReadPlans(ctx context.Context, warn io.Writer, lc *localcfg.Config, db *rtdb.Client, node *projectpolicy.Policy, path string, local *localcfg.Config, old []byte, toRead []string, noApply bool, admits *bbProjects) ([]reposEnrolment, []initflow.RepoLine, error) {
	if len(toRead) == 0 {
		return nil, nil, nil
	}
	open := enrolledReadOpener(&cloudEnv{lc: lc})
	layer, layerErr := enrolledLayer(ctx, enrolledIn{LC: lc, PublishedLayer: true})
	allow, cat, imap, projectBase, err := reposViewAllowOf(ctx, lc, db)
	if err != nil {
		return nil, nil, err
	}
	allow.projects = admits // it already holds what the listing said
	readNames := map[string]bool{}
	var plans []reposEnrolment
	var lines []initflow.RepoLine
	images := lc.WorkflowImages
	for i, c := range toRead {
		skip := func(state initflow.RepoState, why string) {
			ln := bulkRepoLine(c, state, why)
			lines = append(lines, ln)
			fmt.Fprintf(warn, "[%d/%d] %s  %s\n", i+1, len(toRead), ln.Repo, ln.Detail)
		}
		// One owner/name is read once, under its first provider (as one walk did).
		name := strings.ToLower(projectpolicy.RepoName(c))
		var r repofiles.Repo
		ok := !readNames[name]
		if ok {
			readNames[name] = true
			// One repository per read so its line is written before the next read starts.
			read, _, err := repofiles.Read(ctx, repofiles.Input{Repos: []repofiles.Listed{{Repo: projectpolicy.RepoName(c), Provider: providerOf(c)}}}, open)
			if err != nil {
				return nil, nil, userErr("reading the repositories' fugaro.yaml was cancelled")
			}
			ok = len(read) == 1
			if ok {
				r = read[0]
			}
		}
		if !ok {
			skip(initflow.RepoUnread, bulkNothingRead(c, toRead))
			continue
		}
		v := enrolledView(r, layerFor(r, lc, layer), layerErrFor(r, lc, layerErr))
		switch {
		case v.Unread == enrolledNoYAMLReason:
			skip(initflow.RepoSkipped, "no fugaro.yaml on the base branch: commit one")
			continue
		case !v.Read():
			skip(initflow.RepoUnread, v.Unread)
			continue
		}
		provider, ownerName, _ := strings.Cut(c, "/")
		p := reposEnrolment{canonical: c, provider: provider, ownerName: ownerName, localKey: ownerName, local: local, path: path, old: old, remote: &v}
		p.row = reposViewRowWith(lc, cat, imap, projectBase, c, ownerName, allow, remoteRowSource(&v))
		if len(p.row.Workflows) == 0 {
			skip(initflow.RepoSkipped, "no workflow list in fugaro.yaml: add one")
			continue
		}
		if i := slices.IndexFunc(p.row.Workflows, func(w reposViewWorkflow) bool { return w.State != "" }); i >= 0 {
			skip(initflow.RepoSkipped, bulkImageDetail(p.row.Workflows[i].Name))
			continue
		}
		if p.entry, err = reposEnrolmentEntry(lc, ownerName, p.row); err != nil {
			skip(initflow.RepoSkipped, bulkNoAppIDDetail)
			continue
		}
		at := *lc
		at.WorkflowImages = images
		if err := reposEnrolmentImage(&p, &at, node, p.row, noApply); err != nil {
			skip(initflow.RepoSkipped, err.Error())
			continue
		}
		if len(p.imageEntries) > 0 {
			switch entry, err := unbuiltCatalogEntry(ctx, lc, entriesBuiltElsewhere(lc, p.imageEntries, ownerName)); {
			case err != nil:
				fmt.Fprintf(warn, "warning: whether the images of %s are built is not checked: %s\n", pluginwire.Printable(c), oneLineCLI(err.Error()))
			case entry != "":
				skip(initflow.RepoSkipped, bulkUnbuiltDetail(entry))
				continue
			}
		}
		if len(p.imageNew) > 0 {
			images = p.imageMap
		}
		plans = append(plans, p)
		fmt.Fprintf(warn, "[%d/%d] %s  to enrol\n", i+1, len(toRead), c)
	}
	return plans, lines, nil
}

// bulkCountLine is the listing's one line; a zero part is left out.
func bulkCountLine(patterns []string, listed, excluded, skipped, toRead int) string {
	var parts []string
	for _, p := range []struct {
		n    int
		what string
	}{{excluded, "excluded"}, {skipped, "skipped"}, {toRead, "to read"}} {
		if p.n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", p.n, p.what))
		}
	}
	line := fmt.Sprintf("listed %d repositories in %s", listed, pluginwire.Printable(strings.Join(patterns, ", ")))
	if len(parts) > 0 {
		line += ": " + strings.Join(parts, ", ")
	}
	return fitRunes(line, bulkLineMax)
}

// bulkImageMap is the workflow_images map the batch leaves, and every key it
// adds: each plan was built over the map the ones before it left.
func bulkImageMap(plans []reposEnrolment) (map[string]string, []string) {
	var m map[string]string
	var added []string
	for _, p := range plans {
		if len(p.imageNew) > 0 {
			m = p.imageMap
			added = append(added, p.imageNew...)
		}
	}
	return m, added
}

// bulkPlanPrint is the batch's one plan (R3): the allow-list is not written,
// because every repository enrolled is already admitted.
func bulkPlanPrint(w io.Writer, lc *localcfg.Config, plans []reposEnrolment, imageNew []string, uuids map[string]string) {
	fmt.Fprintf(w, "enrolling %d repositories in project %s: this will change\n", len(plans), pluginwire.Printable(lc.Name))
	var repos []string
	for _, p := range plans {
		repos = append(repos, pluginwire.Printable(p.canonical))
	}
	lines := []string{"project config: repos: entries for " + strings.Join(repos, ", ")}
	if len(imageNew) > 0 {
		lines = append(lines, "project config: workflow_images keys "+pluginwire.Printable(strings.Join(imageNew, ", ")))
	}
	if len(uuids) > 0 {
		lines = append(lines, "project config: exclude_project_uuids for "+pluginwire.Printable(strings.Join(slices.Sorted(maps.Keys(uuids)), ", ")))
	}
	lines = append(lines,
		"allow-list: unchanged, every repository is already admitted",
		"publish: the policy node "+projectpolicy.PathShared()+", from this machine's config (fugaro update's policy stage)",
		"job: none of their own: they run on the project's shared jobs")
	for i, l := range lines {
		fmt.Fprintf(w, "  %d. %s\n", i+1, l)
	}
	fmt.Fprintf(w, "the first image build is not part of this: it is billable and it waits for `fugaro image build <entry>`\n")
}

// bulkStages is the batch's one run of the Policy and Installation stages.
func bulkStages(ctx context.Context, cmd *cobra.Command, lc *localcfg.Config, path string, before []byte, queued *apply.Pending, names []string) error {
	run := stepRunFor(cmd, "project-repos-add", cmd.ErrOrStderr())
	defer run.close()
	env, err := openCloudFor(ctx, lc)
	if err != nil {
		return err
	}
	defer env.Close()
	cur, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return userErr("reading %s: %v", path, err)
	}
	stages, err := bulkRunStages(ctx, cmd, run, lc, path, cur, before, true)
	if err != nil {
		applyKeptLine(cmd.OutOrStdout(), names)
		return err
	}
	if err := chainSettle(cmd, lc, path, queued, names, stages, false); err != nil {
		return err
	}
	w := cmd.OutOrStdout()
	fmt.Fprintf(w, "%-12s%s\n", "publish", enrolStageLine(stages[initflow.Policy], func() string { return "the node " + projectpolicy.PathShared() + " carries this machine's config" }))
	fmt.Fprintf(w, "%-12s%s\n", "job", enrolStageLine(stages[initflow.Installation], func() string { return "the project's job set (fugaro update's installation stage)" }))
	return nil
}

func printBulkLines(w io.Writer, lines []initflow.RepoLine) {
	for _, ln := range lines {
		fmt.Fprintln(w, bulkLineText(ln))
	}
}

// bulkLineText is a line as printed: "<repo>: <state>: <detail>".
func bulkLineText(ln initflow.RepoLine) string {
	return fmt.Sprintf("%s: %s: %s", ln.Repo, ln.State, ln.Detail)
}

// The batch's messages, built here so a test holds each to 140 characters.

// bulkEnrolmentNote is the line between the batch's plan and its writes.
func bulkEnrolmentNote(noApply bool) string {
	if noApply {
		return "note: the project config is written now; the publish and the jobs are saved for fugaro apply"
	}
	return reposEnrolmentNote(false)
}

func bulkUnresolvedMsg(entry string) string {
	return fmt.Sprintf("exclude_repos: %s names no project (an empty project is never listed): fix it", pluginwire.Printable(entry))
}

// The per-repository details follow the repository's name on their line, so
// they do not repeat it.
const (
	bulkNotAdmittedDetail = "not on the allow-list: add it with --allow-list-only"
	bulkOwnRootDetail     = "keeps its own root: add it alone from its checkout"
	bulkMalformedDetail   = "the service listed a malformed name: not enrolled"
)

func bulkImageDetail(workflow string) string {
	return "image of " + workflow + " not resolved: add it alone"
}

// bulkLineMax bounds every line the batch prints.
const bulkLineMax = 140

// bulkRepoLine is one repository's line, its detail cut so the whole line
// fits: the fixed details are short enough for a 76-character name.
func bulkRepoLine(c string, state initflow.RepoState, detail string) initflow.RepoLine {
	ln := newRepoLine(c, state, "")
	ln.Detail = fitRunes(newRepoLine("", state, detail).Detail, bulkLineMax-len([]rune(bulkLineText(ln))))
	return ln
}

// bulkEntriesNote is head with the first entry and how many more.
func bulkEntriesNote(head string, entries []string) string {
	s := head + entries[0]
	if len(entries) > 1 {
		s += fmt.Sprintf(" +%d more", len(entries)-1)
	}
	return fitRunes(s, bulkLineMax)
}

// fitRunes is s cut to n runes, its last three an ellipsis when it is cut.
func fitRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:max(n-3, 0)]) + "..."
}

const bulkNoAppIDDetail = "no App ID: set github_app_id with fugaro settings set"

func bulkUnbuiltDetail(entry string) string {
	return "image not built: fugaro image build " + pluginwire.Printable(entry)
}

// bulkNothingRead is why a listed name has no read: one owner/name listed under
// two providers is read once, under the first.
func bulkNothingRead(c string, toRead []string) string {
	for _, o := range toRead {
		if o != c && projectpolicy.RepoName(o) == projectpolicy.RepoName(c) {
			return "same owner/name as " + o + ", which is read instead"
		}
	}
	return "the read returned nothing for it"
}
