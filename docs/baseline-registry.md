# Baseline registry format

Each release carries the same PC/phone JSON array: `[{"instructions_hash":"<64 lowercase hex>","first_shipped_in":"vMAJOR.MINOR.PATCH"}]`. Hash exact UTF-8 instruction bytes; entries are unique by hash and append-only. A schema match never substitutes for a missing hash. Step 0 adds no registry store or runtime behavior.

The revised shipped template starts in v1.73.0. Its fixture is [baseline-v1.73.0.txt](agents-fixtures/baseline-v1.73.0.txt), with LF-normalized SHA-256 `4b1031e4ec52f2c4c169991da63955bc677d837270df7a0201f1642679f06cbb`. The [earlier fixture](agents-fixtures/baseline.txt) retains its existing bytes.
