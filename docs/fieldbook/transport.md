[ORIGIN Fieldbook](index.md) / Physical models · 02 of 12

# Same total, different cells

Can the total be right while the water vapor ends up in the wrong cell? In this two-cell check, both calculations finish 32 steps with 24 kg of vapor. Keep the unpaid fractions and the cells finish at 13 and 11 kg. Restart each step from whole kilograms alone and they finish where they began: 24 and 0 kg.

![Water vapor after 32 steps: 13 and 11 kg with carry, 24 and 0 kg without. Both totals are 24 kg, with the same dry-air exchange.](art/transport-plate.svg)

Both cells start with 32 kg of dry air. Only cell A starts with vapor. In each 450-second step, the prescribed flow sends 1 kg of dry air in each direction across the two faces of a grid that wraps in longitude.

| What survives to the next step | Cell A (kg) | Cell B (kg) | Total vapor (kg) |
| --- | ---: | ---: | ---: |
| Whole kilograms and fractional carry | 13 | 11 | 24 |
| Whole kilograms only | 24 | 0 | 24 |

## Why the total misses it

The first step calls for A to transfer 24/32 kg of vapor: not enough to move a whole kilogram. Keep that fraction and add the next step's 24/32 kg, and A can send 1 kg to B. Discard the fraction and the same unpaid amount repeats. Carry tracks a pending transfer; it is not additional water.

## Check it yourself

Run [Check what survives a batch boundary](../guide/worlds/transport.md#check-what-survives-a-batch-boundary). Expect `32 [32 32] [13 11] 24` twice: once for the live session fed two batches of 16, and once for the same 32 steps submitted together. Restarting every step without carry is a separate comparison, not what batching does. The first two steps above follow from exact arithmetic for this fixture, not a separate native measurement. This checks accounting for supplied flows, not a forecast or an error bound for other grids.

For your own run, compare cell inventories as well as totals. To resume, [replay the committed inputs](../guide/worlds/transport.md#choose-how-to-continue) rather than reopening from a stock report. The payment and carry rules are in `world/earth/weather/dyn/internal/drymass/ledger.go` and `world/earth/weather/dyn/internal/drymass/vapor.go`.

---

[← One fire, two endings](winter.md) · [What should a latitude band count for? →](temperature.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
