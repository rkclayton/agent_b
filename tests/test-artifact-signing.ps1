[CmdletBinding()]
param([string]$TimestampedProbe, [string]$Previous, [string]$Candidate)
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot\..\tools\artifact-signing.ps1"
. "$PSScriptRoot\..\tools\deploy-candidate-state.ps1"

function Test-OtherTenantBeforeSigning {
    $pin = @{Account='personal@example.invalid'; Tenant='personal'; Subscription='expected'}
    function Get-AzContext { @{Account=@{Id='other@example.invalid'}; Tenant=@{Id='work'}; Subscription=@{Id='other'}} }
    function Get-ArtifactProfile { $pin }
    function Get-AzAccessToken { throw 'unexpected network request' }
    try {
        Invoke-ArtifactSigning -Root $PSScriptRoot -BinaryOnly
        throw 'Wrong account passed'
    } catch {
        if ($_.Exception.Message -ne 'Active account other@example.invalid. Run Connect-AzAccount -UseDeviceAuthentication -Subscription expected') { throw }
    }
    foreach ($wrong in @(@('wrong','personal','expected'),@($pin.Account,'wrong','expected'),@($pin.Account,'personal','wrong'))) {
        try { Assert-ArtifactContext $pin @wrong; throw 'Wrong context passed' }
        catch { if ($_.Exception.Message -notmatch 'Connect-AzAccount') { throw } }
    }
    Write-Output 'Test-OtherTenantBeforeSigning PASS'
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

Test-OtherTenantBeforeSigning
if ($TimestampedProbe) { Test-MissingTimestamp $TimestampedProbe }
if ($Previous -and $Candidate) { Test-UpdateSigners $Previous $Candidate }
