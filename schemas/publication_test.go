package schemas_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

func TestResultSchemaPublications(t *testing.T) {
	at := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	rec := runstore.Record{
		Version: 1, RunID: "20261222-100000-abcd", Status: runstore.StatusSucceeded, Stage: "writeback",
		Outcome: runstore.OutcomeReady, StartedAt: at,
		Publications: []runstore.Publication{
			{Name: "java-api", Version: "1.0+a1b2c3d", Commit: "a1b2c3d", PublishedAt: &at, Status: runstore.PublicationPublished},
			{Name: "lib", Status: runstore.PublicationFailed, Reason: "version printed nothing"},
		},
	}
	validatePublication(t, compile(t, "result.schema.json"), rec)
}

func TestResultSchemaWaitsOn(t *testing.T) {
	rec := runstore.Record{
		Version: 1, RunID: "20261222-100000-abcd", Status: runstore.StatusSucceeded, Stage: "writeback",
		Outcome: runstore.OutcomeReleasePending, StartedAt: time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC),
		WaitsOn: []runstore.WaitsOn{{Repo: "acme/lib", PR: 7, Publication: "lib", Version: "1.0-rc1", Run: "20261222-090000-0001"}},
		Bumped: []runstore.Bump{
			{Name: "lib", From: "1.0-rc1", To: "1.0", By: runstore.BumpByReleased},
			{Name: "api", From: "2.0-rc1", By: runstore.BumpByAgent},
		},
	}
	validatePublication(t, compile(t, "result.schema.json"), rec)
	sum := runstore.NewSummary(&rec, &task.Spec{Version: 1, RunID: rec.RunID, Repo: "acme/app", Ref: "main", Task: "t"}, rec.StartedAt)
	sum.Slug = "acme-app"
	validatePublication(t, compile(t, "run-summary.schema.json"), sum)
}

func TestTaskSchemaPublish(t *testing.T) {
	validatePublication(t, compile(t, "task.schema.json"), task.Spec{
		Version: 1, RunID: "20261222-100000-abcd", Repo: "acme/app", Ref: "main", Task: "t",
		Publish:           []string{"java-api"},
		PublicationInputs: []task.PublicationInput{{Name: "lib", Version: "1.0", Run: "20261222-090000-0001", Repo: "acme/lib", PR: 7}},
		ReleaseBump:       []task.ReleaseBump{{Name: "lib"}},
	})
}

func validatePublication(t *testing.T, sch *jsonschema.Schema, v any) {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := sch.Validate(yamlInstance(t, b)); err != nil {
		t.Fatal(err)
	}
}
