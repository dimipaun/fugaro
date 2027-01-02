package infra

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	crm "google.golang.org/api/cloudresourcemanager/v1"
	storage "google.golang.org/api/storage/v1"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/shellword"
)

const hardeningProject = "proj-1234"

func TestRunsBucketFindings(t *testing.T) {
	const b = "fugaro-runs-proj-1234"
	const a, o = "user:a@example.com", "user:o@example.com"
	launcherCond := &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}
	hardened := []*storage.PolicyBindings{
		{Role: "roles/storage.objectAdmin", Members: []string{o}},
		{Role: "roles/storage.objectViewer", Members: []string{a, "serviceAccount:fugaro-history@proj-1234.iam.gserviceaccount.com"}},
		{Role: "roles/storage.objectUser", Members: []string{a}, Condition: launcherCond},
		{Role: "roles/storage.objectUser", Members: []string{"serviceAccount:fugaro-acme-web-1a2b3c4d@proj-1234.iam.gserviceaccount.com"},
			Condition: &storage.Expr{Title: "fugaro-x", Expression: gcp.BucketCondition(b, gcp.JobBucketPrefixes, "acme-web-0123456789abcdef")}},
		// The job's read-only grant on its own tokens/<slug>/ (the budget
		// token's move, budget-token-channel.md §7.2): a read, not a finding.
		{Role: "roles/storage.objectViewer", Members: []string{"serviceAccount:fugaro-acme-web-1a2b3c4d@proj-1234.iam.gserviceaccount.com"},
			Condition: &storage.Expr{Title: "fugaro-tokens-x", Expression: gcp.TokenBucketCondition(b, "acme-web-0123456789abcdef")}},
		{Role: "roles/storage.legacyBucketOwner", Members: []string{"projectOwner:proj-1234", "projectEditor:proj-1234"}},
	}
	sev := func(fs []BucketFinding, s string) (n int) {
		for _, f := range fs {
			if f.Severity == s {
				n++
			}
		}
		return n
	}
	t.Run("hardened", func(t *testing.T) {
		fs := RunsBucketFindings(&storage.Policy{Bindings: hardened}, b, hardeningProject, "", []string{a, o}, []string{o})
		if sev(fs, "warning") != 0 || sev(fs, "info") != 2 { // the convenience binding and the old job account
			t.Fatalf("findings %+v", fs)
		}
	})
	// An installation not re-initialised since the budget token moved to
	// tokens/: its launchers still carry the runs/-only write, so they cannot
	// write the sealed token. The install guard says so, and its fix is
	// fugaro update, which replaces the grant.
	//
	// The old condition is the SAME grant in its pre-0.9.0 form, and the one
	// fix that must never appear for it is a removal: the member holds the
	// runs/ write it is supposed to hold, and `remove-iam-policy-binding
	// --all` would leave the installation unable to launch anything. Doctor
	// printed exactly that on every not-yet-reinitialised installation —
	// the stale binding matched none of the launcher cases and fell through
	// to the catch-all for a condition that is not the launchers' own — so
	// this test asserts both halves: the init fix is there, and nothing for
	// this member tells an operator to remove the binding.
	t.Run("the launchers' pre-seal runs/-only write", func(t *testing.T) {
		old := &storage.Expr{Title: gcp.RunsOnlyLauncherBucketConditionTitle, Expression: gcp.RunsOnlyLauncherBucketCondition(b)}
		p := &storage.Policy{Bindings: slices.Clone(hardened)}
		p.Bindings[2] = &storage.PolicyBindings{Role: "roles/storage.objectUser", Members: []string{a}, Condition: old}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o})
		lacks, oldForm := false, false
		for _, f := range fs {
			if strings.Contains(f.Fix, "remove-iam-policy-binding") {
				t.Errorf("an operator is told to remove the launcher's own grant: %+v", f)
			}
			if f.Severity == "warning" && strings.Contains(f.Problem, "lacks") && strings.Contains(f.Problem, "tokens/") && strings.Contains(f.Fix, "fugaro update") {
				lacks = true
			}
			if f.Severity == "warning" && strings.Contains(f.Problem, gcp.RunsOnlyLauncherBucketConditionTitle) && strings.Contains(f.Fix, "fugaro update (0.9.0 or later)") {
				oldForm = true
			}
		}
		if !lacks {
			t.Errorf("a launcher without the tokens/ write is not reported: %+v", fs)
		}
		if !oldForm {
			t.Errorf("the pre-0.9.0 launcher condition is not reported as that grant's old form: %+v", fs)
		}
	})
	// The same binding one release later: the runs/ and tokens/ form 0.9.0
	// wrote, on an installation not re-applied since the shared issue store
	// moved to issues/ (D1727). The launcher holds the runs/ and tokens/ write
	// it is supposed to hold and cannot upload an issue; the fix is the update
	// that widens the grant, never a removal — this case used to fall through
	// to the catch-all for a condition that is not the launchers' own, which
	// prints remove-iam-policy-binding --all.
	t.Run("the launchers' runs/ and tokens/ write, before the issues grant", func(t *testing.T) {
		old := &storage.Expr{Title: gcp.LegacyLauncherBucketConditionTitle, Expression: gcp.LegacyLauncherBucketCondition(b)}
		p := &storage.Policy{Bindings: slices.Clone(hardened)}
		p.Bindings[2] = &storage.PolicyBindings{Role: "roles/storage.objectUser", Members: []string{a}, Condition: old}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o})
		issues := false
		for _, f := range fs {
			if strings.Contains(f.Fix, "remove-iam-policy-binding") {
				t.Errorf("an operator is told to remove the launcher's own grant: %+v", f)
			}
			if f.Severity == "warning" && strings.Contains(f.Problem, gcp.LegacyLauncherBucketConditionTitle) &&
				strings.Contains(f.Problem, "cannot upload an issue") && strings.Contains(f.Fix, "fugaro update (0.22.0 or later)") {
				issues = true
			}
		}
		if !issues {
			t.Errorf("the launcher condition one release behind this one is not reported: %+v", fs)
		}
	})
	t.Run("the launchers' write before the briefs grant", func(t *testing.T) {
		p := &storage.Policy{Bindings: slices.Clone(hardened)}
		p.Bindings[2] = &storage.PolicyBindings{Role: "roles/storage.objectUser", Members: []string{a},
			Condition: &storage.Expr{Title: gcp.IssuesLauncherBucketConditionTitle, Expression: gcp.IssuesLauncherBucketCondition(b)}}
		briefs := false
		for _, f := range RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o}) {
			if strings.Contains(f.Fix, "remove-iam-policy-binding") {
				t.Errorf("an operator is told to remove the launcher's own grant: %+v", f)
			}
			briefs = briefs || strings.Contains(f.Problem, "cannot store a long brief") && strings.Contains(f.Fix, "fugaro update (0.54.0 or later)")
		}
		if !briefs {
			t.Error("the grant without briefs/ is not reported")
		}
	})
	// The same binding on an installation whose launcher and operator lists
	// doctor could not read (both empty): still the launchers' own grant in
	// its old form, so still no removal command — the catch-all that would
	// print one is for conditions that are not the launchers' own.
	t.Run("the pre-seal launcher condition with unknown lists", func(t *testing.T) {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{
			{Role: "roles/storage.objectUser", Members: []string{a},
				Condition: &storage.Expr{Title: gcp.RunsOnlyLauncherBucketConditionTitle, Expression: gcp.RunsOnlyLauncherBucketCondition(b)}},
		}}
		fs := RunsBucketFindings(p, b, hardeningProject, "", nil, nil)
		if sev(fs, "info") != 0 {
			t.Errorf("the launchers' own old grant is reported as an unknown writer: %+v", fs)
		}
		for _, f := range fs {
			if strings.Contains(f.Fix, "remove-iam-policy-binding") {
				t.Errorf("unknown lists turned the launchers' old grant into a removal: %+v", f)
			}
			if f.Fix != "an operator runs fugaro update (0.9.0 or later), which replaces the grant" {
				t.Errorf("fix = %q, want the init that replaces the grant", f.Fix)
			}
		}
	})
	// A condition that is NOT the launchers' own — the same title under a
	// different role, or a different expression — keeps the removal: the
	// allowance is for this one grant's old form, not for its title.
	t.Run("the old title with another role or another expression is still a removal", func(t *testing.T) {
		for _, bd := range []*storage.PolicyBindings{
			{Role: "roles/storage.objectAdmin", Members: []string{"user:x@example.com"},
				Condition: &storage.Expr{Title: gcp.LegacyLauncherBucketConditionTitle, Expression: gcp.LegacyLauncherBucketCondition(b)}},
			{Role: "roles/storage.objectUser", Members: []string{"user:x@example.com"},
				Condition: &storage.Expr{Title: gcp.LegacyLauncherBucketConditionTitle, Expression: gcp.LegacyLauncherBucketCondition(b) + ` || true`}},
		} {
			fs := RunsBucketFindings(&storage.Policy{Bindings: []*storage.PolicyBindings{bd}}, b, hardeningProject, "", []string{o}, []string{o})
			if len(fs) != 1 || !strings.Contains(fs[0].Fix, "remove-iam-policy-binding") {
				t.Errorf("%s under %+v: the launchers' condition is not this binding's, so it is not covered: %+v", bd.Role, bd.Condition.Expression, fs)
			}
		}
	})
	t.Run("not hardened: a launcher with objectAdmin and no launcher grants", func(t *testing.T) {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectAdmin", Members: []string{a, o}}}}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o})
		if sev(fs, "warning") != 2 { // the objectAdmin and the missing grants
			t.Fatalf("findings %+v", fs)
		}
		for _, f := range fs {
			if f.Severity == "warning" && !strings.Contains(f.Fix, "fugaro update") {
				t.Errorf("a launcher's fix is not fugaro update: %+v", f)
			}
		}
	})
	t.Run("a stranger with a conditional write on fugaro/", func(t *testing.T) {
		p := &storage.Policy{Bindings: append(slices.Clone(hardened), &storage.PolicyBindings{Role: "roles/storage.objectUser", Members: []string{"user:x@example.com"},
			Condition: &storage.Expr{Title: "t", Expression: `resource.name.startsWith("projects/_/buckets/` + b + `/objects/fugaro/")`}})}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o})
		if sev(fs, "warning") != 1 {
			t.Fatalf("findings %+v", fs)
		}
		for _, f := range fs {
			if f.Severity == "warning" && !strings.Contains(f.Fix, "remove-iam-policy-binding") {
				t.Errorf("no remove command: %+v", f)
			}
		}
	})
	t.Run("a custom role is flagged as cannot tell", func(t *testing.T) {
		p := &storage.Policy{Bindings: append(slices.Clone(hardened), &storage.PolicyBindings{Role: "projects/proj-1234/roles/mine", Members: []string{"user:y@example.com"}})}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o})
		if sev(fs, "warning") != 1 {
			t.Fatalf("findings %+v", fs)
		}
	})
	t.Run("lists unknown: unconditioned writers are info", func(t *testing.T) {
		fs := RunsBucketFindings(&storage.Policy{Bindings: hardened}, b, hardeningProject, "", nil, nil)
		if sev(fs, "warning") != 0 {
			t.Fatalf("findings %+v", fs)
		}
	})
	// A launcher's objectUser grant carries the right condition title but a
	// wrong expression (not runs/ scoped, here a permissive "true"): it must
	// not be accepted as the hardened writer grant, and the launcher must
	// still be reported as lacking it (since "writer" was never set true).
	t.Run("a launcher's grant has the right title but the wrong expression", func(t *testing.T) {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{
			{Role: "roles/storage.objectViewer", Members: []string{a}},
			{Role: "roles/storage.objectUser", Members: []string{a},
				Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: "true"}},
		}}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{a, o}, []string{o})
		if sev(fs, "warning") != 2 { // the bad condition itself, and "lacks the grants"
			t.Fatalf("findings %+v", fs)
		}
		var sawBadCondition bool
		for _, f := range fs {
			if strings.Contains(f.Problem, "under a condition that is not the launchers' runs/, tokens/, issues/ and briefs/ condition") {
				sawBadCondition = true
			}
		}
		if !sawBadCondition {
			t.Errorf("the wrong-expression grant was not flagged: %+v", fs)
		}
	})
	// A service account shaped exactly like a job/build account, but minted
	// in a different GCP project, must not be silently exempted: nothing
	// this installation's own Terraform could have created can live in
	// another project.
	t.Run("a same-shaped service account from another project is a warning, not exempted", func(t *testing.T) {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{
			{Role: "roles/storage.objectUser", Members: []string{"serviceAccount:fugaro-acme-web-1a2b3c4d@other-project.iam.gserviceaccount.com"},
				Condition: &storage.Expr{Title: "fugaro-x", Expression: gcp.BucketCondition(b, gcp.JobBucketPrefixes, "acme-web-0123456789abcdef")}},
		}}
		fs := RunsBucketFindings(p, b, hardeningProject, "", []string{o}, []string{o})
		if sev(fs, "warning") != 1 {
			t.Fatalf("findings %+v", fs)
		}
		if !strings.Contains(fs[0].Problem, "condition that is not the launchers' runs/, tokens/, issues/ and briefs/ condition") {
			t.Errorf("not flagged as an unrecognized condition: %+v", fs)
		}
	})
	// An unrecognized service account holding ANY unconditioned write role is
	// a warning once the launcher/operator lists are known (there is no
	// legitimate reason for it), but still only info when they are not
	// (doctor cannot tell who is who). Every predefined write role, not just
	// objectAdmin/storage.admin: the review finding this pins.
	for _, role := range []string{
		"roles/storage.objectAdmin", "roles/storage.admin",
		"roles/storage.objectUser", "roles/storage.objectCreator",
		"roles/storage.legacyBucketWriter", "roles/storage.legacyBucketOwner",
	} {
		t.Run("an unrecognized service account with unconditioned "+role+" is a warning when lists are known", func(t *testing.T) {
			p := &storage.Policy{Bindings: []*storage.PolicyBindings{
				{Role: role, Members: []string{"serviceAccount:stranger@other-project.iam.gserviceaccount.com"}},
			}}
			known := RunsBucketFindings(p, b, hardeningProject, "", []string{o}, []string{o})
			if sev(known, "warning") != 1 || sev(known, "info") != 0 {
				t.Fatalf("known-lists findings %+v", known)
			}
			unknown := RunsBucketFindings(p, b, hardeningProject, "", nil, nil)
			if sev(unknown, "warning") != 0 || sev(unknown, "info") != 1 {
				t.Fatalf("unknown-lists findings %+v", unknown)
			}
		})
	}
}

func TestProjectStorageWriters(t *testing.T) {
	p := &crm.Policy{Bindings: []*crm.Binding{
		{Role: "roles/editor", Members: []string{"user:a@example.com", "user:o@example.com"}},
		{Role: "roles/storage.objectViewer", Members: []string{"user:b@example.com"}},
		{Role: "roles/run.viewer", Members: []string{"user:b@example.com"}},
	}}
	fs := ProjectStorageWriters(p, []string{"user:a@example.com", "user:b@example.com", "user:o@example.com"}, []string{"user:o@example.com"})
	if len(fs) != 1 || fs[0].Member != "user:a@example.com" || fs[0].Role != "roles/editor" || fs[0].Severity != "warning" {
		t.Fatalf("findings %+v", fs)
	}
	for role, says := range map[string]string{"roles/storage.folderAdmin": "which writes fugaro/", "roles/storage.brandNew": "which may write fugaro/",
		"roles/admin": "which writes fugaro/", "roles/firebase.admin": "which writes fugaro/", "roles/iam.securityAdmin": "which can grant a write",
		"roles/storage.hmacKeyAdmin": "which can make a key", "roles/storage.editor": "which can make a key"} {
		p := &crm.Policy{Bindings: []*crm.Binding{{Role: role, Members: []string{"user:B@example.com"}}}}
		if fs := ProjectStorageWriters(p, []string{"user:b@example.com"}, nil); len(fs) != 1 || !strings.Contains(fs[0].Problem, says) {
			t.Errorf("%s: want one finding that says %q: %+v", role, says, fs)
		}
	}
}

// Every role is a writer, a role that writes nothing, or one doctor says it
// cannot tell about (#6575).
func TestRunsBucketFindingsPassesNoRoleItDoesNotKnow(t *testing.T) {
	const b, l, x = "fugaro-runs-proj-1234", "user:l@example.com", "user:x@example.com"
	find := func(role, member string) []BucketFinding {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: role, Members: []string{member}}}}
		return slices.DeleteFunc(RunsBucketFindings(p, b, hardeningProject, "", []string{l}, nil),
			func(f BucketFinding) bool { return f.Role == "" }) // the launcher's missing grants
	}
	for _, role := range bucketNoWriteRoles {
		if fs := find(role, x); len(fs) != 0 {
			t.Errorf("%s writes no object and is a finding: %+v", role, fs)
		}
	}
	for role, says := range map[string]string{
		"roles/storage.folderAdmin":       "can write anywhere",
		"roles/storage.legacyObjectOwner": "can write anywhere",
		"roles/storage.brandNew":          "holds the role roles/storage.brandNew on gs://" + b + ": doctor cannot tell",
		"roles/other.admin":               "doctor cannot tell",
		"projects/proj-1234/roles/mine":   "holds the custom role projects/proj-1234/roles/mine",
	} {
		for _, m := range []string{x, l} {
			fs := find(role, m)
			if len(fs) != 1 || fs[0].Severity != "warning" || !strings.Contains(fs[0].Problem, says) || !strings.Contains(fs[0].Fix, "gcloud ") {
				t.Errorf("%s held by %s: want one warning that says %q and removes it: %+v", role, m, says, fs)
			}
		}
	}
	if fs := find("roles/storage.objectAdmin", l); len(fs) != 1 || !strings.Contains(fs[0].Fix, "fugaro update") {
		t.Errorf("a launcher's grant from before 0.7.0 is not the update's to replace: %+v", fs)
	}
	if fs := find("roles/storage.folderAdmin", "projectOwner:proj-1234"); len(fs) != 1 || fs[0].Severity != "info" {
		t.Errorf("the project's Owners are not the one info line: %+v", fs)
	}
}

// Every project-level role that reaches the bucket, and how: a literal table, so
// that one leaving its list is seen.
func TestProjectStorageWritersReadsEveryRole(t *testing.T) {
	const l, o = "user:l@example.com", "user:o@example.com"
	want := map[string]string{
		"roles/iam.roleAdmin": "can add a write to a custom role", "roles/cloudmigration.inframanager": "can change the bucket's settings",
	}
	for does, roles := range map[string]string{
		"writes fugaro/ whatever": `owner editor admin writer backupdr.cloudStorageOperator bigquerymigration.worker cloudbuild.builds.builder
			clouddeploy.jobRunner cloudmigration.storageaccess cloudtestservice.testAdmin composer.environmentAndStorageObjectAdmin composer.worker
			config.agent dataflow.admin dataflow.worker dataplex.storageDataOwner dataplex.storageDataWriter dataproc.worker designcenter.admin
			designcenter.user firebase.admin firebase.developAdmin firebaseapphosting.computeRunner firebaserules.system iam.dataScientist
			iam.databasesAdmin iam.devOps iam.infrastructureAdmin iam.mlEngineer run.sourceDeveloper`,
		"can grant a write": "iam.securityAdmin resourcemanager.projectIamAdmin securedlandingzone.bqdwProjectRemediator",
		"can make a key":    "storage.hmacKeyAdmin storage.editor",
		"can act as a service account": `iam.admin iam.editor iam.serviceAccountAdmin iam.serviceAccountKeyAdmin iam.serviceAccountTokenCreator
			iam.workloadIdentityUser assuredoss.admin earthengine.appsPublisher securitycenter.admin
			backupdr.computeEngineOperator dataproc.hubAgent`,
	} {
		for _, r := range strings.Fields(roles) {
			want["roles/"+r] = does
		}
	}
	if n := len(projectWriteRoles) + len(projectPolicyRoles) + len(projectKeyRoles) + len(projectActAsRoles) + 2; n != len(want) {
		t.Errorf("the lists hold %d roles, want %d", n, len(want))
	}
	for role, does := range want {
		p := &crm.Policy{Bindings: []*crm.Binding{{Role: role, Members: []string{l, "user:O@example.com"}}}}
		if fs := ProjectStorageWriters(p, []string{l, o}, []string{o}); len(fs) != 1 || !strings.Contains(fs[0].Problem, does) || !strings.Contains(fs[0].Fix, "naming every admin") {
			t.Errorf("%s: want one finding that says %q: %+v", role, does, fs)
		}
	}
	p := &crm.Policy{Bindings: []*crm.Binding{{Role: "roles/writer", Members: []string{l}, Condition: &crm.Expr{Title: "t", Expression: "true"}}}}
	if fs := ProjectStorageWriters(p, []string{l}, nil); len(fs) != 1 || !strings.Contains(fs[0].Problem, "under a condition doctor does not read") {
		t.Errorf("a conditional grant does not say so: %+v", fs)
	}
}

// Google's 21 Cloud Storage roles, as its list had them on 2026-12-24: which
// ones create, change or delete an object.
func TestBucketRolesAreGooglesList(t *testing.T) {
	want := map[string]bool{
		"admin": true, "annotationGeneratorService": true, "expressModeServiceInput": true, "expressModeServiceOutput": true,
		"expressModeUserAccess": true, "folderAdmin": true, "legacyBucketOwner": true, "legacyBucketWriter": true,
		"legacyObjectOwner": true, "malwareScannerServiceAgent": true, "objectAdmin": true, "objectCreator": true, "objectUser": true,
		"bucketViewer": false, "editor": false, "hmacKeyAdmin": false, "insightsCollectorService": false,
		"legacyBucketReader": false, "legacyObjectReader": false, "objectViewer": false, "viewer": false,
	}
	if n := len(bucketWriteRoles) + len(bucketNoWriteRoles); n != len(want) {
		t.Errorf("the two lists hold %d roles, want %d", n, len(want))
	}
	for name, writes := range want {
		role := "roles/storage." + name
		if slices.Contains(bucketWriteRoles, role) != writes || slices.Contains(bucketNoWriteRoles, role) == writes {
			t.Errorf("%s: want writes %v", role, writes)
		}
	}
}

// The advice fits who the member is (#6584, #6638).
func TestRunsBucketFindingsAdviceFitsTheMember(t *testing.T) {
	const b, l, a = "fugaro-runs-proj-1234", "user:l@example.com", "user:a@example.com"
	const sa = "serviceAccount:ci@proj-1234.iam.gserviceaccount.com"
	odd := &storage.Expr{Title: "t", Expression: "true"}
	for _, tc := range []struct {
		name, role, member string
		condition          *storage.Expr
		severity           string
		problem, fix       string
	}{
		{"an operator's other role", "roles/storage.admin", a, nil, "warning", "admin " + a + " holds roles/storage.admin", "gcloud "},
		{"a launcher's hand-made grant", "roles/storage.objectUser", l, nil, "warning", "launcher " + l, "an operator runs fugaro update, which gives a launcher the grants it needs; then: gcloud "},
		{"a launcher that is a service account", "roles/storage.objectAdmin", sa, nil, "warning", "launcher " + sa, "an operator runs fugaro update"},
		{"a launcher's objectAdmin", "roles/storage.objectAdmin", l, nil, "warning", "launcher " + l, "an operator runs fugaro update (0.7.0 or later), which replaces the grant; if this stays, somebody added it: gcloud "},
		{"an unknown role under a condition", "roles/other.viewer", l, odd, "warning", "under a condition", "review the role, or gcloud "},
		{"a known role under a condition", "roles/storage.objectUser", l, odd, "warning", "under a condition", "gcloud "},
		{"a deleted account", "roles/storage.objectUser", "deleted:serviceAccount:x@proj-1234.iam.gserviceaccount.com?uid=1", odd, "info", "is deleted", "gcloud "},
		{"a role with a backtick", "roles/`id`", l, odd, "warning", "under a condition", "review the role, or remove the grant by hand"},
	} {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: tc.role, Members: []string{tc.member}, Condition: tc.condition}}}
		fs := slices.DeleteFunc(RunsBucketFindings(p, b, hardeningProject, "", []string{l, sa}, []string{a}),
			func(f BucketFinding) bool { return f.Role == "" }) // the launchers' missing grants
		if len(fs) != 1 || fs[0].Severity != tc.severity || !strings.Contains(fs[0].Problem, tc.problem) || !strings.HasPrefix(fs[0].Fix, tc.fix) || strings.Contains(fs[0].Problem, "`") {
			t.Errorf("%s: want one %s that says %q and %q: %+v", tc.name, tc.severity, tc.problem, tc.fix, fs)
		}
	}
	right := &storage.Policy{Bindings: []*storage.PolicyBindings{
		{Role: "roles/storage.objectViewer", Members: []string{"user:L@Example.com"}},
		{Role: "roles/storage.objectUser", Members: []string{"user:L@Example.com"},
			Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}},
	}}
	if fs := RunsBucketFindings(right, b, hardeningProject, "", []string{l}, nil); len(fs) != 0 {
		t.Errorf("a launcher whose address IAM keeps in another case: %+v", fs)
	}
}

// A name that is no bucket's makes the condition builders panic.
func TestRunsBucketFindingsReadsABucketNameThatIsNone(t *testing.T) {
	p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectAdmin",
		Members:   []string{"serviceAccount:" + serviceAccountEmail(CredentialsAccountID, hardeningProject)},
		Condition: &storage.Expr{Title: credentialsRunsConditionTitle, Expression: "true"}}}}
	if fs := RunsBucketFindings(p, `no"bucket`, hardeningProject, "", nil, nil); len(fs) != 1 || fs[0].Severity != "warning" {
		t.Errorf("want one warning: %+v", fs)
	}
}

func grantAddr(name, member string) string {
	return `module.installation.google_storage_bucket_iam_member.` + name + `["` + member + `"]`
}

func rc(addr, role string, actions ...string) tf.ResourceChange {
	ch := tf.Change{Actions: actions}
	if slices.Contains(actions, "delete") {
		ch.Before = map[string]any{"role": role}
	}
	if slices.Contains(actions, "create") {
		ch.After = map[string]any{"role": role}
	}
	return tf.ResourceChange{Address: addr, Type: "google_storage_bucket_iam_member", Change: ch}
}

func TestHardeningAllowDelete(t *testing.T) {
	const a, b, o = "user:a@example.com", "user:b@example.com", "user:o@example.com"
	launchers, operators := []string{a, b, o}, []string{o}
	full := func(m string) []tf.ResourceChange {
		return []tf.ResourceChange{
			rc(grantAddr("runs", m), "roles/storage.objectAdmin", "delete"),
			rc(grantAddr("runs_reader", m), "roles/storage.objectViewer", "create"),
			rc(grantAddr("runs_launcher", m), "roles/storage.objectUser", "create"),
		}
	}
	for _, tc := range []struct {
		name    string
		changes []tf.ResourceChange
		want    []string
	}{
		{"two launchers migrate", append(full(a), full(b)...), []string{grantAddr("runs", a), grantAddr("runs", b)}},
		{"an operator's grant is never allowed", full(o), nil},
		{"a member on no list", full("user:gone@example.com"), nil},
		{"no reader created", []tf.ResourceChange{full(a)[0], full(a)[2]}, nil},
		{"no launcher grant created", []tf.ResourceChange{full(a)[0], full(a)[1]}, nil},
		{"reader replaced (update), not created", []tf.ResourceChange{full(a)[0], rc(grantAddr("runs_reader", a), "roles/storage.objectViewer", "update"), full(a)[2]}, nil},
		{"a replace, not a delete", []tf.ResourceChange{rc(grantAddr("runs", a), "roles/storage.objectAdmin", "delete", "create"), full(a)[1], full(a)[2]}, nil},
		{"another role", []tf.ResourceChange{rc(grantAddr("runs", a), "roles/storage.objectViewer", "delete"), full(a)[1], full(a)[2]}, nil},
		{"another resource", []tf.ResourceChange{rc(grantAddr("state", a), "roles/storage.objectAdmin", "delete"), full(a)[1], full(a)[2]}, nil},
		{"another module", []tf.ResourceChange{rc(strings.Replace(grantAddr("runs", a), "module.installation", "module.other", 1), "roles/storage.objectAdmin", "delete"), full(a)[1], full(a)[2]}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := HardeningAllowDelete(&tf.Plan{ResourceChanges: tc.changes}, launchers, operators)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A launcher made an operator loses the launchers' two rows to the whole-bucket one.
func TestPromotionAllowDelete(t *testing.T) {
	const a, o = "user:a@example.com", "user:o@example.com"
	reader := rc(grantAddr("runs_reader", o), "roles/storage.objectViewer", "delete")
	launcher := rc(grantAddr("runs_launcher", o), "roles/storage.objectUser", "delete")
	admin := func(m, role string, actions ...string) tf.ResourceChange {
		return tf.ResourceChange{Address: grantAddr("runs", m), Type: "google_storage_bucket_iam_member",
			Change: tf.Change{Actions: actions, After: map[string]any{"role": role}}}
	}
	const objectAdmin = "roles/storage.objectAdmin"
	both := []string{launcher.Address, reader.Address}
	for _, tc := range []struct {
		name    string
		changes []tf.ResourceChange
		want    []string
	}{
		{"the promotion", []tf.ResourceChange{reader, launcher, admin(o, objectAdmin, "create")}, both},
		{"a retry after the grant landed", []tf.ResourceChange{reader, launcher, admin(o, objectAdmin, "no-op")}, both},
		{"no grant in its place", []tf.ResourceChange{reader, launcher}, nil},
		{"the grant goes too", []tf.ResourceChange{reader, launcher, rc(grantAddr("runs", o), objectAdmin, "delete")}, nil},
		{"a lesser grant", []tf.ResourceChange{reader, launcher, admin(o, "roles/storage.objectViewer", "create")}, nil},
		{"another person's grant", []tf.ResourceChange{reader, launcher, admin(a, objectAdmin, "create")}, nil},
		{"not an operator", []tf.ResourceChange{rc(grantAddr("runs_reader", a), "roles/storage.objectViewer", "delete"), admin(a, objectAdmin, "create")}, nil},
		{"a replace", []tf.ResourceChange{rc(grantAddr("runs_reader", o), "roles/storage.objectViewer", "delete", "create"), admin(o, objectAdmin, "create")}, nil},
		{"another resource", []tf.ResourceChange{rc(grantAddr("state", o), objectAdmin, "delete"), admin(o, objectAdmin, "create")}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := PromotionAllowDelete(&tf.Plan{ResourceChanges: tc.changes}, []string{o}); !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestHardeningBanner(t *testing.T) {
	if HardeningBanner(nil) != "" {
		t.Fatal("a banner with nothing allowed")
	}
	got := HardeningBanner([]string{grantAddr("runs", "user:a@example.com"), grantAddr("runs", "user:\x1b[31mx@example.com")})
	for _, want := range []string{"bucket access (0.7.0)", "  user:a@example.com\n", `\u001b`} {
		if !strings.Contains(got, want) {
			t.Errorf("banner lacks %q:\n%s", want, got)
		}
	}
}

// launcherGrant is one side of a runs_launcher change: the grant as the
// plan's JSON spells it, with its condition block as a one-element list.
func launcherGrant(bucket, member, role, title, expr string, desc any) map[string]any {
	return map[string]any{"bucket": bucket, "member": member, "role": role,
		"condition": []any{map[string]any{"title": title, "expression": expr, "description": desc}}}
}

// launcherReplaceFrom is the upgrade's replace of m's runs_launcher grant from
// one earlier form of the launchers' own condition — whichever form the
// installation was last applied at — to the current one, as
// `terraform show -json` renders it.
func launcherReplaceFrom(bucket, m, beforeTitle, beforeExpr string, actions ...string) tf.ResourceChange {
	return tf.ResourceChange{Address: grantAddr("runs_launcher", m), Type: "google_storage_bucket_iam_member", Change: tf.Change{
		Actions: actions,
		Before:  launcherGrant("b/"+bucket, m, "roles/storage.objectUser", beforeTitle, beforeExpr, ""),
		After:   launcherGrant(bucket, m, "roles/storage.objectUser", gcp.LauncherBucketConditionTitle, gcp.LauncherBucketCondition(bucket), nil),
	}}
}

// launcherReplace is that replace on the installation one release behind this
// one: the runs/ and tokens/ condition 0.9.0 wrote.
func launcherReplace(bucket, m string, actions ...string) tf.ResourceChange {
	return launcherReplaceFrom(bucket, m, gcp.LegacyLauncherBucketConditionTitle, gcp.LegacyLauncherBucketCondition(bucket), actions...)
}

// The upgrade replaces every non-operator launcher's runs_launcher grant (its
// condition widened again, and a condition is ForceNew). Exactly that replace
// is admitted, for a launcher on the list, from either earlier form of the
// condition — an installation sits at whichever one it was last applied at;
// every near miss stays with the guard.
func TestLauncherGrantUpgrade(t *testing.T) {
	const bucket = "fugaro-runs-" + hardeningProject
	const a, b, o = "user:a@example.com", "user:b@example.com", "user:o@example.com"
	launchers, operators := []string{a, b, o}, []string{o}
	with := func(rc tf.ResourceChange, f func(c *tf.Change)) tf.ResourceChange {
		rc.Change.Before = maps.Clone(rc.Change.Before)
		rc.Change.After = maps.Clone(rc.Change.After)
		f(&rc.Change)
		return rc
	}
	cond := func(side map[string]any, k string, v any) {
		c := maps.Clone(side["condition"].([]any)[0].(map[string]any))
		c[k] = v
		side["condition"] = []any{c}
	}
	ok := launcherReplace(bucket, a, "delete", "create")
	for _, tc := range []struct {
		name    string
		changes []tf.ResourceChange
		want    []string
	}{
		{"two launchers upgrade", []tf.ResourceChange{ok, launcherReplace(bucket, b, "delete", "create")}, []string{grantAddr("runs_launcher", a), grantAddr("runs_launcher", b)}},
		{"create before destroy", []tf.ResourceChange{launcherReplace(bucket, a, "create", "delete")}, []string{grantAddr("runs_launcher", a)}},
		{"a pre-0.9.0 runs/-only before", []tf.ResourceChange{launcherReplaceFrom(bucket, b, gcp.RunsOnlyLauncherBucketConditionTitle, gcp.RunsOnlyLauncherBucketCondition(bucket), "delete", "create")}, []string{grantAddr("runs_launcher", b)}},
		{"a before without briefs/", []tf.ResourceChange{launcherReplaceFrom(bucket, b, gcp.IssuesLauncherBucketConditionTitle, gcp.IssuesLauncherBucketCondition(bucket), "delete", "create")}, []string{grantAddr("runs_launcher", b)}},
		{"description empty on both sides", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.After, "description", "") })}, []string{grantAddr("runs_launcher", a)}},
		{"a pure delete", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Actions = []string{"delete"}; c.After = nil })}, nil},
		{"an update", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Actions = []string{"update"} })}, nil},
		{"an operator's grant", []tf.ResourceChange{launcherReplace(bucket, o, "delete", "create")}, nil},
		{"a member on no list", []tf.ResourceChange{launcherReplace(bucket, "user:gone@example.com", "delete", "create")}, nil},
		{"a before whose bucket has no b/", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before["bucket"] = bucket })}, []string{grantAddr("runs_launcher", a)}},
		{"the before bucket is another", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before["bucket"] = "b/fugaro-runs-other-1234" })}, nil},
		{"b/ twice in the before bucket", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before["bucket"] = "b/b/" + bucket })}, nil},
		{"b/ in the after bucket", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After["bucket"] = "b/" + bucket })}, nil},
		{"another bucket", []tf.ResourceChange{launcherReplace("fugaro-runs-other-1234", a, "delete", "create")}, nil},
		{"the bucket changes", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After["bucket"] = "fugaro-runs-other-1234" })}, nil},
		{"the member changes", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After["member"] = b })}, nil},
		{"the before member in another case", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before["member"] = "user:A@Example.com" })}, []string{grantAddr("runs_launcher", a)}},
		{"the after member in another case", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After["member"] = "user:A@Example.com" })}, nil},
		{"the before member is another", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before["member"] = b })}, nil},
		{"the role changes", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After["role"] = "roles/storage.objectAdmin" })}, nil},
		{"the before role is another", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before["role"] = "roles/storage.objectAdmin" })}, nil},
		{"before is already the new condition", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.Before = maps.Clone(c.After) })}, nil},
		{"after is still the legacy condition", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After = maps.Clone(c.Before) })}, nil},
		{"before has another title", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.Before, "title", "someone-else") })}, nil},
		{"before has another expression", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.Before, "expression", "true") })}, nil},
		{"before has a description", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.Before, "description", "x") })}, nil},
		{"after has another expression", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.After, "expression", "true") })}, nil},
		{"after has another title", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.After, "title", "someone-else") })}, nil},
		{"after has a description", []tf.ResourceChange{with(ok, func(c *tf.Change) { cond(c.After, "description", "x") })}, nil},
		{"before has no condition", []tf.ResourceChange{with(ok, func(c *tf.Change) { delete(c.Before, "condition") })}, nil},
		{"after has no condition", []tf.ResourceChange{with(ok, func(c *tf.Change) { c.After["condition"] = []any{} })}, nil},
		{"two conditions", []tf.ResourceChange{with(ok, func(c *tf.Change) {
			c.After["condition"] = append(slices.Clone(c.After["condition"].([]any)), c.After["condition"].([]any)[0])
		})}, nil},
		{"another resource", []tf.ResourceChange{func() tf.ResourceChange { r := ok; r.Address = grantAddr("runs", a); return r }()}, nil},
		{"another module", []tf.ResourceChange{func() tf.ResourceChange {
			r := ok
			r.Address = strings.Replace(r.Address, "module.installation", "module.other", 1)
			return r
		}()}, nil},
		{"another type", []tf.ResourceChange{func() tf.ResourceChange { r := ok; r.Type = "google_storage_bucket_iam_binding"; return r }()}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := LauncherGrantUpgrade(&tf.Plan{ResourceChanges: tc.changes}, bucket, launchers, operators)
			if !slices.Equal(got, tc.want) {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
	if LauncherGrantUpgrade(nil, bucket, launchers, operators) != nil {
		t.Error("a nil plan admits something")
	}
	if LauncherGrantUpgrade(&tf.Plan{ResourceChanges: []tf.ResourceChange{ok}}, `bad"bucket`, launchers, operators) != nil {
		t.Error("a bucket name outside the condition's charset admits something")
	}
}

// The upgrade plan as an installation one release behind this one with two
// launchers (one an operator) gets it from this release's update, run through
// the guard itself: the launcher's replace passes once the caller has taken the
// plan's own removes out of it (D3431), and the guard still refuses it with
// that person's grant in it untouched.
func TestLauncherGrantUpgradeThroughGuard(t *testing.T) {
	const bucket = "fugaro-runs-" + hardeningProject
	const a, o = "user:alice@example.com", "user:o@example.com"
	p := &tf.Plan{ResourceChanges: []tf.ResourceChange{launcherReplace(bucket, a, "delete", "create")}}
	if err := tf.Guard(p, tf.RemovalFacts{}); err == nil {
		t.Fatal("the guard admits the replace of a person's grant with no list: this test no longer proves anything")
	}
	allowed := append(HardeningAllowDelete(p, []string{a, o}, []string{o}), LauncherGrantUpgrade(p, bucket, []string{a, o}, []string{o})...)
	if err := tf.Guard(tf.WithoutRemovals(p, allowed), tf.RemovalFacts{}); err != nil {
		t.Fatalf("the upgrade plan is refused: %v", err)
	}
	if got := LauncherGrantUpgradeBanner(allowed); !strings.Contains(got, "  "+a+"\n") || !strings.Contains(got, "tokens/") || !strings.Contains(got, "issues/") {
		t.Errorf("the banner does not name %s, tokens/ and issues/:\n%s", a, got)
	}
	// The hosted orchestrator holds the same grant, and its replace needs no list.
	hosted := launcherReplaceFrom(bucket, "serviceAccount:fugaro-orch@proj-1234.iam.gserviceaccount.com", gcp.IssuesLauncherBucketConditionTitle, gcp.IssuesLauncherBucketCondition(bucket), "delete", "create")
	hosted.Address = "module.installation.google_storage_bucket_iam_member.orchestrator_runs_launcher[0]"
	if err := tf.Guard(&tf.Plan{ResourceChanges: []tf.ResourceChange{hosted}}, tf.RemovalFacts{}); err != nil {
		t.Errorf("the hosted orchestrator's upgrade is refused: %v", err)
	}
	if LauncherGrantUpgradeBanner(nil) != "" {
		t.Error("a banner with nothing allowed")
	}
}

// TestJobTokenGrantAdviceIsProjectWide: update is one project-wide command, so
// no job-token-grant finding names a release, a checkout or a repository.
func TestJobTokenGrantAdviceIsProjectWide(t *testing.T) {
	const b = "fugaro-runs-proj-1234"
	const sa = "serviceAccount:fugaro-acme-web-1a2b3c4d@proj-1234.iam.gserviceaccount.com"
	runs := func(title, expr string) *storage.PolicyBindings {
		return &storage.PolicyBindings{Role: "roles/storage.objectUser", Members: []string{sa},
			Condition: &storage.Expr{Title: title, Expression: expr}}
	}
	cases := map[string]*storage.PolicyBindings{
		"a repository's job without its tokens grant":     runs(gcp.BucketConditionTitle("fugaro-acme-web-1a2b3c4d"), gcp.BucketCondition(b, gcp.JobBucketPrefixes, "acme-web-0123456789abcdef")),
		"a repository's job in a shape not this fugaro's": runs("x", gcp.BucketCondition(b, gcp.JobBucketPrefixes, "acme-web-0123456789abcdef")),
		"a shared job without its tokens grant":           runs(gcp.BucketConditionTitle("fugaro-acme-web-1a2b3c4d"), gcp.ProjectBucketCondition(b, gcp.JobBucketPrefixes)),
		"a shared job whose title is not this fugaro's":   runs("x", gcp.ProjectBucketCondition(b, gcp.JobBucketPrefixes)),
	}
	for name, bd := range cases {
		t.Run(name, func(t *testing.T) {
			fs := JobTokenGrantFindings(&storage.Policy{Bindings: []*storage.PolicyBindings{bd}}, b, hardeningProject)
			if len(fs) != 1 {
				t.Fatalf("findings = %+v, want one", fs)
			}
			f := fs[0].Fix
			if !strings.HasPrefix(f, "an operator runs fugaro update") || strings.Contains(f, "later") || strings.Contains(f, "checkout") ||
				strings.Contains(f, "repository") || strings.ContainsAny(f, "0123456789") {
				t.Fatalf("fix = %q, want fugaro update with no release, checkout or repository", f)
			}
		})
	}
}

// The installation module's own conditional write grants are not findings, and
// anything that differs from one is.
func TestRunsBucketFindingsAcceptsOnlyTheInstallationsOwnWriteGrants(t *testing.T) {
	const b = "fugaro-runs-proj-1234"
	const project = "@proj-1234.iam.gserviceaccount.com"
	module, err := os.ReadFile("../../deploy/terraform/gcp/modules/installation/credentials.tf")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(module), `"`+credentialsRunsConditionTitle+`"`) {
		t.Errorf("credentials.tf does not title its grant %q", credentialsRunsConditionTitle)
	}
	warnings := func(bd storage.PolicyBindings) (n int, fix string) {
		for _, f := range RunsBucketFindings(&storage.Policy{Bindings: []*storage.PolicyBindings{&bd}}, b, hardeningProject, "", nil, nil) {
			if f.Severity == "warning" {
				n++
				fix = f.Fix
			}
		}
		return n, fix
	}
	grant := func(role, account, title, expression string) storage.PolicyBindings {
		return storage.PolicyBindings{Role: role, Members: []string{"serviceAccount:" + account + project},
			Condition: &storage.Expr{Title: title, Expression: expression}}
	}
	const user = "roles/storage.objectUser"
	own := []storage.PolicyBindings{
		grant("roles/storage.objectAdmin", "fugaro-credentials", "fugaro-credentials-run-roots", tf.CredentialsRunsCondition(b)),
		grant("roles/storage.objectCreator", "fugaro-build-identity", "fugaro-mirror-fugaro-build-identity", gcp.MirrorCondition(b)),
		grant(user, "fugaro-person-operator", "fugaro-launchers-runs-tokens-issues-briefs", gcp.LauncherBucketCondition(b)),
		grant(user, "fugaro-build-identity", "fugaro-catalog-records-fugaro-build-identity", gcp.CatalogRecordsCondition(b)),
		grant(user, "fugaro-catalog-check", "fugaro-catalog-records-fugaro-catalog-check", tf.CatalogCheckRecordsCondition(b)),
		grant(user, "fugaro-reports", "fugaro-reports-write-fugaro-reports", gcp.ReportsWriteCondition(b)),
		grant(user, "fugaro-licence", "fugaro-licence-write-fugaro-licence", gcp.LicenceWriteCondition(b)),
		grant(user, "fugaro-orch", "fugaro-launchers-runs-tokens-issues-briefs", gcp.LauncherBucketCondition(b)),
	}
	for i, g := range own {
		if n, _ := warnings(g); n != 0 {
			t.Errorf("the installation's own grant is a finding: %+v", g)
		}
		other := own[(i+1)%len(own)].Condition
		for name, c := range map[string]storage.Expr{
			"another title":            {Title: g.Condition.Title + "x", Expression: g.Condition.Expression},
			"a wider condition":        {Title: g.Condition.Title, Expression: g.Condition.Expression + " || true"},
			"always true":              {Title: "t", Expression: "true"},
			"a description":            {Title: g.Condition.Title, Expression: g.Condition.Expression, Description: "x"},
			"another grant's":          *other,
			"a repository's":           {Title: "t", Expression: gcp.BucketCondition(b, gcp.JobBucketPrefixes, "acme-web-0123456789abcdef")},
			"the launchers' old write": {Title: gcp.LegacyLauncherBucketConditionTitle, Expression: gcp.LegacyLauncherBucketCondition(b)},
		} {
			odd := storage.PolicyBindings{Role: g.Role, Members: g.Members, Condition: &c}
			n, fix := warnings(odd)
			if n != 1 || !strings.HasPrefix(fix, "an operator runs fugaro update, ") || !strings.Contains(fix, "somebody added it: gcloud ") || strings.Contains(fix, "--all") {
				t.Errorf("%s on %s: %d warnings with fix %q, want one: update, then this binding alone", name, g.Members[0], n, fix)
			}
		}
		for name, member := range map[string]string{
			"another account": "serviceAccount:fugaro-acme" + project,
			"another project": strings.Replace(g.Members[0], "proj-1234", "proj-9999", 1),
		} {
			if g.Condition.Title == gcp.LauncherBucketConditionTitle {
				continue // the launchers' condition is any launcher's to hold
			}
			if n, _ := warnings(storage.PolicyBindings{Role: g.Role, Members: []string{member}, Condition: g.Condition}); n != 1 {
				t.Errorf("%s holds %s's grant: %d warnings, want 1", name, g.Members[0], n)
			}
		}
	}
	if n, _ := warnings(grant(user, "fugaro-reports", gcp.LauncherBucketConditionTitle, gcp.LauncherBucketCondition(b))); n != 1 {
		t.Error("the reports account passes with the launchers' condition")
	}
}

// No module gives a job or build account objectUser any more; an installation
// that still holds one keeps the form of the release that wrote it.
func TestRunsBucketFindingsReadsARetiredJobGrantByItsShape(t *testing.T) {
	const b, slug = "fugaro-runs-proj-1234", "acme-web-0123456789abcdef"
	clause := func(path string) string {
		return `resource.name.startsWith("projects/_/buckets/` + b + `/objects/` + path + `")`
	}
	for _, tc := range []struct {
		name, account, expression string
		want                      int
	}{
		{"a job", "fugaro-acme-web-1a2b3c4d", gcp.BucketCondition(b, gcp.JobBucketPrefixes, slug), 0},
		{"a project job", "fugaro-standard-github-1a2b3c4d", gcp.ProjectBucketCondition(b, gcp.JobBucketPrefixes), 0},
		{"the profile job, which never held one", "fugaro-profile-job", gcp.ProjectBucketCondition(b, gcp.JobBucketPrefixes), 1},
		{"a build account", "fugaro-build-1a2b3c4d", gcp.BucketCondition(b, gcp.BuildBucketPrefixes, slug), 0},
		{"a build account's records", "fugaro-build-1a2b3c4d", gcp.CatalogRepositoryRecordsCondition(b, slug), 0},
		{"always true", "fugaro-acme-web-1a2b3c4d", "true", 1},
		{"a clause more", "fugaro-acme-web-1a2b3c4d", gcp.BucketCondition(b, gcp.JobBucketPrefixes, slug) + " || true", 1},
		{"fugaro/", "fugaro-acme-web-1a2b3c4d", clause("fugaro/"), 1},
		{"tokens/", "fugaro-acme-web-1a2b3c4d", clause("tokens/"), 1},
		{"the whole of builds/", "fugaro-build-1a2b3c4d", clause("builds/"), 1},
		{"the catalog's definitions", "fugaro-build-1a2b3c4d", clause("builds/catalog/"), 1},
		{"another bucket", "fugaro-acme-web-1a2b3c4d", gcp.BucketCondition("fugaro-runs-other", gcp.JobBucketPrefixes, slug), 1},
		{"an account that is no job's", "fugaro-verifier", gcp.BucketCondition(b, gcp.JobBucketPrefixes, slug), 1},
	} {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectUser",
			Members:   []string{"serviceAccount:" + tc.account + "@proj-1234.iam.gserviceaccount.com"},
			Condition: &storage.Expr{Title: "fugaro-x", Expression: tc.expression}}}}
		// An accepted form is a leftover, said without a removal: a run in
		// flight on the old job may still write under it.
		severity := "info"
		if tc.want != 0 {
			severity = "warning"
		}
		fs := RunsBucketFindings(p, b, hardeningProject, "", nil, nil)
		if len(fs) != 1 || fs[0].Severity != severity || strings.Contains(fs[0].Fix, "gcloud") != (tc.want != 0) {
			t.Errorf("%s: want one %s: %+v", tc.name, severity, fs)
		}
	}

	var jobs []string
	for _, id := range []string{"fugaro-a-1a2b3c4d", "fugaro-b-1a2b3c4d", "fugaro-c-1a2b3c4d"} {
		jobs = append(jobs, "serviceAccount:"+id+"@proj-1234.iam.gserviceaccount.com")
	}
	bd := &storage.PolicyBindings{Role: "roles/storage.objectUser", Members: jobs,
		Condition: &storage.Expr{Title: "fugaro-x", Expression: gcp.BucketCondition(b, gcp.JobBucketPrefixes, slug)}}
	fs := RunsBucketFindings(&storage.Policy{Bindings: []*storage.PolicyBindings{bd, bd}}, b, hardeningProject, "", nil, nil)
	if len(fs) != 1 || !strings.HasSuffix(fs[0].Problem, jobs[0]+" (and 2 more)") {
		t.Errorf("three leftovers are not one line: %+v", fs)
	}
	bd.Role = "roles/storage.objectAdmin"
	if fs := RunsBucketFindings(&storage.Policy{Bindings: []*storage.PolicyBindings{bd}}, b, hardeningProject, "", nil, nil); len(fs) != 3 || fs[0].Severity != "warning" {
		t.Errorf("a job account's objectAdmin passes as a leftover: %+v", fs)
	}
}

// The launchers' condition, in each of its forms, is the roster's to hold and
// the orchestrator's account's.
func TestRunsBucketFindingsTakesTheLaunchersConditionFromLaunchersOnly(t *testing.T) {
	const b, l, a = "fugaro-runs-proj-1234", "user:l@example.com", "user:a@example.com"
	const sa = "@proj-1234.iam.gserviceaccount.com"
	lists := func(p *storage.Policy, known bool) (out []BucketFinding) {
		var launchers, admins []string
		if known {
			launchers, admins = []string{l, "serviceAccount:fugaro-ci" + sa}, []string{a}
		}
		for _, f := range RunsBucketFindings(p, b, hardeningProject, "", launchers, admins) {
			if f.Role != "" { // a launcher's missing grants
				out = append(out, f)
			}
		}
		return out
	}
	for title, expression := range map[string]string{
		gcp.LauncherBucketConditionTitle:         gcp.LauncherBucketCondition(b),
		gcp.IssuesLauncherBucketConditionTitle:   gcp.IssuesLauncherBucketCondition(b),
		gcp.LegacyLauncherBucketConditionTitle:   gcp.LegacyLauncherBucketCondition(b),
		gcp.RunsOnlyLauncherBucketConditionTitle: gcp.RunsOnlyLauncherBucketCondition(b),
	} {
		const (
			person  = "if they start runs, fugaro user add user:x@example.com --role operator (every repository), then run fugaro update; if not: gcloud "
			account = "if it starts runs, run fugaro setup with --operator for it and every current operator; if not: gcloud "
		)
		current := title == gcp.LauncherBucketConditionTitle
		for _, tc := range []struct {
			member         string
			known, unknown string // the severity of a stray's finding, "" for none
			fix            string
		}{
			{l, "", "", ""},
			{"user:L@Example.com", "", "", ""},
			{a, "", "", ""},
			{"serviceAccount:fugaro-ci" + sa, "", "info", account},
			{"user:x@example.com", "warning", "", person},
			{"serviceAccount:fugaro-profile-job" + sa, "warning", "info", "gcloud "},
			{"serviceAccount:ci@elsewhere.iam.gserviceaccount.com", "warning", "", account},
			{"group:g@example.com", "warning", "", account},
			{"allUsers", "warning", "", "gcloud "},
			{"serviceAccount:fugaro-verifier" + sa, "warning", "info", "gcloud "},
			{"serviceAccount:fugaro-acme-web-1a2b3c4d" + sa, "warning", "info", "gcloud "},
		} {
			p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectUser", Members: []string{tc.member},
				Condition: &storage.Expr{Title: title, Expression: expression}}}}
			for _, known := range []bool{true, false} {
				want := tc.unknown
				if known {
					want = tc.known
				}
				fs := lists(p, known)
				switch {
				case want == "" && current && len(fs) != 0:
					t.Errorf("%s, lists known %v: the current condition is a finding: %+v", tc.member, known, fs)
				case want == "" && !current && (len(fs) != 1 || strings.Contains(fs[0].Fix, "gcloud")):
					t.Errorf("%s under %s, lists known %v: want the update alone: %+v", tc.member, title, known, fs)
				case want != "" && (len(fs) != 1 || fs[0].Severity != want || !strings.HasPrefix(fs[0].Fix, tc.fix) || !strings.Contains(fs[0].Fix, "title="+title)):
					t.Errorf("%s under %s, lists known %v: want one %s that removes this binding: %+v", tc.member, title, known, want, fs)
				}
			}
		}
	}
	orch := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectUser", Members: []string{"serviceAccount:fugaro-orch" + sa},
		Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}}}}
	if fs := lists(orch, true); len(fs) != 0 {
		t.Errorf("the orchestrator's own grant is a finding: %+v", fs)
	}
	empty := &storage.PolicyBindings{Role: "roles/storage.objectUser", Condition: &storage.Expr{Title: "t"}}
	if got := launcherForm(empty, b); got != "" {
		t.Errorf("an empty condition is the launchers' form %q", got)
	}
	bad := &storage.PolicyBindings{Role: "roles/storage.objectUser", Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: "true"}}
	if got := launcherForm(bad, `no"bucket`); got != "" {
		t.Errorf("a name that is no bucket's gave the form %q", got)
	}
	right := storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}
	described := right
	described.Description = "d"
	for _, bd := range []*storage.PolicyBindings{{Role: "roles/storage.objectAdmin", Condition: &right}, {Role: "roles/storage.objectUser", Condition: &described}} {
		bd.Members = []string{l}
		if fs := lists(&storage.Policy{Bindings: []*storage.PolicyBindings{bd}}, true); len(fs) != 1 || fs[0].Severity != "warning" {
			t.Errorf("a launcher's %s under a condition described %q passes: %+v", bd.Role, bd.Condition.Description, fs)
		}
	}
}

// A stray holder of the launchers' condition is offered a place on the lists
// only where setup would take it.
func TestRunsBucketStrayIsOfferedOnlyWhatSetupTakes(t *testing.T) {
	const b, sa = "fugaro-runs-proj-1234", ".iam.gserviceaccount.com"
	for _, tc := range []struct {
		member             string
		noBudget, firebase bool // offered a place on the lists
	}{
		{"domain:example.com", true, false},
		{"group:g@example.com", true, true},
		{"user:x@example.com", true, true},
		{"serviceAccount:ci@proj-1234" + sa, true, true},
		{"serviceAccount:fugaro-ci@proj-1234" + sa, true, false},
		{"serviceAccount:fugaro-ci-20261224@proj-1234" + sa, true, false},
		{"serviceAccount:fugaro-acme-web-12345678@proj-1234" + sa, false, false},
		{"serviceAccount:fugaro-acme-web-1a2b3c4d@proj-1234" + sa, false, false},
		{"serviceAccount:fugaro-acme-web-1a2b3c4d@proj-9999" + sa, false, false},
		{"serviceAccount:fugaro-verifier@proj-9999" + sa, false, false},
		{"serviceAccount:fugaro-orch@proj-9999" + sa, false, false},
		{"serviceAccount:fugaro-ci@proj-9999" + sa, true, true},
		{"serviceAccount:fugaro-signer@fire-1234" + sa, true, false},
	} {
		for fp, offered := range map[string]bool{"": tc.noBudget, "fire-1234": tc.firebase} {
			p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectUser", Members: []string{tc.member},
				Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}}}}
			fs := RunsBucketFindings(p, b, hardeningProject, fp, nil, []string{"user:a@example.com"})
			if len(fs) != 1 || !strings.Contains(fs[0].Fix, "gcloud ") || strings.HasPrefix(fs[0].Fix, "gcloud ") == offered {
				t.Errorf("%s, Firebase project %q: want a place offered %v, and the removal: %+v", tc.member, fp, offered, fs)
			}
			if by := map[string]string{"": "if they start runs, fugaro user add user:x@example.com --role operator (every", "fire-1234": "run fugaro update first; if this stays and they start runs, fugaro user grant user:x@example.com --role operator --scope project (every"}[fp]; tc.member == "user:x@example.com" && !strings.HasPrefix(fs[0].Fix, by) {
				t.Errorf("%s, Firebase project %q: the fix does not name %q: %s", tc.member, fp, by, fs[0].Fix)
			}
		}
	}
}

// TestRunsBucketStrayIsQuotedOrGivenNoCommand: the member is another's text, in a
// command an admin pastes.
func TestRunsBucketStrayIsQuotedOrGivenNoCommand(t *testing.T) {
	const b = "fugaro-runs-proj-1234"
	for member, want := range map[string]string{
		"user:o'brien@example.com":                          "if they start runs, fugaro user add " + shellword.Quote("user:o'brien@example.com") + " --role operator ",
		"user:" + strings.Repeat("x", 700) + "@example.com": "gcloud ",
		"user:`id`@example.com":                             "remove the grant by hand (its text is not safe to paste)",
	} {
		p := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectUser", Members: []string{member},
			Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}}}}
		fs := RunsBucketFindings(p, b, hardeningProject, "", nil, []string{"user:a@example.com"})
		if len(fs) != 1 || !strings.HasPrefix(fs[0].Fix, want) {
			t.Errorf("%s: want a fix that starts %q: %+v", member, want, fs)
		}
	}
}

// The CLI and the credentials service name the intake's account by its address
// and read it from no output, so the ID the module is handed is pinned here.
func TestTheIntakeAccountIsTheOneItsCallersName(t *testing.T) {
	for _, got := range []string{Intake("img").AccountID, tf.IntakeAccountID} {
		if got != "fugaro-intake" {
			t.Errorf("the intake's account is %q, want fugaro-intake", got)
		}
	}
}

// TestModuleAccountIDsAreTheOnesTerraformCreates: an account a module gains is
// added here, or doctor would offer to make it a launcher.
func TestModuleAccountIDsAreTheOnesTerraformCreates(t *testing.T) {
	named := map[string]string{
		"var.names.workspace_account_id":         tf.WorkspaceServiceAccountID,
		"var.names.scheduler_service_account_id": SchedulerServiceAccountID,
		"var.names.signer_account_id":            SignerAccountID,
		"var.names.reaper_account_id":            ReaperAccountID,
		"var.names.preload_account_id":           PreloadAccountID,
		"var.history.account_id":                 HistoryAccountID,
		"var.reports.account_id":                 tf.ReportsAccountID,
		"var.catalog_check.account_id":           tf.CatalogCheckAccountID,
		"var.orchestrator.account_id":            OrchestratorAccountID,
		"var.licence.account_id":                 tf.LicenceAccountID,
		"var.voice_service.account_id":           VoiceAccountID,
		"var.coordinator.account_id":             CoordinatorAccountID,
		"var.mcp_server.account_id":              MCPServerAccountID,
		"var.credentials_service.account_id":     CredentialsAccountID,
		"var.intake.account_id":                  IntakeAccountID,
		"var.names.batch_job_account_id":         tf.BatchJobAccountID,
	}
	block := regexp.MustCompile(`(?ms)^resource "google_service_account" "([^"]+)" \{(.*?)^\}`)
	idRE := regexp.MustCompile(`(?m)^\s*account_id\s*=\s*(\S+)`)
	var created []string
	err := filepath.WalkDir("../../deploy/terraform/gcp", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(path) != ".tf" {
			return err
		}
		src, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for _, r := range block.FindAllStringSubmatch(string(src), -1) {
			id := idRE.FindStringSubmatch(r[2])
			if id == nil {
				t.Errorf("%s: account %s has no account_id", path, r[1])
				continue
			}
			name := strings.Trim(id[1], `"`)
			if name == id[1] {
				if name = named[id[1]]; name == "" {
					t.Errorf("%s: %s is no account this test knows: add its ID here and to moduleAccountIDs", path, id[1])
					continue
				}
			}
			created = append(created, name)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(created)
	if want := slices.Sorted(slices.Values(moduleAccountIDs)); !slices.Equal(slices.Compact(created), want) {
		t.Errorf("Terraform creates %v, moduleAccountIDs lists %v", created, want)
	}
}

// A removal names one binding, so the member's right grant of the same role
// stays (#6563, #6564), and text that cannot be pasted gives no command.
func TestRunsBucketRemovalNamesOneBinding(t *testing.T) {
	const b, l = "fugaro-runs-proj-1234", "user:l@example.com"
	odd := &storage.Expr{Title: "mine", Expression: `resource.name.startsWith("x") || api.getAttribute('a', '') == "b"`, Description: "d"}
	p := &storage.Policy{Bindings: []*storage.PolicyBindings{
		{Role: "roles/storage.objectViewer", Members: []string{l}},
		{Role: "roles/storage.objectUser", Members: []string{l}, Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}},
		{Role: "roles/storage.objectUser", Members: []string{l}, Condition: odd},
	}}
	fs := RunsBucketFindings(p, b, hardeningProject, "", []string{l}, nil)
	want := "gcloud storage buckets remove-iam-policy-binding gs://" + b + " --member=" + l + " --role=roles/storage.objectUser --condition=" +
		shellword.Quote("^::^expression="+odd.Expression+"::title=mine::description=d")
	if len(fs) != 1 || fs[0].Fix != want {
		t.Errorf("findings %+v\nwant one with the fix %s", fs, want)
	}

	remove := func(member string, c *storage.Expr) string {
		return removeBindingCommand(b, member, &storage.PolicyBindings{Role: "roles/storage.objectAdmin", Condition: c})
	}
	if got := remove(l, nil); !strings.HasSuffix(got, " --role=roles/storage.objectAdmin --condition=None") {
		t.Errorf("an unconditional grant's removal is %q", got)
	}
	if got := remove(l, &storage.Expr{Title: "t", Expression: "a:"}); !strings.Contains(got, "'^@@^expression=a:@@title=t'") {
		t.Errorf("a separator that runs into the expression was used: %q", got)
	}
	for _, c := range []*storage.Expr{{Title: "t:", Expression: "true"}, {Title: "t", Expression: "true", Description: "d:"}} {
		if got := remove(l, c); !strings.Contains(got, "'^@@^expression=true@@title=t") {
			t.Errorf("a last field that ends in the separator's character: %q", got)
		}
	}
	for name, got := range map[string]string{
		"a space in the member":    remove("principal://x: gcloud evil", nil),
		"a backtick in the member": remove("principal://x`id`", nil),
		"a backtick in the title":  remove(l, &storage.Expr{Title: "`id`", Expression: "true"}),
		"a tab":                    remove(l, &storage.Expr{Title: "t", Expression: "true\t|| false"}),
		"a newline":                remove(l, &storage.Expr{Title: "t", Expression: "true ||\nfalse"}),
		"a text too long to print": remove(l, &storage.Expr{Title: "t", Expression: strings.Repeat("x", removeCommandMax)}),
		"no title":                 remove(l, &storage.Expr{Expression: "true"}),
		"no expression":            remove(l, &storage.Expr{Title: "t"}),
		"every separator taken":    remove(l, &storage.Expr{Title: "t", Expression: "::@@%%"}),
	} {
		if got != "" {
			t.Errorf("%s: gave the command %q", name, got)
		}
	}

	unsafe := &storage.Policy{Bindings: []*storage.PolicyBindings{{Role: "roles/storage.objectUser", Members: []string{"user:a b"},
		Condition: &storage.Expr{Title: gcp.LauncherBucketConditionTitle, Expression: gcp.LauncherBucketCondition(b)}}, {Role: "roles/storage.objectAdmin",
		Members:   []string{"serviceAccount:" + serviceAccountEmail(CredentialsAccountID, hardeningProject)},
		Condition: &storage.Expr{Title: "`id`", Expression: "true"}}}}
	fs = RunsBucketFindings(unsafe, b, hardeningProject, "", []string{l}, nil)
	fs = slices.DeleteFunc(fs, func(f BucketFinding) bool { return f.Role == "" })
	if len(fs) != 2 {
		t.Fatalf("want two findings: %+v", fs)
	}
	for _, f := range fs {
		if strings.Count(f.Fix, "remove") != 1 || !strings.HasSuffix(f.Fix, "remove the grant by hand (its text is not safe to paste)") {
			t.Errorf("the fix does not say it once: %q", f.Fix)
		}
	}
}
