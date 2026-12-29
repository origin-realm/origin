# Genesis Ignite: an offline tide experiment


Does a real refusal change what a resident does on seeing the same water depth again? Here the world decides whether Walker crosses the causeway; the memory policy does not know the crossing threshold. A second process can rebuild the decisions and world results from the ledger.

## Run, resume, and replay

From the repository root with Go 1.23 or newer (Windows or Linux). Use **two new empty directories**, not an ORIGIN world, a user-data directory, or a linked directory. No model, key, account, GUI, or network service is needed.

```sh
mkdir ./ignite-rules
mkdir ./ignite-memory
go run ./cmd/genesis-ignite run -dir ./ignite-rules -policy rules -hours 16 -interval 1ms -replay-every 16
go run ./cmd/genesis-ignite run -dir ./ignite-memory -policy memory -hours 12 -interval 1ms -replay-every 16
go run ./cmd/genesis-ignite run -dir ./ignite-memory -hours 4 -interval 1ms -replay-every 16
go run ./cmd/genesis-ignite replay -dir ./ignite-rules
go run ./cmd/genesis-ignite replay -dir ./ignite-memory
```

Open each `ignite-ledger.jsonl`. The first 12 `hour` records have identical `deeds`. At zero-based `moment:12` (the 13th hour), both face 380 mm. Rules tries `cross` again and is denied; memory chooses `wait` after the refusal at that depth. The observation and choice show what the walker saw and why it acted; the lesson records the effect of a **settled** action. A wait records no crossing outcome. Version 3 still ages its recollection once for that completed hour. `ignite-status.json` gives action and denial counts; `ignite-recap.md` shows the last complete ten-hour block.

`run -hours N` adds N hours and checks the finished boundary. Without `-hours`, create a file named `STOP` in the experiment directory or interrupt the process to stop at a durable boundary; clear your own STOP before resuming. `-interval` changes wall time; `-replay-every` changes the periodic checkpoint, not the world's clock. A mode omitted on resume keeps recorded memory active; an explicit downgrade to rules is rejected. `-test-tide` with `-policy memory` in a separate new directory exercises the same algorithm under a 17-hour 26-461 mm tide. It does not change the crossing law of a live experiment.

## Optional memory version 3

Start another isolated experiment with `run -policy memory -memory-version 3`.
New memory runs still default to version 2. A resume without a version uses
the recorded algorithm; an explicit conflicting version is refused.

Version 3 ages recollection once per completed world hour, even when
Walker waits. An actual success followed by a refusal at the same depth can
leave an unresolved conflict. Before maturity, the resident must first
wait at a depth refused before the conflict and encounter it again before
trying one such check. A mature recollection refuted by an actual outcome
may check an older refusal that it has already waited through. Only a
settled, granted check confirms a new epoch. A refusal consumes the check
without discarding prior experience. A separate newly witnessed contradiction
can justify a different check; empty waits cannot reissue one. Waits never
create a crossing witness.

If a formerly refused route opens but none of the resident's observations
or existing actions reveal a change, there is no free way to discover it.
In one fixture, the resident missed four such openings and made no extra
probe. Early and mature local restrictions each produced one additional
refused check in the measured windows and no rotation. If a check confirms
a new epoch, the new policy can also reconsider other old refusals; its
total extra attempts are not bounded by the one conflict check. The shipped
Cove law stays fixed; turning results use a separate test fixture.

## What learns and what is checked

Walker starts by attempting unseen exact depths. In memory mode, 40 cumulative threshold cues (25 mm apart) feed the public [adaptive memory](../../nous/memory/adaptive.go), which estimates refusal risk from witnessed crossings. An exact refusal is tracked separately: in version 2 it causes waiting unless sufficiently close successful evidence, newer than the refusal, justifies a retry. Evidence used for a retry is consumed; an unchanged repeat of the same success does not keep buying retries. A granted retry clears the exact refusal. Version 3 keeps that path but can also use the bounded conflict check described above. `rules` is a fixed baseline that always tries to cross; NetKeeper follows the same fixed rule in both arms. The shipped law is fixed: the test of correction after a successful probe controls the feedback, not the real world's law.

The independent replay process rebuilds the world, checks restored observations and choices, freezes inputs, regenerates both residents' submissions, compares kernel events, and folds the lessons again. The writer compares that process's summary with its own and saves `ignite-replay.json`. A future replay checks that saved prefix when present. Standalone `replay` reads and recalculates; it does not repair, append, or certify the source. An interrupted run may have a partial hour, not an extra committed hour. After a red light, preserve the ledger, world pack and last receipt; do not continue without understanding the discrepancy.

This is a same-implementation reproducibility check, **not** a signature, external attestation, or general detection of a jointly replaced/truncated ledger and receipt. It is not evidence of a changing world law, transferable resident memory, provider learning, better survival, or superiority outside this fixture.

## Command and format compatibility

The older resident-name flag is not an alias. Use `-policy`; existing
native offline-v1 ledger fields and fixture IDs are unchanged for replay. In the ledger only, the `chao-learn` and `chao-choice` record kinds, `chao_learn`, `chao_choice`, and `chao_lesson` keys, and the fixture's native standing IDs are frozen. They are not CLI names. The status and recap label the two roles as walker and net keeper.

- Still `run` / `replay`, with `-dir`, `-interval`, `-hours`, `-replay-every`, and `-policy rules|memory` on the applicable subcommand. `-dir` is always explicit; no environment or user-directory fallback. Model mode and flags are rejected.
- This command writes and reads only its own `genesis-ignite/offline-v1` format. Preserve `ignite-world.json`, `ignite-ledger.jsonl`, and any `ignite-replay.json` together for resume or replay. It does not import historical Ignite v1 ledgers, even offline ones, or replay paid-model decisions. The old `origin-replay compat` route identifies certain historical envelopes only; if it suggests this same executable name, use the original matching native version for that ledger, not this command.
