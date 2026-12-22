package skillset

import (
	"strings"
	"testing"
)

func sha(c string) string { return strings.Repeat(c, 64) }

func goodPin() *Pin {
	return &Pin{ManifestSHA256: sha("a"), Files: []File{
		{Plugin: PluginProject, Path: "skills/lint/SKILL.md", SHA256: sha("b"), Size: 10, Mode: ModeFile},
		{Plugin: "tools", Path: "hooks/fmt.sh", SHA256: sha("c"), Size: 5, Mode: ModeExec},
	}}
}

func TestSkillsPinValidate(t *testing.T) {
	if err := goodPin().Validate(); err != nil {
		t.Fatalf("a good pin is refused: %v", err)
	}
	for name, mut := range map[string]func(*Pin){
		"manifest sha":   func(p *Pin) { p.ManifestSHA256 = "abc" },
		"no files":       func(p *Pin) { p.Files = nil },
		"file sha":       func(p *Pin) { p.Files[0].SHA256 = sha("B") },
		"negative size":  func(p *Pin) { p.Files[0].Size = -1 },
		"duplicate":      func(p *Pin) { p.Files[1] = p.Files[0] },
		"over byte cap":  func(p *Pin) { p.Files[0].Size, p.Files[1].Size = MaxBytes, 1 },
		"over file cap":  func(p *Pin) { p.Files = make([]File, MaxFiles+1) },
		"absolute path":  func(p *Pin) { p.Files[0].Path = "/etc/passwd" },
		"parent path":    func(p *Pin) { p.Files[0].Path = "../x" },
		"unclean path":   func(p *Pin) { p.Files[0].Path = "skills//x" },
		"inner dotdot":   func(p *Pin) { p.Files[0].Path = "skills/../../x" },
		"backslash path": func(p *Pin) { p.Files[0].Path = `skills\x` },
		"dot path":       func(p *Pin) { p.Files[0].Path = "." },
	} {
		p := goodPin()
		mut(p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s: pin accepted", name)
		}
	}
}

func TestSkillsPinRefusesUnsafePluginAndMode(t *testing.T) {
	for _, name := range []string{"", "..", ".", "a/b", "../x", ".hidden", "fugaro", "a..b", strings.Repeat("x", 65)} {
		p := goodPin()
		p.Files[0].Plugin = name
		if err := p.Validate(); err == nil {
			t.Errorf("plugin %q accepted", name)
		}
	}
	for _, mode := range []string{"", "0777", "0600", "644", "0o644"} {
		p := goodPin()
		p.Files[0].Mode = mode
		if err := p.Validate(); err == nil {
			t.Errorf("mode %q accepted", mode)
		}
	}
}

func TestParseManifest(t *testing.T) {
	m := &Manifest{Version: ManifestVersion, Files: goodPin().Files}
	data, err := m.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseManifest(data)
	if err != nil || len(got.Files) != 2 || got.Version != 1 {
		t.Fatalf("round trip = %+v, %v", got, err)
	}
	pin := PinOf(data, got)
	if pin == nil || pin.Validate() != nil {
		t.Fatalf("PinOf = %+v", pin)
	}
	if PinOf([]byte(`{"version":1,"files":[]}`), &Manifest{Version: 1}) != nil {
		t.Fatal("an empty set pins a field")
	}

	// A newer writer: an unknown key is skipped, an unknown version read.
	newer := strings.Replace(string(data), `"version": 1,`, `"version": 2, "signed_by": "x",`, 1)
	got, err = ParseManifest([]byte(newer))
	if err != nil || got.Version != 2 || len(got.Files) != 2 {
		t.Fatalf("newer manifest = %+v, %v", got, err)
	}

	// A known field with a bad value fails closed.
	bad := strings.Replace(string(data), `"mode": "0755"`, `"mode": "4755"`, 1)
	if _, err := ParseManifest([]byte(bad)); err == nil {
		t.Fatal("a setuid mode was accepted")
	}
	if _, err := ParseManifest([]byte("{")); err == nil {
		t.Fatal("garbage was accepted")
	}
}

func TestObjectKey(t *testing.T) {
	if got := ObjectKey(sha("d")); got != "fugaro/skills/objects/"+sha("d") {
		t.Fatal(got)
	}
	if !strings.HasPrefix(ManifestKey, "fugaro/skills/") {
		t.Fatal(ManifestKey)
	}
}
