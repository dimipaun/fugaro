package infra

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	iam "google.golang.org/api/iam/v1"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// Firebase accepts a custom sign-in token signed by ANY service account of
// the project (live Check 26, step 7: a token signed by fugaro-scheduler was
// accepted). The real boundary of the budget database's identity is therefore
// who can sign as a service account of the Firebase project, not who holds
// the signer account's minter role. TokenSigners lists those principals,
// read-only, from the project's IAM policy and each service account's.

// SignerKind says what a principal can do about signing.
type SignerKind int

const (
	// SignerSigns can sign as an account: the role holds signJwt, signBlob,
	// getAccessToken, implicitDelegation or serviceAccountKeys.create.
	SignerSigns SignerKind = iota + 1
	// SignerGrants can grant itself the right to sign (the role holds
	// iam.serviceAccounts.setIamPolicy), on a single account or all of them.
	SignerGrants
	// SignerUnread: the role's permissions, or the account's policy, could
	// not be read, so what the principal can do is not known.
	SignerUnread
)

// SignerClass says how to treat a finding that is not part of the design.
type SignerClass int

const (
	// SignerRisk (the zero value): unexpected power, to review and remove.
	SignerRisk SignerClass = iota
	// SignerGoogleAgent: a Google-operated service agent of THIS project. It
	// holds roles that can sign or change IAM because the service needs them;
	// it cannot be removed without breaking the service, and trusting it is
	// trusting Google.
	SignerGoogleAgent
	// SignerOwner: a project owner (roles/owner on the project), the trust
	// root: owners can always create keys or grant themselves anything.
	SignerOwner
	// SignerManaged: the managed deployment's own grant, which Fugaro's own
	// Terraform makes on purpose (managedGrant): the deployer account holding
	// one of the seven conditioned custom roles under exactly the condition
	// the module writes, or an operator the installation names holding the
	// token-creator role on the deployer account itself. It is a WARNING, and
	// it is the layout that makes it one. This check reads the Firebase
	// project's policy and the policy of each of its accounts, and the two
	// bindings are in the deployer's own project, so it sees them exactly
	// where the Firebase project IS the deployer's own project — and there the
	// deployer is a signer: its other, unconditioned role (tf.DeployerRole)
	// holds iam.serviceAccounts.create, so the account creates an fmgd- account
	// of that very project, the condition above names exactly the accounts it
	// creates, and it can grant itself the token-creator role on the one it
	// made; Firebase accepts a token signed by ANY account of the project
	// (live Check 26, step 7). What the condition admits once a service
	// enforces it is Check 68 of docs/gcp-live-checklist.md's to measure and is
	// not read here (docs/managed-deployer-fence/spec.md) — and a grant whose
	// harmlessness rests on an unmeasured answer is not an information line.
	// Removing either binding stops the managed replacement `fugaro update`
	// runs, so the warning names the path and carries no remove command.
	SignerManaged
)

// Managed is the installation's own managed deployment, as the local config
// records it: Project is the GCP project the installation lives in (the
// deployer account is there, tf.DeployerAccount) and Operators are the
// principals the installation names — localcfg's terraform.admins, the list
// the module's own var.operators is fed from, which is where this field's name
// comes from — the ones the module grants the token-creator role to, on that
// account and on the resident orchestrator's and the verifier's own
// (impersonationGrant). The zero value recognises nothing, so every managed
// grant is then a warning.
type Managed struct {
	Project   string
	Operators []string
	// Issuer is the credentials service's own account: the ONE designed
	// signer of the runs' identity once the grant has moved (D3121, LM13), and
	// the account the Firebase root's issuer row grants the minter role on the
	// signer. Empty recognises no designed signer, so every minter row on the
	// signer is then a finding — the state of an installation whose update has
	// not moved the grant.
	Issuer string
}

// SignerCondition is a conditional binding's condition.
type SignerCondition struct{ Title, Expression string }

// SignerFinding is one principal's binding that signs, can grant signing, or
// could not be read. Account is the service account the binding is on, ""
// when it is on the whole project.
type SignerFinding struct {
	Kind      SignerKind
	Member    string
	Role      string
	Account   string
	Condition *SignerCondition
	// Expected is set for what the design expects (Why says what); everything
	// else is a risk to name.
	Expected bool
	// Why is the class's own sentence about the finding: why a class that is
	// not a risk is not one (SignerGoogleAgent, SignerOwner, the designed
	// cases), and for SignerManaged which of the module's own bindings the
	// finding is (the signing path is the same for both, so the line says it
	// once).
	Why string
	// Class is SignerRisk for everything that is not Expected and not one of
	// the inherent or designed cases (set only for findings that sign or
	// grant).
	Class SignerClass
	// OldMinter is set when the binding is the minter role on the runs' signer
	// held by a principal that is not the issuer: the row the design takes off
	// launchers, operators and the resident orchestrator, and which `fugaro
	// update` moves to the credentials service (D3121, D3127). Its fix is that
	// update — removing the row by hand before the service answers would stop
	// every launch — and doctor says so.
	OldMinter bool
	// Perms are the permissions of the role, as the IAM API resolves them,
	// that make it sign or grant (empty for SignerUnread).
	Perms []string
	// Err is why a SignerUnread finding could not be read.
	Err string
}

// Domains of Google's service agents (service-<project number>@<domain>), and
// of the legacy ones that carry the bare number (<number>@<domain>). The
// default compute account (<number>-compute@developer.gserviceaccount.com)
// is deliberately absent: it is a plain account that people grant roles to.
//
// The gcp-sa-<product> domain is a wildcard: Google's agents live under many
// gcp-sa-* domains and there is no fixed published set, so any gcp-sa-* label
// is accepted. That prefix is not verified as reserved to Google; the email
// must still carry THIS project's number exactly (service-<number>@), which
// another party cannot hold without owning a service agent of this project,
// so the impact of a look-alike is low.
var (
	agentDomainRE   = regexp.MustCompile(`^(?:gcp-sa-[a-z0-9-]+|serverless-robot-prod|containerregistry|compute-system|container-engine-robot|gcf-admin-robot|firebase-rules|dataflow-service-producer-prod|cloud-ml\.google\.com|gae-api-prod\.google\.com)\.iam\.gserviceaccount\.com$`)
	legacyAgentDoms = []string{"cloudservices.gserviceaccount.com", "cloudbuild.gserviceaccount.com"}
)

// googleServiceAgent reports whether member is a Google-operated service
// agent of the project with the given number: a service account whose email
// is exactly service-<number>@<pinned agent domain>, or <number>@<legacy
// agent domain>. number 0 (unknown) qualifies nothing, and so does another
// project's number, another domain, or another member type.
func googleServiceAgent(member string, number uint64) bool {
	if number == 0 {
		return false
	}
	email, ok := strings.CutPrefix(strings.ToLower(member), "serviceaccount:")
	if !ok {
		return false
	}
	n := strconv.FormatUint(number, 10)
	if d, ok := strings.CutPrefix(email, "service-"+n+"@"); ok {
		return agentDomainRE.MatchString(d)
	}
	if d, ok := strings.CutPrefix(email, n+"@"); ok {
		return slices.Contains(legacyAgentDoms, d)
	}
	return false
}

// Permissions that sign as an account directly (a Firebase custom token is a
// JWT signed by the account's key), and the one that can grant them.
var (
	signPermissions  = []string{"iam.serviceAccounts.signJwt", "iam.serviceAccounts.signBlob", "iam.serviceAccounts.getAccessToken", "iam.serviceAccounts.implicitDelegation", "iam.serviceAccountKeys.create"}
	grantPermissions = []string{"iam.serviceAccounts.setIamPolicy", "resourcemanager.projects.setIamPolicy"}
)

var adminSDKRE = func(fp string) *regexp.Regexp {
	return regexp.MustCompile(`^serviceAccount:firebase-adminsdk-[a-z0-9]{4,6}@` + regexp.QuoteMeta(fp) + `\.iam\.gserviceaccount\.com$`)
}

type signerBinding struct {
	role    string
	members []string
	cond    *SignerCondition
}

// TokenSigners reads the Firebase project fp's IAM policy and the policy of
// each of its service accounts, and returns every principal that holds a
// role that can sign as an account or grant itself that. signer is the token
// signer account's email. number is the project's number (0 when it could not
// be read: no Google service agent is then recognised). managed is the
// installation's own managed deployment, whose designed grants are recognised
// rather than warned about. A project policy or account list that cannot be
// read is an error; a single account's policy or a single role that cannot be
// read is a SignerUnread finding.
func TokenSigners(ctx context.Context, c *crm.Service, i *iam.Service, fp, signer string, number uint64, managed Managed) ([]SignerFinding, error) {
	pol, err := c.Projects.GetIamPolicy(fp, &crm.GetIamPolicyRequest{Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3}}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("reading the IAM policy of project %s: %w", fp, err)
	}
	var accounts []string
	err = i.Projects.ServiceAccounts.List("projects/"+fp).PageSize(100).Pages(ctx, func(r *iam.ListServiceAccountsResponse) error {
		for _, a := range r.Accounts {
			accounts = append(accounts, a.Email)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing the service accounts of project %s: %w", fp, err)
	}
	slices.Sort(accounts)

	e := &signerEval{ctx: ctx, i: i, fp: fp, signer: strings.ToLower(signer), number: number, adminSDK: adminSDKRE(fp), roles: map[string]*roleInfo{}, managed: managed}
	var proj []signerBinding
	for _, b := range pol.Bindings {
		sb := signerBinding{role: b.Role, members: b.Members}
		if b.Condition != nil {
			sb.cond = &SignerCondition{Title: b.Condition.Title, Expression: b.Condition.Expression}
		}
		proj = append(proj, sb)
	}
	out := e.eval("", proj)
	for _, a := range accounts {
		p, err := i.Projects.ServiceAccounts.GetIamPolicy("projects/" + fp + "/serviceAccounts/" + a).OptionsRequestedPolicyVersion(3).Context(ctx).Do()
		if err != nil {
			out = append(out, SignerFinding{Kind: SignerUnread, Account: a, Err: firstLineOf(err.Error())})
			continue
		}
		var bs []signerBinding
		for _, b := range p.Bindings {
			sb := signerBinding{role: b.Role, members: b.Members}
			if b.Condition != nil {
				sb.cond = &SignerCondition{Title: b.Condition.Title, Expression: b.Condition.Expression}
			}
			bs = append(bs, sb)
		}
		out = append(out, e.eval(a, bs)...)
	}
	slices.SortFunc(out, func(a, b SignerFinding) int {
		if a.Expected != b.Expected {
			if !a.Expected {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Account+"\x00"+a.Role+"\x00"+a.Member, b.Account+"\x00"+b.Role+"\x00"+b.Member)
	})
	return out, nil
}

func firstLineOf(s string) string {
	l, _, _ := strings.Cut(strings.TrimSpace(s), "\n")
	return l
}

type roleInfo struct {
	kind    SignerKind // 0: neither signs nor grants
	perms   []string
	matched []string
	err     error
}

type signerEval struct {
	ctx      context.Context
	i        *iam.Service
	fp       string
	signer   string
	number   uint64
	adminSDK *regexp.Regexp
	roles    map[string]*roleInfo
	managed  Managed
}

// role is what a role can do, from its permissions as the IAM API resolves
// them: every role is read, predefined and primitive ones included, so
// nothing rests on a list of names. A role that cannot be read is an error.
func (e *signerEval) role(name string) *roleInfo {
	if r, ok := e.roles[name]; ok {
		return r
	}
	r := &roleInfo{}
	e.roles[name] = r
	var role *iam.Role
	var err error
	switch {
	case strings.HasPrefix(name, "projects/") && strings.Contains(name, "/roles/"):
		role, err = e.i.Projects.Roles.Get(name).Context(e.ctx).Do()
	case strings.HasPrefix(name, "organizations/") && strings.Contains(name, "/roles/"):
		role, err = e.i.Organizations.Roles.Get(name).Context(e.ctx).Do()
	case strings.HasPrefix(name, "roles/"):
		role, err = e.i.Roles.Get(name).Context(e.ctx).Do()
	default:
		err = fmt.Errorf("%q is not a role name", name)
	}
	if err != nil {
		r.err = err
		return r
	}
	r.perms = role.IncludedPermissions
	for _, p := range r.perms {
		if slices.Contains(signPermissions, p) {
			r.kind = SignerSigns
			r.matched = append(r.matched, p)
		}
	}
	if r.kind == 0 {
		for _, p := range r.perms {
			if slices.Contains(grantPermissions, p) {
				r.kind = SignerGrants
				r.matched = append(r.matched, p)
			}
		}
	}
	return r
}

// minterMember: the row the design moves is one the roster's own member types
// hold — people, service accounts and groups — never allUsers,
// allAuthenticatedUsers or a whole domain.
func minterMember(m string) bool {
	return strings.HasPrefix(m, "user:") || strings.HasPrefix(m, "serviceAccount:") || strings.HasPrefix(m, "group:")
}

// issuerMember is whether member is the credentials service's own account,
// which alone keeps the minter role on the signer (D3121, LM13). With no issuer
// configured nothing is the issuer, so every minter row on the signer is a
// finding.
func (e *signerEval) issuerMember(m string) bool {
	return e.managed.Issuer != "" && strings.EqualFold(m, "serviceAccount:"+e.managed.Issuer)
}

// eval is the findings of one policy's bindings; account is "" for the
// project's own.
func (e *signerEval) eval(account string, bs []signerBinding) []SignerFinding {
	var out []SignerFinding
	for _, b := range bs {
		r := e.role(b.role)
		for _, m := range b.members {
			if strings.HasPrefix(m, "deleted:") {
				continue // a principal that no longer exists
			}
			f := SignerFinding{Kind: r.kind, Member: m, Role: b.role, Account: account, Condition: b.cond, Perms: r.matched}
			switch {
			case r.err != nil:
				f.Kind, f.Err = SignerUnread, firstLineOf(r.err.Error())
			case r.kind == 0:
				continue
			}
			switch {
			case f.Kind == SignerSigns && e.adminSDK.MatchString(m):
				f.Expected, f.Why = true, "the Firebase Admin SDK account"
			case f.Kind == SignerSigns && minterMember(m) && account != "" && strings.EqualFold(account, e.signer) &&
				b.role == "projects/"+e.fp+"/roles/"+MinterRoleID && slices.Equal(r.perms, []string{"iam.serviceAccounts.signJwt"}):
				// The row the design moved: the credentials service alone holds
				// it (D3121, LM13). Everyone else holding it is the old path,
				// which a launch no longer needs and whose fix is the update
				// that takes it away (D3127).
				if e.issuerMember(m) {
					f.Expected, f.Why = true, "the designed signer: the credentials service mints every run's identity as this account"
				} else {
					f.OldMinter = true
				}
			}
			if !f.Expected {
				if why := e.impersonationGrant(f); why != "" {
					f.Expected, f.Why = true, why
				}
			}
			if !f.Expected && f.Kind != SignerUnread {
				if why := e.managedGrant(f); why != "" {
					f.Class, f.Why = SignerManaged, why
				} else if account == "" {
					// Only project-level bindings: a binding on one account is
					// someone's grant, whoever the member is.
					switch {
					case googleServiceAgent(m, e.number):
						f.Class = SignerGoogleAgent
					case b.role == "roles/owner" && (strings.HasPrefix(m, "user:") || strings.HasPrefix(m, "group:") || strings.HasPrefix(m, "serviceAccount:")):
						f.Class = SignerOwner
					}
				}
			}
			out = append(out, f)
		}
	}
	return out
}

// impersonationGrant says why a binding is the installation's own
// impersonation grant, and "" for every other one. Fugaro's own Terraform
// writes the public service's, on the shared accounts of signed-in people, and
// two besides the deployer's own, both to the operators the
// installation names (Managed.Operators, the module's var.operators) and to
// nobody else, and both of exactly one shape: the token-creator role, with no
// condition, on the account built from the project the module writes.
//
//   - the resident orchestrator's account (tf.OrchestratorAccountID,
//     orchestrator.tf): the daemon on an operator's own machine mints its ID
//     token as it, which is what the account's ladder of jobs is run from.
//   - the verifier account (tf.VerifierAccountID, iam.tf, CSR14): the owner's
//     live check and a launcher's own mint call the credentials service's
//     verify route through it, and the operators are the only members the
//     module grants that on.
//
// Both are the design, so both are information and neither carries a remove
// command. The account is named literally (fugaro-orch@<project>), which is
// what makes the recognition exact rather than a name that merely looks like
// it, and the installation's own project is the only one this check can see
// either binding in: it reads the Firebase project's accounts, so the two
// coincide exactly where the Firebase project is the installation's own.
func (e *signerEval) impersonationGrant(f SignerFinding) string {
	if f.Kind != SignerSigns || f.Role != tf.DeployerTokenCreatorRole || f.Condition != nil || e.managed.Project == "" {
		return ""
	}
	at := "@" + e.managed.Project + ".iam.gserviceaccount.com"
	if strings.EqualFold(f.Member, "serviceAccount:"+tf.MobileAccountID+at) &&
		(strings.EqualFold(f.Account, tf.PersonOperatorAccountID+at) || strings.EqualFold(f.Account, tf.PersonViewerAccountID+at)) {
		return "how the public service lends a signed-in person the shared account of their role (person_accounts.tf)"
	}
	if !e.operator(f.Member) {
		return ""
	}
	switch {
	case strings.EqualFold(f.Account, tf.OrchestratorAccountID+at):
		return "the operators' impersonation of the resident orchestrator's account: how the daemon on an operator's own machine mints its ID token (orchestrator.tf)"
	case strings.EqualFold(f.Account, tf.VerifierAccountID+at):
		return "the operators' impersonation of the verifier account: how the owner's live check calls the credentials service's verify route (iam.tf, CSR14)"
	}
	return ""
}

// managedGrant says why a binding is the managed deployment's own, designed
// grant, and "" for every other one. Each of the two is recognised by the
// exact shape Fugaro's own Terraform writes (internal/infra/tf), never by a
// name that merely looks like it, so a grant nobody's apply made stays a
// warning with the command that removes it:
//
//   - the deployer account (tf.DeployerAccount) holding one of the seven
//     conditioned custom roles under exactly that role's own condition
//     (tf.DeployerConditionExpression): the condition the module writes, whose
//     title is tf.DeployerConditionTitle and whose clauses test the managed
//     prefix tf.ManagedPrefix. Recognised byte for byte, so a binding whose
//     condition is absent, widened or narrowed is a warning like any other.
//     The condition is not what makes this grant safe, and the line the
//     caller builds from these whys says why: the deployer's other,
//     unconditioned role (tf.DeployerRole) creates an fmgd- account of the
//     project the check is reading — the Firebase project, in the one layout
//     these bindings are in — and the condition names exactly the accounts the
//     deployer creates, so the account can grant itself the token-creator role
//     on the one it made. Whether a service honours the condition at all is
//     Check 68's to measure (docs/managed-deployer-fence/spec.md); nothing
//     here claims it does.
//   - an operator the installation names (Managed.Operators) holding
//     roles/iam.serviceAccountTokenCreator on the deployer account: the managed
//     mode's one-time impersonation setup (Task 1.5 step 2 of
//     docs/managed-projects/implementation-plan.md), which is how the person at
//     the terminal assumes the deployer. The account it is on is the deployer,
//     and assuming the deployer reaches the create-and-grant path above.
//
// A Managed with no project (no local config) or no operators recognises
// nothing.
func (e *signerEval) managedGrant(f SignerFinding) string {
	if e.managed.Project == "" {
		return ""
	}
	if f.Account == "" && f.Condition != nil && strings.EqualFold(f.Member, "serviceAccount:"+tf.DeployerAccount(e.managed.Project)) {
		role, ok := strings.CutPrefix(f.Role, "projects/"+e.managed.Project+"/roles/")
		if !ok {
			return ""
		}
		expr, ok := tf.DeployerConditionExpression(e.managed.Project, role)
		if !ok || f.Condition.Title != tf.DeployerConditionTitle || f.Condition.Expression != expr {
			return ""
		}
		return "the deployer account's " + f.Role + " under " + tf.DeployerConditionTitle + " (" + tf.ManagedPrefix +
			"): the module's own binding, and a signing path here"
	}
	if strings.EqualFold(f.Account, tf.DeployerAccount(e.managed.Project)) && f.Role == tf.DeployerTokenCreatorRole && e.operator(f.Member) {
		return f.Role + " on the deployer account: the managed mode's one-time setup, how the operators the installation names assume it"
	}
	return ""
}

// operator is whether member is one of the operators the installation names.
// The comparison folds case, as the designed minter path's does: the member
// the policy returns and the config's copy are the same principal either way.
func (e *signerEval) operator(member string) bool {
	return slices.ContainsFunc(e.managed.Operators, func(o string) bool { return strings.EqualFold(o, member) })
}
