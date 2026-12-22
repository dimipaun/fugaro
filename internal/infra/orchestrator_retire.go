package infra

import (
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra/tf"
)

// OrchestratorPairingKeyAddress is the pairing-key secret's address. It carries
// prevent_destroy, so a retirement takes it out of the state before the plan
// and leaves the secret in Secret Manager.
const OrchestratorPairingKeyAddress = "module.installation.google_secret_manager_secret.pairing_key[0]"

// orchestratorRetirePrefixes are the resources orchestrator.tf counts on the
// block, plus the state_read role that only the orchestrator turns on where no
// MCP server or voice service does.
var orchestratorRetirePrefixes = []string{
	"module.installation.google_service_account.orchestrator[",
	"module.installation.google_secret_manager_secret_iam_member.orchestrator_pairing_key[",
	"module.installation.google_project_iam_member.orchestrator_launcher[",
	"module.installation.google_project_iam_member.orchestrator_state_read[",
	"module.installation.google_storage_bucket_iam_member.orchestrator_runs_launcher[",
	"module.installation.google_storage_bucket_iam_member.orchestrator_runs_reader[",
	"module.installation.google_service_account_iam_member.orchestrator_token_minter[",
	"module.installation.google_cloud_run_v2_service.orchestrator[",
	"module.installation.google_cloud_run_v2_service_iam_member.orchestrator_invoker[",
	"module.installation.google_cloud_run_v2_service_iam_member.orchestrator_credentials_invoker[",
	"module.installation.google_cloud_scheduler_job.orchestrator_tick[",
	"module.installation.google_service_account_iam_member.fugaro_orchestrator_token_creator[",
	"module.installation.google_kms_crypto_key_iam_member.orchestrator_mailbox_signer[",
	"module.installation.google_project_iam_custom_role.state_read[",
}

// OrchestratorRetireAllowDelete names the deletes in p that retiring the
// resident orchestrator from an installation its never-list covers makes. The
// caller hands it to the guard only for such an installation; a delete at any
// other address is judged as before.
func OrchestratorRetireAllowDelete(p *tf.Plan) []string {
	if p == nil {
		return nil
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		if !slices.Contains(rc.Change.Actions, "delete") {
			continue
		}
		if slices.ContainsFunc(orchestratorRetirePrefixes, func(pre string) bool {
			return strings.HasPrefix(rc.Address, pre)
		}) {
			out = append(out, rc.Address)
		}
	}
	slices.Sort(out)
	return out
}
