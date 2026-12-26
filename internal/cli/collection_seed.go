package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/routing"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// seededBlock is a block a publish takes whole from the file that states it:
// the first entry written into a file with no such block would replace every
// published one, so an edit of one entry starts from the published block.
type seededBlock struct {
	stated    func(*localcfg.Config) bool
	published func(*projectpolicy.Policy) any
}

var seededBlocks = map[string]seededBlock{
	"binaries": {
		func(lc *localcfg.Config) bool { return lc.Binaries != nil },
		func(p *projectpolicy.Policy) any { return p.Binaries },
	},
	"budget.allowed_models": {
		func(lc *localcfg.Config) bool { return lc.Budget != nil && lc.Budget.AllowedModels != nil },
		func(p *projectpolicy.Policy) any { return p.Budget.AllowedModels },
	},
	// The two maps are converted because their own JSON escapes the keys for
	// the database.
	"clone_urls": {
		func(lc *localcfg.Config) bool { return lc.CloneURLs != nil },
		func(p *projectpolicy.Policy) any { return map[string]string(p.CloneURLs) },
	},
	"followup": {
		func(lc *localcfg.Config) bool { return lc.Followup != nil },
		func(p *projectpolicy.Policy) any { return p.Followup },
	},
	// A block that states no list publishes as nobody, so an edit of the list
	// starts from the published one.
	"followup.trusted": {
		func(lc *localcfg.Config) bool { return lc.Followup != nil && lc.Followup.Trusted != nil },
		func(p *projectpolicy.Policy) any {
			if p.Followup == nil {
				return nil
			}
			return p.Followup.Trusted
		},
	},
	"model_prices": {
		func(lc *localcfg.Config) bool { return lc.ModelPrices != nil },
		func(p *projectpolicy.Policy) any { return map[string]projectpolicy.Price(p.Prices) },
	},
	"pause.on_exhausted": {
		func(lc *localcfg.Config) bool { return lc.Pause != nil && len(lc.Pause.OnExhausted) > 0 },
		func(p *projectpolicy.Policy) any {
			if p.Pause == nil {
				return nil
			}
			return p.Pause.OnExhausted
		},
	},
	rigorFloorKey: {
		func(lc *localcfg.Config) bool { return lc.ReviewFloor != nil },
		func(p *projectpolicy.Policy) any { return p.ReviewFloor },
	},
	"verifier_accounts": {
		func(lc *localcfg.Config) bool { return lc.VerifierAccounts != nil },
		func(p *projectpolicy.Policy) any { return p.VerifierAccounts },
	},
}

// seedPublished is doc with the published block at key written in, and that
// document's own config, when doc states no such block. A policy that cannot be
// read is refused: an edit made blind is the one that drops entries.
func seedPublished(ctx context.Context, lc *localcfg.Config, path string, doc []byte, key string) ([]byte, *localcfg.Config, error) {
	parsed, err := localcfg.Parse(doc)
	if err != nil {
		return nil, nil, userErr("%s: %v", path, err)
	}
	block := seededBlocks[key]
	if block.stated(parsed) {
		return doc, parsed, nil
	}
	node, _, err := projectPolicyRead(ctx, lc)
	if err != nil {
		return nil, nil, remote(policyReadErr(err))
	}
	if node == nil {
		return doc, parsed, nil
	}
	raw, err := json.Marshal(block.published(node))
	if err != nil {
		return nil, nil, err
	}
	var tree yaml.Node
	if err := yaml.Unmarshal(raw, &tree); err != nil {
		return nil, nil, err
	}
	seeded, err := spliceValue(doc, strings.Split(key, "."), tree.Content[0])
	if err != nil {
		if refusal, ok := modelsSpliceRefusal(path, err); ok {
			return nil, nil, refusal
		}
		return nil, nil, err
	}
	if parsed, err = modelsReparseLocal(path, seeded); err != nil {
		return nil, nil, err
	}
	return seeded, parsed, nil
}

// keepAllowList is next with the published budget.allowed_models written in when
// the edit changed something: publishing a file with no list allows every model.
func keepAllowList(ctx context.Context, lc *localcfg.Config, path string, old, next []byte) ([]byte, error) {
	if !yamledit.Changed(old, next) {
		return next, nil
	}
	next, _, err := seedPublished(ctx, lc, path, next, "budget.allowed_models")
	return next, err
}

// spliceValue writes v at path leaf by leaf, through the editor that keeps the
// rest of the file as it is. A null and an empty collection write nothing.
func spliceValue(doc []byte, path []string, v *yaml.Node) ([]byte, error) {
	var err error
	switch v.Kind {
	case yaml.MappingNode:
		for i := 0; i+1 < len(v.Content); i += 2 {
			at := append(append([]string{}, path...), v.Content[i].Value)
			if doc, err = spliceValue(doc, at, v.Content[i+1]); err != nil {
				return nil, err
			}
		}
		return doc, nil
	case yaml.SequenceNode:
		for _, item := range v.Content {
			if doc, err = yamledit.AddListItem(doc, path, item.Value); err != nil {
				return nil, err
			}
		}
		return doc, nil
	}
	if v.Tag == "!!null" {
		return doc, nil
	}
	return yamledit.SetScalar(doc, path, v.Value)
}

// seedRouting is lc with the published routing table when lc states none, and
// with the published pools and credentials its entries name. The admit lists are
// left out: every publish writes them.
func seedRouting(ctx context.Context, lc *localcfg.Config) (*localcfg.Config, error) {
	if len(lc.ModelRouting) > 0 {
		return withPublishedPools(ctx, lc)
	}
	node, _, err := projectPolicyRead(ctx, lc)
	if err != nil {
		return nil, remote(policyReadErr(err))
	}
	if node == nil || node.ModelRouting == nil || len(node.ModelRouting.Entries) == 0 {
		return lc, nil
	}
	out := *lc
	out.ModelRouting = routing.Table(admitChainSources(node.ModelRouting.Entries, nil))
	out.Credentials = publishedCraftCredentials(lc, node)
	out.Pools, _ = publishedCraftPools(lc, node, out.Credentials)
	return &out, nil
}

// withPublishedPools is lc with the published pools and credentials when its
// table names a pool the file does not declare: a publish keeps them, so the
// table is judged with them.
func withPublishedPools(ctx context.Context, lc *localcfg.Config) (*localcfg.Config, error) {
	missing := false
	for _, e := range lc.ModelRouting {
		for _, src := range e.Chain {
			missing = missing || src.Pool != "" && !slices.ContainsFunc(lc.Pools, func(p config.Pool) bool { return p.Name == src.Pool })
		}
	}
	if !missing {
		return lc, nil
	}
	node, _, err := projectPolicyRead(ctx, lc)
	if err != nil {
		return nil, remote(policyReadErr(err))
	}
	if node == nil {
		return lc, nil
	}
	out := *lc
	out.Credentials = publishedCraftCredentials(lc, node)
	out.Pools, _ = publishedCraftPools(lc, node, out.Credentials)
	return &out, nil
}

// publishedPoolsOr is withPublishedPools for a check: an unreadable policy
// leaves the file's own pools to judge by.
func publishedPoolsOr(ctx context.Context, lc *localcfg.Config) *localcfg.Config {
	if lc == nil {
		return nil
	}
	if with, err := withPublishedPools(ctx, lc); err == nil {
		return with
	}
	return lc
}

// seedCatalog is lc with the published image catalog when lc states none, and
// says so: the file states the whole catalog from then on.
func seedCatalog(ctx context.Context, w io.Writer, lc *localcfg.Config) (*localcfg.Config, error) {
	if lc.ImageCatalog != nil {
		return lc, nil
	}
	cat, err := scanAllowCatalog(ctx, lc)
	if err != nil {
		return nil, err
	}
	if len(cat.Entries) == 0 {
		return lc, nil
	}
	fmt.Fprintln(w, "note: this config names no catalog, so the published one is carried in with this change")
	out := *lc
	out.ImageCatalog = &cat
	return &out, nil
}

// seedNote is where seedCatalog's note goes: nowhere for a dry run, which
// changes nothing.
func seedNote(cmd *cobra.Command, dryRun bool) io.Writer {
	if dryRun {
		return io.Discard
	}
	return cmd.ErrOrStderr()
}

// settingsSeedKey is the block a write of key starts from, "" for a key whose
// file value stands on its own.
func settingsSeedKey(key string, target settingsTarget) string {
	if target.layer != settingsLayerLocal {
		return ""
	}
	if settingsFollowupKey(key) {
		return "followup"
	}
	if _, ok := seededBlocks[key]; ok {
		return key
	}
	return ""
}
