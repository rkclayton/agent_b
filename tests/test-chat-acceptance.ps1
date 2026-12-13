[CmdletBinding()]
param(
    [switch]$RealModel,
    [string]$RealModelUrl,
    [string]$RealModelName,
    [string]$ReplayPath,
    [string]$ReplayApplicationDirectory,
    [string]$SeedDataDirectory,
    [string]$EvidenceDirectory,
    [string]$ExpectedCommit,
    [string]$ExpectedDirty,
    [switch]$SkipBuild,
    [switch]$ReplayOnly,
    [switch]$W6Only,
    [switch]$W7Only,
	[switch]$TwoRVOnly,
	[switch]$TwoU9Only,
	[switch]$CronOnly,
    [string]$Journey,
    [switch]$ExpectStableShell,
    [ValidateSet('true', 'false')]
    [string]$Headless = 'true'
)

$ErrorActionPreference = 'Stop'
$env:AGENTB_FIXTURE_TELEMETRY = '1'
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\removal-guard.ps1')
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\windows-tools.ps1')
$sourceRoot = Split-Path -Parent $PSScriptRoot
# v1.2.2/W3: the disposable root's name is read out in the transcript, and a
# GUID's hex letters are not all one width in IBM Plex Sans - one name wrapped a
# line where the next did not, and every capture below that line moved. Digits
# ARE one width in that font, so a digits-only name of fixed length renders the
# same width in every run while staying unique.
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-chat-acceptance-' + (Get-Date).ToString('yyyyMMddHHmmssfff') + (Get-Random -Minimum 100000 -Maximum 999999))
$application = Join-Path $testRoot 'Application\Agent_b'
$data = Join-Path $testRoot 'LocalAppData\Agent_b'
$workspace = Join-Path $testRoot 'ProgramData\Agent_b\workspace'
$startMenu = Join-Path $testRoot 'Start Menu\Programs'
$registry = 'HKCU:\Software\Agent_bChatAcceptance-' + [Guid]::NewGuid().ToString('N') + '\Agent_b'
$evidence = if (-not [string]::IsNullOrWhiteSpace($EvidenceDirectory)) {
    $EvidenceDirectory
} elseif (-not [string]::IsNullOrWhiteSpace($env:AGENTB_CHAT_ACCEPTANCE_EVIDENCE)) {
    $env:AGENTB_CHAT_ACCEPTANCE_EVIDENCE
} else {
    Join-Path $sourceRoot ('logs\evidence\2026-09-09-v0.18.0-playwright\candidate-' + [Guid]::NewGuid().ToString('N'))
}
$expectedCommit = $ExpectedCommit
if ([string]::IsNullOrWhiteSpace($expectedCommit)) {
    $expectedCommit = [string](& git -C $sourceRoot rev-parse HEAD 2>$null | Select-Object -First 1)
    if ([string]::IsNullOrWhiteSpace($expectedCommit)) { throw 'Could not resolve the source commit. Pass -ExpectedCommit when the source is not a git checkout.' }
    $expectedCommit = $expectedCommit.Trim()
}
$expectedDirty = $ExpectedDirty
if (-not [string]::IsNullOrWhiteSpace($expectedDirty) -and $expectedDirty -notin @('true', 'false')) {
    throw '-ExpectedDirty must be true or false when supplied.'
}
if ([string]::IsNullOrWhiteSpace($expectedDirty)) {
    $expectedDirty = if (@(& git -C $sourceRoot status --porcelain --untracked-files=normal).Count -gt 0) { 'true' } else { 'false' }
    if ($LASTEXITCODE -ne 0) { throw 'Could not resolve the source dirty state.' }
}

if (Test-Path -LiteralPath $evidence) {
    throw "EvidenceDirectory already exists: $evidence"
}

# Item 2er: each run proves it starts from nothing it did not create. The
# disposable root (and the Edge connection inside it) must not exist yet, and the
# host's CPU load is recorded beside the run's evidence for as long as it runs.
if (Test-Path -LiteralPath $testRoot) { throw "Disposable root already exists: $testRoot" }
$hostLoadPath = Join-Path $evidence 'host-load.json'
$hostLoad = Start-Job -ScriptBlock {
    param($path)
    $samples = New-Object System.Collections.Generic.List[object]
    while ($true) {
        try { $value = [Math]::Round((Get-Counter '\Processor(_Total)\% Processor Time' -SampleInterval 2 -MaxSamples 1).CounterSamples[0].CookedValue, 1) } catch { $value = $null }
        $samples.Add([ordered]@{ at = (Get-Date).ToString('o'); cpu_percent = $value })
        $null = New-Item -ItemType Directory -Force -Path (Split-Path -Parent $path)
        [IO.File]::WriteAllText($path, ($samples | ConvertTo-Json -Depth 3))
    }
} -ArgumentList $hostLoadPath

try {
    $seedProfile = ''
    if (-not [string]::IsNullOrWhiteSpace($SeedDataDirectory)) {
        $resolvedSeed = [IO.Path]::GetFullPath($SeedDataDirectory)
        $resolvedData = [IO.Path]::GetFullPath($data)
        if (-not (Test-Path -LiteralPath $resolvedSeed -PathType Container)) { throw "SeedDataDirectory does not exist: $resolvedSeed" }
        if ($resolvedSeed.Equals($resolvedData, [StringComparison]::OrdinalIgnoreCase)) { throw 'SeedDataDirectory must not be the disposable data directory.' }
        $null = New-Item -ItemType Directory -Force -Path $data
        Get-ChildItem -LiteralPath $resolvedSeed -Force | ForEach-Object {
            Copy-Item -LiteralPath $_.FullName -Destination $data -Recurse -Force
        }
        $seedConfig = Join-Path $resolvedSeed 'harness.json'
        if (Test-Path -LiteralPath $seedConfig) {
            $seedProfile = [string]((Get-Content -Raw -LiteralPath $seedConfig | ConvertFrom-Json).profiles.active)
        }
    }
    $installArguments = @{
        SourceDirectory = $sourceRoot
        ApplicationDirectory = $application
        DataDirectory = $data
        WorkspaceDirectory = $workspace
        StartMenuDirectory = $startMenu
        UninstallRegistryPath = $registry
        TestMode = $true
    }
    # The installer never builds (item 2eu). Without -SkipBuild the release
    # step's build runs here; with it, the source must already hold the exe and
    # its candidate-final.json.
    if (-not $SkipBuild) {
        & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -SourceDirectory $sourceRoot -SignForTest -TestSignatureWithoutTimestamp
        if ($LASTEXITCODE -ne 0) { throw "Candidate build failed with exit code $LASTEXITCODE." }
    }
    & (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\install-Agent_b.ps1') @installArguments
    if ($null -ne $LASTEXITCODE -and $LASTEXITCODE -ne 0) { throw "Disposable install failed with exit code $LASTEXITCODE." }

    if (-not $ReplayOnly) {
        $arguments = @(
            (Join-Path $PSScriptRoot 'chat-acceptance.mjs'),
            '--app', $application,
            '--data', $data,
            '--workspace', $workspace,
            '--evidence', $evidence,
            '--expected-commit', $expectedCommit,
            '--expected-dirty', $expectedDirty,
            '--headless', $Headless
        )
        if ($RealModel) {
            if ([string]::IsNullOrWhiteSpace($RealModelUrl) -or [string]::IsNullOrWhiteSpace($RealModelName)) {
                throw '-RealModel requires -RealModelUrl and -RealModelName.'
            }
            $arguments += @('--real-model-url', $RealModelUrl, '--real-model-name', $RealModelName)
        }
        if ($W6Only) { $arguments += @('--w6-only', 'true') }
        if ($W7Only) { $arguments += @('--w7-only', 'true') }
		if ($TwoRVOnly) { $arguments += @('--2rv-only', 'true') }
		if ($TwoU9Only) { $arguments += @('--2u9-only', 'true') }
		if ($CronOnly) { $arguments += @('--cron-only', 'true') }
		if (-not [string]::IsNullOrWhiteSpace($Journey)) { $arguments += @('--journey', $Journey) }
        if (-not [string]::IsNullOrWhiteSpace($seedProfile)) { $arguments += @('--seed-profile', $seedProfile) }
        & (Get-Command node.exe -ErrorAction Stop).Source @arguments
        if ($LASTEXITCODE -ne 0) { throw "Chat acceptance failed with exit code $LASTEXITCODE." }

    }
    if ($ReplayOnly -and [string]::IsNullOrWhiteSpace($ReplayPath)) { throw '-ReplayOnly requires -ReplayPath.' }
    if (-not [string]::IsNullOrWhiteSpace($ReplayPath)) {
        $replayArguments = @(
            (Join-Path $PSScriptRoot 'chat-replay-acceptance.mjs'),
            '--app', $(if ([string]::IsNullOrWhiteSpace($ReplayApplicationDirectory)) { $application } else { $ReplayApplicationDirectory }),
            '--data', $data,
            '--replay', $ReplayPath,
            '--evidence', $evidence
        )
        if ($ExpectStableShell) { $replayArguments += @('--expect-stable-shell', 'true') }
        & (Get-Command node.exe -ErrorAction Stop).Source @replayArguments
        if ($LASTEXITCODE -ne 0) { throw "Chat replay acceptance failed with exit code $LASTEXITCODE." }
    }
} finally {
    Stop-Job $hostLoad -ErrorAction SilentlyContinue
    Remove-Job $hostLoad -Force -ErrorAction SilentlyContinue
    if (Test-Path -LiteralPath $registry) { Remove-Item -LiteralPath $registry -Recurse -Force }
    # Item 2er: removal raced the disposable application's exit and left the root
    # behind on a loaded host; wait for every process that holds it to end: those
    # started from the root, and Edge, whose connection is inside the root.
    $rootPrefix = [IO.Path]::GetFullPath($testRoot) + '\'
    $holders = @(Get-CimInstance Win32_Process -ErrorAction SilentlyContinue | Where-Object {
        ($_.ExecutablePath -and $_.ExecutablePath.StartsWith($rootPrefix, [StringComparison]::OrdinalIgnoreCase)) -or
        ($_.CommandLine -and $_.CommandLine.IndexOf($rootPrefix.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase) -ge 0)
    } | ForEach-Object { Get-Process -Id $_.ProcessId -ErrorAction SilentlyContinue })
    foreach ($process in $holders) {
        if (-not $process.WaitForExit(20000)) { Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue; $null = $process.WaitForExit(10000) }
    }
    # Item 2wm: the run's journals are kept beside its evidence, so two runs can be compared event by event.
    if ((Test-Path -LiteralPath $evidence) -and (Test-Path -LiteralPath $data)) {
        Get-ChildItem -LiteralPath $data -Recurse -Filter '*.jsonl' -File | ForEach-Object {
            $target = Join-Path (Join-Path $evidence 'journals') $_.FullName.Substring($data.Length).TrimStart('\')
            $null = New-Item -ItemType Directory -Force -Path (Split-Path -Parent $target)
            Copy-Item -LiteralPath $_.FullName -Destination $target
        }
    }
    $resolvedTemp =[IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\') + '\'
    $resolvedTest = [IO.Path]::GetFullPath($testRoot)
    if ($resolvedTest.StartsWith($resolvedTemp, [StringComparison]::OrdinalIgnoreCase) -and
        (Split-Path -Leaf $resolvedTest) -like 'Agent_b-chat-acceptance-*' -and
        (Test-Path -LiteralPath $resolvedTest)) {
        Remove-TreeWithinAllowedRoots -Path $resolvedTest -AllowedRoots @($resolvedTemp) -Purpose 'chat-acceptance disposable-root cleanup'
    }
    if (Test-Path -LiteralPath $testRoot) { Write-Warning "Disposable root was not removed: $testRoot" }
    elseif (Test-Path -LiteralPath $evidence) { Set-Content -LiteralPath (Join-Path $evidence 'root-freshness.txt') -Value "root $testRoot did not exist before the run and was removed after it, with its Edge connection" }
}
