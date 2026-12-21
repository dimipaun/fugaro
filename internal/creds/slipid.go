package creds

// MaxSlipIDBytes bounds a slip id a launcher carries or the launch route reads:
// longer than any id the service draws is not one to look up.
const MaxSlipIDBytes = 256

// SlipIDUsable reports whether id is one clean printable token of a slip id's
// length, which is what becomes one environment entry of an execution.
func SlipIDUsable(id string) bool {
	if id == "" || len(id) > MaxSlipIDBytes {
		return false
	}
	for i := 0; i < len(id); i++ {
		if id[i] < 0x21 || id[i] > 0x7e {
			return false
		}
	}
	return true
}
