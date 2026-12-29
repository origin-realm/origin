# Compare two futures under different rules

Use `fork-rules` to see what two versions of a trusted local Starlark rule do after the same history. Bring two `.star` sources; you don't need an existing history, a server, or a model. To write the two files, start with the [task-v1 cistern guide](task-v1.md). Try its original inflow of 1 and a revision with an inflow of 3, leaving the `initial` and `fork` behavior unchanged.

## Run both futures

From an ordinary local directory containing `original.star` and `revision.star`, with a trusted `origin-world` executable on your path:

~~~text
origin-world fork-rules --trusted-original original.star --trusted-revision revision.star --at 4 --steps 8 --out pair
~~~

The original rule runs through step 4. Both futures then start from that recorded cut: `main` keeps the original rule, and `changed` records one change to the revision at the cut. `--steps 8` requests up to eight more steps per future, not a final step number. A rule can finish earlier. Both sources must be distinct, valid task-v1 files, and the original must reach the chosen cut.

The result identifies the shared prefix, both verified heads, and the first observed difference in the authored public views. The comparison uses the shared steps within the requested futures; it reports any reading gaps and any unpaired tail. A gap can hide an earlier difference. Matching views do not establish matching private state. For the cistern rules, the shared cut has 4 units and the first different step is **5**: both inherited 4, then the original reached 5 and the revision reached 7.

Use a new output directory with an existing ordinary local parent, outside existing history and installation directories. Do not use linked paths. The command opens only the two specified rule sources; it doesn't open or change an existing history. If creation fails after reserving its output path, the directory may be left incomplete. Choose a different new output path for a retry.

## Take the pair and verify it

Keep the entire pair together:

- `original.star` and `revision.star`: the exact selected rule sources.
- `histories/`: the original history and the changed child in native ORIGIN format.
- `READ-ME.txt`: verification and continuation commands for this pair.
- `rule-futures.json`: the completion record for the cut and both delivered heads. It is not trusted as a replay result or a signature.

From the pair's parent, review both included source files and only then choose to run them with your own trusted executable:

~~~text
origin-world verify-rules --trust-local-rules --at 4 pair
~~~

`--at` is optional: without it the verifier derives the cut from the native change. The verifier replays both histories, checks the native common prefix and rule change, and compares the result to the saved completion record. It evaluates the trusted Starlark rules, does not launch executables from the pair, and does not write to the histories. For a machine-readable result use `origin-world --json fork-rules …` or `origin-world --json verify-rules …`.

A pair is unsigned. Replay confirms consistency with the selected local rules; it does not identify the sender or establish where the material came from. Share the whole pair only with someone authorized to read both rule sources and histories.

## Continue a copy

Leave the received pair unchanged. Make a new local copy of the entire directory, including both native histories and their lock files, rather than linking to it. From the copy's directory, run the normal command in its `READ-ME.txt`. For the changed cistern history, substitute the reported world ID (the original rule's ID):

~~~text
origin-world run --root histories --world ORIGINAL-WORLD-ID --history changed --trusted-rule original.star --trusted-fork revision.star --to 13
origin-world verify --root histories --world ORIGINAL-WORLD-ID --history changed --trusted-rule original.star --trusted-fork revision.star
~~~

To continue the original history, use `--history main` and omit `--trusted-fork revision.star`. `--to` is the absolute endpoint and applies to an active rule only. After continuing a copy, ordinary `verify` checks the new native head; `verify-rules` checks the original delivered pair, whose two saved heads no longer describe the continued copy.
