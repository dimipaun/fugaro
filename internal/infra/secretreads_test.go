package infra

import (
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// TestNoSecretValueReadUnderInternal: no code under internal/ reads a secret
// *value* except the places named below, each with what it is. The Claude
// OAuth token reaches a run by the platform's own mount and never through
// Fugaro's deployer or launcher: the deployer names the secret, the module
// mounts it, and neither of those two ever holds the value.
//
// The credentials service's bundle loader is the second exception and it is a
// different kind of thing: the service's whole job is to hold the credential
// and attach it to a call the run makes (C1.11, Slice 2 of the
// credentials-service plan — the service replaces the mount), so it reads ONE
// container's values and it is the only Fugaro process that does. What this
// test keeps is that the read stays there: a read added on the deployer's or
// the launcher's path — the path this package owns — is the failure it is for,
// and `internal/credsvc/bundle.go` is on the list so that a second reader in
// that package has to be added deliberately: `internal/credsvc/dynamicsecrets.go`
// is that second reader, the per-secret containers a person rotated through the
// intake (D1931), read by exact name and never by listing, with a read that
// failed refusing the call rather than serving the bundle's older value (D143).
//
// The third is the same container again, read by the other end of the
// credentials service: `fugaro creds set` is the bundle's only writer, and a
// read-modify-write cannot be written without the read (C1.25 of the same
// plan: it reads the `latest` version, sets one entry, writes a new version,
// and re-reads to catch a concurrent writer). It is owner-run, refused in a
// coding agent's session and in a run's process, and its value never leaves
// the process — but it is a read, so it is on the list by name rather than
// left to be discovered.
//
// The fourth is the one read under internal/ whose value is Fugaro's own
// secret rather than a credential a run is served (mobile plan task P5.1e):
// `internal/mailbox/keychain/cloud.go` reads the installation's pairing-key
// container, because the tag over a paired phone's messages is a symmetric
// HMAC and the consumer that verifies one holds the key the phone signs with
// (the mobile orchestrator design's section 4.2) — the third copy of that key,
// in the installation's own project. It reads the installation's OWN container
// and every version of it, since the uid a pairing's key belongs to is inside
// the version's payload: the whole set is what a pass verifies with. What it
// never does is write a secret's value into a log, an error or a refusal, and
// SECURITY.md, D111 and Global Constraint 4 carry the note that records the
// widening in the same change.
//
// The fifth is a provider's key rather than a credential of this tree's own
// (mobile plan tasks P5.3.3/P5.3.5, the voice design's section 4.4 point 4):
// `internal/voicesvc/provider.go` reads the installation's provider-key
// container, because the voice hop is what presents the key at a third party
// when it forwards a phone's utterance — that is the whole point of the hop
// (the device holds no provider credential, the owner's ruling of 2026-10-19).
// The document is one JSON object of register names to keys, cached for five
// minutes (providerKeyTTL), and the container is the hop's own: not the
// credentials bundle, not a repository's or a job's secret. It is read by the
// ONE Fugaro process behind an endpoint anyone on the internet may call, so
// the file's own rule is stricter than the list's: no value of it reaches a
// log line, an error, a refusal or a response, and what a call is logged as is
// internal/voicesvc's callLog shape — no byte of any header but the two Claude
// Code IDs, and no byte of any body. SECURITY.md's voice section states the
// container, the grant and the blast radius this read creates.
//
// Mutation (run, restore): read the account's token in the deployer or the
// launcher (any `sm.Access(...)` outside the files below) — the scan fails
// with the file that did it. The other spellings a read can take are held by
// TestAPayloadReadInTheIntakesAdapterFailsTheScan.
func TestNoSecretValueReadUnderInternal(t *testing.T) {
	unlisted, stale := secretValueReadFindings(goFilesUnderInternal(t))
	for _, f := range unlisted {
		t.Errorf("internal/%s names a secret-value read (%v), and only these files may: %v. A Claude OAuth token reaches a run by the platform's mount, never through Fugaro", f, secretValueReadNames, slices.Sorted(maps.Keys(secretValueReadAllowed)))
	}
	// And every allowed file is still one, so a removal is noticed too.
	for _, f := range stale {
		t.Errorf("internal/%s no longer reads a secret value, and it is on the allow-list for %s: update the list rather than letting it drift", f, secretValueReadAllowed[f])
	}
}

// secretValueReadAllowed are the files allowed to name a secret-value read, and
// what each one is.
var secretValueReadAllowed = map[string]string{
	"backend/gcp/secrets.go":      "the Secret Manager client: Access is the GitHub App key pre-check's one read, Set writes values",
	"cli/creds.go":                "C1.25's owner-run `fugaro creds set`/`creds ls` over the same ONE bundle container (Q6): set reads the document it is about to rewrite",
	"cli/githubapp.go":            "the GitHub App key pre-check of init and doctor",
	"cli/update_retire_copies.go": "G21: the update compares a git credential container's newest value with the bundle entry before deleting it; owner terminal only, behind agentMarker and managedFlagRunMarker",
	"cli/workspace_probe.go":      "the workspace credential probe (workspace-projects-users WU22, D2820/D2825): `workspace project status --check-credentials` reads a member project's own model key and its project-owned Claude accounts into memory in the OWNER's own terminal, and spends each value on one minimal authenticated call — which is what makes a credential's validity a fact rather than a mark. Its fence is the coding agent's session, refused before anything is read (refuseKeyReadAt) — and that fence alone, not the run-process one (managedFlagRunMarker): a run's own process carries no agent marker, and D2820 keeps the command in the owner's terminal. It reads no personal credential (D2825): a name under the person's own prefix is skipped before any read. No value of it reaches a print, a log, an error or a refusal, and the probe's own answer carries the provider's status and never the value",
	"credsvc/bundle.go":           "the credentials service's ONE bundle container (Q6): the service attaches the credential upstream, and it is the only Fugaro process that ever holds a model credential's value",
	"credsvc/dynamicsecrets.go":   "the per-secret containers of the dynamic-delivery grammar (D1931): a credential a person rotated is read ahead of the bundle's entry for it (R6), by exact name and never by listing, and a read that fails refuses the call rather than serving the bundle's older value (D143)",
	"mailbox/keychain/cloud.go":   "the installation's own pairing-key container (mobile plan task P5.1e, the mobile orchestrator design's section 4.2): a paired phone's tag is a symmetric HMAC, so the consumer that verifies one holds the key the phone signs with, and the version's own payload carries which device it is for (P5.1e's third copy, revoked by `fugaro pair revoke` destroying the version)",
	"voicesvc/provider.go":        "the installation's provider-key container (mobile plan tasks P5.3.3/P5.3.5, the voice design's section 4.4 point 4): the hop presents a provider's key at the provider when it forwards a phone's utterance, one JSON object of register names to keys cached for five minutes (providerKeyTTL). That container is the hop's own and never the credentials bundle's, a job's or a repository's, and the process behind it is the one endpoint anyone on the internet may call, so no value of it reaches a log, an error, a refusal or a response, and a read that fails refuses the call rather than presenting an empty key (ErrKeyUnavailable)",
}

// secretValueReadNames are the reads, by the API each one is spelled with: the
// google-api client's Versions.Access, the cloud.google.com/go client's
// AccessSecretVersion, and the REST form — a version is read by a `:access` on
// its path, which is how a client that spells the call out itself reads one.
var secretValueReadNames = []string{".Access(", "AccessSecretVersion", ":access\""}

// secretValueWrittenPayload is the ONE naming of the payload type that is not a
// read: AddSecretVersionRequest's own field, which is how every writer in this
// tree spells it (backend/gcp/secrets.go, cli/creds.go, and the intake's own
// adapter). The type was a read token of its own until the intake landed, and
// that is the sensitivity a read inside the intake's adapter needs: the file is
// a writer, deploy/terraform's reader guard holds it only as an exception
// (E22), and this scan is the one guard left that can catch a read added to it.
// So the write form is skipped and every other naming of the type is a read —
// a payload a version's value arrives in is one however the file came by it.
var secretValueWrittenPayload = regexp.MustCompile(`Payload:\s*&secretmanager\.SecretPayload\{`)

// namesASecretValueRead reports whether a file's source names a read of a
// secret's value.
func namesASecretValueRead(src string) bool {
	for _, name := range secretValueReadNames {
		if strings.Contains(src, name) {
			return true
		}
	}
	return strings.Contains(secretValueWrittenPayload.ReplaceAllString(src, ""), "SecretPayload")
}

// goSource is one Go file the scan reads: its path under internal/ and its
// source, so the guard can be run over a file that is not on disk.
type goSource struct {
	rel string
	src string
}

// goFilesUnderInternal is every non-test Go file under internal/, which is the
// scope the guard names.
func goFilesUnderInternal(t *testing.T) []goSource {
	t.Helper()
	const root = ".." // internal/
	var files []goSource
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		files = append(files, goSource{rel: filepath.ToSlash(rel), src: string(b)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return files
}

// secretValueReadFindings is the guard's whole answer over a set of files: the
// ones that name a read with no exception row, and the rows whose file no
// longer names one.
func secretValueReadFindings(files []goSource) (unlisted, stale []string) {
	found := map[string]bool{}
	for _, f := range files {
		if !namesASecretValueRead(f.src) {
			continue
		}
		found[f.rel] = true
		if _, ok := secretValueReadAllowed[f.rel]; !ok {
			unlisted = append(unlisted, f.rel)
		}
	}
	for f := range secretValueReadAllowed {
		if !found[f] {
			stale = append(stale, f)
		}
	}
	slices.Sort(unlisted)
	slices.Sort(stale)
	return unlisted, stale
}

// TestAPayloadReadInTheIntakesAdapterFailsTheScan holds the reader that no
// other guard can: internal/intake/gcp.go is on deploy/terraform's reader list
// as a writer (E22), so a read added inside it is invisible to that scan, and
// this one has no row for the file to excuse it. Each case is a spelling such a
// read could take, put into the real adapter's source and asked of the real
// guard over the real tree — the write form the adapter actually has is the
// run's own control, since it must stay invisible for the file to need no row
// at all.
func TestAPayloadReadInTheIntakesAdapterFailsTheScan(t *testing.T) {
	const rel = "intake/gcp.go"
	files := goFilesUnderInternal(t)
	if unlisted, stale := secretValueReadFindings(files); len(unlisted) != 0 || len(stale) != 0 {
		t.Fatalf("the tree already fails this guard (unlisted %v, stale %v), so a mutation here would prove nothing", unlisted, stale)
	}
	var real string
	for _, f := range files {
		if f.rel == rel {
			real = f.src
		}
	}
	if real == "" {
		t.Fatalf("%s is not a file this guard reads, so this test is not about the guard's blind spot", rel)
	}
	for _, tc := range []struct{ what, read string }{
		{"a version read decoded into the payload type", `
var payload secretmanager.SecretPayload
if err := json.Unmarshal(body, &payload); err != nil {
	return "", err
}
return string(payload.Data), nil
`},
		{"a version read over REST", `
resp, err := http.Get(s.svc.BasePath + "/secrets/" + id + "/versions/latest:access")
if err != nil {
	return "", err
}
defer resp.Body.Close()
`},
		{"a version read through the cloud client", `
got, err := c.AccessSecretVersion(ctx, &secretmanagerpb.AccessSecretVersionRequest{Name: id})
if err != nil {
	return "", err
}
return string(got.Payload.Data), nil
`},
	} {
		mutated := slices.Clone(files)
		for i := range mutated {
			if mutated[i].rel == rel {
				mutated[i].src = real + "\nfunc mutated(id string) (string, error) {\n" + tc.read + "}\n"
			}
		}
		unlisted, stale := secretValueReadFindings(mutated)
		if len(unlisted) != 1 || unlisted[0] != rel || len(stale) != 0 {
			t.Errorf("%s in internal/%s: the guard reports unlisted %v and stale %v, want just %s", tc.what, rel, unlisted, stale, rel)
		}
	}
}
