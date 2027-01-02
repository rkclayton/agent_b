# Did this release make agent_b better or worse
One command has two builds do the same real jobs with the same model and says in one line: better,
worse, or no difference shown. The verdict is a permutation test over the jobs; each job is passed
or failed by its own verifier, never by a model's opinion. Tokens and time print beside the line.
Run it: `node tests/comparative/compare.mjs --old v1.115.0 --new tree --connection "<label>"
--trials 3`. Default old is the last release tag, default new is this tree; it adds a row to
`RESULTS.md`. Machinery without a model: `node tests/comparative/verify-fixtures.mjs`. One build,
one job: `node tests/comparative/run-suite.mjs --connection "<label>" --task <id> --trials 1`.
Read the table: job, passed old, passed new, tokens, calls, errors, seconds. The twelve jobs that
can fail carry the verdict; the ten old one-line repairs only check the runner works.
