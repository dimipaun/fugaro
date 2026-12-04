package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"

	"google.golang.org/api/googleapi"
	"gopkg.in/yaml.v3"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// This file is KS15 of docs/keys-through-service: the read that decides which
// of a repository's OWN model containers the update that copied them releases,
// and the deletion that finishes them (R7, D3005).
//
// The class is one container wide and every condition is a way a value could
// be lost: the credentials service's bundle holds an entry this copy wrote
// (a marker naming THIS repository's container and the version it was read
// from, credsvc.ProviderKeySource), that container's newest readable version
// is the one the marker names, no job of the repository mounts it, and the
// person running the update is a project owner (F36, D3006). Nothing else is
// ever released -- not another repository's container, not the project-wide
// copy of the same name, not a container whose value has moved past the copy,
// and not one whose entry a person wrote by hand.
//
// What the release does is one field of the spec (RepoSpec.CopiedModelSecrets)
// and nothing else. The name leaves repo.secrets, so the plan stops producing
// the container, its operator grants and the build's accessor -- no .tf change
// (F35) -- the container's address leaves Terraform's state before the plan
// (infra.Removals), the plan deletes the grants that are left, and the
// container is deleted through Secret Manager's API after the apply, by the
// retirement's last step (init_retire.go's retireDelete).
//
// Why the read is not gated on the CONFIG alone: the config declares the
// model credential exactly as it always did, and it is the bundle -- the
// document the service serves this repository's runs from -- that says the
// container is a copy. A release read off the config would delete a container
// whose value nothing else holds.

// deleteNotOwnerReason is the line an operator's update reads instead of
// deleting anything (D3006). It is copyNotOwnerReason's shape for the same
// reason: the probe's own refusal is a command's sentence and about twice a
// run's line, so what a person gets is the part they act on -- who runs it.
func deleteNotOwnerReason(lc *localcfg.Config) string {
	return fmt.Sprintf("no model container was deleted: a container whose value the credentials service's bundle already holds is deleted by a project owner of %s, and this run is not one (D3006): run %s yourself",
		safetext.Field(lc.GCPProject), selfCommand()+" update")
}

// copiedModelSecrets is that read, for the spec a plan is about to be made
// with: the logical names whose containers this run releases, empty for every
// repository the release does not reach.
//
// It answers nil -- and reads nothing -- unless the run is one that may release
// at all, and the conditions are retireManaged's exactly, asked in the same
// order, because the release ends in the same flow: a managed project's own
// update (the marks read), not --plan-only, and a person at their own terminal
// and nobody else. A run that fails any of them keeps every container declared,
// which is the ordinary update byte for byte.
func (r *initRun) copiedModelSecrets(ctx context.Context, lc *localcfg.Config, spec infra.RepoSpec) []string {
	candidates := spec.CopiedModelContainerCandidates()
	if len(candidates) == 0 {
		return nil
	}
	if !r.gateUnderway() || r.o.planOnly || !initflow.PersonAtTheTerminal(r.conditions()) {
		return nil
	}
	if err := providerKeyOwnerOnly(os.Getenv, "deleted"); err != nil {
		r.detailOnly(oneLineCLI(err.Error()))
		return nil
	}
	store, err := openBundleStore(ctx, lc)
	if err != nil {
		r.detailOnly(fmt.Sprintf("no model container of %s was released: the credentials service's bundle could not be read (%s)", oneLineCLI(spec.Name), oneLineCLI(remoteErr(err, nil).Error())))
		return nil
	}
	if err := store.check(ctx); err != nil {
		r.detailOnly(fmt.Sprintf("no model container of %s was released: the credentials service's bundle could not be read (%s)", oneLineCLI(spec.Name), oneLineCLI(remoteErr(err, nil).Error())))
		return nil
	}
	if err := bundleOwnerProbe(ctx, store, lc, "deleted"); err != nil {
		// The operator's answer: nothing is deleted, and the line names the
		// person who can (D3006).
		r.warn(deleteNotOwnerReason(lc))
		return nil
	}
	before, err := providerKeyBundleBefore(ctx, store)
	if err != nil {
		r.detailOnly(fmt.Sprintf("no model container of %s was released: the credentials service's bundle could not be read (%s)", oneLineCLI(spec.Name), oneLineCLI(remoteErr(err, nil).Error())))
		return nil
	}
	if len(before.raw) == 0 {
		// A bundle holding no document is a bundle holding no copy, which is
		// the ordinary state of an installation whose copy has not run yet.
		return nil
	}
	bundle, err := credsvc.ParseBundle(before.raw)
	if err != nil {
		r.detailOnly(fmt.Sprintf("no model container of %s was released: the credentials service's bundle could not be read (%s)", oneLineCLI(spec.Name), oneLineCLI(remoteErr(err, nil).Error())))
		return nil
	}
	// The raw document too, for the same reason the copy reads it
	// (copyPlan.root): the project entry a repository is served from after the
	// convergence is indexed by the loader outside byName, so no exported
	// Lookup reaches it and the release reads its value out of the document.
	_, root, err := bundleNodes(before.raw)
	if err != nil {
		r.detailOnly(fmt.Sprintf("no model container of %s was released: the credentials service's bundle could not be read (%s)", oneLineCLI(spec.Name), oneLineCLI(remoteErr(err, nil).Error())))
		return nil
	}
	pairs, err := copySources(ctx, lc)
	if err != nil {
		r.detailOnly(fmt.Sprintf("no model container of %s was released: the installation's model keys could not be enumerated (%s)", oneLineCLI(spec.Name), oneLineCLI(remoteErr(err, nil).Error())))
		return nil
	}
	var out []string
	for _, name := range candidates {
		if r.copiedModelContainer(ctx, store, spec, bundle, root, pairs, name) {
			out = append(out, name)
		}
	}
	if len(out) > 0 {
		// One line, in the log and in --json: the retirement's own summary
		// says what happens to each container, and this says why the name is
		// no longer produced by a plan that has not run yet.
		r.detailOnly(fmt.Sprintf("the credentials service serves %s to %s from its bundle, so this repository's %s released", strings.Join(out, ", "), oneLineCLI(spec.Name), plural(len(out), "container is", "containers are")))
	}
	return out
}

// copiedModelContainer is the one container's answer: whether the bundle's own
// entry says its newest value is in there.
//
// The pair is found by the CONTAINER ID and not by the logical name: the same
// name is a container in two scopes (the repository's own and the project's),
// and only the narrower one is this release's (R7). A pair whose entry C1
// cannot read back, an entry the bundle does not hold, and an entry carrying
// no marker are the three ways a value is NOT this copy's -- an entry a person
// wrote by hand is one no release may act on, however equal its bytes.
//
// The repository entry is the first proof and the project entry the second, in
// that order because the first is the narrower one the reader prefers: while the
// repository holds an entry of its own, that entry's marker is what the release
// reads (KS15, R4). After the convergence the repository holds no entry of its
// own -- PK3 collapses it into the project entry -- so the marker is gone with
// it and the proof is the project entry's own value, read back and compared in
// memory (F7, F16).
func (r *initRun) copiedModelContainer(ctx context.Context, store *bundleStore, spec infra.RepoSpec, bundle *credsvc.Bundle, root *yaml.Node, pairs []keyCopy, name string) bool {
	id := spec.Secrets[name]
	if id == "" {
		return false
	}
	var pair keyCopy
	found := false
	for _, p := range pairs {
		if p.repoID == id {
			pair, found = p, true
			break
		}
	}
	if !found {
		return false
	}
	slug, credential, ok := credsvc.RepoCredentialByKey(pair.entry)
	if !ok {
		return false
	}
	if entry, ok := credsvc.ReadProviderKey(bundle, slug, credential); ok {
		if entry.Source.IsZero() || entry.Source.Container != id {
			return false
		}
		number, there, err := containerNewestVersion(ctx, store, id)
		if err != nil {
			// A read that failed is not an absence (R7): the container is left
			// exactly where it is, and the line says which call did not answer.
			r.detailOnly(fmt.Sprintf("%s's container was not read, so it is left alone: %s", oneLineCLI(name), oneLineCLI(remoteErr(err, nil).Error())))
			return false
		}
		if !there {
			// The container is gone and the bundle holds the value it was read
			// from: the release has already been made, and re-deriving it here is
			// what keeps a later update from creating the container again and
			// asking for a key the service already serves.
			return true
		}
		if number == "" {
			// Every version is disabled or destroyed: nothing of it is readable
			// now, and what those versions hold is not this copy's to lose.
			return false
		}
		return number == entry.Source.Version
	}
	return r.copiedContainerHeldByProject(ctx, store, root, pair, name, id)
}

// copiedContainerHeldByProject is the release's second proof, for the state the
// convergence leaves: the repository holds no entry of its own, so the project
// entry is what its runs are served (PK1's resolver) and the container is
// redundant once that entry holds what the container's newest version holds.
//
// The project entry carries no marker -- it is written for the project and
// copied out of no repository's container -- so the value itself is the proof,
// read back and compared in memory and never printed (F9). The comparison is the
// one thing here that reads a payload, and it is bounded to the state the marker
// no longer reaches: a container that is gone is the release already made; one
// whose every version is disabled holds nothing this run may take; and a read
// that failed is not an absence (R7), so the container is left where it is.
func (r *initRun) copiedContainerHeldByProject(ctx context.Context, store *bundleStore, root *yaml.Node, pair keyCopy, name, id string) bool {
	project, ok := projectEntryForPair(pair)
	if !ok {
		return false
	}
	want, found := bundleDocEntryValue(root, project)
	if !found {
		return false
	}
	number, there, err := containerNewestVersion(ctx, store, id)
	if err != nil {
		r.detailOnly(fmt.Sprintf("%s's container was not read, so it is left alone: %s", oneLineCLI(name), oneLineCLI(remoteErr(err, nil).Error())))
		return false
	}
	if !there {
		// The container is gone and the project entry serves this repository:
		// the release has already been made, and re-deriving it here keeps a
		// later update from creating the container again.
		return true
	}
	if number == "" {
		return false
	}
	value, _, found, err := copyContainerNewest(ctx, store, pair, id)
	if err != nil {
		r.detailOnly(fmt.Sprintf("%s's container was not read, so it is left alone: %s", oneLineCLI(name), oneLineCLI(remoteErr(err, nil).Error())))
		return false
	}
	if !found {
		return false
	}
	defer clear(value)
	return string(value) == want
}

// projectEntryForPair is the entry a pair's repository converges onto once the
// convergence has collapsed its own (PK3): the project's provider entry for a
// provider's key (provider-key--<provider>, D3671), and the project's own
// Anthropic key for a repository's own (config.AnthropicSecret, D3673). ok is
// false for a pair whose credential the project name rule refuses, which no
// writer reaches.
func projectEntryForPair(pair keyCopy) (string, bool) {
	if pair.own {
		return config.AnthropicSecret, true
	}
	name, err := credsvc.ProjectProviderKey(pair.credential)
	if err != nil {
		return "", false
	}
	return name, true
}

// containerNewestVersion answers the container's newest readable version --
// the one Secret Manager's `latest` resolves to, which is the read the copy
// itself made (copyContainerNewest) -- and whether the container is there at
// all. A container that is gone is not the same answer as one whose every
// version is disabled, and the release reads the two apart: the first is a
// copy already made, the second a value nobody can read.
//
// It is a metadata read and never a value: the list carries each version's
// number and state, and no payload is asked for (the owner's rule that a
// secret's value reaches no log, no error and no screen).
func containerNewestVersion(ctx context.Context, store *bundleStore, id string) (number string, there bool, err error) {
	parent := "projects/" + store.project + "/secrets/" + id
	page := ""
	for {
		call := store.svc.Projects.Secrets.Versions.List(parent).Context(ctx)
		if page != "" {
			call = call.PageToken(page)
		}
		r, err := call.Do()
		if err != nil {
			var ge *googleapi.Error
			if errors.As(err, &ge) && ge.Code == http.StatusNotFound {
				return "", false, nil
			}
			return "", false, remoteErr(fmt.Errorf("reading %s's versions: %w", safetext.Field(id), err), nil)
		}
		for _, v := range r.Versions {
			if v.State != "ENABLED" {
				continue
			}
			n, err := versionNumber(v.Name)
			if err != nil {
				return "", true, remote(err)
			}
			if number == "" || newerVersion(n, number) {
				number = n
			}
		}
		if r.NextPageToken == "" {
			break
		}
		page = r.NextPageToken
	}
	return number, true, nil
}

// deleteOrphanedContainer deletes one model container this run released,
// after checking that it is ours -- deleteOrphanedJob's own three rules, for
// the one other kind of resource a retirement finishes through an API:
//
//   - the labels first, and every pair in want must match: the container is
//     out of the state and out of repo.secrets, and the cloud is still the
//     record of what it holds. A container that is not ours is refused, never
//     deleted;
//   - a 404 is success: a delete that already landed (a resumed run, a hand
//     delete) is done;
//   - the delete is Secret Manager's own and it is synchronous, so there is no
//     operation to poll and nothing to report before it is finished;
//   - a PERMISSION_DENIED is a named outcome: the delete runs as the operator,
//     whose own credentials may not carry secretmanager.secrets.delete. The
//     error carries the gcloud command that finishes the work by hand.
func deleteOrphanedContainer(ctx context.Context, c *infra.Clients, project, id string, want map[string]string) error {
	name := "projects/" + project + "/secrets/" + id
	live, err := c.Secrets.Projects.Secrets.Get(name).Context(ctx).Do()
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading it (secretmanager.secrets.get): %w; delete it by hand with: %s", err, gcloudSecretDelete(project, id))
	}
	if !infra.HasMarks(live.Labels, want) {
		return fmt.Errorf("it does not carry %s; it is not this repository's container to delete. Check it by hand, and delete it only if it is yours: %s",
			missingLabels(live.Labels, want), gcloudSecretDelete(project, id))
	}
	if _, err := c.Secrets.Projects.Secrets.Delete(name).Context(ctx).Do(); err != nil {
		if apiCode(err) == http.StatusForbidden {
			return fmt.Errorf("secretmanager.secrets.delete is denied (it is in no fugaro role, and this call runs as you): %w. Delete it with: %s",
				err, gcloudSecretDelete(project, id))
		}
		return fmt.Errorf("the delete was refused: %w; retry with: %s", err, gcloudSecretDelete(project, id))
	}
	return nil
}

// gcloudSecretDelete is the command that finishes by hand what the API delete
// could not. --quiet is not a preference: gcloud asks before it deletes a
// secret, and a run may not wait on a question (docs/no-prompt-policy).
func gcloudSecretDelete(project, id string) string {
	return "gcloud secrets delete " + id + " --project " + project + " --quiet"
}

// gcloudSecretList is the command that finds a container whose ID the
// state could not give: its own labels are what identify it, and they are
// the same set the API delete would have checked.
func gcloudSecretList(project string, want map[string]string) string {
	var filter []string
	for _, k := range slices.Sorted(maps.Keys(want)) {
		filter = append(filter, "labels."+k+"="+want[k])
	}
	return "gcloud secrets list --project " + project + " --filter='" + strings.Join(filter, " AND ") + "'"
}
