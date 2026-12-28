[CmdletBinding()]
param(
    [Parameter(Mandatory=$true)][string]$FromSetup,
    [Parameter(Mandatory=$true)][string]$ToSetup,
    [Parameter(Mandatory=$true)][string]$EvidenceDirectory,
    [switch]$RequireWindow,
    [switch]$Lifecycle
)
$ErrorActionPreference = 'Stop'
$env:AGENTB_FIXTURE_TELEMETRY = '1'
$repository = Split-Path -Parent $PSScriptRoot
. (Join-Path $repository 'tests/suite-production-guard.ps1')
. (Join-Path $repository 'scripts/removal-guard.ps1')
Add-Type -AssemblyName System.Drawing
Add-Type -Namespace AgentBInvariant -Name Desktop -MemberDefinition @'
public delegate bool EnumDesktopProc(System.IntPtr hwnd, System.IntPtr value);
[System.Runtime.InteropServices.StructLayout(System.Runtime.InteropServices.LayoutKind.Sequential, CharSet=System.Runtime.InteropServices.CharSet.Unicode)]
public struct STARTUPINFO { public int cb; public string reserved, desktop, title; public int x,y,xs,ys,xc,yc,fill,flags; public short show,cb2; public System.IntPtr reserved2,input,output,error; }
[System.Runtime.InteropServices.StructLayout(System.Runtime.InteropServices.LayoutKind.Sequential)]
public struct PROCESS_INFORMATION { public System.IntPtr process, thread; public int pid, tid; }
[System.Runtime.InteropServices.DllImport("user32.dll", CharSet=System.Runtime.InteropServices.CharSet.Unicode, SetLastError=true)] public static extern System.IntPtr CreateDesktop(string name, System.IntPtr device, System.IntPtr mode, uint flags, uint access, System.IntPtr attributes);
[System.Runtime.InteropServices.DllImport("user32.dll", SetLastError=true)] public static extern bool EnumDesktopWindows(System.IntPtr desktop, EnumDesktopProc callback, System.IntPtr value);
[System.Runtime.InteropServices.DllImport("user32.dll")] public static extern uint GetWindowThreadProcessId(System.IntPtr hwnd, out uint pid);
[System.Runtime.InteropServices.DllImport("user32.dll")] public static extern bool IsWindowVisible(System.IntPtr hwnd);
[System.Runtime.InteropServices.DllImport("user32.dll", CharSet=System.Runtime.InteropServices.CharSet.Unicode)] public static extern int GetClassName(System.IntPtr hwnd, System.Text.StringBuilder value, int length);
[System.Runtime.InteropServices.DllImport("user32.dll", CharSet=System.Runtime.InteropServices.CharSet.Unicode)] public static extern int GetWindowText(System.IntPtr hwnd, System.Text.StringBuilder value, int length);
[System.Runtime.InteropServices.DllImport("user32.dll")] public static extern bool CloseDesktop(System.IntPtr desktop);
[System.Runtime.InteropServices.DllImport("kernel32.dll", CharSet=System.Runtime.InteropServices.CharSet.Unicode, SetLastError=true)] public static extern bool CreateProcess(string app, string command, System.IntPtr pa, System.IntPtr ta, bool inherit, uint flags, System.IntPtr environment, string cwd, ref STARTUPINFO startup, out PROCESS_INFORMATION process);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern bool TerminateProcess(System.IntPtr process, uint exitCode);
[System.Runtime.InteropServices.DllImport("kernel32.dll", CharSet=System.Runtime.InteropServices.CharSet.Unicode)] public static extern System.IntPtr CreateJobObject(System.IntPtr attributes, string name);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern bool AssignProcessToJobObject(System.IntPtr job, System.IntPtr process);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern bool TerminateJobObject(System.IntPtr job, uint exitCode);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern uint ResumeThread(System.IntPtr thread);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern uint WaitForSingleObject(System.IntPtr handle, uint milliseconds);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern bool CloseHandle(System.IntPtr handle);
[System.Runtime.InteropServices.DllImport("kernel32.dll")] public static extern bool GetExitCodeProcess(System.IntPtr handle, out uint code);
[System.Runtime.InteropServices.StructLayout(System.Runtime.InteropServices.LayoutKind.Sequential)] public struct RECT { public int Left, Top, Right, Bottom; }
[System.Runtime.InteropServices.DllImport("user32.dll")] public static extern bool GetWindowRect(System.IntPtr hwnd, out RECT rect);
[System.Runtime.InteropServices.DllImport("user32.dll")] public static extern bool PrintWindow(System.IntPtr hwnd, System.IntPtr dc, uint flags);
'@
function Free-Port {
    $probe = [Net.Sockets.TcpListener]::new([Net.IPAddress]::Loopback, 0)
    try { $probe.Start(); $port = ([Net.IPEndPoint]$probe.LocalEndpoint).Port } finally { $probe.Stop() }
    if ($port -eq 8790) { throw 'Unexpected production port' }
    return $port
}

function Open-OnPrivateDesktop([string]$File, [string[]]$Arguments, [string]$WorkingDirectory) {
    $startup = [AgentBInvariant.Desktop+STARTUPINFO]::new()
    $startup.cb = [Runtime.InteropServices.Marshal]::SizeOf($startup)
    $startup.desktop = $desktopName
    $process = [AgentBInvariant.Desktop+PROCESS_INFORMATION]::new()
    $command = '"' + $File + '" ' + (($Arguments | ForEach-Object { '"' + $_ + '"' }) -join ' ')
    if (-not [AgentBInvariant.Desktop]::CreateProcess($File, $command, [IntPtr]::Zero, [IntPtr]::Zero, $false, 0x08000404, [IntPtr]::Zero, $WorkingDirectory, [ref]$startup, [ref]$process)) {
        throw "Private desktop start failed: $([Runtime.InteropServices.Marshal]::GetLastWin32Error())"
    }
    try {
        if (-not [AgentBInvariant.Desktop]::AssignProcessToJobObject($job, $process.process)) {
            [void][AgentBInvariant.Desktop]::TerminateProcess($process.process,1)
            throw 'Could not scope the disposable process'
        }
        [void][AgentBInvariant.Desktop]::ResumeThread($process.thread)
    } finally {
        [void][AgentBInvariant.Desktop]::CloseHandle($process.thread)
    }
    $processHandles.Add($process.process)
    return [pscustomobject]@{ Command=$command; ID=$process.pid; Handle=$process.process }
}

function Wait-Setup($Process) {
    if ([AgentBInvariant.Desktop]::WaitForSingleObject($Process.Handle, 300000) -ne 0) {
        throw 'Disposable setup did not finish'
    }
    [uint32]$code = 0
    if (-not [AgentBInvariant.Desktop]::GetExitCodeProcess($Process.Handle, [ref]$code)) {
        throw 'Could not read setup exit code'
    }
    return $code
}

function Find-HostWindow([int]$ProcessID) {
    $script:foundWindow = [IntPtr]::Zero
    $callback = [AgentBInvariant.Desktop+EnumDesktopProc]{
        param($window,$unused)
        [uint32]$owner = 0
        [void][AgentBInvariant.Desktop]::GetWindowThreadProcessId($window,[ref]$owner)
        if ($owner -eq $ProcessID -and [AgentBInvariant.Desktop]::IsWindowVisible($window)) {
            $name = [Text.StringBuilder]::new(128)
            [void][AgentBInvariant.Desktop]::GetClassName($window,$name,$name.Capacity)
            if ($name.ToString() -eq 'Agent_b-host-window') {
                $script:foundWindow = $window
                return $false
            }
        }
        return $true
    }
    [void][AgentBInvariant.Desktop]::EnumDesktopWindows($desktop,$callback,[IntPtr]::Zero)
    return $script:foundWindow
}

function Save-HostWindow([int]$ProcessID, [string]$Path) {
    $window = Find-HostWindow $ProcessID
    if ($window -eq [IntPtr]::Zero) { return $false }
    $rectangle = [AgentBInvariant.Desktop+RECT]::new()
    if (-not [AgentBInvariant.Desktop]::GetWindowRect($window, [ref]$rectangle)) { return $false }
    $width = $rectangle.Right - $rectangle.Left
    $height = $rectangle.Bottom - $rectangle.Top
    if ($width -le 0 -or $height -le 0) { return $false }
    $bitmap = [Drawing.Bitmap]::new($width, $height)
    $graphics = [Drawing.Graphics]::FromImage($bitmap)
    try {
        $dc = $graphics.GetHdc()
        try { $result = [AgentBInvariant.Desktop]::PrintWindow($window,$dc,2) }
        finally { $graphics.ReleaseHdc($dc) }
        if (!$result -or (Find-HostWindow $ProcessID) -ne $window) { return $false }
        # The native shell is visible before WebView2 draws and may be replaced
        # by a retry. A solid client area is not proof of a reopened app.
        $minimum = 765
        $maximum = 0
        for ($row = 1; $row -lt 20; $row++) {
            for ($column = 1; $column -lt 20; $column++) {
                $pixel = $bitmap.GetPixel([int][Math]::Floor($width * $column / 20), [int][Math]::Floor($height * $row / 20))
                $brightness = [int]$pixel.R + [int]$pixel.G + [int]$pixel.B
                $minimum = [Math]::Min($minimum, $brightness)
                $maximum = [Math]::Max($maximum, $brightness)
            }
        }
        if ($maximum - $minimum -lt 48) { return $false }
        $bitmap.Save($Path, [Drawing.Imaging.ImageFormat]::Png)
        return $true
    } finally {
        $graphics.Dispose()
        $bitmap.Dispose()
    }
}

$FromSetup = (Resolve-Path -LiteralPath $FromSetup).Path
$ToSetup = (Resolve-Path -LiteralPath $ToSetup).Path
$EvidenceDirectory = [IO.Path]::GetFullPath($EvidenceDirectory)
$null = New-Item -ItemType Directory -Path $EvidenceDirectory -Force
$expected = Get-Content -LiteralPath (Join-Path (Split-Path -Parent $ToSetup) 'release.json') -Raw | ConvertFrom-Json
if ((Get-FileHash -LiteralPath $ToSetup -Algorithm SHA256).Hash -ne $expected.sha256) { throw 'Candidate setup digest differs from its release manifest' }
if ((Get-AuthenticodeSignature -LiteralPath $FromSetup).Status -ne 'Valid' -or (Get-AuthenticodeSignature -LiteralPath $ToSetup).Status -ne 'Valid') {
    throw 'Both setup packages must have valid signatures'
}
$rows = [Collections.Generic.List[object]]::new()
foreach ($route in @('app-update','setup','quiet') + @('rollback','sign-in' | Where-Object { $Lifecycle })) {
    $root = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-private-upgrade-' + [Guid]::NewGuid().ToString('N'))
    $profileRoot = Join-Path $root 'LocalAppData'
    $application = Join-Path $profileRoot 'Programs\Agent_b'
    $data = Join-Path $profileRoot 'Agent_b'
    $workspace = Join-Path $data 'workspace'
    $launchExe = Join-Path $application 'Agent_b.exe'
    $configuration = Join-Path $data 'harness.json'
    $registry = 'HKCU:\Software\Agent_b-Installer-Test-' + [Guid]::NewGuid().ToString('N')
    Assert-AgentBSuiteLaunch -ApplicationRoot $application -DataRoot $data -SuiteRoots @($root)
    $null = New-Item -ItemType Directory -Path $root,$data,$workspace,$profileRoot -Force
    $desktopName = 'AgentBUpgrade-' + [Guid]::NewGuid().ToString('N')
    $desktop = [AgentBInvariant.Desktop]::CreateDesktop($desktopName,[IntPtr]::Zero,[IntPtr]::Zero,0,0x01ff,[IntPtr]::Zero)
    if ($desktop -eq [IntPtr]::Zero) { throw 'Could not create a private desktop' }
    $job = [AgentBInvariant.Desktop]::CreateJobObject([IntPtr]::Zero,$null)
    $processHandles = [Collections.Generic.List[IntPtr]]::new()
    $listener = $null; $serve = $null; $async = $null
    $previousFeed = $env:AGENTB_UPDATE_FIXTURE_URL
    $previousLocalAppData = $env:LOCALAPPDATA
    $savedNoWindow = $env:AGENT_B_INSTALL_NO_BROWSER
    $env:AGENT_B_INSTALL_NO_BROWSER = $null
    $env:LOCALAPPDATA = $profileRoot
    $beforeInstall = @('--install','--install-data',$data,
        '-NativeTestMode','-ApplicationDirectory',$application,'-DataDirectory',$data,'-WorkspaceDirectory',$workspace,
        '-StartMenuDirectory',(Join-Path $root 'StartMenu'),'-SendToDirectory',(Join-Path $root 'SendTo'),
        '-OperatorLocalAppData',$profileRoot,'-UninstallRegistryPath',$registry)
    $command = ''; $upgradeExit = $null; $visible = $false; $fault = ''
    try {
        if ($job -eq [IntPtr]::Zero) { throw 'Could not create disposable job' }
        $installSource = if ($route -eq 'sign-in') { $ToSetup } else { $FromSetup }
        $oldSetup = Open-OnPrivateDesktop $installSource ($beforeInstall + @('--quiet','-NoStart')) $root
        if ((Wait-Setup $oldSetup) -ne 0 -or -not (Test-Path -LiteralPath $launchExe)) { throw 'Previous signed setup did not install in its fixture' }
        $installedBefore = (Get-FileHash -LiteralPath $launchExe -Algorithm SHA256).Hash
        if ($installedBefore -ne (Get-FileHash -LiteralPath $installSource -Algorithm SHA256).Hash) { throw 'Previous install bytes differ from the signed setup' }
        $port = Free-Port
        $config = Get-Content -Raw -LiteralPath $configuration | ConvertFrom-Json
        $config.listen = "127.0.0.1:$port"
        $config.workspace = $workspace
        $config.log_dir = Join-Path $data 'logs'
        $config.updates.auto_check = $route -eq 'app-update'
        $config | Add-Member -NotePropertyName telemetry -NotePropertyValue ([pscustomobject]@{enabled=$false}) -Force
        [IO.File]::WriteAllText($configuration,($config | ConvertTo-Json -Depth 40),[Text.UTF8Encoding]::new($false))
        if ($route -eq 'app-update') {
            $feedPort = Free-Port
            $feed = "http://127.0.0.1:$feedPort"
            $manifest = Join-Path (Split-Path -Parent $ToSetup) 'release.json'
            $latest = @{tag_name=$expected.version;assets=@(@{name='release.json';browser_download_url="$feed/release.json"},@{name='Agent_b-setup.exe';browser_download_url="$feed/Agent_b-setup.exe"})} | ConvertTo-Json -Depth 5
            $listener = [Net.HttpListener]::new()
            $listener.Prefixes.Add("$feed/")
            $listener.Start()
            $serve = [powershell]::Create()
            $null = $serve.AddScript({
                param($listener,$manifest,$setup,$latest)
                while ($listener.IsListening) {
                    try { $reply = $listener.GetContext() } catch { break }
                    $response = $reply.Response
                    try {
                        switch ($reply.Request.Url.AbsolutePath) {
                            '/latest.json' { $bytes = [Text.Encoding]::UTF8.GetBytes($latest); $response.ContentType='application/json' }
                            '/release.json' { $bytes = [IO.File]::ReadAllBytes($manifest); $response.ContentType='application/json' }
                            '/Agent_b-setup.exe' { $bytes = [IO.File]::ReadAllBytes($setup); $response.ContentType='application/octet-stream' }
                            default { $response.StatusCode=404; $bytes=@() }
                        }
                        $response.ContentLength64 = $bytes.Length
                        if ($bytes.Length) { $response.OutputStream.Write($bytes,0,$bytes.Length) }
                    } finally { $response.Close() }
                }
            }).AddArgument($listener).AddArgument($manifest).AddArgument($ToSetup).AddArgument($latest)
            $async = $serve.BeginInvoke()
            $env:AGENTB_UPDATE_FIXTURE_URL = "$feed/latest.json"
        }
        $start = @('-config',$configuration,'-app-root',$application,'-data-root',$data)
        if ($route -eq 'sign-in') {
            $signIn = Open-OnPrivateDesktop $launchExe ($start + @('-installed-launch','-at-logon')) $root
            if ((Wait-Setup $signIn) -ne 0) { throw 'Sign-in launch failed' }
            $server = Get-Process -Name Agent_b -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $launchExe } | Select-Object -First 1
            if (!$server -or (Find-HostWindow $server.Id) -ne [IntPtr]::Zero) { throw 'Sign-in did not leave a windowless server' }
            $old = Open-OnPrivateDesktop $launchExe ($start + @('-installed-launch','-window')) $root
        } else {
            $old = Open-OnPrivateDesktop $launchExe ($start + '-window') $root
        }
        $deadline = [DateTime]::UtcNow.AddSeconds(45)
        do {
            $initial = Find-HostWindow $(if ($route -eq 'sign-in') { $server.Id } else { $old.ID })
            if ($initial -ne [IntPtr]::Zero) { break }
            Start-Sleep -Milliseconds 200
        } while ([DateTime]::UtcNow -lt $deadline)
        if ($initial -eq [IntPtr]::Zero) { throw 'Installed build did not open a native private window' }
        if ($route -eq 'sign-in') {
            $command = $signIn.Command + ' then ' + $old.Command
            do {
                $visible = Save-HostWindow $server.Id (Join-Path $EvidenceDirectory "$route.png")
                if ($visible) { break }
                Start-Sleep -Milliseconds 250
            } while ([DateTime]::UtcNow -lt $deadline)
            if (!$visible) { $fault = 'Sign-in did not open a capturable native window with rendered content' }
            continue
        }
        if ($route -eq 'app-update') {
            $base = "http://127.0.0.1:$port"
            $session = New-Object Microsoft.PowerShell.Commands.WebRequestSession
            $page = Invoke-WebRequest -UseBasicParsing -Uri "$base/chat" -WebSession $session -TimeoutSec 20
            $token = [regex]::Match([string]$page.Content,'<meta name="agentb-mutation-token" content="([^"]+)">').Groups[1].Value
            if (!$token) { throw 'No fixture mutation token' }
            $headers = @{'X-AgentB-Mutation-Token'=$token}
            $check = Invoke-WebRequest -UseBasicParsing -Uri "$base/api/update" -WebSession $session -Method Post -Headers $headers -ContentType 'application/json' -Body '{"action":"check"}' -TimeoutSec 30
            if (($check.Content | ConvertFrom-Json).version -ne $expected.version) { throw 'Fixture updater did not see the signed candidate' }
            $reply = Invoke-WebRequest -UseBasicParsing -Uri "$base/api/update" -WebSession $session -Method Post -Headers $headers -ContentType 'application/json' -Body '{"action":"install"}' -TimeoutSec 180
            if ($reply.StatusCode -ne 202) { throw 'Fixture updater did not start the candidate' }
        } else {
            $arguments = $beforeInstall
            if ($route -eq 'quiet') { $arguments += '--quiet' }
            if ($route -eq 'rollback') {
                $arguments = @($arguments | Where-Object { $_ -ne '-NativeTestMode' })
                $arguments += @('--quiet', '-TestMode', '-ForcePostStopVerificationFailure')
            }
            $upgrade = Open-OnPrivateDesktop $ToSetup $arguments $root
            $command = $upgrade.Command
            $upgradeExit = Wait-Setup $upgrade
        }
        $deadline = [DateTime]::UtcNow.AddSeconds(40)
        do {
            $scoped = @(Get-Process -Name Agent_b -ErrorAction SilentlyContinue | Where-Object { $_.Path -eq $launchExe -and $_.Id -ne $old.ID })
            if ($route -eq 'app-update' -and !$command) {
                $downloaded = Join-Path (Join-Path (Join-Path $data 'updates') $expected.version) 'Agent_b-setup.exe'
                $updateProcess = Get-CimInstance Win32_Process -Filter "Name='Agent_b-setup.exe'" | Where-Object { $_.ExecutablePath -eq $downloaded } | Select-Object -First 1
                if ($updateProcess) { $command = $updateProcess.CommandLine }
            }
            foreach ($new in $scoped) {
                if (Save-HostWindow $new.Id (Join-Path $EvidenceDirectory "$route.png")) {
                    $visible = $true
                    break
                }
            }
            if ($visible -or ($scoped.Count -and $route -eq 'quiet' -and -not $RequireWindow)) { break }
            Start-Sleep -Milliseconds 250
        } while ([DateTime]::UtcNow -lt $deadline)
        if (!$visible) { $fault = 'Replacement did not open a capturable native window with rendered content' }
        $expectedDigest = if ($route -eq 'rollback') { $installedBefore } else { $expected.sha256 }
        if ((Get-FileHash -LiteralPath $launchExe -Algorithm SHA256).Hash -ne $expectedDigest) {
            $fault = 'Installed executable digest differs from the expected signed package'
        }
        if ($route -eq 'rollback') {
            $progress = Get-Content -LiteralPath (Join-Path $data 'install-progress.jsonl') -Tail 1 | ConvertFrom-Json
            if (!$upgradeExit -or $progress.text -notmatch 'verif') { $fault = 'Forced failure did not return a verification reason' }
        } elseif ($RequireWindow) {
            $lastTranscript = Get-ChildItem -LiteralPath (Join-Path $data 'logs') -Filter 'installer-*.log' |
                Sort-Object LastWriteTime | Select-Object -Last 1
            if (!$lastTranscript -or (Get-Content -Raw -LiteralPath $lastTranscript.FullName) -match '\bfailure\b') {
                $fault = 'Successful update did not have a clean installer transcript'
            }
        }
    } catch { $fault = $_.Exception.Message }
    finally {
        if ($listener) { $listener.Close() }
        if ($serve) {
            if ($async) { $null = $serve.EndInvoke($async) }
            $serve.Dispose()
        }
        $env:AGENTB_UPDATE_FIXTURE_URL = $previousFeed
        $env:LOCALAPPDATA = $previousLocalAppData
        $env:AGENT_B_INSTALL_NO_BROWSER = $savedNoWindow
        $lines = @()
        Get-ChildItem -LiteralPath (Join-Path $data 'logs') -File -ErrorAction SilentlyContinue | Where-Object { $_.Name -match '^(installer-.*|launcher|launcher-errors)\.log$' } | ForEach-Object {
            Copy-Item -LiteralPath $_.FullName -Destination (Join-Path $EvidenceDirectory "$route-$($_.Name)")
            $lines += Get-Content -LiteralPath $_.FullName | Where-Object { $_ -match 'AUTOSTART|host window:|RELAUNCH REQUIRED|FAILED' } | ForEach-Object { $_.ToString() }
        }
        $rows.Add([pscustomobject]@{route=$route; command=$command; exit=$upgradeExit; window=$visible; issue=$fault; lines=$lines})
        $rows[$rows.Count-1] | ConvertTo-Json -Depth 5 -Compress | Write-Host
        if ($job -ne [IntPtr]::Zero) { [void][AgentBInvariant.Desktop]::TerminateJobObject($job,0) }
        foreach ($handle in $processHandles) { [void][AgentBInvariant.Desktop]::WaitForSingleObject($handle,15000); [void][AgentBInvariant.Desktop]::CloseHandle($handle) }
        if ($job -ne [IntPtr]::Zero) { [void][AgentBInvariant.Desktop]::CloseHandle($job) }
        [void][AgentBInvariant.Desktop]::CloseDesktop($desktop)
        if (Test-Path -LiteralPath $registry) { Remove-Item -LiteralPath $registry -Force -ErrorAction SilentlyContinue }
        if ($route -eq 'app-update') {
            $digest = [Security.Cryptography.SHA256]::Create()
            try { $bytes = $digest.ComputeHash([Text.Encoding]::UTF8.GetBytes($data)) } finally { $digest.Dispose() }
            $suffix = ([BitConverter]::ToString($bytes, 0, 4) -replace '-', '').ToLowerInvariant()
            $updateRegistry = 'HKCU:\Software\Agent_b-Installer-Test-' + $suffix
            if (Test-Path -LiteralPath $updateRegistry) { Remove-Item -LiteralPath $updateRegistry -Force -ErrorAction SilentlyContinue }
        }
        try { Remove-TreeWithinAllowedRoots -Path $root -AllowedRoots @([IO.Path]::GetTempPath()) -Purpose 'private upgrade fixture' }
        catch { Write-Warning $_ }
    }
}
[IO.File]::WriteAllText((Join-Path $EvidenceDirectory 'private-upgrade.json'), ($rows.ToArray() | ConvertTo-Json -Depth 6),[Text.UTF8Encoding]::new($false))
if ($RequireWindow) {
    $failed = @($rows | Where-Object {
        $expectedExit = if ($_.route -eq 'rollback') { 1 } else { 0 }
        !$_.window -or $_.issue -or ($null -ne $_.exit -and $_.exit -ne $expectedExit)
    })
    if ($failed.Count) {
        throw ('SIGNED UPGRADE WINDOW REFUSED: ' + (($failed | ForEach-Object { $_.route + ' ' + $_.issue }) -join '; '))
    }
    Write-Host ('SIGNED UPGRADE WINDOW: each route opened a native window with rendered content: ' + ($rows.route -join ', '))
}
