package localcfg

import (
	"reflect"
	"strings"
)

// KeyClass is what a top-level key of <project>.yaml is (D4101 of
// docs/project-config-publishing/reconciliation.md).
type KeyClass string

const (
	// ClassProject is a key that describes the installation, the project or
	// its repositories: the same fact on every machine, and therefore
	// published to every operator.
	ClassProject KeyClass = "project"
	// ClassPersonal is a key that is one machine's or one person's own: state
	// a converge on this machine wrote, a choice only this machine reads, or a
	// fact about this machine's disk, keychain or terminal. It is never
	// published and a pull never overwrites it (R2).
	ClassPersonal KeyClass = "personal"
	// ClassDerived is a key whose effective value is recomputed from another
	// key, so publishing it would state one fact twice.
	ClassDerived KeyClass = "derived"
)

// ConfigKey is one row of ProjectKeys: a top-level key of <project>.yaml, its
// class, and why.
type ConfigKey struct {
	Key   string
	Class KeyClass
	Why   string
}

// ProjectKeys names every top-level key of <project>.yaml (D4101). The owner
// reads this table (O3): a key wrongly called the project's is published to
// every operator, and a key wrongly called personal never leaves this machine.
//
// The document is written by operators only — the runs bucket's fugaro/ prefix
// is theirs (A2) — so a key the legacy shared config refuses because any
// launcher can write that file is the project's here.
var ProjectKeys = []ConfigKey{
	{"version", ClassProject, "the document carries the file's own shape version, never one of its own (R13)"},
	{"name", ClassProject, "the project's name, and the document's first anchor"},
	{"gcp_project", ClassProject, "the installation's GCP project, and an anchor"},
	{"region", ClassProject, "the region the installation's resources live in"},
	{"runs_bucket", ClassProject, "the installation's runs bucket, and an anchor"},
	{"bucket_url", ClassDerived, "the runs bucket's URL, recomputed from runs_bucket (shared-config/spec.md §4)"},
	{"registry", ClassDerived, "the legacy registry, which only registry_host's readers still use (shared-config/spec.md §4)"},
	{"registry_host", ClassProject, "an anchor R13 names, so the document carries it though region and gcp_project recompute it"},
	{"setup_pending", ClassPersonal, "this machine's paused setup, resumed by this machine's next converge"},
	{"policy_generation", ClassPersonal, "this machine's record of the policy node generation it published or was seeded from"},
	{"layer_generation", ClassPersonal, "this machine's record of the layer generation it published or was seeded from"},
	{"project_config_generation", ClassPersonal, "this machine's record of the document generation it published or was seeded from (R1)"},
	{"rigor_pending", ClassPersonal, "the rigor answer this machine's wizard still owes the layer"},
	{"base_images", ClassProject, "the base images every machine's builds start from"},
	{"image_source", ClassProject, "the trusted owner a base pin is checked against, and an anchor"},
	{"images", ClassProject, "the project's image blocks"},
	{"backend", ClassProject, "the installation's compute backend; the shared file refused it only because any launcher can write that file"},
	{"batch", ClassProject, "the installation's VM facts, which every machine's launches need"},
	{"build", ClassProject, "the project's Cloud Build settings"},
	{"terraform", ClassProject, "the owner's installation switches; the shared file refused it only because any launcher can write that file"},
	{"compute_prices", ClassProject, "the region's list prices every machine's estimate reads"},
	{"log_view", ClassProject, "where the installation's job logs are read, and an anchor"},
	{"scheduler_region", ClassProject, "where the installation's scheduler jobs live"},
	{"locations", ClassPersonal, "what this machine read from the cloud about where the installation's data already is"},
	{"budget", ClassProject, "the project's model spend guard"},
	{"model_prices", ClassProject, "the project's price overrides"},
	{"providers", ClassProject, "the project's model providers"},
	{"routing", ClassProject, "the project's routing switch"},
	{"model_routing", ClassProject, "the project's routing table"},
	{"claude_accounts", ClassProject, "the project's named accounts and their allow_data_to; the token's home is a secret store, never this file"},
	{"claude_account_aliases", ClassProject, "the names the project's account-choice keys may hold"},
	{"credentials", ClassProject, "the project's named credentials; the value lives in the credentials service's bundle (U4)"},
	{"pools", ClassProject, "the project's credential pools"},
	{"subscription_spread", ClassProject, "whether the project's runs may spread across subscriptions"},
	{"crafts", ClassProject, "the credential or pool each craft's calls go out on"},
	{"credential_cascade", ClassProject, "the project's cascade fallback, the policy node's credentials member"},
	{"pause", ClassProject, "how long a run of the project waits out an exhausted credential"},
	{"model_grades", ClassProject, "the project's escalation-ladder grades"},
	{"engines", ClassProject, "the project's engines catalog"},
	{"engine", ClassProject, "the project's pick of one engine"},
	{"node_removals", ClassPersonal, "the names this machine's next publish owes the node; the node is where the removal lands"},
	{"default_claude_account", ClassProject, "the account a run uses when nothing more specific does"},
	{"stages", ClassProject, "the account one stage of a run uses instead of the default"},
	{"claude_account_auto", ClassProject, "whether Fugaro may choose the project's account"},
	{"project_secrets", ClassProject, "the reserved secret names the project stores; a name and never a value"},
	{"workflow_secrets", ClassProject, "the repositories' secret names the project stores; a name and never a value"},
	{"bitbucket_tokens", ClassProject, "the project's token records; each token's value is in the service's bundle and nowhere else"},
	{"bitbucket_api_roots", ClassProject, "the roots the project's Bitbucket token may be sent to"},
	{"clone_urls", ClassProject, "where the project's repositories clone from"},
	{"mobile_allow", ClassProject, "the people and domains the project admits from a phone"},
	{"exclude_repos", ClassProject, "the repositories a bulk repos add leaves out"},
	{"exclude_project_uuids", ClassProject, "the project UUIDs repos add recorded for the exclude list's project entries"},
	{"verifier_accounts", ClassProject, "the accounts a run of the project may verify with"},
	{"image_catalog", ClassProject, "the project's image catalog"},
	{"image_map", ClassProject, "the project's image map"},
	{"repo_images", ClassProject, "the image each repository of the project builds"},
	{"workflow_images", ClassProject, "the image each workflow of the project runs"},
	{"bake_repos", ClassProject, "whether the project bakes its repositories' images"},
	{"triage", ClassProject, "the project's triage switch"},
	{"review_against_task", ClassProject, "whether the project's reviews judge a run against its task"},
	{"personal_workspace_tokens", ClassProject, "whether the project's runs may spend a member's own workspace tokens"},
	{"orchestrator", ClassProject, "the owner's guardrails on the project's orchestrator daemon"},
	{"orchestrator_daemon", ClassPersonal, "whether this machine's orchestrator daemon drives the project"},
	{"profiles", ClassProject, "the project's job profiles, and what a workflow selects with job_profile"},
	{"watch", ClassProject, "the rate at which watch flags a fast burn, which the shared file already publishes"},
	{"mailbox", ClassProject, "the installation's pairing item names, which the shared file already unions"},
	{"issues", ClassPersonal, "this terminal's issue thresholds; the committed report carries no part of them"},
	{"escalation", ClassPersonal, "the outer loop's ladder as this machine states it"},
	{"credentials_service", ClassProject, "the installation's credentials service URL every machine's launches need, without the claim-deploy record this machine wrote"},
	{"intake", ClassPersonal, "the address a person's token is sent to; publishing it would name a host of a launcher's choosing (R9)"},
	{"secret_rotation_days", ClassPersonal, "this operator's own reminder of how often the installation's credentials are rotated"},
	{"secret_expires", ClassPersonal, "the expiry this operator recorded per secret name"},
	{"update_check", ClassPersonal, "this machine's choice to silence the new-release nag"},
	{"user", ClassPersonal, "the person this machine's runs are launched by"},
	{"commit_name", ClassPersonal, "the name this machine's runs author their commits with"},
	{"commit_email", ClassPersonal, "the address this machine's runs author their commits with"},
	{"max_parallel", ClassProject, "the launch cap every machine defaults to, which the shared file already publishes when a machine sets none"},
	{"endpoints", ClassPersonal, "this machine's test and fake overrides"},
	{"base_branch", ClassProject, "the project's default base branch, which the policy node already carries"},
	{"followup", ClassProject, "the accounts whose comments a follow-up acts on, and the public-repository rule"},
	{"review_floor", ClassProject, "the levels a run of each rigor mode must run"},
	{"binaries", ClassProject, "the paths a run may add a binary at, and the cap it is held to"},
	{"reports_commit", ClassProject, "the repository the project's reports are committed in"},
	{"config_mirror", ClassProject, "the repository and folder the project's config is mirrored to"},
	{"repos", ClassProject, "the project's repositories"},
	{"workspace", ClassProject, "the workspace this project belongs to"},
	{"workspace_pin", ClassProject, "the workspace this project trusts and the identity acting for it there"},
	{"workspace_members", ClassProject, "the workspace owner's own table of how it reaches each member"},
	{"workspace_cap", ClassProject, "the workspace's own spend ceiling"},
	{"workspace_shared", ClassProject, "the credentials the workspace offers its members"},
}

// ProjectKeyOf returns the row for a top-level key of <project>.yaml.
func ProjectKeyOf(key string) (ConfigKey, bool) {
	for _, row := range ProjectKeys {
		if row.Key == key {
			return row, true
		}
	}
	return ConfigKey{}, false
}

// ProjectPart returns the config without its personal keys: what the project
// document (fugaro/project-config.yaml) holds and what a pull writes back
// (D4101, R2). A derived key goes with them — its value is recomputed from
// another key, so publishing it would state one fact twice.
//
// The drop reads ProjectKeys and not a list of its own, so the table is the one
// place a key's class is stated and the two cannot drift apart.
func (c *Config) ProjectPart() *Config {
	out := *c
	v := reflect.ValueOf(&out).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		row, ok := ProjectKeyOf(yamlKeyOf(f))
		if ok && row.Class == ClassProject {
			continue
		}
		v.Field(i).Set(reflect.Zero(f.Type))
	}
	// The credentials service block is the installation's, and the record of
	// when this machine's own update first found a service signing the
	// repository claim is not: Shared strips it for the same reason (U6), and a
	// published copy would date every teammate's file from one machine's
	// deploy.
	out.CredentialsService = withoutRepoClaimDeployRecord(out.CredentialsService)
	// The published copy keeps the old cache names (D2646), as Shared does: a
	// per-million key beside the old one in a merge is two spellings of one price.
	out.ModelPrices = withoutCacheSpellings(out.ModelPrices)
	return &out
}

// WithProjectKeysOf returns c with every project key taken from pub, a
// published project document: an agent session's converge applies what the
// owner published and keeps its own personal keys (D4105, R28).
func (c *Config) WithProjectKeysOf(pub *Config) *Config {
	out := *c
	v, from := reflect.ValueOf(&out).Elem(), reflect.ValueOf(pub).Elem()
	t := v.Type()
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if row, ok := ProjectKeyOf(yamlKeyOf(f)); f.PkgPath == "" && ok && row.Class == ClassProject {
			v.Field(i).Set(cloneRef(from.Field(i)))
		}
	}
	return &out
}

// yamlKeyOf is the key a field of Config is written as.
func yamlKeyOf(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
	return name
}

// cloneRef copies a map or slice so the overlay shares none with pub.
func cloneRef(v reflect.Value) reflect.Value {
	switch v.Kind() {
	case reflect.Map:
		if v.IsNil() {
			return v
		}
		m := reflect.MakeMapWithSize(v.Type(), v.Len())
		for it := v.MapRange(); it.Next(); {
			m.SetMapIndex(it.Key(), it.Value())
		}
		return m
	case reflect.Ptr:
		if v.IsNil() {
			return v
		}
		n := reflect.New(v.Type().Elem())
		n.Elem().Set(cloneRef(v.Elem()))
		return n
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		for i := 0; i < v.NumField(); i++ {
			if f := out.Field(i); f.CanSet() {
				f.Set(cloneRef(v.Field(i)))
			}
		}
		return out
	case reflect.Slice:
		if v.IsNil() {
			return v
		}
		return reflect.AppendSlice(reflect.MakeSlice(v.Type(), 0, v.Len()), v)
	}
	return v
}
