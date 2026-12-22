package runner

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/skillset"
)

// skillObjects is the read a skill layout needs from the runs bucket.
type skillObjects interface {
	ReadMaxStrict(ctx context.Context, key string, limit int) ([]byte, int64, error)
}

const (
	pluginManifest = ".claude-plugin/plugin.json"
	pluginMCP      = ".mcp.json"
)

// layOutSkills downloads the task's pinned skill set into the state
// directory, outside the checkout and ~/.claude, where graphify's skill sweep
// never rewrites it (F8), and records one plugin folder per plugin for the
// coding stages. No pin, no folder.
func (r *run) layOutSkills(ctx context.Context) error {
	pin := r.spec.Skills
	// A review, artifact or evaluate run's stages set their own setting sources or plan
	// only, so no stage would load the folders: skip the download.
	if pin == nil || r.review || r.artifact || r.evaluate {
		return nil
	}
	if r.d.Bucket == nil {
		if r.d.Local {
			// A local run uses the machine's own skills; the pin is for the cloud.
			r.d.Log.Info("skills: a local run has no runs bucket; the pinned skill set is not loaded")
			return nil
		}
		return errors.New("skills: this run has no runs bucket to read the project's skills from")
	}
	root := filepath.Join(r.d.StateDir, "skills")
	// A second execution of the run lays the set out afresh from the pin.
	if err := os.RemoveAll(root); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	dirs, err := LayOutSkills(ctx, r.d.Bucket, pin, root)
	if err != nil {
		return err
	}
	r.pluginDirs = dirs
	r.d.Log.Info("skills: loaded the project's skill set", "plugins", len(dirs), "files", len(pin.Files), "manifest", pin.ManifestSHA256)
	return nil
}

// LayOutSkills writes each pinned file under root/<plugin>/<path> once its
// bytes match the pin's size and sha256, and returns the plugin folders. It
// drops each plugin's .mcp.json and the mcpServers key of its plugin.json, so
// no plugin MCP server can start even if --strict-mcp-config regressed (fail
// closed), and gives a plugin with no plugin.json (the loose skills) one.
func LayOutSkills(ctx context.Context, b skillObjects, pin *skillset.Pin, root string) ([]string, error) {
	if err := pin.Validate(); err != nil {
		return nil, err
	}
	var plugins []string
	hasManifest := map[string]bool{}
	for _, f := range pin.Files {
		if !slices.Contains(plugins, f.Plugin) {
			plugins = append(plugins, f.Plugin)
		}
		name := f.Plugin + "/" + f.Path
		if f.Path == pluginMCP {
			continue
		}
		data, _, err := b.ReadMaxStrict(ctx, skillset.ObjectKey(f.SHA256), int(f.Size))
		switch {
		case errors.Is(err, blobx.ErrTooLarge):
			return nil, fmt.Errorf("skills: %s does not match its pinned size", name)
		case errors.Is(err, blobx.ErrForbidden), errors.Is(err, os.ErrPermission), errors.Is(err, blobx.ErrNotExist):
			return nil, fmt.Errorf("skills: reading %s was refused or it is missing (%v); run fugaro update", name, err)
		case err != nil:
			return nil, fmt.Errorf("skills: reading %s: %w", name, err)
		}
		sum := sha256.Sum256(data)
		if int64(len(data)) != f.Size || hex.EncodeToString(sum[:]) != f.SHA256 {
			return nil, fmt.Errorf("skills: %s does not match its pinned sha256 and size", name)
		}
		if f.Path == pluginManifest {
			hasManifest[f.Plugin] = true
			if data, err = dropMCPServers(data); err != nil {
				return nil, fmt.Errorf("skills: %s: %w", name, err)
			}
		}
		if err := writeSkillFile(root, f.Plugin, f.Path, data, f.FileMode()); err != nil {
			return nil, err
		}
	}
	slices.Sort(plugins)
	dirs := make([]string, len(plugins))
	for i, p := range plugins {
		if !hasManifest[p] {
			data, _ := json.Marshal(map[string]string{"name": p})
			if err := writeSkillFile(root, p, pluginManifest, data, 0o644); err != nil {
				return nil, err
			}
		}
		dirs[i] = filepath.Join(root, p)
	}
	return dirs, nil
}

// dropMCPServers is plugin.json without its mcpServers key.
func dropMCPServers(data []byte) ([]byte, error) {
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("not a JSON object: %w", err)
	}
	if _, ok := doc["mcpServers"]; !ok {
		return data, nil
	}
	delete(doc, "mcpServers")
	return json.Marshal(doc)
}

// writeSkillFile writes one file under root/plugin, refusing any path that
// would leave it (the pin's own rules already refuse one) or a file already
// there.
func writeSkillFile(root, plugin, path string, data []byte, mode os.FileMode) error {
	rel := filepath.Join(plugin, filepath.FromSlash(path))
	if !filepath.IsLocal(rel) {
		return fmt.Errorf("skills: %s/%s leaves the skills folder", plugin, path)
	}
	full := filepath.Join(root, rel)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	f, err := os.OpenFile(full, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return fmt.Errorf("skills: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("skills: %w", err)
	}
	return os.Chmod(full, mode)
}
