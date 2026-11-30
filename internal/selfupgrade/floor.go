package selfupgrade

// MinRunner is the oldest fugaro a run may execute on: the first release whose
// runner reads a task's own stamp and upgrades itself in place to it before it
// runs anything (VS2, VS5 — task.Spec.CLIVersion and Ensure above). A runner
// older than it refuses such a task at bootstrap with a parse error (task.Parse
// decodes with DisallowUnknownFields), so a launch onto an image built from an
// older release pays for a container that dies before its first stage (D3467).
//
// Every job image is judged against it by the release its build record's
// base_ref names — the image runs the binary of the base it was built FROM,
// which is what the record states and no field of a task or an environment can
// reach. `fugaro update` rebuilds a catalog entry below it eagerly and waits;
// a launch onto one is refused, naming `fugaro update` (D3467).
//
// It is a floor and not a target: a worker whose CLI is newer than this still
// launches onto an image at it, and the launcher's own stamp is what the runner
// upgrades to.
const MinRunner = "0.30.0"
