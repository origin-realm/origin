# Changelog

## [v0.8.0](https://github.com/origin-realm/origin/releases/tag/v0.8.0)

The [license](LICENSE) and [notices](NOTICE.md) describe the terms for this version. Start with the [three-step replay](README.md#first-five-minutes-make-a-history-and-check-it), then [compare two decisions at step seven](README.md#what-explains-the-decision-at-step-seven).

### Check a decision and hand it to another person

- Use [`origin-world`](README.md) to run an installed world, inspect a past step, or try a different decision on a branch. Read newline-delimited JSON with `--json` or use the local loopback HTTP API.
- [Compare two Catchment histories](docs/replay/README.md) to see how a borrowed lesson changes the resident's decision at step 7. Catchment runs locally without an account or model weights.
- Carry a history with the parent records it needs. For a supported installed-world export, use `open --bundle` with `--receipt-for` to identify the intended heads and scopes. A recipient with a matching trusted build can check the separately supplied receipt with `--expect-receipt` before continuing a copy. The export is not redacted, and a receipt does not identify the sender.

### Compare two versions of a rule

- Give [`fork-rules`](docs/extend/task-v1.md) two local Starlark rules to compare their public views from a common cut. Keep the whole pair, including both rule files. Review the rules before using `verify-rules` on another machine.
- For a quick look without writing histories, [build the optional browser preview](cmd/origin-world/previewkit/README.md) and load the generated script in your own HTML page. The local Worker runs the rule interpreter through WebAssembly. A preview is not a replayable history or a verification receipt.

### Use a tool or library on its own

- Build a command or a standalone host from the root Go module, or [import individual libraries](docs/use-go-libraries.md) into your own project. The source distribution does not include the complete development test suite.
- [Compare temperature fields](cmd/temperature-history/README.md) using your own aligned inputs. You can also use the Go transport routines to move dry air and water vapor with supplied face fluxes. These calculations are not a weather forecast.
- [Explore the Fieldbook](docs/fieldbook/index.md) for 12 results, the evidence behind them and what each one leaves open.
- [Save a transport checkpoint](world/earth/weather/dyn/TRANSPORT-SESSION.md#portable-checkpoints) with `TransportSession.Checkpoint` and restore it with `ResumeTransportCheckpoint` without replaying earlier steps. A checkpoint preserves state, not proof of the run.
- [Intersect closed intervals and one-sided bounds](docs/reference/quantity-intersection.md) with `spec.IntersectQuantities`. Distinguish an empty intersection from invalid input or a unit mismatch.
- Use [Oh](cmd/oh/README.md) to review a submission. A generated review command checks that the original submission is still pending. With full read access to the original ledger, supply the task ID and exact passing ticket to `resident handoff` using `--id` and `--basis-history` to trace where the answer was used.
- Identify supported older records with [`origin-replay compat`](cmd/origin-replay/COMPATIBILITY.md). Identifying a legacy Ignite v1 record does not convert it or replay it as `offline-v1`.

### More tools for your own data and records

- [Compare two recorded native state paths](docs/reference/timeline-comparison.md) to find where they differ and where they rejoin.
- [Compare two learners on the same recorded stream](docs/research/memory-streams.md). Both predict risk before receiving feedback.
- [Inspect compiled offers](installation/README.md) before writing a plan. After an interrupted run, keep observed changes separate from the original cuts.
- [Check how much weighting can change a result](cmd/temperature-history/WEIGHT-SENSITIVITY.md) or [prepare an Admit request](bridge/v1/README.md) from your own inputs. Both tools use the Python standard library and run separately from the Go CLI.
- [Inspect saved climate runs](world/earth/weather/dyn/COMPARE-HS94.md#long-climate-runs) or [read terrain diagnostics](world/earth/weather/dyn/TERRAIN-DIAGNOSTICS.md). A difference between retained observations does not locate the first physical divergence.

### What you need locally

Persistent world histories require Windows or non-Android Linux. The macOS build does not provide that journal backend. The local browser tools do not require a hosted service. No general-purpose desktop application is included.

[Documentation](docs/README.md) · [Third-party notices](NOTICE.md)
