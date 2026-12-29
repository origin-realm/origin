# Licensing and credits

Copyright (c) 2026 dwgx. All rights reserved.

## Which terms apply?

You may read the public materials and view the official website, including
its ordinary in-browser presentation. This is a public reference release,
not an open-source license. The [rights and permissions notice](LICENSE)
applies to ORIGIN's original software, executable examples, documentation,
illustrations and other original material.

For other uses, obtain **prior written permission from dwgx**. This includes
copying, building, running, testing, research, modification and distribution,
whether individual, academic, nonprofit, internal to an organization or
commercial. There is no general research or noncommercial exception.
To request permission, follow the instructions in [LICENSE](LICENSE).
An issue is a public request, not a grant. Do not include confidential
information.

Applicable law, hosting-platform rights and existing valid grants are
unaffected. Third-party materials keep their own terms. Keep the applicable
notices below and in the files. No endorsement by the authors, observatories
or data providers is implied.

## Earlier permissions

ORIGIN's own code and accompanying documentation in the earlier public draft
(`9d55d22`) were offered under the [MIT License](https://opensource.org/license/mit).
Those permissions, including commercial use, remain in effect for the
material they cover, even where it also appears here. Keep the original
copyright and permission notices when relying on that grant. It does not
extend to new material in this release.

## Numerical software and reference notes

- Parts of the dry-atmosphere calculation are a port from
  [MITgcm](https://github.com/MITgcm/MITgcm). Preserve the file headers and
  the [MITgcm copyright and permission notice](world/earth/weather/dyn/LICENSE.MITgcm).
- The binary64 implementation includes selected files from
  [crmath v0.1.3](https://github.com/mjonss/crmath/tree/477f8d280c2c9eec54a12e9f2418ece047d0a702),
  a Go port of CORE-MATH, at commit `477f8d280c2c9eec54a12e9f2418ece047d0a702`.
  Of the 16 selected Go files, 13 are unchanged from upstream. ORIGIN makes
  three changes:
  - `exp.go` factors out `ExpParts` so `Expm1` and `Tanh` can share the
    unrounded intermediate (`hi`, `lo`, `scale`).
  - `atan2_fallback.go` only reformats a comment.
  - `pow.go` panics instead of returning an unverified value if the
    256-bit rounding test is inconclusive.

  [Authors and license](seshat/nearest/internal/crmath/LICENSE).
- The [constructed binary64 comparison notes](seshat/nearest/INDEPENDENT_REFERENCE.md)
  describe comparisons with independently computed answers for specific
  inputs, not results for all binary64 values. The Go test suites and the
  historical reference corpus are not included in this source distribution.

## Model inputs

The two SF-III files by **Yago Herrera and Aldo Serenelli**, Institute of Space
Sciences, are included unchanged under
[CC BY 4.0](https://creativecommons.org/licenses/by/4.0/):

- [Standard Solar Models B23 / SF-III, v1.2](https://doi.org/10.5281/zenodo.10822316)
- [Astrophysical S-factors for H-burning stars, v1.0](https://doi.org/10.5281/zenodo.13945119)

The B23 archive includes `SolarModels/Cs_obs.dat`, with BiSON-13 sound-speed
and density profiles reported in [Table 3 of Basu, Chaplin, Elsworth, New
& Serenelli (2009)](https://arxiv.org/pdf/0905.0651#page=28). This is a
different dataset from the 2000 comparison below. The archive also contains
code that ORIGIN does not run. The dataset licenses do not grant rights to
the underlying papers.

The [data notes](world/solar/sf3/data/README.md) give the checksums and
distinguish the original inputs from the model's transformations, including
unit conversions and abundance normalization. When redistributing the data
or adaptations, retain the authorship and source credits, the license link,
and indicate changes, including any already noted. The authors do not
endorse ORIGIN or its adaptations.

The reduced country geometry in the eclipse calculation is **made with
[Natural Earth](https://www.naturalearthdata.com/about/terms-of-use/)**,
public-domain map data, 1:50m, v5.1.2. It is not an eclipse observation.

## Measurements and reference values

- The orbital calculation starts from a fixed state at JD 2461396.5 TDB
  obtained from [JPL Horizons](https://ssd.jpl.nasa.gov/horizons/manual.html)
  (DE441) and uses [JPL Solar System Dynamics parameters](https://ssd.jpl.nasa.gov/astro_par.html)
  (DE440). The fixed epoch is the model's starting time, not a retrieval date.
  See the NASA/JPL Solar System Dynamics [data policy](https://ssd.jpl.nasa.gov/faq.html)
  and the [orbital model notes](hosts/solar/orbit/README.md) for the model's
  changes and approximations. The policy treats the SSD data as public domain;
  the source credit does not imply NASA or JPL endorsement.
  The endpoint comparison uses values interpolated from IMCCE's La2004 and
  La2010a solutions and reference values from the PMIP4 LGM protocol. No
  ephemeris kernel, upstream tables or programs are included for this
  comparison.
- The solar comparison uses twelve radius and sound-speed pairs from Basu,
  Pinsonneault & Bahcall (2000), Table 2, with sound speeds converted to metres
  per second, and three published central estimates from Borexino and SNO.
  The [observation notes](hosts/solar/observations/README.md) give references,
  units, uncertainty assumptions, and the sources of additional comparison
  values (including a Borexino CNO result and a luminosity-constrained global
  fit). The cited references and selected factual values do not confer
  permission to redistribute the underlying sources. This comparison does
  not include the dense IAS data file, the original Borexino and SNO datasets,
  or the cited articles, full tables or figures.

## Building and redistributing the tools

The [root Go module](go.mod) pins
[Starlark in Go](https://github.com/google/starlark-go/blob/556fd59b42f6/LICENSE)
and [Go system packages](https://github.com/golang/sys/blob/c0bba94af5f8/LICENSE).
Copying this source alone does not redistribute those unvendored modules.
If you bundle the modules for an offline rebuild, retain their upstream
licenses and notices. If you redistribute executables in an archive, include
licenses and notices for Go and the incorporated dependencies in `licenses/`.
Keep the applicable MITgcm, CORE-MATH and crmath licenses and notices with
redistributed code or executables that incorporate those portions.

If the redistributed source or executable carries either SF-III data file,
retain this NOTICE and the linked data notes with it (in `licenses/` for an
executable archive). They carry the per-file author and source credits,
hashes, use scope and change information. Including them does not change
the upstream CC BY 4.0 terms or apply either ORIGIN license to the data.
