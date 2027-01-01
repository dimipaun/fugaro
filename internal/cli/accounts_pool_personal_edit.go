// accounts_pool_personal_edit.go is the client of one edit of the caller's own
// pools (D5130, docs/pool-management/contract-personal-edit.md): the change is
// sent and the service applies it to what it reads itself, so two writers never
// drop each other's change (#6832).

package cli

import (
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/pluginwire"
)

// personalPoolEdit runs the refusals of one edit, makes the call and prints the
// result (docs/pool-management/contract-personal-edit.md). A move may leave Pool
// empty: it is then the one pool listing the member.
func personalPoolEdit(cmd *cobra.Command, req credsvc.PersonalPoolEditRequest) error {
	if err := secretsIntakeRefusal(os.Getenv, "recorded"); err != nil {
		return err
	}
	move := req.Op == "move"
	names := []string{req.Pool}
	if move && req.Pool == "" {
		names = nil
	}
	if move || req.Op == "rename" {
		names = append(names, req.To)
	}
	for _, n := range names {
		if msg := config.ValidCredentialRef(n); msg != "" {
			return userErr("%s needs a pool's name: %s", strings.TrimPrefix(cmd.CommandPath(), "fugaro "), msg)
		}
	}
	if err := personalPoolRuleRefusal(req.Rule); err != nil {
		return err
	}
	for _, m := range req.Members {
		if msg := personalPoolMemberName(m); msg != "" {
			return userErr("%s", msg)
		}
	}
	lc, err := personalPoolConfig(cmd, "")
	if err != nil {
		return err
	}
	serviceURL, err := personalPoolServiceURL(lc)
	if err != nil {
		return err
	}
	if move && req.Pool == "" {
		pools, err := accountsPoolPersonalListDo(cmd.Context(), serviceURL)
		if err != nil {
			return err
		}
		if req.Pool, err = personalPoolListing(pools, req.Members, req.To); err != nil {
			return err
		}
	}
	answer, err := accountsPoolPersonalEditDo(cmd.Context(), serviceURL, req)
	if err != nil {
		return err
	}
	return writePersonalPoolEdit(cmd.OutOrStdout(), req, answer)
}

// personalPoolListing is the one pool of the caller's that lists any of members.
func personalPoolListing(pools []credsvc.PersonalPoolRecord, members []string, to string) (string, error) {
	var found []string
	for _, p := range pools {
		if slices.ContainsFunc(members, func(m string) bool { return slices.Contains(p.Members, m) }) {
			found = append(found, p.Pool)
		}
	}
	named := strings.Join(printableAll(members), ", ")
	switch {
	case len(found) == 0:
		return "", userErr("no pool of yours lists %s: nothing was recorded", named)
	case len(found) > 1:
		slices.Sort(found)
		return "", userErr("%s is in your pools %s: pass --from POOL; nothing was recorded", named, strings.Join(printableAll(found), ", "))
	case found[0] == to:
		return "", userErr("%s is already in your pool %s: nothing was recorded", named, pluginwire.Printable(to))
	}
	return found[0], nil
}

// writePersonalPoolEdit prints what an edit left, matching the answered records
// by name: their order is not promised.
func writePersonalPoolEdit(w io.Writer, req credsvc.PersonalPoolEditRequest, a credsvc.PersonalPoolEditAnswer) error {
	pool := pluginwire.Printable(req.Pool)
	to := pluginwire.Printable(req.To)
	name := req.Pool
	if req.Op == "move" || req.Op == "rename" {
		name = req.To
	}
	rec, ok := personalPoolNamed(a.Pools, name)
	if !ok {
		return remote(fmt.Errorf("the credentials service's answer does not name pool %s: check `fugaro accounts pool ls`", pluginwire.Printable(name)))
	}
	walks := personalPoolMembersText(rec.Members)
	named := strings.Join(printableAll(req.Members), ", ")
	switch req.Op {
	case "rename":
		fmt.Fprintf(w, "renamed your pool %s to %s\n", pool, to)
		return nil
	case "add":
		fmt.Fprintf(w, "recorded your pool %s (%s) walking %s: the runs you launch for this project may be served from it, and no other person's may\n",
			pool, personalPoolRuleWord(rec.Rule), walks)
		return nil
	case "remove":
		fmt.Fprintf(w, "removed %s from your pool %s, which walks %s\n", named, pool, walks)
	case "move":
		fmt.Fprintf(w, "moved %s from your pool %s to %s, which walks %s\n", named, pool, to, walks)
	}
	if left, ok := personalPoolNamed(a.Pools, req.Pool); ok && len(left.Members) == 0 {
		fmt.Fprintf(w, "your pool %s is empty: your runs use another source until you add an account\n", pool)
	}
	return nil
}

func personalPoolNamed(pools []credsvc.PersonalPoolRecord, name string) (credsvc.PersonalPoolRecord, bool) {
	i := slices.IndexFunc(pools, func(p credsvc.PersonalPoolRecord) bool { return p.Pool == name })
	if i < 0 {
		return credsvc.PersonalPoolRecord{}, false
	}
	return pools[i], true
}
