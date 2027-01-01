package tf

import (
	"maps"
	"strings"
	"testing"
)

// The provider's read stores a grant's bucket and registry as a path. Both
// covers read it as the name it stands for on a plain delete, and nowhere else.
func TestCoversReadTheStoredNameOfADeletedGrant(t *testing.T) {
	const (
		bucketGrant   = "google_storage_bucket_iam_member"
		registryGrant = "google_artifact_registry_repository_iam_member"
		secretGrant   = "google_secret_manager_secret_iam_member"
		jobGrant      = "google_cloud_run_v2_job_iam_member"
		registry      = "projects/proj-1/locations/us-east5/repositories/"
		secret        = "projects/proj-1/secrets/"
		job           = "projects/proj-1/locations/us-east5/jobs/"
	)
	integrity := map[string]func(ResourceChange) []string{
		"installation": func(rc ResourceChange) []string {
			out, _ := testCover.NotCoveredSplit(&Plan{ResourceChanges: []ResourceChange{rc}}, nil)
			return out
		},
		"managed": func(rc ResourceChange) []string {
			c := managedTestCover()
			c.Facts.People = []string{"serviceAccount:" + managedAccount}
			out, _ := c.NotCoveredSplit(managedPlan(rc), nil)
			return out
		},
	}
	names := map[string]map[string]string{
		"installation": {bucketGrant: "fugaro-runs-proj-1", registryGrant: "fugaro-shared"},
		"managed": {bucketGrant: ManagedPrefix + "bucket", registryGrant: ManagedPrefix + "repo",
			secretGrant: ManagedPrefix + "token", jobGrant: ManagedPrefix + "job"},
	}
	attrs := map[string]string{bucketGrant: "bucket", registryGrant: "repository", secretGrant: "secret_id", jobGrant: "name"}
	for cover, refusals := range integrity {
		for _, tc := range []struct {
			name, typ, before, after string // NAME is the cover's own name for the type
			acts                     []string
			ok                       bool
		}{
			{"the bucket", bucketGrant, "b/NAME", "", []string{"delete"}, true},
			{"the bucket's own name", bucketGrant, "NAME", "", []string{"delete"}, true},
			{"another bucket", bucketGrant, "b/other-bucket", "", []string{"delete"}, false},
			{"b/ twice", bucketGrant, "b/b/NAME", "", []string{"delete"}, false},
			{"b/ and no bucket", bucketGrant, "b/", "", []string{"delete"}, false},
			{"b/ on a create", bucketGrant, "", "b/NAME", []string{"create"}, false},
			{"b/ on an update", bucketGrant, "b/NAME", "b/NAME", []string{"update"}, false},
			{"b/ on a replace", bucketGrant, "b/NAME", "b/NAME", []string{"delete", "create"}, false},
			{"b/ on a replace, create first", bucketGrant, "b/NAME", "b/NAME", []string{"create", "delete"}, false},
			{"the registry", registryGrant, registry + "NAME", "", []string{"delete"}, true},
			{"the registry's own name", registryGrant, "NAME", "", []string{"delete"}, true},
			{"another project's registry", registryGrant, "projects/other-1/locations/us-east5/repositories/NAME", "", []string{"delete"}, false},
			{"another region's registry", registryGrant, "projects/proj-1/locations/europe-west1/repositories/NAME", "", []string{"delete"}, false},
			{"another registry", registryGrant, registry + "other", "", []string{"delete"}, false},
			{"the path twice", registryGrant, registry + registry + "NAME", "", []string{"delete"}, false},
			{"the path and no registry", registryGrant, registry, "", []string{"delete"}, false},
			{"the path on a create", registryGrant, "", registry + "NAME", []string{"create"}, false},
			{"the path on a replace", registryGrant, registry + "NAME", registry + "NAME", []string{"delete", "create"}, false},
			{"the secret", secretGrant, secret + "NAME", "", []string{"delete"}, true},
			{"another project's secret", secretGrant, "projects/other-1/secrets/NAME", "", []string{"delete"}, false},
			{"a secret outside the prefix", secretGrant, secret + "other", "", []string{"delete"}, false},
			{"a secret's version", secretGrant, secret + "NAME/versions/1", "", []string{"delete"}, false},
			{"a secret's path on a create", secretGrant, "", secret + "NAME", []string{"create"}, false},
			{"a secret's path on a replace", secretGrant, secret + "NAME", secret + "NAME", []string{"delete", "create"}, false},
			{"the job", jobGrant, job + "NAME", "", []string{"delete"}, true},
			{"another project's job", jobGrant, "projects/other-1/locations/us-east5/jobs/NAME", "", []string{"delete"}, false},
			{"another region's job", jobGrant, "projects/proj-1/locations/europe-west1/jobs/NAME", "", []string{"delete"}, false},
			{"a job outside the prefix", jobGrant, job + "other", "", []string{"delete"}, false},
			{"a job's path on a create", jobGrant, "", job + "NAME", []string{"create"}, false},
			{"a job's path on a replace", jobGrant, job + "NAME", job + "NAME", []string{"delete", "create"}, false},
			{"b/ on an object", "google_storage_bucket_object", "b/NAME", "", []string{"delete"}, false},
		} {
			if cover == "installation" && (tc.typ == secretGrant || tc.typ == jobGrant) {
				continue // that cover refuses no secret or job by its name
			}
			t.Run(cover+", "+tc.name, func(t *testing.T) {
				attr, name := attrs[tc.typ], names[cover][tc.typ]
				if attr == "" {
					attr, name = "bucket", names[cover][bucketGrant]
				}
				side := func(v string) map[string]any {
					if v == "" {
						return nil
					}
					return map[string]any{attr: strings.ReplaceAll(v, "NAME", name), "role": "roles/viewer",
						"member": "serviceAccount:" + managedAccount}
				}
				rc := mrc(tc.typ, nil)
				rc.Change = Change{Actions: tc.acts, Before: side(tc.before), After: side(tc.after)}
				stored := maps.Clone(rc.Change.Before)
				if out := refusals(rc); (len(out) == 0) != tc.ok {
					t.Errorf("refusals %q, want none = %v", out, tc.ok)
				}
				if !maps.Equal(stored, rc.Change.Before) {
					t.Errorf("the plan's own before changed to %v", rc.Change.Before)
				}
			})
		}
	}
}

// The old half of a replace is read exactly as it is stored: with a new half the
// managed cover admits, each stored path is still refused, and the refusal says how.
func TestManagedCoverReadsAReplacesOldHalfAsStored(t *testing.T) {
	for typ, rc := range managedKeptFixture {
		attr, prefix := storedName(typ)
		if attr == "" {
			continue
		}
		for _, acts := range [][]string{{"delete", "create"}, {"create", "delete"}} {
			t.Run(typ+", "+acts[0]+" first", func(t *testing.T) {
				rc.Change.Actions = acts
				rc.Change.Before = maps.Clone(rc.Change.After)
				c := managedTestCover()
				c.Facts.People = []string{"serviceAccount:" + managedAccount}
				if out := c.NotCovered(managedPlan(rc), nil); len(out) != 0 {
					t.Fatalf("a replace with short names on both halves is refused: %q", out)
				}
				rc.Change.Before[attr] = prefix + str(rc.Change.Before[attr])
				if out, _ := c.NotCoveredSplit(managedPlan(rc), nil); len(out) != 1 || !strings.Contains(out[0], prefix) ||
					!strings.Contains(out[0], "apply its removal first, then add it again") {
					t.Errorf("refusals %q, want one naming %q", out, prefix)
				}
			})
		}
	}
}

// Both halves of a replace are judged when the new one has only a warning, and
// what the two say alike is written once.
func TestManagedCoverJudgesTheOldHalfBesideAWarning(t *testing.T) {
	rc := managedKeptFixture["google_storage_bucket_iam_member"]
	rc.Change.Actions = []string{"delete", "create"}
	rc.Change.After = maps.Clone(rc.Change.After)
	rc.Change.Before = maps.Clone(rc.Change.After)
	rc.Change.After["member"] = "user:unlisted@example.com"
	rc.Change.Before["bucket"] = "fugaro-other"
	c := managedTestCover()
	c.Facts.People = []string{"serviceAccount:" + managedAccount}
	refused, warned := c.NotCoveredSplit(managedPlan(rc), nil)
	if len(refused) != 1 || !strings.Contains(refused[0], "fugaro-other") || len(warned) != 1 || !strings.Contains(warned[0], "unlisted") {
		t.Errorf("refused %q, warned %q; want the old half refused beside the new half's warning", refused, warned)
	}
	rc.Change.After = maps.Clone(rc.Change.Before)
	if out := c.NotCovered(managedPlan(rc), nil); len(out) != 1 {
		t.Errorf("one reason on both halves gives %q, want it once", out)
	}
}

// storedName is the attribute a grant type's read rewrites and the prefix it
// puts before the name, "" for a type stored as it is configured.
func storedName(typ string) (attr, prefix string) {
	switch typ {
	case "google_storage_bucket_iam_member":
		return "bucket", "b/"
	case "google_artifact_registry_repository_iam_member":
		return "repository", "projects/proj-1/locations/us-east5/repositories/"
	case "google_secret_manager_secret_iam_member":
		return "secret_id", "projects/proj-1/secrets/"
	case "google_cloud_run_v2_job_iam_member":
		return "name", "projects/proj-1/locations/us-east5/jobs/"
	case "google_cloud_run_v2_service_iam_member":
		return "name", "projects/proj-1/locations/us-east5/services/"
	case "google_logging_log_view_iam_member":
		return "name", "projects/proj-1/locations/global/buckets/fugaro-runs/views/"
	}
	return "", ""
}

// An update refuses no plain delete of a grant type the modules declare because
// of the form the state stores it in.
func TestCoverAdmitsTheStoredDeleteOfEveryGrantType(t *testing.T) {
	on := map[string]map[string]any{
		"google_artifact_registry_repository_iam_member": {"repository": "fugaro-shared", "project": "proj-1"},
		"google_cloud_run_v2_job_iam_member":             {"name": "fugaro-history", "project": "proj-1"},
		"google_cloud_run_v2_service_iam_member":         {"name": "fugaro-credentials", "project": "proj-1"},
		"google_kms_crypto_key_iam_member":               {"crypto_key_id": mailboxCryptoKeyPath("proj-1", "us-east5")},
		"google_logging_log_view_iam_member":             {"name": "runs", "parent": "projects/proj-1", "bucket": "fugaro-runs"},
		"google_project_iam_member":                      {"project": "proj-1"},
		"google_secret_manager_secret_iam_member":        {"secret_id": "fugaro-token", "project": "proj-1"},
		"google_service_account_iam_member":              {"service_account_id": deployerAccountName("proj-1")},
		"google_storage_bucket_iam_member":               {"bucket": "fugaro-runs-proj-1"},
	}
	for typ := range allowedTypes {
		if !strings.HasSuffix(typ, "_iam_member") {
			continue
		}
		t.Run(typ, func(t *testing.T) {
			before := maps.Clone(on[typ])
			if before == nil {
				t.Fatal("no fixture for this grant type")
			}
			if attr, prefix := storedName(typ); attr != "" {
				before[attr] = prefix + str(before[attr])
			}
			before["member"], before["role"] = "user:gone@example.com", "roles/viewer"
			out, _ := testCover.NotCoveredSplit(&Plan{ResourceChanges: []ResourceChange{{Address: "module.installation." + typ + ".x", Type: typ,
				Change: Change{Actions: []string{"delete"}, Before: before}}}}, nil)
			if len(out) != 0 {
				t.Errorf("refused: %q", out)
			}
		})
	}
}
