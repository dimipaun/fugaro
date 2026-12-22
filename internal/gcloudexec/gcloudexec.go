// Package gcloudexec is the one way Fugaro runs a gcloud child: never a prompt,
// never a terminal to wait on. What gcloud prints is returned, never logged,
// printed or written to a file: it may be a credential.
package gcloudexec

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Bin is the binary every child runs.
const Bin = "gcloud"

// timeout bounds a child whose caller set no deadline.
const timeout = 60 * time.Second

// ErrReauth is gcloud refusing because its login has expired. It carries none
// of gcloud's words.
var ErrReauth = errors.New("gcloud login expired: run gcloud auth login")

// Run runs gcloud with args. On a failure it returns gcloud's first stderr
// line, which the caller may fold into its error or drop.
func Run(ctx context.Context, args ...string) (stdout []byte, stderrLine string, err error) {
	cmd, _, cancel := command(ctx, args...)
	defer cancel()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return out, "", nil
	}
	words := strings.ToLower(stderr.String())
	if strings.Contains(words, "reauthentication") || strings.Contains(words, "invalid_grant") {
		return nil, "", ErrReauth
	}
	line, _, _ := strings.Cut(strings.TrimSpace(stderr.String()), "\n")
	return nil, strings.TrimSpace(line), err
}

func command(ctx context.Context, args ...string) (*exec.Cmd, context.Context, context.CancelFunc) {
	cancel := context.CancelFunc(func() {})
	if _, ok := ctx.Deadline(); !ok {
		ctx, cancel = context.WithTimeout(ctx, timeout)
	}
	cmd := exec.CommandContext(ctx, Bin, args...)
	// Appended last, so they win over the operator's own settings.
	cmd.Env = append(cmd.Environ(),
		"CLOUDSDK_CORE_DISABLE_PROMPTS=1",
		"CLOUDSDK_CORE_SHOULD_PROMPT_TO_ENABLE_API=false")
	// Stdin stays nil (/dev/null). A new session has no controlling terminal,
	// which is where gcloud would otherwise ask for a password.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	// A leaked descendant holding the output pipe must not hang us.
	cmd.WaitDelay = 5 * time.Second
	return cmd, ctx, cancel
}
