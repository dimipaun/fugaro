package infra

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"google.golang.org/api/googleapi"
	run "google.golang.org/api/run/v2"
)

// jobRunnerRoleSuffix ends the custom role's full name, whose project part is
// the installation's own.
const jobRunnerRoleSuffix = "/roles/fugaroJobRunner"

// RemoveOrchestratorJobGrant takes the resident orchestrator's hand-made
// fugaroJobRunner row off every profile job and nothing else: launches go
// through the credentials service now, so the row grants a reach nothing needs.
// Each set carries the etag of the read it edits, and a conflict is read again
// once. A non-empty hold keeps every row and warns with it when there is one.
// A job it cannot read or set is a warning, never a refusal, and a job
// with no such row is not written at all.
func RemoveOrchestratorJobGrant(ctx context.Context, c *Clients, gcpProject, region, hold string) (removed int, warnings []string) {
	jobs, answered, _ := LiveProfileJobs(ctx, c, gcpProject, region)
	if !answered {
		return 0, []string{"the orchestrator's job grant was not removed: the job-shape jobs could not be listed"}
	}
	member := "serviceAccount:" + OrchestratorAccountID + "@" + gcpProject + ".iam.gserviceaccount.com"
	held := 0
	for _, j := range jobs {
		name := "projects/" + gcpProject + "/locations/" + region + "/jobs/" + j.Name
		var err error
		var did bool
		for range 2 {
			if did, err = removeJobRow(ctx, c, name, member, hold == ""); !isConflict(err) {
				break
			}
		}
		switch {
		case err != nil:
			warnings = append(warnings, fmt.Sprintf("orchestrator grant not removed on %s: %s", j.Name, firstLine(err.Error())))
		case did && hold != "":
			held++
		case did:
			removed++
		}
	}
	if held > 0 {
		warnings = append(warnings, hold)
	}
	return removed, warnings
}

func removeJobRow(ctx context.Context, c *Clients, name, member string, write bool) (bool, error) {
	jobs := c.Run.Projects.Locations.Jobs
	p, err := jobs.GetIamPolicy(name).OptionsRequestedPolicyVersion(3).Context(ctx).Do()
	if err != nil {
		return false, err
	}
	out := &run.GoogleIamV1Policy{Etag: p.Etag, Version: p.Version}
	did := false
	for _, b := range p.Bindings {
		nb := *b
		if strings.HasSuffix(b.Role, jobRunnerRoleSuffix) {
			nb.Members = slices.DeleteFunc(slices.Clone(b.Members), func(m string) bool { return m == member })
			did = did || len(nb.Members) != len(b.Members)
		}
		if len(nb.Members) > 0 {
			out.Bindings = append(out.Bindings, &nb)
		}
	}
	if !did || !write {
		return did, nil
	}
	_, err = jobs.SetIamPolicy(name, &run.GoogleIamV1SetIamPolicyRequest{Policy: out}).Context(ctx).Do()
	return err == nil, err
}

func isConflict(err error) bool {
	var ge *googleapi.Error
	return errors.As(err, &ge) && (ge.Code == http.StatusConflict || ge.Code == http.StatusPreconditionFailed)
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	if len(line) > 40 {
		line = line[:40] + "..."
	}
	return line
}
