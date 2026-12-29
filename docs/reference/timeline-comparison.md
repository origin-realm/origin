# Compare visible timeline states

Use the release-one Go API to find where two native state paths differ and
where they rejoin. The states are native state bytes, not the JSON output of
`show`, selected metrics, or a decoded public view.

## Compare the two Catchment siblings you already made

Use the `response-a` and `response-b` histories from the
[replay guide](../replay/README.md). Give the function the same original
library directory you passed as `--root`, not its `catchment/` child. It
verifies existing records with the installed rule; it does not create a
history, append an action, or issue a new model request.

For each history, supply the exact chain of same-library names, starting
at the selected child and ending at the root history. If `main` itself has
a parent, append that name and each further ancestor in order. This reader
works for committed modern native histories of compiled worlds whose rules
do not depend on external material.

```go
import (
    "context"

    "github.com/origin-realm/origin/cmd/origin-world/entry"
    "github.com/origin-realm/origin/cmd/origin-world/packs"
    "github.com/origin-realm/origin/worldpack/timeline"
)

type siblingComparison struct {
    LeftRoot, RightRoot string
    LeftHead, RightHead int
    States             timeline.StatePathComparison
}

func compareCatchmentSiblings(
    ctx context.Context, root string, leftChain, rightChain []string,
) (siblingComparison, error) {
    engine := entry.NewCompiledEngine(root, entry.Residences{}, packs.Compiled())
    var leaves []*timeline.Committed
    err := engine.ReadInstalledLineages(ctx, "catchment", [][]string{leftChain, rightChain},
        func(_ []string, captures []*timeline.Committed) error {
            leaves = append(leaves, captures[0])
            return nil
        },
    )
    if err != nil {
        return siblingComparison{}, err
    }

    left, right := leaves[0].History(), leaves[1].History()
    states, err := timeline.CompareStateWindows(
        timeline.StateWindow{First: 0, States: left.States},
        timeline.StateWindow{First: 0, States: right.States},
    )
    if err != nil {
        return siblingComparison{}, err
    }
    return siblingComparison{
        LeftRoot: left.Digest, RightRoot: right.Digest,
        LeftHead: len(left.States) - 1, RightHead: len(right.States) - 1,
        States: states,
    }, nil
}
```

Call it with your original library path and check the returned error before
using the comparison:

```go
comparison, err := compareCatchmentSiblings(
    ctx, originalRoot, []string{"response-a", "main"}, []string{"response-b", "main"},
)
```

`captures[0]` is the selected history's complete cut. Subsequent captures
show only what each ancestor passed down at the inherited cut; they are not
those ancestors' complete heads. The two chain reads are not a joint snapshot.
Each returned head and root belongs to its own captured cut.

## Verify a child and its direct parent with your own rule

For a jointly verified result from your own Go host, use a session configured
with the original `timeline.Rule`, including the original deterministic
callbacks and configuration. For a standalone law, pass
`timeline.NewSession(originalRule)` as the session. If your installation
uses scoped replay, pass its configured session rather than replacing its
callbacks. The journal alone does not supply the rule.

```go
func compareParentAndChild(
    session *timeline.Session, childDir, parentName string,
) (timeline.DirectStateComparison, error) {
    return session.VerifyDirectStateChanges(childDir, parentName)
}
```

Pass the child directory and the exact sibling name recorded as its direct
parent, not a parent path. The method supports modern native histories,
not legacy v1, unrelated histories, or indirect ancestors. It captures the
parent's complete cut under its shared lock while the child's shared lock is
still held, using the same verification as `VerifyDirectPair`.

The report includes both complete heads and roots, even though the states are
compared only from step 0 (genesis) through the smaller head. `ForkAt` is the
child's fork step; `ForkDigest` is the inherited parent prefix root there,
before the child applied its change. The comparison includes both visible
states at that step. Verification failures return an error without a partial
report.

## Compare windows you already have

Call `CompareStateWindows` directly if you already have the raw state bytes.
It does not open or verify any history. For example, you can call
`Session.Verify` separately on two histories with the appropriate rule,
keep each returned head and root, then pass each `History.States` in a
`StateWindow{First: 0, States: history.States}`. The two verifications are
not a joint capture.

Set `First` to the physical step of the first sample. Windows can have
unequal starting steps and lengths; only steps present in both are compared.
A negative start, an endpoint beyond the largest `int`, or a nil or
zero-length individual sample returns an error, even outside the common
span. The largest `int` itself is a valid endpoint. Split a sequence at gaps
rather than supplying placeholders. A window with no samples, or two
disjoint valid windows, returns `HasOverlap: false`, not a finding of
agreement.

## Read either report

All step ranges are inclusive and measured in physical steps. Byte offsets
start at zero. `EqualPrefix` counts initially equal steps in the common span;
`DifferentSteps` counts all unequal steps in that span. Each run marks a maximal
stretch of inequality. `FirstByte` is the first differing byte in the run's
first sample; if one sample is a strict prefix, it is the shorter length.
`RejoinedAt` is the next observed equal step, or `-1` if the span ends before a
rejoin. A later difference begins another run. Nothing is inferred beyond the
shorter window or captured history.

Equality is byte-for-byte and compares only the last visible state at each step.
Equal states or a rejoin do not prove equal inputs, actions, ancestry, or causes.
Multiple events at the same step can leave the same visible result; superseded
states are not compared. The reports contain no state payloads.

A later `Verify` or `CaptureLineageAt` call reads a new snapshot. A reported
step alone does not bind it to the cuts compared here. If you need the same
complete cuts, check their captured heads and roots.
