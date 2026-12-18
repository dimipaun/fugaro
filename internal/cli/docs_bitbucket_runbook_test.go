package cli

//fugaro:labels unplaced

import (
	"strings"
	"testing"
)

// docs/credentials-service/runbook.md's proxy-token section.
const bitbucketRunbook = "docs/credentials-service/runbook.md"

// TestDocsBitbucketRunbookTokenTypes: §11 of the runbook is what the owner
// reads to store, rotate and recover a proxy token, so it carries the order the
// service and the write have to be taken in, the two ways out of a broken mark,
// and the fact that a rotation is one write or two depending on which
// credential is being rotated.
//
// Mutations (verified, run and restored): the rollback bullet's "a deployed
// service older than the release that knows the family refuses the whole
// bundle" deleted -> FAIL on that pin, which is T1's fact and the reason the
// order is stated before the command rather than after it; the two ways out of a
// broken mark reduced to "no Fugaro command clears it" -> FAIL, which is the
// state that sends an operator looking for a command that does not exist; the
// rotation paragraph's "**A typed** token (`bitbucket-token--<name>`) is the
// **proxy's alone**" clause deleted -> FAIL, because the section then tells an
// operator that every rotation is two writes, which is true of the legacy entry
// alone. From the review of this round, the not-landed paragraphs came with the
// section: the third step of the order publishes nothing on this tree, because
// the node's member is the publisher's (T12) and no non-test code carries it,
// so the section states the step, what it does not do yet and what still serves
// -- the legacy entry, unchanged. Its pins fail alone when any one of those
// three halves is dropped.
//
// Mutation (verified, run and restored), from the second review, which blocked
// the pull request once T12 had landed: the bullet put back as "**nothing of
// the token reaches a run until the policy is published — and on this tree
// there is nothing to publish yet** ... **That third step publishes nothing on
// this release** ... which **no non-test code here carries**", with the
// token-stored-today sentence and the "do not read a stored typed token as live
// until T12 is in the release you run" tail in place of the update's own name
// and of the CLI upgrade, fails this on five pins -- the two headings, the
// stage that writes the key, the token that serves nothing between the two
// updates, the CLI upgrade and the release notes' line. That is the reading
// that is false now, and it is the reading an operator acts on: the section
// sends them to store a token the update they just ran does not publish.
func TestDocsBitbucketRunbookTokenTypes(t *testing.T) {
	doc := flattenDoc(readDoc(t, bitbucketRunbook))
	const heading = "## 11. The Bitbucket proxy"
	if !strings.Contains(doc, heading) {
		t.Fatalf("%s has no `%s` section: it is the operator's page for the proxy's tokens, and the section is where they are rotated and recovered", bitbucketRunbook, heading)
	}
	section := flattenDoc(docSection(t, bitbucketRunbook, doc, heading))
	for _, want := range []string{
		// The types, the command, and the order around it.
		"The proxy accepts any mix of the three token types — repository, project and workspace — and several at once, each stored under its own name",
		"`fugaro creds set bitbucket-token--<name>` asks for the type, the coverage and an optional expiry, checks the token against Bitbucket, and writes nothing at all when the check fails",
		"Because the token is chosen per request, one run can carry **more than one Bitbucket identity**, one per token that acted (D472)",
		"the audit line's `credential` is what says which token made one",
		"**The service moves first: `fugaro update`, then the write, then `fugaro update` again.**",
		// T1: the whole-bundle refusal a rolled-back service brings, and the
		// guard in the command that is not the whole of the care.
		"a deployed service older than the release that knows the family refuses the whole bundle",
		"the loader refuses a document carrying a key it does not know **whole** — every credential in it, the model credentials included",
		"fugaro creds set bitbucket-token--<name>` refuses that write itself where the deployed service is too old to read it",
		"**run `fugaro update` before the write**",
		// The third step of the order is the publish itself: the node's member
		// is the publisher's (T12), and T12 is in this release, so the section
		// says which stage writes the key, that a token stored between the two
		// updates serves nothing until the second one, what the publish does to
		// a run already going, and what an operator runs about the skew.
		"**nothing of the token reaches a run until the policy is published.**",
		"That update's policy stage is the publisher",
		"`projectpolicy.DeriveBitbucketTokens` derives the node's `bitbucket_tokens` key from each record of your local project config's typed tokens and from the identity and verification time the creds state store holds for it (R5, R12)",
		"A typed token stored **between** the two updates is in the bundle and in your local config and **serves no request** until the second one",
		"the legacy `bitbucket-token` above goes on serving exactly as it does now",
		"A project that records no typed token derives no key at all, so an installation holding the legacy entry alone converges with no step and no read of the store (R3)",
		"`docs/design/update-in-flight.md:62`",
		"**upgrade the CLI**",
		// The step's own release, and the one whose notes state the rule
		// without being able to publish the key: the review found the section
		// naming v0.25.0's `### For operators` section, which does not carry
		// the step, and v0.25.0 is the release whose `fugaro update` cannot
		// publish the key at all.
		"That step is the `For operators` line of the release that carries the publisher (`docs/releases/v0.26.0.md`)",
		"the rule is v0.25.0's, recorded under that release's `Known limits` heading (`docs/releases/v0.25.0.md`), because v0.25.0's own `fugaro update` cannot publish the key",
		// The mark: where it lives, what shows it, and the two ways out of one
		// creds set clears a broken mark; creds rm removes the token.
		"A 401 that a read of a repository the token covers confirms marks **that one token** `broken`; a 429 marks it `exhausted` until `Retry-After`; a 403 or a 404 marks nothing.",
		"a **different node from the model half's** `creds/marks/<name>`, so `fugaro accounts clear` clears a model credential and never a Bitbucket token",
		"`credential` names the token that served the call and `status` carries the reaction it took",
		"**A token a 401 marked broken stays out of service until `fugaro creds set bitbucket-token--<name>` stores a token that passes the check**",
		"**`fugaro creds rm bitbucket-token--<name>` removes the token with its mark**",
		"a Secret Manager copy that `fugaro update` would put back is disabled first",
		// What that node holds besides the hold, and what puts it back: the
		// identity and the verification time are the publisher's input (R12),
		// so `creds rm`, which removes the node, takes them with it and
		// gets them back by storing the token again.
		"That node is also where the token's **Identity** (the account UUID the add-time check proved) and **VerifiedAt** live, so removing it (as `creds rm` does) drops those two as well",
		"running `fugaro creds set bitbucket-token--<name>` again on that token records them again",
		"a token that is merely throttled comes back by itself and one that is broken does not",
		// F21/R5 read the other way round: the node is readable by every run,
		// and this page is where the operator sees that saying so is not a
		// promise that no run may read a token's reach.
		"**A rotation writes one copy per place the credential is held.**",
		"A **typed** token (`bitbucket-token--<name>`) is the **proxy's alone**",
		"so rotating it is one write of one new value",
		"**A build holds no copy.**",
		"answers a Bitbucket build with a proxy grant and no token",
	} {
		if !strings.Contains(section, strings.Join(strings.Fields(want), " ")) {
			t.Errorf("`%s` of %s does not say %q: the owner rotates and recovers the proxy's tokens from this section, and the order and the recovery are the two things a missing sentence costs them", heading, bitbucketRunbook, want)
		}
	}
}
