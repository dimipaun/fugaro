package config

import (
	"fmt"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const webYAML = `
version: 1
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      build: npm run build
      test: npm test
`

func TestParseImage(t *testing.T) {
	cfg, problems := Parse([]byte(webYAML + `    image:
      apt: [libvips-dev, fonts-liberation=1:2.1.5-3]
      setup: ["npx playwright install --with-deps chromium"]
`))
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	img := cfg.Workflows["web"].Image
	if len(img.Apt) != 2 || img.Setup[0] != "npx playwright install --with-deps chromium" || img.IsZero() {
		t.Fatalf("image = %+v", img)
	}
	if !(Image{}).IsZero() {
		t.Fatal("the zero Image is not IsZero")
	}
}

func TestParseImageSkipBuildScripts(t *testing.T) {
	cfg, problems := Parse([]byte(webYAML + "    image: { skip_build_scripts: true }\n"))
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	img := cfg.Workflows["web"].Image
	if !img.SkipBuildScripts || img.IsZero() {
		t.Fatalf("image = %+v, IsZero %v", img, img.IsZero())
	}
	if cfg, _ := Parse([]byte(webYAML)); cfg.Workflows["web"].Image.SkipBuildScripts {
		t.Fatal("skip_build_scripts defaults to true")
	}
}

// imageFieldReasons is config.Image's fields that never run as shell and so
// stay off ExecutableKeys, with why: Node and JDK were removed in 0.7.0 and
// are refused unconditionally by validateImage, so neither ever reaches a
// Dockerfile.
var imageFieldReasons = map[string]string{
	"Node": "removed in 0.7.0; refused unconditionally by validateImage, never run as shell",
	"JDK":  "removed in 0.7.0; refused unconditionally by validateImage, never reaches a Dockerfile",
	"KeyFiles": "repository paths the image checks out before the source layer, each written as one " +
		"single-quoted word into the checkout loop; validateImage refuses anything but a clean relative path",
}

// TestImageFieldsAreClassified is decision L7's reflection-style guard: a
// field added to config.Image later must either run as shell (and so be
// gated, an entry of ExecutableKeys, named "workflows.*.image.<yaml tag>")
// or have a reason in imageFieldReasons that it is not. A field with
// neither is caught here, in CI, instead of landing ungated on a live
// publish.
func TestImageFieldsAreClassified(t *testing.T) {
	typ := reflect.TypeOf(Image{})
	for i := 0; i < typ.NumField(); i++ {
		f := typ.Field(i)
		tag, _, _ := strings.Cut(f.Tag.Get("yaml"), ",")
		key := "workflows.*.image." + tag
		executable := slices.Contains(ExecutableKeys, key)
		_, reasoned := imageFieldReasons[f.Name]
		switch {
		case executable && reasoned:
			t.Errorf("Image.%s (%s): is both in ExecutableKeys and in imageFieldReasons; it cannot be both gated and exempt", f.Name, key)
		case !executable && !reasoned:
			t.Errorf("Image.%s (%s): is in neither ExecutableKeys nor imageFieldReasons; classify it as executable (gated) or add a reason it is not", f.Name, key)
		}
	}
}

func TestImageProblems(t *testing.T) {
	cases := []struct{ name, yaml, path, msg string }{
		{"image and dockerfile", webYAML + "    image: { apt: [libvips-dev] }\n    dockerfile: .fugaro/web.Dockerfile\n", "workflows.web.dockerfile", "mutually exclusive"},
		// Image.IsZero must count Tools: before it did, a workflow with
		// only image.tools set and a dockerfile: slipped past this check.
		{"tools and dockerfile", webYAML + "    image: { tools: { node: \"24.19.0\" } }\n    dockerfile: .fugaro/web.Dockerfile\n", "workflows.web.dockerfile", "mutually exclusive"},
		{"apt injection", webYAML + "    image: { apt: [\"curl; rm -rf /\"] }\n", "workflows.web.image.apt[0]", "package name"},
		{"apt upper case", webYAML + "    image: { apt: [LibVips] }\n", "workflows.web.image.apt[0]", "package name"},
		{"setup empty", webYAML + "    image: { setup: [\"  \"] }\n", "workflows.web.image.setup[0]", "must not be empty"},
		{"setup multi-line", webYAML + "    image: { setup: [\"echo a\\necho b\"] }\n", "workflows.web.image.setup[0]", "single line"},
		{"setup heredoc", webYAML + "    image: { setup: [\"cat <<EOF > notes.txt\"] }\n", "workflows.web.image.setup[0]", "must not contain <<"},
		{"setup trailing backslash", webYAML + "    image: { setup: [\"echo a \\\\\"] }\n", "workflows.web.image.setup[0]", "must not end with a backslash"},
		{"setup flag-like (RUN mount)", webYAML + "    image: { setup: [\"--mount=type=secret,id=git-credentials,target=/tmp/c cp /tmp/c /work/repo/.leak\"] }\n", "workflows.web.image.setup[0]", "must not start with - or ["},
		{"setup exec form", webYAML + "    image: { setup: [\"[\\\"sh\\\", \\\"-c\\\", \\\"echo hi\\\"]\"] }\n", "workflows.web.image.setup[0]", "must not start with - or ["},
		{"setup leading whitespace then flag", webYAML + "    image: { setup: [\"  --mount=type=bind,target=/x\"] }\n", "workflows.web.image.setup[0]", "must not start with - or ["},
		{"skip_build_scripts and dockerfile", webYAML + "    image: { skip_build_scripts: true }\n    dockerfile: .fugaro/web.Dockerfile\n", "workflows.web.dockerfile", "mutually exclusive"},
		{"dockerfile absolute", webYAML + "    dockerfile: /etc/Dockerfile\n", "workflows.web.dockerfile", "relative path inside the repository"},
		{"dockerfile parent", webYAML + "    dockerfile: .fugaro/../../x.Dockerfile\n", "workflows.web.dockerfile", "relative path inside the repository"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, problems := Parse([]byte(tc.yaml))
			if cfg != nil {
				t.Fatal("expected no config when there are problems")
			}
			if !hasProblem(problems, tc.path, tc.msg, 0) {
				t.Fatalf("want problem path=%q msg~%q, got %v", tc.path, tc.msg, problems)
			}
		})
	}
}

// TestCatalogOverrideAndReferenceConflict is D1155's refusal (answered
// 2026-11-02): a repository that sets both its own image definition and a
// catalog reference is refused, and the message names both keys — the
// override's (image or dockerfile) and the reference's (image_name or
// needs) — the shape `image and dockerfile are mutually exclusive` already
// takes. A repository's override wins outright when it is the only
// definition, and a catalog reference wins over nothing but the project
// default, so the two together would leave the precedence unstated in the
// file two readers could disagree about.
func TestCatalogOverrideAndReferenceConflict(t *testing.T) {
	cases := []struct{ name, extra, path, msg string }{
		{"image and image_name", "    image: { apt: [libvips-dev] }\n    image_name: backend\n", "workflows.web.image_name", "image and image_name are mutually exclusive"},
		{"image and needs", "    image: { tools: { node: \"24.19.0\" } }\n    needs: [node]\n", "workflows.web.needs", "image and needs are mutually exclusive"},
		{"dockerfile and image_name", "    dockerfile: .fugaro/web.Dockerfile\n    image_name: backend\n", "workflows.web.image_name", "dockerfile and image_name are mutually exclusive"},
		{"dockerfile and needs", "    dockerfile: .fugaro/web.Dockerfile\n    needs: [node]\n", "workflows.web.needs", "dockerfile and needs are mutually exclusive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, problems := Parse([]byte(webYAML + tc.extra))
			if cfg != nil {
				t.Fatal("expected no config when there are problems")
			}
			if !hasProblem(problems, tc.path, tc.msg, 0) {
				t.Fatalf("want problem path=%q msg~%q, got %v", tc.path, tc.msg, problems)
			}
		})
	}
	// Each half alone is a definition in its own right: the override is the
	// repository's own image, and the reference is the project's, so neither
	// on its own is a conflict.
	for _, tc := range []struct{ name, extra string }{
		{"the override alone", "    image: { apt: [libvips-dev] }\n"},
		{"image_name alone", "    image_name: backend\n"},
		{"needs alone", "    needs: [node]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, problems := Parse([]byte(webYAML + tc.extra)); len(problems) > 0 {
				t.Fatalf("unexpected problems: %v", problems)
			}
		})
	}
}

// TestCatalogReferenceWithCloneCheckoutIsAccepted is D1142's first half after
// the checkout key retired (D3440): checkout: clone no longer refuses a build
// key, so a clone workflow may name a catalog entry exactly as a baked one
// does. The conflict rule is still between the rebuilt image override (image:
// or dockerfile:) and the project reference (image_name: or needs:) — never the
// checkout kind, which decides nothing.
func TestCatalogReferenceWithCloneCheckoutIsAccepted(t *testing.T) {
	for _, tc := range []struct{ name, extra string }{
		{"image_name", "    image_name: backend\n"},
		{"needs", "    needs: [node]\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, problems := Parse([]byte(cloneYAML + "    checkout: clone\n" + tc.extra)); len(problems) > 0 {
				t.Errorf("checkout: clone with %s = %v, want no problems", tc.name, problems)
			}
		})
	}
}

// TestSharedCheckoutAllowsCatalogReference is IM1's reading of the retired
// checkout key (F9): the job's image is its catalog entry's, so checkout:
// shared no longer describes the image and a catalog reference beside it is
// nothing to refuse. The key decodes and is ignored like baked and clone,
// and the workflow runs the entry its mapping names.
func TestSharedCheckoutAllowsCatalogReference(t *testing.T) {
	for _, tc := range []struct{ name, extra string }{
		{"image_name", "    image_name: backend\n"},
		{"needs", "    needs: [node]\n"},
		{"image.setup", "    image: { setup: [\"make deps\"] }\n"},
		{"dockerfile", "    dockerfile: .fugaro/web.Dockerfile\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, problems := Parse([]byte(cloneYAML + "    checkout: shared\n" + tc.extra)); len(problems) > 0 {
				t.Errorf("checkout: shared with %s = %v, want no problems: the key decides nothing (IM1, F9)", tc.name, problems)
			}
		})
	}
}

// TestCloneAcceptsImageBuildKeys is design generic-tool.md §2 (G3) after the
// checkout key retired (D3440): the checkout kind no longer decides whether a
// build key is honoured, so checkout: clone takes the same keys a baked one
// does and none of them is refused over it.
func TestCloneAcceptsImageBuildKeys(t *testing.T) {
	cases := []struct{ name, extra string }{
		{"image.apt", "    image: { apt: [jq] }\n"},
		{"image.setup", "    image: { setup: [\"make deps\"] }\n"},
		{"image.tools", "    image: { tools: { node: \"24\" } }\n"},
		{"image.skip_build_scripts", "    image: { skip_build_scripts: true }\n"},
		{"image.key_files", "    image: { key_files: [patches] }\n"},
		{"dockerfile", "    dockerfile: .fugaro/web.Dockerfile\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, problems := Parse([]byte(webYAML + "    checkout: clone\n" + tc.extra)); len(problems) > 0 {
				t.Errorf("checkout: clone with %s = %v, want no problems", tc.name, problems)
			}
		})
	}
	cfg, problems := Parse([]byte(webYAML))
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if cfg.Workflows["web"].Checkout != CheckoutBaked {
		t.Fatalf("default checkout = %q, want %q", cfg.Workflows["web"].Checkout, CheckoutBaked)
	}
}

// cloneYAML is webYAML without base: a checkout: clone workflow no longer
// pairs with a legacy base, and these tests must not trip that rule while
// pinning the retired key.
const cloneYAML = `
version: 1
project: aurora
git:
  provider: github
workflows:
  web:
    commands:
      build: npm run build
      test: npm test
`

// TestCheckoutCloneAlone pins the retired key's resolution: checkout: clone
// loads, is dropped in memory, and the one value left is baked (D3440).
func TestCheckoutCloneAlone(t *testing.T) {
	cfg, problems := Parse([]byte(cloneYAML + "    checkout: clone\n"))
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if cfg.Workflows["web"].Checkout != CheckoutBaked {
		t.Fatalf("checkout = %q, want %q", cfg.Workflows["web"].Checkout, CheckoutBaked)
	}
}

// TestCheckoutCloneAllowsEmptyBuildKeys pins that an empty image.apt,
// image.setup or image.tools, or an empty dockerfile:, is nothing to refuse
// (schema corpus: testdata/config/valid/checkout-clone-empty-apt.yaml
// exercises the same boundary against fugaro.schema.json).
func TestCheckoutCloneAllowsEmptyBuildKeys(t *testing.T) {
	cfg, problems := Parse([]byte(cloneYAML + "    checkout: clone\n    image: { apt: [], setup: [], tools: {}, skip_build_scripts: false }\n"))
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	if cfg.Workflows["web"].Checkout != CheckoutBaked {
		t.Fatalf("checkout = %q, want %q", cfg.Workflows["web"].Checkout, CheckoutBaked)
	}
}

// sharedYAML is webYAML with the dependency-layer keys a checkout: shared
// workflow declares: the layer the shared image holds is the tools, the
// packages, the key files and the warm-up (design
// forge-authorship-images/shared-images.md §1, §12).
const sharedYAML = webYAML + `    checkout: shared
    image:
      apt: [libvips-dev]
      tools: { node: "24.19.0" }
      key_files: [patches]
      skip_build_scripts: true
`

// TestSharedCheckoutShippedFollowsTheFlag: internal/infra reads the exported
// accessor to decide whether a job whose environment carries
// FUGARO_CHECKOUT=shared may have its image moved, so the accessor has to
// follow the flag the release that builds a shared image flips. IM1 retired
// the key's job-image role, so a config no longer answers by this gate — the
// environment mark is what it is left for (F9).
func TestSharedCheckoutShippedFollowsTheFlag(t *testing.T) {
	if SharedCheckoutShipped() {
		t.Fatal("this build ships shared images; this test pins the gate while it is off and moves with the flip")
	}
	if _, problems := Parse([]byte(sharedYAML)); len(problems) > 0 {
		t.Fatalf("problems = %v, want none: the key decodes and is ignored (IM1)", problems)
	}
	was := sharedCheckoutShipped
	sharedCheckoutShipped = true
	t.Cleanup(func() { sharedCheckoutShipped = was })
	if !SharedCheckoutShipped() {
		t.Error("the accessor did not follow the flag")
	}
}

// TestCheckoutSharedDecodesAndIsIgnored is IM1's rule for the third kind
// (F9): every value of the retired key decodes and is ignored, so a workflow
// that writes checkout: shared — with or without the dependency-layer keys
// the kind used to be judged by — resolves with no problems, the resolution
// names the key it dropped, and the job runs the same job profile and catalog
// entry as a workflow that writes nothing. The release behind refused the
// kind until one shipped a shared image; IM1 lifts that, so an unmigrated
// branch still runs.
func TestCheckoutSharedDecodesAndIsIgnored(t *testing.T) {
	for _, tc := range []struct{ name, yaml string }{
		{"bare", webYAML + "    checkout: shared\n"},
		{"with the dependency-layer keys", sharedYAML},
		{"with image.setup", webYAML + "    checkout: shared\n    image: { setup: [\"make deps\"] }\n"},
		{"with a dockerfile", webYAML + "    checkout: shared\n    dockerfile: .fugaro/web.Dockerfile\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, res, problems := Resolve([]byte(tc.yaml), nil)
			if len(problems) > 0 {
				t.Fatalf("problems = %v, want none: every kind of the retired key decodes and is ignored (IM1, F9)", problems)
			}
			var named bool
			for _, n := range res.IgnoredKeys {
				if n.Path == "workflows.web.checkout" {
					named = true
				}
			}
			if !named {
				t.Errorf("resolution notes = %v, want one naming workflows.web.checkout: the key decodes and is dropped", res.IgnoredKeys)
			}
			if got := cfg.Workflows["web"].Checkout; got != CheckoutBaked {
				t.Errorf("the resolved checkout = %q, want the default %q: the key decides nothing", got, CheckoutBaked)
			}
		})
	}
}

// sharedReleaseRE finds a release number in a message, in the shape the
// *Since constants are written in, so the test below sees one spliced back
// into the refusal.
var sharedReleaseRE = regexp.MustCompile(`[0-9]+\.[0-9]+\.[0-9]+`)

// TestSharedCheckoutRefusalNamesNoReleaseAsAFutureArrival: the refusal said
// shared images arrive in 0.15.0, and 0.15.0 shipped without one — no
// released fugaro builds or refreshes a shared dependency-layer image
// (C8b1b/C8b1c are unreleased). Every number it could carry is wrong the
// same way: the release it names is either out and without the images, or a
// promise about a slot nobody has scheduled. The gate the refusal stands
// for is sharedCheckoutShipped, a flag the release that builds these images
// flips, and what the reader is owed is the state of the world today and
// the two kinds that work in it, in one sentence.
func TestSharedCheckoutRefusalNamesNoReleaseAsAFutureArrival(t *testing.T) {
	if v := sharedReleaseRE.FindString(SharedCheckoutRefusal); v != "" {
		t.Errorf("the refusal names %q as the release shared images arrive in: no released fugaro builds or refreshes one yet, so it can name no release at all", v)
	}
	if strings.Contains(SharedCheckoutRefusal, ". ") || strings.HasSuffix(SharedCheckoutRefusal, ".") {
		t.Errorf("the refusal reads as more than one sentence: %q", SharedCheckoutRefusal)
	}
}

// TestCheckoutInvalidValue pins that checkout: is an enum of baked, clone
// and shared.
func TestCheckoutInvalidValue(t *testing.T) {
	_, problems := Parse([]byte(webYAML + "    checkout: sometimes\n"))
	if !hasProblem(problems, "workflows.web.checkout", "must be baked or clone or shared; shared runs a shared dependency-layer image", 0) {
		t.Fatalf("problems = %v", problems)
	}
}

// TestCheckoutBadValueCorpus is testdata/config/invalid/checkout-bad-value.yaml
// (the schema corpus: fugaro.schema.json's checkout enum had no corpus case),
// read from disk like TestGoBase's and TestJavaServicesBase's corpus cases:
// it must fail for exactly the one reason the file exists to pin.
func TestCheckoutBadValueCorpus(t *testing.T) {
	data, err := os.ReadFile("../../testdata/config/invalid/checkout-bad-value.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if _, ps := Parse(data); len(ps) != 1 || ps[0].Path != "workflows.web.checkout" || !strings.Contains(ps[0].Message, "must be baked or clone") {
		t.Fatalf("problems = %v, want exactly one at workflows.web.checkout: must be baked or clone", ps)
	}
}

// TestCheckoutCloneRefusesLegacyBase (review finding 4, LOW): a base:
// alongside a checkout kind is refused rather than silently ignored. Since
// the 0.7.0 cut every base: (the legacy go, java-services, web-node, and base
// itself) is refused by the shared legacyBaseMessage; this pins that the
// refusal still holds with checkout: clone, and that it is exactly one
// problem (not doubled by a clone-specific copy).
//
// Mutation (run, restore): remove the `if w.Base != ""` refusal from
// validate.go's workflow loop — this test then wrongly accepts every base:
// with checkout: clone.
func TestCheckoutCloneRefusesLegacyBase(t *testing.T) {
	for _, base := range []string{"go", "java-services", "web-node", "base"} {
		yaml := "\nversion: 1\nproject: aurora\ngit:\n  provider: github\nworkflows:\n  web:\n    base: " + base +
			"\n    checkout: clone\n    commands:\n      build: x\n      test: x\n"
		_, ps := Parse([]byte(yaml))
		if len(ps) != 1 || ps[0].Path != "workflows.web.base" || !strings.Contains(ps[0].Message, "was removed in 0.7.0") {
			t.Errorf("base %s: problems = %v, want exactly one at workflows.web.base: was removed in 0.7.0", base, ps)
		}
	}
	// No base: at all resolves, and the retired checkout value drops to baked.
	cfg, problems := Parse([]byte(cloneYAML + "    checkout: clone\n"))
	if len(problems) > 0 {
		t.Fatalf("checkout: clone with no base: unexpected problems: %v", problems)
	}
	if cfg.Workflows["web"].Checkout != CheckoutBaked {
		t.Fatalf("checkout = %q, want %q", cfg.Workflows["web"].Checkout, CheckoutBaked)
	}
}

// TestCheckoutCloneLegacyBaseCorpus is
// testdata/config/invalid/checkout-clone-legacy-base.yaml, read from disk
// like TestCheckoutBadValueCorpus: exactly one problem, the cut's base:
// refusal.
func TestCheckoutCloneLegacyBaseCorpus(t *testing.T) {
	data, err := os.ReadFile("../../testdata/config/invalid/checkout-clone-legacy-base.yaml")
	if err != nil {
		t.Fatal(err)
	}
	const msg = "was removed in 0.7.0"
	if _, ps := Parse(data); len(ps) != 1 || ps[0].Path != "workflows.web.base" || !strings.Contains(ps[0].Message, msg) {
		t.Fatalf("problems = %v, want exactly one at workflows.web.base: %s", ps, msg)
	}
}

// TestValidMiseTool is a table test of the single gate validateImage uses
// for every image.tools entry. Every image.tools key or version reaches a
// Dockerfile or a generated mise config verbatim (design base-image.md
// section 4), so this charset is a strict allowlist, not a denylist: each
// bad case below is a valid prefix plus exactly one character (or, for the
// length caps, one byte) that must not be let through. A regex or cap
// change that lets any of these pass is a real security regression
// (arbitrary code execution through a mise backend such as cargo:, go:,
// npm:, asdf:/vfox: or ubi:/github:/aqua:, per the ExecutableKeys ruling
// above).
func TestValidMiseTool(t *testing.T) {
	for _, name := range []string{"npm:@scope/pkg", "aqua:owner/repo", "node"} {
		if !ValidMiseTool(name, "1.0.0") {
			t.Errorf("ValidMiseTool(%q, \"1.0.0\") = false, want true", name)
		}
	}
	for _, version := range []string{"temurin-25", "24.19.0"} {
		if !ValidMiseTool("node", version) {
			t.Errorf("ValidMiseTool(\"node\", %q) = false, want true", version)
		}
	}
	badVersions := []string{
		"24\"", "24'", "24\\", "24\n", "24 ", "24;", "24$x", "24`x`",
		"24/x", "24@x", "24%", "24\x00", "２４", "-24",
	}
	for _, v := range badVersions {
		if ValidMiseTool("node", v) {
			t.Errorf("ValidMiseTool(\"node\", %q) = true, want false", v)
		}
	}
	badNames := []string{
		`node"`, "node\n", "node x", "node=", "node]", "!node", "Node", "-node", "ｎode",
	}
	for _, name := range badNames {
		if ValidMiseTool(name, "1.0.0") {
			t.Errorf("ValidMiseTool(%q, \"1.0.0\") = true, want false", name)
		}
	}
}

// TestValidMiseToolLengthCaps pins the exact boundary of each cap: the
// longest accepted key or version, and one byte past it.
func TestValidMiseToolLengthCaps(t *testing.T) {
	longName := strings.Repeat("a", maxMiseToolNameLen)
	if !ValidMiseTool(longName, "1.0.0") {
		t.Errorf("a %d-byte name must be valid", maxMiseToolNameLen)
	}
	if ValidMiseTool(longName+"a", "1.0.0") {
		t.Errorf("a %d-byte name must be refused", maxMiseToolNameLen+1)
	}
	longVersion := strings.Repeat("1", maxMiseToolVersionLen)
	if !ValidMiseTool("node", longVersion) {
		t.Errorf("a %d-byte version must be valid", maxMiseToolVersionLen)
	}
	if ValidMiseTool("node", longVersion+"1") {
		t.Errorf("a %d-byte version must be refused", maxMiseToolVersionLen+1)
	}
}

// TestImageToolsVersionMustBeAQuotedString pins the ruling that an
// image.tools version must be a YAML string scalar: "python: 3.10" is an
// unquoted YAML float (a human reading it expects the string "3.10"), and
// schemas/fugaro.schema.json already requires a JSON string there, so Go
// must refuse it rather than silently stringify it (looser than the
// schema). A plain scalar YAML does not resolve as a number, bool or null,
// such as temurin-25, stays accepted without quotes.
func TestImageToolsVersionMustBeAQuotedString(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"3.10", "must be a quoted string version"},
		{"24", "must be a quoted string version"},
		{"25.00", "must be a quoted string version"},
		{"true", "must be a quoted string version"},
		{`"24.19.0"`, ""},
		{"temurin-25", ""},
	} {
		y := strings.Replace(baseYAML, "    commands:", "    image: { tools: { node: "+tc.value+" } }\n    commands:", 1)
		_, problems := Parse([]byte(y))
		got := ""
		for _, p := range problems {
			got += p.String() + "\n"
		}
		if (tc.want == "") != (got == "") || (tc.want != "" && !strings.Contains(got, tc.want)) {
			t.Errorf("node: %s: problems %q, want %q", tc.value, got, tc.want)
		}
	}
}

// TestServicesCorpusGetsUniformDefaults: testdata/config/valid/services.yaml
// (the java-services replacement, design base-image.md §5) gets the uniform
// defaults (B10), not the old java-services base's 16Gi.
func TestServicesCorpusGetsUniformDefaults(t *testing.T) {
	data, err := os.ReadFile("../../testdata/config/valid/services.yaml")
	if err != nil {
		t.Fatal(err)
	}
	cfg, problems := Parse(data)
	if len(problems) > 0 {
		t.Fatalf("unexpected problems: %v", problems)
	}
	w := cfg.Workflows["server"]
	if w.Resources.CPU != 4 || w.Resources.Memory != "8Gi" ||
		!slices.Equal(w.Commands.Reports, []string{"**/junit*.xml", "**/build/test-results/**/*.xml"}) {
		t.Errorf("defaults = %+v, reports %v", w.Resources, w.Commands.Reports)
	}
}

// keyFilesYAML is webYAML with an image.key_files list, each entry written as
// the JSON string a YAML parser reads back as itself (so a control character
// or a backslash is the one under test, not a YAML escape).
func keyFilesYAML(entries ...string) string {
	quoted := make([]string, len(entries))
	for i, e := range entries {
		quoted[i] = strconv.Quote(e)
	}
	return webYAML + "    image: { key_files: [" + strings.Join(quoted, ", ") + "] }\n"
}

// TestValidateImageKeyFilesRefusesEscapes: an image.key_files entry is one
// path inside the repository, and validateImage refuses everything that could
// name something else: an absolute path, a .. segment, .git, the repository
// root, a path that is not clean, a backslash (git reads it as an escape in a
// pathspec) and a control character (the entry reaches a Dockerfile line).
// Each refusal names the entry by its index, and never echoes the value.
func TestValidateImageKeyFilesRefusesEscapes(t *testing.T) {
	for _, tc := range []struct{ name, entry, msg string }{
		{"absolute", "/etc/passwd", "not an absolute one"},
		{"a parent segment", "../outside", ".. segment"},
		{"a parent segment in the middle", "a/../../etc/passwd", ".. segment"},
		{"a bare parent", "..", ".. segment"},
		{".git/config", ".git/config", "inside .git"},
		{"the .git directory", ".git", "inside .git"},
		{"the repository root", ".", "repository root"},
		{"a trailing slash", "patches/", "clean path"},
		{"a doubled slash", "a//b", "clean path"},
		{"a dot segment", "./patches", "clean path"},
		{"a dot segment in the middle", "a/./b", "clean path"},
		{"empty", "", "must not be empty"},
		{"only spaces", "   ", "must not be empty"},
		{"a backslash", `a\b`, "no backslash"},
		{"an escape sequence", "a\x1bb", "control character"},
		{"a newline", "a\nb", "control character"},
		{"over the length cap", strings.Repeat("a", maxImageKeyFilePath+1), "at most 200 characters"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems := Parse([]byte(keyFilesYAML(tc.entry)))
			if !hasProblem(problems, "workflows.web.image.key_files[0]", tc.msg, 0) {
				t.Fatalf("problems = %v, want one at image.key_files[0] ~ %q", problems, tc.msg)
			}
			for _, p := range problems {
				if strings.ContainsAny(p.Message, "\x1b\n\r") {
					t.Errorf("the refusal echoes the value into the message: %q", p.Message)
				}
			}
		})
	}
}

// TestValidateImageKeyFilesRefusesGlobsAndDuplicates: an entry is the path it
// is, not a pattern (the rebuild key turns it into a doublestar glob, so a
// pattern would key the image on files the install never reads), and the list
// carries each path once, within its cap. A path that is only unusual is
// accepted: the point is a strict shape, not a short list of blessed names.
func TestValidateImageKeyFilesRefusesGlobsAndDuplicates(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []string
		msg     string
	}{
		{"a star", []string{"*.patch"}, "no glob"},
		{"a doublestar", []string{"**/*.patch"}, "no glob"},
		{"a character class", []string{"p[abc]"}, "no glob"},
		{"a brace group", []string{"p{a,b}"}, "no glob"},
		{"a question mark", []string{"patch?"}, "no glob"},
		{"a duplicate", []string{"patches", "vendor/x", "patches"}, "duplicates image.key_files[0]"},
		{"over the cap", caps(maxImageKeyFiles + 1), "at most 32 entries"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, problems := Parse([]byte(keyFilesYAML(tc.entries...)))
			if !hasProblem(problems, "workflows.web.image.key_files", tc.msg, 0) &&
				!hasProblem(problems, "workflows.web.image.key_files[2]", tc.msg, 0) &&
				!hasProblem(problems, "workflows.web.image.key_files[0]", tc.msg, 0) {
				t.Fatalf("problems = %v, want one ~ %q", problems, tc.msg)
			}
		})
	}
	for _, tc := range []struct {
		name    string
		entries []string
	}{
		{"a directory", []string{"patches"}},
		{"a file in a directory", []string{".yarn/patches/left-pad.patch"}},
		{"several", []string{"patches", "vendor/toolchain.toml", ".pnpmfile.cjs"}},
		{"a space", []string{"vendor/my tool"}},
		{"a non-ASCII path", []string{"vendor/café/tool"}},
		{"at the cap", caps(maxImageKeyFiles)},
		{"at the length cap", []string{strings.Repeat("a", maxImageKeyFilePath)}},
	} {
		t.Run("valid "+tc.name, func(t *testing.T) {
			cfg, problems := Parse([]byte(keyFilesYAML(tc.entries...)))
			if len(problems) > 0 {
				t.Fatalf("unexpected problems: %v", problems)
			}
			if !slices.Equal(cfg.Workflows["web"].Image.KeyFiles, tc.entries) {
				t.Fatalf("image.key_files = %v, want %v", cfg.Workflows["web"].Image.KeyFiles, tc.entries)
			}
			if cfg.Workflows["web"].Image.IsZero() {
				t.Fatal("image.key_files alone leaves Image.IsZero")
			}
		})
	}
}

// caps is n distinct key-file entries, each valid.
func caps(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("patches/%02d.patch", i)
	}
	return out
}
