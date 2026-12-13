package runstore

// The record's engine block (docs/engines/implementation-plan.md B3, D4126):
// the engine a run ran under, the rank that chose it and the area it came
// from. An engine is a named block of crafts, each set to an exact model ID,
// defined once in the project layer (docs/engines/spec.md): the run resolves
// one name against the published policy node and the runner turns it into the
// run's model slots, and this block is how the run says which one it ran.
//
// It is the dimension `fugaro report --by engine` groups spend by (D4126), the
// name `runs ls`'s ENGINE column and the console's live filter show (D4132),
// and the pair the pull request's status line prints as `engine: <name>
// (<from>)`. It carries no model ID: a reader that wants the models the run
// used reads the run's own stage records, which already name them.
//
// The block is additive and absent for every run that resolved no engine --
// every project with no catalog, which is every project until its owner
// defines one, and every record written before this field existed -- so an old
// reader sees the record it always saw and the version stays 1.

// EngineRecord is the engine a run ran under: the name the project's catalog
// gave it and the rank that chose it.
type EngineRecord struct {
	// Name is the engine's name, one of the project layer's defaults.engines
	// keys (internal/config's Engine.Validate: [A-Za-z0-9-], 1 to 32 of them).
	// It is the value report --by engine groups by, runs ls's ENGINE column
	// shows and the console filters on.
	Name string `json:"name"`
	// From is the rank that chose the engine (engine.Resolved.From,
	// docs/engines/implementation-plan.md T3, D4124): the project's default, an
	// area rule the run's declared paths matched, the repository's own entry,
	// the run's own --engine, or the engine a --pr follow-up kept from its pull
	// request. It is the layer that actually set the engine -- D4124's "the
	// layer that won", never a layer that was reached and answered the same --
	// and the word the status line prints in parentheses after the name.
	From string `json:"from"`
	// Area is the area rule whose choice it was, set only when From names an
	// area and "" otherwise. Absent when no area decided it.
	Area string `json:"area,omitempty"`
}
