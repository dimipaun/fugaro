package credsvc

// This file wires C1's accessor to the bundle's real reader, and it is the
// file that stands where provider_wire_stub.go's stub stood: the contract ships
// with a stub so that its three consumers (KS3's offering, KS4's route, KS5's
// gateway) compile and run their own tests against a signature that exists, and
// I1 deletes that file and puts this assignment in its place.
//
// It is a file of its own rather than a line in bundle.go, where the reader
// lives, because the two are different facts: bundle.go is what an entry IS
// (the family, its parse, and the reader readProviderKey), and this is the one
// place the service is told which reader answers it. A test that replaces the
// accessor with a seam of its own (cascade_provider_test.go) replaces this
// assignment and nothing else, and a reader looking for where the service's
// provider route gets its entries from lands here rather than in a document
// parser.
//
// **The assignment is unconditional**, and it is the only one: the stub's own
// init assigned only while the accessor was nil, because a file's init runs in
// the toolchain's name order and the stub sorts AFTER the files that could
// replace it (bundle.go, this one) — an unguarded init there would have run
// last and put the stub back over the real reader. With the stub gone there is
// nothing left to guard against, and a second assignment anywhere would make
// which reader answers depend on file names.
//
// ResolveProviderKey is wired here too, for the same reason and from the same
// place: it is the accessor the offering and the provider route read a
// provider's key through, and what it answers is readProviderKey widened by the
// project's per-provider family (D3670, D3671, resolveProviderKey). Its own
// assignment is one line beside ReadProviderKey's, because the two are the same
// fact — which reader answers a caller — and a reader looking for where the
// service's provider route gets its entries lands here for both.
func init() {
	ReadProviderKey = readProviderKey
	ResolveProviderKey = resolveProviderKey
}
