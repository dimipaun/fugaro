package watch

// Cursor is the selected row: one run.
type Cursor struct{ Slug, Run string }

// Rows lists the selectable rows of v in screen order: every live run, in the
// flat order View.Runs gives, then every finished run. No repository header is
// a row (D3704): the cursor walks runs only, and nothing folds.
func Rows(v View) []Cursor {
	var rows []Cursor
	for _, r := range v.Runs() {
		rows = append(rows, Cursor{Slug: r.Slug, Run: r.Run})
	}
	for _, r := range finishedRuns(v) {
		rows = append(rows, Cursor{Slug: r.Slug, Run: r.Run})
	}
	return rows
}

// Resolve finds c in rows; if it is gone it returns the row now at its old
// position (the sibling that slid up to fill the gap), else the one before it,
// else the first row; Cursor{} when the list is empty.
func Resolve(rows []Cursor, prev []Cursor, c Cursor) Cursor {
	for _, r := range rows {
		if r == c {
			return c
		}
	}
	present := make(map[Cursor]bool, len(rows))
	for _, r := range rows {
		present[r] = true
	}
	if idx := indexOf(prev, c); idx >= 0 {
		for i := idx + 1; i < len(prev); i++ {
			if present[prev[i]] {
				return prev[i]
			}
		}
		for i := idx - 1; i >= 0; i-- {
			if present[prev[i]] {
				return prev[i]
			}
		}
	}
	if len(rows) > 0 {
		return rows[0]
	}
	return Cursor{}
}

func indexOf(rows []Cursor, c Cursor) int {
	for i, r := range rows {
		if r == c {
			return i
		}
	}
	return -1
}
