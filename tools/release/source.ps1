#requires -Version 7.0
# Export the tagged tree plus the exact source archives for components
# documented in docs/development.md. Never walk the developer's worktree.
[CmdletBinding()]
param([Parameter(Mandatory)][string]$Version,[string]$Destination)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
Push-Location $root
try {
    & go run -mod=readonly ./tools/release version $Version | Out-Null
    if ($LASTEXITCODE) { throw 'Invalid version.' }
    if (-not $Destination) { $Destination = Join-Path $root 'dist' }
    $dest = [IO.Directory]::CreateDirectory($Destination).FullName
    $cache = [IO.Directory]::CreateDirectory((Join-Path $root '.cache')).FullName
    $windivert = Join-Path $cache 'WinDivert-2.2.2-Source.zip'
    if (-not [IO.File]::Exists($windivert)) {
        Invoke-WebRequest 'https://reqrypt.org/download/WinDivert-2.2.2-Source.zip' -OutFile $windivert
    }
    if ((Get-FileHash $windivert).Hash -cne '8E904FBEEF2A6180FFC533E9B636AFD14282AF7510E421A9CB381D978302ACD9') {
        throw 'WinDivert source checksum mismatch.'
    }
    $sources = @{'WinDivert-2.2.2-Source.zip'=$windivert}
    foreach ($module in 'github.com/xtls/xray-core','github.com/xtls/reality','layeh.com/gopher-luar') {
        $info = & go mod download -json $module | ConvertFrom-Json
        if ($LASTEXITCODE -or -not $info.Zip -or -not $info.Sum) { throw "Missing sources for $module." }
        $sources[$module.Replace('/','_') + '-' + $info.Version + '.zip'] = $info.Zip
    }
    & go mod verify
    if ($LASTEXITCODE) { throw 'Dependency verification failed.' }
    $out = Join-Path $dest "Tungsten-$Version-source.zip"
    & git archive --format=zip "--output=$out" HEAD
    if ($LASTEXITCODE) { throw 'git archive failed.' }
    $zip = [IO.Compression.ZipFile]::Open($out,[IO.Compression.ZipArchiveMode]::Update)
    try {
        foreach ($name in ($sources.Keys | Sort-Object)) {
            $entry = [IO.Compression.ZipFileExtensions]::CreateEntryFromFile($zip,$sources[$name],"third-party-source/$name",[IO.Compression.CompressionLevel]::NoCompression)
            $entry.LastWriteTime = [DateTimeOffset]::new(2000,1,1,0,0,0,[TimeSpan]::Zero)
        }
    } finally { $zip.Dispose() }
    Write-Output "File: $out"
} finally { Pop-Location }
