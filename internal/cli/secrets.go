package cli

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"unicode/utf8"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/intake"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/secretname"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/yamledit"
)

// maxSecretBytes is Secret Manager's payload limit (64 KiB).
const maxSecretBytes = 64 * 1024

// minSecretBytes is the redaction floor: the runner's redactor ignores
// shorter values, so a shorter secret could leak into logs.
const minSecretBytes = 4

// multilineSecret is the one logical secret whose value spans lines: the
// GitHub App's private key, a PEM.
const multilineSecret = config.GitHubAppKeySecret

func newSecretsCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:     "secrets",
		Aliases: []string{"secret"},
		Short:   "Store, list and withdraw a repository's secrets in Secret Manager",
		// Set so cobra doesn't answer an unknown subcommand by quoting it:
		// `fugaro secrets <value>` must not echo the value.
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 {
				return cmd.Help()
			}
			return userErr("unknown secrets subcommand; want set, allow, deny, ls, rm, user or shared (see fugaro secrets --help)")
		},
	}
	// pflag quotes an unknown flag, and a value pasted in the wrong place
	// could be one (`-sk-ant-…`); every secrets command gets a fixed message.
	cmd.SetFlagErrorFunc(func(*cobra.Command, error) error {
		return userErr("unknown or malformed flag; see fugaro secrets --help (the value is never a flag)")
	})
	// Two families, and they write different things: set, allow, deny, ls and rm
	// are the repository's and the project's Secret Manager containers, written
	// with the person's own project IAM, and user and shared are the intake's
	// two prefixes, written through the installation's intake
	// (secrets_intake.go). Neither replaces the other, and every verb says which
	// it is.
	cmd.AddCommand(newSecretsSetCmd(), newSecretsAllowCmd(), newSecretsDenyCmd(), newSecretsLsCmd(), newSecretsRmCmd(),
		newSecretsUserCmd(), newSecretsSharedCmd())
	return cmd
}

type secretsOptions struct {
	cloud cloudOptions
	repo  string
	// projectWide stores or lists the secret once per Fugaro project rather
	// than per repository (design docs/project-secrets/spec.md §4).
	projectWide bool
	asJSON      bool
	// allowDataTo is the policy write (D1171): naming it turns the run into a
	// write of the entry, which reads no value.
	allowDataTo []string
	// denyDataTo is the same list's other direction, and it is not a member of
	// its own: `secrets deny` takes repositories out of allow_data_to, which is
	// the one edit of this family that narrows (secrets_allow.go). It is a
	// field here rather than a second path so both directions write through
	// secretsSetPolicy and its sentences are the same sentences.
	denyDataTo []string
	// allRepos and allReposSet are `secrets allow --all-repos`: the project
	// record's own member that admits every repository enrolled in the project,
	// whatever its owner, which the operator-local block's owner-literal rule
	// has no spelling for (O2). It is a member of the record alone and writes
	// nothing to the local config, so a run that sets it makes no file edit at
	// all (secrets_allow.go's secretsPolicyWriteAllRepos).
	allRepos    bool
	allReposSet bool
	// form is the command this run was reached through when it is not `secrets
	// set`: `secrets allow` and `secrets deny` write the same entry through this
	// same path, and it is what makes the coding agent's refusal print the form
	// the person actually reached for (secretsSetPolicyCommand) and the write end
	// on the one line every settings write ends on (secretsSetPolicy). Empty is
	// `secrets set`, whose output has never carried that line.
	form string
	// expires, rotationDays, bitbucketAPIRoots, removeBitbucketAPIRoots and
	// layer are the settings half of `secrets set` (S1): the records ABOUT
	// secrets, which are written to the local config and are never a value
	// (secrets_expiry.go). Each is a settings write of its own, and none of
	// them is read by the value path.
	expires                 string
	rotationDays            int
	bitbucketAPIRoots       []string
	removeBitbucketAPIRoots []string
	layer                   string
	// yes answers the typed confirmation outside a coding agent's session
	// (D1107), and dryRun is the policy write's own document.
	yes    bool
	dryRun bool
}

// policyWrite reports whether the run is the family's policy write (D1171)
// rather than a value store. A flag that names a policy key is the whole
// difference: a value is not a setting, so the two are never the same run, and
// the flags that carry one are never read as the other. `secrets deny` is the
// policy write with no flag of `secrets set` at all: it sets denyDataTo, which
// this never reads, and it reaches secretsSetPolicy directly.
func (o *secretsOptions) policyWrite(cmd *cobra.Command) bool {
	return len(o.allowDataTo) > 0
}

// settingsWrite reports whether the run is the family's settings half (S1):
// --expires, --rotation-days, --bitbucket-api-root and
// --remove-bitbucket-api-root record what this machine knows about secrets, and
// --layer says where a settings write lands. None of them carries a value, and
// none is read by the value path — the four are the records of
// secrets_expiry.go and nothing else.
//
// Each flag is read as GIVEN and never as the value it parsed to: pflag records
// `--expires ""` as Changed with an empty string and `--bitbucket-api-root ""` as
// Changed with an empty slice (readAsCSV), so a route decided from the values
// alone would send such a run down the value path, where it opens the cloud and
// reads a value from stdin — `secrets set NAME --expires "$EXP"` with EXP unset is
// a hidden prompt at a terminal and an overwrite of the stored secret from a pipe,
// and the help's "reads no value" would be false. A flag given an empty value is
// this half of the command, and the record it names is refused in
// secretsSettingsChanges for being the empty one it is.
func (o *secretsOptions) settingsWrite(cmd *cobra.Command) bool {
	return cmd.Flags().Changed("expires") || cmd.Flags().Changed("rotation-days") ||
		cmd.Flags().Changed("bitbucket-api-root") || cmd.Flags().Changed("remove-bitbucket-api-root") ||
		cmd.Flags().Changed("layer")
}

// aimedSelection is the project config the family's settings writes act on:
// --config and --project are the aiming pair every cloud command of this family
// takes (addCloudFlags), and the value path resolves through them (openCloud,
// selectProject). The two halves that write settings have to resolve the same
// way, or a record or a policy entry aimed at another installation lands in
// whichever one this machine's environment selected — localcfg.Select's steps 1
// and 2 are what the pair is, and settingsAimedSelection is how every other
// family's writer reads them.
func (o *secretsOptions) aimedSelection() (localcfg.Selection, *localcfg.Config, error) {
	return settingsAimedSelection(settingsWriteOptions{project: o.cloud.project, config: o.cloud.config})
}

func (o *secretsOptions) addFlags(cmd *cobra.Command) {
	addCloudFlags(cmd, &o.cloud)
	// --repo is the flag that opts OUT of the project default (D2): it names
	// one repository's own container, and with no value means this checkout's
	// origin, the repository a missing scope used to mean.
	cmd.Flags().StringVar(&o.repo, "repo", "", "work on one repository's own copy, given as owner/name or a path inside its checkout (no value: this checkout's origin); without it, a name that has a project-wide meaning is stored and listed project-wide")
	cmd.Flags().BoolVar(&o.projectWide, "project-wide", false, "the default for a name that has a project-wide meaning, accepted as a synonym so existing scripts keep working (cannot be combined with --repo)")
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print machine-readable output")
}

// NormalizeRepoArgs is argv with a bare --repo (no "=value" and no token
// after it) rewritten to --repo=, whose empty value the commands that take it
// read as "the repository this checkout belongs to": resolveSecretRepo for
// secrets set/ls, and namedRepo for budget set/kill/resume and project hold.
//
// --repo takes an optional value, which pflag has no way to declare: the flag
// itself is an ordinary string flag (no NoOptDefVal of its own), so cobra
// consumes the next token as its value whenever one is there. That is
// what makes `--repo acme/app` -- the form every script and the skills write --
// work, and it is also why the BARE form cannot be left to pflag: a trailing
// `--repo`, or one followed by another flag such as `--json`, would be read as
// "the flag's value is --json" or as a flag missing its value. Only the argv
// boundary can tell the bare form from the space-separated one, so
// cmd/fugaro/main.go and the tests' execute helpers call this before cobra
// parses anything. A token after `--` is a positional argument, never a flag,
// and is left alone.
//
// It rewrites nothing outside the verbs optionalRepoVerbs lists: init's --repo
// is a bool (the repository-scoped init), so `fugaro update` must keep
// parsing as the flag it is; `budget show`'s empty --repo means no repository
// filter rather than this checkout, so `budget show --repo` stays the flag
// error it is today rather than quietly meaning something else; `budget
// preview` needs no rewrite, because it already reads an absent --repo as this
// checkout's origin (runBudgetPreview, budget_preview.go); and no other
// command's --repo takes an optional value.
func NormalizeRepoArgs(args []string) []string {
	out := slices.Clone(args)
	// Everything before the verb -- the global flags and their values -- is
	// left exactly as it came in.
	verbAt, ok := optionalRepoVerb(args)
	if !ok {
		return out
	}
	for i := verbAt + 1; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if a != "--repo" {
			continue
		}
		if i+1 < len(args) && args[i+1] != "--" && !strings.HasPrefix(args[i+1], "-") {
			continue // --repo owner/name
		}
		out[i] = "--repo="
	}
	return out
}

// optionalRepoVerbs are the (command, verb) pairs whose --repo takes an
// optional value, and so the only places NormalizeRepoArgs rewrites. The first
// positional argument is the command and the second its verb (verbOf): the
// pair has to be one of these, or there is nothing to rewrite.
//
// The bare form means the same thing in both families -- the repository this
// checkout belongs to -- because both are asked the same question ("which
// repository is this command about?") from a checkout that answers it.
var optionalRepoVerbs = map[string]map[string]bool{
	"secrets": {"set": true, "ls": true},
	"secret":  {"set": true, "ls": true}, // secrets' alias
	"budget":  {"set": true, "kill": true, "resume": true},
	"project": {"hold": true},
}

// secretsBoolFlags are the secrets commands' boolean flags, written as the
// scan below spells them (with the leading "--"): pflag gives every one of them
// a NoOptDefVal of "true", so none takes the token after it as a value, and a
// scan that reads one as taking a value disagrees with cobra about which token
// is the subcommand. The set is the command family's own — the flags
// newSecretsCmd, newSecretsSetCmd, newSecretsAllowCmd, newSecretsDenyCmd,
// newSecretsLsCmd and newSecretsRmCmd declare,
// plus the --help cobra adds to each of them at Execute time — and it is
// exactly the set the commands' FlagErrorFunc names (newSecretsCmd).
//
// TestSecretsBoolFlagsMatchTheFlags keeps this list equal to what the commands
// declare, so a bool flag added later cannot quietly reopen the hole the code
// review found here: read "--json" as taking the token after it and the scan
// finds no verb, so a bare --repo behind it is never rewritten.
//
// It is not what makes `fugaro secrets --json set foo --repo` fail today, and
// it does not by itself make that argv work. That argv has a second cause,
// upstream of this scan: the `secrets` command declares no flags of its own
// (only `set` and `ls` do, through secretsOptions.addFlags), so cobra's own
// stripFlags — called on `secrets` while it looks for the subcommand — has no
// --json to consult a NoOptDefVal on, reads "set" as --json's value, finds no
// subcommand, and answers with the flag error. A flag written between `secrets`
// and its verb is unroutable for that reason, whether or not --repo was
// rewritten: `fugaro secrets --json set foo --repo=` fails the same way, and
// so does `fugaro secrets --json ls`. Making the parent declare them is a
// change to the command's surface, not to this scan, and is not made here.
// What this map does is keep the scan's model of pflag true, which is the
// invariant the doc above claims and the one a future flag addition breaks.
var secretsBoolFlags = map[string]bool{"--json": true, "--project-wide": true, "--all-repos": true, "--dry-run": true, "--help": true}

// budgetBoolFlags is the same list for the budget commands whose --repo takes
// an optional value (optionalRepoVerbs), and it exists for the same reason:
// the scan must read `fugaro budget --yes set --repo` the way pflag does, or
// it finds no verb and leaves the bare --repo unrewritten.
//
// It is not the three commands' own flags alone: the walk in
// TestBudgetBoolFlagsMatchTheFlags covers the whole budget tree, because a
// NoOptDefVal flag anywhere under `budget` is a token the scan can meet. The
// entries --json and --help are in secretsBoolFlags too; the scan consults
// both maps, so a name in either is enough.
var budgetBoolFlags = map[string]bool{
	"--global": true, "--defaults": true, "--clear": true,
	"--ask": true,
	"--all": true, "--json": true, "--compute": true, "--stream": true,
	// budget history's own, and the --help cobra adds at Execute time.
	"--sweep": true, "--rollover": true, "--reindex": true, "--force": true, "--help": true,
}

// optionalRepoVerb returns the index of the verb (set, kill, resume, ls) that
// follows a command whose --repo takes an optional value, and whether there is
// one. The argv is scanned into its positional arguments the way cobra's own
// command scan does it (stripFlags), because that is what decides which token
// cobra reads as the command: a flag's *value* is not a command name. Searching
// the slice for the first token that spells "secrets" answers a different
// question — `fugaro --config secrets secrets set npm-token --repo` has one as
// a flag's value — and answering that one leaves the bare --repo of the real
// subcommand unrewritten.
//
// The scan, over args without the program name:
//
//   - a token after `--` is a positional argument and is not read as a flag,
//     and neither is what follows it;
//   - a long flag with no "=value" ("--config", "--repo") consumes the next
//     token as its value, if there is one, and so does a one-letter short flag
//     ("-c"): pflag has no other reading for them;
//   - a long flag in secretsBoolFlags or budgetBoolFlags ("--json",
//     "--project-wide", "--help") consumes nothing: pflag gives it a
//     NoOptDefVal, so the token after it is the next flag or positional and not
//     its value, and cobra's own command scan asks the flag set the same
//     question. TestSecretsBoolFlagsMatchTheFlags and
//     TestBudgetBoolFlagsMatchTheFlags pin each list to the flags its commands
//     declare;
//   - a flag written with "=" ("--config=x", "-c=x") and a bundled short flag
//     ("-qv") take no separate token;
//   - anything left that is not "-" is a positional argument, in order.
//
// The first positional argument is the command, the second is the subcommand:
// the pair has to be in optionalRepoVerbs, or there is nothing here to
// rewrite.
func optionalRepoVerb(args []string) (at int, ok bool) {
	var positionals []int
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--":
			return verbOf(args, positionals)
		case strings.HasPrefix(a, "--") && !strings.Contains(a, "="):
			if secretsBoolFlags[a] || budgetBoolFlags[a] {
				break // NoOptDefVal: no value of its own
			}
			i++ // its value, when the next token is one
		case len(a) == 2 && a[0] == '-' && a != "--" && !strings.Contains(a, "="):
			i++ // a one-letter short flag: same, its value
		case a != "-" && strings.HasPrefix(a, "-"):
			// --config=x, -c=x, or a bundled short flag: no value of its own.
		default:
			positionals = append(positionals, i)
		}
	}
	return verbOf(args, positionals)
}

// verbOf reads the subcommand out of the positional arguments the scan found —
// the first is the command, the second the verb — and returns the index of the
// verb (where the rewrite starts) and whether the pair is one whose --repo
// takes an optional value at all.
func verbOf(args []string, positionals []int) (at int, ok bool) {
	if len(positionals) < 2 {
		return 0, false
	}
	cmd, verb := args[positionals[0]], args[positionals[1]]
	if !optionalRepoVerbs[cmd][verb] {
		return 0, false
	}
	return positionals[1], true
}

// checkScope refuses --repo with --project-wide before anything is read or
// written. The two name different containers -- one repository's, and the
// project's own, which no single repository owns -- and the project-wide
// path ignores --repo, so accepting both would work on a container the
// operator did not name.
func (o *secretsOptions) checkScope(cmd *cobra.Command) error {
	if o.projectWide && cmd.Flags().Changed("repo") {
		return userErr("--repo and --project-wide cannot be combined: --project-wide stores and lists the project's own secret, which no repository owns; drop --repo (or drop --project-wide to work on one repository)")
	}
	return nil
}

// newSecretsSetCmd is `fugaro secrets set NAME`. It has no flag or argument
// that takes the value, by design (global constraints).
func newSecretsSetCmd() *cobra.Command {
	var o secretsOptions
	cmd := &cobra.Command{
		Use:   "set NAME [NAME...]",
		Short: "Store a secret's value, read from stdin or a hidden prompt, as a new version",
		Long: `Store the value of the repository's secret NAME as a new version in Secret
Manager, creating the secret if it doesn't exist.

NAME is one of ` + strings.Join(slices.Sorted(maps.Keys(config.ReservedSecrets)), ", ") + `,
the secret of a model provider in the local config's providers block or a secret some workflow
declares under secrets: in the repository's fugaro.yaml, once your local
config's workflow_secrets lists it (no checkout needed).

The value is read only from stdin: pipe or redirect it in
(fugaro secrets set npm-token < token-file), or, when stdin is a
terminal, paste it at a hidden prompt. It is never taken from an argument,
a flag or the environment, and never printed. One trailing newline (\n or
\r\n) is dropped, and the command says so. Values must be 4 bytes to
64 KiB, on one line except for github-app-key (a PEM, which must be
redirected from a file), and a one-line value may not start or end with
whitespace (a copy-and-paste slip, so it is refused rather than stored). Ctrl-C at the prompt stores nothing and restores the terminal.

Several names replace several workflow secrets together, such as a login's
username and password (fugaro secrets set registry-username registry-password).
Every value is read and checked first, one hidden prompt or one line of stdin
per NAME, in order; then they are stored one right after the other. Each NAME
must be in the local config's workflow_secrets with at least one repository. A
run that starts in the second or two between two stores can still get a mix.

Scope: with neither flag, a NAME that has a project-wide meaning is stored
once for the whole Fugaro project, in the project's own Secret Manager --
the API key, the GitHub App key, a model provider's own key, a reserved secret
your local config's project_secrets block allow-lists, a named Claude account's
token, or a secret a workflow declares that your local config's
workflow_secrets block lists at least one repository for. --project-wide is accepted as a synonym of that default, so existing
scripts keep working. Inside a shared job there is no IAM boundary between
repositories: the job shape is the boundary. What the project copy reaches is
the name's own entry, and the store says which: a reserved name with no
project_secrets entry, and a model provider's key, reach every
enrolled repository, while an entry that
names repositories -- project_secrets' or workflow_secrets' -- reaches
exactly those. A workflow's own secret is stored once
for the project only through such an entry: with no workflow_secrets entry,
or one with an empty allow_data_to (it would mount nowhere), nothing is
stored; in a checkout of a repository the entry does not list, only
--project-wide stores it. Write the entry in the local config yourself;
fugaro secrets allow NAME OWNER/NAME then adds repositories to it.

bitbucket-token is not stored by this command: fugaro creds set
bitbucket-token puts it in the credentials service's bundle. An operator
who holds one workspace or project access token -- the credential that
reaches many repositories -- names the repositories it serves in
project_secrets.bitbucket-token, usually the whole workspace
(myworkspace/*); with no entry, every Bitbucket repository of the project.
That path is not yet live-checked with a workspace or project token
(Check 180).

Another machine needs no token typed. The entry stays in the local config:
where your list is narrower than every Bitbucket repository, copy it to
every operator machine that publishes, or that machine derives a wider one.

An allow_data_to entry may use * inside a segment, never across /: a
workspace's whole list is written myworkspace/* (and myworkspace/api-* names
a family), while the owner segment must be literal -- a bare * is not
accepted, because one project secret is one owner's credential. A wildcard
means every repository it matches, now and later: onboarding one mounts the
project copy with nothing else to do.

With --repo (owner/name, or with no value for this checkout's origin) the
value is stored as the repository's own copy instead, except a workflow's own
secret: a repository's copy of one is disabled, so nothing is stored.
Where the project also holds a copy, that is the one a run uses: a
repository's own copy no longer wins over it.

The policy flags write the entry that decides who may mount the value,
instead of reading one:

  --allow-data-to OWNER/NAME   add a repository to
                               project_secrets.NAME.allow_data_to -- or to
                               workflow_secrets.NAME.allow_data_to for a
                               name your local config holds there -- the
                               list of repositories the value is stored for

NAME must be one of the reserved names above, or a name your local config
already holds in workflow_secrets (that block can hold no reserved name),
and --repo cannot be combined with the flag: the entry is the project's
own and no repository owns it. Adding a repository to
the list is a widening: it is the owner's own step,
asked nothing at your own terminal, and a coding agent's session is refused
it with the command to run yourself (D1552). --dry-run
says what the write would do and writes nothing, and --json prints that as
the settings-write document.

Three flags record what this machine knows about secrets, in its own local
config, and read no value at all:

  --expires DATE               record secret_expires.NAME, the day this secret
                               lapses, written YYYY-MM-DD and not in the past:
                               fugaro doctor warns ahead of it
  --rotation-days N            record secret_rotation_days, the period this
                               installation means to go between rotations
  --bitbucket-api-root URL     add an API root to bitbucket_api_roots, the
                               roots a run may send the Bitbucket token to: an
                               https origin, with no userinfo, query or
                               fragment, and never a credential
  --remove-bitbucket-api-root URL
                               take one of those roots out again: the same
                               value the flag above takes, and the key goes
                               with the last root, because a list with no
                               roots is the absent key

NAME goes with --expires alone — a date is recorded for one secret, while the
others are records of the installation. --layer names the document such a
record is written in (local, project or repo), and these are local config keys,
so --layer project is refused with the layers the key has (local, shared). Each
value a flag names is a settings write of its own: one diff and one backup each,
so two flags in one command are two writes and one flag naming two roots — a
comma-separated or repeated --bitbucket-api-root — is two writes as well. A dry
run answers for the run and not per record: it prints one record per value named,
in the order the flags named them, so a key named twice appears twice, and one
record prints that record's document while two or more print one document that
holds every record and names no single key — the one value a consumer of --json
parses. The add flag writes
into bitbucket_api_roots rather than writing the key whole, so no run of it can
drop a root you put there:
` + "`fugaro secrets set --remove-bitbucket-api-root URL`" + `
takes one back out, and clearing the rotation period is
` + "`fugaro secrets set --rotation-days 0`" + `, which records "no period" —
the value the row itself reads as none. --repo and --project-wide are refused
beside these flags, and so is --allow-data-to: a record has no
repository's copy, and the policy entry is a write of its own run — run the
command twice to change both.

A value is not a setting: it has no row, it is never in a diff, and no dry
run of this command prints one. secrets set with neither the policy flags nor
the records above is the value write and reads the value from stdin; to store
a value and change its policy, run the command twice. A coding agent's session
is refused the policy flags outright (spec §5), because a secret's policy is
a value no plan shows.`,
		Args: func(cmd *cobra.Command, args []string) error {
			switch {
			case len(args) == 0:
				// The records that are not about one secret are the whole
				// command line, which is what makes their registered argv
				// (writers_secrets.go) runnable as written. As in settingsWrite,
				// the flags are read as given: `--expires ""` and
				// `--bitbucket-api-root ""` are this half of the command too, and
				// reach the record refusals rather than a sentence about a NAME
				// the flag never wanted.
				if cmd.Flags().Changed("expires") || cmd.Flags().Changed("rotation-days") ||
					cmd.Flags().Changed("bitbucket-api-root") || cmd.Flags().Changed("remove-bitbucket-api-root") {
					return nil
				}
				return userErr("secrets set needs the secret's NAME")
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return secretsSetTogether(cmd, o, args)
			}
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			return secretsSet(cmd, o, name, len(args) > 0)
		},
	}
	o.addFlags(cmd)
	f := cmd.Flags()
	f.StringSliceVar(&o.allowDataTo, "allow-data-to", nil, "add a repository (owner/name) to NAME's allow_data_to — project_secrets.NAME.allow_data_to, or workflow_secrets.NAME.allow_data_to for a workflow secret — the list of repositories the value is stored for; comma-separated or repeated")
	f.BoolVar(&o.dryRun, "dry-run", false, "print what the write would do — the policy entry, or one of the records the settings flags write — and write nothing")
	f.StringVar(&o.expires, "expires", "", "record secret_expires.NAME, the day this secret lapses, as YYYY-MM-DD (today or later); writes the local config and reads no value")
	f.IntVar(&o.rotationDays, "rotation-days", 0, "record secret_rotation_days, the period this installation means to go between rotations, in days; writes the local config and reads no value")
	f.StringSliceVar(&o.bitbucketAPIRoots, "bitbucket-api-root", nil, "add an API root (https://host, no userinfo, query or fragment) to bitbucket_api_roots, the roots a run may send the Bitbucket token to; comma-separated or repeated, and never a credential")
	f.StringSliceVar(&o.removeBitbucketAPIRoots, "remove-bitbucket-api-root", nil, "take an API root out of bitbucket_api_roots, the same value the add flag takes; the key goes with the last root, and removing a root the list does not hold changes nothing")
	f.StringVar(&o.layer, "layer", "", "the layer a record is written in ("+strings.Join(settingsWriteLayers, ", ")+"); these records are the local config's, so local is the layer they take")
	return cmd
}

// secretRepo is the repository a secrets command works on.
type secretRepo struct {
	repo, slug string
	label      string                // the fugaro_repo label, on the job and its secrets
	checkout   func() *config.Config // the checkout's fugaro.yaml, when it is repo's
}

// resolveSecretRepo resolves --repo to its slug and label. flag is empty for
// a bare --repo (NormalizeRepoArgs rewrites it to --repo=) and for a caller
// that passed no flag at all, and both mean this checkout's origin.
func resolveSecretRepo(cmd *cobra.Command, env *cloudEnv, o cloudOptions, flag string) (*secretRepo, error) {
	ctx := cmd.Context()
	r := &secretRepo{repo: flag}
	var err error
	if r.repo, err = repoArg(ctx, o, flag); err != nil {
		return nil, err
	}
	if r.repo == "" {
		if r.repo, err = originRepo(ctx); err != nil {
			return nil, err
		}
	}
	if _, err := task.CanonicalRepo(r.repo); err != nil {
		return nil, userErr("--repo: %v", err) // CanonicalRepo's error doesn't quote its input
	}
	r.checkout = checkoutOf(ctx, r.repo)
	if r.slug, err = env.repoSlug(ctx, r.repo, r.checkout); err != nil {
		return nil, err
	}
	if r.label, err = gcp.RepoLabel(r.slug); err != nil {
		return nil, userErr("%v", err)
	}
	return r, nil
}

// secretKeyConventionHint is the hint attached to a failed resolveSecretRepo
// for a `-key` name no provider entry owns (T4, D3738): a person storing a
// model provider's key learns the `<entry>-api-key` convention and the command
// that shows how a route is made. It claims nothing about the name (it reads
// "if it is a model provider's key"), names no value, and the command it names
// exists on main.
const secretKeyConventionHint = "hint: if it is a model provider's key, its name is %s, and `fugaro models add --help` says how a route is made"

// secretKeyNameHint is secretKeyConventionHint's text for name, or "" when no
// hint applies. It fires only for a name ending `-key` that no provider entry
// owns — neither as its own .secret (config.ProviderBySecret) nor as the
// conventional name of an entry (config.ReservedProviderSecret, `<p>-api-key`)
// — which is the name a person reaches resolveSecretRepo with when they meant
// a provider key and the config declares no such entry. The entry the
// convention would name is the name without its `-key` tail (or without the
// whole `-api-key` convention when it already carries one), so
// `openrouter-key` hints `openrouter-api-key`.
func secretKeyNameHint(lc *localcfg.Config, name string) string {
	if !strings.HasSuffix(name, "-key") {
		return ""
	}
	if _, ok := config.ProviderBySecret(lc.Providers, name); ok {
		return ""
	}
	if _, ok := config.ReservedProviderSecret(lc.Providers, name); ok {
		return ""
	}
	entry := strings.TrimSuffix(name, config.APIKeySuffix)
	if entry == name {
		entry = strings.TrimSuffix(name, "-key")
	}
	return fmt.Sprintf(secretKeyConventionHint, config.ProviderSecretConvention(entry))
}

// accountTokenFence is D4205's: no list bounds an account's token now, so an
// agent session on a managed project stores none. A mark that cannot be read
// refuses too, since the fence must not open on a failed read.
func accountTokenFence(ctx context.Context, lc *localcfg.Config, marker, name string) error {
	if marker == "" || !config.ClaudeOAuthSecret(name) {
		return nil
	}
	clients, err := newInitClients(ctx, lc)
	if err != nil {
		return err
	}
	_, db, _ := budgetDBFor(ctx, lc)
	gate, err := readManagedGate(ctx, managedGateEnv{lc: lc, s: clients.Storage, crm: clients.CRM, db: db}, managedGateFacts{
		Subcommand:  "secrets set",
		Argv:        os.Args[1:],
		Declined:    "nothing was stored",
		AgentMarker: marker,
	})
	if err != nil {
		return err
	}
	if !gate.managed {
		return nil
	}
	account := strings.TrimPrefix(name, config.ClaudeOAuthTokenPrefix)
	if name == config.ClaudeOAuthToken {
		account = config.DefaultClaudeAccount
	}
	return accountsAddAgentRefusal(account, "")
}

// isClaudeOAuthSecret reports whether name is the bare default Claude OAuth
// secret or a named account's derived one (config.ClaudeAccountSecret's
// shape): the set of secrets claude setup-token mints a value for, so
// init's prompts (initsecrets.go) know when to mention it.
func isClaudeOAuthSecret(name string) bool {
	return config.ClaudeOAuthSecret(name)
}

// codexOAuthRefusal is the one message every refusal of a Codex OAuth
// credential name uses (config.CodexOAuthToken, and the whole
// codex-oauth-token-<name> namespace behind it): the name is reserved ahead
// of the harness (owner ruling of 2026-10-18), so there is nothing to store a
// value for and no path — `secrets set` in either scope, or init's prompt —
// that may write one. name goes through Printable, since a name reaching this
// path may not have passed config.SecretNameRE (a reserved name skips that
// check, so codex-oauth-token-<anything> reaches here).
func codexOAuthRefusal(name string) error {
	return userErr("%s is reserved for the Codex harness's OAuth credential (%s, and names starting %s); Fugaro does not drive Codex yet, so nothing mounts one and there is nowhere for this value to go",
		pluginwire.Printable(name), config.CodexOAuthToken, config.CodexOAuthTokenPrefix)
}

// credentialsBundleRefusal is the one message every refusal of the credentials
// service's bundle container name uses (config.CredentialsBundleSecret, C1.11's
// review finding n2). The name is the platform's — the container holds the ONE
// document every model credential the service issues lives in — so there is no
// scope of `secrets set` that may write it, and the writer is
// `fugaro creds set NAME` alone (C1.25). name goes through Printable, since a
// name reaching this path may not have passed config.SecretNameRE (a reserved
// name skips that check, exactly as the Codex names do).
func credentialsBundleRefusal(name string) error {
	return userErr("%s is the credentials service's own bundle container (%s): every model credential the service issues lives in that one document, which `fugaro creds set` writes and nothing else may",
		pluginwire.Printable(name), config.CredentialsBundleSecret)
}

// providerConventionRefusal is the one message every refusal of a configured
// provider's conventional key name uses when the name is not that provider's
// own secret (config.ReservedProviderSecret): storing a workflow's or another
// provider's value under it would be captured the day the key is renamed to
// the convention. provider and name are config-sourced names, stated with
// Printable — and so is the conventional name derived from provider, which
// carries the same characters through: a provider entry named with a bidi
// override would otherwise reach the terminal raw inside the sentence that
// names the name it reserves.
func providerConventionRefusal(provider, name string) error {
	return userErr("%s is reserved for model provider %s's key: the convention names a provider's key after its entry (%s), and that name belongs to that provider whatever its .secret is written as today, so no other value may be stored under it. Store the workflow's own secret under a name of its own",
		pluginwire.Printable(name), pluginwire.Printable(provider), pluginwire.Printable(config.ProviderSecretConvention(provider)))
}

// claudeOAuthAccountAllowed reports whether name (shaped
// config.ClaudeOAuthTokenPrefix+<account>) is a named Claude account repo
// is actually configured and allowed to use. config.Validate
// (internal/config/validate.go) already refuses a workflow from ever
// declaring a secret in this reserved namespace, but neither secretsSet
// nor init's secrets stage (initsecrets.go) trusts that upstream refusal
// alone: a name in this namespace that is not a configured, allowed
// account is refused wherever it is checked, whatever path tried to
// declare or reach it (a bypassed or future-weakened Validate, a cached
// config, or any other caller).
func claudeOAuthAccountAllowed(accounts map[string]config.ClaudeAccount, name, repo string) bool {
	n, ok := config.ClaudeAccountBySecret(accounts, name)
	return ok && accounts[n].AllowsData(repo)
}

// claudeOAuthAccountRefusal is the one message every claude-oauth-token-*
// refusal uses: name and repo both go through Printable, since this path
// must never assume a name reaching it already passed
// config.SecretNameRE, or that repo already passed task.CanonicalRepo (a
// cached or hand-edited local config's account name or allow_data_to
// entry, for one).
func claudeOAuthAccountRefusal(name, repo string) error {
	return userErr("%s is not a configured claude_accounts name for %s; see claude_accounts in the local config",
		pluginwire.Printable(name), pluginwire.Printable(repo))
}

// keyCredentialSecretRefusal is the one message a repository-scoped store under
// a key credential's own derived secret name gets. It names the flag rather
// than the field alone, because the project-wide store is the one a credential's
// value has: `fugaro accounts add --type openrouter|anthropic` is the command
// that stores it whole, and this is the spelling for a key that run could not
// finish.
func keyCredentialSecretRefusal(name string) error {
	field := "claude_accounts.<credential>.allow_data_to"
	if cred, ok := config.CredentialBySecret(name); ok {
		field = "claude_accounts." + pluginwire.Printable(cred) + ".allow_data_to"
	}
	return userErr("%s is a key credential's own secret, and a credential's value is stored once for the project — its reach is %s, not the repository a copy was stored for: store it with '%s secrets set %s --project-wide'",
		pluginwire.Printable(name), field, selfCommand(), quoteWord(name))
}

// declares reports whether some workflow of cfg lists secret name.
func declares(cfg *config.Config, name string) bool {
	for _, wf := range cfg.Workflows {
		for _, s := range wf.Secrets {
			if s.Name == name {
				return true
			}
		}
	}
	return false
}

// platformSecretName reports whether name is one of the credentials the
// platform decides the scope of rather than a repository's own declared
// secret, whatever the local config holds: a model provider's own key
// (config.ProviderBySecret), a provider's conventional name
// (config.ReservedProviderSecret — `<provider>-api-key`, reserved for that
// provider whatever its .secret is written as) and a Claude account's token
// (config.ClaudeAccountBySecret).
//
// It is what tells D2313's repository-level secret from those, and both readers
// of the ruling need it for the same reason: a repository-scope provider's key
// and a repository copy of a reserved name are live credentials a job of that
// repository really mounts, so `fugaro secrets set` must go on storing them and
// `fugaro secrets rm` must go on refusing them — the ruling disables the
// secrets a repository declares in its own fugaro.yaml, and reading one of
// these as that would tell a person a name is ignored when its value is
// mounted, or take the store away from an operator who asked for it.
//
// A name that is neither, and that no workflow of the checkout declares either
// (secretsSet's own check, which runs first), is the disabled feature's.
func platformSecretName(lc *localcfg.Config, name string) bool {
	if _, ok := config.ProviderBySecret(lc.Providers, name); ok {
		return true
	}
	if _, ok := config.ReservedProviderSecret(lc.Providers, name); ok {
		return true
	}
	if _, ok := config.ClaudeAccountBySecret(lc.ClaudeAccounts, name); ok {
		return true
	}
	return false
}

// repoSecretsDisabled is D2313's answer to a secrets command whose subject is
// a repository-level secret (config.RepoLevelSecret): the notice, printed, so
// the command changes nothing and exits 0. It is the shape D1900's door gave a
// repository's own image (image.go) — the ruling the owner modelled this one
// on, though that door is a refusal since the per-repository image commands
// went (job-model IM5) and this one stays a notice — and the sentence itself
// is config.RepoSecretsDisabledNotice, where the ruling lives.
func repoSecretsDisabled(w io.Writer) error {
	fmt.Fprintln(w, config.RepoSecretsDisabledNotice)
	return nil
}

// repoSecretsDisabledName reports whether name is one D2313 disables: a
// repository's own secret (config.RepoLevelSecret) that is not a credential
// Fugaro's own scope machinery decides (platformSecretName). It is the
// predicate every reader of the ruling asks, so the surfaces cannot disagree
// about which names it is about: `secrets set`'s repository-scope form and
// `secrets rm` answer the notice on it, and the secrets stage reads it to know
// which names it may not take at all — no prompt and no line, because the one
// store a prompt there could write is the repository's own container
// (initsecrets.go), which is the store the ruling closed.
func repoSecretsDisabledName(lc *localcfg.Config, name string) bool {
	return config.RepoSecretsOff && config.RepoLevelSecret(name) && !platformSecretName(lc, name)
}

// secretsSetName is the NAME every run of this command is held to, before the
// scope decision, before the checkout is read and before any cloud call: a
// value path's name, a policy entry's name, and the name a secret_expires
// record is keyed by are one name, so they are checked once, in one place.
func secretsSetName(name string) error {
	if _, reserved := config.ReservedSecrets[name]; !reserved && !config.SecretNameRE.MatchString(name) {
		// The name is not quoted: a value typed in its place must not be echoed.
		return userErr("the secret NAME must be one of %s, or a workflow secret's name matching %s",
			strings.Join(slices.Sorted(maps.Keys(config.ReservedSecrets)), ", "), config.SecretNameRE)
	}
	if config.CodexOAuthSecret(name) {
		// Refused by the same write path's own, independent refusal: no spelling
		// of the command (--project-wide, --repo, a bare command in a checkout)
		// may store a value under a reserved Codex name, and the refusal does
		// not depend on which scope it would have gone to. Neither this check
		// nor the scope it precedes assumes config.Validate ran: a workflow can
		// no longer declare such a name (the Claude namespace's
		// claudeOAuthAccountRefusal is the same shape, decided per account and
		// per repository).
		return codexOAuthRefusal(name)
	}
	if name == config.CredentialsBundleSecret {
		// The credentials service's one bundle container (C1.11's review
		// finding n2), refused for the Codex names' reason: no spelling of the
		// command may store a value under it. The document in that container is
		// every model credential the installation holds, and `fugaro creds set
		// NAME` (C1.25) is its only writer: a value written here would be read
		// by the service as the credential it is not. The record flags are
		// refused it too, by being read after this check: secret_expires is
		// keyed by a secret name, and this is not one.
		return credentialsBundleRefusal(name)
	}
	return nil
}

// secretsSet takes the NAME an argument carried and whether one was given at
// all (hasName): a run of the record flags that are about the installation
// rather than one secret names none, while an argument that is there and empty
// is a NAME that is not one — `secrets set "$NAME"` with NAME unset is the
// case — and is held to the guard above like any other. The decision is on
// whether an argument was given, never on what it holds, so no path downstream
// of this runs under a name the guard has not passed.
func secretsSet(cmd *cobra.Command, o secretsOptions, name string, hasName bool) error {
	if hasName {
		if err := secretsSetName(name); err != nil {
			return err
		}
	}
	if err := o.checkScope(cmd); err != nil {
		return err
	}
	// The settings half is a different run, decided before the cloud is opened
	// and before any value is read: it records what this machine knows about
	// secrets in the local config and reads none (S1, secrets_expiry.go). It
	// comes before the policy write because the two are never the same run —
	// no flag is shared — and before the value path for the same reason.
	if o.settingsWrite(cmd) {
		return secretsSetSettings(cmd, o, name)
	}
	// The policy write is a different run, decided before the cloud is opened
	// and before any value is read: it writes the config entry that says who
	// may mount a value and reads none (D1171).
	if o.policyWrite(cmd) {
		return secretsSetPolicy(cmd, o, name)
	}
	if o.dryRun {
		// A value is not a setting (D1171): it has no registry row, no diff
		// shows it and no document carries it, so there is nothing for a dry
		// run to answer here — and one answered with an empty document would
		// read as "the value is not stored" when the write below stores it.
		// --json is not among them: the store's own result document is what it
		// prints, and it has printed it since before the policy write existed.
		return userErr("--dry-run is for the policy write: a value is not a setting; pass --allow-data-to, or drop --dry-run to store a value")
	}
	// A git credential is the service's, whatever scope flags came with it.
	if hasName && secretsGitName(name) {
		return secretsGitRefusal(name)
	}
	// The value path's own account (CL7a): one line per step, and --json's
	// stdout stays the store's own document (G2) because the reporter puts its
	// human lines on stderr under that flag. The run opens where the run's work
	// does — at the store, step or two halves below — and not at the command's
	// door: the refusals above and between, the scope decision and the
	// eligibility checks included, are answered from local config and from the
	// flags and write nothing, so a refused invocation keeps neither a step nor
	// a log (D1352). Refused invocations are the common typo case, and a log
	// each one filed would be one of the 50 this command's name keeps
	// (pruneLogs), evicting the newest real one an operator is pointed at.
	ctx := cmd.Context()
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	if err := accountTokenFence(ctx, env.lc, agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())), name); err != nil {
		return err
	}
	// D2 (plan Task 2.1 step 1): with neither flag the project copy is the
	// default -- but only for a name *this repository* may mount project-wide.
	// A repository's own application secret has no project-wide meaning, so it
	// keeps today's repository scope rather than being swept into a container
	// no job would mount it from, and neither has an entry of project_secrets
	// that does not list this checkout's repository: the default is "project
	// where project exists", never "project always" (finding 13).
	//
	// The repository is the checkout's own, and it is read only when no --repo
	// was given (code review, low): an entry that lists another repository
	// must not turn the bare command from a checkout it excludes into a write
	// over the shared copy -- the copy other repositories mount and this one
	// may not.
	repo := ""
	if !o.projectWide && !cmd.Flags().Changed("repo") {
		// A checkout whose origin cannot be read is a refusal here rather than
		// a "" (checkoutRepoOrEmpty): the scope decision below must be made
		// with the repository in hand, and "" is the answer for having none.
		//
		// The checkout is consulted only when it decides something (code
		// review, medium): --project-wide names the container outright — the
		// project's own, which no repository owns — and --repo names the
		// repository, so neither wants the checkout's answer, and asking for it
		// anyway refused `--project-wide` for a repository the flag never
		// needed from a checkout with no origin (or one whose origin names no
		// owner/name, an ssh mirror or a nested path). A person in that
		// checkout still has both explicit spellings, which is what the
		// refusal below tells them.
		r, err := checkoutRepoOrEmpty(ctx)
		if err != nil {
			return err
		}
		repo = r
	}
	if o.projectWide || (!cmd.Flags().Changed("repo") && projectScopeName(env.lc, name, repo)) {
		// The refusal D2's default can meet is decided here, before the run
		// opens and before secretsStoreStep: projectWideAccepted reads local
		// config, and the store below is never reached when it says no, so a
		// store that did not happen is not a step (G3). Decided inside the
		// step it printed a cross on `Storing <name>` with the path of the
		// empty log this command's door had already filed, for a store it
		// never called.
		// The project's copy is the one every admitted repository may mount,
		// which makes it the project's own thing to store (F19's project
		// layer; a repository's own copy is the branch below, and it is the
		// repository's).
		if err := accessGateProject(ctx, env.lc, nil, "nothing was written", "storing the project's copy of a secret"); err != nil {
			return err
		}
		if !projectWideAccepted(env.lc, name) {
			return projectWideRefusal(env.lc, name)
		}
		run := stepRunFor(cmd, "secrets-set", cmd.OutOrStdout())
		defer run.close()
		_, err := secretsStoreStep(run, name, func(st *report.Step) (string, string, error) {
			id, version, value, err := secretsSetProjectWide(run, cmd, st, env, o, name)
			clear(value)
			return id, version, err
		})
		return err
	}
	r, err := resolveSecretRepo(cmd, env, o.cloud, o.repo)
	if err != nil {
		// T4, D3738: a `-key` name no provider entry owns is very often a
		// person reaching for a model provider's key under the wrong name, and
		// this failure is where they land when the checkout carries no
		// fugaro.yaml to name its git provider. The hint is attached here and
		// not inside resolveSecretRepo, which doctor and the secrets list share
		// and whose refusals are about the repository alone.
		if hint := secretKeyNameHint(env.lc, name); hint != "" {
			return userErr("%v; %s", err, hint)
		}
		return err
	}
	// A repository's own copy is that repository's, so it is stored by its
	// admin: it is what a repository-scoped role is for, and a grant over
	// another repository is not one over this.
	if err := accessGateRepo(ctx, env.lc, nil, r.repo, "nothing was written", "storing a repository's copy of a secret"); err != nil {
		return err
	}
	_, reserved := config.ReservedSecrets[name]
	if strings.HasPrefix(name, config.ClaudeOAuthTokenPrefix) {
		// The whole claude-oauth-token-<name> namespace is reserved for a
		// named Claude account's derived secret ID, never a provider's or a
		// workflow's own: config.Validate refuses a workflow from ever
		// declaring one, but this check does not assume that ran — it is
		// refused here too, whatever reached it, unless it is a configured
		// account this repository's allow_data_to actually lists.
		if !claudeOAuthAccountAllowed(env.lc.ClaudeAccounts, name, r.repo) {
			return claudeOAuthAccountRefusal(name, r.repo)
		}
	} else if config.KeyCredentialSecret(name) {
		// A key credential's value is the project's, in one copy: the
		// credential is declared once in this project's config, its reach is
		// claude_accounts.<credential>.allow_data_to, and the half that serves
		// it reads that one container — so a repository's own copy would be a
		// value nothing reads, stored for a repository the allow-list does not
		// name. The refusal names the store that does work.
		return keyCredentialSecretRefusal(name)
	} else if p, ok := config.ProviderBySecret(env.lc.Providers, name); ok && !reserved {
		// The owner's, from the local config, so any checkout will do. The
		// key is only ever mounted for a repository the provider may see.
		if !env.lc.Providers[p].AllowsData(r.repo) {
			// The bare command landed on this repository's own copy, which
			// this provider may not see, so it is refused rather than written
			// -- a repository copy would win over the project's forever (§5),
			// for a repository that mounts neither. The project's copy is a
			// different store and `--project-wide` is its own spelling, so the
			// refusal names it (code review, medium): SECURITY.md calls that
			// flag a synonym of the default, and a person reading the bare
			// command's refusal must not be left without the one command that
			// does store the copy the repositories this provider *does* list
			// mount. projectWideAccepted accepts a provider's key
			// unconditionally (§3a), so the command named here always works.
			return userErr("model provider %s does not list %s in allow_data_to, so its key is not stored for it: store the project's copy instead, which the repositories it does list mount, with '%s secrets set %s --project-wide'",
				p, r.repo, selfCommand(), quoteWord(name))
		}
	} else if p, ok := config.ReservedProviderSecret(env.lc.Providers, name); ok {
		// The conventional name of a configured provider's key, which is not
		// that provider's own .secret (a name that *is* a provider's secret
		// took the branch above): <p>-api-key belongs to p's key wherever p's
		// key is written today (config.ReservedProviderSecret, and the
		// convention the owner ruled on 2026-10-18), so a workflow's value
		// stored under it would be read as p's key the day the key is renamed
		// to the convention. Both names are config-sourced, so both are stated
		// with Printable.
		return providerConventionRefusal(p, name)
	} else if !reserved {
		// A workflow secret must be one the repository declares: a typo
		// would store an orphan nothing mounts, and a value typed as NAME
		// would end up in the ID. Neither message quotes NAME.
		cfg := r.checkout()
		if cfg == nil {
			if _, problems := checkoutParse(ctx, r.repo); len(problems) > 0 {
				if p, ok := layerProblemOf(problems); ok {
					return userErr("%s", p)
				}
				return userErr("this checkout's fugaro.yaml has %d problem(s), so it can't confirm a workflow secret's NAME; see fugaro validate", len(problems))
			}
			return userErr("a workflow secret's NAME is checked against the repository's fugaro.yaml; run this from a checkout of %s", r.repo)
		}
		if !declares(cfg, name) {
			return userErr("no workflow in this checkout's fugaro.yaml declares that secret NAME; add it under a workflow's secrets: first")
		}
	}
	if repoSecretsDisabledName(env.lc, name) {
		// D2313: a repository-level secret is disabled for now, and everything
		// below this line is a write into one repository's own container — the
		// store, the notes about which copy wins and the step that files a log.
		// So the command answers the notice instead and writes nothing.
		//
		// The check sits after the name checks above and not at the command's
		// door: a name a provider claims, or one no workflow of the checkout
		// declares, is refused in the words it was refused in before this
		// ruling — and a name that is one of the platform's own credentials is
		// stored exactly as it was (platformSecretName), because the ruling
		// disables the secrets a repository declares in its own fugaro.yaml and
		// not the credentials Fugaro's own scope machinery decides. What is
		// left is the repository-level secret this ruling is about.
		list := "list the repository in your local config's workflow_secrets, then "
		if projectScopeName(env.lc, name, r.repo) {
			list = ""
		}
		fix := fmt.Sprintf("to store it for the project, %srun '%s secrets set %s --project-wide'", list, selfCommand(), quoteWord(name))
		if o.asJSON {
			enc := json.NewEncoder(cmd.OutOrStdout())
			enc.SetIndent("", "  ")
			enc.SetEscapeHTML(false)
			return enc.Encode(map[string]any{"stored": false, "reason": config.RepoSecretsDisabledNotice, "fix": fix})
		}
		if err := repoSecretsDisabled(cmd.OutOrStdout()); err != nil {
			return err
		}
		fmt.Fprintln(cmd.OutOrStdout(), fix)
		return nil
	}
	// Both notes below are about the precedence between a project copy and a
	// repository's own copy of ONE name, and a provider key has neither since
	// KS2: it is entered in the credentials service's bundle, so the value a
	// person stores here reaches this repository's entry and no copy of this
	// name exists to override anything — the note would describe a container the
	// command no longer writes, and the line that does answer for this store is
	// the entry it left (providerKeyWrittenLine, below).
	providerKey := providerKeyName(env.lc, name)
	if !providerKey && repo != "" && projectScopeName(env.lc, name, "") {
		// The name has a project-wide meaning that does not reach this
		// repository, and the person typed no flag: the copy they are about to
		// store is this repository's own, and saying which entry left them out
		// is what tells them --project-wide is the other intent -- when the
		// flag would in fact be accepted for it (projectWideHint; an entry that
		// is present and empty is the one state where it would not).
		//
		// It is said here, after the eligibility checks just above and not
		// before them (code review, low): the note promises a store, and a name
		// whose provider's or named account's allow_data_to excludes this
		// repository is refused there, so printing it first told the person
		// their value was going somewhere and then failed the command.
		fmt.Fprintf(cmd.ErrOrStderr(),
			"note: %s is stored project-wide in this project, but not for %s: this value goes to %s's own copy, which overrides the project copy for it. %s\n",
			pluginwire.Printable(name), pluginwire.Printable(repo), pluginwire.Printable(repo), projectWideHint(env.lc, name))
	}
	if !providerKey && repoMayUseProject(env.lc, name, r.repo) && projectValueStored(cmd.Context(), env, name) {
		// Where the project holds a copy it is the one a run uses (D2313,
		// #5143): a --repo copy of a name this repository may already read
		// project-wide is stored but not read while the project's copy is
		// enabled. The note says so, on the command a person types by hand.
		// On stderr, so --json's stdout stays the document alone.
		//
		// projectValueStored is the whole point of the check being live and
		// not repoMayUseProject alone (#5127): repoMayUseProject is the
		// allow_data_to entry, which admits this repository to a copy nobody
		// has written yet, and the note said the repository was reading a
		// project copy that did not exist. The note is about a stored value,
		// so a stored value is what gates it.
		fmt.Fprintf(cmd.ErrOrStderr(),
			"note: %s is available project-wide to %s as well; the project's copy is the one a run uses, so this repository's own copy is stored but not read while the project's is enabled\n",
			pluginwire.Printable(name), pluginwire.Printable(r.repo))
	}
	// Everything above this line answered the question of whether this
	// invocation may write at all, from local config and from the flags; the
	// store below is the first thing here that does, so the run — and the log
	// it files under this command's name — begins with it.
	run := stepRunFor(cmd, "secrets-set", cmd.OutOrStdout())
	defer run.close()
	// A provider's own secret is the one store this command makes that writes
	// no container of its own (KS2, R2): the key goes into the credentials
	// service's bundle, under this repository's own entry — the one repository
	// the value was scoped to — and that entry is what a run's routed call is
	// served from, ahead of the project's entry it overrides (D3672). Which
	// name the store is under is the config's answer
	// (config.ProviderBySecret), so a provider whose key is stored under any
	// other name takes this branch too, and the name's own container is never
	// written.
	if provider, isProvider := config.ProviderBySecret(env.lc.Providers, name); isProvider {
		_, err = secretsStoreStep(run, name, func(st *report.Step) (string, string, error) {
			id, version, _, werr := providerKeyBundleStore(run, cmd, st, env.lc, provider, name, []string{r.repo}, false, o.asJSON)
			if werr != nil {
				return "", "", werr
			}
			fmt.Fprint(cmd.ErrOrStderr(), providerKeyWrittenLine(env.lc, provider, r.repo, version))
			return id, version, nil
		})
		return err
	}
	labels := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: r.label, gcp.LabelSecret: name}
	_, err = secretsStoreStep(run, name, func(st *report.Step) (string, string, error) {
		id, version, value, err := storeSecret(run, cmd, env, o, gcp.SecretID(r.slug, name), labels, name)
		clear(value)
		return id, version, err
	})
	return err
}

// secretsStoreStep prints one store of one value as one step and answers the
// version the store wrote with its error. The step is opened here and nowhere
// else, because two commands reach the store — `fugaro secrets set` and the
// converge behind `fugaro accounts add` — and a value stored for the same
// reason is accounted for the same way (CL7a). store answers the container it
// wrote to and the version it wrote, which is the whole of the step's detail
// and not decoration: the line this replaces named the container, and the
// person who stored the value is the one who has to be able to find it in
// Secret Manager. A store that fails ends the step with a cross and its error.
//
// The version comes back because one caller's answer is made of it: `accounts
// add` names it in its own block, and it is the store's answer rather than a
// line read back out of the step's.
func secretsStoreStep(run *stepRun, name string, store func(st *report.Step) (id, version string, err error)) (string, error) {
	st := run.rep.Step("Storing " + pluginwire.Printable(name))
	defer st.Abandon()
	id, version, err := store(st)
	if err != nil {
		// One line, whatever the server said: the step's own line is one line,
		// and a message with newlines in it would break the account in two.
		// The step's line and the log lose a value the run holds, whole or in a
		// form redact.Exact knows; the error returned is the store's to clean.
		st.Failed(errors.New(redact.Exact(oneLine(err.Error()), run.redaction())), nil)
		return "", err
	}
	st.Done("version " + version + " in " + id)
	return version, nil
}

// The two blocks a policy entry can live in (D1260): project_secrets holds
// the reserved names, workflow_secrets the repositories' own application
// secrets, and the block a name is in is the block this family writes.
const (
	secretsBlockProject  = "project_secrets"
	secretsBlockWorkflow = "workflow_secrets"
)

// secretsSetPolicy is the policy half of `secrets set` (D1171): the
// allow_data_to member of NAME's entry — and, for the reserved names,
// project_secrets.NAME.proxy, which the new block refuses (D1275) — written
// through the settings write path's one helper, so the diff, the confirmation,
// the backup and the compare-and-swap are the ones every other settings write
// pays (D1165). It reads no value: a value is not a setting, and the hidden
// prompt on the value path is the only way one is ever taken.
//
// One key per invocation, exactly as `settings set` writes one edit per
// invocation: the two flags name two keys, and a run that wrote both would
// show a diff whose halves the document's single key cannot describe.
//
// The coding agent's session refusal is made here, and the managed gate never
// sees the step (spec §5: this whole family is refused in a session, gate or
// not). applySettingsEdit's own fence would not be enough: it sits behind its
// "no change" return, and a policy that already holds what the run asks for is
// exactly that no-op — a session would then be told "no change" where the
// family's answer is a refusal.
//
// The local config is read before that fence, because the block the name's
// entry lives in (secretsPolicyBlock) is what every sentence here names, the
// refusal in a session included; the read takes no value and the fence still
// stands before every write.
func secretsSetPolicy(cmd *cobra.Command, o secretsOptions, name string) error {
	if name == config.ClaudeOAuthToken {
		return userErr("%s serves every admitted repository; it takes no list", config.ClaudeOAuthToken)
	}
	if err := settingsDryRunFlags(settingsWriteOptions{dryRun: o.dryRun, jsonOut: o.asJSON, yes: o.yes}); err != nil {
		return err
	}
	if len(o.allowDataTo) > 0 && len(o.denyDataTo) > 0 {
		return userErr("--allow-data-to adds repositories and `secrets deny` takes them out: name one direction")
	}
	// --all-repos is a third edit of its own: it admits every repository of the
	// project through the record's own member, which is neither a pattern the
	// local block can hold nor the Bitbucket token's switch.
	if o.allReposSet && (len(o.allowDataTo) > 0 || len(o.denyDataTo) > 0) {
		return userErr("--all-repos admits every repository of the project, and PATTERNs name the repositories one at a time: name one, and repeat the command for the other")
	}
	sel, lc, err := o.aimedSelection()
	if err != nil {
		return err
	}
	// The entry is the project's own — it is what says which repositories may
	// mount the value and whether the credentials service forwards it — so it
	// is written by a project admin (F19's project layer).
	if err := accessGateProject(cmd.Context(), lc, nil, "nothing was written", "changing who may mount a secret"); err != nil {
		return err
	}
	block, err := secretsPolicyBlock(lc, name)
	if err != nil {
		return err
	}
	if cmd.Flags().Changed("repo") {
		return userErr("--repo and the policy flags name different things: %s.%s is the project's own entry, which no repository owns, and a repository's own copy has no policy entry — drop --repo",
			block, pluginwire.Printable(name))
	}
	if o.allReposSet && block != secretsBlockWorkflow {
		// all_repos is a member of the workflow secret's project record: the
		// record's names are workflow secrets (IS1), and a reserved name's reach
		// is its own project_secrets.allow_data_to list. A switch written here
		// would be a setting nothing reads, which is the same failure the proxy
		// refusal above exists to prevent.
		return userErr("%s.%s is a reserved name's own entry, whose reach is its allow_data_to list: --all-repos is a member of a workflow secret's project record, so pass it on a name your local config holds in %s, or name PATTERNs here",
			secretsBlockProject, pluginwire.Printable(name), secretsBlockWorkflow)
	}
	if o.allReposSet {
		// The record's own member, and the local block is not written at all: the
		// block's rule is owner-literal and has no spelling for "every repository
		// of the project, whatever its owner" (O2), so a switch that reached the
		// file would be a setting the loader refuses and the file and the record
		// would disagree. Refused in a coding agent's session first, with the
		// command to run (D1552), and before the file is read, so a refusal leaves
		// both halves untouched.
		if marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); marker != "" {
			return userErr("refusing to write %s in a coding agent's session (%s is set): it admits every repository enrolled in the project to the value, which no plan shows; run this yourself at your own terminal: %s; nothing was written",
				pluginwire.Printable(secretsPolicyAllReposKey(name)), marker, secretsSetPolicyCommand(o, name))
		}
		return secretsPolicyWriteAllRepos(cmd, lc, name, o.allRepos)
	}
	key := block + "." + name + ".allow_data_to"
	command := secretsSetPolicyCommand(o, name)
	if marker := agentMarker(os.Getenv, stdinIsTerminal(cmd.InOrStdin())); marker != "" {
		return userErr("refusing to write %s in a coding agent's session (%s is set); run it at your own terminal: %s; nothing was written",
			pluginwire.Printable(key), marker, command)
	}

	old, err := settingsReadDocument(settingsTarget{kind: settingsDocLocal, path: sel.Path})
	if err != nil {
		return err
	}
	next := old
	switch {
	case len(o.allowDataTo) > 0:
		if next, err = secretsPolicyAddRepos(old, block, name, o.allowDataTo); err != nil {
			return userErr("%s: %v", pluginwire.Printable(key), err)
		}
	case len(o.denyDataTo) > 0:
		if next, err = secretsPolicyRemoveRepos(old, block, name, o.denyDataTo); err != nil {
			return userErr("%s: %v", pluginwire.Printable(key), err)
		}
	}
	after, err := localcfg.Parse(next)
	if err != nil {
		return userErr("the local config this would write does not read back: %v", err)
	}
	// The block's own rules, read on the bytes this would write and on the one
	// entry this command touches: an entry names a repository as owner/name
	// (with "*" inside a segment, never across "/"), and proxy is the Bitbucket
	// token's switch and nothing else's (D493). The sentences are the loader's,
	// so the file and this command cannot part company about what they accept —
	// and the entry alone is validated, so a pre-existing problem in another
	// entry is that entry's to report and not this command's to refuse for.
	if problems := secretsPolicyProblems(block, name, after); len(problems) > 0 {
		return userErr("%s", problems[0].Message)
	}

	typed, why := secretsPolicyTyped(o, block, name)
	what := secretsPolicyWhat(o, block, name, secretsPolicyEntryOf(after, block, name))
	if err := applySettingsEdit(cmd, lc, settingsEdit{
		Path:     sel.Path,
		Old:      old,
		New:      next,
		What:     what,
		Typed:    typed,
		TypedWhy: why,
		Kind:     settingsDocLocal,
		Command:  command,
		Yes:      o.yes,
		DryRun:   secretsPolicyDryRun(o, block, name, old, next),
	}); err != nil {
		return err
	}

	// The record, for a workflow secret: the list the credentials service
	// admits a version-2 fetch by, written beside the local block the same run
	// writes (IS3, D3328). It comes after the file's own compare-and-swap, not
	// before it: the record is the authority the service enforces, and a run
	// that lost the file's race — refused with `changed since it was read:
	// nothing was written` — must not have widened the record on its way there.
	// The list written is the one the file now holds, so the two halves cannot
	// come to say different things. The project block has no record entry — the
	// record names workflow secrets — and a dry run writes neither half.
	if block == secretsBlockWorkflow && !o.dryRun {
		if err := secretsPolicyWriteRecord(cmd, lc, name, secretsPolicyEntryOf(after, block, name).AllowDataTo); err != nil {
			return err
		}
	}

	// `secrets allow` and `secrets deny` end on the one line every settings
	// write ends on, and only when the write happened: a run that named a
	// pattern the entry already holds, or one it does not hold, is the "no
	// change" secretsPolicyAddRepos and secretsPolicyRemoveRepos answer with the
	// unchanged bytes, and `next: fugaro update` beside a `no change` would be a
	// promise about a write that did not happen (workspaceHandoff's own rule).
	// `secrets set` carries no such line and is left exactly as it was, which is
	// what form separates.
	if o.form != "" && yamledit.Changed(old, next) {
		fmt.Fprintln(cmd.OutOrStdout(), "next: fugaro update")
	}
	return nil
}

// secretsPolicyAddRepos adds each repository to the entry's allow_data_to and
// returns the bytes that would hold them. AddListItem is the edit and is tried
// first: it is the one that keeps the file's comments and the shape the operator
// gave the block.
//
// A flow-style list is the one shape it refuses, and it is the shape
// docs/git-providers.md teaches the operator to write — project_secrets:
// { bitbucket-token: { allow_data_to: [myworkspace/*] } }. No command of this
// program wrote that block before this one, so a flow list in it is the
// operator's own hand, and a refusal here would leave the flag unable to reach
// the entry the documentation names. The entry is written again instead, in the
// block style this program writes a list in; the diff and the confirmation show
// that, so the reformatting is never silent.
func secretsPolicyAddRepos(old []byte, block, name string, repos []string) ([]byte, error) {
	lc, err := localcfg.Parse(old)
	if err != nil {
		return nil, fmt.Errorf("the local config does not read back: %w", err)
	}
	entry := secretsPolicyEntryOf(lc, block, name)
	var add []string
	for _, repo := range repos {
		if !slices.Contains(entry.AllowDataTo, repo) {
			add = append(add, repo)
		}
	}
	if len(add) == 0 {
		// The entry already names every repository the run asked for. There is
		// nothing to add, and a rewrite here would reformat a list the run does
		// not change — the refusal below would otherwise be reached for a value
		// AddListItem never refuses for, because it answers a value that is
		// already there before it looks at the list's shape.
		return old, nil
	}
	next := old
	for _, repo := range add {
		out, err := yamledit.AddListItem(next, []string{block, name, "allow_data_to"}, repo)
		if err == nil {
			next = out
			continue
		}
		if yamledit.ReasonOf(err) != yamledit.ReasonFlowCollection {
			return nil, err
		}
		return settingsRewriteList(old, block, name, append(slices.Clone(entry.AllowDataTo), add...), entry.Proxy)
	}
	return next, nil
}

// secretsPolicyRemoveRepos takes each repository out of the entry's
// allow_data_to and returns the bytes that would hold the rest, which is the
// same edit secretsPolicyAddRepos makes in the other direction and is spelled
// the same way: RemoveListItem is tried first, so the file's comments and the
// order the operator gave the list survive, and a repository the list does not
// name is left alone (the command says "no change" rather than rewriting).
//
// A flow sequence is the one shape it refuses — the item of one is not a splice
// this package makes, in either direction, which is why the addition above
// carries the same second half — and it is the shape docs/git-providers.md
// teaches for this entry. The entry is then written again in the block style
// this program writes a list in, with the repositories the file already names
// and its switch, and the removals are made there: the reformatting is not the
// edit, it is what makes the edit possible, and the diff shows both. An entry
// whose last repository goes is left with an empty allow_data_to, which is the
// state the operator asked for: the value is mounted nowhere, and the entry
// stays for the day they name a repository again.
func secretsPolicyRemoveRepos(old []byte, block, name string, repos []string) ([]byte, error) {
	lc, err := localcfg.Parse(old)
	if err != nil {
		return nil, fmt.Errorf("the local config does not read back: %w", err)
	}
	entry := secretsPolicyEntryOf(lc, block, name)
	var drop []string
	for _, repo := range repos {
		if slices.Contains(entry.AllowDataTo, repo) {
			drop = append(drop, repo)
		}
	}
	if len(drop) == 0 {
		return old, nil
	}
	next, err := secretsPolicyRemoveList(old, block, name, drop)
	if yamledit.ReasonOf(err) != yamledit.ReasonFlowCollection {
		return next, err
	}
	shaped, err := settingsRewriteList(old, block, name, entry.AllowDataTo, entry.Proxy)
	if err != nil {
		return nil, err
	}
	return secretsPolicyRemoveList(shaped, block, name, drop)
}

// secretsPolicyRemoveList is the removal itself, one repository at a time, and
// is run twice by secretsPolicyRemoveRepos: once on the bytes as they are, and,
// where those hold a flow list, once on the same entry written in block style.
func secretsPolicyRemoveList(old []byte, block, name string, repos []string) ([]byte, error) {
	next := old
	var err error
	for _, repo := range repos {
		if next, err = yamledit.RemoveListItem(next, []string{block, name, "allow_data_to"}, repo); err != nil {
			return nil, err
		}
	}
	return next, nil
}

// secretsPolicyEntry is the entry of the block the run writes: workflow_secrets
// holds the names project_secrets cannot, so which map is read follows from the
// block and a name never has both.
func secretsPolicyEntryOf(lc *localcfg.Config, block, name string) config.ProjectSecret {
	if block == secretsBlockWorkflow {
		return lc.WorkflowSecrets[name]
	}
	return lc.ProjectSecrets[name]
}

// secretsPolicyProblems validates the one entry this command touches, with that
// block's own rules: config.ValidateProjectSecrets for the reserved names, and
// config.ValidateWorkflowSecrets for the new one — whose key rule is the one
// that keeps a reserved, provider or account name out of it, and whose refusal
// of proxy is D1275.
func secretsPolicyProblems(block, name string, lc *localcfg.Config) []config.Problem {
	one := map[string]config.ProjectSecret{name: secretsPolicyEntryOf(lc, block, name)}
	if block == secretsBlockWorkflow {
		return config.ValidateWorkflowSecrets(one)
	}
	return config.ValidateProjectSecrets(one)
}

// secretsPolicyBlock is the block this run's name has an entry in (D1260): the
// reserved names' project_secrets, or workflow_secrets for a name this local
// config holds there. Every sentence the run prints names the block it found,
// so an operator of either one reads the key the run actually writes.
//
// A name in neither is refused with the key rule's sentence, pointing at both
// blocks: workflow_secrets holds exactly the names project_secrets cannot, so a
// person who wrote a workflow secret there has to read which block does have an
// entry for it.
func secretsPolicyBlock(lc *localcfg.Config, name string) (string, error) {
	if _, held := lc.WorkflowSecrets[name]; held {
		return secretsBlockWorkflow, nil
	}
	if _, reserved := config.ReservedSecrets[name]; reserved {
		return secretsBlockProject, nil
	}
	return "", userErr("%s holds the secrets Fugaro stores project-wide, and %s is not one of %s: it has no %s entry to write, and this local config holds no %s entry for it either — that block is where a repository's own application secret has its entry",
		secretsBlockProject, pluginwire.Printable(name), strings.Join(slices.Sorted(maps.Keys(config.ReservedSecrets)), ", "),
		secretsBlockProject, secretsBlockWorkflow)
}

// secretsPolicyTyped classifies the policy write (D1165, D1171): naming one
// more repository in allow_data_to is a widening — it is one more repository
// the value is mounted in.
//
// The narrowing direction is not, and is here: `secrets deny` takes a
// repository out of the list. A narrowing is not the owner's own step in the sense this classification
// means — it loosens nothing — so it prints no widening sentence; it is still
// refused in a coding agent's session, which is the family's rule and not this
// one's (secretsSetPolicy's fence).
func secretsPolicyTyped(o secretsOptions, block, name string) (bool, string) {
	key := block + "." + pluginwire.Printable(name)
	var parts []string
	if len(o.allowDataTo) > 0 {
		parts = append(parts, key+".allow_data_to is the list of repositories the value is stored for, and naming one more widens where it is mounted")
	}
	if len(parts) == 0 {
		return false, ""
	}
	return true, "this widens what the secret reaches: " + strings.Join(parts, ", and ")
}

// secretsPolicyWhat is the sentence the confirmation shows. The list is the one
// the entry ends up with, read back from the config this would write, and not
// the flag's values: an entry that already names a repository keeps it, and a
// sentence built from the flag would print a shorter list than the file it asks
// to write.
//
// A removal is the one case where the list the run named is not what the
// sentence may print: `secrets deny acme/app` names a repository that is
// deliberately NOT in the list it ends with, so the sentence says what is
// removed and then, like every other form, the list that is left.
func secretsPolicyWhat(o secretsOptions, block, name string, entry config.ProjectSecret) string {
	key := block + "." + pluginwire.Printable(name)
	var parts []string
	switch {
	case len(o.allowDataTo) > 0:
		parts = append(parts, fmt.Sprintf("add %s to %s.allow_data_to, so the repositories it names are [%s]",
			pluginwire.Printable(strings.Join(o.allowDataTo, ", ")), key,
			pluginwire.Printable(strings.Join(entry.AllowDataTo, ", "))))
	case len(o.denyDataTo) > 0:
		parts = append(parts, fmt.Sprintf("remove %s from %s.allow_data_to, so the repositories it names are [%s]",
			pluginwire.Printable(strings.Join(o.denyDataTo, ", ")), key,
			pluginwire.Printable(strings.Join(entry.AllowDataTo, ", "))))
	}
	return "write the policy of " + pluginwire.Printable(name) + ": " + strings.Join(parts, "; ")
}

// secretsPolicyDryRun is the classification a --dry-run answers with: the
// settings write path's own document for the one key this run writes, with no
// entry member — the key is a list or a scalar and not an entry of a block, and
// the value the run would store is not in the document because it is not in the
// run at all.
func secretsPolicyDryRun(o secretsOptions, block, name string, old, next []byte) *settingsDryRun {
	if !o.dryRun {
		return nil
	}
	return &settingsDryRun{
		key:      block + "." + name + ".allow_data_to",
		layer:    settingsLayerLocal,
		oldValue: secretsPolicyValue(old, block, name),
		newValue: secretsPolicyValue(next, block, name),
		jsonOut:  o.asJSON,
	}
}

// secretsPolicyValue is one key's own value in a document, rendered the way
// version 1 renders every value: a list as its members comma-separated, a
// scalar as itself, and "" when the document holds none.
func secretsPolicyValue(data []byte, block, name string) string {
	lc, err := localcfg.Parse(data)
	if err != nil {
		return ""
	}
	entry := secretsPolicyEntryOf(lc, block, name)
	return strings.Join(entry.AllowDataTo, ", ")
}

// secretsSetPolicyCommand is the command a refusal in a coding agent's session
// prints for the person to run at their own terminal: this same write, spelled
// whole, with the flag's values quoted so a name from the command line cannot
// become a second token of the command the person pastes.
//
// A removal is spelled as `secrets deny`, the form that makes it, and not as a
// `secrets set` flag: there is no flag for taking a repository out, and a
// refusal that printed one would send the person to a command that does not
// exist. A run that came in through `secrets allow` is spelled in that form
// too, so the person pastes the command they reached for rather than its
// `secrets set` equivalent.
func secretsSetPolicyCommand(o secretsOptions, name string) string {
	switch o.form {
	case "allow":
		parts := []string{selfCommand(), "secrets", "allow", quoteWord(name)}
		for _, repo := range o.allowDataTo {
			parts = append(parts, quoteWord(repo))
		}
		if o.allReposSet {
			parts = append(parts, "--all-repos="+strconv.FormatBool(o.allRepos))
		}
		return strings.Join(parts, " ")
	case "deny":
		parts := []string{selfCommand(), "secrets", "deny", quoteWord(name)}
		for _, repo := range o.denyDataTo {
			parts = append(parts, quoteWord(repo))
		}
		return strings.Join(parts, " ")
	}
	parts := []string{selfCommand(), "secrets", "set", quoteWord(name)}
	if len(o.allowDataTo) > 0 {
		parts = append(parts, "--allow-data-to", quoteWord(strings.Join(o.allowDataTo, ",")))
	}
	return strings.Join(parts, " ")
}

// projectScopeName reports whether a no-flag `secrets set name` stores
// project-wide in this installation, so that neither --repo nor
// --project-wide is needed (D2, plan Task 2.1 steps 1 and 3b):
//
//   - a name the owner already allow-listed in project_secrets -- their
//     explicit opt-in under #343, which the new default now reaches without
//     a flag;
//   - a reserved secret D2 swept in (config.ProjectScopeByDefault): the API
//     key and the GitHub App key -- bitbucket-token is not one of them, and
//     keeps the repository scope it has whenever it is not allow-listed;
//   - a model provider's own key (accepted project-wide with no list, §3a);
//   - a named Claude account's token whose account lists a repository;
//   - a workflow secret whose workflow_secrets entry lists a repository
//     (D1265): the entry is the whole gate, so with no entry -- or one that
//     is present and empty -- there is no project copy this command could
//     mean, and the repository scope stands.
//
// repo is the checkout's repository, "" when the command runs outside one. It
// is the argument that matters (code review, low): "project_secrets lists
// someone, so the name has a project-wide meaning" answered for the list
// rather than for the repository in hand, and the bare command then wrote the
// shared copy from a checkout the entry excludes -- over the value the
// repositories it does list mount, from a checkout that may not mount it. With
// a repository in hand the answer is infra.ProjectSecretCandidate's, the one
// function that answers eligibility and the same answer init's secrets stage
// stores by (initsecrets.go projectScope); outside a checkout there is no
// repository whose own copy the person could have meant, and the repo-unaware
// answer stands.
//
// The bare claude-oauth-token is none of these: it is the default account's
// own, and it keeps the refusal and the repository scope it has on main. A
// workflow secret is the last of them only through an entry that lists a
// repository; with no entry it keeps the repository scope it has on main.
func projectScopeName(lc *localcfg.Config, name, repo string) bool {
	if repo != "" {
		_, ok := infra.ProjectSecretCandidate(lc, name, repo)
		return ok
	}
	if ps, ok := lc.ProjectSecrets[name]; ok && len(ps.AllowDataTo) > 0 {
		return true
	}
	if ps, ok := lc.WorkflowSecrets[name]; ok && len(ps.AllowDataTo) > 0 {
		return true
	}
	if config.ProjectScopeByDefault(name) {
		return true
	}
	if _, ok := config.ProviderBySecret(lc.Providers, name); ok {
		return true
	}
	if _, ok := config.ClaudeAccountBySecret(lc.ClaudeAccounts, name); ok {
		return true
	}
	return false
}

// checkoutRepoOrEmpty is the checkout's repository for the scope decision:
// checkoutRepo's answer when the working directory is inside a checkout, and
// "" when it is not one at all. The two are not the same case, and folding
// them together was the bug (code review, high): with no checkout there is no
// repository whose own copy the person could have meant, so the repo-unaware
// answer is the honest one; standing *in* a checkout whose origin cannot be
// read is a repository in hand that this command failed to name — the
// repo-unaware branch of projectScopeName answers for the list rather than for
// that repository, and the bare command then wrote the shared copy (a D2-swept
// name, or a project_secrets entry listing someone) from a checkout the entry
// may exclude, over the value the repositories it lists mount. That case
// refuses, and names both spellings that say where the value goes without a
// checkout's help: --repo OWNER/NAME, and --project-wide for the project's own
// copy (an explicit scope statement, which needs no repository at all — the
// caller consults the checkout only where it decides something).
//
// resolveSecretRepo reports a missing repository too, and only on the path that
// needs one.
func checkoutRepoOrEmpty(ctx context.Context) (string, error) {
	if !inCheckout(ctx) {
		return "", nil
	}
	repo, err := checkoutRepo(ctx, ".")
	if err != nil {
		return "", userErr("this is a checkout whose origin cannot be read (%v), so which repository the value is stored for is unknown: pass --repo <owner/name>, or store the project's copy instead with --project-wide, both of which say where the value goes without the checkout's help — or add an origin here with 'git remote add origin <url>'", err)
	}
	return repo, nil
}

// inCheckout reports whether the working directory is inside a git checkout at
// all, which is what tells "no repository in hand" from "a repository this
// command cannot name". A git that is missing or refused fails it too, and that
// is the same answer: nothing here can name a repository.
func inCheckout(ctx context.Context) bool {
	return gitCmd(ctx, ".", "rev-parse", "--show-toplevel").Run() == nil
}

// projectSecretRefusal is the one message every --project-wide eligibility
// refusal uses. path is the config field the owner would have to fill in
// (project_secrets.<name>.allow_data_to, or a named account's own), stated
// with Printable since a name reaching here is config-sourced. It names the
// other intent as well: an entry that allows nobody (D2's sweep plus an
// explicit empty list, or an empty account list) is exactly the case where the
// person typing the bare command meant one repository's own copy, and the
// refusal is the only thing they see (code review, low).
func projectSecretRefusal(name, path string) error {
	return userErr("%s is not stored project-wide: %s must list at least one repository in allow_data_to, or store it for one repository instead (fugaro secrets set <name> --repo <repository>)",
		pluginwire.Printable(name), path)
}

// projectWideAccepted reports whether `fugaro secrets set name --project-wide`
// would be accepted for this installation's local config: the eligibility
// checks of design §4 (S1), in its fixed order, and the one place they are
// decided -- secretsSetProjectWide refuses with projectWideRefusal's message
// exactly when this is false, and the note that offers the flag as the other
// intent (projectWideHint) asks this same function before it offers it.
//
//  1. a reserved name (config.ReservedSecrets, which takes claude-oauth-token
//     first, so it never falls through to the named-account branch): a name
//     D2 swept in (config.ProjectScopeByDefault -- the API key and the GitHub
//     App key) is accepted with no project_secrets entry at all, and an entry
//     the owner wrote still decides when there is one -- a list that is
//     present and empty keeps meaning "nobody". The bare claude-oauth-token is
//     not swept in and still needs an entry with a non-empty allow_data_to;
//  2. an entry of workflow_secrets whose allow_data_to names at least one
//     repository (D1265): this block's entry is the whole gate, so a name
//     with no entry, or with one that is present and empty, has no
//     project-wide meaning here at all -- there is no sweep to fall back on
//     (D1262), unlike point 1;
//  3. a model provider's own key is accepted unconditionally -- no condition
//     on allow_data_to at all (§3a: an absent list is a valid, intentional
//     "available to every repository" state for a provider, not a reason to
//     refuse storage, unlike points 1 and 2);
//  4. a named Claude account's derived secret needs its own non-empty
//     allow_data_to (the bare claude-oauth-token is point 1's, via
//     ClaudeAccountBySecret's implicit default);
//  5. anything else -- a name no block holds -- has no project-wide meaning
//     and is refused (§3).
func projectWideAccepted(lc *localcfg.Config, name string) bool {
	// An account's token has no list (D4203); accountTokenFence is its gate.
	if name == config.ClaudeOAuthToken {
		return true
	}
	if _, reserved := config.ReservedSecrets[name]; reserved {
		ps, listed := lc.ProjectSecrets[name]
		// The owner's own entry is the explicit opt-in #343 had, and the answer
		// a D2 default must not overrule; with no entry, D2's sweep decides.
		return (listed && len(ps.AllowDataTo) > 0) || (!listed && config.ProjectScopeByDefault(name))
	}
	// The new block, with point 1's shape and none of its second half (D1265,
	// D1262): an entry present with a non-empty allow_data_to is accepted, and
	// there is no sweep to fall back on -- an absent entry is refused like a
	// present and empty one, because that block's entry is the whole gate.
	// Asked before the provider and account branches, which cannot answer for a
	// name this block holds: the loader refuses a provider's or an account's
	// name as a key here (ValidateWorkflowSecrets, localcfg's own two checks).
	if ps, listed := lc.WorkflowSecrets[name]; listed {
		return len(ps.AllowDataTo) > 0
	}
	if _, ok := config.ProviderBySecret(lc.Providers, name); ok {
		return true // accepted unconditionally (§3a)
	}
	if _, ok := config.ClaudeAccountBySecret(lc.ClaudeAccounts, name); ok {
		return true
	}
	// A key credential's own derived secret (MC22): declared as a key type, and
	// named Claude account's is, because a credential is bounded as an account
	// is — claude_accounts.<credential>.allow_data_to names the repositories
	// the credential's key may be sent to, and it is what `fugaro accounts add
	// --type openrouter|anthropic` writes before the value is stored here. A
	// name in the namespace whose credential is not declared with a key type
	// is not one (keyCredentialBySecret), so a claude-oauth credential's
	// derived key name cannot collect a copy nothing reads.
	if _, ok := keyCredentialBySecret(lc, name); ok {
		return true
	}
	return false
}

// keyCredentialBySecret is CredentialBySecret's second half: the credential a
// derived key name belongs to, when the config declares that credential as one
// of the two key types. A name merely shaped like one belongs to no credential
// — nothing would read that container — and a name whose credential is declared
// another type is not one either: a claude-oauth credential's value is the
// Claude account's own token, under the family claude_accounts already owns.
func keyCredentialBySecret(lc *localcfg.Config, secret string) (string, bool) {
	name, ok := config.CredentialBySecret(secret)
	if !ok {
		return "", false
	}
	cred, declared := config.CredentialNamed(lc.Credentials, name)
	if !declared || !config.KeyCredentialType(cred.Type) {
		return "", false
	}
	return name, true
}

// projectWideRefusal is what `secrets set name --project-wide` reports when
// projectWideAccepted is false: the config field the owner would have to fill
// in, or, for a name with no project-wide meaning at all, that fact. Read in
// the same order as projectWideAccepted, so the two cannot disagree about
// which case a name is in.
func projectWideRefusal(lc *localcfg.Config, name string) error {
	if _, reserved := config.ReservedSecrets[name]; reserved {
		return projectSecretRefusal(name, "project_secrets."+pluginwire.Printable(name))
	}
	// Read in the same position as projectWideAccepted's, so the two answer
	// for the same block: a name this one lists and refuses can only be the
	// present-and-empty entry.
	if _, listed := lc.WorkflowSecrets[name]; listed {
		// Not projectSecretRefusal's sentence: its --repo way out stores nothing
		// for a workflow's own secret (D2313).
		return userErr("%s is not stored: workflow_secrets.%s lists no repository; add one with '%s secrets allow %s <owner/name>'",
			pluginwire.Printable(name), pluginwire.Printable(name), selfCommand(), quoteWord(name))
	}
	// Read in the same position as projectWideAccepted's branch, so the two
	// answer for the same names: a name in the key credential namespace that
	// reached this sentence is one whose credential is not declared as a key
	// type, and the sentence says which of the two reasons it is rather than
	// naming a field the owner could fill in and still not store under.
	if cred, ok := config.CredentialBySecret(name); ok {
		// The two states a name of the namespace is in when it is no declared
		// key credential's are `fugaro creds set`'s own (creds.go's
		// keyCredentialDeclarationRefusal), because they are one rule at the two
		// write paths: this command refuses the container as a project-wide
		// secret, and that one refuses the entry.
		if err := keyCredentialDeclarationRefusal(lc, name, cred); err != nil {
			return err
		}
	}
	if p, ok := config.ReservedProviderSecret(lc.Providers, name); ok {
		// Reserved for a configured provider's key and not that provider's own
		// secret, so the generic sentence below would be wrong about the name
		// ("no project-wide meaning"): it has one, and it is not this
		// command's to write. Read in the same order as projectWideAccepted,
		// which refuses it for the same reason.
		return providerConventionRefusal(p, name)
	}
	if config.RepoLevelSecret(name) {
		return userErr("%s is not stored: add workflow_secrets.%s.allow_data_to to your local config, or a providers entry if it is a model provider's key",
			pluginwire.Printable(name), pluginwire.Printable(name))
	}
	return userErr("%s has no project-wide meaning: only a reserved secret (%s), a model provider's key, or a named Claude account's token is stored project-wide",
		pluginwire.Printable(name), strings.Join(slices.Sorted(maps.Keys(config.ReservedSecrets)), ", "))
}

// projectWideHint words the other intent the note in secretsSet offers: the
// flag, when `secrets set name --project-wide` would be accepted for it, or
// the edit that makes it accepted when it would not. Only a name whose entry
// is present and empty gets the second form -- the one state where the name
// has a project-wide shape (ProjectScopeByDefault for a reserved name, the
// entry itself for a workflow one), the note therefore fires for a checkout
// the entry does not list, and the flag would still refuse
// (projectWideAccepted). Offering it there would send the person to a command
// that fails; naming the field is what gets them where they meant to go, and
// the reading is the same "present and empty means nobody" projectSecretRefusal
// states. The field named is the one the entry lives in, since a hint that
// pointed at the other block would name a key this name can never have.
func projectWideHint(lc *localcfg.Config, name string) string {
	if projectWideAccepted(lc, name) {
		return "`fugaro secrets set <name> --project-wide` stores it for the project instead"
	}
	field := "project_secrets." + pluginwire.Printable(name) + ".allow_data_to"
	if _, listed := lc.WorkflowSecrets[name]; listed {
		field = "workflow_secrets." + pluginwire.Printable(name) + ".allow_data_to"
	}
	return fmt.Sprintf("storing it for the project instead needs %s to list the repositories it is meant for: while it is present and empty nobody may mount the project copy, so `fugaro secrets set <name> --project-wide` is refused until it names at least one repository",
		field)
}

// secretsSetProjectWide stores name's value once for the whole Fugaro
// project (design docs/project-secrets/spec.md §4). Eligibility is
// projectWideAccepted's decision, and it runs before any value is read.
//
// The value is answered for the caller to clear, and only on the one branch
// that reads one — the project container's. A provider key's write and a
// workflow secret's are the bundle's and the intake's and read their value
// elsewhere, so they answer none (A2 reads the container branch's bytes).
func secretsSetProjectWide(run *stepRun, cmd *cobra.Command, st *report.Step, env *cloudEnv, o secretsOptions, name string) (string, string, []byte, error) {
	if !projectWideAccepted(env.lc, name) {
		return "", "", nil, projectWideRefusal(env.lc, name)
	}
	// A provider's own secret stored project-wide is the project's ONE entry
	// (KS2, R2, D3671): provider-key--<provider>, written once for the project
	// and not once per repository, because a repository's own entry is now an
	// override of it (D3672) rather than the only place the key lives. It writes
	// no container — the project's copy included — and what the person reads
	// here is the entry the write left and the repositories that still hold
	// their own entry, which is the one thing a rotation has to say (F19).
	//
	// The reach is not the writer's to widen: D3670 has the provider route bound
	// by the policy's allow-list and the provider's own allow_data_to.
	if provider, isProvider := config.ProviderBySecret(env.lc.Providers, name); isProvider {
		// D3006: a provider key is the whole project's, so the person who writes
		// one is a project owner. That gate is inside the store, before the value
		// is read.
		id, version, overrides, err := providerKeyBundleStore(run, cmd, st, env.lc, provider, name, nil, true, o.asJSON)
		if err != nil {
			return "", "", nil, err
		}
		fmt.Fprint(cmd.ErrOrStderr(), providerKeyProjectWrittenLine(env.lc, provider, overrides, version))
		return id, version, nil, nil
	}
	// The credential's own derived name is a provider key's second spelling
	// (providerKeySecretCredential): the name is in the key credential namespace,
	// it is a credential a pool may list, and the value under it is the key of
	// the provider the credential is named after. It writes the same project
	// entry as the provider's own secret does, and no container: `fugaro creds
	// set credential-<name>-key` is the command that spells this write for a
	// runner path today, and a container written under this name would be one
	// the service never reads (F33).
	if credential, isRunnerKey := providerKeySecretCredential(env.lc, name); isRunnerKey {
		id, version, overrides, err := providerKeyBundleStore(run, cmd, st, env.lc, credential, name, nil, true, o.asJSON)
		if err != nil {
			return "", "", nil, err
		}
		fmt.Fprint(cmd.ErrOrStderr(), providerKeyProjectWrittenLine(env.lc, credential, overrides, version))
		return id, version, nil, nil
	}
	noteRepoCopies(cmd, env, name)
	// A workflow's own secret is the project's second class of shared value,
	// and it is stored through the installation's intake as fugaro_p_<name>
	// (IS4, D3323, D3324) rather than in the project-wide container this
	// function writes: the container is the intake's, the marker that keeps the
	// two classes from being written over each other is written with it (F18,
	// G2), and the credentials service serves this class of name from its own
	// prefix. The note below is the one sentence the class is told in, and it
	// carries the reach the project-wide one carries: who mounts the copy is
	// the question for both.
	if _, workflow := env.lc.WorkflowSecrets[name]; workflow {
		id, version, err := secretsSetWorkflowSecret(run, cmd, env, o, name)
		return id, version, nil, err
	}
	labels := map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: env.lc.Name, gcp.LabelSecret: name}
	id := gcp.ProjectSecretID(env.lc.Name, name)
	_, version, value, err := storeSecret(run, cmd, env, o, id, labels, name)
	if err != nil {
		return "", "", nil, err
	}
	// Plan Task 2.1 step 3: the reach is stated where the person storing the
	// value reads it, in one sentence, because D2 is a default that shares a
	// value with repositories the operator did not name on this command line.
	// The reach is projectReach's answer, never a fixed "every enrolled
	// repository" (code review, low): an entry that lists repositories is
	// reachable by those and no others, and the sentence is what a person uses
	// to decide whether storing the shared copy is safe. The profile is named
	// as the boundary, since inside a shared job no IAM boundary separates
	// repositories. On stderr, so --json's stdout stays the document alone.
	//
	// It is one sentence about one class of value, and the name reaching this
	// path is a credential's: a name a workflow declares is stored through the
	// intake above, in a container of its own, and its own note says the same
	// reach in the workflow's own words (IS4, F18).
	fmt.Fprintf(cmd.ErrOrStderr(), "note: %s is stored project-wide for %s, where %s. Inside a shared job there is no IAM boundary between repositories: the job shape is the boundary.\n",
		pluginwire.Printable(name), pluginwire.Printable(env.lc.Name), projectReach(env.lc, name, nil))
	return id, version, value, nil
}

// noteRepoCopies says, before a project copy's value is read, which repositories
// still hold their own copy of name.
func noteRepoCopies(cmd *cobra.Command, env *cloudEnv, name string) {
	// A repository that still holds its own copy is named, and it is named to
	// say the opposite of what it once did: a shared job mounts only the
	// project's copy (projectJobSecrets), so this version is the one those
	// repositories read and the repository's own copy is ignored, not the
	// other way round (D2313). Said before the value is read, so the person
	// knows the reach before typing it, and on stderr, so --json's stdout
	// stays the document alone. Names only, never a value: the check is a
	// listing.
	if repos, err := repoCopiesWithVersions(cmd.Context(), env, name); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(),
			"note: a repository's own copy of %s could not be read (%s); a shared job mounts only the project's copy, which every run reads (D2313)\n",
			pluginwire.Printable(name), oneLine(err.Error()))
	} else if len(repos) > 0 {
		// The list is the local config's repositories (repoCopiesWithVersions
		// matches a copy by the ID its own slug derives, and a slug cannot be
		// turned back into an owner/name), so a repository this local config
		// does not list is not named here and reads this copy all the same --
		// said, because the note is read as "these and no others".
		fmt.Fprintf(cmd.ErrOrStderr(),
			"note: %s is also stored in a repository's own copy in %s, which a shared job ignores: those repositories read this project copy (D2313)\n",
			pluginwire.Printable(name), pluginwire.Printable(strings.Join(repos, ", ")))
	}
}

// secretsSetWorkflowSecret stores a secret a workflow declares, once for the
// project, through the installation's secrets intake as fugaro_p_<name> (IS4,
// D3323, D3324).
//
// The container is the intake's and not this process's, which is the whole
// point of the task: the intake's own account holds the write, the person's
// own Google ID token is the caller — and an admin on the installation's
// derived admin list is the only caller the shared prefix admits (D1935,
// D1940) — so no person's credentials hold a write of the container the other
// repositories' jobs mount. The marker the request asks for (F18, G2) is
// written into the container at create and is what keeps this class of value
// apart from a project-shared credential of the same name: neither class is
// ever written into the other's container, and a value stored under a name
// meant for the other class has one way back, which both refusals name.
//
// The order is secretsIntakeSet's, for its reason: the refusals, then the
// address (from the local config, before a person is ever prompted for a
// credential), then the value, then the call. Nothing here reaches this
// process's Secret Manager client at all — the store is not even opened — so
// there is no path by which the value becomes a container of the person's.
//
// The one line printed says what was written and by which path, in the shape
// the project-wide store's note has: the container the jobs mount, and the
// entry whose allow_data_to decides who mounts it, because the person reading
// it is deciding whether one value for many repositories is safe.
func secretsSetWorkflowSecret(run *stepRun, cmd *cobra.Command, env *cloudEnv, o secretsOptions, name string) (string, string, error) {
	ctx := cmd.Context()
	if err := secretsIntakeRefusal(os.Getenv, "stored"); err != nil {
		return "", "", err
	}
	serviceURL, err := secretsIntakeServiceURL(ctx, o.cloud, "stored")
	if err != nil {
		return "", "", err
	}
	value, err := readStoreValue(run, cmd, name)
	if err != nil {
		return "", "", err
	}
	defer clear(value)
	answer, err := storeWorkflowSecret(ctx, serviceURL, name, value)
	if err != nil {
		return "", "", err
	}
	intakeWriteWaitsForService(cmd, env.lc)
	if o.asJSON {
		// The project-wide store's document, whole: a reader of --json reads
		// the container and the version, and which command wrote it is the
		// same question over both classes of project secret.
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]string{"project": env.lc.Name, "secret": answer.ID, "version": answer.Version}); err != nil {
			return "", "", err
		}
	}
	noteWorkflowSecretStored(cmd, env, name, answer.ID)
	return answer.ID, answer.Version, nil
}

// storeWorkflowSecret stores one value under the project's shared prefix, marked
// as a workflow's own secret.
func storeWorkflowSecret(ctx context.Context, serviceURL, name string, value []byte) (intake.SecretAnswer, error) {
	return secretsIntakeStore(ctx, serviceURL, intake.CreateRequest{
		Scope:          intake.ScopeShared,
		Name:           name,
		Value:          base64.StdEncoding.EncodeToString(value),
		WorkflowSecret: true,
	}, "a workflow's secret is stored")
}

// noteWorkflowSecretStored says which container holds the value and who may
// mount it.
func noteWorkflowSecretStored(cmd *cobra.Command, env *cloudEnv, name, id string) {
	fmt.Fprintf(cmd.ErrOrStderr(),
		"note: %s is a workflow's own secret, stored once for the project as %s through the installation's secrets intake, where %s. Inside a shared job there is no IAM boundary between repositories: the job shape is the boundary. A workflow's own secret (workflows.<n>.secrets) is shared this way only through its workflow_secrets entry, and that entry's allow_data_to is what decides which repositories mount the copy.\n",
		pluginwire.Printable(name), pluginwire.Printable(id), projectReach(env.lc, name, nil))
}

// projectReach words who may mount a project copy of logical, for the note
// above: the repositories an allow_data_to that names them lists, or the whole
// project's enrolled set. "Every enrolled repository can mount it -- every
// repository a published policy admits, or, with no policy published, every
// repository this local config knows" is the default, and it is false of an
// entry that restricts the reach: project_secrets and claude_accounts read as
// "absent or empty means nobody", and a provider's key is any repository only
// when its allow_data_to is absent (design §3a) -- the same readings
// projectSecretAllowed gives the --project-wide listing, so the two surfaces
// cannot disagree. A list that names repositories with a `*` in a segment is
// the one case the list alone understates: it reaches the repositories it
// matches, present and future, so the sentence says that too rather than
// leaving the reader to read a pattern as a list.
//
// p is the project's published policy, and it is a third source for the one
// name the node carries a project_secrets-derived block for (SD17): a machine
// whose local config holds no project_secrets.bitbucket-token entry reads the
// allow-list the owner published, which is what admitted the repository to the
// project copy in the first place -- so the sentence says where that list came
// from rather than telling a person storing the shared copy that no repository
// can mount it. nil is a caller that read no node, and the local config's
// answer is then the only one, exactly as before. `secrets set`'s own note
// passes nil and is right to: that path reaches the project container only
// through a local entry (projectWideAccepted), so its reach is never the
// node's.
func projectReach(lc *localcfg.Config, logical string, p *projectpolicy.Policy) string {
	repos := projectSecretAllowed(lc, logical)
	switch {
	case slices.Contains(repos, "any repository") || slices.Contains(repos, "*"):
		return "every enrolled repository can mount it -- every repository a published policy admits, or, with no policy published, every repository this local config knows"
	case len(repos) == 0:
		if node := nodeReach(logical, p); node != "" {
			return node
		}
		return "no repository can mount it: its allow_data_to lists none, and absent or empty means nobody"
	default:
		reach := fmt.Sprintf("only the repositories its allow_data_to lists can mount it (%s), whatever a published policy admits",
			pluginwire.Printable(strings.Join(repos, ", ")))
		if slices.ContainsFunc(repos, func(r string) bool { return strings.Contains(r, "*") }) {
			// A wildcard is a pattern, not a list read once: the repositories
			// it will match are not the ones it spells out, and nothing else
			// in the sentence says that onboarding one mounts the copy with no
			// further edit to the entry. A person deciding whether to store the
			// shared copy is who has to know it (D1273), so the clause is in
			// the same sentence as the list, in the shape SECURITY.md's
			// Bitbucket token warning already uses for the same field.
			reach += ", and a `*` in an entry reaches every repository it matches now and later, so one onboarded afterwards mounts the copy with nothing else to do"
		}
		return reach
	}
}

// nodeReach is projectReach's third source: the reach the project's published
// policy states for the one name it carries a project_secrets-derived block
// for, read where this machine's local config names nobody -- which is the
// machine SD17 is about, and the one where "no repository can mount it" would
// be false of the list that admitted the repository. "" is every other case,
// and the local answer then stands.
func nodeReach(logical string, p *projectpolicy.Policy) string {
	if logical != config.BitbucketSecret || p == nil || p.BitbucketToken == nil || len(p.BitbucketToken.AllowRepos) == 0 {
		return ""
	}
	reach := fmt.Sprintf("only the repositories the project's published policy admits can mount it (%s, the list %s carries for project_secrets.%s, which this machine's local config does not)",
		pluginwire.Printable(strings.Join(p.BitbucketToken.AllowRepos, ", ")), projectpolicy.PathShared(), pluginwire.Printable(logical))
	if slices.ContainsFunc(p.BitbucketToken.AllowRepos, func(r string) bool { return strings.Contains(r, "*") }) {
		reach += ", and a `*` in an entry reaches every repository it matches now and later, so one onboarded afterwards mounts the copy with nothing else to do"
	}
	return reach
}

// repoCopiesWithVersions are the local config's repositories whose own copy
// of logical holds an enabled version: exactly the copies that win over the
// project copy (design §5, "repo overrides project" has no
// override-the-override), so a project-wide rotation does not reach them
// until each one's last enabled version is disabled (design §6 step 4a).
//
// It is metadata only -- the listing counts enabled versions and reads no
// value -- and it names repositories, never a container: a repository is
// matched by the ID its own slug derives (gcp.SecretID), the one direction
// that works, since a slug is lossy and cannot be turned back into an
// owner/name. A copy belonging to a repository this local config does not
// know is therefore not named; the local config is the operator's own view of
// their project, which is also what "every enrolled repository" means before
// a policy is published.
func repoCopiesWithVersions(ctx context.Context, env *cloudEnv, logical string) ([]string, error) {
	sm, err := gcp.NewSecrets(ctx, env.gcp)
	if err != nil {
		return nil, err
	}
	list, err := sm.List(ctx, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelSecret: logical})
	if err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(list))
	for _, s := range list {
		if s.Latest != "" {
			live[s.ID] = true
		}
	}
	var out []string
	for _, repo := range slices.Sorted(maps.Keys(env.lc.Repos)) {
		slug, err := task.Slug(env.lc.Repos[repo].Provider, repo)
		if err != nil {
			continue // a repository name the local config holds but no slug can carry
		}
		if live[gcp.SecretID(slug, logical)] {
			out = append(out, repo)
		}
	}
	return out, nil
}

// storeSecret reads name's value (stdin, or a hidden prompt on a terminal)
// and stores it as a new version of id with labels, printing neither the
// value nor anything a server echoed back.
//
// The value is answered for the caller to clear, and it is the SAME bytes the
// read returned rather than a second copy: `accounts add` writes one token into
// the project container and into the credentials bundle, and the second write
// needs the bytes the first one stored (A2, D4151). A read the store refuses
// answers no value at all.
func storeSecret(run *stepRun, cmd *cobra.Command, env *cloudEnv, o secretsOptions, id string, labels map[string]string, name string) (string, string, []byte, error) {
	ctx := cmd.Context()
	sm, err := gcp.NewSecrets(ctx, env.gcp)
	if err != nil {
		return "", "", nil, remote(err)
	}
	value, err := readStoreValue(run, cmd, name)
	if err != nil {
		return "", "", nil, err
	}
	version, err := sm.Set(ctx, id, value, labels)
	if err != nil {
		// A server may echo what it received, raw or base64 as sent.
		msg := agent.Redact(err.Error(), []string{string(value), base64.StdEncoding.EncodeToString(value)})
		clear(value)
		if errors.Is(err, gcp.ErrForeignSecret) {
			return "", "", nil, userErr("%s; refusing to add a version to it", msg)
		}
		return "", "", nil, remote(errors.New(msg))
	}

	if o.asJSON {
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetIndent("", "  ")
		if err := enc.Encode(map[string]string{"project": env.lc.Name, "secret": id, "version": version}); err != nil {
			clear(value)
			return "", "", nil, err
		}
	}
	return id, version, value, nil
}

// readStoreValue is the ONE read of the value a store is given: from a
// terminal a hidden prompt on stderr, otherwise stdin to EOF, with one
// trailing newline dropped and said (readSecret's rules), and the value held by
// the run for the rest of the command so a server or a child that echoes it
// back reaches neither the run's own output nor its log (F6).
//
// It is storeSecret's own read, extracted when a provider key's store became a
// second caller of it (KS2): the two stores write different containers and read
// a value the same way, and two reads would be two places the redaction rules
// could drift. The caller clears the bytes.
//
// The hidden prompt is read with the line in flight taken down: a frame drawn
// on the line the prompt is written on swallows it and the answer typed under
// it (G1).
func readStoreValue(run *stepRun, cmd *cobra.Command, name string) ([]byte, error) {
	var value []byte
	err := run.ask(func() error {
		var rerr error
		value, rerr = readSecret(cmd.Context(), cmd.InOrStdin(), cmd.ErrOrStderr(), name, name == multilineSecret)
		return rerr
	})
	if err != nil {
		return nil, err
	}
	run.hold(value)
	return value, nil
}

// readSecret reads the value of secret name. From a terminal it prompts on
// prompt and reads without echo (see readHidden), through the one value entry
// every other value comes through (readValue's hidden path, D1540); otherwise
// it reads in to EOF. It drops one trailing "\n" or "\r\n" (and notes that on
// prompt), and refuses a value that is empty, shorter than the redaction
// floor, over 64 KiB, holds a NUL, or, unless multiline, spans lines or has
// whitespace at either end. Errors never quote the value.
func readSecret(ctx context.Context, in io.Reader, prompt io.Writer, name string, multiline bool) ([]byte, error) {
	var raw []byte
	// The hidden prompt needs a file to take the echo off, so the reader the
	// hidden path is handed is the file itself, not just a stream a terminal
	// was reported for (readValueIn's own check says the same thing in one
	// place): a stream that is not one is a value read to EOF like any pipe.
	if f, ok := in.(*os.File); ok && stdinIsTerminal(in) {
		if multiline {
			return nil, userErr("%s spans several lines, which the hidden prompt can't take; redirect it from a file: fugaro creds set %s < FILE", name, name)
		}
		b, err := readValueIn(ctx, f, prompt, valueSpec{what: name, secret: true})
		if err != nil {
			return nil, err
		}
		raw = b
	} else {
		// Room for the limit plus a trailing "\r\n", and one byte to spot more.
		b, err := io.ReadAll(io.LimitReader(in, maxSecretBytes+3))
		if err != nil {
			return nil, userErr("reading the value from stdin: %v", err)
		}
		raw = b
		if t, ok := bytes.CutSuffix(raw, []byte("\n")); ok {
			raw, _ = bytes.CutSuffix(t, []byte("\r"))
			fmt.Fprintln(prompt, "note: dropped the value's trailing newline")
		}
	}
	if err := validateSecret(raw, multiline); err != nil {
		return nil, err
	}
	return raw, nil
}

// validateSecret is the rules every stored value meets, whatever way it
// came in: not empty, at least the redaction floor, within Secret Manager's
// limit, no NUL, and, unless multiline, one line with no whitespace at either
// end. Errors never quote the value.
func validateSecret(raw []byte, multiline bool) error {
	switch {
	case len(raw) == 0:
		return userErr("the value is empty; pipe it in on stdin or paste it at the prompt")
	case len(raw) < minSecretBytes:
		return userErr("the value is shorter than %d bytes, too short to redact from logs", minSecretBytes)
	case len(raw) > maxSecretBytes:
		return userErr("the value is over Secret Manager's 64 KiB limit")
	case bytes.IndexByte(raw, 0) >= 0:
		return userErr("the value holds a NUL byte")
	case !multiline && bytes.ContainsAny(raw, "\r\n"):
		// The sentence names the command that stores a PEM rather than this
		// one's family, because one of the families that reaches it — the
		// intake's `secrets user`/`shared` — refuses that name by the grammar
		// (R7), and a refusal pointing at a name it would refuse again is a
		// dead end.
		return userErr("the value spans several lines; the one value that does is %s (a PEM), and `fugaro creds set %s` is the command that stores it", multilineSecret, multilineSecret)
	case !multiline && len(bytes.TrimSpace(raw)) != len(raw):
		return userErr("the value starts or ends with whitespace, most likely a copy-and-paste slip")
	}
	return nil
}

// errCancelled is a read abandoned by Ctrl-C (or SIGTERM). It is exit 1,
// within the CLI's 0/1/2 contract (design §9.1), not the shell's 130.
var errCancelled = &ExitError{Code: ExitUserError, Err: errors.New("cancelled; nothing was stored")}

// readHidden prompts for name's value on prompt and reads one line from the
// terminal f without echo, drawing a * per character as it arrives. The
// engine (readHiddenRaw) restores the terminal on every exit; after a ctx
// cancel its reading goroutine stays blocked, so this assumes the process
// exits soon after, as fugaro does once the command returns.
func readHidden(ctx context.Context, f *os.File, prompt io.Writer, name string) ([]byte, error) {
	return readHiddenLine(ctx, f, prompt, "Paste the value for "+name+" (input hidden), then press Enter: ")
}

// readHiddenLine is readHidden with the prompt's own text.
func readHiddenLine(ctx context.Context, f *os.File, prompt io.Writer, text string) ([]byte, error) {
	fd := int(f.Fd())
	b, err := readHiddenRaw(ctx, f, prompt, text, func(before, after int) {
		w, h, _ := term.GetSize(fd) // unknown size draws 0, which starRender answers with a fresh line
		_, _ = prompt.Write(starRender(starGeom{w, h, text}, before, after))
	}, nil)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(prompt, "received %d characters\n", utf8.RuneCount(b))
	return b, nil
}

// The SCOPE column's values: where a listed secret's value comes from.
const (
	scopeRepo            = "repo"
	scopeProject         = "project"
	scopeProjectOverride = "project, repo override stored"
	// scopeWorkflow is a workflow's own secret, stored once for the project
	// through the intake (fugaro_p_<name>, IS4/D3323): the copy the
	// credentials service serves a run whose job mounts no variable for the
	// name, which is every shared job.
	scopeWorkflow = "workflow"
)

// secretEntry is one line of secrets ls: a secret's metadata, never its value.
type secretEntry struct {
	Name string `json:"name,omitempty"` // the logical name, from the fugaro_secret label
	// Scope is where this secret's value comes from: repo, project,
	// workflow (a project workflow secret, fugaro_p_<name>), or project
	// with a repo override stored that wins (design §5).
	Scope string `json:"scope,omitempty"`
	// Allowed are the repositories the local config lets use this
	// project-wide secret (--project-wide only); never a live call.
	Allowed []string `json:"allowed,omitempty"`
	// Missing marks a required name no enabled version resolves for this
	// repository: a job of one of its workflows needs it
	// (infra.RequiredSecrets) and nothing is there to mount. Such a name has no container to be listed from, so it
	// gets a row of its own — the post-restore question is exactly "which
	// required secret is gone", and a listing of containers alone can never
	// answer it (design D67, Task 5.1).
	Missing bool `json:"missing,omitempty"`
	// Unchecked marks a required git credential whose bundle could not be read
	// here, so it is neither stored nor missing as far as this listing knows.
	Unchecked bool `json:"unchecked,omitempty"`
	gcp.SecretInfo
}

// repoMayUseProject reports whether repo may mount a project-wide copy of
// logical: the same answer the plan uses, from infra.ProjectSecretCandidate,
// so this listing never claims a scope the plan would not resolve.
func repoMayUseProject(lc *localcfg.Config, logical, repo string) bool {
	_, ok := infra.ProjectSecretCandidate(lc, logical, repo)
	return ok
}

// projectValueStored reports whether name's project-wide container holds an
// enabled version, which is the fact a note about "the project copy" is about:
// the allow_data_to entry (repoMayUseProject) admits a repository to a copy
// that may never have been written, and a note promising a project copy on the
// strength of the entry alone told a person a value was there when none was
// (#5127).
//
// The container is the intake's own for a workflow secret (secretname.Project,
// fugaro_p_<name>) and gcp.ProjectSecretID for every other name, which is the
// same pair listProjectWide reads. A read that fails answers false: the note
// stays off rather than claim a value nobody confirmed.
func projectValueStored(ctx context.Context, env *cloudEnv, name string) bool {
	id := gcp.ProjectSecretID(env.lc.Name, name)
	if _, workflow := env.lc.WorkflowSecrets[name]; workflow {
		projectID, err := secretname.Project(name)
		if err != nil {
			return false
		}
		id = projectID
	}
	sm, err := gcp.NewSecrets(ctx, env.gcp)
	if err != nil {
		return false
	}
	latest, err := sm.LatestEnabled(ctx, id)
	return err == nil && latest != ""
}

// markMissingRequired marks every required name no entry resolves to an
// enabled version for, and is the whole point of the MISSING column: a missing
// secret has no container, so it can only be reported by a row of its own. A
// name counts as present when the row this repository resolves carries a
// latest enabled version — its own copy, or an allow-listed project-wide one
// it may mount (§5) — and not merely when a container of that name exists: the
// container init leaves behind before a value is stored, or one whose versions
// are all disabled, resolves to nothing. A name that has a row already is
// marked on that row rather than listed twice, so the table keeps one line per
// name.
func markMissingRequired(entries []secretEntry, required []string) []secretEntry {
	at := map[string]int{}
	for i, e := range entries {
		at[e.Name] = i
	}
	var missing []secretEntry
	for _, name := range required {
		if i, ok := at[name]; ok {
			if entries[i].Latest == "" {
				entries[i].Missing = true
			}
			continue
		}
		missing = append(missing, secretEntry{Name: name, Missing: true})
	}
	return append(entries, missing...)
}

// projectSecretAllowed are the repositories the local config allows to use
// logical project-wide (--project-wide's ALLOWED column), from the same
// sources ProjectSecretCandidate reads but with the list as given. The one
// list that does not read as itself is a provider's: with no allow_data_to the
// key is available to every repository (design §3a), and an empty column would
// say the opposite of what the runner does, so it answers "any repository" in
// words; the explicit ["*"] marker is left as written, since it already says
// so. project_secrets, workflow_secrets and claude_accounts keep "absent or
// empty means nobody", which is what makes each an honest answer: every caller
// reads this as the reach of a copy that is stored, and a list that names
// nobody is a copy nobody mounts.
func projectSecretAllowed(lc *localcfg.Config, logical string) []string {
	// workflow_secrets first, as the block that holds a name none of the
	// others can: the loader refuses a reserved, provider or account name as a
	// key here, so the order costs no other name its answer, and a workflow
	// secret read through the wrong block would report the reach of a copy
	// nobody stores.
	if ps, ok := lc.WorkflowSecrets[logical]; ok {
		return slices.Clone(ps.AllowDataTo)
	}
	if ps, ok := lc.ProjectSecrets[logical]; ok {
		return slices.Clone(ps.AllowDataTo)
	}
	if config.ProjectScopeByDefault(logical) {
		// D2's sweep, and the same answer ProjectSecretCandidate gives: with
		// no entry to the contrary, every repository may mount it. An empty
		// column here would say the opposite of what the plan resolves.
		return []string{"any repository"}
	}
	if _, ok := config.ClaudeAccountBySecret(lc.ClaudeAccounts, logical); ok {
		return []string{"any repository"}
	}
	// A key credential's own derived secret is bounded by the same field a
	// named Claude account's is (MC22): its key may be sent only to the
	// repositories claude_accounts.<credential>.allow_data_to names, so that
	// list is this column's honest answer for it.
	if _, ok := keyCredentialBySecret(lc, logical); ok {
		return []string{"any repository"}
	}
	if _, ok := config.ProviderBySecret(lc.Providers, logical); ok {
		return []string{"any repository"}
	}
	return nil
}

// newSecretsLsCmd is `fugaro secrets ls`. It prints metadata only, never a value.
// For git credentials it reads the credentials bundle in memory (not under an
// agent or run marker) and prints only held / not held, as creds ls does.
func newSecretsLsCmd() *cobra.Command {
	var o secretsOptions
	cmd := &cobra.Command{
		Use:   "ls",
		Short: "List the project's (or, with --repo, a repository's) secrets: names, scope and versions, never values",
		Long: `List secrets: their logical names, IDs, version counts and where each
value comes from, never any value. A git credential's bundle is read in memory
and only held or not is printed.

The default listing is the installation's project-wide containers -- the
scope secrets set stores to by default for a name that has one -- one row
per name, with the repositories the local config allows to use each one
(bitbucket-token has no project-wide default: a repository access token
serves one repository, so it is listed here only when an operator has stored
a workspace or project access token project-wide, which the
project_secrets.bitbucket-token allow-list opens).
--project-wide is accepted as a synonym, so existing scripts keep working.

A workflow's own secret (workflows.<n>.secrets, stored once for the project
through the intake) is listed too, with SCOPE workflow: it lives in its own
container (fugaro_p_<name>) rather than the project-wide ones above.

--repo (or a bare --repo, for this checkout's origin) lists one repository
instead: its own containers, each with SCOPE repo (the repository's own
container), project (a project-wide container this repository may use and
has no copy of), workflow (a project workflow secret this repository may
read, which a shared job is served), or "project, repo override stored"
(both exist; the project's copy is the one a run uses). Nothing about a
repository is listed without --repo: the project's containers are not one
repository's.

In a --repo listing, MISSING marks a name a job of that repository needs
and no enabled version resolves for: the answer to "which required secret
is gone" after a restore. "Required" is what the jobs of the repository's workflows mount and
cannot run without, worked out from the checkout's fugaro.yaml the way a
deploy works it out: the git credential of its provider, the Claude
credential its jobs mount, and each workflows.<w>.secrets name.
anthropic-api-key is never marked: the job mounts it only when it has a
version and runs without it, and fugaro validate says when a pinned model
needs it. A required name with nothing behind it gets a row of its own — a
missing secret has no container to be listed from, so its SECRET, LATEST and
CREATED read "-" (in --json its id is empty and it has no created). The same
marks a container that exists with no enabled version behind it, which
resolves to nothing as surely as no container at all. Run this from a
checkout of the repository: only its fugaro.yaml says what is required, so
elsewhere, or with a fugaro.yaml that does not parse, nothing is marked and a
note on stderr says so.

The default (project-wide) listing has no MISSING column: a name absent
there may be stored per repository and perfectly present.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := o.checkScope(cmd); err != nil {
				return err
			}
			ctx := cmd.Context()
			env, err := openCloud(ctx, o.cloud)
			if err != nil {
				return err
			}
			defer env.Close()
			// D2: the listing follows the same default as set -- the
			// installation's project-wide containers -- with --repo for one
			// repository's own view. --project-wide stays a synonym of the
			// default, as it is on set.
			if o.projectWide || !cmd.Flags().Changed("repo") {
				return listProjectWide(cmd, env, o)
			}
			r, err := resolveSecretRepo(cmd, env, o.cloud, o.repo)
			if err != nil {
				return err
			}
			return listRepoScope(cmd, env, o, r)
		},
	}
	o.addFlags(cmd)
	return cmd
}

// listRepoScope lists a repository's own secrets, each with the SCOPE that
// says where its value comes from: repo (the repository's own container),
// project (an allow-listed project container with no copy of its own),
// workflow (a project workflow secret the repository may read, which a shared
// job is served), or "project, repo override stored" (both exist, and the
// project's copy is the one a run uses — infra.SecretCandidates, #5143).
//
// The override is a copy with an enabled version, not a container: a
// repository container whose versions are all disabled resolves to the
// project-wide copy (infra.ResolveSecretID), which is exactly the state
// §6 step 4a leaves behind while a name moves project-wide. Claiming an
// override there would tell the operator the migration did not take, beside
// the "-" LATEST and 0 VERSIONS of the same row.
func listRepoScope(cmd *cobra.Command, env *cloudEnv, o secretsOptions, r *secretRepo) error {
	ctx := cmd.Context()
	sm, err := gcp.NewSecrets(ctx, env.gcp)
	if err != nil {
		return remote(err)
	}
	list, err := sm.List(ctx, map[string]string{gcp.LabelRepo: r.label})
	if err != nil {
		return remote(err)
	}
	// The installation's own containers, for the SCOPE column and for a name
	// this repository may use project-wide with no repo copy at all.
	project, err := sm.List(ctx, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: env.lc.Name})
	if err != nil {
		return remote(err)
	}
	shared := map[string]gcp.SecretInfo{}
	for _, s := range project {
		if name := s.Labels[gcp.LabelSecret]; name != "" {
			shared[name] = s
		}
	}
	workflow, err := workflowSecretContainers(ctx, sm)
	if err != nil {
		return remote(err)
	}
	entries := make([]secretEntry, 0, len(list))
	seen := map[string]bool{}
	for _, s := range list {
		name := s.Labels[gcp.LabelSecret]
		seen[name] = true
		if w, ok := workflow[name]; ok && repoMayUseProject(env.lc, name, r.repo) {
			// The project's workflow copy is the one a run of this repository
			// gets: the name is a repository-level secret, and a shared job
			// mounts no variable for one (D2313) -- the credentials service
			// serves the project's fugaro_p_<name> instead. The row is that
			// container's, so SCOPE reads workflow beside its own LATEST and
			// VERSIONS, not the repository's stale copy (#5131).
			entries = append(entries, secretEntry{Name: name, Scope: scopeWorkflow, SecretInfo: w})
			continue
		}
		project, shared := shared[name]
		shared = shared && repoMayUseProject(env.lc, name, r.repo)
		e := secretEntry{Name: name, Scope: scopeRepo, SecretInfo: s}
		switch {
		case s.Latest == "" && shared:
			// The repository's container holds no version, so the copy
			// Fugaro resolves for this name is the project-wide one: the
			// row is that container's, and SCOPE says project. An override
			// here would sit beside the "-" LATEST and 0 VERSIONS of the
			// repository container and claim a value that is not used.
			e = secretEntry{Name: name, Scope: scopeProject, SecretInfo: project}
		case shared:
			e.Scope = scopeProjectOverride
		}
		entries = append(entries, e)
	}
	for _, name := range slices.Sorted(maps.Keys(shared)) {
		if seen[name] || !repoMayUseProject(env.lc, name, r.repo) {
			continue
		}
		entries = append(entries, secretEntry{Name: name, Scope: scopeProject, SecretInfo: shared[name]})
	}
	for _, name := range slices.Sorted(maps.Keys(workflow)) {
		if seen[name] || !repoMayUseProject(env.lc, name, r.repo) {
			continue
		}
		entries = append(entries, secretEntry{Name: name, Scope: scopeWorkflow, SecretInfo: workflow[name]})
	}
	// "Required" is what the jobs of this repository's workflows mount
	// (infra.RequiredSecrets, the same SecretMounts a deploy uses), and only
	// the checkout's fugaro.yaml says what that is. Without one nothing is
	// marked, and the note says so rather than letting an unmarked listing
	// read as an all-clear.
	var required []string
	cfg, problems := checkoutParse(ctx, r.repo)
	unread, settings := layerProblemOf(problems)
	switch {
	case cfg == nil && settings:
		fmt.Fprintf(cmd.ErrOrStderr(), "note: the secrets its jobs mount were not checked: %s\n", unread)
	case cfg == nil && len(problems) > 0:
		fmt.Fprintf(cmd.ErrOrStderr(), "note: this checkout's fugaro.yaml has %d problem(s), so the secrets its jobs mount were not checked; see fugaro validate\n", len(problems))
	case cfg == nil:
		fmt.Fprintf(cmd.ErrOrStderr(), "note: not run from a checkout of %s, so the secrets its jobs mount were not checked (MISSING needs its fugaro.yaml)\n", r.repo)
	default:
		if required, err = infra.RequiredSecrets(cfg, env.lc, r.repo); err != nil {
			fmt.Fprintf(cmd.ErrOrStderr(), "note: the secrets this repository's jobs mount could not be worked out, so none were checked: %v\n", err)
		}
	}
	required, unchecked, lacking := gitNamesInBundle(ctx, env.lc, required, cmd.ErrOrStderr())
	entries = markMissingRequired(entries, required)
	// Runs read the bundle, so a container copy of a name it lacks is not stored.
	for i := range entries {
		if slices.Contains(lacking, entries[i].Name) {
			entries[i].Missing = true
		}
	}
	for _, name := range unchecked {
		entries = append(entries, secretEntry{Name: name, Unchecked: true})
	}
	sortSecretEntries(entries)
	return printSecrets(cmd.OutOrStdout(), r.repo, entries, o.asJSON, false)
}

// listProjectWide lists the installation's project-wide containers by name,
// versions and the repositories the local config allows (an operator-only
// view, never a live call), and reads no value.
//
// A container with no fugaro_secret label is skipped, as listRepoScope does:
// the label is what says which logical secret of the project's secret set a
// container holds, and the credentials service's bundle container carries the
// ownership marks and deliberately not this one (C1.18). Listing it would put
// a row with no name in front of an operator and a nameless entry in --json.
//
// The project's workflow secrets are listed too, each with SCOPE workflow: they
// live in the intake's own containers (fugaro_p_<name>) rather than the
// project-wide ones above, so the filter that finds the latter never sees them
// (#5131). They are project-wide values like any other here -- stored once for
// the project -- and the ALLOWED column is their workflow_secrets entry.
func listProjectWide(cmd *cobra.Command, env *cloudEnv, o secretsOptions) error {
	ctx := cmd.Context()
	sm, err := gcp.NewSecrets(ctx, env.gcp)
	if err != nil {
		return remote(err)
	}
	list, err := sm.List(ctx, map[string]string{gcp.LabelManaged: gcp.ManagedValue, gcp.LabelProject: env.lc.Name})
	if err != nil {
		return remote(err)
	}
	entries := make([]secretEntry, 0, len(list))
	for _, s := range list {
		name := s.Labels[gcp.LabelSecret]
		if name == "" {
			continue
		}
		entries = append(entries, secretEntry{Name: name, Scope: scopeProject, Allowed: projectSecretAllowed(env.lc, name), SecretInfo: s})
	}
	workflow, err := workflowSecretContainers(ctx, sm)
	if err != nil {
		return remote(err)
	}
	for _, name := range slices.Sorted(maps.Keys(workflow)) {
		entries = append(entries, secretEntry{Name: name, Scope: scopeWorkflow, Allowed: projectSecretAllowed(env.lc, name), SecretInfo: workflow[name]})
	}
	sortSecretEntries(entries)
	return printSecrets(cmd.OutOrStdout(), env.lc.Name, entries, o.asJSON, true)
}

// workflowSecretContainers lists the project's workflow secrets: the intake's
// fugaro_p_<name> containers carrying the workflow marker, indexed by the
// logical name the grammar parses out of the container's own name. They are
// the copies the credentials service serves a run whose job mounts no variable
// for the name, and both listings need them -- the project-wide one to show
// them at all, the repository-scope one to say which copy a run gets (#5131).
//
// A container the grammar does not parse is skipped: the marker says the
// intake wrote it, and a name this release cannot read back is not one a
// listing may print as a logical name.
func workflowSecretContainers(ctx context.Context, sm interface {
	List(context.Context, map[string]string) ([]gcp.SecretInfo, error)
}) (map[string]gcp.SecretInfo, error) {
	list, err := sm.List(ctx, map[string]string{
		intake.LabelScope:          string(intake.ScopeShared),
		intake.LabelWorkflowSecret: intake.WorkflowSecretMarker,
	})
	if err != nil {
		return nil, err
	}
	out := make(map[string]gcp.SecretInfo, len(list))
	for _, s := range list {
		name, err := secretname.Parse(s.ID)
		if err != nil || !name.Shared() {
			continue
		}
		out[name.Name] = s
	}
	return out, nil
}

func sortSecretEntries(entries []secretEntry) {
	slices.SortFunc(entries, func(a, b secretEntry) int {
		return strings.Compare(a.Name+"\x00"+a.ID, b.Name+"\x00"+b.ID)
	})
}

func printSecrets(w io.Writer, subject string, entries []secretEntry, asJSON, projectWide bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(entries)
	}
	if len(entries) == 0 {
		// A project-wide listing is empty when the installation has stored
		// none; a repository's listing is empty only when nothing is required
		// of it either, since a required name with no value gets a row of its
		// own (Task 5.1).
		if projectWide {
			_, err := fmt.Fprintf(w, "no project-wide secrets stored for %s\n", subject)
			return err
		}
		_, err := fmt.Fprintf(w, "no secrets stored for %s\n", subject)
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	if projectWide {
		fmt.Fprintln(tw, "NAME\tSECRET\tSCOPE\tLATEST\tVERSIONS\tCREATED\tALLOWED")
	} else {
		fmt.Fprintln(tw, "NAME\tSECRET\tSCOPE\tMISSING\tLATEST\tVERSIONS\tCREATED\tLABELS")
	}
	for _, e := range entries {
		cells := []string{dash(e.Name), dash(e.ID), dash(e.Scope)}
		if !projectWide {
			// "yes" for a required name nothing resolves for, "-" otherwise,
			// so the column reads as a fact about the row rather than as an
			// adjective on it.
			cells = append(cells, dash(missingCell(e)))
		}
		cells = append(cells, dash(e.Latest), strconv.Itoa(e.Versions), dash(createdCell(e)))
		if projectWide {
			cells = append(cells, dash(strings.Join(e.Allowed, ",")))
		} else {
			cells = append(cells, dash(labelsCell(e)))
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	return tw.Flush()
}

// gitNamesInBundle takes the git credentials out of required: they live in the
// credentials bundle since G21, so a container says nothing about them. A name
// the bundle holds is stored, one it was read without is still required, and a
// bundle that could not be read leaves the name unchecked, with one note why.
func gitNamesInBundle(ctx context.Context, lc *localcfg.Config, required []string, errw io.Writer) (rest, unchecked, lacking []string) {
	if lc == nil || lc.CredentialsService == nil {
		return required, nil, nil
	}
	run := &initRun{w: io.Discard}
	for _, name := range required {
		if infra.GitCredFix("", name, quoteWord) == "" {
			rest = append(rest, name)
			continue
		}
		held, why := run.gitInBundle(ctx, lc, name)
		switch {
		case why != "":
			if len(unchecked) == 0 {
				fmt.Fprintf(errw, "note: git credential not checked (%s): run `%s creds ls` in your own terminal\n", why, selfCommand())
			}
			unchecked = append(unchecked, name)
		case !held:
			rest = append(rest, name)
			lacking = append(lacking, name)
		}
	}
	return rest, unchecked, lacking
}

// missingCell is the MISSING column's value for one row.
func missingCell(e secretEntry) string {
	if e.Unchecked {
		return "not checked"
	}
	if e.Missing {
		return "yes"
	}
	return ""
}

// createdCell is the CREATED column's value: a missing required secret has no
// container, so it has no creation time to print.
func createdCell(e secretEntry) string {
	if e.Created.IsZero() {
		return ""
	}
	return e.Created.UTC().Format("2006-01-02 15:04")
}

// labelsCell is the LABELS column's value, in key order.
func labelsCell(e secretEntry) string {
	var labels []string
	for _, k := range slices.Sorted(maps.Keys(e.Labels)) {
		labels = append(labels, k+"="+e.Labels[k])
	}
	return strings.Join(labels, ",")
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
