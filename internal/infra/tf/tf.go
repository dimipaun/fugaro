// Package tf runs terraform for fugaro update: through os/exec, with an
// allowlisted environment and fugaro's own CLI config (plugin cache and direct
// provider installation only; see Env), applying only a saved plan file that
// was shown and passed the guard (Guard), which refuses any delete or replace
// the user didn't name.
package tf

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Plan is what the guard and the summary read of `terraform show -json`.
type Plan struct {
	FormatVersion   string           `json:"format_version"`
	ResourceChanges []ResourceChange `json:"resource_changes"`
	// Configuration is the plan's configuration, nil when the document has
	// none. Only the managed cover reads it (ManagedCover): what runs at apply
	// besides the resources' own API calls — a provisioner, a provider, a data
	// source — is declared there and not in resource_changes.
	Configuration *Configuration `json:"configuration"`

	// Variables are the plan's input variables as the plan was made with them,
	// the roots' switches among them. A plan is the only place a switch this
	// binary writes no key for exists (infra.PeopleMinter): the root's own
	// default is terraform's, and the value the plan carries is the one the
	// resources below were planned with.
	Variables map[string]PlanVariable `json:"variables"`

	// fields is every top-level key of the document, decoded or not: the
	// managed cover refuses a key it does not know carries nothing that runs
	// (action_invocations, deferred_changes, or one a later terraform adds),
	// which a struct of the known fields alone would drop unseen.
	fields map[string]json.RawMessage
}

// PlanVariable is one entry of a plan's variables: the value the root was
// planned with. The block's other keys — sensitive, type — say nothing about
// the value a reader of a switch asks for, so they are not decoded.
type PlanVariable struct {
	Value any `json:"value"`
}

// UnmarshalJSON decodes a plan and keeps its top-level keys (fields).
func (p *Plan) UnmarshalJSON(data []byte) error {
	type plain Plan
	if err := json.Unmarshal(data, (*plain)(p)); err != nil {
		return err
	}
	return json.Unmarshal(data, &p.fields)
}

// ResourceChange is one entry of a plan's resource_changes.
type ResourceChange struct {
	Address string `json:"address"`
	// Mode is "managed" for a resource and "data" for a data source.
	Mode string `json:"mode"`
	Type string `json:"type"`
	// ProviderName is the provider's full source address, such as
	// registry.terraform.io/hashicorp/google.
	ProviderName string `json:"provider_name"`
	// PreviousAddress is set when a moved block (or a refactoring terraform
	// infers) moves the resource here from another address: the object the
	// change acts on — the one in before — was at PreviousAddress. A delete
	// or a replace that carries one removes the object of another address
	// than its own, so the delete rule refuses it (removesUnderAnotherAddress).
	PreviousAddress string `json:"previous_address"`
	// Deposed is the deposed key when the change acts on a deposed object of
	// the address rather than its current one.
	Deposed string `json:"deposed"`
	// ActionReason is terraform's reason for the actions, such as
	// delete_because_no_resource_config or replace_because_tainted; empty
	// when it gives none.
	ActionReason string `json:"action_reason"`
	Change       Change `json:"change"`
}

// Configuration is what the managed cover reads of a plan's configuration:
// the providers it declares and the resources of every module it calls.
type Configuration struct {
	ProviderConfig map[string]ProviderConfig `json:"provider_config"`
	RootModule     ConfigModule              `json:"root_module"`

	// fields are its keys, as Plan's are; raw is the whole of it, which the
	// managed cover reads for references to an ephemeral resource wherever an
	// expression carries one.
	fields map[string]json.RawMessage
	raw    json.RawMessage
}

// UnmarshalJSON decodes a configuration and keeps its keys and its text.
func (c *Configuration) UnmarshalJSON(data []byte) error {
	type plain Configuration
	if err := json.Unmarshal(data, (*plain)(c)); err != nil {
		return err
	}
	c.raw = slices.Clone(data)
	return json.Unmarshal(data, &c.fields)
}

// ProviderConfig is one entry of a configuration's provider_config: a
// provider the configuration requires or configures, in any module. The key
// is "<name>", "<name>.<alias>" or "<module address>:<name>".
type ProviderConfig struct {
	Name              string `json:"name"`
	FullName          string `json:"full_name"`
	Alias             string `json:"alias"`
	ModuleAddress     string `json:"module_address"`
	VersionConstraint string `json:"version_constraint"`
	// Expressions are the settings of the provider block, each as terraform
	// writes an expression ({"constant_value": ...} or {"references": [...]})
	// or, for a nested block, a list of them; kept raw so a setting of any
	// shape is read rather than failing the whole plan.
	Expressions map[string]json.RawMessage `json:"expressions"`

	fields map[string]json.RawMessage
}

// UnmarshalJSON decodes a provider entry and keeps its keys.
func (pc *ProviderConfig) UnmarshalJSON(data []byte) error {
	type plain ProviderConfig
	if err := json.Unmarshal(data, (*plain)(pc)); err != nil {
		return err
	}
	return json.Unmarshal(data, &pc.fields)
}

// ConfigModule is one module of a configuration: its resources, and the
// modules it calls with theirs.
type ConfigModule struct {
	Resources   []ConfigResource      `json:"resources"`
	ModuleCalls map[string]ModuleCall `json:"module_calls"`

	// fields are its keys, as Plan's are: an action block shows here (as
	// "actions") and nowhere a struct of resources would read.
	fields map[string]json.RawMessage
}

// UnmarshalJSON decodes a module and keeps its keys.
func (m *ConfigModule) UnmarshalJSON(data []byte) error {
	type plain ConfigModule
	if err := json.Unmarshal(data, (*plain)(m)); err != nil {
		return err
	}
	return json.Unmarshal(data, &m.fields)
}

// ConfigResource is a resource or data block of a configuration, with the
// provisioners declared on it. Address is relative to its module.
type ConfigResource struct {
	Address      string            `json:"address"`
	Mode         string            `json:"mode"`
	Type         string            `json:"type"`
	Provisioners []json.RawMessage `json:"provisioners"`
	// Expressions are the resource's arguments as the configuration writes
	// them; the managed cover reads whether project is among them.
	Expressions map[string]json.RawMessage `json:"expressions"`
}

// ModuleCall is a module block of a configuration and the module it calls.
type ModuleCall struct {
	Source string       `json:"source"`
	Module ConfigModule `json:"module"`

	// fields are its keys, as a module's are: a call's arguments, its
	// version constraint and the meta-arguments that decide what the call
	// makes (count, for_each), which provider configurations its block uses
	// (providers) and what it waits for (depends_on) live under keys this
	// struct does not decode, and the managed cover reads a call's own keys
	// rather than taking them to be inert (managedModuleCallKeys and
	// managedModuleCallArguments, managed_cover.go).
	fields map[string]json.RawMessage
}

// UnmarshalJSON decodes a module call and keeps its keys.
func (mc *ModuleCall) UnmarshalJSON(data []byte) error {
	type plain ModuleCall
	if err := json.Unmarshal(data, (*plain)(mc)); err != nil {
		return err
	}
	return json.Unmarshal(data, &mc.fields)
}

// Change is what a plan will do to one resource instance.
type Change struct {
	Actions []string       `json:"actions"`
	Before  map[string]any `json:"before"`
	After   map[string]any `json:"after"`
	// AfterUnknown mirrors After, with true wherever a value is known only
	// after apply.
	AfterUnknown any        `json:"after_unknown"`
	Importing    *Importing `json:"importing"`
}

// Importing is set when the change imports an existing object. ID is empty
// for an import by identity.
type Importing struct {
	ID string `json:"id"`
}

// ExitError is a terraform command that failed.
type ExitError struct {
	Command string // the subcommand, such as "plan" or "state rm"
	Code    int
	// Stderr is the tail of terraform's stderr, up to stderrEvidence bytes:
	// more than a person is shown, because the one reader that has to account
	// for every diagnostic terraform printed (PropagationFailure) may not
	// read a tail for the whole, and one failed apply's diagnostics are not
	// bounded by what a terminal can take.
	Stderr string
	// Truncated is whether even that is only a tail of what terraform wrote:
	// the bytes before it were dropped, so the first line it starts with may
	// be half of a message that began earlier. A reader that has to account
	// for every diagnostic needs the difference between "there were no
	// others" and "they are not here".
	Truncated bool
}

func (e *ExitError) Error() string {
	msg := fmt.Sprintf("terraform %s exited %d", e.Command, e.Code)
	// A person reads the end of a failure, and Stderr holds more than a
	// terminal wants: the message carries its own tail.
	if s := strings.TrimSpace(lastBytes(e.Stderr, stderrTail)); s != "" {
		msg += ": " + s
	}
	return msg
}

// lastBytes is the last n bytes of s, or s itself when it is shorter.
func lastBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

// TF runs one terraform binary in one working directory.
type TF struct {
	bin, dir string
	env      []string

	// Out receives the progress output (stdout and stderr) of init, plan,
	// apply and state rm. Nil discards it; stderr still reaches ExitError.
	Out io.Writer

	// LockTimeout is how long a command that can take the state lock waits
	// for one another process holds. Zero is lockTimeout (60s), which is what
	// every command but `fugaro update` uses. The update that holds the
	// project's update lease is the one caller that sets another value: the
	// lease says no other update of this project is running anywhere, so a
	// lock still held is a run's own terraform or a machine that died holding
	// one, and neither clears in a minute (UP1b).
	LockTimeout time.Duration

	// Guard, when it is not nil, is asked before every command runs. An error
	// it returns is that command's failure and the command is not started:
	// `fugaro update` installs one that starts nothing new once the project's
	// update lease is somebody else's (UP1b, D3478).
	Guard func(ctx context.Context) error

	// LockWait, when it is not nil, is called once with a line while
	// Terraform waits for the state lock, so a person sees a run that is
	// waiting rather than a run that hung (D3436).
	LockWait func(line string)
}

// lock is the -lock-timeout every command that can take the state lock is run
// with.
func (t *TF) lock() string {
	if t.LockTimeout <= 0 {
		return lockTimeout
	}
	return "-lock-timeout=" + t.LockTimeout.String()
}

// The supported terraform versions: >= 1.9.0 and < 2.0.0.
//
// 1.7 was the floor while the tree's features arrived there (import
// for_each, removed blocks, mock providers). 1.9 is the floor because a
// variable validation may only read the variable it validates before it: the
// project module's `secrets` validation reads var.job.secret_env, and on
// 1.8.5 `terraform init` refuses the installation root outright with "Invalid
// reference in variable validation" — every installation on 1.7 or 1.8 stops
// there, rather than merely losing a check. The floor is the version at which
// the tree can be planned at all, so it moves with the tree.
const (
	minMinor    = 9
	lockTimeout = "-lock-timeout=60s"
	// stderrTail is how much of a failed command's stderr goes into its error
	// message: what a person reads is the end of a failure.
	stderrTail = 4096
	// stderrEvidence is how much of it is kept for PropagationFailure, which
	// has to account for EVERY diagnostic one apply printed before it may run
	// it again. 4096 bytes is about seven of them (a boxed IAM diagnostic is
	// some 600 bytes, and the provider's local-exec text is longer), and a
	// fresh project's binding set is more than seven: reading a display tail
	// as the whole would make the retry do nothing in exactly the case it
	// exists for. A mebibyte is orders of magnitude past any one apply's
	// errors and still a bound, and landing beyond it fails closed
	// (Truncated), as it must: a dropped prefix could hold anything.
	stderrEvidence = 1 << 20
)

// New checks that bin is a supported terraform and returns a TF that runs it
// in dir with exactly env, which must come from Env.
func New(bin, dir string, env []string) (*TF, error) {
	if !slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "TF_CLI_CONFIG_FILE=") }) {
		return nil, errors.New("terraform: the environment wasn't built by tf.Env")
	}
	t := &TF{bin: bin, dir: dir, env: slices.Clone(env)}
	out, err := t.capture(context.Background(), "version", "-json")
	if err != nil {
		return nil, err
	}
	var v struct {
		Version string `json:"terraform_version"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return nil, fmt.Errorf("terraform version -json: %w", err)
	}
	if err := checkVersion(v.Version); err != nil {
		return nil, err
	}
	return t, nil
}

// ProbeVersion runs bin's own `version -json` and refuses a version this build
// does not support, with the sentence New refuses it with. New is the caller
// that has a working directory and the environment of tf.Env; this is for the
// caller that must make the check before it has either — the stop that reads a
// project's marks only for a run whose environment is this project's, and a
// terraform that cannot plan this tree must not have put that read on the wire
// — so it runs with the environment it was given.
func ProbeVersion(bin string) (string, error) {
	out, err := exec.Command(bin, "version", "-json").Output()
	if err != nil {
		return "", fmt.Errorf("terraform version -json: %w", err)
	}
	var v struct {
		Version string `json:"terraform_version"`
	}
	if err := json.Unmarshal(out, &v); err != nil {
		return "", fmt.Errorf("terraform version -json: %w", err)
	}
	if err := checkVersion(v.Version); err != nil {
		return "", err
	}
	return v.Version, nil
}

var versionRE = regexp.MustCompile(`^(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?$`)

func checkVersion(v string) error {
	m := versionRE.FindStringSubmatch(v)
	if m == nil {
		return fmt.Errorf("terraform reports an unknown version %q", v)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	patch, _ := strconv.Atoi(m[3])
	pre := m[4] != ""
	// A pre-release sorts before its release, so 1.9.0-beta1 is < 1.9.0.
	if major != 1 || minor < minMinor || (minor == minMinor && patch == 0 && pre) {
		return fmt.Errorf("terraform %s is not supported: fugaro needs >= 1.%d.0 and < 2.0.0", v, minMinor)
	}
	return nil
}

// Init runs `terraform init` with the given backend configuration and the
// committed lock file, which it never changes.
func (t *TF) Init(ctx context.Context, backendConfig map[string]string) error {
	args := []string{"init", "-input=false", "-no-color", "-lockfile=readonly"}
	keys := make([]string, 0, len(backendConfig))
	for k := range backendConfig {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		args = append(args, "-backend-config="+k+"="+backendConfig[k])
	}
	_, err := t.run(ctx, args, nil)
	return err
}

// Plan writes a plan to out and reports whether it changes anything.
// With -detailed-exitcode, exit 0 means no changes and 2 means changes; only
// 1 (or anything else) is a failure.
func (t *TF) Plan(ctx context.Context, out string) (changed bool, err error) {
	args := []string{"plan", "-input=false", "-no-color", t.lock(), "-detailed-exitcode", "-out=" + out, "-var-file=terraform.tfvars.json"}
	code, err := t.run(ctx, args, nil)
	var ee *ExitError
	if errors.As(err, &ee) && code == 2 {
		return true, nil
	}
	return false, preventDestroyRefusal(err)
}

// preventDestroyRefusal turns terraform's prevent_destroy stack into one line
// naming what it refused to destroy, worded neutrally: the cause may be a
// missing block or a forced replacement. The ExitError
// stays reachable through Unwrap, and the run's log holds terraform's own text.
func preventDestroyRefusal(err error) error {
	var ee *ExitError
	if !errors.As(err, &ee) {
		return err
	}
	var addrs []string
	for _, m := range preventDestroyRE.FindAllStringSubmatch(ee.Stderr, -1) {
		addrs = append(addrs, strings.TrimPrefix(strings.TrimPrefix(m[1], "module.installation."), "google_"))
	}
	if len(addrs) == 0 {
		return err
	}
	more := ""
	if len(addrs) > 2 {
		more = fmt.Sprintf(" and %d more", len(addrs)-2)
		addrs = addrs[:2]
	}
	return &preventDestroyError{msg: "refusing to destroy " + strings.Join(addrs, ", ") + more + ": nothing was changed; the log has the plan", err: err}
}

var preventDestroyRE = regexp.MustCompile(`Resource\s+(\S+)\s+has\s+lifecycle\.prevent_destroy\s+set`)

type preventDestroyError struct {
	msg string
	err error
}

func (e *preventDestroyError) Error() string { return e.msg }
func (e *preventDestroyError) Unwrap() error { return e.err }

// PlanDestroy writes a plan that destroys everything the state holds and
// reports whether there was anything to destroy. It is a plan like any other:
// saved to out, shown, guarded and applied through Apply, which passes the
// file and nothing else — there is no `apply -destroy` anywhere and no way to
// destroy without the plan this function wrote.
//
// It exists for the retirement of a WHOLE root (M2, D2303): the repository
// root's module is shared with every other repository, so it cannot leave the
// configuration, and an ordinary plan of that root is the plan that CREATES
// the jobs a migrated repository no longer wants. -destroy is the only plan
// that takes the state apart while the configuration stays as it is, and it
// honours lifecycle.prevent_destroy like any other (see
// real_terraform_test.go: the block is read from the configuration, so a
// destroy plan refuses a resource whose configuration still carries it).
func (t *TF) PlanDestroy(ctx context.Context, out string) (changed bool, err error) {
	args := []string{"plan", "-destroy", "-input=false", "-no-color", t.lock(), "-detailed-exitcode", "-out=" + out, "-var-file=terraform.tfvars.json"}
	code, err := t.run(ctx, args, nil)
	var ee *ExitError
	if errors.As(err, &ee) && code == 2 {
		return true, nil
	}
	return false, err
}

// Show reads a saved plan file.
func (t *TF) Show(ctx context.Context, planFile string) (*Plan, error) {
	data, err := t.showJSON(ctx, planFile)
	if err != nil {
		return nil, err
	}
	return parsePlan(data)
}

// ShowJSON reads a saved plan file and returns terraform's own JSON for it:
// the bytes plan.go's rules are parsed from and therefore the document a
// managed gate's digest is of (D1022). Show is this function plus the parse,
// and the two are kept apart because a gate that hashed the plan FILE would be
// hashing bytes no rule ever read: the file is terraform's own format, and what
// the gate judged — and what an owner checks their kept document against — is
// this JSON.
func (t *TF) ShowJSON(ctx context.Context, planFile string) ([]byte, error) {
	return t.showJSON(ctx, planFile)
}

func (t *TF) showJSON(ctx context.Context, planFile string) ([]byte, error) {
	if planFile == "" || strings.HasPrefix(planFile, "-") {
		return nil, fmt.Errorf("terraform show: bad plan file %q", planFile)
	}
	return t.capture(ctx, "show", "-json", planFile)
}

func parsePlan(data []byte) (*Plan, error) {
	var p Plan
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, fmt.Errorf("reading the plan JSON: %w", err)
	}
	// Another major version could move the fields the guard reads, and a
	// delete would then decode as a change with no actions.
	if major, _, _ := strings.Cut(p.FormatVersion, "."); major != "1" {
		return nil, fmt.Errorf("the plan JSON has format version %q; fugaro reads only 1.x", p.FormatVersion)
	}
	return &p, nil
}

// State is what fugaro reads of `terraform show -json` without a plan
// file: the resources the state still manages.
type State struct {
	FormatVersion string `json:"format_version"`
	Values        *struct {
		RootModule StateModule `json:"root_module"`
	} `json:"values"`
}

// StateModule is a module of a state, with its resources and children.
type StateModule struct {
	Resources    []json.RawMessage `json:"resources"`
	ChildModules []StateModule     `json:"child_modules"`
}

// Managed reports whether the state holds any resource. Outputs don't
// count: terraform state rm leaves the root's outputs behind.
func (s *State) Managed() bool {
	if s == nil || s.Values == nil {
		return false
	}
	var holds func(m StateModule) bool
	holds = func(m StateModule) bool {
		return len(m.Resources) > 0 || slices.ContainsFunc(m.ChildModules, holds)
	}
	return holds(s.Values.RootModule)
}

// Addresses are the addresses of every resource instance the state holds,
// in the root module and all its child modules, in the order terraform
// lists them. A root with no state has none.
func (s *State) Addresses() []string {
	if s == nil || s.Values == nil {
		return nil
	}
	var out []string
	var walk func(m StateModule)
	walk = func(m StateModule) {
		for _, raw := range m.Resources {
			var r struct {
				Address string `json:"address"`
			}
			if json.Unmarshal(raw, &r) == nil && r.Address != "" {
				out = append(out, r.Address)
			}
		}
		for _, c := range m.ChildModules {
			walk(c)
		}
	}
	walk(s.Values.RootModule)
	return out
}

// Attributes are the values the state holds of the instance at address, nil for
// one it does not hold.
func (s *State) Attributes(address string) map[string]any {
	if s == nil || s.Values == nil {
		return nil
	}
	var find func(m StateModule) map[string]any
	find = func(m StateModule) map[string]any {
		for _, raw := range m.Resources {
			var r struct {
				Address string         `json:"address"`
				Values  map[string]any `json:"values"`
			}
			if json.Unmarshal(raw, &r) == nil && r.Address == address {
				return r.Values
			}
		}
		for _, c := range m.ChildModules {
			if v := find(c); v != nil {
				return v
			}
		}
		return nil
	}
	return find(s.Values.RootModule)
}

// Tainted are the addresses of the instances terraform will replace at its next
// plan, because the apply that created them did not finish.
func (s *State) Tainted() []string {
	if s == nil || s.Values == nil {
		return nil
	}
	var out []string
	var walk func(m StateModule)
	walk = func(m StateModule) {
		for _, raw := range m.Resources {
			var r struct {
				Address string `json:"address"`
				Tainted bool   `json:"tainted"`
			}
			if json.Unmarshal(raw, &r) == nil && r.Tainted {
				out = append(out, r.Address)
			}
		}
		for _, c := range m.ChildModules {
			walk(c)
		}
	}
	walk(s.Values.RootModule)
	return out
}

// ImportKey is one import block's address and ID, as discovery wrote it.
type ImportKey struct{ Address, ID string }

// ShowState reads the current state.
func (t *TF) ShowState(ctx context.Context) (*State, error) {
	// -no-color, or a failure's first line is the corner of a box.
	data, err := t.capture(ctx, "show", "-json", "-no-color")
	if err != nil {
		return nil, err
	}
	var s State
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("reading the state JSON: %w", err)
	}
	if major, _, _ := strings.Cut(s.FormatVersion, "."); major != "1" {
		return nil, fmt.Errorf("the state JSON has format version %q; fugaro reads only 1.x", s.FormatVersion)
	}
	return &s, nil
}

// Apply applies a saved plan file, and nothing else: there is no way to apply
// without one, or to add -auto-approve, -target, -var or -replace.
func (t *TF) Apply(ctx context.Context, planFile string) error {
	if planFile == "" || strings.HasPrefix(planFile, "-") {
		return fmt.Errorf("terraform apply: refusing to apply without a saved plan file (got %q)", planFile)
	}
	path := planFile
	if !filepath.IsAbs(path) {
		path = filepath.Join(t.dir, path)
	}
	st, err := os.Stat(path)
	if err != nil {
		return fmt.Errorf("terraform apply: the plan file: %w", err)
	}
	if !st.Mode().IsRegular() {
		return fmt.Errorf("terraform apply: %s is not a saved plan file", planFile)
	}
	_, err = t.run(ctx, []string{"apply", "-input=false", "-no-color", t.lock(), planFile}, nil)
	return err
}

// Output returns the value of each of the root's outputs.
func (t *TF) Output(ctx context.Context) (map[string]json.RawMessage, error) {
	data, err := t.capture(ctx, "output", "-no-color", "-json")
	if err != nil {
		return nil, err
	}
	var outs map[string]struct {
		Value json.RawMessage `json:"value"`
	}
	if err := json.Unmarshal(data, &outs); err != nil {
		return nil, fmt.Errorf("terraform output -json: %w", err)
	}
	vals := make(map[string]json.RawMessage, len(outs))
	for k, o := range outs {
		vals[k] = o.Value
	}
	return vals, nil
}

// StateRm removes addresses from the state, destroying nothing.
func (t *TF) StateRm(ctx context.Context, addrs ...string) error {
	if len(addrs) == 0 {
		return nil
	}
	for _, a := range addrs {
		if a == "" || strings.HasPrefix(a, "-") {
			return fmt.Errorf("terraform state rm: bad address %q", a)
		}
	}
	_, err := t.run(ctx, append([]string{"state", "rm", t.lock()}, addrs...), nil)
	return err
}

// capture runs a command whose stdout is JSON to read.
func (t *TF) capture(ctx context.Context, args ...string) ([]byte, error) {
	var out bytes.Buffer
	if _, err := t.run(ctx, args, &out); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// run runs terraform with args and returns its exit code; any code but 0 is
// an *ExitError (Plan reads 2 as "changes"). A nil stdout routes stdout to
// progress (t.Out) alongside stderr, as capture's non-nil stdout doesn't.
func (t *TF) run(ctx context.Context, args []string, stdout io.Writer) (int, error) {
	if t.Guard != nil {
		if err := t.Guard(ctx); err != nil {
			return -1, err
		}
	}
	progress := t.Out
	if progress == nil {
		progress = io.Discard
	}
	// os/exec starts one copy goroutine per distinct Stdout/Stderr value, so
	// when stdout also routes to progress, two goroutines would write it
	// concurrently; syncWriter makes that safe.
	safeProgress := &syncWriter{w: progress}
	if stdout == nil {
		stdout = safeProgress
	}
	stderr := tailBuffer{limit: stderrEvidence}
	cmd := exec.CommandContext(ctx, t.bin, args...)
	cmd.Dir = t.dir
	cmd.Env = slices.Clone(t.env) // never nil, which would inherit ours
	cmd.Stdout = stdout
	var errStream io.Writer = io.MultiWriter(&stderr, safeProgress)
	if t.LockWait != nil {
		errStream = io.MultiWriter(errStream, &lockWatcher{line: t.LockWait})
	}
	cmd.Stderr = errStream
	cmd.WaitDelay = 5 * time.Second
	name := args[0]
	if name == "state" && len(args) > 1 {
		name += " " + args[1]
	}
	err := cmd.Run()
	var xe *exec.ExitError
	if errors.As(err, &xe) {
		return xe.ExitCode(), &ExitError{Command: name, Code: xe.ExitCode(), Stderr: stderr.String(), Truncated: stderr.dropped}
	}
	if err != nil {
		return -1, fmt.Errorf("terraform %s: %w", name, err)
	}
	return 0, nil
}

// lockWaitMarker is what Terraform prints when it starts waiting for a state
// lock another process holds. Its own text, so a version that words it
// differently leaves the line unsaid rather than printing one about a wait
// that is not happening.
const lockWaitMarker = "Acquiring state lock"

// lockWatcher says, once per command, that Terraform is waiting for the state
// lock: what a person needs is to know that a long command is a wait and not a
// hang, and which state lock it is theirs to read in the lines Terraform
// prints beside it (D3436).
type lockWatcher struct {
	line func(string)
	seen bool
	held []byte
}

func (w *lockWatcher) Write(p []byte) (int, error) {
	if !w.seen {
		w.held = append(w.held, p...)
		if i := strings.Index(string(w.held), lockWaitMarker); i >= 0 {
			w.seen = true
			w.line("terraform is waiting for the state lock")
		}
		// The marker is printed in the first bytes of the wait; a tail this
		// long that does not hold it is not going to (a line of progress is
		// far shorter, and this is only kept until the marker is found).
		if len(w.held) > 4096 {
			w.held = nil
		}
	}
	return len(p), nil
}

// syncWriter serializes writes to w, so the stdout and stderr copy
// goroutines os/exec runs concurrently can both target it safely.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// tailBuffer keeps the last limit bytes written to it, and records whether it
// had to drop any: what it holds is then a tail rather than the whole of what
// was written.
type tailBuffer struct {
	b       []byte
	limit   int
	dropped bool
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > t.limit {
		t.b = append([]byte(nil), t.b[len(t.b)-t.limit:]...)
		t.dropped = true
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }
