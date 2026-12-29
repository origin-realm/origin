# ORIGIN RunAuthority bridge/v1

The local [JSON Schema](wire.schema.json) describes eight RunAuthority
requests and seven result shapes. The [Go codec](request.go) reads and
writes those shapes. The host application supplies a [RunAuthority](types.go);
the bridge does not run one, execute effects or expose an HTTP route.

## Wire versions

| Go operation | Request version | Response version |
| --- | --- | --- |
| OpenRun | `origin.run.create/1` | `origin.run.state-report/1` |
| AcquireWriter | `origin.run.acquire-writer/1` | `origin.run.writer/1` |
| State | `origin.run.state/1` | `origin.run.state-report/1` |
| Admit | `origin.run.admit/1` | `origin.run.admission-receipt/1` |
| Freeze | `origin.run.freeze/1` | `origin.run.frozen/1` |
| Drive | `origin.run.drive/1` | `origin.run.drive-report/1` |
| Settle | `origin.run.settle/1` | `origin.run.cut/1` |
| Recover | `origin.run.recover/1` | `origin.run.recovery-report/1` |

A create request supplies a `world_id` but has no run ID yet. A top-level
run reference uses `world_id` and `run_id`; the `last_safe` and `open`
children of a recovery result each have their own `run` object. A State
result includes the persisted `writer_epoch` for the next authorized
acquisition; its initial value is `0`. Required fields must be present
even when their value is `null`. Encode lists as JSON arrays.

## Send and receive messages

In Go, import `github.com/origin-realm/origin/bridge/v1`. Use
`MarshalRequest` or `MarshalResponse` with a concrete value to produce
canonical UTF-8 bytes. Apply `UnmarshalRequest` or `UnmarshalResponse`
directly to the received bytes; they check the version and wire shape
and return concrete Go types. A State request, for instance, is a
`StateRequest` and carries both IDs for the run you want to inspect.
For direct Go calls, use `NormalizeAdmission` before executing or
persisting admission arguments; the wire decoder already normalizes them.

### Python: prepare an Admit request

[`admission.py`](admission.py) is a standalone Python 3 standard-library codec
for `origin.run.admit/1` only. If you already have a request file, pass its
original bytes, before any other JSON parser rounds numbers. In a shell with
byte-preserving redirection (older PowerShell versions can re-encode output;
use the Python file API below in that case):

```sh
python3 bridge/v1/admission.py < admit.json > admit.canonical.json
```

The CLI reads one request to EOF and writes only the canonical UTF-8 bytes,
without a final newline. If the request is invalid, it writes nothing to
stdout, prints a diagnostic without input values to stderr, and exits with
status 2.

To use the codec in an adapter, place `admission.py` beside your script or
on its Python import path. To read and canonicalize an existing file:

```python
from pathlib import Path
from admission import canonicalize_request

wire_bytes = canonicalize_request(Path("admit.json").read_bytes())
```

Use `decode_request(raw_bytes)` instead if you need to inspect the validated
fields as a dict. If your application already has the fields, build the request
directly:

```python
from admission import build_request, encode_request

request = build_request(
    world_id=world_id,
    run_id=run_id,
    target_moment=target_moment,
    idempotency_key=idempotency_key,
    verb_id=verb_id,
    args=args,
)
wire_bytes = encode_request(request)
```

Supply your run's world and run IDs, target moment, idempotency key, verb ID,
and argument dict. `target_moment` must be a normalized decimal string (including
`"0"` when targeting moment zero), not a JSON number. Identifiers are nonempty
strings. The request and `args` use built-in dicts; argument names are strings.
Argument values are strings, booleans, or Python integers in the safe range
below, never floats. Text is preserved without Unicode normalization; lone
surrogates are refused. The Python functions raise `AdmissionError` on
invalid input.

Give the canonical bytes directly to the Go adapter's `UnmarshalRequest`,
or save them with `Path.write_bytes`; do not reserialize them. Preparing these
bytes does not contact or authorize anything. The authenticated adapter still
carries credentials separately, and the authority decides whether the request
and its verb arguments are allowed.

### Implement the wire checks directly

For other languages or request versions:

1. Start with the schema branch for your operation and fill it with real
   application values. Carry authentication and writer capability in
   the authenticated adapter context, not as JSON properties. Treat a
   writer response and any cut handle as credentials.
2. Validate original bytes as strict UTF-8 JSON. Reject duplicate property
   names, lone surrogates, nonfinite numbers, more than 256 nested
   containers and trailing non-whitespace data. Use a parser that keeps
   the original numeric tokens instead of rounding them.
3. Check numeric tokens before any lossy conversion. The generic
   profile uses binary64 and rejects integer-valued results outside the
   safe integer range. Admission arguments instead require exact decimal
   checks: each numeric token must be mathematically integral and within
   -9007199254740991 to 9007199254740991. Thus `1`, `1.0` and `1e0`
   become `1`, signed zero becomes `0`, and `1.0000000000000001` is
   refused. Counters are normalized decimal **strings** from `0` to
   `18446744073709551615`; positions and frozen writer epochs are
   positive. The authority checks each verb's allowed keys and enum values.
4. Apply the local Draft 2020-12 [schema](wire.schema.json) to the checked
   values and require the version expected for the operation. For canonical
   bytes, use [RFC 8785](https://www.rfc-editor.org/rfc/rfc8785.html)
   string, number and UTF-16 property-order rules.
   Keep the canonical integer literals for admission. Do not hash
   default JSON serialization or normalize Unicode.
5. Match the result to the authenticated operation. Compare the created
   world, both IDs of every returned run, the admission's target moment,
   and the frozen moment or ID wherever the operation supplies it.
   In a Drive report compare `frozen_id`. In Recover check both
   `last_safe.run` and `open.run` when present. The Go codec refuses
   inconsistent children, but two children in the same foreign world
   can agree; shape validation cannot bind them to your call. A response
   without a run reference still must be correlated. Treat an
   unrecognized state as held.

## Commitments and outcomes

A digest is `sha256:` followed by 64 lowercase hex digits. For the
following JSON commitments, prefix the canonical payload bytes with the
listed domain, ending in one LF (`\n`), and hash the concatenation:

| Domain | Payload |
| --- | --- |
| `origin.run.inputs/1` | Array of `intent_id` and `request_digest` entries. Sort intent IDs by UTF-16 code units; reject repeated IDs, even if their digests agree. |
| `origin.run.drivers/1` | Array of `driver_id` and `submission_digest` entries. Keep execution order and reject repeated IDs. |
| `origin.run.open/1` | Object containing `v` (the domain version), `world_id`, `run_id`, `moment`, `writer_epoch`, `previous_root`, `frozen_inputs_digest`, `driver_plan_digest`, `policy_digest` and `execution_generation`. Use the actual durable frozen plan. The resulting `Frozen.ID` is not in the hashed object. |

[AdmissionDigest](commitment.go) is different: it hashes canonical JSON
without a domain prefix. Its decision record contains `v` (`origin.run.admit/1`),
`world_id`, `run`, `principal`, `key`, `verb_id`, `target_moment` and
`args`. Here `run` and `key` are the values from wire `run_id` and
`idempotency_key`, and `args` is the normalized argument object. The
principal comes from the authenticated authority context, not the sender's
wire request.

- An evidence anchor uses the SHA-256 of the native journal prefix
  through the record's LF, the positive native position and the SHA-256
  of the verified canonical payload. Match all three within an
  independently bound run. An event ID may locate an anchor but cannot
  stand in for any part of it.
- [EffectID](digest.go) hashes `origin.effect/1\n` followed in order by
  scope, run, attempt and frozen request digest. Each field is framed
  with its UTF-8 byte length as an unsigned 32-bit big-endian integer.
  Only an observed effect carries a receiver receipt digest.
- A publishable cut handle requires a verified anchor and a final,
  complete cut. When the outcome is unprovable, report `unknown` and
  consult State or Recover before attempting another action.

## Refusal codes

`CodeOf` maps a Go error to a stable refusal code and preserves a recognized
outer `Refusal`, including `authority-failure`. `errors.Is` sees the explicit
refusal class. Local diagnostics may inspect `Cause` separately. Adapter
responses omit the cause. The seven response shapes describe typed results.
When a call returns a result and an error, retain the bound partial evidence
and the failure together. A future error transport needs its own versioned
shape. The bridge does not define HTTP status mappings.

| Code | Class and handling |
| --- | --- |
| `invalid-wire`, `unknown-version` | Reject malformed or unsupported input. |
| `idempotency-key-conflict` | Same world, run, principal and key with a different request. |
| `stale-expected-root` | Read current state before another explicit operation. |
| `writer-epoch-conflict` | Writer acquisition received a stale expected epoch. |
| `conflict` | Other authority conflicts. |
| `forbidden-seat-scope` | The current seat lacks the operation's scope. |
| `stale-writer`, `forbidden` | Refuse mutation under stale custody or insufficient permission. |
| `held-unknown` | Preserve the available evidence and query state. Automatic resend is unsafe. |
| `authority-failure` | An uncategorized error. Consult state before inferring an outcome. |

`refused-unrecorded` is an ordinary admission response for a closed target.
`granted` and `denied` are native verdicts with matching anchors. A receipt
whose outcome is unresolved carries null evidence.
