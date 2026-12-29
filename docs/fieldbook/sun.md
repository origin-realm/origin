[ORIGIN Fieldbook](index.md) / Physical models · 04 of 12

# One Sun, two pep estimates

How much can a neutrino prediction change when the solar profile stays fixed? On the bundled B23 AAG21 v1.2 profile, the two predictions for pep-neutrino flux at Earth are:

| Prediction | Flux (× 10⁸ cm⁻² s⁻¹) |
| --- | ---: |
| B23 model, tabulated | 1.447 |
| Solar Fusion III, equation (20) | 1.084 |

The gap is **0.363 × 10⁸ cm⁻² s⁻¹**, using the rounded values above. Equation (20) is **25.1% below B23** if you divide that gap by 1.447. B23 is **33.5% above equation (20)** if you divide it by 1.084. Neither value is an observation.

![Copperplate-style solar cross-section with a magnified circular detail](art/sun-plate.svg)

*The engraving is schematic, not a map of where neutrinos are produced.*

## What the comparison can tell you

The [Solar Fusion III calculation, equation (20)](https://arxiv.org/html/2405.06470v2), weights local pep-to-pp ratios by pp production. **87.65% of that pp weight** falls strictly between 10 and 16 million kelvin; neither endpoint counts. The full-profile estimate extrapolates the formula outside this interval. The weight share is not a share of pep flux, and it cannot establish why the two predictions differ.

The [B23 AAG21 v1.2 data](https://zenodo.org/records/10822316) are by Yago Herrera and Aldo Serenelli, under CC BY 4.0. The table above shows rounded results, not the source tables.

## Reproduce it from source

Run this from the source root. The command reads the bundled profile without evolving or refitting the star, and needs no ledger.

```bash
go run -mod=readonly ./hosts/solar/cmd/sun pep -json
```

Check `b23_pep_model_flux`, `sf_iii_eq20_full_profile_pep_flux`, and `pp_weight_fraction_t6_gt_10_lt_16`. Compare `sf_iii_eq20_bracket_swap_full_profile_pep_flux` with the printed equation’s full-profile result: changing only the bracket brings the estimate closer to B23. That is a sensitivity check, not a correction to the paper or validation against observations.

[Read the solar model guide](../guide/worlds/solar.md#use-or-compare-the-embedded-reference-data).

---

[← What should a latitude band count for?](temperature.md) · [Same script, different bodies →](basalt.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
