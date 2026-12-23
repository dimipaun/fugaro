package tf

import "testing"

// A fresh project: the apply enables IAM and, in the same run, is refused a
// custom role because the enablement has not propagated.
func TestPropagationFailureAPIStillOff(t *testing.T) {
	msg := "Error creating service account: googleapi: Error 403: Identity and Access Management (IAM) API has not been used in project 123 before or it is disabled. Enable it by visiting https://console.developers.google.com/apis/api/iam.googleapis.com/overview?project=123 then retry., accessNotConfigured"
	err := applyErr(withResourcePiped("module.installation.google_service_account.deployer", msg))
	enabled := planOf(create(`module.installation.google_project_service.this["iam.googleapis.com"]`, "google_project_service",
		map[string]any{"service": "iam.googleapis.com"}))
	if !PropagationFailure(err, enabled) {
		t.Error("an API this apply enables is not retried")
	}
	if PropagationFailure(err, planOf()) {
		t.Error("an API nothing enables is retried")
	}
}
