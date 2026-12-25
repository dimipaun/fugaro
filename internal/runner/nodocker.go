package runner

// noDockerDaemon says this job has no Docker daemon. A backend that mounts one
// names it in the job's own DOCKER_HOST, so the answer never comes from the
// checkout or the agent.
func (r *run) noDockerDaemon() bool { return r.jobEnv("DOCKER_HOST") == "" }
