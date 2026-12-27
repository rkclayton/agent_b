# Release profile and tool installation stay in the operator's private home.
function Get-ArtifactRoot {
    $homePath = [Environment]::GetEnvironmentVariable('AGENTB_HOME','User')
    if (!$homePath) { $homePath = Join-Path $HOME '.agentb' }
    Join-Path $homePath 'artifact-signing'
}

function Get-ArtifactProfile {
    $pinPath = Join-Path (Get-ArtifactRoot) 'profile.json'
    try {
        $contents = [IO.File]::ReadAllText($pinPath)
    } catch {
        $cause = $_.Exception.GetBaseException()
        if ($cause -is [IO.FileNotFoundException] -or $cause -is [IO.DirectoryNotFoundException]) {
            throw 'SIGNING REFUSED: [profile_missing] Release signing profile pin is missing.'
        }
        throw 'SIGNING REFUSED: [profile_unreadable] Release signing profile pin could not be read.'
    }
    try {
        $pin = ConvertFrom-Json -InputObject $contents -ErrorAction Stop
    } catch {
        throw 'SIGNING REFUSED: [profile_mismatch] Release signing profile pin is invalid.'
    }
    if (!$pin.Account -or $pin.Tenant -notmatch '^[0-9a-f-]{36}$' -or $pin.Subscription -notmatch '^[0-9a-f-]{36}$' -or $pin.EKU -notmatch '^1\.3\.6\.1\.4\.1\.311\.97\.\d+\.\d+\.\d+\.\d+$') {
        throw 'SIGNING REFUSED: [profile_mismatch] Release signing profile pin is invalid.'
    }
    $pin
}

function Get-ArtifactCliDirectory {
    Join-Path $env:LOCALAPPDATA 'Agent_b-release-signing\azure'
}

function Get-ArtifactSigningPath {
    $cli = Get-Command az -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (!$cli) { throw 'SIGNING REFUSED: [cli_missing] Azure CLI is unavailable to the signing process.' }
    # AzureCliCredential invokes cmd.exe, which drops a PATH wider than its
    # environment limit. The CLI installation supplies its own runtime.
    @((Split-Path -Parent $cli.Source), (Join-Path $env:SystemRoot 'System32'), $env:SystemRoot) -join ';'
}

function Get-ArtifactLoginCommand($Pin) {
    '& { $previous = $env:AZURE_CONFIG_DIR; try { $env:AZURE_CONFIG_DIR = Join-Path $env:LOCALAPPDATA ''Agent_b-release-signing\azure''; az config set core.login_experience_v2=off core.enable_broker_on_windows=false; az login --tenant ' + $Pin.Tenant + ' --output none; if ($LASTEXITCODE -eq 0) { az account set --subscription ' + $Pin.Subscription + ' } } finally { $env:AZURE_CONFIG_DIR = $previous } }'
}

function Get-ArtifactAuthenticationFailure([string]$Detail) {
    if ($Detail -match '\bAADSTS[0-9]{4,9}\b') {
        $code = $Matches[0].ToUpperInvariant()
        $reasons = @{
            AADSTS50058 = 'Azure requires an interactive sign-in.'
            AADSTS50076 = 'Azure requires multifactor authentication.'
            AADSTS50078 = 'Multifactor authentication has expired.'
            AADSTS50079 = 'Azure requires multifactor authentication enrollment.'
            AADSTS50173 = 'The cached sign-in was revoked.'
            AADSTS700082 = 'The cached sign-in expired through inactivity.'
            AADSTS700084 = 'The cached sign-in reached its fixed lifetime.'
            AADSTS70043 = 'Azure requires sign-in under its sign-in frequency policy.'
        }
        $reason = $reasons[$code]
        if (!$reason) { $reason = 'Azure refused the token request.' }
        return @{Class='azure_refused'; Reason="$code. $reason"; Login=$reasons.ContainsKey($code)}
    }
    if ($Detail -match 'NameResolutionError|name resolution|could not resolve|no such host|getaddrinfo|nodename nor servname') {
        return @{Class='network'; Reason='Azure hostname lookup failed.'; Login=$false}
    }
    if ($Detail -match 'ConnectionError|ConnectTimeout|ReadTimeout|connection (error|refused|reset|aborted|closed)|network is unreachable|timed out|certificate verify failed|TLS handshake') {
        return @{Class='network'; Reason='The connection to Azure failed.'; Login=$false}
    }
    if ($Detail -match 'CryptUnprotectData|DataProtection|failed to decrypt|credential cache|WinError 5\b|PermissionError') {
        return @{Class='cache_unavailable'; Reason='The signing process could not open its cached sign-in.'; Login=$false}
    }
    if ($Detail -match 'Azure CLI (is |was )?not (installed|found)|Azure CLI could not be found') {
        return @{Class='cli_missing'; Reason='Azure CLI is unavailable to the signing process.'; Login=$false}
    }
    return @{Class='cli_error'; Reason='Credential verification failed without an Azure refusal code.'; Login=$false}
}

function Stop-ArtifactAuthentication($Failure, $Pin, [string]$Step) {
    $message = "SIGNING REFUSED: [$($Failure.Class)] $Step. $($Failure.Reason)"
    if ($Failure.Login) { $message += " To refresh the release sign-in, run $(Get-ArtifactLoginCommand $Pin)" }
    throw $message
}

function Assert-ArtifactCliLogin($Pin) {
    $cli = Get-Command az -ErrorAction SilentlyContinue
    if (!$cli) { throw 'SIGNING REFUSED: [cli_missing] Azure CLI is unavailable to the signing process.' }
    try {
        $contents = [IO.File]::ReadAllText((Join-Path $env:AZURE_CONFIG_DIR 'azureProfile.json'))
    } catch {
        throw 'SIGNING REFUSED: [profile_missing] The dedicated Azure CLI profile is missing or unreadable.'
    }
    try {
        $profile = ConvertFrom-Json -InputObject $contents -ErrorAction Stop
    } catch {
        throw 'SIGNING REFUSED: [profile_mismatch] The dedicated Azure CLI profile is invalid.'
    }
    $active = @($profile.subscriptions | Where-Object isDefault)
    if ($active.Count -ne 1 -or $active[0].user.type -ne 'user' -or $active[0].user.name -ne $Pin.Account -or
        $active[0].tenantId -ne $Pin.Tenant -or $active[0].id -ne $Pin.Subscription) {
        throw 'SIGNING REFUSED: [profile_mismatch] The dedicated Azure CLI profile does not match the release pin.'
    }

    # Capture CLI diagnostics without printing raw account details or token data.
    $ErrorActionPreference = 'Continue'
    for ($attempt = 0; $attempt -lt 2; $attempt++) {
        try {
            $detail = & $cli account get-access-token --subscription $Pin.Subscription --scope 'https://codesigning.azure.net/.default' --output none --only-show-errors 2>&1
            if ($LASTEXITCODE -eq 0) { return }
        } catch {
            $detail = $_.Exception.Message
        }
        $failure = Get-ArtifactAuthenticationFailure ($detail -join "`n")
        if ($failure.Class -ne 'network' -or $attempt -ne 0) { Stop-ArtifactAuthentication $failure $Pin 'Azure CLI token check' }
        Start-Sleep -Seconds 1
    }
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
        $previousPath = $env:Path
        try {
            $env:AZURE_CONFIG_DIR = Get-ArtifactCliDirectory
            $env:AZURE_CORE_ENABLE_BROKER_ON_WINDOWS = 'false'
            $env:Path = Get-ArtifactSigningPath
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
                if (($detail -join ' ') -match 'AADSTS|AuthenticationFailed|CredentialUnavailable|NameResolutionError|could not resolve|CryptUnprotectData') {
                    Stop-ArtifactAuthentication (Get-ArtifactAuthenticationFailure ($detail -join "`n")) $pin 'Artifact Signing client'
                }
                throw "Artifact Signing failed for $($affected -join ', ') (exit $LASTEXITCODE)."
            }
        } finally {
            $env:Path = $previousPath
            $env:AZURE_CONFIG_DIR = $previousCliDirectory
            $env:AZURE_CORE_ENABLE_BROKER_ON_WINDOWS = $previousCliBroker
            Remove-Item -LiteralPath $metadata -Force
        }
    }
    foreach ($file in $files) { Confirm-ArtifactFile $file $pin }
    if ($PayloadOnly -or $VerifyOnly) { Confirm-ArtifactFile $batch $pin $catalog }
    return $files.Count
}
