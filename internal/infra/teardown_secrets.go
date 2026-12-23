package infra

import (
	"context"
	"fmt"
	"slices"
	"strings"

	secretmanager "google.golang.org/api/secretmanager/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/secretname"
)

// fugaroSecret reports whether a secret's ID and marks are exactly what
// Fugaro's creating code writes for project. Anything short of that is not.
func fugaroSecret(project, id string, labels, annotations map[string]string) bool {
	if owner, ok := labels[gcp.LabelProject]; ok && owner != project {
		return false
	}
	// The intake's two families, which carry no project label: the GCP project
	// holds one installation.
	if n, err := secretname.Parse(id); err == nil {
		// Both creators always say who created it.
		if annotations[intake.AnnotationCreatedBy] == "" {
			return false
		}
		if n.Shared() {
			return labels[intake.LabelScope] == string(intake.ScopeShared)
		}
		return labels[intake.LabelScope] == string(intake.ScopeUser) && labels[intake.LabelOwnerSub] == n.ID
	}
	logical := labels[gcp.LabelSecret]
	if logical == "" {
		logical = labels[gcp.LabelRetired]
	}
	if labels[gcp.LabelManaged] != gcp.ManagedValue || logical == "" {
		return false
	}
	if labels[gcp.LabelProject] == project {
		return id == gcp.ProjectSecretID(project, logical)
	}
	// A repository's label is its slug: a slug holds nothing a label cannot.
	repo := labels[gcp.LabelRepo]
	return repo != "" && id == gcp.SecretID(repo, logical)
}

// planSecrets splits the GCP project's secrets that look like Fugaro's into
// those it deletes and those it cannot prove are this project's. held are the
// ones the Terraform states destroy. Only metadata is read, never a value.
func planSecrets(ctx context.Context, c *Clients, project, gcpProject string, held map[string]bool) (ours, other []string, err error) {
	err = c.Secrets.Projects.Secrets.List("projects/"+gcpProject).Pages(ctx, func(p *secretmanager.ListSecretsResponse) error {
		for _, s := range p.Secrets {
			id := s.Name[strings.LastIndex(s.Name, "/")+1:]
			looks := strings.HasPrefix(id, "fugaro")
			for k := range s.Labels {
				looks = looks || strings.HasPrefix(k, "fugaro")
			}
			switch {
			case held[id]:
			case fugaroSecret(project, id, s.Labels, s.Annotations):
				ours = append(ours, id)
			case looks:
				other = append(other, id)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("listing the secrets of %s: %w", gcpProject, err)
	}
	slices.Sort(ours)
	slices.Sort(other)
	return ours, other, nil
}

// deleteSecrets deletes the named secrets, each only if it is still provably
// this project's. One already gone counts as done.
func deleteSecrets(ctx context.Context, c *Clients, project, gcpProject string, ids []string) error {
	for _, id := range ids {
		name := "projects/" + gcpProject + "/secrets/" + id
		s, err := c.Secrets.Projects.Secrets.Get(name).Context(ctx).Do()
		if notFound(err) {
			continue
		}
		if err != nil {
			return fmt.Errorf("reading the secret %s: %w", id, err)
		}
		if !fugaroSecret(project, id, s.Labels, s.Annotations) {
			return userErr("the secret %s changed since it was read, so it is not deleted; run this again", id)
		}
		if _, err := c.Secrets.Projects.Secrets.Delete(name).Context(ctx).Do(); err != nil && !notFound(err) {
			return fmt.Errorf("deleting the secret %s: %w", id, err)
		}
	}
	return nil
}
