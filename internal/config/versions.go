package config

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/yamledit"
)

// CurrentVersion is the fugaro.yaml version this release writes and reads: the
// version a file reaches once the loader has lifted it, and the one
// `fugaro config example` writes.
//
// v2 makes a workflow's command a list of lines (docs/command-lists), and no
// upgrader lifts v1 to it: v1 reads exactly as it always did, so a v1 file
// reaches the strict decode as its own bytes and is refused nothing it was not
// refused before (F8, R3).
const CurrentVersion = 2

// SupportedVersions is every fugaro.yaml version this release reads, oldest
// first, each with the release that began its deprecation window (D3422,
// D3423). It is the one place a version's support is recorded: a file below
// the oldest (or carrying no version at all) is not a fugaro.yaml this release
// reads, a file above the newest needs a newer release instead, and a file
// between the two is lifted to CurrentVersion in memory by the registered
// upgraders before anything reads it. The per-key image-age gates retire
// beside this table (D3446): a runner reads what a launcher's file says rather
// than refusing the key it was written with.
//
// v1's deprecation window opens in 0.40.0, the release that ships command
// lists (D3423, R8): the file still reads — nothing lifts it, and the loader
// leaves its bytes as they are — and doctor, update and validate name it until
// the release after the window may refuse it. v2 is current.
var SupportedVersions = []Version{
	{Number: 1, DeprecatedIn: "0.40.0"},
	{Number: 2},
}

// supportedVersion is whether this release reads a fugaro.yaml at version v:
// whether v has a row in SupportedVersions. It is the check Validate's own
// version rule makes, over every supported version rather than only the newest
// — a file at v1 still reads, so a config built from one is valid.
func supportedVersion(v int) bool {
	return slices.ContainsFunc(SupportedVersions, func(s Version) bool { return s.Number == v })
}

// supportedVersionList is every version this release reads as the list a
// refusal prints ("1, 2"), oldest first.
func supportedVersionList() string {
	nums := make([]string, len(SupportedVersions))
	for i, s := range SupportedVersions {
		nums[i] = strconv.Itoa(s.Number)
	}
	return strings.Join(nums, ", ")
}

// Version is one fugaro.yaml version and, once it has one, its deprecation
// window (D3423).
type Version struct {
	Number int
	// DeprecatedIn is the release that began this version's deprecation
	// window: the first of the two minor releases through which doctor,
	// update and validate name a file still on it, after which a release may
	// refuse it by its own ruling. "" while the version is current.
	DeprecatedIn string
}

// OldestVersion is the oldest fugaro.yaml version this release reads: below it
// a version is a file no release supports any more, which is a refusal the
// strict decode's own version rule makes.
func OldestVersion() int { return SupportedVersions[0].Number }

// Upgrader lifts one fugaro.yaml document from the version it was written at
// to the next one, in memory: it edits the tree docTree builds (the mapping a
// file's own text decodes to, with aliases and merge keys expanded) and leaves
// it as the reader at the next version must see it. It never writes the file,
// and it is the whole cost a version bump may have on a reader that still
// supports the version below (D3422).
type Upgrader func(tree map[string]any) error

// upgraders maps each version to the upgrader that lifts a document at it to
// the next. v1 is the identity today, so the map is empty: the release that
// first changes a shape adds 1 → 2 here beside SupportedVersions' new row, and
// a version it leaves out is a step the loader simply takes with no change.
var upgraders = map[int]Upgrader{}

// upgradeVersion gives back data's document at CurrentVersion, reading the
// file's version before anything else (D3422): the registered upgraders run
// over it in memory, oldest step first, and the bytes that reach the strict
// decode are the file as this release reads it.
func upgradeVersion(data []byte) ([]byte, []Problem) {
	return upgradeTo(data, CurrentVersion)
}

// upgradeTo is upgradeVersion with the target version named, which is what
// lets a test drive the chain past today's single version.
func upgradeTo(data []byte, target int) ([]byte, []Problem) {
	v, ok := VersionOf(data)
	if !ok {
		// Not a document carrying an int version at all: the strict decode
		// refuses it in the words it always did, so the version read is never
		// the one that speaks for a broken file.
		return data, nil
	}
	if v > target {
		return nil, []Problem{{Path: "version", Message: fmt.Sprintf("is %d, newer than the %d this release reads: run `brew upgrade dimipaun/tap/fugaro`", v, target)}}
	}
	if v < OldestVersion() {
		// Below every version this release supports: Validate's own version
		// rule refuses it, and a file is never lifted into support it does
		// not have.
		return data, nil
	}
	// R3's rule is the file's own, judged on its tree before any merge (F9): a
	// version-2 file refuses a string in a command key and a version-1 file
	// refuses a list, whatever the target version is.
	if ps := commandsTreeProblems(data, v); len(ps) > 0 {
		return nil, ps
	}
	if v == target {
		// Already read as written: the file reaches the decode as its own
		// bytes, so its key order and every problem's line number are the
		// ones its author wrote (F8).
		return data, nil
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, yamlProblems(err)
	}
	tree, ps := docTree(&doc)
	if len(ps) > 0 {
		return nil, ps
	}
	ran := false
	for n := v; n < target; n++ {
		up, ok := upgraders[n]
		if !ok {
			continue
		}
		ran = true
		if err := up(tree); err != nil {
			return nil, []Problem{{Path: "version", Message: fmt.Sprintf("upgrading from version %d: %v", n, err)}}
		}
	}
	if !ran {
		// No upgrader lifts this file, so it is handed back as its own bytes
		// rather than re-marshalled: v1 reads exactly as it always did (F8).
		return data, nil
	}
	tree["version"] = target
	out, err := yaml.Marshal(tree)
	if err != nil {
		return nil, []Problem{{Path: "version", Message: "upgrading: " + err.Error()}}
	}
	return out, nil
}

// versionOnly is the lenient read of a fugaro.yaml's version key alone: every
// other key is ignored, so a file a newer release wrote — carrying keys this
// one does not know — still answers with its version, which is the whole point
// of reading the version first (D3422).
type versionOnly struct {
	Version int `yaml:"version"`
}

// VersionOf reads a fugaro.yaml's own version. ok is false for a document that
// carries no int version at all — an empty file, a scalar, a version that is
// not a number — and the loader then leaves the file to the strict decode.
//
// Its two readers are the loader, which reads the version before anything else
// (upgradeTo), and the deprecation notice, which names a file still written at a
// version inside its window (D3423): a Config's own version has been lifted to
// the target by the time a caller holds one, so the file's bytes are the only
// place the version it was written at is left.
func VersionOf(data []byte) (int, bool) {
	var only versionOnly
	dec := yaml.NewDecoder(bytes.NewReader(data))
	if err := yamledit.SafeDecode(func() error { return dec.Decode(&only) }); err != nil {
		return 0, false
	}
	return only.Version, true
}
