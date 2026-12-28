#requires -Version 7.0
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
. "$PSScriptRoot/notes.ps1"

function Invoke-TestGit {
    & git -c user.name=Test -c user.email=test@example.invalid -c commit.gpgSign=false -c tag.gpgSign=false @args
    if ($LASTEXITCODE) { throw 'Cannot prepare synthetic history.' }
}

function Add-TestRelease([string]$Tag, [string]$Subject, [string]$File = 'app.txt') {
    Set-Content -LiteralPath $File -Value $Subject -NoNewline
    Invoke-TestGit add -- $File
    Invoke-TestGit commit -q -m $Subject -m 'Private test body'
    Invoke-TestGit tag $Tag
}

$temp = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$root = Join-Path $temp ('Tungsten-Notes-' + [guid]::NewGuid().ToString('N'))
$null = New-Item -ItemType Directory -Path $root
Push-Location $root
try {
    Invoke-TestGit init -q
    Add-TestRelease v1.0.0 'Initial release'
    Add-TestRelease v1.1.0-beta.2 'Add profiles'
    Add-TestRelease v1.1.0-beta.10 'Edit profiles'
    Add-TestRelease v1.1.0-beta.11 'Fix sorting (#5)'
    Add-TestRelease v1.1.0-beta.12 'Исправить импорт'
    Add-TestRelease v1.1.0 'Change agent instructions' 'AGENTS.md'
    $published = @('v1.1.0-beta.10','v1.0.0','v1.1.0-beta.2','v1.1.0-beta.12')

    function Assert-Notes($Tag, $Changes, $Link) {
        $actual = Get-ReleaseNotes $Tag example/app $published
        $expected = "## What's Changed`n`n$Changes`n`nFull changelog: https://github.com/example/app/$Link"
        if ($actual -cne $expected) { throw "Incorrect release notes for $Tag." }
    }
    Assert-Notes v1.0.0 '- Initial release' 'commits/v1.0.0'
    $beta = "- Исправить импорт`n- Fix sorting (#5)"
    Assert-Notes v1.1.0-beta.12 $beta 'compare/v1.1.0-beta.10...v1.1.0-beta.12'
    Assert-Notes v1.1.0 "$beta`n- Edit profiles`n- Add profiles" 'compare/v1.0.0...v1.1.0'
    Write-Output 'Synthetic release notes passed.'
} finally {
    Pop-Location
    if ([IO.Path]::GetFullPath($root) -eq $root -and [IO.Path]::GetDirectoryName($root) -eq $temp.TrimEnd('\','/')) {
        Remove-Item -LiteralPath $root -Recurse -Force
    }
}
