package localcfg

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// localPathOf is the local half beside a project file: <project>.yaml has
// <project>.local.yaml (LocalFile's name), and any other name gets the suffix.
func localPathOf(path string) string {
	return strings.TrimSuffix(path, ".yaml") + ".local.yaml"
}

// LocalHalfPath is the file beside path that holds this machine's own keys.
func LocalHalfPath(path string) string { return localPathOf(path) }

// singleDocument refuses a file that holds a second YAML document: the split
// would drop it without a word. A file that does not parse is left for the
// read that decodes it to refuse by name.
func singleDocument(doc []byte, name string) error {
	dec := yaml.NewDecoder(bytes.NewReader(doc))
	var n yaml.Node
	if dec.Decode(&n) != nil {
		return nil
	}
	if err := dec.Decode(&n); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s holds more than one YAML document: keep a single one", name)
	}
	return nil
}

// ReadConfigFile is the one read of a project's config: <project>.yaml with
// <project>.local.yaml's keys joined in, the local value winning (R4, R13).
// A missing local half is an empty one.
func ReadConfigFile(path string) ([]byte, error) {
	return readConfigFile(path, config.ReadsOldNames())
}

// readConfigFile is ReadConfigFile that takes an old key's name when oldNames
// says so.
func readConfigFile(path string, oldNames bool) ([]byte, error) {
	project, err := readProjectHalf(path, oldNames)
	if err != nil {
		return nil, err
	}
	lp := localPathOf(path)
	local, err := os.ReadFile(lp)
	if errors.Is(err, fs.ErrNotExist) {
		return project, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", lp, err)
	}
	if err := singleDocument(local, lp); err != nil {
		return nil, err
	}
	joined, err := JoinLocal(project, local, IsLocalKey)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", lp, err)
	}
	return joined, nil
}

func readProjectHalf(path string, oldNames bool) ([]byte, error) {
	project, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := singleDocument(project, path); err != nil {
		return nil, err
	}
	if oldNames {
		if project, err = RenameOldKeys(project); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return project, nil
}

// retiredTopLevel are keys Config no longer has that Parse refuses by name,
// so setting them aside would hide its refusal.
var retiredTopLevel = map[string]bool{"project": true, "base_image": true, oldJobShapesKey: true}

// oldJobShapesKey is job_shapes' name before 0.53.0.
const oldJobShapesKey = "profiles"

// RenameOldKeys is a project config with the old name of its key renamed, or
// data itself where there is none or, with an error, it cannot be.
func RenameOldKeys(data []byte) ([]byte, error) {
	return config.RenameTopLevel(data, oldJobShapesKey, "job_shapes")
}

// ErrOldJobShapes refuses a project config that says profiles: read as an
// unknown key it would be a project with no job shapes.
var ErrOldJobShapes = errors.New("profiles is now job_shapes: run fugaro update")

// RenamedKey reports whether k is a top-level key's old name, which every
// reader refuses and no write carries.
func RenamedKey(k string) bool { return k == oldJobShapesKey }

func unknownKey(k string) bool {
	_, known := KeyHome(k)
	return !known && !retiredTopLevel[k]
}

// setAsideUnknown drops the top-level keys this release does not know, and
// names them: a newer teammate's key is not this release's to refuse (R16).
func setAsideUnknown(doc []byte) ([]byte, []string, error) {
	m, err := parseMapping(doc, "the config")
	if err != nil {
		return doc, nil, nil
	}
	var kept []*yaml.Node
	var dropped []string
	for i := 0; i+1 < len(m.Content); i += 2 {
		if unknownKey(m.Content[i].Value) {
			dropped = append(dropped, m.Content[i].Value)
			continue
		}
		kept = append(kept, m.Content[i], m.Content[i+1])
	}
	if len(dropped) == 0 {
		return doc, nil, nil
	}
	step := indentUnit(m)
	m.Content = kept
	out, err := renderMapping(m, step)
	if errors.Is(err, yamledit.ErrUnreadable) {
		return doc, nil, err
	}
	if err != nil {
		return doc, nil, nil
	}
	return out, dropped, nil
}

// ParseJoined is Parse for a document ReadConfigFile returned: the top-level
// keys this release does not know are set aside first, with one warning.
func ParseJoined(data []byte) (*Config, error) {
	data, dropped, err := setAsideUnknown(data)
	if err != nil {
		return nil, fmt.Errorf("local config: %w", err)
	}
	c, err := Parse(data)
	if err != nil {
		return nil, err
	}
	// The ladder's block is known and ignored: fugaro update says when it goes.
	dropped = slices.DeleteFunc(dropped, func(k string) bool { return k == RetiredEscalationKey })
	if len(dropped) > 0 {
		c.AddWarning(fmt.Sprintf("the config holds %s, which this release does not know: left as it is", strings.Join(dropped, ", ")))
	}
	return c, nil
}

// splitForWrite is the two halves WriteConfigFile writes for data: derived
// keys are dropped, the existing project file's unknown keys are carried, and
// the local keys move out. A nil local half means there is none.
// The project half keeps data's bytes unless an unknown key has to be carried
// or a cut by lines is not safe (cutPairs, SplitLocal): then it is re-rendered.
func splitForWrite(path string, data []byte) (project, local []byte, err error) {
	m, err := parseMapping(data, "the config")
	if err != nil {
		return nil, nil, err
	}
	existing, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := singleDocument(existing, path); err != nil {
		return nil, nil, err
	}
	step := indentUnit(m)
	old, oldErr := parseMapping(existing, path)
	var kept []*yaml.Node
	dropped := map[int]bool{}
	for i := 0; i+1 < len(m.Content); i += 2 {
		// A derived key is never added, but one the file already holds is a
		// value a person set (bucket_url for a fixture bucket, registry for the
		// legacy images): dropping it would change what the next read computes.
		if k := m.Content[i].Value; !NeverWritten(k) || (oldErr == nil && pairIndex(old, k) >= 0) {
			kept = append(kept, m.Content[i], m.Content[i+1])
		} else {
			dropped[i] = true
		}
	}
	carried := false
	if oldErr == nil {
		for i := 0; i+1 < len(old.Content); i += 2 {
			if k := old.Content[i].Value; unknownKey(k) && pairIndex(m, k) < 0 {
				kept = append(kept, old.Content[i], old.Content[i+1])
				carried = true
			}
		}
	}
	doc, ok := cutPairs(data, m, dropped)
	if carried || !ok {
		m.Content = kept
		if doc, err = renderMapping(m, step); err != nil {
			return nil, nil, err
		}
	}
	if project, local, err = SplitLocal(doc, IsLocalKey); err != nil {
		return nil, nil, err
	}
	// A re-render can produce bytes yaml does not read back (a comment inside
	// a nested list); such a write is refused rather than saved unreadable.
	joined, err := JoinLocal(project, local, IsLocalKey)
	if err == nil {
		_, err = parseMapping(joined, path)
	}
	if err != nil {
		return nil, nil, fmt.Errorf("%s: the config would not read back as written", path)
	}
	return project, local, nil
}

// CanonicalConfig is what ReadConfigFile returns once data has been written to
// path, so a writer compares and diffs the document it will find on disk.
func CanonicalConfig(path string, data []byte) ([]byte, error) {
	project, local, err := splitForWrite(path, data)
	if err != nil {
		return nil, err
	}
	return JoinLocal(project, local, IsLocalKey)
}

// WriteConfigFile is the one write of a project's config: data, a joined
// document, is split by key home and written as two files, the local half first
// at mode 0600 (R18), so a crash between them leaves a local key in both and
// the next read takes the local value.
func WriteConfigFile(path string, data []byte) error {
	project, local, err := splitForWrite(path, data)
	if err != nil {
		return err
	}
	return writeHalves(path, project, withLocalClosing(localPathOf(path), local))
}

// withLocalClosing gives local the closing comment block the local file on
// disk ends with, which the joined document never carries (JoinLocal).
func withLocalClosing(lp string, local []byte) []byte {
	if local == nil {
		return nil
	}
	old, err := os.ReadFile(lp)
	if err != nil {
		return local
	}
	ol := bytes.SplitAfter(old, []byte("\n"))
	closing := bytes.Join(ol[trailingCommentLine(ol):], nil)
	if !bytes.Contains(closing, []byte("#")) {
		return local
	}
	return withClosing(cutClosing(local), closing)
}

// ReadConfigHalves is the file's two halves as written: the project half with
// any local key a file from before the split still holds cut out, and the
// local half with those keys joined under its own, its value winning (R4). A
// missing local half is nil.
func ReadConfigHalves(path string) (project, local []byte, err error) {
	raw, err := readProjectHalf(path, config.ReadsOldNames())
	if err != nil {
		return nil, nil, err
	}
	project, moved, err := SplitLocal(raw, IsLocalKey)
	if err != nil {
		return nil, nil, err
	}
	lp := localPathOf(path)
	own, err := os.ReadFile(lp)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, nil, fmt.Errorf("reading %s: %w", lp, err)
	}
	if err := singleDocument(own, lp); err != nil {
		return nil, nil, err
	}
	if _, err := JoinLocal(nil, own, IsLocalKey); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", lp, err)
	}
	if moved == nil {
		return project, own, nil
	}
	if local, err = JoinLocal(moved, own, IsLocalKey); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", lp, err)
	}
	return project, local, nil
}

// WriteConfigHalves writes a project half and a local half as they are, the
// local one first (R18): a publish's write, whose project half is the bucket's
// document (R2), byte for byte unless the caller had to cut or reinsert a key
// (recordProjectConfig). The halves must join, or nothing is written.
func WriteConfigHalves(path string, project, local []byte) error {
	joined, err := JoinLocal(project, local, IsLocalKey)
	if err == nil {
		_, err = parseMapping(joined, path)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if len(bytes.TrimSpace(local)) == 0 {
		local = nil
	}
	return writeHalves(path, project, local)
}

func writeHalves(path string, project, local []byte) error {
	lp := localPathOf(path)
	if local != nil {
		if err := writeCacheFile(lp, local); err != nil {
			return fmt.Errorf("writing %s: %w", lp, err)
		}
	} else if err := os.Remove(lp); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("removing %s: %w", lp, err)
	}
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	}
	if project == nil {
		project = []byte{}
	}
	return writeCacheFile(path, project)
}
