package cli

//fugaro:labels project

import (
	"strings"
	"testing"
)

// builtFrom is enrolRigLocal with the default entry built from the Dockerfile
// of repo, as a new project's tools-repo entry is (#6116).
func builtFrom(repo string) string {
	return strings.Replace(enrolRigLocal, "- name: team\n      default: true\n      source: { kind: inline, inline: \"FROM scratch\\n\" }",
		"- name: team\n      default: true\n      source: { kind: dockerfile, repo: "+repo+", path: Dockerfile }", 1)
}

func TestReposAddEnrolsTheSourceOfAnUnbuiltEntry(t *testing.T) {
	r := enrolRigOver(t, builtFrom("Owner/Repo-B"))
	enrolRecords(t)
	out, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err != nil || strings.Contains(out, "not built yet") {
		t.Fatalf("err = %v, want the enrolment to go ahead\n%s", err, out)
	}
}

func TestReposAddStillRefusesAnotherRepositorysUnbuiltEntry(t *testing.T) {
	r := enrolRigOver(t, builtFrom("owner/tools"))
	enrolRecords(t)
	_, _, err := r.enrol(t, enrolRepo, "--no-apply")
	if err == nil || !strings.Contains(err.Error(), "image build team") {
		t.Fatalf("err = %v, want the refusal naming `image build team`", err)
	}
}

func TestReposAddBulkEnrolsTheSourceOfAnUnbuiltEntry(t *testing.T) {
	w := newBulkWorldOver(t, builtFrom("owner/repo-b"), "github/owner/repo-b", "github/owner/repo-c")
	enrolRecords(t)
	out, errOut, _ := w.bulk(t, "github/owner/repo-b", "github/owner/repo-c")
	if !strings.Contains(out, "github/owner/repo-b: done: enrolled") {
		t.Errorf("the source repository was not enrolled:\n%s%s", out, errOut)
	}
	if !strings.Contains(out, "github/owner/repo-c: skipped: "+bulkUnbuiltDetail("team")) {
		t.Errorf("another repository on the unbuilt entry was not skipped:\n%s%s", out, errOut)
	}
}
