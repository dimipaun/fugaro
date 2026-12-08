// Package testlabels reads the //fugaro:labels directive a test file carries
// and the committed map that ties a label to the source paths it covers. A run's
// verify step uses them to run the tests a change can reach instead of the whole
// package; the grammar and the shapes are fixed in
// docs/test-level-selection/test-labels.md.
package testlabels

// Directive is the comment that carries a test file's labels, on its own line
// after the package clause. It is a line comment on purpose: above the package
// clause it would be a package doc comment, and gofmt does not leave one.
const Directive = "//fugaro:labels"

// Core is the label of a test file that always runs. It is a label a file
// carries; it has no entry in the map.
const Core = "core"

// MapVersion is the version of docs/test-labels/map.json this build reads.
const MapVersion = 1

// Map is docs/test-labels/map.json: the packages that opted in to test labels,
// and the source globs each label covers.
type Map struct {
	Version  int                 `json:"version"`
	Packages []string            `json:"packages"`
	Labels   map[string][]string `json:"labels"`
}
