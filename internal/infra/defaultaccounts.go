package infra

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	"google.golang.org/api/googleapi"
)

// maxDefaultAccountEdits bounds the read-modify-write retries on an etag conflict.
const maxDefaultAccountEdits = 5

// RemoveDefaultAccountRoles takes roles/editor and roles/owner off the project's
// default Compute, Cloud Build and App Engine service accounts and returns what
// it removed ("<account> (<role>)"). Nothing else changes: the edit is a
// read-modify-write of those members in unconditional bindings, at policy
// version 3 on read and write, conditional on the etag the read carried, and
// retried when another admin's write moved it. It never uses an authoritative
// binding. A project whose default accounts hold no such role is untouched and
// answers nothing. Only setup calls it, on a project it created.
func RemoveDefaultAccountRoles(ctx context.Context, c *Clients, project string) (removed []string, err error) {
	for range maxDefaultAccountEdits {
		p, err := c.CRM.Projects.GetIamPolicy(project, &crm.GetIamPolicyRequest{Options: &crm.GetPolicyOptions{RequestedPolicyVersion: 3}}).Context(ctx).Do()
		if err != nil {
			return nil, fmt.Errorf("reading the IAM policy of project %s: %w", project, err)
		}
		removed = removed[:0]
		bindings := make([]*crm.Binding, 0, len(p.Bindings))
		for _, b := range p.Bindings {
			if b.Condition != nil || (b.Role != "roles/editor" && b.Role != "roles/owner") {
				bindings = append(bindings, b)
				continue
			}
			kept := make([]string, 0, len(b.Members))
			for _, m := range b.Members {
				if defaultAccountRE.MatchString(m) {
					removed = append(removed, fmt.Sprintf("%s (%s)", strings.TrimPrefix(m, "serviceAccount:"), b.Role))
					continue
				}
				kept = append(kept, m)
			}
			if len(kept) > 0 {
				b.Members = kept
				bindings = append(bindings, b)
			}
		}
		if len(removed) == 0 {
			return nil, nil
		}
		p.Bindings, p.Version = bindings, 3
		_, err = c.CRM.Projects.SetIamPolicy(project, &crm.SetIamPolicyRequest{Policy: p}).Context(ctx).Do()
		var ge *googleapi.Error
		if errors.As(err, &ge) && (ge.Code == http.StatusConflict || ge.Code == http.StatusPreconditionFailed) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("removing the default accounts' primitive roles on project %s: %w", project, err)
		}
		slices.Sort(removed)
		return slices.Compact(removed), nil
	}
	return nil, fmt.Errorf("the IAM policy of project %s kept changing while its default accounts' primitive roles were removed", project)
}
