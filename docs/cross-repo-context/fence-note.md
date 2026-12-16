# Fence note (U1)

The verify fence (`internal/fence`: `unshare -Urnpf --mount-proc` plus the entry) confines the network, the PID space and `/proc`, and no path: it binds, hides and remounts nothing. A command run in or against `context/<owner>/<name>` is therefore not refused, and its build output lands in that directory like any other. What stops is a push: the checkout has no push URL and no runner push names it. Network use by such a command is the image's egress list, as for the run's own commands.
