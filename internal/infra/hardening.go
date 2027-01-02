package infra

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/shellword"
)

// BucketFinding is one thing doctor reports about who can write the runs
// bucket (docs/bucket-iam/spec.md H9).
type BucketFinding struct{ Severity, Member, Role, Problem, Fix string }

// sealRelease is the release whose launchers write the sealed budget token
// under tokens/, and so need the widened launcher condition
// (gcp.LauncherBucketCondition): an installation initialised before it has
// the runs/-only one. It names the release the seal ships in.
const sealRelease = "0.9.0"

// issuesGrantRelease is the release whose launchers file issues in the shared
// issue store under issues/, and so need the condition widened again
// (gcp.LauncherBucketCondition, D1727): an installation not re-applied since
// it has the runs/ and tokens/ one. It names the release the issues grant
// ships in, which is the release the operator's `fugaro update` has to reach:
// the one being cut, never a later one, since the fix would otherwise send an
// operator whose own binary already carries the grant after a release that does
// not exist yet.
const issuesGrantRelease = "0.22.0"

// briefsGrantRelease is the release whose launchers store a work item's long
// brief under briefs/ (#7546), and so need the condition widened again.
const briefsGrantRelease = "0.54.0"

// bucketWriteRoles are the predefined Cloud Storage roles that create, change
// or delete objects: the ones Google's list gives storage.objects.create,
// .update or .delete
// (docs.cloud.google.com/storage/docs/access-control/iam-roles).
var bucketWriteRoles = []string{"roles/storage.objectAdmin", "roles/storage.objectUser", "roles/storage.objectCreator",
	"roles/storage.legacyBucketWriter", "roles/storage.legacyBucketOwner", "roles/storage.admin",
	"roles/storage.folderAdmin", "roles/storage.legacyObjectOwner", "roles/storage.annotationGeneratorService",
	"roles/storage.expressModeServiceInput", "roles/storage.expressModeServiceOutput", "roles/storage.expressModeUserAccess",
	"roles/storage.malwareScannerServiceAgent"}

// bucketNoWriteRoles are the rest of that list. A role on neither is one
// doctor cannot tell about, so a new role of Google's is never silent.
var bucketNoWriteRoles = []string{"roles/storage.objectViewer", "roles/storage.legacyObjectReader", "roles/storage.legacyBucketReader",
	"roles/storage.bucketViewer", "roles/storage.viewer", "roles/storage.editor", "roles/storage.hmacKeyAdmin",
	"roles/storage.insightsCollectorService"}

// projectWriteRoles are the roles outside Cloud Storage that create, change or
// delete objects when held on the project: Owner and Editor, and the ones
// Google's reference lists under storage.objects.create, .update or .delete,
// service agents' own roles left out
// (docs.cloud.google.com/iam/docs/roles-permissions/storage).
var projectWriteRoles = []string{"roles/owner", "roles/editor", "roles/admin", "roles/writer",
	"roles/backupdr.cloudStorageOperator", "roles/bigquerymigration.worker", "roles/cloudbuild.builds.builder",
	"roles/clouddeploy.jobRunner", "roles/cloudmigration.storageaccess", "roles/cloudtestservice.testAdmin",
	"roles/composer.environmentAndStorageObjectAdmin", "roles/composer.worker", "roles/config.agent",
	"roles/dataflow.admin", "roles/dataflow.worker", "roles/dataplex.storageDataOwner", "roles/dataplex.storageDataWriter",
	"roles/dataproc.worker", "roles/designcenter.admin", "roles/designcenter.user", "roles/firebase.admin",
	"roles/firebase.developAdmin", "roles/firebaseapphosting.computeRunner", "roles/firebaserules.system",
	"roles/iam.dataScientist", "roles/iam.databasesAdmin", "roles/iam.devOps", "roles/iam.infrastructureAdmin",
	"roles/iam.mlEngineer", "roles/run.sourceDeveloper"}

// projectPolicyRoles write no object, but set the bucket's or the project's
// policy, so their holder can grant themselves the write.
var projectPolicyRoles = []string{"roles/iam.securityAdmin", "roles/resourcemanager.projectIamAdmin",
	"roles/securedlandingzone.bqdwProjectRemediator"}

// projectActAsRoles write no object, but can act as a service account that
// does: every role Google's reference lists under
// iam.serviceAccounts.getAccessToken, .signBlob, .signJwt or .setIamPolicy or
// iam.serviceAccountKeys.create, less service agents' own roles and the ones in
// a list above (docs.cloud.google.com/iam/docs/roles-permissions/iam). The last
// two hold iam.serviceAccounts.actAs and create what runs as the account: an
// instance, a Dataproc cluster.
var projectActAsRoles = []string{"roles/iam.admin", "roles/iam.editor", "roles/iam.serviceAccountAdmin",
	"roles/iam.serviceAccountKeyAdmin", "roles/iam.serviceAccountTokenCreator", "roles/iam.workloadIdentityUser",
	"roles/assuredoss.admin", "roles/earthengine.appsPublisher", "roles/securitycenter.admin",
	"roles/backupdr.computeEngineOperator", "roles/dataproc.hubAgent"}

// projectKeyRoles write no object, but create HMAC keys, which act as the
// service account they are made for.
var projectKeyRoles = []string{"roles/storage.hmacKeyAdmin", "roles/storage.editor"}

// moduleAccountIDs are the service accounts Fugaro's own modules create. None
// starts a run but the orchestrator's and the signed-in operators', whose grants
// installationWriteGrant reads.
var moduleAccountIDs = []string{BuildIdentityAccountID, tf.CatalogCheckAccountID, CoordinatorAccountID, CredentialsAccountID,
	tf.DeployerAccountID, tf.DeviceSignerAccountID, HistoryAccountID, IntakeAccountID, tf.LicenceAccountID, MCPServerAccountID,
	tf.MobileAccountID, OrchestratorAccountID, PreloadAccountID, tf.ProfileJobAccountID, tf.BatchJobAccountID, ReaperAccountID, tf.ReportsAccountID,
	SchedulerServiceAccountID, SignerAccountID, VerifierAccountID, VoiceAccountID, tf.PersonOperatorAccountID, tf.PersonViewerAccountID, tf.WorkspaceServiceAccountID, tf.WorkspaceIAMAccountID}

// neverLaunches reports whether member can be on no list of launchers: an
// account of Fugaro's own, a job or build account of an earlier release, both of
// this installation or another, or a member of a form the config refuses
// (allUsers, say). This installation's orchestrator does start runs, and
// installationWriteGrant reads its grant first. A name that ends in a date is not
// taken for a job's, whose hash is rarely one.
func neverLaunches(member string) bool {
	account, ok := strings.CutPrefix(member, "serviceAccount:")
	if !ok {
		return !strings.HasPrefix(member, "user:") && !strings.HasPrefix(member, "group:") && !strings.HasPrefix(member, "domain:")
	}
	id, host, _ := strings.Cut(account, "@")
	if !strings.HasSuffix(host, ".iam.gserviceaccount.com") {
		return false
	}
	return retiredJobAccountRE.MatchString(member) && !datedAccountRE.MatchString(member) ||
		slices.Contains(moduleAccountIDs, id)
}

var datedAccountRE = regexp.MustCompile(`-20[0-9]{2}(?:0[1-9]|1[0-2])(?:0[1-9]|[12][0-9]|3[01])@`)

// inMembers is slices.Contains with the case folded: IAM may keep an address
// in another case than the roster's.
func inMembers(list []string, m string) bool {
	return slices.ContainsFunc(list, func(l string) bool { return strings.EqualFold(l, m) })
}

func unclearRole(r string) bool {
	return !slices.Contains(bucketWriteRoles, r) && !slices.Contains(bucketNoWriteRoles, r)
}

func customRole(r string) bool {
	return strings.HasPrefix(r, "projects/") || strings.HasPrefix(r, "organizations/")
}

// fugaroAccountRE is a job or build account's shape, pinned to project: a
// member from another project that merely looks like one (same
// "fugaro-<slug>" prefix) must never be silently exempted, since it is not
// an account this installation's own Terraform could have created.
func fugaroAccountRE(project string) *regexp.Regexp {
	return regexp.MustCompile(`^serviceAccount:fugaro-[a-z0-9-]+@` + regexp.QuoteMeta(project) + `\.iam\.gserviceaccount\.com$`)
}

// credentialsRunsConditionTitle is the title credentials.tf gives the
// credentials service's write grant.
const credentialsRunsConditionTitle = "fugaro-credentials-run-roots"

// installationWriteGrant reads bd against the conditional write grants the
// installation module gives its own service accounts on the runs bucket
// (deploy/terraform/gcp/modules/installation). ours is a conditional grant of
// such a role to such an account; exact is that its condition is the module's,
// byte for byte.
func installationWriteGrant(bd *storage.PolicyBindings, member, bucket, project string) (ours, exact bool) {
	// The builders panic on a name that is no bucket's, which the local config
	// does not check.
	if bd.Condition == nil || !gcp.ValidBucketName(bucket) {
		return false, false
	}
	const user = "roles/storage.objectUser"
	for _, g := range []struct{ role, account, title, expression string }{
		{"roles/storage.objectAdmin", CredentialsAccountID, credentialsRunsConditionTitle, tf.CredentialsRunsCondition(bucket)},
		{"roles/storage.objectCreator", BuildIdentityAccountID, gcp.MirrorConditionTitle(BuildIdentityAccountID), gcp.MirrorCondition(bucket)},
		{user, BuildIdentityAccountID, buildIdentityRecordsConditionTitle, gcp.CatalogRecordsCondition(bucket)},
		{user, tf.CatalogCheckAccountID, gcp.CatalogRepositoryRecordsConditionTitlePrefix + tf.CatalogCheckAccountID, tf.CatalogCheckRecordsCondition(bucket)},
		{user, tf.ReportsAccountID, gcp.ReportsWriteConditionTitle(tf.ReportsAccountID), gcp.ReportsWriteCondition(bucket)},
		{user, tf.LicenceAccountID, gcp.LicenceWriteConditionTitle(tf.LicenceAccountID), gcp.LicenceWriteCondition(bucket)},
		{user, OrchestratorAccountID, gcp.LauncherBucketConditionTitle, gcp.LauncherBucketCondition(bucket)},
		{user, tf.PersonOperatorAccountID, gcp.LauncherBucketConditionTitle, gcp.LauncherBucketCondition(bucket)},
	} {
		if bd.Role == g.role && member == "serviceAccount:"+serviceAccountEmail(g.account, project) {
			return true, bd.Condition.Title == g.title && bd.Condition.Expression == g.expression && bd.Condition.Description == ""
		}
	}
	return false, false
}

// retiredJobAccountRE is a job, project job or build account's ID. The profile
// job's account is none of them: no release granted it the bucket.
var retiredJobAccountRE = regexp.MustCompile(`^serviceAccount:fugaro-[a-z0-9-]+-[0-9a-f]{8}@`)

// retiredJobClauseRE is one clause of the conditions earlier releases gave
// those accounts: runs/, cache/ or locks/, whole or one repository's, and one
// repository's builds/. The whole of builds/ was never granted: a writer there
// chooses what every image is built from.
var retiredJobClauseRE = regexp.MustCompile(`^resource\.name\.startsWith\("projects/_/buckets/([^/"]+)/objects/(?:(?:runs|cache|locks)/(?:[a-z0-9][a-z0-9-]*-[0-9a-f]{16}/)?|builds/[a-z0-9][a-z0-9-]*-[0-9a-f]{16}/(?:catalog/)?)"\)$`)

// retiredJobGrant reports whether bd is a job or build account's own objectUser
// grant. No module writes one any more, so an installation keeps the form of
// the release that last did, and it is read by its shape.
func retiredJobGrant(bd *storage.PolicyBindings, member, bucket string) bool {
	if bd.Condition == nil || bd.Role != "roles/storage.objectUser" || !retiredJobAccountRE.MatchString(member) {
		return false
	}
	for _, clause := range strings.Split(bd.Condition.Expression, " || ") {
		if m := retiredJobClauseRE.FindStringSubmatch(clause); m == nil || m[1] != bucket {
			return false
		}
	}
	return true
}

// removeBindingCommand is the gcloud command that removes member from bd and
// from no other binding of its role: gcloud matches a condition on its
// expression, title and description, and None is no condition. "" when the
// policy's own text would not survive being pasted.
func removeBindingCommand(bucket, member string, bd *storage.PolicyBindings) string {
	// doctor finds a fix's command in its text, so a member that could read
	// as one of its own gets no command to paste.
	if strings.ContainsFunc(member, unicode.IsSpace) {
		return ""
	}
	condition := "None"
	if c := bd.Condition; c != nil {
		parts := []string{"expression=" + c.Expression, "title=" + c.Title}
		if c.Description != "" {
			parts = append(parts, "description="+c.Description)
		}
		// gcloud splits the flag at commas, which an expression can hold;
		// "^sep^" names another separator (gcloud topic escaping). gcloud adds
		// one at the end before it splits, so a last field that ends in part of
		// one would lose it, and could then name another binding.
		sep := ""
		for _, s := range []string{"::", "@@", "%%"} {
			if slices.Equal(strings.Split(strings.Join(parts, s)+s, s), append(slices.Clone(parts), "")) {
				sep = s
				break
			}
		}
		if sep == "" || c.Expression == "" || c.Title == "" {
			return ""
		}
		condition = "^" + sep + "^" + strings.Join(parts, sep)
	}
	cmd := "gcloud storage buckets remove-iam-policy-binding gs://" + bucket + " --member=" + shellword.Quote(member) +
		" --role=" + shellword.Quote(bd.Role) + " --condition=" + shellword.Quote(condition)
	if pluginwire.PrintableN(cmd, len(cmd)) != cmd || strings.ContainsAny(cmd, "`\t") || len(cmd) > removeCommandMax {
		return ""
	}
	return cmd
}

// removeCommandMax keeps a command, and the words before it, inside what
// doctor prints of a finding.
const removeCommandMax = 1500

// launcherForm is the title of the launchers' condition bd carries, byte for
// byte: this Fugaro's or one of its earlier forms; "" for any other grant.
func launcherForm(bd *storage.PolicyBindings, bucket string) string {
	c := bd.Condition
	if c == nil || bd.Role != "roles/storage.objectUser" || c.Description != "" || !gcp.ValidBucketName(bucket) {
		return ""
	}
	var expression string
	switch c.Title {
	case gcp.LauncherBucketConditionTitle:
		expression = gcp.LauncherBucketCondition(bucket)
	case gcp.IssuesLauncherBucketConditionTitle:
		expression = gcp.IssuesLauncherBucketCondition(bucket)
	case gcp.LegacyLauncherBucketConditionTitle:
		expression = gcp.LegacyLauncherBucketCondition(bucket)
	case gcp.RunsOnlyLauncherBucketConditionTitle:
		expression = gcp.RunsOnlyLauncherBucketCondition(bucket)
	default:
		return ""
	}
	if c.Expression != expression {
		return ""
	}
	return c.Title
}

// RunsBucketFindings reads the runs bucket's policy against the 0.7.0 end
// state. With launchers and operators unknown (both empty), an unconditioned
// writer is info, never a warning. project pins which service accounts this
// installation's own Terraform could have created: a same-shaped account
// from another project is a stranger, not a job or build account.
// firebaseProject is the budget's, "" with none: no domain: member and no
// account of Fugaro's shape can be made a launcher there (CheckFirebaseMembers).
func RunsBucketFindings(p *storage.Policy, bucket, project, firebaseProject string, launchers, operators []string) []BucketFinding {
	known := len(launchers)+len(operators) > 0
	fugaroAccount := fugaroAccountRE(project)
	listed := func(m string) bool { return inMembers(launchers, m) || inMembers(operators, m) }
	launcherOnly := func(m string) bool { return inMembers(launchers, m) && !inMembers(operators, m) }
	remove := func(m string, bd *storage.PolicyBindings) string {
		if cmd := removeBindingCommand(bucket, m, bd); cmd != "" {
			return cmd
		}
		return "remove the grant by hand (its text is not safe to paste)"
	}
	var out []BucketFinding
	// stray is the fix for a member under the launchers' condition that no list
	// here names. fugaro update is named for a person only: it takes a group or
	// a service account from this same config, so it would not bring one back.
	stray := func(m string, bd *storage.PolicyBindings) string {
		if neverLaunches(m) || firebaseProject != "" && CheckFirebaseMembers(project, firebaseProject, map[string][]string{"": {m}}) != nil {
			return remove(m, bd)
		}
		if strings.HasPrefix(m, "user:") {
			if removeBindingCommand(bucket, m, bd) == "" || len(m) > 320 { // named twice, a longer one is cut
				return remove(m, bd)
			}
			who, not := shellword.Quote(m), remove(m, bd)
			if firebaseProject == "" {
				// The lists are this config's, and an update before the add would
				// take the grants of a person another machine added.
				return "if they start runs, fugaro user add " + who + " --role operator (every repository), then run fugaro update; if not: " + not
			}
			// The update first: an admin raised on another machine is a stray to
			// this config, and the grant would lower them.
			return "run fugaro update first; if this stays and they start runs, fugaro user grant " + who + " --role operator --scope project (every repository), then update again; if they do not: " + not
		}
		return "if it starts runs, run fugaro setup with --operator for it and every current operator; if not: " + remove(m, bd)
	}
	reader, writer := map[string]bool{}, map[string]bool{}
	conventionNoted := false
	var retired []string
	for _, bd := range p.Bindings {
		write := !slices.Contains(bucketNoWriteRoles, bd.Role)
		role := pluginwire.PrintableUnticked(bd.Role)
		for _, m := range bd.Members {
			pm := pluginwire.PrintableUnticked(m)
			ours, exact := installationWriteGrant(bd, m, bucket, project)
			form := launcherForm(bd, bucket)
			switch {
			case bd.Role == "roles/storage.objectViewer" && bd.Condition == nil:
				reader[strings.ToLower(m)] = true
			case !write:
			case strings.HasPrefix(m, "deleted:"):
				// Info, not silence: an account can be undeleted for 30 days.
				out = append(out, BucketFinding{Severity: "info", Member: pm, Role: bd.Role,
					Problem: pm + " is deleted and its " + role + " on gs://" + bucket + " is left behind",
					Fix:     remove(m, bd)})
			case strings.HasPrefix(m, "projectOwner:") || strings.HasPrefix(m, "projectEditor:"):
				if !conventionNoted {
					conventionNoted = true
					out = append(out, BucketFinding{Severity: "info", Member: pm, Role: bd.Role,
						Problem: "project Owners and Editors can write fugaro/ (GCS's convenience binding, and their project roles): treat them as operators"})
				}
			case ours && !exact:
				// Read before the launchers' conditions, which only the
				// orchestrator's and the signed-in operators' accounts may hold. An earlier release may have
				// written it, so the update comes before the removal.
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds " + role + " on gs://" + bucket + " under a condition (titled " + strconv.Quote(pluginwire.PrintableUnticked(bd.Condition.Title)) + ") that is not the one this Fugaro writes",
					Fix:     "an operator runs fugaro update, which replaces a grant an earlier release wrote; if this stays, somebody added it: " + remove(m, bd)})
			case form != "" && !exact && fugaroAccount.MatchString(m) && !listed(m):
				f := BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds the launchers' write on gs://" + bucket + " and is on neither list of this config",
					Fix:     stray(m, bd)}
				if !known {
					f.Severity = "info"
					f.Problem = pm + " holds the launchers' write on gs://" + bucket + ", and this config has no lists to check it against"
				}
				out = append(out, f)
			case form != "" && !exact && known && !listed(m):
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds the launchers' write on gs://" + bucket + " and is on neither list of this config",
					Fix:     stray(m, bd)})
			case form == gcp.LauncherBucketConditionTitle:
				writer[strings.ToLower(m)] = true
			case form == gcp.IssuesLauncherBucketConditionTitle:
				// The launchers' own grant before briefs/, for the reasons below.
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " cannot store a long brief in gs://" + bucket + ": this grant is an earlier release's (titled " + gcp.IssuesLauncherBucketConditionTitle + ")",
					Fix:     "an operator runs fugaro update (" + briefsGrantRelease + " or later), which replaces the grant"})
			case form == gcp.LegacyLauncherBucketConditionTitle:
				// The launchers' own grant in the form 0.9.0 wrote, on an
				// installation not re-applied since the shared issue store
				// moved to issues/. Not writer[m]: a launcher of that
				// installation cannot upload an issue, and the loop below says
				// so from the launchers list. The fix is the update that
				// replaces the binding, never a removal — the member holds the
				// runs/ and tokens/ write it is supposed to hold, and taking
				// it away would break launching (the catch-all below would print one).
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds " + role + " on gs://" + bucket + " and cannot upload an issue: the installation has not been re-applied since the shared issue store moved to issues/, so this grant (under the launchers' runs/ and tokens/ condition, titled " + gcp.LegacyLauncherBucketConditionTitle + ") is an earlier release's",
					Fix:     "an operator runs fugaro update (" + issuesGrantRelease + " or later), which replaces the grant"})
			case form == gcp.RunsOnlyLauncherBucketConditionTitle:
				// The same grant in its pre-0.9.0 form, on an installation
				// not re-initialised since the budget token moved to tokens/.
				// Not writer[m], for the reason above and this one: the run
				// this member starts cannot write its sealed token.
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds " + role + " on gs://" + bucket + " under the launchers' pre-0.9.0 runs/-only condition (titled " + gcp.RunsOnlyLauncherBucketConditionTitle + "): the installation has not been re-initialised since the budget token moved to tokens/, so its launchers cannot write the sealed budget token",
					Fix:     "an operator runs fugaro update (" + sealRelease + " or later), which replaces the grant"})
			case exact:
			case fugaroAccount.MatchString(m) && retiredJobGrant(bd, m, bucket):
				if !slices.Contains(retired, pm) {
					retired = append(retired, pm)
				}
			case bd.Condition != nil:
				fix := remove(m, bd)
				if unclearRole(bd.Role) {
					fix = "review the role, or " + fix
				}
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds " + role + " on gs://" + bucket + " under a condition that is not the launchers' runs/, tokens/, issues/ and briefs/ condition",
					Fix:     fix})
			case inMembers(operators, m) && bd.Role == "roles/storage.objectAdmin":
			case unclearRole(bd.Role):
				kind := "the role "
				if customRole(bd.Role) {
					kind = "the custom role "
				}
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " holds " + kind + role + " on gs://" + bucket + ": doctor cannot tell whether it writes fugaro/",
					Fix:     "review the role, or " + remove(m, bd)})
			case known && strings.HasPrefix(m, "serviceAccount:") && !listed(m):
				// Every role reaching this point is already a write role
				// (bucketWriteRoles, checked by `write` above): objectAdmin
				// and storage.admin are not the only ones that write every
				// object, so this is not restricted to those two (the
				// review finding this fixed: objectUser, objectCreator,
				// legacyBucketWriter and legacyBucketOwner were previously
				// left at "info" here, even with known lists).
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " is an unrecognized service account holding " + role + " on gs://" + bucket + " unconditionally: expected only for an operator, or a job/build account under its own condition",
					Fix:     remove(m, bd)})
			case !known:
				out = append(out, BucketFinding{Severity: "info", Member: pm, Role: bd.Role,
					Problem: pm + " can write anywhere in gs://" + bucket + " (" + role + "): expected only for an operator"})
			case launcherOnly(m) && bd.Role != "roles/storage.objectAdmin":
				// No release granted a launcher this, so no update replaces it.
				// It may be all they launch with, so the update comes first.
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: "launcher " + pm + " can write anywhere in gs://" + bucket + " (" + role + ")",
					Fix:     "an operator runs fugaro update, which gives a launcher the grants it needs; then: " + remove(m, bd)})
			case inMembers(operators, m):
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: "admin " + pm + " holds " + role + " on gs://" + bucket + ", which Fugaro did not grant",
					Fix:     remove(m, bd)})
			case launcherOnly(m):
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: "launcher " + pm + " can write anywhere in gs://" + bucket + " (" + role + "): the installation predates the 0.7.0 bucket hardening",
					Fix:     "an operator runs fugaro update (0.7.0 or later), which replaces the grant; if this stays, somebody added it: " + remove(m, bd)})
			default:
				out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: bd.Role,
					Problem: pm + " is neither a launcher nor an operator and can write anywhere in gs://" + bucket + " (" + role + ")",
					Fix:     remove(m, bd)})
			}
		}
	}
	if len(retired) > 0 {
		// One line, and no removal: a run in flight on an old job may still
		// write under its grant.
		more := ""
		if n := len(retired) - 1; n > 0 {
			more = " (and " + strconv.Itoa(n) + " more)"
		}
		out = append(out, BucketFinding{Severity: "info", Member: retired[0], Role: "roles/storage.objectUser",
			Problem: "an earlier release's job or build account can still write to gs://" + bucket + ": " + retired[0] + more,
			Fix:     "an operator runs fugaro update, which retires the jobs of enrolled repositories; a repository no longer enrolled keeps its grant"})
	}
	for _, m := range launchers {
		if launcherOnly(m) && (!reader[strings.ToLower(m)] || !writer[strings.ToLower(m)]) {
			out = append(out, BucketFinding{Severity: "warning", Member: pluginwire.Printable(m),
				Problem: "launcher " + pluginwire.Printable(m) + " lacks the runs bucket grants (read everything, write runs/, tokens/, issues/ and briefs/: the 0.7.0 hardening, widened to tokens/ for the budget token, issues/ for the issue store and briefs/ for long briefs)",
				Fix:     "an operator runs fugaro update (" + briefsGrantRelease + " or later)"})
		}
	}
	return out
}

// jobRunsSlugRE takes the slug out of a job account's runs/ condition.
var jobRunsSlugRE = regexp.MustCompile(`/objects/runs/([a-z0-9][a-z0-9_-]*)/"\)`)

// JobTokenGrantFindings reports each job account of this installation that
// holds its objectUser grant on its repository's runs/, cache/ and locks/
// (gcp.BucketCondition with gcp.JobBucketPrefixes, titled
// gcp.BucketConditionTitle) but not the read-only grant on that repository's
// tokens/ (gcp.TokenBucketCondition, titled gcp.TokenBucketConditionTitle,
// roles/storage.objectViewer): a repository not re-applied since the sealed
// budget token moved to tokens/ (docs/budget-token-channel/spec.md §7.2).
// Its runs cannot read their token, and GCS answers the refused read like a
// missing object, so the run alone cannot say which. Read from the bucket's
// own policy: the same read runs-bucket-iam makes, nothing more.
//
// A shared project job account is judged the same way and against its own
// pair: its objectUser grant is the widened gcp.ProjectBucketCondition, and
// the read it must hold is the whole-tokens/ gcp.ProjectTokenBucketCondition
// titled gcp.ProjectTokenBucketConditionTitle (plan task 3.2 step 2,
// budget-token-channel.md §7.2: the shared job reads every repository's
// sealed token, and the seal is what keeps that from being a token).
func JobTokenGrantFindings(p *storage.Policy, bucket, project string) []BucketFinding {
	account := fugaroAccountRE(project)
	type job struct {
		member, saID, slug string
		project            bool // a shared project job account
	}
	var jobs []job
	var odd []BucketFinding
	has := map[string]bool{}
	for _, bd := range p.Bindings {
		if bd.Condition == nil || bd.Condition.Description != "" {
			continue
		}
		for _, m := range bd.Members {
			if !account.MatchString(m) {
				continue
			}
			switch bd.Role {
			case "roles/storage.objectUser":
				if !strings.Contains(bd.Condition.Expression, "/objects/runs/") {
					continue // a build account (builds/): it reads no token
				}
				if bd.Condition.Expression == gcp.ProjectBucketCondition(bucket, gcp.JobBucketPrefixes) {
					// The shared job's widened grant (phase 3): the account
					// serves every repository of its profile, so the grant it
					// must hold is the whole-tokens/ one.
					saID, ok := strings.CutPrefix(bd.Condition.Title, gcp.BucketConditionTitlePrefix)
					if !ok || saID == "" {
						pm := pluginwire.Printable(m)
						odd = append(odd, BucketFinding{Severity: "info", Member: pm, Role: bd.Role,
							Problem: "project job account " + pm + ": tokens/ read grant not checked (its runs/ grant on gs://" + bucket + " is the widened condition, but its title is not " + gcp.BucketConditionTitlePrefix + "<account>)",
							Fix:     "an operator runs fugaro update, which writes both grants"})
						continue
					}
					jobs = append(jobs, job{member: m, saID: saID, project: true})
					continue
				}
				saID, ok := strings.CutPrefix(bd.Condition.Title, gcp.BucketConditionTitlePrefix)
				sm := jobRunsSlugRE.FindStringSubmatch(bd.Condition.Expression)
				if !ok || sm == nil || bd.Condition.Expression != gcp.BucketCondition(bucket, gcp.JobBucketPrefixes, sm[1]) {
					// Not the shape this fugaro writes, so the slug and the
					// expected tokens/ grant cannot be derived: said, never
					// passed over as fine.
					pm := pluginwire.Printable(m)
					odd = append(odd, BucketFinding{Severity: "info", Member: pm, Role: bd.Role,
						Problem: "job account " + pm + ": tokens/ read grant not checked (its runs/ grant on gs://" + bucket + " is not in the shape this fugaro writes)",
						Fix:     "an operator runs fugaro update, which writes both grants"})
					continue
				}
				jobs = append(jobs, job{member: m, saID: saID, slug: sm[1]})
			case "roles/storage.objectViewer":
				has[m+"\x00"+bd.Condition.Title+"\x00"+bd.Condition.Expression] = true
			}
		}
	}
	out := odd
	for _, j := range jobs {
		pm := pluginwire.Printable(j.member)
		if j.project {
			if has[j.member+"\x00"+gcp.ProjectTokenBucketConditionTitle(j.saID)+"\x00"+gcp.ProjectTokenBucketCondition(bucket)] {
				continue
			}
			out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: "roles/storage.objectViewer",
				Problem: "project job account " + pm + " cannot read the bucket's budget token objects (gs://" + bucket + "/tokens/): the installation has not been re-applied since the sealed budget token moved to tokens/, so every run of its job that carries a budget token stops at bootstrap, reading the token as missing",
				Fix:     "an operator runs fugaro update"})
			continue
		}
		if has[j.member+"\x00"+gcp.TokenBucketConditionTitle(j.saID)+"\x00"+gcp.TokenBucketCondition(bucket, j.slug)] {
			continue
		}
		out = append(out, BucketFinding{Severity: "warning", Member: pm, Role: "roles/storage.objectViewer",
			Problem: "job account " + pm + " cannot read its repository's budget token objects (gs://" + bucket + "/tokens/" + j.slug + "/): the repository has not been re-applied since the sealed budget token moved to tokens/, so its runs with a budget token stop at bootstrap, reading the token as missing",
			Fix:     "an operator runs fugaro update"})
	}
	return out
}

// ProjectStorageWriters lists the launchers (not operators) whose project
// roles write every bucket, which the bucket's policy cannot bind (H12).
// Groups are not expanded.
func ProjectStorageWriters(p *crm.Policy, launchers, operators []string) []BucketFinding {
	var out []BucketFinding
	for _, bd := range p.Bindings {
		does := "writes fugaro/"
		switch {
		case slices.Contains(projectWriteRoles, bd.Role) || slices.Contains(bucketWriteRoles, bd.Role):
		case slices.Contains(projectPolicyRoles, bd.Role):
			does = "can grant a write to fugaro/"
		case slices.Contains(projectKeyRoles, bd.Role):
			does = "can make a key for a service account that writes fugaro/,"
		case slices.Contains(projectActAsRoles, bd.Role):
			does = "can act as a service account that writes fugaro/,"
		case bd.Role == "roles/iam.roleAdmin":
			does = "can add a write to a custom role they hold,"
		case bd.Role == "roles/cloudmigration.inframanager":
			does = "can change the bucket's settings, such as when objects are deleted,"
		case strings.HasPrefix(bd.Role, "roles/storage.") && unclearRole(bd.Role):
			does = "may write fugaro/ (doctor does not know the role)"
		default:
			continue
		}
		on := " on the project"
		if bd.Condition != nil {
			on += " (under a condition doctor does not read)"
		}
		for _, m := range bd.Members {
			if inMembers(launchers, m) && !inMembers(operators, m) {
				pm := pluginwire.PrintableUnticked(m)
				out = append(out, BucketFinding{Severity: "warning", Member: m, Role: bd.Role,
					Problem: "launcher " + pm + " holds " + pluginwire.PrintableUnticked(bd.Role) + on + ", which " + does + " whatever the bucket's policy says",
					Fix:     "make " + pm + " an admin (fugaro update --admin, naming every admin), or remove the project role"})
			}
		}
	}
	return out
}

const bucketGrantPrefix = "module.installation.google_storage_bucket_iam_member."

// grantMember is the member of address name["<member>"], ok false for any
// other address.
func grantMember(address, name string) (string, bool) {
	rest, ok := strings.CutPrefix(address, bucketGrantPrefix+name+"[")
	if !ok || !strings.HasSuffix(rest, "]") {
		return "", false
	}
	m, err := strconv.Unquote(strings.TrimSuffix(rest, "]"))
	return m, err == nil
}

// HardeningAllowDelete is the 0.7.0 bucket hardening's allow-list for p
// (docs/bucket-iam/spec.md H7): each delete of a launcher's old objectAdmin
// grant on the runs bucket, runs["<m>"], where m is a launcher and not an
// operator and p also creates m's runs_reader and runs_launcher grants.
// A replace, another role, another resource, an operator's grant or a
// member on neither list is never allowed: the guard refuses it as before.
func HardeningAllowDelete(p *tf.Plan, launchers, operators []string) []string {
	if p == nil {
		return nil
	}
	created := map[string]bool{}
	for _, rc := range p.ResourceChanges {
		if slices.Equal(rc.Change.Actions, []string{"create"}) {
			created[rc.Address] = true
		}
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		m, ok := grantMember(rc.Address, "runs")
		if !ok || !slices.Equal(rc.Change.Actions, []string{"delete"}) {
			continue
		}
		if role, _ := rc.Change.Before["role"].(string); role != "roles/storage.objectAdmin" {
			continue
		}
		if !slices.Contains(launchers, m) || slices.Contains(operators, m) {
			continue
		}
		q := strconv.Quote(m)
		if !created[bucketGrantPrefix+"runs_reader["+q+"]"] || !created[bucketGrantPrefix+"runs_launcher["+q+"]"] {
			continue
		}
		out = append(out, rc.Address)
	}
	slices.Sort(out)
	return out
}

// PromotionAllowDelete is the allow-list of a launcher made an operator: the
// deletes of their runs_reader and runs_launcher rows, where p leaves them
// runs["<m>"], objectAdmin on the same bucket, which holds all both gave. No
// command records a promotion as a removal, so the guard would refuse them.
func PromotionAllowDelete(p *tf.Plan, operators []string) []string {
	if p == nil {
		return nil
	}
	admin := map[string]bool{}
	for _, rc := range p.ResourceChanges {
		m, ok := grantMember(rc.Address, "runs")
		// no-op: a retry after the apply that made the grant stopped part way.
		kept := slices.Equal(rc.Change.Actions, []string{"create"}) || slices.Equal(rc.Change.Actions, []string{"no-op"})
		if ok && kept && rc.Change.After["role"] == "roles/storage.objectAdmin" && slices.Contains(operators, m) {
			admin[m] = true
		}
	}
	var out []string
	for _, rc := range p.ResourceChanges {
		m, ok := grantMember(rc.Address, "runs_reader")
		if !ok {
			m, ok = grantMember(rc.Address, "runs_launcher")
		}
		if ok && admin[m] && slices.Equal(rc.Change.Actions, []string{"delete"}) {
			out = append(out, rc.Address)
		}
	}
	slices.Sort(out)
	return out
}

// LauncherGrantUpgrade is the upgrade's allow-list for p
// (docs/bucket-iam/spec.md H5): each replace of a launcher's
// runs_launcher["<m>"] grant on bucket whose before is one of the earlier
// forms of that grant (objectUser under one of
// launcherGrantOfAnEarlierRelease's conditions, no description) and
// whose after is the same member's objectUser grant on the same bucket under
// gcp.LauncherBucketCondition and its title. The widened condition is
// ForceNew, so every installation that has not been re-applied since the
// launcher condition last changed plans this replace once per launcher who is
// not an operator — from whichever form it was last applied at. Anything else
// — a pure delete, another before or after, another bucket, role or member,
// an operator, a member on no list — is never allowed: the guard refuses it
// as before.
func LauncherGrantUpgrade(p *tf.Plan, bucket string, launchers, operators []string) []string {
	if p == nil || !gcp.ValidBucketName(bucket) {
		return nil
	}
	const role = "roles/storage.objectUser"
	var out []string
	for _, rc := range p.ResourceChanges {
		m, ok := grantMember(rc.Address, "runs_launcher")
		if !ok || rc.Type != "google_storage_bucket_iam_member" {
			continue
		}
		a := rc.Change.Actions
		if !slices.Equal(a, []string{"delete", "create"}) && !slices.Equal(a, []string{"create", "delete"}) {
			continue
		}
		if !slices.Contains(launchers, m) || slices.Contains(operators, m) {
			continue
		}
		if !launcherGrantOfAnEarlierRelease(rc.Change.Before, bucket, m, role) ||
			!launcherGrantIs(rc.Change.After, bucket, m, role, gcp.LauncherBucketConditionTitle, gcp.LauncherBucketCondition(bucket)) {
			continue
		}
		out = append(out, rc.Address)
	}
	slices.Sort(out)
	return out
}

// launcherGrantOfAnEarlierRelease reports whether side is the launchers' own
// objectUser grant as some release before this one wrote it. All are
// the same grant under an older condition, and an installation sits at
// whichever of them it was last applied at, so a replace from any is the
// upgrade.
func launcherGrantOfAnEarlierRelease(side map[string]any, bucket, member, role string) bool {
	// The provider stores a refreshed grant's bucket as b/<name>; the configuration, so the after side, says <name>.
	if side["bucket"] == "b/"+bucket {
		side = maps.Clone(side)
		side["bucket"] = bucket
	}
	// It stores the member in IAM's letter case, which can differ from the configuration's.
	if m, _ := side["member"].(string); m != member && strings.EqualFold(m, member) {
		side = maps.Clone(side)
		side["member"] = member
	}
	for _, form := range []struct{ title, expr string }{
		{gcp.IssuesLauncherBucketConditionTitle, gcp.IssuesLauncherBucketCondition(bucket)},
		{gcp.LegacyLauncherBucketConditionTitle, gcp.LegacyLauncherBucketCondition(bucket)},
		{gcp.RunsOnlyLauncherBucketConditionTitle, gcp.RunsOnlyLauncherBucketCondition(bucket)},
	} {
		if launcherGrantIs(side, bucket, member, role, form.title, form.expr) {
			return true
		}
	}
	return false
}

// launcherGrantIs reports whether one side of a google_storage_bucket_iam_member
// change is exactly member's role on bucket under the one condition titled
// title with expression expr and no description.
func launcherGrantIs(side map[string]any, bucket, member, role, title, expr string) bool {
	if side == nil || side["bucket"] != bucket || side["member"] != member || side["role"] != role {
		return false
	}
	conds, _ := side["condition"].([]any)
	if len(conds) != 1 {
		return false
	}
	c, _ := conds[0].(map[string]any)
	if c == nil || c["title"] != title || c["expression"] != expr {
		return false
	}
	d, set := c["description"]
	return !set || d == nil || d == ""
}

// LauncherGrantUpgradeBanner names the launchers whose runs_launcher grant
// the plan replaces with the runs/, tokens/, issues/ and briefs/ condition, "" when
// there are none.
func LauncherGrantUpgradeBanner(allowed []string) string {
	if len(allowed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("bucket access (" + briefsGrantRelease + "): these launchers' bucket write is replaced by one on runs/, tokens/, issues/ and briefs/, so a launcher can store a long brief:\n")
	for _, a := range allowed {
		m, _ := grantMember(a, "runs_launcher")
		b.WriteString("  " + pluginwire.Printable(m) + "\n")
	}
	return b.String()
}

// HardeningBanner names the launchers whose old grant the plan deletes, ""
// when there are none.
func HardeningBanner(allowed []string) string {
	if len(allowed) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("bucket access (0.7.0): these launchers keep reading the runs bucket and writing runs/, and lose write access to fugaro/, builds/, cache/ and locks/:\n")
	for _, a := range allowed {
		m, _ := grantMember(a, "runs")
		b.WriteString("  " + pluginwire.Printable(m) + "\n")
	}
	return b.String()
}
