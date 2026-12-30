package mailbox

// ActionAnswer is how a cancel or a merge a phone asked for ended. It travels
// as one exact sentence (Text), so the phone tells the ends apart by comparing
// the whole text: `shared/mailbox-answers/vectors.json` is the contract, and a
// sentence never changes meaning — a new meaning is a new code.
type ActionAnswer string

const (
	AnswerCancelled         ActionAnswer = "cancelled"
	AnswerMerged            ActionAnswer = "merged"
	AnswerAlreadyFinished   ActionAnswer = "already-finished"
	AnswerNeverStarted      ActionAnswer = "never-started"
	AnswerCancelUnconfirmed ActionAnswer = "cancel-unconfirmed"
	AnswerMergeUnconfirmed  ActionAnswer = "merge-unconfirmed"
	AnswerRoleRefused       ActionAnswer = "role-refused"
	AnswerRoleUnchecked     ActionAnswer = "role-unchecked"
	AnswerLoginRefused      ActionAnswer = "login-refused"
	AnswerExpired           ActionAnswer = "expired"
	AnswerInvalid           ActionAnswer = "invalid"
	AnswerAlreadyUsed       ActionAnswer = "already-used"
	AnswerHeadMoved         ActionAnswer = "head-moved"
	AnswerFailed            ActionAnswer = "failed"
)

var actionAnswerTexts = map[ActionAnswer]string{
	AnswerCancelled:         "The run has stopped.",
	AnswerMerged:            "The pull request was merged.",
	AnswerAlreadyFinished:   "The run had already finished. Nothing was cancelled.",
	AnswerNeverStarted:      "The run had not started, and now it will not.",
	AnswerCancelUnconfirmed: "The cancel was sent, but the run is not confirmed stopped.",
	AnswerMergeUnconfirmed:  "The merge was sent, but it is not confirmed.",
	AnswerRoleRefused:       "Nothing was done: your role does not allow it. Ask an admin of the project.",
	AnswerRoleUnchecked:     "Nothing was done: your role could not be checked. Try again, or pair this phone again.",
	AnswerLoginRefused:      "Nothing was done: the login on the computer may not do this.",
	AnswerExpired:           "Nothing was done: the confirmation has expired. Ask again.",
	AnswerInvalid:           "Nothing was done: the confirmation is not valid. Ask again.",
	AnswerAlreadyUsed:       "Nothing more was done: this confirmation was already used.",
	AnswerHeadMoved:         "Nothing was merged: the pull request has changed. Look at it and ask again.",
	AnswerFailed:            "It failed. The computer that runs the mailbox shows why.",
}

// Text is the sentence the answer travels as.
func (a ActionAnswer) Text() string { return actionAnswerTexts[a] }

// ConfirmOwed is one answer a phone is owed and the outbox does not hold yet.
type ConfirmOwed struct {
	// ID is the phone's message the answer is to.
	ID      string       `json:"id"`
	Mailbox string       `json:"mailbox"`
	At      int64        `json:"at"`
	Answer  ActionAnswer `json:"answer"`
}

// Owe records the answer a message is owed, replacing the one it was owed
// before. It is written before the answer is sent, so an action that ran and
// could not be answered is answered by a later pass on this computer.
func (m *ConfirmMemory) Owe(owed ConfirmOwed) error {
	return m.settleOwed(owed.Mailbox, owed.ID, owed.At, &owed)
}

// Paid takes back an owed answer the outbox now holds.
func (m *ConfirmMemory) Paid(mailbox, id string, now int64) error {
	return m.settleOwed(mailbox, id, now, nil)
}

// PruneOwed drops the answers owed past the retention window, and writes nothing
// when there are none: without it a memory nothing else writes keeps them.
func (m *ConfirmMemory) PruneOwed(now int64) error {
	next := m.prune(m.state, now)
	if len(next.Owed) == len(m.state.Owed) {
		return nil
	}
	next.Now = now
	if err := m.commit(next); err != nil {
		return err
	}
	m.state = next
	return nil
}

// Owed is the answers one mailbox is owed.
func (m *ConfirmMemory) Owed(mailbox string) []ConfirmOwed {
	out := []ConfirmOwed{}
	for _, one := range m.state.Owed {
		if one.Mailbox == mailbox {
			out = append(out, one)
		}
	}
	return out
}

func (m *ConfirmMemory) settleOwed(mailbox, id string, now int64, with *ConfirmOwed) error {
	next := m.state
	next.Now = now
	next.Owed = []ConfirmOwed{}
	for _, one := range m.state.Owed {
		if one.Mailbox != mailbox || one.ID != id {
			next.Owed = append(next.Owed, one)
		}
	}
	if with != nil {
		next.Owed = append(next.Owed, *with)
	}
	next = m.prune(next, now)
	if err := m.commit(next); err != nil {
		return err
	}
	m.state = next
	return nil
}
