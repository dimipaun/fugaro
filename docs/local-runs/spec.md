# Fugaro: Local Runs

## Goal

Run Fugaro's Dockerized jobs on the user's own machine when Docker is available and there's room, and send the rest to the cloud. Same command either way; the user doesn't need to care where a job lands.

## Motivation

- Fugaro moved jobs to the cloud because older laptops (e.g. a ~7-year-old Intel MacBook) struggled to run agents locally.
- Newer machines (e.g. an Apple Silicon MacBook Pro) can run 7 to 10 agents locally without strain.
- That local capacity is free and fast, so Fugaro should use it.

## Approach

- Local is one more execution backend, alongside Cloud Run and VM.
- Placement is local first, cloud as overflow.
- A local job must behave the same as a cloud job:
  - credentials come through the Fugaro credential service,
  - the same egress fence applies,
  - results come back the same way.

## Capacity check

Start simple:

- **Hard cap:** a user-set maximum number of concurrent local jobs (e.g. 8). Anything past the cap goes to the cloud.
- **Docker memory check:** don't start a new local job if Docker's memory is nearly full. On a Mac, Docker runs in a VM with a fixed memory limit, which is usually what runs out first.

Why not CPU load: agent jobs sit idle waiting on the model, then a build or test run pins every core. A load snapshot looks idle right before it isn't. Smarter signals (CPU, battery) can come later.

## Architectures

- Cloud images are currently built for x86-64 only; Apple Silicon is ARM.
- Build multi-arch images with buildx, pushed under one tag. Docker picks the right one on each machine: x86 in the cloud, ARM on the laptop.
- ARM builds under emulation in the cloud are very slow, so use a native ARM builder (the Mac itself can do it).
- Fallback: images that won't build on ARM run as x86 under Rosetta on the Mac. Slower, occasionally flaky, but works.

## Interrupted local jobs

- If the laptop sleeps, shuts down or goes offline, the local job stops. That's expected.
- The job is marked failed; the user reruns it if they care.
- No automatic failover to the cloud. Detecting a vanished local job would need a cloud-side orchestrator watching it, which adds a whole new service to save one rerun. Not worth it for now.
