package cli

import (
	"context"
	"fmt"
	"os"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// access_gate.go is the enforcement half of the roles and scopes (RS6c of
// docs/roles-scopes/implementation-plan.md): the check the image, budget,
// accounts, secrets and project-repository commands make before they write, and
// the one `budget show` makes before it reads the project's spend (D1586).
//
// The roster is the grants node and nothing else (F21): this machine's own
// config lists are text a person edits, so a role read from them would be a
// courtesy rather than a check — the reason access.Caller is the credential and
// never localcfg's `user:` key. The node lives in the budget database, so a
// config that names no backend has no roster this machine can read: that is an
// installation whose `fugaro update` has not migrated its lists yet — the update
// is the one command of the HARD RULE and it arrives at once — and it is also a
// machine whose own config does not name that database, which reaches no node
// either way. Both behave exactly as these commands did before this task.
//
// An installation that HAS migrated is judged by its roster whatever that roster
// holds, and an emptied one is judged by the empty roster: the node and the
// marker the write that empties it leaves beside it (access.PathMigrated) are
// what tell the two apart, because an absent node is what a project nobody has
// migrated and a project whose last grant was revoked look like in the database. What is NOT
// the rule is "everyone holds everything": wherever an installation has a roster
// every check below is made, and a roster that cannot be READ is a refusal
// rather than an empty one — failing open there would hand the strongest roles
// to whoever the database cannot answer for.
//
// Which action each command asks about is F19's project-level list and the
// decisions it carries: the image catalog and accounts are the project's
// (D1584), the spend document is read at project scope (D1586), and a budget or
// a secret that belongs to one repository needs admin on that repository.

// accessJudged is one command's judgement: the resolver's input, and the caller
// it is about.
type accessJudged struct {
	in     accesslib.Input
	caller string
	// projects is nil (the interface, never a typed nil) for a project-level
	// question.
	projects projectpolicy.ProjectResolver
}

// accessJudge reads the roster for one command, and answers nil when this
// machine has none to read. repoLevel also reads the published policy's
// allow_repos: it gates a repository-level answer before any grant is read
// (access.Effective), and a project-level question never consults it. declined
// opens the sentence a refusal prints, including the one this function makes
// itself when it cannot read the caller.
func accessJudge(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, repoLevel bool, declined string) (*accessJudged, error) {
	if lc == nil || lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil, nil
	}
	// This gate reaches the cloud on the caller's own credential, so it stands
	// where every other cloud open stands: without this guard a command that
	// never opened the cloud before — a local config edit, say — would make its
	// request under GODEBUG=http2debug, which prints that request's headers,
	// the bearer token included, to stderr.
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return nil, err
	}
	if db == nil {
		_, opened, err := budgetDBFor(ctx, lc)
		if err != nil {
			return nil, err
		}
		db = opened
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return nil, dbErr(lc, err, false)
	}
	if !node.Found {
		// An absent node is two states, and access.PathMigrated tells them
		// apart: an installation whose last grant was revoked holds a roster of
		// nobody, and one whose lists have never been migrated holds no roster
		// at all. The first is judged below — the empty roster is what a
		// project-level action is refused against, so revoking the last grant
		// cannot hand the project's own surfaces to whoever asks next — and the
		// second is left exactly as it was before this task.
		migrated, err := accesslib.Migrated(ctx, db)
		if err != nil {
			return nil, dbErr(lc, err, false)
		}
		if !migrated {
			return nil, nil
		}
	}
	in := accesslib.Input{Grants: node.Grants, Implicit: userImplicitAdmins(lc)}
	var projects projectpolicy.ProjectResolver
	if repoLevel {
		p, found, err := projectPolicyRead(ctx, lc)
		if err != nil {
			return nil, policyReadErr(err)
		}
		in.AllowRepos = []string{"*"}
		if found {
			in.AllowRepos, in.ProjectPins = p.AllowRepos, p.BitbucketProjectPins
		}
		projects = newBBProjects(lc)
	}
	caller, err := callerOf(ctx, lc, userCallerLookup)
	if err != nil {
		return nil, accessNoCaller(declined, err)
	}
	return &accessJudged{in: in, caller: caller, projects: projects}, nil
}

// accessGateProject refuses a project-level change unless the caller holds
// admin at project scope (F19), and it writes nothing. declined opens the
// sentence ("nothing was written") and what names the change in it.
func accessGateProject(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, declined, what string) error {
	return accessGate(ctx, lc, db, accesslib.ActionManageProject, "", declined, what)
}

// accessGateProjectRead is accessGateProject for one of the project-level
// reads, and D1586's: nothing is written either way, so the sentence says what
// is not shown rather than what was not written.
func accessGateProjectRead(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, declined, what string) error {
	return accessGate(ctx, lc, db, accesslib.ActionViewProject, "", declined, what)
}

// accessGateRepo refuses a change to one repository unless the caller holds
// admin on it. The repository is the owner/name the command works in, and the
// provider — the other half of the canonical name a grant's scope is written
// in — is the one the command has already resolved that repository's storage
// slug by (repoProvider: the local config's entry, then the checkout's
// fugaro.yaml), so a repository the command can act on is one the resolver can
// be asked about.
func accessGateRepo(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, repo, declined, what string) error {
	judged, err := accessJudge(ctx, lc, db, true, declined)
	if err != nil || judged == nil {
		// The canonical name is computed only once there is a roster to judge
		// against, so a machine with none keeps the behaviour it had: it can
		// no more refuse a repository name than it can check one.
		return err
	}
	provider := (&cloudEnv{lc: lc}).repoProvider(repo, checkoutConfig(ctx, repo))
	canonical, err := projectpolicy.Canonical(provider, repo)
	if err != nil {
		return userErr("%s: %v; nothing was written", safetext.Field(repo), err)
	}
	return accessDecide(ctx, judged, accesslib.ActionManageRepo, canonical, declined, what)
}

// accessGate is the one check the project-level two above make: declined opens
// the refusal and what names the change in it.
func accessGate(ctx context.Context, lc *localcfg.Config, db *rtdb.Client, action accesslib.Action, repo, declined, what string) error {
	judged, err := accessJudge(ctx, lc, db, repo != "", declined)
	if err != nil || judged == nil {
		return err
	}
	return accessDecide(ctx, judged, action, repo, declined, what)
}

// accessDecide is the judgement itself: repo is the canonical repository a
// repository-level action names, and "" for a project-level one.
func accessDecide(ctx context.Context, judged *accessJudged, action accesslib.Action, repo, declined, what string) error {
	role, known := accessActionRole(action)
	if !known {
		return remote(fmt.Errorf("cli: %s is not an action this gate judges", action))
	}
	ok, err := accesslib.AllowedIn(ctx, judged.projects, judged.in, judged.caller, action, repo)
	if err != nil {
		return userErr("%s: %w", declined, err)
	}
	if ok {
		return nil
	}
	return &accessDenied{err: accessRefusal(judged, role, repo, declined, what)}
}

// accessActionRole is the least role an action takes and whether this gate
// judges it at all. access's own table is the authority for both (F19): a
// command that asked about a role the resolver does not require would print a
// sentence about a rule nobody applies.
func accessActionRole(action accesslib.Action) (accesslib.Role, bool) {
	switch action {
	case accesslib.ActionViewProject:
		return accesslib.RoleViewer, true
	case accesslib.ActionManageRepo, accesslib.ActionManageProject:
		return accesslib.RoleAdmin, true
	}
	return accesslib.RoleNone, false
}

// accessDenied marks the one answer of this gate that says the caller may not:
// a roster the caller is not in, as opposed to a read that failed (a roster or
// a credential this machine could not read) or a refusal of the environment
// (GODEBUG's http2debug). The two are the same error to a command that stops on
// either — which is every caller but one — and the update's catalog rebuild
// reads the difference: a caller the roster does not admit is the rule working
// and is printed as the entry's one-line not-rebuilt refusal, while a gate that
// could not run is the stage's own failure and keeps its own sentence
// (admitCatalogResubmit, catalogOutcome).
type accessDenied struct{ err error }

func (e *accessDenied) Error() string { return e.err.Error() }

func (e *accessDenied) Unwrap() error { return e.err }

// accessRefusal is the sentence a refused command prints: the role and the
// scope the action needs, what the caller holds instead, and the grant to ask
// for. It is a refusal and never a prompt (the global constraints), and it
// names the action by what the command was doing rather than by the resolver's
// word for it.
func accessRefusal(j *accessJudged, role accesslib.Role, repo, declined, what string) error {
	held := userHeldText(userGrantsOf(j.in.Grants, j.caller))
	who := safetext.Field(j.caller)
	if repo == "" {
		// The sentence names the scope the grant needs and not what the caller
		// holds instead of it: a caller refused here may hold a project-scope
		// role that is simply too small (a viewer setting the caps), so a clause
		// about repository roles would describe the wrong person.
		return userErr("%s: %s needs %s at project scope; you (%s) hold %s. Ask an admin for it", declined, what, role, who, held)
	}
	// accessDecide asked already, so this reads the resolver's cache.
	if ok, _ := projectpolicy.AdmitRepoIn(context.Background(), j.projects, j.in.AllowRepos, j.in.ProjectPins, repo); !ok {
		// A repository the published allow-list does not admit is one nobody
		// holds a role in, whatever the node says: the same rule the launch
		// gate makes, and a refusal that named a role would send its reader to
		// ask for a grant that cannot change the answer.
		return userErr("%s: %s names %s, which the project's allow_repos does not admit; no grant covers it", declined, what, safetext.Field(repo))
	}
	return userErr("%s: %s needs %s on %s; you (%s) hold %s. Ask an admin for it", declined, what, role, safetext.Field(repo), who, held)
}

// accessNoCaller is the refusal of a credential the CLI cannot read a member
// from: the caller is the credential and never the local config's `user:` key
// or git config user.email (F21), so a credential nobody can be named from is
// nobody this command can judge. declined opens the sentence with what the
// command was doing, which for the project's own read is not a write.
func accessNoCaller(declined string, err error) error {
	return userErr("%s: could not read who that credential belongs to (%v); run gcloud auth application-default login", declined, err)
}
