package tf

const (
	cjProject = "proj-1234"
	cjRegion  = "us-east5"
)

func jobsGrant(member, project string) *Plan {
	return &Plan{ResourceChanges: []ResourceChange{{
		Address: `module.compute.google_project_iam_member.launcher_jobs["k"]`,
		Type:    "google_project_iam_member",
		Change: Change{Actions: []string{"create"}, After: map[string]any{
			"project": project, "member": member, "role": "projects/" + project + "/roles/" + BatchLauncherRole,
		}},
	}}}
}
