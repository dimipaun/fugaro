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
			res, err := r.publish(projectPublishOptions{DryRun: true})
			unchanged("a dry run of that publish", err)
			fix("a dry run", err)
			if !res.Pending {
				t.Error("the dry run says no write is due")
			}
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

// TestUpdatePredictsTheRefusedAddress: the policy stage's check names the refusal
// its publish would meet, and the repair.
func TestUpdatePredictsTheRefusedAddress(t *testing.T) {
	r := recordRig(t, fenceOwnAddress)
	naming := func(address string) string {
		return projNaming(address) + "budget: { mode: observe, per_run_usd: 5, firebase_project: fugaro-belong, rtdb_url: \"https://fugaro-belong-default-rtdb.firebaseio.com\", token_signer: fugaro-token-signer@fugaro-belong.iam.gserviceaccount.com }\n"
	}
	r.put(naming(fenceOwnAddress))
	if _, _, err := execute(t, "config", "pull"); err != nil {
		t.Fatal(err)
	}
	good := r.lc().ProjectConfigGeneration
	r.put(naming(fenceForgedAddress))
	s := &policyMigrateStage{e: &initEngine{lc: r.lc(), r: &initRun{o: &initOptions{}}}, planned: true, published: true}
	st, err := s.Check(t.Context())
	if err != nil || st.State != initflow.Todo || !strings.HasSuffix(st.Detail, "; run fugaro config rollback "+good) {
		t.Errorf("the check = %+v, %v, want the rollback to %s", st, err, good)
	}
}
