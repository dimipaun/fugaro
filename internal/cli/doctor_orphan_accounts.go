package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"google.golang.org/api/iam/v1"
	runapi "google.golang.org/api/run/v2"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// doctorOrphanAccountsID is the check that names a retired project job's
// service account whose job is gone.
const doctorOrphanAccountsID = "orphan-project-accounts"

// doctorOrphanProjectAccounts names the service accounts of retired project
// jobs that no Cloud Run job runs as any more: an account with the module's
// name and display name (the marks deleteProjectJobAccount requires) that no
// job of the region uses. Anything that cannot be read is no finding.
func doctorOrphanProjectAccounts(ctx context.Context, lc *localcfg.Config) []doctorCheck {
	if lc.Endpoints.NoAuth && (lc.Endpoints.IAM == "" || lc.Endpoints.Run == "") {
		return nil
	}
	runSvc, err := runapi.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.Run)...)
	if err != nil {
		return nil
	}
	used := map[string]bool{}
	if err := runSvc.Projects.Locations.Jobs.List(doctorJobsParent(lc)).Pages(ctx, func(p *runapi.GoogleCloudRunV2ListJobsResponse) error {
		for _, j := range p.Jobs {
			if j != nil && j.Template != nil && j.Template.Template != nil {
				used[j.Template.Template.ServiceAccount] = true
			}
		}
		return nil
	}); err != nil {
		return nil
	}
	iamSvc, err := iam.NewService(ctx, doctorAPIOpts(lc, lc.Endpoints.IAM)...)
	if err != nil {
		return nil
	}
	var orphans []string
	if err := iamSvc.Projects.ServiceAccounts.List("projects/"+lc.GCPProject).PageSize(100).Pages(ctx, func(r *iam.ListServiceAccountsResponse) error {
		for _, a := range r.Accounts {
			if strings.HasPrefix(a.Email, "fugaro-p-") && strings.HasPrefix(a.DisplayName, projectJobAccountDisplayPrefix) &&
				strings.HasSuffix(a.Email, "@"+lc.GCPProject+".iam.gserviceaccount.com") && !used[a.Email] {
				orphans = append(orphans, a.Email)
			}
		}
		return nil
	}); err != nil || len(orphans) == 0 {
		return nil
	}
	slices.Sort(orphans)
	problem := orphans[0] + " belongs to a retired project job and outlives it"
	if n := len(orphans) - 1; n > 0 {
		problem += fmt.Sprintf(" (and %d more)", n)
	}
	return []doctorCheck{{ID: doctorOrphanAccountsID, Severity: "warning", Problem: problem,
		Fix: "gcloud iam service-accounts delete " + orphans[0]}}
}
