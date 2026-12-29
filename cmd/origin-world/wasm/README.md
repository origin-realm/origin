# In-browser task rule preview

This WebAssembly command runs the same portable Go Starlark engine as the native
`origin-world` task-v1 host. It does not open a history, verify a law identity,
produce receipts, or write to disk or browser storage. The Go code makes no
network requests. The page and its worker must handle the source, request, and
returned text locally; do not log or upload them.

Build this directory from a module checkout that includes
`cmd/origin-world/internal/engine` and the pinned Starlark dependency.
Target `GOOS=js GOARCH=wasm` and use `wasm_exec.js` from the same Go toolchain;
the package and its tests are excluded from other targets. The module's
standard-library dependencies and the same engine as the native host are used;
neither the native command nor a JavaScript rule evaluator is linked in.

## Request and result

After the Go runtime starts, call `originPreviewRun(requestJSON)` with one JSON
string. The call is synchronous; use a worker rather than the page's UI thread.
The return value is another JSON string.

- `left`: required task-v1 source with exact first line
  `# origin-world: task-v1` (including support for CRLF).
- `right`: optional task-v1 source. Omit the key for a left-only run.
  A supplied but invalid source rejects the right branch.
- `cut`: number of left ticks before the fork, from 0 through 32.
- `steps`: highest number of additional ticks **per branch**, from 1 through 32.

The common prefix includes left initialization at step 0 and every successful
tick through the cut. The left branch begins with the existing cut frame. The
right begins by applying `fork` **at** the cut, with the unmodified left private
state, an empty action, and empty data. An ended left branch is still eligible
to fork. Both branches then use the task-v1 `step` phase, starting at
`cut + 1`, supplying `tick` and empty data. The preview never guesses a
different action when `tick` is not offered.

On success, the top level has `cut`, `steps`, `prefix`, `left`, optional
`right`, and `firstDifference`. Each branch has `status` and `frames`, plus
`error` when rejected. `limit` means the tick budget was reached; `ended`
means the rule reported done; `rejected` means a tick, fork, or right source
failed. Already accepted branch frames survive a later rejection. A rejected
right source or rejected fork has no frames. Invalid requests, a failed left
initialization or compile, or inability to reach the cut instead return a
top-level `error` with no trace.

Each frame contains only `step` and `view`. The view is a **string containing
the engine's exact public JSON object text**. Display that string directly:
parsing it into JavaScript numbers and then stringifying it can change the
integers. The preview never returns the task state, action list, or a native
host wrapper. Rules decide what to put in their own public view. Diagnostics
name a stage and step (or source line and column when available) but do not
echo rule error strings or evaluator failures that can include private state.

`firstDifference` compares public JSON values on shared measured steps,
including the cut itself. Dictionary key order does not count as a difference;
array order and all signed 64-bit integer digits do. A missing frame or
rejection is not a difference. `null` means there was no measured public
difference, **not** that the laws or their private states agree.

## Bounds and the native host

The engine limits each source to 16 KiB of UTF-8, each input frame to 64 KiB,
each returned task object to 2 KiB, and each evaluation to 20,000 Starlark
execution steps. Its portable profile also bounds syntax and JSON nesting
and accepts only signed 64-bit integers. The preview limits the whole request
to 200 KiB of UTF-8, each exact view to 2 KiB, the result to 99 frames, and the
encoded result to 512 KiB. No public view is truncated to fit a budget.

Task-v1's native command can run for more steps and use explicit controls,
recorded data, law identities, and a chain of selected successors. None of
those history or control operations are available here. An identical right
source is permitted as a same-law fork in the preview; it is not a duplicate
selection for native `--trusted-fork`. Agreement here measures a conditional
trajectory with the supplied rules and default tick, not permission to modify
a stored world, a replay of an existing history, or coverage of other actions.
