package cli

//fugaro:labels models

import (
	"os"
	"strings"
	"testing"
)

// screenHasLine is whether out has a line that is exactly want.
func screenHasLine(out, want string) bool {
	for _, l := range strings.Split(out, "\n") {
		if strings.TrimSpace(l) == want {
			return true
		}
	}
	return false
}

func TestModelsUseWhatIsShort(t *testing.T) {
	modelsUseProjectHome(t, modelsUseLayerCommented)
	out, _, err := execute(t, "models", "use", "coder", "deepseek/deepseek-v4-pro")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "coder → deepseek/deepseek-v4-pro"
	if !screenHasLine(out, want) {
		t.Errorf("the screen has no line %q:\n%s", want, out)
	}
	if strings.Contains(out, "project layer") || strings.Contains(out, "backup at") {
		t.Errorf("the screen carries a layer name or a backup line:\n%s", out)
	}
}

func TestModelsProviderSetWhatNamesTheValues(t *testing.T) {
	modelsWriteHome(t)
	out, _, err := execute(t, "models", "provider", "set", "openrouter", "--price-policy", "cheapest", "--auth", "x-api-key", "--secret", "openrouter-rotated-key")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "providers.openrouter: auth → x-api-key, secret → openrouter-rotated-key, price_policy → cheapest"
	if !screenHasLine(out, want) {
		t.Errorf("the screen has no line %q:\n%s", want, out)
	}
}

func TestModelsPriceSetWhatNamesTheNewPrice(t *testing.T) {
	modelsWriteHome(t)
	out, _, err := execute(t, "models", "price", "set", "vendor/model-x", "--input-per-m", "0.5")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	want := "model_prices.vendor/model-x: input_per_m → 0.5"
	if !screenHasLine(out, want) {
		t.Errorf("the screen has no line %q:\n%s", want, out)
	}
}

func TestModelsProviderRmLogsTheBackupLine(t *testing.T) {
	modelsWriteHome(t)
	out, _, err := execute(t, "models", "provider", "rm", "openrouter")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "backup at") {
		t.Errorf("the backup line is on the screen:\n%s", out)
	}
}

func TestModelsProviderWideningShowsItsValueOnScreenAndInTheRefusal(t *testing.T) {
	modelsWriteHome(t)
	out, _, err := execute(t, "models", "provider", "set", "openrouter", "--route-fee-pct", "9")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !screenHasLine(out, "providers.openrouter: route_fee_pct → 9") {
		t.Errorf("the widening's screen lacks its value:\n%s", out)
	}

	t.Setenv("CLAUDECODE", "1")
	_, _, err = execute(t, "models", "provider", "set", "openrouter", "--route-fee-pct", "11")
	if err == nil || !strings.Contains(err.Error(), "route_fee_pct → 11") {
		t.Errorf("the agent refusal does not quote the value: %v", err)
	}
}

func TestSettingsWriteFailureEmptiesTheCollector(t *testing.T) {
	path, lc := settingsLinesFixture(t, "a: 1\n")
	if err := os.WriteFile(path, []byte("a: 9\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := NewRootCmd()
	var out strings.Builder
	cmd.SetOut(&out)
	var details []string
	err := applySettingsEdit(cmd, lc, settingsEdit{
		Path: path, Old: []byte("a: 1\n"), New: []byte("a: 2\n"), What: "a → 2", Collect: &details,
	})
	if err == nil {
		t.Fatal("the stale write was not refused")
	}
	if len(details) != 0 || strings.Count(out.String(), "+ a: 2") != 1 {
		t.Errorf("printed %d times, collector %q: a caller would print the lines again", strings.Count(out.String(), "+ a: 2"), details)
	}
}
