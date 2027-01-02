package cli

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/shellword"
	"github.com/dimipaun/fugaro/internal/task"
)

// Picking a person's git account (docs/followup-trust, R11 to R13). The
// credentials service lists the accounts; what is stored is always an ID.

// maxCandidates bounds what a refused name prints; `user accounts` prints all.
const maxCandidates = 20

// maxShownName is how much of a handle or display name a list prints.
const maxShownName = 60

const passAccountID = ": pass the account ID"

// userAccountsDoc is `fugaro user accounts --json`.
type userAccountsDoc struct {
	Version int                `json:"version"`
	Project string             `json:"project"`
	Hosts   []userAccountsHost `json:"hosts"`
}

type userAccountsHost struct {
	Provider   string `json:"provider"`
	Repository string `json:"repository"`
	// Partial means people may be missing, and Public that anyone may be listed.
	Partial  bool              `json:"partial"`
	Public   bool              `json:"public"`
	Accounts []userAccountsRow `json:"accounts"`
}

type userAccountsRow struct {
	ID     string `json:"id"`
	Handle string `json:"handle"`
	Name   string `json:"name"`
	// LinkedTo is each person the map gives the account to.
	LinkedTo []string `json:"linked_to"`
}

// newUserAccountsCmd is `fugaro user accounts [--repo R]`.
func newUserAccountsCmd() *cobra.Command {
	o := &cloudOptions{}
	cmd := &cobra.Command{
		Use:   "accounts",
		Short: "List the git accounts people can be linked to",
		Long: `List the accounts on each git host the project uses: the ID, the handle, the
display name and who each is linked to. fugaro user link and fugaro invite take any
of the three.

GitHub lists the repository's collaborators, and Bitbucket the workspace's members.
Without a workspace token that may read them, Bitbucket's list is the people on the
repository's latest pull requests, and newcomers may be missing.

It only reads, and the credentials service answers project admins alone.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return userAccounts(cmd, o) },
	}
	addCloudFlags(cmd, o)
	cmd.Flags().String("repo", "", "the repository whose host is asked (default: the checkout's, else the project's only one on that host)")
	cmd.Flags().Bool("json", false, "print machine-readable output")
	return cmd
}

func userAccounts(cmd *cobra.Command, o *cloudOptions) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	_, lc, err := selectProject(ctx, *o)
	if err != nil {
		return err
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		return err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return err
	}
	linked, err := accesslib.ReadAccounts(ctx, db)
	if err != nil {
		return dbErr(lc, err, false)
	}
	repos, err := accountReposOf(cmd, *o, lc)
	if err != nil {
		return err
	}
	doc := userAccountsDoc{Version: 1, Project: lc.Name, Hosts: []userAccountsHost{}}
	var lists []hostAccounts
	var skipped []error
	for _, host := range gitprov.Kinds {
		if len(repos.on[host]) == 0 {
			continue
		}
		l, err := repos.list(ctx, host)
		if err != nil {
			repos.printChoices(cmd.ErrOrStderr(), host)
			skipped = append(skipped, err)
			continue
		}
		rows := make([]userAccountsRow, 0, len(l.List))
		for _, a := range l.List {
			rows = append(rows, userAccountsRow{ID: a.ID, Handle: a.Handle, Name: a.Name, LinkedTo: linkedTo(linked.List, host, a.ID)})
		}
		lists = append(lists, l)
		doc.Hosts = append(doc.Hosts, userAccountsHost{Provider: host, Repository: l.repo, Partial: l.Partial, Public: l.Public, Accounts: rows})
	}
	if len(lists) == 0 {
		if len(skipped) == 0 {
			return userErr("%s has no repository on this machine whose host could be asked", safetext.Field(lc.Name))
		}
		return skipped[0]
	}
	for _, err := range skipped {
		fmt.Fprintf(cmd.ErrOrStderr(), "skipped: %v\n", err)
	}
	out := cmd.OutOrStdout()
	if boolFlag(cmd, "json") {
		return json.NewEncoder(out).Encode(doc)
	}
	for i, l := range lists {
		rows := doc.Hosts[i].Accounts
		if err := l.print(out, l.List, func(i int) string {
			return cmp.Or(safetext.FieldListLine(rows[i].LinkedTo), "not linked")
		}, nil); err != nil {
			return err
		}
	}
	return nil
}

// linkedTo is every person the map gives an account to. Two are shown as two,
// though such a link counts for neither.
func linkedTo(list []accesslib.Account, host, id string) []string {
	people := []string{}
	for _, a := range list {
		if id != "" && *hostID(&a, host) == id {
			people = append(people, a.User)
		}
	}
	return people
}

// accountPick is the accounts a person is to be linked to, each settled to an
// ID, and what its host calls each that came from a list.
type accountPick struct {
	accesslib.Account
	shown map[string]string
}

func (p accountPick) any() bool { return p.GitHub != "" || p.Bitbucket != "" }

// words is the pick as flags of `user link`, by ID.
func (p accountPick) words() string {
	line := ""
	for _, host := range gitprov.Kinds {
		if id := *hostID(&p.Account, host); id != "" {
			line += " --" + host + " " + shellword.Quote(id)
		}
	}
	return line
}

// accountsNamed is whether the command was asked to link an account.
func accountsNamed(cmd *cobra.Command) bool {
	return boolFlag(cmd, "ask") || slices.ContainsFunc(gitprov.Kinds, cmd.Flags().Changed)
}

// accountFlagsRefusal refuses, before anything is read, an --ask nobody can
// answer and an account flag with no value.
func accountFlagsRefusal(cmd *cobra.Command) error {
	if boolFlag(cmd, "ask") {
		if err := askAllowed(cmd, accountAskRefusal); err != nil {
			return err
		}
	}
	for _, host := range gitprov.Kinds {
		if f := cmd.Flags().Lookup(host); f.Changed && strings.TrimSpace(f.Value.String()) == "" {
			return userErr("nothing was written: --%s is empty: pass the account's ID, handle or name", host)
		}
	}
	return nil
}

func accountAskRefusal(initflow.Conditions) string {
	return "nothing was written: --ask needs a person at a terminal, without --json"
}

func isAccountID(host, v string) bool {
	return len(followup.ForProvider([]string{v}, host)) == 1
}

// pickAccounts settles the accounts cmd names for member, and asks at the
// terminal under --ask for a host it does not name. It writes nothing.
func pickAccounts(cmd *cobra.Command, o cloudOptions, lc *localcfg.Config, member string) (accountPick, error) {
	p := accountPick{Account: accesslib.Account{User: member}, shown: map[string]string{}}
	ask := boolFlag(cmd, "ask")
	typed := map[string]string{}
	for _, host := range gitprov.Kinds {
		v := strings.TrimSpace(cmd.Flags().Lookup(host).Value.String())
		// An ID is never looked up, so a link by ID depends on no list.
		if isAccountID(host, v) {
			*hostID(&p.Account, host) = v
		} else if v != "" {
			typed[host] = v
		}
	}
	if len(typed) == 0 && !ask {
		return p, nil
	}
	repos, err := accountReposOf(cmd, o, lc)
	if err != nil {
		return p, err
	}
	asked := false
	var skipped []error
	for _, host := range gitprov.Kinds {
		name := typed[host]
		if *hostID(&p.Account, host) != "" || name == "" && (!ask || len(repos.on[host]) == 0) {
			continue
		}
		l, err := repos.list(cmd.Context(), host)
		if err != nil {
			if name == "" {
				skipped = append(skipped, err)
				continue
			}
			repos.printChoices(cmd.ErrOrStderr(), host)
			return p, userErr("nothing was written: %w", err)
		}
		var a creds.PersonCheckAccount
		if name != "" {
			a, err = l.match(cmd.ErrOrStderr(), name)
		} else {
			asked = true
			a, err = l.ask(cmd, member)
		}
		if err != nil {
			return p, err
		}
		if a.ID != "" {
			*hostID(&p.Account, host), p.shown[a.ID] = a.ID, accountShown(a)
		}
	}
	if ask && !asked && !p.any() {
		if len(skipped) == 0 {
			return p, userErr("nothing was written: %s has no repository here to list accounts of%s", safetext.Field(lc.Name), passAccountID)
		}
		return p, userErr("nothing was written: %w", skipped[0])
	}
	for _, err := range skipped {
		fmt.Fprintf(cmd.ErrOrStderr(), "skipped: %v\n", err)
	}
	return p, nil
}

// accountShown is what a host calls an account, in brackets, or nothing.
func accountShown(a creds.PersonCheckAccount) string {
	var said []string
	for _, s := range []string{a.Handle, a.Name} {
		if s != "" {
			said = append(said, safetext.Field(s))
		}
	}
	if len(said) == 0 {
		return ""
	}
	return " (" + strings.Join(said, ", ") + ")"
}

// accountRepos is the project's repositories by host, in canonical form, and
// the one each host is asked about.
type accountRepos struct {
	lc  *localcfg.Config
	on  map[string][]string
	use map[string]string
}

// accountReposOf picks the repository each host is asked about: --repo's, else
// the checkout's, else the host's only one. Each decides its own host alone.
func accountReposOf(cmd *cobra.Command, o cloudOptions, lc *localcfg.Config) (accountRepos, error) {
	ctx := cmd.Context()
	r := accountRepos{lc: lc, on: map[string][]string{}, use: map[string]string{}}
	for name, entry := range lc.Repos {
		if c, err := projectpolicy.Canonical(entry.Provider, name); err == nil {
			r.on[entry.Provider] = append(r.on[entry.Provider], c)
		}
	}
	// take uses the repository for its host, unless one is used already.
	take := func(ownerName string) bool {
		want, err := task.CanonicalRepo(ownerName)
		if err != nil {
			return false
		}
		for host, names := range r.on {
			if c := host + "/" + want; slices.Contains(names, c) {
				r.use[host] = cmp.Or(r.use[host], c)
				return true
			}
		}
		return false
	}
	typed := cmd.Flags().Lookup("repo").Value.String()
	repo, err := repoArg(ctx, o, typed)
	if err != nil {
		return r, err
	}
	if repo != "" && !take(repo) {
		return r, userErr("%s's config on this machine names no git host for --repo %s", safetext.Field(lc.Name), cutRunes(safetext.Field(repo), 60))
	}
	if here, err := originRepo(ctx); err == nil {
		take(here)
	}
	for host, names := range r.on {
		slices.Sort(names)
		if len(names) == 1 {
			r.use[host] = names[0]
		}
	}
	return r, nil
}

// printChoices prints the --repo values that would decide an undecided host.
func (r accountRepos) printChoices(w io.Writer, host string) {
	if r.use[host] != "" {
		return
	}
	for _, c := range r.on[host] {
		fmt.Fprintf(w, "  --repo %s\n", c)
	}
}

// hostAccounts is one host's accounts, as the service listed them for repo.
type hostAccounts struct {
	creds.GitAccounts
	host, repo string
}

func (r accountRepos) list(ctx context.Context, host string) (hostAccounts, error) {
	l := hostAccounts{host: host, repo: r.use[host]}
	switch n := len(r.on[host]); {
	case l.repo != "":
	case n > 1:
		return l, userErr("%s has %d %s repositories: pass --repo to say whose people to list", safetext.Field(r.lc.Name), n, host)
	default:
		return l, userErr("%s has no %s repository on this machine%s", safetext.Field(r.lc.Name), host, passAccountID)
	}
	pc, err := appPersonCheck(r.lc)
	if err != nil {
		return l, err
	}
	if l.GitAccounts, err = pc.GitAccounts(ctx, l.repo); err != nil {
		return l, accountsListErr(err)
	}
	if len(l.List) == 0 {
		return l, userErr("%s lists no account%s", host, passAccountID)
	}
	return l, nil
}

// accountsListErr is a listing refusal, with what gets past it.
func accountsListErr(err error) error {
	line := safetext.Field(personCheckLine(err))
	for _, behind := range []string{
		// A service from before the check, and one that decodes strictly.
		"names no check this route answers", "not one JSON object of this route's fields",
		// A caller the last update did not deploy: the service's words, and
		// Cloud Run's bare status in front of it.
		"the caller is not one of this installation's people", "the service answered 403",
	} {
		if strings.Contains(line, behind) {
			return userErr("the credentials service cannot list accounts for you yet: run fugaro update, or pass the account ID")
		}
	}
	// No update makes the caller an admin, and no ID lets them link.
	if strings.Contains(line, "only a project admin may list") {
		return userErr("%s", line)
	}
	return userErr("%s%s", cutRunes(strings.TrimSuffix(line, passAccountID), 95), passAccountID)
}

// match is the one account called name, by handle or display name. Anything
// but exactly one prints the candidates on w and is refused.
func (l hostAccounts) match(w io.Writer, name string) (creds.PersonCheckAccount, error) {
	var hits []creds.PersonCheckAccount
	for _, a := range l.List {
		if strings.EqualFold(strings.TrimSpace(a.Handle), name) || strings.EqualFold(strings.TrimSpace(a.Name), name) {
			hits = append(hits, a)
		}
	}
	// A stranger can take the name of a person who is not on the list yet (F26).
	open := l.Partial && l.Public
	if len(hits) == 1 && !open {
		l.printNotes(w)
		return l.usable(hits[0])
	}
	shown := hits
	if len(hits) == 0 {
		shown = l.List
	}
	more := len(shown) - maxCandidates
	if err := l.print(w, shown[:min(len(shown), maxCandidates)], nil, nil); err != nil {
		return creds.PersonCheckAccount{}, err
	}
	if more > 0 {
		fmt.Fprintf(w, "and %d more: %s user accounts\n", more, selfCommand())
	}
	said := cutRunes(safetext.Field(name), 40)
	switch {
	case open:
		return creds.PersonCheckAccount{}, userErr("nothing was written: a name picks nobody from a list anyone can be on%s, or --ask", passAccountID)
	case len(hits) == 0:
		return creds.PersonCheckAccount{}, userErr("nothing was written: no %s account is called %s", l.host, said)
	}
	return creds.PersonCheckAccount{}, userErr("nothing was written: %d %s accounts are called %s%s", len(hits), l.host, said, passAccountID)
}

// ask is the account picked from the numbered list, or none.
func (l hostAccounts) ask(cmd *cobra.Command, member string) (creds.PersonCheckAccount, error) {
	if err := l.print(cmd.OutOrStdout(), l.List, nil, func(i int) string { return fmt.Sprint(i + 1) }); err != nil {
		return creds.PersonCheckAccount{}, err
	}
	n, err := askNumber(cmd, fmt.Sprintf("Number of %s's %s account, empty for none", strings.TrimPrefix(member, "user:"), l.host), len(l.List), accountAskRefusal)
	if err != nil || n == 0 {
		return creds.PersonCheckAccount{}, err
	}
	return l.usable(l.List[n-1])
}

// usable refuses a picked account whose ID the map could not hold.
func (l hostAccounts) usable(a creds.PersonCheckAccount) (creds.PersonCheckAccount, error) {
	if !isAccountID(l.host, a.ID) {
		return creds.PersonCheckAccount{}, userErr("nothing was written: the service gave that %s account no valid ID%s", l.host, passAccountID)
	}
	return a, nil
}

// print writes accounts under the repository they were listed for, one a line,
// with a first and a last column of the caller's, if any.
func (l hostAccounts) print(w io.Writer, accounts []creds.PersonCheckAccount, last, first func(int) string) error {
	fmt.Fprintf(w, "%s accounts, from %s:\n", l.host, l.repo)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	for i, a := range accounts {
		// People choose their own names, and one that wraps can pass for another row.
		cells := []string{safetext.Field(a.ID), cutRunes(safetext.Field(a.Handle), maxShownName), cutRunes(safetext.Field(a.Name), maxShownName)}
		if first != nil {
			cells = slices.Insert(cells, 0, first(i))
		}
		if last != nil {
			cells = append(cells, last(i))
		}
		fmt.Fprintf(tw, "  %s\n", strings.TrimRight(strings.Join(cells, "\t"), "\t"))
	}
	if err := tw.Flush(); err != nil {
		return err
	}
	l.printNotes(w)
	return nil
}

func (l hostAccounts) printNotes(w io.Writer) {
	if l.Partial {
		fmt.Fprintln(w, "Newcomers may be missing from this list.")
	}
	if l.Partial && l.Public {
		fmt.Fprintln(w, "Anyone can be on this list: check the ID with the person")
	}
}
