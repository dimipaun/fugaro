package credsvc

// The list and remove routes' wire (D4767, D4768). Contract: neither body names
// an owner and none carries a value; the service keys both on the caller's
// verified subject and serves the launcher class alone. Until the handlers land
// the server answers 404.
const (
	PersonalPoolListPath = "/v1/pool/personal/list"
	PersonalPoolRmPath   = "/v1/pool/personal/rm"
)

// PersonalPoolListRequest is empty: the pools listed are the caller's own.
type PersonalPoolListRequest struct{}

// PersonalPoolListAnswer holds the caller's pools in the project.
type PersonalPoolListAnswer struct {
	Pools []PersonalPoolRecord `json:"pools"`
}

// PersonalPoolRmRequest names the caller's pool to remove.
type PersonalPoolRmRequest struct {
	Pool string `json:"pool"`
}

// PersonalPoolRmAnswer says whether the caller held the pool.
type PersonalPoolRmAnswer struct {
	Pool    string `json:"pool"`
	Removed bool   `json:"removed"`
}
