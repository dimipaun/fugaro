package cli

import "github.com/dimipaun/fugaro/internal/settings"

// `fugaro project repos add` records the UUID of each project-form entry of
// exclude_repos it meets, so a renamed project key still excludes it. A person
// never types the map; the registration is what a refusal names as its writer.
func init() {
	err := settings.RegisterWriter("exclude_project_uuids", settings.Writer{
		Command: "fugaro project repos add",
		Argv:    []string{"project", "repos", "add", settings.ValuePlaceholder},
		Store:   settings.StoreLocal,
	})
	if err != nil {
		panic(err)
	}
}
