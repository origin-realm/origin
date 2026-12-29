# Archive and inspect records

Pack your own closed line log as standard gzip and tell recovered bytes apart from a structurally inspected ORIGIN journal or a verified replay.

## Carry a file that another program can read

Set up a [separate Go module](use-go.md). Take a closed regular file, such as your own JSON Lines maintenance record. Close its writer and keep it quiescent. The compressor checks framing and limits, not JSON semantics: use newline-terminated records; an unfinished final line is not a complete record. Pass absolute paths and a new destination. The limits bound the original bytes and compressed carrier independently.

Save this as `main.go` in your consumer project. It archives once and emits the byte identities on standard output.

```go
package main

import (
    "context"
    "encoding/hex"
    "encoding/json"
    "log"
    "os"

    "github.com/origin-realm/origin/chronos"
)

func main() {
    if len(os.Args) != 3 {
        log.Fatal("usage: record-tools ABS_INPUT ABS_NEW_GZIP")
    }
    limits := chronos.JournalArchiveLimits{HistoryBytes: 1 << 20, CarrierBytes: 2 << 20}
    identity, err := chronos.ArchiveJournal(context.Background(), os.Args[1], os.Args[2], limits)
    if err != nil {
        log.Fatal(err)
    }
    record := map[string]any{
        "history_bytes":  identity.HistoryBytes,
        "history_sha256": hex.EncodeToString(identity.HistorySHA256[:]),
        "carrier_bytes":  identity.CarrierBytes,
        "carrier_sha256": hex.EncodeToString(identity.CarrierSHA256[:]),
    }
    if err := json.NewEncoder(os.Stdout).Encode(record); err != nil {
        log.Fatal(err)
    }
}
```

Place your own log at `events.jsonl` in the project directory. For example, in Bash from that directory:

```bash
(
    set -o noclobber
    GOWORK=off GOTOOLCHAIN=local GOPROXY=off go run -mod=readonly . "$PWD/events.jsonl" "$PWD/events.jsonl.gz" > sender.json
)
```

A successful call yields a gzip and a JSON record with the original and carrier lengths and their SHA-256 digests. With different input bytes, expect different identities; even the whitespace and line endings of the original enter its digest. Retain the JSON through a trusted channel separate from the carrier. Digests from the same untrusted source do not establish origin.

If the command fails, the caller must not promote the output or its identity record: a created file may remain on failure. Check the source writer, complete record framing, file paths and both byte limits. Retry with fresh output names instead of taking a partial file to be a successful prior archive.

## Recover without an ORIGIN runtime

A standard gzip reader can recover the original bytes, including line endings. Neither gzip recovery nor the two Go archive helpers acquire ORIGIN native journal custody; archive a regular file only after its writer has finished and the source is quiescent. For untrusted input, compare the carrier length and digest with the trusted record, bound decompression to the expected original size, and check the original length and digest before using the result. In Go, `chronos.MaterializeJournalArchive(ctx, source, destination, expected, limits)` enforces both pinned identities, the bounds and single-member framing, while writing to a fresh destination. `expected` is a `chronos.JournalArchiveIdentity`: convert each pinned hex digest to a 32-byte array and use the pinned counts rather than measuring the received file to invent its expected identity. Failure can leave an incomplete destination here too. Recovery proves byte correspondence, not event validity, authorship or authority to append.

## Ask a native journal a different question

Path-based ORIGIN journal inspection uses a native ownership backend, even for a read-only call. Use Windows or Linux outside Android, on a filesystem that supports that backend. Other targets refuse ownership with `ErrJournalOwnershipUnsupported`. This applies to `chronos.InspectJournalWithEvidence`, `kernel.OpenVerifiedJournalHistory`, and `tekton/inspector.Open`; successful gzip extraction on another platform does not show that these APIs can inspect the result there.

For a closed ORIGIN journal, `chronos.InspectJournalWithEvidence(path)` returns the parsed, detached ledger and `JournalEvidence{Bytes, SHA256}` from the same descriptor. It uses read ownership and refuses a conflicting owner; if it reports `ErrJournalNeedsRepair`, it leaves the tail untouched. Keep the original and resolve custody or recovery before drawing conclusions. Read-only inspection does not replay laws. For a native world and matching replay runtime, use `kernel.OpenVerifiedJournalHistory(path, replay)` for law-verified history, then `ReadHistoryPage` or `PrefixAnchor`. Copying bytes, parsing bytes, replaying laws and gaining write access are separate operations.

When integrating stored native values, `proto/spec` defines the contract for current types such as `Prayer`, `Decree`, `Ark` and `Scroll`. Use each native validator where the call expects it, not an ad hoc JSON struct asserting equivalent semantics. For comparing allowed structured values, `spec.CanonicalBytes(value)` and `spec.CanonicalDigest(value)` work on the canonical value representation; that identity is not the byte digest of the gzip or journal, nor does canonical encoding verify an event. Preserve bytes and revision when the original representation matters.

To find a range that satisfies bounds and closed intervals on the same quantity, use `spec.IntersectQuantities` with all endpoints in exactly the same nonblank unit; see [Intersect quantity bounds](../../reference/quantity-intersection.md). Invalid or incomparable inputs return an error; if there is no error and `result.Empty` is true, the constraints have no common solution and the result retains the conflicting endpoints.

For a **legacy** chronicle, `github.com/origin-realm/origin/tekton/inspector` takes a different route: `inspector.Open(path)` reads a legacy chronicle; `Trace(seal,depth)` follows recorded causal ancestry, `Reconstruct(moment)` projects state from deltas and `Audit()` reports consistency findings. This uses the root package's `origin.Decree` with `origin.Moment` and `origin.Sigil`, not `spec.Decree` with a native event ID. Don't pass a generic gzip or assume the legacy view validates current world law. For supervised resident state and recorded progress, use [managed inspection](inspect-managed-work.md) instead.
