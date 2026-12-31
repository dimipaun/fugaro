package cli

import (
	"context"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// doctorFirebasePeople is the firebase-people check: every launcher and
// operator of this machine's config holds the Firebase project's roles, without
// which they cannot read the roles, the spend or the runs.
func doctorFirebasePeople(ctx context.Context, lc *localcfg.Config, c *crm.Service) []doctorCheck {
	people := append(sortedMembers(lc.Terraform.Operators), lc.Terraform.Admins...)
	if c == nil || lc.Budget == nil || lc.Budget.FirebaseProject == "" || len(people) == 0 {
		return nil
	}
	const id = "firebase-people"
	fp := lc.Budget.FirebaseProject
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
