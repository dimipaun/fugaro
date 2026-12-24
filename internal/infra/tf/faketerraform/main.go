// Command faketerraform stands in for terraform in the tests of
// internal/infra/tf and internal/cli, so they need no real terraform, backend
// or credentials.
//
// FAKE_TERRAFORM_SCRIPT holds a JSON object keyed by subcommand ("version",
// "init", "plan", "show", "show -json", "apply", "output", "state rm"); each
// value gives the exit code, the stdout and stderr to print (each optionally
// repeated, "repeat"), and files to write (relative to the working directory). A subcommand the script doesn't
// name exits 0 with no output, except "version", which reports 1.16.4. A key
// "<subcommand>@<root>" (such as "output@firebase") applies to the working
// directory of that name only and wins over the plain key there.
//
// "show -json" is `show -json` with no plan file -- the state a retirement
// reads -- and "show" is `show -json <planfile>`, the plan: the two are
// scripted apart. A script that names only "show" answers both, which is what
// every script written before the state was read does -- including a
// root-scoped "show@firebase", which answers that root's state read too.
//
// A key's value may also be a list of steps, consumed in order: the first
// invocation of that key prints the first step, the second the second, and the
// last step repeats once the list runs out. So one script can answer the
// second `show -json` differently from the first (the state before and after a
// removal), or fail a `state rm` on one address and pass on the next. The
// counts live in FAKE_TERRAFORM_SEQ, or in "<FAKE_TERRAFORM_LOG>.seq" when
// that is not set; with neither, a list always answers with its first step.
//
// Every invocation appends one JSON line (argv, environment and working
// directory) to FAKE_TERRAFORM_LOG, and an -out=<file> argument makes it write
// a plan file holding PlanMarker.
//
// The plan's own document gains one variable of its own: people_minter, read
// out of the working directory's terraform.tfvars.json and merged into
// `variables`, because terraform reports the values it planned with and a plan
// that said otherwise about that switch would be one the run did not make
// (withPlannedSwitch).
//
// A -var-file argument that does not exist is refused with the error terraform
// itself prints and exit 1, in either form terraform accepts it
// ("-var-file=<file>" and "-var-file <file>"): the CLI writes the root's
// tfvars into the directory it plans in, and a run whose plan does not find
// them is a failure however healthy the fake's script is.
package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// PlanMarker is the content of every plan file the fake writes.
const PlanMarker = "fake-terraform-plan\n"

type step struct {
	Exit   int               `json:"exit"`
	Stdout string            `json:"stdout"`
	Stderr string            `json:"stderr"`
	Files  map[string]string `json:"files"`
	// Repeat is how many times Stdout and Stderr are printed (0 and 1 both
	// mean once). It is here because the script travels in an environment
	// variable, which Linux caps at about 128 KB per string: a test of what
	// fugaro does with a stderr bigger than the tail it keeps cannot write
	// that stderr into the script, only multiply a short one.
	Repeat int `json:"repeat"`
}

// Call is one line of FAKE_TERRAFORM_LOG.
type Call struct {
	Args []string `json:"args"`
	Env  []string `json:"env"`
	Dir  string   `json:"dir"`
	// Credentials is whether the file GOOGLE_APPLICATION_CREDENTIALS names
	// was there when the call ran: a credential file removed before the
	// terraform that needs it is the bug a log of arguments cannot show.
	Credentials bool `json:"credentials"`
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func run(args []string) int {
	dir, _ := os.Getwd()
	if path := os.Getenv("FAKE_TERRAFORM_LOG"); path != "" {
		creds := false
		if p := os.Getenv("GOOGLE_APPLICATION_CREDENTIALS"); p != "" {
			_, err := os.Stat(p)
			creds = err == nil
		}
		line, err := json.Marshal(Call{Args: args, Env: os.Environ(), Dir: dir, Credentials: creds})
		if err == nil {
			err = appendLine(path, line)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "faketerraform: log:", err)
			return 3
		}
	}

	script := map[string]json.RawMessage{}
	if s := os.Getenv("FAKE_TERRAFORM_SCRIPT"); s != "" {
		if err := json.Unmarshal([]byte(s), &script); err != nil {
			fmt.Fprintln(os.Stderr, "faketerraform: script:", err)
			return 3
		}
	}

	key := scriptKey(args)
	st, ok, err := stepFor(script, key, dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "faketerraform: script:", err)
		return 3
	}
	if !ok && key == "version" {
		st = step{Stdout: `{"terraform_version":"1.16.4","platform":"linux_amd64","provider_selections":{},"terraform_outdated":false}`}
	}

	// A -var-file that is not there is terraform's own failure, and the fake
	// makes it too: the CLI writes the tfvars into the working directory it
	// plans in, and a fake that answered 0 for a missing one would let a
	// workdir rebuilt between the write and the plan pass as a converged run.
	// Both forms of the flag are read (varFileArg); a trailing "-var-file"
	// with no value is terraform's own argument error and not this check's.
	for i := range args {
		path, found := varFileArg(args, i)
		if !found {
			continue
		}
		if _, err := os.Stat(path); err != nil {
			fmt.Fprintf(os.Stderr, "Error: Failed to read variables file\n\nGiven variables file %s does not exist.\n", path)
			return 1
		}
	}
	for _, a := range args {
		if out, found := strings.CutPrefix(a, "-out="); found {
			if err := os.WriteFile(out, []byte(PlanMarker), 0o600); err != nil {
				fmt.Fprintln(os.Stderr, "faketerraform:", err)
				return 3
			}
		}
	}
	for name, content := range st.Files {
		if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, "faketerraform:", err)
			return 3
		}
	}
	if key == "show" {
		st.Stdout, err = withPlannedSwitch(dir, st.Stdout)
		if err != nil {
			fmt.Fprintln(os.Stderr, "faketerraform:", err)
			return 3
		}
	}
	repeat := max(st.Repeat, 1)
	fmt.Fprint(os.Stdout, strings.Repeat(st.Stdout, repeat))
	fmt.Fprint(os.Stderr, strings.Repeat(st.Stderr, repeat))
	return st.Exit
}

// withPlannedSwitch merges the launcher-does-not-mint switch out of the
// working directory's terraform.tfvars.json into the plan document's own
// `variables`, which is what terraform reports there: the plan's variables are
// the values it planned with, and a root's tfvars file is where it reads them.
//
// It is the one variable a reader of the plan asks about
// (infra.PeopleMinter, the guard's allow-list for the rows that switch owns: a
// plan whose document says false is the one that removes them), and it is
// merged rather than scripted apart from the tfvars because a fixture that
// scripted it would model a plan whose value is one the run never wrote.
// Everything else about the document is the script's, untouched, and a root
// with no tfvars, no such key, or a stdout that is not a plan is answered as it
// stands — which is the switch ON, the root's own default.
func withPlannedSwitch(dir, stdout string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dir, "terraform.tfvars.json"))
	if err != nil {
		return stdout, nil
	}
	var vars map[string]json.RawMessage
	if err := json.Unmarshal(b, &vars); err != nil {
		return stdout, nil
	}
	raw, ok := vars["people_minter"]
	if !ok {
		return stdout, nil
	}
	var doc map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &doc); err != nil {
		return stdout, nil
	}
	doc["variables"] = mergePlannedSwitch(doc["variables"], raw)
	out, err := json.Marshal(doc)
	if err != nil {
		return stdout, nil
	}
	return string(out), nil
}

// mergePlannedSwitch is the document's own `variables` with people_minter set
// to the tfvars' value: the object it already holds is kept, so a script that
// named other variables keeps them.
func mergePlannedSwitch(existing, value json.RawMessage) json.RawMessage {
	vars := map[string]json.RawMessage{}
	if len(existing) > 0 {
		_ = json.Unmarshal(existing, &vars)
	}
	entry, err := json.Marshal(map[string]json.RawMessage{"value": value})
	if err != nil {
		return existing
	}
	vars["people_minter"] = entry
	out, err := json.Marshal(vars)
	if err != nil {
		return existing
	}
	return out
}

// varFileArg is the variables file args[i] names, in either form terraform
// accepts the flag: "-var-file=<file>", or "-var-file" with the file as the
// next argument. A "-var-file" with nothing after it names none.
func varFileArg(args []string, i int) (string, bool) {
	if path, found := strings.CutPrefix(args[i], "-var-file="); found {
		return path, true
	}
	if args[i] == "-var-file" && i+1 < len(args) {
		return args[i+1], true
	}
	return "", false
}

// scriptKey is the script key of one invocation. "state rm" is one
// subcommand; "show -json" with no plan file is the state and is scripted
// apart from the plan's `show -json <planfile>`.
func scriptKey(args []string) string {
	key := ""
	if len(args) > 0 {
		key = args[0]
	}
	switch {
	case key == "state" && len(args) > 1:
		return "state " + args[1]
	case key == "show" && !slices.ContainsFunc(args[1:], func(a string) bool { return !strings.HasPrefix(a, "-") }):
		return "show -json"
	}
	return key
}

// stepFor is the step one invocation of key prints, and whether the script
// named it at all. A step may be scripted for one root only:
// "output@firebase" wins over "output" in a working directory named
// firebase. A script that names only "show" answers the state too, and the
// fallback is tried root-scoped as well, so a rig that scripts a root's own
// state read as "show@firebase" answers the state read and not only the plan.
func stepFor(script map[string]json.RawMessage, key, dir string) (step, bool, error) {
	root := filepath.Base(dir)
	keys := []string{key + "@" + root, key}
	if fb := fallbackKey(key); fb != "" {
		keys = append(keys, fb+"@"+root, fb)
	}
	for _, k := range keys {
		raw, ok := script[k]
		if !ok {
			continue
		}
		st, err := decodeStep(raw, k)
		return st, true, err
	}
	return step{}, false, nil
}

// fallbackKey is the key that answers a call the script does not name
// itself, or "".
func fallbackKey(key string) string {
	if key == "show -json" {
		return "show"
	}
	return ""
}

// decodeStep reads one key's value: a single step, or a list of steps whose
// entries are consumed in order, the last one repeating.
func decodeStep(raw json.RawMessage, key string) (step, error) {
	var one step
	if err := json.Unmarshal(raw, &one); err == nil {
		return one, nil
	}
	var many []step
	if err := json.Unmarshal(raw, &many); err != nil {
		return step{}, fmt.Errorf("key %q is neither a step nor a list of steps", key)
	}
	if len(many) == 0 {
		return step{}, fmt.Errorf("key %q is an empty list of steps", key)
	}
	n := sequence(key)
	if n >= len(many) {
		n = len(many) - 1
	}
	return many[n], nil
}

// sequence is how many times key has been answered before, and counts this
// one. The counts are a file so that they survive the process: a scripted
// list is a sequence of invocations, and every invocation is its own
// process.
func sequence(key string) int {
	path := os.Getenv("FAKE_TERRAFORM_SEQ")
	if path == "" {
		if log := os.Getenv("FAKE_TERRAFORM_LOG"); log != "" {
			path = log + ".seq"
		}
	}
	if path == "" {
		return 0
	}
	counts := map[string]int{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &counts)
	}
	n := counts[key]
	counts[key] = n + 1
	if b, err := json.Marshal(counts); err == nil {
		_ = os.WriteFile(path, b, 0o600)
	}
	return n
}

func appendLine(path string, line []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(append(line, '\n')); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
