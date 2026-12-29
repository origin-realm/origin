# Local rule preview bundle

The bundle runs ORIGIN's Go/Starlark task-rule interpreter in a classic dedicated Worker. Load it as an ordinary script from a local HTML file; the Worker, Go runtime, and WebAssembly bytes are inside the one script. It does not fetch files, load packages at runtime, send rule text off the page, or store it. The page supplies the rule text; the bridge never interprets that text as JavaScript.

## Use from an HTML file

Put the generated script at `rule-glass/origin-preview.js` beside your HTML and include it before the code that calls it:

```html
<script src="./rule-glass/origin-preview.js"></script>
```

```js
const run = window.OriginPreview.start({
  left: originalRuleText,
  right: changedRuleText, // Omit for one branch.
  cut: 4,
  steps: 8,
});

try {
  const preview = await run.result;
  outputElement.textContent = preview.left.frames.at(-1).view;
} catch (error) {
  outputElement.textContent = error.message;
}
// A cancel control can call run.cancel() while this run is pending.
```

Each source is a string containing at most 16 KiB when encoded as UTF-8. The bridge rejects an initial BOM and unpaired UTF-16 surrogates, and does not trim, normalize, or change line endings. To decode an uploaded UTF-8 file without hiding a BOM or replacing invalid bytes, use `new TextDecoder("utf-8", {fatal: true, ignoreBOM: true})` on its bytes.

`cut` is an integer from 0 to 32; `steps` is an integer from 1 to 32. `prefix` contains steps 0 through the cut. The left branch continues with its current rule; the right branch applies the replacement rule at the same cut. Branches include their accepted frame at the cut, then take up to the requested number of default `tick` steps. A branch may report `limit`, `ended`, or `rejected`; a rejected branch can include earlier accepted frames and an error. A request that cannot reach its shared cut, a startup or validation failure, a cancel, or a timeout rejects `result` with an `Error`. Each run has a ten-second page timer covering startup and execution. The Worker is terminated and its Blob URL revoked after it completes, fails, times out, or is canceled.

Each frame is `{step, view}`, with `view` containing exact JSON text. For display, use it as text rather than HTML. Parsing and re-serializing it as a JavaScript value can alter large integers. `firstDifference` is the first shared step with different view values, or `null` when none differ on their shared steps or there is only one branch. Also check branch statuses and lengths; no shared difference does not imply that both branches ended the same way. The preview does not write a world pack or produce a verification receipt.

The preview accepts identical rule bytes on both sides; native `--trusted-fork` requires different rule bytes.

Open the HTML directly in a browser that supports WebAssembly and Blob-backed dedicated Workers from local files. The script is not an ES module and no local server is required. If the page sets a Content Security Policy, it must allow the relative classic script, `blob:` Workers (see `worker-src`), and WebAssembly compilation inside the inherited Worker policy. Where supported, `'wasm-unsafe-eval'` is the narrower WebAssembly permission; this script does not need JavaScript `'unsafe-eval'`. Browser or managed-device settings can still block local scripts or Workers.

## Rebuild offline

Use Python 3.10 or later, a Go toolchain compatible with the source tree's `go.mod`, and the locked dependencies already present in a local Go module cache. Start with a complete ORIGIN source tree with the `wasm` and `previewkit` overlay already applied. Run from its root:

```text
python -B cmd/origin-world/previewkit/build.py --out path/to/bundle/rule-glass
```

To build from a prepared scratch tree, pass `--source-tree` with its root. It needs the original `go.mod`, `go.sum`, and `LICENSE`, plus `cmd/origin-world/internal/engine` and `cmd/origin-world/wasm`. `--output` can name the exact destination file instead of `--out`. Explicit `GOMODCACHE`, `GOCACHE`, and `GOTMPDIR` environment variables are respected.

Go module downloads and toolchain switching are disabled by default. If your dependency material is a local Go file-proxy directory rather than an expanded module cache, use `--module-proxy` with its absolute local path; the generator permits that one `file:///…` proxy, without network fallback. It uses the same Go installation for the `js/wasm` build and `wasm_exec.js`, and writes licenses for ORIGIN, Go, and Starlark into the generated script. Its header records the toolchain and Starlark versions and SHA-256 identifiers of the source inputs, runtime, and Wasm bytes. Keep the header when redistributing the file.

Node is not needed to build or use the bundle.
