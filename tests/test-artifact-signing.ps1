[CmdletBinding()]
param([string]$TimestampedProbe, [string]$Previous, [string]$Candidate)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\..\tools\artifact-signing.ps1"
. "$PSScriptRoot\..\tools\deploy-candidate-state.ps1"

function Test-ArtifactProfilePin {
    $directory = Join-Path ([IO.Path]::GetTempPath()) ('artifact-pin-' + [guid]::NewGuid())
    $null = New-Item -ItemType Directory -Path $directory
    $path = Join-Path $directory 'profile.json'
    function Get-ArtifactRoot { $directory }
    try {
        try { Get-ArtifactProfile; throw 'Missing pin was accepted' }
        catch { if ($_.Exception.Message -notlike 'SIGNING REFUSED: [[]profile_missing[]]*') { throw } }
        Set-Content -LiteralPath $path -Value 'invalid JSON fixture'
        try { Get-ArtifactProfile; throw 'Invalid pin was accepted' }
        catch { if ($_.Exception.Message -notlike 'SIGNING REFUSED: [[]profile_mismatch[]]*') { throw } }
        @{Account='someone@example.org'; Tenant='00000000-0000-4000-8000-000000000001'; Subscription='00000000-0000-4000-8000-000000000002'; EKU='1.3.6.1.4.1.311.97.1.2.3.4'} |
            ConvertTo-Json | Set-Content -LiteralPath $path
        if ((Get-ArtifactProfile).Account -ne 'someone@example.org') { throw 'The release pin was not read' }
    } finally {
        if (Test-Path -LiteralPath $path) { Remove-Item -LiteralPath $path }
        Remove-Item -LiteralPath $directory
    }
    Write-Output 'Test-ArtifactProfilePin PASS'
}

function Test-DedicatedCliLogin {
    $pin = @{Account='personal-fixture'; Tenant='personal'; Subscription='expected'}
    $dedicated = Join-Path ([IO.Path]::GetTempPath()) ('artifact-login-' + [guid]::NewGuid())
    $null = New-Item -ItemType Directory -Path $dedicated
    $profilePath = Join-Path $dedicated 'azureProfile.json'
    $previous = $env:AZURE_CONFIG_DIR
    $fake = @{Calls=0; Exit=0; Detail=''; Missing=$false}
    function Get-ArtifactProfile { $pin }
    function Get-ArtifactCliDirectory { $dedicated }
    function Get-AzContext { throw 'The PowerShell context was consulted' }
    function Get-Command($Name, $ErrorAction) {
        if ($Name -eq 'az' -and $fake.Missing) { return }
        Microsoft.PowerShell.Core\Get-Command -Name $Name -ErrorAction $ErrorAction
    }
    function Start-Sleep { }
    function az {
        if ($env:AZURE_CONFIG_DIR -ne $dedicated -or $args -notcontains 'get-access-token' -or $args -contains '--tenant' -or
            $args -notcontains $pin.Subscription -or $args -notcontains 'none') { throw 'Unexpected CLI invocation' }
        $fake.Calls++
        $global:LASTEXITCODE = $fake.Exit
        if ($fake.Detail) { $fake.Detail }
    }
    function Assert-LoginRefused([scriptblock]$Action, [string]$Class, [string]$Code = '', [switch]$NeedsLogin) {
        try { & $Action; throw 'Login unexpectedly accepted' }
        catch {
            $message = $_.Exception.Message
            if (!$message.StartsWith("SIGNING REFUSED: [$Class] ") -or $message -match '[\r\n]|private-fixture') { throw }
            if ($Code -and !$message.Contains($Code)) { throw }
            if ($NeedsLogin) {
                if ($message -notmatch 'az login --tenant personal --output none' -or $message -match '--use-device-code' -or
                    $message -notmatch 'core.enable_broker_on_windows=false' -or $message -notmatch '--subscription expected') { throw }
            } elseif ($message -match 'az login') { throw }
        }
    }
    try {
        $env:AZURE_CONFIG_DIR = Join-Path $dedicated 'other-tenant'
        Assert-LoginRefused { Invoke-ArtifactSigning -Root $PSScriptRoot -BinaryOnly } 'profile_missing'
        if ($env:AZURE_CONFIG_DIR -ne (Join-Path $dedicated 'other-tenant') -or $fake.Calls) { throw 'Missing profile did not fail before authentication' }
        $env:AZURE_CONFIG_DIR = $dedicated
        $fake.Missing = $true
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'cli_missing'
        $fake.Missing = $false
        $profile = @{isDefault=$true; id=$pin.Subscription; tenantId=$pin.Tenant; user=@{type='user'; name=$pin.Account}}
        foreach ($field in 'id','tenantId','user') {
            $wrong = $profile.Clone()
            $wrong[$field] = 'wrong'
            @{subscriptions=@($wrong)} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $profilePath
            Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'profile_mismatch'
        }
        if ($fake.Calls) { throw 'A mismatched profile reached the token request' }
        @{subscriptions=@($profile)} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $profilePath
        Assert-ArtifactCliLogin $pin
        $fake.Exit = 1
        $fake.Detail = 'NameResolutionError: private-fixture'
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'network'
        if ($fake.Calls -ne 3) { throw 'The network check did not retry exactly once' }
        $fake.Detail = 'AADSTS70043: private-fixture'
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'azure_refused' 'AADSTS70043' -NeedsLogin
        $fake.Detail = 'AADSTS70011: private-fixture'
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'azure_refused' 'AADSTS70011'
        $fake.Detail = 'CryptUnprotectData failed: private-fixture'
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'cache_unavailable'
        $fake.Detail = 'Unknown diagnostic: private-fixture'
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin } 'cli_error'
        if ($fake.Calls -ne 7) { throw 'A failure unrelated to the network was retried' }
    } finally {
        $env:AZURE_CONFIG_DIR = $previous
        if (Test-Path -LiteralPath $profilePath) { Remove-Item -LiteralPath $profilePath }
        Remove-Item -LiteralPath $dedicated
    }
    Write-Output 'Test-DedicatedCliLogin PASS'
}

function Test-MissingTimestamp([string]$Path) {
    $bytes = [IO.File]::ReadAllText($Path)
    $start = $bytes.IndexOf('# SIG # Begin signature block')
    if ($start -lt 0) { throw 'Supply a signed throwaway PowerShell script.' }
    $base64 = ($bytes.Substring($start) -split '\r?\n' | Where-Object { $_ -match '^# [A-Za-z0-9+/=]+$' } | ForEach-Object { $_.Substring(2) }) -join ''
    $cms = [Security.Cryptography.Pkcs.SignedCms]::new()
    $cms.Decode([Convert]::FromBase64String($base64))
    $signer = $cms.SignerInfos[0]
    foreach ($attribute in @($signer.UnsignedAttributes)) {
        if ($attribute.Oid.Value -eq '1.3.6.1.4.1.311.3.3.1') { $signer.RemoveUnsignedAttribute($attribute.Values[0]) }
    }
    $cms.CheckSignature($true)
    $file = Join-Path ([IO.Path]::GetTempPath()) ("no-time-"+[guid]::NewGuid()+".ps1")
    try {
        $body = [Convert]::ToBase64String($cms.Encode()) -replace '(.{1,64})', "# `$1`r`n"
        [IO.File]::WriteAllText($file,$bytes.Substring(0,$start)+"# SIG # Begin signature block`r`n"+$body+"# SIG # End signature block`r`n")
        $before = Get-AuthenticodeSignature -LiteralPath $file
        if ($before.Status -ne 'Valid' -or $before.TimeStamperCertificate) { throw "Expected an intact signature without timestamp, got $($before.Status)" }
        try { Confirm-ArtifactFile $file (Get-ArtifactProfile); throw 'Missing timestamp accepted' }
        catch { if (!$_.Exception.Message.Contains([IO.Path]::GetFileName($file)) -or $_.Exception.Message -notmatch 'timestamp') { throw } }
        Write-Output 'Test-MissingTimestamp PASS'
    } finally { Remove-Item -LiteralPath $file -Force }
}

function Test-UpdateSigners([string]$Old,[string]$New) {
    $setup = Join-Path $New 'Agent_b-setup.exe'
    foreach ($root in $Old,$New) {
        $answer = Invoke-AgentBInstallerQuestion -QuestionBinary (Join-Path $root 'Agent_b.exe') -Installer $setup
        if ($answer.ExitCode -or $answer.Output -notmatch 'payload signature: AgentB release key .* verified$') { throw 'Installer question refused the signed payload.' }
    }
    Write-Output 'Test-UpdateSigners PASS'
}

Test-ArtifactProfilePin
Test-DedicatedCliLogin
if ($TimestampedProbe) { Test-MissingTimestamp $TimestampedProbe }
if ($Previous -and $Candidate) { Test-UpdateSigners $Previous $Candidate }
