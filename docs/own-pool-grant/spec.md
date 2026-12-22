# run --pool with your own personal pool is refused at the grant

Owner: Dimi Paun. Issue #6161, received 2026-12-21; the body below is the issue as filed.

`fugaro run --pool <your own pool>` is refused at the slip grant: `grantPool` (`internal/credsvc/slip.go`) looks a `named_pool` up only among the published pools (`publishedPool`) and answers `errGrantNoPool` for anything else. A personal pool is never published, so naming it with `--pool` always fails, while `LauncherPool` would resolve it.

Expected: the grant admits a `named_pool` that is the caller's own personal pool in this project, read under the verified subject (`personalPoolFor`), and still refuses anyone else's.

Found while reconciling docs/personal-pools-default (O1, F15). Security path: credentials service.

🤖 Generated with [Claude Code](https://claude.com/claude-code)

