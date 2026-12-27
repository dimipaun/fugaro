package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// bitbucket_project_pins (D4746): one "<ws>/<key>" to UUID map for every list
// that names a project. A pin is written once, from the service's answer only,
// and dropped only when no list names its project.
//
// A key named only in a person's grant gets no pin: a grant narrows
// allow_repos, so a reused key widens that person only inside what is admitted.

// noteSecretRules records on pol what the project's secret record names: a rule
// there outlives the local block that wrote it.
func noteSecretRules(ctx context.Context, db creds.DB, pol *projectpolicy.Policy) {
	rec, _, err := creds.ReadProjectSecrets(ctx, db)
	pol.SecretRulesUnread = err != nil
	pol.SecretRuleRepos = nil
	for _, rule := range rec.Secrets {
		pol.SecretRuleRepos = append(pol.SecretRuleRepos, rule.Repos...)
	}
}

// projectEntries is every project pattern of the node's lists, of the config's
// two secret lists and of the secret record's rules, by lower-cased
// "<ws>/<key>".
func projectEntries(pol *projectpolicy.Policy, lc *localcfg.Config) map[string][]string {
	var patterns []string
	patterns = append(patterns, pol.AllowRepos...)
	for _, a := range pol.Accounts {
		patterns = append(patterns, a.Reach()...)
	}
	patterns = append(patterns, bitbucketAllowRepos(pol)...)
	if pol.BitbucketTokens != nil {
		for _, t := range pol.BitbucketTokens.Entries {
			patterns = append(patterns, t.Coverage...)
		}
	}
	secretRepos := slices.Clone(pol.SecretRuleRepos)
	for _, block := range []map[string]config.ProjectSecret{lc.ProjectSecrets, lc.WorkflowSecrets} {
		for _, s := range block {
			secretRepos = append(secretRepos, s.AllowDataTo...)
		}
	}
	for _, e := range secretRepos {
		// Three segments is <ws>/<key>/<repo>, which carries no provider.
		if strings.Count(e, "/") == 2 {
			patterns = append(patterns, "bitbucket/"+e)
		}
	}
	out := map[string][]string{}
	for _, p := range patterns {
		if ws, key, _, ok := projectpolicy.ProjectPattern(p); ok {
			name := strings.ToLower(ws + "/" + key)
			if !slices.Contains(out[name], p) {
				out[name] = append(out[name], p)
			}
		}
	}
	return out
}

// pinOf is the pin of a lower-cased "<ws>/<key>", in any case the node holds.
func pinOf(pins map[string]string, name string) (string, bool) {
	for k, v := range pins {
		if strings.EqualFold(k, name) {
			return v, true
		}
	}
	return "", false
}

// keptPins is the publisher's keep rule: the node's pins, lower-cased, less the
// orphans.
func keptPins(old, next *projectpolicy.Policy, lc *localcfg.Config) projectpolicy.ProjectPins {
	if old == nil {
		return nil
	}
	next.SecretRuleRepos, next.SecretRulesUnread = old.SecretRuleRepos, old.SecretRulesUnread
	named := projectEntries(next, lc)
	out := projectpolicy.ProjectPins{}
	for k, v := range old.BitbucketProjectPins {
		if name := strings.ToLower(k); next.SecretRulesUnread || named[name] != nil {
			out[name] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// policyPinWidening is a pin changed or removed while the new node still names
// its project: the owner's own step.
func policyPinWidening(old, new *projectpolicy.Policy) []policyCeiling {
	if old == nil || new == nil {
		return nil
	}
	named := projectEntries(new, &localcfg.Config{})
	var out []policyCeiling
	for _, k := range slices.Sorted(maps.Keys(old.BitbucketProjectPins)) {
		was := old.BitbucketProjectPins[k]
		now, _ := pinOf(new.BitbucketProjectPins, k)
		if (new.SecretRulesUnread || named[strings.ToLower(k)] != nil) && !strings.EqualFold(was, now) {
			out = append(out, policyCeiling{Member: "bitbucket_project_pins." + safetext.Field(k), Was: safetext.Field(was), Now: safetext.Field(now)})
		}
	}
	return out
}

// pinBitbucketProjects asks the service for every project a list names and
// writes the missing pins in one compare-and-swap. A failed ask is a line, not
// an error: the next update or publish retries it.
func pinBitbucketProjects(ctx context.Context, w io.Writer, db *rtdb.Client, lc *localcfg.Config, path string) (bool, error) {
	for range setAttempts {
		etag, found, raw, err := readPolicyNode(ctx, db, lc)
		if err != nil || !found {
			return false, err
		}
		pol, err := publishedPolicyOf(raw, true)
		if err != nil {
			return false, err
		}
		noteSecretRules(ctx, db, pol)
		named := projectEntries(pol, lc)
		if len(named) == 0 {
			return false, nil
		}
		names := slices.Sorted(maps.Keys(named))
		for _, name := range names {
			if _, pinned := pinOf(pol.BitbucketProjectPins, name); !pinned {
				ws, key, _ := strings.Cut(name, "/")
				for _, e := range named[name] {
					fmt.Fprintf(w, "%s now names Bitbucket project %s of %s, not a path\n", safetext.Field(e), safetext.Field(key), safetext.Field(ws))
				}
			}
		}
		req, err := pinRequest(ctx, lc, names)
		var ans creds.PersonProjectsAnswer
		if err == nil && len(req.Repositories) > 0 {
			ans, err = askPins(ctx, lc, req)
		}
		if err != nil {
			fmt.Fprintf(w, "no Bitbucket project was pinned, run `%s update` again: %s\n", selfCommand(), oneLineCLI(err.Error()))
			return false, nil
		}
		pins := projectpolicy.ProjectPins{}
		maps.Copy(pins, pol.BitbucketProjectPins)
		added := 0
		for _, name := range names {
			got, _ := pinOf(ans.Pins, name)
			was, pinned := pinOf(pol.BitbucketProjectPins, name)
			switch {
			case pinned:
				if got != "" && !strings.EqualFold(got, was) {
					fmt.Fprintf(w, "project %s now has another UUID; the pinned one still matches: remove its entries, publish the policy, add again, update\n", safetext.Field(name))
				}
			case got != "":
				pins[name] = got
				added++
			default:
				fmt.Fprintf(w, "project %s is not pinned (%s); it matches by key\n", safetext.Field(name), unpinnedWhy(name, req, ans))
			}
		}
		if added == 0 {
			return false, nil
		}
		if err := requirePolicyRules(ctx, db, lc); err != nil {
			return false, err
		}
		body, err := patchPolicyJSON(raw, "bitbucket_project_pins", pins)
		if err != nil {
			return false, err
		}
		switch err := db.PutIfMatch(ctx, projectpolicy.PathShared(), etag, json.RawMessage(body)); {
		case errors.Is(err, rtdb.ErrPrecondition):
			continue
		case err != nil:
			return false, dbErr(lc, err, true)
		}
		fmt.Fprintf(w, "pinned %d Bitbucket project(s) at %s\n", added, projectpolicy.PathShared())
		// The file's record follows only a node it already agreed with (D854).
		if path != "" {
			file, err := localcfg.Load(path)
			if err == nil && file.PolicyGeneration == etag {
				err = recordPublishedGeneration(ctx, w, db, file, path, body, nil)
				lc.PolicyGeneration = file.PolicyGeneration
			}
			if err != nil {
				return true, err
			}
		}
		return true, nil
	}
	fmt.Fprintf(w, "no Bitbucket project was pinned: the policy kept changing; run `%s update` again\n", selfCommand())
	return false, nil
}

// askPins sends req in batches the service takes and joins the answers.
func askPins(ctx context.Context, lc *localcfg.Config, req creds.PersonProjectsRequest) (creds.PersonProjectsAnswer, error) {
	out := creds.PersonProjectsAnswer{Pins: map[string]string{}}
	client, err := personProjects(lc)
	if err != nil {
		return out, err
	}
	for len(req.Repositories)+len(req.Pins) > 0 {
		var batch creds.PersonProjectsRequest
		n := min(len(req.Repositories), personProjectsBatch)
		batch.Repositories, req.Repositories = req.Repositories[:n], req.Repositories[n:]
		// The service counts both lists against one limit.
		n = min(len(req.Pins), personProjectsBatch-len(batch.Repositories))
		batch.Pins, req.Pins = req.Pins[:n], req.Pins[n:]
		ans, err := client.PersonProjects(ctx, batch)
		if err != nil {
			return out, err
		}
		out.Repositories = append(out.Repositories, ans.Repositories...)
		maps.Copy(out.Pins, ans.Pins)
	}
	return out, nil
}

// pinRequest names every inventory repository of a named workspace, and asks
// each project of that workspace with each of them: only the service knows
// which repository is in which.
func pinRequest(ctx context.Context, lc *localcfg.Config, names []string) (creds.PersonProjectsRequest, error) {
	var req creds.PersonProjectsRequest
	sources, err := allowSourcesOf(ctx, lc, false)
	if err != nil {
		return req, err
	}
	for _, repo := range slices.Sorted(maps.Keys(sources)) {
		for _, name := range names {
			ws, _, _ := strings.Cut(name, "/")
			if !strings.HasPrefix(repo, "bitbucket/"+ws+"/") {
				continue
			}
			if !slices.Contains(req.Repositories, repo) {
				req.Repositories = append(req.Repositories, repo)
			}
			req.Pins = append(req.Pins, creds.PinQuestion{Project: name, Repository: repo})
		}
	}
	return req, nil
}

// unpinnedWhy says why no pin came: an absent one can be a failed lookup, which
// only the repositories asked alongside tell apart.
func unpinnedWhy(name string, req creds.PersonProjectsRequest, ans creds.PersonProjectsAnswer) string {
	ws, _, _ := strings.Cut(name, "/")
	asked := 0
	for _, r := range req.Repositories {
		if !strings.HasPrefix(r, "bitbucket/"+ws+"/") {
			continue
		}
		asked++
		if !slices.ContainsFunc(ans.Repositories, func(a creds.RepositoryProject) bool { return a.Repository == r }) {
			return "a lookup failed"
		}
	}
	if asked == 0 {
		return "no repository of the workspace is enrolled"
	}
	return "no enrolled repository is in it"
}

// rewriteAtKeys writes each `@KEY` exclusion in its plain form (R8), with its
// exclude_project_uuids row. The old text is replaced where it stands, so the
// file's comments and order survive.
func rewriteAtKeys(w io.Writer, path string) (*localcfg.Config, error) {
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		return nil, err
	}
	// ParseJoined, like every reader of the file: a top-level key this release
	// does not know must not refuse the rewrite (#6968).
	lc, err := localcfg.ParseJoined(old)
	if err != nil {
		return nil, err
	}
	out := old
	var lines []string
	for _, e := range lc.ExcludeRepos {
		ws, key, ok := localcfg.ProjectForm(e)
		if !ok || !strings.Contains(e, "/@") {
			continue
		}
		plain := "bitbucket/" + ws + "/" + strings.ToLower(key) + "/*"
		out = bytes.ReplaceAll(out, []byte(e), []byte(plain))
		lines = append(lines, fmt.Sprintf("exclude_repos: %s is now written %s", safetext.Field(e), safetext.Field(plain)))
	}
	if lines == nil {
		return nil, nil
	}
	next, err := localcfg.ParseJoined(out)
	if err != nil {
		// Both spellings recorded already; the @KEY one is still read.
		fmt.Fprintf(w, "exclude_repos keeps its @KEY entries, the rewrite would not load: %s\n", oneLineCLI(err.Error()))
		return nil, nil
	}
	if _, err := backupConfigFile(path, time.Now()); err != nil {
		return nil, userErr("backing up %s: %v", path, err)
	}
	if err := localcfg.WriteConfigFile(path, out); err != nil {
		return nil, userErr("rewriting exclude_repos in %s: %v", path, err)
	}
	for _, l := range lines {
		fmt.Fprintln(w, l)
	}
	return next, nil
}

// projectPinsStage is update's pins step, carried by the re-read stage: it has
// to run after the credentials service has moved, since the release behind
// serves no person project route.
type projectPinsStage struct{ *rereadStage }

// owed is the two things this step does, or nothing outside update.
func (s projectPinsStage) owed(ctx context.Context) (db *rtdb.Client, atKey bool, unpinned int, err error) {
	e := s.e
	if e.r.o.doorName() != updateDoor.name || e.lc == nil {
		return nil, false, 0, nil
	}
	atKey = e.path != "" && slices.ContainsFunc(e.lc.ExcludeRepos, func(x string) bool { return strings.Contains(x, "/@") })
	if policyNodeUnreachable(e.lc) {
		return nil, atKey, 0, nil
	}
	lc, db, err := budgetDBFor(ctx, e.lc)
	if err != nil {
		return nil, atKey, 0, err
	}
	if budgetDBUnadopted(ctx, lc, infra.NewDB(db, lc.Name, lc.GCPProject, ""), "this stage pins nothing there", selfCommand()+" update") != "" {
		return nil, atKey, 0, nil
	}
	_, found, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil || !found {
		return nil, atKey, 0, err
	}
	pol, err := publishedPolicyOf(raw, true)
	if err != nil {
		// An older node is the policy stage's to migrate first.
		return nil, atKey, 0, nil
	}
	noteSecretRules(ctx, db, pol)
	for name := range projectEntries(pol, lc) {
		if _, ok := pinOf(pol.BitbucketProjectPins, name); !ok {
			unpinned++
		}
	}
	return db, atKey, unpinned, nil
}

const projectPinsOwed = "pin Bitbucket projects and write exclude_repos in its plain form"

func (s projectPinsStage) Check(ctx context.Context) (initflow.Status, error) {
	st, err := s.rereadStage.Check(ctx)
	if err != nil {
		return st, err
	}
	_, atKey, unpinned, err := s.owed(ctx)
	if err != nil || (!atKey && unpinned == 0) {
		return st, err
	}
	return initflow.Status{State: initflow.Todo, Detail: projectPinsOwed}, nil
}

func (s projectPinsStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	_, atKey, unpinned, err := s.owed(ctx)
	if err != nil {
		return initflow.Plan{}, err
	}
	if !atKey && unpinned == 0 {
		return s.rereadStage.Plan(ctx, env)
	}
	return initflow.Plan{Detail: projectPinsOwed}, nil
}

func (s projectPinsStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	var out initflow.Outcome
	st, err := s.rereadStage.Check(ctx)
	if err != nil {
		return out, err
	}
	if st.State == initflow.Todo {
		if out, err = s.rereadStage.Apply(ctx, env); err != nil {
			return out, err
		}
	}
	db, atKey, unpinned, err := s.owed(ctx)
	if err != nil || (!atKey && unpinned == 0) {
		return out, err
	}
	// A coding agent's session writes here only under the managed gate, as
	// every stage does (D1016).
	if marker := agentMarker(os.Getenv, s.e.r.stdinTerminal()); marker != "" && !s.e.r.gateUnderway() {
		return out, &initflow.AgentError{Marker: marker}
	}
	w := s.e.r.w
	if atKey {
		next, err := rewriteAtKeys(w, s.e.path)
		if err != nil {
			return out, err
		}
		if next != nil {
			s.e.lc.ExcludeRepos, s.e.lc.ExcludeProjectUUIDs = next.ExcludeRepos, next.ExcludeProjectUUIDs
			s.e.reloadOld()
			out.Changed, out.Detail = true, "rewrote exclude_repos"
		}
	}
	if unpinned > 0 {
		// The same role the publish asks: this writes the node too.
		if err := settingsAccessGate(ctx, s.e.lc, s.e.r.cmd.CommandPath()+" pinning Bitbucket projects"); err != nil {
			s.e.r.warn(oneLineCLI(err.Error()))
			return out, nil
		}
		lc, _, err := budgetDBFor(ctx, s.e.lc)
		if err != nil {
			return out, err
		}
		wrote, err := pinBitbucketProjects(ctx, w, db, lc, s.e.path)
		if err != nil {
			return out, err
		}
		if wrote {
			s.e.lc.PolicyGeneration = lc.PolicyGeneration
			s.e.reloadOld()
			out.Changed, out.Detail = true, "pinned Bitbucket projects"
		}
	}
	return out, nil
}
