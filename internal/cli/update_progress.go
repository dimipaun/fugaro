package cli

import "fmt"

// The progress lines `fugaro update` draws outside its stages' own steps. Each
// ends in Abandon, so none leaves a line or counts as a step; every other door
// draws none of them.

func (e *initEngine) drawsProgress() bool {
	return e.r.rep != nil && e.r.o.doorName() == updateDoor.name
}

// openEarly draws the line for the work ahead of the first stage; an open one
// stays as it is.
func (e *initEngine) openEarly() {
	if e.early == nil && e.drawsProgress() {
		e.early = e.r.rep.Step("Reading the installation")
	}
}

func (e *initEngine) endEarly() {
	if e.early != nil {
		e.early.Abandon()
		e.early = nil
	}
}

// showEarly changes the early line's text until the returned func gives it back.
func (e *initEngine) showEarly(text string) (restore func()) {
	s := e.early
	if s == nil {
		return func() {}
	}
	s.Show(text)
	return func() { s.Show("") }
}

// readingRepos is a repository read's count: on the early line while one is
// open, else on a step of its own. Calls must not overlap.
func (e *initEngine) readingRepos(answered, total int) {
	if !e.drawsProgress() || total == 0 {
		return
	}
	if answered >= total {
		e.readingDone()
		return
	}
	s := e.early
	if s == nil {
		if e.counting == nil {
			e.counting = e.r.rep.Step("Reading repositories")
		}
		s = e.counting
	}
	s.Show(fmt.Sprintf("Reading repositories %d/%d", answered, total))
}

// readingDone ends the count, for a read that stops short of its total.
func (e *initEngine) readingDone() {
	if e.counting != nil {
		e.counting.Abandon()
		e.counting = nil
	} else if e.early != nil {
		e.early.Show("")
	}
}
