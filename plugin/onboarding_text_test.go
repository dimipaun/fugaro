package plugin_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/cli"
)

func TestOnboardingTextNamesOnlyRealCommandsAndFlags(t *testing.T) {
	ci := newCommandIndex()
	f := &skillFile{path: "onboarding instructions"}
	var named []string
	for i, line := range strings.Split(cli.OnboardingText("new@example.com", "acme", "acme-fugaro", true, true), "\n") {
		// A command is indented alone; the prose and brew's formula name fugaro too.
		if !strings.HasPrefix(line, "   fugaro ") {
			continue
		}
		for _, c := range ci.commands(line) {
			for _, v := range ci.checkCommand(f, i+1, line, c) {
				t.Error(v)
			}
			named = append(named, c.path)
		}
	}
	if want := []string{"fugaro project join", "fugaro accounts add", "fugaro watch"}; !slices.Equal(named, want) {
		t.Errorf("the message runs %v, want %v", named, want)
	}
}
