package backend

import "testing"

const localName = "projects/acme/locations/europe-west1/machines/dimis-mac/containers/fugaro-0001"

func TestDockerLocalCodecRoundTrip(t *testing.T) {
	c := DockerLocalCodec()
	id, ok := ParseExecution(localName)
	if !ok || id != (ExecID{GCPProject: "acme", Region: "europe-west1", Job: "dimis-mac", Name: "fugaro-0001"}) {
		t.Fatalf("ParseExecution = %+v, %v", id, ok)
	}
	if got := c.Format(id); got != localName {
		t.Errorf("Format = %q", got)
	}
	if !SameExecution(localName, localName) {
		t.Error("a name is not the same execution as itself")
	}
	for _, other := range []Codec{CloudRunCodec(), BatchCodec()} {
		if _, ok := other.Parse(localName); ok {
			t.Errorf("%s parses a local run name", other.Backend())
		}
	}
	if _, err := c.ParseInRegion(localName, "us-east1"); err == nil {
		t.Error("another region's name was accepted")
	}
}

func TestDockerLocalCodecOn(t *testing.T) {
	env := map[string]string{LocalExecutionEnv: localName, "FUGARO_REGION": "europe-west1", "FUGARO_GCP_PROJECT": "acme"}
	get := func(k string) string { return env[k] }
	p := DetectPlatform(get)
	if p.Backend() != DockerLocal || !p.InCloud() || p.Local() {
		t.Fatalf("platform = %q, in cloud %v, local %v", p.Backend(), p.InCloud(), p.Local())
	}
	if got, err := p.ExecutionFromEnv(get); err != nil || got != localName {
		t.Errorf("ExecutionFromEnv = %q, %v", got, err)
	}
	env["CLOUD_RUN_EXECUTION"] = "x"
	if got := DetectPlatform(get).Backend(); got != CloudRun {
		t.Errorf("with a platform's own signal too, backend = %q", got)
	}
	delete(env, "CLOUD_RUN_EXECUTION")
	env["FUGARO_GCP_PROJECT"] = "other"
	if _, err := DockerLocalCodec().FromEnv(get); err == nil {
		t.Error("a name in another project was accepted")
	}
	if DockerLocalCodec().On(func(string) string { return "" }) {
		t.Error("On without the variable")
	}
}
