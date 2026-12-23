package cli

//fugaro:labels unplaced

import (
	"os"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/configmerge"
)

// A job image older than the key decodes the published layer strictly and
// refuses it whole, so no form of the key is ever written there.
func TestPublishedLayerNeverHoldsCraftMaxOutput(t *testing.T) {
	r := newLayerMergeRig(t)
	ours := strings.Replace(testProjectLayer, testProjectLayerAgent,
		"  agent: { "+testProjectLayerRoles+", crafts: {coder: {max_output_tokens: 1000}} }\n"+
			"  engines: {e: {crafts: {coder: {model: claude-opus-5-5, max_output_tokens: 2000}, review: {max_output_tokens: 3000}}}}\n", 1)
	_, l, _, err := r.publish(t, ours, configmerge.Resolution{}, false)
	if err != nil {
		t.Fatal(err)
	}
	file, err := os.ReadFile(r.file)
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"published": r.bucketText(t), "copied": string(l.Raw), "local": string(file)} {
		if strings.Contains(text, "max_output_tokens") || !strings.Contains(text, "claude-opus-5-5") {
			t.Errorf("%s:\n%s", name, text)
		}
	}
	if string(file) != r.bucketText(t) {
		t.Error("the local file differs from the published layer")
	}
}

func TestPublishAddingOnlyCraftMaxOutputChangesNoExecutable(t *testing.T) {
	r := newLayerMergeRig(t)
	folded := strings.Replace(testProjectLayer, "commands: { build: sh build.sh, test: sh test.sh }",
		"commands:\n      build: sh build.sh\n      test: >\n        sh test.sh\n          --continued\n        --end", 1)
	if _, _, _, err := r.publish(t, folded, configmerge.Resolution{}, true); err != nil {
		t.Fatal(err)
	}
	ours := strings.Replace(folded, testProjectLayerAgent,
		"  agent: { "+testProjectLayerRoles+", crafts: {coder: {max_output_tokens: 1000}} }\n", 1)
	out, _, _, err := r.publish(t, ours, configmerge.Resolution{}, false)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "EXECUTABLE") || !strings.Contains(r.bucketText(t), "  --continued\n") {
		t.Errorf("output:\n%s\npublished:\n%s", out, r.bucketText(t))
	}
}
