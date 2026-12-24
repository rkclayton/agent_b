[CmdletBinding()]
param(
    [ValidateSet('long-packaged-chat-run', 'installer-matrix')][string]$Arm = '',
    [string]$ResultPath = '',
    [ValidateSet('', 'matrix-child', 'silent')][string]$FailureDiagnosticSelfTest = ''
)

$ErrorActionPreference = 'Stop'
$env:AGENTB_FIXTURE_TELEMETRY = '1'
$repository = [IO.Path]::GetFullPath((Split-Path -Parent $PSScriptRoot))
# the arms name packages relative to the repository: started from another folder, go found no module
Set-Location -LiteralPath $repository
$windowsPowerShell = Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe'
if ([string]::IsNullOrWhiteSpace($ResultPath)) { $ResultPath = Join-Path $repository "logs\evidence\apart-$Arm.json" }
$results = New-Object System.Collections.Generic.List[object]

function Invoke-ApartArm {
    param([string]$Name, [scriptblock]$Action)
    $started = [DateTime]::UtcNow; $tail = New-Object 'System.Collections.Generic.Queue[string]'
    $addTail = {
        param([string]$Line)
        $tail.Enqueue($Line)
        if ($tail.Count -gt 200) { $null = $tail.Dequeue() }
    }
    try {
        $previousErrorActionPreference = $ErrorActionPreference
        try {
            $ErrorActionPreference = 'Continue'
            & $Action 2>&1 | ForEach-Object { $line = [string]$_; Write-Host $line; & $addTail $line }
            $exitCode = $LASTEXITCODE
        } finally {
            $ErrorActionPreference = $previousErrorActionPreference
        }
    } catch {
        $exitCode = 1
        $line = [string]$_.Exception.Message
        Write-Host $line
        & $addTail $line
    }
    if ($Name -eq 'installer-matrix' -and $exitCode -ne 0 -and -not @($tail.ToArray() | Where-Object { $_ -match '^MATRIX FAILURE:' }).Count) {
        $outputTail = @($tail.ToArray() | Select-Object -Last 20)
        $diagnostic = "MATRIX FAILURE: stage=unknown; the script exited $exitCode without a diagnostic"
        Write-Host $diagnostic
        & $addTail $diagnostic
        if (-not $outputTail.Count) { $outputTail = @('(no output)') }
        foreach ($outputLine in $outputTail) {
            $line = "MATRIX OUTPUT: $outputLine"
            Write-Host $line
            & $addTail $line
        }
    }
    $results.Add([ordered]@{ name=$Name; exit_code=$exitCode; started_at=$started.ToString('o'); duration_ms=[long]([DateTime]::UtcNow-$started).TotalMilliseconds; output_tail=@($tail.ToArray()) })
}

if (-not [string]::IsNullOrWhiteSpace($FailureDiagnosticSelfTest)) {
    Invoke-ApartArm 'installer-matrix' {
        if ($FailureDiagnosticSelfTest -eq 'matrix-child') {
            & $windowsPowerShell -NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -File (Join-Path $repository 'tests\test-installer.ps1') -FailureDiagnosticChildPathSelfTest
        } else {
            & $windowsPowerShell -NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -Command 'exit 1'
        }
    }
    if (@($results | Where-Object { $_.exit_code -ne 0 }).Count) { exit 1 }
    exit 0
}

# These checks have time limits, so they run only on a machine nobody else is loading: the
# "after release" workflow. On the PC that makes the release their result says nothing.
if ($env:GITHUB_ACTIONS -ne 'true') { throw 'APART REFUSED: these checks run in the "after release" workflow, not on this PC. See: gh run list -w "after release"' }
if (-not $Arm) { throw 'APART REFUSED: name one check with -Arm.' }
$commit = ([string](& git -C $repository rev-parse HEAD)).Trim().ToLowerInvariant()
if ($LASTEXITCODE -ne 0 -or $commit -notmatch '^[0-9a-f]{40}$') { throw 'APART REFUSED: HEAD is unavailable.' }
# the workflow builds this commit in place and signs it for its own machine
$candidateState = Get-Content -Raw -LiteralPath (Join-Path $repository 'candidate-final.json') | ConvertFrom-Json
if ([string]$candidateState.commit -cne $commit) { throw "APART REFUSED: the build in $repository is not $commit." }
$dirty = ([string]([bool]$candidateState.dirty)).ToLowerInvariant()
$evidence = Join-Path (Split-Path -Parent $ResultPath) "apart-$Arm"

if ($Arm -eq 'long-packaged-chat-run') {
    Invoke-ApartArm $Arm {
        & $windowsPowerShell -NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -File (Join-Path $repository 'tests\test-chat-journeys.ps1') -SkipBuild -ExpectedCommit $commit -ExpectedDirty $dirty -EvidenceDirectory $evidence
    }
} else {
    Invoke-ApartArm $Arm {
        & $windowsPowerShell -NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -File (Join-Path $repository 'tests\test-installer.ps1') -UseExistingSignedCandidate -SkipWindowAcceptance -EvidenceDirectory $evidence
    }
}

$report = [ordered]@{ schema=1; tag=[string]$candidateState.tag; commit=$commit; created_at=[DateTime]::UtcNow.ToString('o'); results=@($results | ForEach-Object { $_ }) }
$null = New-Item -ItemType Directory -Force -Path (Split-Path -Parent $ResultPath)
[IO.File]::WriteAllText($ResultPath, ($report | ConvertTo-Json -Depth 6) + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
Write-Host "APART RESULT: $ResultPath"
if (@($results | Where-Object { $_.exit_code -ne 0 }).Count) { exit 1 }
exit 0
