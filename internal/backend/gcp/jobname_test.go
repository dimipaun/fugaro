package gcp

import (
	"strings"
	"testing"
)

// The profile job's name (C-JOBNAME, F1 and F13) is
// fugaro-p-<profile>-<entry>: fugaro-p-standard-base-cd48e4276865 for the
// fixture policy's standard profile on the catalog's default entry. It has the
// three properties of any job name —
// stable, a Cloud Run name, and one whose readable part is a prefix of the
// pair — and the one F13 adds: the entry is in the name, so two entries of one
// profile are two jobs.
//
// It has no inverse, as the triple's name has none: the name is written from a
// (profile, entry) the policy and the project layer's mapping hold and matched
// by computing it, never parsed.
func TestProfileJobNameCarriesEntry(t *testing.T) {
	// The exact bytes of one name: this is the contract the launcher, the
	// runner and the installer compute, and it must never change once a job
	// carries it.
	if got, want := ProfileJobName("standard", "base"), "fugaro-p-standard-base-cd48e4276865"; got != want {
		t.Errorf("ProfileJobName(%q, %q) = %q, want %q", "standard", "base", got, want)
	}

	pairs := []struct{ profile, entry string }{
		{"standard", "base"}, // the catalog's default entry (D2305)
		{"standard", "go"},
		{"heavy", "my-app"},
		{"a-hyphenated-profile", "base"},
		{strings.Repeat("p", 40), "base"},     // the readable part truncates
		{"standard", strings.Repeat("e", 60)}, // the entry truncates too
		{"p-standard", "base"},                // confusable with the prefix
		{"standard", "standard"},              // the entry repeats the profile
		{"standard", "base-base"},             // confusable with the default
		{"acme/my.app_x", "base"},             // a value outside Cloud Run's charset
	}
	seen := map[string]string{}
	for _, p := range pairs {
		name := ProfileJobName(p.profile, p.entry)
		if got := ProfileJobName(p.profile, p.entry); got != name {
			t.Errorf("ProfileJobName(%q, %q) is not stable: %q then %q", p.profile, p.entry, name, got)
		}
		if !jobNameRE.MatchString(name) {
			t.Errorf("ProfileJobName(%q, %q) = %q, which is not a Cloud Run job name", p.profile, p.entry, name)
		}
		if !strings.HasPrefix(name, "fugaro-p-") {
			t.Errorf("ProfileJobName(%q, %q) = %q, which does not carry the project prefix", p.profile, p.entry, name)
		}
		if strings.Contains(name, "--") {
			t.Errorf("ProfileJobName(%q, %q) = %q, which has an empty segment", p.profile, p.entry, name)
		}
		// The readable part is a prefix of the pair as written (never a
		// rewording), and the entry is in it whenever the pair fits the name's
		// budget: that is the whole of F13.
		want := sanitize("fugaro-p-" + p.profile + "-" + p.entry)
		stem := strings.TrimSuffix(name, name[len(name)-1-jobHashHex:])
		if !strings.HasPrefix(want, stem) || stem == "fugaro-p-" {
			t.Errorf("ProfileJobName(%q, %q) = %q: the readable part %q is not a prefix of %q", p.profile, p.entry, name, stem, want)
		}
		if len(want) <= maxJobName-1-jobHashHex {
			if stem != want {
				t.Errorf("ProfileJobName(%q, %q) = %q: %q fits, so nothing should be truncated", p.profile, p.entry, name, want)
			}
			entry := sanitize(p.entry)
			if entry != "" && !strings.HasSuffix(stem, entry) {
				t.Errorf("ProfileJobName(%q, %q) = %q: the readable part %q does not end in the entry %q", p.profile, p.entry, name, stem, entry)
			}
		}
		if prev, dup := seen[name]; dup {
			t.Errorf("%q is the name of two pairs: %v", name, prev)
		}
		seen[name] = p.profile + "/" + p.entry
	}

	// Two entries of one profile are two jobs, and the default entry is one of
	// them rather than a name of its own (F13): this is what an entry-less
	// fugaro-p-<profile> would collapse.
	for _, profile := range []string{"standard", "heavy"} {
		if ProfileJobName(profile, "base") == ProfileJobName(profile, "go") {
			t.Errorf("ProfileJobName(%q, %q) equals ProfileJobName(%q, %q): two entries are one job", profile, "base", profile, "go")
		}
	}

	// An empty entry is refused rather than computed (fail closed): it would be
	// fugaro-p-<profile>, the shape of the name before every job carried an
	// entry, and a reader could not tell it from the default entry's job.
	for _, profile := range []string{"standard", ""} {
		t.Run("empty entry "+profile, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Errorf("ProfileJobName(%q, %q) did not panic", profile, "")
				}
			}()
			ProfileJobName(profile, "")
		})
	}

}
