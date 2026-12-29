# Recover an interrupted history

Find the last committed step, keep the interrupted record intact, and decide whether a copy can safely continue.

Stop the writer before copying or investigating the record. Keep the first failure message, the exact command, its exit code and any output that says which step committed. A failed command might have published an earlier step. A successful stop might have left the run short of its target.

## Stop a running command and read back the actual head

From another shell, use the same absolute executable and history root paths as the running command. Set them again in that shell. For `catchment/main` from [First run](../start/first-run.md), use the following. If stopping another run, select its actual world, history name and root. In Bash, set `bin` and `history` to those absolute paths and use `"$bin"` in place of `& $bin`.

```powershell
$bin = 'ABSOLUTE_PATH_TO_TRUSTED_ORIGIN_WORLD_EXE'
$history = 'ABSOLUTE_PATH_TO_THE_ACTIVE_HISTORY_ROOT'
& $bin --json stop --root "$history" --world catchment --history main
```

`type: "stop"` with `requested: true` means the request was written for the current runner, not that it has already stopped. `requested: false` means no matching `run` received the request; this is not a general process kill and does not stop a `fork`. Wait for the writer to exit, then read the saved head:

```powershell
& $bin --json list --root "$history" --world catchment
& $bin --json show --root "$history" --world catchment --history main
```

A stopped `run` can report `type: "end", reason: "stopped"` and its actual `step`. `list` helps locate the history. `show` with no `--at` verifies the current committed head and reports its digest. Once it matches your intended record, `run --to N` with the same world, history and root continues to the absolute step `N`, not by `N` more steps. If an accepted export is involved, [continue only the verified copy](handoff.md#continue-only-the-verified-copy).

## Decide what the failure means

| What you observe | Next action |
| --- | --- |
| `show --at` refuses a step outside the committed range. | Retry without `--at` and inspect `head`. Nothing has been rewound or advanced by `show`. Choose a range within that head. |
| The world reports `outcome: "denied"` inside a verified view. | Read the attempted action and ruling; that is simulation evidence, not a CLI write failure. |
| The source pin for a replacement is refused. | Reopen the intended source and use `actions` with the exact `--at` and `--to` again. The full-head digest in `show --at` is not the pin for an earlier endpoint. |
| A replacement stops short or fails. | Keep stdout and stderr. If present, `replace_input.child` records the last confirmed `step` and `position`, and can include its `digest`. `complete: false` and `unknown_from` mark a suffix the command did not establish. Verify the available child on a separate copy; start another attempt in a fresh trial rather than overwriting it. |
| A received record verifies but a head or digest differs. | Leave both copies intact and ask for the matching export and trusted pins. Successful replay is not proof you received the agreed cut. |
| Missing parent, unreadable committed bytes, inconsistent rule, or a writer still owns the record. | Wait for the writer if needed. Keep the damaged or mismatched record separately; obtain the exact original rules and an intact copy with all needed parents, then verify there. Don't edit the journal or remove a lock to make it open. |

Keep any saved proposal and request records with a standalone host's journal. An incomplete publication is not authority to resubmit a resident request, invent a grant, or assume that a provider call never occurred. Carry recovery guarantees over only from the matching tool: the readers in [Journal formats and migration](migrate-and-replay.md) are not drop-in replacements.

## What the native commit marker means

In a native `worldpack/timeline` directory, `cut.json` records the committed extent of `history.jsonl`. `position` counts journal records, not world steps. `bytes` and `prefix_root` bind the physical prefix; `pending: true` marks a publication in progress, not a later commit. Even a complete record past that boundary is uncommitted. The history can also depend on parent prefixes stored beside it. Preserve the whole stopped library, including the selected timeline, its parents, its marker and any recovery archive; work on a fresh copy with the same relative layout.

Normal verification does not repair the file and rejects uncommitted trailing bytes. A matching native writer can replay the retained bytes and archive a pending advance as part of resuming. For a CLI operator who wants to preserve exactly what arrived, a failing `show` is not an instruction to run blindly: prefer verification of an intact copy, or have the host maintainer confirm the interrupted commit and recover a separate copy. Don't treat a `run` that creates a new record in the wrong root as recovery.

## For Go host maintainers: check a pending advance before writing

These native timeline APIs are in `github.com/origin-realm/origin/worldpack/timeline`. `dir` is the specific timeline directory (such as `histories/catchment/learner`), not the library root. `rule` must be the matching trusted `timeline.Rule`, with all required parent prefixes available. `until` is an absolute target step and `opts` are the matching host's `timeline.Options`. Use an unmodified working copy.

- **Normal read:** `timeline.Verify(dir, rule)` replays the committed history without editing or repairing it, including when checking that a restored backup is usable.
- **Checked resume:** For a modern native history with committed genesis and a recoverable pending ordinary advance, build the matching `*timeline.Session` and call `expectedRoot, err := session.VerifyRunPrefix(dir)`. This checks the retained history without treating the tail as committed. On success only, call `session.RunWithCheckedRecovery(dir, until, expectedRoot, opts)`. It rechecks the root and the pending publication under writer ownership, retains a nonempty discarded tail, and resumes allowed work. A changed root is a refusal, not permission to use a new pin without re-verifying. This is a Go host path, not an `origin-world` flag.
- **Archive without running the rule:** `timeline.RecoverInterrupted(dir)` can clear one admissible interrupted publication under writer ownership. If the tail is nonempty, it durably writes `recovery-tail-<fingerprint>.json` before truncating the uncommitted bytes and clearing the pending marker. A missing directory or marker can return success without recovering anything. Always verify with the matching rule afterwards.
- **Restore the exact interruption, not a commit:** `timeline.RestoreInterrupted(dir, name)` takes the archive's filename in that timeline directory. It retains the archive and returns the journal and marker to their pre-recovery state if the current boundary still matches. It refuses later commits, mismatched bytes and altered archives; an I/O failure can leave the journal and marker at different stages. The archive does not contain the retained prefix and is not a backup by itself. The source tree's `worldpack/timeline/internal/tailrestore` helper is a thin wrapper around `timeline.RestoreInterrupted` for maintainers; it is not an installed-world command, a verifier or a way to continue a history.

The low-level recovery path refuses a damaged retained prefix, extra bytes without a pending marker, a tail beyond one publication, an uncommitted fork change, and partial resident work it cannot classify. A pending fork needs the matching host and its original inputs; if that is unavailable, keep the evidence and use an intact separately verified copy. Read `worldpack/timeline/recover.go`, `ledger.go` and `recovery_archive.go` in the matching source for the rule-specific boundary. Do not edit the marker, journal, archive or ownership files by hand.
