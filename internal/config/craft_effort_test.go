package config

import (
	"encoding/json"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestCraftEffortRoundTrips(t *testing.T) {
	got := Craft{Model: "m", Effort: "high"}
	for name, enc := range map[string]func(any) ([]byte, error){"yaml": yaml.Marshal, "json": json.Marshal} {
		b, err := enc(got)
		if err != nil {
			t.Fatal(err)
		}
		var back Craft
		if name == "yaml" {
			err = yaml.Unmarshal(b, &back)
		} else {
			err = json.Unmarshal(b, &back)
		}
		if err != nil || back.Effort != "high" {
			t.Errorf("%s round trip = %+v, %v", name, back, err)
		}
	}
}
