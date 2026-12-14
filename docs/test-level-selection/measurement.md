# Test-level selection: measurements

## Check 1023 (O2c, U1): narrowing by name does not flake the update tests

Run by the owner 2026-12-13 to 2026-12-14 on a MacBook Pro, `--rounds 5`, against a checkout carrying #5458 (the tests drop an inherited `FUGARO_` variable; 90m per invocation).

| Round | A (`^TestU`) | B (the update tests by name beside the first 2228 of 7861 others) |
| --- | --- | --- |
| 1 | pass, 3964 s | pass, 3042 s |
| 2 | pass, 1221 s | pass, 2963 s |
| 3 | pass, 1186 s | pass, 2564 s |
| 4 | pass, 1182 s | pass, 2554 s |
| 5 | pass, 1180 s | pass, 2590 s |

**Answer: no flake.** B passed every round A passed; D3833's fear did not show. The sample is 5 rounds, not the plan's 20, and B names about a third of the package's other tests (the argument limit). Round 1 shared the machine with other test runs.

Earlier attempts measured nothing: an exported `FUGARO_PROJECT` failed hundreds of tests on both sides, and the 20m limit cut A on this machine.
