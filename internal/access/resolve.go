package access

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/google"

	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// Input is what the resolver decides against: the stored grants, the implicit
// project admins, the published allow_repos and the licence state. It is given
// rather than read here, so the resolver is a pure function of its arguments
// and one answer is testable without a database, a file or a clock.
type Input struct {
	// Grants are the stored role and scope pairs.
	Grants []Grant
	// Implicit are the members who hold admin at project scope without a
	// stored grant: the GCP project's owners and editors and the budget
	// admins (F17.3, roles.md D689). They are an input — read from the
	// installation's own outputs — and never a stored pair (F27), and they
	// count toward the last-admin rule, so a revoke that would leave only an
	// implicit admin is not a revoke of the last one (F22).
	Implicit []string
	// AllowRepos is the published policy's allow_repos. A scope never admits a
	// repository it does not, because a repository outside it cannot run at
	// all (F27); an empty list is the deny-all case projectpolicy.AdmitRepo
	// documents, and the caller decides whether it is holding a published
	// deny-all policy or no policy at all.
	AllowRepos []string
	// ProjectPins is the published bitbucket_project_pins, which the project
	// patterns of AllowRepos and of a grant's scope are matched against.
	ProjectPins map[string]string
	// Lapse is the licence-gate input (D1582): true while a subscription has
	// lapsed. No role rule in this package reads it — a lapse limits the
	// Subscription surfaces (ee/, RS9), never the MIT core the resolver
	// answers for, so it must not drop anybody's role — and it is carried here
	// so the surface that does limit them has the one input asking for it. The
	// one reader is lapse.go's SubscriptionAllowed, and what it limits with is
	// ee/'s, not this package's.
	Lapse bool
}

// Effective returns the role caller holds in repo: the highest role of the
// grants that name them and whose scope covers the repository, or admin for an
// implicit project admin (F17.3).
//
// caller is a grant member ("user:<address>", the spelling Grant.User and
// Caller carry). repo is a canonical repository (projectpolicy.Canonical).
// Anything else — an empty caller, an empty repository, a repository the
// published allow_repos does not admit, a grant whose role or scope this
// package did not parse — resolves to RoleNone rather than to a role, and the
// highest role wins by Rank, never by the order the grants are stored in.
//
// The allow_repos gate comes first, implicit admins included: a repository the
// published policy does not admit cannot run at all, so nobody holds a role in
// it, and an answer of "admin" there would be a role in a repository the
// project does not have (F27).
func Effective(in Input, caller, repo string) Role {
	role, _ := EffectiveIn(context.Background(), nil, in, caller, repo) // no resolver, no error
	return role
}

// EffectiveIn is Effective with project patterns decided by r. A resolver's
// error is returned with RoleNone, so a caller can say the lookup failed
// rather than that nobody holds a role.
func EffectiveIn(ctx context.Context, r projectpolicy.ProjectResolver, in Input, caller, repo string) (Role, error) {
	if caller == "" || repo == "" {
		return RoleNone, nil
	}
	admitted, err := projectpolicy.AdmitRepoIn(ctx, r, in.AllowRepos, in.ProjectPins, repo)
	if err != nil || !admitted {
		return RoleNone, err
	}
	if isImplicit(in, caller) {
		return RoleAdmin, nil
	}
	best := RoleNone
	for _, grant := range in.Grants {
		if grant.User != caller || !grant.Role.Valid() || !grant.Scope.Valid() {
			continue
		}
		covers, err := scopeCovers(ctx, r, in.ProjectPins, grant.Scope, repo)
		if err != nil {
			return RoleNone, err
		}
		if !covers {
			continue
		}
		if grant.Role.Rank() > best.Rank() {
			best = grant.Role
		}
	}
	return best, nil
}

// Action is one thing a caller may do, named so a command asks about the thing
// it is doing rather than about a role (F19). The set is closed: an Action
// this package does not know is refused, so a command that asks about a typo
// is refused rather than allowed.
type Action string

const (
	// ActionViewRepo reads a repository's runs, its logs and its state.
	ActionViewRepo Action = "view-repo"
	// ActionLaunch starts a run of a repository.
	ActionLaunch Action = "launch"
	// ActionCancel cancels a run of a repository (D1587: an operator cancels
	// within scope, and an ordinary viewer does not cancel at all).
	ActionCancel Action = "cancel"
	// ActionManageRepo changes a repository's own settings, overrides and
	// derived image (within the project layer's guardrails, which the write's
	// own merge enforces — F9).
	ActionManageRepo Action = "manage-repo"
	// ActionViewProject reads the project-level surfaces: spend and members
	// (F19, D1586).
	ActionViewProject Action = "view-project"
	// ActionManageProject changes a project-level surface: the project layer
	// and its guardrails, allow_repos, the image catalog, accounts, the global
	// budget, setup/update/config publish, and the grants of project or
	// all-repos scope (F19; D1591 keeps these to a project-scope admin until
	// RS12).
	ActionManageProject Action = "manage-project"
	// ActionHandoffAgent hands an orchestrator agent from one developer to
	// another, or to the project (the stateless orchestrator plan's O17). It is
	// an action of its own rather than ActionManageProject because a command
	// asks about the thing it is doing (F19), and it is project-level like the
	// others: an agent belongs to the project, so an all-repos admin and a
	// repository admin are as far from it as they are from its settings.
	ActionHandoffAgent Action = "handoff-agent"
)

// actionRule is what one action takes: the least role that may do it, and
// whether it is a project-level action — one that only a project-scope role
// holds, because an all-repos admin holds no project-level thing (F19).
type actionRule struct {
	min     Role
	project bool
}

// actionRules is the whole table. It is unexported and complete: Allowed
// refuses an action that is not one of these, and the list is what a reviewer
// reads to see that every action names the role F19 gives it.
var actionRules = map[Action]actionRule{
	ActionViewRepo:      {min: RoleViewer, project: false},
	ActionLaunch:        {min: RoleOperator, project: false},
	ActionCancel:        {min: RoleOperator, project: false},
	ActionManageRepo:    {min: RoleAdmin, project: false},
	ActionViewProject:   {min: RoleViewer, project: true},
	ActionManageProject: {min: RoleAdmin, project: true},
	ActionHandoffAgent:  {min: RoleAdmin, project: true},
}

// Allowed reports whether caller may do action in repo. A project-level action
// never reads repo (the project is the scope), and a repository action needs a
// canonical repository: an empty one is refused by Effective.
//
// It is the one gate a command asks, so the refusal it prints and the role it
// names come from one place. What it does not do is decide what the caller
// holds in the cloud: a project-wide IAM grant reaches every repository with
// gcloud whatever this answers (D1580, D1591).
func Allowed(in Input, caller string, action Action, repo string) bool {
	held, rule, known := roleFor(in, caller, action, repo)
	if !known {
		return false
	}
	return held.AtLeast(rule.min)
}

// AllowedIn is Allowed with project patterns decided by r; a resolver's error
// refuses and is returned.
func AllowedIn(ctx context.Context, r projectpolicy.ProjectResolver, in Input, caller string, action Action, repo string) (bool, error) {
	rule, known := actionRules[action]
	if !known || rule.project {
		return Allowed(in, caller, action, repo), nil
	}
	held, err := EffectiveIn(ctx, r, in, caller, repo)
	return err == nil && held.AtLeast(rule.min), err
}

// roleFor resolves one action for one caller: the role they hold for it, the
// rule the action takes, and whether this package knows the action at all. It
// is the half Allowed and SubscriptionAllowed share — the lapse and the seat
// limit are applied to the answer, never to the resolution — so that the two
// gates cannot come to differ about what a caller holds.
func roleFor(in Input, caller string, action Action, repo string) (Role, actionRule, bool) {
	rule, known := actionRules[action]
	if !known {
		return RoleNone, actionRule{}, false
	}
	if rule.project {
		return EffectiveAtProject(in, caller), rule, true
	}
	return Effective(in, caller, repo), rule, true
}

// EffectiveAtProject returns caller's role at project scope: admin for an
// implicit admin, and otherwise the highest role of the grants that name them
// with the project scope (an all-repos or repository grant holds no
// project-level thing, F19). Anything else — an empty caller, a grant whose
// role or scope this package did not parse — resolves to RoleNone, and the
// highest role wins by Rank.
//
// A project-level action asks it (Allowed), and so does a paired device's own
// role: a device node records a role and no scope (D1588), so what a device may
// hold is exactly what its pairing user holds here, and a caller whose grants
// are all repository-scoped holds nothing a device could carry.
//
// It gates on Scope.Valid for the same reason Effective does, and it is the
// half where skipping it would matter most: a grant whose kind is ScopeProject
// but whose value this package did not parse (a project scope carrying
// repositories) would otherwise read as project admin, which is the role that
// hands out every other. The kind alone is not the scope.
func EffectiveAtProject(in Input, caller string) Role {
	if caller == "" {
		return RoleNone
	}
	if isImplicit(in, caller) {
		return RoleAdmin
	}
	best := RoleNone
	for _, grant := range in.Grants {
		if grant.User != caller || !grant.Role.Valid() || !grant.Scope.Valid() || grant.Scope.Kind != ScopeProject {
			continue
		}
		if grant.Role.Rank() > best.Rank() {
			best = grant.Role
		}
	}
	return best
}

// Self returns the role caller holds and the scope that role is held at: the
// caller's own read (D2907 of docs/console-improvements/reconciliation.md),
// which is the one question a caller may ask about themselves and the document
// `fugaro user ls --me --json` publishes.
//
// It resolves over the same Input the gates judge with — the stored grants and
// the implicit project admins — so a console that reads it to decide which
// controls to disable cannot disagree with the command that would refuse the
// write. Where Effective answers "the role in ONE repository" and
// EffectiveAtProject "the role at project scope", Self answers "the role, and
// the scope it is held at", because a caller reading their own role needs to
// know whether it reaches the project, every repository the policy admits, or
// the patterns a grant names.
//
// The resolution is Effective's, without a repository to cover:
//
//   - an implicit project admin holds admin at project scope (F17.3);
//   - otherwise the role is the highest of the grants that name the caller and
//     whose scope this package parsed, and the scope is that grant's own — a
//     tie between two grants of the same role goes to the wider scope, so a
//     caller holding admin at all-repos and admin at one repository is told the
//     wider one, which is the one that decides more of their commands;
//   - a caller no valid grant names holds RoleNone, and the zero Scope with it.
//     A grant whose role or scope this package did not parse is skipped rather
//     than read as anything (the fail-closed rule).
//
// The published allow_repos is deliberately not read: it decides whether a
// repository is admissible at the moment of a check (Effective), while a
// caller's own role is a fact of the roster whatever the policy admits, and the
// read that asks for it is not about a repository. A consumer that maps this
// answer onto repository-level actions weighs the scope itself, as
// Effective's own gate does.
func Self(in Input, caller string) (Role, Scope) {
	if caller == "" {
		return RoleNone, Scope{}
	}
	if isImplicit(in, caller) {
		return RoleAdmin, Scope{Kind: ScopeProject}
	}
	best, at := RoleNone, Scope{}
	for _, grant := range in.Grants {
		if grant.User != caller || !grant.Role.Valid() || !grant.Scope.Valid() {
			continue
		}
		if grant.Role.Rank() > best.Rank() ||
			(grant.Role == best && scopeWidth(grant.Scope.Kind) > scopeWidth(at.Kind)) {
			best, at = grant.Role, grant.Scope
		}
	}
	return best, at
}

// scopeWidth orders the scope kinds by how much of a project they cover, which
// is the tie-break Self uses between two grants of one role: project covers the
// project's own surfaces and every repository, all-repos every repository the
// policy admits, and a repository list the repositories it names and no
// project-level surface (F19). An unparsed kind covers nothing and sorts below
// all three.
func scopeWidth(kind ScopeKind) int {
	switch kind {
	case ScopeProject:
		return 3
	case ScopeAllRepos:
		return 2
	case ScopeRepos:
		return 1
	}
	return 0
}

// ErrAmbiguousMember is a roster that spells one address two ways.
var ErrAmbiguousMember = errors.New("the roster names one address in two spellings that differ only in case, so neither is used: remove one with `fugaro user revoke`")

// FindMember returns the roster's own spelling of member ("user:<address>"),
// whatever the case of either, and "" when the roster does not name it. Two grants
// that spell one address two ways are ErrAmbiguousMember and never a choice between
// them. An implicit admin who also has a grant is one person, under the grant's
// spelling, which is the one everything written for them is keyed by.
func FindMember(in Input, member string) (string, error) {
	granted := make([]string, 0, len(in.Grants))
	for _, grant := range in.Grants {
		granted = append(granted, grant.User)
	}
	for _, names := range [][]string{granted, in.Implicit} {
		found := ""
		for _, name := range names {
			if !SameAddress(name, member) {
				continue
			}
			if found != "" && found != name {
				return "", ErrAmbiguousMember
			}
			found = name
		}
		if found != "" {
			return found, nil
		}
	}
	return "", nil
}

// Place finds the person an address names on the roster, whatever the case of
// either spelling. It returns the member to ask about and the input to ask
// with, in which an implicit admin the machine spells another way is implicit
// under that spelling too. "" is a person the roster does not name.
func Place(in Input, address string) (Input, string, error) {
	member, err := Member(address)
	if err != nil {
		return in, "", nil // an address no member can be built from is one no roster names
	}
	found, err := FindMember(in, member)
	if err != nil {
		return in, "", err
	}
	if !isImplicit(in, found) && slices.ContainsFunc(in.Implicit, func(m string) bool { return SameAddress(m, member) }) {
		in.Implicit = append(slices.Clone(in.Implicit), found)
	}
	return in, found, nil
}

// SameAddress reports whether two addresses differ in case alone. One of them must
// be ASCII, as Member's result is: the lengths then keep a character that only
// folds to a letter from passing for it.
func SameAddress(a, b string) bool {
	return len(a) == len(b) && strings.EqualFold(a, b)
}

// isImplicit reports whether caller is one of the implicit project admins.
func isImplicit(in Input, caller string) bool {
	for _, member := range in.Implicit {
		if member == caller {
			return true
		}
	}
	return false
}

// Caller returns the member the credential the command will use belongs to, in
// the "user:<address>" form the grants are written with. It is the answer to
// "who is asking", and it is the only one: the caller is the credential, never
// the local configuration's `user:` key and never `git config user.email`,
// both of which are text a person or a coding agent can set (F21). A check
// built on either is a courtesy; this one is a check.
//
// A credential it cannot read — no Google credentials, a token whose userinfo
// refuses, an address a grant member could not carry, a service account's
// address, an unverified address — returns an error and no member, so a caller
// that ignores the error still holds nothing that could match a grant. The
// service account's is the one of those a caller acts on rather than prints,
// and it says which it is (ErrServiceAccount).
func Caller(ctx context.Context) (string, error) {
	address, err := credentialEmail(ctx)
	if err != nil {
		return "", err
	}
	if strings.HasSuffix(strings.ToLower(address), serviceAccountSuffix) {
		return "", fmt.Errorf("%w (%s is not a person the grants can name)", ErrServiceAccount, address)
	}
	member, err := Member(address)
	if err != nil {
		return "", fmt.Errorf("the credential's own address: %w", err)
	}
	return member, nil
}

// ErrServiceAccount is the refusal Caller returns for a service account's
// credential, and it is a sentinel because what it carries is a fact a caller
// decides on rather than one it prints: such a credential is not a person, and
// a command whose check is about people — the settings and policy writes
// (RS6b) — admits it without asking, which is what keeps `fugaro config
// publish FILE` and `fugaro project policy publish` working under one, as
// docs/settings-commands requires of those two doors.
//
// It is deliberately not "the credential could not be read". Every OTHER way
// Caller fails — no Google credentials, an outage, an address the provider has
// not verified — is a question left unanswered, and a caller that reads that as
// "nobody in particular" turns its check off exactly when the credential is
// broken, which is when a check is worth having.
var ErrServiceAccount = errors.New("the credential is a service account's")

// serviceAccountSuffix is how a service account's address ends. Such a
// credential is not a person: grants are members, and a member is an address a
// person has, so a machine's credentials hold nothing here whatever is stored.
const serviceAccountSuffix = ".gserviceaccount.com"

// credentialEmail returns the verified address of the credential the command
// will use. It is a package variable so a test never reaches the network, and
// so the one reader is replaceable at a seam rather than copied.
//
// The reader is Google's userinfo endpoint through the application-default
// credentials, which is the reader the tree already trusts for the same
// question (internal/cli's authenticatedUser asks it before writing the first
// project config). It is restated here rather than shared because this package
// cannot import internal/cli, and the CLI cannot yet take this one: nothing in
// the CLI calls this package while the work is inert (RS1), and RS5 points the
// commands at this reader and retires that one.
var credentialEmail = func(ctx context.Context) (string, error) {
	ts, err := google.DefaultTokenSource(ctx, oauth2UserinfoEmail)
	if err != nil {
		return "", fmt.Errorf("no Google credentials: %w", err)
	}
	httpClient := &http.Client{
		Timeout:   credentialTimeout,
		Transport: &oauth2.Transport{Source: oauth2.ReuseTokenSource(nil, ts)},
	}
	return credentialUserinfoEmail(ctx, httpClient, userinfoURL)
}

const (
	// oauth2UserinfoEmail is the scope the userinfo endpoint needs to answer
	// with an address.
	oauth2UserinfoEmail = "https://www.googleapis.com/auth/userinfo.email"
	// userinfoURL is Google's OpenID Connect userinfo endpoint.
	userinfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
	// credentialTimeout bounds the one call this package makes.
	credentialTimeout = 20 * time.Second
	// maxUserinfoBytes bounds what is read from that call: a userinfo document
	// is a few hundred bytes, and a body that never ends must not be read.
	maxUserinfoBytes = 64 << 10
)

// credentialUserinfoEmail reads the verified address of the user the client's
// token belongs to. An address the endpoint does not mark verified is refused:
// an unverified address is one a provider has not confirmed, and the grants
// name addresses.
func credentialUserinfoEmail(ctx context.Context, httpClient *http.Client, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	resp, err := httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("asking the credential who it belongs to: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxUserinfoBytes))
	if err != nil {
		return "", err
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("asking the credential who it belongs to: %s", resp.Status)
	}
	var who struct {
		Email    string `json:"email"`
		Verified bool   `json:"email_verified"`
	}
	if json.Unmarshal(body, &who) != nil || who.Email == "" {
		return "", fmt.Errorf("the credentials have no email (they were not made with the %s scope)", oauth2UserinfoEmail)
	}
	if !who.Verified {
		return "", fmt.Errorf("the credential's address is not verified")
	}
	return who.Email, nil
}
