package creds

// The ladder's comment, as the credentials service's route takes it. Nothing here
// calls it: daemons of 0.54.0 and before do, until each is updated. The request
// carries no text: the service writes the sentence and the marker.

import "regexp"

// LadderCommentPath is the route's path, spelled as the service spells it
// (credsvc.LadderCommentPath).
const LadderCommentPath = "/v1/github/ladder-comments"

var ladderRungRE = regexp.MustCompile(`^R[0-4]$`)

// ValidLadderRung reports whether rung is one of the ladder's own names.
func ValidLadderRung(rung string) bool { return ladderRungRE.MatchString(rung) }

// LadderCommentRequest is one call's body. RunID is the run that opened the
// pull request, which the service corroborates; LadderRun is the run the
// comment's marker names.
type LadderCommentRequest struct {
	Repository string `json:"repository"`
	AppID      string `json:"app_id"`
	Number     int    `json:"number"`
	RunID      string `json:"run_id"`
	Rung       string `json:"rung"`
	LadderRun  string `json:"ladder_run"`
}
