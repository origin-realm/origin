[ORIGIN Fieldbook](index.md) / Decisions · 01 of 12

# One fire, two endings

Does one resident’s aid change who survives if nobody replans? In a documented Winter Lab Rules 1 check, resident 4 lived through all seven days with resident 1’s aid. With that aid withheld and the plans unchanged, resident 4 died of dehydration on day 7.

![Engraving of a trail across a windswept valley, leading to a small fire beside a low tent](art/winter-plate.svg)

| Resident 1’s aid to resident 4 | Day 1: same attempt to collect water | End of day 7 |
| --- | --- | --- |
| Available | The shared fire waives the snow and wood requirements. No snow melts. | Resident 4 is alive. |
| Withheld | The fire does not count for resident 4. With no snow, the attempt yields no water. | Resident 4 has died of dehydration. |

Both branches use seven prescribed days at −22 °C (251,150 mK), with 0 mm snow-water equivalent each day. On day 1, resident 1 lights a fire and resident 4 tries to collect water and sew a coat. These are authored inputs, not measurements. Withholding aid leaves resident 1 and the fire in camp. It removes warmth alongside the water shortcut, so the comparison does not isolate either benefit or establish a real-world survival claim.

## Check the result

1. Use the guide’s fixed plan and seven weather rows with `air_millikelvin` set to `251150` and `snow_water_micrometres` to `0`. Run `pilot-v1` in a fresh output directory and keep the journal with its inputs.
2. In `effects.json`, find resident 4 in `Fate` and find `Source: 1` and `Receiver: 4` in `Checks`. Match `SourceDeed` to `Rounds[].SettlePosition` in `replay.json`; check the recipient, day and benefit before interpreting `WouldDie`.
3. Expect no death for resident 4 in `Fate`, and `WouldDie: 7` with dehydration as a cause in the omission check. If `CensoredAt` is nonzero, do not infer survival beyond that dawn. The published check does not include a raw replay.

[Run the fixed-plan study](../guide/tools/world-operators.md#use-the-source-study-driver-for-fixed-plans) · [Check what the effect actually shows](../guide/tools/world-operators.md#check-what-the-effect-actually-shows)

---

[← One last bit](rounding.md) · [Where did the water go? →](transport.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
