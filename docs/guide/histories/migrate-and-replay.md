# Journal formats and migration

Choose the reader that matches your journal, then check an old or returned record without rewriting the evidence.

Ask which program and source revision wrote the journal, which rules it used, and what else was saved with it. A filename ending in `.jsonl` does not tell you how to verify it. Recognition, byte identity, replay under the rules and authority to continue are separate claims.

## Match the journal to its writer

| You have | Reader and scope |
| --- | --- |
| An installed Catchment library with `catchment/main` or a carried `histories/` directory and native cuts | `origin-world --json show --root LIBRARY --world catchment --history NAME`. Replays committed state and required parents under the installed world; [check each exported head](handoff.md). `origin-world verify` is for an explicitly selected local `task-v1` rule, not this built-in case. |
| A standalone Catchment runner directory (including `aion.json`, `world.jsonl` and any saved attempts) | Use the matching standalone executable from `hosts/catchment/cmd/catchment`: `catchment verify -out RUN_DIR` for a complete run; `catchment verify -out RUN_DIR -at N` checks a closed cut of `N` completed moments. Use `experiment-verify` rather than `verify` for that runner's separate experiment profile. The Catchment host shares rules with the installed world, not its journal layout or counts. |
| A standalone Cistern decision journal | Use the matching Cistern runner with `cistern verify -aion AION_FILE -journal JOURNAL_FILE` for the committed journal; this verification does not construct a provider. Keep the `attempts/` directory when moving a saved proposal to another machine; verifying the world alone does not verify or deliver that proposal. |
| A saved `temperature-history` comparison | Use `temperature-history replay ORIGINAL` for the original or `temperature-history replay CHILD PARENT_NAME` for a paired comparison. This checks its own native timeline under its research rule, not a generic Catchment history or the original measurements. |
| A deed journal for a registered aion, or an older ledger you need to identify | Use `origin-replay verify` for the matching registered implementation; use `origin-replay compat` for older formats and explicitly supported conversions. Do not feed a portable Catchment directory or a `show` projection to either as a substitute. |

Trusted Go hosts can execute callbacks during replay. Selected Starlark `task-v1` has a bounded evaluator; an arbitrary Go host is not that evaluator. Before you run a host's code against the record, check whether its replay path can write files or call a service. Read-only journal access does not prevent side effects elsewhere.

## Identify and copy an older ledger

The examples here use Linux Bash from the matching Go module root. If you already have a trusted matching `origin-replay` executable, set `replay` to its absolute path instead of building. On Windows PowerShell use an absolute path to `origin-replay.exe` and invoke it with `& $replay`. Windows can also build the same package with `go build -mod=readonly -trimpath -buildvcs=false -o "$replay" ./cmd/origin-replay`. Only use the executable after a successful build.

```bash
work=$(mktemp -d /tmp/origin-replay.XXXXXXXX) || exit 1
replay="$work/origin-replay"
go build -mod=readonly -trimpath -buildvcs=false -o "$replay" ./cmd/origin-replay || exit 1

ledger='ABSOLUTE_PATH_TO_THE_STOPPED_PRIMARY_JOURNAL'
"$replay" compat -ledger "$ledger"
```

Leave the original writer stopped. Without `-out` or `-check`, this inspects the input only. Save the default JSON report: `formats` counts records by format, `checks` says what was checked, `world` may name the rules, `losses` identifies individual records or fields, `limitations` lists things it could not check, and `error` / `next` report refusals and next steps. Add `-text` only when you want the human summary instead.

| Exit | Meaning for `compat` |
| ---: | --- |
| 0 | Checks passed within the stated scope. |
| 5 | Partial. This can mean no retained reference was supplied even when the input was readable and a copy could be written. An old inline draw without its own event is different: the tool reports it and does not publish a conversion. Read the report. |
| 1 | Refused data, a conflict or an I/O error. Preserve the original and the diagnostic. |
| 2 | Usage error. Correct the flags before interpreting the input. |

When the report shows a supported conversion, keep a separately retained **trusted original** for `-reference`; a second copy of the same suspect file is not evidence of the intended original. If you cannot get a reference, label the result partial. The conversion creates a new directory, not a replacement for the old file. Recheck the conversion with the same source and options, including any companion flags, using `-check` instead of `-out`.

```bash
reference='ABSOLUTE_PATH_TO_THE_SEPARATELY_RETAINED_ORIGINAL'
output="$work/converted"
"$replay" compat -ledger "$ledger" -reference "$reference" -out "$output"
# Read this report before checking the copy; if no copy was published, stop here.
"$replay" compat -ledger "$ledger" -reference "$reference" -check "$output"
```

`-reference` compares the PRIMARY journal byte for byte before conversion; it is not a completeness check for the world package or any companion files. Keep the original, the entire converted directory and the report. `origin.json` is written last. `source_sha256` identifies the original input bytes, `journal_sha256` identifies the transcribed starting journal, and `files` describes outputs including a continuation if one was made. The hash does not prove who created the original, that it was complete, or that all companion files match.

## Know what a conversion can preserve

- **Bare Decree, v1, Will/Delta v2 and timed Colosseum:** the converter can transcribe old envelopes and preserve timing columns separately; it does not reconstruct the old queue or invent missing Will fields or the meaning of a null. Mixed v2/v4 journals can be read without rewriting the old v2 prefix. Optional legacy exploration (`-steps N -world DIR` with `-out` or `-check`) needs an original-compatible world envelope, a surviving resident, and its recorded tier and position. It writes/checks a separate `continued.jsonl` and does not replay historical combat.
- **Room/Realm v3:** an envelope and rule-hash field may be renamed without changing the payload or causality. A historical inline draw with no independent position cannot be turned into a fabricated event. Without a matching host, storage checks are not replay.
- **ATLAS, Basalt Cove and METRON:** checks are under the original supported rules, not re-adjudication under today's rules. ATLAS continuation with `-events` needs paired `moments.jsonl` (use `-moments` if renamed); METRON needs original `operations.jsonl` and the `-aion` directory with `realm.json`. For other old hosts, get the original version-matched reader and companions rather than changing names or schema markers.
- **Auxiliary journals:** resident operations, authority or moment records, DLC registries, ATLAS outboxes and 0x00 shards have their own scopes. A checked side journal does not prove an event was accepted by the world, grant authority, or validate a cross-shard batch. If a format never stored an integrity chain, successful reading does not establish that nothing has changed or is missing.
- **Legacy Genesis Ignite v1:** pass the file explicitly with `-ledger FILE`; the result is framing inspection only (exit 5), not translation or replay. `genesis-ignite/offline-v1` is a different format. Use the original native runner, rules and saved proof if you have them. `origin-replay workroom` likewise only verifies a stopped `origin.workroom/2` archive; use the original classic reader for unmarked or v1 archives. Adding the v2 marker is not migration.

The matching source contains the exact supported formats and companion requirements in `cmd/origin-replay/COMPATIBILITY.md` and the command's own `compat -h`. A malformed tail, duplicate keys or inconsistent control journal is not a conversion target; preserve it and [recover a separate copy](recover.md).

## Check a returned native deed journal against a saved cut

This is a different operation from `compat`. `origin-replay verify` needs an aion directory containing `aion.json` whose implementation is in the command's registry (ATLAS or Basalt Cove in the supplied source). It re-executes deeds in a fresh runtime with the supplied or default `-run` and `-resident`. Use the same standing on both sides. The build refuses an unregistered or changed aion and leaves malformed or interrupted tails untouched.

On the sender side, after stopping the writer, set `aion` and `before` to the matching directory and file:

```bash
"$replay" verify -aion "$aion" -ledger "$before" -retain-cut
```

After exit 0, save `retained_cut` separately from the journal. It is a positive deed count, `@sha256:`, and 64 lowercase hexadecimal digits. It hashes canonical deeds, not file bytes. On receipt, set `returned` to the new journal file, stop its writer, and set `cut` to that separately saved value:

```bash
"$replay" verify -aion "$aion" -ledger "$returned" -expect-prefix "$cut"
```

`-expect-prefix` replays the entire supplied journal then compares the saved span. Require exit 0 and `prefix_expectation.status: "matched"`. This also reports a new `retained_cut` for the returned head. If the agreement was to return the exact original span and nothing more, use `-expect-terminal` *instead of* `-expect-prefix`. Exit 4 means replay succeeded but the requested scope did not match; with a prefix it reports `deed_count_shortfall` or `history_hash_mismatch`. Exit 3 reports the first replay divergence. Exit 1 is refusal or I/O; exit 2 is usage. A matching canonical prefix is not byte equality, a backup, proof of provenance, or proof that the new deeds were authorized. For a primary legacy whole-file byte check, use `compat -reference` with the original bytes instead.
