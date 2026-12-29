# ORIGIN ledger compatibility — origin-replay/1

**Keep the originals. Work on a separate copy.** For a complete journal whose
writer has stopped, run `origin-replay compat -ledger PATH -text`. Without
`-out` the command only inspects; it does not repair a tail or change
the old journal. Use your own stopped original and an unused output path.

Prepare an independently retained original and a working copy. The `-out`
target must not exist. Keep the source file and the entire copy. To check the
copy, use the same inputs and options, including any `-reference FILE`
used for `-out`. Replace only `-out` with `-check`.
By default, the command writes a single JSON record to stdout: `formats`
counts records by format, `world` names the rules, `checks`
lists what was checked, `losses` lists record-level losses, and
`limitations` lists what could not be checked. Exit **0** means the checks
passed within their stated scope; **5** means the checks were partial; **1**
means the command refused the data or encountered an I/O failure; **2** means
incorrect usage. See `error` and `next` for diagnostics. Conversion
does not repair duplicate keys, malformed tails, or mismatched control journals.

**Source verification.** Local format and continuation checks do not establish
that the input is the complete original. Without `-reference FILE`, the
command returns 5 even if it can read the input and write a checked copy. Use
a separately retained, trusted original for `-reference FILE`: it compares
the primary journal byte for byte before conversion, not the world package or
any companion files. A matching reference does not vouch for the original's
provenance, and the result can still be partial when other evidence is missing.

| Supported input | What the command can establish |
|---|---|
| Bare Decree, v1, Will/Delta v2, and timed Colosseum | Converts bare records and v1 to v2 and reads native v2 directly. It stores the four timing columns separately and does not reconstruct the queue. It never guesses missing Will fields from an ID, whether an old `null` used to be an empty array, or whether an empty object once held fields. Optional exploration can write new steps to `continued.jsonl` if you supply a compatible legacy world as described below. |
| Will/Delta v4 | Writes new and continued legacy adjudications as v4 without rewriting a v2 prefix. It can read the mixed journal directly. Without an independently retained original it returns 5 even if it can read the journal. |
| Room / Realm v3 | Renames only the Room envelope and its rule-hash field; the payload, rules, and causality are unchanged. An early inline draw without its own ledger position yields 5 after inspection; no event or copy is fabricated. Native Realm data can be read directly. Without the matching host only storage is checked. |
| ATLAS world v1/v2, Basalt Cove, and METRON | Replays against the original rule hash, never new rules. ATLAS needs its paired `moments.jsonl` to continue a copy with `-events`. METRON is checked under its original v2/v3 configuration; supply the original `operations.jsonl` and point `-aion` at the authored directory containing `realm.json`. |
| Other journals | Resident operations v1–4 checks installation acknowledgments. `moments/1` checks the paired prefixes and settlement; if `authority/1` is also present, the three files are checked together. These checks do not grant write authority. `atlas.scratch/1` checks only the observation chain. 0x00 ledger v1/v2 uses its original contracts to check a single shard's payloads, content IDs, and predecessors. The result is partial (exit 5): it does not read artifacts, resolve cross-shard references, or certify the batch watermark. |
| ATLAS side journals and DLC registries | Checks `atlas.desk/1`, `atlas.event/1` (including mixed journals), and `origin.resident.dlc/1` through their native readers and copies them unchanged. Without a historical hash chain, it may not detect edits, deletions, or reordering. It does not prove that a world accepted an event or that a module ran or was authorized. |
| Legacy Genesis Ignite v1 (Basalt Cove) | Name the ledger file explicitly with `-ledger FILE`; directory discovery does not look for old Ignite books. The command identifies `genesis-ignite/v1` and checks record framing only (exit 5); it does not convert or replay the installation. This release does not provide the legacy runner. Use a version-matched native runner with the original rules, world package, and any saved replay proof, keeping the original filenames. `genesis-ignite/offline-v1` is a different format and its runner cannot replay v1. |

To add three new exploration steps to a separate copy, supply your own stopped
legacy journal and a compatible legacy world directory. Replace
`LEGACY_WORLD_DIR` with that directory and choose an unused output path:

    origin-replay compat -ledger old.jsonl -out walk -steps 3 -world "LEGACY_WORLD_DIR"

No legacy world is bundled for `-world`. The reader loads the world's
`embodiment/contracts/constraint-envelope.json` and tier declaration files
under `embodiment/tiers/`, such as `tier-N-name.json`. The journal must
contain a surviving resident whose recorded position and tier can be recovered;
that tier must allow `explore` under the supplied envelope. The continuation
checks the journal prefix and the new movement steps under that envelope. It
does not validate the whole world package or its author, or replay old combat.

This release does not include the original Tidewatch, Bell Quay, or Basaltwatch
hosts. To continue one of these histories, supply its version-matched original
host, use a verified copy, and keep the conversion receipt. The archived
Basaltwatch cut also requires its exact retained world and operations journals.

`origin.json` is written last. It records the converter, the source
filename and SHA-256, and the checksums of companion journals and output files.
Use `source_sha256` to identify a byte-for-byte source. `journal_sha256`
identifies the transcribed starting journal; for the end of a continuation, see
`files`. Hashes do not prove provenance or that the history was never
truncated. To locate missing records or changed bytes, use
`compat -reference`. If you only have an expected terminal under native
rules, use `verify -expect-terminal` instead; this does not compare source
bytes. Existing applications can still append to a complete working copy with
`NewPersistentLedger`, which loads existing records before the first
append and refuses to append after an invalid tail. To read history at open
time, use `OpenPersistentLedger`. Numeric parsing keeps the legacy
behavior, including `1.0` and `1e2`; it retains an exact large
integer only when a floating-point round trip would change its digits.

## Retain an author's cut before a handoff

For a native journal that this build can replay with its registered aion,
stop its writer. Verify your own journal and request a cut:

    origin-replay verify -aion "WORLD_DIR" -ledger "before.jsonl" -retain-cut

After exit **0**, save the JSON `retained_cut` value somewhere you control,
separate from the journal you hand off. Keep the same aion and replay
standing; if you supplied `-run` or `-resident`, use the same values later.
A cut is a positive deed count followed by `@sha256:` and 64 lowercase
hexadecimal digits. The hash is of the canonical deeds, not the file bytes.

When the journal comes back, stop its writer and substitute your saved value
for `SAVED_CUT`:

    origin-replay verify -aion "WORLD_DIR" -ledger "returned.jsonl" -expect-prefix "SAVED_CUT"

The command replays the entire returned journal under the named aion's rules,
then compares the first saved number of deeds. A matching prefix, even in an
equal-length journal, gives exit **0**, `prefix_expectation.status` of
`matched`, and a new `retained_cut` for the entire replayed journal. A replay
can succeed while the comparison fails: exit **4** with
`deed_count_shortfall` means too few deeds; `history_hash_mismatch` means
the saved prefix does not match. Neither failure issues a new cut. A refused
or diverging replay has no prefix verdict or new cut.

Use `-expect-terminal "SAVED_CUT"` instead to require the exact deed count
and canonical history hash. It rejects a longer history even if its prefix
matches. The two expectations cannot be combined. For a legacy whole-file
byte comparison, use `compat -reference FILE` with a separately retained
original; that check is unchanged.

A matched cut shows that the replayed journal has the same canonical deeds
in the saved span, if the value you supplied really came from the intended
prior journal. It does not establish byte-for-byte identity, provenance,
completeness of the original, a unique continuation, or approval or
authority for any later deeds. A cut is not a backup from which to recover
the original.

## Workroom archives

`origin-replay workroom -ledger PATH` opens a stopped
`origin.workroom/2` job directory or its `steps.jsonl`. Its
`job.json` must contain the exact marker `"schema": "origin.workroom/2"`.
Unmarked classic archives and `origin.workroom/1` are not replayed or
converted here. Keep them unchanged and use the original, version-matched
classic reader. Adding the new marker to a classic archive is not a migration.

The version 2 protocol uses `Owner` for the requester, `Workroom`
for the desk, and `OH` as the default planning actor. The initial
record may declare its original planner in `leader`. Scheduled workers
use `Codex · <Model> (piece N)`: the reader takes the last dash-separated
component of the scheduled model (after trimming trailing dashes), capitalizes
its first letter, and uses the one-based position in the approved schedule.
The state values are `proposed`, `approved`, `done`,
`adopted`, `failed`, `discarded`, `writeback-stopped`,
`interrupted`, and `superseded`. The owner approval and decision
values in `approved_by` are exact:

| Action | Recorded value |
|---|---|
| Approve a plan | `Owner confirmed the plan` or `Owner chose to start immediately` |
| Adopt a result | `Owner chose to adopt` |
| Decline a result | `Owner declined` |
| Stop only local writeback | `Owner chose to stop local writeback only` |
| Change the request | `Owner changed the request` |

When present, `intent_id` is `job-` followed by the lowercase
SHA-256 of the compact JSON array
`["origin.workroom/2", id, text, model]`, encoded as by Go's `json.Marshal`.
The first step stores it in `event_id` and later steps refer to it in
`caused_by`. The classic identity domain is not accepted in version 2.
As before, an archive with no intent ID must have no event ID or cause references.
These IDs are linkage checks, not proof of provenance. The reader retains the
`state`, `verified`, and `steps` output fields and the
recorded step values. It does not run recorded work or change the source files.

## Changes to compatibility

Any change to persisted meanings requires a new version. Keep old readers with
their original rules rather than changing the meaning of a version in place.
Regression checks must cover old and new records, refusal of corrupt journals,
and a separate-process check when continuation is supported. Support has no
automatic expiration date. Built-in support may end only after its scope and
alternative have been announced, an independently checkable equivalent
migration or a usable frozen reader exists, and the project owner explicitly
approves the change.
