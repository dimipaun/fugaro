package skillset

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/redact"
)

// PluginFugaro is Fugaro's own plugin, never published: a run cannot launch
// runs (R3).
const PluginFugaro = "fugaro"

// Collected is one file of a folder about to be published, with its bytes.
type Collected struct {
	File
	Data []byte
}

// Set is what Collect read from a folder.
type Set struct {
	Files []Collected
	// MCP names each plugin that declares an MCP server: published as files,
	// never started (D4541).
	MCP []string
	// Skipped names each top-level entry that is not a plugin, a loose skill
	// or commands/, so it is not published.
	Skipped []string
	bytes   int64
}

// Collect reads dir in the publish layout (R2): each subfolder holding
// .claude-plugin/plugin.json is a plugin; each holding SKILL.md is a loose
// skill; a top-level commands/ holds loose commands. Loose skills and commands
// form the plugin "project". A symlink or any other non-regular file refuses
// the whole set, so a link to a credentials file is never followed.
func Collect(dir string) (*Set, error) {
	st, err := os.Stat(dir)
	if err != nil {
		return nil, err
	}
	if !st.IsDir() {
		return nil, fmt.Errorf("%s is not a folder", dir)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	set := &Set{}
	for _, e := range entries {
		name, full := e.Name(), filepath.Join(dir, e.Name())
		if e.Type()&fs.ModeSymlink != 0 || (!e.IsDir() && !e.Type().IsRegular()) {
			return nil, fmt.Errorf("%s is a symlink or not a regular file", name)
		}
		if !e.IsDir() {
			set.Skipped = append(set.Skipped, name)
			continue
		}
		switch {
		case isRegular(filepath.Join(full, ".claude-plugin", "plugin.json")):
			if p := PluginNameProblem(name); p != "" {
				return nil, fmt.Errorf("plugin %q %s", name, p)
			}
			if name == PluginFugaro || name == PluginProject {
				return nil, fmt.Errorf("plugin name %q is reserved", name)
			}
			if err := pluginJSONProblem(full); err != nil {
				return nil, fmt.Errorf("plugin %q: %w", name, err)
			}
			if err := set.walk(full, name, ""); err != nil {
				return nil, err
			}
			if declaresMCP(full) {
				set.MCP = append(set.MCP, name)
			}
		case isRegular(filepath.Join(full, "SKILL.md")):
			if err := set.walk(full, PluginProject, "skills/"+name+"/"); err != nil {
				return nil, err
			}
		case name == "commands":
			if err := set.walk(full, PluginProject, "commands/"); err != nil {
				return nil, err
			}
		default:
			set.Skipped = append(set.Skipped, name+"/")
		}
	}
	slices.SortFunc(set.Files, func(a, b Collected) int {
		return strings.Compare(a.Plugin+"/"+a.Path, b.Plugin+"/"+b.Path)
	})
	if err := validateFiles(set.files()); err != nil {
		return nil, err
	}
	return set, nil
}

// walk adds every file under root to plugin at prefix + its path below root.
func (s *Set) walk(root, plugin, prefix string) error {
	return filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		shown := filepath.ToSlash(filepath.Join(filepath.Base(root), rel))
		if d.Type()&fs.ModeSymlink != 0 || (!d.IsDir() && !d.Type().IsRegular()) {
			return fmt.Errorf("%s is a symlink or not a regular file", shown)
		}
		if d.IsDir() {
			return nil
		}
		if len(s.Files) >= MaxFiles {
			return fmt.Errorf("over %d files", MaxFiles)
		}
		data, err := config.ReadRegular(p, MaxBytes-s.bytes)
		if err != nil {
			return err
		}
		s.bytes += int64(len(data))
		// A published file reaches every repository's runs, so a pasted
		// credential refuses the whole publish (D4547).
		if found := redact.Detect(string(data)); len(found) > 0 {
			return fmt.Errorf("%s line %d looks like a %s: remove it", shown, found[0].Line, found[0].Pattern)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		mode := ModeFile
		if info.Mode().Perm()&0o111 != 0 {
			mode = ModeExec
		}
		sum := sha256.Sum256(data)
		s.Files = append(s.Files, Collected{File: File{
			Plugin: plugin, Path: prefix + filepath.ToSlash(rel),
			SHA256: hex.EncodeToString(sum[:]), Size: int64(len(data)), Mode: mode,
		}, Data: data})
		return nil
	})
}

func (s *Set) files() []File {
	out := make([]File, len(s.Files))
	for i, c := range s.Files {
		out[i] = c.File
	}
	return out
}

// Manifest is the manifest this set publishes.
func (s *Set) Manifest() *Manifest {
	return &Manifest{Version: ManifestVersion, Files: s.files()}
}

// Plugins is the set's plugin names, sorted, each once.
func (s *Set) Plugins() []string {
	var out []string
	for _, f := range s.Files {
		if !slices.Contains(out, f.Plugin) {
			out = append(out, f.Plugin)
		}
	}
	return out
}

func isRegular(p string) bool {
	fi, err := os.Lstat(p)
	return err == nil && fi.Mode().IsRegular()
}

// pluginJSONProblem refuses a plugin.json that is not a JSON object, which
// Claude Code would reject at load.
func pluginJSONProblem(dir string) error {
	data, err := config.ReadRegular(filepath.Join(dir, ".claude-plugin", "plugin.json"), MaxBytes)
	if err != nil {
		return err
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil || doc == nil {
		return errors.New("plugin.json must be a JSON object")
	}
	return nil
}

// declaresMCP reports whether a plugin folder names an MCP server: a
// .mcp.json at its root, or mcpServers in its plugin.json.
func declaresMCP(dir string) bool {
	if isRegular(filepath.Join(dir, ".mcp.json")) {
		return true
	}
	data, err := config.ReadRegular(filepath.Join(dir, ".claude-plugin", "plugin.json"), MaxBytes)
	if err != nil {
		return false
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(data, &doc) != nil {
		return false
	}
	_, ok := doc["mcpServers"]
	return ok
}

// Store is the bucket a publish writes to.
type Store interface {
	Exists(ctx context.Context, key string) (bool, error)
	// Create writes key only if absent; an object already there is not an
	// error, since its key is its content's hash.
	Create(ctx context.Context, key string, data []byte) error
	// PutManifest replaces the manifest.
	PutManifest(ctx context.Context, data []byte) error
}

// Publish uploads each object the store lacks, then writes the manifest last,
// so a reader never sees a manifest naming a missing object. It returns the
// manifest's bytes and how many objects it uploaded.
func Publish(ctx context.Context, st Store, set *Set) ([]byte, int, error) {
	manifest, err := set.Manifest().Marshal()
	if err != nil {
		return nil, 0, err
	}
	uploaded := 0
	done := map[string]bool{}
	for _, c := range set.Files {
		if done[c.SHA256] {
			continue
		}
		done[c.SHA256] = true
		key := ObjectKey(c.SHA256)
		ok, err := st.Exists(ctx, key)
		if err != nil {
			return nil, uploaded, fmt.Errorf("reading %s: %w", key, err)
		}
		if ok {
			continue
		}
		if err := st.Create(ctx, key, c.Data); err != nil {
			return nil, uploaded, fmt.Errorf("writing %s: %w", key, err)
		}
		uploaded++
	}
	if err := st.PutManifest(ctx, manifest); err != nil {
		return nil, uploaded, fmt.Errorf("writing %s: %w", ManifestKey, err)
	}
	return manifest, uploaded, nil
}
