package routing

import "testing"

func TestMigrateAccountsServeEveryRepo(t *testing.T) {
	got := Migrate(Installation{
		Project:   "acme/widgets",
		Accounts:  []Account{{Name: "ada", AllowDataTo: []string{"acme/other"}}},
		Providers: []Provider{{Name: "dashscope", AllowDataTo: []string{"acme/other"}, AllowDataToWritten: true}},
		Repos: []Repo{{
			Name:   "acme/api",
			Auth:   testAuthCascade,
			Models: []Model{claude("claude-haiku-4-5"), {ID: "deepseek-v4-flash", Provider: "dashscope"}},
		}},
		FallbackAuto: true,
	})
	if len(got.Moves) != 0 {
		t.Errorf("moves %+v, want none", got.Moves)
	}
	for _, e := range got.Table {
		for _, s := range e.Chain {
			if len(s.Admit) != 0 {
				t.Errorf("entry %s writes admit %v, want none", e.Match, s.Admit)
			}
		}
	}
	if _, ok := entryFor(got.Table, "deepseek-v4-flash"); !ok {
		t.Error("the provider's call has no entry, though a provider serves every repository")
	}
}

func TestMigrateDefaultAccountConsents(t *testing.T) {
	m := &migrator{pools: []PoolSpec{{Name: SharedPool, Members: []string{"default"}}}}
	if !m.poolReaches(SharedPool, "acme/api") {
		t.Error("the default account's pool reaches nothing, want every repository")
	}
}
