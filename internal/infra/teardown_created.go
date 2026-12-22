package infra

import (
	"context"
	"fmt"
	"io"

	inframanaged "github.com/dimipaun/fugaro/internal/infra/managed"
)

const lifecyclePendingDelete = "DELETE_REQUESTED"

// createdTeardown is what planning found about deleting the whole project.
type createdTeardown struct {
	// Created is true only on both pieces of evidence (D4842): the label,
	// which tells created from adopted, and the managed mark.
	Created bool
	Label   string
	Marked  bool
	// Pending is a project already pending deletion.
	Pending    bool
	OwnerSteps []string
}

// planCreatedTeardown reads whether gcpProject is one Fugaro created. A read
// that fails is an error, never "not created" or "created".
func planCreatedTeardown(ctx context.Context, c *Clients, project, gcpProject, firebaseProject string) (createdTeardown, error) {
	var out createdTeardown
	if firebaseProject != "" && firebaseProject != gcpProject {
		out.OwnerSteps = append(out.OwnerSteps, fmt.Sprintf("delete the Firebase project %s yourself if nothing else uses it", firebaseProject))
	}
	p, err := c.CRM.Projects.Get(gcpProject).Context(ctx).Do()
	if err != nil {
		return out, fmt.Errorf("reading project %s: %w", gcpProject, err)
	}
	out.Label = p.Labels[CreatedLabelKey]
	out.Pending = p.LifecycleState == lifecyclePendingDelete
	if out.Label != CreatedLabelValue {
		return out, nil
	}
	// The mark of a project pending deletion can no longer be read, and there
	// is nothing left to delete.
	if out.Pending {
		out.Created = true
		return out, nil
	}
	var why string
	if out.Marked, why, err = inframanaged.IsManaged(ctx, c.Storage, c.CRM, project, gcpProject); err != nil {
		return out, fmt.Errorf("reading the managed mark of %s: %w", gcpProject, err)
	}
	// "Not managed" also covers a mark that could not be read or believed, and
	// the installed path deletes permanently: only an absent marker takes it.
	if _, labelled := p.Labels[inframanaged.ProjectLabelKey]; labelled && !out.Marked {
		if _, err := c.Storage.Objects.Get("fugaro-runs-"+gcpProject, inframanaged.MarkerObject).Context(ctx).Do(); !notFound(err) {
			if short := inframanaged.ShortReason(why); short != "" {
				return out, userErr("the managed mark of %s cannot be believed, so nothing is deleted (%s)", gcpProject, short)
			}
			return out, userErr("the managed mark of %s cannot be believed, so nothing is deleted", gcpProject)
		}
	}
	out.Created = out.Marked
	return out, nil
}

// deleteCreatedProject deletes gcpProject. It reads both pieces of evidence
// again, so no stale plan deletes a whole project.
func deleteCreatedProject(ctx context.Context, c *Clients, project, gcpProject string, w io.Writer) error {
	t, err := planCreatedTeardown(ctx, c, project, gcpProject, "")
	if err != nil {
		return err
	}
	if !t.Created {
		return userErr("GCP project %s is not marked as created by Fugaro, so it is not deleted", gcpProject)
	}
	if !t.Pending {
		if _, err := c.CRM.Projects.Delete(gcpProject).Context(ctx).Do(); err != nil {
			return fmt.Errorf("deleting project %s: %w", gcpProject, err)
		}
	}
	fmt.Fprintf(w, "GCP project %s is pending deletion; restore it within 30 days with `gcloud projects undelete %s`\n", gcpProject, gcpProject)
	return nil
}
