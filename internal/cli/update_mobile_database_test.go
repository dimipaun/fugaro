package cli

//fugaro:labels update

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/budget/rules"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/infra/tf"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const mobileDatabaseRow = "google_project_iam_member.mobile_database"

// mobileOnThePreviousRelease is an installation whose public service runs image as the
// release before this one left it: with the database role, no web API key of its own,
// and the rules of generation 14.
func mobileOnThePreviousRelease(t *testing.T, r *imagesRig, image string) {
	t.Helper()
	r.db.SetRules([]byte(readRepoFile(t, "internal/budget/rules/testdata/rules.generation14.json")))
	r.db.Set(projectpolicy.PathRulesMarker(), 14)
	recordMobileService(t, r, true)
	mobileRunning(t, r, image, append([]string{mobileDatabaseRow}, mobileWhole...)...)
	state := r.script["show -json@installation"].(map[string]any)
	state["stdout"] = strings.Replace(state["stdout"].(string), `{"name":"`+envFirebaseAPIKey+`","value":"`+fpAPIKey+`"},`, "", 1)
	servePublicly(r)
	r.save(t)
	planDeletesTheRole(t, r)
}

// planDeletesTheRole makes every plan of a document that does not keep the role delete
// it, as terraform does while its state holds it, and logs each such plan's apply.
func planDeletesTheRole(t *testing.T, r *imagesRig) {
	t.Helper()
	path := filepath.Join(r.dir, "bin", "terraform")
	old, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	plan := filepath.Join(r.dir, "drop.json")
	if err := os.WriteFile(plan, []byte(planJSON(t, planChange{"address": infra.MobileDatabaseAddress, "type": "google_project_iam_member", "mode": "managed",
		"change": map[string]any{"actions": []string{"delete"}, "after": nil, "before": map[string]any{"project": initProject,
			"role": "projects/" + initProject + "/roles/fugaroCredentialsDatabase", "member": "serviceAccount:" + mobileTestAccount}}})), 0o600); err != nil {
		t.Fatal(err)
	}
	lines := strings.SplitN(string(old), "\n", 2)
	wrap := `if [ "$(basename "$(pwd)")" = installation ] && [ ! -f '` + r.dir + `/dropped' ] && [ -f ` + infra.VarsFile + ` ] && ! grep -q mobile_database_kept ` + infra.VarsFile + `; then
for last; do :; done
if [ "$1" = show ] && [ "${last#-}" = "$last" ]; then cat '` + plan + `'; exit 0; fi
if [ "$1" = plan ]; then for a; do case "$a" in -out=*) echo fake > "${a#-out=}";; esac; done; exit 2; fi
if [ "$1" = apply ]; then touch '` + r.dir + `/dropped'; fi
fi
`
	if err := os.WriteFile(path, []byte(lines[0]+"\n"+wrap+lines[1]), 0o755); err != nil {
		t.Fatal(err)
	}
}

// roleDropped reports whether an apply took the role away since planDeletesTheRole.
func roleDropped(t *testing.T, r *imagesRig) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(r.dir, "dropped"))
	return err == nil
}

// reached is the mark the revision the fake serves leaves once it signed in.
func reached(r *imagesRig) {
	r.db.Set(credsvc.MobileReachPath("rev-0"), map[string]any{"expires_at": time.Now().Add(time.Hour).UTC().Format(time.RFC3339)})
}

// One plain update from the previous release: the rules that know the public service
// first, then its new revision, then its database role goes, with a run in flight and a
// paired phone left alone.
func TestUpdateTakesTheDatabaseRoleFromThePublicService(t *testing.T) {
	r := mobileConvergeRig(t)
	mobileOnThePreviousRelease(t, r.imagesRig, oldCredentialsRef(convergePrev))
	r.run.SetServiceImages(tf.MobileServiceName, r.credentialsRef())
	reached(r.imagesRig)
	r.db.Set(rules.PathDevices+"/m~phone", map[string]any{"name": "Pixel", "email": "a@example.com", "role": "admin"})
	run := startRunInFlight(t, r)
	applies := r.captureApplies(t)

	out := convergeOn(t, r, []string{"policy-rules-skew", "repo-plugin-pin"})

	if !roleDropped(t, r.imagesRig) || !strings.Contains(out, "took the database role away from the mobile service") {
		t.Fatalf("the public service still holds the database role:\n%s", out)
	}
	docs := capturedApplies(t, applies, "installation")
	kept := slices.IndexFunc(docs, func(d map[string]any) bool { return d["mobile_database_kept"] == nil })
	if kept != len(docs)-1 {
		t.Errorf("apply %d of %d was the first without the role, want the last", kept+1, len(docs))
	}
	config, _ := docs[max(0, len(docs)-2)]["mobile_service_config"].(map[string]any)
	if config["firebase_api_key"] != fpAPIKey || config["image"] != r.credentialsRef() {
		t.Errorf("the apply before it runs the service with %v", config)
	}
	if r.db.Value(rules.PathDevices+"/m~phone") == nil {
		t.Error("the update removed a paired phone")
	}
	run.laterWrites(t, r)
}

// The role stays, with its cause, until what serves is this release's revision and that
// revision reached the database without it. An update that stopped in between is
// finished by the next, and the one after that changes nothing.
func TestUpdateKeepsTheDatabaseRoleUntilTheNewRevisionIsProven(t *testing.T) {
	r := mobileRig(t)
	mobileOnThePreviousRelease(t, r, oldCredentialsRef(convergePrev))
	r.run.SetServiceImages(tf.MobileServiceName, oldCredentialsRef(convergePrev))
	// The old revision cannot have left one; a mark is no proof for another image.
	reached(r)
	path := filepath.Join(r.dir, "bin", "terraform")
	working, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	stop := "\nif [ \"$1\" = apply ] && grep -q firebase_api_key " + infra.VarsFile + " 2>/dev/null; then echo 'Error: the revision did not start' >&2; exit 1; fi\n"
	if err := os.WriteFile(path, []byte(strings.Replace(string(working), "\n", stop, 1)), 0o755); err != nil {
		t.Fatal(err)
	}
	keeps := func(why string) {
		t.Helper()
		out := mobileUpdate(t)
		if roleDropped(t, r) || !strings.Contains(out, "the public service keeps its database role: "+why) {
			t.Fatalf("want the role kept for %q:\n%s", why, out)
		}
	}
	keeps("the public service still runs its earlier image")
	if err := os.WriteFile(path, working, 0o755); err != nil {
		t.Fatal(err)
	}
	keeps("the public service still runs its earlier image")
	if r.tfvars(t)["mobile_database_kept"] != true {
		t.Error("this machine's tfvars do not keep the role")
	}
	r.run.SetServiceImages(tf.MobileServiceName, r.credentialsRef())
	r.db.Set(credsvc.MobileReachPath("rev-0"), nil)
	keeps("revision rev-0 has not reached the database")

	// What that update applied is what the state holds from here on.
	attempt := ""
	if n, ok := r.tfvars(t)["mobile_service_config"].(map[string]any)["attempt"]; ok {
		attempt = fmt.Sprint(n)
	}
	mobileRunningAsWritten(t, r, attempt)
	whole := r.script["show -json@installation"].(map[string]any)["stdout"].(string)
	r.script["show -json@installation"] = map[string]any{"stdout": strings.Replace(whole, `"resources":[`, `"resources":[{"address":"`+infra.MobileDatabaseAddress+`"},`, 1)}
	r.save(t)

	reached(r)
	if out := mobileUpdate(t); !roleDropped(t, r) {
		t.Fatalf("the proven revision kept the role:\n%s", out)
	}
	mobileRunningAsWritten(t, r, attempt)
	doc := r.tfvars(t)
	if doc["mobile_database_kept"] != nil {
		t.Error("this machine's tfvars still keep the role")
	}
	if out := mobileUpdate(t); !reflect.DeepEqual(r.tfvars(t), doc) || strings.Contains(out, "(the mobile service") {
		t.Errorf("the next update changed something:\n%v\n%v\n%s", doc, r.tfvars(t), out)
	}
}

// Under rules that do not know the public service's identity its new revision would not
// start, so an update whose rules were refused leaves the one that serves as it is.
func TestUpdateMobileWaitsForTheRulesThatKnowIt(t *testing.T) {
	r := mobileRig(t)
	mobileOnThePreviousRelease(t, r, oldCredentialsRef(convergePrev))
	r.run.SetServiceImages(tf.MobileServiceName, oldCredentialsRef(convergePrev))
	r.db.DenyRules(100)
	out, errOut, err := executeStdin(t, "", "update", "--firebase-project", fpID)
	if err == nil {
		t.Errorf("the update passed over refused rules:\n%s%s", out, errOut)
	}
	config, _ := r.tfvars(t)["mobile_service_config"].(map[string]any)
	if config["firebase_api_key"] != nil || roleDropped(t, r) {
		t.Errorf("the service was moved to %v (role dropped: %v):\n%s%s", config, roleDropped(t, r), out, errOut)
	}
}
