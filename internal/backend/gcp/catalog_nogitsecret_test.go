package gcp

import (
	"reflect"
	"testing"
)

// A catalog build gets its git credential from the credentials service; a
// request that names a per-repository secret would be a path back to one.
func TestCatalogBuildNamesNoGitSecret(t *testing.T) {
	if _, ok := reflect.TypeOf(CatalogBuildSpec{}).FieldByName("GitSecretID"); ok {
		t.Fatal("CatalogBuildSpec carries GitSecretID, want no git secret on a catalog build")
	}
}
