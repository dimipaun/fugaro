From the #6684 review. Neither blocks 0.49.0.

1. The slip grant marks a pause resumed before the launch. If the job then fails to start (a transient Cloud Run refusal), later ticks skip the pause and `fugaro resume` says already resumed. Before #6684 the daemon retried. A fix lets the service grant again when the marked run never started.
2. A paused run with `--context` repositories is refused to the orchestrator on the launch route every tick until someone resumes it by hand; off that route it starts with no slip and on a pool-only project fails at its first model call.
