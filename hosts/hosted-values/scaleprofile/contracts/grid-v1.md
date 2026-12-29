# Scale grid v1

Exact fields: profile_id (sha256 lowercase), space_samples, time_samples, cells.
Positive integer dimensions have product at most 4096. Cells are row-major unit
markers, all integer 1, with exactly that product length. Positions are successive
step multiples in the sealed profile's half-open zero-origin domains. This is a
synthetic sampling grid, not a physical model. The static reader checks internal
shape only; the admitted binding/projection additionally checks exact profile
identity/dimensions and complete canonical detail-map size before activation.
The counted map contains entities.samples.scale-grid and entities.samples.sample-count,
including all metadata and both path keys. The projection checks that the summary
equals the actual cell count. No cost field is included in its own cost. Byte cost is neither
CPU/RAM/journal cost nor a strictly monotonic function of resolution.
