package cli

// The census of the tree: which commands print a run through the reporter, and
// which do not (CL9, D1354).
//
// The reporter is the account a mutating command gives of its run — one line
// per step and a closing line on the human writer, the run's own output in a
// log beside it (D1351, D1352). A command that prints an account and is not on
// the reporter is a command that prints one by hand, and this file is where
// that is either excused or admitted: the sets below are the answer to "which
// commands print through the reporter", one reason per command that does not,
// so a command added later cannot print an account of its own without a test
// failing here (report_census_test.go).
//
// Three sets, because two would have to lie:
//
//   - reporterCommands: the commands whose run the reporter owns. Each entry
//     is the log name its run is filed under (CL3), which is the command's own
//     name (D1351).
//   - exemptListings: D1354's exemption. A listing's stdout is a reading — a
//     table, a document, a Dockerfile — not an account of steps, so it is not
//     the reporter's: the reporter's shape would put a frame around a document
//     and a closing line under a table (G2's --json documents are the same
//     answer under the same rule).
//   - exemptAnswers: everything else, and each reason says which of two things
//     it is. Most print one answer — a code, a path, a preview, a help screen,
//     a live screen — and there is no run to give an account of. Some print an
//     account of their own, by hand: `project sync` and `workspace add` print
//     what they wrote. Those are the migration's remaining work rather than a
//     design
//     decision, and they are listed here with the reason saying so rather than
//     called listings, which they are not.
//
// The distinction between the last two matters to the next reader: an entry in
// exemptListings is settled, and an entry in exemptAnswers that names a
// hand-rolled account is a command a later task moves onto the reporter.

// reporterCommands are the commands that print their run through the reporter,
// keyed by their path under the root, each holding the name its run's log is
// filed under (D1351: the command's own name, dashes for spaces).
//
// A name here is the whole claim: the log the command opens, the file it is
// written to and the redaction it is filtered with are CL3's, and
// report_census_test.go holds this table to the source both ways — every
// literal name a reporter constructor is called with is a value here, and
// every value here is a literal in the source or one of builtLogNames' two
// builders.
var reporterCommands = map[string]string{
	"accounts add":    "accounts-add",
	"accounts clear":  "accounts-clear",
	"accounts rm":     "accounts-rm",
	"accounts switch": "accounts-switch",
	// The one command that runs what a management command saved for later
	// (docs/composite-commands, D1560): it runs a subset of the converge's
	// stages through the loop, so its account of the steps is the reporter's
	// like `accounts add`'s.
	"apply":         "apply",
	"backlog add":   "backlog-add",
	"backlog index": "backlog-index",
	// One entry per mutating command, and the raise is one: it rewrites a
	// run's stored task and records the raise beside it, so its account is a
	// step like the three below it rather than a listing (D1352).
	"budget chain raise": "budget-chain-raise",
	"budget kill":        "budget-kill",
	"budget resume":      "budget-resume",
	"budget set":         "budget-set",
	"cancel":             "cancel",
	"config publish":     "config-publish",
	"creds rm":           "creds-rm",
	"creds set":          "creds-set",
	"image build":        "image-build",
	"image refresh":      "image-refresh",
	"managed apply":      "managed-apply",
	"managed flag":       "managed-flag",
	"managed unflag":     "managed-unflag",
	// The enrolment converges in one step (RE3): this command
	// writes this machine's entry, the image mapping, the allow-list, the
	// publish and the repository's own root, and prints each as a step of its
	// run rather than one row by hand — which is what keeps its siblings,
	// whose write is one row each, in exemptAnswers below.
	"project hold":        "project-hold",
	"project lease break": "project-lease-break",
	"project repos add":   "project-repos-add",
	"reaper":              "reaper",
	"restore":             "restore",
	"resume":              "resume",
	"run":                 "run",
	"secrets rm":          "secrets-rm",
	"secrets set":         "secrets-set",
	"setup":               "setup",
	"update":              "update",
	// The workspace projects-and-users family (D2802, D1354): every write of it
	// is a step of its own run -- the declaration in the workspace's own config,
	// the roster node, the member's own roster and mirror, and the trail -- so
	// the reporter owns them all and only the listings beside them are exempt.
	"workspace domains add":       "workspace-domains-add",
	"workspace domains rm":        "workspace-domains-rm",
	"workspace init":              "workspace-init",
	"workspace project add":       "workspace-project-add",
	"workspace project link":      "workspace-project-link",
	"workspace project reconcile": "workspace-project-reconcile",
	"workspace project rm":        "workspace-project-rm",
	"workspace project save":      "workspace-project-save",
	"workspace project unlink":    "workspace-project-unlink",
	"workspace user add":          "workspace-user-add",
	"workspace user grant":        "workspace-user-grant",
	"workspace user revoke":       "workspace-user-revoke",
	"workspace user rm":           "workspace-user-rm",
}

// builtLogName is one reporter command whose log name is not a literal at the
// constructor call site, and where the source writes it instead.
type builtLogName struct {
	// builder is the function the constructor is called with, which is where
	// the name comes from. It is the whole answer for the kill switch, whose
	// one builder is two commands.
	builder string
	// door is the convergeDoor whose own name field holds the command's name,
	// for the two doors that share one converge: doorName returns the door the
	// run was built for, and the door's name is written in its own spec, not
	// in the builder.
	door string
}

// builtLogNames are the reporter commands whose log name is built at the call
// site rather than written there: one constructor is two commands (`setup` and
// `update` are one converge behind two doors, `budget kill` and `budget resume`
// one switch), so the name a person typed is not a literal any scan can read.
// report_census_test.go holds each entry to the syntax tree: the builder has to
// be the function a constructor is called with, and the name has to be the one
// the builder returns or the door spec writes down -- a comment that says
// "update" is not a name.
var builtLogNames = map[string]builtLogName{
	"budget kill":   {builder: "budgetKillLogName"},
	"budget resume": {builder: "budgetKillLogName"},
	"setup":         {builder: "doorName", door: "setupDoor"},
	"update":        {builder: "doorName", door: "updateDoor"},
}

// exemptListing is one command D1354 keeps off the reporter because its stdout
// is a reading rather than an account of a run.
type exemptListing struct {
	// why is what the command prints instead of an account of steps.
	why string
	// json is whether the command carries a --json flag, which the test checks
	// against the tree rather than trusting: a listing with a document of its
	// own is a contract (G2), and one without prints its reading whole.
	json bool
}

// exemptListings are the commands whose stdout is a listing: a table, a
// document or a screen a person reads whole, never a run's steps. D1354 keeps
// them off the reporter, and D1352 keeps them out of a log — a reading is not
// a run.
var exemptListings = map[string]exemptListing{
	"accounts ls":              {"a listing: the repository's accounts as a table, or a document under --json", true},
	"accounts pool ls":         {"a listing: the pools and the members each one walks, as a table or a document", true},
	"artifacts ls":             {"a listing: what a run's record says it delivered, as a table or a document", true},
	"backends ls":              {"a listing: the backends this fugaro knows and the one the project uses", true},
	"backlog list":             {"a listing: the project's backlog items, which node each came from included, table or document", true},
	"budget preview":           {"a listing: a batch's worst-case spend, as a table or a document", true},
	"budget prices":            {"a listing: the effective model price table, which is the answer itself", true},
	"budget reconcile":         {"a listing: a window's charged, reported and table spend per model, table or document", true},
	"budget show":              {"a listing: the caps, counters, kill switches and headroom, table or document", true},
	"config example":           {"a listing: the annotated fugaro.yaml template, printed whole", false},
	"config repos":             {"a listing: the repo settings published for this checkout, table or document", true},
	"config diff":              {"a listing: the key-level changes of the working copy against its base, printed whole", false},
	"config history":           {"a listing: each published generation with its time, publisher claims and changed keys, text or document", true},
	"config status":            {"a listing: whether each published config document has unpublished changes or moved, text or document", true},
	"config env ls":            {"a listing: the plain env values of the repo settings, as a table or a document", true},
	"config list":              {"a listing: the installations this machine has, as a table or a document", true},
	"config show":              {"a listing: the checkout's resolved fugaro.yaml, with where each value comes from", true},
	"craft ls":                 {"a listing: each craft's effective model and the chain it goes out on", true},
	"engines list":             {"a listing: the published engines and the engine this checkout runs, as a table or a document", true},
	"creds ls":                 {"a listing: the credential names and metadata the bundle holds, never a value", true},
	"diagnose":                 {"a listing: how one run went, as a report or a document under --json", true},
	"doctor":                   {"a listing: one screen of checks, which G9 keeps to a single screen", true},
	"image allow ls":           {"a listing: the project's leak-scan allowances, printed whole", false},
	"image check":              {"a listing: whether each workflow's image needs a rebuild, table or document", true},
	"image ls":                 {"a listing: the project's image catalog entries, as a table or a document", true},
	"image render":             {"a listing: the Dockerfile that builds the workflow's image, printed whole", false},
	"image status":             {"a listing: when each workflow's image was built and from what, table or document", true},
	"image survey":             {"a listing: the repositories and the image signals each one carries, read-only", true},
	"issue list":               {"a listing: the issues saved on this machine, as a table or a document", true},
	"issue mine":               {"a listing: the issues this user reported, as a table or a document", true},
	"issue show":               {"a listing: one issue's text, which is the answer the command exists to print", true},
	"logs":                     {"a listing: a run's log lines from Cloud Logging, as text or a document", true},
	"managed status":           {"a listing: a managed project's marks and its newest audit record", true},
	"models ls":                {"a listing: the project's routes, its models and what each repository runs", true},
	"models search":            {"a listing: the models the built-in price catalog and the Claude table know", true},
	"orchestrator events":      {"a listing: the orchestrator's audit log, as a table or a document", true},
	"orchestrator health":      {"a listing: whether the orchestrator is healthy, as text or a document", true},
	"orchestrator ls":          {"a listing: the installation's orchestrators, as a table or a document", true},
	"orchestrator state":       {"a listing: the generated summary of the orchestrator's live node", true},
	"orchestrator status":      {"a listing: the login unit's file, and whether it is this release's template, printed whole", false},
	"invite ls":                {"a listing: the open invitations to the project, as a table or a document", true},
	"pair ls":                  {"a listing: the devices paired with this installation, as a table or a document", true},
	"plan graph":               {"a listing: a plan's tasks, their dependencies and their footprints, as a graph", true},
	"plan status":              {"a listing: every plan's tasks, joined to the runs working on them", true},
	"project binaries ls":      {"a listing: the published list beside this machine's config, table or document", true},
	"project trusted ls":       {"a listing: the published list beside this machine's config, table or document", true},
	"project verifiers ls":     {"a listing: the published list beside this machine's config, table or document", true},
	"project clone-url ls":     {"a listing: the clone URL each repository of the project is given, table or document", true},
	"project lease":            {"a listing: the update lease, its holder and its pins, as a line or a document", true},
	"project policy show":      {"a listing: the published policy, which is the answer itself", true},
	"project job-shape ls":     {"a listing: the project's job shapes, as a table or a document", true},
	"project job-shape show":   {"a listing: one job shape, or every one, as a table or a document", true},
	"project routing show":     {"a listing: the project's routing posture, as a table or a document", true},
	"project repos ls":         {"a listing: one row per repository, the allow-list and what has run here, table or document", true},
	"project repos status":     {"a listing: one repository's enrolment as the nine rows of checks, table or document, and never a secret's value", true},
	"project show":             {"a listing: the effective project: caps, policy, allow-list and runs in flight", true},
	"recipes ls":               {"a listing: the recipes of this checkout, the project and the catalog, and the winner", true},
	"recipes show":             {"a listing: the recipe a run would get for a name, and the layer it comes from", true},
	"skills ls":                {"a listing: the project's published skill set, table or document", true},
	"troubleshoot":             {"a listing: the diagnosis of a failed command on this machine, as text or a document under --json", true},
	"estimate":                 {"a listing: what a run would have cost on another model, as a table or a document", true},
	"image map ls":             {"a listing: the image each repository runs, table or document", true},
	"rigor floor ls":           {"a listing: the floor the repo settings holds, as a table or a document", true},
	"recipes validate":         {"a listing: the verdict for a recipe file, as a table or a document", true},
	"review show":              {"a listing: a review run's verdict artifact and its markdown", true},
	"routing ls":               {"a listing: this project's routing table and, per model a run can be served on, the entry that wins", true},
	"runs ls":                  {"a listing: the runs with their status, stage, cost and PR, table or document", true},
	"runs show":                {"a listing: one run's chain and what is left of its limits, table or document", true},
	"runs stats":               {"a listing: run records aggregated by the person who started each run", true},
	"runs summary":             {"a listing: the window's run count and spend, without reading a run object", true},
	"runs watch":               {"a listing: what the triage rule says of the window's long runs", true},
	"seats":                    {"a listing: the estimate a subscription's seat rule would count, table or document", true},
	"secrets ls":               {"a listing: the secrets' names, scope and versions, never a value", true},
	"secrets shared ls":        {"a listing: the project-shared secrets' names and dates, never a value", true},
	"secrets user ls":          {"a listing: the caller's own secrets' names and dates, never a value", true},
	"security paths":           {"a listing: the pattern list in force, and a path's answer against it", true},
	"settings":                 {"a listing: every setting, what decides it and its default, table or document", true},
	"settings get":             {"a listing: one setting, what decides it and its default, table or document", true},
	"user accounts":            {"a listing: each git host's accounts and who each is linked to, table or document", true},
	"user ls":                  {"a listing: the installation's grants, and the role held in a repository, table or document", true},
	"workspace login":          {"a listing: the sign-in this project's pin asks for, which is one answer", true},
	"workspace domains ls":     {"a listing: the domains the workspace admits people from, printed whole", false},
	"workspace ls":             {"a listing: the workspaces this machine's project configs name, table or document", true},
	"workspace project ls":     {"a listing: the member table of the workspace this machine's config declares, table or document", true},
	"workspace project status": {"a listing: one row per member and per binding the workspace holds, table or document", true},
	"workspace user ls":        {"a listing: the workspace's own members, admins and machines, table or document", true},
	"workspace show":           {"a listing: one workspace from this machine's own files, as a table or a document", true},
}

// exemptAnswers are the commands that are neither on the reporter nor a
// listing, each with what it prints instead of an account of a run. Most print
// one answer; the ones whose reason names an account printed by hand are the
// commands a later task moves onto the reporter, and the reason says so rather
// than hiding them behind the word "listing".
var exemptAnswers = map[string]string{
	"tests filter":               "prints the go test package and -run lines a test command reads",
	"tests report":               "prints one period's test selection figures: the answer itself, as text or a document under --json",
	"ab":                         "a paid name this build carries no code for: the stub refuses and prints one line",
	"accounts":                   "prints its own help: the reading is the accounts ls beside it",
	"accounts pool":              "prints its own help: the work is in the ls, add, set, rm, move, rename, designate, contribute, withdraw and rm-member subcommands beside it",
	"accounts pool add":          "with --shared writes one pool into this machine's project config, and prints the entry it wrote",
	"accounts pool set":          "with --shared writes one pool's member list into this machine's project config, and prints the entry it wrote",
	"accounts pool rm":           "with --shared removes one pool, or accounts of one, from this machine's project config, and prints what it dropped",
	"accounts pool move":         "with --shared moves one account between two pools of this machine's project config, and prints the move",
	"accounts pool rename":       "with --shared renames one pool of this project wherever it stands, and prints each step it wrote",
	"accounts pool contribute":   "stores one token of the caller's own as a member of a pool through the intake, and prints the answer it got",
	"accounts pool designate":    "records the caller's own pool for the project at the credentials service, and prints the record it got",
	"accounts pool rm-member":    "removes one member from a pool through the intake, and prints the answer it got",
	"accounts pool withdraw":     "withdraws the caller's own contribution to a pool through the intake, and prints the answer it got",
	"artifacts get":              "downloads a run's artifacts into a directory and prints where they landed",
	"backends":                   "prints its own help: the reading is the backends ls beside it",
	"backends opt-out":           "withdraws the installation's Cloud Batch opt-in in this machine's project config and publishes it, and prints what it leaves",
	"backends use":               "writes one backend key into this machine's project config, and prints the backend it selected",
	"completion bash":            "cobra's own generated script, which cobra writes rather than this package",
	"completion fish":            "cobra's own generated script, which cobra writes rather than this package",
	"completion powershell":      "cobra's own generated script, which cobra writes rather than this package",
	"completion zsh":             "cobra's own generated script, which cobra writes rather than this package",
	"config env add":             "adds plain env values to the repo settings and publishes them, and prints each old and new value",
	"config env rm":              "removes plain env values from the repo settings and publishes that, and prints what it removed",
	"config env set":             "sets plain env values in the repo settings and publishes them, and prints each old and new value",
	"config init":                "writes the minimal fugaro.yaml into the checkout, and prints the file it wrote",
	"config pull":                "merges the published documents into this machine's own files, and prints what it wrote",
	"config rollback":            "publishes an earlier generation of a config document again, and prints the generation it wrote",
	"coordinator":                "a paid name this build carries no code for: the stub refuses and prints one line",
	"creds":                      "prints its own help: the work is in the set, ls and rm subcommands beside it",
	"followups":                  "files a merged run's deferred findings as debt tasks, printing its own account by hand",
	"graph":                      "a paid name this build carries no code for: the stub refuses and prints one line",
	"help":                       "cobra's own help screen, which prints the tree rather than a run's account",
	"image add":                  "writes one catalog entry into this machine's project config, and prints the entry",
	"image allow add":            "writes one leak-scan allowance into this machine's project config, and prints the rule and path it excuses",
	"image allow rm":             "removes one leak-scan allowance from this machine's project config, and prints what it dropped",
	"image map add":              "writes one new repository-to-image mapping into this machine's project config",
	"image map rm":               "removes one repository-to-image mapping from this machine's project config, and prints it",
	"image map set":              "writes one repository-to-image mapping into this machine's project config",
	"image promote":              "copies a repository's image definition into the catalog, printing its own account by hand",
	"image prune":                "removes the shared images no job points at that images.retention_days has outlived, and prints each one as it goes",
	"image set":                  "replaces one catalog entry's downloads in this machine's project config, and prints the entry",
	"image rm":                   "removes one catalog entry from this machine's project config, and prints what it dropped",
	"issue dismiss":              "marks one issue as not worth filing, and prints the mark it wrote",
	"issue submit":               "shows the issue it would file on GitHub, and files it under --ask",
	"issue sync":                 "uploads this machine's pending issues, printing its own account of the upload by hand",
	"mailbox":                    "runs the mailbox consumer loop, one line per pass naming the lease it holds and what it read, which no step account of a single run fits",
	"models add":                 "writes the claim, the price and the allow-list entry, and prints what it wrote",
	"models price set":           "writes the rate leaves of one model_prices entry, and prints what the entry carries now",
	"models provider rm":         "removes one providers entry from this machine's project config, and prints what it dropped",
	"models provider set":        "writes the leaves of one providers entry, and prints what the entry carries now",
	"models rm":                  "drops the claim, the price and the allow-list entry, and prints what it dropped",
	"models use":                 "writes one repository's own config in its working tree, and prints the line it wrote",
	"orchestrator breaker reset": "asks the daemon to probe one breaker again, and prints one line",
	"orchestrator compact":       "shrinks the state node by its own retention and prints one line naming what left and the bytes freed",
	"orchestrator import":        "lands a plan's graph into the plan's node, or the one-time session dump into the state, and prints what it wrote and what the person is left to approve",
	"orchestrator install":       "writes the login unit that runs the daemon, printing its own account by hand",
	"orchestrator approve":       "approves the named items and prints what it approved, or lists what waits",
	"orchestrator unapprove":     "takes back the approval of the named items, and prints one line each",
	"orchestrator submit":        "files one brief, and prints its item or where the first one stands",
	"orchestrator pause":         "holds one work item, and prints one line",
	"orchestrator resume":        "releases one held work item, and prints one line",
	"orchestrator land":          "stores a person's word to land one pull request, and prints what it waits for",
	"orchestrator answer":        "closes one decision on the state, and prints the state it wrote",
	"orchestrator patch":         "applies one typed patch document to the state, and prints the state it wrote",
	"orchestrator run":           "runs the daemon in the foreground and streams its own log, which no step account fits",
	"orchestrator uninstall":     "removes the login unit that runs the daemon, and prints what it dropped",
	"invite":                     "invites one person, and prints the link to send them",
	"invite cancel":              "voids one invitation, and prints what it removed",
	"login":                      "signs this computer in through the browser, and prints who signed in",
	"logout":                     "ends this computer's sign-in, and prints that it did",
	"pair":                       "prints the code a phone types to pair, which is one answer rather than a run's account",
	"pair revoke":                "revokes one paired device, and prints the device it dropped",
	"pause":                      "asks a running run to suspend itself and prints the instant it is resumed at, which is the whole answer: what became of the ask is the run's own record",
	"project binaries add":       "adds one pattern to the binaries.allow list of this machine's project config, and prints the grant it widened",
	"project binaries rm":        "removes one pattern from the binaries.allow list of this machine's project config, and prints what it dropped",
	"project binaries set":       "replaces the binaries.allow list of this machine's project config, and prints the list it wrote",
	"project trusted add":        "adds one item to followup.trusted, and prints the change it wrote",
	"project trusted rm":         "removes one item from followup.trusted, and prints the change it wrote",
	"project trusted set":        "replaces followup.trusted, and prints the change it wrote",
	"project verifiers add":      "adds one item to verifier_accounts, and prints the change it wrote",
	"project verifiers rm":       "removes one item from verifier_accounts, and prints the change it wrote",
	"project verifiers set":      "replaces verifier_accounts, and prints the change it wrote",
	"project binaries max-bytes": "writes the binaries.max_bytes cap of this machine's project config, and prints the cap it wrote",
	"project clone-url rm":       "removes one repository's clone URL from this machine's project config, and prints what it dropped",
	"project clone-url add":      "writes one repository's first clone URL into this machine's project config, and prints the row it wrote",
	"project clone-url set":      "writes one repository's clone URL into this machine's project config, and prints the row it wrote",
	"project destroy":            "prints what goes, asks the owner's typed ID and prints what is left, by hand",
	"project issue-sync off":     "publishes the policy with issue_sync cleared, and prints what it wrote",
	"project issue-sync on":      "publishes the policy with the issue_sync named, and prints what it wrote",
	"project orchestrator off":   "publishes the policy with orchestrator_enabled false, and prints what it wrote",
	"project orchestrator on":    "publishes the policy with orchestrator_enabled cleared, and prints what it wrote",
	"project policy publish":     "publishes the operator's policy, printing its own account of the write by hand",
	"project job-shape add":      "writes one job shape into this machine's project config, and prints the entry",
	"project job-shape rm":       "removes one job shape from this machine's project config, and prints what it dropped",
	"project job-shape set":      "changes one key of one job shape in this machine's project config, and prints the row",
	"project repos set":          "writes one repository's workflow selection or one job shape, and prints the row it wrote",
	"project routing set":        "writes the project's routing posture into this machine's project config, and prints it",
	"project routing unset":      "removes the project's routing posture from this machine's project config, and prints the result",
	"project join":               "records the project on this machine, and prints what it saved",
	"project leave":              "removes the join from this machine, and prints what stays",
	"project use":                "sets or prints this machine's default project, and prints it",
	"project repos rm":           "removes one repository from the policy's allow-list, and prints what it dropped",
	"project sync":               "offers the installed repositories the allow-list does not admit, printing its own account by hand",
	"recipes publish":            "publishes one recipe to the project, printing its own account of the write by hand",
	"recipes rm":                 "removes one recipe from the project, printing its own account of the write by hand",
	"skills publish":             "publishes the project's skill set, printing its own account of the write by hand",
	"report":                     "a paid name this build carries no code for: the stub refuses and prints one line",
	"engines rm":                 "removes one engine from the local config, and prints the diff",
	"engines set":                "writes one engine into the local config, and prints the diff",
	"engines use":                "writes the local config's default, repository or area engine, and prints the diff",
	"rigor floor add":            "writes the first review floor of a mode, and prints the row it wrote",
	"rigor floor set":            "writes the repo settings' rigor floor, and prints the row it wrote",
	"rigor floor rm":             "removes the repo settings' rigor floor, and prints what it dropped",
	"rigor security add":         "writes one security path into the repo settings file or the checkout's own fugaro.yaml, and prints the row it wrote",
	"rigor security rm":          "removes one security path, or turns the repo settings' always-level-3 switch off, and prints what it dropped",
	"rigor set":                  "writes the repo settings' rigor default, or one area rule, and prints the row it wrote",
	"review":                     "launches a review in a job of its own, and prints the run it started",
	"runs digest":                "writes a closed period's report into the repository's docs tree, and prints where it landed",
	"runs reports":               "writes every repository's report of each closed period into the runs bucket, and prints each key it wrote or left alone",
	"runs reindex":               "marks the installation's run index for a rebuild and starts one execution of the history job, and prints what it marked and what it started",
	"secrets allow":              "adds repositories to a project secret's allow-list, and prints the diff it wrote",
	"secrets deny":               "removes repositories from a project secret's allow-list, and prints what it dropped",
	"secrets":                    "prints its own help: the work is in the set, ls and rm subcommands beside it",
	"secrets shared":             "prints its own help: the work is in the set, ls and rm subcommands beside it",
	"secrets shared rm":          "removes one project-shared secret through the intake, and prints the answer it got",
	"secrets shared set":         "stores one project-shared secret's value through the intake, and prints the answer it got",
	"secrets user":               "prints its own help: the work is in the set, ls and rm subcommands beside it",
	"secrets user rm":            "removes one secret of the caller's own through the intake, and prints the answer it got",
	"secrets user set":           "stores one secret of the caller's own through the intake, and prints the answer it got",
	"settings add":               "adds one item to a list setting, and prints the change it wrote",
	"settings rm":                "removes one item from a list setting, and prints the change it wrote",
	"settings set":               "writes one setting into one of the three documents, and prints the row it wrote",
	"settings unset":             "removes one setting from one of the three documents, and prints the row it dropped",
	"stats runs":                 "publishes per-recipe percentiles over a window, and prints the numbers it published",
	"tell":                       "sends one message into the run's own prefix and prints the number it took, which is the whole answer: what became of the message is the run's own record",
	"update-skills":              "pins the Fugaro plugin in the checkout's .claude/settings.json, and prints the pin",
	"user add":                   "adds one person to the installation's launchers or operators, and prints the entry",
	"user offboard":              "takes one member off the installation — their roster grants and the secrets they stored — and prints what it dropped",
	"user grant":                 "grants one person a role at a scope in the installation's grants node, and prints the pair it stored",
	"user revoke":                "takes one role and scope pair away from one person, and prints the pair it dropped",
	"user link":                  "links one person to their git accounts, and prints what it linked",
	"user unlink":                "unlinks one person from their git accounts, and prints who it unlinked",
	"user rm":                    "removes one person from the installation's launchers or operators, and prints what it dropped",
	"validate":                   "checks a fugaro.yaml against the schema and the repository, and prints what it found",
	"verify":                     "runs and records the repository's build, test or lint command, which is the record itself",
	"version":                    "prints one line, which is the version and nothing else",
	"watch":                      "draws a live screen of the project's spend and running agents, which no step account fits",
	"workflow add":               "writes a workflows block into the repository's fugaro.yaml, and prints the block",
	"workflow rm":                "removes a workflows block from the repository's fugaro.yaml, and prints what it dropped",
	"workspace add":              "joins the selected project to a workspace, printing its own account of the pin by hand",
	"workspace cap set":          "records the workspace's own cap in the local config, and prints the row it wrote",
	"workspace share":            "writes one credential into the workspace owner's shared list, and prints the entry it wrote",
	"workspace unshare":          "drops one credential from the workspace owner's shared list, and prints the entry it dropped",
	"workspace rm":               "leaves a workspace, and prints the membership key and pin it dropped",
	"accounts craft":             "prints its own help: the work is in the set and rm subcommands beside it",
	"accounts craft rm":          "drops one craft from this machine's project config, records the removal and prints what it dropped",
	"accounts craft set":         "a retired name this build still answers: it refuses, writes nothing, and names fugaro routing set",
	"accounts cascade":           "prints its own help: the work is in the set subcommand beside it",
	"accounts cascade set":       "writes the credentials cascade's members into this installation's own config, and prints what it wrote",
	"routing add":                "writes one new entry of the routing table, and prints the entry it wrote",
	"routing set":                "writes one entry of this machine's project config's routing table, and prints the entry it wrote",
	"routing rm":                 "removes one entry from this machine's project config's routing table, and prints what it dropped",

	"user onboarding-instructions": "prints the setup steps to paste to a new person, which is the whole answer",
}

// noLogCommands never open an invocation log: each prints a secret, runs in a
// cloud step or forever, or has a screen no log can hold. Keyed like the census.
var noLogCommands = map[string]string{
	"budget history":       "hidden; reads the budget ledger for a job step",
	"credentials":          "hidden; a bare call prints help, and its serve child handles tokens",
	"credentials serve":    "hidden; the credentials service runs forever and handles tokens",
	"escalation":           "hidden; the retired name, which only refuses",
	"exec":                 "hidden; the job's entrypoint, in a cloud container",
	"image gate":           "hidden; a Cloud Build step",
	"image git-credential": "hidden; prints a git token on stdout for Cloud Build",
	"image record":         "hidden; a Cloud Build step",
	"image selftest":       "hidden; runs inside a freshly built image",
	"init":                 "hidden; the retired name, which only refuses",
	"intake":               "hidden; a bare call prints help, and its serve child runs forever",
	"intake serve":         "hidden; the intake service runs forever",
	"invite":               "prints an invitation link, which nothing may keep",
	"local":                "hidden; a bare call prints help, and its relay child handles tokens",
	"local relay":          "hidden; the relay runs while local runs do and handles tokens",
	"login":                "its argument may be an invitation link, which nothing may keep",
	"mailbox":              "runs the mailbox consumer loop, which streams forever",
	"mailbox sweep":        "hidden; the mailbox sweep, in a cloud job",
	"orchestrator run":     "runs the daemon in the foreground and streams its own log",
	"orchestrator serve":   "hidden; the orchestrator service runs forever",
	"pair":                 "prints the code a phone types to pair",
	"project profile":      "hidden; the retired name, which only refuses",
	"troubleshoot":         "a bare run that finds nothing exits 1 and would be the next run's newest failure",
	"voice":                "hidden; a bare call prints help, and its serve child runs forever",
	"voice serve":          "hidden; the voice service runs forever",
	"watch":                "draws a live screen of spend and running agents",

	"user onboarding-instructions": "may print an invitation link, which nothing may keep",
}

// noLogFlags are commands that log, except when one of these flags streams
// without bound. Keyed "command path" then flag name.
var noLogFlags = map[string]string{
	"runs ls --watch": "redraws until every run settles",
	"logs --follow":   "follows an execution to its end",
}
