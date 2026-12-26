package cli

//fugaro:labels init

import (
	"strings"
	"testing"
)

func TestZZTmpAdoptHint(t *testing.T) {
	r := newProjectRig(t)
	const number = 424242
	r.existing(true)
	r.bill.SetCurrency("000000-000000-000000", "CAD")
	bucket := seedRunsBucket(t, r, number)
	out, errOut, err := r.run(t, true, newProj+"\n"+initProjectName+"\n", "--create-project")
	if err != nil {
		t.Fatalf("err %v\n%s", err, refusalText(out, errOut, err))
	}
	all := out + errOut
	for _, l := range strings.Split(all, "\n") {
		if strings.Contains(l, "no alert was created") || strings.Contains(l, "billingAccounts/") {
			t.Logf("LINE: %s", l)
		}
	}
	for _, q := range r.bill.Requests() {
		if strings.Contains(q.Path, "billingAccounts") {
			t.Logf("REQ: %s %s", q.Method, q.Path)
		}
	}
	_ = bucket
}
