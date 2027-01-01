#requires -Version 7.0
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$Tag,
    [Parameter(Mandatory)][string]$Repository,
    [switch]$VerifyOnly,
    [string]$Directory = (Join-Path $PSScriptRoot '../../dist')
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/notes.ps1"
if ($Tag -cnotmatch $releaseTagPattern) { throw 'Invalid release tag.' }
$version = $Tag.Substring(1)
$files = @("Tungsten-$version-windows-amd64-portable.zip","Tungsten-$version-windows-amd64-setup.exe",
           "Tungsten-$version-source.zip",'update.json','update.json.mldsa87','update.json.sig')
Push-Location $Directory
try {
    $hashes = @(foreach ($name in $files) {
        $item = Get-Item -LiteralPath $name
        if ($item.Length -eq 0 -or $item.Name -cne $name) { throw "Invalid release file $name." }
        (Get-FileHash -LiteralPath $name).Hash.ToLowerInvariant() + '  ' + $name
    })
    [IO.File]::WriteAllLines((Join-Path $PWD 'SHA256SUMS.txt'),$hashes)
    if ($VerifyOnly) { return }
    $built = & git rev-parse HEAD
    if ($LASTEXITCODE) { throw 'Cannot identify the build commit.' }
    $tagCommit = & gh api "repos/$Repository/commits/$Tag" --jq .sha
    if ($LASTEXITCODE -or $tagCommit -cne $built) { throw 'The remote tag does not match the build commit.' }
    $published = @(& gh api --paginate "repos/$Repository/releases?per_page=100" --jq '.[] | select(.draft == false) | .tag_name')
    if ($LASTEXITCODE) { throw 'Cannot list published releases.' }
    $notes = Get-ReleaseNotes -Tag $Tag -Repository $Repository -PublishedTags $published
    [IO.File]::WriteAllText((Join-Path $PWD 'release-notes.md'), $notes)
    # Publish only a complete draft. Never overwrite assets on an existing tag.
    $flags = @('--draft','--verify-tag','--notes-file','release-notes.md','--title',"Tungsten $version")
    $publish = @('--draft=false')
    if ($version.Contains('-beta')) { $flags += '--prerelease'; $publish += @('--prerelease','--latest=false') }
    $files += 'SHA256SUMS.txt'
    & gh release create $Tag --repo $Repository @flags @files
    if ($LASTEXITCODE) { throw 'Could not create or upload the release draft.' }
    $draft = & gh release view $Tag --repo $Repository --json isDraft,assets | ConvertFrom-Json
    if ($LASTEXITCODE -or -not $draft.isDraft -or $draft.assets.Count -ne $files.Count) { throw 'Incomplete draft.' }
    foreach ($name in $files) {
        $asset = @($draft.assets | Where-Object name -CEQ $name)
        if ($asset.Count -ne 1 -or $asset[0].size -ne (Get-Item -LiteralPath $name).Length) { throw 'Unexpected draft asset.' }
    }
    & gh release edit $Tag --repo $Repository @publish
    if ($LASTEXITCODE) { throw 'Release was not published.' }
} finally { Pop-Location }
