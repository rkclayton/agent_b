# Release profile and tool installation stay in the operator's private home.
function Get-ArtifactRoot {
    $homePath = [Environment]::GetEnvironmentVariable('AGENTB_HOME','User')
    if (!$homePath) { $homePath = Join-Path $HOME '.agentb' }
    Join-Path $homePath 'artifact-signing'
}

function Get-ArtifactProfile {
    $pin = Get-Content -LiteralPath (Join-Path (Get-ArtifactRoot) 'profile.json') -Raw | ConvertFrom-Json
    if (!$pin.Account -or !$pin.Tenant -or !$pin.Subscription -or $pin.EKU -notmatch '^1\.3\.6\.1\.4\.1\.311\.97\.\d+\.\d+\.\d+\.\d+$') {
        throw 'Missing Artifact Signing profile pin.'
    }
    $pin
}

function Assert-ArtifactContext($Pin,$Account,$Tenant,$Subscription) {
    if (!$Account -or $Account -ne $Pin.Account -or $Tenant -ne $Pin.Tenant -or $Subscription -ne $Pin.Subscription) {
        throw "Active account $Account. Run Connect-AzAccount -UseDeviceAuthentication -Subscription $($Pin.Subscription)"
    }
}

function Get-ArtifactCredential($Pin) {
    $context = if (Get-Command Get-AzContext -ErrorAction SilentlyContinue) { Get-AzContext -ErrorAction Stop -WarningAction SilentlyContinue }
    if ($context) {
        Assert-ArtifactContext $Pin $context.Account.Id $context.Tenant.Id $context.Subscription.Id
        return 'AzurePowerShellCredential'
    }
    # Inspect only the default CLI sign-in from disk. Never enumerate cloud resources.
    $dir = if ($env:AZURE_CONFIG_DIR) { $env:AZURE_CONFIG_DIR } else { Join-Path $HOME '.azure' }
    $active = @((Get-Content -LiteralPath (Join-Path $dir 'azureProfile.json') -Raw -ErrorAction SilentlyContinue | ConvertFrom-Json).subscriptions | Where-Object isDefault)
    if ($active.Count -ne 1) { Assert-ArtifactContext $Pin 'none' '' '' }
    Assert-ArtifactContext $Pin $active[0].user.name $active[0].tenantId $active[0].id
    return 'AzureCliCredential'
}

function Confirm-ArtifactFile($File,$Pin,[string]$Catalog='') {
    $tool = Join-Path (Get-ArtifactRoot) 'sdk\signtool.exe'
    $name = [IO.Path]::GetFileName($File)
    $options = @('/pa','/v','/tw')
    if ($Catalog) { $options += @('/c',$Catalog) }
    if ($name -eq 'agentb.exe') { $options += @('/ds','1') }
    $detail = & $tool verify @options $File 2>&1
    if ($LASTEXITCODE -ne 0) { throw "DEPLOY REFUSED: $name missing valid profile signature or timestamp (verify $LASTEXITCODE)." }
    # SignTool /ds selects the secondary signature. The installer separately
    # checks that signature's verified leaf against its built-in profile.
    if (!$Catalog -and $name -ne 'agentb.exe') {
        $sig = Get-AuthenticodeSignature -LiteralPath $File
        if ($sig.Status -ne 'Valid' -or !$sig.TimeStamperCertificate -or $Pin.EKU -notin $sig.SignerCertificate.EnhancedKeyUsageList.ObjectId) {
            throw "DEPLOY REFUSED: $name wrong profile or missing timestamp."
        }
    }
    Write-Host "VERIFIED $name /pa /v timestamped"
}

function Invoke-ArtifactSigning {
    param([string]$Root, [switch]$PayloadOnly, [switch]$CliOnly, [switch]$BinaryOnly, [switch]$VerifyOnly)
    $pin = Get-ArtifactProfile
    $dir = Get-ArtifactRoot
    $tool = Join-Path $dir 'sdk\signtool.exe'
    $plugin = Join-Path $dir 'client\Azure.CodeSigning.Dlib.dll'
    $catalog = Join-Path $Root 'scripts\launch-installed.cat'
    $batch = Join-Path $Root 'scripts\launch-installed.cmd'
    $files = @()
    if ($PayloadOnly -or $VerifyOnly) {
        foreach ($relative in (Get-AgentBRuntimeSigningPolicy -Root $Root).Signable) { $files += Join-Path $Root $relative }
        $files += Join-Path $Root 'scripts\launch-hidden.vbs'
        $files += $catalog
    }
    if ($CliOnly -or $VerifyOnly) { $files += Join-Path $Root 'agentb.exe' }
    if ($BinaryOnly -or $VerifyOnly) { $files += Join-Path $Root 'Agent_b.exe'; $files += Join-Path $Root 'Agent_b-setup.exe' }
    if (!$files.Count) { throw 'Select a signing pass.' }
    if (!$VerifyOnly) {
        $credential = Get-ArtifactCredential $pin
        $exclude = @('EnvironmentCredential','WorkloadIdentityCredential','ManagedIdentityCredential','SharedTokenCacheCredential','VisualStudioCredential','VisualStudioCodeCredential','AzureCliCredential','AzurePowerShellCredential','AzureDeveloperCliCredential','InteractiveBrowserCredential') | Where-Object { $_ -ne $credential }
        $env:AZURE_TOKEN_CREDENTIALS = 'dev'
        $env:AZURE_TENANT_ID = $pin.Tenant
        $env:DOTNET_ROOT_X64 = $env:DOTNET_ROOT = Join-Path $dir 'runtime'
        $metadata = [IO.Path]::GetTempFileName()
        try {
            @{Endpoint='https://ncus.codesigning.azure.net/'; CodeSigningAccountName=$pin.SigningAccount; CertificateProfileName=$pin.Profile; ExcludeCredentials=$exclude} | ConvertTo-Json | Set-Content -LiteralPath $metadata -Encoding ascii
            if ($PayloadOnly) { $null = New-FileCatalog -Path $batch -CatalogFilePath $catalog -CatalogVersion 2.0 }
            $options = @('/fd','SHA256','/tr','http://timestamp.acs.microsoft.com','/td','SHA256')
            if ($CliOnly) {
                # Only the old updater needs the first signature. The new verifier checks the profile.
                $cert = Get-Item -LiteralPath ("Cert:\CurrentUser\My\"+$pin.Legacy) -ErrorAction SilentlyContinue
                $store = @()
                if (!$cert) { $store = @('/sm'); $cert = Get-Item -LiteralPath ("Cert:\LocalMachine\My\"+$pin.Legacy) }
                $null = Assert-SigningKeyNonInteractive -Certificate $cert -Store $cert.PSParentPath
                $detail = & $tool sign @options @store /sha1 $pin.Legacy $files[0] 2>&1
                if ($LASTEXITCODE) { throw 'Compatibility signature failed on agentb.exe.' }
                $options += '/as'
            }
            $detail = & $tool sign @options /dlib $plugin /dmdf $metadata @files 2>&1
            if ($LASTEXITCODE) {
                $affected = @($files | Where-Object { ($detail -join ' ') -like "*$([IO.Path]::GetFileName($_))*" } | ForEach-Object { [IO.Path]::GetFileName($_) })
                if (($detail -join ' ') -match 'AADSTS|AuthenticationFailed|CredentialUnavailable|expired') { Assert-ArtifactContext $pin $pin.Account '' '' }
                throw "Artifact Signing failed for $($affected -join ', ') (exit $LASTEXITCODE)."
            }
        } finally { Remove-Item -LiteralPath $metadata -Force }
    }
    foreach ($file in $files) { Confirm-ArtifactFile $file $pin }
    if ($PayloadOnly -or $VerifyOnly) { Confirm-ArtifactFile $batch $pin $catalog }
    return $files.Count
}
