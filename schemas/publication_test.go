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
