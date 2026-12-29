# Choose a tool

Find the right command for handing over work, checking a saved experiment, or building a typed Go host.

If you want to install or run an ORIGIN world for the first time, start with [First run](../start/first-run.md). Use this page when you already know which job you want to do.

| I want to… | Use | Bring or keep |
| --- | --- | --- |
| Answer someone else's question and hand back work for review | [Oh: work on one question](oh.md#answer-a-question-in-a-local-ledger) | The operator's local ledger, task ID, your declared seat and family, your current claim ticket, and a response file. A bundle is not write access. |
| Send one exact text file for a colleague to check | [Oh: send one text file](oh.md#send-and-check-one-text-file) | One shareable UTF-8 file, a trusted Oh executable, and the source tree's Python helper. The receiver needs Oh, not Python. |
| Let two responders answer in turn without seeing the host save | [Bellquay private shift](private-shift.md) | Matching `origin-world` executables and local folders already isolated by the operator. No web service or account is created. |
| See whether a refused crossing changes the next decision | [Genesis Ignite](standalone.md#genesis-ignite-compare-two-tide-policies) | Two isolated offline saves and their replay receipts. |
| Ask a question, choose an assay and compare it with a waiting control | [METRON desk](standalone.md#metron-desk-run-and-resume-an-assay) | Your own question and answers, a fresh world directory and a cut kept outside it. |
| Reproduce the fixed Basalt Cove closure | [Closure probe](standalone.md#closure-probe-check-basalt-cove) | Matching source and its bundled declaration; no writable installation. |
| Authorize one phase of unfinished reservoir work | [Tidewatch operator](world-operators.md#tidewatch-authorize-one-paired-phase) | A fresh or matching reservoir installation, a retained operator cut, and one explicit request per grant. |
| Test camp decisions against weather you supply | [Winter Lab](world-operators.md#winter-lab-study-a-camp-with-your-own-weather) | A weather file, your plans or a JSON-lines controller, and a separate journal for each comparison. |
| Pause a deterministic sensory cell, or check a custom value contract | [Go hosts](hosts.md) | A source-built example, its declared setup and its own saved artifacts. |

### What is installed?

`origin-world` includes the Bellquay private-shift command. Oh is a separate executable; `genesis-ignite`, `metron-desk`, `closure-probe`, `tidewatch-operator`, `winter-lab`, `cell` and `hosted-values` are separate source-build targets. Do not assume they are installed alongside `origin-world`, available on a public server, or capable of opening one another's saves. These guides use the Go module root and Go 1.23 or later, with matching dependencies available, for source builds.

A passing replay answers a question about one saved run with the matching rules. It does not transfer write authority, authenticate a participant, or turn an authored experiment into a measurement of the real world.
