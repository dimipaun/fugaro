package localcfg

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/dimipaun/fugaro/internal/config"
)

// The project layer's cache (docs/layered-config/spec.md §7, decision
// L13): unlike the shared config's and the recipes', it is never "fresh".
// Every command reads the bucket; the entry stands in only when the bucket
// cannot be reached at all, for SharedOfflineFor.

// layerCachePath is $XDG_CACHE_HOME/fugaro/project-repos/<project>.json,
// else under ~/.cache.
func layerCachePath(getenv func(string) string, project string) (string, error) {
	return cachePath(getenv, "project-repos", project)
}

// LoadReposCache is the project's cached project layer, whatever its age:
// the caller decides with UsableOffline and parses YAML again on every use.
// Any trouble is a miss.
func LoadReposCache(getenv func(string) string, project string) (SharedCacheEntry, bool) {
	path, err := layerCachePath(getenv, project)
	if err != nil {
		return SharedCacheEntry{}, false
	}
	data, err := os.ReadFile(path)
	if err != nil || len(data) > 6*config.ReposMaxBytes+1024 {
		return SharedCacheEntry{}, false
	}
	var e SharedCacheEntry
	if json.Unmarshal(data, &e) != nil || e.GCPProject == "" || e.Bucket == "" || e.CheckedAt.IsZero() || e.YAML == "" || len(e.YAML) > config.ReposMaxBytes {
		return SharedCacheEntry{}, false
	}
	// A copy kept from before the rename, read as no settings, would hide the
	// project's security paths. One that cannot be renamed is a copy to refuse.
	if text, err := config.RenameReposKeys([]byte(e.YAML)); err == nil {
		e.YAML = string(text)
	}
	return e, true
}

// SaveReposCache stores the entry, 0600 in a 0700 directory, atomically.
// Best effort: callers ignore the error.
func SaveReposCache(getenv func(string) string, project string, e SharedCacheEntry) error {
	path, err := layerCachePath(getenv, project)
	if err != nil {
		return err
	}
	if len(e.YAML) > config.ReposMaxBytes {
		return fmt.Errorf("project layer is %d bytes, over the %d byte cap", len(e.YAML), config.ReposMaxBytes)
	}
	if text, err := config.RenameReposKeys([]byte(e.YAML)); err == nil {
		e.YAML = string(text)
	}
	data, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return writeCacheFile(path, data)
}

// DropReposCache removes the entry; a missing one is not an error.
func DropReposCache(getenv func(string) string, project string) error {
	path, err := layerCachePath(getenv, project)
	if err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
