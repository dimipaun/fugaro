// selection_guard.go is the one refusal for a command whose project came from
// the published shared config, for the commands that send a person's own Google
// ID token -- or an endpoint shown as a QR code -- to an address they read out
// of it (F13, F15, D3772, D3773).
//
// WHY IT EXISTS. selectProject falls back to the shared config, the document
// published to the installation's runs bucket, where this machine has no local
// config of its own. Anyone who can write that bucket may edit it,
// credentials_service.url included, and that key is the whole of where such a
// command sends the token it holds -- so a selection that fell back to the
// published file is refused by name, and the person is pointed at the config
// file the installation's owner wrote and at the flag that selects it.
//
// It is a no-op for every other selection: a local config, --config, the
// checkout and the environment all name a file this machine owns. The intake
// family (secrets_intake.go) and the designation (accounts_pool_designate.go)
// spell the same refusal inline; this is the shared spelling the rest of the
// class uses, so every door answers in one line.

package cli

import "github.com/dimipaun/fugaro/internal/localcfg"

// refuseSharedSelection refuses a selection that came from the published shared
// config, naming what was not done and the flag that selects the owner's own
// config file. did is the act the sentence reports as not done ("offboarded",
// "launched"), as secretsIntakeServiceURL's own is.
func refuseSharedSelection(sel localcfg.Selection, did string) error {
	if sel.From != "shared config" {
		return nil
	}
	return userErr("nothing was %s: the shared config is bucket-editable and routes your token; select the owner's config with `--config <file>`", did)
}
