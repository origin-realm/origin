const maxSourceBytes = 16 * 1024;
const timeoutMs = 10_000;

function checkSource(source, side) {
  if (typeof source !== "string") {
    throw new Error(side + " source must be a string.");
  }
  if (source.length > maxSourceBytes) {
    throw new Error(side + " source exceeds 16 KiB in UTF-8.");
  }
  if (source.startsWith("\uFEFF")) {
    throw new Error(side + " source starts with a UTF-8 BOM.");
  }
  // With the Unicode flag, a valid surrogate pair is one non-surrogate code point.
  if (/[\uD800-\uDFFF]/u.test(source)) {
    throw new Error(side + " source contains an unpaired surrogate.");
  }
  if (new TextEncoder().encode(source).byteLength > maxSourceBytes) {
    throw new Error(side + " source exceeds 16 KiB in UTF-8.");
  }
}

function serializeInput(input) {
  if (!input || typeof input !== "object" || Array.isArray(input)) {
    throw new Error("Preview input must be an object.");
  }
  const {left, right, cut, steps} = input;
  if (!Number.isInteger(cut) || cut < 0 || cut > 32) {
    throw new Error("cut must be an integer from 0 to 32.");
  }
  if (!Number.isInteger(steps) || steps < 1 || steps > 32) {
    throw new Error("steps must be an integer from 1 to 32.");
  }
  checkSource(left, "Left");
  if (right !== undefined) checkSource(right, "Right");
  return JSON.stringify({left, right, cut, steps});
}

function start(input) {
  let cancel;
  const result = new Promise((resolve, reject) => {
    let worker;
    let workerURL;
    let timeout;
    let settled = false;

    function finish(complete, value) {
      if (settled) return;
      settled = true;
      clearTimeout(timeout);
      if (worker) worker.terminate();
      if (workerURL) URL.revokeObjectURL(workerURL);
      complete(value);
    }

    function fail(message) {
      finish(reject, new Error(message));
    }

    cancel = () => fail("Preview canceled.");
    try {
      const request = serializeInput(input);
      workerURL = URL.createObjectURL(new Blob([workerSource], {type: "text/javascript"}));
      worker = new Worker(workerURL);
      worker.onmessage = (event) => {
        try {
          if (typeof event.data !== "string") {
            throw new Error("The preview worker did not return JSON text.");
          }
          const output = JSON.parse(event.data);
          if (output && typeof output.error === "string") {
            fail(output.error);
            return;
          }
          if (!output || !Array.isArray(output.prefix) || !output.left) {
            throw new Error("The preview worker returned an invalid result.");
          }
          finish(resolve, output);
        } catch (error) {
          fail(error.message);
        }
      };
      worker.onerror = (event) => {
        event.preventDefault();
        fail(event.message || "The local preview worker could not start.");
      };
      worker.onmessageerror = () => fail("The local preview worker returned an unreadable message.");
      timeout = setTimeout(() => fail("Preview timed out after 10 seconds."), timeoutMs);
      worker.postMessage(request);
    } catch (error) {
      fail(error.message);
    }
  });
  return {result, cancel};
}

window.OriginPreview = Object.freeze({start});