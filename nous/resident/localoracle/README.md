# Choose a resident action with your own Go function

A compiled policy lets a resident choose one of the actions your world already
offers, without a model or a separate process. The same Go function can answer
the existing confined guest protocol. Pick one route explicitly; neither
falls back to the other.

Both routes accept a `localoracle.SelectPolicy`. Its `resident.PolicyDocument`
contains the percept, host instruction, and offered IDs and descriptions.
Return an exact offered ID or an error. The host still owns the verb, targets,
payload, and submission. The adapter refuses content-writing petitions and
does not require a particular memory format.

## Run inside the host

Use your own world and offer data. This policy selects an action by its
description rather than assuming an ID. Give it a description your host
actually offers. A more involved policy can inspect the percept or host
instruction using the same interface.

```go
package worldpolicy

import (
	"context"
	"errors"

	"github.com/origin-realm/origin/kernel"
	"github.com/origin-realm/origin/nous/resident"
	"github.com/origin-realm/origin/nous/resident/localoracle"
)

func ByDescription(want string) localoracle.SelectPolicy {
	return func(ctx context.Context, input resident.PolicyDocument) (string, error) {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		for _, choice := range input.Choices {
			if choice.Description == want {
				return choice.ID, nil
			}
		}
		return "", errors.New("the requested action was not offered")
	}
}

func SubmitChoice(ctx context.Context, attempt *resident.Attempt,
	channel *kernel.SubmissionChannel, choose localoracle.SelectPolicy) (resident.Result, error) {
	proposed, err := attempt.Propose(ctx, localoracle.NewSelectionOracle(choose))
	if err != nil || proposed.Status != resident.StatusProposed {
		return proposed, err
	}
	return attempt.Submit(ctx, channel)
}
```

Prepare the attempt with `resident.New(runtime, request, checkpoint)` and use
the submission channel for that runtime. Check the returned error and status.
A receipt with state `pending` acknowledges queuing the host-built prayer,
not an inscribed world outcome.

In-process, returning an unoffered ID without an error is an observed refusal
(`oracle.ErrCompletionRefused`, `resident.StatusStopped`). An ordinary callback
error, such as the missing-action error above, leaves the attempt at
`resident.StatusUnknown`; do not retry it automatically. A process refusal
does not imply the same resident status.

For a [compiled installation](../../../installation/README.md#register-and-operate-your-own-offers),
provide this device in your offer's `Provider` factory for each registered
placement that only makes selection petitions. Return
`localoracle.NewSelectionOracle(choose)` for a matching placement and no
provider for an unknown placement; the installation refuses missing providers.
The factory needs no activation step and does not invoke your policy.
The supplied composer does not attach your callback to its offers.

This route runs the callback with the host process's privileges. Use trusted
code. The adapter does not isolate the callback, stop arbitrary Go code,
undo side effects, or add a process receipt. Have the callback honor its context.

## Answer one confined guest frame

From your guest's main function call
`localoracle.ServeSelectionOnce(ctx, os.Stdin, os.Stdout, choose)`, where
`choose` is the same policy. On error, exit nonzero and keep diagnostics off
stdout. The helper bounds input to one frame, but cannot interrupt already
blocked I/O; the host owns the deadline. Cancellation reported after a write
does not undo bytes already sent.

On a host with the existing Windows confinement setup, supply a
`localoracle.Config` with the absolute executable path, its expected lowercase
SHA-256 digest, and a dedicated pre-provisioned AppContainer profile. Call
`localoracle.New(config)`, then explicitly `provider.Awaken(ctx)`; check both
errors before passing the provider to `attempt.Propose(ctx, provider)`.
Construction checks configuration shape; awakening checks identity, and each
launch checks it again. Do not fall back if identity or confinement cannot be
established. A compiled installation factory must not activate devices;
returning a bare process provider from it is not preflight.

The frame binds a reply to the request nonce and payload digest, not to an
executable or proof of exit. Read `provider.Receipts()` for the host's actual
observations and refusals. For a call on a provider instance you control,
compare the receipt count before and after it; a previous success says nothing
about a later call that produced no receipt. `RequestDigest` identifies the
framed payload, not the resident attempt's `InputHash`. Check `Propose`'s
error and status even if the guest completed: cancellation can race completion,
and a process receipt does not authorize a submission.
