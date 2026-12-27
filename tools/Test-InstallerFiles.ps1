#requires -Version 5.1
# Offline validation of selected build and installer functions on synthetic files only.
[CmdletBinding()]
param()

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$scripts = @(Get-ChildItem -LiteralPath $PSScriptRoot -Filter '*.ps1' -Recurse -File | ForEach-Object FullName)
$sources = @{
    'Test-Installed.ps1' = @('Get-AttributesOrNull','Assert-NoReparse','Assert-Package')
    'build.ps1' = @('Get-FileDigest','Copy-StagedFiles')
}
$functions = @($sources.Values | ForEach-Object { $_ })
$installFunctions = @{}
foreach ($script in $scripts) {
    $tokens = $null
    $errors = $null
    $ast = [Management.Automation.Language.Parser]::ParseFile($script, [ref]$tokens, [ref]$errors)
    if ($errors.Count) { throw "PowerShell syntax errors in $script" }
    $scriptName = [IO.Path]::GetFileName($script)
    if ([IO.Path]::GetDirectoryName($script) -eq $PSScriptRoot -and $sources.ContainsKey($scriptName)) {
        foreach ($node in $ast.FindAll({ param($n)
            $n -is [Management.Automation.Language.FunctionDefinitionAst]
        }, $true)) {
            if ($node.Name -in $sources[$scriptName]) {
                if ($installFunctions.ContainsKey($node.Name)) { throw 'Duplicate validation function.' }
                $installFunctions[$node.Name] = $node.Extent.Text
            }
        }
    }
}
foreach ($name in $functions) {
    if (-not $installFunctions.ContainsKey($name)) { throw "Missing validation function $name" }
}
# Load only the named functions, never the installer or build script body.
. ([scriptblock]::Create(($functions | ForEach-Object { $installFunctions[$_] }) -join "`n"))

function Assert-Rejected([scriptblock] $Action, [string] $Reason) {
    try { & $Action | Out-Null } catch {
        if ($_.Exception.Message -cne $Reason) { throw }
        return
    }
    throw 'Invalid synthetic input was accepted.'
}
function Write-TestManifest($Manifest) {
    [IO.File]::WriteAllText((Join-Path $root 'package-manifest.json'),
        ($Manifest | ConvertTo-Json -Depth 5))
}

# The fixtures below are plain text. Supply only the PE field read by
# Assert-Package, keeping its real file, hash and product checks intact.
function Get-PackageProductName([string] $Path) {
    if ([IO.Path]::GetFileName($Path) -in $devPrograms) { return 'Tungsten Dev' }
    return 'Tungsten'
}

$temp = [IO.Path]::GetFullPath([IO.Path]::GetTempPath())
$leaf = 'Tungsten-InstallerFiles-' + [Guid]::NewGuid().ToString('N')
$root = [IO.Path]::Combine($temp, $leaf)
Assert-NoReparse $root
$null = [IO.Directory]::CreateDirectory($root)
$names = @('Tungsten.exe','TungstenService.exe','WinDivert.dll','WinDivert64.sys',
    'TungstenMaintenance.exe','README.txt','licenses/Tungsten.txt','licenses/WinDivert.txt')
$samples = @('Test-SOCKS5.yaml','Test-Xray.yaml')
try {
    $null = [IO.Directory]::CreateDirectory((Join-Path $root 'licenses'))
    $records = @(foreach ($name in $names) {
        $file = [IO.Path]::Combine($root, $name)
        [IO.File]::WriteAllText($file, $name)
        @{name=$name; sha256=(Get-FileHash -LiteralPath $file).Hash.ToLowerInvariant()}
    })
    $manifest = @{version='0.1.0'; files=$records}
    Write-TestManifest $manifest
    $devPrograms = @()
    $null = Assert-Package $root
    $programs = @('Tungsten.exe','TungstenService.exe','TungstenMaintenance.exe')
    foreach ($program in $programs) {
        $devPrograms = @($program)
        Assert-Rejected { Assert-Package $root } "Expected the release Portable package. Unexpected product in $program."
    }
    $devPrograms = $programs
    Assert-Rejected { Assert-Package $root } 'Expected the release Portable package. Unexpected product in Tungsten.exe.'
    $devPrograms = @()
    foreach ($bad in $samples + @('../outside','licenses/CON.txt','Other.yaml','Install.ps1')) {
        $manifest.files = $records + @(@{name=$bad;sha256=$records[0].sha256})
        Write-TestManifest $manifest
        Assert-Rejected { Assert-Package $root } 'Invalid package path.'
    }
    $manifest.files = @($records | Where-Object { $_.name -ne 'README.txt' })
    Write-TestManifest $manifest
    Assert-Rejected { Assert-Package $root } 'Package is incomplete.'
    $manifest.files = $records + @(@{name='readme.txt';sha256=$records[5].sha256})
    Write-TestManifest $manifest
    Assert-Rejected { Assert-Package $root } 'Invalid package entry.'
    $manifest.files = $records
    Write-TestManifest $manifest
    [IO.File]::WriteAllText((Join-Path $root 'README.txt'), 'changed')
    Assert-Rejected { Assert-Package $root } 'Package hash or size mismatch.'

    # A locked helper must not leave the old client paired with a new service.
    $out = Join-Path $root 'output'
    $pair = @('Tungsten.exe','TungstenMaintenance.exe')
    $null = [IO.Directory]::CreateDirectory($out)
    try {
        foreach ($name in $pair) { [IO.File]::WriteAllText((Join-Path $out $name), 'old') }
        foreach ($name in $samples) {
            Copy-Item -LiteralPath (Join-Path $PSScriptRoot "../internal/service/testdata/$name") -Destination $out
        }
        $held = [IO.File]::OpenRead((Join-Path $out $pair[1]))
        try {
            try {
                Copy-StagedFiles -Stage $root -Directory $out -Names $pair
                throw 'Staged copy replaced a locked file.'
            } catch [IO.IOException] {
                if ($_.Exception.GetBaseException().HResult -ne -2147024864) { throw } # ERROR_SHARING_VIOLATION
            }
            if ([IO.File]::ReadAllText((Join-Path $out $pair[0])) -ne 'old') { throw 'Partial bundle replacement.' }
        } finally { $held.Dispose() }
        $edited = Join-Path $out $samples[0]
        [IO.File]::WriteAllText($edited, 'edited')
        Assert-Rejected { Copy-StagedFiles -Stage $root -Directory $out -Names $pair } "Move the modified profile out of the build directory: $($samples[0])"
        if ([IO.File]::ReadAllText($edited) -ne 'edited') { throw 'Modified profile was replaced.' }
        Copy-Item -LiteralPath (Join-Path $PSScriptRoot "../internal/service/testdata/$($samples[0])") -Destination $out
        Copy-StagedFiles -Stage $root -Directory $out -Names $pair
        foreach ($name in $samples) {
            if (Test-Path -LiteralPath (Join-Path $out $name)) { throw 'Old test profile remained in the build.' }
        }
        foreach ($name in $pair) {
            if ((Get-FileDigest (Join-Path $out $name)) -ne (Get-FileDigest (Join-Path $root $name))) {
                throw 'Staged copy mismatch.'
            }
        }
    } finally {
        Assert-NoReparse $out
        foreach ($name in $pair + $samples) { [IO.File]::Delete((Join-Path $out $name)) }
        [IO.Directory]::Delete($out, $false)
    }
    Write-Output 'Installer syntax and synthetic file validation passed.'
} finally {
    if ([IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($root)) -ne $temp.TrimEnd('\') -and
        [IO.Path]::GetDirectoryName([IO.Path]::GetFullPath($root)) -ne $temp) {
        throw 'Unexpected temporary directory.'
    }
    Assert-NoReparse $root
    foreach ($name in $names + @('package-manifest.json')) {
        $path = [IO.Path]::Combine($root, $name)
        if ($null -ne (Get-AttributesOrNull $path)) {
            Assert-NoReparse $path
            [IO.File]::Delete($path)
        }
    }
    [IO.Directory]::Delete((Join-Path $root 'licenses'), $false)
    [IO.Directory]::Delete($root, $false)
}
