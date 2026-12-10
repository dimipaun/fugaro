package cli

//fugaro:labels update

import (
	"testing"
)

// buildFlipHandling is the build account's accessor on a secret this
// repository's build no longer mounts — the address a run applied by the
// release before B4.9's flip converges, and the one the guard has to admit for
// one plain `fugaro update --repo`.
//
// The name is the sandbox checkout's own build secret (its workflow's
// `secrets:` block, the same name B3.8's flip fetches for the job), so the
// accessor is one the release before the flip planned and this tree's spec no
// longer produces. The provider credential's accessor goes in the same plan;
// the rows below name one of them, since the guard judges each address alone.
const buildAccessorAddr = `module.repo.google_secret_manager_secret_iam_member.build["` + buildSecretName + `"]`

// buildSecretName is that secret: the name the checkout below declares in its
// workflow's own `secrets:` block, which both flips of the repository's build
// move (B3.8's fetched class takes the job's mount, B4.9's build class the
// build account's accessor).
const buildSecretName = "sandbox-probe"

// buildFlipRig is the world the two rows below run in: an installation that
// publishes a node which admits acme/sandbox and does NOT proxy it, a
// credentials service deployed and this repository switched on, and a
// repository root whose state holds the accessor in addr while this tree's plan
// deletes it. It is vaultFlipRig's world, told about the OTHER half of the S4
// flip: the build account's list instead of the job's, which is why the address
// sits in modules/repo's own file and not in the workflow module (the build's
// accessors are declared once per repository, modules/repo/build.tf).
func buildFlipRig(t *testing.T, addr string) *initRig {
	t.Helper()
	r, db := proxiedDropRig(t)
	// The rows below are about the path an installation that is NOT managed
	// takes: the guard's own refusal is the one that names no address to pass, and in
	// a managed project the gate answers first with its own sentence and no flag
	// (D1012).
	r.unmarkedInstallation(t)
	publishProxiedNode(t, db, false, proxiedRepoCanonical(t))
	putSwitchBundle(t, r, proxiedRepoBundle(t))
	r.script["show -json@repo"] = map[string]any{"stdout": vaultStateDoc(t, addr)}
	r.script["show@repo"] = map[string]any{"stdout": planJSON(t, retireChange(addr, "google_secret_manager_secret_iam_member", "delete"))}
	r.save(t)
	dir := repoCheckout(t, "https://bitbucket.org/acme/sandbox.git",
		checkoutYAML("bitbucket", "cascade", "aurora", ", secrets: [{ name: "+buildSecretName+", env: SANDBOX_PROBE }]"))
	t.Chdir(dir)
	fakeTerminal(t)
	return r
}
