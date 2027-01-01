package cli

import (
	"context"
	"slices"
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
// this machine's own lists may be behind it. A group is in no grant, so the
// groups are those lists' own, and a finding about one says so.
func doctorFirebasePeople(ctx context.Context, lc *localcfg.Config, c *crm.Service) []doctorCheck {
	if c == nil || lc.Budget == nil || lc.Budget.FirebaseProject == "" {
		return nil
	}
	const id = "firebase-people"
	fp := lc.Budget.FirebaseProject
	if lc.Budget.RTDBURL == "" {
		if other, fix := foreignFirebaseState(ctx, lc); fix != "" {
			return []doctorCheck{{ID: id, Severity: "info", unread: true,
				Problem: "cannot tell who may read the budget database: the Firebase state is project " + pluginwire.Printable(other) + "'s",
				Fix:     fix}}
		}
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: "cannot tell who may read the budget database: budget.rtdb_url is not set in the project's config",
			Fix:     "a project owner runs fugaro update"}}
	}
	operators, admins, found, err := doctorRoster(ctx, lc)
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
	groups := slices.DeleteFunc(slices.Concat(lc.Terraform.Operators, lc.Terraform.Admins), func(m string) bool {
		return !strings.HasPrefix(m, "group:")
	})
	people := slices.Concat(operators, admins)
	if len(people)+len(groups) == 0 {
		return nil
	}
	p, err := c.Projects.GetIamPolicy(fp, &crm.GetIamPolicyRequest{Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3}}).Context(ctx).Do()
	if err != nil {
		return []doctorCheck{{ID: id, Severity: "info", unread: true,
			Problem: "cannot tell who may read the budget database of project " + pluginwire.Printable(fp) + ": " + oneLineCLI(err.Error()),
			Fix:     "a project owner runs fugaro doctor"}}
	}
	var checks []doctorCheck
	missing := infra.FirebasePeopleMissing(p, lc.GCPProject, fp, people)
	if len(missing) > 0 {
		// A person `fugaro update` never granted anything signs in through the public
		// service, which reads the database for them.
		granted := slices.Concat(lc.Terraform.Operators, lc.Terraform.Admins, admins)
		if works, err := signInWorks(ctx, lc); err == nil && works {
			missing = slices.DeleteFunc(missing, func(m string) bool {
				return !slices.ContainsFunc(granted, func(g string) bool { return strings.EqualFold(g, m) })
			})
		}
	}
	if len(missing) > 0 {
		checks = append(checks, doctorCheck{ID: id, Severity: "warning",
			Problem: pluginwire.Printable(strings.Join(missing, ", ")) + " cannot read project " + pluginwire.Printable(fp) + "'s database: a Firebase role is missing",
			Fix:     "a project owner runs fugaro update"})
	}
	if missing := infra.FirebasePeopleMissing(p, lc.GCPProject, fp, groups); len(missing) > 0 {
		checks = append(checks, doctorCheck{ID: id, Severity: "info",
			// The names come last: a screen line is cut at its end.
			Problem: "a group on this machine's list, which may be out of date, lacks a Firebase role in project " + pluginwire.Printable(fp) + ": " + pluginwire.Printable(strings.Join(missing, ", ")),
			Fix:     "a project owner runs fugaro update"})
	}
	if checks == nil {
		return []doctorCheck{{ID: id, OK: true}}
	}
	return checks
}

// doctorRoster is the operators and admins the grants node holds at project
// scope; found is false where the project's lists were never moved into it.
func doctorRoster(ctx context.Context, lc *localcfg.Config) (operators, admins []string, found bool, err error) {
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return nil, nil, false, err
	}
	node, err := accesslib.Read(ctx, db)
	if err != nil {
		return nil, nil, false, err
	}
	if !node.Found {
		// Marked, it is a roster of nobody.
		migrated, err := accesslib.Migrated(ctx, db)
		return nil, nil, migrated, err
	}
	return projectMembers(node, accesslib.RoleOperator), projectMembers(node, accesslib.RoleAdmin), true, nil
}
