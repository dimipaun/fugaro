package plugin_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/cli"
)

func TestOnboardingTextNamesOnlyRealCommandsAndFlags(t *testing.T) {
	onlyRealCommands(t, cli.OnboardingText("new@example.com", "acme", "acme-fugaro", true, true), "fugaro project join", "fugaro accounts add", "fugaro watch")
	onlyRealCommands(t, cli.SignInText("new@example.com", "acme", "https://join.fugaro.dev/#e30", time.Now(), true, true), "fugaro login", "fugaro accounts add", "fugaro watch")
}

func onlyRealCommands(t *testing.T, text string, want ...string) {
	t.Helper()
	ci := newCommandIndex()
	f := &skillFile{path: "onboarding instructions"}
	var named []string
	for i, line := range strings.Split(text, "\n") {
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
	if !slices.Equal(named, want) {
		t.Errorf("the message runs %v, want %v", named, want)
	}
}
