# Release profile and tool installation stay in the operator's private home.
function Get-ArtifactRoot {
    $homePath = [Environment]::GetEnvironmentVariable('AGENTB_HOME','User')
    if (!$homePath) { $homePath = Join-Path $HOME '.agentb' }
    Join-Path $homePath 'artifact-signing'
}

function Get-ArtifactProfile {
    $pin = Get-Content -LiteralPath (Join-Path (Get-ArtifactRoot) 'profile.json') -Raw | ConvertFrom-Json
    if (!$pin.Account -or $pin.Tenant -notmatch '^[0-9a-f-]{36}$' -or $pin.Subscription -notmatch '^[0-9a-f-]{36}$' -or $pin.EKU -notmatch '^1\.3\.6\.1\.4\.1\.311\.97\.\d+\.\d+\.\d+\.\d+$') {
        throw 'Missing Artifact Signing profile pin.'
    }
    $pin
}

function Get-ArtifactCliDirectory {
    Join-Path $env:LOCALAPPDATA 'Agent_b-release-signing\azure'
}

function Get-ArtifactLoginCommand($Pin) {
    '& { $previous = $env:AZURE_CONFIG_DIR; try { $env:AZURE_CONFIG_DIR = Join-Path $env:LOCALAPPDATA ''Agent_b-release-signing\azure''; az config set core.login_experience_v2=off; az login --tenant ' + $Pin.Tenant + ' --use-device-code --output none; if ($LASTEXITCODE -eq 0) { az account set --subscription ' + $Pin.Subscription + ' } } finally { $env:AZURE_CONFIG_DIR = $previous } }'
}

function Assert-ArtifactCliLogin($Pin) {
    try {
        $profile = Get-Content -LiteralPath (Join-Path $env:AZURE_CONFIG_DIR 'azureProfile.json') -Raw -ErrorAction Stop | ConvertFrom-Json
        $active = @($profile.subscriptions | Where-Object isDefault)
        if ($active.Count -eq 1 -and $active[0].user.type -eq 'user' -and $active[0].user.name -eq $Pin.Account -and
            $active[0].tenantId -eq $Pin.Tenant -and $active[0].id -eq $Pin.Subscription) {
            & az account get-access-token --tenant $Pin.Tenant --subscription $Pin.Subscription --scope 'https://codesigning.azure.net/.default' --output none --only-show-errors *> $null
            if ($LASTEXITCODE -eq 0) { return }
        }
    } catch {
        # A missing profile, unavailable CLI or failed token request uses the same recovery command.
    }
    throw "SIGNING REFUSED: run $(Get-ArtifactLoginCommand $Pin)"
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
        $exclude = @('EnvironmentCredential','WorkloadIdentityCredential','ManagedIdentityCredential','SharedTokenCacheCredential','VisualStudioCredential','VisualStudioCodeCredential','AzurePowerShellCredential','AzureDeveloperCliCredential','InteractiveBrowserCredential')
        $env:AZURE_TOKEN_CREDENTIALS = 'dev'
        $env:AZURE_TENANT_ID = $pin.Tenant
        $env:DOTNET_ROOT_X64 = $env:DOTNET_ROOT = Join-Path $dir 'runtime'
        $metadata = [IO.Path]::GetTempFileName()
        $previousCliDirectory = $env:AZURE_CONFIG_DIR
        $previousCliBroker = $env:AZURE_CORE_ENABLE_BROKER_ON_WINDOWS
        try {
            $env:AZURE_CONFIG_DIR = Get-ArtifactCliDirectory
            $env:AZURE_CORE_ENABLE_BROKER_ON_WINDOWS = 'false'
            Assert-ArtifactCliLogin $pin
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
                if (($detail -join ' ') -match 'AADSTS|AuthenticationFailed|CredentialUnavailable|expired') { throw "SIGNING REFUSED: run $(Get-ArtifactLoginCommand $pin)" }
                throw "Artifact Signing failed for $($affected -join ', ') (exit $LASTEXITCODE)."
            }
        } finally {
            $env:AZURE_CONFIG_DIR = $previousCliDirectory
            $env:AZURE_CORE_ENABLE_BROKER_ON_WINDOWS = $previousCliBroker
            Remove-Item -LiteralPath $metadata -Force
        }
    }
    foreach ($file in $files) { Confirm-ArtifactFile $file $pin }
    if ($PayloadOnly -or $VerifyOnly) { Confirm-ArtifactFile $batch $pin $catalog }
    return $files.Count
}
