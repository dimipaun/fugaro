package infra

import (
	"context"
	"fmt"
	"slices"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"
)

// FirebasePersonRoles are the project roles the Firebase root gives every
// launcher, operator and viewer (modules/firebase/iam.tf, local.readers).
var FirebasePersonRoles = []string{"roles/firebasedatabase.viewer", "roles/datastore.viewer", "roles/serviceusage.serviceUsageConsumer"}

// firebaseViewerAddress starts the state address of the one row only a reader
// has: the other two are given to the admins too.
const firebaseViewerAddress = `module.firebase.google_project_iam_member.viewer["`

// FirebasePeopleMissing are the members of people that p leaves without one of
// FirebasePersonRoles in the Firebase project fp of the installation project.
// A conditional binding is not the root's row, and a member the root refuses (a
// domain) is never missing: no apply could grant it.
func FirebasePeopleMissing(p *crm.Policy, project, fp string, people []string) []string {
	var out []string
	for _, m := range sortedUnique(people) {
		if CheckFirebaseMembers(project, fp, map[string][]string{"people": {m}}) != nil {
			continue
		}
		if slices.ContainsFunc(FirebasePersonRoles, func(role string) bool { return !holdsProjectRole(p, role, m) }) {
			out = append(out, m)
		}
	}
	return out
}

// FirebasePeopleDrift compares the roster with what the Firebase project really
// grants: missing lack a role, and stale hold the database role through a row
// of the root's state while nobody lists them. The live policy is asked because
// `fugaro user revoke` takes the roles away and leaves the state's rows, which
// must neither hide a later grant nor call for an apply on every update.
func FirebasePeopleDrift(ctx context.Context, c *Clients, project, fp string, people []string, managed map[string]bool) (missing, stale []string, err error) {
	p, err := c.CRM.Projects.GetIamPolicy(fp, &crm.GetIamPolicyRequest{Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3}}).Context(ctx).Do()
	if err != nil {
		return nil, nil, fmt.Errorf("reading the IAM policy of project %s: %w", fp, err)
	}
	for a := range managed {
		m, ok := strings.CutPrefix(a, firebaseViewerAddress)
		if !ok {
			continue
		}
		m = strings.TrimSuffix(m, `"]`)
		listed := slices.ContainsFunc(people, func(q string) bool { return strings.EqualFold(q, m) })
		if !listed && holdsProjectRole(p, FirebasePersonRoles[0], m) {
			stale = append(stale, m)
		}
	}
	slices.Sort(stale)
	return FirebasePeopleMissing(p, project, fp, people), stale, nil
}

// holdsProjectRole folds case: IAM may hand a member back in another spelling.
func holdsProjectRole(p *crm.Policy, role, member string) bool {
	return slices.ContainsFunc(p.Bindings, func(b *crm.Binding) bool {
		return b.Role == role && b.Condition == nil &&
			slices.ContainsFunc(b.Members, func(m string) bool { return strings.EqualFold(m, member) })
	})
}
