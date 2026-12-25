package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/configmerge"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

const (
	configHistoryVersion = 1
	historyDefaultLimit  = 20
)

// configHistoryDoc is `config history --json`.
type configHistoryDoc struct {
	Version   int               `json:"version"`
	Project   string            `json:"project"`
	Documents []historyDocument `json:"documents"`
}

type historyDocument struct {
	Document string `json:"document"`
	// Generations is empty with a Note when the bucket keeps none.
	Generations []historyEntry `json:"generations"`
	Note        string         `json:"note,omitempty"`
}

// historyEntry carries the publishing machine's claims (user, host, version,
// message), never proof: anyone who can write the bucket can set them.
type historyEntry struct {
	Generation string `json:"generation"`
	Time       string `json:"time"`
	User       string `json:"user"`
	Host       string `json:"host"`
	Version    string `json:"fugaro_version"`
	Message    string `json:"message"`
	Summary    string `json:"summary"`
}

func newConfigHistoryCmd() *cobra.Command {
	var only string
	var limit int
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "history",
		Short: "List the published generations of the repo settings and project config, newest first",
		Long: "List each published generation with its time, the user, host and Fugaro version the publisher recorded, " +
			"its message, and the keys it changed. User and host are the publishing machine's claims, not an audit trail. " +
			"Nothing is written.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if limit < 1 {
				return userErr("--limit is at least 1")
			}
			ctx := cmd.Context()
			s, err := openCfgSession(ctx, only)
			if err != nil {
				return err
			}
			s.warn = cmd.ErrOrStderr()
			defer s.b.Close()
			doc := configHistoryDoc{Version: configHistoryVersion, Project: s.lc.Name, Documents: []historyDocument{}}
			for _, d := range s.docs(only) {
				hd, err := s.history(ctx, d, limit)
				if err != nil {
					return err
				}
				doc.Documents = append(doc.Documents, hd)
			}
			w := cmd.OutOrStdout()
			if asJSON {
				enc := json.NewEncoder(w)
				enc.SetIndent("", "  ")
				return enc.Encode(doc)
			}
			for _, hd := range doc.Documents {
				if hd.Note != "" {
					fmt.Fprintf(w, "%s: %s\n", hd.Document, hd.Note)
					continue
				}
				fmt.Fprintf(w, "%s:\n", hd.Document)
				for _, e := range hd.Generations {
					fmt.Fprintf(w, "  %s  %s  %s\n", e.Generation, e.Time, e.words())
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&only, "document", "", "only this document: layer or project")
	cmd.Flags().IntVar(&limit, "limit", historyDefaultLimit, "show at most this many generations")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print the answer as a JSON document")
	return cmd
}

func (e historyEntry) words() string {
	who := "-"
	if e.User != "" || e.Host != "" {
		who = e.User + "@" + e.Host
	}
	parts := []string{who}
	if e.Version != "" {
		parts = append(parts, "v"+e.Version)
	}
	parts = append(parts, e.Summary)
	if e.Message != "" {
		parts = append(parts, strconv.Quote(e.Message))
	}
	return strings.Join(parts, "  ")
}

// history lists d's generations. The bucket's metadata is unvalidated text, so
// every value passes Printable; the summary names keys only, never values, and
// a generation that cannot be read or parsed says so instead of being quoted.
func (s *cfgSession) history(ctx context.Context, d *cfgDoc, limit int) (historyDocument, error) {
	hd := historyDocument{Document: d.name, Generations: []historyEntry{}}
	vs, err := s.b.ListVersions(ctx, d.key)
	switch {
	case errors.Is(err, blobx.ErrNoGenerations):
		hd.Note = "the runs bucket keeps no object generations: there is no history"
		return hd, nil
	case err != nil:
		return hd, bucketErr("gs://"+s.anchor.Bucket, "listing "+d.key, err)
	case len(vs) == 0:
		hd.Note = "not published yet"
		return hd, nil
	}
	// One generation past the limit is read only to summarise the last one shown.
	read := vs
	if len(read) > limit+1 {
		read = read[:limit+1]
	}
	data := make([][]byte, len(read))
	have := make([]bool, len(read))
	for i, v := range read {
		b, err := cfgReadGeneration(ctx, s.b, d.key, v.Generation)
		if err == nil {
			data[i], have[i] = b, true
		}
	}
	shown := read
	if len(shown) > limit {
		shown = shown[:limit]
	}
	for i, v := range shown {
		md := v.Metadata
		e := historyEntry{
			Generation: strconv.FormatInt(v.Generation, 10),
			Time:       v.Updated.UTC().Format("2006-01-02T15:04:05Z"),
			User:       pluginwire.Printable(md["fugaro-user"]),
			Host:       pluginwire.Printable(md["fugaro-host"]),
			Version:    pluginwire.Printable(md["fugaro-version"]),
			Message:    pluginwire.Printable(md["fugaro-message"]),
		}
		switch {
		case !have[i]:
			e.Summary = "(content unavailable)"
		case i+1 >= len(read):
			e.Summary = "first generation"
		case !have[i+1]:
			e.Summary = "(earlier content unavailable)"
		default:
			e.Summary = summariseChange(data[i+1], data[i])
		}
		hd.Generations = append(hd.Generations, e)
	}
	return hd, nil
}

// summariseChange names the keys that differ, at most five.
func summariseChange(older, newer []byte) string {
	changes, err := configmerge.Diff(older, newer)
	if err != nil {
		return "(not readable)"
	}
	if len(changes) == 0 {
		return "no key changed"
	}
	keys := make([]string, len(changes))
	for i, c := range changes {
		keys[i] = pluginwire.Printable(c.ShownKey())
	}
	return "changed " + conflictKeys(keys)
}
