package diagnoseagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// The read-only agent runner: the one child a diagnosis starts, and the whole
// of what it is allowed to be (D1602, F5). A command log holds text nobody
// here wrote — Terraform and gcloud error bodies, GitHub and API responses,
// repository and file names — and this child reads that text with the person's
// own credential in its environment. So the child is built to be unable to act
// on anything the log says: it has three read tools and no fourth, no setting
// source of the machine's own, no MCP server, a working directory and one
// folder beside it as the working directories its file tools are confined to,
// and a cap that ends it.
//
// Its reads are confined by two layers in the same argv, and they stack
// (F16, U2). --restricted is the client's own confinement, and the pinned
// client's --help states it in as many words: the file tools are confined to
// the working directories, --add-dir included, the built-in tools that run
// commands or code and WebFetch go away unless --tools names them, and
// bypassPermissions is refused — while managed settings and --settings still
// apply. The deny payload below is Fugaro's own half: the places a diagnosis
// never has a reason to read, named by the paths they resolve to, and closed by
// rule wherever the flag's confinement would let the read through — a store
// inside a working directory, or one in any directory a managed settings file
// adds, since managed settings still apply beside the flag and the set of
// working directories is not this argv's alone to fix. The flag is what closes
// a path no list can name; the payload is what closes a store by name. A read
// is refused when either layer refuses it, and neither layer is the other.
//
// What replaces the run's local internal/gateway, which F16 asks this task to
// weigh: the gateway is the runner's answer to "the child must not hold the
// credential", and it is not available here. It is built from a job's price
// table, its budget lease, its routes and its upstream credential, and a
// diagnosis has none of those — it runs *after* a failure, often when the
// cloud is what is broken, which is the whole reason it is local (D1602, F16).
// What is here instead is narrower and worth stating plainly: one credential
// lives in the Handle and reaches one child's environment (T-DG5), its value
// is registered with the redactor before that child starts, the child cannot
// print anything without passing through that redactor, and D1613's cap is
// enforced twice — by the client's own --max-turns and --max-budget-usd, and by
// a check of what the run reports it cost. A local diagnosis on the person's
// own login is metered by their own provider, not by a Fugaro ledger, and a
// loop on that key is what the two caps exist to stop (F14).

// toolAllowList is the whole of what the child may do, as the client's --tools
// value (D1602). It is a restriction and not a pre-approval: --allowedTools
// would name what may run without asking while leaving every other tool
// available, and the point here is that Bash, Write, Edit, WebFetch and the
// rest are not there to be asked about at all. Nothing reads this list to
// check an answer, and nothing should: what makes it true is that the client
// is started with it.
const toolAllowList = "Read,Grep,Glob"

// childFileTools are the tool names the read rules of the settings payload are
// written for. Deny rules are matched by tool name, and the three tools this
// child has read files, so all three are named rather than the one whose name
// the rule syntax borrows.
var childFileTools = []string{"Read", "Grep", "Glob"}

// syncBuffer is the child's standard output, and the read that follows it is
// why it is a type of its own: the answer is parsed out of what the child
// wrote once procgroup.Run has returned, and Run can return while a copy
// goroutine is still writing here — procgroup abandons that goroutine when a
// child escaped the process group and held the pipe past its drain timeout.
// internal/mailbox/keychain's boundedBuffer and internal/watch's are this type
// for the same reason; reading a plain bytes.Buffer here would be a race on
// the diagnosis itself.
type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

// stream is the child's output as a slice of its own: a write the abandoned
// copy goroutine makes after this one cannot reach it.
func (b *syncBuffer) stream() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.buf.Bytes())
}

// syncWriter serializes the writes to the child's standard error with the
// flush that follows them: the same abandoned copy goroutine that can still be
// writing there can still be inside the redactor, whose pending state the
// flush reads.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// do runs f with the lock held, for the flush that has to come after the last
// write rather than beside it.
func (s *syncWriter) do(f func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f()
}

// childReadDeny are the places a diagnosis never has a reason to read.
//
// They are one of the confinement's two layers, and not a substitute for the
// other: the argv also asks for --restricted, which confines the file tools to
// the working directories (--add-dir included) and so closes a path no rule can
// name. This list is the layer Fugaro states itself, and it names the stores a
// diagnosis never reads by the paths they resolve to — where a store sits, and
// not only where this file expects it (childStoresByVar). What it adds over the
// flag is what the flag cannot know: a store that sits inside a working
// directory, and a store whose path the environment moved and the log
// therefore names (childStoresByVar). The flag's own help is why both are in
// the argv rather than the flag alone — managed settings and --settings still
// apply beside it, so the working directories are not this argv's alone to fix
// — and the test pins this list whole rather than sampling it, because a path
// silently dropped from it is a store silently opened wherever the confinement
// does not reach.
//
// Every rule is home-relative, which is what lets one list cover both
// platforms: a store that sits somewhere else on Windows is named where it
// sits there. That is %APPDATA% — ~/AppData/Roaming from the person's home —
// for Fugaro's own configuration (localcfg reads it from APPDATA there), gh's
// hosts.yml, gcloud's configuration, rclone's, Terraform's plugin directory
// and GnuPG's keyring; and the netrc curl and Python read on Windows
// is `_netrc`, with no leading dot. Those are the default spellings of a
// variable that can be set to somewhere else, so the payload follows APPDATA
// where it is set as it follows the XDG and tool variables (childStoresByVar)
// rather than assuming the default. A name that matches nothing on the
// platform in hand (every directory under ~/AppData on a Linux or macOS
// machine) closes nothing and costs nothing. The client's own state file is a
// name *beside* its directory rather than inside it, so ~/.claude.json and the
// backup the client keeps of it are named as well: no glob over ~/.claude/**
// reaches a sibling.
//
// It is not a list of everything sensitive on a machine: that list cannot be
// written, and a rule denying the whole filesystem would deny the source tree
// with it. It is the set a log steering the agent would go for first: the SSH,
// cloud, Claude, GitHub and Fugaro configuration, the files a package manager
// or an infrastructure tool keeps a token or a cluster credential in, and
// //proc, whose environ entries hold every secret this process deliberately
// kept out of the child's environment.
//
// These are the stores where the machine keeps them by default, and most of
// them move: childStoresByVar names the variable that decides each of those
// paths, and Fugaro's own directory is named here as the default and again as
// the answer of the resolver the CLI itself uses (childConfigDirPaths), so the
// payload for one diagnosis is this list plus a rule for wherever each store
// actually is (childDenyRules). Without that, a machine with $XDG_CONFIG_HOME
// set keeps gh's hosts.yml under it and the log, which this process writes and
// which carries real paths, names a store no rule here reaches.
var childReadDeny = []string{
	"~/.ssh/**",
	"~/.aws/**",
	"~/.config/gcloud/**",
	"~/AppData/Roaming/gcloud/**",
	"~/.claude/**",
	"~/.claude.json",
	"~/.claude.json.backup",
	"~/.config/fugaro/**",
	"~/AppData/Roaming/fugaro/**",
	"~/.config/git/**",
	"~/.config/gh/**",
	"~/AppData/Roaming/GitHub CLI/**",
	"~/.config/rclone/**",
	"~/AppData/Roaming/rclone/**",
	"~/.docker/**",
	"~/.terraform.d/**",
	"~/AppData/Roaming/terraform.d/**",
	"~/.terraformrc",
	"~/terraform.rc",
	"~/.kube/**",
	"~/.gnupg/**",
	"~/AppData/Roaming/gnupg/**",
	"~/.git-credentials",
	"~/.gitconfig",
	"~/.netrc",
	"~/_netrc",
	"~/.npmrc",
	"~/.pgpass",
	"~/.pypirc",
	"~/AppData/Roaming/pip/**",
	"//proc/**",
}

// childSettings is the --settings payload, as a JSON document: the two things
// no flag expresses.
//
// disableAllHooks is there because a hook is a command the client runs with
// the child's environment, and this child's environment holds the credential
// (F7). No setting source is loaded, so nothing of the machine's declares one
// — and the payload says it anyway, because "nothing declares a hook" is an
// argument about the other flags and this is a statement about this one.
//
// The deny rules are childDenyRules, one rule per tool.
var childSettings = struct {
	DisableAllHooks bool `json:"disableAllHooks"`
	Permissions     struct {
		Deny []string `json:"deny"`
	} `json:"permissions"`
}{}

// childStoresByVar are the stores childReadDeny names whose path a variable
// decides rather than the home alone, as that variable, the directory or file
// under it ("" is the variable's own value) and whether it names a directory
// whose whole tree is denied. The variable is resolved against the environment
// this diagnosis is composed from, which is the child's own: what the payload
// has to name is where the store is on the machine the child is reading, and a
// store the log can name by its real path is a store the ~ rule above does not
// reach.
//
// Each name is the store's own variable, not Fugaro's: gh reads GH_CONFIG_DIR
// before the XDG directory, gcloud reads CLOUDSDK_CONFIG and no XDG variable
// at all (internal/cli/adcpath.go, F29), and Fugaro, rclone and git follow the
// XDG config home. APPDATA is the same story on Windows, where it is what the
// ~/AppData/Roaming rules above stand in for: they name the default, and a
// roaming profile that is redirected elsewhere moves the whole set with it. A
// variable that is unset, relative or not a path leaves the rule above as the
// answer, and one holding a path no rule can carry refuses the diagnosis
// rather than leave the store open (childDenyRules).
//
// A directory is denied as its whole tree, a path list store by store, and a
// single file by name, because /** does not match the file it is written
// after.
type childStore struct {
	env, sub string
	dir      bool
	list     bool
}

var childStoresByVar = []childStore{
	{"XDG_CONFIG_HOME", "fugaro", true, false},
	{"XDG_CONFIG_HOME", "git", true, false},
	{"XDG_CONFIG_HOME", "gh", true, false},
	{"XDG_CONFIG_HOME", "rclone", true, false},
	{"APPDATA", "fugaro", true, false},
	{"APPDATA", "GitHub CLI", true, false},
	{"APPDATA", "gcloud", true, false},
	{"APPDATA", "rclone", true, false},
	{"GH_CONFIG_DIR", "", true, false},
	{"CLOUDSDK_CONFIG", "", true, false},
	// GOOGLE_APPLICATION_CREDENTIALS names a service-account key file rather
	// than a directory holding one, and it is the *first* source of the CLI's
	// own path to the application default credentials
	// (internal/cli/adcpath.go's adcFilePath), so a key reached through it is
	// nowhere near the ~/.config/gcloud rule above: it can be any path at all,
	// and the value is what Terraform and gcloud print in the error the log
	// being diagnosed holds.
	{"GOOGLE_APPLICATION_CREDENTIALS", "", false, false},
	{"CLAUDE_CONFIG_DIR", "", true, false},
	{"DOCKER_CONFIG", "", true, false},
	{"GNUPGHOME", "", true, false},
	{"AWS_SHARED_CREDENTIALS_FILE", "", false, false},
	{"AWS_CONFIG_FILE", "", false, false},
	{"TF_CLI_CONFIG_FILE", "", false, false},
	{"NETRC", "", false, false},
	{"NPM_CONFIG_USERCONFIG", "", false, false},
	{"PGPASSFILE", "", false, false},
	// KUBECONFIG is a list of files, and the separator is the platform's,
	// which is what the program reading the variable uses.
	{"KUBECONFIG", "", false, true},
}

// childRulePath is the rule spelling of a path, as the client's permission
// syntax takes it (U2, F16), for the platform this binary was built for.
func childRulePath(path string) (string, bool) {
	return childRulePathOn(path, runtime.GOOS)
}

// childRulePathOn is that spelling for a path the platform goos wrote — the
// platform of the environment variable the path came out of. goos is a
// parameter for localcfg.UserDir's reason: the Windows spelling has to be
// answerable from a Linux checkout, and the conversion below is the one step a
// Linux run cannot make for itself.
//
// A rule path is a glob whose first characters say where it starts, and only a
// double slash means the filesystem root: the client's own parser turns "//x"
// into the absolute /x and a single leading slash into a path beside the
// settings file, and its own built-in rule for /proc is written Read(//proc/**).
// A home-relative path is the one exception and is spelled "~/..." (childReadDeny),
// which reaches the child's own home on either platform. A Windows path is
// spelled the way the client spells one in a rule — C:\Users\ada as
// //c/Users/ada — which is also how it spells the path it matches the rule
// against.
//
// The cleaning is path.Clean and not filepath.Clean, and that is load-bearing
// rather than a matter of taste: filepath.Clean ends in FromSlash on Windows,
// so it would put the backslashes back into a path that is already in the
// client's own spelling. The drive letter below would then go unmatched, the
// path would not read as absolute, and the reserved-character guard would
// refuse it for its backslashes — every absolute path on Windows, where
// APPDATA is always set, so a diagnosis could not run there at all. Nothing
// after the conversion is a platform's: the spelling the client parses is the
// slash spelling, and it is reached here without going through the platform's
// own path functions.
//
// ok is false for a path no rule can name: a UNC share, which the client's
// rule syntax has no form for, or one holding a character the glob syntax
// reserves or a control character, which would either not parse as a rule or
// match something other than itself. One bad rule risks the whole payload with
// it, so the caller writes no such rule — and because the default rules name
// where a store sits on a machine that did not move it, it refuses the whole
// diagnosis rather than run one with that store open (childDenyRules).
func childRulePathOn(value, goos string) (string, bool) {
	p := value
	if goos == "windows" {
		// What filepath.ToSlash does on Windows: the path is read in the
		// client's own spelling from here on, and taking it from the platform
		// this binary runs on would answer the Linux question for a Windows
		// path — a backslash kept, and a store on a drive refused.
		p = strings.ReplaceAll(p, `\`, "/")
	}
	if strings.HasPrefix(p, "//") {
		// Before the cleaning, which collapses a share's leading "//" into one
		// slash and would leave a path this machine reads as its own.
		return "", false
	}
	p = path.Clean(p)
	if len(p) >= 3 && p[1] == ':' && p[2] == '/' && (p[0] >= 'a' && p[0] <= 'z' || p[0] >= 'A' && p[0] <= 'Z') {
		p = "/" + strings.ToLower(p[:1]) + p[2:]
	}
	if !strings.HasPrefix(p, "/") {
		return "", false
	}
	if strings.ContainsAny(p, `()[]{}*?!#\`) || strings.IndexFunc(p, func(r rune) bool { return r < 0x20 }) >= 0 {
		return "", false
	}
	return "/" + p, true
}

// childStorePaths are the paths one row of childStoresByVar names on this
// machine's environment, an absolute path per store and nothing for a
// variable that is unset or names no path of its own.
func childStorePaths(parent []string, store childStore) []string {
	values := []string{envValue(parent, store.env)}
	if store.list {
		values = filepath.SplitList(values[0])
	}
	var paths []string
	for _, value := range values {
		if !filepath.IsAbs(value) {
			continue
		}
		if store.sub != "" {
			// Joined by hand rather than with filepath.Join, which cleans: it
			// would collapse a share's leading "//" into one slash, and the
			// path would then read as an absolute one on this machine — a rule
			// naming the wrong place rather than no rule at all, which is the
			// one answer the caller must not get (childRulePath refuses a
			// share by that "//", before anything can clean it).
			value = strings.TrimRight(filepath.ToSlash(value), "/") + "/" + store.sub
		}
		paths = append(paths, value)
	}
	return paths
}

// childConfigDirPaths is Fugaro's own store — this installation's project
// configs — where the resolver the CLI itself uses puts it: localcfg.UserDir
// decides the config home ($XDG_CONFIG_HOME, else %APPDATA% on Windows, else
// the home directory's .config) and localcfg.configDir joins "fugaro" onto
// that answer, which is the directory the CLI reads and writes. Taking the
// path from that resolver rather than spelling its variables here a second
// time is what keeps the payload naming the directory the CLI writes: a second
// spelling goes stale the day the resolver's rule changes, and a store the
// payload stops naming is a store the child reads.
//
// The rows in childStoresByVar stay beside this rule, because the two answer
// different questions — where one variable puts a store, against where
// Fugaro's own configuration resolves — and where the two answers meet the
// payload names the directory twice: a longer payload, not a wrong one. The
// rule is the absolute spelling of that answer, so the payload does not rest
// on the client expanding ~ the way this file assumes, and where the answer is
// the platform's own the ~ rules in childReadDeny name it a second time.
//
// The join is by hand for childStorePaths' reason: filepath.Join cleans, and a
// Windows config home on a share has to reach childRulePath as the resolver
// returned it, so that it is refused there rather than read as a path on this
// machine.
func childConfigDirPaths(parent []string) []string {
	getenv := func(name string) string { return envValue(parent, name) }
	d, err := localcfg.UserDir(getenv, runtime.GOOS, localcfg.DirConfig)
	if err != nil {
		return nil
	}
	return []string{strings.TrimRight(filepath.ToSlash(d), "/") + "/fugaro"}
}

// childDenyRules is the payload's deny list for one diagnosis: childReadDeny,
// the config directory the CLI's own resolver answers with, and a rule for
// every store a variable has moved. Order is fixed, so the payload is the same
// for the same environment and a test can pin it whole.
//
// A store a variable has moved to a path no rule can name is an error and not
// a rule left out. The default rules name where such a store sits on a machine
// that did not move it, so dropping the rule would run the diagnosis with the
// store readable — and a store no rule names is exactly what a read steered by
// the log, which holds real paths, goes for. Nothing here can widen the rule
// instead: the nearest ancestor a rule can name is the wrong place entirely
// (a Windows profile on a share has no nameable base at all) and denying a
// directory above it would deny the source tree with it. So the diagnosis is
// refused, naming the store, and the person decides what to do about it.
func childDenyRules(parent []string) ([]string, error) {
	rules := slices.Clone(childReadDeny)
	for _, path := range childConfigDirPaths(parent) {
		// A config home the rule cannot carry is not a store this payload
		// leaves open, which is the reason a moved store refuses here: the
		// resolver's answer came either from a variable, whose own rule
		// refuses below for the same path, or from the home directory alone,
		// where the ~ rules above name it for the client (a home directory
		// holding a parenthesis is a ~ path, not a rule path). Refusing
		// anyway would end a diagnosis on a machine where nothing is open.
		rule, ok := childRulePath(path)
		if !ok {
			continue
		}
		rules = append(rules, rule+"/**")
	}
	for _, store := range childStoresByVar {
		for _, path := range childStorePaths(parent, store) {
			rule, ok := childRulePath(path)
			if !ok {
				return nil, childNoRule(store.env, path)
			}
			if store.dir {
				rule += "/**"
			}
			rules = append(rules, rule)
		}
	}
	return rules, nil
}

// childNoRule is the refusal for a store at a path no rule can name: the
// diagnosis ends rather than run with that store readable.
//
// The path is printed with safetext, as every other foreign value in this
// neighbourhood is: a person reads this on a terminal, and the value came out
// of the environment — one of the shapes this function refuses is a path
// holding a control character, which is a name that would act on the terminal
// it is reported on rather than say which store is open. The variable's name
// is this file's own literal and is printed as it stands.
func childNoRule(source, path string) error {
	return fmt.Errorf("%s names %s, and no deny rule can name that path: a rule is a glob over the filesystem, and the client's syntax has no form for a UNC share or for a path holding a character it reserves. This diagnosis is refused rather than run with that store open, because the rules name only where such a store sits on a machine that did not move it, and the log this child reads carries real paths", source, safetext.OneLine(path))
}

// childSettingsJSON is childSettings rendered for one diagnosis, from the
// environment that diagnosis is composed from (childDenyRules). Order is the
// struct's and the rules' own, so the same environment gives the same command
// line, which is what lets a test pin it whole. The error is childDenyRules':
// a store this payload cannot name is a store the child would read.
func childSettingsJSON(parent []string) (string, error) {
	rules, err := childDenyRules(parent)
	if err != nil {
		return "", err
	}
	s := childSettings
	s.DisableAllHooks = true
	for _, path := range rules {
		for _, tool := range childFileTools {
			s.Permissions.Deny = append(s.Permissions.Deny, tool+"("+path+")")
		}
	}
	b, err := json.Marshal(s)
	if err != nil {
		// Marshalling a struct of strings and a bool cannot fail: an error
		// here is a bug in this package and not something a person can reach.
		panic("diagnoseagent: the child's settings payload: " + err.Error())
	}
	return string(b), nil
}

// childEnvAllowList is what the child inherits from the person's environment:
// the variables a program needs to start and to reach a provider through a
// company proxy, and nothing that carries a value of its own. Everything else
// is dropped, so a second credential the machine holds — a cloud login, a
// GitHub token, a second model key — is unreachable from the diagnosis even
// though the process running it holds all of them.
//
// NODE_OPTIONS is deliberately absent although the runner's own agent allow-list
// has it: it names code the client would load at startup, which is a way to run
// something in a process holding the credential, and a diagnosis has no reason
// to need it. The proxy and CA variables are here because a machine behind one
// cannot reach a provider without them; a proxy URL may carry the person's own
// proxy login, which is theirs and is what the child must present.
//
// CLAUDE_CONFIG_DIR is the client's own store, and it is here because a child
// running on the machine's own login (LocalHandle) has to read that login where
// this machine keeps it: the store's directory is what the variable decides,
// and a child without it looks in the default under the home directory and
// finds no login at all — a diagnosis asked for precisely because the person is
// logged in here, ending offline instead. It names a directory and carries no
// value of its own, and the deny payload already names whatever store it points
// at (childStoresByVar), so the model's own reads are no wider for it.
//
// USER and LOGNAME are here because the client reads its macOS login from the
// Keychain under an account name taken from that variable (the owner's report
// of 2026-12-03): without them a logged-in machine looks logged out. They name
// the account and carry no secret.
var childEnvAllowList = []string{
	"PATH", "HOME", "TMPDIR", "LANG", "LC_ALL", "TERM", "TZ", "CLAUDE_CONFIG_DIR",
	"USER", "LOGNAME",
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy",
	"NODE_EXTRA_CA_CERTS", "SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO",
}

// Cap bounds one diagnosis (D1613, F14): a local run on the person's own
// credential is metered by their provider and by no Fugaro ledger, so the two
// limits here are the whole of what stops a run that does not settle.
type Cap struct {
	// Turns is the client's --max-turns.
	Turns int
	// USD is the client's --max-budget-usd.
	USD float64
}

// DefaultCap is D1613's default bound: one dollar, and a turn count a
// diagnosis of one failed command fits inside several times over.
var DefaultCap = Cap{Turns: 30, USD: 1}

// withDefaults fills a field a caller left at zero. A cap is not optional, so
// "unset" means DefaultCap's value rather than no bound: a request that ran
// unbounded would be the one D1613 exists to refuse.
func (c Cap) withDefaults() Cap {
	if c.Turns <= 0 {
		c.Turns = DefaultCap.Turns
	}
	if c.USD <= 0 {
		c.USD = DefaultCap.USD
	}
	return c
}

// Request is one diagnosis run: what the child is given, and what bounds it.
type Request struct {
	// Handle is the credential the child is handed, and the only one it has
	// (F7, T-DG5). A zero Handle is refused: it is a caller that resolved no
	// credential, and a child started without one would reach its provider on
	// whatever else the machine holds. LocalHandle is the one handle that hands
	// the child no value: it runs on the login the machine's claude already
	// holds, which the child reads from the home directory it inherits.
	Handle Handle
	// Prompt is the whole prompt, from Prompt(e). It goes to the child on
	// stdin, and everything in it that is Fugaro's own text is Fugaro's: the
	// evidence's content is read by the agent from EvidenceDir rather than
	// copied in.
	Prompt string
	// Nonce is that prompt's fence nonce. The answer is read out of the block
	// this nonce fences and no other, so a fence a log guessed at cannot close
	// the answer early and name an outcome of its own (BlockOpen).
	Nonce string
	// Model is the model the child runs on, from D1607's key, read by the
	// command; "" leaves the client's own default.
	Model string
	// Cap bounds the run (D1613). A zero field takes DefaultCap's value.
	Cap Cap
	// SourceDir is the read-only source tree at the installed version: the
	// child's working directory, and the first of the two folders it may read.
	// An absolute path, because it is also what the other one is resolved
	// against (validate).
	SourceDir string
	// EvidenceDir holds the redacted log, the doctor output, the version and
	// the effective configuration: the second folder, named with --add-dir, and
	// so resolved by the client against the working directory above rather than
	// against this process's. Absolute for that reason (validate).
	EvidenceDir string
	// Bin is the claude binary; "" is `claude` on PATH.
	Bin string
	// ParentEnv is the environment the child's own is composed from, in
	// os.Environ's form. nil is this process's own.
	ParentEnv []string
	// Transcript receives the client's raw stream, with the credential
	// redacted out of it. nil discards it.
	Transcript io.Writer
	// Stderr receives the client's own stderr, redacted the same way, so a
	// person watching the command sees it work. nil discards it.
	Stderr io.Writer
}

// Diagnosis is what one read-only run answered: the outcome the command reads
// back, the signature a saved finding is matched by, and the answer itself.
//
// Every string here has already passed the exact and the pattern pass with the
// child's credential in the list, and has had the terminal control characters
// a log can hold stripped out of it (F20): it is model output about untrusted
// text, and it is printed to a terminal.
type Diagnosis struct {
	// Outcome is one of Outcomes.
	Outcome string
	// Signature is the block's second line: the failing command and the error
	// class, which Fugaro hashes to recognise a bug it already knows about.
	Signature string
	// Text is the rest of the block: the cause and the fix, or the report.
	Text string
	// CostUSD is what the client reported the run cost.
	CostUSD float64
}

// Args returns the client command line of one diagnosis, and an error when the
// deny payload cannot be written for the environment the request names: a
// store a variable has moved to a path no rule can name is refused rather than
// left out (childDenyRules). The prompt goes on stdin, as it does for a run's
// own stages; everything a stage's argv would carry that lets an agent act —
// --dangerously-skip-permissions, a permission mode, a settings source of the
// machine's, an MCP configuration — is absent on purpose, and the value of
// --tools is what says so.
//
// The environment the payload is resolved from is the one Run gives the child
// (requestEnv): a request that names none means this process's own, and both
// doors read it the same way, so a caller that builds its argv here and starts
// the child itself is handed exactly the payload Run would have handed it — one
// that named fewer stores would be the same diagnosis run with a store open,
// and it would never meet the refusal such a store earns.
func Args(req Request) ([]string, error) { return argsFor(req, requestEnv(req.ParentEnv)) }

// requestEnv is the environment one request is composed from: what it names, or
// this process's own when it names none. Run composes the child's environment
// from it and the deny payload from it, and Args builds its payload from it
// too, which is the whole point of it being one function: a nil ParentEnv
// resolved two ways would answer "where is this store" differently for two
// callers of the same request.
func requestEnv(env []string) []string {
	if env == nil {
		return os.Environ()
	}
	return env
}

// argsFor is Args with the environment the child's own is composed from passed
// in, so that the payload's deny rules and the child's environment come from
// one resolution of it. A nil environment is not "no environment" here and is
// not meant to reach this function: both callers resolve one first
// (requestEnv), and the rules that are home-relative alone are for a store no
// variable decides, not for a store the caller's environment moved.
func argsFor(req Request, parent []string) ([]string, error) {
	settings, err := childSettingsJSON(parent)
	if err != nil {
		return nil, err
	}
	args := []string{
		"-p",
		"--output-format", "stream-json",
		"--verbose",
		"--tools", toolAllowList,
		// No setting source of the machine's own: this runs on the person's
		// machine, so the default would load their user level — their hooks,
		// their plugins, their MCP servers and their permission rules — into a
		// process holding the credential. The sources are a list of levels and
		// an empty token means no level; a settings file an administrator
		// manages still applies, which is policy and not a file this machine's
		// user or a log decides. --strict-mcp-config with no --mcp-config
		// beside it says the same for MCP servers, which a settings file is
		// otherwise a way in to.
		"--setting-sources", "",
		"--strict-mcp-config",
		// A session file is the client's own record of the run's reads and
		// answer, written under the person's home. A diagnosis is one question
		// asked once, and nothing it reads belongs in a store on their disk.
		"--no-session-persistence",
		"--settings", settings,
		"--add-dir", req.EvidenceDir,
		// The client's own confinement, and the layer that closes what no rule
		// can name: its help says the file tools are confined to the working
		// directories, --add-dir included, that the tools which run commands or
		// code and WebFetch go away unless --tools names them, and that
		// bypassPermissions is refused — beside --tools and the payload above
		// rather than instead of them, because managed settings and --settings
		// still apply with it.
		"--restricted",
	}
	if req.Model != "" {
		args = append(args, "--model", req.Model)
	}
	cap := req.Cap.withDefaults()
	return append(args,
		"--max-turns", strconv.Itoa(cap.Turns),
		"--max-budget-usd", cap.budgetArg()), nil
}

// budgetArg is the dollar cap as the client's flag takes it and as the
// messages below name it: one spelling, so the number the client is given and
// the number the person is told are always the same one. The value is written
// exactly rather than at two decimals, because rounding is a cap the client
// does not apply: a cap of a few tenths of a cent is "0.00" there, which is
// no budget at all, and the in-flight half of D1613 would be gone while the
// run still reported that it had one.
func (c Cap) budgetArg() string { return strconv.FormatFloat(c.USD, 'f', -1, 64) }

// Run starts the person's own claude as one child and returns the diagnosis it
// answered. It is the only place in this package that starts a process, and
// everything it hands that process comes from a Request field: the argv from
// Args, the environment from childEnvironment, the working directory from
// SourceDir, and the credential from the Handle and nowhere else.
func Run(ctx context.Context, req Request) (Diagnosis, error) {
	if err := req.validate(); err != nil {
		return Diagnosis{}, err
	}
	secrets := []string{req.Handle.Secret()}
	bin := req.Bin
	if bin == "" {
		bin = "claude"
	}

	out := &syncBuffer{}
	var stderr io.Writer
	var stderrRed *redact.Redactor
	var stderrW *syncWriter
	if req.Stderr != nil {
		stderrRed = redact.NewRedactor(req.Stderr, secrets)
		stderrW = &syncWriter{w: stderrRed}
		stderr = stderrW
	}
	// The environment is resolved once and used for both: the child's own, and
	// the deny rules that name the stores it decides. A rule derived from an
	// environment the child was not given would be a rule about another machine.
	parent := requestEnv(req.ParentEnv)
	// The argv is built before the child starts, and a store the payload cannot
	// name ends the diagnosis here rather than at the first read of it.
	args, err := argsFor(req, parent)
	if err != nil {
		return Diagnosis{}, err
	}
	code, runErr := procgroup.Run(ctx, procgroup.Cmd{
		Name:   bin,
		Args:   args,
		Dir:    req.SourceDir,
		Env:    childEnvironment(parent, req.Handle),
		Stdin:  strings.NewReader(req.Prompt),
		Stdout: out,
		Stderr: stderr,
	})
	if stderrW != nil {
		stderrW.do(func() { _ = stderrRed.Flush() })
	}
	if runErr != nil {
		return Diagnosis{}, fmt.Errorf("the diagnosis agent could not be run: %w", runErr)
	}
	// The stream is parsed after the child is gone rather than while it runs:
	// a diagnosis is one answer and not a run's long transcript, and reading
	// it whole is what lets an answer be checked as one document rather than
	// line by line.
	var transcript io.Writer
	var transcriptRed *redact.Redactor
	if req.Transcript != nil {
		transcriptRed = redact.NewRedactor(req.Transcript, secrets)
		transcript = transcriptRed
	}
	res, found, err := agent.ParseStream(bytes.NewReader(out.stream()), transcript)
	if transcriptRed != nil {
		_ = transcriptRed.Flush()
	}
	cap := req.Cap.withDefaults()
	switch {
	case err != nil:
		return Diagnosis{}, fmt.Errorf("reading the diagnosis agent's output: %w", err)
	case found && isCapSubtype(res.Subtype):
		// A run one of the two caps stopped is asked about before the answer
		// is read at all: its result event carries no block, so reading one
		// first would report "the agent wrote no block" for a run that ended
		// exactly as D1613 says a run that does not settle should end.
		return Diagnosis{}, fmt.Errorf("the diagnosis was stopped by the cap on this run: the agent ended with %s, which is claude's own report that it reached --max-turns %d or --max-budget-usd %s (D1613). Raise the cap and run it again if the answer is worth the spend",
			safetext.OneLine(res.Subtype), cap.Turns, cap.budgetArg())
	case !found:
		return Diagnosis{}, fmt.Errorf("the diagnosis agent exited with code %d without a result event, so it answered nothing", code)
	case res.IsError:
		// claude reports a failed API call (no login, no credit, an
		// unreachable model) as subtype "success", so the reason is only in
		// the result text, which can echo account detail and is redacted
		// like the transcript.
		//
		// The subtype is named only when it says something the word "error"
		// does not. claude's own spelling for a failed call is "success", and
		// the owner's report of 2026-11-15 is what printing it beside the error
		// reads as: "the diagnosis agent reported an error (success)", a
		// sentence that contradicts itself in the one line a person reads for
		// the answer.
		msg := "the diagnosis agent reported an error and answered nothing"
		if sub := safetext.OneLine(res.Subtype); sub != "" && sub != resultSubtypeSuccess {
			msg = fmt.Sprintf("the diagnosis agent reported an error (%s) and answered nothing", sub)
		}
		if why := errorText(res.Text, secrets); why != "" {
			msg += ": " + why
		}
		if notLoggedIn(res.Text) {
			return Diagnosis{}, fmt.Errorf("%w: %s", ErrNotLoggedIn, msg)
		}
		return Diagnosis{}, errors.New(msg)
	}
	// The client's own accounting, checked rather than trusted (F14): the
	// client prices a run against its own estimate of the model, and a run
	// that reports more than the cap was given did not stay inside it whatever
	// its --max-budget-usd was set to.
	if res.CostUSD > cap.USD {
		return Diagnosis{}, fmt.Errorf("the diagnosis cost $%.2f and the cap for this run is $%s (D1613): the run went past the bound it was given, so its answer is not shown. Raise the cap and run it again if the answer is worth the spend", res.CostUSD, cap.budgetArg())
	}
	d, err := parseAnswer(res.Text, req.Nonce)
	if err != nil {
		return Diagnosis{}, err
	}
	d.CostUSD = res.CostUSD
	d.Signature = RedactOutput(d.Signature, secrets)
	d.Text = RedactOutput(d.Text, secrets)
	return d, nil
}

// validate refuses a request that would start a child this package cannot
// stand behind. Each of these is a caller's mistake rather than anything a
// person did, and each of them is a way the child would end up with less
// confinement or less of a credential than the command promises.
func (r Request) validate() error {
	switch {
	case !r.Handle.carries():
		return fmt.Errorf("a diagnosis is run on one credential and this request carries none: the Handle is the only thing that says which account the child reaches its model on, and a child started without one would fall back on whatever else this machine's environment holds")
	case r.Prompt == "":
		return fmt.Errorf("a diagnosis needs the prompt to give the child, and this request carries none")
	case !nonceRE.MatchString(r.Nonce):
		return fmt.Errorf("a diagnosis's answer is read out of the block its own nonce fences, and this request carries no nonce from NewNonce")
	}
	for _, dir := range []struct {
		what string
		path string
	}{
		{"the source tree", r.SourceDir},
		{"the evidence folder", r.EvidenceDir},
	} {
		if dir.path == "" {
			return fmt.Errorf("%s is one of the two folders the agent may read and this request names none (D1602)", dir.what)
		}
		// A relative path is refused rather than resolved: the child's working
		// directory is the source tree, so the client resolves --add-dir
		// against that, and os.Stat resolves the same string against this
		// process's own directory. The folder checked here would then not be
		// the folder the agent is confined to, and a ".." in it would put the
		// boundary above the source tree.
		if !filepath.IsAbs(dir.path) {
			return fmt.Errorf("%s is %s, which is not an absolute path: the child runs in the source tree and resolves a folder of its own against that, so this process would check one folder and the child would be confined to another", dir.what, safetext.OneLine(dir.path))
		}
		info, err := os.Stat(dir.path)
		if err != nil {
			// The path is printed with safetext, as childNoRule's is: it is the
			// caller's value and a person reads this on a terminal. The reason
			// is text rather than a wrapped error for the same reason — os.Stat
			// names the path a second time exactly as it was given, escapes
			// included, so %w here would put back every character this line
			// takes out.
			return fmt.Errorf("%s is not readable at %s: %s", dir.what, safetext.OneLine(dir.path), safetext.OneLine(err.Error()))
		}
		if !info.IsDir() {
			return fmt.Errorf("%s is %s, which is not a directory", dir.what, safetext.OneLine(dir.path))
		}
	}
	return nil
}

// childEnvironment is the whole environment of the one child: the allow-listed
// variables the machine has, in os.Environ's form, and the handle's credential
// under its own name.
//
// The credential is written last and once. A name appearing twice is an answer
// to "which credential does this child present" that no two readers agree on —
// a getenv takes the first match and a map the last — so an allow-listed name
// that happened to be the handle's is skipped rather than preceding it.
func childEnvironment(parent []string, h Handle) []string {
	credential := h.Env()
	credName := ""
	if len(credential) > 0 {
		credName, _, _ = strings.Cut(credential[0], "=")
	}
	env := make([]string, 0, len(childEnvAllowList)+len(credential))
	for _, name := range childEnvAllowList {
		if name == credName {
			continue
		}
		if v := envValue(parent, name); v != "" {
			env = append(env, name+"="+v)
		}
	}
	return append(env, credential...)
}

// resultSubtypeSuccess is claude's own subtype for a result event, which it
// writes beside is_error on a failed API call as readily as beside a real
// answer.
const resultSubtypeSuccess = "success"

// ErrNotLoggedIn is the diagnosis the machine's own claude refused before any
// request left it: the client has no login here and says so in its own result
// text (notLoggedIn) rather than failing an API call. Run wraps it, so a caller
// reads it with errors.Is and answers with the fix that belongs to its own
// command — the login the person already has, and not a token this process
// holds.
var ErrNotLoggedIn = errors.New("the diagnosis agent is not logged in")

// notLoggedIn reports whether the client's own result text is its refusal for
// a machine with no login at all ("Not logged in · Please run /login"). Only an
// is_error result is asked: a client with no credential fails before it reaches
// a provider, so what it answers here is not a failed call but the absence of
// one, which is what makes "nothing was sent" true of this case alone.
//
// The match is on claude's own words for that state and not on the `/login`
// hint beside them: the hint is also what an invalid API key is reported with
// ("Invalid API key · Please run /login"), and that is a credential this
// process handed the child rather than one the person can log in to.
//
// There is no cheaper question to ask first: this tree runs no auth-status
// subcommand of the client anywhere, and the pinned client's own `--help` is
// not something a diagnosis reads, so a subcommand it may not have would be a
// guess — and claude reads an unknown word as the prompt it was given. The
// result text is therefore the earliest point at which a machine with no login
// is known, and it is early enough: the client answers it before any call.
func notLoggedIn(text string) bool {
	return strings.Contains(strings.ToLower(text), "not logged in")
}

// isCapSubtype reports whether a result event's subtype is the client saying
// one of the two caps ended the run. The names are matched by their stem
// rather than pinned whole: the two are claude's own words rather than a
// contract of Fugaro's, and a client that renames one to
// error_max_budget_exceeded still means the same thing, while a subtype that
// matches neither falls through to the check of what the run cost.
func isCapSubtype(sub string) bool {
	for _, stem := range []string{"max_turns", "max_budget"} {
		if strings.Contains(sub, stem) {
			return true
		}
	}
	return false
}

// parseAnswer reads the diagnosis out of the answer's block: the last block
// this diagnosis's nonce fences, whose first line names one of Outcomes and
// whose second is the signature.
//
// The last, and not the first: the prompt asks for the answer as the last
// thing the agent writes, and a log that carried a guessed fence would then be
// a block *before* the real one rather than the one read. The nonce is what
// makes a guess hopeless — it is 16 random hex digits generated for this run
// and written into no file the log can reach — and taking the last block is
// what keeps a wrong guess from mattering even so.
//
// Nothing this returns quotes the answer: an error here says what the block
// was missing, never what it said, because what it said is text Fugaro did not
// write and the message is printed.
func parseAnswer(s, nonce string) (Diagnosis, error) {
	open, closeFence := BlockOpen(nonce), BlockClose(nonce)
	i := strings.LastIndex(s, open)
	if i < 0 {
		return Diagnosis{}, fmt.Errorf("the diagnosis agent wrote no answer: the block between the fences this diagnosis asked for is not in its output")
	}
	rest := s[i+len(open):]
	j := strings.Index(rest, closeFence)
	if j < 0 {
		return Diagnosis{}, fmt.Errorf("the diagnosis agent opened an answer block and never closed it")
	}
	lines := strings.Split(rest[:j], "\n")
	k := 0
	for k < len(lines) && strings.TrimSpace(lines[k]) == "" {
		k++
	}
	if k >= len(lines) {
		return Diagnosis{}, fmt.Errorf("the diagnosis agent's answer block is empty: its first line has to name the outcome")
	}
	outcome, ok := answerField(lines[k], OutcomeField)
	if !ok {
		return Diagnosis{}, fmt.Errorf("the first line of the diagnosis agent's answer block does not name the outcome as `%s: ...`, so the command cannot tell what it found", OutcomeField)
	}
	if !slices.Contains(Outcomes, outcome) {
		return Diagnosis{}, fmt.Errorf("the diagnosis agent named an outcome Fugaro does not know: its first line has to say `%s: ` and then one of %s", OutcomeField, strings.Join(Outcomes, ", "))
	}
	if k+1 >= len(lines) {
		return Diagnosis{}, fmt.Errorf("the diagnosis agent's answer block states an outcome and nothing after it: the second line has to be `%s: <the failing command> <the error class>`", SignatureField)
	}
	signature, ok := answerField(lines[k+1], SignatureField)
	if !ok || signature == "" {
		return Diagnosis{}, fmt.Errorf("the second line of the diagnosis agent's answer block is not `%s: <the failing command> <the error class>`, which is the line a saved finding is matched by", SignatureField)
	}
	return Diagnosis{Outcome: outcome, Signature: signature, Text: strings.TrimSpace(strings.Join(lines[k+2:], "\n"))}, nil
}

// answerField reads one `name: value` line of the answer block.
func answerField(line, name string) (string, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), name+":")
	if !ok {
		return "", false
	}
	return strings.TrimSpace(rest), true
}

// RedactOutput is the last thing that happens to text before a person reads
// it: the terminal control characters come off first, then both redaction
// passes, exactly. The order is the point. An escape sequence can stand
// *inside* a value — a log line whose colour codes land in the middle of a
// token — and the exact pass is a string match that a byte in the wrong place
// defeats, so stripping first is what puts the bytes back in the order the
// passes can match. The pattern pass runs second, over text the exact pass has
// already taken the known values out of, and the masks go last so they cannot
// expose a path by rewriting the bytes in front of it (Report).
//
// This runs on model output and on nothing else: the log and the configuration
// the agent reads were redacted before the child ever started, and this is the
// second look rather than the only one (F20). It is exported because the cloud
// tier's answer is model output too and is read by a command rather than by
// this package's Run — and the second look there is the one that matters most,
// since the job that wrote the answer holds the project's secrets and not this
// machine's.
func RedactOutput(s string, secrets []string) string {
	return redact.Report(redact.Text(safetext.Text(s, true), secrets))
}

func errorText(s string, secrets []string) string {
	s = safetext.OneLine(RedactOutput(s, secrets))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "..."
	}
	return s
}
