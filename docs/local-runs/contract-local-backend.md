# Contract: the local backend (C2)

D4524, D4526, D4528, D4535.

## Codec

- `backend.DockerLocal` (`docker-local`), `backend.DockerLocalCodec()`. Not `backend.Local` (`fugaro exec`), and never a value of `backend:`.
- Name: `projects/<p>/locations/<r>/machines/<machine>/containers/<container>`, every part `[a-z0-9-]`. `ExecID.Job` is the machine (the launcher makes its hostname fit), `ExecID.Name` the container (its `docker run --name`).
- The launcher sets `FUGARO_LOCAL_EXECUTION` (`backend.LocalExecutionEnv`) to the name, with `FUGARO_REGION` and `FUGARO_GCP_PROJECT`. It is the launcher's word, not a platform signal: never evidence.
- A docker-local process is `InCloud()`, not `Local()`: it takes the cloud path, fence included.

## Capacity

`backend.LocalCapacity.Free(ctx) (memBytes int64, running int, err error)`: Docker's memory less the running Fugaro containers' limits, and their count.

## Key

`local_runs.max_jobs` in this machine's local file (`localcfg.Config.LocalRuns.MaxJobs`), default 0 = off, never published. Its settings row, which lets an agent's session write it, is P3's.

## Stub

`openLocal` (`internal/cli/local_open_stub.go`) returns no backend until I1 deletes it and its test.

## Test labels

`internal/cli/local_*.go` is label `local`; tests of `placement*.go` carry `local` too (a glob cannot name a file that does not exist yet).
