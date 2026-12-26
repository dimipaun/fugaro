package runstore

// Why a run took the model it did from a craft's list.
const (
	ChoiceCheapest     = "cheapest"
	ChoiceKept         = "kept"
	ChoicePricesUnread = "prices_unread"
)

// ModelChoice is the model a run chose from a craft's list.
type ModelChoice struct {
	Model string `json:"model"`
	// Reason is one of the Choice constants.
	Reason string `json:"reason"`
	// Candidates is every model on the list, in its order.
	Candidates []ModelCandidate `json:"candidates"`
}

// ModelCandidate is one listed model and what a typical run on it would cost.
type ModelCandidate struct {
	Model string `json:"model"`
	// USD is nil when no price was read, which is not a price of 0.
	USD *float64 `json:"usd,omitempty"`
}
