# Baseline registry format

Each release carries the same PC/phone JSON array: `[{"instructions_hash":"<64 lowercase hex>","first_shipped_in":"vMAJOR.MINOR.PATCH"}]`. Hash exact UTF-8 instruction bytes; entries are unique by hash and append-only. A schema match never substitutes for a missing hash. Step 0 adds no registry store or runtime behavior.

The revised shipped template starts in v1.73.0. Its fixture is [baseline-v1.73.0.txt](agents-fixtures/baseline-v1.73.0.txt), with LF-normalized SHA-256 `4b1031e4ec52f2c4c169991da63955bc677d837270df7a0201f1642679f06cbb`. The [earlier fixture](agents-fixtures/baseline.txt) retains its existing bytes.

v1.92.0 removes the line that taught the sentence for adding a skill; `agent_skill` has an `add` action instead. Its fixture is [baseline-v1.92.0.txt](agents-fixtures/baseline-v1.92.0.txt), with LF-normalized SHA-256 `994b55829d279e9bd668f36d88ca33dc79f4d08d44546c397c0bac9958fe514c`.

v1.102.1 asks the agent to save lessons, write or update skills for repeatable work, and read a listed skill that fits the task. Its [baseline](agents-fixtures/baseline-v1.102.1.txt) has LF-normalized SHA-256 `f8c6492647b2864d56a0eb97f6bfb4b7927910b02aa50a669a50011bb303a36a`.

v1.106.0 explains that older work is condensed automatically. Its [baseline](agents-fixtures/baseline-v1.106.0.txt) has LF-normalized SHA-256 `d618ad4ee6d649be6d666b89642cbda89786f40912e70cee30ee2cb7a4fa92a4`.
