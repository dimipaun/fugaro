package backend

import (
	"fmt"
	"os"
	"strings"
)

// DockerLocal is the backend that runs a job with `docker run` on the
// launching machine (D4526). It is a per-launch placement and never a value of
// `backend:`. Local is the other thing: `fugaro exec`, with no container.
const DockerLocal = "docker-local"

// LocalExecutionEnv carries a docker-local run's own execution name into its
// container. Docker injects no signal of its own, so unlike the other codecs'
// this one is the launcher's word.
const LocalExecutionEnv = "FUGARO_LOCAL_EXECUTION"

// RelayHost reports whether host is the launching machine as a docker-local
// run's container sees it, where the person's relay listens: the one cleartext
// host, beside loopback, such a run sends its identity to.
func RelayHost(host string) bool {
	return host == "host.docker.internal" && DetectPlatform(os.Getenv).Backend() == DockerLocal
}

// DockerLocalCodec names a run
// projects/<p>/locations/<r>/machines/<machine>/containers/<container>:
// ExecID.Job is the launching machine and ExecID.Name the container. The
// project and region are the installation's, so a name binds to it as the
// other backends' do.
func DockerLocalCodec() Codec { return dockerLocalCodec{} }

type dockerLocalCodec struct{}

func (dockerLocalCodec) Backend() string { return DockerLocal }

func (dockerLocalCodec) Parse(name string) (ExecID, bool) {
	f := strings.Split(name, "/")
	if len(f) != 8 || f[0] != "projects" || f[2] != "locations" || f[4] != "machines" || f[6] != "containers" {
		return ExecID{}, false
	}
	for _, v := range []string{f[1], f[3], f[5], f[7]} {
		if v == "" {
			return ExecID{}, false
		}
	}
	return ExecID{GCPProject: f[1], Region: f[3], Job: f[5], Name: f[7]}, true
}

func (dockerLocalCodec) Format(id ExecID) string {
	return "projects/" + id.GCPProject + "/locations/" + id.Region + "/machines/" + id.Job + "/containers/" + id.Name
}

// FromEnv checks the name against the job environment's region and project, as
// the Batch codec does.
func (c dockerLocalCodec) FromEnv(getenv func(string) string) (string, error) {
	if !c.On(getenv) {
		return "", nil
	}
	name := getenv(LocalExecutionEnv)
	id, err := c.ParseInRegion(name, getenv("FUGARO_REGION"))
	if err != nil {
		return "", err
	}
	if got, want := id.GCPProject, getenv("FUGARO_GCP_PROJECT"); got != want {
		return "", fmt.Errorf("run %s is in project %s, not in the job environment's FUGARO_GCP_PROJECT (%q)", name, got, want)
	}
	return c.Format(id), nil
}

func (dockerLocalCodec) On(getenv func(string) string) bool {
	return getenv(LocalExecutionEnv) != ""
}

func (c dockerLocalCodec) ParseInRegion(name, region string) (ExecID, error) {
	id, ok := c.Parse(name)
	if !ok {
		return ExecID{}, fmt.Errorf("%q is not a local run name (projects/<p>/locations/<r>/machines/<m>/containers/<c>)", name)
	}
	for _, part := range []string{id.GCPProject, id.Region, id.Job, id.Name} {
		if !runPartRE.MatchString(part) {
			return ExecID{}, fmt.Errorf("local run name %q has a part that is not [a-z0-9-]", name)
		}
	}
	if id.Region != region {
		return ExecID{}, &WrongRegionError{Name: name, Region: id.Region, Want: region}
	}
	return id, nil
}

// ValidateRun is ParseInRegion plus the binding to job, the launching machine.
// No production caller, as on the other codecs.
func (c dockerLocalCodec) ValidateRun(name, region, job string) (ExecID, error) {
	if job == "" {
		return ExecID{}, fmt.Errorf("local run %s is not bound to a machine", name)
	}
	id, err := c.ParseInRegion(name, region)
	if err != nil {
		return ExecID{}, err
	}
	if id.Job != job {
		return ExecID{}, fmt.Errorf("run %s is on machine %s, not %s", name, id.Job, job)
	}
	return id, nil
}
