package main

import "syscall/js"

func main() {
	js.Global().Set("originPreviewRun", js.FuncOf(runPreviewJS))
	select {}
}

func runPreviewJS(_ js.Value, args []js.Value) any {
	if len(args) != 1 || args[0].Type() != js.TypeString {
		return `{"error":"expected one request JSON string"}`
	}
	// Check length before copying an arbitrarily large JS string into Go.
	if js.Global().Get("Object").Invoke(args[0]).Get("length").Int() > maxRequestBytes {
		return `{"error":"request exceeds 200 KiB"}`
	}
	return runPreviewJSON(args[0].String())
}
