# Balanced atom counts, version 1.0.0

The value is exactly an object with members left and right. Both members are
nonempty objects with identical element-label sets. An element label is one to
three lowercase ASCII letters. Every count is an exact integer from 0 through
18446744073709551615. The sum on each side must also fit that range.
Corresponding counts must be equal. A zero count is allowed; a missing label is
not an implicit zero. There are no other members, balanced flags, failure lists,
formula strings, charge claims, or normalization rules. Unknown or duplicate
members, null, malformed Unicode, negative counts, fractional or exponent
numerals, and overflow are refused.

The JSON representation follows ORIGIN owned-canonical-json/1. Key order and
whitespace do not carry meaning. This checks correspondence of supplied counts
only. It does not establish chemical feasibility, parse formulas, or conserve
charge or energy. Labels and counts in the example are synthetic public data.
