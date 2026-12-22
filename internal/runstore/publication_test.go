package runstore

import "testing"

func TestPublicationEnvName(t *testing.T) {
	if got := PublicationEnvName("java-api2"); got != "FUGARO_PUBLICATION_JAVA_API2_VERSION" {
		t.Fatal(got)
	}
}
