function startPreviewWorker(wasmBase64) {
  self.onmessage = async (event) => {
    // Each worker accepts one request and owns one Go runtime.
    self.onmessage = null;
    let replied = false;

    function reply(response) {
      if (replied) return;
      replied = true;
      self.postMessage(response);
    }

    function fail(error) {
      const message = error instanceof Error ? error.message : String(error);
      reply(JSON.stringify({error: message}));
    }

    try {
      const encoded = atob(wasmBase64);
      const bytes = new Uint8Array(encoded.length);
      for (let index = 0; index < encoded.length; index++) {
        bytes[index] = encoded.charCodeAt(index);
      }

      const go = new Go();
      const {instance} = await WebAssembly.instantiate(bytes, go.importObject);
      // main registers the bridge before it first yields; run remains pending.
      go.run(instance).catch(fail);
      if (typeof globalThis.originPreviewRun !== "function") {
        throw new Error("The Go preview bridge did not register.");
      }
      const response = globalThis.originPreviewRun(event.data);
      if (typeof response !== "string") {
        throw new Error("The Go preview bridge did not return JSON text.");
      }
      reply(response);
    } catch (error) {
      fail(error);
    }
  };
}