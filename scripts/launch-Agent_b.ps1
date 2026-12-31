[CmdletBinding()]
param(
    [Alias('RootDirectory')]
    [string]$ApplicationDirectory,
    [string]$DataDirectory,
    [string]$ConfigPath,
    [string]$SessionID,
    [ValidateRange(5, 300)]
    [int]$StartupTimeoutSeconds = 120,
    [switch]$NoBrowser,
    [switch]$Detached,
    [switch]$NoPause,
    [switch]$ShowFailure,
    [switch]$Console,
    [switch]$Check,
    [switch]$AtLogon
)

$ErrorActionPreference = 'Stop'
$portConflictExitCode = 73
if ([string]::IsNullOrWhiteSpace($ApplicationDirectory)) {
    $ApplicationDirectory = Split-Path -Parent $PSScriptRoot
}
$applicationRoot = [IO.Path]::GetFullPath($ApplicationDirectory).TrimEnd('\')
if ([string]::IsNullOrWhiteSpace($DataDirectory)) {
    $DataDirectory = Join-Path ([Environment]::GetFolderPath('LocalApplicationData')) 'Agent_b'
}
$dataRoot = [IO.Path]::GetFullPath($DataDirectory).TrimEnd('\')
if ([string]::IsNullOrWhiteSpace($ConfigPath)) { $ConfigPath = Join-Path $dataRoot 'harness.json' }
$configPath = [IO.Path]::GetFullPath($ConfigPath)
$executable = Join-Path $applicationRoot 'Agent_b.exe'
$launcherErrorLog = Join-Path $dataRoot 'logs\launcher-errors.log'
$launcherLog = Join-Path $dataRoot 'logs\launcher.log'

function Show-AgentBLaunchFailure {
    param([string]$Message)
    if ([string]::IsNullOrWhiteSpace($Message) -and (Test-Path -LiteralPath $launcherErrorLog -PathType Leaf)) {
        $Message = [string](Get-Content -LiteralPath $launcherErrorLog -Tail 1)
    }
    if ([string]::IsNullOrWhiteSpace($Message)) { $Message = 'No failure detail was recorded.' }
    Write-Host "Agent_b launch failed: $Message"
    Write-Host 'Press any key to close.'
    if (-not $NoPause) { $null = [Console]::ReadKey($true) }
}

if ($ShowFailure) {
    Show-AgentBLaunchFailure
    exit 1
}

# Item 2ev: every launch decision is written down, so a second launch path
# (the sign-in start, a Start menu click) says what it did even when hidden.
function Write-LauncherRecord {
    param([string]$Message)
    Write-Host $Message
    try {
        $null = New-Item -ItemType Directory -Path (Split-Path -Parent $launcherLog) -Force
        Add-Content -LiteralPath $launcherLog -Encoding UTF8 -Value ('{0} {1}' -f [DateTime]::Now.ToString('yyyy-MM-dd HH:mm:ss zzz'), $Message)
    } catch { }
}

function Get-AgentBListener {
    param([string]$Url)
    $port = ([Uri]$Url).Port
    try {
        $owner = @(Get-NetTCPConnection -LocalAddress 127.0.0.1 -LocalPort $port -State Listen -ErrorAction Stop | Select-Object -First 1)
        if ($owner.Count) { return "PID $($owner[0].OwningProcess) answering on port $port" }
    } catch { }
    return "port $port"
}

trap {
    $message = ($_.Exception.Message -replace '[\r\n]+', ' ').Trim()
    $logged = $false
    try {
        $null = New-Item -ItemType Directory -Path (Split-Path -Parent $launcherErrorLog) -Force
        Add-Content -LiteralPath $launcherErrorLog -Encoding UTF8 -Value ('{0} {1}' -f [DateTime]::Now.ToString('yyyy-MM-dd HH:mm:ss zzz'), $message)
        $logged = $true
    } catch { }
    [Console]::Error.WriteLine("Agent_b launch failed: $message")
    if ($logged) {
        [Console]::Error.WriteLine("Details were appended to $launcherErrorLog")
    }
    if (-not $NoPause -and -not $Detached) {
        if ($script:hostWindow) {
            # Item 2x0: a server started with -window shows its own failure window.
        } elseif ($env:AGENTB_HIDDEN_REENTRY) {
            $arguments = '-NoLogo -NoProfile -ExecutionPolicy Bypass -File "' + $PSCommandPath.Replace('"', '\"') +
                '" -ApplicationDirectory "' + $applicationRoot.Replace('"', '\"') +
                '" -DataDirectory "' + $dataRoot.Replace('"', '\"') +
                '" -ConfigPath "' + $configPath.Replace('"', '\"') + '" -ShowFailure'
            Start-Process -FilePath 'powershell.exe' -ArgumentList $arguments -WindowStyle Hidden | Out-Null
        } else {
            Show-AgentBLaunchFailure -Message $message
        }
    }
    exit 1
}

function Get-AgentBUrl {
    if (-not (Test-Path -LiteralPath $configPath -PathType Leaf)) {
        return 'http://127.0.0.1:8790/'
    }
    try {
        $config = Get-Content -Raw -LiteralPath $configPath | ConvertFrom-Json
    } catch {
        $detail = ($_.Exception.Message -replace '[\r\n]+', ' ').Trim()
        if ($detail -match '(?i)access (?:is )?denied|permission denied|unauthorized') {
            throw "Permission error reading configuration ${configPath}: $detail"
        }
        throw "Configuration error in ${configPath}: $detail"
    }
    $listen = [string]$config.listen
    $separator = $listen.LastIndexOf(':')
    if ($separator -lt 0 -or $separator -eq $listen.Length - 1) {
        throw "The configured listen address is invalid: $listen"
    }
    $port = 0
    if (-not [int]::TryParse($listen.Substring($separator + 1), [ref]$port) -or $port -lt 1 -or $port -gt 65535) {
        throw "The configured listen port is invalid: $listen"
    }
    return "http://127.0.0.1:$port/"
}

function Test-AgentBEndpoint {
    param([string]$Url)
    try {
        $endpoint = [Uri]::new([Uri]$Url, 'chat')
        $response = Invoke-WebRequest -UseBasicParsing -Uri $endpoint -TimeoutSec 1
        return $response.StatusCode -eq 200
    } catch {
        return $false
    }
}

function Get-AgentBProcesses {
    return @(Get-CimInstance Win32_Process -Filter "Name='Agent_b.exe'" -ErrorAction SilentlyContinue | Where-Object {
        $_.ExecutablePath -and [IO.Path]::GetFullPath($_.ExecutablePath).Equals($executable, [StringComparison]::OrdinalIgnoreCase)
    })
}

function Assert-AgentBEndpointOwner {
    param([string]$Url)
    $port = ([Uri]$Url).Port
    $listener = @(Get-NetTCPConnection -LocalPort $port -State Listen -ErrorAction SilentlyContinue | Select-Object -First 1)
    if (-not $listener.Count) { throw "Agent_b endpoint answered on port $port but its listener could not be identified." }
    $owner = Get-CimInstance Win32_Process -Filter "ProcessId=$($listener[0].OwningProcess)" -ErrorAction SilentlyContinue
    $expectedExe = [IO.Path]::GetFullPath($executable)
    $actualExe = if ($owner -and $owner.ExecutablePath) { [IO.Path]::GetFullPath([string]$owner.ExecutablePath) } else { '' }
    $commandLine = [string]$owner.CommandLine
    if (-not $actualExe.Equals($expectedExe, [StringComparison]::OrdinalIgnoreCase) -or
        $commandLine.IndexOf($configPath, [StringComparison]::OrdinalIgnoreCase) -lt 0 -or
        $commandLine.IndexOf($applicationRoot, [StringComparison]::OrdinalIgnoreCase) -lt 0 -or
        $commandLine.IndexOf($dataRoot, [StringComparison]::OrdinalIgnoreCase) -lt 0) {
        throw "Foreign instance refused: PID $($listener[0].OwningProcess) owns port $port but does not match this install path and data root. Nothing was opened or started."
    }
    return $owner
}

# Item 2hc (v1.3.0/W2): the host window is the default way in when it can be
# opened, and the browser is the fallback when it cannot. The launcher decides
# BEFORE starting the server, from the same two facts the server itself checks:
# the pinned loader beside the exe, and an installed WebView2 runtime. The
# server re-checks and logs its own reason, so a disagreement degrades to the
# browser rather than to no window at all.
function Test-AgentBHostWindow {
    if ($env:AGENTB_NO_HOST_WINDOW) { return $false }
    $loader = Join-Path $applicationRoot 'WebView2Loader.dll'
    if (-not (Test-Path -LiteralPath $loader -PathType Leaf)) {
        Write-LauncherRecord 'HOST WINDOW: unavailable (WebView2Loader.dll is not beside the executable); opening the browser window instead'
        return $false
    }
    $clients = @(
        'HKLM:\SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
        'HKLM:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}',
        'HKCU:\SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}'
    )
    foreach ($client in $clients) {
        try {
            $pv = (Get-ItemProperty -LiteralPath $client -Name pv -ErrorAction Stop).pv
            if ($pv) { return $true }
        } catch { }
    }
    Write-LauncherRecord 'HOST WINDOW: unavailable (the WebView2 runtime is not installed); opening the browser window instead'
    return $false
}

function Show-AgentBWindow {
    param([string]$Url)
    if ($NoBrowser -or $env:AGENTB_NO_BROWSER) {
        Write-Host "UI ready: $Url"
        return
    }

    Start-Process $Url
    Write-Host 'OPENED: Agent_b in the default browser'
}

function Invoke-AgentBActivation {
	$running = @(Assert-AgentBEndpointOwner -Url $url)
	& $executable -window -config $configPath -app-root $applicationRoot -data-root $dataRoot
    if ($LASTEXITCODE -ne 0) {
        throw "Agent_b is running at $appUrl, but its host window could not be activated (handoff exited $LASTEXITCODE). Open $appUrl in a browser."
    }
    Write-LauncherRecord "asked running PID $($running[0].ProcessId) for its window; it raises or creates it and records which"
}

function Wait-AgentBHostWindow {
    param([string]$StartupLogPath, [Diagnostics.Process]$Process, [int]$Seconds = 30)
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    while ([DateTime]::UtcNow -lt $deadline) {
        $lines = if (Test-Path -LiteralPath $StartupLogPath -PathType Leaf) { @(Get-Content -LiteralPath $StartupLogPath -ErrorAction SilentlyContinue) } else { @() }
        if ($lines -match 'host window: opened') { return }
        $failure = @($lines | Where-Object { $_ -match 'host window: (?:could not open|unavailable)' } | Select-Object -Last 1)
        if ($failure.Count) {
            throw "Agent_b is running at $appUrl, but its host window did not open: $($failure[0]). Open $appUrl in a browser."
        }
        if ($Process.HasExited) {
            throw "Agent_b reached $appUrl, but exited before its host window opened. Open $appUrl in a browser if the server is still running."
        }
        Start-Sleep -Milliseconds 100
    }
    throw "Agent_b is running at $appUrl, but its host window did not report opening within $Seconds seconds. Open $appUrl in a browser."
}

function Wait-AgentBEndpoint {
    param([string]$Url, [Diagnostics.Process]$Process, [int]$Seconds)
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    while ([DateTime]::UtcNow -lt $deadline) {
        if (Test-AgentBEndpoint -Url $Url) { return 'ready' }
        if ($Process -and $Process.HasExited) { return 'exited' }
        Start-Sleep -Milliseconds 250
    }
    return 'timeout'
}

# Item 2x1 (b): a -window server that cannot start shows its own failure window and writes its own
# "Agent_b startup error:" line, then exits when the window closes or stays up past this launcher's
# wait. That failure is the server's to report; the launcher looks for the line in what the error log
# gained since this launch and, finding it, adds nothing of its own.
function Get-AgentBErrorLogLength {
    try { return (Get-Item -LiteralPath $launcherErrorLog -ErrorAction Stop).Length } catch { return 0 }
}

function Test-AgentBServerOwnsFailure {
    param([long]$Mark, [int]$Seconds)
    $deadline = [DateTime]::UtcNow.AddSeconds($Seconds)
    do {
        try {
            $stream = [IO.File]::Open($launcherErrorLog, 'Open', 'Read', 'ReadWrite')
            try {
                if ($stream.Length -ge $Mark) { $null = $stream.Seek($Mark, 'Begin') }
                if (([IO.StreamReader]::new($stream)).ReadToEnd() -match 'Agent_b startup error: ') { return $true }
            } finally { $stream.Dispose() }
        } catch { }
        if ([DateTime]::UtcNow -ge $deadline) { return $false }
        Start-Sleep -Milliseconds 250
    } while ($true)
}

function New-AgentBStartupCapture {
    $directory = Split-Path -Parent $launcherErrorLog
    $null = New-Item -ItemType Directory -Path $directory -Force
    $stamp = [DateTime]::Now.ToString('yyyyMMdd-HHmmss-fff') + '-' + [Guid]::NewGuid().ToString('N').Substring(0, 8)
    return Join-Path $directory "startup-$stamp.log"
}

function Get-AgentBStartupFailure {
    param([string]$StartupLogPath, [int]$Port)
    $lines = @()
    if ($StartupLogPath -and (Test-Path -LiteralPath $StartupLogPath -PathType Leaf)) {
        $lines = @(Get-Content -LiteralPath $StartupLogPath -ErrorAction SilentlyContinue | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })
    }
    $detail = if ($lines.Count) { ([string]$lines[-1]).Trim() } else { 'the process produced no startup diagnostic' }
    if ($detail -match '(?i)bind:|address already in use|only one usage of each socket address') {
        return "listen port $Port is already in use: $detail"
    }
    if ($detail -match '(?i)access (?:is )?denied|permission denied|unauthorized') {
        return "permission error: $detail"
    }
    if ($detail -match '(?i)config|json|unmarshal|invalid character') {
        return "configuration error: $detail"
    }
    return "startup process error: $detail"
}

$intentionalQuit = Join-Path $dataRoot 'autostart-disabled'
if ($AtLogon -and (Test-Path -LiteralPath $intentionalQuit -PathType Leaf)) {
    Write-LauncherRecord 'SIGN-IN START SKIPPED: the operator intentionally quit Agent_b; a manual start enables sign-in start again'
    exit 0
}
if (-not $AtLogon -and (Test-Path -LiteralPath $intentionalQuit -PathType Leaf)) {
    Remove-Item -LiteralPath $intentionalQuit -Force
    Write-LauncherRecord 'SIGN-IN START ENABLED: a manual start cleared the intentional-quit marker'
}

if (-not (Test-Path -LiteralPath $executable -PathType Leaf)) {
    throw "Agent_b executable is missing: $executable"
}
$url = Get-AgentBUrl
$chatPath = if ([string]::IsNullOrWhiteSpace($SessionID)) { 'chat' } else { 'chat?session=' + [Uri]::EscapeDataString($SessionID) }
$appUrl = [Uri]::new([Uri]$url, $chatPath).AbsoluteUri

if ($Check) {
    Write-Host 'Agent_b launcher check'
    Write-Host "Executable: $executable"
    Write-Host "Application root: $applicationRoot"
    Write-Host "Data root: $dataRoot"
    Write-Host "Configuration: $configPath"
    Write-Host "API base: $url"
    Write-Host "Application: $appUrl"
    Write-Host "Running instances: $((Get-AgentBProcesses).Count)"
    Write-Host "Endpoint ready: $(Test-AgentBEndpoint -Url $url)"
    Write-Host 'CHECK COMPLETE: nothing was started or stopped'
    exit 0
}

$created = $false
$mutex = [Threading.Mutex]::new($false, 'Local\Agent_b-Launch', [ref]$created)
$locked = $false
try {
    try { $locked = $mutex.WaitOne([TimeSpan]::FromSeconds(15)) } catch [Threading.AbandonedMutexException] { $locked = $true }
    if (-not $locked) {
        throw 'Another Agent_b launch is still being resolved. Wait a moment and try again.'
    }

    if (Test-AgentBEndpoint -Url $url) {
		$null = Assert-AgentBEndpointOwner -Url $url
        Write-LauncherRecord "Agent_b is already running ($(Get-AgentBListener -Url $url)); no new server was started."
        if ($NoBrowser -or $env:AGENTB_NO_BROWSER) { Write-Host "UI ready: $appUrl" } else { Invoke-AgentBActivation }
        exit 0
    }

    $existing = Get-AgentBProcesses
    if ($existing.Count) {
        Write-LauncherRecord "Agent_b is already running as process $($existing[0].ProcessId) and not answering yet; waiting for its UI instead of starting another instance."
        $state = Wait-AgentBEndpoint -Url $url -Seconds $StartupTimeoutSeconds
        if ($state -eq 'ready') {
            if ($NoBrowser -or $env:AGENTB_NO_BROWSER) { Write-Host "UI ready: $appUrl" } else { Invoke-AgentBActivation }
            exit 0
        }
        $existing = Get-AgentBProcesses
        if ($existing.Count) {
            throw "Agent_b process $($existing[0].ProcessId) is still running but $url is not responding. It was not closed because it may own an active task. Close its console or end that process, then launch Agent_b again."
        }
        Write-Host 'The earlier Agent_b process exited; starting a fresh instance.'
    }

    $identity = [Security.Principal.WindowsIdentity]::GetCurrent()
    $principal = [Security.Principal.WindowsPrincipal]::new($identity)
    if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
        throw 'Agent_b must be launched normally, not from an elevated terminal or Run as administrator.'
    }

    if ($Detached) {
        Write-Host 'Starting Agent_b in the background.'
    } else {
        Write-Host 'Starting Agent_b. Close this window or press Ctrl+C to stop it.'
    }
    # Item 2gw (v1.2.5): the startup log is written whichever way this is
    # launched. It used to be created only on the detached path, so a start
    # that failed in the foreground - or from Explorer - left no reason behind.
    $startupCapture = New-AgentBStartupCapture
    $configArgument = '-config "' + $configPath.Replace('"', '\"') + '" -app-root "' + $applicationRoot.Replace('"', '\"') + '" -data-root "' + $dataRoot.Replace('"', '\"') + '"'
    # Item 2hc: our own window, when it can be opened. The server re-checks and
    # logs its own reason, so this decision is a preference, not a promise.
    $script:hostWindow = (-not $NoBrowser -and -not $env:AGENTB_NO_BROWSER -and (Test-AgentBHostWindow))
    if ($script:hostWindow) { $configArgument += ' -window' }
    if ($script:hostWindow -or $AtLogon) { $configArgument += ' -desktop-tray' }
    if ($startupCapture) {
        $configArgument += ' -startup-log "' + $startupCapture.Replace('"', '\"') + '"'
    }
    $errorLogMark = Get-AgentBErrorLogLength
    if ($Detached -or -not $Console) {
        # The GUI-subsystem executable cannot acquire a console. Start-Process
        # uses ShellExecute here, so the detached child also inherits no output
        # handles from a caller that is capturing the launcher.
        $process = Start-Process -FilePath $executable -ArgumentList $configArgument -WorkingDirectory $dataRoot -WindowStyle Hidden -PassThru
    } else {
        # The foreground console start is unchanged: its window is the
        # operator's, and closing it is meant to stop the server.
        $process = Start-Process -FilePath $executable -ArgumentList $configArgument -WorkingDirectory $dataRoot -NoNewWindow -PassThru
    }
    $state = Wait-AgentBEndpoint -Url $url -Process $process -Seconds $StartupTimeoutSeconds
    # The server's own wait for its listener ends at about the same moment as this one.
    if ($script:hostWindow -and $state -ne 'ready' -and (Test-AgentBServerOwnsFailure -Mark $errorLogMark -Seconds $(if ($state -eq 'timeout') { 15 } else { 0 }))) {
        exit 1
    }
    if ($state -eq 'exited') {
        $process.WaitForExit()
        $detail = Get-AgentBStartupFailure -StartupLogPath $startupCapture -Port ([Uri]$url).Port
		if ($detail -match '^listen port \d+ is already in use:') {
			[Console]::Error.WriteLine("Agent_b failed to start: $detail (exit code $($process.ExitCode)). Diagnostics: $startupCapture")
			exit $portConflictExitCode
		}
        throw "Agent_b failed to start: $detail (exit code $($process.ExitCode)). Diagnostics: $startupCapture"
    }
    if ($state -eq 'timeout') {
		throw "Agent_b process $($process.Id) did not answer at $url within $StartupTimeoutSeconds seconds. The process was left running for diagnosis."
    } else {
        Write-LauncherRecord "Agent_b is ready at $appUrl ($(Get-AgentBListener -Url $url)); started as process $($process.Id)."
        if ($script:hostWindow) {
            # The server opened its own window in its own process; opening a
            # browser too would give the operator two of the same thing.
            Wait-AgentBHostWindow -StartupLogPath $startupCapture -Process $process
            Write-LauncherRecord 'OPENED: Agent_b host window'
        } else {
            Show-AgentBWindow -Url $appUrl
        }
    }
} finally {
    if ($locked) { $mutex.ReleaseMutex() }
    $mutex.Dispose()
}

if ($Detached) {
    Write-Host "Agent_b is running in the background as process $($process.Id)."
    exit 0
}

$process.WaitForExit()
$exitCode = $null
try { $exitCode = $process.ExitCode } catch { $exitCode = $null }
if ($null -eq $exitCode) {
    # rel-1.16.0 left "Agent_b stopped with exit code ." in the operator log
    # twice. An absent code is not a blank: it means the process was ended from
    # outside, or its window closed, or Windows would not report a code, and the
    # reader of this line needs to be told which rather than shown a gap.
    throw "Agent_b stopped without reporting an exit code: it was ended from outside, its window was closed, or Windows did not report one. See the launcher log beside this message."
}
if ($exitCode -ne 0) {
    throw "Agent_b stopped with exit code $exitCode."
}
Write-Host 'Agent_b stopped.'
exit 0
