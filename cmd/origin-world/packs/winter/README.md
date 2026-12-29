# Snowpass · Crossing the Snow Pass

The public `snowpass` pack is an independent synthetic winter: 30 people start on day 120 at (11, 8), travel 60 steps of five days each, and reach (24, 55). This pack is not data for, an alias of, or a migrator for the old `winter`; do not replace world names or rule fingerprints in old records.

## Generated from source, not loaded from data

[`Generator`](snowpass.go) computes loss for every cell by step, row, and column. The first layer is a fixed ridge with gaps, the second a translating cold front, and the last adds terrain loss. All variables are computed by integer expressions in code; it reads no weather files, historical routes, random sources, accounts, or models.

The guide's default route is also computed live: working backward from the target cell at step 60, it chooses, among the eight directions and staying in place, a continuation that can reach the target with the lowest total loss. Ties use the order `N NE E SE S SW W NW Z`, independent of map iteration order. Advancement still follows the physical rules; after a manually changed step, the remaining old default actions are not replanned for the new position. The guide seat receives only the current state and a constrained weather corridor, not the default route.

The state `rule` includes `snowpass-v1/play-v1`, the SHA-256 of the generated map and rule-parameter JSON, and the SHA-256 of the 60 space-separated actions. The map dimensions, step count, and `Costs` are all included in this description by the same generator. Replaying the same version yields the same fingerprint; matching fingerprints do not prove real-world weather or human decisions.

## Start, inspect history, change one step

Build the backend from the repository root, then place the executable and history store outside the source tree. The following is a PowerShell example; replace the tool and history paths with your own absolute paths.

```powershell
go -C cmd/origin-world build -mod=readonly -tags headless -o "$bin" .
& $bin --json list
& $bin --json run --root "$history" --world snowpass --history main --to 8
& $bin --json show --root "$history" --world snowpass --history main
& $bin --json fork --root "$history" --world snowpass --history main --at 0 --name wait --change '{"direction":"Z"}' --to 8
& $bin --json show --root "$history" --world snowpass --history wait
```

`list` should register `snowpass`; `show` from another process should report `verified: true`. When a direction leads to a blocked cell, settlement is attempted at the current cell; if both cells are blocked, the party is trapped and remaining steps advance dates only. For every 110 cumulative loss, the party loses one person. To change only one action actually taken in the parent history and replay the unchanged later inputs, use `fork --replace-input`; to replace the entire remaining route, use `route` at branch time to provide all remaining directions at once. Do not combine these methods.

`sightings --world snowpass --public-root <absolute history store> --source main` queries explicitly selected committed history; do not treat a weather forecast as a fact already traversed.

