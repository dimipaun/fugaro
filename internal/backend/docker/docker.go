// Package docker implements the backend seam on the launching machine's own
// Docker daemon, over the docker CLI (D4526). One run is one container,
// removed when it ends, so an execution is then forgotten.
package docker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/googlecred"
)

var _ backend.Backend = (*Backend)(nil)

const (
	runLabel       = "fugaro.run"
	executionLabel = "fugaro.execution"
	credsURLEnv    = "FUGARO_CREDENTIALS_SERVICE_URL"
	// askTimeout bounds a question to the daemon, which may hang while it starts.
	askTimeout = 15 * time.Second
)

// Runner runs the docker CLI with env added to its own environment.
type Runner func(ctx context.Context, env []string, stdout, stderr io.Writer, args ...string) error

func dockerCLI(ctx context.Context, env []string, stdout, stderr io.Writer, args ...string) error {
	cmd := exec.CommandContext(ctx, "docker", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.WaitDelay = 5 * time.Second
	return cmd.Run()
}

// Options configure a Backend. Image, CPU, MemoryGiB, JobEnv and RelayURL are
// what a launch needs; reading needs none of them.
type Options struct {
	GCPProject, Region, FugaroProject string
	// Machine is this machine's name in an execution name, [a-z0-9-].
	Machine string
	// Image is the workflow's x86 image by digest.
	Image string
	// Platform is Image's; "" is linux/amd64.
	Platform  string
	CPU       float64
	MemoryGiB float64
	// JobEnv is the deployed job's plain environment, as batch.Options.JobEnv.
	JobEnv map[string]string
	// RelayURL is the container's way to the credentials service.
	RelayURL string
	// Run is the docker CLI; nil means the one on PATH.
	Run Runner
	// Token is the person's access token for an Artifact Registry pull; nil is
	// their Application Default Credentials.
	Token func(context.Context) (string, error)
	// LogDir is where runs' logs are kept past their containers; "" keeps none.
	LogDir string
	// Follow writes a container's log to a file; nil with a nil Run is the
	// docker CLI's own, detached.
	Follow func(container, path string) error
	// Warnf says a launch could not keep its log; nil says nothing.
	Warnf func(format string, args ...any)
}

// Backend runs executions on the local Docker daemon.
type Backend struct {
	o     Options
	codec backend.Codec

	mu sync.Mutex
	// cancelled is what this process stopped: the container is removed, so
	// the daemon can no longer say how it ended.
	cancelled map[string]backend.Execution
}

// New returns a Backend.
func New(o Options) *Backend {
	if o.Run == nil {
		o.Run = dockerCLI
		if o.Follow == nil {
			o.Follow = followLog
		}
	}
	return &Backend{o: o, codec: backend.DockerLocalCodec(), cancelled: map[string]backend.Execution{}}
}

// Codec is the docker-local name codec.
func (b *Backend) Codec() backend.Codec { return b.codec }

// LongestTaskTimeout is zero: there is no deployed job, and the runner keeps
// its own time.
func (b *Backend) LongestTaskTimeout(context.Context) (time.Duration, error) { return 0, nil }

// docker runs one command and returns its stdout; its error carries stderr's
// first line.
func (b *Backend) docker(ctx context.Context, env []string, args ...string) ([]byte, error) {
	var stdout, stderr bytes.Buffer
	err := b.o.Run(ctx, env, &stdout, &stderr, args...)
	if err != nil {
		why, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
		err = fmt.Errorf("docker %s: %w: %s", args[0], err, why)
	}
	return stdout.Bytes(), err
}

func (b *Backend) platform() string {
	if b.o.Platform == "" {
		return "linux/amd64"
	}
	return b.o.Platform
}

// Desktop reports whether the daemon is Docker Desktop (D4538).
func (b *Backend) Desktop(ctx context.Context) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	out, err := b.docker(ctx, nil, "info", "--format", "{{.OperatingSystem}}")
	return strings.TrimSpace(string(out)) == "Docker Desktop", err
}

// Pull fetches Options.Image, so a launch learns it cannot before it asks for
// anything.
//
// An Artifact Registry image is pulled as the person, from a config of this
// pull's own: their docker config is neither read for it nor written.
func (b *Backend) Pull(ctx context.Context) error {
	var env []string
	if host, _, ok := strings.Cut(b.o.Image, "/"); ok && strings.HasSuffix(host, "-docker.pkg.dev") {
		dir, err := os.MkdirTemp("", "fugaro-pull-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(dir)
		if env, err = b.pullAs(ctx, dir, host); err != nil {
			return err
		}
	}
	_, err := b.docker(ctx, env, "pull", "--quiet", "--platform", b.platform(), b.o.Image)
	return err
}

// pullAs writes host's credential into dir and answers the environment that
// makes docker read it, on the daemon the person's context names.
func (b *Backend) pullAs(ctx context.Context, dir, host string) ([]string, error) {
	daemon, err := b.docker(ctx, nil, "context", "inspect", "--format", "{{.Endpoints.docker.Host}}")
	if err != nil {
		return nil, err
	}
	token := b.o.Token
	if token == nil {
		token = b.personToken
	}
	tok, err := token(ctx)
	if err != nil {
		return nil, fmt.Errorf("no registry token (run gcloud auth application-default login): %w", err)
	}
	config, err := json.Marshal(map[string]any{"auths": map[string]any{
		host: map[string]string{"auth": base64.StdEncoding.EncodeToString([]byte("oauth2accesstoken:" + tok))}}})
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), config, 0o600); err != nil {
		return nil, err
	}
	// The temporary config holds no contexts, so the daemon is named outright.
	return []string{"DOCKER_CONFIG=" + dir, "DOCKER_HOST=" + strings.TrimSpace(string(daemon)), "DOCKER_CONTEXT="}, nil
}

func (b *Backend) personToken(ctx context.Context) (string, error) {
	src, err := googlecred.TokenSource(ctx, b.o.GCPProject, "https://www.googleapis.com/auth/cloud-platform")
	if err != nil {
		return "", err
	}
	t, err := src.Token()
	if err != nil {
		return "", err
	}
	return t.AccessToken, nil
}

// Launch starts the run's container. Every variable travels by name (-e NAME)
// with its value in the docker CLI's own environment, so no value is in argv.
func (b *Backend) Launch(ctx context.Context, spec backend.LaunchSpec) (backend.ExecutionRef, error) {
	reject := func(err error) (backend.ExecutionRef, error) {
		return backend.ExecutionRef{}, fmt.Errorf("launching %s locally: %w, so nothing was started: %w", spec.RunID, err, backend.ErrRejected)
	}
	full := b.codec.Format(backend.ExecID{GCPProject: b.o.GCPProject, Region: b.o.Region, Job: b.o.Machine, Name: "fugaro-" + spec.RunID})
	if _, err := b.codec.ParseInRegion(full, b.o.Region); err != nil {
		return reject(err)
	}
	switch {
	case spec.Docker:
		return reject(errors.New("a docker: true workflow runs in the cloud: this machine's Docker socket is never mounted"))
	case !strings.Contains(b.o.Image, "@sha256:"):
		return reject(fmt.Errorf("the image %q is not named by digest", b.o.Image))
	case b.o.CPU <= 0 || b.o.MemoryGiB <= 0:
		return reject(errors.New("the workflow's cpu and memory are required"))
	case b.o.RelayURL == "":
		return reject(errors.New("there is no relay to the credentials service"))
	}
	env, err := b.environment(spec, full)
	if err != nil {
		return reject(err)
	}
	profile, err := writeSeccompProfile()
	if err != nil {
		return reject(fmt.Errorf("writing the seccomp profile: %w", err))
	}
	defer os.Remove(profile)
	b.sweep(ctx)
	run := spec.Repo.Slug + "/" + spec.RunID
	_, id, _ := strings.Cut(full, "/containers/")
	args := []string{
		"run", "-d", "--name", id,
		"--label", runLabel + "=" + run, "--label", executionLabel + "=" + full,
		"--memory", strconv.FormatInt(int64(b.o.MemoryGiB*(1<<30)), 10),
		"--cpus", strconv.FormatFloat(b.o.CPU, 'f', -1, 64),
		"--platform", b.platform(),
		// Not left to the image: with /proc unmasked, uid 0 could write
		// /proc/sys/kernel/core_pattern even with no capability.
		"--user", "1000:1000",
		// What the in-container fence needs and no more (F5): the profile
		// adds its syscalls to Docker's default, and systempaths lets it mount
		// a fresh /proc.
		"--cap-drop", "ALL",
		"--security-opt", "no-new-privileges",
		"--security-opt", "seccomp=" + profile,
		"--security-opt", "systempaths=unconfined",
	}
	// A kept log's follower removes the container once it has read it.
	if !b.keeps() {
		args = append(args, "--rm")
	}
	var values []string
	for _, name := range slices.Sorted(maps.Keys(env)) {
		args = append(args, "-e", name)
		values = append(values, name+"="+env[name])
	}
	if _, err := b.docker(ctx, values, append(args, b.o.Image)...); err != nil {
		b.removeUnstarted(ctx, id)
		// 125 is the CLI's own refusal; anything else may have started it.
		var ee interface{ ExitCode() int }
		if ctx.Err() == nil && (errors.Is(err, exec.ErrNotFound) || errors.As(err, &ee) && ee.ExitCode() == 125) {
			return reject(err)
		}
		return backend.ExecutionRef{}, fmt.Errorf("launching %s locally (the run may have started): %w", spec.RunID, err)
	}
	if err := b.keepLog(id); err != nil && b.o.Warnf != nil {
		b.o.Warnf("the run's log is not being copied: %v", err)
	}
	return backend.ExecutionRef{Name: full, Job: b.o.Machine}, nil
}

// removeUnstarted removes a container that was made and never started, which
// --rm did itself: it would block a retry by its name.
func (b *Backend) removeUnstarted(ctx context.Context, container string) {
	if !b.keeps() {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askTimeout)
	defer cancel()
	if cs, _ := b.inspect(ctx, container); len(cs) == 1 && cs[0].State.Status == "created" {
		_, _ = b.docker(ctx, nil, "rm", "-v", container)
	}
}

// environment is the run's variables: the deployed job's, this launch's own,
// and the launcher's entries, as batch's jobVariables builds them.
func (b *Backend) environment(spec backend.LaunchSpec, full string) (map[string]string, error) {
	vars := map[string]string{
		"FUGARO_PROJECT":     b.o.FugaroProject,
		"FUGARO_GCP_PROJECT": b.o.GCPProject,
		"FUGARO_REGION":      b.o.Region,
	}
	maps.Copy(vars, b.o.JobEnv)
	vars["FUGARO_RUN"] = spec.Repo.Slug + "/" + spec.RunID
	vars[backend.BackendEnv] = backend.DockerLocal
	vars[backend.DeployedJobEnv] = spec.Job
	vars[backend.LocalExecutionEnv] = full
	// Another platform's signal would outrank docker-local's inside the run.
	reserved := []string{"CLOUD_RUN_JOB", "CLOUD_RUN_EXECUTION", "BATCH_TASK_INDEX", "BATCH_TASK_COUNT", backend.ImageNameEnv, backend.LegacyImageEntryEnv}
	for _, kv := range spec.Env {
		name, _, _ := strings.Cut(kv, "=")
		if _, ok := b.o.JobEnv[name]; ok && name != backend.BackendEnv {
			delete(vars, name)
		}
	}
	for name := range vars {
		// A switched repository's launch names the service itself; the relay
		// replaces it below.
		if name != credsURLEnv {
			reserved = append(reserved, name)
		}
	}
	extra, err := backend.LaunchEnv(spec, backend.ReservedEnvNames(reserved...)...)
	if err != nil {
		return nil, err
	}
	for _, kv := range extra {
		vars[kv.Name] = kv.Value
	}
	vars[credsURLEnv] = b.o.RelayURL
	for name := range vars {
		if readByDockerCLI(name) {
			return nil, fmt.Errorf("the variable %s would change the docker command itself", name)
		}
	}
	return vars, nil
}

func readByDockerCLI(name string) bool {
	u := strings.ToUpper(name)
	return u == "PATH" || u == "HOME" || u == "SSH_AUTH_SOCK" || strings.HasPrefix(u, "DOCKER_") || strings.HasPrefix(u, "XDG_") || strings.HasSuffix(u, "_PROXY")
}

// inspected is what `docker inspect` says of a container, as far as it is read.
type inspected struct {
	Name, Created string
	Config        struct{ Labels map[string]string }
	HostConfig    struct{ Memory, NanoCpus int64 }
	State         struct {
		Status                string
		ExitCode              int
		StartedAt, FinishedAt string
	}
}

// containers are the Fugaro containers on this machine, running ones only
// unless all.
func (b *Backend) containers(ctx context.Context, all bool) ([]inspected, error) {
	args := []string{"ps", "--filter", "label=" + runLabel, "--format", "{{.Names}}"}
	if all {
		args = append(args, "-a")
	}
	out, err := b.docker(ctx, nil, args...)
	if err != nil {
		return nil, err
	}
	return b.inspect(ctx, strings.Fields(string(out))...)
}

// inspect reads the named containers; one that is gone is left out.
func (b *Backend) inspect(ctx context.Context, names ...string) ([]inspected, error) {
	if len(names) == 0 {
		return nil, nil
	}
	out, err := b.docker(ctx, nil, append([]string{"inspect", "--type", "container"}, names...)...)
	if err != nil && !noSuchContainer(err) {
		return nil, err
	}
	var cs []inspected
	if err := json.Unmarshal(out, &cs); err != nil {
		return nil, fmt.Errorf("docker inspect: %w", err)
	}
	return cs, nil
}

func noSuchContainer(err error) bool {
	why := strings.ToLower(err.Error())
	return strings.Contains(why, "no such container") || strings.Contains(why, "no such object")
}

// execution is c as the seam reports it; false for a container that is not a
// run of this installation.
func (b *Backend) execution(c inspected) (backend.Execution, bool) {
	id, err := b.codec.ParseInRegion(c.Config.Labels[executionLabel], b.o.Region)
	if err != nil || id.GCPProject != b.o.GCPProject {
		return backend.Execution{}, false
	}
	// A zero time is docker's "not yet".
	at := func(s string) time.Time {
		t, _ := time.Parse(time.RFC3339Nano, s)
		return t
	}
	e := backend.Execution{
		Name: b.codec.Format(id), Job: id.Job, Region: id.Region, Run: c.Config.Labels[runLabel],
		Created: at(c.Created), Started: at(c.State.StartedAt), Completed: at(c.State.FinishedAt),
		CPU: float64(c.HostConfig.NanoCpus) / 1e9, MemoryGiB: float64(c.HostConfig.Memory) / (1 << 30),
	}
	switch c.State.Status {
	case "created":
		e.State = backend.StatePending
	case "running", "paused", "restarting":
		e.State = backend.StateRunning
	default:
		e.State = backend.StateFailed
		if c.State.ExitCode == 0 {
			e.State = backend.StateSucceeded
		}
	}
	return e, true
}

// Execution reads one run of this machine. Another machine's is an error that
// is not ErrNotFound: this daemon cannot say it ended.
func (b *Backend) Execution(ctx context.Context, name string) (backend.Execution, error) {
	id, err := b.codec.ParseInRegion(name, b.o.Region)
	if err != nil {
		return backend.Execution{}, err
	}
	if id.GCPProject != b.o.GCPProject || id.Job != b.o.Machine {
		return backend.Execution{}, fmt.Errorf("run %s is not on this machine (%s)", name, b.o.Machine)
	}
	// What this process stopped stays cancelled: its container may still be
	// there, exited, until its log is copied.
	b.mu.Lock()
	e, stopped := b.cancelled[name]
	b.mu.Unlock()
	if stopped {
		return e, nil
	}
	cs, err := b.inspect(ctx, id.Name)
	if err != nil {
		return backend.Execution{}, err
	}
	for _, c := range cs {
		if e, ok := b.execution(c); ok && e.Name == name {
			return e, nil
		}
	}
	return backend.Execution{}, fmt.Errorf("local run %s: %w", name, backend.ErrNotFound)
}

// List returns this machine's runs, newest first.
func (b *Backend) List(ctx context.Context, f backend.ListFilter) ([]backend.Execution, error) {
	cs, err := b.containers(ctx, true)
	if err != nil {
		return nil, err
	}
	var out []backend.Execution
	for _, c := range cs {
		e, ok := b.execution(c)
		if !ok || len(f.Jobs) > 0 && !slices.Contains(f.Jobs, e.Job) || e.Created.Before(f.Since) || f.ActiveOnly && e.State.Terminal() {
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, z backend.Execution) int { return z.Created.Compare(a.Created) })
	return out, nil
}

// Cancel stops the run's container.
func (b *Backend) Cancel(ctx context.Context, name string) error {
	e, err := b.Execution(ctx, name)
	if err != nil || e.State.Terminal() {
		return err
	}
	_, container, _ := strings.Cut(name, "/containers/")
	if _, err := b.docker(ctx, nil, "stop", container); err != nil && !noSuchContainer(err) {
		return err
	}
	e.State, e.Completed = backend.StateCancelled, time.Now()
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cancelled[name] = e
	return nil
}

// Logs reads `docker logs`, or the kept log once the container is gone. A
// follow is the daemon's own stream and not a poll.
func (b *Backend) Logs(ctx context.Context, q backend.LogQuery, fn func(backend.LogEntry) error) error {
	_, container, _ := strings.Cut(q.Execution, "/containers/")
	if _, err := b.Execution(ctx, q.Execution); errors.Is(err, backend.ErrNotFound) {
		kept, kerr := b.keptLog(container)
		if kerr != nil {
			return err
		}
		for _, e := range kept {
			if err := fn(e); err != nil {
				return err
			}
		}
		return nil
	} else if err != nil {
		return err
	}
	args := []string{"logs", "--timestamps"}
	if !q.Since.IsZero() {
		args = append(args, "--since", q.Since.UTC().Format(time.RFC3339Nano))
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var (
		mu     sync.Mutex
		held   []backend.LogEntry
		failed error
		errOut string
	)
	emit := func(e backend.LogEntry) {
		if failed != nil {
			return
		}
		if failed = fn(e); failed != nil {
			cancel()
		}
	}
	if q.Follow {
		args = append(args, "--follow")
	}
	line := func(s string) {
		mu.Lock()
		defer mu.Unlock()
		e, ok := logEntry(s)
		switch {
		case !ok:
			errOut = s // the CLI's own words carry no timestamp
		case q.Follow:
			emit(e)
		default:
			held = append(held, e)
		}
	}
	stdout, stderr := &lines{fn: line}, &lines{fn: line}
	err := b.o.Run(ctx, nil, stdout, stderr, append(args, container)...)
	stdout.flush()
	stderr.flush()
	// The two streams arrive apart; a read that is not followed is put in order.
	slices.SortStableFunc(held, func(a, z backend.LogEntry) int { return a.Time.Compare(z.Time) })
	for _, e := range held {
		emit(e)
	}
	if failed != nil {
		return failed
	}
	// Ctrl-C kills the CLI, which is the caller's own end and not a docker fault.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return fmt.Errorf("docker logs: %w: %s", err, errOut)
	}
	return nil
}

// lines calls fn for each line written to it.
type lines struct {
	buf []byte
	fn  func(string)
}

func (l *lines) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		l.fn(string(l.buf[:i]))
		l.buf = l.buf[i+1:]
	}
}

func (l *lines) flush() {
	if len(l.buf) > 0 {
		l.fn(string(l.buf))
		l.buf = nil
	}
}

// logEntry reads one `docker logs --timestamps` line.
func logEntry(s string) (backend.LogEntry, bool) {
	stamp, text, _ := strings.Cut(s, " ")
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		return backend.LogEntry{}, false
	}
	e := backend.LogEntry{Time: t, InsertID: s, Message: text}
	if json.Unmarshal([]byte(text), &e.Fields) == nil {
		if m, ok := e.Fields["message"].(string); ok {
			e.Message = m
		}
		e.Severity, _ = e.Fields["severity"].(string)
	}
	return e, true
}
