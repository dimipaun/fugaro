package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	iam "google.golang.org/api/iam/v1"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/shellword"
)

// signConsequence is what holding the right to sign means for the budget
// database (design m9-budget-and-dashboard.md, "Run tokens are accepted per project").
const signConsequence = "can sign sign-in tokens with any claims, i.e. act as any run against the budget database"

// doctorTokenSigners is the token-signers check: who can sign as a service
// account of the Firebase project. Firebase accepts a custom sign-in token
// signed by ANY service account of the project, so that, and not the signer
// account's minter role, is the real boundary of the budget database's
// identity. Three kinds of principal are information: the ones the design
// expects (the Firebase Admin SDK account, the credentials service's own
// account holding the minter role on the signer — the one designed signer of
// the runs' identity — and the operators' token-creator grant on the resident
// orchestrator's account and on the verifier's, impersonationGrant), Google's
// own service agents of this project (matched by exact email AND this
// project's number) and the project owners (the trust root); none is ever
// given a remove command. The managed deployment's own
// grants are a warning of their own (token-signers-managed): they are the
// module's bindings, so they carry no remove command either, but in the one
// layout this check can see them in — the Firebase project is the deployer's
// own project — the deployer is a signer, through the unconditioned create its
// other role holds and the account role's condition naming the accounts it
// creates. Every other one is a warning that fails doctor under --strict,
// the minter row held by anyone but the credentials service included: a
// launcher, an operator or the resident orchestrator still holding it is the
// old path, and its fix is the update that moves the grant, never a removal
// that would stop every launch before the service signs (D3127).
// Nothing is checked without a budget backend. Read-only.
func doctorTokenSigners(ctx context.Context, lc *localcfg.Config, c *crm.Service, i *iam.Service) []doctorCheck {
	if lc.Budget == nil || lc.Budget.FirebaseProject == "" {
		return nil
	}
	fp := lc.Budget.FirebaseProject
	signer := lc.Budget.TokenSigner
	if signer == "" {
		signer = infra.SignerAccountID + "@" + fp + ".iam.gserviceaccount.com"
	}
	pfp, psigner := pluginwire.Printable(fp), pluginwire.Printable(signer)
	// The project's number tells Google's own service agents of this project
	// from look-alikes; unread, none is recognised (they warn like any other).
	number, nerr := infra.ProjectNumber(ctx, &infra.Clients{CRM: c}, fp)
	if nerr != nil {
		number = 0
	}
	// The installation's own managed deployment, as its local config records
	// it: its GCP project (the deployer account is there) and the operators it
	// names. Both empty recognises nothing, so a grant nobody's apply made
	// still warns.
	managed := infra.Managed{Project: lc.GCPProject, Operators: lc.Terraform.Admins}
	// The credentials service's own account is the one designed signer of the
	// runs' identity (LM13's issuer row is the minter role on the signer, and
	// LM14's move takes it off every launcher): it is the account the
	// installation root creates, `fugaro-credentials` of the installation's
	// project. With no project in the local config no account is recognised, so
	// every minter row on the signer is then a finding.
	if lc.GCPProject != "" {
		managed.Issuer = infra.CredentialsAccountID + "@" + lc.GCPProject + ".iam.gserviceaccount.com"
	}
	// The role word a `fugaro user add` line needs for a roster entry: the
	// installation's two lists, the pair init_identity.go's launcherGroups
	// reads (terraform.operators is the launchers' list, terraform.admins the
	// admins', and an entry on both is named as the admin, which is the role
	// that also puts it back on the launchers' list). An entry of neither is a
	// binding no roster of this installation names.
	rosterRole := map[string]string{}
	for _, m := range lc.Terraform.Operators {
		rosterRole[m] = "operator"
	}
	for _, m := range lc.Terraform.Admins {
		rosterRole[m] = "admin"
	}
	fs, err := infra.TokenSigners(ctx, c, i, fp, signer, number, managed)
	if err != nil {
		// A warning: with nothing read, --strict must not go green.
		return []doctorCheck{{ID: "token-signers", Severity: "warning", unread: true,
			Problem: "cannot tell who can sign sign-in tokens for the budget database in project " + pfp + ": " + oneLineCLI(err.Error()),
			Fix:     "ask an owner of " + pfp + " to grant you read access to its IAM (for example roles/iam.securityReviewer), or run doctor as one"}}
	}
	var out []doctorCheck
	var expected []string
	agents := map[string][]string{} // Google service agent -> its roles
	var agentOrder []string
	owners := map[string]bool{}
	var ownerOrder []string
	managedWhy := map[string][]string{} // member -> why its grant is the design's
	var managedOrder []string
	n := 0
	for _, f := range fs {
		switch {
		case f.Expected:
			expected = append(expected, pluginwire.Printable(f.Member)+condSuffix(f.Condition))
		case f.Class == infra.SignerManaged:
			m := pluginwire.Printable(f.Member) + condSuffix(f.Condition)
			if _, ok := managedWhy[m]; !ok {
				managedOrder = append(managedOrder, m)
			}
			if why := pluginwire.Printable(f.Why); !slices.Contains(managedWhy[m], why) {
				managedWhy[m] = append(managedWhy[m], why)
			}
		case f.Class == infra.SignerGoogleAgent:
			m := pluginwire.Printable(strings.TrimPrefix(f.Member, "serviceAccount:"))
			if _, ok := agents[m]; !ok {
				agentOrder = append(agentOrder, m)
			}
			if r := pluginwire.Printable(f.Role) + condSuffix(f.Condition); !slices.Contains(agents[m], r) {
				agents[m] = append(agents[m], r)
			}
		case f.Class == infra.SignerOwner:
			m := pluginwire.Printable(f.Member)
			owners[m] = true
			// A conditional binding is named with its condition, so an owner
			// who holds the role only for a while is not shown as a plain one.
			if e := m + condSuffix(f.Condition); !slices.Contains(ownerOrder, e) {
				ownerOrder = append(ownerOrder, e)
			}
		default:
			n++
			out = append(out, signerCheck(fmt.Sprintf("token-signers-%d", n), fp, f, rosterRole[f.Member]))
		}
	}
	var info []doctorCheck
	if len(managedOrder) > 0 {
		var parts []string
		for _, m := range managedOrder {
			parts = append(parts, m+" ("+strings.Join(managedWhy[m], "; ")+")")
		}
		out = append(out, doctorCheck{ID: "token-signers-managed", Severity: "warning",
			Problem: "the managed deployment's own grants, which Fugaro's own Terraform makes on purpose, and which are a signing path here, because the Firebase project is the deployer's own project: the deployer's other, unconditioned " + tf.DeployerRole +
				" role holds iam.serviceAccounts.create, so the account creates an " + tf.ManagedPrefix + " account of this project, the conditioned role below names exactly the accounts it creates, and its iam.serviceAccounts.setIamPolicy is how it grants itself the token-creator role on the one it made — and Firebase accepts a token signed by any account of the project. The bindings: " + strings.Join(parts, ", ") +
				"; what a service makes of the module's condition is not read here and is Check 68 of docs/gcp-live-checklist.md's to measure (docs/managed-deployer-fence/spec.md)",
			Fix: "the same-project layout is what leaves this open, and the choice is the owner's: a Firebase project of the deployer's own keeps the deployer out of the budget database's accounts (docs/m9-budget-and-dashboard/spec.md §6.0), and removing either binding stops the managed replacement `fugaro update` runs"})
	}
	if len(agentOrder) > 0 {
		var parts []string
		for _, m := range agentOrder {
			parts = append(parts, m+" ("+strings.Join(agents[m], ", ")+")")
		}
		info = append(info, doctorCheck{ID: "token-signers-google-agents", Severity: "info",
			Problem: "Google-operated service agents of this project hold roles that can sign tokens or change IAM: " + strings.Join(parts, ", ") +
				"; they are Google-operated, not removable without breaking the service; the trust is the same as trusting Google; no action"})
	}
	if len(ownerOrder) > 0 {
		info = append(info, doctorCheck{ID: "token-signers-owners", Severity: "info",
			Problem: fmt.Sprintf("project owners can create service-account keys and therefore sign tokens: the trust root; %d owner(s): %s; keep this list short",
				len(owners), strings.Join(ownerOrder, ", "))})
	}
	// Always said, and always partial: nothing found is not "safe".
	msg := "checked the project and service-account IAM policies of " + pfp + "; not read: folder- and organization-inherited bindings, deny policies (docs/m9-budget-and-dashboard/spec.md)"
	if nerr == nil {
		msg += "; Google service agents of this project are read and classified"
	} else {
		msg += "; the project number could not be read (" + oneLineCLI(nerr.Error()) + "), so no Google service agent is recognised and each is listed as a warning"
	}
	if len(expected) > 0 {
		msg += fmt.Sprintf("; %d principal(s) can sign as designed (the Firebase Admin SDK account; the credentials service, the one designed signer of the runs' identity, through the minter role on the signer account; the installation's operators, who mint an ID token as the resident orchestrator's and the verifier's accounts): %s",
			len(expected), strings.Join(dedupe(expected), ", "))
	}
	// The project number unread is an unread state like any other: the line
	// then names no Google service agent, and neither "each is listed as a
	// warning" nor this summary's counts are what the project's policy says.
	summary := doctorCheck{ID: "token-signers", Severity: "info", unread: nerr != nil, Problem: msg,
		Fix: "to review the signer's policy: gcloud iam service-accounts get-iam-policy " + shellword.Quote(psigner) + " --project " + shellword.Quote(pfp)}
	return append(append([]doctorCheck{summary}, info...), out...)
}

// condSuffix names a conditional binding's condition (its title, or the
// expression when it has none) after the member or role it limits; "" for an
// unconditional one. Info lines list bindings that are not removed, so the
// condition is the only thing that tells a temporary grant from a standing one.
func condSuffix(c *infra.SignerCondition) string {
	if c == nil {
		return ""
	}
	what := c.Title
	if what == "" {
		what = c.Expression
	}
	return " (only while " + pluginwire.Printable(what) + ")"
}

func dedupe(s []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, x := range s {
		if !seen[x] {
			seen[x] = true
			out = append(out, x)
		}
	}
	return out
}

// signerCheck is the warning for one unexpected finding, with the one-line
// command that removes the binding — or, for the minter row the design moved,
// the update that moves it. rosterRole is the role word that puts a `group:`
// member back on the roster list it was on, "" when the local config carries
// it on neither. Text from the policy (members, roles) is made printable, so a
// hostile name cannot dress the line up, and has no backtick, so none of it can
// be taken for the command to run (doctorOneCommand).
func signerCheck(id, fp string, f infra.SignerFinding, rosterRole string) doctorCheck {
	member, role, account := pluginwire.PrintableUnticked(f.Member), pluginwire.PrintableUnticked(f.Role), pluginwire.PrintableUnticked(f.Account)
	pfp := pluginwire.PrintableUnticked(fp)
	where := "project " + pfp
	if f.Account != "" {
		where = "service account " + account
	}
	cond := ""
	if f.Condition != nil {
		cond = " (only while " + pluginwire.PrintableUnticked(f.Condition.Title) + ")"
	}
	perms := pluginwire.PrintableUnticked(strings.Join(f.Perms, ", "))
	cmd := "gcloud projects remove-iam-policy-binding " + shellword.Quote(pfp)
	if f.Account != "" {
		cmd = "gcloud iam service-accounts remove-iam-policy-binding " + shellword.Quote(account) + " --project " + shellword.Quote(pfp)
	}
	// Printable forms: a member with a control character in it is shown
	// escaped, never as bytes a terminal would act on.
	cmd += " --member=" + shellword.Quote(member) + " --role=" + shellword.Quote(role)
	if f.Condition != nil {
		cmd += " --condition=" + shellword.Quote("expression="+pluginwire.PrintableUnticked(f.Condition.Expression)+",title="+pluginwire.PrintableUnticked(f.Condition.Title))
	}
	c := doctorCheck{ID: id, Severity: "warning"}
	switch {
	case f.OldMinter:
		// The row the design moved: a launcher, an operator or the resident
		// orchestrator still holds the minter role on the signer. Removing it
		// by hand before the credentials service answers would stop every
		// launch, so the fix is the update that moves the grant, and the
		// removal is the fallback for a row that outlives it.
		c.Problem = fmt.Sprintf("%s holds %s on %s%s: the row the design moves to the credentials service, which alone mints a run's identity now; %s", member, role, where, cond, signConsequence)
		c.Fix = "run " + selfCommand() + " update, which moves the grant once the credentials service answers; if the row outlives it, remove it: " + cmd
		if strings.HasPrefix(f.Member, "group:") {
			// A group holds no token the issuer verifies, so its people need
			// their own entries before the row goes (D3123), and `fugaro user
			// add` writes one of the installation's two lists and refuses to
			// guess which, so the role is named — both words where the local
			// config carries the entry on neither. A row no roster list names is
			// not in the update's plan, which never destroys what it did not
			// write, so the removal stays the fallback it is for a person.
			if rosterRole == "" {
				rosterRole = "<operator|admin>"
			}
			c.Fix = fmt.Sprintf("run %s update, which removes the row if its plan holds it; if the row outlives it, remove it: %s; a group holds no token the issuer verifies, so name each person: %s user add user:<email> --role %s",
				selfCommand(), cmd, selfCommand(), rosterRole)
		}
	case f.Kind == infra.SignerSigns:
		c.Problem = fmt.Sprintf("%s holds %s on %s%s (which the IAM API resolves to include %s) and %s", member, role, where, cond, perms, signConsequence)
		c.Fix = "review before running: " + cmd
	case f.Kind == infra.SignerGrants:
		c.Problem = fmt.Sprintf("%s holds %s on %s%s (which the IAM API resolves to include %s) and can grant itself the right to sign sign-in tokens with any claims, i.e. act as any run against the budget database", member, role, where, cond, perms)
		c.Fix = "review before running: " + cmd
	default:
		if f.Member == "" {
			c.Problem = fmt.Sprintf("cannot tell who holds the right to sign on %s: its IAM policy was not read (%s)", where, pluginwire.PrintableUnticked(f.Err))
			c.Fix = "ask an owner to grant you iam.serviceAccounts.getIamPolicy on " + account + ", or review it yourself: gcloud iam service-accounts get-iam-policy " + shellword.Quote(account) + " --project " + shellword.Quote(pfp)
			return c
		}
		c.Problem = fmt.Sprintf("cannot tell what %s can do with %s on %s: the role was not read (%s); it may be able to sign sign-in tokens", member, role, where, pluginwire.PrintableUnticked(f.Err))
		c.Fix = "ask an owner to grant you iam.roles.get on the role, or read it yourself: gcloud iam roles describe " + shellword.Quote(role)
		return c
	}
	return c
}
