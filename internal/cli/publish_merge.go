package cli

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// mergeEntries is what a publish writes for a map several machines share
// (#6764): this file's entries over the node's. base and now are the project
// config the file was written from and the published one. A node entry the file
// lacks stays unless base holds it unchanged: then this machine removed it (a
// command's removal is node_removals', which mergeImageKeys takes out first). With
// listed it stays only if now holds it too. A file behind the node lets the node
// win the entries it did not change (all of them with nodeWins). kept counts the
// node's entries the file lacks and keeps.
func mergeEntries[V any](own, node, base, now map[string]V, behind, nodeWins, listed bool) (out map[string]V, kept int) {
	eq := func(a, b V) bool { return jsonText(a) == jsonText(b) }
	out = map[string]V{}
	for key, theirs := range node {
		if _, mine := own[key]; mine {
			continue
		}
		was, inBase := base[key]
		if _, inNow := now[key]; (inNow || !listed) && !(inBase && eq(was, theirs)) {
			out[key] = theirs
			kept++
		}
	}
	for key, mine := range own {
		was, inBase := base[key]
		theirs, inNode := node[key]
		_, inNow := now[key]
		untouched := inBase && eq(was, mine)
		switch {
		case behind && inNode && (nodeWins || untouched):
			out[key] = theirs
		case behind && untouched && !inNode && !inNow: // removed on another machine
		default:
			out[key] = mine
		}
	}
	return out, kept
}

// publishedKeys are the project config's maps a publish merges.
type publishedKeys = localcfg.ImageKeys

// recordImageRemovals has next, about to be saved, name the catalog entries and
// repo_images keys a command took out, until the node no longer holds them: the
// project config may never have listed them, or be published first. A name next
// states again is no longer removed.
func recordImageRemovals(next *localcfg.Config, node *projectpolicy.Policy, images, repos []string) {
	r := removedNames(next)
	if node == nil {
		node = &projectpolicy.Policy{}
	}
	settle := func(had, gone []string, published, stated func(string) bool) []string {
		var out []string
		for _, name := range had {
			if !stated(name) {
				out = append(out, name)
			}
		}
		for _, name := range gone {
			if published(name) && !stated(name) && !slices.Contains(out, name) {
				out = append(out, name)
			}
		}
		return out
	}
	r.Images = settle(r.Images, images, catalogHolds(node.ImageCatalog), catalogHolds(next.ImageCatalog))
	r.RepoImages = settle(r.RepoImages, repos, mapHolds(node.RepoImages), mapHolds(next.RepoImages))
	next.NodeRemovals = nil
	if !r.IsZero() {
		next.NodeRemovals = &r
	}
}

func catalogHolds(c *config.Catalog) func(string) bool {
	return func(name string) bool {
		return c != nil && slices.ContainsFunc(c.Entries, func(e config.Entry) bool { return e.Name == name })
	}
}

func mapHolds(m map[string]string) func(string) bool {
	return func(key string) bool { _, ok := m[key]; return ok }
}

// holdImagesBase reads the run's imagesBase, once.
func (e *initEngine) holdImagesBase(ctx context.Context) *localcfg.ImageKeys {
	if !e.imagesBaseRead {
		e.imagesBaseRead = true
		var base, now publishedKeys
		if _, ok := projectDocuments(ctx, e.path, &base, &now); ok {
			e.imagesBase = &base
		}
	}
	return e.imagesBase
}

// mergePublishedImages is mergeImageKeys judged against the project configs of
// the file at path. ok is false, and lc is returned as is, where they cannot be
// read: nothing then tells another machine's entry from a removed one.
func mergePublishedImages(ctx context.Context, path string, lc *localcfg.Config, node *projectpolicy.Policy, behind, nodeWins bool) (*localcfg.Config, []string, bool) {
	if node == nil || path == "" || (lc.RepoImages == nil && lc.ImageMap == nil && lc.ImageCatalog == nil) {
		return lc, nil, false
	}
	var base, now publishedKeys
	if _, ok := projectDocuments(ctx, path, &base, &now); !ok {
		return lc, nil, false
	}
	if b := lc.ImagesBase(); b != nil {
		base = *b
	}
	out, lines := mergeImageKeys(lc, node, base, now, behind, nodeWins)
	return out, lines, true
}

// mergeImageKeys is lc, copied, with repo_images, image_map and image_catalog
// merged into the node's, and one line per member that kept entries. A member
// the config does not state stays the node's whole.
func mergeImageKeys(lc *localcfg.Config, node *projectpolicy.Policy, base, now publishedKeys, behind, nodeWins bool) (*localcfg.Config, []string) {
	out := *lc
	removed := removedNames(lc)
	var lines []string
	kept := func(member string, n int) {
		if n > 0 {
			lines = append(lines, keptLine(member, n, "this config"))
		}
	}
	if lc.RepoImages != nil {
		theirs := maps.Clone(node.RepoImages)
		maps.DeleteFunc(theirs, func(key, _ string) bool { return slices.Contains(removed.RepoImages, key) })
		m, n := mergeEntries(lc.RepoImages, theirs, base.RepoImages, now.RepoImages, behind, nodeWins, false)
		out.RepoImages = m
		kept("repo_images", n)
	}
	if lc.ImageMap != nil {
		m, n := mergeEntries(lc.ImageMap, node.ImageMap, base.ImageMap, now.ImageMap, behind, nodeWins, false)
		out.ImageMap = m
		kept("image_map", n)
	}
	// A file an update finds behind a node with no catalog adds its own there; the
	// explicit publish writes the file's as it is.
	if lc.ImageCatalog != nil && (node.ImageCatalog != nil || nodeWins) {
		theirs := nodeCatalog(node)
		theirs.Entries = slices.DeleteFunc(theirs.Entries, func(e config.Entry) bool { return slices.Contains(removed.Images, e.Name) })
		byName := func(c *config.Catalog) map[string]config.Entry {
			m := map[string]config.Entry{}
			if c != nil {
				for _, e := range c.Entries {
					m[e.Name] = e
				}
			}
			return m
		}
		byRule := func(c *config.Catalog) map[string]config.ScanAllowance {
			m := map[string]config.ScanAllowance{}
			if c != nil {
				for _, a := range c.ScanAllow {
					m[jsonText([]string{a.Rule, a.Path, a.Entry})] = a
				}
			}
			return m
		}
		entries, n := mergeEntries(byName(lc.ImageCatalog), byName(&theirs), byName(base.ImageCatalog), byName(now.ImageCatalog), behind, nodeWins, false)
		// An allowance loosens the leak scan, so one no config lists does not stay.
		allow, allowKept := mergeEntries(byRule(lc.ImageCatalog), byRule(&theirs), byRule(base.ImageCatalog), byRule(now.ImageCatalog), behind, nodeWins, true)
		kept("image_catalog", n)
		kept("image_scan_allow", allowKept)
		cat := *lc.ImageCatalog
		cat.Entries, cat.ScanAllow = nil, nil
		// The node's order first, so two machines do not reorder each other.
		for _, c := range []config.Catalog{theirs, *lc.ImageCatalog} {
			for _, e := range c.Entries {
				if v, ok := entries[e.Name]; ok {
					cat.Entries = append(cat.Entries, v)
					delete(entries, e.Name)
				}
			}
			for _, a := range c.ScanAllow {
				key := jsonText([]string{a.Rule, a.Path, a.Entry})
				if v, ok := allow[key]; ok {
					cat.ScanAllow = append(cat.ScanAllow, v)
					delete(allow, key)
				}
			}
		}
		// Entries of two sides can each be the default: a file behind the node
		// yields to the published project config, any other states its own.
		if behind {
			oneDefault(cat.Entries, now.ImageCatalog)
		}
		oneDefault(cat.Entries, lc.ImageCatalog)
		out.ImageCatalog = &cat
		if node.ImageCatalog == nil && len(cat.Entries) == 0 {
			out.ImageCatalog = nil
		}
	}
	return &out, lines
}

// oneDefault keeps, of several default entries, the one that is from's default.
func oneDefault(entries []config.Entry, from *config.Catalog) {
	isDefault := func(e config.Entry) bool { return e.Default }
	if from == nil {
		return
	}
	i := slices.IndexFunc(from.Entries, isDefault)
	if i < 0 || !slices.ContainsFunc(entries, func(e config.Entry) bool { return e.Default && e.Name == from.Entries[i].Name }) {
		return
	}
	for j := range entries {
		entries[j].Default = entries[j].Name == from.Entries[i].Name
	}
}

// nodeCatalog is the published catalog with each entry's services, egress and
// downloads read back from the node's own keys (F6, F20, R1).
func nodeCatalog(node *projectpolicy.Policy) config.Catalog {
	var cat config.Catalog
	if node.ImageCatalog != nil {
		cat = *node.ImageCatalog
	}
	cat.Entries = slices.Clone(cat.Entries)
	for i, e := range cat.Entries {
		cat.Entries[i].Services = node.ServicesFor(e.Name)
		cat.Entries[i].Egress = node.EgressFor(e.Name)
		cat.Entries[i].Downloads = node.DownloadsFor(e.Name)
	}
	cat.ScanAllow = slices.Clone(node.ImageScanAllow)
	return cat
}

// patchPublishedImages lands a file behind the node: patched onto the node as
// read, and never by the publish the generation check refuses.
func patchPublishedImages(lc *localcfg.Config, node *projectpolicy.Policy, raw []byte) ([]byte, []string, error) {
	next := *node
	set := map[string]any{}
	if lc.RepoImages != nil {
		next.RepoImages = repoImagesForPublish(lc, nil)
		set["repo_images"] = next.RepoImages
	}
	if lc.ImageMap != nil {
		next.ImageMap = projectpolicy.ImageMap(lc.ImageMapEffective(nil))
		set["image_map"] = next.ImageMap
	}
	if lc.ImageCatalog != nil {
		cat := lc.ImageCatalogEffective(nil)
		next.ImageCatalog = cat
		next.ImageServices = projectpolicy.ImageServicesFromCatalog(cat)
		next.ImageEgress = projectpolicy.ImageEgressFromCatalog(cat)
		next.ImageScanAllow = projectpolicy.ScanAllowFromCatalog(cat)
		next.ImageDownloads = projectpolicy.ImageDownloadsFromCatalog(cat)
		set["image_catalog"], set["image_services"], set["image_egress"] = next.ImageCatalog, next.ImageServices, next.ImageEgress
		set["image_scan_allow"], set["image_downloads"] = next.ImageScanAllow, next.ImageDownloads
	}
	was := map[string]any{
		"repo_images": node.RepoImages, "image_map": node.ImageMap, "image_catalog": node.ImageCatalog,
		"image_services": node.ImageServices, "image_egress": node.ImageEgress,
		"image_scan_allow": node.ImageScanAllow, "image_downloads": node.ImageDownloads,
	}
	var changed []string
	for _, key := range slices.Sorted(maps.Keys(set)) {
		if jsonText(set[key]) == jsonText(was[key]) {
			continue
		}
		var err error
		if raw, err = patchPolicyJSON(raw, key, set[key]); err != nil {
			return nil, nil, fmt.Errorf("%s: %w", key, err)
		}
		changed = append(changed, key)
	}
	if len(changed) > 0 {
		*node = next
	}
	return raw, changed, nil
}
