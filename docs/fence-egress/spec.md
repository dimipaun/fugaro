# Fence: a way out to package registries, and a home that agrees with `$HOME`

Owner: Dimi Paun. Written 2026-12-11 from issues #5288 and #5289, each quoted verbatim below. The direction was settled with the owner before this was written; the reconciliation holds the decisions.

## What

Three changes to what a fenced command (`internal/fence`) gets, and one message:

1. **`warm` gets the network (phase 1).** The cache entry's `warm` command (cache-fallback-warm T5, approved, not launched) runs under the fence provisioning's `mise install` runs under: `fence.Options.KeepNetwork` and mise's scrubbed environment (`provisionEnv`), not `childFence`. A first run's `mvn -q dependency:go-offline` can then fill the cache, and every later run restores it. No new key.
2. **An egress allow-list (phase 2).** A catalog entry may declare `egress`, a list of `host[:port]`, next to `services`. It reaches the run the way `services` does. The runner serves an HTTP forward proxy (CONNECT for HTTPS, plain proxying for HTTP) on a unix socket under the run's state directory, outside the fence. The fence entry relays a port on the fence's loopback to that socket. Fenced commands get `HTTPS_PROXY`/`HTTP_PROXY` (and `NO_PROXY` for loopback) and the JVM's proxy properties. The proxy allows only the listed hosts and refuses any address it resolves into `169.254.0.0/16`, whatever the name. An entry with no `egress` changes nothing.
3. **passwd agrees with `$HOME`** (#5289). The fence entry, in its own mount namespace, bind-mounts over `/etc/passwd` a copy whose uid-0 line has the run's `$HOME` as its home. Java's `user.home`, and every tool that reads its home from passwd, then finds `$HOME/.m2` and the rest.
4. **A failure names the fence.** When a fenced verify command fails and its output shows a name-resolution or connection failure, the run's finding says the fence has no network and names the fix: a catalog `egress` entry, or a cache entry's `warm`.

## Why

- The fence cuts the network so repository code cannot take the job's token from the metadata server (RS5, #4436). It also cuts every package registry, so a shared-profile run of a Maven, Gradle, npm or pip repository cannot build or test (#5288).
- `warm` already exists to fill a cache entry once; under the fence it cannot download, so it never could. With the network it carries the same accepted residual `mise install` carries today (`docs/checkout.md`), and only for a command the repository declares to fill a cache.
- `warm` cannot cover a dependency the agent adds during the run. The allow-list proxy can, and keeps the metadata server out: the route out is the proxy alone, and it judges each connection by host and resolved address.
- The allow-list belongs to the owner, not the repository: `fugaro.yaml` is repository code and could point anywhere. The catalog entry is the project's, and it is where the image that carries the registry's `settings.xml` is declared.
- A bind-mounted passwd fixes every passwd reader in a few lines of the entry's own code. Mapping the run user's uid instead would cost the entry the capabilities it needs to raise the loopback; `JAVA_TOOL_OPTIONS` covers the JVM alone and prints a banner on every start.

## Considered and declined

- A new `commands.prefetch` key: `warm` already is that step, gated on the cache it fills.
- An allow-list in `fugaro.yaml`: repository-controlled.
- An allow-list in the project policy per repository: widening, which the policy merge (only tightening wins) does not model.
- A `fugaro validate` note on every repository with build commands and no `egress`: it would fire for the many that download nothing.
- `--map-current-user`, nested user namespaces, `--keep-caps`, `JAVA_TOOL_OPTIONS`: see Why.

## Notes

- Phase 1 changes one line of cache-fallback-warm T5 (`childFence` becomes the mise fence and `r.env` becomes the provisioning environment); its plan and `docs/checkout.md`'s residual sentence change with it. `SECURITY.md` names `warm` beside `mise install`.
- The fence entry already lives for the whole command as the PID namespace's init (`wait_linux.go`), so the relay is a goroutine there.
- Maven reads `https.proxyHost`/`https.proxyPort` from `MAVEN_OPTS` or its settings, not from `HTTPS_PROXY`; Gradle reads the same JVM properties. Which variable carries them is the reconciliation's to settle.
- A private registry's credentials stay where they are today (the image's own settings); the proxy carries bytes and holds no credential.
- `egress` changes nothing about a run without the fence (a local run).

---

## Issue #5288 (verbatim)

**0.39.0, shared profile job, Maven repository whose parent POM and dependencies come from a private Nexus.** The run's `commands.build` and `commands.test` can't resolve anything, because the fence gives them no network.

`internal/fence` runs every repository-controlled process (the agent, the verify commands, the workflow's setup) under `unshare -Urnpf --mount-proc`: a network namespace with no route out. Only loopback, the model gateway's socket and the image's declared services are reachable. In the run:

```
$ getent hosts <nexus host>          # nothing
[FATAL] Non-resolvable parent POM for <group>:<service>:${revision}: The following artifacts could not be resolved:
<group>:<service-parent>:pom:5.3.0 (absent): Could not transfer artifact … from/to <nexus>
fugaro verify build #2: FAILED (exit 1)
```

The agent's network is cut on purpose: the fence keeps repository code from reaching the job's token through the metadata server (RS5, #4436). But nothing gives a fenced build a way to reach a package registry:

- `docs/checkout.md` says "The dependency warm-up is the agent's job (or your `commands.build`)", and both run inside the fence.
- `workflows.<w>.cache` can't stand in. It restores and writes back outside the fence, but on a first run the cache is empty, and no step inside a run can fill it, so it stays empty.
- Only provisioning's `mise install` keeps the network (`fence.Options.KeepNetwork`, #4993).

So on a shared profile job, no Maven, Gradle, npm or pip repository whose build downloads anything can build or test. The run ends `tests_failed` with a draft pull request, after the review has already said `ship`.

**Expected:** a declared, narrow way for fenced commands to reach the registries a repository needs, without giving them the metadata server. For example:

- **An egress allow-list:** declared by the owner, not by the repository, since the repository's file is code that could be pointed anywhere. Fenced commands reach it through a forward proxy the runner starts on the fence's loopback (`HTTPS_PROXY`/`HTTP_PROXY` plus Maven's own proxy settings). The proxy allows only the listed hosts, never `169.254.169.254`.
- **Or a dependency warm-up step** that runs with `KeepNetwork` (as `mise install` does), declared per profile, e.g. `commands.prefetch: mvn -B dependency:go-offline`, before the agent starts, with its output kept in the cache. It would need the same scrubbed environment `mise install` gets.

Either way, `fugaro validate` or the launch should say up front that fenced commands have no network, instead of the first run finding out.

Related: the fence's uid-0 user namespace also sends Java's `user.home` to `/root` (filed separately).



## Issue #5289 (verbatim)

**0.39.0, shared profile job, a JVM build (Maven).** Inside the fence, the repository's commands run as uid 0 of a fresh user namespace (`unshare -U … -r`), and `/root` belongs to `nobody:nogroup`:

```
$ id; echo $HOME; ls -ld /root
uid=0(root) gid=0(root) groups=0(root)
/home/fugaro
drwx------ 3 nobody nogroup 82 … /root
```

Java takes `user.home` from the passwd entry of the uid, not from `$HOME`. So Maven looks for `/root/.m2/settings.xml` and `/root/.m2/repository`, and fails before reading the image's own settings:

```
[ERROR] Could not create local repository at /root/.m2/repository -> [Help 1]
fugaro verify build #1: FAILED (exit 1)
```

The image installs its Maven settings for the run user at `/home/fugaro/.m2/settings.xml`, and the cache entry restores `~/.m2/repository` into `$HOME`. The JVM sees neither. With `MAVEN_OPTS=-Duser.home=/home/fugaro`, Maven gets past it. Gradle, sbt and any JVM tool reading `user.home` would hit the same thing, as would any tool that reads its home from passwd rather than `$HOME`.

**Expected:** inside the fence the process's passwd identity agrees with `$HOME`. For example, map the run user's uid rather than 0 (`unshare --map-user=<uid>` / `--map-current-user`), or bind a passwd file whose uid-0 entry has `$HOME` as its home. Failing that, the runner sets `JAVA_TOOL_OPTIONS=-Duser.home=$HOME` for fenced commands. Until one of these lands, the fence's docs should mention it.

Related: the fence gives build commands no network, so registry downloads fail as well (filed separately).

