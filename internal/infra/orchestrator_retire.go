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

// The mailbox key and its ring are counted on the orchestrator or the mobile
// service. The key carries prevent_destroy, and Cloud KMS never gives either name again.
const (
	mailboxKeyAddress  = "module.installation.google_kms_crypto_key.mailbox_consumer[0]"
	mailboxRingAddress = "module.installation.google_kms_key_ring.mailbox[0]"
)

// OrchestratorRetireForget is what a retirement takes out of the state before
// its plan, given the installation's tfvars: the pairing key always, and the
// mailbox key and ring unless the mobile service still uses them.
func OrchestratorRetireForget(vars []byte) ([]string, error) {
	doc, err := varsDoc(vars)
	if err != nil {
		return nil, err
	}
	out := []string{OrchestratorPairingKeyAddress}
	mobile, _ := doc[MobileServiceKey].(bool)
	if !(mobile || slices.Contains(mobileHeld(doc), "key")) || doc["credentials_service"] == nil {
		out = append(out, mailboxKeyAddress, mailboxRingAddress)
	}
	return out, nil
}

// orchestratorRetirePrefixes are the resources orchestrator.tf counts on the
// block, plus the state_read and mailbox_signer roles and the admins' grants of
// the latter, which it alone turns on
// where no MCP server, voice or mobile service does.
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
	"module.installation.google_kms_crypto_key_iam_member.mailbox_admin_signer[",
	"module.installation.google_project_iam_custom_role.state_read[",
	"module.installation.google_project_iam_custom_role.mailbox_signer[",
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
		if !slices.Equal(rc.Change.Actions, []string{"delete"}) {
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
