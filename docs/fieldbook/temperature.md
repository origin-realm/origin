[ORIGIN Fieldbook](index.md) / Physical models · 03 of 12

# Where a temperature comparison gets its lead

Changing the weight of a latitude band can reverse a decision without changing a single reading. But it does not have to: in the recorded NOAA comparison, January 2020 stayed closer to January 2022 than January 2021 did.

## NOAA reanalysis: the winner holds

The comparison used NOAA Conventional Observation Reanalysis (CORe) monthly ensemble means of 2 m air temperature, remapped to a 36 × 72 grid before scoring. Both rules use area-weighted mean absolute error (MAE) inside each of the 36 latitude bands. The global score then weights bands by their area or gives each band 1/36 of the vote.

| Rule | Jan. 2020 MAE (K) | Jan. 2021 MAE (K) | Margin (mK) |
| --- | ---: | ---: | ---: |
| By area | 0.971687 | 1.224364 | +252.677 |
| Equal bands | 1.212639 | 1.493188 | +280.549 |

Each band contributes its weight × (2021 MAE − 2020 MAE). Positive favors 2020. Equal weighting amplifies opposite sides of the comparison:

| Latitude band | Contribution by area (mK) | Contribution with equal bands (mK) |
| --- | ---: | ---: |
| 65–70° N | +43.100 | +71.722 |
| 85–90° N | −1.433 | −20.925 |

The [offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) contains all 36 band summaries in `ORIGIN-site/compare/bands.js`. They give exact fractions for area share and both errors, ordered south to north.

## Constructed control: the winner flips

A misses by 60 mK in a polar band with 1/342 of the area; B misses by 40 mK in an equatorial band with 18/342. Both match everywhere else. The global margin (B minus A) is +1.930 mK by area but −0.556 mK with equal bands.

## Verify the saved decision

From the release source root, run `python -B cmd/temperature-history/real-case/check.py` offline to recalculate the scores from retained band totals and check the history bytes. [Replay the native histories](../guide/worlds/temperature-history.md#replay-the-included-reanalysis-decision) to check `choice_change: "unchanged"`. The saved comparison cannot recreate missing cell readings. The coarse remap smooths local variation, and agreement with another reanalysis month does not establish forecast skill or agreement with independent observations.

---

[← Where did the water go?](transport.md) · [One Sun, two estimates →](sun.md)

[Open the offline edition](https://github.com/origin-realm/origin/releases/download/v0.8.0/ORIGIN-site.zip) · [All results](index.md)
