package redact

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestDetectNamesPatternNotText: each finding names its pattern and line and
// never the matched text; placeholders a document spells are not findings.
func TestDetectNamesPatternNotText(t *testing.T) {
	gh := fake("gh", "p_", strings.Repeat("A1b2", 9))
	key := fake("-----BEGIN ", "RSA PRIVATE KEY-----\nMIIx\n-----END ", "RSA PRIVATE KEY-----")
	text := "# Lint\nuse $GITHUB_TOKEN here\ntoken: " + gh + "\n" + key + "\nAuthorization: Bearer <token>\n"
	got := Detect(text)
	want := []Match{{"GitHub token", 3}, {"private key", 4}}
	if !slices.Equal(got, want) {
		t.Fatalf("Detect = %+v, want %+v", got, want)
	}
	if s := fmt.Sprintf("%+v", got); strings.Contains(s, gh[4:]) || strings.Contains(s, "MIIx") {
		t.Fatalf("a finding carries the matched text: %s", s)
	}
	if got := Detect("nothing here\nsk-short\n"); len(got) != 0 {
		t.Fatalf("plain text: %+v", got)
	}
}

func TestDetectNamesEveryShape(t *testing.T) {
	if len(tokenShapeNames) != len(tokenShapes) {
		t.Fatalf("%d names for %d token shapes", len(tokenShapeNames), len(tokenShapes))
	}
}
