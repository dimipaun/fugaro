package task

import (
	"strings"
	"testing"
)

func TestTaskPublishParses(t *testing.T) {
	const base = `{"version":1,"run_id":"20261222-100000-abcd","repo":"acme/app","ref":"main","task":"t","overrides":{},`
	s, err := Parse([]byte(base + `"publish":["java-api"],"publication_inputs":[{"name":"lib","version":"1.2.0-20261222+a1b2c3d","run":"20261222-090000-0001"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Publish) != 1 || len(s.PublicationInputs) != 1 || s.PublicationInputs[0].Run != "20261222-090000-0001" {
		t.Fatalf("got %v %v", s.Publish, s.PublicationInputs)
	}
}

func TestTaskPublishRefusesBadValues(t *testing.T) {
	ok := PublicationInput{Name: "lib", Version: "1.0", Run: "20261222-090000-0001"}
	with := func(f func(*PublicationInput)) []PublicationInput {
		in := ok
		f(&in)
		return []PublicationInput{in}
	}
	for name, s := range map[string]Spec{
		"publish name":    {Publish: []string{"Java"}},
		"publish empty":   {Publish: []string{""}},
		"publish repeat":  {Publish: []string{"lib", "lib"}},
		"input name":      {PublicationInputs: with(func(in *PublicationInput) { in.Name = "a_b" })},
		"input version":   {PublicationInputs: with(func(in *PublicationInput) { in.Version = "-1" })},
		"version newline": {PublicationInputs: with(func(in *PublicationInput) { in.Version = "1\n2" })},
		"version long":    {PublicationInputs: with(func(in *PublicationInput) { in.Version = strings.Repeat("1", 129) })},
		"input run":       {PublicationInputs: with(func(in *PublicationInput) { in.Run = "abcd" })},
		"input repeat":    {PublicationInputs: []PublicationInput{ok, ok}},
	} {
		s.Version, s.RunID, s.Repo, s.Ref, s.Task = 1, "20261222-100000-abcd", "acme/app", "main", "t"
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "publ") {
			t.Errorf("%s: err = %v", name, err)
		}
	}
}
