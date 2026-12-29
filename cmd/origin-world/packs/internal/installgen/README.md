# Check and regenerate the compiled world catalogue

This tool is for maintainers adding a trusted Go pack to ORIGIN's **compiled** catalogue. To author and run a world in its own local session, use `origin-world new` and `origin-world open` instead. Opened author worlds do not appear in the binary's installed catalogue.

From the ORIGIN source root, check that the committed registry matches the source directories and their opt-ins:

~~~text
go -C cmd/origin-world run -mod=readonly -buildvcs=false ./packs/internal/installgen/cmd/install -root ./packs
~~~

The tool uses only the Go standard library. It lists physical directories and compares the generated text, tolerating CRLF and the exact legacy `install.py` header. New candidates have an `installgen` header. This check does not build or execute the packs. Run it explicitly; a distributed source snapshot need not include the maintainer tests.

Add a world under `cmd/origin-world/packs/<id>/` as a Go package in the same module, not a nested module. The directory must begin with a lowercase ASCII letter or digit; the rest may also contain `-` and `_`. Each immediate non-reserved directory with a visible non-test Go file participates. `internal`, `testdata`, and `vendor` are excluded.

| Heading of a source file | Compiled adapter | Factory in the pack |
| --- | --- | --- |
| `resident_intent.go` begins with `//origin:resident-intent` | `entry.ResidentIntentWorld` | `ResidentIntentProgram` |
| `replay.go` begins with `//origin:resident-replay-question` | `entry.ResidentReplayQuestionWorld` | `ResidentReplayQuestionProgram` |
| `local_decision.go` begins with `//origin:resident` | `entry.ResidentWorld` | `LocalDecisionProgram` |
| `writer.go` begins with `//origin:writer` | `entry.ScopedWorld` | `WriterProgram` |
| No matching marker | `entry.OrdinaryWorld` | `New` |

The first applicable row wins. Each marker must be the exact first line. The [adapter signatures](../../../entry/entry.go) define the factory types; in the ordinary case `New` is a `func() pack.World`.

Render a candidate to a fresh absolute path in an existing scratch directory **outside** the checkout. The tool refuses existing files and in-checkout outputs; it never replaces the active registry or changes the source directory.

~~~text
go -C cmd/origin-world run -mod=readonly -buildvcs=false ./packs/internal/installgen/cmd/install -root ./packs -out /absolute/scratch/installed-candidate.go
~~~

Review the diff first. Then verify the candidate against the current source and type-check it in place of the active registry, without adopting it:

~~~text
go -C cmd/origin-world run -mod=readonly -buildvcs=false ./packs/internal/installgen/cmd/install -root ./packs -verify /absolute/scratch/installed-candidate.go
~~~

Use no mode flag to check the active registry, `-out` to write a new candidate, or `-verify` to build an existing candidate; `-out` and `-verify` are mutually exclusive. Verification requires an ordinary file outside the checkout. It compares the candidate with the current render, builds `./packs` using a temporary copy of the checked bytes, and rechecks the candidate, active registry, pack directories and registration markers. It does not run pack code or write to the checkout. The live registry may be stale while a candidate is being verified.

The verification build uses the current local Go toolchain, with cgo, Go workspace configuration, inherited build flags, module downloads and toolchain downloads disabled. It needs its dependencies already in the local module cache. Set `GOMODCACHE` or `GOCACHE` in the process environment if you need different caches; use ordinary local cache directories outside the checkout, and keep the system temporary directory outside it too. To make the outer `go run` command offline too, set `GONOPROXY=none`, `GOPROXY=off`, `GOSUMDB=off` and `GOTOOLCHAIN=local` before starting it, or start a previously built installer.

Use the tool with a trusted checkout, toolchain and caches. This is not a sandbox for untrusted inputs. The before/after comparisons are not atomic and do not detect arbitrary concurrent Go source edits. A successful build checks types, not world ID uniqueness, replay or behavior. After manually adopting a reviewed candidate in a checkout you control, run the registry check again.
