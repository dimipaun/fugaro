package cli

//fugaro:labels local

import "testing"

func TestLocalBackendStubOpensNothing(t *testing.T) {
	if be, err := openLocal(t.Context(), nil); be != nil || err != nil {
		t.Errorf("openLocal = %v, %v", be, err)
	}
}
