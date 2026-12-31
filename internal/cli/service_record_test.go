package cli

//fugaro:labels service,config

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/gcpfake"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

func projNaming(address string) string {
	return projProjectKeys + "credentials_service:\n    url: " + address + "\n"
}

// recordRig is a machine whose file names no service, over an installation
// whose own service, if it runs one, answers on own.
func recordRig(t *testing.T, own string) *pubRig {
	t.Helper()
	noAgentSession(t)
	run := gcpfake.NewRun(t)
	if own != "" {
		run.AddServiceURI(infra.CredentialsServiceName, own)
	}
	r := newPubRig(t, projProjectKeys)
	local := "user: me@example.com\nendpoints:\n    no_auth: true\n    run: " + run.URL + "\n"
	if err := os.WriteFile(localcfg.LocalHalfPath(r.path), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	r.mustPublish()
	return r
}

// TestAForeignAddressIsNotRecorded: every command that makes the published
// document this machine's file refuses an address that is not the
// installation's own, and writes neither the file nor the bucket.
func TestAForeignAddressIsNotRecorded(t *testing.T) {
	for name, own := range map[string]string{"another service": fenceOwnAddress, "no service": ""} {
		t.Run(name, func(t *testing.T) {
			r := recordRig(t, own)
			good := r.lc().ProjectConfigGeneration
			r.put(projNaming(fenceForgedAddress))
			_, foreign := r.object()
			before, versions := r.projectBytes(), r.versions()
			unchanged := func(what string, err error) {
				t.Helper()
				if err == nil || !strings.Contains(err.Error(), "999999999999") || ExitCode(err) != ExitUserError {
					t.Errorf("%s = %v, want the address refused by name", what, err)
				}
				if !bytes.Equal(r.projectBytes(), before) || r.versions() != versions {
					t.Errorf("%s wrote the file or the bucket", what)
				}
			}
			fix := func(what string, err error) {
				t.Helper()
				if err != nil && !strings.HasSuffix(err.Error(), "; run fugaro config rollback "+good) {
					t.Errorf("%s = %v, want it to name the rollback to %s", what, err, good)
				}
			}
			_, _, err := execute(t, "config", "pull")
			unchanged("a pull", err)
			fix("a pull", err)
			_, err = r.publish(projectPublishOptions{})
			unchanged("a publish that merges it", err)
			fix("a publish", err)
			dry := func(due bool) {
				t.Helper()
				res, err := r.publish(projectPublishOptions{DryRun: true})
				if err != nil || res.Pending != due {
					t.Errorf("the dry run = %v, a write due %t, want %t", err, res.Pending, due)
				}
				unchanged("a dry run", res.Refused)
				fix("a dry run", res.Refused)
			}
			dry(false)
			setConfigJoined(t, r.path, func(s string) string { return strings.Replace(s, "max_parallel: 20", "max_parallel: 9", 1) })
			before = r.projectBytes()
			dry(true)
			r.put(projProjectKeys)
			versions = r.versions()
			_, _, err = execute(t, "config", "rollback", itoa64(foreign), "--document", "project")
			unchanged("a rollback to it", err)

			r.put(projNaming(fenceForgedAddress))
			if _, _, err := execute(t, "config", "rollback", good); err != nil {
				t.Fatalf("the rollback the refusal names = %v", err)
			}
			if _, err := r.publish(projectPublishOptions{}); err != nil {
				t.Errorf("a publish after that rollback = %v", err)
			}
		})
	}
}

// TestTheOwnAddressIsRecorded: the installation's own address lands, and one the
// file already holds is not asked about.
func TestTheOwnAddressIsRecorded(t *testing.T) {
	r := recordRig(t, fenceOwnAddress)
	r.put(projNaming(fenceOwnAddress))
	if _, _, err := execute(t, "config", "pull"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(r.projectBytes()), fenceOwnAddress) {
		t.Errorf("the pull did not record the address:\n%s", r.projectBytes())
	}

	r = recordRig(t, "")
	if err := os.WriteFile(r.path, []byte(projNaming(fenceOwnAddress)), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.publish(projectPublishOptions{}); err != nil {
		t.Errorf("a publish of the file's own address = %v, want no check", err)
	}
}

// TestAnUnreadableServiceIsANoteOnAPull: a person who may not read the service
// is told, and the pull goes on.
func TestAnUnreadableServiceIsANoteOnAPull(t *testing.T) {
	r := recordRig(t, fenceOwnAddress)
	denied := fenceAPIServer(t, 403, "denied")
	local := "user: me@example.com\nproject_config_generation: \"" + r.lc().ProjectConfigGeneration + "\"\nendpoints:\n    no_auth: true\n    run: " + denied + "\n"
	if err := os.WriteFile(localcfg.LocalHalfPath(r.path), []byte(local), 0o600); err != nil {
		t.Fatal(err)
	}
	r.put(projNaming(fenceOwnAddress))
	out, errOut, err := execute(t, "config", "pull")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(errOut, "was not checked") || strings.Contains(out, "was not checked") {
		t.Errorf("stderr = %q, stdout = %q, want the note on stderr", errOut, out)
	}
	if strings.Contains(errOut, "note:") {
		t.Errorf("stderr = %q, want no prefix of the note's own", errOut)
	}
	if !strings.Contains(string(r.projectBytes()), fenceOwnAddress) {
		t.Error("the pull recorded nothing")
	}
}

// TestUpdatePredictsTheRefusedAddress: the policy stage's check names the refusal a
// publish would meet and the repair, and is owed only where it publishes anyway.
func TestUpdatePredictsTheRefusedAddress(t *testing.T) {
	r := recordRig(t, fenceOwnAddress)
	naming := func(address string) string {
		return projNaming(address) + "budget: { mode: observe, per_run_usd: 5, firebase_project: fugaro-belong, rtdb_url: \"https://fugaro-belong-default-rtdb.firebaseio.com\", token_signer: fugaro-token-signer@fugaro-belong.iam.gserviceaccount.com }\n"
	}
	r.put(naming(fenceOwnAddress))
	if _, _, err := execute(t, "config", "pull"); err != nil {
		t.Fatal(err)
	}
	fix := "; run fugaro config rollback " + r.lc().ProjectConfigGeneration
	r.put(naming(fenceForgedAddress))
	check := func(what string, planOnly bool, m *policyMigration, want initflow.State, predicted bool) {
		t.Helper()
		s := &policyMigrateStage{e: &initEngine{lc: r.lc(), r: &initRun{o: &initOptions{planOnly: planOnly}}}, planned: true, published: true, m: m}
		st, err := s.Check(t.Context())
		if err != nil || st.State != want || strings.HasSuffix(st.Detail, fix) != predicted {
			t.Errorf("%s = %+v, %v, want %s, predicted %t", what, st, err, want, predicted)
		}
	}
	moving := &enginesMoveStage{e: &initEngine{lc: r.lc(), r: &initRun{o: &initOptions{}}}}
	if _, got, _, _ := moving.mergeRefusal(t.Context(), r.lc()); got != fix {
		t.Errorf("the engines' move reads the fix %q, want %q", got, fix)
	}
	owed := &policyMigration{lc: r.lc()}
	check("nothing due", false, nil, initflow.Done, false)
	check("nothing due, a plan", true, nil, initflow.Done, false)
	check("the node due, a plan", true, owed, initflow.Todo, true)
	check("the node due", false, owed, initflow.Todo, false)
	setConfigJoined(t, r.path, func(s string) string { return strings.Replace(s, "max_parallel: 20", "max_parallel: 9", 1) })
	check("the document due", false, nil, initflow.Todo, true)
	check("the document due, a plan", true, nil, initflow.Todo, true)
}

// TestTheRollbackNamedLosesNoPublish: a rollback replaces the whole document, so
// one past a teammate's publish is not named.
func TestTheRollbackNamedLosesNoPublish(t *testing.T) {
	r := recordRig(t, fenceOwnAddress)
	r.put(strings.Replace(projProjectKeys, "max_parallel: 20", "max_parallel: 9", 1))
	r.put(strings.Replace(projNaming(fenceForgedAddress), "max_parallel: 20", "max_parallel: 9", 1))
	_, _, err := execute(t, "config", "pull")
	if err == nil || !strings.Contains(err.Error(), "fugaro config history") || strings.Contains(err.Error(), r.lc().ProjectConfigGeneration) {
		t.Errorf("the pull = %v, want it to send to the history", err)
	}
}

// TestUpdateGoesOnPastAForeignPublishedAddress: with nothing to publish, another
// address in the published document stops no stage of a converged installation.
func TestUpdateGoesOnPastAForeignPublishedAddress(t *testing.T) {
	p := new052Rig(t)
	convergeOn(t, p.convergeRig, nil)
	doc, good, err := p.b.ReadMaxStrict(t.Context(), infra.ProjectConfigObject, projectConfigMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	p.put(t, infra.ProjectConfigObject, string(doc)+"credentials_service:\n    url: "+fenceForgedAddress+"\n")
	out, errOut, err := executeStdin(t, "", "update")
	all := out + errOut + updateLogs(t)
	if err != nil || strings.Contains(all, "steps not run") {
		t.Errorf("the update stopped: %v\n%s", err, all)
	}
	if !strings.Contains(all, "Warning: could not publish the shared config: ") || !strings.Contains(all, "; run fugaro config rollback "+itoa64(good)) {
		t.Errorf("no warning names the rollback to %d:\n%s", good, all)
	}
}
