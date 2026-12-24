package cli

//fugaro:labels sharedcfg,layer,config

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
)

func TestApplyNamesAnUnpublishedLayer(t *testing.T) {
	_, b := newCfgMachines(t)
	if out, err := b.run("apply"); err != nil || strings.Contains(out, "unpublished") {
		t.Fatalf("a published layer: %v\n%s", err, out)
	}
	b.writeLayer(belongOf(layerWithRounds("2")))
	for _, args := range [][]string{{"apply"}, {"apply", "--status"}} {
		out, err := b.run(args...)
		want := "The layer has unpublished changes: fugaro config publish\n"
		if err != nil || !strings.Contains(out, "Nothing to apply.") || !strings.Contains(out, want) {
			t.Errorf("%v = %v\n%s, want %q", args, err, out, want)
		}
	}
}

func TestApplyStatusJSONCarriesUnpublished(t *testing.T) {
	_, b := newCfgMachines(t)
	b.writeLayer(belongOf(layerWithRounds("2")))
	b.edit("max_parallel: 20", "max_parallel: 25")
	out, err := b.run("apply", "--status", "--json")
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Unpublished []string `json:"unpublished"`
		Unread      string   `json:"unpublished_unread"`
	}
	if err := json.Unmarshal([]byte(out), &doc); err != nil || strings.Join(doc.Unpublished, ",") != "layer,project" || doc.Unread != "" {
		t.Errorf("document = %+v, %v\n%s", doc, err, out)
	}
	b.writeLayer(belongLayer())
	if out, _ := b.run("apply", "--status", "--json"); strings.Contains(out, `"unpublished":`) && !strings.Contains(out, `"project"`) {
		t.Errorf("a published layer is still named:\n%s", out)
	}
}

func TestApplyExecutableDiffNamesTheFlag(t *testing.T) {
	_, b := newCfgMachines(t)
	b.writeLayer(strings.Replace(belongLayer(), "test: sh test.sh", "test: sh other.sh", 1))
	out, err := b.run("apply", "--status")
	if err != nil || !strings.Contains(out, "fugaro config publish --executable-changes\n") {
		t.Errorf("an executable diff = %v\n%s, want the flag named", err, out)
	}
}

func TestApplyUnpublishedReadFailureSaysItsCause(t *testing.T) {
	_, b := newCfgMachines(t)
	old := sharedBucketOpener
	sharedBucketOpener = func(context.Context, string) (*blobx.Bucket, error) {
		return nil, errors.New("the bucket is unreachable")
	}
	t.Cleanup(func() { sharedBucketOpener = old })
	out, err := b.run("apply", "--status")
	if err != nil || !strings.Contains(out, "Could not check for unpublished config: ") || !strings.Contains(out, "unreachable") {
		t.Errorf("text = %v\n%s", err, out)
	}
	out, _ = b.run("apply", "--status", "--json")
	if !strings.Contains(out, `"unpublished_unread": "`) || !strings.Contains(out, "unreachable") {
		t.Errorf("json:\n%s", out)
	}
}

func TestApplySaysAnInvalidWorkingCopy(t *testing.T) {
	_, b := newCfgMachines(t)
	b.writeLayer(belongLayer() + "bogus_" + strings.Repeat("k", 200) + ": 1\n")
	for _, args := range [][]string{{"apply"}, {"apply", "--status"}} {
		out, err := b.run(args...)
		_, line, found := strings.Cut(out, "Could not check for unpublished config: fix project-repos.yaml, it is invalid: ")
		line, _, _ = strings.Cut(line, "\n")
		if err != nil || !found || len("Could not check for unpublished config: fix project-repos.yaml, it is invalid: "+line) >= 140 {
			t.Errorf("%v = %v\n%s", args, err, out)
		}
	}
}
