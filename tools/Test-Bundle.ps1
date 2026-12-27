#requires -Version 7.0
# Check the unpacked application and, for releases, its adjacent ZIP.
# No extraction, installation, service access or code execution from the package.
[CmdletBinding()]
param(
    [Parameter(Mandatory, ParameterSetName='Archive')][string]$ZipPath,
    [Parameter(Mandatory, ParameterSetName='Local')][string]$Directory
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$zipFile = $null
if ($PSCmdlet.ParameterSetName -eq 'Archive') {
    $zipFile = [IO.Path]::GetFullPath($ZipPath)
    if ([IO.Path]::GetFileName($zipFile) -cnotmatch '^Tungsten-\d+\.\d+\.\d+(-beta(\.\d+)?)?-windows-amd64-portable\.zip$') { throw 'Expected a Tungsten release ZIP.' }
    $directory = $zipFile.Substring(0,$zipFile.Length-4)
} else {
    $directory = [IO.Path]::GetFullPath($Directory)
}
foreach ($p in @($zipFile,$directory,(Join-Path $directory 'licenses'))) {
    if (-not $p) { continue }
    if ([IO.File]::GetAttributes($p) -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected release link.' }
}
$manifestName = 'package-manifest.json'
$manifestFile = Join-Path $directory $manifestName
if ([IO.File]::GetAttributes($manifestFile) -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected manifest link.' }
if ([IO.FileInfo]::new($manifestFile).Length -gt 1MB) { throw 'Oversized release manifest.' }
$manifest = [IO.File]::ReadAllText($manifestFile) | ConvertFrom-Json
if ($manifest.version -cnotmatch '^\d+\.\d+\.\d+(-beta(\.\d+)?)?$' -or
    ($zipFile -and [IO.Path]::GetFileName($directory) -cne "Tungsten-$($manifest.version)-windows-amd64-portable")) {
    throw 'Package name and version do not match.'
}

$required = @('TungstenMaintenance.exe','README.txt','Tungsten.exe','TungstenService.exe',
              'WinDivert.dll','WinDivert64.sys',
              'licenses/Tungsten.txt','licenses/THIRD-PARTY.txt','licenses/Go.txt','licenses/WinDivert.txt')
$expected = [Collections.Generic.Dictionary[string,string]]::new([StringComparer]::OrdinalIgnoreCase)
foreach ($file in $manifest.files) {
    $name = [string]$file.name
    if (($name -cnotin $required -and $name -cnotmatch '^licenses/[A-Za-z0-9._-]+\.txt$') -or
        $file.sha256 -cnotmatch '^[0-9a-f]{64}$') { throw 'Invalid filename or SHA-256 in release manifest.' }
    $expected.Add($name,$file.sha256)
}
foreach ($name in $required) {
    if ($name -cnotin $expected.Keys) { throw "Required file missing from manifest: $name" }
}
$license = Join-Path $PSScriptRoot '../LICENSE'
if ((Get-FileHash -LiteralPath $license -Algorithm SHA256).Hash -ne $expected['licenses/Tungsten.txt']) {
    throw 'The packaged Tungsten license differs from the repository LICENSE.'
}
$expected.Add($manifestName,(Get-FileHash -LiteralPath $manifestFile -Algorithm SHA256).Hash)
$disk = [Collections.Generic.HashSet[string]]::new([StringComparer]::Ordinal)
foreach ($dir in @($directory,(Join-Path $directory 'licenses'))) {
    foreach ($item in Get-ChildItem -LiteralPath $dir -Force) {
        if ($item.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected file link in bundle.' }
        $relative = [IO.Path]::GetRelativePath($directory,$item.FullName).Replace('\','/')
        if ($item.PSIsContainer -and $relative -ceq 'licenses') { continue }
        if ($item.PSIsContainer -or $relative -cnotin $expected.Keys) { throw "Unexpected file in release: $relative" }
        if ((Get-FileHash -LiteralPath $item.FullName -Algorithm SHA256).Hash -ne $expected[$relative]) {
            throw "File hash mismatch: $relative"
        }
        $null = $disk.Add($relative)
    }
}
if ($disk.Count -ne $expected.Count) { throw 'Incomplete release directory.' }
foreach ($name in 'Tungsten.exe','TungstenService.exe','TungstenMaintenance.exe') {
    $binary = [Diagnostics.FileVersionInfo]::GetVersionInfo((Join-Path $directory $name))
    if ($binary.ProductVersion -cne $manifest.version) {
        throw "PE version mismatch: $name"
    }
    if ($zipFile -and $binary.ProductName -cne 'Tungsten') {
        throw "Expected the release Portable package. Unexpected product in $name."
    }
}

if (-not $zipFile) {
    "Local build matches all $($expected.Count) files (including manifest)."
    return
}
$archive = [IO.Compression.ZipFile]::OpenRead($zipFile)
try {
    foreach ($entry in $archive.Entries) {
        $name = $entry.FullName
        if (-not $disk.Remove($name)) { throw "Duplicate or unexpected ZIP entry: $name" }
        $file = [IO.FileInfo]::new((Join-Path $directory $name))
        if ($entry.Length -ne $file.Length -or $entry.Length -gt 128MB) { throw "ZIP size mismatch: $name" }
        $stream = $entry.Open()
        try {
            if ((Get-FileHash -InputStream $stream -Algorithm SHA256).Hash -ne $expected[$name]) {
                throw "ZIP hash mismatch: $name"
            }
        } finally { $stream.Dispose() }
    }
    if ($disk.Count -ne 0) { throw 'Incomplete ZIP archive.' }
} finally { $archive.Dispose() }
"Release ZIP matches all $($expected.Count) files (including manifest)."
