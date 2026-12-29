[ORIGIN Fieldbook](index.md) / Evidence · 09 of 12

# The equation ran. It still missed.

**Can a calculation run correctly and still fail a reference check?** Yes. The printed inputs give about 1.9443 W/m² of CO₂ forcing. The published comparison allows 1.945–1.955 W/m², so the result is about 0.0007 W/m² below the band. Reproducing a miss is not the same as reproducing the target.

| Comparison | Value | Reference ± tolerance | Allowed band | Value − reference | Verdict |
| --- | ---: | ---: | ---: | ---: | --- |
| CO₂ forcing (W/m²) | ≈1.9443 | 1.95 ± 0.005 | 1.945–1.955 | ≈−0.0057 | ≈0.0007 below |
| Standard seawater freezing (mK) | 271,350 | 271,231 ± 2 | 271,229–271,233 | +119 | 117 above |

The forcing value is the CO₂ component of global-mean net forcing relative to the baseline, not radiation reaching the surface. Rounding in the printed example might explain the discrepancy, but the underlying inputs have not been verified at higher precision. The freezing row compares a fixed model constant with a stated standard-ocean surface reference; it does not establish the freezing point at a different salinity or pressure. The [source guide](../guide/worlds/model-boundaries.md#reproduce-a-discrepancy-without-replaying-a-globe) documents both comparisons and how to reproduce the forcing calculation.

## Check a value of your own

Use one unit for all three numbers. Set a nonnegative tolerance before comparing, then subtract the reference from your value. **Accept if the absolute difference is at most the tolerance.** The edges count as inside.

| Value (reference 0.7, tolerance 0.1) | Exact difference | Verdict |
| ---: | ---: | --- |
| 0.8 | 0.1 | On the upper edge; inside |
| 0.800000000001 | 0.100000000001 | Outside by 0.000000000001 |

Compare the unrounded difference: rounding the second value to 0.8 would turn a miss into a pass. Keep the unrounded output, inputs, reference conditions, and chosen tolerance so someone else can repeat the check. This comparison checks agreement with that band, not the validity of the reference or the model.

---

[← Same exercises, different winner](windows.md) · [Has the machine stopped, or have you? →](counter.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
