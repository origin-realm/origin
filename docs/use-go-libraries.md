# Use ORIGIN libraries in your own Go project

You do not need to install an ORIGIN command, start a world, or configure a model.
Use Go 1.23 or newer and an ORIGIN source copy you already have. Import only the
package you need:

| For | Import | What you can keep |
| --- | --- | --- |
| Binary64 math | [seshat/nearest](../seshat/nearest/nearzero.go) | Use, for example, `nearest.Log1p(x)` for a computation in your own program. For an exact result record, store the input and output binary64 words (`math.Float64bits`) with the operation and source version. The archived reference corpus is not needed to use the library. |
| Event and journal bytes | [chronos](../chronos/journal_archive.go) | Pack a closed log into standard gzip. A receiver can recover the original bytes without ORIGIN. Use [proto/spec](../proto/spec/envelope.go) only when you need the ORIGIN event types, not to read an archive of your own data. |
| Temperature comparisons | [world/earth/grid](../world/earth/grid/indexed_bands.go) | Follow the [SOLIII grid example](soliii-sdk.md) with your own area and temperature CSVs. The resulting latitude-band records are ordinary JSON; no globe bundle or simulation is needed. |

These paths are public Go packages in the `github.com/origin-realm/origin`
module, not separately installed modules. The three examples do not import the
world CLI, a model provider, or a scientific data bundle; Go compiles their
imported packages, not the whole source tree. If redistributing source, keep its
[license](../LICENSE) and [attributions](../NOTICE.md), including the
[crmath/CORE-MATH notice](../seshat/nearest/internal/crmath/LICENSE) for
`seshat/nearest`.

## Archive a closed event log

For example, archive a settled maintenance log while keeping it readable to the
next operator, even if they use different software. Use your own UTF-8 JSON
Lines file; it is not required to be an ORIGIN journal. Close its writer first.
Each record must end with a newline. This example allows up to 1 MiB of
original data and 2 MiB of compressed data.

In a new `consumer/` directory next to your `origin/` source directory, create
`go.mod`. The replacement is local; `v0.0.0` is not a version to download.

~~~go
module example.invalid/event-archive

go 1.23

require github.com/origin-realm/origin v0.0.0
replace github.com/origin-realm/origin => ../origin
~~~

If you already received and verified an ORIGIN
[Host source handoff](../cmd/origin-handoff/README.md), its `host/source`
directory also contains `chronos`; point your replacement there instead. No
handoff tool is needed if you already have the source.

Save the following as `main.go` in `consumer/`:

~~~go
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
        log.Fatal("usage: event-archive ABS_INPUT ABS_NEW_GZIP")
    }
    id, err := chronos.ArchiveJournal(context.Background(), os.Args[1], os.Args[2],
        chronos.JournalArchiveLimits{HistoryBytes: 1 << 20, CarrierBytes: 2 << 20})
    if err != nil {
        log.Fatal(err)
    }
    err = json.NewEncoder(os.Stdout).Encode(map[string]any{
        "history_bytes":  id.HistoryBytes,
        "history_sha256": hex.EncodeToString(id.HistorySHA256[:]),
        "carrier_bytes":  id.CarrierBytes,
        "carrier_sha256": hex.EncodeToString(id.CarrierSHA256[:]),
    })
    if err != nil {
        log.Fatal(err)
    }
}
~~~

Put your closed log at `consumer/events.jsonl`. Pick **one** shell below.
Start with a fresh output path for both `events.jsonl.gz` and `sender.json`:
shell redirection can overwrite an existing identity record before the archiver
runs. Keep the pair only if the command exits successfully. If it fails, do not
reuse a partial output or overwrite a previous record when retrying.

On macOS or Linux, from `consumer/`:

~~~sh
GOWORK=off GOTOOLCHAIN=local GOPROXY=off go run -mod=readonly . "$PWD/events.jsonl" "$PWD/events.jsonl.gz" > sender.json
~~~

In a fresh PowerShell 7 session, from the same directory:

~~~powershell
$env:GOWORK = 'off'
$env:GOTOOLCHAIN = 'local'
$env:GOPROXY = 'off'
$here = (Get-Location).Path
go run -mod=readonly . (Join-Path $here events.jsonl) (Join-Path $here events.jsonl.gz) > sender.json
if ($LASTEXITCODE -ne 0) { throw 'Archive failed; do not use the output or the identity record.' }
~~~

Keep `sender.json` independently of the archive, as a trusted record of the
original and compressed byte identities. Do not treat a digest received from an
untrusted source as proof of origin.

## Recover without ORIGIN

In another directory, retain only the gzip and the trusted identity record.
Any standard gzip reader can decompress the data. This optional Python
standard-library reader also checks both identities before writing a new file;
it needs neither ORIGIN nor Go. Save it as `readback.py`.

~~~python
import gzip
import hashlib
import io
import json
from pathlib import Path
import sys

if len(sys.argv) != 4:
    raise SystemExit("usage: readback.py ARCHIVE TRUSTED_RECORD NEW_OUTPUT")
archive, record, output = map(Path, sys.argv[1:])
pins = json.loads(record.read_text(encoding="utf-8"))

def verify(data, name, maximum):
    length = len(data)
    if length > maximum or length != pins[f"{name}_bytes"]:
        raise SystemExit(f"{name}: byte count mismatch or limit exceeded")
    if hashlib.sha256(data).hexdigest() != pins[f"{name}_sha256"]:
        raise SystemExit(f"{name}: SHA-256 mismatch")

with archive.open("rb") as source:
    carrier = source.read((2 << 20) + 1)
verify(carrier, "carrier", 2 << 20)
with gzip.GzipFile(fileobj=io.BytesIO(carrier)) as source:
    history = source.read((1 << 20) + 1)
verify(history, "history", 1 << 20)
with output.open("xb") as target:
    target.write(history)
~~~

~~~sh
python readback.py events.jsonl.gz sender.json restored.jsonl
~~~

`restored.jsonl` contains the original bytes, including whitespace and line
endings. For your own log, read those records with your usual JSON Lines tools.
This example checks correspondence to bytes you pinned; it does not validate
ORIGIN event semantics, replay a world, interpret visibility or write authority,
or authorize continuation. For an ORIGIN-native journal,
[`chronos.InspectJournalWithEvidence`](../chronos/journal_owner.go) offers
read-only structural inspection; world-law replay remains a separate operation.
