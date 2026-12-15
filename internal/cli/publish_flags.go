package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/configmerge"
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

// mergeFlags are the publish commands' --ours and --theirs.
type mergeFlags struct{ ours, theirs mergeSide }

// addMergeFlags registers --ours and --theirs on a command that publishes a
// layer by merge.
func addMergeFlags(cmd *cobra.Command, f *mergeFlags) {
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
