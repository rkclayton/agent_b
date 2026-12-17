[CmdletBinding()]
param([string]$TimestampedProbe, [string]$Previous, [string]$Candidate)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\..\tools\artifact-signing.ps1"
. "$PSScriptRoot\..\tools\deploy-candidate-state.ps1"

function Test-DedicatedCliLogin {
    $pin = @{Account='personal-fixture'; Tenant='personal'; Subscription='expected'}
    $dedicated = Join-Path ([IO.Path]::GetTempPath()) ('artifact-login-' + [guid]::NewGuid())
    $null = New-Item -ItemType Directory -Path $dedicated
    $profilePath = Join-Path $dedicated 'azureProfile.json'
    $previous = $env:AZURE_CONFIG_DIR
    $fake = @{Calls=0; Exit=0}
    function Get-ArtifactProfile { $pin }
    function Get-ArtifactCliDirectory { $dedicated }
    function Get-AzContext { throw 'The PowerShell context was consulted' }
    function az {
        if ($env:AZURE_CONFIG_DIR -ne $dedicated -or $args -notcontains 'get-access-token' -or $args -contains '--tenant' -or
            $args -notcontains $pin.Subscription -or $args -notcontains 'none') { throw 'Unexpected CLI invocation' }
        $fake.Calls++
        $global:LASTEXITCODE = $fake.Exit
    }
    function Assert-LoginRefused([scriptblock]$Action) {
        try { & $Action; throw 'Login unexpectedly accepted' }
        catch {
            $message = $_.Exception.Message
            if ($message -notlike 'SIGNING REFUSED: run *' -or $message -match '[\r\n]' -or
                $message -notmatch 'az login --tenant personal --output none' -or $message -match '--use-device-code' -or
                $message -notmatch 'core.enable_broker_on_windows=false' -or $message -notmatch '--subscription expected') { throw }
        }
    }
    try {
        $env:AZURE_CONFIG_DIR = Join-Path $dedicated 'other-tenant'
        Assert-LoginRefused { Invoke-ArtifactSigning -Root $PSScriptRoot -BinaryOnly }
        if ($env:AZURE_CONFIG_DIR -ne (Join-Path $dedicated 'other-tenant') -or $fake.Calls) { throw 'Missing profile did not fail before authentication' }
        $env:AZURE_CONFIG_DIR = $dedicated
        $profile = @{isDefault=$true; id=$pin.Subscription; tenantId=$pin.Tenant; user=@{type='user'; name=$pin.Account}}
        foreach ($field in 'id','tenantId','user') {
            $wrong = $profile.Clone()
            $wrong[$field] = 'wrong'
            @{subscriptions=@($wrong)} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $profilePath
            Assert-LoginRefused { Assert-ArtifactCliLogin $pin }
        }
        if ($fake.Calls) { throw 'A mismatched profile reached the token request' }
        @{subscriptions=@($profile)} | ConvertTo-Json -Depth 4 | Set-Content -LiteralPath $profilePath
        Assert-ArtifactCliLogin $pin
        $fake.Exit = 1
        Assert-LoginRefused { Assert-ArtifactCliLogin $pin }
        if ($fake.Calls -ne 2) { throw 'Expected a token check for each matching profile' }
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

Test-DedicatedCliLogin
if ($TimestampedProbe) { Test-MissingTimestamp $TimestampedProbe }
if ($Previous -and $Candidate) { Test-UpdateSigners $Previous $Candidate }
