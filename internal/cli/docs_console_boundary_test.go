package cli

// The Go/console boundary (desktop-console plan, Task 0.3; design section 8.1
// item 4 and section 9.5 item 2).
//
// The console lives in this repository under console/ (design D3) and is not a
// Go package: go build ./..., go vet ./... and gofmt -l . take no notice of it,
// go.mod and go.sum gain nothing from it, and no Go file in this module builds
// against a path under console/. Three named tests hold that claim, so it stays
// true a year after the task that made it:
//
//   - TestConsoleIsOutsideTheGoModule -- (a1) no Go file in the module has an
//     import under console/; (a3) the allow-list of files permitted to MENTION
//     a console/ path, plus the two halves of that list's contract -- its size
//     is pinned, so a fifth entry cannot arrive quietly;
//     and that console/ itself holds no Go code, no go.mod and no go.sum.
//   - TestGoModHasNoConsoleDependency -- (b) go.mod's require block is
//     unchanged from the baseline recorded in this file, and go.sum names no
//     module under console/.
//   - TestNoGoFileEmbedsFromConsole -- (a2) no file, test or otherwise, has a
//     go:embed directive over a console/ path.
//
// THE BOUNDARY IS ABOUT CODE, NOT ABOUT BYTES, and that distinction is what
// reconciles this task with Task 0.1. Task 0.1's own Go test --
// internal/cli/docs_desktop_console_test.go -- reads console/docs/json-contract.md
// AS BYTES: readDoc(t, path) on a path built from the repository root, in the
// convention every docs_*_test.go here already uses for docs/. An earlier
// revision of the plan forbade ANY Go file referencing a path under console/,
// which made Task 0.1 impossible to write. So (a1) matches on IMPORT LINES
// only -- an import path is a module path, which is the real boundary, while a
// comment or a string that merely names console/docs/json-contract.md is a read
// of a document -- and the allow-list below carries the files those reads live
// in: this test's own partner for the sections whose command is still in the
// core, and, since ee-reorg E2.1b and E2.2b1 moved the coordinator's and the
// report's commands and shapes to ee/, those packages' copies of the same check
// for the sections that document it. The fourth entry reads no console document
// at all: security-classification SC1's floor names every tree the engine holds
// security-sensitive, the console's main process among them, as a glob in a data
// table. The list's second half is asserted too, because the exception is
// narrow: an allow-listed file may mention a console/ path and may neither
// import one nor embed one. Widening the list is a deliberate edit to the slice
// below, with a test that fails on the size changing, rather than a quiet new
// reference in some future file.
//
// The mention half of (a3) is a heuristic, and the file says which half of it
// is which. Its floor is the plan's literal rule: a file whose text holds the
// string "console/" is a mention, wherever that string appears, which is
// deliberately loose -- a string like "github.com/x/console/y" is reported too,
// and the answer is an allow-list entry or a reworded string, made on purpose.
// Above that floor sits a segment-aware detector for the spellings the literal
// rule cannot see, because no single literal holds "console/": a "console" path
// SEGMENT (the word between separators, not a substring of a longer word) that
// sits next to a "docs" segment or is written as a directory, including inside
// a filepath.Join/path.Join argument list -- so Join("..", "..", "console",
// "docs", "json-contract.md") is a mention and Join(tmp, "consolekit", "x") is
// not -- and a RELATIVE path that ends at the directory, "../../console", which
// is the bare reference to console/ itself and holds no "console/" for the
// floor. The detector does not follow a path assembled from variables, and it
// cannot prove that a "console" segment is THIS repository's console; both
// limits err toward the floor, which is the plan's rule and stays in force.
//
// This file is the scanner, so the mention half of (a3) exempts it by name: it
// necessarily holds the literal "console/" itself (in the checks, in their
// messages, and in the exemption), and a test cannot list itself without naming
// itself. It is NOT exempt from (a1) or (a2): the walk covers every Go file in
// the module including this one, so this file's own imports and its own embed
// directives are checked like any other file's.
//
// The walk reads every .go file of the module except three kinds of directory,
// and it is worth being exact about which is which. A name beginning with "."
// or "_" is ignored by the go tool in every version, so those are stepped out
// of -- that is what keeps a nested checkout under .worktrees/ or
// .claude/worktrees/, a second copy of this module and of the console work in
// flight, from failing THIS module's boundary. A directory go.mod's `ignore`
// directive names is stepped out of as well, because the module itself says so.
// node_modules is stepped over by name at any depth, whether it is a directory
// or a symlink to one: it is a package manager's install tree, gitignored in
// every npm project of this repository (console/.gitignore and the ones beside
// it), so it is never part of the module as committed, and its size -- and what
// it holds -- are whatever a developer installed rather than anything the
// repository has. Walking it made this scan's cost whatever that install was and
// had it read every .go file a dependency tree happened to ship; a FIFO named
// *.go in there made the read below block forever. Two directories are
// deliberately walked in every case: console/ itself (a Go file there is
// exactly what (a3) forbids) and testdata/ (a reference in a file the build
// ignores is still a reference this contract forbids).
//
// The walk reads a file only where the entry is a regular one, and a .go entry
// that is not is a refusal rather than a silent skip. The go tool builds a
// symlinked .go file like any other, so stepping over a link would quietly
// shorten the scan and leave the boundary a way around; a FIFO, a device or a
// socket is not a file a checkout holds, and opening one is a read that may
// never return. A read error is returned rather than skipped, so a file that
// disappears mid-scan fails the test instead of quietly shortening it.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// consoleDirName is the directory at the module root the whole boundary is
// about. It is also the token the scans below look for, so it is spelled once.
const consoleDirName = "console"

// consoleNodeModulesDirName is the name of a package manager's install tree.
// The walk steps over it at any depth (see consoleBoundarySkipDir): it is
// gitignored in every npm project of this repository, so it is never part of
// the module, and reading it is reading a developer's install.
const consoleNodeModulesDirName = "node_modules"

// consoleBoundarySelf is this file, relative to the module root. The mention
// half of (a3) exempts it, and only it, and only from that half. The path is
// written out rather than derived from runtime.Caller, which reports what the
// compiler recorded and so can be a trimmed path under -trimpath. If this file
// is ever renamed, the scan reports it as a file that mentions a console/ path
// and is not on the allow-list -- a loud failure whose fix is this constant.
const consoleBoundarySelf = "internal/cli/docs_console_boundary_test.go"

// consoleBoundaryAllowList is the allow-list of Go files permitted to mention a
// path under console/ without importing anything from it: the console contract's
// own docs tests, which read console/docs/json-contract.md as bytes (Task 0.1,
// and Task 0.2's sibling test in the same file). Task 0.3 says the exception is
// declared in the test that grants it rather than assumed, so this slice is that
// declaration: the entries, a test named for the list's size, and a per-entry
// assertion that the file imports no console/ path and embeds nothing from one.
//
// The second entry arrived with ee-reorg E2.1b, and it is one entry rather than
// a widening of the rule. The coordinator's command and the shapes §6.13 of the
// contract documents moved out of the core into ee/coordinator, so the half of
// the contract check that reads §6.13 back off the tagged tree -- the nine JSON
// shapes and the command's own flags, which an untagged build compiles neither
// of -- moved with them (ee/coordinator/cli/console_contract_test.go). That file
// reads the contract and the design's spawn row for its command exactly as this
// one does: as bytes, importing nothing and embedding nothing. The core's half
// keeps every section whose command is still in the core, so between them the
// two files read the same documents the one file read before, and the case for
// the second entry is the move itself, argued in the commit that made it.
//
// The third arrived the same way with ee-reorg E2.2b1: the report's command and
// the three JSON shapes §4 of the contract documents moved out of the core into
// ee/report, so §4 and §8's report row moved with them
// (ee/report/cli/console_contract_test.go), read as bytes and embedding nothing
// like the other two.
//
// The fourth is the settings-edit plan's C4, and it is the same kind of
// exception: the console's hermetic CLI stub answers `fugaro settings --json`
// with a committed document (console/test/fixtures/settings.json) that the e2e
// spec draws as the CLI's own read, the schema that documents that document is
// schemas/settings.schema.json, and the test that holds the one to the other is
// the schema's own (schemas/schemas_test.go, TestSettingsConsoleFixture), which
// is the file that already validates a document of this repository against a
// schema it owns (TestProjectLayerDocsExample reads docs/project-layer.md). The
// read is bytes: no import under console/, no go:embed, and no Go file that
// builds against anything the console holds.
//
// The fifth is the same fixture read from this package's side, and it is the
// other half of the same claim: the registry answers a row's `sensitive` and
// supplies the layers the narrowest-layer rule reads (the entry above), but
// `target_layer` is settingsDefaultLayer's own answer, `owner` is the word
// settingsOwnerCommands makes of the registry's owner token (D1178), and `writable` is
// settingsWriteRow's -- the write's decision the read copies, D1102 -- and all
// three of those live in this package. So the test that holds the fixture to
// them (internal/cli/settings_console_fixture_test.go,
// TestSettingsConsoleFixtureOwnerAndWritable) is the one file here that reads a
// console document to ask this package's own functions, which is why it is an
// entry and not a line in a test of its own. Bytes again, like the other four:
// no import under console/, no go:embed, nothing built against what the console
// holds.
//
// The sixth arrived with security-classification SC1
// (docs/security-classification/implementation-plan.md §4), and it is the one
// entry that reads no console document: the engine's security-pattern floor
// (internal/orchestrator/sensitivity/floor.go) names every tree this repository
// holds security-sensitive, one name, one category and one glob per row, and the
// console's main process — where the spawn and IPC allow-lists are — is one of
// them (reconciliation §6's `console-main` row). The reference is a glob in a
// data table and not a read of the tree: that file imports nothing from console/
// and embeds nothing from it, which is what the per-entry assertions below check
// it for. The case for the entry is that a floor naming the console is the floor
// the routing text asks for — the fixture that holds those paths already lives
// in that package's testdata, and a floor that could not name them would be a
// list that cannot cover the rule it is measured against.
//
// The seventh is the same design's SC3: `fugaro security paths` is the reader an
// agent calls instead of guessing what a repository treats as security-sensitive
// (D1512), and the document it prints is part of this contract — console/docs/
// json-contract.md §6.23, written in the same change. The test that holds the
// command's own output to that section (internal/cli/security_test.go,
// TestSecurityPathsNamesItsFieldsInTheContract: every key the command prints is
// named by the section, and the section names the command's two flags and the
// three layer words) is what reads it, as §6.21's and §6.22's own checks do from
// the entries above. Bytes again, like the five before it: no import under
// console/, no go:embed, nothing built against what the console holds.
//
// The eighth is the short-run-ids plan's SR10, and it is the first entry whose
// read is of the console's **fixtures** rather than of a document the console
// and the CLI both describe. The live tab follows `watch` in the three things
// D1704 names -- the order of the rows, the short ID each row is named by, and
// the words a state is said in -- and the plan asks for that to be a test rather
// than a promise. The fixtures are the data the two sides share
// (console/test/fixtures/watch-parity.json, recorded from watch's own renderers
// over one fixed view, and the console's copy of SR1's short-ID case table),
// and the test that regenerates the one and holds the other to the Go table is
// internal/watch/console_parity_test.go. Bytes, like every entry above: no
// import under console/, no go:embed, and nothing in that file is built against
// anything the console holds -- it reads the JSON the console's own suite reads.
var consoleBoundaryAllowList = []string{
	"internal/cli/docs_desktop_console_test.go",
	"ee/coordinator/cli/console_contract_test.go",
	"ee/report/cli/console_contract_test.go",
	"schemas/schemas_test.go",
	"internal/cli/settings_console_fixture_test.go",
	"internal/orchestrator/sensitivity/floor.go",
	"internal/cli/security_test.go",
	"internal/watch/console_parity_test.go",
}

// consoleGoModRequireBaseline is go.mod's require block as recorded when Task
// 0.3 landed -- every require line of both blocks (the direct one and the
// indirect one), whitespace-trimmed and sorted, comments and all. Task 0.3
// states the rule as "unchanged from a recorded baseline, so the console cannot
// smuggle a Go dependency in", and this is that baseline.
//
// The maintenance rule, so a future reader does not read a red test as a
// mystery: a dependency added to go.mod on purpose is a deliberate edit to this
// slice, made in the same commit as the require line and said out loud in that
// commit's message. A require line that arrives WITHOUT an edit here is the
// failure this test exists for.
//
// Three entries that rule has already been applied to. `spf13/pflag` was
// promoted from the indirect block to the direct one by `next`'s Task 1.6 work
// (internal/cli and plugin test files import it directly, so the direct require
// is what the toolchain asks for), which is why its line here carries no
// "// indirect" comment. `rsc.io/qr` was a new require of the pairing CLI's
// T4: `internal/cli/pair.go` draws the QR the operator shows from it, so the
// module is a direct dependency of the CLI and nothing else in the tree
// imports it. `muesli/termenv` was promoted the same way by the CLI output
// work's CL1 (D1355, the owner's approved dependency): `internal/report`
// renders its step markers with it, forcing the colour profile the reporter
// itself decided on. None of the three is the console's: the console still
// contributes nothing to this module.
//
// The fourth is the MCP server's, and it is the one entry here that is a new
// dependency rather than a promotion. `zitadel/oidc` is the authorization
// library the owner answered D921 with (docs/mcp-server/reconciliation.md §4),
// and the authorization server of ee/coordinator/mcpauth (plan task M5) is
// built on it. Its licence is the first owner check of reconciliation.md §6,
// and the owner answered that check himself on 2026-11-07: he read
// docs/mcp-server/licence-table.md and the clearance is recorded in
// docs/mcp-server/licence-gate.md, so the require line below stands on a check
// that is met rather than ahead of one. The three indirect entries beside it
// (`zitadel/schema`, `muhlemmer/gu`, `kr/text`) and the version bumps `go mod
// tidy` made at the same time are the module graph the new require brings, not
// decisions of their own. The console contributes nothing to any of them
// either.
//
// The fifth is the portal's, and it is also a new dependency rather than a
// promotion. `cloud.google.com/go/firestore` is the storage the portal's plan
// names for the portal's own records (docs/portal/implementation-plan.md F24,
// task P1.2): ee/keyservice/docstore's backend for it imports the client, and
// nothing outside `ee/` imports any of it — hence a require line where there
// was none. `google.golang.org/grpc` moves from the indirect block to the
// direct one with it, at the version recorded here, because that same file
// reads a lookup that found nothing as `codes.NotFound` rather than as a
// failure; `cloud.google.com/go/longrunning` is the graph the two bring. Both
// modules were already in this module's graph at these versions, and none of
// the three is here for the console's sake: the console contributes nothing to
// this module.
//
// The sixth is the portal's too, and the second of F24's three to land. The
// plan names `github.com/getsentry/sentry-go` as what the portal's API reports a
// panic or a 5xx answer with (task P1.6): ee/keyservice/errreport.go is its
// only importer, the API mount is the only thing that builds a client, and
// nothing outside `ee/` imports any of it. At this version it brings no
// indirect entry with it, so the require line below is the whole of what the
// module graph gained, and it is not here for the console's sake either.
//
// The seventh is nobody's dependency at all: it is the version of the graph
// already there, moved by the dependabot `go_modules` group bump (#2677), which
// took `go.opentelemetry.io/otel` and `/metric` to v1.47.0, `/trace`, `/sdk`
// and `/sdk/metric` with them, and brought `go.opentelemetry.io/otel/log` into
// the graph at the same version. A bot cannot make the deliberate edit this
// slice asks for, so the bump landed without one and this test has been red on
// `main` since; the six lines move here instead. Nothing under console/ or
// website/ imports any of them, they carry the Apache-2.0 the module's licence
// table already cleared, and the console still contributes nothing to this
// module.
//
// The eighth is the portal's third and last F24 dependency, and it is a new
// require rather than a promotion: `cloud.google.com/go/kms` is the managed key
// service the portal's plan names for its two keys (docs/portal/implementation-plan.md
// F24, task P1.7) -- ee/keyservice/kmssigner.go signs a licence key's claim set
// with an asymmetric key version and ee/keyservice/kmsseal.go seals a handover
// bundle with a symmetric one, and nothing outside `ee/` imports either file.
// It is a direct require for the same reason `firestore` above is: the plan put
// the two programs that build those clients in this module. Every other line
// that moved with it is the module graph the new require brings -- the
// `cloud.google.com/go/auth`, `iam`, `compute/metadata`, `longrunning`,
// `s2a-go`, `enterprise-certificate-proxy`, `gax-go`, `golang.org/x/*`,
// `genproto` and `google.golang.org/api` versions the toolchain resolved -- and
// each is a version of a module already in this graph rather than a decision of
// its own. Nothing under console/ or website/ imports any of them, so neither
// boundary this baseline holds has moved.
var consoleGoModRequireBaseline = []string{
	"cel.dev/expr v0.25.2 // indirect",
	"cloud.google.com/go v0.123.0 // indirect",
	"cloud.google.com/go/auth v0.24.1-0.20261001053825-dbc26066f70a // indirect",
	"cloud.google.com/go/auth/oauth2adapt v0.3.0 // indirect",
	"cloud.google.com/go/compute/metadata v0.10.0 // indirect",
	"cloud.google.com/go/firestore v1.24.0",
	"cloud.google.com/go/iam v1.14.0 // indirect",
	"cloud.google.com/go/kms v1.37.0",
	"cloud.google.com/go/longrunning v1.5.0 // indirect",
	"cloud.google.com/go/monitoring v1.30.0 // indirect",
	"cloud.google.com/go/storage v1.68.0",
	"github.com/GoogleCloudPlatform/opentelemetry-operations-go/detectors/gcp v1.34.0 // indirect",
	"github.com/GoogleCloudPlatform/opentelemetry-operations-go/exporter/metric v0.57.0 // indirect",
	"github.com/GoogleCloudPlatform/opentelemetry-operations-go/internal/resourcemapping v0.57.0 // indirect",
	"github.com/aymanbagabas/go-osc52/v2 v2.0.1 // indirect",
	"github.com/bmatcuk/doublestar/v4 v4.10.4",
	"github.com/cespare/xxhash/v2 v2.3.0 // indirect",
	"github.com/charmbracelet/bubbletea v1.3.10",
	"github.com/charmbracelet/colorprofile v0.2.3-0.20250311203215-f60798e515dc // indirect",
	"github.com/charmbracelet/lipgloss v1.1.0 // indirect",
	"github.com/charmbracelet/x/ansi v0.10.1 // indirect",
	"github.com/charmbracelet/x/cellbuf v0.0.13-0.20250311204145-2c3ea96c31dd // indirect",
	"github.com/charmbracelet/x/term v0.2.1 // indirect",
	"github.com/cncf/xds/go v0.0.0-20260202195803-dba9d589def2 // indirect",
	"github.com/creack/pty v1.1.24 // tests only: the hidden-prompt test needs a pseudo-terminal",
	"github.com/envoyproxy/go-control-plane/envoy v1.37.0 // indirect",
	"github.com/envoyproxy/protoc-gen-validate v1.3.3 // indirect",
	"github.com/erikgeiser/coninput v0.0.0-20211004153227-1c3628e74d0f // indirect",
	"github.com/felixge/httpsnoop v1.1.0 // indirect",
	"github.com/getsentry/sentry-go v0.50.0",
	"github.com/go-jose/go-jose/v4 v4.1.6 // indirect",
	"github.com/go-logr/logr v1.4.4 // indirect",
	"github.com/go-logr/stdr v1.2.2 // indirect",
	"github.com/google/s2a-go v0.1.11 // indirect",
	"github.com/google/uuid v1.6.0 // indirect",
	"github.com/google/wire v0.7.0 // indirect",
	"github.com/googleapis/enterprise-certificate-proxy v0.3.23 // indirect",
	"github.com/googleapis/gax-go/v2 v2.27.0 // indirect",
	"github.com/inconshreveable/mousetrap v1.1.0 // indirect",
	"github.com/klauspost/compress v1.20.1",
	"github.com/kr/text v0.2.0 // indirect",
	"github.com/lucasb-eyer/go-colorful v1.2.0 // indirect",
	"github.com/mattn/go-isatty v0.0.20 // indirect",
	"github.com/mattn/go-localereader v0.0.1 // indirect",
	"github.com/mattn/go-runewidth v0.0.16",
	"github.com/muesli/ansi v0.0.0-20230316100256-276c6243b2f6 // indirect",
	"github.com/muesli/cancelreader v0.2.2 // indirect",
	"github.com/muesli/termenv v0.16.0 // the reporter's steps, with the colour profile forced (D1355)",
	"github.com/muhlemmer/gu v0.3.1 // indirect",
	"github.com/planetscale/vtprotobuf v0.6.1-0.20240319094008-0393e58bdf10 // indirect",
	"github.com/rivo/uniseg v0.4.7 // indirect",
	"github.com/santhosh-tekuri/jsonschema/v6 v6.0.3",
	"github.com/spf13/cobra v1.10.2",
	"github.com/spf13/pflag v1.0.9",
	"github.com/spiffe/go-spiffe/v2 v2.8.1 // indirect",
	"github.com/xo/terminfo v0.0.0-20220910002029-abceb7e1c41e // indirect",
	"github.com/zitadel/oidc/v3 v3.51.17",
	"github.com/zitadel/schema v1.3.2 // indirect",
	"go.opentelemetry.io/auto/sdk v1.2.1 // indirect",
	"go.opentelemetry.io/contrib/detectors/gcp v1.44.0 // indirect",
	"go.opentelemetry.io/contrib/instrumentation/google.golang.org/grpc/otelgrpc v0.68.0 // indirect",
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.69.0 // indirect",
	"go.opentelemetry.io/otel v1.47.0 // indirect",
	"go.opentelemetry.io/otel/log v1.47.0 // indirect",
	"go.opentelemetry.io/otel/metric v1.47.0 // indirect",
	"go.opentelemetry.io/otel/sdk v1.47.0 // indirect",
	"go.opentelemetry.io/otel/sdk/metric v1.47.0 // indirect",
	"go.opentelemetry.io/otel/trace v1.47.0 // indirect",
	"gocloud.dev v0.46.0",
	"golang.org/x/crypto v0.58.0 // indirect",
	"golang.org/x/net v0.61.0 // indirect",
	"golang.org/x/oauth2 v0.37.0",
	"golang.org/x/sync v0.24.0 // indirect",
	"golang.org/x/sys v0.49.0",
	"golang.org/x/term v0.47.0 // the hidden prompt of fugaro secrets set",
	"golang.org/x/text v0.43.0 // the artifact-name collision rule normalizes and FULL folds with it",
	"golang.org/x/time v0.16.0 // indirect",
	"golang.org/x/xerrors v0.0.0-20240903120638-7835f813f4da // indirect",
	"google.golang.org/api v0.304.0",
	"google.golang.org/genproto v0.0.0-20261012220534-4341edf3f941 // indirect",
	"google.golang.org/genproto/googleapis/api v0.0.0-20261012220534-4341edf3f941 // indirect",
	"google.golang.org/genproto/googleapis/rpc v0.0.0-20261012220534-4341edf3f941 // indirect",
	"google.golang.org/grpc v1.84.0",
	"google.golang.org/protobuf v1.36.12 // indirect",
	"gopkg.in/yaml.v3 v3.0.1",
	"rsc.io/qr v0.2.0",
}

// consoleEmbedDirectiveRE matches a go:embed directive comment and captures its
// patterns.
var consoleEmbedDirectiveRE = regexp.MustCompile(`^//go:embed\s+(.+)$`)

// consoleBoundaryRoot is the module root, read the way this package's docs
// tests read theirs: these tests run with the package directory as their working
// directory, so the root is two levels up. It fails loudly rather than scanning
// an empty tree if the layout ever changes.
func consoleBoundaryRoot(t *testing.T) string {
	t.Helper()
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("no go.mod at %s: these paths assume the test runs from internal/cli: %v", root, err)
	}
	return root
}

// consoleBoundaryIgnoredDirs returns the module-root-relative directories
// go.mod's `ignore` directives exclude from the module (a Go 1.24 directive),
// slash-separated and with any "./" prefix removed.
//
// It is read from the module rather than assumed: a directory the module
// declares out of its build is stepped over because the module says so, which
// is a statement about this module and not a name the walk happens to know.
// node_modules needs no directive of its own -- the walk steps over it by name
// (consoleBoundarySkipDir) -- and a name beginning with "." or "_" is ignored
// by the go tool in every version and needs none either.
func consoleBoundaryIgnoredDirs(t *testing.T) []string {
	t.Helper()
	var out []string
	for _, line := range strings.Split(readDoc(t, "go.mod"), "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "ignore ")
		if !ok {
			continue
		}
		if p := strings.TrimPrefix(strings.TrimSpace(rest), "./"); p != "" && p != "." {
			out = append(out, p)
		}
	}
	return out
}

// consoleBoundarySkipDir reports whether the walk steps out of a directory
// rather than into it: a name beginning with "." or "_" (ignored by the go tool
// everywhere -- .git/ and a nested checkout under .worktrees/ or
// .claude/worktrees/ are both that), a root-relative path go.mod's `ignore`
// directive excludes from the module, or node_modules.
//
// node_modules is stepped over by NAME and at any depth, because it is a package
// manager's install tree: npm writes it as a directory, a worktree that links
// the main checkout's install (or a pnpm-style store) makes it a symlink to one,
// and the walk steps over either spelling (the file half of that rule is in
// consoleBoundaryWalk). What is stepped over is a package manager's tree, never
// a directory of the module's own source. The dot/underscore rule is about
// directories: a FILE the go tool ignores -- a "_"-prefixed one, or any file
// under testdata/ -- is still read, because a reference in a file the build
// ignores is still a reference this contract forbids.
func consoleBoundarySkipDir(name, rel string, ignored []string) bool {
	return name == consoleNodeModulesDirName ||
		strings.HasPrefix(name, ".") ||
		strings.HasPrefix(name, "_") ||
		slices.Contains(ignored, rel)
}

// consoleBoundaryNotRegular is the refusal the walk returns for a .go entry that
// is not a regular file. It is a failure and not a skip on purpose: the go tool
// builds a symlinked .go file like any other, so stepping over one would quietly
// shorten the scan, and a FIFO, a device or a socket is a read that may never
// return -- a console/node_modules that holds one hangs this scan instead of
// failing it. The message names the fix, since the file it points at is the
// whole of what a reader has to change.
func consoleBoundaryNotRegular(rel string) error {
	return fmt.Errorf("%s is not a regular file (a symlink, FIFO, device or socket): the scan reads the module's own .go files, and the go tool builds a symlinked one, so this is a failure rather than a skip -- make it a regular file", rel)
}

// consoleBoundaryGoFiles is every .go file in the module, relative to the root,
// slash-separated and sorted. It asserts the walk found a module, so no check
// below can pass by looking at nothing.
func consoleBoundaryGoFiles(t *testing.T, root string) []string {
	t.Helper()
	files, err := consoleBoundaryWalk(root, consoleBoundaryIgnoredDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(files)
	// A scan that silently lost the module would pass every check below by
	// looking at nothing.
	if len(files) < 100 {
		t.Fatalf("found %d .go files under %s: the walk lost the module", len(files), root)
	}
	return files
}

// consoleBoundaryWalk is consoleBoundaryGoFiles without the "did it find the
// module" guard, so a test can point it at a small tree it built itself, and
// with the directories to step out of passed in rather than read from go.mod.
// An error is returned, never swallowed: a file that cannot be read, and a .go
// entry that is not a regular file, fail the test rather than leaving the scan
// short.
func consoleBoundaryWalk(root string, ignored []string) ([]string, error) {
	var files []string
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if d.IsDir() {
			if consoleBoundarySkipDir(d.Name(), rel, ignored) {
				return fs.SkipDir
			}
			return nil
		}
		// A link to the install tree -- a worktree that points node_modules at
		// the main checkout's -- is stepped over by the same name, so neither
		// spelling of the tree is walked.
		if d.Name() == consoleNodeModulesDirName {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") {
			return nil
		}
		if !d.Type().IsRegular() {
			return consoleBoundaryNotRegular(rel)
		}
		files = append(files, rel)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// consoleBoundaryModulePath is go.mod's module path, which is what makes an
// import path checkable: "under console/" means "<module>/console" or below.
func consoleBoundaryModulePath(t *testing.T, root string) string {
	t.Helper()
	gomod := readDoc(t, "go.mod")
	for _, line := range strings.Split(gomod, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "module ")
		if ok {
			if mod := strings.TrimSpace(rest); mod != "" {
				return mod
			}
		}
	}
	t.Fatalf("go.mod at %s declares no module path", root)
	return ""
}

// consoleBoundaryImports returns a Go file's import paths, parsed rather than
// grepped: the match is on import lines, so a comment or a string that merely
// names console/docs/json-contract.md -- Task 0.1's whole reason for the
// allow-list -- is not an import and is not this check's business. The second
// result is false for a file the parser refuses (a deliberately broken fixture
// in some testdata/), which its callers scan as text instead.
func consoleBoundaryImports(t *testing.T, file, src string) ([]string, bool) {
	t.Helper()
	f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.ImportsOnly)
	if err != nil {
		return nil, false
	}
	var out []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Errorf("%s: the import %s is not a quoted path", file, imp.Path.Value)
			continue
		}
		out = append(out, p)
	}
	return out, true
}

// consoleBoundaryImportReachesConsole reports whether an import path reaches the
// module root's console directory. An import path is a module path, so the first
// case is the boundary directly; the second covers a relative import, which
// cannot compile in a module but is the same reference spelled differently --
// the boundary is about what a file says. A relative path is resolved against
// the importing file's own directory, so "../../console" from internal/cli
// reaches the root console/ and is caught, while a path that lands on some other
// directory named console is a different directory and is not this boundary.
func consoleBoundaryImportReachesConsole(fileRel, imp, consolePkg string) bool {
	switch {
	case imp == consolePkg, strings.HasPrefix(imp, consolePkg+"/"):
		return true
	case strings.HasPrefix(imp, "./"), strings.HasPrefix(imp, "../"):
		return consoleBoundaryResolvedIntoConsole(fileRel, imp)
	}
	return false
}

// consoleBoundaryResolvedIntoConsole resolves a slash-separated path written
// inside the file at fileRel (both relative to the module root) and reports
// whether it lands in the root console/ directory. This is the one place the
// "which console/ is this?" question is answered, so an import and an embed
// pattern cannot disagree about it. The resolution itself is shared with the
// ee/ boundary (docs_ee_repo_test.go), which asks the same question of a
// different directory: a second copy of the answer is how two boundaries drift.
func consoleBoundaryResolvedIntoConsole(fileRel, p string) bool {
	return boundaryResolvedIntoDir(path.Dir(fileRel), p, consoleDirName)
}

// boundaryResolvedIntoDir resolves a slash-separated path written inside the
// directory baseDir (both relative to the module root) and reports whether it
// lands ON the root's dirName directory: "console/docs/x" from the root package
// and "../../ee/README.md" from internal/cli both do, while a nested
// "somewhere/ee/x" names a different directory and does not. An empty path
// resolves to baseDir, which is no root directory's name.
func boundaryResolvedIntoDir(baseDir, p, dirName string) bool {
	resolved := path.Join(baseDir, path.Clean(p))
	return resolved == dirName || strings.HasPrefix(resolved, dirName+"/")
}

// consoleDirLiteralRE is the literal floor: "console/" as its own path segment.
// A name that merely ends in it -- docs/desktop-console/spec.md is a spec
// folder, not the module's console directory -- is another directory.
var consoleDirLiteralRE = regexp.MustCompile(`(^|[^A-Za-z0-9_-])` + consoleDirName + `/`)

// consoleBoundaryMention reports whether a Go file mentions a path under the
// module root's console directory -- the (a3) question, asked of one file.
//
// Two detections, and the difference between them is the point. The floor is
// the plan's literal rule: the string "console/" anywhere in the file counts,
// wherever it appears and whatever it is part of. It is deliberately loose. A
// string like "github.com/x/console/y" is therefore a mention, and a file that
// has one either joins the allow-list on purpose or words the string
// differently on purpose; neither is a decision this test makes for the author.
//
// The detector above the floor exists because some files name the console
// without ever writing "console/" in one literal -- filepath.Join("..", "..",
// "console", "docs", "x") is the same path spelled in pieces -- so the file is
// parsed and read as paths: see consoleBoundaryPathMentionsConsole for what a
// "console" segment has to be to count, and consoleBoundaryJoinMentionsConsole
// for the argument-list half. A file the parser refuses is read as runs of
// quoted literals instead, since a broken fixture is exactly the kind of file
// that would otherwise carry a reference past every check.
func consoleBoundaryMention(file, src string) bool {
	if consoleDirLiteralRE.MatchString(src) {
		return true
	}
	f, err := parser.ParseFile(token.NewFileSet(), file, src, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		// No AST to read, so the quoted literals are read as they are written:
		// each one on its own, and each comma-separated run as the list of path
		// segments it is in the Join spelling. Both are asked the same question
		// the parsed path asks.
		literals := consoleStringLitRE.FindAllString(src, -1)
		for _, q := range literals {
			if s, err := strconv.Unquote(q); err == nil && consoleBoundaryPathMentionsConsole(s) {
				return true
			}
		}
		for _, run := range consoleStringRunRE.FindAllString(src, -1) {
			var parts []string
			for _, q := range consoleStringLitRE.FindAllString(run, -1) {
				if s, err := strconv.Unquote(q); err == nil {
					parts = append(parts, s)
				}
			}
			if len(parts) > 1 && consoleBoundaryPathMentionsConsole(strings.Join(parts, "/")) {
				return true
			}
		}
		return false
	}
	mention := false
	ast.Inspect(f, func(n ast.Node) bool {
		switch v := n.(type) {
		case *ast.BasicLit:
			if v.Kind == token.STRING {
				if s, err := strconv.Unquote(v.Value); err == nil && consoleBoundaryPathMentionsConsole(s) {
					mention = true
				}
			}
		case *ast.CallExpr:
			if consoleBoundaryJoinCall(v) && consoleBoundaryJoinMentionsConsole(v.Args) {
				mention = true
			}
		}
		return true
	})
	return mention
}

// consoleBoundaryPathMentionsConsole reports whether a path-shaped string names
// the module's console directory. What counts is a "console" SEGMENT -- the
// word between separators, so "consolekit" and "console.md" are other names --
// that either sits in a relative path ("." or ".." first, which can only mean a
// path built from this module), or is followed by a "docs" segment, which is
// how the console's own paths are written, or is followed by a separator, which
// is a reference to the directory itself. It answers "does this string look
// like a console path", not
// "is this string the path of THIS repository's console": a string from another
// tree with the same shape counts, and the literal floor above counts more
// still, which is the direction the plan's rule asks for.
func consoleBoundaryPathMentionsConsole(s string) bool {
	segs := strings.Split(s, "/")
	// Relative to where the file sits: "." and ".." can only mean a path built
	// from this module, so a "console" segment anywhere in one is this
	// boundary. It is what catches the bare directory reference "../../console"
	// -- no trailing separator for the first case below, no "docs" beside it,
	// and nothing else in this file sees it: it is not an import, not an embed
	// pattern, and the literal floor looks for "console/", which it does not
	// hold. A module path ending in "/console" (github.com/x/console) is
	// somebody else's directory and is deliberately not this case.
	relative := len(segs) > 1 && (segs[0] == "." || segs[0] == "..")
	for i, seg := range segs {
		if seg != consoleDirName {
			continue
		}
		// console/ itself: followed by "docs", or by the separator alone.
		if i+1 < len(segs) && (segs[i+1] == "docs" || segs[i+1] == "") {
			return true
		}
		if relative {
			return true
		}
	}
	return false
}

// consoleBoundaryJoinCall reports whether a call is a filepath.Join / path.Join
// -- the two functions whose ARGUMENT LIST is one path, and so the one place a
// "console/" spelling can hide from a per-literal scan. strings.Join is not one
// of them: its arguments are elements, not path segments, and treating them as
// a path is how a detector starts reporting nonsense. The check is on the name
// as written, so a renamed import (p "path"; p.Join(...)) is not seen -- a limit
// on the safe side, since the literal floor and the per-literal read still
// apply, and a helper that imported path under another name would be a
// deliberate obfuscation rather than an accident.
func consoleBoundaryJoinCall(call *ast.CallExpr) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Join" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && (pkg.Name == "path" || pkg.Name == "filepath")
}

// consoleBoundaryJoinMentionsConsole reports whether a Join call builds a path
// through the console directory. Each literal argument is read as a path
// segment: "console" alone (Join(root, "console") is the directory) or a
// path-shaped literal (Join("..", "..", "console", "docs", "x")) is a mention.
// An argument that is a variable or another call is not followed -- this is a
// detector for spellings, not an evaluator, and a path built entirely from
// variables is the case the classifier cannot see.
func consoleBoundaryJoinMentionsConsole(args []ast.Expr) bool {
	if len(args) < 2 {
		return false
	}
	for _, a := range args {
		lit, ok := a.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			continue
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil {
			continue
		}
		if s == consoleDirName || consoleBoundaryPathMentionsConsole(s) {
			return true
		}
	}
	return false
}

// consoleStringLitRE finds a quoted string in the raw text of a file the parser
// refuses, and consoleStringRunRE finds a run of two or more of them separated
// by commas -- the text-level shape of a Join call's argument list, which is
// the one spelling the literal floor cannot see.
var (
	consoleStringLitRE = regexp.MustCompile(`"[^"\n]*"`)
	consoleStringRunRE = regexp.MustCompile(`"[^"\n]*"(?:\s*,\s*"[^"\n]*")+`)
)

// consoleRelativeImportRE finds a quoted relative import path, in the raw text
// of a file the parser refuses. Such a file gives the import check no AST to
// read, and "../../console" carries no "console/" substring for the mention
// scan either, so this is the one shape that would otherwise slip past both.
var consoleRelativeImportRE = regexp.MustCompile(`"(\.{1,2}/[^"]*)"`)

// consoleBoundaryEmbedPatterns returns the patterns of every go:embed directive
// in a file, read off the parsed comments so only a real directive counts; a
// file the parser refuses is scanned line by line instead, so a directive in a
// fixture the build ignores is still seen.
func consoleBoundaryEmbedPatterns(file, src string) []string {
	var out []string
	if f, err := parser.ParseFile(token.NewFileSet(), file, src,
		parser.ParseComments|parser.SkipObjectResolution); err == nil {
		for _, group := range f.Comments {
			for _, c := range group.List {
				if m := consoleEmbedDirectiveRE.FindStringSubmatch(c.Text); m != nil {
					out = append(out, strings.Fields(m[1])...)
				}
			}
		}
		return out
	}
	for _, line := range strings.Split(src, "\n") {
		if m := consoleEmbedDirectiveRE.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
			out = append(out, strings.Fields(m[1])...)
		}
	}
	return out
}

// consoleBoundaryEmbedPatternReachesConsole reports whether a go:embed pattern
// names a file under the module root's console directory. A pattern is a
// slash-separated path relative to the PACKAGE DIRECTORY, so the resolution is
// what decides, exactly as it does for a relative import: "console/docs/x.md"
// reaches the root console/ from the root package and from nowhere else,
// "../../console/docs/x.md" reaches it from internal/cli, and another package's
// "testdata/console/x.md" does not -- a nested "/console/" is a different
// directory and is not this boundary. The all: prefix is Go's "walk this
// directory too" marker rather than part of the path.
func consoleBoundaryEmbedPatternReachesConsole(fileRel, pattern string) bool {
	return consoleBoundaryResolvedIntoConsole(fileRel, strings.TrimPrefix(pattern, "all:"))
}

// consoleRequireLines returns every require line of a go.mod -- from both the
// parenthesised blocks and the single-line form -- whitespace-trimmed and
// sorted, so the comparison below is about what go.mod requires and not about
// the order go mod happens to write it in.
func consoleRequireLines(gomod string) []string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(gomod, "\n") {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "require ("):
			inBlock = true
		case inBlock && trimmed == ")":
			inBlock = false
		case inBlock:
			if trimmed != "" {
				out = append(out, trimmed)
			}
		case strings.HasPrefix(trimmed, "require "):
			out = append(out, strings.TrimSpace(strings.TrimPrefix(trimmed, "require ")))
		}
	}
	slices.Sort(out)
	return out
}

// TestConsoleIsOutsideTheGoModule is (a1) and (a3) of Task 0.3: no Go file in
// the module builds against a path under console/, the allow-list of files
// permitted to mention one is exactly what it says it is, and console/ holds no
// Go code and no Go module of its own.
func TestConsoleIsOutsideTheGoModule(t *testing.T) {
	root := consoleBoundaryRoot(t)
	files := consoleBoundaryGoFiles(t, root)
	consolePkg := consoleBoundaryModulePath(t, root) + "/" + consoleDirName

	t.Run("no_go_file_imports_a_console_path", func(t *testing.T) {
		for _, rel := range files {
			src := readDoc(t, rel)
			imports, parsed := consoleBoundaryImports(t, rel, src)
			if !parsed {
				// A file the parser refuses is not compiled either, so it
				// cannot build against console/; it can still say so, and
				// the text is what catches it -- both spellings, since a
				// relative path reaching the root console/ has no
				// "console/" substring for the mention scan either.
				if strings.Contains(src, consolePkg) {
					t.Errorf("%s names the import path %s and does not parse: the Go module and console/ never touch (design section 8.1 item 4)", rel, consolePkg)
				}
				for _, m := range consoleRelativeImportRE.FindAllStringSubmatch(src, -1) {
					if consoleBoundaryImportReachesConsole(rel, m[1], consolePkg) {
						t.Errorf("%s imports %q and does not parse: a relative import of %s/ is the same boundary (plan Task 0.3 a1)", rel, m[1], consoleDirName)
					}
				}
				continue
			}
			for _, imp := range imports {
				if consoleBoundaryImportReachesConsole(rel, imp, consolePkg) {
					t.Errorf("%s imports %q: no Go file in the module builds against a path under %s/ (design section 8.1 item 4, plan Task 0.3 a1)", rel, imp, consoleDirName)
				}
			}
		}
	})

	t.Run("console_holds_no_go_code_and_no_go_mod", func(t *testing.T) {
		dir := filepath.Join(root, consoleDirName)
		if _, err := os.Stat(dir); err != nil {
			t.Fatalf("no %s/ at %s: the console lives there (design D3) and Task 0.3 creates it: %v", consoleDirName, root, err)
		}
		// Every file the repository holds below console/ is read. node_modules
		// is stepped over here too, and for the same reason the walk steps over
		// it: it is a package manager's install tree, gitignored in this
		// repository and never part of it, so a .go file a dependency ships is
		// not console/ holding Go code. What is checked is what console/ holds.
		var offenders []string
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if d.IsDir() {
				if d.Name() == consoleNodeModulesDirName {
					return fs.SkipDir
				}
				return nil
			}
			switch name := d.Name(); {
			case strings.HasSuffix(name, ".go"), name == "go.mod", name == "go.sum":
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return err
				}
				offenders = append(offenders, filepath.ToSlash(rel))
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(offenders) > 0 {
			t.Errorf("%s/ is not a Go package and holds no module of its own: it may hold no .go file, no go.mod and no go.sum, and it holds %v. Any of them is either a mistake or a second module, and both break the claim that go build ./... and go vet ./... take no notice of console/ (design section 8.1 item 4, plan Task 0.3)", consoleDirName, offenders)
		}
	})

	t.Run("the_allow_list_is_exactly_what_it_says_it_is", func(t *testing.T) {
		// The count is pinned on purpose: a new entry is a deliberate widening
		// of the boundary, argued for in the commit that adds it (plan Task 0.3
		// a3) and in a comment on the entry itself. The second is ee-reorg
		// E2.1b's (the coordinator's moved half), the third E2.2b1's (the
		// report's), each in the package its command and shapes moved to, and
		// the fourth and the fifth the settings-edit plan's C4, which reads the
		// console's settings fixture from both sides -- the schema that
		// documents it and the write this package answers it with; the sixth is security-classification SC1's (the floor row that names the
		// console's main process); the seventh is security-classification SC3's
		// (the security paths read's own §6.23 check, which reads the contract
		// document); the eighth is the short-run-ids plan's SR10 (the live tab's
		// parity with watch, which reads the console's own fixtures -- the frame
		// recorded from watch and the copy of SR1's case table); this number is
		// what makes a ninth one impossible to add quietly.
		if len(consoleBoundaryAllowList) != 8 {
			t.Errorf("consoleBoundaryAllowList carries %d entries, %v: it holds the console contract's own docs tests, the moved halves of the coordinator's and the report's commands, the two halves of the settings fixture's check, the sensitivity floor's row naming the console's main process, the security paths read's §6.23 check and the live tab's watch-parity check, and a further entry is a widening of the boundary that must be argued for in the commit that adds it (plan Task 0.3 a3)", len(consoleBoundaryAllowList), consoleBoundaryAllowList)
		}
	})

	t.Run("only_the_allow_list_may_mention_a_console_path", func(t *testing.T) {
		var mentioning []string
		for _, rel := range files {
			if consoleBoundaryMention(rel, readDoc(t, rel)) {
				mentioning = append(mentioning, rel)
			}
		}
		for _, rel := range mentioning {
			if rel == consoleBoundarySelf || slices.Contains(consoleBoundaryAllowList, rel) {
				continue
			}
			t.Errorf("%s mentions a %s/ path and is not on consoleBoundaryAllowList %v: the exception is a list in a test, not a habit, so a new reference is a deliberate edit with the case for it written down (plan Task 0.3 a3)", rel, consoleDirName, consoleBoundaryAllowList)
		}
		// The other direction, per entry: an entry exists because its file
		// reads a console/ document, so an entry whose file no longer mentions
		// one is stale and should be removed deliberately. It is checked per
		// entry rather than as "does anything mention a console/ path", because
		// this scanner mentions one by necessity and a module-wide count could
		// therefore never fall to zero.
		for _, rel := range consoleBoundaryAllowList {
			if !slices.Contains(mentioning, rel) && !eeCitationWithoutEE(t, rel) {
				t.Errorf("%s is on consoleBoundaryAllowList but mentions no %s/ path any more: the exception has gone stale and should be removed deliberately, with the commit that stops the file reading the contract (plan Task 0.3 a3)", rel, consoleDirName)
			}
		}
	})

	t.Run("an_allow_listed_file_imports_no_console_path_and_embeds_nothing_from_it", func(t *testing.T) {
		for _, rel := range consoleBoundaryAllowList {
			if eeCitationWithoutEE(t, rel) {
				continue
			}
			if !slices.Contains(files, rel) {
				t.Errorf("consoleBoundaryAllowList names %q, which is not a .go file of this module: the walk did not see it", rel)
				continue
			}
			src := readDoc(t, rel)
			imports, _ := consoleBoundaryImports(t, rel, src)
			for _, imp := range imports {
				if consoleBoundaryImportReachesConsole(rel, imp, consolePkg) {
					t.Errorf("%s is allow-listed to mention a %s/ path and not to import one: it imports %q (plan Task 0.3 a3)", rel, consoleDirName, imp)
				}
			}
			for _, pattern := range consoleBoundaryEmbedPatterns(rel, src) {
				if consoleBoundaryEmbedPatternReachesConsole(rel, pattern) {
					t.Errorf("%s is allow-listed to mention a %s/ path and not to embed one: it embeds %q, which puts a console/ file inside the test binary (plan Task 0.3 a3)", rel, consoleDirName, pattern)
				}
			}
		}
	})

	t.Run("the_readme_states_the_module_rule", func(t *testing.T) {
		readme := readDoc(t, consoleDirName+"/README.md")
		for _, want := range []string{
			"importable by, or imports, the Go module",
			consoleBoundarySelf,
		} {
			if !strings.Contains(readme, want) {
				t.Errorf("%s/README.md does not state %q: the directory's rule is written where a person who opens the directory reads it (plan Task 0.3)", consoleDirName, want)
			}
		}
	})
}

// TestGoModHasNoConsoleDependency is (b) of Task 0.3: go.mod's require block is
// unchanged from the baseline recorded above, so the console cannot smuggle a
// Go dependency in, and go.sum names no module under console/.
func TestGoModHasNoConsoleDependency(t *testing.T) {
	root := consoleBoundaryRoot(t)
	consolePkg := consoleBoundaryModulePath(t, root) + "/" + consoleDirName
	require := consoleRequireLines(readDoc(t, "go.mod"))
	want := slices.Clone(consoleGoModRequireBaseline)
	slices.Sort(want)

	if !slices.Equal(require, want) {
		for _, line := range require {
			if !slices.Contains(want, line) {
				t.Errorf("go.mod requires %q, which the baseline recorded in this file does not: a dependency arrived without a deliberate edit to consoleGoModRequireBaseline. If it is intended, add it there in the same commit and say why; if it names a path under %s/, it is the boundary itself (plan Task 0.3 b)", line, consoleDirName)
			}
		}
		for _, line := range want {
			if !slices.Contains(require, line) {
				t.Errorf("go.mod no longer requires %q, which consoleGoModRequireBaseline records: a removal is a deliberate edit to the baseline too (plan Task 0.3 b)", line)
			}
		}
	}

	t.Run("no_require_is_a_path_under_console", func(t *testing.T) {
		for _, line := range require {
			mod := strings.Fields(line)[0]
			if mod == consolePkg || strings.HasPrefix(mod, consolePkg+"/") {
				t.Errorf("go.mod requires the module %q: a Go module under %s/ is the boundary itself, and nothing under %s/ is importable by the Go module (design section 8.1 item 4, plan Task 0.3 a3)", mod, consoleDirName, consoleDirName)
			}
		}
	})

	t.Run("go_sum_names_no_console_module", func(t *testing.T) {
		gosum := readDoc(t, "go.sum")
		lines := strings.Split(gosum, "\n")
		for i, line := range lines {
			if strings.TrimSpace(line) == "" {
				continue
			}
			// A go.sum line is "<module> <version> <hash>" (or ".../go.mod").
			mod, _, _ := strings.Cut(line, " ")
			if mod == consolePkg || strings.HasPrefix(mod, consolePkg+"/") {
				t.Errorf("go.sum:%d names the module %q: go.sum gains nothing from the console, and a module under %s/ is the boundary itself (plan Task 0.3 a2)", i+1, mod, consoleDirName)
			}
		}
		if len(lines) < 10 {
			t.Errorf("go.sum carries %d lines: the scan is looking at the wrong file", len(lines))
		}
	})
}

// TestNoGoFileEmbedsFromConsole is (a2) of Task 0.3: no file, test or
// otherwise, uses go:embed over a console/ path. Embedding one would put a
// console/ file inside a Go binary, which is a reference of exactly the kind
// the boundary forbids -- and unlike an import it needs no module and no
// package to succeed.
func TestNoGoFileEmbedsFromConsole(t *testing.T) {
	root := consoleBoundaryRoot(t)
	// The proof that this check can see anything is the extractor's own, not a
	// count of what the module happens to hold today. A module with no go:embed
	// directive at all is a legitimate state -- the last one can be deleted on
	// purpose -- and a check that failed on it would be asking the author to
	// break the test to make it pass. So the extractor is shown a directive it
	// must find, and the scan below is free to find none.
	const probe = "package probe\n\nimport _ \"embed\"\n\n//go:embed testdata/zzz/known.md\nvar zzz string\n"
	if got := consoleBoundaryEmbedPatterns("probe.go", probe); !slices.Equal(got, []string{"testdata/zzz/known.md"}) {
		t.Fatalf("the go:embed extractor read %q out of a known source, so a scan finding nothing proves nothing: fix the directive regexp before trusting this test", got)
	}
	for _, rel := range consoleBoundaryGoFiles(t, root) {
		for _, pattern := range consoleBoundaryEmbedPatterns(rel, readDoc(t, rel)) {
			if consoleBoundaryEmbedPatternReachesConsole(rel, pattern) {
				t.Errorf("%s embeds %q with a go:embed directive: no file, test or otherwise, embeds from %s/ (design section 8.1 item 4, plan Task 0.3 a2)", rel, pattern, consoleDirName)
			}
		}
	}
}

// TestConsoleBoundaryWalkStepsOverNodeModules holds the walk's skips.
//
// First: node_modules is stepped over by name, at any depth and however it is
// spelled -- the directory `npm ci` writes, and the symlink a worktree makes of
// the main checkout's install. It is a package manager's tree, gitignored in
// every npm project of this repository, so nothing under it is part of the
// module; and walking it made this scan read whatever a dependency happened to
// ship, which is what the walk test beside this one pins the other half of.
//
// Second: a name beginning with "." or "_" is stepped out of, because a nested
// checkout under .worktrees/ or .claude/worktrees/ is a whole second copy of
// this module and must not fail this one's boundary for reasons that have
// nothing to do with this repository's own files. Third: a directory go.mod's
// `ignore` directive names is stepped out of, because the module says so.
//
// A visible copy of the very same file still counts, which is what keeps the
// skips from turning into a hole: the file below says
// "console/docs/json-contract.md" and only its directory decides whether that
// is this module's business.
//
// The tree is built under t.TempDir() and passed to consoleBoundaryWalk
// directly, so the module's own walk is the only thing exercised and the
// repository is never written to.
func TestConsoleBoundaryWalkStepsOverNodeModules(t *testing.T) {
	root := t.TempDir()
	const body = "package probe\n\nvar zzzConsoleDoc = \"console/docs/json-contract.md\"\n"
	if !consoleBoundaryMention("probe.go", body) {
		t.Fatalf("the planted body is not recognised as a %s/ mention, so this test would prove nothing about the walk", consoleDirName)
	}
	plant := func(rel string) {
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	const visible = "internal/visible/probe.go"
	const modules = "internal/cli/node_modules/dep/probe.go"
	const ignoredByModule = "internal/module-ignored/probe.go"
	plant(visible)
	plant(modules)
	plant(ignoredByModule)
	ignored := []string{
		".worktrees/wt/internal/cli/probe.go",
		".claude/worktrees/wt/internal/cli/probe.go",
		"_scratch/internal/cli/probe.go",
	}
	for _, rel := range ignored {
		plant(rel)
	}

	// The install tree a worktree links instead of installing: the same name,
	// a symlink rather than a directory. It is built outside the tree the walk
	// is given, so a walk that followed it would be reading a path that is not
	// under root at all -- which is the point.
	elsewhere := t.TempDir()
	if err := os.MkdirAll(filepath.Join(elsewhere, consoleNodeModulesDirName, "dep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(elsewhere, consoleNodeModulesDirName, "dep", "probe.go"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, consoleDirName), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(elsewhere, consoleNodeModulesDirName), filepath.Join(root, consoleDirName, consoleNodeModulesDirName)); err != nil {
		t.Fatal(err)
	}

	files, err := consoleBoundaryWalk(root, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(files, visible) {
		t.Errorf("the walk did not read %s, a visible .go file mentioning a %s/ path: the skip is too wide and the boundary would have a hole in it (%v)", visible, consoleDirName, files)
	}
	if !slices.Contains(files, ignoredByModule) {
		t.Errorf("the walk did not read %s although it was told to ignore nothing: only a name it is told about or a directory go.mod declares is stepped over (%v)", ignoredByModule, files)
	}
	for _, rel := range files {
		if strings.Contains(rel, consoleNodeModulesDirName+"/") {
			t.Errorf("the walk read %s: %s is stepped over by name at any depth, directory or symlink to one, so nothing under an install tree is part of this scan (%v)", rel, consoleNodeModulesDirName, files)
		}
	}
	for _, rel := range ignored {
		if slices.Contains(files, rel) {
			t.Errorf("the walk read %s: a name beginning with \".\" or \"_\" is ignored by the go tool everywhere, and a nested checkout of this module must not fail this boundary's checks (plan Task 0.3 a3)", rel)
		}
	}

	// The module's own `ignore` directive still steps a directory out, and it
	// is the module that says so rather than a name the walk knows.
	files, err = consoleBoundaryWalk(root, []string{"internal/module-ignored"})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(files, ignoredByModule) {
		t.Errorf("the walk read %s although it was told go.mod ignores that directory (%v)", ignoredByModule, files)
	}
	if !slices.Contains(files, visible) {
		t.Errorf("an `ignore` directive took the walk past %s as well: ignoring one directory must not stop the scan (%v)", visible, files)
	}

	// A walk that cannot read what it was pointed at returns the error: a
	// silent empty result is how a scan passes by looking at nothing.
	if _, err := consoleBoundaryWalk(filepath.Join(root, "no-such-directory"), nil); err == nil {
		t.Error("consoleBoundaryWalk on a path that does not exist returned no error: a read failure must fail loudly, not shorten the scan")
	}
}

// TestConsoleBoundaryWalkRefusesWhatIsNotARegularFile holds the other half of
// the walk's rule, and it is the half that keeps the scan from hanging: a .go
// entry that is not a regular file is a refusal, not a silent skip and not a
// read.
//
// The read is what the test would otherwise do: os.ReadFile on a FIFO blocks
// until a writer opens it, and none ever does, so a console/node_modules that
// held a FIFO named *.go hung this scan instead of failing it -- past the
// package's timeout, with nothing but a goroutine dump to say why. The go tool
// builds a symlinked .go file like any other, so a link cannot be stepped over
// either: that would quietly shorten the scan and leave the boundary a way
// around. Both are refused by name, and this test is hermetic -- a temp tree
// and no repository write.
func TestConsoleBoundaryWalkRefusesWhatIsNotARegularFile(t *testing.T) {
	root := t.TempDir()
	const body = "package probe\n\nvar zzzConsoleDoc = \"console/docs/json-contract.md\"\n"
	regular := filepath.Join(root, "internal", "regular", "probe.go")
	if err := os.MkdirAll(filepath.Dir(regular), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(regular, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if files, err := consoleBoundaryWalk(root, nil); err != nil || !slices.Contains(files, "internal/regular/probe.go") {
		t.Fatalf("the walk read %v, %v over a tree holding one regular .go file: the refusal below would prove nothing", files, err)
	}

	// A link to a file outside the tree: the go tool would build the target's
	// bytes as this module's, so the scan must not step over it.
	target := filepath.Join(t.TempDir(), "target.go")
	if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "internal", "linked", "probe.go")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	_, err := consoleBoundaryWalk(root, nil)
	if err == nil {
		t.Error("the walk read a symlinked .go file: the go tool builds one like any other, so stepping over it would leave the boundary a way around")
	} else if !strings.Contains(err.Error(), "internal/linked/probe.go") {
		t.Errorf("the walk refused a symlinked .go file without naming it: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}

	// A FIFO named *.go: opening it is a read that never returns, so the walk
	// refuses it -- and this call returning at all is the assertion that it did
	// not block.
	fifo := filepath.Join(root, "internal", "fifo", "probe.go")
	if err := os.MkdirAll(filepath.Dir(fifo), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = consoleBoundaryWalk(root, nil)
	if err == nil {
		t.Error("the walk read a FIFO named *.go: opening one is a read that may never return, so it must be refused rather than opened")
	} else if !strings.Contains(err.Error(), "internal/fifo/probe.go") {
		t.Errorf("the walk refused a FIFO named *.go without naming it: %v", err)
	}
}

// TestConsoleBoundaryMentionDetectsConsoleSpellings holds the (a3) mention
// detector: the plan's literal rule is the floor, and above it a "console" path
// segment next to "docs" -- or written as a directory -- is a mention even when
// no single literal holds "console/", which is the filepath.Join spelling. The
// false cases are what keeps the floor from being lowered into a word match:
// "consolekit" and "console.md" are other names, and a Join list of unrelated
// segments is not a path through the console.
func TestConsoleBoundaryMentionDetectsConsoleSpellings(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want bool
	}{
		{"the plan's literal rule (the floor)", `package p

var zzz = "../../console/docs/json-contract.md"`, true},
		{"a console directory reference", `package p

var zzz = "../../console/"`, true},
		{"the same reference with no trailing separator", `package p

var zzz = "../../console"`, true},
		{"a Join into the directory, no docs segment anywhere", `package p

import "path/filepath"

func zzz() ([]byte, error) { return os.ReadFile(filepath.Join("..", "..", "console", "README.md")) }`, true},
		{"filepath.Join spelled in pieces", `package p

import "path/filepath"

var zzz = filepath.Join("..", "..", "console", "docs", "json-contract.md")`, true},
		{"path.Join spelled in pieces", `package p

import "path"

var zzz = path.Join("..", "console", "docs")`, true},
		{"a Join through the directory itself", `package p

import "path/filepath"

func zzz(root string) string { return filepath.Join(root, "console") }`, true},
		{"a longer word that merely starts with console", `package p

var zzz = "github.com/x/consolekit/y"`, false},
		{"console as part of another file name", `package p

var zzz = "docs/console.md"`, false},
		{"another module's console directory", `package p

var zzz = "github.com/x/console"`, false},
		{"a Join list with no console segment", `package p

import "path/filepath"

var zzz = filepath.Join("..", "..", "internal", "docs")`, false},
		{"a string.Join is not a path", `package p

import "strings"

var zzz = strings.Join([]string{"console", "docs"}, "/")`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := consoleBoundaryMention("probe.go", tc.src); got != tc.want {
				t.Errorf("consoleBoundaryMention(%q) = %v, want %v", tc.src, got, tc.want)
			}
		})
	}

	// A file the parser refuses is read as quoted strings, so a broken fixture
	// cannot carry a spelling past the scan -- in pieces, or as one literal.
	for _, tc := range []struct {
		name, src string
	}{
		{"in pieces", "package p\n\nvar zzz = filepath.Join(\"..\", \"..\", \"console\", \"docs\"\n"},
		{"as a bare relative path", "package p\n\nvar zzz = \"../../console\"\n"},
	} {
		t.Run("a file that does not parse, "+tc.name, func(t *testing.T) {
			if !consoleBoundaryMention("broken.go", tc.src) {
				t.Errorf("a file that does not parse, and holds the %s path %s, was not seen as a mention", consoleDirName, tc.name)
			}
		})
	}
}
