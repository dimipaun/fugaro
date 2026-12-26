package credsvc

import "errors"

// The edit route's wire (D5130, docs/pool-management/contract-personal-edit.md).
// Contract: the body names no owner and carries no value; the service keys it on
// the caller's verified subject and serves the launcher class alone.
const PersonalPoolEditPath = "/v1/pool/personal/edit"

// PersonalPoolEditRequest is one edit of the caller's own pools. Op is add,
// remove, rename or move; Pool is the pool edited, and for move the one left; To
// is the new name or the pool joined; Rule goes with add alone.
type PersonalPoolEditRequest struct {
	Op      string   `json:"op"`
	Pool    string   `json:"pool"`
	To      string   `json:"to,omitempty"`
	Rule    string   `json:"rule,omitempty"`
	Members []string `json:"members,omitempty"`
}

// PersonalPoolEditAnswer holds the edited records as they now stand.
type PersonalPoolEditAnswer struct {
	Pools []PersonalPoolRecord `json:"pools"`
}

// readPersonalPoolEditRequest decodes strictly although a newer CLI may write the
// body: a field this service skipped would be an edit half made, and a named
// principal must be refused, so it fails closed.
func readPersonalPoolEditRequest(body []byte) (PersonalPoolEditRequest, error) {
	var req PersonalPoolEditRequest
	if err := decodeStrict(body, &req); err != nil {
		return PersonalPoolEditRequest{}, errors.New("the body is not one JSON object of this route's fields")
	}
	switch req.Op {
	case "add", "remove", "rename", "move":
		return req, nil
	}
	return PersonalPoolEditRequest{}, errors.New("the call names no edit this release makes: add, remove, rename, move")
}
