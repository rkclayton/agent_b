[CmdletBinding()]
param()

$ErrorActionPreference = 'Stop'
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\removal-guard.ps1')
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\deploy-candidate-state.ps1')
$deploy = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\deploy-release.ps1')
$expectedReleaseSteps = @('hosted-ci-green', 'privacy-scan', 'update-source', 'build-sign-release-key', 'build-sign-arm64', 'compaction-proof', 'installer-key-question', 'signed-build-short-run', 'signed-upgrade-window', 'linux-archives', 'linux-desktop', 'portable-manifests', 'publish', 'public-installer-answer')
$stepMatch = [regex]::Match($deploy, '(?s)\$releaseSteps\s*=\s*@\((?<steps>.*?)\)')
if (-not $stepMatch.Success) { throw 'Deploy does not declare its release-tier step list.' }
$actualReleaseSteps = @([regex]::Matches($stepMatch.Groups['steps'].Value, "'([^']+)'") | ForEach-Object { $_.Groups[1].Value })
if (($actualReleaseSteps -join '|') -cne ($expectedReleaseSteps -join '|')) { throw "Release tier differs: $($actualReleaseSteps -join ', ')" }
foreach ($forbidden in @('layout-gate.mjs', '--candidate $candidate', 'test-signing-key-policies.ps1')) {
    if ($deploy -match [regex]::Escape($forbidden)) { throw "Deploy still runs non-release step $forbidden." }
}
foreach ($required in @('tools\compaction-proof.mjs', 'tests\compaction-proof.json', 'BUILT, NOT RELEASED: compaction is not proved')) {
    if ($deploy -notmatch [regex]::Escape($required)) { throw "Deploy is missing compaction proof contract: $required" }
}
$proofCall = [regex]::Match($deploy, "(?m)^.*'tools\\compaction-proof\.mjs'.*$").Value
if ($proofCall -notmatch '--mode gate' -or $proofCall -match '--real') { throw "Deploy's compaction step must run the stand-in gate and never --real: $proofCall" }
# Item 2wj: the record is committed before the tag, so the gate writes its own record beside the
# candidate and holds the release unless it proves the same source as the committed one.
if ($proofCall -notmatch '--record \(Join-Path \$candidate ' -or $deploy -notmatch [regex]::Escape('BUILT, NOT RELEASED: the committed compaction record')) { throw "Deploy's gate must write its record beside the candidate and check the committed one: $proofCall" }
foreach ($required in @('CompactionProofOperatorSkip', 'set aside on his word, 2026-10-14 15:37', 'fix the problem then release this one and proceed, on his word, 2026-10-19 14:23', 'ok release it so we can proceed with the rest of work, on his word, 2026-10-22 22:30', 'COMPACTION PROOF:')) {
    if ($deploy -notmatch [regex]::Escape($required)) { throw "Deploy is missing the named operator proof skip: $required" }
}
$verify = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\verify-deploy-candidate.ps1')
$sign = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\sign-release.ps1')
if ($sign -notmatch 'NotAfter -le \[DateTime\]::Now\.AddDays\(30\)' -or $sign -notmatch 'SIGNING REFUSED:.+more than 30 days remaining') {
    throw 'release signing no longer refuses a publisher key within 30 days of expiry'
}
$stage = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\stage-candidate.mjs')
$candidateState = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\deploy-candidate-state.ps1')
$installerMatrix = Get-Content -Raw -LiteralPath (Join-Path $PSScriptRoot 'test-installer.ps1')
$apart = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\run-apart.ps1')
foreach ($required in @('long-packaged-chat-run', 'installer-matrix', 'test-chat-journeys.ps1', 'test-installer.ps1', 'candidate-final.json', "GITHUB_ACTIONS -ne 'true'", 'ToArray()', 'ConvertTo-Json')) {
    if ($apart -notmatch [regex]::Escape($required)) { throw "The apart command is missing $required." }
}
$afterRelease = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) '.github\workflows\after-release.yml')
foreach ($required in @('types: [published]', 'arm: [long-packaged-chat-run, installer-matrix]', 'run-apart.ps1 -Arm')) {
    if ($afterRelease -notmatch [regex]::Escape($required)) { throw "The after-release workflow is missing $required." }
}
# The clock-timed tests run with every package in hosted CI, on every push; none may be renamed away or skipped.
$timed = @{ 'cmd\harness\restore_anchor_test.go' = 'TestSixtyFourChatStartupReadsSmallStateWithinTwoSeconds2qc'; 'internal\chatstore' = 'TestWatchCoalescesBurstAndStillNoticesOneChange'; 'internal\tools\call_service_test.go' = 'TestCallServiceExecCredentialSuccessBearerAndCacheExpiry'; 'internal\web' = 'TestAttachmentStorageSearchDoesNotGrowWithStoredAttachments2pt' }
foreach ($place in $timed.Keys) {
    $path = Join-Path (Split-Path -Parent $PSScriptRoot) $place
    if (-not @(Get-ChildItem -Path $path -Filter '*_test.go' | Select-String -SimpleMatch "func $($timed[$place])(").Count) { throw "The clock-timed test $($timed[$place]) is missing." }
}
foreach ($required in @('$previousPreference', "`$ErrorActionPreference = 'Continue'", '$exitCode = $LASTEXITCODE')) {
    if ($candidateState -notmatch [regex]::Escape($required)) { throw "The short release run does not preserve native stderr safely: missing $required." }
}
$repository = Split-Path -Parent $PSScriptRoot
$ownedCheck = Join-Path $repository 'tools\owned-check.ps1'
if (-not (Test-Path -LiteralPath $ownedCheck -PathType Leaf)) { throw 'The shared owned-things check is missing.' }
$ownedCall = $deploy.IndexOf("'tools\owned-check.ps1'")
$locationCall = $deploy.IndexOf('Set-Location -LiteralPath $repository')
$notesCall = $deploy.IndexOf("'tools\check-release-notes.mjs'")
if ($ownedCall -lt 0 -or $notesCall -lt 0 -or $ownedCall -gt $notesCall) { throw 'Deploy must run the owned-things check before release work.' }
if ($locationCall -lt 0 -or $locationCall -gt $ownedCall) { throw 'Deploy must enter its repository before any release step.' }

$ownedFixture = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-owned-check-' + [Guid]::NewGuid().ToString('N'))
try {
    $defaultHome = Join-Path $ownedFixture '.agentb'
    $selectedHome = Join-Path $ownedFixture 'chosen'
    $null = New-Item -ItemType Directory -Path $defaultHome -Force
    $null = New-Item -ItemType Directory -Path $selectedHome -Force
    $first = Join-Path $ownedFixture 'first.dat'; $second = Join-Path $ownedFixture 'second.dat'
    $plantedValue = 'owned-secret-' + [Guid]::NewGuid().ToString('N')
    [IO.File]::WriteAllText($first, $plantedValue); [IO.File]::WriteAllText($second, 'fixture-two')
    $list = Join-Path $defaultHome 'OWNED-agent_b.md'
    $heading = "# OWNED $([char]0x2014) agent_b"
    $table = "$heading`n`n| name | kind | where | what | read by | stops | recreate | sha256 |`n| --- | --- | --- | --- | --- | --- | --- | --- |`n| first-file | file | $first | fixture | test:1 | test | recreate | |`n| second-file | file | $second | fixture | test:2 | test | recreate | |`n"
    [IO.File]::WriteAllText($list, $table, [Text.UTF8Encoding]::new($false))
    $savedProfile = $env:USERPROFILE; $env:USERPROFILE = $ownedFixture
    $savedHome = [Environment]::GetEnvironmentVariable('AGENTB_HOME', 'User')
    [Environment]::SetEnvironmentVariable('AGENTB_HOME', $null, 'User')
    function Invoke-OwnedFixture { $out = @(& powershell.exe -NoLogo -NoProfile -NonInteractive -File $ownedCheck 2>&1); return @{ Output=($out -join "`n"); Exit=$LASTEXITCODE } }
    $complete = Invoke-OwnedFixture
    if ($complete.Exit -ne 0 -or $complete.Output -cne 'owned: ok 2 rows') { throw "complete owned fixture differed: $($complete.Exit) $($complete.Output)" }
    $list = Join-Path $selectedHome 'OWNED-agent_b.md'
    [IO.File]::Move((Join-Path $defaultHome 'OWNED-agent_b.md'), $list)
    $signal = Join-Path $ownedFixture 'read-now'; $lateOutput = Join-Path $ownedFixture 'late.txt'
    $lateCommand = "while (-not (Test-Path -LiteralPath '$signal')) { Start-Sleep -Milliseconds 20 }; & '$ownedCheck'"
    $late = Start-Process powershell.exe -ArgumentList @('-NoLogo','-NoProfile','-NonInteractive','-Command',$lateCommand) -WindowStyle Hidden -RedirectStandardOutput $lateOutput -PassThru
    [Environment]::SetEnvironmentVariable('AGENTB_HOME', $selectedHome, 'User')
    [IO.File]::WriteAllText($signal, '')
    $late.WaitForExit()
    $late.Refresh()
    $lateText = [IO.File]::ReadAllText($lateOutput).Trim()
    # Windows PowerShell can leave ExitCode unset on a Start-Process object
    # after redirected output, even though WaitForExit completed. The exact
    # success line is emitted only by Complete-OwnedCheck immediately before
    # it exits zero, so pair it with HasExited instead of a nullable property.
    if (-not $late.HasExited -or $lateText -cne 'owned: ok 2 rows') { throw "A process started before AGENTB_HOME was set did not find the selected HOME: exited=$($late.HasExited), output '$lateText'." }
    [IO.File]::Move($second, "$second.renamed")
    $missing = Invoke-OwnedFixture
    if ($missing.Exit -ne 1 -or $missing.Output -cne 'owned: missing second-file') { throw "missing owned fixture differed: $($missing.Exit) $($missing.Output)" }
    [IO.File]::Delete($list)
    $absent = Invoke-OwnedFixture; $expectedAbsent = "owned: no list at $list"
    if ($absent.Exit -ne 2 -or $absent.Output -cne $expectedAbsent) { throw "absent owned fixture differed: $($absent.Exit) $($absent.Output)" }
    if (($complete.Output + $missing.Output + $absent.Output + $table + (& git -C $repository diff)) -match [regex]::Escape($plantedValue)) { throw 'The owned check exposed a planted value.' }
    $candidateBefore = Test-Path -LiteralPath (Join-Path $repository 'candidates\v9.9.9')
    $deployOutput = @(& powershell.exe -NoLogo -NoProfile -NonInteractive -File (Join-Path $repository 'tools\deploy-release.ps1') -Tag v9.9.9 -SigningThumbprint A 2>&1)
    if ($LASTEXITCODE -ne 2 -or ($deployOutput -join "`n") -cne $expectedAbsent) { throw 'Deploy did not relay the no-list refusal exactly.' }
    if ($candidateBefore -or (Test-Path -LiteralPath (Join-Path $repository 'candidates\v9.9.9'))) { throw 'Deploy staged after the owned check refused.' }
} finally {
    [Environment]::SetEnvironmentVariable('AGENTB_HOME', $savedHome, 'User')
    $env:USERPROFILE = $savedProfile
    if (Test-Path -LiteralPath $ownedFixture) { Remove-TreeWithinAllowedRoots -Path $ownedFixture -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'owned-check fixture cleanup' }
}

foreach ($required in @('stage-candidate.mjs', 'sign-release.ps1', 'verify-deploy-candidate.ps1', 'Agent_b-setup.exe', 'DEPLOY COMPLETE')) {
    if ($deploy -notmatch [regex]::Escape($required)) { throw "Deploy entry point does not require $required." }
}
foreach ($required in @('release.json', 'setup_sha256', 'webview2_loader', 'release-notes', '--notes-file', 'release notes are missing', 'gh release create', 'gh release upload', 'remote get-url origin', 'git -C $repository push origin $Tag')) {
    if ($deploy -notmatch [regex]::Escape($required)) { throw "Deploy publication does not require $required." }
}
if ($deploy -match 'someone/agent_b') { throw 'Deploy still holds the stand-in repository.' }
if ($deploy -notmatch 'Invoke-AgentBPostReleaseSweep' -or $deploy.IndexOf('Invoke-AgentBPostReleaseSweep') -gt $deploy.LastIndexOf('DEPLOY COMPLETE')) {
    throw 'Deploy does not finish with the non-holding repository sweep.'
}
$sweepFailure = @(Invoke-AgentBPostReleaseSweep -Repository $repository -Runner { throw 'fixture sweep refusal' })
if (($sweepFailure -join "`n") -notmatch '^SWEEP FAILED: fixture sweep refusal$') { throw 'A failed release sweep did not become exactly one non-holding report line.' }
if ($deploy -match '--notes\s+"Agent_b') { throw 'Deploy still publishes a placeholder release body.' }
foreach ($required in @('$commitExit', '$headExit', '$statusExit', 'privacy-gate.mjs')) {
    if ($deploy -notmatch [regex]::Escape($required)) { throw "Deploy entry point does not preserve host repair $required." }
}
# Item 37y: hosted CI is read by tools/release-ci.mjs, which lists the push runs of ci.yml for the
# exact commit; deploy refuses unless it exits zero.
if ($deploy -notmatch "& node \(Join-Path \`$repository 'tools\\release-ci\.mjs'\) \`$commit\)\s*[\r\n]+if \(\`$LASTEXITCODE -ne 0\) \{ throw `"DEPLOY REFUSED: hosted CI is not green") {
    throw 'Deploy does not refuse unless tools/release-ci.mjs passes for the tagged commit.'
}
$releaseCi = Get-Content -Raw -LiteralPath (Join-Path $repository 'tools\release-ci.mjs')
if ($releaseCi -notmatch '"run", "list", "--workflow", "ci\.yml", "--event", "push", "--commit"') {
    throw 'release-ci.mjs no longer lists the push runs of ci.yml for the exact commit.'
}
if ($deploy -match 'rev-parse[^\r\n]*\|\s*Select-Object') {
    throw 'Deploy still reads a piped git command through inherited LASTEXITCODE.'
}
if ($deploy -match 'Start-Process[^\r\n]+-Verb RunAs' -or
    $deploy -notmatch '& \$windowsPowerShell[^\r\n]+\$signingScript' -or
    $deploy -notmatch '\$signingExit = \$LASTEXITCODE') {
    throw 'Deploy must sign in the ordinary console without raising an elevation child.'
}
$elevationRefusal = $deploy.IndexOf('run deploy-release.ps1 from an ordinary, non-elevated console')
$stagingCall = $deploy.IndexOf("'tools\stage-candidate.mjs'")
if ($elevationRefusal -lt 0 -or $stagingCall -lt 0 -or $elevationRefusal -gt $stagingCall) {
    throw 'Deploy must refuse an elevated parent before staging.'
}
$sourceGate = $deploy.IndexOf("'tools\check-invariants.mjs'")
if ($sourceGate -lt 0 -or $stagingCall -lt 0 -or $sourceGate -gt $stagingCall -or $deploy -notmatch '--release-source\s+\$Tag') {
    throw 'Deploy must prove the tagged update source before candidate staging.'
}
$installerQuestion = $deploy.IndexOf('Invoke-AgentBInstallerQuestion')
$tagPush = $deploy.IndexOf('git -C $repository push origin $Tag')
if ($installerQuestion -lt 0 -or $tagPush -lt 0 -or $installerQuestion -gt $tagPush -or
    $deploy -notmatch 'DEPLOY REFUSED:.+installer.+pinned' -or
    $deploy -notmatch 'INSTALLER ACCEPTANCE:') {
    throw 'Deploy must ask the staged installer-signature question and refuse a non-pinned payload before publication.'
}
if ($candidateState -notmatch 'function Invoke-AgentBInstallerQuestion' -or
    $candidateState -notmatch '\.WaitForExit\(\)' -or
    $candidateState -notmatch 'RedirectStandardOutput\s*=\s*\$true' -or
    $candidateState -notmatch 'RedirectStandardError\s*=\s*\$true' -or
    $deploy -notmatch 'Invoke-AgentBInstallerQuestion' -or
    $installerMatrix -notmatch 'Invoke-AgentBInstallerQuestion') {
    throw 'The deploy and its test-signed candidate must use one waited installer question; direct GUI output capture is not proof.'
}
$shortRun = $deploy.IndexOf('Invoke-AgentBShortReleaseRun')
if ($candidateState -notmatch 'function Invoke-AgentBShortReleaseRun' -or $shortRun -lt 0 -or $shortRun -gt $tagPush) {
    throw 'The signed-build short run must hold publication when it fails.'
}
foreach ($failure in @('candidate did not start', 'stand-in model did not answer')) {
    try {
        Invoke-AgentBShortReleaseRun -CandidateDirectory $repository -ExpectedCommit ('a' * 40) -Runner { @{ ExitCode = 1; Output = $failure } }
        throw "The short run published after: $failure"
    } catch {
        if ($_.Exception.Message -notmatch 'SHORT RUN REFUSED' -or $_.Exception.Message -notmatch [regex]::Escape($failure)) { throw }
    }
}
if ($deploy -notmatch 'Remove-MatchingStagedCandidate' -or $deploy -notmatch 'signing-report\.json') {
    throw 'Deploy does not report/recover a matching stale candidate or relay the signing identity.'
}
foreach ($required in @('ResumeStagedCandidate', 'Assert-RetainedStagedCandidate', 'RESUMED CANDIDATE')) {
    if ($deploy -notmatch [regex]::Escape($required)) { throw "Deploy cannot continue a retained staged candidate: missing $required." }
}
foreach ($required in @('function Assert-RetainedStagedCandidate', 'exe_sha256', 'setup_sha256', 'Get-FileHash', "Status -cne 'Valid'")) {
    if ($candidateState -notmatch [regex]::Escape($required)) { throw "Retained candidate validation is incomplete: missing $required." }
}
foreach ($required in @('candidate-final.json', 'Agent_b.exe', 'Agent_b-setup.exe', 'setup_sha256', 'setup_bytes', 'Get-AuthenticodeSignature', 'TimeStamperCertificate', 'DEPLOY REFUSED')) {
    if ($verify -notmatch [regex]::Escape($required)) { throw "Deploy verifier does not require $required." }
}
foreach ($required in @('-NoStart', '-TestMode', 'AUTOSTART (?:DISABLED|SKIPPED): -NoStart', '$verificationPassed', 'DEPLOY EVIDENCE RETAINED', '$TestUnsignedInstalledFile')) {
    if ($verify -notmatch [regex]::Escape($required)) { throw "Deploy verifier does not run its signed setup preflight with $required." }
}
if ($verify -match '\-TestMode\s+\-WhatIf') { throw 'Deploy verifier still makes its installed-file assertion impossible with -WhatIf.' }
foreach ($required in @('Agent_b.exe', 'Agent_b-setup.exe', 'Get-AgentBRuntimeSigningPolicy', 'PayloadOnly', 'BinaryOnly')) {
    if ($sign -notmatch [regex]::Escape($required)) { throw "Release signing policy does not include $required." }
}
if ($stage -notmatch 'manifest\.setup_sha256' -or $stage -notmatch 'manifest\.setup_bytes') { throw 'Candidate staging does not record the setup artifact.' }
foreach ($required in @('windowsPowerShellEnvironment', 'PSModulePath', 'System32", "WindowsPowerShell", "v1.0", "powershell.exe')) {
    if ($stage -notmatch [regex]::Escape($required)) { throw "Candidate staging does not preserve native Windows PowerShell host repair $required." }
}
if ($deploy.IndexOf('-PayloadOnly') -gt $deploy.IndexOf("--build `$Tag") -or
    $deploy.IndexOf("--build `$Tag") -gt $deploy.IndexOf('-BinaryOnly')) {
    throw 'Deploy must sign payload, then capture it, then sign the executables.'
}
foreach ($required in @('Get-AgentBRuntimeSigningPolicy', 'INSTALLED SIGNATURES', 'TimeStamperCertificate')) {
    if ($verify -notmatch [regex]::Escape($required)) { throw "Deploy verifier does not inspect installed payload rule $required." }
}

$fixture = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-deploy-gate-' + [Guid]::NewGuid().ToString('N'))
try {
    $null = New-Item -ItemType Directory -Path $fixture -Force
    [IO.File]::WriteAllBytes((Join-Path $fixture 'Agent_b.exe'), [byte[]](1, 2, 3))
    [IO.File]::WriteAllText((Join-Path $fixture 'candidate-final.json'), '{}', [Text.UTF8Encoding]::new($false))
    try {
        & (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\verify-deploy-candidate.ps1') -CandidateDirectory $fixture -ExpectedTag 'v9.9.9' -ExpectedCommit ('a' * 40)
        throw 'The verifier accepted a candidate with no setup executable.'
    } catch {
        if ($_.Exception.Message -notmatch 'required release artifact is missing:.*Agent_b-setup\.exe') { throw }
    }

    $identity = "agentb-release-identity:v9.9.9:$('a' * 40)"
    [IO.File]::WriteAllText((Join-Path $fixture 'Agent_b-setup.exe'), $identity, [Text.Encoding]::GetEncoding(28591))
    $exeSha = (Get-FileHash -LiteralPath (Join-Path $fixture 'Agent_b.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    $setupSha = (Get-FileHash -LiteralPath (Join-Path $fixture 'Agent_b-setup.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    $manifest = [ordered]@{ tag='v9.9.9'; commit=('a' * 40); dirty=$false; exe_sha256=$exeSha; setup_sha256=$setupSha; setup_bytes=(Get-Item (Join-Path $fixture 'Agent_b-setup.exe')).Length }
    [IO.File]::WriteAllText((Join-Path $fixture 'candidate-final.json'), ($manifest | ConvertTo-Json), [Text.UTF8Encoding]::new($false))
    try {
        & (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\verify-deploy-candidate.ps1') -CandidateDirectory $fixture -ExpectedTag 'v9.9.9' -ExpectedCommit ('a' * 40)
        throw 'The verifier accepted an unsigned setup executable.'
    } catch {
        if ($_.Exception.Message -notmatch 'setup Authenticode status is .*expected Valid.*setup has no Authenticode timestamp') { throw }
    }

    $stale = Join-Path $fixture 'v9.9.9'
    $null = New-Item -ItemType Directory -Path $stale
    [IO.File]::WriteAllBytes((Join-Path $stale 'Agent_b.exe'), [byte[]](1, 2, 3))
    [IO.File]::WriteAllBytes((Join-Path $stale 'Agent_b-setup.exe'), [byte[]](1, 2, 3))
    [IO.File]::WriteAllText((Join-Path $stale 'candidate-final.json'), '{"tag":"v9.9.9","commit":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}', [Text.UTF8Encoding]::new($false))
    Remove-MatchingStagedCandidate -Candidate $stale -CandidatesRoot $fixture -ExpectedTag 'v9.9.9'
    if (Test-Path -LiteralPath $stale) { throw 'A matching stale candidate was not removed for restaging.' }

    $foreign = Join-Path $fixture 'v9.9.8'
    $null = New-Item -ItemType Directory -Path $foreign
    [IO.File]::WriteAllText((Join-Path $foreign 'candidate-final.json'), '{"tag":"v9.9.7","commit":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"}', [Text.UTF8Encoding]::new($false))
    try {
        Remove-MatchingStagedCandidate -Candidate $foreign -CandidatesRoot $fixture -ExpectedTag 'v9.9.8'
        throw 'A mismatched stale candidate was removed.'
    } catch {
        if ($_.Exception.Message -notmatch 'does not identify itself as v9\.9\.8; it was retained') { throw }
    }
    if (-not (Test-Path -LiteralPath $foreign)) { throw 'A mismatched stale candidate was not retained.' }
} finally {
    if (Test-Path -LiteralPath $fixture) { Remove-TreeWithinAllowedRoots -Path $fixture -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'deploy-gate cleanup' }
}
Write-Host 'PASS: deploy signs in the ordinary console, refuses elevated staging, safely recovers matching stale candidates, and requires a signed setup matching the release tag and commit'
