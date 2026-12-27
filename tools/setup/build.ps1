#requires -Version 7.0
[CmdletBinding()]
param(
    [Parameter(Mandatory)][string]$WorkDir,
    [Parameter(Mandatory)][string]$Package,
    [Parameter(Mandatory)][string]$IconPath,
    [Parameter(Mandatory)][string]$Version,
    [Parameter(Mandatory)][string]$Numeric,
    [Parameter(Mandatory)][string]$Destination
)
Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
$cache = [IO.Directory]::CreateDirectory((Join-Path $root '.cache')).FullName
# Extract a fresh compiler from the pinned archive. No global installation.
$archive = Join-Path $cache 'tools.innosetup.6.7.3.nupkg'
$digest = 'F780898E402FF80612CC8D9FCB8C6E02932BD1CB4C900FFDAA31F9341CFB49F4'
if (-not [IO.File]::Exists($archive)) {
    $incoming = Join-Path $cache ([Guid]::NewGuid().ToString('N') + '.download')
    Invoke-WebRequest 'https://api.nuget.org/v3-flatcontainer/tools.innosetup/6.7.3/tools.innosetup.6.7.3.nupkg' -OutFile $incoming
    if ((Get-FileHash $incoming).Hash -cne $digest) { throw 'Inno Setup archive checksum mismatch.' }
    [IO.File]::Move($incoming,$archive)
}
if ((Get-FileHash $archive).Hash -cne $digest) { throw 'Inno Setup archive checksum mismatch.' }
$dir = Join-Path $WorkDir 'inno'
[IO.Compression.ZipFile]::ExtractToDirectory($archive,$dir)
$compiler = Join-Path $dir 'tools/ISCC.exe'
if ((Get-AuthenticodeSignature $compiler).Status -ne 'Valid') { throw 'Invalid compiler signature.' }
$base = "Tungsten-$Version-windows-amd64-setup"
& $compiler /Q "/DPackage=$Package" "/DSetupIcon=$IconPath" "/DProductVersion=$Version" "/DNumericVersion=$Numeric" "/O$Destination" "/F$base" (Join-Path $PSScriptRoot 'Tungsten.iss')
if ($LASTEXITCODE -ne 0) { throw 'Setup build failed.' }
$file = Join-Path $Destination "$base.exe"
$info = [Diagnostics.FileVersionInfo]::GetVersionInfo($file)
if ($info.ProductVersion.TrimEnd() -cne $Version -or $info.FileVersion.TrimEnd() -cne $Numeric) {
    throw 'Setup version mismatch.'
}
Write-Output "File: $file"
Write-Output "SHA256: $((Get-FileHash $file).Hash.ToLowerInvariant())"
