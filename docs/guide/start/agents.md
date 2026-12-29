# Use the guides from an agent

Resolve a user request to a local guide, select the right reader and check the outcome before taking another action.

## Load only what the task needs

In a source checkout, start in `docs/guide/`. In a local copy of the site, start in its `docs/` directory. Both contain the Markdown and its indexes. Use `llms.txt` for a short, grouped table of contents, or read `manifest.json` for the pages in order. In schema version 1, each page has an `id`, relative `path`, `section`, `title` and `summary`. The entry page has ID `index`; page IDs are not commands.

The Python examples read local files. Run them from the directory containing `manifest.json`, not the site root, this page's directory, or the executable's directory. Resolve each `path` relative to that manifest. This first block prints the page for receiving an export; change the requested ID to read another page.

```python
import json
from pathlib import Path

manifest_path = Path.cwd() / "manifest.json"
root = manifest_path.parent
manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
if manifest["schemaVersion"] != 1:
    raise ValueError("Unsupported documentation schema")
pages = {page["id"]: page for page in manifest["pages"]}
selected = pages["histories/handoff"]
print((root / selected["path"]).read_text(encoding="utf-8"))
```

To find the guide for a package or command, look up its module-relative `directory` in the catalog's `packages` list, then follow `docs.id` into the manifest. Relative links inside a page start at that page's directory. Source paths written as code start at the module root unless stated otherwise.

This Python 3.9+ block uses `root`, `pages` and `json` from above. Change the first line to `expected_kind, target = "command", "cmd/origin-world"` for the command. For a package, you can also supply its Go import path; the lookup removes the module prefix. The command target is a source directory, not an import path or an executable name.

```python
expected_kind, target = "package", "world/earth/grid"
catalog = json.loads((root / "catalog.json").read_text(encoding="utf-8"))
if catalog["schemaVersion"] != 1:
    raise ValueError("Unsupported source catalog")
module = catalog["source"]["module"]
directory = target.removeprefix(module + "/") if expected_kind == "package" else target
row = next((entry for entry in catalog["packages"] if entry["directory"] == directory), None)
if row is None:
    raise ValueError("No entry for this source directory")
if row["kind"] != expected_kind or row["visibility"] != "external":
    raise ValueError("Entry is not public or has a different kind")
guide = row["docs"]
if not guide:
    raise ValueError("No guide for this entry")
anchor = guide.get("anchor")
print(guide["id"] + (f"#{anchor}" if anchor else ""))
print(root / pages[guide["id"]]["path"])
```

The package resolves to `worlds/temperature-history#use-soliii-as-a-library`. The command resolves to `runtime/cli` with no anchor. A guide can cover several entries; a link on an internal entry does not make that entry public.

The catalog describes source. It does not tell you what is installed, which flags an executable accepts, or what you are authorized to run. A directory named `cmd` can contain a helper for another program. Check `constrainedFiles`, `goDiscoveryIgnored` and the matching source before suggesting a build. The catalog's `sourceDigest` covers the module definition and inventoried Go files, **not** every asset in a release. It is not a publisher signature. Do not infer a download URL from a module identifier.

## Decide which operation is authorized

| Request | First action | Do not substitute |
| --- | --- | --- |
| “Can you verify this run?” | Identify the writer, history name, expected head, digest and rule revision. Match the check to the artifact below. | A new run, a screenshot or just one branch of a multi-history export. |
| “What did it see then?” | Read the existing history with the appropriate reader. For an installed Catchment history use `show --at`. | Advancing the world or overwriting its state. |
| “What if it chose differently?” | [Fork a comparison](../histories/branch-and-compare.md) at the last unchanged step. | Editing the journal to change the result. |
| “Can I use this in my program?” | [Choose an interface](../runtime/interfaces.md) by what must persist and who owns effects. | Starting a server for an in-memory calculation. |
| “Can I bring my own rules?” | [Choose a way to write or change rules](../rules/choose.md). | A browser preview in place of a native verification receipt. |

Match the files to the writer before choosing a check. If a handoff is incomplete or mixes files from different exports, stop. A filename alone is not enough.

| What you have | How to check it |
| --- | --- |
| A Catchment export | [Verify the whole export](../histories/handoff.md#verify-the-whole-export-with-a-bundle-receipt), not just one history. |
| The single-branch `task-v1` carry example with `task.star` and `task-2.star` | [Verify the bundle on another machine](../rules/edit-a-task.md#verify-the-bundle-on-another-machine). Use `verify` on both `main` and the branch, keeping the original world ID for both. |
| A `fork-rules` pair with `rule-futures.json` | [Verify both futures after transfer](../rules/edit-a-task.md#verify-both-futures-after-transfer). Use `verify-rules` against the delivered cut and both heads; after advancing a separate copy, use ordinary `verify` on the new head. |
| A Go author directory and its history | [Replay the author history](../rules/build-a-go-world.md#run-both-rules-and-replay-their-histories) on a copy with code you trust. Use `show --trusted-author` without `--root`; this is not a bundle check. |

Use a fresh copy of a received handoff. If replay fails or the result differs from the independent receipt or expected heads and digests, keep the original and diagnostics; do not advance. Continue a matched handoff only if authorized, on a separate copy.

An installed world, a standalone host, an older ledger and a task file are different inputs. If the writer is unknown, [identify the format](../histories/migrate-and-replay.md) first. Reading a journal can execute rule code. A request to check a history does not grant permission to compile unknown code, contact a provider or continue a live run.

## Interpret a command as a stream

For the [first run](first-run.md), pass `--json` to `origin-world` and read one complete JSON object at a time. Preserve the process exit status separately. Do not stop at the first successful row.

1. **Classify the operation.** A `step` is progress. When advancing to a target, check for a terminal `end` with the expected step and reason. If the stream is truncated, reports an `error`, or exits nonzero, stop writing and do not retry blindly. A previous success does not verify this attempt.
2. **Check the record.** For an installed history, check what committed with a separate `show` on the same root, world and history, without step or range selectors. Require a successful exit and a `view` with `ok: true` and `verified: true`; compare the whole-history `head` and `digest` with any independent expectations. A verified head of 2 does not meet a target of 3. If replay fails or the head or digest does not match, keep the history and diagnostics; do not retry or advance. To inspect an earlier step, make a separate read and check its `step` against the request.
3. **Interpret the action.** A verified view can contain `state.outcome: "denied"`. That is a decision by the world, not a failed read or permission to retry. By contrast, `ok: false` and `code: "invalid"` describe a rejected command. Branch on structured fields, not diagnostic wording.

For HTTP, [read the entire response](../runtime/loopback-http.md) even after a successful status. For a native host, use that host's own completion and verification contract. The three cases above are not a universal JSON schema.

## Report the smallest useful evidence

Name the implementation, operation, world and history. Report the requested and observed step, the verified head, the digest and the action outcome when relevant. For a comparison, state what changed and what was held constant. Record a mismatch explicitly rather than replacing the expected value with the observed one.

If a sender provides no independent reference, report that the record **replays locally**, not that it matches the sender's intended result. Keep private paths, raw journals and local access tokens out of a shared summary.

[Back to the documentation](../README.md)
