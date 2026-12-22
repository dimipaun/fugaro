// Package gcloudexec runs every gcloud child Fugaro starts, so that none of
// them can wait on a person.
//
// What gcloud prints may be a credential: nothing here logs or stores it.
package gcloudexec

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// Bin is the binary that is run.
const Bin = "gcloud"

// deadline bounds a child whose caller set no deadline of its own.
const deadline = 60 * time.Second

// ErrReauth is a gcloud login that only `gcloud auth login` can renew.
var ErrReauth = errors.New("gcloud login expired")

// Run runs gcloud with args. stderrLine is the first non-blank line of its
// stderr when it fails; a re-authentication failure is ErrReauth alone, with
// none of gcloud's text.
func Run(ctx context.Context, args ...string) (stdout []byte, stderrLine string, err error) {
	cmd, _, cancel := command(ctx, args...)
	defer cancel()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err = cmd.Output()
	if err == nil {
		return stdout, "", nil
	}
	// "Reauthentication failed", "Reauthentication required", "reauth related
	// error (invalid_rapt)"; a revoked login says "invalid_grant" and names the
	// login command instead.
	said := strings.ToLower(stderr.String())
	if strings.Contains(said, "reauth") || strings.Contains(said, "invalid_grant") && strings.Contains(said, "gcloud auth login") {
		return nil, "", ErrReauth
	}
	line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
	return nil, strings.TrimSpace(line), err
}

// command builds the child. Its stdin stays nil, which is the null device.
func command(ctx context.Context, args ...string) (*exec.Cmd, context.Context, context.CancelFunc) {
	cancel := context.CancelFunc(func() {})
	if _, ok := ctx.Deadline(); !ok {
		ctx, cancel = context.WithTimeout(ctx, deadline)
	}
	cmd := exec.CommandContext(ctx, Bin, args...)
	// A leaked descendant holding the output pipe must not hang us.
	cmd.WaitDelay = 5 * time.Second
	// Appended last, so they win over the operator's own environment.
	cmd.Env = append(cmd.Environ(), "CLOUDSDK_CORE_DISABLE_PROMPTS=1", "CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false")
	// gcloud's re-authentication reads the controlling terminal, not stdin.
	detach(cmd)
	return cmd, ctx, cancel
}
