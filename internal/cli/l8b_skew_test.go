package cli

//fugaro:labels unplaced

import ()

// l8b_skew_test.go is XB4's half of lift L8: release B's launch gate
// (l8bLaunchSkew, judged by checkL8Image and checkCloneL8Image), one case per
// trigger XB1's refusal names, and the boundary every *Since gate is judged at.

// l8bRigorBlock is XB1's second trigger, and no lifted key: a rigor: block that
// sets nothing of its own. Release A keeps it opting the repository in (R2),
// which is what a job image older than release B still does.
const l8bRigorBlock = "rigor: {}\n"

// TestReleaseBGate is release B's launch gate (XB4, D3298, XB1, XB3): a launch
// whose default branch writes a lifted key, or an empty rigor: block, is refused
// where the refusal would apply and the job image predates release B — the
// release whose runner refuses what release A drops and names — with `fugaro
// update` as the fix, and the boundary is the constant's own: the release below
// it (0.31.0) and release A's own image (0.30.0, which is the red row: the
// release-A gate admits it, so nothing else refuses it) are refused, while
// liftRefusalSince and the release above it are launched. A repository that
// writes neither is judged nothing by this gate whatever its image, and the
// dead grade models are not a trigger (DK2, R11).

// TestLiftRefusalSinceHasAReleaseBullet: liftRefusalSince names 0.32.0, which is
// not tagged, so docs/release.md's Before-you-tag list is what holds the
// constant to the release actually cut — the job every other *Since constant's
// bullet does, and the one this constant's own comment claims.
