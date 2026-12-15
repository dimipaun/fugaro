package config

import (
	"fmt"
	"net"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// Catalog is a project's image catalog (spec.md §Catalog entry): a handful of
// named images a person curates by hand, which the project's jobs run. It is
// project state, not repository state — a repository names an entry
// (Workflow.ImageName) or the tags it needs (Workflow.Needs) — and it travels
// in the published policy node under image_catalog (D1140), copied there from
// the local configuration `fugaro update` already holds.
//
// The Dockerfile bytes are not here: they are copied into the project's
// bucket before a build and the entry's source holds the pointer (D1140,
// PIC3). The tags and the json tags are both written because the same value
// is decoded from the local YAML and from the node's JSON.
type Catalog struct {
	// Entries are the catalog's images. Each is named, so the list is where
	// uniqueness is checked and not where it is structural: a name has to be
	// refused with a message naming the two entries that collide
	// (reconciliation §3.1 picks between candidates by name).
	Entries []Entry `yaml:"entries,omitempty" json:"entries,omitempty"`
	// ScanAllow is the project's allowance list for the image leak scan (issue
	// #5146): the path patterns a catalog build's scan excuses for a NAMED
	// scan rule, so a public sample a dependency ships (a placeholder password
	// in a maven settings.xml, say) does not refuse the whole entry. It is a
	// field of the CONFIG and never of the node's image_catalog block, which is
	// what `json:"-"` holds (F20): that block decodes strictly, so a member a
	// reader of the release behind does not know makes it refuse the WHOLE
	// policy — and a node is re-read while runs are in flight, which the HARD
	// RULE forbids. The published node carries the same fact as the top-level
	// image_scan_allow key, which every older reader lists in UnknownKeys and
	// tolerates (P8); the publisher derives it from this list
	// (projectpolicy.ScanAllowFromCatalog), as it does for an entry's services.
	ScanAllow []ScanAllowance `yaml:"scan_allow,omitempty" json:"-"`
}

// ScanAllowance is one project-level allowance of the image leak scan: a path
// pattern that excuses a finding of a named scan rule (config.Catalog.ScanAllow,
// issue #5146). It is the project's answer to a false positive a dependency
// ships in its own source, published with the catalog so a manual build and the
// nightly rebuild use the same one.
//
// It can only EXCUSE: it names one rule and one path, and the two must both
// match a finding for it to apply. There is no way to turn a rule off, and a
// pattern that covers every path (`**`, `*`, an empty one) is refused where it
// is written.
type ScanAllowance struct {
	// Rule is the scan rule the allowance excuses: a rule id the scan raises,
	// either a Trivy built-in (gcp-service-account, private-key) or one of
	// Fugaro's own (fugaro-netrc, fugaro-git-credentials,
	// fugaro-git-config-credential). It is required — an allowance that named
	// no rule would excuse every rule at the path, which is a rule turned off.
	Rule string `yaml:"rule" json:"rule"`
	// Path is the regular expression, over the finding's layer-relative path
	// with no leading slash, that the allowance covers. It is required and it
	// must name a file or directory rather than every path: `**`, `*` and an
	// empty pattern are refused where the allowance is written.
	Path string `yaml:"path" json:"path"`
	// Entry is the catalog entry the allowance covers, "" for one that covers
	// every entry of the project.
	Entry string `yaml:"entry,omitempty" json:"entry,omitempty"`
	// Description is for a person reading the catalog; nothing reads it.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
}

// Entry is one named image of a project's catalog (spec.md §Catalog entry).
type Entry struct {
	// Name is the entry's name, unique in the catalog. It reaches a registry
	// tag, a bucket key and the sentences a selection prints, so its grammar
	// is an allowlist rather than a denylist (catalogNameRE).
	Name string `yaml:"name" json:"name"`
	// Tags are what the image provides — node, postgres, redis,
	// firebase-emulator, docker — and are what a repository's needs: is
	// matched against (reconciliation §3.1: a candidate covers the needed set
	// iff every needed tag is one of its tags). One of the allowlist
	// catalogTagRE states, so the tag a person reads as node is the tag node.
	Tags []string `yaml:"tags,omitempty" json:"tags,omitempty"`
	// Source is what the image is built from, one of three kinds.
	Source Source `yaml:"source" json:"source"`
	// Services are the backing services an image built from this entry
	// provides, by the names `fugaro-services` starts them with (F12, D1904):
	// the project-level declaration of what a job's tests need. The entry's
	// own list is the only source — a repository's text never adds one — and
	// it is what a run reads back to start the services before its tests.
	//
	// It is a closed allowlist (ServiceNames) and not free text, because the
	// value reaches FUGARO_SERVICES, which the script refuses an unknown name
	// for: a typo would otherwise fail every test of the image that declares
	// it, at run time rather than where the operator wrote it.
	//
	// It is a key of the CONFIG and never of the node's image_catalog block,
	// which is what `json:"-"` holds (F20): the block decodes strictly
	// (projectpolicy's catalogEntryMembers, DisallowUnknownFields), so an
	// entry member a release does not know makes that reader refuse the WHOLE
	// policy — and a published node is re-read while runs are in flight (the
	// credentials service reads it per model call), so publishing this member
	// would stop runs `fugaro update` promised to leave alone. The published
	// node carries the same fact as the top-level image_services key, which
	// every older reader lists in UnknownKeys and tolerates (P8); the
	// publisher derives it from these lists (projectpolicy.ImageServicesFromCatalog).
	Services []string `yaml:"services,omitempty" json:"-"`
	// Egress are the registry hosts a fenced command of a run on this image may
	// reach, each `host` or `host:port` (R1). The owner declares it, never the
	// repository: the fence cuts the network so repository code cannot take the
	// job's token from the metadata server, and this list is the narrow way
	// back out. It is validated here rather than at run time, so a wildcard or
	// an IP literal is refused where the owner wrote it.
	//
	// It is a key of the CONFIG and never of the node's image_catalog block,
	// which is what `json:"-"` holds (F6): that block decodes strictly
	// (projectpolicy's catalogEntryMembers, DisallowUnknownFields), so an entry
	// member a release does not know makes that reader refuse the WHOLE policy
	// mid-run. The published node carries the same fact as the top-level
	// image_egress key, which every older reader lists in UnknownKeys and
	// tolerates (P8).
	Egress []string `yaml:"egress,omitempty" json:"-"`
	// Downloads are the external files an image built from this entry reads
	// (spec.md §Proposed behaviour, R8): each names the URL it comes from and
	// the checksum that pins it, and a build keeps a copy of each in the
	// project's bucket so a rebuild reads the copy rather than the upstream
	// server (R2). It is only meaningful on an entry that builds something, so
	// an image-kind entry refuses it.
	//
	// It is a key of the CONFIG and never of the node's image_catalog block,
	// which is what `json:"-"` holds (R1): that block decodes strictly
	// (projectpolicy's catalogEntryMembers, DisallowUnknownFields), so an entry
	// member a release does not know makes that reader refuse the WHOLE policy
	// — and a published node is re-read while runs are in flight. The published
	// node carries the same fact as the top-level image_downloads key, which
	// every older reader lists in UnknownKeys and tolerates (P8).
	Downloads []Download `yaml:"downloads,omitempty" json:"-"`
	// Description is for a person reading `fugaro image ls`; optional, and
	// nothing reads it to decide anything.
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// Default marks the entry a job whose repositories name nothing runs
	// (spec.md §Repo configuration item 1, reconciliation §3.1 step 3). One
	// entry, or none.
	Default bool `yaml:"default,omitempty" json:"default,omitempty"`
}

// MirrorPrefix is where the project's bucket keeps the copy of each external
// file a catalog entry downloads (R2, D4072): mirror/<alg>/<hex>, named by the
// checksum rather than by the URL, so the URL is only where the file came
// from. It is the prefix the build identity's bucket grants are conditioned on
// and the one `fugaro image prune` lists.
const MirrorPrefix = "mirror/"

// Download is one external file a catalog entry's Dockerfile reads (spec.md
// §Proposed behaviour, R8): the URL it comes from and the checksum that pins
// it. A build reads the copy under MirrorPrefix on a hit and fetches the URL
// on a miss, and every byte that enters the build is checked against the pin
// first (R4). It is a member of the CONFIG and never of the node's
// image_catalog block, for the reason Entry.Downloads gives.
type Download struct {
	// URL is where the file is fetched from on a miss. It is https, with no
	// userinfo and no query (R8): the fetch carries no credential, so the URL
	// is the whole of what a build is told, and a query would make the file
	// name — the URL's last path segment — carry one too.
	URL string `yaml:"url" json:"url"`
	// SHA256 and SHA512 pin the file, exactly one of the two set (R8) and the
	// other empty. The checksum comes from the published policy, which is
	// operator-written, and never from the build (R4).
	SHA256 string `yaml:"sha256,omitempty" json:"sha256,omitempty"`
	SHA512 string `yaml:"sha512,omitempty" json:"sha512,omitempty"`
}

// Key is where this download's copy lives in the project's bucket:
// mirror/<alg>/<hex>, the content address a build reads and creates (R2,
// D4072). The algorithm is the one the download is pinned by, and validation
// leaves exactly one of the two set.
func (d Download) Key() string {
	if d.SHA256 != "" {
		return MirrorPrefix + "sha256/" + d.SHA256
	}
	return MirrorPrefix + "sha512/" + d.SHA512
}

// FileName is the name the file is placed under: the URL's last path segment
// (R8). The build packs each file into the local image fugaro-downloads at
// /<FileName>, which is where a Dockerfile reads it from the mounted context.
func (d Download) FileName() string {
	u, err := url.Parse(d.URL)
	if err != nil {
		return ""
	}
	return path.Base(u.Path)
}

// SourceKind is which of the three sources an entry has (spec.md §Catalog
// entry): a Dockerfile at a repo and path, an inline Dockerfile definition,
// or a reference to a prebuilt image.
type SourceKind string

const (
	// SourceDockerfile is a Dockerfile in a named repository, fetched with
	// the project's existing credentials and copied into the bucket before
	// the build (D1140, F3, PIC3).
	SourceDockerfile SourceKind = "dockerfile"
	// SourceInline is a Dockerfile definition held in project state, written
	// into the bucket before the build (D1140, PIC3).
	SourceInline SourceKind = "inline"
	// SourceImage is a prebuilt image reference: no build, the image is used
	// as it is.
	SourceImage SourceKind = "image"
)

// SourceKinds are the three kinds, in the order a refusal names them.
var SourceKinds = []string{string(SourceDockerfile), string(SourceInline), string(SourceImage)}

// catalogKindList is SourceKinds as a refusal reads it: every value the kind
// key accepts, so a kind added to that list is one the message names too.
func catalogKindList() string {
	last := len(SourceKinds) - 1
	return strings.Join(SourceKinds[:last], ", ") + " or " + SourceKinds[last]
}

// Source is what an entry is built from. The kind decides which of the
// fields may be set, and the rest are refused rather than ignored: two
// definitions in one source would leave which one a build reads unstated.
type Source struct {
	Kind SourceKind `yaml:"kind" json:"kind"`
	// Repo, Path and Branch are a SourceDockerfile's pointer: a repository of
	// the project (owner/name, the shape the local configuration keys its
	// repositories by) and a path inside it, at an optional branch. A
	// build fetches the file without a checkout of its own (spec.md §Where
	// Dockerfiles live).
	Repo   string `yaml:"repo,omitempty" json:"repo,omitempty"`
	Path   string `yaml:"path,omitempty" json:"path,omitempty"`
	Branch string `yaml:"branch,omitempty" json:"branch,omitempty"`
	// Context is the directory of Repo a build runs on, "" when the entry has
	// none and the build runs on the copied Dockerfile alone. It is a
	// SourceDockerfile field and not a second repository: the checkout it
	// names is the one Repo already carries the credential for, which is what
	// keeps the entry's build one commit (D1391, D1393).
	Context string `yaml:"context,omitempty" json:"context,omitempty"`
	// Inline is a SourceInline's Dockerfile definition, held in the catalog
	// itself.
	Inline string `yaml:"inline,omitempty" json:"inline,omitempty"`
	// Image is a SourceImage's reference to a prebuilt image. It reaches the
	// job spec, the sentences a selection writes and a listing, so it is one
	// container image reference within catalogImageRE, and no longer than
	// maxCatalogImageRefLen.
	Image string `yaml:"image,omitempty" json:"image,omitempty"`
}

const (
	// maxCatalogTagLen bounds a tag, and maxCatalogTags how many one entry or
	// one needs: may list. A tag is compared for equality by the tag-cover
	// rule and printed in the sentences a selection and a refusal write, so
	// neither list is unbounded.
	maxCatalogTagLen = 64
	maxCatalogTags   = 32
	// maxCatalogDescriptionLen bounds an entry's description, which a listing
	// prints to a terminal.
	maxCatalogDescriptionLen = 200
	// maxCatalogPathLen bounds a dockerfile source's path: image.key_files'
	// maxImageKeyFilePath, for the same kind of value — a repository-relative
	// path a build reads — so the two keys refuse the same size.
	maxCatalogPathLen = 200
	// maxCatalogImageRefLen bounds a source image reference. A reference is
	// written into the job spec and the sentences a selection writes, and 255
	// is the length a registry accepts for a repository name, so no reference
	// a registry would serve is refused by it.
	maxCatalogImageRefLen = 255
	// maxCatalogInlineBytes bounds an inline Dockerfile definition: it
	// travels in the published policy node, which every launcher and every run
	// reads, so a definition that is not a Dockerfile's size must be refused
	// where it is written rather than published.
	maxCatalogInlineBytes = 64 << 10
	// maxScanAllowPathLen bounds an allowance's path pattern, and
	// maxScanAllowDescriptionLen its description, which reaches the published
	// node and a person's listing. Both are the catalog description's kind of
	// value, so neither is unbounded.
	maxScanAllowPathLen        = 512
	maxScanAllowDescriptionLen = 200
	// maxCatalogEgress bounds an entry's egress list and maxCatalogEgressHostLen
	// one host name. The list reaches the published node and the runner, which
	// opens one relay per declared port, and 253 is the longest a DNS name may
	// be, so neither is unbounded.
	maxCatalogEgress        = 64
	maxCatalogEgressHostLen = 253
	// maxCatalogDownloads bounds an entry's downloads list. Each one is a file
	// a build fetches and packs, and the list reaches the published node's
	// image_downloads key, so it is not unbounded (R8).
	maxCatalogDownloads = 32
)

// scanAllowRuleRE is the shape an allowance's rule id must have: the ids the
// scan raises are Trivy built-ins (gcp-service-account, private-key) and
// Fugaro's own (fugaro-netrc), so the allowlist is what both spellings share.
// It is an allowlist because the value reaches the Trivy config the build
// writes, next to the credential scan's own rules.
var scanAllowRuleRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// ScanAllowForEntry returns the allowances that cover a catalog entry: the ones
// that name no entry (the project's own) and the ones that name this one. It is
// the one filter every build path applies — the manual `fugaro image build` and
// the nightly rebuild both call it — so the two cannot disagree about which
// allowances an entry's build runs with.
func ScanAllowForEntry(allow []ScanAllowance, entry string) []ScanAllowance {
	var out []ScanAllowance
	for _, a := range allow {
		if a.Entry == "" || a.Entry == entry {
			out = append(out, a)
		}
	}
	return out
}

// ValidateScanAllow checks an allowance list against the rule the catalog's own
// list is held to, for a caller outside ValidateCatalog — the published policy
// node's image_scan_allow key, which has no catalog in hand to check an entry
// name against. It returns the same problems the catalog's own validation
// would, with an empty entries set: an allowance that names an entry is checked
// where the catalog is, and on the node it is taken as written.
func ValidateScanAllow(p string, list []ScanAllowance) []Problem {
	var ps []Problem
	validateCatalogScanAllow(p, list, nil, func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	})
	return ps
}

// CatalogDockerfileKey is where an entry's Dockerfile is copied into the
// project's bucket, before a build reads it (D1140, spec.md §Where
// Dockerfiles live).
func CatalogDockerfileKey(name string) (string, error) {
	return catalogKey(name, "Dockerfile")
}

// CatalogContextCommitKey is where the commit an entry's context was read at is
// staged, under the same prefix and the entry's own name as the Dockerfile
// (D1140, CB2): the copy writes it before the build, so the commit a build
// checks out is the one the Dockerfile beside it was read at rather than the
// branch head a build would resolve for itself.
func CatalogContextCommitKey(name string) (string, error) {
	return catalogKey(name, "source-commit")
}

// CatalogContextHashKey is where the digest of an entry's context is staged,
// beside the commit above and under the same rules: it is what the nightly
// check compares to decide a context moved, so it is read without a checkout
// and without a credential.
func CatalogContextHashKey(name string) (string, error) {
	return catalogKey(name, "context-sha256")
}

// catalogKey is where one of a catalog entry's own objects lives: under the
// builds/ prefix the build and check accounts' grants are conditioned on, at
// the entry's own name so the object a build reads is the one an entry names.
//
// The name is checked here and not only where a catalog is validated, because
// this is the one place a name becomes a key: a name outside the grammar (a ".."
// segment, a "/", a NUL) would otherwise name an object outside the entry's own
// directory.
func catalogKey(name, leaf string) (string, error) {
	if !ValidCatalogName(name) {
		// The refusal names the value through pluginwire.Printable, the way
		// layer.go's showKey prints a key and every other message here prints
		// a name that did not pass a rule: the name reaching this helper is
		// the one that failed the check, so escaping it is what lets the
		// message name it — an operator copying (or reading) a build's
		// definition has no entry index to look up, and the escaped name
		// cannot carry a control or bidi character into the log it lands in.
		return "", fmt.Errorf("the catalog entry name %s %s", pluginwire.Printable(name), CatalogNameMessage)
	}
	return buildsPrefix + "catalog/" + name + "/" + leaf, nil
}

// catalogNameRE is a catalog entry's name. It is ProjectNameRE's shape — 1 to
// 40 of a-z, 0-9 and '-', starting and ending with a letter or digit — and it
// is deliberately the same rule, because a name reaches a tag of an image in
// the shared registry and a key of the project's bucket as well as the
// messages a person reads.
var catalogNameRE = ProjectNameRE

// ValidCatalogName reports whether name may be a catalog entry's name, the
// rule an entry's own name is held to here and a workflow's image_name is held
// to there. It is exported with the sentence its refusal prints because a
// third document names an entry: the published policy node's
// repository-to-image map (`repo_images`) holds entry names (the image setup
// skill, D1906), and that map is read in
// internal/projectpolicy and written by the local config's loader — two
// packages that cannot restate this rule without a second one to keep in step.
func ValidCatalogName(name string) bool { return catalogNameRE.MatchString(name) }

// CatalogNameMessage is the refusal ValidCatalogName's rule prints.
const CatalogNameMessage = "must be a catalog entry name: 1 to 40 of a-z, 0-9 and '-', starting and ending with a letter or digit"

// DefaultCatalogEntry is the name of the catalog entry `fugaro update` writes
// into a project's catalog: the installation's pinned base image as a prebuilt
// entry marked default (D2305). It is the image of every workflow that names no
// entry, and every profile job's name carries it as its entry (F13): a job is
// (profile, catalog entry), the default one included, so a reader that has to
// know which jobs exist — the deployer (J2b) and the runner placing a run (J1)
// — reads the name here rather than spelling it again.
//
// It is a constant and not the entry the catalog marks with Default: a job name
// is derived from it, and a name that moved with a marking would be a job a run
// in flight cannot be found on (R-JOBNAME-default). The writer (internal/cli's
// writeDefaultCatalogEntry) marks the entry of this name.
const DefaultCatalogEntry = "base"

var (
	// catalogTagRE is the shape a tag must have: an allowlist of 1 to
	// maxCatalogTagLen lower-case letters, digits, '.', '_' and '-', the first
	// a letter or a digit. It is an allowlist and not "no whitespace, no
	// control character" because a tag is compared for equality by the
	// tag-cover rule and printed in the sentences a selection writes: under
	// the denylist, Node and node, no​de and node, ｎode and node and
	// node‮gnih and node all name different tags that a person reads as
	// the same one, so a repository's needs: could fail to match an entry
	// whose tag it appears to spell.
	catalogTagRE = regexp.MustCompile(fmt.Sprintf("^[a-z0-9][a-z0-9._-]{0,%d}$", maxCatalogTagLen-1))
	// catalogTagMessage is the refusal of a tag outside catalogTagRE. It does
	// not repeat the tag: a refusal that echoed one would put whatever it
	// holds, an escape sequence among it, into a log (validateKeyFiles' rule).
	catalogTagMessage = fmt.Sprintf("must be a tag of 1 to %d of a-z, 0-9, '.', '_' and '-', starting with a letter or a digit", maxCatalogTagLen)
	// catalogImageRE is a container image reference: an optional registry host
	// with an optional port, a repository path of lower-case components, an
	// optional tag and an optional sha256 digest. It is an allowlist for the
	// same reason the tag grammar is: a reference is written into the job spec
	// and the sentences a selection writes, and a value carrying a newline, an
	// escape sequence or a bidi override is one a person cannot read back as
	// the reference it is.
	catalogImageRE = regexp.MustCompile(`^[a-z0-9]+(?:[._-][a-z0-9]+)*(?::[0-9]{1,5})?(?:/[a-z0-9]+(?:[._-][a-z0-9]+)*)*(?::[A-Za-z0-9_][A-Za-z0-9._-]{0,127})?(?:@sha256:[a-f0-9]{64})?$`)
	// catalogImageMessage is the refusal of a reference outside catalogImageRE.
	// It names a shape rather than repeating the value, for the reason above.
	catalogImageMessage = "must be a container image reference such as ghcr.io/owner/image:1.2"
	// egressHostRE is the shape an egress host must have: a lower-case DNS name
	// of dot-separated labels, each 1 to 63 of a-z, 0-9 and '-', not starting
	// or ending with '-'. It is an allowlist because the value reaches a hosts
	// file the fence binds and the runner compares each connection's target
	// against the list exactly: an upper-case letter, a wildcard or a space is
	// one no resolver reads as the name the owner meant, so it is refused where
	// the owner wrote it.
	egressHostRE = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
	// sha256HexRE and sha512HexRE are the shapes a download's pin must have
	// (R8): 64 and 128 lower-case hex characters. Lower-case only, because the
	// value is the object's name under MirrorPrefix and the digest a build
	// compares its own lower-case hash against, so an upper-case spelling would
	// name a second copy of one file that no build ever reads.
	sha256HexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sha512HexRE = regexp.MustCompile(`^[0-9a-f]{128}$`)
	// downloadFileNameRE is the shape a download's file name — the URL's last
	// path segment — must have (R8). It is an allowlist because the name
	// reaches a build script and a path inside the fugaro-downloads image: a
	// name carrying a `/`, a `..` segment or a control character is one that
	// would place the file outside the image's root.
	downloadFileNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._+-]*$`)
)

// ServiceNames are the services a catalog entry may declare, in the order a
// refusal names them: postgres, redis and the Firebase emulator, the three
// `images/common/fugaro-services` starts and the only names it accepts
// (F12). The list is what an entry's `services:` is held to and what a run
// hands the script, so the two cannot disagree about which names exist.
var ServiceNames = []string{"postgres", "redis", "firebase"}

// ValidServiceName reports whether name is a service a catalog entry may
// declare.
func ValidServiceName(name string) bool { return slices.Contains(ServiceNames, name) }

// ValidEgress reports whether an egress list is one a fenced run may be handed
// (R1): at most maxCatalogEgress targets, each a host or host:port the fence
// relay carries. It is the exported half of validateCatalogEgress, so a reader
// of a published node (projectpolicy.ValidImageEgress) holds the block to the
// same rule the loader applies where the owner writes it, and the two cannot
// drift.
func ValidEgress(egress []string) bool {
	if len(egress) > maxCatalogEgress {
		return false
	}
	for _, e := range egress {
		if egressTargetMessage(e) != "" {
			return false
		}
	}
	return true
}

// serviceNameMessage is the refusal of a name outside ServiceNames. It does
// not repeat the name, for the reason catalogTagMessage does not: a refusal
// that echoed one would put whatever it holds, an escape sequence among it,
// into a log.
var serviceNameMessage = "must be one of " + strings.Join(ServiceNames, ", ") + ": the services fugaro-services starts"

// ValidateCatalog checks a project's image catalog (spec.md §Catalog entry).
// p is the catalog's own path, such as "image_catalog": the rules are stated
// once here because two files carry a catalog — the local configuration and
// the published policy node — and a rule that lived in one of them would
// leave the other free to accept what the first refuses.
func ValidateCatalog(p string, c Catalog) []Problem {
	var ps []Problem
	add := func(path, format string, args ...any) {
		ps = append(ps, Problem{Path: path, Message: fmt.Sprintf(format, args...)})
	}
	names := make(map[string]int, len(c.Entries))
	marked := -1
	for i, e := range c.Entries {
		ep := fmt.Sprintf("%s.entries[%d]", p, i)
		switch {
		case !ValidCatalogName(e.Name):
			add(ep+".name", "%s", CatalogNameMessage)
		default:
			if j, dup := names[e.Name]; dup {
				add(ep+".name", "duplicates entries[%d]", j)
			} else {
				names[e.Name] = i
			}
		}
		validateCatalogTags(ep+".tags", e.Tags, add)
		validateCatalogServices(ep+".services", e.Services, add)
		validateCatalogEgress(ep+".egress", e.Egress, add)
		validateCatalogSource(ep+".source", e.Source, add)
		validateCatalogDownloads(ep+".downloads", e, add)
		// A listing prints a description on one line, so it holds no tab and
		// no newline either: badKeyRune is that rule, and it is the same one
		// every value a person reads a line at a time is held to.
		if strings.ContainsFunc(e.Description, badKeyRune) {
			add(ep+".description", "must hold no control character")
		} else if len(e.Description) > maxCatalogDescriptionLen {
			add(ep+".description", "must be at most %d characters", maxCatalogDescriptionLen)
		}
		if !e.Default {
			continue
		}
		// The default is the entry a repository that names nothing runs, so
		// two marked entries would make that choice depend on catalog order
		// (reconciliation §3.1 step 3: the tag counts are never compared for
		// an empty needed set).
		if marked >= 0 {
			add(ep+".default", "another entry is already the default (entries[%d]); a catalog marks one entry as its default, or none", marked)
			continue
		}
		marked = i
	}
	validateCatalogScanAllow(p+".scan_allow", c.ScanAllow, names, add)
	return ps
}

// validateCatalogScanAllow checks a catalog's scan_allow list (issue #5146):
// each allowance names a rule and a path, the path is a regular expression that
// does not cover every path, an allowance that names an entry names one of the
// catalog's own, and no two allowances are the same. The list is the project's
// answer to a false positive, so the rules are the security half: an allowance
// that named no rule, or a path that matched everything, would be a rule turned
// off rather than one finding excused.
func validateCatalogScanAllow(path string, list []ScanAllowance, entries map[string]int, add func(path, format string, args ...any)) {
	seen := make(map[string]int, len(list))
	for i, a := range list {
		ap := fmt.Sprintf("%s[%d]", path, i)
		switch {
		case a.Rule == "":
			add(ap+".rule", "must name the scan rule it excuses, such as gcp-service-account or fugaro-netrc: an allowance that names none excuses every rule at the path")
		case !scanAllowRuleRE.MatchString(a.Rule):
			add(ap+".rule", "must be a scan rule id of 1 to 64 of a-z, A-Z, 0-9, '.', '_' and '-'")
		}
		if msg := scanAllowPathMessage(a.Path); msg != "" {
			add(ap+".path", "%s", msg)
		}
		if a.Entry != "" && !ValidCatalogName(a.Entry) {
			add(ap+".entry", "%s", CatalogNameMessage)
		} else if a.Entry != "" && entries != nil {
			if _, ok := entries[a.Entry]; !ok {
				add(ap+".entry", "names no entry of this catalog: fugaro image ls lists the entries it has")
			}
		}
		if strings.ContainsFunc(a.Description, badKeyRune) {
			add(ap+".description", "must hold no control character")
		} else if len(a.Description) > maxScanAllowDescriptionLen {
			add(ap+".description", "must be at most %d characters", maxScanAllowDescriptionLen)
		}
		key := a.Rule + "\x00" + a.Path + "\x00" + a.Entry
		if j, dup := seen[key]; dup {
			add(ap, "duplicates scan_allow[%d]: an allowance is one rule at one path", j)
			continue
		}
		seen[key] = i
	}
}

// scanAllowPathMessage names what is wrong with an allowance's path, "" when
// nothing is. It is an error rather than a plain message because the path is a
// regular expression the scan applies to a finding's path: a pattern that does
// not compile is refused where it is written rather than reaching the build,
// and a pattern that covers every path is the wildcard-everything case the
// allowance may not be.
func scanAllowPathMessage(f string) string {
	switch {
	case f == "":
		return "must name the path the finding is in, as a regular expression such as ^home/fugaro/go/pkg/mod/gocloud\\.dev@[^/]+/blob/gcsblob/gcsblob\\.go$"
	case strings.ContainsFunc(f, badKeyRune):
		return "must hold no control character"
	case utf8.RuneCountInString(f) > maxScanAllowPathLen:
		return fmt.Sprintf("must be at most %d characters", maxScanAllowPathLen)
	case strings.Trim(f, "*") == "":
		// `*` and `**` do not even compile as a Go regular expression, but the
		// refusal names them for what they are — a pattern that covers every
		// path, a rule turned off — and not as a syntax error, so the operator
		// reads the mistake they made rather than a message about regexps.
		return "must name the path the finding is in, not '*': write the path, such as ^home/fugaro/.netrc$"
	}
	re, err := regexp.Compile(f)
	if err != nil {
		return "must be a regular expression naming the path the finding is in, such as ^home/fugaro/.netrc$"
	}
	// A pattern that matches every path is a rule turned off, whatever it is
	// spelled with: `**` and `*` do not compile at all, and `.*`, `^.*$`, `.+`
	// and a bare `.` do and match every path a finding can name. The probe is a
	// few paths no allowance could mean to cover together, and none of them is
	// empty: the empty string is no path a finding carries, and probing with it
	// would answer a pattern that covers every path it can carry (`.`, `.+`)
	// with a pass.
	for _, probe := range []string{"a", "/", "home/fugaro/.netrc"} {
		if !re.MatchString(probe) {
			return ""
		}
	}
	return "must name the path the finding is in, not a pattern that covers every path"
}

// validateCatalogTags checks one list of tags — an entry's tags: or a
// repository's needs: — whose entries are path[i]. The rule is one statement
// for both lists because the two are compared to each other: a needs: tag
// that no tags: entry could hold would be a set no candidate ever covers.
func validateCatalogTags(path string, tags []string, add func(path, format string, args ...any)) {
	if len(tags) > maxCatalogTags {
		add(path, "must have at most %d entries", maxCatalogTags)
	}
	seen := make(map[string]int, len(tags))
	for i, tag := range tags {
		tp := fmt.Sprintf("%s[%d]", path, i)
		if !catalogTagRE.MatchString(tag) {
			add(tp, "%s", catalogTagMessage)
			continue
		}
		if j, dup := seen[tag]; dup {
			add(tp, "duplicates %s[%d]", path, j)
			continue
		}
		seen[tag] = i
	}
}

// validateCatalogServices checks one entry's services: every name is one the
// script accepts, and no name is listed twice. The duplicate rule is the tag
// list's, for the tag list's reason: the list is an environment value a run
// builds the service set from, so a name written twice is a value a person
// reads as two services and the script reads as one.
func validateCatalogServices(path string, services []string, add func(path, format string, args ...any)) {
	seen := make(map[string]int, len(services))
	for i, s := range services {
		sp := fmt.Sprintf("%s[%d]", path, i)
		if !ValidServiceName(s) {
			add(sp, "%s", serviceNameMessage)
			continue
		}
		if j, dup := seen[s]; dup {
			add(sp, "duplicates %s[%d]", path, j)
			continue
		}
		seen[s] = i
	}
}

// validateCatalogDownloads checks one entry's downloads against R8: each is
// pinned by exactly one of sha256 or sha512, its URL is https with no userinfo,
// no query and no shell-significant character, and its file name — the URL's
// last path segment — is one the build may place in the fugaro-downloads image
// and is unique in the entry. A download is a build input, so an image-kind
// entry, which builds nothing, refuses the list outright.
//
// The URL's own rules are checked before the file name is read off it, so a URL
// that is empty, not https or unparseable gets one refusal and not two: the
// file name of a URL a build cannot fetch is not the operator's mistake.
func validateCatalogDownloads(path string, e Entry, add func(path, format string, args ...any)) {
	if e.Source.Kind == SourceImage {
		if len(e.Downloads) > 0 {
			add(path, "belongs to a dockerfile or inline entry; this entry's source is image")
		}
		return
	}
	if len(e.Downloads) > maxCatalogDownloads {
		add(path, "must have at most %d entries", maxCatalogDownloads)
	}
	seen := make(map[string]int, len(e.Downloads))
	for i, d := range e.Downloads {
		dp := fmt.Sprintf("%s[%d]", path, i)
		urlOK := true
		if msg := downloadURLMessage(d.URL); msg != "" {
			add(dp+".url", "%s", msg)
			urlOK = false
		}
		switch {
		case d.SHA256 == "" && d.SHA512 == "":
			add(dp, "must pin the file with exactly one of sha256 or sha512")
		case d.SHA256 != "" && d.SHA512 != "":
			add(dp, "must pin the file with exactly one of sha256 or sha512, not both")
		case d.SHA256 != "" && !sha256HexRE.MatchString(d.SHA256):
			add(dp+".sha256", "must be 64 hex characters")
		case d.SHA512 != "" && !sha512HexRE.MatchString(d.SHA512):
			add(dp+".sha512", "must be 128 hex characters")
		}
		if !urlOK {
			continue
		}
		name := d.FileName()
		if name == "Dockerfile" || !downloadFileNameRE.MatchString(name) {
			add(dp+".url", "the URL's last path segment must be a file name of a-z, A-Z, 0-9, '.', '_', '+', '-', not Dockerfile")
			continue
		}
		if j, dup := seen[name]; dup {
			add(dp, "duplicates downloads[%d]: an entry's downloads have distinct file names", j)
			continue
		}
		seen[name] = i
	}
}

// downloadURLMessage names what is wrong with a download's URL, "" when nothing
// is (R8). The shell-significant characters are refused before the URL is
// parsed, so a space is reported as the character the owner wrote rather than
// as a URL that does not parse.
func downloadURLMessage(raw string) string {
	switch {
	case raw == "":
		return "must name the https URL the file is fetched from"
	case strings.ContainsFunc(raw, downloadURLBadRune):
		return "must hold no whitespace, quote or '$'"
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "https":
		return "must be an https URL"
	case u.User != nil:
		return "must not carry userinfo"
	case u.RawQuery != "":
		return "must not carry a query: the file name is the URL's last path segment"
	}
	return ""
}

// downloadURLBadRune reports the characters R8 refuses in a download URL:
// whitespace, a quote or '$'. The URL reaches a build script (F21), so the
// characters a shell would read as syntax are refused where the owner writes
// it.
func downloadURLBadRune(r rune) bool {
	return unicode.IsSpace(r) || r == '"' || r == '\'' || r == '$'
}

// validateCatalogEgress checks one entry's egress list (R1): every target is a
// lower-case DNS name, optionally with a port of 1 to 65535, and no list is
// longer than maxCatalogEgress. It is an allowlist for the tag list's reason —
// the value reaches a hosts file and the runner's exact-match list — and a
// wildcard or an IP literal is refused because the runner resolves the name
// itself and refuses a link-local answer (R2), which a wildcard or a literal
// would step around.
func validateCatalogEgress(path string, egress []string, add func(path, format string, args ...any)) {
	if len(egress) > maxCatalogEgress {
		add(path, "must have at most %d entries", maxCatalogEgress)
	}
	for i, e := range egress {
		if msg := egressTargetMessage(e); msg != "" {
			// The refusal names the value through pluginwire.Printable, as
			// catalogKey does: the owner wrote it, and escaping it is what lets
			// the message name it without carrying a control or bidi character
			// into the log it lands in.
			add(fmt.Sprintf("%s[%d]", path, i), "%s (got %s)", msg, pluginwire.Printable(e))
		}
	}
}

// egressTargetMessage names what is wrong with one egress target, "" when
// nothing is. A target is a host, optionally with a port; the two are checked
// apart so the refusal names which half failed.
func egressTargetMessage(v string) string {
	if v == "" {
		return "must name a host, such as registry.example.com or registry.example.com:443"
	}
	if strings.ContainsFunc(v, badKeyRune) {
		return "must hold no control character"
	}
	host := v
	if i := strings.LastIndex(v, ":"); i >= 0 {
		host = v[:i]
		if msg := egressPortMessage(v[i+1:]); msg != "" {
			return msg
		}
	}
	return egressHostMessage(host)
}

// egressPortMessage names what is wrong with an egress target's port, "" when
// nothing is. The port is the digits between 1 and 65535, and nothing else: a
// leading zero or a sign is a value the owner did not mean, and the runner
// compares the port the fence relayed against the list exactly.
func egressPortMessage(port string) string {
	n, err := strconv.Atoi(port)
	if err != nil || n < 1 || n > 65535 || strconv.Itoa(n) != port {
		return "must name a port of 1 to 65535"
	}
	return ""
}

// egressHostMessage names what is wrong with an egress target's host, "" when
// nothing is.
func egressHostMessage(host string) string {
	switch {
	case host == "":
		return "must name a host, such as registry.example.com"
	case utf8.RuneCountInString(host) > maxCatalogEgressHostLen:
		return fmt.Sprintf("must be at most %d characters", maxCatalogEgressHostLen)
	case !egressHostRE.MatchString(host):
		return "must be a lower-case DNS name, such as registry.example.com"
	case isIPLiteral(host):
		return "must name a host, not an IP address"
	}
	return ""
}

// isIPLiteral reports whether a host is an address rather than a name. The
// second test catches the dotted-quad spellings net.ParseIP refuses — a leading
// zero, a value over 255 — which a resolver still reads as an address; a bare
// integer is a label and not one of them.
func isIPLiteral(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	return strings.Contains(host, ".") && strings.Trim(host, "0123456789.") == ""
}

// validateCatalogSource checks an entry's source against its kind. The kind's
// own fields are required and the others are refused, so one source states
// one definition; the empty ones mean the same as unset everywhere else in
// this package.
func validateCatalogSource(path string, s Source, add func(path, format string, args ...any)) {
	switch s.Kind {
	case SourceDockerfile:
		switch {
		case s.Repo == "":
			add(path+".repo", "is required for a dockerfile source")
		case !repoSlugRE.MatchString(s.Repo) || hasDotSegment(s.Repo):
			add(path+".repo", "must be the owner/name of a repository of this project")
		}
		if s.Path == "" {
			add(path+".path", "is required for a dockerfile source")
		} else if msg := catalogPathMessage(s.Path); msg != "" {
			add(path+".path", "%s", msg)
		}
		if s.Branch != "" && !validBranchName(s.Branch) {
			add(path+".branch", "must be a git branch name")
		}
		if msg := catalogContextMessage(s.Context); msg != "" {
			add(path+".context", "%s", msg)
		}
		addCatalogWrongKind(path, s, SourceDockerfile, add)
	case SourceInline:
		if s.Inline == "" {
			add(path+".inline", "is required for an inline source")
		} else if len(s.Inline) > maxCatalogInlineBytes {
			add(path+".inline", "must be at most %d bytes", maxCatalogInlineBytes)
		}
		addCatalogWrongKind(path, s, SourceInline, add)
	case SourceImage:
		switch {
		case s.Image == "":
			add(path+".image", "is required for an image source")
		case utf8.RuneCountInString(s.Image) > maxCatalogImageRefLen:
			add(path+".image", "must be at most %d characters", maxCatalogImageRefLen)
		case !catalogImageRE.MatchString(s.Image):
			add(path+".image", "%s", catalogImageMessage)
		}
		addCatalogWrongKind(path, s, SourceImage, add)
	default:
		add(path+".kind", "must be %s", catalogKindList())
	}
}

// addCatalogWrongKind refuses the fields that belong to another kind: repo,
// path, branch and context to a dockerfile source, inline to an inline one and
// image to an image one. The message names the kind that owns the field and the
// kind this source is, in that order, rather than phrasing the second as an
// alternative ("not a inline one"): two of the three kind names begin with a
// vowel, so no single indefinite article reads correctly in front of all
// three, and "the" reads for every one of them.
func addCatalogWrongKind(path string, s Source, kind SourceKind, add func(path, format string, args ...any)) {
	for _, f := range []struct {
		key   string
		set   bool
		owner SourceKind
	}{
		{"repo", s.Repo != "", SourceDockerfile},
		{"path", s.Path != "", SourceDockerfile},
		{"branch", s.Branch != "", SourceDockerfile},
		{"context", s.Context != "", SourceDockerfile},
		{"inline", s.Inline != "", SourceInline},
		{"image", s.Image != "", SourceImage},
	} {
		if f.owner == kind || !f.set {
			continue
		}
		add(path+"."+f.key, "belongs to the %s source; this source is %s", f.owner, kind)
	}
}

// catalogPathMessage names what is wrong with a dockerfile source's path, ""
// when nothing is. It is stricter than "inside the repository" alone: the
// path is fetched from a repository and read by a build, so it is one clean
// relative path, as it is (image.key_files' rules, stated for this key
// because the messages a repository reads must name this one).
//
// The first two rules are what a path must not carry rather than what it must
// be: it is written into the fetch's own command line and into the messages a
// person reads, so a control character (a newline, an escape sequence) or a
// path of ten thousand bytes is refused before it reaches either.
func catalogPathMessage(f string) string {
	switch {
	case strings.ContainsFunc(f, badKeyRune):
		return "must hold no control character"
	case utf8.RuneCountInString(f) > maxCatalogPathLen:
		return fmt.Sprintf("must be at most %d characters", maxCatalogPathLen)
	case strings.HasPrefix(f, "/"):
		return "must be a relative path inside the repository"
	case slices.Contains(strings.Split(f, "/"), ".."):
		return "must not hold a .. segment: the path is read inside the repository it names"
	case f == ".":
		return "must name a Dockerfile, not the repository root"
	case path.Clean(f) != f:
		return "must be a clean path: no trailing slash, no // and no . segment"
	}
	return ""
}

// catalogContextMessage names what is wrong with a dockerfile source's context,
// "" when nothing is. It is catalogPathMessage's rules, held for a directory
// rather than for one file: the rules the two share read the same whichever key
// carries the value, except the .. segment one, which names the context because
// that is the key the operator wrote it on. The values the two keys disagree
// about are exactly what a directory is allowed and a file is not. A file has no
// repository root and no trailing slash, so the path refuses both; a context
// names the directory a build runs on, so the root is a legitimate one — the
// value the issue's own example spells (D1392) — and a directory is written
// with its own trailing slash, which is how the key's own example spells `ci/`
// (D1391). Everything else is the path's rule, cleanliness included: the
// trimmed value is one clean relative path, so a `//` or a `.` segment is
// refused. The empty value is an entry with no context, the entry this
// amendment leaves exactly as it was, and no rule here reads it.
func catalogContextMessage(f string) string {
	switch {
	case strings.ContainsFunc(f, badKeyRune):
		return "must hold no control character"
	case utf8.RuneCountInString(f) > maxCatalogPathLen:
		return fmt.Sprintf("must be at most %d characters", maxCatalogPathLen)
	case strings.HasPrefix(f, "/"):
		return "must be a relative path inside the repository"
	case slices.Contains(strings.Split(f, "/"), ".."):
		return "must not hold a .. segment: the context is read inside the repository it names"
	case f != "" && path.Clean(f) != strings.TrimSuffix(f, "/"):
		return "must be a clean path: no // and no . segment"
	}
	return ""
}
