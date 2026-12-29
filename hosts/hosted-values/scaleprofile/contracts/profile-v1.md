# Scale profile v1

Exact fields: extent, space_step, span, time_step, byte_budget. Quantities have
dimension, reference, numerator, denominator. Positive reduced decimal integer
strings are bounded to 256 bits; no aliases, duplicates, unknown fields or floats.
Space references are m or explicit bounded world:<frame>; time references are s
or explicit world:<clock>. An extent and its step must share a reference.
SI helpers support m/km/mm and s/ms before sealing; readers only accept/refuse.
Zero-origin half-open sampling uses ceiling division on each axis. The finite
example caps are 4096 cells and 32768 canonical generated-detail bytes. The
byte_budget is a positive integer no greater than that cap. All count/product,
conversion and exact full-detail-byte checks precede cell allocation.
The profile is fixed at genesis; its state path is never writable/demandable.
