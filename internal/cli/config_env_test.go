package cli

//fugaro:labels config

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
)

func envText(v string) *string { return &v }

func TestApproveEnv(t *testing.T) {
	const prev = layerPreamble + "env: { A: one, B: two }\ntemplates:\n  p:\n    env: { A: in-p }\n    commands: { build: sh build.sh }\n  q: {}\ndefault_template: p\n"
	const envOnly = layerPreamble + "templates:\n  p: { env: { A: in-p } }\n  q: {}\ndefault_template: p\n"
	edit := func(old, new string) string {
		out := strings.Replace(prev, old, new, 1)
		if out == prev {
			t.Fatalf("%q is not in the layer", old)
		}
		return out
	}
	cases := []struct {
		name, prev, next string
		approved         []envApproval
		want             []string
	}{
		{"an add", prev, edit("B: two }", "B: two, C: three }"), []envApproval{{Name: "C", Value: envText("three")}}, nil},
		{"a change", prev, edit("A: one", "A: 1"), []envApproval{{Name: "A", Value: envText("1")}}, nil},
		{"a removal", prev, edit("A: one, ", ""), []envApproval{{Name: "A"}}, nil},
		{"an empty value", prev, edit("A: one", "A: ''"), []envApproval{{Name: "A", Value: envText("")}}, nil},
		{"on a template", prev, edit("A: in-p", "A: new"), []envApproval{{Template: "p", Name: "A", Value: envText("new")}}, nil},
		{"on a template with no env", prev, edit("  q: {}", "  q: { env: { A: new } }"), []envApproval{{Template: "q", Name: "A", Value: envText("new")}}, nil},
		{"two names", prev, edit("A: one, B: two", "A: 1, B: 2"), []envApproval{{Name: "A", Value: envText("1")}, {Name: "B", Value: envText("2")}}, nil},
		{"another value", prev, edit("A: one", "A: evil"), []envApproval{{Name: "A", Value: envText("1")}}, []string{`project: env.A: "1" -> "evil"`}},
		{"a value for a removal", prev, edit("A: one", "A: evil"), []envApproval{{Name: "A"}}, []string{`project: env.A: unset -> "evil"`}},
		{"another name", prev, edit("B: two", "B: evil"), []envApproval{{Name: "A", Value: envText("one")}}, []string{`project: env.B: "two" -> "evil"`}},
		{"another template", prev, edit("  q: {}", "  q: { env: { A: new } }"), []envApproval{{Template: "p", Name: "A", Value: envText("in-p")}}, []string{`template q: env.A: unset -> "new"`}},
		{"the same value on another template too", prev, edit("  q: {}", "  q: { env: { A: one } }"), []envApproval{{Name: "A", Value: envText("one")}}, []string{`template q: env.A: unset -> "one"`}},
		{"the project's for a template's", prev, edit("A: in-p", "A: new"), []envApproval{{Name: "A", Value: envText("one")}}, []string{`template p: env.A: "in-p" -> "new"`}},
		{"a command", prev, edit("sh build.sh", "sh evil.sh"), []envApproval{{Name: "A", Value: envText("one")}}, []string{`template p: commands.build: "sh build.sh" -> "sh evil.sh"`}},
		{"no layer before", "", layerPreamble + "env: { A: one }\ntemplates:\n  p:\n    env: { B: two }\n", []envApproval{{Name: "A", Value: envText("one")}, {Template: "p", Name: "B", Value: envText("two")}}, nil},
		{"no layer before, another name", "", layerPreamble + "env: { A: one, B: two }\n", []envApproval{{Name: "A", Value: envText("one")}}, []string{`project: env.B: unset -> "two"`}},
		{
			// Emptying the old default must not hide the switch away from it.
			"a default_template switch behind a removal", envOnly,
			layerPreamble + "templates:\n  p: {}\n  q: {}\ndefault_template: q\n",
			[]envApproval{{Template: "p", Name: "A"}},
			[]string{`default_template: "p" -> "q" (repositories without workflows: now run template q's commands)`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var before, untouched *config.ProjectRepos
			if tc.prev != "" {
				before, untouched = parseLayerOrFatal(t, tc.prev), parseLayerOrFatal(t, tc.prev)
			}
			got, err := unapprovedChanges(before, parseLayerOrFatal(t, tc.next), tc.approved)
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("not approved = %q, want %q", got, tc.want)
			}
			if !reflect.DeepEqual(before, untouched) {
				t.Error("the published layer was modified")
			}
		})
	}
}

// The publish itself lets the typed value through and nothing beside it, whatever
// the command checked before.
func TestPublishTakesOnlyTheApprovedEnv(t *testing.T) {
	approved := []envApproval{{Name: "A", Value: envText("new")}}
	for name, tc := range map[string]struct {
		next     string
		approved []envApproval
		ok       bool
	}{
		"the typed value":        {writeOutputLayer + "env:\n  A: new\n", approved, true},
		"no approval":            {writeOutputLayer + "env:\n  A: new\n", nil, false},
		"another value":          {writeOutputLayer + "env:\n  A: evil\n", approved, false},
		"a command beside it":    {strings.Replace(writeOutputLayer, "sh build.sh", "sh evil.sh", 1) + "env:\n  A: new\n", approved, false},
		"another name with it":   {writeOutputLayer + "env:\n  A: new\n  B: evil\n", approved, false},
		"the same on a template": {strings.Replace(writeOutputLayer, "  svc:\n", "  svc:\n    env: { A: new }\n", 1) + "env:\n  A: new\n", approved, false},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := blobx.Open(t.Context(), "mem://")
			if err != nil {
				t.Fatal(err)
			}
			defer b.Close()
			if _, err := b.Create(t.Context(), config.ReposKey, []byte(writeOutputLayer), "application/yaml"); err != nil {
				t.Fatal(err)
			}
			var w bytes.Buffer
			_, err = publishRepos(t.Context(), &w, b, parseLayerOrFatal(t, tc.next), false, nil, layerRecord{env: tc.approved}, nil)
			if tc.ok != (err == nil) || !tc.ok && !errors.Is(err, errExecutableRefused) {
				t.Fatalf("err = %v", err)
			}
			configEnvHas(t, "the banner", w.String(), executableChangesBanner, "env.A")
			want := writeOutputLayer
			if tc.ok {
				want = tc.next
			}
			if data, _, _ := b.Read(t.Context(), config.ReposKey); string(data) != want {
				t.Errorf("published:\n%s", data)
			}
		})
	}
}

// configEnvWorld is a managed project whose versioned bucket and local file
// both hold text, at a person's terminal.
func configEnvWorld(t *testing.T, text string) *layerMergeRig {
	t.Helper()
	r := newLayerRig(t, text)
	r.managedRuns(t, initProjectName, initProject)
	noAgentSession(t)
	fakeTerminal(t)
	rig, _ := layerOnGCS(t)
	recordLayer(t, text, strconv.FormatInt(rig.moveBucket(t, text), 10))
	return rig
}

func configEnvRun(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, errOut, err := execute(t, append([]string{"config", "env"}, args...)...)
	return out + errOut, err
}

func configEnvOK(t *testing.T, args ...string) string {
	t.Helper()
	out, err := configEnvRun(t, args...)
	if err != nil {
		t.Fatalf("config env %q: %v\n%s", args, err, out)
	}
	return out
}

// configEnvRefused runs a command that must write neither the file nor the
// bucket, and answers all it said.
func configEnvRefused(t *testing.T, rig *layerMergeRig, args ...string) string {
	t.Helper()
	file, bucket, gen := readFileString(t, localLayerPath(t)), rig.bucketText(t), configEnvGen(t, rig)
	out, err := configEnvRun(t, args...)
	if ExitCode(err) != ExitUserError {
		t.Fatalf("config env %q: err = %v, want a refusal\n%s", args, err, out)
	}
	if readFileString(t, localLayerPath(t)) != file || rig.bucketText(t) != bucket || configEnvGen(t, rig) != gen {
		t.Errorf("config env %q was refused and wrote", args)
	}
	return out + ErrorText(err)
}

func configEnvGen(t *testing.T, rig *layerMergeRig) int64 {
	t.Helper()
	_, gen, err := rig.b.ReadMaxStrict(t.Context(), config.ReposKey, config.ReposMaxBytes)
	if err != nil {
		t.Fatal(err)
	}
	return gen
}

func configEnvHas(t *testing.T, what, text string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(text, w) {
			t.Errorf("%s has no %q:\n%s", what, w, text)
		}
	}
}

func TestConfigEnvSetPublishes(t *testing.T) {
	const before = writeOutputLayer + "env:\n  # the mirror\n  URL: old\n"
	rig := configEnvWorld(t, before)
	var gens int
	old := layerPublishRace
	layerPublishRace = func(ctx context.Context, b *blobx.Bucket) { gens++; old(ctx, b) }
	t.Cleanup(func() { layerPublishRace = old })

	out := configEnvOK(t, "set", "URL=a", "REG_USER=b")
	configEnvHas(t, "the output", out, `project: env.URL: "old" -> "a"`, `project: env.REG_USER: unset -> "b"`, layerSecretsOrEnvSkew)
	want := strings.Replace(before, "URL: old\n", "URL: a\n  REG_USER: b\n", 1)
	if got := readFileString(t, localLayerPath(t)); got != want {
		t.Errorf("the file is:\n%s\nwant:\n%s", got, want)
	}
	if got := rig.bucketText(t); got != want {
		t.Errorf("published:\n%s\nwant:\n%s", got, want)
	}
	if gens != 1 {
		t.Errorf("published %d times, want 1", gens)
	}

	gen := configEnvGen(t, rig)
	configEnvHas(t, "the repeat", configEnvOK(t, "set", "URL=a"), "already published")
	if configEnvGen(t, rig) != gen {
		t.Error("the repeat published again")
	}
}

func TestConfigEnvAddRefusesAnExistingName(t *testing.T) {
	rig := configEnvWorld(t, writeOutputLayer+"env:\n  URL: secret-looking\n")
	out := configEnvRefused(t, rig, "add", "NEW=x1y2", "URL=x3y4")
	configEnvHas(t, "the refusal", out, "URL", "fugaro config env set")
	if strings.Contains(out, "x1y2") || strings.Contains(out, "x3y4") || strings.Contains(out, "secret-looking") {
		t.Errorf("the refusal holds a value: %s", out)
	}
	// The same text is no exception once it is published.
	configEnvRefused(t, rig, "add", "URL=secret-looking")
	configEnvOK(t, "add", "NEW=x1y2")
	configEnvHas(t, "the published layer", rig.bucketText(t), "  NEW: x1y2\n")
}

func TestConfigEnvRmRefusesAMissingName(t *testing.T) {
	rig := configEnvWorld(t, writeOutputLayer+"env:\n  A: one\n  B: two\n")
	configEnvHas(t, "the refusal", configEnvRefused(t, rig, "rm", "A", "GONE"), "GONE", "fugaro config env ls")
	configEnvHas(t, "a name twice", configEnvRefused(t, rig, "rm", "A", "A"), "A is named twice")
	configEnvHas(t, "a name twice", configEnvRefused(t, rig, "set", "A=1", "A=2"), "A is named twice")

	configEnvHas(t, "the output", configEnvOK(t, "rm", "A"), `project: env.A: "one" -> unset`)
	configEnvOK(t, "rm", "B")
	if got := rig.bucketText(t); got != writeOutputLayer {
		t.Errorf("the last name left something behind:\n%s", got)
	}
}

func TestConfigEnvTemplate(t *testing.T) {
	rig := configEnvWorld(t, writeOutputLayer)
	configEnvHas(t, "the refusal", configEnvRefused(t, rig, "set", "A=1", "--template", "nope"), "nope", "svc")
	out := configEnvOK(t, "set", "A=1", "--template", "svc")
	configEnvHas(t, "the output", out, `template svc: env.A: unset -> "1"`)
	l := parseLayerOrFatal(t, rig.bucketText(t))
	if len(l.Env) != 0 || l.Templates["svc"].Env["A"] != "1" {
		t.Errorf("published:\n%s", rig.bucketText(t))
	}
	configEnvOK(t, "rm", "A", "--template", "svc")
	if got := rig.bucketText(t); got != writeOutputLayer {
		t.Errorf("the last name left something behind:\n%s", got)
	}
}

// A template that is only env: stays a template when its last name goes, and an
// empty one takes a name.
func TestConfigEnvBareTemplate(t *testing.T) {
	for name, tmpl := range map[string]string{"block": "  bare:\n    env:\n      A: one\n", "flow env": "  bare:\n    env: { A: one }\n"} {
		t.Run(name, func(t *testing.T) {
			rig := configEnvWorld(t, strings.Replace(writeOutputLayer, "default_template:", tmpl+"default_template:", 1))
			configEnvOK(t, "rm", "A", "--template", "bare")
			if p, ok := parseLayerOrFatal(t, rig.bucketText(t)).Templates["bare"]; !ok || len(p.Env) != 0 {
				t.Fatalf("published:\n%s", rig.bucketText(t))
			}
			configEnvOK(t, "add", "B=two", "--template", "bare")
			if got := parseLayerOrFatal(t, rig.bucketText(t)).Templates["bare"].Env; got["B"] != "two" {
				t.Errorf("published:\n%s", rig.bucketText(t))
			}
		})
	}
}

func TestConfigEnvOneBadEntryWritesNothing(t *testing.T) {
	rig := configEnvWorld(t, writeOutputLayer)
	for _, tc := range []struct{ entry, value, says string }{
		{"PATH=zz-value", "zz-value", "PATH"},
		{"FUGARO_X=zz-value", "zz-value", "FUGARO_X"},
		{"zz-value", "zz-value", "entry 2"},
		{"lower=zz-value", "zz-value", "entry 2"},
		{"https://zz-user@host/x=1", "zz-user", "entry 2"},
		{"URL=https://ci:zz-value@host/x", "zz-value", "URL"},
	} {
		for _, verb := range []string{"add", "set"} {
			out := configEnvRefused(t, rig, verb, "GOOD=yy-value", tc.entry)
			configEnvHas(t, tc.entry, out, tc.says)
			if strings.Contains(out, tc.value) || strings.Contains(out, "yy-value") {
				t.Errorf("%s %s: the output holds a value: %s", verb, tc.entry, out)
			}
			if len(out) > 140 {
				t.Errorf("%s %s: %d characters: %s", verb, tc.entry, len(out), out)
			}
		}
	}
	configEnvHas(t, "rm", configEnvRefused(t, rig, "rm", "https://zz-user@host"), "entry 1")
}

func TestConfigEnvValuesRoundTrip(t *testing.T) {
	values := map[string]string{
		"NULL_WORD": "null", "TRUE_WORD": "true", "OCTAL": "0123", "COMMENT": "a: b #c",
		"EMPTY": "", "EQUALS": "a=b", "TILDE": "~", "SPACED": " x ", "COMMA": "a, b}", "DATE": "2026-12-30",
	}
	for name, start := range map[string]string{"block": "", "flow": "env: { A: b }\n"} {
		t.Run(name, func(t *testing.T) {
			rig := configEnvWorld(t, writeOutputLayer+start)
			args := []string{"set"}
			for _, k := range slices.Sorted(maps.Keys(values)) {
				args = append(args, k+"="+values[k])
			}
			configEnvOK(t, args...)
			got := parseLayerOrFatal(t, rig.bucketText(t)).Env
			delete(got, "A")
			if !maps.Equal(got, values) {
				t.Errorf("read back %q, want %q\n%s", got, values, rig.bucketText(t))
			}
		})
	}
}

func TestConfigEnvEditsAFlowMap(t *testing.T) {
	for name, tc := range map[string]struct {
		env  string
		args []string
		want map[string]string
	}{
		"set":          {"env: {A: b}\n", []string{"set", "C=d"}, map[string]string{"A": "b", "C": "d"}},
		"rm":           {"env: {A: b, B: '~'}\n", []string{"rm", "A"}, map[string]string{"B": "~"}},
		"rm the last":  {"env: {A: b}\n", []string{"rm", "A"}, nil},
		"an empty map": {"env: {}\n", []string{"set", "A=~", "B=x"}, map[string]string{"A": "~", "B": "x"}},
	} {
		t.Run(name, func(t *testing.T) {
			rig := configEnvWorld(t, writeOutputLayer+"# keep me\n\n"+tc.env)
			configEnvOK(t, tc.args...)
			if got := parseLayerOrFatal(t, rig.bucketText(t)).Env; !maps.Equal(got, tc.want) {
				t.Errorf("env = %q, want %q", got, tc.want)
			}
			configEnvHas(t, "the file", readFileString(t, localLayerPath(t)), "# keep me\n")
		})
	}
	// The editor cannot take braces over several lines apart.
	rig := configEnvWorld(t, writeOutputLayer+"env: {\n  A: b,\n  B: zz-value\n}\n")
	const says = "edit the file, then fugaro config publish --executable-changes"
	if out := configEnvRefused(t, rig, "rm", "A"); !strings.Contains(out, says) || strings.Contains(out, "zz-value") {
		t.Errorf("the refusal is %s", out)
	}
	t.Run("a block scalar", func(t *testing.T) {
		rig := configEnvWorld(t, writeOutputLayer+"env:\n  A: |\n    zz-value\n")
		out := configEnvRefused(t, rig, "set", "A=x")
		if !strings.Contains(out, "cannot edit env here") || !strings.Contains(out, says) || strings.Contains(out, "zz-value") {
			t.Errorf("the refusal is %s", out)
		}
	})
}

func TestConfigEnvRetriesAFailedPublish(t *testing.T) {
	const layer = writeOutputLayer + "env:\n  A: old\n"
	sibling := strings.Replace(writeOutputLayer, "default_template:", "  p:\n    timeouts: { total: 90m }\n    env:\n      A: old\ndefault_template:", 1)
	for name, tc := range map[string]struct {
		args []string
		want map[string]string
		// Set for a case on template p's env, beside a key that stays.
		sibling bool
	}{
		"set":                  {[]string{"set", "A=new"}, map[string]string{"A": "new"}, false},
		"add":                  {[]string{"add", "B=new"}, map[string]string{"A": "old", "B": "new"}, false},
		"rm":                   {[]string{"rm", "A"}, nil, false},
		"rm a template's last": {[]string{"rm", "A", "--template", "p"}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			start := layer
			if tc.sibling {
				start = sibling
			}
			rig := configEnvWorld(t, start)
			check := func(what, text string) {
				l := parseLayerOrFatal(t, text)
				got := l.Env
				if tc.sibling {
					got = l.Templates["p"].Env
					configEnvHas(t, what, text, "timeouts: { total: 90m }")
				}
				if !maps.Equal(got, tc.want) {
					t.Errorf("%s: env = %q, want %q", what, got, tc.want)
				}
			}
			published := rig.bucketText(t)
			open := openRecordBucket
			openRecordBucket = func(ctx context.Context, url string) (*blobx.Bucket, error) {
				// The read before the write is let through, the publish is not.
				if !strings.Contains(string(debug.Stack()), "(*layerStage).publish") {
					return open(ctx, url)
				}
				return nil, errors.New("the bucket is away")
			}
			out, err := configEnvRun(t, tc.args...)
			openRecordBucket = open
			if err == nil {
				t.Fatalf("the publish did not fail:\n%s", out)
			}
			configEnvHas(t, "the failure", ErrorText(err), "saved", "not live yet", "run this again")
			check("the file after the failure", readFileString(t, localLayerPath(t)))
			if rig.bucketText(t) != published {
				t.Fatal("the failed publish wrote")
			}
			configEnvOK(t, tc.args...)
			check("the file", readFileString(t, localLayerPath(t)))
			check("the bucket", rig.bucketText(t))
		})
	}
}

// The change is on the screen once, whatever its level, and again on a repeat
// that has only the publish left.
func TestConfigEnvShowsItsChangeOnce(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		line string
	}{
		"project":  {[]string{"set", "URL=a"}, `project: env.URL: unset -> "a"`},
		"template": {[]string{"set", "URL=a", "--template", "svc"}, `template svc: env.URL: unset -> "a"`},
	} {
		t.Run(name, func(t *testing.T) {
			rig := configEnvWorld(t, writeOutputLayer)
			once := func(what string) {
				t.Helper()
				out := configEnvOK(t, tc.args...)
				if strings.Count(out, "URL") != 1 || !strings.Contains(out, tc.line) {
					t.Errorf("%s does not show %q once:\n%s", what, tc.line, out)
				}
				for _, bad := range []string{executableChangesBanner, "sha256", "recorded the"} {
					if strings.Contains(out, bad) {
						t.Errorf("%s prints %q:\n%s", what, bad, out)
					}
				}
			}
			once("the write")
			// The state a failed publish leaves: the file ahead of the bucket.
			recordLayer(t, readFileString(t, localLayerPath(t)), strconv.FormatInt(rig.moveBucket(t, writeOutputLayer), 10))
			once("the repeat")
		})
	}
}

// A typed value the file already held is shown with the rest, over the value it
// replaces for everyone, and so is one that only this machine's file changes.
func TestConfigEnvShowsATypedValueTheFileHeld(t *testing.T) {
	for name, tc := range map[string]struct{ held, typed, line string }{
		"held as typed":         {"typed", "typed", `project: env.A: "orig" -> "typed"`},
		"held as another":       {"other", "typed", `project: env.A: "orig" -> "typed"`},
		"typed back as it was":  {"other", "orig", `project: env.A: "other" -> "orig"`},
		"the file as published": {"orig", "typed", `project: env.A: "orig" -> "typed"`},
	} {
		t.Run(name, func(t *testing.T) {
			const layer = writeOutputLayer + "env:\n  A: orig\n"
			rig := configEnvWorld(t, layer)
			writeFileText(t, localLayerPath(t), strings.Replace(layer, "A: orig", "A: "+tc.held, 1))
			out := configEnvOK(t, "set", "A="+tc.typed, "B=two")
			configEnvHas(t, "the screen", out, tc.line, `project: env.B: unset -> "two"`)
			if strings.Count(out, "env.A: ") != 1 {
				t.Errorf("A is not shown once:\n%s", out)
			}
			configEnvHas(t, "the bucket", rig.bucketText(t), "A: "+tc.typed, "B: two")
		})
	}
}

func TestConfigEnvShowsAHandEditItPublishes(t *testing.T) {
	configEnvWorld(t, writeOutputLayer)
	path := localLayerPath(t)
	if err := os.WriteFile(path, []byte(readFileString(t, path)+"governance: { max_subagents: 99 }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configEnvHas(t, "the screen", configEnvOK(t, "set", "URL=a"), "+ governance: { max_subagents: 99 }")
}

// A failed copy is not a change that is not live, and the command it names
// writes the copy.
func TestConfigEnvNamesTheCommandThatRedoesACopy(t *testing.T) {
	// A file bucket: `config publish` opens its own, which layerOnGCS does not stand in for.
	r := writeOutputWorld(t)
	noAgentSession(t)
	read := func(key string) string {
		t.Helper()
		return readFileString(t, filepath.Join(r.runs, key))
	}
	var key string
	old := layerCopyWriteRace
	t.Cleanup(func() { layerCopyWriteRace = old })
	layerCopyWriteRace = func(ctx context.Context, b *blobx.Bucket, k string) {
		// Another publisher's copy lands first, so this one is refused.
		key = k
		if err := b.Put(ctx, k, []byte("stale"), "application/yaml"); err != nil {
			t.Error(err)
		}
	}
	out, err := configEnvRun(t, "set", "URL=a")
	layerCopyWriteRace = old
	if want := "layer.env is published, but a repository's copy is not written: run `fugaro config publish`"; err == nil || ErrorText(err) != want {
		t.Fatalf("the command ends on %v, want %q\n%s", err, want, out)
	}
	if strings.Contains(out, "rerun") || strings.Count(out, "config env set") != 0 {
		t.Errorf("a line above sends the person to the command that redoes nothing:\n%s", out)
	}
	configEnvHas(t, "the bucket", read(config.ReposKey), "URL: a")
	if got := read(key); got != "stale" {
		t.Fatalf("the copy did not fail:\n%s", got)
	}

	if out, errOut, err := execute(t, "config", "publish"); err != nil {
		t.Fatalf("config publish: %v\n%s%s", err, out, errOut)
	}
	if got := read(key); got != read(config.ReposKey) {
		t.Errorf("the named command left the copy as:\n%s", got)
	}
}

func TestConfigEnvRefusesOtherUnpublishedCommands(t *testing.T) {
	const layer = writeOutputLayer + "env:\n  A: one\n"
	for name, edit := range map[string][2]string{
		"a command":        {"sh build.sh", "sh mine.sh"},
		"another env name": {"  A: one\n", "  A: one\n  OTHER: hand\n"},
	} {
		t.Run(name, func(t *testing.T) {
			rig := configEnvWorld(t, layer)
			if err := os.WriteFile(localLayerPath(t), []byte(strings.Replace(layer, edit[0], edit[1], 1)), 0o600); err != nil {
				t.Fatal(err)
			}
			configEnvHas(t, "set", configEnvRefused(t, rig, "set", "B=two"), "fugaro config publish --executable-changes")
			// An unchanged file is judged the same.
			configEnvHas(t, "an unchanged set", configEnvRefused(t, rig, "set", "A=one"), "fugaro config publish --executable-changes")
		})
	}
}

func TestConfigEnvKeepsAnotherOperatorsChange(t *testing.T) {
	const layer = writeOutputLayer + "env:\n  A: one\n"
	rig := configEnvWorld(t, layer)
	rig.moveBucket(t, strings.Replace(layer, "sh build.sh", "sh theirs.sh", 1))
	out := configEnvOK(t, "set", "B=two")
	if strings.Contains(out, "theirs.sh") && strings.Contains(out, executableChangesBanner+"\n  template") {
		t.Errorf("their published command is shown as this change:\n%s", out)
	}
	l := parseLayerOrFatal(t, rig.bucketText(t))
	if l.Templates["svc"].Commands.Build != "sh theirs.sh" || !maps.Equal(l.Env, map[string]string{"A": "one", "B": "two"}) {
		t.Errorf("published:\n%s", rig.bucketText(t))
	}
}

// Another operator's newer value of the same name is not overwritten, and not
// reported as this one.
func TestConfigEnvRefusesANameAnotherOperatorChanged(t *testing.T) {
	const layer = writeOutputLayer + "env:\n  A: one\n"
	for _, args := range [][]string{{"set", "A=mine"}, {"set", "A=one"}, {"rm", "A"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			rig := configEnvWorld(t, layer)
			rig.moveBucket(t, strings.Replace(layer, "A: one", "A: theirs", 1))
			out := configEnvRefused(t, rig, args...)
			configEnvHas(t, "the refusal", out, "fugaro config pull")
			if strings.Contains(out, "theirs") {
				t.Errorf("the refusal holds a value: %s", out)
			}
		})
	}
}

func TestConfigEnvUnreadableBucketWritesNothing(t *testing.T) {
	rig := configEnvWorld(t, writeOutputLayer)
	open := openRecordBucket
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) { return nil, errors.New("the bucket is away") }
	before := readFileString(t, localLayerPath(t))
	out, err := configEnvRun(t, "set", "A=one")
	openRecordBucket = open
	if err == nil || !strings.Contains(ErrorText(err), "nothing was written") {
		t.Fatalf("err = %v\n%s", err, out)
	}
	if readFileString(t, localLayerPath(t)) != before || rig.bucketText(t) != writeOutputLayer {
		t.Error("a write went through with nothing to judge it against")
	}
}

func TestConfigEnvAgentSession(t *testing.T) {
	const layer = writeOutputLayer + "env:\n  A: one\n"
	check := func(t *testing.T, rig *layerMergeRig) {
		t.Setenv("CLAUDECODE", "1")
		configEnvHas(t, "ls", configEnvOK(t, "ls"), "A", "one", "project")
		for _, tc := range []struct {
			args []string
			want string
		}{
			{[]string{"add", "B=zz-value", "--template", "svc"}, "fugaro config env add B=... --template svc"},
			{[]string{"set", "A=zz-value", "B=zz-value"}, "fugaro config env set A=... B=..."},
			{[]string{"rm", "A"}, "fugaro config env rm A"},
			{[]string{"set", "zz-value"}, "fugaro config env set NAME=..."},
			{[]string{"set", "ZZ123"}, "fugaro config env set NAME=..."},
		} {
			out := configEnvRefused(t, rig, tc.args...)
			configEnvHas(t, "the refusal", out, tc.want)
			if strings.Contains(out, "zz-value") || strings.Contains(out, "ZZ123") {
				t.Errorf("the refusal holds a value: %s", out)
			}
		}
	}
	t.Run("a managed project", func(t *testing.T) { check(t, configEnvWorld(t, layer)) })
	t.Run("a project that is not managed", func(t *testing.T) {
		newLayerRig(t, layer)
		noAgentSession(t)
		rig, _ := layerOnGCS(t)
		recordLayer(t, layer, strconv.FormatInt(rig.moveBucket(t, layer), 10))
		check(t, rig)
	})
}

func TestConfigEnvLs(t *testing.T) {
	f := newCloudFixture(t)
	isolateCache(t)
	publishedLayer(t, f, "")
	noAgentSession(t)
	open := openRecordBucket
	t.Cleanup(func() { openRecordBucket = open })
	openRecordBucket = func(context.Context, string) (*blobx.Bucket, error) {
		t.Error("ls opened the bucket")
		return nil, errors.New("no network")
	}
	if out, err := configEnvRun(t, "ls"); ExitCode(err) != ExitUserError || !strings.Contains(ErrorText(err), "fugaro update") {
		t.Fatalf("no file: err = %v\n%s", err, out)
	}

	settingsManagedLayerFile(t, writeOutputLayer)
	configEnvHas(t, "an empty map", configEnvOK(t, "ls"), "no plain env values are set")
	configEnvHas(t, "an empty map as JSON", configEnvOK(t, "ls", "--json"), `"env": []`)

	settingsManagedLayerFile(t, layerPreamble+"env:\n  REGISTRY_URL: https://registry.example.com\ntemplates:\n  maven-library:\n    env:\n      REGISTRY_USERNAME: ci-user\n  other: {}\n")
	const header = "NAME               VALUE                         FROM\n"
	const project = "REGISTRY_URL       https://registry.example.com  project\n"
	const library = "REGISTRY_USERNAME  ci-user                       template maven-library\n"
	if got := configEnvOK(t, "ls"); got != header+project+library {
		t.Errorf("ls printed:\n%s", got)
	}
	if got := configEnvOK(t, "ls", "--template", "maven-library"); strings.Contains(got, "REGISTRY_URL") || !strings.Contains(got, "ci-user") {
		t.Errorf("ls --template printed:\n%s", got)
	}
	if out, err := configEnvRun(t, "ls", "--template", "nope"); ExitCode(err) != ExitUserError || !strings.Contains(ErrorText(err), "maven-library, other") {
		t.Errorf("an unknown template: err = %v\n%s", err, out)
	}
	var doc any
	if err := json.Unmarshal([]byte(configEnvOK(t, "ls", "--json")), &doc); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"version": 1.0, "project": "aurora", "env": []any{
		map[string]any{"name": "REGISTRY_URL", "value": "https://registry.example.com", "from": "project"},
		map[string]any{"name": "REGISTRY_USERNAME", "value": "ci-user", "from": "template", "template": "maven-library"},
	}}
	if !reflect.DeepEqual(doc, want) {
		t.Errorf("ls --json = %v, want %v", doc, want)
	}
}
