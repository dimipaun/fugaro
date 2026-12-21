// Package skillset is the project's published skill set: the manifest an
// owner publishes under fugaro/skills/, the pin a launch copies into the task,
// and the rules both are held to (docs/cloud-skills-plugins/contract.md).
//
// The rules here are pure; publish.go reads a folder and writes through a Store.
package skillset

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strings"
)

const (
	// ManifestKey is the object that lists the published set; it is written
	// last by a publish, so a reader never sees a manifest naming a missing
	// object.
	ManifestKey = "fugaro/skills/manifest.json"
	// ObjectPrefix holds file bytes by sha256. Objects are never deleted by a
	// publish, so an old pin stays readable.
	ObjectPrefix = "fugaro/skills/objects/"
	// ManifestVersion is the manifest version this release writes.
	ManifestVersion = 1
	// MaxFiles and MaxBytes cap a set, so a pin stays far under the run
	// record's size limit and a run's download stays bounded.
	MaxFiles = 2000
	MaxBytes = 64 << 20
	// PluginProject is the plugin loose skills and commands are wrapped in.
	PluginProject = "project"
	// ModeFile and ModeExec are the only modes a published file carries.
	ModeFile = "0644"
	ModeExec = "0755"
)

// ObjectKey is the store key of the bytes whose sha256 is sha.
func ObjectKey(sha string) string { return ObjectPrefix + sha }

// File is one published file: its plugin, its path within that plugin, and
// what its bytes must hash and measure to.
type File struct {
	Plugin string `json:"plugin"`
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"`
}

// FileMode is the permission bits Mode names; Validate has already refused
// any other value.
func (f File) FileMode() fs.FileMode {
	if f.Mode == ModeExec {
		return 0o755
	}
	return 0o644
}

// Manifest is fugaro/skills/manifest.json.
type Manifest struct {
	Version int    `json:"version"`
	Files   []File `json:"files"`
}

// Pin is the set a launch pinned (task.Spec.Skills): the manifest's sha256
// and its files, so a retry or resume of the task loads the same bytes.
type Pin struct {
	ManifestSHA256 string `json:"manifest_sha256"`
	Files          []File `json:"files"`
}

var (
	shaRE    = regexp.MustCompile(`^[0-9a-f]{64}$`)
	pluginRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// PluginNameProblem reports what is wrong with a plugin name, or "". A name
// is one path segment, so a plugin folder can never escape its parent.
func PluginNameProblem(name string) string {
	if !pluginRE.MatchString(name) || strings.Contains(name, "..") {
		return "must be one path segment of letters, digits, '.', '_' or '-'"
	}
	return ""
}

// PathProblem reports what is wrong with a file's path within its plugin, or
// "": it is relative, clean and stays inside the plugin folder.
func PathProblem(p string) string {
	switch {
	case p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, `\`):
		return "must be a relative slash-separated path"
	case path.Clean(p) != p || p == "." || p == ".." || strings.HasPrefix(p, "../"):
		return "must be clean and stay inside its plugin"
	}
	return ""
}

// Validate checks a pin; it fails closed, as a runner lays its files out on
// disk.
func (p *Pin) Validate() error {
	if !shaRE.MatchString(p.ManifestSHA256) {
		return fmt.Errorf("skills: manifest_sha256 %q must be 64 lower-case hex digits", p.ManifestSHA256)
	}
	if len(p.Files) == 0 {
		return fmt.Errorf("skills: a pin names at least one file")
	}
	return validateFiles(p.Files)
}

// validateFiles holds a file list to the shared rules: each file well formed,
// no plugin/path twice, and the whole within the caps.
func validateFiles(files []File) error {
	if len(files) > MaxFiles {
		return fmt.Errorf("skills: %d files, over the cap of %d", len(files), MaxFiles)
	}
	seen := map[string]bool{}
	var total int64
	for _, f := range files {
		if p := PluginNameProblem(f.Plugin); p != "" {
			return fmt.Errorf("skills: plugin %q %s", f.Plugin, p)
		}
		if f.Plugin == PluginFugaro {
			return fmt.Errorf("skills: plugin %q is reserved", f.Plugin)
		}
		if p := PathProblem(f.Path); p != "" {
			return fmt.Errorf("skills: %s/%s %s", f.Plugin, f.Path, p)
		}
		if !shaRE.MatchString(f.SHA256) {
			return fmt.Errorf("skills: %s/%s sha256 must be 64 lower-case hex digits", f.Plugin, f.Path)
		}
		if f.Mode != ModeFile && f.Mode != ModeExec {
			return fmt.Errorf("skills: %s/%s mode %q must be %s or %s", f.Plugin, f.Path, f.Mode, ModeFile, ModeExec)
		}
		if f.Size < 0 || f.Size > MaxBytes {
			return fmt.Errorf("skills: %s/%s size %d is out of range", f.Plugin, f.Path, f.Size)
		}
		key := f.Plugin + "/" + f.Path
		if seen[key] {
			return fmt.Errorf("skills: %s appears twice", key)
		}
		seen[key] = true
		total += f.Size
	}
	if total > MaxBytes {
		return fmt.Errorf("skills: %d bytes in total, over the cap of %d", total, MaxBytes)
	}
	return nil
}

// ParseManifest reads a manifest. A key it does not know is skipped, and a
// version it does not know is read for the fields it knows: the caller warns
// when Version is not ManifestVersion. The files are held to the same rules
// as a pin, so a bad manifest refuses the launch rather than the run.
func ParseManifest(data []byte) (*Manifest, error) {
	var m Manifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("skills manifest: %w", err)
	}
	if err := validateFiles(m.Files); err != nil {
		return nil, err
	}
	return &m, nil
}

// Marshal is the manifest's bytes as a publish writes them.
func (m *Manifest) Marshal() ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetIndent("", "  ")
	if err := enc.Encode(m); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// PinOf is the pin for a manifest read as data; nil when the set is empty, so
// a launch on a project with no published skills writes no field.
func PinOf(data []byte, m *Manifest) *Pin {
	if len(m.Files) == 0 {
		return nil
	}
	sum := sha256.Sum256(data)
	return &Pin{ManifestSHA256: hex.EncodeToString(sum[:]), Files: m.Files}
}
