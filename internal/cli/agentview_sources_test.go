package cli

//fugaro:labels sharedcfg

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// funcCalls maps "file.go:func" to the calls in each function of the package's
// non-test files that match want.
func funcCalls(t *testing.T, want func(*ast.CallExpr) string) map[string][]string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]string{}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		src, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		tree, err := parser.ParseFile(token.NewFileSet(), f, src, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range tree.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			ast.Inspect(fd.Body, func(n ast.Node) bool {
				if c, ok := n.(*ast.CallExpr); ok {
					if name := want(c); name != "" {
						out[f+":"+fd.Name.Name] = append(out[f+":"+fd.Name.Name], name)
					}
				}
				return true
			})
		}
	}
	return out
}

func selectorName(c *ast.CallExpr) (pkg, name string) {
	if s, ok := c.Fun.(*ast.SelectorExpr); ok {
		if id, ok := s.X.(*ast.Ident); ok {
			return id.Name, s.Sel.Name
		}
		return "", s.Sel.Name
	}
	if id, ok := c.Fun.(*ast.Ident); ok {
		return "", id.Name
	}
	return "", ""
}

func checkAllowlist(t *testing.T, found map[string][]string, allow map[string]string) {
	t.Helper()
	var keys []string
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if allow[k] == "" {
			t.Errorf("%s calls %v and is not allowlisted: judge it (a stage that applies the file reads it through loadView/viewOf, else name the reason)", k, found[k])
		}
	}
	for k := range allow {
		if _, ok := found[k]; !ok {
			t.Errorf("allowlist entry %s matches no call: drop it", k)
		}
	}
	if os.Getenv("FUGARO_DUMP_ALLOW") != "" {
		for _, k := range keys {
			fmt.Printf("%s %v\n", k, found[k])
		}
	}
}

func TestEveryStageReadGoesThroughTheLoader(t *testing.T) {
	found := funcCalls(t, func(c *ast.CallExpr) string {
		if p, n := selectorName(c); p == "localcfg" {
			switch n {
			case "Load", "LoadProject", "Select", "Parse", "ParseJoined":
				return n
			}
		}
		return ""
	})
	checkAllowlist(t, found, loaderReadAllow)
}

func TestEveryConfigWriteIsAllowlisted(t *testing.T) {
	found := funcCalls(t, func(c *ast.CallExpr) string {
		if _, n := selectorName(c); n == "writeFileAtomic" || n == "writeFileAtomicGuarded" || n == "WriteConfigFile" {
			return n
		}
		return ""
	})
	marsh := funcCalls(t, func(c *ast.CallExpr) string {
		if p, n := selectorName(c); n == "Marshal" && p != "json" && p != "yaml" && len(c.Args) == 0 {
			return n
		}
		return ""
	})
	both := map[string][]string{}
	for k, v := range found {
		if _, ok := marsh[k]; ok && !strings.HasSuffix(k, ":writeLocalConfig") {
			both[k] = v
		}
	}
	checkAllowlist(t, both, configWriteAllow)
}

// loaderReadAllow is every DIRECT localcfg read outside the loader, with why it
// is not a converge's read: converges reach the view through setProject, and
// indirect helpers (selectProject, loadRepoConfig) are not judged here (R28).
var loaderReadAllow = map[string]string{
	"cloud.go:readConfig":                                 "reads the config again for one launch or poll, as the command's first read did, and refuses one of another installation; not an update stage",
	"update_orchestrator_queue.go:settleQueuePerson":      "reads only user, a personal key, and writes it back",
	"apply.go:settlePublishedAccess":                      "reads back the file it just wrote the published access lists to, at a person's terminal only",
	"update_mobile.go:deployMobileService":                "reads back only the budget block an earlier stage of this command wrote; applies nothing else from the file",
	"init_stages.go:recordServices":                       "re-reads the file to set only the services this run deployed and write it back; steers nothing",
	"init_install.go:flushShared":                         "publishes the file as it is on disk, never the engine's view (R28)",
	"login.go:loginConfig":                                "reads each project's file to refuse a name or GCP project a sign-in does not match; not a converge",
	"project_join.go:installPluginFor":                    "reads which project the plugin is installed for; not an update stage",
	"project_leave.go:loginConfigOf":                      "reads whether fugaro login wrote the file, to forget it; not a converge",
	"project_leave.go:forgetTrust":                        "reads which GCP project another project's file names, for a machine-only undo; not a converge",
	"project_destroy.go:runProjectDestroy":                "the owner's own command, never a converge: reads the project's own file alone",
	"update_project_pins.go:pinBitbucketProjects":         "re-reads the file to move its generation record after pinning; steers nothing",
	"update_project_pins.go:rewriteAtKeys":                "validates the file and the rewritten bytes before writing; steers nothing",
	"projectcfg_publish.go:recordProjectConfig":           "reads back the file it just wrote, to take only the keys the publish merged",
	"projectcfg_publish.go:withMemoryChanges":             "reads the file only to tell which project keys the caller changed in memory; the publish source is the file's own bytes",
	"models_use.go:craftLocalWrite":                       "validates the edited text before saving it; applies nothing",
	"engines_set.go:runEnginesWrite":                      "validates the bytes the write compares against before editing them; applies nothing",
	"init_policy_publish.go:recordPatchedGeneration":      "reads only the file's generation record, to leave a file behind the node as it is; steers nothing",
	"init_policy_publish.go:ownReseedEdit":                "parses the bytes a write replaced, to tell its edit apart; applies nothing",
	"accounts_add.go:runAccountsAdd":                      "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"accounts_pool.go:runAccountsPoolAdd":                 "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"accounts_pool.go:runAccountsPoolRm":                  "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"accounts_pool_rename.go:runAccountsPoolRename":       "validates the renamed bytes and dry-runs their publish; steers nothing",
	"accounts_pool_move.go:writePoolMembers":              "validates the edited bytes and reads which pools they empty; steers nothing",
	"accounts_pool_move.go:unpublishedDestination":        "reads the edited bytes to say what their publish would carry; steers nothing",
	"accounts_rm.go:accountsRmResolve":                    "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"accounts_switch.go:runAccountsSwitch":                "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"agentview.go:loadView":                               "the loader itself",
	"agentview.go:reloadWritten":                          "the loader's twin for bytes a stage just wrote",
	"backends.go:backendsPublishOptIn":                    "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"chain.go:chainApply":                                 "reads back its own write, then setProject overlays the view before any stage",
	"config_list.go:buildConfigList":                      "read-only report",
	"collection_seed.go:seedPublished":                    "validates the bytes an edit starts from and tells which block they state; applies nothing",
	"creds_bitbucket.go:writeRecord":                      "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"creds_rm.go:credsRmRecord":                           "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"doctor.go:sharedConfigChecks":                        "read-only report",
	"image_catalog.go:catalogConfig":                      "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"image_refresh_steps.go:loadLC":                       "fallback when the plan has no loader; every refresh plan sets p.load (loadView)",
	"init_install.go:nameFromOutputs":                     "door selection: names the project before setProject",
	"init_install.go:newProjectConfig":                    "validates bytes it is about to write, or just wrote; steers nothing",
	"init_orchestrator_stage.go:optProjectIn":             "reads only orchestrator_daemon, a personal key, and writes it back",
	"restore.go:writeConfig":                              "owner or machine-wide command, not an agent converge: reads a project file for display or its own edit",
	"user.go:userSave":                                    "validates bytes it is about to write, or just wrote; steers nothing",
	"init_install.go:refreshLocalOptIn":                   "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"init_install.go:writeConfig":                         "engine reload that keeps the pulled view (R28)",
	"restore.go:planConfig":                               "owner or machine-wide command, not an agent converge: reads a project file for display or its own edit",
	"init_install.go:keepNewerGeneration":                 "compares the generation of bytes it is about to write; steers nothing",
	"init_install.go:writeLocalConfig":                    "engine write that carries only the stage's own members onto the file's bytes (R28)",
	"init_compute.go:recordBatchBlock":                    "engine reload that keeps the pulled view (R28)",
	"init_images.go:record":                               "engine reload that keeps the pulled view (R28)",
	"init_layer_stage.go:Verify":                          "reads back the generation record it wrote",
	"init_new_machine.go:budgetDatabaseFromState":         "validates bytes it is about to write, or just wrote; steers nothing",
	"init_orchestrator_stage.go:optInMissing":             "reads only orchestrator_daemon, a personal key",
	"init_policy_migrate.go:defaultCatalogEntryAfterMove": "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"init_policy_migrate.go:fileWithEngines":              "re-reads the file to put the node's engines in and write back; the unpublished keys stay in the file",
	"init_policy_migrate.go:reseedRefuses":                "a scratch parse that asks whether the re-seed can edit the file; writes and steers no value",
	"init_policy_migrate.go:takenEnginesLoad":             "validates bytes it is about to write; steers nothing",
	"init_policy_migrate.go:writeLocalImageMap":           "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"init_policy_publish.go:policyConfigPath":             "finds the file's path by name only",
	"init_policy_publish.go:projectDocuments":             "the file as a person left it: its recorded generation, and the entries it still names, which only hold a removal back; no value of it is published",
	"init_repo_stage.go:noteLocalWrite":                   "compares the file before and after a write just made, for the stage's summary line; steers nothing",
	"init_stages.go:writeRecordedLocations":               "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"models_add.go:runModelsAdd":                          "validates bytes it is about to write, or just wrote; steers nothing",
	"models_write.go:modelsReparseLocal":                  "validates bytes it is about to write, or just wrote; steers nothing",
	"orchestrator_all.go:cycle":                           "applies launches, which an agent may make anyway; not a converge",
	"orchestrator_ladder_merge.go:freshLocal":             "re-reads the file each cycle for the ladder's switch and merge rules, so turning it off stops a running daemon; not a converge",
	"project.go:recordCheckout":                           "reads personal or record keys only, or feeds no converge",
	"project.go:selectWith":                               "door selection under selectProject and loadRepoConfig: not a converge; policy merge only tightens",
	"project_enroll_converge.go:reposEnrolmentApply":      "reads back its own write; reposEnrolmentRunStages calls setProject before any stage",
	"project_enroll_bulk.go:runProjectReposEnrollBulk":    "reads back its own write, as reposEnrolmentApply does",
	"project_enroll_converge.go:reposEnrolmentWriteLocal": "validates bytes it is about to write, or just wrote; steers nothing",
	"project_repos_rm.go:reposRemovalWriteLocal":          "validates bytes it is about to write, or just wrote; steers nothing",
	"rigor_floor.go:runRigorFloorShow":                    "read-only report",
	"routing.go:routingWrite":                             "validates bytes it is about to write, or just wrote; steers nothing",
	"secrets.go:secretsPolicyAddRepos":                    "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"secrets.go:secretsPolicyRemoveRepos":                 "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"secrets.go:secretsPolicyValue":                       "read-only report",
	"secrets.go:secretsSetPolicy":                         "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"secrets_expiry.go:secretsAPIRootsIn":                 "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"secrets_expiry.go:secretsSettingsRecord":             "validates bytes it is about to write, or just wrote; steers nothing",
	"secrets_rm.go:secretsEntryFields":                    "read-only report",
	"secrets_rm.go:secretsRm":                             "validates bytes it is about to write, or just wrote; steers nothing",
	"settings_set.go:settingsAimedSelection":              "asks only whether the checkout's project has a config, to word a refusal; steers nothing",
	"settings_set.go:selectSettingsProject":               "door selection for a settings write, which edits the file key by key",
	"settings_set.go:settingsReparse":                     "validates bytes it is about to write, or just wrote; steers nothing",
	"sharedcfg.go:fetchSharedConfig":                      "reads the machine's own config for a cache decision; feeds no converge",
	"sharedcfg.go:parseSharedDoc":                         "parses a shared document's bytes; no file",
	"init_inputs.go:joinedProject":                        "asks only which project is joined here and has no file; feeds no converge",
	"update.go:rerenderInstalledUnit":                     "finds the config an old unit served, to write orchestrator_daemon, a personal key, there; not the converge's config",
	"update_engines_move.go:Apply":                        "re-reads the file to add the repos file's engines and write back; the unpublished keys stay in the file",
	"update_launcher_pool.go:saveLauncherPoolTable":       "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_model_prices.go:legacyModelPriceKeys":         "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_model_prices.go:modelPricesPlanFor":           "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_model_prices.go:renameModelPriceKeys":         "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_pin.go:agentMinimalWrite":                     "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_pool_principal.go:writeLocalPoolPrincipals":   "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_proxy_key.go:removeProxyKey":                  "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_profile_keys.go:rewriteFlowProfile":           "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_routing_migrate.go:migrateRouting":            "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"update_routing_migrate.go:routingMigrationFor":       "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"user.go:userEdit":                                    "re-reads the file to edit key by key and write back; the unpublished keys stay in the file",
	"workspace.go:workspaceMemberRegion":                  "workspace command, not a converge: reads another project's own file for its region",
	"workspace.go:workspaceOwnerConfig":                   "workspace command, not a converge: loads the workspace's own file to edit it",
	"workspace.go:workspaceReadMachine":                   "read-only report",
	"workspace_project_rm.go:workspaceProjectRmTarget":    "workspace command, not a converge: reads a member's own file for its project id",
	"workspace_wiring.go:writerFor":                       "workspace command, not a converge: reads a snapshot's project file",
}

// configWriteAllow is every writer of a marshalled Config outside writeLocalConfig.
var configWriteAllow = map[string]string{
	"init_orchestrator_stage.go:optProjectIn": "edits one personal key (orchestrator_daemon) of the file it reads",
	"project_destroy.go:runProjectDestroy":    "turns the personal key orchestrator_daemon off in the project's own file, loaded without the view",
	"restore.go:writeConfig":                  "restores a backup of the file the person chose",
	"user.go:userSave":                        "writes the user's own edit of the file, key by key"}

// TestConfigReadsGoThroughTheSeam: a raw read, write or removal of a path that
// may be the project file skips its local half (D4483-D4487). Every one is
// judged: a reader of the project's config goes through localcfg.ReadConfigFile
// and ParseJoined, a writer through localcfg.WriteConfigFile; the rest name
// the file they touch.
func TestConfigReadsGoThroughTheSeam(t *testing.T) {
	found := funcCalls(t, func(c *ast.CallExpr) string {
		p, n := selectorName(c)
		raw := p == "os" && (n == "ReadFile" || n == "WriteFile" || n == "Remove") ||
			p == "" && (n == "writeFileAtomic" || n == "writeFileAtomicGuarded" ||
				n == "writeStrippedLayer") // writeFileAtomic behind a test's seam
		if !raw || len(c.Args) == 0 {
			return ""
		}
		var b strings.Builder
		if err := printer.Fprint(&b, token.NewFileSet(), c.Args[0]); err != nil {
			return ""
		}
		arg := b.String()
		if i := strings.LastIndex(arg, "."); i >= 0 {
			arg = arg[i+1:]
		}
		switch strings.ToLower(arg) {
		case "path", "lp", "file", "configpath", "cfgpath", "localpath":
			return n
		}
		return ""
	})
	checkAllowlist(t, found, configRawAllow)
}

// configRawAllow is every raw file call on a path named like a config path
// outside the seam, with the file it really touches.
var configRawAllow = map[string]string{
	"update_grades_migrate.go:gradesRefusal":            "reads the raw file only to see whether the retired grades key can be cut; writes nothing",
	"init_install.go:splitOneFile":                      "reads the file to split its local keys out and writes it back through the seam; steers nothing",
	"init_layer_stage.go:writeEffort":                   "writes the local layer file, not the project config; the efforts go through writeCraftEfforts",
	"update_engines_move.go:writeReposFile":             "reads and writes the repos file without the moved engines, not the project config",
	"update_grades_migrate.go:readFileGrades":           "reads the retired grades no type decodes any more, from the raw file",
	"update_grades_migrate.go:settleGrades":             "removes the retired grades key from the file and writes it back; the rest stays as written",
	"apply.go:applyConfigStamp":                         "hashes the project half alone: a local key's write must not make the record stale",
	"backlog.go:runBacklogIndex":                        "a backlog file",
	"config_init.go:compareExistingMinimalFile":         "the repository's fugaro.yaml",
	"config_publish.go:writeMergedLayer":                "the project layer file",
	"config_status.go:applyPull":                        "the project layer file (O2 moves the project file's pull)",
	"exec.go:readTaskFile":                              "a task file",
	"run.go:taskText":                                   "a task file",
	"runs_digest.go:runRunsDigest":                      "a digest file",
	"gitcred.go:credentialLanded":                       "a git credential file",
	"gitcred.go:writeCredential":                        "a git credential file",
	"image_record.go:readBuildRecord":                   "a build record",
	"image_record.go:readDigest":                        "a digest file",
	"init_install.go:backupConfigFile":                  "copies each half as it is on disk",
	"init_install.go:backupStrayLocalHalf":              "copies the local half as it is on disk",
	"init_fugaroyaml.go:write":                          "the repository's fugaro.yaml",
	"init_layer_stage.go:reseed":                        "the project layer file",
	"init_layer_stage.go:seed":                          "the project layer file",
	"init_layer_stage.go:Verify":                        "the project layer file",
	"init_layer_stage.go:writeRigor":                    "the project layer file",
	"init_layer_stage.go:writeShell":                    "the project layer file",
	"orchestrator_install.go:removeUnit":                "the service unit file",
	"orchestrator_install.go:unitTextOnDisk":            "the service unit file",
	"orchestrator_install.go:writeUnit":                 "the service unit file",
	"orchestrator_state.go:readOrchestratorBriefCache":  "the brief cache",
	"restore.go:anchor":                                 "restores a backup of the half the person chose",
	"restore.go:restoreSteps":                           "re-reads the half the person chose, for putConfigBack, once its keys are renamed",
	"update_rename_profiles.go:filesToRename":           "reads the project half as written, to rename one key; steers nothing",
	"update_rename_profiles.go:renameThisMachinesFiles": "writes that half back with the key renamed; the rest stays as written",
	"restore.go:putConfigBack":                          "restores a backup of the halves the person chose",
	"restore.go:restorePreflight":                       "reads each half as the backup holds it",
	"reviewspec.go:launchSpecFromFile":                  "a spec file",
	"rigor.go:rigorCreateLayerFile":                     "the project layer file",
	"rigor.go:rigorDiscardCreatedLayer":                 "the project layer file",
	"settings_set.go:settingsResolveTarget":             "the project layer file",
	"setup_answers.go:readSetupAnswers":                 "an answers file",
	"troubleshoot.go:troubleshootWriteReport":           "a report file",
	"update_layer_routing.go:stripTheLocalLayerFile":    "the project layer file",
	"update_retired_auth_file.go:removeRetiredAuthKey":  "the repository's fugaro.yaml",
	"workspace_state.go:LastSaved":                      "the workspace state file",
	"workspace_state.go:Save":                           "the workspace state file",
}
