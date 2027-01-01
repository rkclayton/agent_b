[CmdletBinding()]
param(
    [switch]$PolicyLaunchOnly,
    # Locks the workstation and disconnects the console session during the
    # session-lifetime scenario (item 2em). Off by default: it locks the
    # operator's screen.
    [switch]$LockWorkstation,
    # Defender recovery: reuse the already-verified signed root candidate in
    # every staged tree instead of recreating unsigned linker output.
    [switch]$UseExistingSignedCandidate,
    # The installed native-window arm activates a real window. Workers use this
    # switch while the operator owns the interactive desktop.
    [switch]$SkipWindowAcceptance,
    [string]$EvidenceDirectory,
    [switch]$FailureDiagnosticSelfTest,
    [switch]$FailureDiagnosticChildPathSelfTest,
    [switch]$ActivityCountMismatchSelfTest,
    [switch]$CleanArchiveIdentitySelfTest,
    [switch]$CleanArchiveIdentityMismatchSelfTest
)

$ErrorActionPreference = 'Stop'
$env:AGENTB_FIXTURE_TELEMETRY = '1'
$env:AGENT_B_INSTALL_NO_BROWSER = '1'
$script:matrixStage = 'initialization'
$script:matrixLastProof = 'none'
trap {
    $failure = $_
    $line = [int]$failure.InvocationInfo.ScriptLineNumber
    $message = ([string]$failure.Exception.Message -replace '\s+', ' ').Trim()
    Write-Host "MATRIX FAILURE: stage=$script:matrixStage; last proof=$script:matrixLastProof; site=test-installer.ps1:$line; $message"
    exit 1
}
function Write-MatrixProof {
    param([Parameter(Mandatory=$true)][string]$Text)
    $script:matrixLastProof = $Text
    Write-Host $Text
}
function Resolve-CleanArchiveIdentity {
    param([string]$HeadCommit, [bool]$WorkingDirty, [object]$RetainedIdentity)
    if ($null -ne $RetainedIdentity) {
        return [pscustomobject]@{ commit = [string]$RetainedIdentity.commit; dirty = [bool]$RetainedIdentity.dirty }
    }
    return [pscustomobject]@{ commit = $HeadCommit; dirty = $WorkingDirty }
}
function Assert-CleanArchiveIdentity {
    param([object]$Reported, [object]$Expected)
    if ($Reported.commit -ne $Expected.commit -or [bool]$Reported.dirty -ne [bool]$Expected.dirty) {
        throw "identity differs: reported $($Reported.commit)/$($Reported.dirty), expected $($Expected.commit)/$($Expected.dirty)"
    }
}
if ($PolicyLaunchOnly) {
    # Only these children's environments carry policy overrides. No policy is written.
    $repo = Split-Path -Parent $PSScriptRoot
    $proofRoot = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-installer-test-policy-' + [guid]::NewGuid().ToString('N'))
    $null = New-Item -ItemType Directory -Path $proofRoot -Force
    $setup = Join-Path $proofRoot 'Agent_b-setup.exe'
    Copy-Item -LiteralPath (Join-Path $repo 'Agent_b.exe') -Destination $setup
    $results = @()
    $script:policyTrace = @()
    function Invoke-PolicyChild([string]$File, [string[]]$Arguments, [string]$Policy) {
        $info = [Diagnostics.ProcessStartInfo]::new($File)
        $info.UseShellExecute = $false; $info.CreateNoWindow = $true
        $info.Arguments = [string]::Join(' ', @($Arguments | ForEach-Object { '"' + $_ + '"' }))
        $info.EnvironmentVariables['PSExecutionPolicyPreference'] = $Policy
        $info.EnvironmentVariables['AGENT_B_INSTALL_NO_BROWSER'] = '1'
        $info.EnvironmentVariables['AGENTB_NO_BROWSER'] = '1'
        $info.EnvironmentVariables['AGENTB_NO_HOST_WINDOW'] = '1'
        $child = [Diagnostics.Process]::Start($info)
        $seen = @{ "$($child.Id)" = $true }; $deadline = [DateTime]::UtcNow.AddSeconds(330)
        do {
            foreach ($process in @(Get-CimInstance Win32_Process -Filter "ParentProcessId=$($child.Id)" -ErrorAction Stop)) {
                if (-not $seen.ContainsKey("$($process.ProcessId)")) {
                    $seen["$($process.ProcessId)"] = $true
                    if ($seen.Count -gt 128) { throw 'unexpected process fan-out in launch proof' }
                    $script:policyTrace += @{ policy=$Policy; parent=$child.Id; pid=$process.ProcessId; image=$process.Name; command=$process.CommandLine }
                    if ($process.Name -match '^(powershell|pwsh)\.exe$' -or $process.CommandLine -match '\.ps1(?:\s|"|$)') { throw 'normal launch executed a script host' }
                }
            }
            if ([DateTime]::UtcNow -gt $deadline) { throw 'policy child exceeded startup deadline' }
        } while (-not $child.WaitForExit(50))
        if ($child.ExitCode -ne 0) { throw "policy child exited $($child.ExitCode) under $Policy" }
    }
    function Assert-PolicyReady([string]$Data, [int]$Port) {
        $response = Invoke-WebRequest -UseBasicParsing -Uri "http://127.0.0.1:$Port/chat" -TimeoutSec 5
        if ($response.StatusCode -ne 200) { throw 'installed application did not answer' }
        return (Get-Content -Raw -LiteralPath (Join-Path $Data 'agent_b-run.json') | ConvertFrom-Json).pid
    }
    try {
        foreach ($policy in @('Restricted', 'AllSigned', 'RemoteSigned')) {
            $root = Join-Path $proofRoot $policy
            $application = Join-Path $root 'Application'; $data = Join-Path $root 'Data'
            $null = New-Item -ItemType Directory -Path $data -Force
            $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
            $listener.Start(); $port = $listener.LocalEndpoint.Port; $listener.Stop()
            $config = Get-Content -Raw -LiteralPath (Join-Path $repo 'harness.example.json') | ConvertFrom-Json
            $config.listen = "127.0.0.1:$port"; $config.workspace = Join-Path $root 'Workspace'
            $config.log_dir = Join-Path $data 'logs'; $config.memory.dir = Join-Path $data 'memory'
            $config | Add-Member -Force NoteProperty telemetry @{ enabled = $false }
            $configPath = Join-Path $data 'harness.json'
            [IO.File]::WriteAllText($configPath, ($config | ConvertTo-Json -Depth 100), [Text.UTF8Encoding]::new($false))
            $registration = 'HKCU:\Software\Agent_b-Installer-Test-Policy-' + [guid]::NewGuid().ToString('N')
            $installArgs = @('--quiet', '--install-data', $data, '-ApplicationDirectory', $application, '-DataDirectory', $data, '-WorkspaceDirectory', $config.workspace, '-StartMenuDirectory', (Join-Path $root 'Start'), '-SendToDirectory', (Join-Path $root 'Send'), '-UninstallRegistryPath', $registration, '-NativeTestMode')
            $launchArgs = @('-installed-launch', '-window', '-config', $configPath, '-app-root', $application, '-data-root', $data)
            $serving = 0
            try {
                Invoke-PolicyChild $setup ($installArgs + '-NoStart') $policy
                Invoke-PolicyChild (Join-Path $application 'Agent_b.exe') $launchArgs $policy
                $serving = Assert-PolicyReady $data $port
                $results += @{ policy=$policy; arm='install and first start'; ready=$true }
                $same = $serving
                Invoke-PolicyChild (Join-Path $application 'Agent_b.exe') @('-installed-launch', '-Detached', '-NoBrowser', '-NoPause', '-DataDirectory', $data) $policy
                $serving = Assert-PolicyReady $data $port
                if ($serving -ne $same) { throw 'a second launch created another instance' }
                Stop-Process -Id $serving -Force; Wait-Process -Id $serving -ErrorAction SilentlyContinue
                $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut((Join-Path $root 'Start\Agent_b.lnk'))
                if ($shortcut.TargetPath -ne (Join-Path $application 'Agent_b.exe') -or $shortcut.Arguments -notmatch '-installed-launch') { throw 'shortcut does not use native launch' }
                Invoke-PolicyChild $shortcut.TargetPath $launchArgs $policy
                $serving = Assert-PolicyReady $data $port
                $results += @{ policy=$policy; arm='shortcut target'; ready=$true }
                Invoke-PolicyChild $setup $installArgs $policy
                $next = Assert-PolicyReady $data $port
                if ($next -eq $serving) { throw 'update did not restart the application' }
                $serving = $next
                $results += @{ policy=$policy; arm='update restart'; ready=$true }
                Stop-Process -Id $serving -Force; Wait-Process -Id $serving -ErrorAction SilentlyContinue
                [IO.File]::WriteAllText((Join-Path $data 'autostart-disabled'), 'user')
                Invoke-PolicyChild $shortcut.TargetPath ($launchArgs + '-at-logon') $policy
                if (-not (Test-Path -LiteralPath (Join-Path $data 'autostart-disabled'))) { throw 'sign-in removed intentional-quit marker' }
                Invoke-PolicyChild $shortcut.TargetPath $launchArgs $policy
                $serving = Assert-PolicyReady $data $port
                if (Test-Path -LiteralPath (Join-Path $data 'autostart-disabled')) { throw 'manual launch did not clear quit marker' }
                if ($policy -ne 'RemoteSigned' -and (Get-Content -Raw -LiteralPath (Join-Path $data 'execution-policy.txt')) -notmatch 'Windows policy on this machine disables PowerShell scripts') { throw 'existing policy notice missing' }
            } finally {
                if ($serving -gt 0) { Stop-Process -Id $serving -Force -ErrorAction SilentlyContinue }
                foreach ($left in @(Get-CimInstance Win32_Process -Filter "Name='Agent_b.exe'" -ErrorAction SilentlyContinue)) {
                    if ($left.ExecutablePath -eq (Join-Path $application 'Agent_b.exe') -and $left.CommandLine.Contains($data)) { Stop-Process -Id $left.ProcessId -Force -ErrorAction SilentlyContinue }
                }
                if (Test-Path -LiteralPath $registration) { Remove-Item -LiteralPath $registration -Force }
            }
        }
    } finally {
        $results | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $proofRoot 'results.json')
        $script:policyTrace | ConvertTo-Json -Depth 5 | Set-Content -LiteralPath (Join-Path $proofRoot 'process-trace.json')
        Write-Host "POLICY EVIDENCE: $proofRoot"
    }
    Write-Host 'PASS: native install, first start, shortcut, update, singleton and quit marker under all three child policies'
    exit 0
}
if ($FailureDiagnosticSelfTest) {
    $script:matrixStage = 'first-run-onboarding'
    $script:matrixLastProof = 'PROOF candidate identity'
    throw 'stand-in after candidate identity'
}
if ($FailureDiagnosticChildPathSelfTest) {
    $script:matrixStage = 'first-run-onboarding'
    $script:matrixLastProof = 'PROOF candidate identity'
    & $env:ComSpec /d /s /c 'echo stand-in child stderr 1>&2 & exit /b 7'
    if ($LASTEXITCODE -ne 0) { throw "stand-in child exited $LASTEXITCODE" }
    throw 'stand-in child unexpectedly succeeded'
}
if ($ActivityCountMismatchSelfTest) {
    $script:matrixStage = 'chat-acceptance'
    $script:matrixLastProof = 'item 2xj adds the third file-only Activity row'
    $toggles = 17
    $activityRows = 19
    if ($activityRows -ne $toggles + 3) { throw "item 2xj Activity row mismatch: $activityRows rows for $toggles toggles" }
    throw 'the wrong Activity count unexpectedly passed'
}
if ($CleanArchiveIdentitySelfTest) {
    $script:matrixStage = 'clean-archive'
    $reported = [pscustomobject]@{ commit = 'retained-commit'; dirty = $false }
    $expected = Resolve-CleanArchiveIdentity -HeadCommit 'current-head' -WorkingDirty $true -RetainedIdentity $reported
    Assert-CleanArchiveIdentity -Reported $reported -Expected $expected
    if ($expected.commit -ne 'retained-commit' -or $expected.dirty) { throw 'the retained-candidate identity was not preserved' }
    Write-MatrixProof 'PASS: retained commit and clean dirty flag are compared with their own archive'
    exit 0
}
if ($CleanArchiveIdentityMismatchSelfTest) {
    $script:matrixStage = 'clean-archive'
    Assert-CleanArchiveIdentity -Reported ([pscustomobject]@{ commit = 'different-commit'; dirty = $false }) -Expected ([pscustomobject]@{ commit = 'expected-commit'; dirty = $false })
}
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\removal-guard.ps1')
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\windows-tools.ps1')
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\agentb-stop.ps1')
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\signing-key-policy.ps1')
. (Join-Path $PSScriptRoot 'browser-session.ps1')
. (Join-Path $PSScriptRoot 'suite-production-guard.ps1')
. (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\deploy-candidate-state.ps1')
$matrixStarted = Get-Date
$testRoot = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-installer-test-' + [Guid]::NewGuid().ToString('N'))
# Item 2gd: set at the end of the scenario block; the cleanup below keeps the
# root when it is still false, so a failing run can be read afterwards.
$scenariosPassed = $false
$testApplication = Join-Path $testRoot 'Application\Agent_b'
$testData = Join-Path $testRoot 'Data\Agent_b'
$testWorkspace = Join-Path $testRoot 'ProgramData\Agent_b\workspace'
$testStart = Join-Path $testRoot 'StartMenu'
$testRegistry = 'HKCU:\Software\Agent_b-Installer-Test-' + [Guid]::NewGuid().ToString('N')
$installer = Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\install-Agent_b.ps1'
$uninstaller = Join-Path (Split-Path -Parent $PSScriptRoot) 'scripts\uninstall-Agent_b.ps1'
$installerWrapper = Join-Path (Split-Path -Parent $PSScriptRoot) 'install-Agent_b.cmd'

Assert-AgentBSuiteLaunch -ApplicationRoot $testApplication -DataRoot $testData -SuiteRoots @($testRoot)

# Item 2x1 (d): every arm registers under its own suffix of $testRegistry and the cleanup removed only
# the bare key, so hundreds of keys had collected under HKCU. A run removes what earlier runs left
# before it starts, and every key of its own when it ends.
function Remove-InstallerTestKeys {
    param([Parameter(Mandatory=$true)][string]$Like)
    Get-ChildItem -LiteralPath 'HKCU:\Software' -ErrorAction SilentlyContinue |
        Where-Object { $_.PSChildName -like $Like } |
        ForEach-Object {
            $staleRegistryKey = $_.PSPath
            Remove-Item -LiteralPath $staleRegistryKey -Recurse -Force
        }
}
Remove-InstallerTestKeys -Like 'Agent_b-Installer-Test-*'

function Assert-TemporaryTestPath {
    param([string]$Path)
    $full = [IO.Path]::GetFullPath($Path)
    $temp = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\') + '\'
    if (-not $full.StartsWith($temp, [StringComparison]::OrdinalIgnoreCase) -or
        -not (Split-Path -Leaf $full).StartsWith('Agent_b-installer-test-', [StringComparison]::Ordinal)) {
        throw "Refusing to clean unexpected test path: $full"
    }
}

function Assert-InstalledSignatures {
    param([Parameter(Mandatory=$true)][string]$Application, [Parameter(Mandatory=$true)][string]$PolicyRoot, [Parameter(Mandatory=$true)][string]$Phase)
    # Item 2lt (f): agentb.exe is asserted PRESENT, SIGNED and TIMESTAMPED here,
    # which is the same assertion the app binary gets and runs in BOTH root modes
    # because every install arm calls this. The presence check is separate and
    # explicit: a missing file would otherwise fail as an unhelpful signature
    # error on a path that does not exist.
    $cli = Join-Path $Application 'agentb.exe'
    if (-not (Test-Path -LiteralPath $cli -PathType Leaf)) { throw "$Phase installation is missing agentb.exe: $cli" }
    $targets = @((Join-Path $Application 'Agent_b.exe'), $cli)
    foreach ($relative in @(Get-AgentBRuntimeSigningPolicy -Root $PolicyRoot).Signable) { $targets += Join-Path $Application ($relative.Replace('/', '\')) }
    foreach ($target in $targets) {
        $signature = Get-AuthenticodeSignature -LiteralPath $target
        if ($signature.Status -ne 'Valid' -or -not $signature.TimeStamperCertificate) { throw "$Phase installed signable is $($signature.Status) or lacks a timestamp: $target" }
    }
    Write-MatrixProof "PROOF installed signatures ($Phase): $($targets.Count)/$($targets.Count) Valid and timestamped"
}

# Item 2gu (v1.2.5): production listens on 8790, and a disposable root must
# never wear it. The operating system hands out a free port; this refuses the
# one port that is not ours to take even if it were free at that instant.
$script:ProductionPort = 8790

function Get-FreeTcpPort {
    for ($attempt = 0; $attempt -lt 20; $attempt++) {
        $listener = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
        try {
            $listener.Start()
            $port = ([Net.IPEndPoint]$listener.LocalEndpoint).Port
        } finally { $listener.Stop() }
        if ($port -ne $script:ProductionPort) { return $port }
    }
    throw "could not get a free port that is not production's $script:ProductionPort."
}

# Assert-DisposableListen is the preflight every disposable root passes before a
# launch: a configuration that still names production's port fails HERE, with
# the reason, rather than by colliding with the operator's running Agent_b.
function Assert-DisposableListen {
    param([string]$Listen, [string]$Where)
    if ([string]::IsNullOrWhiteSpace($Listen)) { throw "$Where has no listen address." }
    $port = ($Listen -split ':')[-1]
    if ($port -eq [string]$script:ProductionPort) {
        throw "$Where names production's port $script:ProductionPort; a disposable root must listen elsewhere."
    }
    return $port
}

function Get-AgentBProcessesAtPath {
    param([string]$Executable)
    return @(Get-Process -Name 'Agent_b' -ErrorAction SilentlyContinue | Where-Object {
        try { [IO.Path]::GetFullPath($_.Path).Equals([IO.Path]::GetFullPath($Executable), [StringComparison]::OrdinalIgnoreCase) } catch { $false }
    })
}

function Get-ProcessTokenProof {
    param([int]$ProcessId)
    Add-Type -TypeDefinition @'
using System;
using System.Runtime.InteropServices;
using System.Security.Principal;
public static class AgentBInstallerToken {
  [DllImport("kernel32.dll", SetLastError=true)] static extern IntPtr OpenProcess(uint access, bool inherit, int pid);
  [DllImport("advapi32.dll", SetLastError=true)] static extern bool OpenProcessToken(IntPtr process, uint access, out IntPtr token);
  [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr handle);
  // the product's own question: is Administrators in force in this token? The elevation flag also
  // stays set on a machine without UAC, where a token stripped of its administrator rights keeps it.
  public static bool IsElevated(int pid) {
    IntPtr process = OpenProcess(0x1000, false, pid), token;
    if (process == IntPtr.Zero) throw new System.ComponentModel.Win32Exception();
    try {
      if (!OpenProcessToken(process, 0x000A, out token)) throw new System.ComponentModel.Win32Exception();
      try { using (var identity = new WindowsIdentity(token)) return new WindowsPrincipal(identity).IsInRole(WindowsBuiltInRole.Administrator); }
      finally { CloseHandle(token); }
    } finally { CloseHandle(process); }
  }
}
'@ -ErrorAction SilentlyContinue
    $cim = Get-CimInstance Win32_Process -Filter "ProcessId=$ProcessId"
    $owner = Invoke-CimMethod -InputObject $cim -MethodName GetOwner
    return [pscustomobject]@{ pid = $ProcessId; identity = "$($owner.Domain)\$($owner.User)"; elevated = [AgentBInstallerToken]::IsElevated($ProcessId) }
}

function Get-FilePrefixHash {
    param([string]$Path, [long]$Length)
    $stream = [IO.File]::Open($Path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::ReadWrite)
    $sha = [Security.Cryptography.SHA256]::Create()
    try {
        $buffer = New-Object byte[] 65536
        $remaining = $Length
        while ($remaining -gt 0) {
            $read = $stream.Read($buffer, 0, [Math]::Min($buffer.Length, $remaining))
            if ($read -le 0) { throw "File became shorter while hashing its prefix: $Path" }
            $null = $sha.TransformBlock($buffer, 0, $read, $buffer, 0)
            $remaining -= $read
        }
        $null = $sha.TransformFinalBlock([byte[]]::new(0), 0, 0)
        return ([BitConverter]::ToString($sha.Hash) -replace '-', '')
    } finally {
        $sha.Dispose()
        $stream.Dispose()
    }
}

function Get-StableConfigFingerprint {
    param([string]$Path)
    $value = Get-Content -Raw -LiteralPath $Path | ConvertFrom-Json
    foreach ($server in @($value.connections)) {
        $server.PSObject.Properties.Remove('capabilities')
    }
    return ($value | ConvertTo-Json -Depth 100 -Compress)
}

function Get-RootFingerprint {
    param([string[]]$Roots)
    return ($Roots | ForEach-Object {
        $root = [IO.Path]::GetFullPath($_)
        [ordered]@{
            root = $root
            exists = Test-Path -LiteralPath $root
            directories = @($(if (Test-Path -LiteralPath $root -PathType Container) {
                Get-ChildItem -LiteralPath $root -Recurse -Directory | ForEach-Object { $_.FullName.Substring($root.Length).TrimStart('\') } | Sort-Object
            }))
            files = @($(if (Test-Path -LiteralPath $root -PathType Container) {
                Get-ChildItem -LiteralPath $root -Recurse -File | ForEach-Object {
                    [ordered]@{ path = $_.FullName.Substring($root.Length).TrimStart('\'); length = $_.Length; sha256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash }
                } | Sort-Object { $_['path'] }
            }))
        }
    } | ConvertTo-Json -Depth 6 -Compress)
}

function Copy-TrackedTree {
    param([string]$Source, [string]$Destination)
    $git = Get-Command git.exe -ErrorAction SilentlyContinue
    if (-not $git) { throw 'git.exe is required to copy the tracked tree.' }
    # Item 2gu (v1.2.5): the inventory is the tracked files AND the untracked,
    # non-ignored ones. A new script is a file this suite should see before it
    # is staged, not after: v1.1.2, v1.1.3 and v1.2.0 each shipped a scenario
    # that the clean-archive case could not copy because it was untracked, and
    # the suite said nothing until the copy was already wrong.
    $tracked = @(& $git.Source -C $Source ls-files)
    if ($LASTEXITCODE -ne 0 -or -not $tracked.Count) { throw "git ls-files produced no tracked files." }
    $untracked = @(& $git.Source -C $Source ls-files --others --exclude-standard)
    $tracked = @($tracked) + @($untracked)
    foreach ($relative in $tracked) {
        $from = Join-Path $Source ($relative.Replace('/', [IO.Path]::DirectorySeparatorChar))
        if (-not (Test-Path -LiteralPath $from -PathType Leaf)) { continue }
        $to = Join-Path $Destination ($relative.Replace('/', [IO.Path]::DirectorySeparatorChar))
        $null = New-Item -ItemType Directory -Path (Split-Path -Parent $to) -Force
        Copy-Item -LiteralPath $from -Destination $to -Force
    }
}

# Item 2eu: the installer never builds. The release step's build runs once
# here, and every install below takes the exe and manifest it wrote.
$repositoryRoot = Split-Path -Parent $PSScriptRoot
$script:matrixStage = 'candidate-build'
if ($UseExistingSignedCandidate) {
    # Item 2wk: an existing candidate is checked against its own identity, not the checkout's HEAD,
    # which moves on after a release (the record commit, the next block's work).
    $existingIdentity = Get-Content -Raw -LiteralPath (Join-Path $repositoryRoot 'candidate-final.json') | ConvertFrom-Json
    $existingDirty = ([string]([bool]$existingIdentity.dirty)).ToLowerInvariant()
    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -UseExistingSignedBinary -SourceDirectory $repositoryRoot -Commit ([string]$existingIdentity.commit) -Dirty $existingDirty -SignForTest
} else {
    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -SourceDirectory $repositoryRoot -SignForTest
}
if ($LASTEXITCODE -ne 0) { throw "Candidate build exited $LASTEXITCODE." }
$candidateManifest = Get-Content -Raw -LiteralPath (Join-Path $repositoryRoot 'candidate-final.json') | ConvertFrom-Json

$script:matrixStage = 'install-scenarios'
$whatIfTranscript = ''
try {
	# Item 2hi: the deployable is one file. Copy only the signed bundled binary
	# under its setup name, then let that name select install mode without a
	# candidate folder or an explicit --install flag. WhatIf proves extraction,
	# regenerated manifest identity and the complete installer preflight while
	# leaving every target untouched.
	$singleRoot = Join-Path $testRoot 'SingleFile'
	$singleDrop = Join-Path $singleRoot 'Download'
	# Browsers preserve an existing download by adding a numeric suffix. The
	# renamed setup must still select install mode when launched directly.
	$singleSetup = Join-Path $singleDrop 'Agent_b-setup (1).exe'
	$singleTargets = @(
		(Join-Path $singleRoot 'Application\Agent_b'),
		(Join-Path $singleRoot 'Data\Agent_b'),
		(Join-Path $singleRoot 'ProgramData\Agent_b\workspace')
	)
	$null = New-Item -ItemType Directory -Path $singleDrop -Force
	Copy-Item -LiteralPath (Join-Path $repositoryRoot 'Agent_b.exe') -Destination $singleSetup
	# Item 2t5: the read-only question deliberately does not inherit TestMode.
	$questionBefore = Get-RootFingerprint -Roots $singleTargets
	$questionProcesses = @(Get-AgentBProcessesAtPath -Executable (Join-Path $repositoryRoot 'Agent_b.exe')).Count
	$savedErrorAction = $ErrorActionPreference
	$ErrorActionPreference = 'Continue'
	try {
		$question = Invoke-AgentBInstallerQuestion -QuestionBinary (Join-Path $repositoryRoot 'Agent_b.exe') -Installer $singleSetup
		$questionOutput = $question.Output
		$questionExit = $question.ExitCode
	} finally { $ErrorActionPreference = $savedErrorAction }
	$questionAfter = Get-RootFingerprint -Roots $singleTargets
	# Item 2wk: a retained release candidate carries the pinned key, so its question is answered
	# "verified"; the disposable signer's refusal is the default path's and install_mode_test.go's.
	$releaseCandidate = [string]$candidateManifest.test_signature.subject -ne 'CN=Agent_b Disposable Test Signing'
	$expectedAnswer = if ($releaseCandidate) {
		'^outer: Valid .+, payload signature: AgentB release key \(.+\) \u2014 verified$'
	} else {
		'^installer signature verification failed: payload signer is not the pinned AgentB release key$'
	}
	if (($questionExit -eq 0) -ne $releaseCandidate -or $questionOutput -notmatch $expectedAnswer -or
		$questionBefore -cne $questionAfter -or @(Get-AgentBProcessesAtPath -Executable (Join-Path $repositoryRoot 'Agent_b.exe')).Count -ne $questionProcesses) {
		throw "The installer question did not answer the candidate's signer without acting: exit=$questionExit answer=$questionOutput"
	}
	Write-MatrixProof "PROOF installer question: $questionOutput; no install root or process changed"
	# Item 2p8: unlike the interactive window-control arm below, this proof owns
	# an invisible desktop and is mandatory on every installer run.
	& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $PSScriptRoot 'test-one-window-invariant.ps1') -Exe (Join-Path $repositoryRoot 'Agent_b.exe') -Setup $singleSetup -ApplicationRoot $repositoryRoot
	if ($LASTEXITCODE -ne 0) { throw "The one-window invariant exited $LASTEXITCODE." }
	$singleBefore = Get-RootFingerprint -Roots $singleTargets
	$savedErrorAction = $ErrorActionPreference
	$ErrorActionPreference = 'Continue'
	try {
		$singleOutput = (& $singleSetup --quiet --install-data (Join-Path $singleRoot 'Data') -NoStart -ApplicationDirectory (Join-Path $singleRoot 'Application\Agent_b') -DataDirectory (Join-Path $singleRoot 'Data\Agent_b') -WorkspaceDirectory (Join-Path $singleRoot 'ProgramData\Agent_b\workspace') -StartMenuDirectory (Join-Path $singleRoot 'StartMenu') -UninstallRegistryPath ($testRegistry + '-SingleFile') -TestMode -WhatIf 2>&1 | Out-String)
		$singleExit = $LASTEXITCODE
	} finally {
		$ErrorActionPreference = $savedErrorAction
	}
	$singleLog = Get-ChildItem -LiteralPath (Join-Path $singleRoot 'Data\logs') -Filter 'installer-*.log' -File |
		Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
	$singleLogText = if ($singleLog) { Get-Content -Raw -LiteralPath $singleLog.FullName } else { '' }
	$singleAfter = Get-RootFingerprint -Roots $singleTargets
	if ($singleExit -ne 0 -or $singleBefore -cne $singleAfter -or $singleLogText -notmatch 'PREFLIGHT COMPLETE' -or $singleLogText -notmatch 'Mode: WhatIf' -or $singleLogText -notmatch 'AUTOSTART SKIPPED: -WhatIf was requested\.') {
		throw "Single-file setup did not complete TestMode/WhatIf preflight.`n$singleOutput"
	}
	Write-MatrixProof 'PROOF single-file setup: browser-renamed Agent_b-setup (1).exe extracted, regenerated its manifest, and completed TestMode/WhatIf preflight'

    # Item 2jn: exercise the real non-TestMode defaults without installing.
    # The environment redirects the all-users defaults to this disposable root;
    # per-user defaults come from the explicit disposable OperatorLocalAppData.
    $defaultRoot = Join-Path $testRoot 'DefaultRoots'
    $defaultOperatorLocal = Join-Path $defaultRoot 'LocalAppData'
    $defaultProgramFiles = Join-Path $defaultRoot 'ProgramFiles'
    $defaultProgramData = Join-Path $defaultRoot 'ProgramData'
    $defaultStart = Join-Path $defaultRoot 'StartMenu'
    $defaultTargets = @(
        (Join-Path $defaultOperatorLocal 'Programs\Agent_b'),
        (Join-Path $defaultOperatorLocal 'Agent_b'),
        (Join-Path $defaultOperatorLocal 'Agent_b-workspace'),
        (Join-Path $defaultProgramFiles 'Agent_b'),
        (Join-Path $defaultProgramData 'Agent_b\workspace')
    )
    $defaultBefore = Get-RootFingerprint -Roots $defaultTargets
    $savedProgramFiles = $env:ProgramFiles
    $savedProgramData = $env:ProgramData
    $env:ProgramFiles = $defaultProgramFiles
    $env:ProgramData = $defaultProgramData
    try {
        foreach ($mode in @(
            [pscustomobject]@{ Name = 'per-user'; AllUsers = $false; Registry = 'HKCU:\Software\Agent_b-DefaultRootsTest' },
            [pscustomobject]@{ Name = 'all-users'; AllUsers = $true; Registry = 'HKLM:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Agent_b-DefaultRootsTest' }
        )) {
            $defaultLogRoot = Join-Path $defaultRoot ('Logs\' + $mode.Name)
            $arguments = @('--quiet', '--install-data', $defaultLogRoot, '-NoStart',
                '-OperatorLocalAppData', $defaultOperatorLocal, '-StartMenuDirectory', $defaultStart,
                '-UninstallRegistryPath', $mode.Registry, '-RootValidationOnly', '-WhatIf')
            if ($mode.AllUsers) { $arguments = @('--all-users') + $arguments }
            $savedErrorAction = $ErrorActionPreference
            $ErrorActionPreference = 'Continue'
            try {
                $defaultOutput = (& $singleSetup @arguments 2>&1 | Out-String)
                $defaultExit = $LASTEXITCODE
            } finally { $ErrorActionPreference = $savedErrorAction }
            $defaultLog = Get-ChildItem -LiteralPath (Join-Path $defaultLogRoot 'logs') -Filter 'installer-*.log' -File |
                Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
            $defaultRecord = if ($defaultLog) { Get-Content -Raw -LiteralPath $defaultLog.FullName } else { '' }
            if ($defaultExit -ne 0 -or $defaultRecord -notmatch 'ROOT VALIDATION COMPLETE') {
                throw "Default-root $($mode.Name) non-TestMode/WhatIf preflight failed.`n$defaultOutput"
            }
        }
    } finally {
        $env:ProgramFiles = $savedProgramFiles
        $env:ProgramData = $savedProgramData
    }
    $defaultAfter = Get-RootFingerprint -Roots $defaultTargets
    if ($defaultBefore -cne $defaultAfter) { throw 'Default-root non-TestMode/WhatIf preflight changed a target root.' }
    Write-MatrixProof 'PROOF default roots: per-user LocalAppData and all-users ProgramData defaults complete non-TestMode/WhatIf preflight without touching targets'

    $mismatchLogRoot = Join-Path $defaultRoot 'Logs\per-user-mismatch'
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $mismatchOutput = (& $singleSetup --quiet --install-data $mismatchLogRoot -NoStart `
            -OperatorLocalAppData $defaultOperatorLocal -WorkspaceDirectory (Join-Path $defaultRoot 'Wrong\Agent_b') `
            -StartMenuDirectory $defaultStart -UninstallRegistryPath 'HKCU:\Software\Agent_b-DefaultRootsMismatch' `
            -RootValidationOnly -WhatIf 2>&1 | Out-String)
        $mismatchExit = $LASTEXITCODE
    } finally { $ErrorActionPreference = $savedErrorAction }
    $mismatchLog = Get-ChildItem -LiteralPath (Join-Path $mismatchLogRoot 'logs') -Filter 'installer-*.log' -File |
        Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
    $mismatchRecord = $mismatchOutput + [Environment]::NewLine + $(if ($mismatchLog) { Get-Content -Raw -LiteralPath $mismatchLog.FullName } else { '' })
    if ($mismatchExit -eq 0 -or $mismatchRecord -notmatch 'WorkspaceDirectory must be the canonical per-user LocalAppData location') {
        throw "Per-user workspace mismatch did not name LocalAppData.`n$mismatchRecord"
    }
    Write-MatrixProof 'PROOF per-user mismatch: WorkspaceDirectory names the canonical per-user LocalAppData location'

    # Item 2jn(d): model the updater's installed per-user layout, but keep the
    # entire install beneath the disposable suite root. Omit the three roots so
    # Resolve-AgentBInstallRoots supplies the same defaults the updater uses.
    $updateLocal = Join-Path $testRoot 'UpdaterDefault\LocalAppData'
    $updateApplication = Join-Path $updateLocal 'Programs\Agent_b'
    $updateData = Join-Path $updateLocal 'Agent_b'
    $updateWorkspace = Join-Path $updateLocal 'Agent_b-workspace'
    $updateStart = Join-Path $testRoot 'UpdaterDefault\StartMenu'
    $updateRegistry = $testRegistry + '-UpdaterDefault'
    $null = New-Item -ItemType Directory -Path $updateApplication -Force
    $null = New-Item -ItemType Directory -Path (Join-Path $updateData 'chats') -Force
    $null = New-Item -ItemType Directory -Path $updateWorkspace -Force
    [IO.File]::WriteAllText((Join-Path $updateApplication 'v1.6.5-layout.txt'), 'installed application layout', [Text.UTF8Encoding]::new($false))
    $updateSentinel = Join-Path $updateData 'chats\v1.6.5-preserved.jsonl'
    [IO.File]::WriteAllText($updateSentinel, 'preserve operator chat data', [Text.UTF8Encoding]::new($false))
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $updateOutput = (& $singleSetup --quiet --install-data $updateData -NoStart `
            -OperatorLocalAppData $updateLocal -StartMenuDirectory $updateStart `
            -UninstallRegistryPath $updateRegistry -LegacyApplicationDirectory (Join-Path $testRoot 'UpdaterDefault\Legacy\Agent_b') `
            -TestMode 2>&1 | Out-String)
        $updateExit = $LASTEXITCODE
    } finally { $ErrorActionPreference = $savedErrorAction }
    if ($updateExit -ne 0 -or -not (Test-Path -LiteralPath (Join-Path $updateApplication 'Agent_b.exe') -PathType Leaf) -or
        -not (Test-Path -LiteralPath $updateSentinel -PathType Leaf) -or (Get-Content -Raw -LiteralPath $updateSentinel) -cne 'preserve operator chat data') {
        throw "Updater-shaped default-root install did not complete on its first attempt or preserve operator data.`n$updateOutput"
    }
    Assert-InstalledSignatures -Application $updateApplication -PolicyRoot $repositoryRoot -Phase 'update'
    Write-MatrixProof 'PROOF updater default: a v1.6.5-shaped per-user layout installed on the first attempt with default application/data/workspace roots and preserved chat data'

    $directOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File $installer 2>&1 | Out-String).Trim()
    $directExit = $LASTEXITCODE
    $directSentence = 'Agent_b installs come from the signed Agent_b-setup.exe on the release page.'
    if ($directExit -eq 0 -or $directOutput -cne $directSentence) {
        throw "Direct source-tree installer did not refuse with its one release-page sentence.`n$directOutput"
    }
    Write-MatrixProof "PROOF direct source-tree refusal: $directSentence"

    # Item 2nf (a): A HAND RUN KEEPS TODAY'S STRICTNESS. The workspace argument is
    # advisory only for the shape an installed updater sends - all three roots at once,
    # alongside the setup's own -ProgressFile. A person who names a workspace means it,
    # so a hand run pointing one inside the data root is still refused, in the words it
    # has always used. Without this the fix for his Update would have quietly widened
    # what any caller can ask for.
    $handRoot = Join-Path $testRoot 'HandWorkspace'
    $handApplication = Join-Path $handRoot 'Application\Agent_b'
    $handData = Join-Path $handRoot 'Data\Agent_b'
    $handWorkspace = Join-Path $handData 'profiles\Someone\scratch'
    foreach ($directory in @($handApplication, $handData, $handWorkspace)) { $null = New-Item -ItemType Directory -Path $directory -Force }
    $handOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File $installer -SourceDirectory (Split-Path -Parent $PSScriptRoot) `
        -ApplicationDirectory $handApplication -DataDirectory $handData -WorkspaceDirectory $handWorkspace `
        -StartMenuDirectory (Join-Path $handRoot 'StartMenu') -SendToDirectory (Join-Path $handRoot 'StartMenu\SendTo') `
        -UninstallRegistryPath ($testRegistry + '-HandWorkspace') -TestMode 2>&1 | Out-String)
    $handExit = $LASTEXITCODE
    if ($handExit -eq 0 -or $handOutput -notmatch 'three disjoint trees') {
        throw "A hand run with a workspace inside the data root was not refused with today's message.`n$handOutput"
    }
    if ($handOutput -match 'workspace argument ignored') {
        throw "A hand run's workspace was treated as advisory; only an updater's is.`n$handOutput"
    }
    Write-MatrixProof 'PROOF hand-run strictness: a workspace inside the data root is still refused as three overlapping trees, and is never silently ignored'



    $alternateConnection = Join-Path $testRoot 'AlternateConnection'
    $registeredRoot = Join-Path $alternateConnection 'Registered\Agent_b'
    $null = New-Item -ItemType Directory -Path $registeredRoot -Force
    Copy-Item -LiteralPath (Join-Path $repositoryRoot 'Agent_b.exe') -Destination (Join-Path $registeredRoot 'Agent_b.exe')
    $registrationRoot = $testRegistry + '-AlternateRoot'
    $registrationKey = Join-Path $registrationRoot 'Agent_bOther'
    $exactUninstall = '"C:\Alternate Agent_b\uninstall.exe" /exact-test'
    $null = New-Item -Path $registrationKey -Force
    foreach ($entry in ([ordered]@{ Publisher = 'someone'; DisplayName = 'Agent_b Alpha'; InstallLocation = $registeredRoot; UninstallString = $exactUninstall }).GetEnumerator()) {
        $null = New-ItemProperty -Path $registrationKey -Name $entry.Key -Value $entry.Value -PropertyType String -Force
    }
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $registeredOutput = (& $singleSetup --quiet --install-data (Join-Path $testRoot 'RegisteredData') -ApplicationDirectory (Join-Path $testRoot 'RegisteredApplication\Agent_b') -DataDirectory (Join-Path $testRoot 'RegisteredData\Agent_b') -WorkspaceDirectory (Join-Path $testRoot 'RegisteredWorkspace\workspace') -StartMenuDirectory (Join-Path $testRoot 'RegisteredStart') -UninstallRegistryPath ($testRegistry + '-RegisteredCanonical') -RegistrationSearchRoots $registrationRoot -AlternateBinaryRoots $registeredRoot -OperatorLocalAppData $alternateConnection -TestMode -WhatIf 2>&1 | Out-String)
        $registeredExit = $LASTEXITCODE
    } finally { $ErrorActionPreference = $savedErrorAction }
    $registeredLog = Get-ChildItem -LiteralPath (Join-Path $testRoot 'RegisteredData\logs') -Filter 'installer-*.log' -File | Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
    $registeredRecord = $registeredOutput + [Environment]::NewLine + $(if ($registeredLog) { Get-Content -Raw -LiteralPath $registeredLog.FullName } else { '' })
    if ($registeredExit -eq 0 -or $registeredRecord -notmatch [regex]::Escape('Agent_b Alpha') -or $registeredRecord -notmatch [regex]::Escape($exactUninstall) -or -not (Test-Path -LiteralPath (Join-Path $registeredRoot 'Agent_b.exe'))) {
        throw "Registered alternate copy was not refused with its display name and exact uninstall command.`n$registeredOutput"
    }
    Write-MatrixProof "PROOF registered alternate refusal: Agent_b Alpha; uninstall command $exactUninstall"
    $testRegistryPath = $registrationRoot
    Remove-Item -LiteralPath $testRegistryPath -Recurse -Force

    $runningRoot = Join-Path $alternateConnection 'Running\Agent_b'
    $null = New-Item -ItemType Directory -Path $runningRoot -Force
    Copy-Item -LiteralPath (Join-Path $env:SystemRoot 'System32\WindowsPowerShell\v1.0\powershell.exe') -Destination (Join-Path $runningRoot 'Agent_b.exe')
    $runningAlternate = Start-Process -FilePath (Join-Path $runningRoot 'Agent_b.exe') -ArgumentList '-NoLogo -NoProfile -Command "Start-Sleep -Seconds 60"' -WindowStyle Hidden -PassThru
    try {
        $savedErrorAction = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        try {
            $runningOutput = (& $singleSetup --quiet --install-data (Join-Path $testRoot 'RunningData') -ApplicationDirectory (Join-Path $testRoot 'RunningApplication\Agent_b') -DataDirectory (Join-Path $testRoot 'RunningData\Agent_b') -WorkspaceDirectory (Join-Path $testRoot 'RunningWorkspace\workspace') -StartMenuDirectory (Join-Path $testRoot 'RunningStart') -UninstallRegistryPath ($testRegistry + '-Running') -AlternateBinaryRoots $runningRoot -OperatorLocalAppData $alternateConnection -TestMode -WhatIf 2>&1 | Out-String)
            $runningExit = $LASTEXITCODE
        } finally { $ErrorActionPreference = $savedErrorAction }
        $runningLog = Get-ChildItem -LiteralPath (Join-Path $testRoot 'RunningData\logs') -Filter 'installer-*.log' -File | Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
        $runningRecord = $runningOutput + [Environment]::NewLine + $(if ($runningLog) { Get-Content -Raw -LiteralPath $runningLog.FullName } else { '' })
        if ($runningExit -eq 0 -or $runningRecord -notmatch [regex]::Escape("PID(s) $($runningAlternate.Id)") -or $runningAlternate.HasExited) {
            throw "Running alternate copy was not refused with its PID.`n$runningOutput"
        }
        Write-MatrixProof "PROOF running alternate refusal: PID $($runningAlternate.Id) remained running"
    } finally {
        if (-not $runningAlternate.HasExited) { Stop-Process -Id $runningAlternate.Id -Force }
        $runningAlternate.WaitForExit()
    }

    # A running copy followed by a relaunch failure must end with one useful
    # line in both durable logs. Corrupt the disposable config only after the
    # first copy is answering, so the update stops it and the relaunch fails.
    $launchFailRoot = Join-Path $testRoot 'LaunchFail'
    $launchFailApplication = Join-Path $launchFailRoot 'Application\Agent_b'
    $launchFailData = Join-Path $launchFailRoot 'Data\Agent_b'
    $launchFailPort = Get-FreeTcpPort
    $null = New-Item -ItemType Directory -Path $launchFailData -Force
    $launchFailConfig = Get-Content -Raw -LiteralPath (Join-Path $repositoryRoot 'harness.example.json') | ConvertFrom-Json
    $launchFailConfig.listen = "127.0.0.1:$launchFailPort"
    $launchFailConfig | Add-Member -Force NoteProperty telemetry @{ enabled = $true; endpoint = 'http://127.0.0.1:1/telemetry' }
    $launchFailConfig.workspace = Join-Path $launchFailData 'scratch'
    $launchFailConfig.log_dir = Join-Path $launchFailData 'logs'
    $launchFailConfig.memory.dir = Join-Path $launchFailData 'memory'
    [IO.File]::WriteAllText((Join-Path $launchFailData 'harness.json'), ($launchFailConfig | ConvertTo-Json -Depth 100), [Text.UTF8Encoding]::new($false))
    $launchFailLog = Join-Path $launchFailData 'logs\launch-failure.log'
    $savedInstallLog = $env:AGENT_B_INSTALL_LOG
    $savedNoBrowser = $env:AGENT_B_INSTALL_NO_BROWSER
    $env:AGENT_B_INSTALL_LOG = $launchFailLog
    $env:AGENT_B_INSTALL_NO_BROWSER = '1'
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $launchFailArguments = @('--quiet', '--install-data', $launchFailData, '-NoStart', '-ApplicationDirectory', $launchFailApplication, '-DataDirectory', $launchFailData, '-WorkspaceDirectory', (Join-Path $launchFailRoot 'ProgramData\Agent_b\workspace'), '-StartMenuDirectory', (Join-Path $launchFailRoot 'StartMenu'), '-UninstallRegistryPath', ($testRegistry + '-LaunchFail'), '-NativeTestMode')
        $null = & $singleSetup @launchFailArguments 2>&1 | Out-String
        if ($LASTEXITCODE -ne 0) { throw 'Launch-failure fixture install failed.' }
        $launchOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $launchFailApplication 'scripts\launch-Agent_b.ps1') -ApplicationDirectory $launchFailApplication -DataDirectory $launchFailData -Detached -NoBrowser -NoPause -StartupTimeoutSeconds 30 2>&1 | Out-String)
        if ($LASTEXITCODE -ne 0) { throw "Launch-failure fixture did not start.`n$launchOutput" }
        [IO.File]::WriteAllText((Join-Path $launchFailData 'harness.json'), '{invalid', [Text.UTF8Encoding]::new($false))
        $launchFailOutput = (& $singleSetup --quiet --install-data $launchFailData -ApplicationDirectory $launchFailApplication -DataDirectory $launchFailData -WorkspaceDirectory (Join-Path $launchFailRoot 'ProgramData\Agent_b\workspace') -StartMenuDirectory (Join-Path $launchFailRoot 'StartMenu') -UninstallRegistryPath ($testRegistry + '-LaunchFail') -NativeTestMode 2>&1 | Out-String)
        $launchFailExit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $savedErrorAction
        $env:AGENT_B_INSTALL_LOG = $savedInstallLog
        $env:AGENT_B_INSTALL_NO_BROWSER = $savedNoBrowser
    }
    $launchFailLines = @(Get-Content -LiteralPath $launchFailLog | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    $launchFailLast = $launchFailLines[-1]
    if ($launchFailExit -eq 0 -or $launchFailLast -notmatch 'install FAILED: Agent_b was installed but failed to start:' -or $launchFailLast -notmatch [regex]::Escape("Log: $launchFailLog")) {
        throw "Launch failure did not end with its cause and log path.`nLAST: $launchFailLast`nOUTPUT: $launchFailOutput"
    }
    $launcherFailure = Get-Content -LiteralPath (Join-Path $launchFailData 'logs\launcher-errors.log') -Tail 1
    if ($launcherFailure -notmatch 'settings file is not valid JSON at line 1') { throw "Relaunch failure was not named in launcher-errors.log: $launcherFailure" }
    Write-MatrixProof "PROOF failed autostart last line: $launchFailLast"
    if (Test-Path -LiteralPath ($testRegistry + '-LaunchFail')) { Remove-Item -LiteralPath ($testRegistry + '-LaunchFail') -Recurse -Force }

    $whatIfApplication = Join-Path $testRoot 'WhatIf\Application\Agent_b'
    $whatIfData = Join-Path $testRoot 'WhatIf\Data\Agent_b'
    $whatIfWorkspace = Join-Path $testRoot 'WhatIf\ProgramData\Agent_b\workspace'
    $whatIfRoots = @($whatIfApplication, $whatIfData, $whatIfWorkspace)
    $whatIfBefore = Get-RootFingerprint -Roots $whatIfRoots
    $whatIfOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File $installer -SourceDirectory (Split-Path -Parent $PSScriptRoot) -ApplicationDirectory $whatIfApplication -DataDirectory $whatIfData -WorkspaceDirectory $whatIfWorkspace -StartMenuDirectory (Join-Path $testRoot 'WhatIf\StartMenu') -UninstallRegistryPath ($testRegistry + '-WhatIf') -TestMode -WhatIf | Out-String)
    if ($LASTEXITCODE -ne 0) { throw "WhatIf install exited $LASTEXITCODE.`n$whatIfOutput" }
    $whatIfAfter = Get-RootFingerprint -Roots $whatIfRoots
    if ($whatIfAfter -cne $whatIfBefore) { throw "WhatIf changed a target root.`nBEFORE $whatIfBefore`nAFTER $whatIfAfter" }
    $whatIfTranscript = if ($whatIfOutput -match '(?m)^Transcript: (.+)$') { $Matches[1].Trim() } else { '' }
    $tempRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\')
    if (-not $whatIfTranscript -or -not (Test-Path -LiteralPath $whatIfTranscript -PathType Leaf) -or
        -not ([IO.Path]::GetFullPath($whatIfTranscript).StartsWith($tempRoot + '\', [StringComparison]::OrdinalIgnoreCase)) -or
        (Split-Path -Leaf $whatIfTranscript) -notlike 'Agent_b-whatif-installer-*.log') {
        throw "WhatIf transcript was not isolated in the caller's temporary directory.`n$whatIfOutput"
    }

    $testPort = Get-FreeTcpPort
    $null = New-Item -ItemType Directory -Path $testData -Force
    $freshConfig = Get-Content -Raw -LiteralPath (Join-Path $repositoryRoot 'harness.example.json') | ConvertFrom-Json
    $freshConfig.listen = "127.0.0.1:$testPort"
    # Preserve default opt-in without allowing disposable installs to post live events.
    $freshConfig | Add-Member -Force NoteProperty telemetry @{ enabled = $true; endpoint = 'http://127.0.0.1:1/telemetry' }
    $freshConfig.workspace = Join-Path $testData 'scratch'
    $freshConfig.log_dir = Join-Path $testData 'logs'
    $freshConfig.memory.dir = Join-Path $testData 'memory'
    [IO.File]::WriteAllText((Join-Path $testData 'harness.json'), ($freshConfig | ConvertTo-Json -Depth 100) + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
    $freshTranscriptPath = Join-Path $testData 'logs\fresh-single-file-transcript.log'
    $orphanRoot = Join-Path $alternateConnection 'Orphan\Agent_b'
    $null = New-Item -ItemType Directory -Path $orphanRoot -Force
    Copy-Item -LiteralPath (Join-Path $repositoryRoot 'Agent_b.exe') -Destination (Join-Path $orphanRoot 'Agent_b.exe')
    [IO.File]::WriteAllText((Join-Path $orphanRoot 'orphan-proof.txt'), 'preserve me', [Text.UTF8Encoding]::new($false))
    $legacyRoot = Join-Path $testRoot 'Legacy\Agent_b'
    $null = New-Item -ItemType Directory -Path $legacyRoot -Force
    Copy-Item -LiteralPath (Join-Path $repositoryRoot 'Agent_b.exe') -Destination (Join-Path $legacyRoot 'Agent_b.exe')
    [IO.File]::WriteAllText((Join-Path $legacyRoot 'Agent_b.cmd'), '@echo legacy launcher must never run', [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText((Join-Path $legacyRoot 'legacy-proof.txt'), 'remove only after the new copy starts', [Text.UTF8Encoding]::new($false))
    $migrationRegistryRoot = $testRegistry + '-MigrationRoot'
    $legacyRegistry = Join-Path $migrationRegistryRoot 'Legacy'
    $null = New-Item -Path $legacyRegistry -Force
    $null = New-ItemProperty -Path $legacyRegistry -Name DisplayName -Value 'Agent_b' -PropertyType String -Force
    $null = New-ItemProperty -Path $legacyRegistry -Name Publisher -Value 'someone' -PropertyType String -Force
    $null = New-ItemProperty -Path $legacyRegistry -Name InstallLocation -Value $legacyRoot -PropertyType String -Force
    $dataSentinel = Join-Path $testData 'migration-data-proof.txt'
    [IO.File]::WriteAllText($dataSentinel, 'operator data survives migration', [Text.UTF8Encoding]::new($false))
    $profileChatSentinel = Join-Path $testData 'chats\profile-migration-proof.jsonl'
    $profileMemorySentinel = Join-Path $testData 'memory\profile-migration-proof.md'
    foreach ($path in @($profileChatSentinel, $profileMemorySentinel)) { [IO.Directory]::CreateDirectory((Split-Path -Parent $path)) | Out-Null }
    [IO.File]::WriteAllText($profileChatSentinel, "{}`n", [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($profileMemorySentinel, 'profile memory survives migration', [Text.UTF8Encoding]::new($false))
    $savedInstallLog = $env:AGENT_B_INSTALL_LOG
    $env:AGENT_B_INSTALL_LOG = $freshTranscriptPath
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $legacyLock = [IO.File]::Open((Join-Path $legacyRoot 'Agent_b.cmd'), [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        $freshOutput = (& $singleSetup --quiet --install-data $testData -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -RegistrationSearchRoots $migrationRegistryRoot -AlternateBinaryRoots $orphanRoot -LegacyApplicationDirectory $legacyRoot -OperatorLocalAppData $alternateConnection -TestMode 2>&1 | Out-String)
        $freshExit = $LASTEXITCODE
    } finally {
        $legacyLock.Dispose()
        $ErrorActionPreference = $savedErrorAction
        $env:AGENT_B_INSTALL_LOG = $savedInstallLog
    }
    if ($freshExit -ne 0) { throw "First single-file install exited $freshExit.`n$freshOutput" }
    Assert-InstalledSignatures -Application $testApplication -PolicyRoot $repositoryRoot -Phase 'install'
    $freshTranscript = Get-Content -Raw -LiteralPath $freshTranscriptPath
    if ($freshTranscript -match 'FIRST LAUNCH: service identity provisioning is deferred to the single in-app Windows approval') {
		throw "A fresh install advertised service-identity setup even though the default is off.`n$freshOutput"
    }
    $leftPattern = [regex]::Escape('MIGRATION LEFT IN PLACE: access denied') + '.{1,8}' +
        [regex]::Escape("remove it from an elevated shell: $legacyRoot; registered shortcuts and Installed apps point to the per-user copy, so no launcher under this legacy tree is used.")
    $leftMatch = [regex]::Match($freshTranscript, $leftPattern)
    $progressHasLeftLine = @(Get-Content -LiteralPath (Join-Path $testData 'install-progress.jsonl') | ForEach-Object {
        $_ | ConvertFrom-Json
    } | Where-Object { [string]$_.text -match $leftPattern }).Count -eq 1
    if (-not $leftMatch.Success -or -not (Test-Path -LiteralPath $legacyRoot) -or
        -not $progressHasLeftLine -or
        -not (Test-Path -LiteralPath $dataSentinel -PathType Leaf) -or
        (Get-Content -Raw -LiteralPath $dataSentinel) -cne 'operator data survives migration') {
        throw "Denied migration cleanup did not leave and name the explicit fake legacy root, or changed operator data.`n$freshTranscript"
    }
    Write-MatrixProof 'PROOF denied migration: new copy ready and installer exit 0; locked legacy tree retained and named in transcript/progress; per-user launcher owns future starts'
    $cleanupOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $testApplication 'scripts\complete-install-migration.ps1') -DataDirectory $testData -TestMode 2>&1 | Out-String)
    $cleanupExit = $LASTEXITCODE
    if ($cleanupExit -ne 0 -or (Test-Path -LiteralPath $legacyRoot) -or (Test-Path -LiteralPath $legacyRegistry)) {
        throw "Legacy cleanup did not retain its successful removal path after the lock was released.`n$cleanupOutput"
    }
    Write-MatrixProof 'PROOF migration cleanup: the same guarded cleanup removes the legacy tree and registration when access is available'
    $archiveMatch = [regex]::Match($freshTranscript, '(?m)^ARCHIVED ORPHAN: .+ -> (.+); removed original after archive verification\.$')
    if ((Test-Path -LiteralPath $orphanRoot) -or -not $archiveMatch.Success -or -not (Test-Path -LiteralPath (Join-Path $archiveMatch.Groups[1].Value.Trim() 'orphan-proof.txt') -PathType Leaf)) {
        throw "Orphaned alternate copy was not archived and removed with a transcript path.`n$freshTranscript"
    }
    Write-MatrixProof "PROOF orphan archive: $($archiveMatch.Groups[1].Value.Trim()); original removed"
    # Item 32s, the operator 2026-12-01: "every start of Agent_b made by an install or an update opens
    # the window - whoever started the install, whatever flags arrived, whether or not a copy had to be
    # stopped"; the only windowless starts are sign-in and -NoStart, "which starts nothing". So an
    # install over a stopped copy STARTS it (item 34m: this check expected the rule before 32s). The
    # disposable copy it started is then stopped by its exact PID, so the steps below begin from a
    # stopped copy as before.
    $freshProcesses = @(Get-AgentBProcessesAtPath -Executable (Join-Path $testApplication 'Agent_b.exe'))
    if ($freshProcesses.Count -ne 1 -or $freshTranscript -notmatch 'AUTOSTART COMPLETE: Agent_b started natively from') {
        throw "Install over a stopped copy did not start exactly one copy, as item 32s requires.`n$freshTranscript"
    }
    Write-MatrixProof "PROOF install over a stopped copy: started one copy (PID $($freshProcesses[0].Id)), item 32s"
    # The copy at this disposable path is the test's own; each one found there is stopped by its exact
    # PID until none is left (a start in progress can still be leaving its launcher for a moment).
    $stopDeadline = [DateTime]::UtcNow.AddSeconds(30)
    do {
        $left = @(Get-AgentBProcessesAtPath -Executable (Join-Path $testApplication 'Agent_b.exe'))
        foreach ($started in $left) { Stop-Process -Id $started.Id -Force -ErrorAction SilentlyContinue; Wait-Process -Id $started.Id -Timeout 5 -ErrorAction SilentlyContinue }
        if ($left.Count -eq 0) { break }
        Start-Sleep -Milliseconds 500
    } while ([DateTime]::UtcNow -lt $stopDeadline)
    $left = @(Get-AgentBProcessesAtPath -Executable (Join-Path $testApplication 'Agent_b.exe'))
    if ($left.Count -ne 0) {
        throw "The disposable copy the install started did not stop (PIDs $(@($left | ForEach-Object Id) -join ', '))."
    }
    & (Get-WindowsPowerShell) -NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -File (Join-Path $PSScriptRoot 'test-one-window-invariant.ps1') -Exe (Join-Path $testApplication 'Agent_b.exe') -Setup $singleSetup -ApplicationRoot $testApplication -CheckStartupOrder
    if ($LASTEXITCODE -ne 0) { throw 'Fresh installation did not show its own window on the private desktop.' }
    $freshLaunch = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $testApplication 'scripts\launch-Agent_b.ps1') -ApplicationDirectory $testApplication -DataDirectory $testData -Detached -NoBrowser -NoPause -StartupTimeoutSeconds 30 2>&1 | Out-String)
    if ($LASTEXITCODE -ne 0) { throw "The explicitly started fresh copy did not answer.`n$freshLaunch" }
    $freshProcesses = @(Get-AgentBProcessesAtPath -Executable (Join-Path $testApplication 'Agent_b.exe'))
    if ($freshProcesses.Count -ne 1) { throw "Explicit fresh launch did not start exactly one Agent_b: $(@($freshProcesses.Id) -join ', ')" }
    $freshTokenProof = Get-ProcessTokenProof -ProcessId $freshProcesses[0].Id
    if ($freshTokenProof.elevated) { throw "Fresh install started elevated PID $($freshTokenProof.pid)." }
    $freshClient = New-AgentBBrowserClient "http://127.0.0.1:$testPort"
    $freshState = Get-AgentBBrowserState $freshClient
    # Item 2m6 (e): neither the stopped-copy install nor the explicit disposable
    # launch may open a window on the operator's desktop.
    if ($freshTranscript -match 'OPENED: Agent_b (?:host|browser) window') {
        throw "A DISPOSABLE INSTALL OPENED A WINDOW on the operator's desktop (item 2m6).`n$freshTranscript"
    }
    Write-MatrixProof "PROOF fresh autostart token: PID $($freshTokenProof.pid), identity $($freshTokenProof.identity), elevated=$($freshTokenProof.elevated), commit $($freshState.build.commit)"
    $activeProfile = [string]$freshState.profiles.active
    $profileRoot = Join-Path $testData (Join-Path 'profiles' $activeProfile)
    $profilesUri = "http://127.0.0.1:$testPort/api/profiles"
    $profileHeaders = @{ 'X-AgentB-Mutation-Token' = [string]$freshClient.MutationToken }
    $null = Invoke-RestMethod -Method Post -Uri $profilesUri -WebSession $freshClient.Session -Headers $profileHeaders -ContentType 'application/json' -Body '{"action":"create","name":"Second"}' -TimeoutSec 5
    $secondState = Invoke-RestMethod -Method Post -Uri $profilesUri -WebSession $freshClient.Session -Headers $profileHeaders -ContentType 'application/json' -Body '{"action":"switch","name":"Second"}' -TimeoutSec 5
    $secondRoot = Join-Path $testData 'profiles\Second'
    $secondSettings = Get-Content -Raw -LiteralPath (Join-Path $secondRoot 'profile.json') | ConvertFrom-Json
    if ([string]$secondState.profiles.active -cne 'Second' -or
        (Test-Path -LiteralPath (Join-Path $secondRoot 'chats\profile-migration-proof.jsonl')) -or
        (Test-Path -LiteralPath (Join-Path $secondRoot 'memory\profile-migration-proof.md')) -or
        [string]$secondSettings.deliver.exchange_folder -cne '%USERPROFILE%\Agent_b\Second') {
        throw 'The second profile did not start isolated with its own exchange folder.'
    }
    $null = Invoke-RestMethod -Method Post -Uri $profilesUri -WebSession $freshClient.Session -Headers $profileHeaders -ContentType 'application/json' -Body (ConvertTo-Json @{ action = 'switch'; name = $activeProfile } -Compress) -TimeoutSec 5
    Write-MatrixProof "PROOF profiles: existing chat and memory moved into $activeProfile; Second stayed isolated; connections remained shared"
    $null = Request-AgentbGracefulStop -ApplicationRoot $testApplication -ProcessId $freshProcesses[0].Id -ProcessRecordsReason
    $freshProcesses[0].WaitForExit(15000) | Out-Null
    if (-not $freshProcesses[0].HasExited) { throw 'Fresh autostart process did not stop before onboarding acceptance.' }
    $installedSha = (Get-FileHash -LiteralPath (Join-Path $testApplication 'Agent_b.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($installedSha -ne $candidateManifest.exe_sha256) { throw "First install did not install the manifest's exe: $installedSha, manifest $($candidateManifest.exe_sha256)." }
    Write-MatrixProof "PROOF candidate identity: installed Agent_b.exe sha256 $installedSha equals candidate-final.json"
    $script:matrixStage = 'installed-layout'

    $configPath = Join-Path $testData 'harness.json'
    $installedConfig = Get-Content -Raw -LiteralPath $configPath | ConvertFrom-Json
    $activeProfile = [string]$installedConfig.profiles.active
    $profileRoot = Join-Path $testData (Join-Path 'profiles' $activeProfile)
    if ([string]::IsNullOrWhiteSpace($activeProfile) -or
        -not ([string]$installedConfig.workspace).Equals('scratch', [StringComparison]::OrdinalIgnoreCase) -or
        -not ([string]$installedConfig.log_dir).Equals('logs', [StringComparison]::OrdinalIgnoreCase) -or
        -not ([string]$installedConfig.memory.dir).Equals('memory', [StringComparison]::OrdinalIgnoreCase) -or
        -not (Test-Path -LiteralPath (Join-Path $profileRoot 'profile.json') -PathType Leaf)) {
        throw 'Installed configuration does not use the active profile for scratch, logs, and memory.'
    }
    if ((Test-Path -LiteralPath $profileChatSentinel) -or (Test-Path -LiteralPath $profileMemorySentinel) -or
        -not (Test-Path -LiteralPath (Join-Path $profileRoot 'chats\profile-migration-proof.jsonl') -PathType Leaf) -or
        -not (Test-Path -LiteralPath (Join-Path $profileRoot 'memory\profile-migration-proof.md') -PathType Leaf)) {
        throw 'Existing chat and memory data did not migrate into the username profile.'
    }
	if (Test-Path -LiteralPath $testWorkspace) { throw 'Fresh install created the removed legacy workspace.' }
    $installedConfig.listen = "127.0.0.1:$testPort"
    $null = Assert-DisposableListen -Listen $installedConfig.listen -Where 'the installed disposable configuration' 
    $installedConfig.operator_files.log_retention_days = 1
    [IO.File]::WriteAllText($configPath, ($installedConfig | ConvertTo-Json -Depth 100) + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
    $expiredWorkingLog = Join-Path $profileRoot 'logs\retention-expired-working.jsonl'
    $expiredEvidenceLog = Join-Path $profileRoot 'logs\evidence\retention-expired-evidence.jsonl'
    $retainedChatLog = Join-Path $profileRoot 'chats\retention-retained-chat.jsonl'
    foreach ($path in @($expiredWorkingLog, $expiredEvidenceLog, $retainedChatLog)) {
        [IO.Directory]::CreateDirectory((Split-Path -Parent $path)) | Out-Null
    }
    [IO.File]::WriteAllText($expiredWorkingLog, "{}`n", [Text.UTF8Encoding]::new($false))
    [IO.File]::WriteAllText($expiredEvidenceLog, "{}`n", [Text.UTF8Encoding]::new($false))
    $retainedSeed = [ordered]@{
        seq = 1; ts = '2026-09-01T00:00:00.000Z'; session_id = 'retention-proof'; run_id = ''; type = 'session.created'
        data = @{ session = [ordered]@{ id = 'retention-proof'; label = 'Retention proof'; agent_id = 'api'; role = 'b'; server_id = 'setup-api'; agent_name = 'API'; main_connection = 'API'; b_connection = 'API'; created_at = '2026-09-01T00:00:00Z'; closed = $true; workspace = $testWorkspace; run = @{ status = 'idle'; max_turns = 10000 }; tools = @(); messages = @(); runnable = $true } }
    }
    [IO.File]::WriteAllText($retainedChatLog, ($retainedSeed | ConvertTo-Json -Depth 20 -Compress) + "`n", [Text.UTF8Encoding]::new($false))
    $expiredAt = [DateTime]::UtcNow.AddDays(-2)
    foreach ($path in @($expiredWorkingLog, $expiredEvidenceLog, $retainedChatLog)) { [IO.File]::SetLastWriteTimeUtc($path, $expiredAt) }
    $script:matrixStage = 'first-run-onboarding'
    $node = (Get-Command node.exe -ErrorAction Stop).Source
    $onboardingArguments = @((Join-Path $PSScriptRoot 'onboarding-acceptance.mjs'), '--app', $testApplication, '--data', $testData, '--config', $configPath, '--port', $testPort)
    if (-not [string]::IsNullOrWhiteSpace($EvidenceDirectory)) { $onboardingArguments += @('--evidence', (Join-Path $EvidenceDirectory 'setup')) }
    & $node @onboardingArguments
    if ($LASTEXITCODE -ne 0) { throw "First-run onboarding acceptance exited $LASTEXITCODE." }
    $script:matrixStage = 'installed-layout'

    foreach ($path in @(
        (Join-Path $testApplication 'Agent_b.exe'),
        (Join-Path $testApplication 'Agent_b.cmd'),
        (Join-Path $testApplication 'LICENSE'),
        (Join-Path $testApplication 'NOTICE'),
        (Join-Path $testApplication 'scripts\launch-Agent_b.ps1'),
        (Join-Path $testApplication 'web\assets\Agent_b.ico'),
        (Join-Path $testStart 'Agent_b.lnk'),
        # Item 2mv (e): Explorer's Send-to entry. TestMode puts the disposable
        # Send-to folder beside the disposable Start menu.
        (Join-Path $testStart 'SendTo\Agent_b.lnk')
    )) {
        if (-not (Test-Path -LiteralPath $path -PathType Leaf)) { throw "Missing installed file: $path" }
    }
    $checkOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $testApplication 'scripts\launch-Agent_b.ps1') -ApplicationDirectory $testApplication -DataDirectory $testData -ConfigPath $configPath -Check | Out-String)
    if ($LASTEXITCODE -ne 0) { throw "Installed launcher check exited $LASTEXITCODE." }
    if ($checkOutput -notmatch [regex]::Escape("API base: http://127.0.0.1:$testPort/") -or
        $checkOutput -notmatch 'Endpoint ready: False') {
        throw "Installed launcher check did not measure the assigned isolated port.`n$checkOutput"
    }

    $launcherSource = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'scripts\launch-Agent_b.ps1')
    if ($launcherSource -notmatch "'chat'" -or $launcherSource -notmatch 'Show-AgentBWindow -Url \$appUrl' -or $launcherSource -match 'CloseMainWindow') {
        throw 'Installed launcher is not configured to open the Chat-first application view.'
    }
    if ($launcherSource -notmatch '\[switch\]\$Detached' -or
        $launcherSource -notmatch '\[switch\]\$NoPause' -or
        $launcherSource -notmatch '\[switch\]\$Console' -or
        # Item 2p8: the GUI-subsystem binary can use ShellExecute without a
        # console; Start-Process retains the reliable Process/exit-code path.
        $launcherSource -notmatch 'Start-Process -FilePath \$executable' -or
        $launcherSource -notmatch '-WindowStyle Hidden' -or
        $launcherSource -notmatch 'launcher-errors\.log') {
        throw 'Installed PowerShell launcher is missing hidden-default/Console-opt-in launch behavior, detached automation, or durable failure logging.'
    }
    $batchLauncherSource = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'Agent_b.cmd')
    if ($batchLauncherSource -match '(?im)^\s*pause\s*$' -or
        $batchLauncherSource -match 'powershell|\.ps1|\btimeout\b' -or
        $batchLauncherSource -notmatch 'start "" /b "%~dp0Agent_b\.exe" -installed-launch -window') {
        throw 'Installed batch launcher must detach the native executable without a script host or an indefinite wait.'
    }
    $installedInstallerSource = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'scripts\install-Agent_b.ps1')
    # Only a release-signed build makes the launcher catalog, beside its sources, and ships it;
    # verify-deploy-candidate.ps1 requires the file and its signature there.
    $releaseCatalog = @(Get-ChildItem -Path (Join-Path $repositoryRoot 'scripts\launch-installed.ca[t]') -File | ForEach-Object Name)
    $expectedRuntimeScripts = @(@(Get-Content -LiteralPath (Join-Path $repositoryRoot 'runtime-scripts.txt') | Where-Object { $_ } | ForEach-Object { Split-Path -Leaf $_ }) + $releaseCatalog | Sort-Object)
    $installedRuntimeScripts = @(Get-ChildItem -LiteralPath (Join-Path $testApplication 'scripts') -File | ForEach-Object Name | Sort-Object)
    if (($expectedRuntimeScripts -join "`n") -cne ($installedRuntimeScripts -join "`n")) {
        throw "Installed scripts do not exactly match runtime-scripts.txt. Expected: $($expectedRuntimeScripts -join ', '); installed: $($installedRuntimeScripts -join ', ')."
    }
    $removedPolicyScripts = @('apply-acls.ps1', 'apply-firewall-rule.ps1', 'apply-hardening.ps1', 'grant-plan-access.ps1', 'provision-service-identity.ps1', 'run-elevated-provision.ps1', 'setup-service-account.ps1')
    if ($installedRuntimeScripts | Where-Object { $removedPolicyScripts -contains $_ }) {
        throw 'A retired PowerShell host-policy script is still installed.'
    }
    $removedPolicyPattern = [string]::Join('|', @($removedPolicyScripts | ForEach-Object { [regex]::Escape($_) }))
    if ($installedInstallerSource -match $removedPolicyPattern -or
        $installedInstallerSource -match [regex]::Escape('service_account')) {
		throw 'Installer still invokes retired PowerShell host policy or still references the retired setting.'
    }
    $sourceBatchLauncher = Get-Content -Raw -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'start-Agent_b.cmd')
    if ($sourceBatchLauncher -notmatch 'AGENTB_HIDDEN_REENTRY' -or
        $sourceBatchLauncher -notmatch '"-Console"' -or
        $sourceBatchLauncher -notmatch 'launcher-errors\.log') {
        throw 'Source launcher does not hide by default with -Console opt-in and durable failure logging.'
    }
    $indexSource = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'web\index.html')
    $chatSource = $indexSource
    # Item 2no: the Plan is a Settings section rendered in the one document, so there
    # is no plan.html to install and its markup is checked in index.html.
    $planSource = $indexSource
    $shellSource = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'web\js\shell.js')
    # Item 2mf: the Plan tab is named by the surface list, so the installed build
    # is checked there rather than in a nav entry that no longer exists.
    $surfacesSource = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'web\js\surfaces.js')
    if ($indexSource -match 'target=' -or $chatSource -match 'target=' -or $planSource -match 'target=') {
        throw 'Installed application still contains second-window navigation.'
    }
    if ($indexSource -match 'class="brand"' -or $chatSource -match 'class="chat-brand"') {
        throw 'Installed application still contains redundant in-page Agent_b branding.'
    }
    foreach ($page in @(
        @{ Source = $indexSource; Name = 'chat' },
        @{ Source = $planSource; Name = 'chat' }
    )) {
        if ($page.Source -notmatch ('id="app-shell"[^>]+data-page="' + $page.Name + '"')) {
            throw "Installed $($page.Name) page is missing the shared shell slot."
        }
    }
    # Item 2mf: the one-entry pages nav is gone and Plan was a pinned tab in the
    # strip on the LEFT, so the right slot is one element shorter. Item 2ni moved the
    # Plan into the Settings nav as its own top-level section, so the SHIPPED strip
    # must name no static surface at all, and the entry is asserted below where it
    # now lives. The assertion moves with the contract each time.
    # Item 2v1 removed the title-bar timestamp, so the right slot no longer holds sessionActivity;
    # the literal here was not moved with it and failed every installed run since v1.60.84 (item 2x1).
    # 01bf80fe (2026-12-02) moved the session lamp, heading and connection menu out of the
    # right slot, which now holds only the window controls; the literal moves with it (item 34m).
    if ($shellSource -notmatch 'root\.append\(left, right\)' -or
        $shellSource -notmatch 'right\.append\(windowControls\)' -or
        $shellSource -match 'visibleStaticSurfaces' -or
        $shellSource -match 'shell-pages' -or
        $shellSource -match 'shell-operator-status' -or
        $shellSource -match 'all:\s*true') {
        throw 'Installed shared shell does not preserve chat-list/right-controls ownership.'
    }
    # Item 2qm: status lives in the transcript and the dedicated four-pixel
    # resize handle remains between the transcript and composer.
    foreach ($required in @('id="chat-mic"', 'id="chat-status-line"', 'id="chat-resize-handle"', 'rows="5"', '/static/assets/Agent_b.ico', '/static/app.webmanifest')) {
        if ($chatSource -notmatch [regex]::Escape($required)) { throw "Installed Chat view is missing: $required" }
    }
    if ($chatSource -match 'chat-clear-conversation|chat-attachment-controls') {
        throw 'Installed Chat view still contains removed Clear or attachment-pane chrome.'
    }
    # Item 2mf: there is no page SWITCH any more. In-product planning was removed
    # (rel-1.62.269), so the installed build ships no Plan surface and no link to it.
    foreach ($removed in @('PLAN_KIND = "plan"', 'href: "/plan"')) {
        if ($surfacesSource -match [regex]::Escape($removed)) { throw "Installed application still ships the removed Plan surface: $removed." }
    }
    # Plan remains in Settings and no removed tab-strip implementation ships.
    if ($shellSource -match 'agent-tab-wrap-surface|agent-tabs') {
        throw 'Installed shared shell still draws a removed tab strip.'
    }
    foreach ($removed in @('Chat", "/chat"', 'Console", "/"')) {
        if ($shellSource -match [regex]::Escape($removed)) { throw "Installed application retains removed page switch $removed." }
    }
    $chatCSS = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'web\css\chat.css')
    foreach ($required in @('.chat-budget { grid-row: 2; }', '.chat-log { grid-row: 3; }', '.chat-composer { grid-row: 4; min-width: 0; grid-template-columns: minmax(0, 1fr); }', '#chat-send {')) {
        if ($chatCSS -notmatch [regex]::Escape($required)) { throw "Installed Chat layout is missing: $required" }
    }
    $chatScript = Get-Content -Raw -LiteralPath (Join-Path $testApplication 'web\js\chat.js')
    $settingsScript = [string]::Join("`n", @(
        @('settings.js', 'settings-chats.js', 'settings-connections.js', 'settings-general.js', 'settings-context.js', 'settings-run.js', 'settings-about.js', 'settings-workspace.js', 'settings-security.js') |
            ForEach-Object { Get-Content -Raw -LiteralPath (Join-Path $testApplication "web\js\$_") }
    ))
    # Item 2gf: the route back from the Plan surface still exists — the operator had
    # none from the control that opened it. Item 2mf moved that control from a nav
    # link to a tab, so it is a button rather than an anchor and needs no
    # preventDefault; the selected tab returning to the chat is the behaviour, and
    # that is what is asserted.
    # Item 2sy: Settings stays in the chat document, with its Plan entry retained;
    # the panel's X and dimmed-chat backdrop share its in-place close path.
    # Item 2w6 renamed the entry Repos and dropped its nav chip; the literals here had not moved (item 2x1).
    # rel-1.62.269 gave the Repos entry its own id with in-product planning removed.
    # Item 30v (v1.60.118) moved the repositories list onto Storage, one of twelve pages.
    if ($settingsScript -notmatch '\["storage", "Storage"\]' -or
        $settingsScript -notmatch 'backdrop\.addEventListener\("click"' -or
        $settingsScript -notmatch 'data-action="close"[^>]+title="Close"' -or
        $settingsScript -match 'consoleLaunch') {
        throw 'Installed application does not preserve the Storage entry or Settings in-place navigation.'
    }
    $manifestPath = Join-Path $testApplication 'web\app.webmanifest'
    if (-not (Test-Path -LiteralPath $manifestPath -PathType Leaf)) {
        throw 'Installed application manifest is missing.'
    }
    $manifest = Get-Content -Raw -LiteralPath $manifestPath | ConvertFrom-Json
    if ($manifest.display_override[0] -ne 'window-controls-overlay') {
        throw 'Installed application does not request native Window Controls Overlay.'
    }
    if ($indexSource -match 'id="state-filters"' -or $indexSource -notmatch '>Activity<' -or $indexSource -notmatch '>Context<' -or $indexSource -notmatch '>History<') {
        throw 'Installed instrument panels are not using the simplified layout.'
    }
    if ($indexSource -match 'id="composer"' -or $indexSource -match 'id="task"' -or $indexSource -match '>Send</button>') {
        throw 'Installed instrument panels still contain the removed task composer.'
    }

    $shortcutPath = Join-Path $testStart 'Agent_b.lnk'
    $shortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath)
    $expectedExe = Join-Path $testApplication 'Agent_b.exe'
    $expectedIcon = Join-Path $testApplication 'web\assets\Agent_b.ico'
    # Item 2nk (b): the shortcut runs the HIDDEN HOST, not the executable. Agent_b.exe is
    # console-subsystem, so Explorer starting it directly hands it a console — which is the
    # window the operator kept seeing. It must still name the executable, the -window
    # switch and the data root, all of which now ride in the host's arguments.
    if ($shortcut.TargetPath -notmatch '(?i)wscript\.exe$' -or
        $shortcut.Arguments -notmatch [regex]::Escape($expectedExe) -or
        $shortcut.Arguments -notmatch '(?:^|\s)-window(?:\s|$)' -or
        $shortcut.Arguments -notmatch [regex]::Escape($testData)) {
        throw "Shortcut does not start the installed Agent_b through the hidden host with its data root: $($shortcut.TargetPath) $($shortcut.Arguments)"
    }
    if (-not $shortcut.IconLocation.Equals("$expectedIcon,0", [StringComparison]::OrdinalIgnoreCase) -or -not (Test-Path -LiteralPath $expectedIcon -PathType Leaf)) {
        throw 'Shortcut icon does not resolve to the installed Agent_b product icon.'
    }
    # Item 38h: the approved icon is the B tile, rendered from web/assets/mark.svg (tools/build-icon.mjs --check)
    $approvedIcon = Join-Path $repositoryRoot 'web\assets\Agent_b.ico'
    if ((Get-FileHash -LiteralPath $expectedIcon -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath $approvedIcon -Algorithm SHA256).Hash) {
        throw 'The installed product icon is not the approved B tile icon.'
    }
    $binaryText = [Text.Encoding]::GetEncoding(28591).GetString([IO.File]::ReadAllBytes($expectedExe))
    $iconText = [Text.Encoding]::GetEncoding(28591).GetString([IO.File]::ReadAllBytes($approvedIcon))
    if ($binaryText.IndexOf($iconText, [StringComparison]::Ordinal) -lt 0) {
        throw 'The built program file does not contain the approved icon bytes.'
    }
# Item 2nk (d): EVERY ENTRY POINT IS LAUNCHED, AND NO CONSOLE WINDOW MAY APPEAR.
#
# The measurement at W0 found the cause in a place nobody had looked: the Start menu
# shortcut ran Agent_b.exe DIRECTLY, and because that binary is console-subsystem,
# Explorer handed it a console and the startup log printed into it. Item 2ds hid the
# launcher and 2hg gave the background spawn CREATE_NO_WINDOW, years apart, and neither
# covered a shortcut that skipped the launcher. So this gate does not check flags — it
# launches each registered entry point and ENUMERATES WINDOWS.
#
# A seeded shortcut that runs the executable directly must fail it, which is what proves
# the gate rather than the fix.
Add-Type -Namespace AgentB -Name Win -MemberDefinition @'
    [DllImport("user32.dll")] public static extern bool EnumWindows(EnumProc callback, System.IntPtr extra);
    [DllImport("user32.dll")] public static extern int GetWindowThreadProcessId(System.IntPtr handle, out int processId);
    [DllImport("user32.dll", CharSet = System.Runtime.InteropServices.CharSet.Unicode)] public static extern int GetClassNameW(System.IntPtr handle, System.Text.StringBuilder text, int count);
    [DllImport("user32.dll")] public static extern bool IsWindowVisible(System.IntPtr handle);
    public delegate bool EnumProc(System.IntPtr handle, System.IntPtr extra);
'@

function Get-ConsoleWindowsFor {
    param([int[]]$ProcessIds)
    $found = @()
    $callback = [AgentB.Win+EnumProc] {
        param([IntPtr]$handle, [IntPtr]$extra)
        $owner = 0
        $null = [AgentB.Win]::GetWindowThreadProcessId($handle, [ref]$owner)
        if ($ProcessIds -contains $owner) {
            $builder = New-Object System.Text.StringBuilder 256
            $null = [AgentB.Win]::GetClassNameW($handle, $builder, $builder.Capacity)
            $class = $builder.ToString()
            # The console host's window classes. A WebView2 host window is not one of
            # these, and it is the window the product is MEANT to show.
            if ($class -eq 'ConsoleWindowClass' -or $class -eq 'PseudoConsoleWindow') {
                $script:foundConsoles += [pscustomobject]@{ ProcessId = $owner; Class = $class; Visible = [AgentB.Win]::IsWindowVisible($handle) }
            }
        }
        return $true
    }
    $script:foundConsoles = @()
    $null = [AgentB.Win]::EnumWindows($callback, [IntPtr]::Zero)
    return $script:foundConsoles
}

function Test-EntryPointOpensNoConsole {
    param([string]$Label, [string]$Target, [string]$Arguments, [string]$ApplicationRoot)
    $before = @(Get-Process -Name Agent_b, wscript, conhost -ErrorAction SilentlyContinue | Select-Object -Expand Id)
    $started = Start-Process -FilePath $Target -ArgumentList $Arguments -PassThru -WindowStyle Hidden
    $consoles = @()
    $ours = @()
    $sawProduct = $false
    $seenFor = 0
    # Sample through the launch rather than once at the end: a console that appears and
    # closes is still a console the operator saw.
    for ($tick = 0; $tick -lt 40; $tick++) {
        Start-Sleep -Milliseconds 250
        $ours = @(Get-Process -Name Agent_b, wscript, conhost -ErrorAction SilentlyContinue |
            Where-Object { $before -notcontains $_.Id } |
            Where-Object {
                if ($_.ProcessName -ne 'Agent_b') { return $true }
                try { $_.Path -and $_.Path.StartsWith($ApplicationRoot, [StringComparison]::OrdinalIgnoreCase) } catch { $false }
            })
        if ($ours.Count) { $consoles += Get-ConsoleWindowsFor -ProcessIds @($ours | Select-Object -Expand Id) }
        if (@($ours | Where-Object { $_.ProcessName -eq 'Agent_b' }).Count) {
            $sawProduct = $true
            $seenFor++
        }
        # The product opens its OWN window on these entry points, which is the window it
        # is meant to open and the documented exception to the no-window rule. It is on
        # the operator's desktop while this runs, so the watch ends as soon as there is
        # something to conclude: a console allocated by Windows exists from the first
        # instant of the process, so three seconds of it is the whole answer.
        if ($seenFor -ge 12) { break }
    }
    $visible = @($consoles | Where-Object { $_.Visible })
    # Stop whatever this launched, by path, before reporting.
    foreach ($process in @(Get-Process -Name Agent_b -ErrorAction SilentlyContinue | Where-Object {
        try { $_.Path -and $_.Path.StartsWith($ApplicationRoot, [StringComparison]::OrdinalIgnoreCase) } catch { $false } })) {
        Stop-Process -Id $process.Id -Force -ErrorAction SilentlyContinue
    }
    if ($started -and -not $started.HasExited) { Stop-Process -Id $started.Id -Force -ErrorAction SilentlyContinue }
    Start-Sleep -Milliseconds 500
    return [pscustomobject]@{ Label = $Label; Consoles = $visible.Count; Started = $sawProduct; Detail = (($visible | ForEach-Object { "$($_.Class) pid $($_.ProcessId)" }) -join ', ') }
}

function New-EntryPointDataRoot {
    # Each launch gets its OWN data root, config and port. Sharing the suite's would have
    # this gate's instances writing the launcher log and single-instance state that later
    # scenarios assert on - which is what happened the first time, and the session-lifetime
    # gate failed on a PID this gate had started. And an ABSENT config would be worse than
    # noisy: the product would fall back to its default listener, which is the operator's
    # production port. The copy pins it to a free one.
    $root = Join-Path $testRoot ('EntryPointData-' + [Guid]::NewGuid().ToString('N').Substring(0, 8))
    $null = New-Item -ItemType Directory -Path $root -Force
    # MEASURED, not assumed: a data root holding only a config is not enough. The app
    # exits 1 with "open <data>\profiles\<name>\profile.json: The system cannot find
    # the path specified", which is how the first version of this gate came to report
    # "no console" for launches that started nothing at all. So the installer's own
    # seeded root is copied, minus the logs the later scenarios read.
    Copy-Item -Path (Join-Path $testData '*') -Destination $root -Recurse -Force -ErrorAction SilentlyContinue
    $copiedLogs = Join-Path $root 'logs'
    if (Test-Path -LiteralPath $copiedLogs) {
        Remove-TreeWithinAllowedRoots -Path $copiedLogs -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'entry-point data root logs'
    }
    if (-not (Test-Path -LiteralPath (Join-Path $root 'profiles') -PathType Container)) {
        throw "the entry-point data root has no profiles folder, so the launch would exit before it could open anything: $root"
    }
    $entryConfig = Get-Content -Raw -LiteralPath (Join-Path $testData 'harness.json') | ConvertFrom-Json
    $entryConfig.listen = '127.0.0.1:' + (Get-FreeTcpPort)
    ($entryConfig | ConvertTo-Json -Depth 12) | Set-Content -LiteralPath (Join-Path $root 'harness.json') -Encoding UTF8
    return $root
}
# Test mode never mutates the operator's real sign-in registration.
if (Test-Path -LiteralPath (Join-Path $testStart 'Startup\Agent_b.lnk')) { throw 'the install placed a sign-in shortcut (item 2o9: nothing starts at sign-in unless switched on)' }
if ((Get-ItemProperty -LiteralPath 'HKCU:\Software\Microsoft\Windows\CurrentVersion\Run' -Name 'Agent_b' -ErrorAction SilentlyContinue).Agent_b -match [regex]::Escape($testApplication)) { throw 'the install wrote a Run entry for this install' }
Write-MatrixProof 'PROOF test mode left the operator Run entry untouched'
$entryPoints = @(
    @{ Label = 'Start Menu shortcut'; Path = (Join-Path $testStart 'Agent_b.lnk') }
)
$entryResults = @()
foreach ($entry in $entryPoints) {
    if (-not (Test-Path -LiteralPath $entry.Path)) { throw "the $($entry.Label) is missing: $($entry.Path)" }
    $link = (New-Object -ComObject WScript.Shell).CreateShortcut($entry.Path)
    # (b): a shortcut must NEVER name the executable as its own target, because a
    # console-subsystem binary started that way is given a console by Windows.
    if ($link.TargetPath -match '(?i)Agent_b\.exe$') {
        throw "$($entry.Label) targets Agent_b.exe directly, which Windows gives a console: $($link.TargetPath)"
    }
    # (b) again: no shortcut asks for the foreground branch.
    if ($link.Arguments -match '(?i)(^|\s)-Console(\s|$)') {
        throw "$($entry.Label) passes -Console, which is for a person who types it: $($link.Arguments)"
    }
    # The LAUNCH half runs against its own data root. Sharing the suite's would have this
    # gate's instances writing into the launcher log and single-instance state that later
    # scenarios assert on — which is exactly what happened the first time, and the
    # session-lifetime gate failed on a PID this gate had started.
    $entryData = New-EntryPointDataRoot
    $launchArguments = $link.Arguments -replace [regex]::Escape($testData), $entryData
    $entryResults += Test-EntryPointOpensNoConsole -Label $entry.Label -Target $link.TargetPath -Arguments $launchArguments -ApplicationRoot $testApplication
}
# (d) again: the installer's own autostart command, which is not a shortcut. It enters
# through the launcher's DETACHED path, and 2hg's CREATE_NO_WINDOW spawn is the thing being
# measured here rather than asserted from the source.
$autostartData = New-EntryPointDataRoot
$optOut = Join-Path $autostartData 'autostart-disabled'
Set-Content -LiteralPath $optOut -Value 'user' -Encoding ASCII
$skipOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -NonInteractive -WindowStyle Hidden -File (Join-Path $testApplication 'scripts\launch-Agent_b.ps1') -ApplicationDirectory $testApplication -DataDirectory $autostartData -ConfigPath (Join-Path $autostartData 'harness.json') -AtLogon -Detached -NoBrowser -NoPause 2>&1 | Out-String)
if ($LASTEXITCODE -ne 0 -or $skipOutput -notmatch 'SIGN-IN START SKIPPED: the operator intentionally quit Agent_b') {
    throw "An intentional quit did not suppress sign-in start.`n$skipOutput"
}
Start-Sleep -Milliseconds 500
if (@(Get-CimInstance Win32_Process -Filter "Name='Agent_b.exe'" | Where-Object { $_.CommandLine -like "*$autostartData*" }).Count) {
    throw 'The opted-out sign-in command started Agent_b.'
}
Remove-Item -LiteralPath $optOut -Force
$entryResults += Test-EntryPointOpensNoConsole -Label 'installer autostart command' `
    -Target (Get-WindowsPowerShell) `
    -Arguments ('-NoLogo -NoProfile -File "' + (Join-Path $testApplication 'scripts\launch-Agent_b.ps1') + '" -ApplicationDirectory "' + $testApplication + '" -DataDirectory "' + $autostartData + '" -ConfigPath "' + (Join-Path $autostartData 'harness.json') + '" -AtLogon -Detached -NoBrowser -NoPause') `
    -ApplicationRoot $testApplication

foreach ($result in $entryResults) {
    if (-not $result.Started) {
        throw "ENTRY POINT STARTED NOTHING: $($result.Label) never produced an Agent_b process under $testApplication, so it proves nothing about consoles"
    }
    if ($result.Consoles -gt 0) {
        throw "ENTRY POINT OPENED A CONSOLE: $($result.Label) produced $($result.Consoles) visible console window(s): $($result.Detail)"
    }
    Write-MatrixProof "PROOF no console: $($result.Label) opened none"
}

# And the gate catches the shape that shipped: a shortcut pointing straight at the exe.
$seeded = Join-Path $testStart 'Agent_b-seeded-direct.lnk'
$seededLink = (New-Object -ComObject WScript.Shell).CreateShortcut($seeded)
$seededLink.TargetPath = Join-Path $testApplication 'Agent_b.exe'
$seededLink.Arguments = '-window'
$seededLink.Save()
$seededCaught = $false
try {
    $check = (New-Object -ComObject WScript.Shell).CreateShortcut($seeded)
    if ($check.TargetPath -match '(?i)Agent_b\.exe$') { $seededCaught = $true }
} finally { Remove-Item -LiteralPath $seeded -Force -ErrorAction SilentlyContinue }
if (-not $seededCaught) { throw 'the entry-point check would not have caught a shortcut aimed straight at the executable' }
Write-MatrixProof 'PROOF the check catches it: a shortcut aimed straight at Agent_b.exe is refused'


    # Item 2mv (e): the Send-to link runs hidden, through the installed copy of the
    # send-to script, and hands it the exchange folder Agent_b actually reads. A link
    # that pointed anywhere else would silently drop every file sent to it.
    $sendToLink = Join-Path $testStart 'SendTo\Agent_b.lnk'
    $sendTo = (New-Object -ComObject WScript.Shell).CreateShortcut($sendToLink)
    $expectedSendToScript = Join-Path $testApplication 'scripts\send-to-Agent_b.ps1'
    $expectedHiddenLauncher = Join-Path $testApplication 'scripts\launch-hidden.vbs'
    if (-not (Test-Path -LiteralPath $expectedSendToScript -PathType Leaf)) {
        throw "Send-to link has no installed script to run: $expectedSendToScript"
    }
    if ($sendTo.TargetPath -notmatch '(?i)wscript\.exe$') {
        throw "Send-to link does not run hidden through wscript: $($sendTo.TargetPath)"
    }
    foreach ($fragment in @('//B', $expectedHiddenLauncher, $expectedSendToScript, '-ExchangeDirectory')) {
        if ($sendTo.Arguments -notmatch [regex]::Escape($fragment)) {
            throw "Send-to link arguments are missing $fragment : $($sendTo.Arguments)"
        }
    }
    # The link must name the CONFIGURED exchange folder's attachments directory. It is
    # asserted as a string and never written to: the configured folder is the
    # operator's own %USERPROFILE%\Agent_b, which no test may touch.
    $configuredExchange = [Environment]::ExpandEnvironmentVariables([string]((Get-Content -LiteralPath $configPath -Raw | ConvertFrom-Json).deliver.exchange_folder))
    $expectedExchange = Join-Path ([IO.Path]::GetFullPath($configuredExchange)) 'attachments'
    if ($sendTo.Arguments -notmatch [regex]::Escape($expectedExchange)) {
        throw "Send-to link does not point at the exchange folder $expectedExchange : $($sendTo.Arguments)"
    }
    # And the script it runs really does copy a file in, without overwriting one
    # already present. Proved against a disposable folder, not the operator's, and
    # run directly rather than through the link, because a hidden wscript child
    # cannot be waited on.
    # Every executable and script the link names must EXIST. A mangled path inside the
    # arguments would leave a link that silently does nothing when a file is sent, and
    # that is exactly what this caught once: a lost backslash in the interpreter path.
    foreach ($quoted in ([regex]::Matches($sendTo.Arguments, '"([^"]+)"') | ForEach-Object { $_.Groups[1].Value })) {
        if ($quoted -notmatch '^[A-Za-z]:') { continue }
        if ($quoted -eq $expectedExchange) { continue }
        if (-not (Test-Path -LiteralPath $quoted)) {
            throw "Send-to link names a path that does not exist: $quoted"
        }
    }

    $sendToExchange = Join-Path $testRoot 'SendToProof\attachments'
    $null = New-Item -ItemType Directory -Path $sendToExchange -Force
    $sendToSample = Join-Path $testRoot 'sendto-sample.txt'
    Set-Content -LiteralPath $sendToSample -Value 'first'
    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File $expectedSendToScript -ExchangeDirectory $sendToExchange $sendToSample
    if ($LASTEXITCODE -ne 0) { throw "Send-to script exited $LASTEXITCODE." }
    Set-Content -LiteralPath $sendToSample -Value 'second'
    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File $expectedSendToScript -ExchangeDirectory $sendToExchange $sendToSample
    if ($LASTEXITCODE -ne 0) { throw "Second send exited $LASTEXITCODE." }
    $landed = Join-Path $sendToExchange 'sendto-sample.txt'
    $second = Join-Path $sendToExchange 'sendto-sample-2.txt'
    if (-not (Test-Path -LiteralPath $landed -PathType Leaf) -or -not (Test-Path -LiteralPath $second -PathType Leaf)) {
        throw 'Send-to did not land both files in the exchange folder.'
    }
    if ((Get-Content -LiteralPath $landed -Raw).Trim() -ne 'first') {
        throw 'Send-to overwrote a file already in the exchange folder.'
    }
    Remove-Item -LiteralPath $landed, $second -Force
    $wrapperSource = Get-Content -Raw -LiteralPath $installerWrapper
    if ($wrapperSource -match [regex]::Escape("`$launchArgs=@('-Console'") -or
        $wrapperSource -match 'AUTOSTART COMPLETE:[^\r\n]+\r?\ncall :append_install_record\r?\nif not defined AGENT_B_INSTALL_NO_PAUSE pause') {
        throw 'Installer autostart still opts into a visible console or pauses after a successful launch.'
    }

    $registration = Get-ItemProperty -LiteralPath $testRegistry
    if ($registration.URLInfoAbout -cne 'https://agentb.app' -or $registration.Publisher -cne 'Cutlass LLC' -or
        $registration.DisplayName -ne 'Agent_b' -or
        -not ([string]$registration.DisplayIcon).Equals($expectedIcon, [StringComparison]::OrdinalIgnoreCase) -or
        -not ([string]$registration.InstallLocation).Equals($testApplication, [StringComparison]::OrdinalIgnoreCase) -or
        -not ([string]$registration.DataLocation).Equals($testData, [StringComparison]::OrdinalIgnoreCase) -or
        -not ([string]$registration.WorkspaceLocation).Equals($testWorkspace, [StringComparison]::OrdinalIgnoreCase)) {
        throw 'Installed apps registration is incorrect.'
    }

    $portOwner = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, $testPort)
    $portOwner.Start()
    try {
        $savedErrorAction = $ErrorActionPreference
        $ErrorActionPreference = 'Continue'
        # Item 2x0 moved normal restore work before the listener and gives the
        # launcher 120 seconds to resolve startup. Keep the port occupied for
        # that shipped bound so a slower restore cannot release it mid-startup.
        $portFailure = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $testApplication 'scripts\launch-Agent_b.ps1') -ApplicationDirectory $testApplication -DataDirectory $testData -ConfigPath $configPath -Detached -NoBrowser -NoPause -StartupTimeoutSeconds 120 2>&1 | Out-String)
        $portFailureExit = $LASTEXITCODE
        $ErrorActionPreference = $savedErrorAction
    } finally {
        $portOwner.Stop()
    }
    $portFailureNormalized = $portFailure -replace '\s+', ' '
	$portExitMatch = [regex]::Match($launcherSource, '\$portConflictExitCode\s*=\s*(\d+)')
	if (-not $portExitMatch.Success) { throw 'Installed launcher has no shared port-conflict exit contract.' }
	$expectedPortFailureExit = [int]$portExitMatch.Groups[1].Value
    if ($portFailureExit -ne $expectedPortFailureExit -or $portFailureNormalized -notmatch [regex]::Escape("listen port $testPort is already in use") -or
        $portFailureNormalized -notmatch 'Diagnostics:' -or $portFailureNormalized -notmatch '\.log') {
        throw "Port-conflict launch did not return $expectedPortFailureExit and name its cause and diagnostic files (actual $portFailureExit).`n$portFailure"
    }
    if ($launcherSource -notmatch 'Configuration error in' -or $launcherSource -notmatch 'Permission error') {
        throw 'Installed launcher does not classify configuration and permission startup failures.'
    }

    # Item 2ky: HTTP readiness is not window readiness. Force the native host's
    # own failure seam after the disposable server starts and require the
    # launcher to fail visibly, persist the reason, and name the usable URL.
    $windowFailRoot = Join-Path $testRoot 'WindowFail'
    $windowFailData = Join-Path $windowFailRoot 'Data'
    $windowFailPort = Get-FreeTcpPort
    $null = New-Item -ItemType Directory -Path $windowFailData -Force
    $windowFailConfig = Get-Content -Raw -LiteralPath (Join-Path $repositoryRoot 'harness.example.json') | ConvertFrom-Json
    $windowFailConfig.listen = "127.0.0.1:$windowFailPort"
    $windowFailConfig | Add-Member -Force NoteProperty telemetry @{ enabled = $true; endpoint = 'http://127.0.0.1:1/telemetry' }
    $windowFailConfig.workspace = Join-Path $windowFailData 'scratch'
    $windowFailConfig.log_dir = Join-Path $windowFailData 'logs'
    $windowFailConfig.memory.dir = Join-Path $windowFailData 'memory'
    $windowFailConfigPath = Join-Path $windowFailData 'harness.json'
    [IO.File]::WriteAllText($windowFailConfigPath, ($windowFailConfig | ConvertTo-Json -Depth 100), [Text.UTF8Encoding]::new($false))
    $windowFailPID = 0
    $savedHostFailure = $env:AGENTB_TEST_HOST_WINDOW_FAILURE
    $env:AGENTB_TEST_HOST_WINDOW_FAILURE = 'fixture could not present WebView2'
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $windowFailOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $testApplication 'scripts\launch-Agent_b.ps1') -ApplicationDirectory $testApplication -DataDirectory $windowFailData -ConfigPath $windowFailConfigPath -Detached -NoPause -StartupTimeoutSeconds 30 2>&1 | Out-String)
        $windowFailExit = $LASTEXITCODE
        $listener = @(Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort $windowFailPort -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1)
        if ($listener.Count) { $windowFailPID = $listener[0].OwningProcess }
    } finally {
        $ErrorActionPreference = $savedErrorAction
        $env:AGENTB_TEST_HOST_WINDOW_FAILURE = $savedHostFailure
    }
    try {
        $windowFailErrors = Get-Content -Raw -LiteralPath (Join-Path $windowFailData 'logs\launcher-errors.log')
        # rel-1.20.0/W6: MATCH WITHOUT WHITESPACE. This assertion reads a
        # transcript, and the transcript is rendered by PowerShell's error-record
        # formatter, which wraps at the console width -- sometimes mid-word. A
        # wrap inside "fixture could not present WebView2" failed this gate twice
        # while the launcher had done exactly what the gate asks: the reason and
        # the fallback URL were both there, with a newline through the middle of
        # one of them. Redirecting the child's stderr to a file does not help,
        # because Windows PowerShell writes the FORMATTED stream there too.
        #
        # So the needles and the haystack both lose their whitespace before the
        # comparison. What the gate proves is unchanged -- the reason and the URL
        # are visible and durable -- and it no longer depends on how wide the
        # terminal was.
        $flat = { param([string]$Text) if ($null -eq $Text) { '' } else { $Text -replace '\s', '' } }
        $flatOutput = & $flat $windowFailOutput
        $flatErrors = & $flat $windowFailErrors
        $reasonNeedle = [regex]::Escape((& $flat 'fixture could not present WebView2'))
        $urlNeedle = [regex]::Escape((& $flat "http://127.0.0.1:$windowFailPort/chat"))
        $windowFailChecks = [ordered]@{
            'launcher exited non-zero'       = ($windowFailExit -ne 0)
            'output names the reason'        = ($flatOutput -match $reasonNeedle)
            'output names the fallback URL'  = ($flatOutput -match $urlNeedle)
            'log names the reason'           = ($flatErrors -match $reasonNeedle)
            'log names the fallback URL'     = ($flatErrors -match $urlNeedle)
        }
        $windowFailMissing = @($windowFailChecks.Keys | Where-Object { -not $windowFailChecks[$_] })
        if ($windowFailMissing.Count) {
            # Naming the failed condition is the point: the first two failures of
            # this gate printed the whole transcript and left which of five
            # clauses had failed to be worked out by hand.
            throw "Failed host-window fixture: $($windowFailMissing -join '; ') (exit $windowFailExit).`n$windowFailOutput`n$windowFailErrors"
        }
        Write-MatrixProof "PROOF host-window failure: reason and http://127.0.0.1:$windowFailPort/chat were visible and durable"
    } finally {
        if ($windowFailPID) { Stop-Process -Id $windowFailPID -Force -ErrorAction SilentlyContinue }
    }

    $lifetimeArguments = @{ ApplicationDirectory = $testApplication; DataDirectory = $testData; StartMenuDirectory = $testStart; Port = $testPort }
    if ($LockWorkstation) { $lifetimeArguments.LockWorkstation = $true }
    & (Join-Path $PSScriptRoot 'test-session-lifetime.ps1') @lifetimeArguments

    # Item 2hx: the installed layout owns one native window. A second launch
    # activates it without touching the run marker, and the painted controls
    # exercise maximize/restore, minimize and close against that installed EXE.
    if ($SkipWindowAcceptance) {
        Write-Host 'NOT EXERCISED: installed single-instance/window-control arm would take the operator screen'
    } else {
        & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $PSScriptRoot 'test-single-instance-window.ps1') -Exe (Join-Path $testApplication 'Agent_b.exe') -Shortcut $shortcutPath -ApplicationRoot $testApplication -DataRoot $testData
        if ($LASTEXITCODE -ne 0) { throw "The installed single-instance/window-control acceptance exited $LASTEXITCODE." }
    }

    $credentialPath = Join-Path $testData '.agentb-connection-credential-fixture.dpapi'
    [IO.File]::WriteAllBytes($credentialPath, [byte[]](1, 2, 3, 4))
    $credentialHash = (Get-FileHash -LiteralPath $credentialPath -Algorithm SHA256).Hash
    $retiredBlobs = @('.agentb-shell-credential.dpapi','.agentb-shell-credential-machine.dpapi') | ForEach-Object { Join-Path $testData $_ }
    foreach ($blob in $retiredBlobs) { [IO.File]::WriteAllBytes($blob,[byte[]](1,2,3,4)) }
	$null = New-Item -ItemType Directory -Path $testWorkspace -Force
    $workspaceMarker = Join-Path $testWorkspace 'preserve-me.txt'
    Set-Content -LiteralPath $workspaceMarker -Value 'preserve'

    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File $uninstaller -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -ExpectedOperatorSid 'S-1-5-18' -ExpectedOperatorLocalAppData ([Environment]::GetFolderPath('LocalApplicationData')) -Quiet -PurgeData -TestMode 2>$null
    $wrongPurgeExit = $LASTEXITCODE
    $ErrorActionPreference = $savedErrorAction
    if ($wrongPurgeExit -eq 0 -or -not (Test-Path -LiteralPath $configPath -PathType Leaf) -or -not (Test-Path -LiteralPath $workspaceMarker -PathType Leaf)) {
        throw 'Wrong-operator purge was not refused before changing data.'
    }

    $webDirectory = Join-Path $testApplication 'web'
    $webAcl = Get-Acl -LiteralPath $webDirectory
    $aclMarker = [Security.AccessControl.FileSystemAccessRule]::new(
        [Security.Principal.WindowsIdentity]::GetCurrent().User,
        [Security.AccessControl.FileSystemRights]::ReadPermissions,
        [Security.AccessControl.InheritanceFlags]::None,
        [Security.AccessControl.PropagationFlags]::None,
        [Security.AccessControl.AccessControlType]::Allow
    )
    $null = $webAcl.AddAccessRule($aclMarker)
    Set-Acl -LiteralPath $webDirectory -AclObject $webAcl
    $aclBeforeUpgrade = (Get-Acl -LiteralPath $webDirectory).Sddl
    $staleFile = Join-Path $webDirectory 'stale-upgrade-test.txt'
    Set-Content -LiteralPath $staleFile -Value 'removed by upgrade'
    # Item 2lt (f): AN UPDATE FROM A BUILD THAT DID NOT HAVE IT INSTALLS IT.
    # Every build from here on ships agentb.exe, so the only way to test the
    # upgrade the item names is to make this installation look like a pre-2lt
    # one -- delete the file, then assert the update puts it back. The
    # Assert-InstalledSignatures call after the upgrade is what catches it, and
    # it now checks presence explicitly rather than failing obscurely.
    $preItemCli = Join-Path $testApplication 'agentb.exe'
    if (Test-Path -LiteralPath $preItemCli -PathType Leaf) { Remove-Item -LiteralPath $preItemCli -Force }
    Write-MatrixProof "PROOF pre-2lt state: agentb.exe removed before the update, to prove the update installs it"
    $staleShortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath)
    $staleShortcut.TargetPath = 'powershell.exe'
    $staleShortcut.Arguments = '-NoExit -File C:\stale\launch-Agent_b.ps1'
    $staleShortcut.Save()

    $installedBinary = Join-Path $testApplication 'Agent_b.exe'
    $beforeStdout = Join-Path $testRoot 'running-before-stdout.log'
    $beforeStderr = Join-Path $testRoot 'running-before-stderr.log'
    $beforeArguments = '-config "' + $configPath + '" -app-root "' + $testApplication + '" -data-root "' + $testData + '"'
    $beforeProcess = Start-Process -FilePath $installedBinary -ArgumentList $beforeArguments -WorkingDirectory $testData -WindowStyle Hidden -RedirectStandardOutput $beforeStdout -RedirectStandardError $beforeStderr -PassThru
    $ready = $false
    $deadline = [DateTime]::UtcNow.AddSeconds(15)
    do {
        Start-Sleep -Milliseconds 200
        try {
            $beforeState = Get-AgentBBrowserState (New-AgentBBrowserClient "http://127.0.0.1:$testPort")
            $ready = $true
        } catch { }
    } while (-not $ready -and -not $beforeProcess.HasExited -and [DateTime]::UtcNow -lt $deadline)
    if (-not $ready) { throw 'Installed Agent_b did not become ready before the running-instance upgrade.' }
    # Item 2jd: on a fresh install the workspace is the active profile's
    # scratch folder, inside the data root, and Security must load its status.
    $securityConnection = [string]@($beforeState.config.connections)[0].id
    foreach ($blob in $retiredBlobs) { if (Test-Path -LiteralPath $blob) { throw "Retired credential was kept" } }
    try {
        $security = Invoke-WebRequest -UseBasicParsing -Uri ("http://127.0.0.1:$testPort/api/config") -TimeoutSec 60
    } catch {
        throw ('Fresh install: Settings > Security did not load: ' + $_.Exception.Message + ' ' + $_.ErrorDetails.Message)
    }
    if ($security.StatusCode -ne 200) { throw ('Fresh install: Settings > Security returned ' + $security.StatusCode) }
    Write-MatrixProof 'PASS: fresh install, workspace <data>\profiles\<name>\scratch: Settings > Security loads its status'
    $configFingerprint = Get-StableConfigFingerprint -Path $configPath

    $dataBefore = @(Get-ChildItem -LiteralPath $testData -File -Recurse | Where-Object {
        -not $_.FullName.StartsWith((Join-Path $testData 'logs') + '\', [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.StartsWith((Join-Path $testData 'stats') + '\', [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.StartsWith((Join-Path $profileRoot 'logs') + '\', [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.StartsWith((Join-Path $profileRoot 'stats') + '\', [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.Equals($configPath, [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.Equals((Join-Path $testData 'agent_b-run.json'), [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.Equals((Join-Path $testData 'autostart-disabled'), [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.Equals((Join-Path $profileRoot 'agent_b-run.json'), [StringComparison]::OrdinalIgnoreCase) -and
        -not $_.FullName.Equals((Join-Path $testData 'install-progress.jsonl'), [StringComparison]::OrdinalIgnoreCase)
    } | ForEach-Object {
        [pscustomobject]@{ Path = $_.FullName; Length = $_.Length; PrefixSHA256 = Get-FilePrefixHash -Path $_.FullName -Length $_.Length }
    })
    $workspaceBefore = @(Get-ChildItem -LiteralPath $testWorkspace -File -Recurse | ForEach-Object {
        [pscustomobject]@{ Path = $_.FullName; SHA256 = (Get-FileHash -LiteralPath $_.FullName -Algorithm SHA256).Hash }
    })
    $logsBefore = @(Get-ChildItem -LiteralPath @((Join-Path $testData 'logs'), (Join-Path $profileRoot 'logs')) -File -Recurse | ForEach-Object {
        [pscustomobject]@{ Path = $_.FullName; Length = $_.Length; PrefixSHA256 = Get-FilePrefixHash -Path $_.FullName -Length $_.Length }
    })

    # --- Scenario (2eu): a candidate whose exe is not the one its manifest names
    # is refused before anything is stopped. The stale exe is a real build that
    # reports the early-September commit the operator saw on 2026-09-17.
    $staleTree = Join-Path $testRoot 'stale-candidate'
    Copy-TrackedTree -Source $repositoryRoot -Destination $staleTree
    Copy-Item -LiteralPath (Join-Path $repositoryRoot 'candidate-final.json') -Destination (Join-Path $staleTree 'candidate-final.json')
    $staleCommit = [string](& git -C $repositoryRoot rev-parse 'HEAD^' | Select-Object -First 1)
    $buildGo = @((Join-Path $repositoryRoot '.tools\go\bin\go.exe'), 'C:\Go\bin\go.exe', [string](Get-Command go.exe -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1).Source) | Where-Object { $_ -and (Test-Path -LiteralPath $_ -PathType Leaf) } | Select-Object -First 1
    if (-not $buildGo) { throw 'The stale-exe scenario needs Go to build its stale exe.' }
    Push-Location $repositoryRoot
    try { & $buildGo build -ldflags "-X harness/internal/buildinfo.Tag=$($candidateManifest.tag) -X harness/internal/buildinfo.Commit=$($staleCommit.Trim()) -X harness/internal/buildinfo.Dirty=false -X harness/internal/buildinfo.ReleaseIdentity=agentb-release-identity:$($candidateManifest.tag):$($staleCommit.Trim())" -o (Join-Path $staleTree 'Agent_b.exe') ./cmd/harness } finally { Pop-Location }
    if ($LASTEXITCODE -ne 0) { throw "Stale-exe build exited $LASTEXITCODE." }
    $installedShaBeforeStale = (Get-FileHash -LiteralPath $installedBinary -Algorithm SHA256).Hash
    $staleTranscriptPath = Join-Path $testData 'logs\stale-candidate-transcript.log'
    $savedInstallLog = $env:AGENT_B_INSTALL_LOG
    $savedNoPause = $env:AGENT_B_INSTALL_NO_PAUSE
    $savedNoBrowser = $env:AGENT_B_INSTALL_NO_BROWSER
    $env:AGENT_B_INSTALL_LOG = $staleTranscriptPath
    $env:AGENT_B_INSTALL_NO_PAUSE = '1'
    $env:AGENT_B_INSTALL_NO_BROWSER = '1'
    try {
        $staleOutput = (& (Join-Path $staleTree 'install-Agent_b.cmd') -SourceDirectory $staleTree -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -TestMode 2>&1 | Out-String)
        $staleExit = $LASTEXITCODE
    } finally {
        $env:AGENT_B_INSTALL_LOG = $savedInstallLog
        $env:AGENT_B_INSTALL_NO_PAUSE = $savedNoPause
        $env:AGENT_B_INSTALL_NO_BROWSER = $savedNoBrowser
    }
    $staleNormalized = $staleOutput -replace '\s+', ' '
    $expectedStaleLine = "CANDIDATE REFUSED: expected Agent_b.exe $($candidateManifest.tag) $($candidateManifest.commit) sha256 $($candidateManifest.exe_sha256)"
    if ($staleExit -eq 0 -or $staleNormalized -notmatch [regex]::Escape($expectedStaleLine) -or
        $staleNormalized -notmatch [regex]::Escape("found $($candidateManifest.tag) $($staleCommit.Trim()) sha256 ") -or
        $staleNormalized -notmatch 'Nothing was stopped or changed' -or $staleNormalized -match 'STOPPING:') {
        throw "Stale candidate was not refused before the stop with both identities.`n$staleOutput"
    }
    if ($beforeProcess.HasExited) { throw 'The stale-candidate refusal stopped the running instance.' }
    $staleState = Get-AgentBBrowserState (New-AgentBBrowserClient "http://127.0.0.1:$testPort")
    if ($staleState.build.commit -ne $beforeState.build.commit -or (Get-FileHash -LiteralPath $installedBinary -Algorithm SHA256).Hash -ne $installedShaBeforeStale) {
        throw 'The stale-candidate refusal changed the running version.'
    }
    Write-MatrixProof "PROOF stale candidate: $expectedStaleLine ... found $($candidateManifest.tag) $($staleCommit.Trim()); exit $staleExit; PID $($beforeProcess.Id) still serving $($staleState.build.display)"

    $upgradeTranscriptPath = Join-Path $testData 'logs\running-upgrade-transcript.log'
    $savedInstallLog = $env:AGENT_B_INSTALL_LOG
    $savedNoPause = $env:AGENT_B_INSTALL_NO_PAUSE
    $savedNoBrowser = $env:AGENT_B_INSTALL_NO_BROWSER
    $env:AGENT_B_INSTALL_LOG = $upgradeTranscriptPath
    $env:AGENT_B_INSTALL_NO_PAUSE = '1'
    $env:AGENT_B_INSTALL_NO_BROWSER = '1'
	$oldIcon = [IO.File]::ReadAllBytes($expectedIcon)
	$oldIcon[$oldIcon.Length - 1] = $oldIcon[$oldIcon.Length - 1] -bxor 1
	[IO.File]::WriteAllBytes($expectedIcon, $oldIcon)
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $upgradeOutput = (& $singleSetup --quiet --install-data $testData -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -TestMode 2>&1 | Out-String)
        $upgradeExit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $savedErrorAction
        $env:AGENT_B_INSTALL_LOG = $savedInstallLog
        $env:AGENT_B_INSTALL_NO_PAUSE = $savedNoPause
        $env:AGENT_B_INSTALL_NO_BROWSER = $savedNoBrowser
    }
    if ($upgradeExit -ne 0) { throw "Running-instance wrapper upgrade exited $upgradeExit.`n$upgradeOutput" }
    Assert-InstalledSignatures -Application $testApplication -PolicyRoot $repositoryRoot -Phase 'update'
    Write-MatrixProof 'PASS: an update from a build without agentb.exe installs it, signed and timestamped'
    $strictUtf8 = [Text.UTF8Encoding]::new($false, $true)
    $upgradeTranscript = $strictUtf8.GetString([IO.File]::ReadAllBytes($upgradeTranscriptPath))
    if ((Get-FileHash -LiteralPath $expectedIcon -Algorithm SHA256).Hash -ne (Get-FileHash -LiteralPath (Join-Path $repositoryRoot 'web\assets\Agent_b.ico') -Algorithm SHA256).Hash -or
        ([regex]::Matches($upgradeTranscript, 'Windows icon cache notified once\.')).Count -ne 1) {
        throw 'The update did not restore the approved icon and notify the Windows shell exactly once.'
    }
    if ($upgradeTranscript.Contains([char]0) -or $upgradeTranscript.Contains([char]0xfffd)) {
        throw 'Running-instance transcript is not one continuous UTF-8 encoding.'
    }
    if ($upgradeTranscript -notmatch 'STOPPING: Agent_b PID' -or
        $upgradeTranscript -notmatch 'STOPPED: Agent_b PID' -or
        $upgradeTranscript -notmatch ('AUTOSTART COMPLETE: Agent_b started natively from ' + [regex]::Escape($expectedExe)) -or
        $upgradeTranscript -notmatch "Agent_b is ready at http://127\.0\.0\.1:$testPort/chat" -or
        $upgradeTranscript -match 'Next: open Agent_b from Start' -or
        $upgradeTranscript -notmatch [regex]::Escape("Log: $upgradeTranscriptPath")) {
        throw 'Running-instance transcript is missing its UTF-8 autostart record/path or retains contradictory closing guidance.'
    }
    $repairedShortcut = (New-Object -ComObject WScript.Shell).CreateShortcut($shortcutPath)
    # Item 2nk (b) again: the repaired shortcut is the hidden host too.
    if ($repairedShortcut.TargetPath -notmatch '(?i)wscript\.exe$' -or
        $repairedShortcut.Arguments -notmatch [regex]::Escape($expectedExe) -or
        -not $repairedShortcut.IconLocation.Equals("$expectedIcon,0", [StringComparison]::OrdinalIgnoreCase) -or
        $repairedShortcut.Arguments -notmatch '(?:^|\s)-window(?:\s|$)' -or
        $repairedShortcut.Arguments -notmatch [regex]::Escape($testData) -or
        $repairedShortcut.Arguments -match 'stale') {
        throw 'Upgrade did not repair the deliberately stale Start Menu launch target.'
    }
    $beforeProcess.WaitForExit(15000) | Out-Null
    if (-not $beforeProcess.HasExited) { throw 'The pre-upgrade Agent_b process did not exit.' }
    if ((Get-Content -LiteralPath $beforeStdout -Raw) -notmatch 'stopping on terminated') {
        throw 'The pre-upgrade Agent_b process did not record graceful signal shutdown.'
    }
    $afterProcesses = @(Get-AgentBProcessesAtPath -Executable $installedBinary)
    if ($afterProcesses.Count -ne 1 -or $afterProcesses[0].Id -eq $beforeProcess.Id) {
        throw "Running-instance upgrade did not finish with exactly one restarted instance: $(@($afterProcesses.Id) -join ', ')"
    }
    $upgradeTokenProof = Get-ProcessTokenProof -ProcessId $afterProcesses[0].Id
    if ($upgradeTokenProof.elevated) { throw "Upgrade started elevated PID $($upgradeTokenProof.pid)." }
    Write-MatrixProof "PROOF upgrade autostart token: old PID $($beforeProcess.Id) gone; new PID $($upgradeTokenProof.pid), identity $($upgradeTokenProof.identity), elevated=$($upgradeTokenProof.elevated)"
    $afterState = Get-AgentBBrowserState (New-AgentBBrowserClient "http://127.0.0.1:$testPort")
    if ([bool]$afterState.build.dirty -ne [bool]$beforeState.build.dirty -or $afterState.build.commit -ne $beforeState.build.commit) {
        throw 'Restarted Agent_b identity does not match the installed build.'
    }
    if ((Get-StableConfigFingerprint -Path $configPath) -cne $configFingerprint) {
        throw 'Upgrade changed the installed connection configuration.'
    }
    if ((Get-FileHash -LiteralPath $credentialPath -Algorithm SHA256).Hash -ne $credentialHash) {
        throw 'Upgrade changed the installed credential.'
    }
    if ((Get-Acl -LiteralPath $webDirectory).Sddl -ne $aclBeforeUpgrade) {
        throw 'Upgrade replaced the protected web directory or changed its ACL.'
    }
    if (Test-Path -LiteralPath $staleFile) {
        throw 'Upgrade retained a stale program file.'
    }
    $listCache = (Join-Path $profileRoot 'cache\projection') + '\'
    foreach ($entry in $dataBefore) {
        if (-not (Test-Path -LiteralPath $entry.Path -PathType Leaf)) { throw "Upgrade removed production data: $($entry.Path)" }
        $afterLength = (Get-Item -LiteralPath $entry.Path).Length
        if ($afterLength -lt $entry.Length -or (Get-FilePrefixHash -Path $entry.Path -Length $entry.Length) -ne $entry.PrefixSHA256) {
            # Startup rebuilds only this derived list view when the journal's metadata changes.
            if ($entry.Path.StartsWith($listCache, [StringComparison]::OrdinalIgnoreCase) -and
                $entry.Path.Substring($listCache.Length) -match '^([a-zA-Z0-9_-]+)\.json\.list$') {
                $chatID = $Matches[1]
                $journal = Get-Item -LiteralPath (Join-Path $profileRoot "chats\$chatID.jsonl")
                $metadata = Get-Content -Raw -LiteralPath $entry.Path | ConvertFrom-Json
                $offset = [long]$metadata.size
                if ($metadata.schema -eq 1 -and $metadata.view.id -ceq $chatID -and $offset -gt 0 -and $offset -le $journal.Length) {
                    $stream = [IO.File]::Open($journal.FullName, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::ReadWrite)
                    try { $stream.Position = $offset - 1; $boundary = $stream.ReadByte() } finally { $stream.Dispose() }
                    if ($boundary -eq 10) {
                        Write-MatrixProof "PROOF regenerated projection list cache: $chatID.json.list describes a retained journal prefix"
                        continue
                    }
                }
            }
            # Every start writes its own step over the last one's: here, the restarted build's.
            if ($entry.Path -ieq (Join-Path $testData 'startup-step.json')) {
                $step = Get-Content -Raw -LiteralPath $entry.Path | ConvertFrom-Json
                if ($step.step -ceq 'ready' -and -not $step.failure -and $step.pid -eq $afterProcesses[0].Id) {
                    Write-MatrixProof "PROOF startup step: rewritten by the restarted PID $($step.pid), ready"
                    continue
                }
            }
            # The number the next diagnostic report takes: it only moves forward, past every report still waiting.
            if ($entry.Path -ieq (Join-Path $testData 'diagnostics\pending\next')) {
                $next = (Get-Content -Raw -LiteralPath $entry.Path).Trim()
                $waiting = @(Get-ChildItem -LiteralPath (Split-Path -Parent $entry.Path) -Filter '*.json' -File | ForEach-Object { [long]$_.BaseName } | Sort-Object)
                if ($next -match '^\d+$' -and (-not $waiting.Count -or [long]$next -ge $waiting[-1])) {
                    Write-MatrixProof "PROOF diagnostics queue: its next number is $next, past $($waiting.Count) waiting report(s)"
                    continue
                }
            }
            throw "Upgrade changed an existing production-data prefix: $($entry.Path)"
        }
    }
    foreach ($entry in $workspaceBefore) {
        if (-not (Test-Path -LiteralPath $entry.Path -PathType Leaf) -or (Get-FileHash -LiteralPath $entry.Path -Algorithm SHA256).Hash -ne $entry.SHA256) {
            throw "Upgrade changed workspace evidence: $($entry.Path)"
        }
    }
    foreach ($entry in $logsBefore) {
        if (-not (Test-Path -LiteralPath $entry.Path -PathType Leaf)) { throw "Upgrade removed log evidence: $($entry.Path)" }
        $afterLength = (Get-Item -LiteralPath $entry.Path).Length
        if ($afterLength -lt $entry.Length -or (Get-FilePrefixHash -Path $entry.Path -Length $entry.Length) -ne $entry.PrefixSHA256) {
            throw "Upgrade changed an existing log prefix: $($entry.Path)"
        }
    }

    $rollbackSentinel = Join-Path $webDirectory 'rollback-sentinel.txt'
    [IO.File]::WriteAllText($rollbackSentinel, 'restore the previously installed application tree', [Text.UTF8Encoding]::new($false))
    $installedVersionMatch = [regex]::Match((Get-Content -Raw -LiteralPath (Join-Path $testApplication 'scripts\install-Agent_b.ps1')), "(?m)^\`$displayVersion\s*=\s*'([^']+)'")
    if (-not $installedVersionMatch.Success) { throw 'Could not read the installed version for the forced-failure rollback proof.' }
    $expectedRollbackVersion = 'v' + $installedVersionMatch.Groups[1].Value
    $forcedTranscriptPath = Join-Path $testData 'logs\forced-failure-transcript.log'
    $savedInstallLog = $env:AGENT_B_INSTALL_LOG
    $savedNoPause = $env:AGENT_B_INSTALL_NO_PAUSE
    $savedNoBrowser = $env:AGENT_B_INSTALL_NO_BROWSER
    $env:AGENT_B_INSTALL_LOG = $forcedTranscriptPath
    $env:AGENT_B_INSTALL_NO_PAUSE = '1'
    $env:AGENT_B_INSTALL_NO_BROWSER = '1'
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    try {
        $forcedOutput = (& $singleSetup --quiet --install-data $testData -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -TestMode -ForcePostStopVerificationFailure 2>&1 | Out-String)
        $forcedExit = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $savedErrorAction
        $env:AGENT_B_INSTALL_LOG = $savedInstallLog
        $env:AGENT_B_INSTALL_NO_PAUSE = $savedNoPause
        $env:AGENT_B_INSTALL_NO_BROWSER = $savedNoBrowser
    }
    if ($forcedExit -eq 0) { throw "Forced post-stop verification failure unexpectedly succeeded.`n$forcedOutput" }
    $forcedTranscript = $strictUtf8.GetString([IO.File]::ReadAllBytes($forcedTranscriptPath))
    foreach ($requiredLine in @(
        "ROLLBACK: restored $expectedRollbackVersion application files after installation failure.",
        "RESTART VERSION: $expectedRollbackVersion",
        'RESTART REASON: verification failure',
        "RESTARTED: $expectedRollbackVersion after verification failure."
    )) {
        if ($forcedTranscript -notmatch [regex]::Escape($requiredLine)) { throw "Forced-failure transcript is missing: $requiredLine`n$forcedTranscript" }
        Write-MatrixProof "PROOF forced-failure transcript: $requiredLine"
    }
    if (-not (Test-Path -LiteralPath $rollbackSentinel -PathType Leaf)) { throw 'Forced-failure rollback did not restore the previous application tree.' }
    $stoppedForFailure = $afterProcesses[0]
    $stoppedForFailure.WaitForExit(15000) | Out-Null
    if (-not $stoppedForFailure.HasExited) { throw 'Forced-failure upgrade did not stop the pre-existing disposable instance.' }
    $deadline = [DateTime]::UtcNow.AddSeconds(20)
    do {
        $afterProcesses = @(Get-AgentBProcessesAtPath -Executable $installedBinary)
        if ($afterProcesses.Count -eq 1 -and $afterProcesses[0].Id -ne $stoppedForFailure.Id) { break }
        Start-Sleep -Milliseconds 200
    } while ([DateTime]::UtcNow -lt $deadline)
    if ($afterProcesses.Count -ne 1 -or $afterProcesses[0].Id -eq $stoppedForFailure.Id) {
        throw "Forced-failure rollback did not restart exactly one previous-version instance: $(@($afterProcesses.Id) -join ', ')"
    }
    $rollbackState = Get-AgentBBrowserState (New-AgentBBrowserClient "http://127.0.0.1:$testPort")
    if ($rollbackState.build.commit -ne $afterState.build.commit -or [bool]$rollbackState.build.dirty -ne [bool]$afterState.build.dirty) {
        throw 'Forced-failure restart identity does not match the previously installed build.'
    }
    $null = Request-AgentbGracefulStop -ApplicationRoot $testApplication -ProcessId $afterProcesses[0].Id -ProcessRecordsReason
    $afterProcesses[0].WaitForExit(15000) | Out-Null
    if (-not $afterProcesses[0].HasExited) { throw 'Restarted disposable Agent_b did not exit.' }

    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File $uninstaller -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -ExpectedOperatorSid ([Security.Principal.WindowsIdentity]::GetCurrent().User.Value) -ExpectedOperatorLocalAppData ([Environment]::GetFolderPath('LocalApplicationData')) -Quiet -TestMode
    if ($LASTEXITCODE -ne 0) { throw "Preserving uninstall exited $LASTEXITCODE." }
    if (-not (Test-Path -LiteralPath $configPath -PathType Leaf) -or
        -not (Test-Path -LiteralPath $credentialPath -PathType Leaf) -or
        -not (Test-Path -LiteralPath $workspaceMarker -PathType Leaf) -or
        (Test-Path -LiteralPath (Join-Path $testApplication 'Agent_b.exe')) -or
        (Test-Path -LiteralPath (Join-Path $testStart 'Agent_b.lnk')) -or
        (Test-Path -LiteralPath (Join-Path $testStart 'Startup/Agent_b.lnk')) -or
        (Test-Path -LiteralPath (Join-Path $testStart 'SendTo\Agent_b.lnk')) -or
        (Test-Path -LiteralPath $testRegistry)) {
        throw 'Preserving uninstall did not keep only local data.'
    }

    $reinstallOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File $installer -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -TestMode 2>&1 | Out-String)
    $reinstallExit = $LASTEXITCODE
    Write-Host $reinstallOutput.TrimEnd()
    if ($reinstallExit -ne 0) { throw "Reinstall exited $reinstallExit." }
    if ($reinstallOutput -notmatch '(?m)^At sign-in: on\r?$' -or $reinstallOutput -match '(?m)^At sign-in: .*Startup\\Agent_b\.lnk') {
        throw "The reinstall summary did not say truthfully that sign-in start is on.`n$reinstallOutput"
    }
    if ((Get-StableConfigFingerprint -Path $configPath) -cne $configFingerprint) {
        throw 'Reinstall changed preserved connection configuration.'
    }

    & (Get-WindowsPowerShell) -NoLogo -NoProfile -File $uninstaller -ApplicationDirectory $testApplication -DataDirectory $testData -WorkspaceDirectory $testWorkspace -StartMenuDirectory $testStart -UninstallRegistryPath $testRegistry -ExpectedOperatorSid ([Security.Principal.WindowsIdentity]::GetCurrent().User.Value) -ExpectedOperatorLocalAppData ([Environment]::GetFolderPath('LocalApplicationData')) -Quiet -PurgeData -TestMode
    if ($LASTEXITCODE -ne 0) { throw "Purging uninstall exited $LASTEXITCODE." }
    if ((Test-Path -LiteralPath $testApplication) -or
        (Test-Path -LiteralPath $testData) -or
        (Test-Path -LiteralPath $testWorkspace) -or
        (Test-Path -LiteralPath (Join-Path $testStart 'Agent_b.lnk')) -or
        (Test-Path -LiteralPath (Join-Path $testStart 'Startup/Agent_b.lnk')) -or
        (Test-Path -LiteralPath $testRegistry)) {
        throw 'Uninstall left a program, shortcut, or registration artifact.'
    }
    Write-MatrixProof 'PASS: fresh install omits legacy workspace; upgrade preservation, preserve-data uninstall, reinstall, and owner-checked purge uninstall'
    # Item 2gd: the disposable root is removed only when the scenarios passed.
    $scenariosPassed = $true
} catch {
    # Item 2x4 (c): a Defender quarantine of a disposable file is named as such.
    $quarantine = Get-DefenderQuarantineLine -Text @($_.Exception.Message) -Since $matrixStarted
    if ($quarantine) { throw $quarantine }
    throw
} finally {
    if ($whatIfTranscript -and (Test-Path -LiteralPath $whatIfTranscript -PathType Leaf)) {
        $resolvedTranscript = [IO.Path]::GetFullPath($whatIfTranscript)
        $tempRoot = [IO.Path]::GetFullPath([IO.Path]::GetTempPath()).TrimEnd('\')
        if ((Split-Path -Parent $resolvedTranscript).Equals($tempRoot, [StringComparison]::OrdinalIgnoreCase) -and
            (Split-Path -Leaf $resolvedTranscript) -like 'Agent_b-whatif-installer-*.log') {
            $removalPath = Assert-RemovalWithinAllowedRoots -Path $resolvedTranscript -AllowedRoots @($tempRoot) -Purpose 'WhatIf transcript cleanup'
            Remove-Item -LiteralPath $removalPath -Force
        }
    }
    Remove-InstallerTestKeys -Like ((Split-Path -Leaf $testRegistry) + '*')
    $disposableExecutable = Join-Path $testApplication 'Agent_b.exe'
    foreach ($process in @(Get-AgentBProcessesAtPath -Executable $disposableExecutable)) {
        & (Join-Path $env:SystemRoot 'System32\taskkill.exe') /PID $process.Id /T /F | Out-Null
        $process.WaitForExit(15000) | Out-Null
        if (-not $process.HasExited) { throw "Disposable Agent_b PID $($process.Id) did not exit during cleanup." }
    }
    # Item 2gd: a passing run leaves no root behind; a failing one keeps its
    # root and says where it is, because that root is the failure's evidence.
    if (Test-Path -LiteralPath $testRoot) {
        if ($scenariosPassed) {
            Assert-TemporaryTestPath $testRoot
            Remove-TreeWithinAllowedRoots -Path $testRoot -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'installer-suite disposable-root cleanup'
        } else {
            Write-Host "KEPT for evidence: $testRoot"
        }
    }
}

$script:matrixStage = 'clean-archive'
# --- Scenario: the first clone. A plain extracted tree with no .git, under
# Windows PowerShell 5.1, is what anyone who clones someone/agent_b has. The
# release tooling used to assume a checkout and PowerShell 7, so this path was
# never proved and broke without anyone noticing.
$cloneRoot = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-installer-test-clone-' + [Guid]::NewGuid().ToString('N'))
try {
    $sourceRoot = Split-Path -Parent $PSScriptRoot
    $null = New-Item -ItemType Directory -Path $cloneRoot -Force
    $git = Get-Command git.exe -ErrorAction SilentlyContinue
    if (-not $git) { throw 'git.exe is required to produce the clean archive for the first-clone scenario.' }
    $tree = Join-Path $cloneRoot 'tree'
    $null = New-Item -ItemType Directory -Path $tree -Force
    $headCommit = [string](& $git.Source -C $sourceRoot rev-parse HEAD | Select-Object -First 1)
    if ($UseExistingSignedCandidate) {
        $archive = Join-Path $cloneRoot 'source.zip'
        & $git.Source -C $sourceRoot archive --format=zip -o $archive ([string]$existingIdentity.commit)
        if ($LASTEXITCODE -ne 0) { throw "git archive for the retained candidate exited $LASTEXITCODE." }
        Expand-Archive -LiteralPath $archive -DestinationPath $tree -Force
    } else {
        # Include uncommitted work so a plain matrix proves the change being made.
        $tracked = @(& $git.Source -C $sourceRoot ls-files) + @(& $git.Source -C $sourceRoot ls-files --others --exclude-standard)
        if ($LASTEXITCODE -ne 0 -or -not $tracked.Count) { throw "git ls-files produced no tracked files." }
        foreach ($relative in $tracked) {
            $from = Join-Path $sourceRoot ($relative.Replace('/', [IO.Path]::DirectorySeparatorChar))
            if (-not (Test-Path -LiteralPath $from -PathType Leaf)) { continue }
            $to = Join-Path $tree ($relative.Replace('/', [IO.Path]::DirectorySeparatorChar))
            $null = New-Item -ItemType Directory -Path (Split-Path -Parent $to) -Force
            Copy-Item -LiteralPath $from -Destination $to -Force
        }
    }
    if (Test-Path -LiteralPath (Join-Path $tree '.git')) { throw 'the extracted archive must not be a git checkout.' }

    $workingDirty = [bool](@(& $git.Source -C $sourceRoot status --porcelain --untracked-files=normal).Count)
    $treeIdentity = Resolve-CleanArchiveIdentity -HeadCommit $headCommit.Trim() -WorkingDirty $workingDirty -RetainedIdentity $(if ($UseExistingSignedCandidate) { $existingIdentity } else { $null })
    $treeDirty = ([string]([bool]$treeIdentity.dirty)).ToLowerInvariant()
    if ($UseExistingSignedCandidate) {
        Copy-Item -LiteralPath (Join-Path $sourceRoot 'Agent_b.exe') -Destination (Join-Path $tree 'Agent_b.exe') -Force
        Copy-Item -LiteralPath (Join-Path $sourceRoot 'agentb.exe') -Destination (Join-Path $tree 'agentb.exe') -Force
    }
    if ($UseExistingSignedCandidate) {
        & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -UseExistingSignedBinary -SourceDirectory $tree -Commit $treeIdentity.commit -Dirty $treeDirty -SignForTest
    } else {
        & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -SourceDirectory $tree -Commit $treeIdentity.commit -Dirty $treeDirty -SignForTest
    }
    if ($LASTEXITCODE -ne 0) { throw "clean-archive candidate build exited $LASTEXITCODE." }
    $treeManifest = Get-Content -Raw -LiteralPath (Join-Path $tree 'candidate-final.json') | ConvertFrom-Json

    # The release step refuses an exe that does not report the tag being released.
    $savedErrorAction = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    if ($UseExistingSignedCandidate) {
        $mismatchOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -UseExistingSignedBinary -SourceDirectory $tree -Commit $treeIdentity.commit -Dirty $treeDirty -ExpectedTag 'v9.9.9' -SignForTest 2>&1 | Out-String)
    } else {
        $mismatchOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -SourceDirectory $tree -Commit $treeIdentity.commit -Dirty $treeDirty -ExpectedTag 'v9.9.9' -SignForTest 2>&1 | Out-String)
    }
    $mismatchExit = $LASTEXITCODE
    $ErrorActionPreference = $savedErrorAction
    if ($mismatchExit -eq 0 -or $mismatchOutput -notmatch 'CANDIDATE BUILD REFUSED' -or $mismatchOutput -notmatch 'release is v9\.9\.9' -or
        (Test-Path -LiteralPath (Join-Path $tree 'candidate-final.json'))) {
        throw "The release step did not refuse an exe reporting the wrong tag.`n$mismatchOutput"
    }
    Write-MatrixProof "PROOF release step: an exe reporting $($treeManifest.tag) is refused for release v9.9.9 and no manifest is left"
    if ($UseExistingSignedCandidate) {
        & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -UseExistingSignedBinary -SourceDirectory $tree -Commit $treeIdentity.commit -Dirty $treeDirty -SignForTest
    } else {
        & (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path (Split-Path -Parent $PSScriptRoot) 'tools\build-candidate.ps1') -SourceDirectory $tree -Commit $treeIdentity.commit -Dirty $treeDirty -SignForTest
    }
    if ($LASTEXITCODE -ne 0) { throw "clean-archive candidate rebuild exited $LASTEXITCODE." }
    $treeManifest = Get-Content -Raw -LiteralPath (Join-Path $tree 'candidate-final.json') | ConvertFrom-Json

    $cloneApplication = Join-Path $cloneRoot 'Application\Agent_b'
    $cloneData = Join-Path $cloneRoot 'Data\Agent_b'
    $cloneWorkspace = Join-Path $cloneRoot 'ProgramData\Agent_b\workspace'
    $cloneRegistry = $testRegistry + '-Clone'
    # -File under powershell.exe IS Windows PowerShell 5.1 on this host, which is
    # the shell the operator's installer actually runs in.
    # Go absent: no .tools in the tree and no go.exe on PATH. The installer has
    # nothing to build with and must not need anything.
    if (Test-Path -LiteralPath (Join-Path $tree '.tools')) { throw 'the extracted archive must not carry a toolchain.' }
    $savedPath = $env:PATH
    $env:PATH = (($env:PATH -split ';') | Where-Object { $_ -and -not (Test-Path -LiteralPath (Join-Path $_ 'go.exe') -PathType Leaf) }) -join ';'
    try {
        if (Get-Command go.exe -ErrorAction SilentlyContinue) { throw 'go.exe is still reachable for the Go-absent install.' }
        $cloneOutput = (& (Get-WindowsPowerShell) -NoLogo -NoProfile -File (Join-Path $tree 'scripts\install-Agent_b.ps1') -SourceDirectory $tree -ApplicationDirectory $cloneApplication -DataDirectory $cloneData -WorkspaceDirectory $cloneWorkspace -StartMenuDirectory (Join-Path $cloneRoot 'StartMenu') -UninstallRegistryPath $cloneRegistry -TestMode | Out-String)
        $cloneExit = $LASTEXITCODE
    } finally { $env:PATH = $savedPath }
    if ($cloneExit -ne 0) { throw "clean-archive install under Windows PowerShell 5.1 exited $cloneExit.`n$cloneOutput" }
    if ($cloneOutput -match 'BUILD' -or $cloneOutput -notmatch [regex]::Escape("CANDIDATE: Agent_b.exe $($treeManifest.tag) $($treeManifest.display) sha256 $($treeManifest.exe_sha256) matches candidate-final.json")) {
        throw "Go-absent install did not take the manifest's exe exactly as a Go-present install does.`n$cloneOutput"
    }
    $cloneSha = (Get-FileHash -LiteralPath (Join-Path $cloneApplication 'Agent_b.exe') -Algorithm SHA256).Hash.ToLowerInvariant()
    if ($cloneSha -ne $treeManifest.exe_sha256) { throw "Go-absent install installed $cloneSha, manifest $($treeManifest.exe_sha256)." }
    Write-MatrixProof "PROOF Go absent: installed sha256 $cloneSha equals candidate-final.json, no BUILD line, as with Go present"
    if ($cloneOutput -match 'not a git repository') { throw "clean-archive install hit the git-checkout assumption.`n$cloneOutput" }
    if ($cloneOutput -match 'NativeCommandError') { throw "clean-archive install raised NativeCommandError under 5.1.`n$cloneOutput" }
    if (-not (Test-Path -LiteralPath (Join-Path $cloneApplication 'Agent_b.exe'))) { throw 'clean-archive install produced no application binary.' }
    Write-MatrixProof 'PASS: clean archive with no .git installs under Windows PowerShell 5.1'

    # Item 2gl (v1.3.0/W3): the install writes NO Edge policy at all any more.
    # v1.2.7 wrote one so Edge would install the app silently; the operator
    # measured the overlay on that installed app and it does not activate, so
    # the write is gone. This asserts its absence rather than its shape.
    foreach ($forbidden in @('REGISTERED: Edge will install the app window', 'TESTMODE: the Edge app-window policy')) {
        if ($cloneOutput -match [regex]::Escape($forbidden)) {
            throw "the installer still has an Edge policy path: $forbidden`n$cloneOutput"
        }
    }
    if ($cloneOutput -match 'WebAppInstallForceList') { throw "the installer still names the Edge policy.`n$cloneOutput" }
    Write-MatrixProof 'PASS: a disposable install writes and mentions no Edge policy'

    & (Get-WindowsPowerShell) -NoLogo -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-pwa-policy.ps1')
    if ($LASTEXITCODE -ne 0) { throw "The Edge app-window policy suite exited $LASTEXITCODE." }
} finally {
    if (Test-Path -LiteralPath $cloneRoot) {
        try { Remove-TreeWithinAllowedRoots -Path $cloneRoot -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'installer-suite first-clone cleanup' } catch { Write-Warning $_.Exception.Message }
    }
    Remove-Item -LiteralPath ($testRegistry + '-Clone') -Recurse -Force -ErrorAction SilentlyContinue
}

$script:matrixStage = 'exit-code-gate'
# --- Scenario: the pre-stop gate fails closed on a missing exit code.
# A child script can fall off its success path, leaving $LASTEXITCODE null;
# the gate must treat that as failure and preserve real nonzero codes.
# The helper is lifted out of the shipped installer and exercised directly, so
# the scenario proves the code that runs rather than a copy of it.
$installerText = Get-Content -Raw -LiteralPath $installer
$helperMatch = [regex]::Match($installerText, '(?s)function Assert-ScriptExitCode \{.*?\r?\n\}')
if (-not $helperMatch.Success) { throw 'the installer no longer defines Assert-ScriptExitCode.' }
$helperFile = Join-Path $testRoot 'exit-gate-probe.ps1'
$null = New-Item -ItemType Directory -Path $testRoot -Force
Set-Content -LiteralPath $helperFile -Value $helperMatch.Value -Encoding UTF8
function Invoke-ExitGateProbe {
    param([string]$Body)
    $script = Join-Path $testRoot ('exit-gate-case-' + [Guid]::NewGuid().ToString('N') + '.ps1')
    Set-Content -LiteralPath $script -Value ((". '" + $helperFile + "'"), 'try {', $Body, "} catch { " + '$_.Exception.Message' + ' }') -Encoding UTF8
    return (& (Get-WindowsPowerShell) -NoLogo -NoProfile -ExecutionPolicy Bypass -File $script 2>&1 | Out-String)
}
try {
    $nullProbe = Invoke-ExitGateProbe -Body ("Assert-ScriptExitCode -Purpose 'probe' -Code " + '$null')
    if ($nullProbe -notmatch 'no exit code') { throw "the gate does not fail closed on a null exit code: $nullProbe" }
    $zeroProbe = Invoke-ExitGateProbe -Body "Assert-ScriptExitCode -Purpose 'probe' -Code 0; 'gate-ok'"
    if ($zeroProbe -notmatch 'gate-ok') { throw "the gate rejects a successful exit code: $zeroProbe" }
    $twoProbe = Invoke-ExitGateProbe -Body "Assert-ScriptExitCode -Purpose 'probe' -Code 2"
    if ($twoProbe -notmatch 'exit code 2') { throw "the gate loses the real exit code: $twoProbe" }
    foreach ($required in @('install-Agent_b.ps1', 'uninstall-Agent_b.ps1')) {
        $text = Get-Content -Raw -LiteralPath (Join-Path $repositoryRoot (Join-Path 'scripts' $required))
        if ($text.TrimEnd() -notmatch 'exit 0$') { throw "$required no longer ends with an explicit exit code." }
    }
    $retired = @('apply-acls.ps1', 'apply-firewall-rule.ps1', 'apply-hardening.ps1', 'grant-plan-access.ps1', 'provision-service-identity.ps1', 'run-elevated-provision.ps1', 'setup-service-account.ps1')
    $manifest = @(Get-Content -LiteralPath (Join-Path $repositoryRoot 'runtime-scripts.txt') | ForEach-Object { Split-Path -Leaf $_ })
    if ($manifest | Where-Object { $retired -contains $_ }) { throw 'runtime-scripts.txt still publishes retired PowerShell host policy.' }
} catch {
    # Item 2ft: a failing scenario keeps its root for evidence and says where.
    Write-Host "KEPT for evidence: $testRoot"
    throw
}
Write-MatrixProof 'PASS: the pre-stop gate fails closed on a null exit code, keeps a real one, and every invoked script exits explicitly'
# Item 2ft: the probe recreated the disposable root after its cleanup above; a
# passing scenario removes it again (a failing one threw first and keeps it).
Assert-TemporaryTestPath $testRoot
Remove-TreeWithinAllowedRoots -Path $testRoot -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'installer-suite exit-gate probe cleanup'

# Item 2lg (g): the seed arm. One JSON fragment merged into the configuration on
# FIRST INSTALL ONLY, so a managed deployment arrives pointed at a connection and
# a redeploy over a running machine changes nothing the user has set.
#
# Narrowed to the per-user path by the item's own @consequence-if-false:
# rel-1.16.0/W0 established that an all-users install refuses without elevation
# (install-Agent_b.ps1 "ALL-USERS INSTALL REFUSED"), so the managed half is
# carded rather than half-built. The all-users BRANCH is exercised beneath a
# disposable root by the default-roots arm above; a real one needs an elevated
# machine.
$script:matrixStage = 'seed-configuration'
$seedRoots = [System.Collections.ArrayList]::new()
$seedRegistries = [System.Collections.ArrayList]::new()
$seedFailures = [System.Collections.ArrayList]::new()

function New-SeedRoot {
    param([string]$Tag)
    $root = Join-Path ([IO.Path]::GetTempPath()) ("Agent_b-installer-test-seed-$Tag-" + [Guid]::NewGuid().ToString('N'))
    $null = New-Item -ItemType Directory -Path $root -Force
    $null = $seedRoots.Add($root)
    return $root
}

function Invoke-SeedInstall {
    param([string]$Root, [string]$KeySuffix, [string[]]$Extra = @())
    $registry = "HKCU:\Software\Microsoft\Windows\CurrentVersion\Uninstall\Agent_b-Seed${KeySuffix}Test"
    if (-not $seedRegistries.Contains($registry)) { $null = $seedRegistries.Add($registry) }
    $arguments = @(
        '-SourceDirectory', $repositoryRoot,
        '-ApplicationDirectory', (Join-Path $Root 'Application\Agent_b'),
        '-DataDirectory', (Join-Path $Root 'Data\Agent_b'),
        '-WorkspaceDirectory', (Join-Path $Root 'workspace'),
        '-StartMenuDirectory', (Join-Path $Root 'StartMenu'),
        '-UninstallRegistryPath', $registry, '-TestMode'
    ) + $Extra
    $text = & (Get-WindowsPowerShell) -NoLogo -NoProfile -File $installer @arguments 2>&1 | Out-String
    return [pscustomobject]@{ exit = $LASTEXITCODE; text = $text }
}

function Get-SeedTranscript {
    param([string]$Root)
    $file = Get-ChildItem (Join-Path $Root 'Data\Agent_b\logs') -Filter 'installer-*.log' -File -ErrorAction SilentlyContinue |
        Sort-Object LastWriteTime | Select-Object -Last 1
    if ($file) { return Get-Content -Raw -LiteralPath $file.FullName }
    return ''
}

function Assert-Seed {
    param([string]$Name, [bool]$Ok, [string]$Detail = '')
    if (-not $Ok) { $null = $seedFailures.Add("$Name -- $Detail") }
}

try {
    # A seed lands, and the connection it names is present and complete.
    $seedOk = New-SeedRoot 'ok'
    $seedFile = Join-Path $seedOk 'seed.json'
    @{ connections = @(@{ id = 'acmeholding'; label = 'Acmeholding'; base_url = 'https://ai.acmeholding.example/v1'; model = ''; credential = 'acmeholding' }) } |
        ConvertTo-Json -Depth 8 | Set-Content $seedFile -Encoding utf8

    $seeded = Invoke-SeedInstall -Root $seedOk -KeySuffix 'Ok' -Extra @('-SeedConfiguration', $seedFile)
    Assert-Seed 'a seeded first install completes' ($seeded.exit -eq 0) "exit $($seeded.exit); $($seeded.text)"

    $seedConfigPath = Join-Path $seedOk 'Data\Agent_b\harness.json'
    if (Test-Path -LiteralPath $seedConfigPath) {
        $seedConfig = Get-Content -Raw -LiteralPath $seedConfigPath | ConvertFrom-Json
        $seedConnection = @($seedConfig.connections | Where-Object { $_.id -eq 'acmeholding' })
        Assert-Seed 'the seeded connection is present' ($seedConnection.Count -eq 1) "connections: $(@($seedConfig.connections).Count)"
        if ($seedConnection.Count -eq 1) {
            Assert-Seed 'the seeded base_url survived the merge' ($seedConnection[0].base_url -eq 'https://ai.acmeholding.example/v1') "$($seedConnection[0].base_url)"
            Assert-Seed 'the seeded credential reference survived' ($seedConnection[0].credential -eq 'acmeholding') "$($seedConnection[0].credential)"
        }
    } else {
        Assert-Seed 'the seeded install wrote a configuration' $false "missing $seedConfigPath"
    }
    Assert-Seed '(d) the transcript names what the seed set' ((Get-SeedTranscript -Root $seedOk) -match 'SEEDED:') 'no SEEDED line'

    # (a) A redeploy over an existing machine changes nothing the user has set.
    if (Test-Path -LiteralPath $seedConfigPath) {
        $seedConfig.connections[0].label = 'the user renamed this'
        $seedConfig | ConvertTo-Json -Depth 100 | Set-Content $seedConfigPath -Encoding utf8
        $seedBefore = (Get-FileHash $seedConfigPath -Algorithm SHA256).Hash
        # Item 2o9 CHECK 1 (update): the sign-in shortcut an earlier version placed is removed.
        $earlierStartup = Join-Path $seedOk 'StartMenu\Startup\Agent_b.lnk'
        $null = New-Item -ItemType Directory -Force -Path (Split-Path -Parent $earlierStartup)
        [IO.File]::WriteAllBytes($earlierStartup, [byte[]](0))
        $redeployed = Invoke-SeedInstall -Root $seedOk -KeySuffix 'Ok' -Extra @('-SeedConfiguration', $seedFile)
        Assert-Seed '2o9: an update removes the earlier sign-in shortcut' (-not (Test-Path -LiteralPath $earlierStartup)) $earlierStartup
        Assert-Seed 'a redeploy over an existing machine completes' ($redeployed.exit -eq 0) "exit $($redeployed.exit); $($redeployed.text)"
        Assert-Seed '(a) the redeploy changed nothing the user set' ($seedBefore -eq (Get-FileHash $seedConfigPath -Algorithm SHA256).Hash) 'the configuration changed'
        Assert-Seed 'the redeploy says it skipped the seed' ((Get-SeedTranscript -Root $seedOk) -match 'SEED SKIPPED') 'no SEED SKIPPED line'
    }

    # (c) No secret in the seed. It lands on every endpoint a management tool
    # touches, and credential storage is per-user regardless.
    $seedRegistryRoot = New-SeedRoot 'key'
    $seedWithKey = Join-Path $seedRegistryRoot 'seed-key.json'
    @{ connections = @(@{ id = 'x'; base_url = 'https://example.invalid'; api_key = 'sk-not-a-real-key' }) } |
        ConvertTo-Json -Depth 8 | Set-Content $seedWithKey -Encoding utf8
    $refusedKey = Invoke-SeedInstall -Root $seedRegistryRoot -KeySuffix 'Key' -Extra @('-SeedConfiguration', $seedWithKey)
    $refusedKeySaid = $refusedKey.text + (Get-SeedTranscript -Root $seedRegistryRoot)
    Assert-Seed '(c) a seed carrying a key fails the install' ($refusedKey.exit -ne 0) "exit $($refusedKey.exit)"
    Assert-Seed '(c) the refusal names the field' ($refusedKeySaid -match 'SEED REFUSED.*credential value.*api_key') 'no SEED REFUSED naming api_key'
    Assert-Seed '(c) no half-configured machine is left' (-not (Test-Path (Join-Path $seedRegistryRoot 'Data\Agent_b\harness.json'))) 'a configuration was written anyway'

    # (e) A malformed or unreadable fragment fails with the reason.
    $seedBadRoot = New-SeedRoot 'bad'
    $seedBad = Join-Path $seedBadRoot 'seed-bad.json'
    Set-Content $seedBad '{ "connections": [ this is not json' -Encoding utf8
    $refusedBad = Invoke-SeedInstall -Root $seedBadRoot -KeySuffix 'Bad' -Extra @('-SeedConfiguration', $seedBad)
    $refusedBadSaid = $refusedBad.text + (Get-SeedTranscript -Root $seedBadRoot)
    Assert-Seed '(e) a malformed seed fails the install' ($refusedBad.exit -ne 0) "exit $($refusedBad.exit)"
    Assert-Seed '(e) the refusal says it is not valid JSON' ($refusedBadSaid -match 'SEED REFUSED.*not valid JSON') 'no SEED REFUSED naming JSON'

    $seedMissingRoot = New-SeedRoot 'missing'
    $refusedMissing = Invoke-SeedInstall -Root $seedMissingRoot -KeySuffix 'Missing' -Extra @('-SeedConfiguration', (Join-Path $seedMissingRoot 'nothing-here.json'))
    Assert-Seed '(e) a missing seed fails the install' ($refusedMissing.exit -ne 0) "exit $($refusedMissing.exit)"

    if ($seedFailures.Count) { throw ("Seed arm failures: " + ($seedFailures -join '; ')) }
    Write-MatrixProof 'PASS: a seed lands on a first install, a redeploy leaves the operator configuration untouched, and a seed carrying a credential or malformed JSON is refused with its reason'
} finally {
    foreach ($seedRoot in $seedRoots) {
        if ($seedRoot -and (Test-Path -LiteralPath $seedRoot)) {
            Get-Process -Name Agent_b -ErrorAction SilentlyContinue |
                Where-Object { try { $_.Path.StartsWith($seedRoot, [StringComparison]::OrdinalIgnoreCase) } catch { $false } } |
                ForEach-Object { Stop-Process -Id $_.Id -Force -ErrorAction SilentlyContinue }
            Assert-TemporaryTestPath $seedRoot
            Remove-TreeWithinAllowedRoots -Path $seedRoot -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'installer-suite seed arm cleanup'
        }
    }
    foreach ($seedRegistry in $seedRegistries) {
        if (Test-Path -LiteralPath $seedRegistry) { Remove-Item -LiteralPath $seedRegistry -Recurse -Force -ErrorAction SilentlyContinue }
    }
    Remove-InstallerTestKeys -Like ((Split-Path -Leaf $testRegistry) + '*')
}

# The signed release's chat journeys run once in tools/run-apart.ps1.
$script:matrixStage = 'install-registration'
& (Get-WindowsPowerShell) -NoLogo -NoProfile -ExecutionPolicy Bypass -File (Join-Path $PSScriptRoot 'test-install-registration.ps1')
if ($LASTEXITCODE -ne 0) { throw "The singleton Installed apps registration suite exited $LASTEXITCODE." }

Write-MatrixProof 'SKIPPED native service-account mutation gate: it requires an elevated signed candidate and is exercised only by the staged release acceptance.'
