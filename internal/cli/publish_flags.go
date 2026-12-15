package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// mergeAll is what a bare --ours or --theirs stores: no config key is spelled
// "*", so it can never be mistaken for a KEY.
const mergeAll = "*"

// mergeSide is one of --ours and --theirs: bare, it settles every conflict of
// a publish; with =KEY, one key, repeatable.
type mergeSide struct {
	name string
	all  bool
	keys []string
}

func (s *mergeSide) String() string { return strings.Join(s.keys, ",") }
func (s *mergeSide) Type() string   { return "KEY" }

func (s *mergeSide) Set(v string) error {
	if v == mergeAll {
		s.all = true
		return nil
	}
	if v == "" {
		return fmt.Errorf("needs a key: --%s=KEY", s.name)
	}
	s.keys = append(s.keys, v)
	return nil
}

// mergeFlags are the publish commands' --ours and --theirs and --message.
type mergeFlags struct {
	ours, theirs mergeSide
	message      string
}

const publishMessageMax = 200

type publishMessageKey struct{}

// withPublishMessage carries a publish's --message to the writes that record
// it as metadata.
func withPublishMessage(ctx context.Context, msg string) context.Context {
	return context.WithValue(ctx, publishMessageKey{}, msg)
}

// plainText reports a rune that must not reach another operator's terminal:
// a control character or a Unicode line or paragraph separator.
func plainText(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }

// metadataValue is v, or "" when it is not printable UTF-8: an odd $USER or
// hostname drops its own key rather than failing every publish.
func metadataValue(v string) string {
	if !utf8.ValidString(v) || strings.IndexFunc(v, plainText) >= 0 {
		return ""
	}
	return v
}

// cleanPublishMessage is --message: one line of at most 200 characters.
func cleanPublishMessage(m string) (string, error) {
	m = strings.TrimSpace(m)
	if strings.ContainsAny(m, "\r\n") {
		return "", errors.New("--message is one line")
	}
	if !utf8.ValidString(m) || strings.IndexFunc(m, plainText) >= 0 {
		return "", errors.New("--message is one line of printable text")
	}
	if utf8.RuneCountInString(m) > publishMessageMax {
		return "", fmt.Errorf("--message is at most %d characters", publishMessageMax)
	}
	return m, nil
}

// publishContext is ctx with the metadata a publish records on the generation
// it writes: who, from where, with which release, and why when given.
func publishContext(ctx context.Context, lc *localcfg.Config) context.Context {
	user := ""
	if lc != nil {
		user = lc.User
	}
	if user == "" {
		user = os.Getenv("USER")
	}
	md := map[string]string{"fugaro-user": metadataValue(user), "fugaro-host": metadataValue(hostName()), "fugaro-version": metadataValue(Version)}
	if m, _ := ctx.Value(publishMessageKey{}).(string); m != "" {
		md["fugaro-message"] = m
	}
	for k, v := range md {
		if v == "" {
			delete(md, k)
		}
	}
	return blobx.WithMetadata(ctx, md)
}

// context is ctx carrying --message, refused when it is not one bounded line.
func (f *mergeFlags) context(ctx context.Context) (context.Context, error) {
	m, err := cleanPublishMessage(f.message)
	if err != nil {
		return ctx, userErr("nothing was published: %v", err)
	}
	return withPublishMessage(ctx, m), nil
}

// addMergeFlags registers --ours, --theirs and --message on a command that
// publishes a layer by merge.
func addMergeFlags(cmd *cobra.Command, f *mergeFlags) {
	cmd.Flags().StringVarP(&f.message, "message", "m", "", "a line saying why, kept with the published generation (at most 200 characters)")
	for _, s := range []struct {
		side  *mergeSide
		name  string
		usage string
	}{
		{&f.ours, "ours", "on a conflict with another publisher, keep your value (bare: every conflict; =KEY: one key, repeatable)"},
		{&f.theirs, "theirs", "on a conflict with another publisher, keep the published value (bare: every conflict; =KEY: one key, repeatable)"},
	} {
		s.side.name = s.name
		cmd.Flags().Var(s.side, s.name, s.usage)
		cmd.Flags().Lookup(s.name).NoOptDefVal = mergeAll
	}
}

// resolution is the flags as configmerge reads them. A side taken twice for
// the same scope is a contradiction, refused rather than settled by order.
func (f *mergeFlags) resolution() (configmerge.Resolution, error) {
	var res configmerge.Resolution
	switch {
	case f.ours.all && f.theirs.all:
		return res, errors.New("--ours and --theirs both settle every conflict: give one")
	case f.ours.all:
		res.All = configmerge.SideOurs
	case f.theirs.all:
		res.All = configmerge.SideTheirs
	}
	for side, keys := range map[configmerge.Side][]string{configmerge.SideOurs: f.ours.keys, configmerge.SideTheirs: f.theirs.keys} {
		for _, k := range keys {
			if res.Keys == nil {
				res.Keys = map[string]configmerge.Side{}
			}
			if prev, ok := res.Keys[k]; ok && prev != side {
				return res, fmt.Errorf("--ours and --theirs both name %s: give one", k)
			}
			res.Keys[k] = side
		}
	}
	return res, nil
}
