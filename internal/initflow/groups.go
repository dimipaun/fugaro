package initflow

// The six groups the update summary files a step under (D4446).
const (
	GroupPreflight      = "Preflight"
	GroupInfrastructure = "Infrastructure"
	GroupImages         = "Images"
	GroupCredentials    = "Credentials & policy"
	GroupRepositories   = "Repositories"
	GroupMachine        = "This machine"
)

// The tail steps' names are spelled out here because internal/cli owns them
// and this package cannot import it; a test there checks each has a group.
var groups = map[string]string{
	Preflight: GroupPreflight,

	Project: GroupInfrastructure, Services: GroupInfrastructure, Installation: GroupInfrastructure,
	Firebase: GroupInfrastructure, Installation2: GroupInfrastructure, Rules: GroupInfrastructure,
	Compute: GroupInfrastructure, WorkspaceProject: GroupInfrastructure,
	"Writing the installation's locations": GroupInfrastructure,

	Images: GroupImages, CatalogSubmit: GroupImages, CatalogImages: GroupImages, ImageMapRetire: GroupImages,
	EffortPublish: GroupCredentials,

	Secrets: GroupCredentials, CredentialsService: GroupCredentials, CredentialsCopy: GroupCredentials,
	CredentialsRoute: GroupCredentials, Lift: GroupCredentials, ModelPrices: GroupCredentials,
	EnginesMove: GroupCredentials, Policy: GroupCredentials, Layer: GroupCredentials, VersionStamp: GroupCredentials,
	Reread: GroupCredentials, Workspace: GroupCredentials, OrchestratorGrant: GroupCredentials,
	"Raising the budget mode":                          GroupCredentials,
	"Naming the values a release behind left":          GroupCredentials,
	"Retired routing keys":                             GroupCredentials,
	"Removing retired policy keys":                     GroupCredentials,
	"Naming orphan review-signing keys":                GroupCredentials,
	"Converging the creation fact":                     GroupCredentials,
	"Publishing the project's admins":                  GroupCredentials,
	"Deploying the mobile service":                     GroupCredentials,
	"Publishing the phones' reply key":                 GroupCredentials,
	"Retiring unused phone keys":                       GroupCredentials,
	"Checking the GitHub App's permissions":            GroupCredentials,
	"Checking the orchestrator state's size":           GroupCredentials,
	"Copying workflow secrets":                         GroupCredentials,
	"Recording the credentials service's first deploy": GroupCredentials,
	"Backfilling run summaries":                        GroupCredentials,
	"Rebuilding the run index":                         GroupCredentials,
	"Filing resolved issues":                           GroupCredentials,

	Repository: GroupRepositories, Checkout: GroupRepositories, ReposMove: GroupRepositories,
	"Folding the checkout's backlog": GroupRepositories,
	"Moving the orchestrator queue":  GroupCredentials,
	"Raising the orchestrator state": GroupCredentials,
	"Moving repository jobs":         GroupRepositories,

	Plugin: GroupMachine, Unit: GroupMachine,
}

// Group is the group a stage or tail step is filed under, or "" for a name it
// does not know.
func Group(name string) string { return groups[name] }
