# ORIGIN documentation

Run a world, check a decision against its recorded history, or take a calculation into your own Go program.

**[Run your first world](start/first-run.md)** to build or use `origin-world` on Windows or Linux. You will get a three-step water-management history and check it from another process. No model, account or browser is required.

## What are you working with?

A **world** sets the rules. A **resident** gets an observation and can propose an action. The rules decide its outcome. A **history** records that interaction so you can ask what happened without silently starting a new experiment.

| If you have | Start here | What you will get |
| --- | --- | --- |
| A saved run | [Receive an export](histories/handoff.md) or [identify an older ledger](histories/migrate-and-replay.md) | A check against the expected record, with a separate copy for continuing it |
| A question about one decision | [Fork a comparison](histories/branch-and-compare.md) | A new branch and an unchanged parent |
| A rule of your own | [Choose an authoring path](rules/choose.md) | A task file, trusted Go world, host or declaration check |
| Two versions of a rule | [Preview the views locally](rules/edit-a-task.md#preview-the-rules-in-a-local-browser-page) or [carry both futures](rules/edit-a-task.md#compare-and-carry-both-futures-together) | A quick visual comparison, or a pair of histories someone else can verify |
| A table of measurements | [Compare temperature fields](worlds/temperature-history.md) | A result you can inspect under another weighting |
| Several bounds on one quantity | [Intersect the bounds](../reference/quantity-intersection.md) | The common interval or the source of a conflict |
| Work from someone else | [Find the relevant Oh record](tools/oh.md) or [run a private shift](tools/private-shift.md) | A way to answer a question without confusing the public task with the host's private records |
| An application | [Choose a runtime interface](runtime/interfaces.md) or [use Go directly](libraries/use-go.md) | A local command, request or library call with a defined owner for the result |
| An agent reading these files | [Resolve a task and check completion](start/agents.md) | A local Markdown page selected by ID, with checks for incomplete runs |

These are separate starting points. You do not need to run a world to use a Go calculation, and replaying a history does not show that its rules represent the real world.

## After the first run

**Change one thing.** At step seven, a resident that tries to collect water can be refused while one that received an earlier lesson chooses to rest. [Compare their decisions](histories/branch-and-compare.md) before [editing a rule](rules/edit-a-task.md). A lesson changes what the resident knows; changing the rule can also change what actions mean.

**Use a result elsewhere.** [Carry the history](histories/handoff.md) if another person needs to check it. [Compose a Go host](runtime/composition-and-handoff.md) if they need the libraries to build their own application. Those are different deliveries.

**Work with data instead.** [Explore Earth, water and solar calculations](worlds/explore.md) to see which paths accept your own measurements and which need a matching data pack. [Archive a record](libraries/archive-records.md) when consumers need to read it without the world runtime.

**Something stopped?** [Recover a history](histories/recover.md) before repeating a write. If the next action can call an external provider, choose [how to account for calls](runtime/installation-and-callbudget.md) before the first one.

## Find an interface by name

- [Installed worlds](reference/worlds.md) describes what a local world binary can offer. Check the catalog returned by your own build.
- [Native world packages](reference/worldpacks.md) identifies the Go rules and readers behind particular tasks.
- [Command directory](reference/commands.md) distinguishes user commands from research programs, helpers and internal tools.
- [Standalone workflows](tools/choose.md) starts from a work record, an operator handoff or an experiment outside the shared world CLI.

## How to read these guides

Commands that mention the **source root** start at the directory containing the matching `go.mod`. Paths in backticks identify files there unless a page specifies a different base. Links between guides are relative to the Markdown files, so you can read them offline. A build can still require cached dependencies, and some experiments need additional data.

Keep inputs you received separate from work you create. A new run, even one that gives the same answer, is not a verification of the received record.
