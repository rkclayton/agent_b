[CmdletBinding()]
param(
    # The tree to build in: a checkout, or a clean archive staged as a candidate.
    [string]$SourceDirectory,
    # The tag the exe must report. The release step passes the tag it is about to
    # push; a mismatch fails here, never at install time.
    [string]$ExpectedTag,
    # Required when the tree is not a git checkout (a staged archive).
    [string]$Commit,
    [ValidateSet('', 'true', 'false')]
    [string]$Dirty = '',
    # Acceptance tests opt in. Release builds keep their existing signing path.
    [switch]$Artifact,
    [switch]$SignForTest,
    [switch]$TestSignatureWithoutTimestamp,
    # Defender recovery only: admit an existing, already-signed test executable
    # without asking Go to recreate the quarantined unsigned linker output.
    [switch]$UseExistingSignedBinary,
    # Item 2lt: the certificate agentb.exe is signed with, before the bundle
    # captures it. A release build supplies it; the test path does not and signs
    # its own disposable payload instead.
    [string]$SigningThumbprint,
    # Item 2x0: the hosted install job has no outside list; it scans by the general rules only
    # and its candidate is never released.
    [switch]$GeneralPrivacyOnly,
    # Item 3cr: the processor the candidate is for; this machine's own when unset.
    # An arm64 tree is prepared first by tools\prepare-arm64.ps1.
    [ValidateSet('', 'amd64', 'arm64')]
    [string]$Architecture = ''
)

$privacyScope = if ($GeneralPrivacyOnly) { @('--general-only') } else { @() }
if ($TestSignatureWithoutTimestamp -and -not $SignForTest) { throw '-TestSignatureWithoutTimestamp requires -SignForTest.' }

# Item 2eu: the release step builds the exe once, into the candidate, and records
# what it built. The installer never builds; it installs this exe only when its
# SHA-256 and embedded tag and commit equal this manifest.

$ErrorActionPreference = 'Stop'
if ([string]::IsNullOrWhiteSpace($SourceDirectory)) { $SourceDirectory = Split-Path -Parent $PSScriptRoot }
$sourceRoot = [IO.Path]::GetFullPath($SourceDirectory)
$manifestPath = Join-Path $sourceRoot 'candidate-final.json'
$binary = Join-Path $sourceRoot 'Agent_b.exe'
# Item 2lt: the CLI ships beside the app, built from the same source with the
# same ldflags, so it reports the same tag and commit.
$cliBinary = Join-Path $sourceRoot 'agentb.exe'

function Find-Go {
    param([string]$Source)
    foreach ($candidate in @((Join-Path $Source '.tools\go\bin\go.exe'), (Join-Path (Split-Path -Parent $PSScriptRoot) '.tools\go\bin\go.exe'), 'C:\Go\bin\go.exe')) {
        if (Test-Path -LiteralPath $candidate -PathType Leaf) { return $candidate }
    }
    $command = Get-Command go.exe -ErrorAction SilentlyContinue
    if ($command) { return $command.Source }
    throw 'Go 1.24 or newer was not found; the release step builds the candidate and needs it.'
}

function Add-EmbeddedInstallBundle {
    param([string]$Root, [string]$Executable)
    Add-Type -AssemblyName System.IO.Compression
    Add-Type -AssemblyName System.IO.Compression.FileSystem
    $zipPath = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-bundle-' + [Guid]::NewGuid().ToString('N') + '.zip')
    try {
        $zip = [IO.Compression.ZipFile]::Open($zipPath, [IO.Compression.ZipArchiveMode]::Create)
        try {
            $files = @()
            foreach ($directory in @('web', 'prompts', 'docs', 'policy')) {
                $files += @(Get-ChildItem -LiteralPath (Join-Path $Root $directory) -File -Recurse)
            }
            $shipManifest = Join-Path $Root 'runtime-scripts.txt'
            if (-not (Test-Path -LiteralPath $shipManifest -PathType Leaf)) { throw 'runtime-scripts.txt is missing.' }
            foreach ($relative in @(Get-Content -LiteralPath $shipManifest | Where-Object { -not [string]::IsNullOrWhiteSpace($_) })) {
                if ($relative -notmatch '^scripts/[A-Za-z0-9_.-]+$') { throw "Invalid runtime script manifest entry: $relative" }
                $file = Join-Path $Root ($relative.Replace('/', '\'))
                if (-not (Test-Path -LiteralPath $file -PathType Leaf)) { throw "Runtime script is missing: $relative" }
                $files += Get-Item -LiteralPath $file
            }
            if ($Artifact) { $files += Get-Item -LiteralPath (Join-Path $Root 'scripts\launch-installed.cat') }
            # Item 2lt: agentb.exe rides the bundle like the loader does.
            foreach ($name in @('WebView2Loader.dll', 'agentb.exe', 'harness.example.json', 'SECURITY.md', 'LICENSE', 'NOTICE', 'runtime-scripts.txt')) {
                $files += Get-Item -LiteralPath (Join-Path $Root $name)
            }
            foreach ($file in $files) {
                $relative = $file.FullName.Substring($Root.TrimEnd('\').Length + 1).Replace('\', '/')
                $entry = $zip.CreateEntry($relative, [IO.Compression.CompressionLevel]::Optimal)
                $input = [IO.File]::OpenRead($file.FullName)
                $output = $entry.Open()
                try {
                    $input.CopyTo($output)
                    # Generated release files belong in the embedded ship list too.
                    if ($Artifact -and $relative -eq 'runtime-scripts.txt') {
                        $extra = [Text.Encoding]::ASCII.GetBytes("`r`nscripts/launch-installed.cat`r`n")
                        $output.Write($extra, 0, $extra.Length)
                    }
                } finally { $output.Dispose(); $input.Dispose() }
            }
        } finally { $zip.Dispose() }
        $bundle = [IO.File]::ReadAllBytes($zipPath)
        $hasher = [Security.Cryptography.SHA256]::Create()
        try { $bundleHash = $hasher.ComputeHash($bundle) } finally { $hasher.Dispose() }
        $stream = [IO.File]::Open($Executable, [IO.FileMode]::Append, [IO.FileAccess]::Write, [IO.FileShare]::None)
        try {
            $stream.Write($bundle, 0, $bundle.Length)
            $magic = [Text.Encoding]::ASCII.GetBytes('AGENTBUNDLE0001!')
            $length = [BitConverter]::GetBytes([Int64]$bundle.Length)
            $stream.Write($magic, 0, $magic.Length)
            $stream.Write($length, 0, $length.Length)
            $stream.Write($bundleHash, 0, $bundleHash.Length)
        } finally { $stream.Dispose() }
        Write-Host "BUNDLE: embedded $($files.Count) files, $($bundle.Length) compressed bytes"
    } finally { Remove-Item -LiteralPath $zipPath -Force -ErrorAction SilentlyContinue }
}

$tagSource = Get-Content -Raw -LiteralPath (Join-Path $sourceRoot 'internal\buildinfo\buildinfo.go')
$tagMatch = [regex]::Match($tagSource, '(?m)^\s*Tag\s*=\s*"([^"]+)"')
if (-not $tagMatch.Success) { throw 'internal\buildinfo\buildinfo.go declares no Tag.' }
$sourceTag = $tagMatch.Groups[1].Value
$installerSource = Get-Content -Raw -LiteralPath (Join-Path $sourceRoot 'scripts\install-Agent_b.ps1')
$versionMatch = [regex]::Match($installerSource, "(?m)^\`$displayVersion\s*=\s*'([^']+)'")
if (-not $versionMatch.Success) { throw 'scripts\install-Agent_b.ps1 declares no displayVersion.' }
if ($sourceTag -ne ('v' + $versionMatch.Groups[1].Value)) {
    throw "buildinfo Tag $sourceTag and installer displayVersion $($versionMatch.Groups[1].Value) disagree."
}
& node (Join-Path $sourceRoot 'tools\check-release-notes.mjs') --bundle $sourceTag
if ($LASTEXITCODE -ne 0) { throw "CANDIDATE BUILD REFUSED: release notes could not be bundled for $sourceTag." }

if ([string]::IsNullOrWhiteSpace($Commit)) {
    # Windows PowerShell 5.1 turns git's stderr into a terminating error under
    # Stop; outside a checkout that must reach the explanation below instead.
    $ErrorActionPreference = 'Continue'
    # Collect the whole output first: Select-Object -First stops the pipeline
    # early and can leave $LASTEXITCODE unset.
    $topLines = @(& git -C $sourceRoot rev-parse --show-toplevel 2>$null)
    $topExit = $LASTEXITCODE
    $top = [string]($topLines | Select-Object -First 1)
    $ErrorActionPreference = 'Stop'
    if ($topExit -ne 0 -or [string]::IsNullOrWhiteSpace($top) -or
        -not [IO.Path]::GetFullPath($top.Trim()).TrimEnd('\').Equals($sourceRoot.TrimEnd('\'), [StringComparison]::OrdinalIgnoreCase)) {
        # A tree nested inside another checkout would otherwise borrow that
        # checkout's HEAD, which is exactly how a candidate got a wrong identity.
        throw "$sourceRoot is not the top of a git checkout; pass -Commit and -Dirty for a staged archive."
    }
    $Commit = [string](& git -C $sourceRoot rev-parse HEAD | Select-Object -First 1)
    if ([string]::IsNullOrWhiteSpace($Dirty)) {
        $Dirty = if (@(& git -C $sourceRoot status --porcelain --untracked-files=normal).Count -gt 0) { 'true' } else { 'false' }
    }
}
$Commit = $Commit.Trim().ToLowerInvariant()
if ($Commit -notmatch '^[0-9a-f]{40}$') { throw "Commit must be a full 40-character hash: $Commit" }
if ([string]::IsNullOrWhiteSpace($Dirty)) { throw 'Dirty must be true or false for a staged archive.' }

$go = Find-Go $sourceRoot
$hostArchitecture = (& $go env GOHOSTARCH).Trim()
if ($LASTEXITCODE -ne 0) { throw 'go env GOHOSTARCH failed.' }
if (-not $Architecture) { $Architecture = $hostArchitecture }
if ($Architecture -notmatch '^(amd64|arm64)$') { throw "Unsupported Windows architecture: $Architecture." }
# The loader must be for the same processor as the executable that loads it.
$pinnedArchitecture = [string](Get-Content -Raw -LiteralPath (Join-Path $sourceRoot 'scripts\webview2-loader.json') | ConvertFrom-Json).architecture
if ($pinnedArchitecture -ne @{ amd64 = 'x64'; arm64 = 'arm64' }[$Architecture]) {
    throw "LOADER REFUSED: the pinned WebView2 loader is for $pinnedArchitecture and this build is for $Architecture; an arm64 tree is prepared by tools\prepare-arm64.ps1."
}
$crossBuild = $Architecture -ne $hostArchitecture
if (Test-Path -LiteralPath $manifestPath) { Remove-Item -LiteralPath $manifestPath -Force }
$identityMarker = "agentb-release-identity:$sourceTag`:$Commit"
$ldflags = "-H=windowsgui -X harness/internal/buildinfo.Tag=$sourceTag -X harness/internal/buildinfo.Commit=$Commit -X harness/internal/buildinfo.Dirty=$Dirty -X harness/internal/buildinfo.ReleaseIdentity=$identityMarker"
. (Join-Path $PSScriptRoot 'artifact-signing.ps1')
if ($Artifact) {
    if ($SignForTest -or $SigningThumbprint) { throw 'The Artifact Signing pass uses only the configured profile.' }
    $ldflags += " -X main.agentBReleaseProfile=$((Get-ArtifactProfile).EKU)"
}
function Build-WindowsBinaries {
    Push-Location $sourceRoot
    $resourceDirectory = $null
    $objects = @()
    try {
        $arch = $Architecture
        # item 3cw: the company the product names; the signer's own name is the certificate's to say
        $company = 'Cutlass LLC'
        $company | & node (Join-Path $sourceRoot 'tools\privacy-gate.mjs') @($privacyScope) --version-resource-company
        if ($LASTEXITCODE -ne 0) { throw "Version resource privacy check exited $LASTEXITCODE." }

        $resourceDirectory = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-resource-' + [Guid]::NewGuid().ToString('N'))
        $null = New-Item -ItemType Directory -Path $resourceDirectory
        Copy-Item -LiteralPath (Join-Path $sourceRoot 'cmd\harness\Agent_b.ico') -Destination (Join-Path $resourceDirectory 'Agent_b.ico')
        $version = $sourceTag.TrimStart('v')
        $details = @{ProductName='agent_b'; FileDescription='agent_b'; FileVersion=$version; ProductVersion=$version}
        $details.CompanyName = $company; $details.LegalCopyright = "Copyright (c) 2026 $company"
        $resource = @{
            RT_GROUP_ICON = @{'#1' = @{'0000' = 'Agent_b.ico'}}
            RT_VERSION = @{'#1' = @{'0000' = @{fixed = @{file_version=$version; product_version=$version}; info = @{'0409' = $details}}}}
        }
        $jsonPath = Join-Path $resourceDirectory 'resource.json'
        [IO.File]::WriteAllText($jsonPath, ($resource | ConvertTo-Json -Depth 8))
        $resourceObject = Join-Path $resourceDirectory 'resource.syso'
        & $go run github.com/tc-hib/go-winres@v0.3.3 make --in $jsonPath --arch $arch --out $resourceObject --no-suffix
        if ($LASTEXITCODE -ne 0) { throw 'Windows resource generation failed.' }
        foreach ($package in @('harness', 'agentb')) {
            $path = Join-Path $sourceRoot "cmd\$package\rsrc_candidate_windows_$arch.syso"
            [IO.File]::Copy($resourceObject, $path, $false)
            $objects += $path
        }

        # Only the two product builds are cross-compiled; the tools above run here.
        $previousArchitecture = $env:GOARCH
        $env:GOARCH = $arch
        try {
        & $go build -trimpath -ldflags $ldflags -o $binary ./cmd/harness
        if ($LASTEXITCODE -ne 0) { throw "go build of cmd/harness exited $LASTEXITCODE." }
        $cliLdflags = "-X harness/internal/buildinfo.Tag=$sourceTag -X harness/internal/buildinfo.Commit=$Commit -X harness/internal/buildinfo.Dirty=$Dirty -X harness/internal/buildinfo.ReleaseIdentity=$identityMarker"
        & $go build -trimpath -ldflags $cliLdflags -o $cliBinary ./cmd/agentb
        if ($LASTEXITCODE -ne 0) { throw "go build of cmd/agentb exited $LASTEXITCODE." }
        } finally { $env:GOARCH = $previousArchitecture }
        foreach ($program in @($binary, $cliBinary)) {
            $info = (Get-Item -LiteralPath $program).VersionInfo
            if ($info.ProductName -cne 'agent_b' -or $info.FileDescription -cne 'agent_b' -or $info.FileVersion -ne $version -or $info.ProductVersion -ne $version -or [string]$info.CompanyName -ne $company) {
                throw "Windows file details did not match the build for $([IO.Path]::GetFileName($program))."
            }
        }
    } finally {
        foreach ($path in $objects) { [IO.File]::Delete($path) }
        if ($resourceDirectory -and (Test-Path -LiteralPath $resourceDirectory)) {
            foreach ($name in @('Agent_b.ico', 'resource.json', 'resource.syso')) { [IO.File]::Delete((Join-Path $resourceDirectory $name)) }
            [IO.Directory]::Delete($resourceDirectory)
        }
        Pop-Location
    }
}
if ($UseExistingSignedBinary) {
    if (-not $SignForTest) { throw '-UseExistingSignedBinary requires -SignForTest.' }
    if (-not (Test-Path -LiteralPath $binary -PathType Leaf)) { throw "Existing signed test candidate not found: $binary" }
    $existingSignature = Get-AuthenticodeSignature -LiteralPath $binary
    $releaseSigned = $false
    if ($existingSignature.SignerCertificate.Subject -ne 'CN=Agent_b Disposable Test Signing') {
        $releaseSigned = (Get-ArtifactProfile).EKU -in $existingSignature.SignerCertificate.EnhancedKeyUsageList.ObjectId
    }
    if ($existingSignature.Status -ne 'Valid' -or ((-not $TestSignatureWithoutTimestamp) -and -not $existingSignature.TimeStamperCertificate) -or
        ($existingSignature.SignerCertificate.Subject -ne 'CN=Agent_b Disposable Test Signing' -and -not $releaseSigned)) {
        throw 'EXISTING TEST CANDIDATE REFUSED: a valid disposable-test signature with the requested timestamp policy is required.'
    }
} else {
    # Start without prior outputs so the bundle and Authenticode signature are never appended twice.
    foreach ($previous in @($binary, $cliBinary)) {
        if (Test-Path -LiteralPath $previous -PathType Leaf) { Remove-Item -LiteralPath $previous -Force }
    }
    Build-WindowsBinaries
    $bytes = [IO.File]::ReadAllBytes($binary)
    $pe = [BitConverter]::ToInt32($bytes, 0x3c)
    $subsystem = [BitConverter]::ToUInt16($bytes, $pe + 24 + 68)
    if ($subsystem -ne 2) { throw "Agent_b.exe PE subsystem is $subsystem, expected 2 (WINDOWS_GUI)." }
    $machine = [BitConverter]::ToUInt16($bytes, $pe + 4)
    if ($machine -ne @{ amd64 = 0x8664; arm64 = 0xAA64 }[$Architecture]) { throw ('Agent_b.exe is built for machine 0x{0:X4}, expected {1}.' -f $machine, $Architecture) }
    & node (Join-Path $sourceRoot 'tools\privacy-gate.mjs') @($privacyScope) --binary $binary $cliBinary
    if ($LASTEXITCODE -ne 0) { throw "Privacy scan of unsigned executable bytes exited $LASTEXITCODE." }
    # Item 2lt: agentb.exe is signed HERE, between its build and the bundle
    # capture below, because the bundle is what reaches an installed machine and
    # the release path already signed the payload before this script ran. It
    # carries no embedded bundle, so signing it early is safe in a way it is not
    # for Agent_b.exe -- which is why that one is still signed last.
    #
    # The test path does not come through here: it signs its own disposable
    # payload copy a few lines below, with its own certificate.
    if ($Artifact) {
        & (Join-Path $sourceRoot 'tools\sign-release.ps1') -Path $sourceRoot -Artifact -CliOnly
        if ($LASTEXITCODE -ne 0) { throw 'Artifact Signing failed for agentb.exe.' }
    } elseif (-not $SignForTest -and -not [string]::IsNullOrWhiteSpace($SigningThumbprint)) {
        & (Join-Path $sourceRoot 'tools\sign-release.ps1') -Path $sourceRoot -Thumbprint $SigningThumbprint -CliOnly
        if ($LASTEXITCODE -ne 0) { throw "Signing agentb.exe exited $LASTEXITCODE." }
    } elseif (-not $SignForTest) {
        # An unsigned CLI must never reach a bundle silently. A build with no
        # thumbprint is a local build, and it says so rather than producing a
        # candidate whose installed CLI 2km would refuse.
        Write-Host 'BUILD NOTE: no -SigningThumbprint, so agentb.exe is unsigned in this bundle; this is not a releasable candidate.'
    }
    $payloadRoot = $sourceRoot
    $testPayloadRoot = $null
    if ($SignForTest) {
        # Never Authenticode-sign tracked working-tree scripts in place. Build
        # the disposable payload from a private copy, sign that copy, and then
        # capture exactly those signed bytes.
        $testPayloadRoot = Join-Path ([IO.Path]::GetTempPath()) ('Agent_b-signed-payload-' + [Guid]::NewGuid().ToString('N'))
        $null = New-Item -ItemType Directory -Path $testPayloadRoot
        foreach ($directory in @('web', 'prompts', 'docs', 'policy')) {
            Copy-Item -LiteralPath (Join-Path $sourceRoot $directory) -Destination (Join-Path $testPayloadRoot $directory) -Recurse
        }
        foreach ($name in @('WebView2Loader.dll', 'agentb.exe', 'harness.example.json', 'SECURITY.md', 'LICENSE', 'NOTICE', 'runtime-scripts.txt')) {
            Copy-Item -LiteralPath (Join-Path $sourceRoot $name) -Destination (Join-Path $testPayloadRoot $name)
        }
        foreach ($relative in @(Get-Content -LiteralPath (Join-Path $sourceRoot 'runtime-scripts.txt'))) {
            $from = Join-Path $sourceRoot ($relative.Replace('/', '\'))
            $to = Join-Path $testPayloadRoot ($relative.Replace('/', '\'))
            $null = New-Item -ItemType Directory -Path (Split-Path -Parent $to) -Force
            Copy-Item -LiteralPath $from -Destination $to
        }
        & (Join-Path $sourceRoot 'tools\sign-test-candidate.ps1') -SourceDirectory $testPayloadRoot -PayloadOnly -NoTimestamp:$TestSignatureWithoutTimestamp
        if ($LASTEXITCODE -ne 0) { throw "Disposable payload signing exited $LASTEXITCODE." }
        $payloadRoot = $testPayloadRoot
    }
    try { Add-EmbeddedInstallBundle -Root $payloadRoot -Executable $binary } finally {
        if ($testPayloadRoot -and (Test-Path -LiteralPath $testPayloadRoot)) {
            $resolvedPayload = [IO.Path]::GetFullPath($testPayloadRoot)
            if ((Split-Path -Leaf $resolvedPayload) -notlike 'Agent_b-signed-payload-*') { throw "Refusing unexpected payload cleanup: $resolvedPayload" }
            Remove-Item -LiteralPath $resolvedPayload -Recurse -Force
        }
    }
    & node (Join-Path $sourceRoot 'tools\privacy-gate.mjs') @($privacyScope) --binary $binary
    if ($LASTEXITCODE -ne 0) { throw "Privacy scan of bundled executable bytes exited $LASTEXITCODE." }

    # A test build must be signed before anything executes it, including the
    # identity probe below. This ordering is intentional: signing after
    # -version would still expose the raw Go output to real-time protection.
    if ($SignForTest) {
        & (Join-Path $sourceRoot 'tools\sign-test-candidate.ps1') -SourceDirectory $sourceRoot -BinaryOnly -NoTimestamp:$TestSignatureWithoutTimestamp
    }
}

$sha = (Get-FileHash -LiteralPath $binary -Algorithm SHA256).Hash.ToLowerInvariant()
if ($crossBuild) {
    # This PC cannot run it. The identity marker below is read from its bytes; the
    # hosted ARM job builds the same commit, runs it and holds one chat.
    $reported = [pscustomobject]@{ tag = $sourceTag; commit = $Commit; dirty = ($Dirty -eq 'true'); display = $Commit.Substring(0, 12) + $(if ($Dirty -eq 'true') { '+dirty' }); source = 'ldflags'; executable_sha256 = $sha }
    Write-Host "CROSS BUILD: $Architecture on $hostArchitecture; -version was not run"
} else {
    $reported = (& $binary -version | Out-String) | ConvertFrom-Json
    if ($LASTEXITCODE -ne 0) { throw "Agent_b.exe -version exited $LASTEXITCODE." }
}
$failures = @()
if ($reported.tag -ne $sourceTag) { $failures += "tag $($reported.tag) (expected $sourceTag)" }
if ($ExpectedTag -and $reported.tag -ne $ExpectedTag) { $failures += "tag $($reported.tag) (release is $ExpectedTag)" }
if ($reported.commit -ne $Commit) { $failures += "commit $($reported.commit) (expected $Commit)" }
if ([string]([bool]$reported.dirty).ToString().ToLowerInvariant() -ne $Dirty) { $failures += "dirty $($reported.dirty) (expected $Dirty)" }
if ($reported.source -ne 'ldflags') { $failures += "identity source $($reported.source) (expected ldflags)" }
if ($reported.executable_sha256 -ne $sha) { $failures += "reported sha256 $($reported.executable_sha256) (file is $sha)" }
if ($ExpectedTag -and [bool]$reported.dirty) { $failures += 'a dirty tree (a release is built from a clean commit)' }
# The installer reads one explicit identity marker without running the exe.
# The marker survives -trimpath while compiler and linker machine paths do not.
$text = [Text.Encoding]::GetEncoding(28591).GetString([IO.File]::ReadAllBytes($binary))
$embeddedIdentity = [regex]::Match($text, 'agentb-release-identity:(v[0-9A-Za-z.+-]+):([0-9a-f]{40})')
if (-not $embeddedIdentity.Success -or $embeddedIdentity.Groups[1].Value -ne $sourceTag -or $embeddedIdentity.Groups[2].Value -ne $Commit) {
    $failures += 'build information the installer can read without running it (no matching release identity marker)'
}
if ($failures.Count) { throw "CANDIDATE BUILD REFUSED: Agent_b.exe reports $($failures -join '; '). No manifest was written." }

# Item 2hc (v1.3.0/W2): the release step pins the one native file we ship and
# did not build. A candidate whose loader does not match scripts/webview2-loader
# .json by BOTH hash and Authenticode signature is refused here, before it can
# reach an installer - the installer checks again, because the candidate can be
# copied between machines after this step.
$loaderPinPath = Join-Path $sourceRoot 'scripts\webview2-loader.json'
if (-not (Test-Path -LiteralPath $loaderPinPath -PathType Leaf)) { throw 'scripts\webview2-loader.json is missing; the WebView2 loader cannot be pinned.' }
$loaderPin = Get-Content -Raw -LiteralPath $loaderPinPath | ConvertFrom-Json
$loaderPath = Join-Path $sourceRoot $loaderPin.file
if (-not (Test-Path -LiteralPath $loaderPath -PathType Leaf)) { throw "$($loaderPin.file) is missing from $sourceRoot." }
$loaderSha = (Get-FileHash -LiteralPath $loaderPath -Algorithm SHA256).Hash.ToLowerInvariant()
if ($loaderSha -ne ([string]$loaderPin.sha256).ToLowerInvariant()) {
    throw "LOADER REFUSED: $($loaderPin.file) is sha256 $loaderSha; scripts\webview2-loader.json names $($loaderPin.sha256)."
}
$loaderSignature = Get-AuthenticodeSignature -LiteralPath $loaderPath
if ($loaderSignature.Status -ne 'Valid') { throw "LOADER REFUSED: $($loaderPin.file) Authenticode status is $($loaderSignature.Status), expected Valid." }
if ([string]$loaderSignature.SignerCertificate.Thumbprint -ne [string]$loaderPin.signature.thumbprint) {
    throw "LOADER REFUSED: $($loaderPin.file) signer thumbprint is $($loaderSignature.SignerCertificate.Thumbprint); the pin names $($loaderPin.signature.thumbprint)."
}
Write-Host "LOADER: $($loaderPin.file) $($loaderPin.file_version) sha256 $loaderSha, $($loaderPin.signature.subject)"

$manifest = [ordered]@{
    schema     = 1
    tag        = $reported.tag
    commit     = $reported.commit
    dirty      = [bool]$reported.dirty
    display    = $reported.display
    architecture = $Architecture
    exe_sha256 = $sha
    exe_bytes  = (Get-Item -LiteralPath $binary).Length
    built_at   = (Get-Date).ToUniversalTime().ToString('o')
    webview2_loader = [ordered]@{
        file       = [string]$loaderPin.file
        version    = [string]$loaderPin.file_version
        sha256     = $loaderSha
        package    = [string]$loaderPin.package + ' ' + [string]$loaderPin.package_version
        thumbprint = [string]$loaderPin.signature.thumbprint
    }
}
if ($SignForTest) {
    $testSignature = Get-AuthenticodeSignature -LiteralPath $binary
    if ($testSignature.Status -ne 'Valid' -or ((-not $TestSignatureWithoutTimestamp) -and -not $testSignature.TimeStamperCertificate)) {
        throw 'SIGNED TEST CANDIDATE REFUSED: Authenticode signature does not verify with the requested timestamp policy.'
    }
    $manifest['test_signature'] = [ordered]@{
        thumbprint = $testSignature.SignerCertificate.Thumbprint
        subject = $testSignature.SignerCertificate.Subject
        timestamped = -not $TestSignatureWithoutTimestamp
    }
}
[IO.File]::WriteAllText($manifestPath, ($manifest | ConvertTo-Json) + [Environment]::NewLine, [Text.UTF8Encoding]::new($false))
Write-Host "CANDIDATE: Agent_b.exe $($manifest.tag) $($manifest.display) sha256 $sha"
Write-Host "MANIFEST: $manifestPath"
exit 0
