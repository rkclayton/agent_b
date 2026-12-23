[CmdletBinding()]
param(
    # The tree the arm64 candidate is built from; its loader and pin are replaced.
    [Parameter(Mandatory = $true)][string]$Root,
    # A staged candidate whose signed payload is copied into Root first.
    [string]$From
)

# Item 3cr: Windows on ARM is the same source with one other native file, the
# WebView2 loader, and its pin. Everything after this step - build, sign, verify,
# install - reads the tree the way it reads the x64 one.
$ErrorActionPreference = 'Stop'
$target = [IO.Path]::GetFullPath($Root)
if ($From) {
    $source = [IO.Path]::GetFullPath($From).TrimEnd('\')
    if (Test-Path -LiteralPath $target) { throw "refusing to prepare over $target" }
    $null = New-Item -ItemType Directory -Path $target
    foreach ($item in @(Get-ChildItem -LiteralPath $source -Force)) {
        if ($item.FullName.TrimEnd('\') -eq $target.TrimEnd('\')) { continue }
        if ($item.Name -in @('Agent_b.exe', 'Agent_b-setup.exe', 'agentb.exe', 'candidate-final.json')) { continue }
        Copy-Item -LiteralPath $item.FullName -Destination (Join-Path $target $item.Name) -Recurse -Force
    }
}
$native = Join-Path $target 'native\arm64'
foreach ($file in @('WebView2Loader.dll', 'webview2-loader.json')) {
    if (-not (Test-Path -LiteralPath (Join-Path $native $file) -PathType Leaf)) { throw "native\arm64\$file is missing from $target." }
}
Copy-Item -LiteralPath (Join-Path $native 'WebView2Loader.dll') -Destination (Join-Path $target 'WebView2Loader.dll') -Force
Copy-Item -LiteralPath (Join-Path $native 'webview2-loader.json') -Destination (Join-Path $target 'scripts\webview2-loader.json') -Force
Write-Host "ARM64 TREE: $target"
