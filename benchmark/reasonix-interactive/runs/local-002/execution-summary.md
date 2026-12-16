# First live coding attempt — local-002

The frozen Reasonix CLI actually executed the five tool calls below in the local ChatGPT container. The current-session model selected each call from the actual serialized request. This is a synthetic integration task, not Terminal-Bench.

| Round | Actual action | Actual outcome |
| --- | --- | --- |
| 1 | read_file allocation.py and test_allocation.py | Both files returned |
| 2 | bash python3 -B -m unittest -v test_allocation | Exit 1: three failures, one error, one pass |
| 3 | edit_file allocation.py | One exact replacement |
| 4 | bash same unittest command, verifies public allocation tests pass | All five passed |
| 5 | final answer | CLI exited 0 |

After exit, freeze and hash candidate and public tests. Separate Fraction oracle checked 1009 valid and 17 invalid input cases; all passed. No changes after grading. Fixture, candidate, grader, runner, and receipt hashes preserved. Full raw model requests not published.

Sandbox bootstrap: CI run 49706926700, artifact 16958201729, ZIP SHA256 305c2d273d988f6fe610b2d62cb1861bbf0c9ee9026d5e81cfffae347a171bb4. Ubuntu bubblewrap package exported through signed APT metadata, SHA256SUMS verified. Root-level mount probe failed; using separate unprivileged UID 65534 allowed base and network namespace probes to succeed. Outside-workspace write and operator-only mailbox access checks passed. Original Reasonix sandbox kept enabled.

Reproduce grade without a model call: from benchmark/reasonix-interactive, run python3 -B grade_allocation.py runs/local-002. For another first attempt use a new run directory and new task; never overwrite this recorded candidate.
