# Runtime interfaces

Choose the interface that matches what you want to read, change, or hand to another operator.

| You want to | Start here | What the interface does not give you |
| --- | --- | --- |
| Inspect, advance, stop, fork, or compare an installed world history | [World CLI](cli.md) | A raw simulation result is not a receipt; parse the command's rows and verify the saved history. |
| Use the shared world commands from a second process on this machine | [Loopback HTTP](loopback-http.md) | The local token does not authenticate a user, and the server is not a remote service. |
| Compare two trusted rule futures or check an installed history handoff | [Local CLI workflows](cli.md#compare-and-verify-two-local-rule-futures) | Rule-pair replay and a native bundle receipt are separate checks; neither authenticates the sender. |
| Adapt an existing run authority or bind values into a Go host | [Bridge and ABI boundaries](bridge-and-abi.md) | Bridge messages do not create a running authority; the value ABI does not load native plugins. |
| Embed a local authority or bind an outbound attempt to receiver evidence | [Native authority and effects](bridge-and-abi.md#host-a-native-run-authority) | The Go packages do not supply a remote service, receiver authentication, or a transaction for your outside side effect. |
| Run compiled resident offers or keep an independently verifiable provider-call position | [Installation and call budgeting](installation-and-callbudget.md) | A plan or world cut does not count provider calls. Choose the guarded path before the first call if you need it. |
| Combine separate authored modules or pass only the Go libraries to a recipient | [Composition and source handoff](composition-and-handoff.md) | A module, ZIP, or source pin is not an installation, history, or authorization. |

Nowhere does a caller get simulation state writes just by changing JSON. An installed world's own rules, a trusted author's rule, and a resident provider's offered choices are different things. Use only the interface that owns the change you need.

For the CLI and HTTP examples, use the local binary and workspace from [First run](../start/first-run.md). Source paths elsewhere in these pages are relative to the ORIGIN Go module root, not the writable history library.
