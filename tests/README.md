# Verification entry points

An order adds a gate only by naming it here with what it proves. One-off measurements run from
the order's evidence directory and are never committed.

## Change to gate map

At W0, match changed paths to this table. `always` rows run for every order. A release runs only
the release-tier table below; the apart command runs once after publication. A skipped row is reported as `skipped by map`, never silently omitted. The evidence
column names the recent order in which that path class exercised or failed the gate; where no
path-specific failure exists, the gate remains `always`.

| Gate | Trigger paths | Evidence |
| --- | --- | --- |
| Plan lint and reconciliation | `always`; `PLAN.md`, `plan/**`, `tools/plan-*` | rel-1.7.2 plan reconciliation; catalogue failures are otherwise easy to defer |
| Product invariants | `always`; source proofs run in the package/Node suites, signed-build proofs in the installer matrix, clock proof apart, privacy and update-source proofs at release | Fourteen operator decisions; every named proof retains its assertions |
| Order policy | `always`; `node tools/order-policy.mjs <order-evidence.json>` | The enforceable standing rules are fields in one order record; 27 planted negatives prove that each refusal fires |
| Go vet | `always` | rel-1.7.2; no path-specific failure history, so always-run |
| Production-incarnation guard | `always`, around every non-installer suite | build-1.8a/2ix W0 inventory |
| Go unit/build-tag suites | CI on every push; local only when `*.go`, `go.mod`, `go.sum`, or Go test inputs change, or CI is unavailable | rel-1.7.1 caught release-identity inconsistency; rel-1.7.2 exercised run-loop restore |
| Node unit suites | CI on every push; local only when `web/**`, `tests/**/*.mjs`, `tools/*.mjs`, or workflow inputs change, or CI is unavailable | v1.7.0b caught capture determinism; rel-1.7.2 exercised composer layout |
| Documentation terms | `node --test tests/docs-terms.test.mjs` (also in the node suite) | No shipped document makes a claim the product no longer supports; each rule carries its own negative control, and correct prose using the same word is spared | Node 24; no model or network |
| Playwright | `web/**`, browser-facing `internal/web/**`, onboarding or connection browser flows | rel-1.7.2 paperclip geometry; v1.7.0b setup capture |
| Chat acceptance and screenshots | `web/**`, `internal/agent/**`, `internal/session/**`, `internal/projection/**`, `internal/web/**` | rel-1.7.2 restore and chat smoke; v1.7.0b capture determinism |
| Screenshot comparison | captured surfaces under `web/**`, capture harness, masks, or release identity shown in captures | v1.7.0b stable identity difference; rel-1.7.2 chat rebaseline |
| Installer matrix | `scripts/install-*`, `scripts/uninstall-*`, updater, launcher, staging, signing, or runtime ship-list paths | rel-1.7.0 and rel-1.7.1 installer failures; rel-1.7.2 cleanup fix |
| Capability acceptance | `internal/tools/**`, tool schemas/order, `internal/agent/**` run routing, shell policy, ACL/firewall, or `prompts/system.md` | v1.7.0b and rel-1.7.2 capability runs |
| Deploy gate and release signing | deploy/stage/signing paths, or every release order | rel-1.7.0 signing and publication |
| Live telemetry acceptance | every release, automatically before `tools/tag-release.mjs` writes a tag | rel-1.62.25 document vectors; a receiver refusal names the event and stops the tag |
| Replay acceptance | `internal/projection/**`, journal/event shapes, replay runners | build-1.8a/2jk and 2iw contract locators |
| Connection replay | connection aliases, session restore/binding, configuration migration | build-1.8a/2jk s13/s15 replay |
| Onboarding | setup flow or initial local connection selection | maintained gate; no recent path-specific failure, so setup-path trigger remains |
| Real-template accounting | message-list builder, accounting, template probing; model arm may be `not exercised: prerequisite` | build-1.8a/2it contract; earlier 2cw/2df/2dg/2ir failures |

## CI suites

| Gate | Entry point | Proves | Needs |
| --- | --- | --- | --- |
| Go unit and build-tag suites | `go test -json ./...` in `.github/workflows/ci.yml` | Every package compiles and each runner prints per-package run, skip, fail and status counts | Go 1.24+; individual unavailable tests self-skip below |
| Go vet | `go vet ./...` | Standard static checks pass | Go 1.24+ |
| Event race gate | `go test -race ./internal/events` | Event publication and subscriber shutdown are race-safe | Race-capable Go runner |
| Node unit suites | `node tests/run-node-tests.mjs` | Browser, plan-tool, helper, and workflow contracts hold | Node 24; no model or network |

## Operator release gates

| Gate | Entry point | Proves | Needs |
| --- | --- | --- | --- |
| Page layout in the regular web gate | `node tests/run-node-tests.mjs` (`tests/page-fixture.mjs`) | The real page over stubbed state in an installed headless Edge or Chrome, no build: the app-corner robot centred, level and the same in every chat mode (3cf) | Edge or Chrome; `AGENTB_WEB` points it at another web tree |
| Playwright | `npm run test:ui` | Connection editor and UI browser flows | npm dependencies and Edge; disposable roots |
| Chat acceptance and screenshots | `powershell -File tests/test-chat-acceptance.ps1` | Headless end-to-end chat and the 12 canonical surfaces | Edge; disposable install; no real model unless explicitly requested. **ONE RUN AT A TIME.** Two acceptance runs sharing a machine change how the compositor paints the window's caption control — rel-1.22.0 measured four pixels across five settings frames, entirely spurious, and re-declared a baseline from the wrong run because of it. Wait for one to finish before starting the next, and capture from the DEFAULT evidence directory (rel-1.22.0 refuted the claim that `-EvidenceDirectory` changes rendered paths, but the captures the gate compares should still come from one place) |
| Screenshot comparison | `node tests/screenshot-gate.mjs BASELINE CANDIDATE` | Pixels are exact, declared-mask-only, or explained rounding | Two capture directories |
| Layout and written look | `node tests/layout-gate.mjs --capture EXE --evidence DIR`, then `node tests/layout-gate.mjs --release-check DIR/layout-report.json` | L1–L6 at 304 x 254, 1280 x 860 and 1920 x 1080, plus five answered visual-review questions for every changed page | Headless Edge; disposable root; change tier only |
| Chat table well | `.chat-markdown-table-scroll[data-layout-scroller="table-well"]`; `--sunk-shadow` and `--hairline` in `web/css/tokens.css` | A table is as wide as its content in a well with the raised edge and tight radius and the sunk top shadow; rows part by one `--hairline`; the header sits on `--raised-fill-deep` over the raised edge. On PC the chat scrolls vertically over tables. Wide tables use free space and wrap, with labelled rows when columns cannot fit (38r) or down (item 36e rule 7); L3 does not count it, and the chat itself still never scrolls sideways | `tests/chat-table-acceptance.mjs` |
| Shared chat bubble | `.chat-bubble` | One black rounded edge, soft top light and lower shadow for user messages and attachment bubbles | Browser computed style and attachment acceptance |
| Shared raised surface | `--raised-*` in `web/css/tokens.css` | Chat chips, menus, approval and proposal cards, Settings frame and popovers, jump control, composer and live status use the same edge, fill, radii and shadow; rows, tables, ordinary buttons and fields do not | Browser computed style at the three layout sizes |
| Chat text and display scaling | `chatScaleMatrix` in `tests/layout-gate.mjs` | Every chat chip keeps whole text, stays inside the chat and does not overlap at 9, 12, 18 and 32px under 100%, 150% and 200% scaling | Stand-in chat with every chip kind; browser geometry |
| Installer matrix | `powershell -File tests/test-installer.ps1` | Candidate identity, single-file install, upgrades, rollback, launch, exact runtime ship list, and installed payload signatures after install/update. With `-UseExistingSignedCandidate` (the apart suite) the candidate may be a retained release candidate signed with the pinned release key; its read-only installer question is then answered `verified`, and the disposable signer's refusal stays proven by the default path and `cmd/harness/install_mode_test.go` | Windows; disposable roots; local test-signing identity |
| Capability acceptance | `go test ./internal/tools -run TestCapabilitySuiteLiveServiceSplit` | Service-account and operator capability routing | Windows host policy and disposable configuration |
| Compaction proof | `node tools/compaction-proof.mjs --mode gate --app EXE` (the deploy's compaction step) | The five driven cases (`fresh`, `typed-continue`, `Continue`, `queued-message`, `prune+summary`) meet the five conditions against the stand-in model in `tools/stub-model.mjs`; ALL PASS writes the record for the `internal/context/` hash, ANY FAIL holds the release. `tests/compaction-proof.json` is committed before the tag (`tools/tag-release.mjs` refuses without it); the deploy writes its own record beside the candidate and holds the release unless the two hashes agree | No model, no GPU, no network beyond 127.0.0.1; seconds |
| Real-model compaction measurement | `pwsh -File tools/schedule-real-proof.ps1 -At HH:mm -App EXE -Evidence DIR` (runs `compaction-proof.mjs --real`) | The same cases plus `full` against the active connection; tables and journals only, never a record or a gate; a step past the cap is logged and the case goes on (three hours a case), and every case prints its table and how it ended. `needs-recall` is shelved and runs only with `--case needs-recall` | The active connection; a one-shot task outside 08:00–17:00 |
| Deploy gate | `powershell -File tests/test-deploy-gate.ps1` | Staging/signing/deploy ordering and manifest refusal | Windows; disposable fixtures, no publication |
| Live telemetry acceptance | `node tools/tag-release.mjs vX.Y.Z` | Every whole-event vector in `docs/telemetry-trace.md` is admitted and stored by the public broker before the tag exists | Public intake; unreachable is reported `not exercised: external` |
| Updater cycle | `pwsh -File tests/test-updater-cycle.ps1 -FromSetup PREV -ToSetup NEW -ToVersion vX.Y.Z` | A disposable instance of the previous release reads a feed, downloads, verifies and launches the setup beneath the suite root, with the install target asserted to be its own roots and the operator install proven untouched; PASS when the install completes, PARTIAL when the installer refuses non-canonical roots. The FROM build carries the updater under test, so PREV must be v1.14.0 or later | Windows; two staged setups; a loopback feed, no network |
| Release signing | `pwsh -File tests/test-release-signing.ps1` | Test certificates and signing policy behave as contracted | **PowerShell 7 (pwsh)** — it reports its verdict with `X509ChainTrustMode`, a .NET Core-only type, and refuses to start under Windows PowerShell 5.1 rather than working and then failing on the report (item 2m3); Windows certificate stores; disposable test identity |
| Replay acceptance | `node tests/chat-replay-acceptance.mjs ...` | Recorded sessions render without a model | Disposable app/data roots and a replay tape |
| Connection replay | `node tests/connection-replay-fixture.mjs --app CANDIDATE` (add `--negative-control` for the altered-projection proof, `--chats DIR` for the production-sized arm) | Legacy connection data projects without loss, on a bounded fixture the gate owns | A candidate application root; no copy of the operator's profile |

## Release and apart tiers

The release tier is: hosted CI green on the commit; privacy scan; update-source check; build and sign with the release key; installer pinned-key question; one signed-build short run (start, page, stand-in answer, Settings); publish; public installer answer. The apart tier starts by itself when a release is published: the "after release" workflow runs the long packaged chat run and the installer matrix once each, without retry, on hosted Windows machines (`gh run list -w "after release"`). The four clock-timed tests run with every package in hosted CI on every push. None of them runs on the PC that makes the release: their limits measure the machine.

| Invariant | Tier and proof |
| --- | --- |
| I1 | Apart: installer matrix's signed one-window proof |
| I2 | Change/hosted CI: folder-language browser tests |
| I3 | Change/hosted CI: control-plane Go tests |
| I4 | Release: client-terms and privacy scans |
| I5 | Change/hosted CI: commit-identity and product-language tests |
| I6 | Change/hosted CI: Settings density and row-action tests |
| I7 | Change/hosted CI: unattended and scheduled-run Go tests |
| I8 | Change/hosted CI: shell layout contract; changed pages also run the layout gate |
| I9 | Change/hosted CI: hidden-process source contract |
| I10 | Change/hosted CI plus release: elevation/signing tests and signed-candidate verification |
| I11 | Change/hosted CI: telemetry-off and crash-shape tests |
| I12 | Change/hosted CI: bounded-path and clock-timed tests, including the retained growth assertion |
| I13 | Release: full privacy scan |
| I14 | Release: tagged update-source check |

Privacy fixtures use only these stand-ins: user `someone` (or `someone-else`), machine/connection `Local PC` with id `local-pc`, LAN `192.168.1.10/24`, host `192.168.1.10`, shared-range address `100.64.0.10`, project `acme` at `C:\work\acme`, and email `someone@example.org`. Scripts discover their own directory and never name a drive.
| Onboarding | `node tests/onboarding-acceptance.mjs ...` | Setup sequence and local capability choices | Running disposable harness and Edge |
| Onboarding, API path | `node tests/onboarding-api-acceptance.mjs --app <dir> --data <dir> --config <harness.json> --port <n> [--evidence <dir>]` | A fresh install reaches a first answer from a vLLM-shaped server that wants a key: host:port completed, key asked for, published window used | Fresh disposable install and Edge |
| Visualization frame | `node tests/visualization-frame-acceptance.mjs <Agent_b.exe> [evidence-dir]` | The design examples for item 38k draw in sealed frames; a bad element is one line named in the tool result; the agent's script draws, animates and handles a click while fetch, request, socket, image, parent, storage, cookie and navigation are refused; a script that never stops leaves the chat answering; nothing loads until a link is clicked; the agent's styles apply; three sizes; reopened the same | Tree build, headless Edge, stand-in model |
| Real-template accounting | `node tests/accounting-real-template-acceptance.mjs ...` | Exact template/token accounting against a live model | Explicit model endpoint and network |

Kept source-text convention tests include `internal/updater/script_contract_windows_test.go`,
`cmd/harness/launcher_test.go`, `internal/buildinfo/release_consistency_test.go`, browser UI string
contracts under `web/js/*.test.mjs`, `tests/disposable-port.test.mjs`, and
`tests/ci-workflow.test.mjs`. They pin runtime filenames, the stable tool/product vocabulary,
production-port refusal, and the no-secrets CI boundary.

Hosted CI runs `go test -json ./...` on both platforms, excludes no package, and prints per-package run, skip, fail, and status counts. These tests self-skip on Ubuntu for the named prerequisite:

| Package | Tests | Unavailable hosted prerequisite |
| --- | --- | --- |
| `internal/agent` | `TestAMissingOutsideReadRaisesNoCardAndNeitherDoTheTapes`, `TestOutsideReadIdentityChoiceWithNoServiceIdentity`, `TestTheOutsideReadCardShowsTheScriptAndOnceIsOnce`, `TestACardAnsweredFolderRunsItsAction2q3`, `TestTheFolderCardAlwaysOnceNo2q4`, `TestMissingOutsidePathAsksThenRunsOrReturnsTheDecline2tc` | Windows drive and UNC path syntax plus PowerShell |
| `internal/tools` | `TestOutsideReadsInScriptsAndCommandsRaiseTheCardWithNoServiceIdentity`, `TestOutsidePathsSeeClimbsFakeExecutablesAndEveryPath`, `TestTheRoutingGuardInterceptsReadsNotDirectoryChanges`, `TestTrustedFoldersUseResolvedPaths`, `TestSearchPatternsAreNotTakenForDrivePaths2ts`, `TestOwnFoldersReadWithoutACardWriteWithOne2q3`, `TestOutsideFoldersUnderTheProfileAskOnceForTheirParent2q4` | Windows drive and UNC path syntax, Windows path identity, and PowerShell |
| `internal/tools` | `TestShellStreamsLatestOutputLine2qf`, `TestShellFileRoutingCompoundAllowed`, `TestReadZipSafetyHintsAndSkillImport` | Windows command semantics or PowerShell |

Item 2yg: connection-discovery checks the exact primary/Advanced field split, unknown server context, eleven General numbers and the Context threshold, retained folds through saves, and a saved override returning to blank automatic after reload. Its captures and layout audits cover 304×254, 1280×860 and 1920×1080. Existing 2sx/2qw/2qx/2r9 checks follow the new field placement and retain their persistence and geometry assertions. ContextScaled tests exercise actual read/list/search/shell output at unknown, 16,384, 32,768 and 131,072 contexts with explicit overrides; the existing fitWindowResult tests retain full-output saving and the final free-context cut.

2yh: `TestHarnessNoteTailReplays2yh` exercises a stand-in that continues a final assistant message, including cutoff/cancel wire shapes, legacy notes, retry and no-user history. Scheduler tests cover each prior-run ending; wire-adapter tests cover all three protocols. Request pins retain the complete event and request proofs.

2yi: ordered-list marker geometry covers 9–32px text and 80/100/150/200% zoom, 9/11/100/1000 items and start=98, with nested alignment. Default nine-item and bullet captures compare pixel-for-pixel against the former 20px gutter.

2yj: local-site checks cover returning cookies, independent concurrent pages, idle/quit/owner-death recovery, browser-only profile files compared with a bare launch, unchanged arguments, fixed application state size, and an 80MiB cache workload. The operator explicitly permits ordinary tool access to this folder; fetch output still contains neither profile paths nor stored cookie values. Existing fetch/search tests stay unchanged.

2ym: TestBrowserCacheSetting2ym checks that the cache is under 256 MiB after 400 MiB served and browser stop, with the returning cookie preserved. TestBrowserDataClearAndAge2ym covers retained cookies/history, stopping and clearing, and a fresh subsequent fetch. TestBrowserDataIsPageOnly2ym checks page capabilities and paired-device exclusion. The settings journey measures and captures the size, confirmation and empty row at all three window sizes.

2yn: TestCacheFoldersPreserveSession2yn proves each allowed cache-folder deletion preserves history and cookies; TestCacheCleanupBoundaries2yn covers idle, quit and start cleanup while retaining under-limit and running-browser caches. The launch-argument assertion restores the original browser settings.

2yo: TestDurablePhoneSubmit2yo covers PC/phone row identity, window eviction, full server restart and distinct ids with identical text. TestSubmittedRequestIndex2yo measures 10000 journaled ids before and after reopen; TestRequestIdentitySurvivesRowUpsert2yo and the public-client vector test protect projection and old-reader compatibility. The existing request-window bounds stay unchanged.
