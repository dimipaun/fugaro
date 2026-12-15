// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package report

import (
	"bytes"
	"strings"
	"testing"
)

func engineRec(engine string, spent int64) Rec {
	r := rec("2026-10-01", "app", spent, 0, 0)
	r.Engine = engine
	return r
}

func TestReportByEngine(t *testing.T) {
	d, err := ParseDim("engine")
	if err != nil || d != ByEngine {
		t.Fatalf("ParseDim(engine) = %q, %v", d, err)
	}
	rep := Build([]Rec{engineRec("alpha", 2_000_000), engineRec("beta", 3_000_000), engineRec("alpha", 1_000_000)}, ByEngine)
	if got := strings.Join(keys(rep), ","); got != "alpha,beta" {
		t.Fatalf("engine keys %s", got)
	}
	if rep.Rows[0].Spent != 3_000_000 || rep.Rows[0].Runs != 2 || rep.Totals.Spent != 6_000_000 {
		t.Fatalf("rows %+v totals %+v", rep.Rows, rep.Totals)
	}
	var b bytes.Buffer
	if err := Table(&b, rep, Meta{Since: "2026-10-01", Un: "2026-10-02"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "ENGINE") {
		t.Fatalf("table:\n%s", b.String())
	}
}

func TestReportByEngineNoneRow(t *testing.T) {
	rep := Build([]Rec{engineRec("", 1_000_000), engineRec("alpha", 2_000_000)}, ByEngine)
	if got := strings.Join(keys(rep), ","); got != "alpha,none" {
		t.Fatalf("engine keys %s", got)
	}
	var b bytes.Buffer
	if err := Table(&b, rep, Meta{Since: "2026-10-01", Un: "2026-10-02"}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "no engine") {
		t.Fatalf("table:\n%s", b.String())
	}
}
