package cli

import (
	"context"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// doctorFirebasePeople is the firebase-people check: every operator and admin of
// the project's roster holds the Firebase project's roles, without which they
// cannot read the roles, the spend or the runs. The roster is the grants node:
// this machine's own lists may be behind it. A group or a service account is in
// no grant, so it is not checked.
func doctorFirebasePeople(ctx context.Context, lc *localcfg.Config, c *crm.Service) []doctorCheck {
	if c == nil || lc.Budget == nil || lc.Budget.FirebaseProject == "" || lc.Budget.RTDBURL == "" {
		return nil
	}
	const id = "firebase-people"
	fp := lc.Budget.FirebaseProject
	people, found, err := doctorRoster(ctx, lc)
	if err != nil {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: "cannot tell who may read the budget database: the project's roster could not be read: " + oneLineCLI(err.Error()),
			Fix:     "a project owner runs fugaro doctor"}}
	}
	if !found {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: "cannot tell who may read the budget database: the project has no roster yet",
			Fix:     "a project owner runs fugaro update"}}
	}
	if len(people) == 0 {
		return nil
	}
	p, err := c.Projects.GetIamPolicy(fp, &crm.GetIamPolicyRequest{Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3}}).Context(ctx).Do()
	if err != nil {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: "cannot tell who may read the budget database of project " + pluginwire.Printable(fp) + ": " + oneLineCLI(err.Error()),
			Fix:     "a project owner runs fugaro doctor"}}
	}
	missing := infra.FirebasePeopleMissing(p, lc.GCPProject, fp, people)
	if len(missing) == 0 {
		return []doctorCheck{{ID: id, OK: true}}
	}
	return []doctorCheck{{ID: id, Severity: "warning",
		Problem: pluginwire.Printable(strings.Join(missing, ", ")) + " cannot read project " + pluginwire.Printable(fp) + "'s database: a Firebase role is missing",
		Fix:     "a project owner runs fugaro update"}}
}

// doctorRoster is the operators and admins the grants node holds at project
// scope; found is false where the project's lists were never moved into it.
func doctorRoster(ctx context.Context, lc *localcfg.Config) (people []string, found bool, err error) {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, false, err
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return nil, false, err
	}
	if !node.Found {
		// Marked, it is a roster of nobody.
		migrated, err := accesslib.Migrated(ctx, db)
		return nil, migrated, err
	}
	return append(projectMembers(node, accesslib.RoleOperator), projectMembers(node, accesslib.RoleAdmin)...), true, nil
}
