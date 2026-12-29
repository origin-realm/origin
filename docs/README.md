# ORIGIN documentation

[Task guides and offline reference](guide/README.md) · [Source quickstart](../README.md) · [Backend handbook](BACKEND.md)

**Can a resident make a different choice after borrowing someone else's experience?** In Catchment, the resident can collect water or rest. Give one branch a verified lesson, check what both residents saw before choosing, then hand off the branch so someone else can continue without your original history directory.

ORIGIN runs locally. A **world** defines what a **resident** can see and try, and how the world resolves each action. A **history** records what happened so another process can check it. Build Catchment from the [Go module at the root of a complete local source tree](../go.mod) with Go 1.26.7 on Windows or Linux. The automated comparison also needs Python 3. You don't need a model, key or account.

## What do you have, and what do you want to find out?

| Your question | Where to start |
| --- | --- |
| Can I use one Go package without installing ORIGIN or running a world? | [Import just the package you need](use-go-libraries.md) from a local source copy: `seshat/nearest` for binary64 math, `chronos` for a closed log, or `world/earth/grid` for temperature comparisons. |
| I have the source. Can I build the CLI and check a three-step history? | [Build and run Catchment](../README.md) |
| I have a check receipt or a history someone carried to me. Can I verify it and continue without the sender's files? | [Inspect the run and the handoff](start/README.md) and [resume a copy](BACKEND.md#how-do-i-verify-and-resume-a-received-copy) |
| I have a step number and a claim. How do I recheck a ledger, retry a run, or change just one input and see what follows? | [Replay a committed history or fork a comparison](replay/README.md) |
| Can a resident learn from its own refused crossing, then resume and replay the run? Which later changes can it detect? | [Run the offline tide experiment](../cmd/genesis-ignite/README.md#optional-memory-version-3) and [read what the memory policy can detect](research/README.md#adaptive-memory-which-changes-can-the-policy-detect). New memory runs default to v2; v3 requires `-memory-version 3`. This is not general-purpose model training or replay for historical Ignite ledgers. |
| I have an older ledger, not an installed-world history. Which reader can inspect it, and what can that prove? | [Check the older-format compatibility limits](../cmd/origin-replay/COMPATIBILITY.md) |
| I have an Oh work package and can't see the note someone left on my question. Where is the original page? | [Find the page in the received ledger](workflows/README.md#oh) |
| I have an authored Cistern declaration. What changes if I supply the matching host roster, omit the roster flag, or name a missing roster file? | [Reproduce the three structural admission checks](cistern/README.md). They neither run the world nor verify a journal. |
| Two people need to answer in turn without receiving the host save. How do I keep the questions separate? | [Start a private Bellquay shift](private-shift.md) with two isolated local handoffs. The operator must provide access controls before starting. |
| I have a tool or model that could propose an action. Where does it take over from the script, and who commits the result? | [Follow one decision through Cistern](workflows/README.md) |
| I want to change the rain schedule without changing the engine. Can I work in my own copy? | [Generate a standalone host and compare two schedules](extend/README.md#run-the-original-schedule). The generator creates a separate Go module. Keep the ORIGIN source tree in place for its local dependency. |
| Can I change a rule without writing Go? | [Write and compare a local rule](guide/rules/edit-a-task.md) in Starlark with a trusted `origin-world` executable. Compare two inflow rules and keep both files for replay. Building the executable from source requires Go. |
| Can I write a small Go world, run it, and verify the history without a server? | [Compile and check a trusted local rule](extend/README.md#run-and-verify-without-a-server). Each `--trusted-author` invocation compiles local Go; it is not a sandbox. A [live HTTP session](extend/README.md#optional-watch-a-rule-change-live) is optional. |
| I have two model exports and a reference for the same month. Can a different weighting reverse their ranking? | [Compare four CSV files](../cmd/temperature-history/README.md#run-on-your-own-csvs) or [check a saved result without raw inputs](../cmd/temperature-history/real-case/README.md#check-the-saved-comparison-offline). |
| I have two temperature exports for the same grid, but their CSV rows are in a different order. Can I compare them without an Earth data pack? | [Join by cell and compare latitude bands with the SOLIII SDK](soliii-sdk.md) using your own temperature and cell-area CSVs. |
| I have a local program. Should it invoke the CLI, call loopback HTTP, import a Go package, or use a bridge or lower-level ABI? | [Choose an interface and trace a request](reference/README.md) |
| How do I exchange a RunAuthority message with a program in another language? | [Use the Bridge V1 wire contract](../bridge/v1/README.md), not the [local HTTP interface](reference/README.md#http-call-the-local-service). The codecs represent requests and responses; they do not run an authority or execute effects. |
| I have the full local source. How do I put residents from two authors into one trusted Go host? | [Compose two author modules and one operator](../tools/resident-composition/README.md) directly from that tree. No ZIP needed. |
| The offline recipient has no ORIGIN source. How can I supply the Go libraries for that host? | [Use the `resident` source handoff](../cmd/origin-handoff/README.md) with a trusted receiver tool and both the archive and inventory pins from a separate trusted record. The `host` profile omits `installation`. |
| Can I tell if a restored copy lost part of the provider-call ledger? | Not from a world cut alone. [Move one new static METRON installation](../tools/resident-composition/README.md#move-or-resume-a-budgeted-metron-installation) with `-guarded`, or [enroll a fixed-roster world in Go](../installation/callbudget/README.md#enroll-a-new-world). Keep P0 independently **before the first phase**, then keep each new position. The ledger counts provider entries, not bills. Ordinary `RunPlanned` does not enable it. |
| My Go host already registers resident offers. How do I check a plan, inspect its state, and reopen it in a fresh process? | [Use the installation API](../installation/README.md). JSON selects compiled offers; it cannot hot-load new code. The API does not configure a live model, migrate a run or advance domains atomically. |
| What evidence would make me revise a conclusion? | [Separate reproducible calculations from recorded results](research/README.md). |

To check a declaration outside the Cistern experiment, use `sanctify-aion` for files at the command line or [`genesis.SummonRealmFile`](../genesis/aion_loader.go) with a host registry in Go.

## What does the Catchment comparison show?

The [check script](../scripts/check-backend.py) starts the learner with a lesson **before the first action**. It checks that the first six actions and outcomes match and that the residents get the same observation before the seventh choice.

| History | Choice at step 7 | World response |
| --- | --- | --- |
| `main`, no lesson | `collect` | `denied` |
| `learner`, borrowed lesson | `rest` | `granted` |

The histories already differ at step 0, where one records a lesson. At step 7 the [resident's decision rule](../worldpack/catchment/policy.go) chooses differently. The script checks the result; it does not supply that choice. Permission to rest does not show that the resident got more water, survived longer, or that a language model learned. To test what happens when **you** choose the seventh action instead, [replace just that input](replay/README.md).

### What changes in the resident's decision rule?

The `adaptiveCollectDanger` function uses borrowed experience first, then the resident's own collection attempts. Each attempt supplies five features and a record of whether collection was denied. [`Predicate.Witness`](../nous/memory/predicate.go) adjusts a bias and weights for **pairs** of features when the score does not meet the margin for the observed outcome.

Compare that update with the [perceptron with margin in Illinois CS 446, page 2](https://courses.grainger.illinois.edu/cs446/sp2015/Homework/HW3/hw3.pdf#page=2). That explains how the weights change, not which features to expose, what evidence to retain, or when to rest. To distinguish a learned association from the effect of directly prescribing an action, [compare the two records](start/README.md#read-the-two-decisions-without-rerunning) before replacing any input.

## What should I send with a result?

Write down what stayed fixed, what changed, and which observation would overturn the comparison. For example: “Keep the Catchment policy fixed and add the [lesson](../worldpack/catchment/lesson.go) at step 0. If the first six actions or the observation before the seventh choice differ, this is not the comparison I meant.”

Send the build or exact source revision, the command and the records needed to check it. Name the history and step and say who proposed the action. The [carry command](../cmd/origin-world/entry/carry_world.go) exports records, not an executable engine. Check the actual contents before sharing them: a carried history can include information from its source even when the source directory is absent.
