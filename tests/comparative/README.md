# Did this release make agent_b better or worse

One command has two builds of agent_b do the same real jobs with the same model and says in one
line: better, worse, or no difference shown. Tokens and time are printed beside the line and never
decide it. The verdict comes from code — a verifier per job — never from a model's opinion.

Run it: `node tests/comparative/compare.mjs` takes two tags or trees (default: the last release and
this tree), builds both, and runs every job at least three trials each. To check the machinery
without a model, run `node tests/comparative/verify-fixtures.mjs`; to run one build over one job,
`node tests/comparative/run-suite.mjs --connection "<label>" --task <id> --form terse`.
A connection is named the way the operator sees it, by label or id; his config is read, never
written, and no key reaches a result file.

Each trial installs a build into a disposable root with its own home, profile and workspace, starts
it windowless, sends the brief as a person would type it, and reads the chat's tape. agent_b runs as
shipped — its own prompt, the full toolset the build offers, memory on — and every deviation an
unattended run needs is printed and written to `deviations.json`.

Read the table: job, passed old, passed new, tokens, tool calls, tool errors, seconds. Every
comparison adds a row to `RESULTS.md`. The ten original one-line repairs stay in the manifest as a
quick check that the runner works; they do not count in the verdict.
