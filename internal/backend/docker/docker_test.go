package docker

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/backendtest"
)

// upstreamSeccompSum is moby/profiles seccomp v0.3.0 default.json, re-marshalled.
const upstreamSeccompSum = "a894b5730caa168d88da7fffe8ace974ad05fb84547e1766fa879d75d3ac6ba2"

const image = "europe-west1-docker.pkg.dev/acme/r/web@sha256:0000"

// fakeDocker is the docker CLI as far as the backend speaks to it.
type fakeDocker struct {
	calls   [][]string
	envs    [][]string
	running []*inspected
	memory  int64
	logs    [2]string // stdout, stderr
	profile []byte    // the seccomp file as `run` saw it
	runErr  error
}

type exit int

func (e exit) Error() string { return "exit " + strconv.Itoa(int(e)) }
func (e exit) ExitCode() int { return int(e) }

func (f *fakeDocker) run(_ context.Context, env []string, stdout, stderr io.Writer, args ...string) error {
	f.calls, f.envs = append(f.calls, args), append(f.envs, env)
	switch args[0] {
	case "run":
		for _, a := range args {
			if path, ok := strings.CutPrefix(a, "seccomp="); ok {
				f.profile, _ = os.ReadFile(path)
			}
		}
		if f.runErr != nil {
			return f.runErr
		}
		c := &inspected{Created: "2026-09-27T10:00:00Z"}
		c.State.Status = "running"
		c.Config.Labels = map[string]string{}
		for i, a := range args {
			switch a {
			case "--name":
				c.Name = "/" + args[i+1]
			case "--label":
				k, v, _ := strings.Cut(args[i+1], "=")
				c.Config.Labels[k] = v
			case "--memory":
				c.HostConfig.Memory, _ = strconv.ParseInt(args[i+1], 10, 64)
			}
		}
		f.running = append(f.running, c)
	case "ps":
		for _, c := range f.running {
			fmt.Fprintln(stdout, strings.TrimPrefix(c.Name, "/"))
		}
	case "inspect":
		var out []*inspected
		for _, c := range f.running {
			if slices.Contains(args, strings.TrimPrefix(c.Name, "/")) {
				out = append(out, c)
			}
		}
		_ = json.NewEncoder(stdout).Encode(out)
		if len(out) < len(args)-3 {
			fmt.Fprintln(stderr, "Error: No such container")
			return exit(1)
		}
	case "stop": // --rm: a stopped container is gone
		f.running = slices.DeleteFunc(f.running, func(c *inspected) bool { return c.Name == "/"+args[len(args)-1] })
	case "info":
		fmt.Fprintln(stdout, f.memory)
	case "logs":
		fmt.Fprint(stdout, f.logs[0])
		fmt.Fprint(stderr, f.logs[1])
	}
	return nil
}

func newBackend(f *fakeDocker) *Backend {
	return New(Options{
		GCPProject: "acme", Region: "europe-west1", FugaroProject: "p", Machine: "dimis-mac",
		Image: image, CPU: 4, MemoryGiB: 8,
		JobEnv:   map[string]string{"FUGARO_BUCKET": "runs", "FUGARO_CREDENTIALS_SERVICE_URL": "https://service"},
		RelayURL: "http://host.docker.internal:7777",
		Run:      f.run,
	})
}

func launchSpec() backend.LaunchSpec {
	return backend.LaunchSpec{Repo: backend.RepoRef{Repo: backendtest.Repo, Slug: backendtest.Slug}, Workflow: backendtest.Workflow, RunID: "20260927-100000-abcd", Job: backendtest.Job}
}

func TestDockerLocalConformance(t *testing.T) {
	backendtest.Run(t, func(t *testing.T) backend.Backend { return newBackend(&fakeDocker{}) })
}

func TestLaunchArgsAllowList(t *testing.T) {
	f := &fakeDocker{}
	ref, err := newBackend(f).Launch(context.Background(), launchSpec())
	if err != nil {
		t.Fatal(err)
	}
	if want := "projects/acme/locations/europe-west1/machines/dimis-mac/containers/fugaro-20260927-100000-abcd"; ref.Name != want {
		t.Errorf("name %s, want %s", ref.Name, want)
	}
	args := f.calls[0]
	if args[0] != "run" || args[len(args)-1] != image {
		t.Fatalf("argv %q: want run ... <image>", args)
	}
	allowed := map[string]bool{"-d": false, "--rm": false, "--name": true, "--label": true, "--memory": true, "--cpus": true, "--platform": true, "-e": true, "--cap-drop": true, "--user": true, "--security-opt": true}
	flags := map[string][]string{}
	for i := 1; i < len(args)-1; i++ {
		valued, ok := allowed[args[i]]
		if !ok {
			t.Fatalf("flag %q is not on the allow-list: %q", args[i], args)
		}
		v := ""
		if valued {
			i++
			v = args[i]
		}
		flags[args[i-btoi(valued)]] = append(flags[args[i-btoi(valued)]], v)
	}
	for flag, want := range map[string]string{"--memory": "8589934592", "--cpus": "4", "--platform": "linux/amd64", "--user": "1000:1000"} {
		if got := flags[flag]; len(got) != 1 || got[0] != want {
			t.Errorf("%s = %q, want %s", flag, got, want)
		}
	}
	if got := flags["--cap-drop"]; !slices.Equal(got, []string{"ALL"}) {
		t.Errorf("--cap-drop = %q", got)
	}
	opts := slices.Clone(flags["--security-opt"])
	for i, o := range opts {
		if path, ok := strings.CutPrefix(o, "seccomp="); ok && path != "unconfined" {
			if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("the profile %s outlives the launch: %v", path, err)
			}
			opts[i] = "seccomp=<profile>"
		}
	}
	if want := []string{"no-new-privileges", "seccomp=<profile>", "systempaths=unconfined"}; !slices.Equal(opts, want) {
		t.Errorf("--security-opt = %q, want %q", opts, want)
	}
	if !bytes.Equal(f.profile, seccompProfile) {
		t.Error("docker run did not get the shipped seccomp profile")
	}
	if !slices.Contains(flags["--label"], "fugaro.run="+backendtest.Slug+"/20260927-100000-abcd") {
		t.Errorf("labels %q", flags["--label"])
	}
	env := map[string]string{}
	for _, kv := range f.envs[0] {
		k, v, _ := strings.Cut(kv, "=")
		env[k] = v
	}
	for k, want := range map[string]string{
		"FUGARO_CREDENTIALS_SERVICE_URL": "http://host.docker.internal:7777",
		"FUGARO_BACKEND":                 backend.DockerLocal,
		"FUGARO_BUCKET":                  "runs",
		backend.LocalExecutionEnv:        ref.Name,
		backend.DeployedJobEnv:           backendtest.Job,
	} {
		if env[k] != want || !slices.Contains(flags["-e"], k) {
			t.Errorf("%s = %q (passed: %t), want %q", k, env[k], slices.Contains(flags["-e"], k), want)
		}
	}
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}

// The profile is Docker's default plus three rules; any other edit fails here.
func TestSeccompProfileAdditions(t *testing.T) {
	var p map[string]any
	d := json.NewDecoder(bytes.NewReader(seccompProfile))
	d.UseNumber()
	if err := d.Decode(&p); err != nil {
		t.Fatal(err)
	}
	var added []string
	p["syscalls"] = slices.DeleteFunc(p["syscalls"].([]any), func(r any) bool {
		m := r.(map[string]any)
		if c, _ := m["comment"].(string); !strings.HasPrefix(c, "fugaro:") {
			return false
		}
		delete(m, "comment")
		b, _ := json.Marshal(m)
		added = append(added, string(b))
		return true
	})
	want := []string{
		`{"action":"SCMP_ACT_ALLOW","names":["mount"]}`,
		// Every bit outside NEWNS|NEWUSER|NEWPID|NEWNET is zero.
		`{"action":"SCMP_ACT_ALLOW","args":[{"index":0,"op":"SCMP_CMP_MASKED_EQ","value":18446744071830372351}],"names":["unshare"]}`,
		// NEWCGROUP|NEWUTS|NEWIPC are zero.
		`{"action":"SCMP_ACT_ALLOW","args":[{"index":0,"op":"SCMP_CMP_MASKED_EQ","value":234881024}],"names":["clone"]}`,
	}
	if !slices.Equal(added, want) {
		t.Errorf("added rules:\n%s", strings.Join(added, "\n"))
	}
	rest, _ := json.Marshal(p)
	if got := fmt.Sprintf("%x", sha256.Sum256(rest)); got != upstreamSeccompSum {
		t.Errorf("the rest of the profile is %s, not Docker's default", got)
	}
}

func TestLaunchArgvCarriesNoSecret(t *testing.T) {
	f := &fakeDocker{}
	s := launchSpec()
	s.Env = []string{"FUGARO_TICKET=the-ticket", "FUGARO_CREDENTIALS_SERVICE_URL=https://elsewhere"}
	s.SecretEnv = []string{"FUGARO_BUDGET_TOKEN=the-seal"}
	if _, err := newBackend(f).Launch(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	argv := strings.Join(f.calls[0], " ")
	for _, v := range []string{"the-ticket", "the-seal", "https://", "runs"} {
		if strings.Contains(argv, v) {
			t.Errorf("argv carries %q: %s", v, argv)
		}
	}
	if !slices.Contains(f.envs[0], "FUGARO_TICKET=the-ticket") || !slices.Contains(f.envs[0], "FUGARO_BUDGET_TOKEN=the-seal") ||
		slices.Contains(f.envs[0], "FUGARO_CREDENTIALS_SERVICE_URL=https://elsewhere") {
		t.Errorf("env %q", f.envs[0])
	}
}

func TestLaunchRefusals(t *testing.T) {
	for name, change := range map[string]func(*backend.LaunchSpec, *Options, *fakeDocker){
		"docker workflow":    func(s *backend.LaunchSpec, _ *Options, _ *fakeDocker) { s.Docker = true },
		"name the CLI reads": func(s *backend.LaunchSpec, _ *Options, _ *fakeDocker) { s.Env = []string{"DOCKER_HOST=tcp://x"} },
		"proxy":              func(s *backend.LaunchSpec, _ *Options, _ *fakeDocker) { s.Env = []string{"https_proxy=x"} },
		"a platform signal":  func(s *backend.LaunchSpec, _ *Options, _ *fakeDocker) { s.Env = []string{"CLOUD_RUN_EXECUTION=x"} },
		"image by tag":       func(_ *backend.LaunchSpec, o *Options, _ *fakeDocker) { o.Image = "repo/web:latest" },
		"no memory":          func(_ *backend.LaunchSpec, o *Options, _ *fakeDocker) { o.MemoryGiB = 0 },
		"no relay":           func(_ *backend.LaunchSpec, o *Options, _ *fakeDocker) { o.RelayURL = "" },
		"the daemon said no": func(_ *backend.LaunchSpec, _ *Options, f *fakeDocker) { f.runErr = exit(125) },
	} {
		f, s := &fakeDocker{}, launchSpec()
		b := newBackend(f)
		change(&s, &b.o, f)
		if _, err := b.Launch(context.Background(), s); !errors.Is(err, backend.ErrRejected) {
			t.Errorf("%s: %v, want ErrRejected", name, err)
		}
	}
	f := &fakeDocker{runErr: exit(1)}
	if _, err := newBackend(f).Launch(context.Background(), launchSpec()); err == nil || errors.Is(err, backend.ErrRejected) {
		t.Errorf("an unknown failure is ambiguous, got %v", err)
	}
}

func TestAnotherMachineIsNotNotFound(t *testing.T) {
	_, err := newBackend(&fakeDocker{}).Execution(context.Background(), "projects/acme/locations/europe-west1/machines/other/containers/fugaro-1")
	if err == nil || errors.Is(err, backend.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestLogs(t *testing.T) {
	f := &fakeDocker{logs: [2]string{
		`2026-09-27T10:00:02Z {"message":"two","severity":"INFO","run_id":"r"}` + "\n",
		"2026-09-27T10:00:01Z one\n",
	}}
	b := newBackend(f)
	ref, err := b.Launch(context.Background(), launchSpec())
	if err != nil {
		t.Fatal(err)
	}
	for _, follow := range []bool{false, true} {
		var got []string
		err := b.Logs(context.Background(), backend.LogQuery{Execution: ref.Name, Follow: follow}, func(e backend.LogEntry) error {
			got = append(got, e.Message+"/"+e.Severity)
			return nil
		})
		slices.Sort(got)
		if err != nil || !slices.Equal(got, []string{"one/", "two/INFO"}) {
			t.Errorf("follow %t: %q, %v", follow, got, err)
		}
	}
	// Ctrl-C ends a follow as the caller's own cancel, not as a docker fault.
	cctx, cancel := context.WithCancel(context.Background())
	if err := b.Logs(cctx, backend.LogQuery{Execution: ref.Name, Follow: true}, func(backend.LogEntry) error { cancel(); return nil }); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled follow: %v", err)
	}
	stop := errors.New("stop")
	if err := b.Logs(context.Background(), backend.LogQuery{Execution: ref.Name}, func(backend.LogEntry) error { return stop }); !errors.Is(err, stop) {
		t.Errorf("fn's error: %v", err)
	}
}

func TestPullKeepsTheTokenOutOfArgvAndOffDisk(t *testing.T) {
	var argv []string
	var dir, config string
	b := New(Options{Image: "us-east5-docker.pkg.dev/p/r/i@sha256:aa",
		Token: func(context.Context) (string, error) { return "tok-value", nil },
		Run: func(_ context.Context, env []string, stdout, _ io.Writer, args ...string) error {
			argv = append(argv, args...)
			if args[0] == "context" {
				io.WriteString(stdout, "unix:///d.sock\n")
				return nil
			}
			for _, kv := range env {
				if v, ok := strings.CutPrefix(kv, "DOCKER_CONFIG="); ok {
					dir = v
					data, err := os.ReadFile(filepath.Join(v, "config.json"))
					if err != nil {
						return err
					}
					config = string(data)
				}
			}
			if !slices.Contains(env, "DOCKER_HOST=unix:///d.sock") || !slices.Contains(env, "DOCKER_CONTEXT=") {
				t.Errorf("pull env %q", env)
			}
			return nil
		}})
	if err := b.Pull(context.Background()); err != nil {
		t.Fatal(err)
	}
	auth := base64.StdEncoding.EncodeToString([]byte("oauth2accesstoken:tok-value"))
	if !strings.Contains(config, auth) || !strings.Contains(config, "us-east5-docker.pkg.dev") {
		t.Errorf("config %s", config)
	}
	if a := strings.Join(argv, " "); strings.Contains(a, "tok-value") || strings.Contains(a, auth) || slices.Contains(argv, "login") {
		t.Errorf("argv %q", a)
	}
	if _, err := os.Stat(dir); dir == "" || !os.IsNotExist(err) {
		t.Errorf("the pull's config stayed at %q: %v", dir, err)
	}
}

// A run's log outlives its container (#7176), and an expired one is dropped.
func TestKeptLog(t *testing.T) {
	f := &fakeDocker{}
	dir := t.TempDir()
	o := newBackend(f).o
	o.LogDir = dir
	o.Follow = func(_, path string) error {
		return os.WriteFile(path, []byte("2026-09-27T10:00:02Z {\"message\":\"done\"}\n2026-09-27T10:00:01Z started\n"), 0o600)
	}
	old := filepath.Join(dir, "fugaro-old.log")
	if err := os.WriteFile(old, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(old, time.Unix(0, 0), time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}
	b := New(o)
	ref, err := b.Launch(context.Background(), launchSpec())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(old); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the expired log is still there: %v", err)
	}
	if slices.Contains(f.calls[len(f.calls)-1], "--rm") {
		t.Error("the container is removed before its log is read")
	}
	f.running = nil
	var got []string
	err = b.Logs(context.Background(), backend.LogQuery{Execution: ref.Name, Follow: true}, func(e backend.LogEntry) error {
		got = append(got, e.Message)
		return nil
	})
	if err != nil || !slices.Equal(got, []string{"started", "done"}) || !b.HasKeptLog(ref.Name) {
		t.Fatalf("kept log %q, %v", got, err)
	}
}

func TestKeptLogWithNoEntryIsNone(t *testing.T) {
	o := newBackend(&fakeDocker{}).o
	o.LogDir = t.TempDir()
	b := New(o)
	if err := os.WriteFile(b.logPath("fugaro-x"), []byte("Error response from daemon: dead\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if b.HasKeptLog("projects/acme/locations/europe-west1/machines/dimis-mac/containers/fugaro-x") {
		t.Fatal("docker's complaint counts as a log")
	}
}

// A container whose follower is gone is saved and removed at the next launch.
func TestSweepSavesAnAbandonedContainer(t *testing.T) {
	f := &fakeDocker{logs: [2]string{"2026-09-27T10:00:01Z left behind\n", ""}}
	o := newBackend(f).o
	o.LogDir, o.Follow = t.TempDir(), func(string, string) error { return nil }
	b := New(o)
	ref, err := b.Launch(context.Background(), launchSpec())
	if err != nil {
		t.Fatal(err)
	}
	rm := func() int {
		n := 0
		for _, a := range f.calls {
			if a[0] == "rm" {
				n++
			}
		}
		return n
	}
	// A running container, and one its follower still has, are left alone.
	soon := launchSpec()
	soon.RunID = "20260927-100002-abcd"
	f.running[0].State.Status, f.running[0].State.FinishedAt = "exited", time.Now().Format(time.RFC3339Nano)
	if _, err := b.Launch(context.Background(), soon); err != nil || rm() != 0 {
		t.Fatalf("a container that just ended was removed: %v %v", err, f.calls)
	}
	f.running[0].State.FinishedAt = "2026-09-27T10:00:02Z"
	next := launchSpec()
	next.RunID = "20260927-100001-abcd"
	if _, err := b.Launch(context.Background(), next); err != nil {
		t.Fatal(err)
	}
	if !b.HasKeptLog(ref.Name) || rm() != 1 {
		t.Errorf("not saved and removed: %v", f.calls)
	}
}

// A container made and never started is removed, so a retry can take its name.
func TestFailedStartLeavesNoContainer(t *testing.T) {
	f := &fakeDocker{runErr: exit(125)}
	o := newBackend(f).o
	o.LogDir, o.Follow = t.TempDir(), func(string, string) error { return nil }
	f.running = []*inspected{{Name: "/fugaro-" + launchSpec().RunID}}
	f.running[0].State.Status = "created"
	if _, err := New(o).Launch(context.Background(), launchSpec()); err == nil {
		t.Fatal("no error")
	}
	if !slices.ContainsFunc(f.calls, func(a []string) bool { return a[0] == "rm" }) {
		t.Errorf("left behind: %v", f.calls)
	}
}
