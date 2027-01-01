#requires -Version 7.0
# Builds a local Windows 11 amd64 bundle. Never registers or loads WinDivert.
[CmdletBinding()]
param(
    [string] $WinDivertArchive,
    [string] $Version,
    [string] $Repository,
    [string] $UpdatePublicKey,
    [switch] $Zip,
    [switch] $Setup,
    [switch] $VMClient,
    [switch] $TrafficCheck,
    [switch] $Test
)

Set-StrictMode -Version Latest
$package = $Zip -or $Setup
if ($VMClient -and $TrafficCheck) { throw 'Build the VM client and probe separately.' }
$vmBuild = $VMClient -or $TrafficCheck
if ($vmBuild -and $package) { throw 'VM test builds cannot be distributed.' }
# Only dist\Tungsten is a side-by-side build. The VM probe upgrades a
# regular Portable installation and must use the release service name.
$dev = -not ($package -or $vmBuild)
$ErrorActionPreference = 'Stop'
$root = [IO.Path]::GetFullPath((Join-Path $PSScriptRoot '..'))
$buildEnvironment = @{
    GOENV = 'off'
    GOWORK = 'off'
    GOOS = 'windows'
    GOARCH = 'amd64'
    CGO_ENABLED = '0'
    GOTOOLCHAIN = 'go1.27.5'
    GOTELEMETRY = 'off'
    GOFLAGS = ''
    TUNGSTEN_REQUIRE_OBSERVER = '1'
    TUNGSTEN_TEST_DLL = $null
    TUNGSTEN_TEST_PACKAGE = $null
    TUNGSTEN_TEST_UDP_RESERVATION = $null
    TUNGSTEN_TEST_RIO_VM = $null
    TUNGSTEN_TEST_PROXY_VM = $null
}
$driverVersion = '2.2.2-A'
$driverDigest = '63cb41763bb4b20f600b6de04e991a9c2be73279e317d4d82f237b150c5f3f15'

function Invoke-GoTool {
    & go.exe @args
    if ($LASTEXITCODE -ne 0) { throw "Go failed ($LASTEXITCODE) while running $($args[0])." }
}
function Get-FileDigest([string] $File) {
    return (Get-FileHash -LiteralPath $File -Algorithm SHA256).Hash.ToLowerInvariant()
}
# Check every existing destination before replacing the first file. Each build
# produces a matched set, even when the version number stays the same.
function Copy-StagedFiles([string] $Stage, [string] $Directory, [string[]] $Names, [string] $ArchiveName) {
    $parent = [IO.Path]::GetDirectoryName($Directory)
    $copies = foreach ($name in $Names) {
        $to = if ($name -eq $ArchiveName) { Join-Path $parent $name } else { Join-Path $Directory $name }
        $from = Join-Path $Stage $name
        if ([IO.Directory]::Exists($to)) { throw "Expected a file at $to" }
        if ([IO.File]::Exists($to)) {
            $attrs = [IO.File]::GetAttributes($to)
            if ($attrs -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected link in build output' }
            if ($attrs -band [IO.FileAttributes]::ReadOnly) {
                if (-not $name.StartsWith('licenses/') -or (Get-FileDigest $from) -ne (Get-FileDigest $to)) {
                    throw "Read-only output file differs from the release. Check $to"
                }
                # Identical license in an older output directory.
                continue
            }
            # Open without truncating, so a busy binary leaves the old bundle intact.
            [IO.File]::Open($to, [IO.FileMode]::Open, [IO.FileAccess]::Write, [IO.FileShare]::Read).Dispose()
        }
        [PSCustomObject]@{ Source = $from; Target = $to }
    }
    # A 0.1.0 build left these profiles in the output directory. Never
    # delete a profile that someone has edited or replaced with a link.
    $samples = @{
        'Test-SOCKS5.yaml' = '39f3275b8fc0c8301a28d29655fffa1a7fc48e49277d43ebf4a699baa6a30604'
        'Test-Xray.yaml' = '3ca5f44a13704d90b53e1e3331957d691efb693faa80df5c7bc691293e7200e3'
    }
    $obsolete = foreach ($name in $samples.Keys) {
        $path = Join-Path $Directory $name
        if (-not [IO.File]::Exists($path)) { continue }
        if (([IO.File]::GetAttributes($path) -band [IO.FileAttributes]::ReparsePoint) -or
            (Get-FileDigest $path) -ne $samples[$name]) {
            throw "Move the modified profile out of the build directory: $name"
        }
        $path
    }
    foreach ($path in $obsolete) { [IO.File]::Delete($path) }
    foreach ($file in $copies) {
        [IO.File]::Copy($file.Source, $file.Target, $true)
    }
}
function Remove-BuildScratch([string] $Path) {
    # Only the two unique directories created by this invocation are disposable.
    # The content-addressed AmneziaWG tree is shared with other builds.
    $dir = [IO.Path]::GetFullPath($Path)
    if ([IO.Path]::GetDirectoryName($dir) -ne $build -or
        [IO.Path]::GetFileName($dir) -cnotmatch '^(package-[0-9a-f]{32}|observer-[0-9]+)$') {
        throw 'Unexpected build scratch path.'
    }
    if (-not [IO.Directory]::Exists($dir)) { return }
    foreach ($item in $build,$dir) {
        if ([IO.File]::GetAttributes($item) -band [IO.FileAttributes]::ReparsePoint) {
            throw 'Unexpected build directory link.'
        }
    }
    if (Get-ChildItem -LiteralPath $dir -Force -Recurse -Attributes ReparsePoint) {
        throw 'Unexpected link inside build directory.'
    }
    Remove-Item -LiteralPath $dir -Recurse -Force
}
function Get-ProgramIconHash([string] $Path, [int] $Size) {
    $icon = if ($Size) { [System.Drawing.Icon]::ExtractIcon($Path, 0, $Size) }
            else { [System.Drawing.Icon]::ExtractAssociatedIcon($Path) }
    if (-not $icon) { throw "Missing program icon in $Path" }
    $stream = [IO.MemoryStream]::new()
    try {
        if ($Size -and ($icon.Width -ne $Size -or $icon.Height -ne $Size)) { throw "Wrong icon size in $Path" }
        $icon.Save($stream)
        $stream.Position = 0
        return (Get-FileHash -InputStream $stream).Hash
    } finally { $stream.Dispose(); $icon.Dispose() }
}
function Update-ProgramIcons([string[]] $Paths) {
    # Explorer may keep the old icon when a build overwrites the same paths.
    # Invalidate just these items, without flushing the system icon cache.
    if (-not ('TungstenBuild.Shell' -as [type])) {
        Add-Type -Namespace TungstenBuild -Name Shell -MemberDefinition @'
        [System.Runtime.InteropServices.DllImport("shell32.dll", CharSet = System.Runtime.InteropServices.CharSet.Unicode)]
        public static extern void SHChangeNotify(int change, uint flags, string path, System.IntPtr unused);
'@
    }
    foreach ($path in $Paths) {
        # SHCNE_UPDATEITEM, SHCNF_PATHW
        [TungstenBuild.Shell]::SHChangeNotify(0x2000, 0x0005, $path, [IntPtr]::Zero)
    }
}
function Get-DriverArchive {
    if ($WinDivertArchive) { return [IO.Path]::GetFullPath($WinDivertArchive) }
    $dir = [IO.Directory]::CreateDirectory((Join-Path $root '.research')).FullName
    $path = Join-Path $dir "WinDivert-$driverVersion.zip"
    if (-not (Test-Path -LiteralPath $path -PathType Leaf)) {
        $tempPath = Join-Path $dir ([Guid]::NewGuid().ToString('N') + '.download')
        Invoke-WebRequest -Uri "https://reqrypt.org/download/WinDivert-$driverVersion.zip" -OutFile $tempPath
        if ((Get-FileDigest $tempPath) -ne $driverDigest) { throw 'WinDivert checksum mismatch.' }
        [IO.File]::Move($tempPath,$path)
    }
    return $path
}
function Copy-DriverFiles([string] $ZipPath, [string] $Directory) {
    if ((Get-FileDigest $ZipPath) -ne $driverDigest) { throw 'WinDivert checksum mismatch.' }
    $archive = [IO.Compression.ZipFile]::OpenRead($ZipPath)
    try {
        $paths = [ordered]@{
            'x64/WinDivert.dll' = 'WinDivert.dll'
            'x64/WinDivert64.sys' = 'WinDivert64.sys'
            'LICENSE' = 'licenses/WinDivert.txt'
        }
        foreach ($item in $paths.GetEnumerator()) {
            $entry = $archive.GetEntry("WinDivert-$driverVersion/$($item.Key)")
            if (-not $entry) { throw "Missing $($item.Key)" }
            [IO.Compression.ZipFileExtensions]::ExtractToFile($entry,(Join-Path $Directory $item.Value),$true)
        }
    } finally { $archive.Dispose() }
    $sys = Get-AuthenticodeSignature -FilePath (Join-Path $Directory 'WinDivert64.sys')
    if ($sys.Status -ne 'Valid') { throw "WinDivert64.sys signature status $($sys.Status)" }
}
function Write-Notices([string] $Directory) {
    $licenses = Join-Path $Directory 'licenses'
    $list = [Collections.Generic.List[string]]::new()
    Copy-Item -LiteralPath (Join-Path $root 'LICENSE') -Destination (Join-Path $licenses 'Tungsten.txt')
    $list.Add("Tungsten for Windows amd64. Built with $(Invoke-GoTool version).")
    $list.Add('Tungsten.txt covers the original project code and documentation (MIT).')
    $list.Add('Third-party components retain their own licenses.')
    $list.Add('')
    $list.Add("WinDivert $driverVersion (DLL and driver), used under LGPLv3. See WinDivert.txt.")
    $list.Add("WinDivert source: https://reqrypt.org/download/WinDivert-$($driverVersion.Split('-')[0])-Source.zip")
    $list.Add('For rebuild instructions, see docs/development.md in the matching Tungsten source archive.')
    $list.Add('juju/ratelimit uses LGPLv3 with a linking exception. See github.com_juju_ratelimit-LICENSE.txt.')
    $list.Add('WinDivert.txt also contains the full GNU GPLv3 and LGPLv3 texts.')
    $list.Add('Tungsten adapts the bundled AmneziaWG module in tools/observer for counters, handshake timing, MTU updates, TCP clock resolution, buffer ownership, UDP port reservations and Windows packet batching.')
    $list.Add('The Microsoft Edge WebView2 Runtime must be installed separately on Windows.')
    $list.Add('')
    $goRoot = Invoke-GoTool env GOROOT
    Copy-Item -LiteralPath (Join-Path $goRoot 'LICENSE') -Destination (Join-Path $licenses 'Go.txt')
    $modules = Invoke-GoTool list -mod=readonly -deps -f '{{with .Module}}{{.Path}}|{{.Version}}|{{.Dir}}|{{$.Dir}}{{end}}' ./cmd/... |
        Where-Object { $_ -and -not $_.StartsWith('tungsten|') } |
        Group-Object -Property { $_.Split('|',2)[0] } -CaseSensitive | Sort-Object Name -CaseSensitive
    foreach ($module in $modules) {
        $path,$version,$dir,$null = $module.Group[0].Split('|')
        $safe = $path -replace '[^a-zA-Z0-9._-]', '_'
        # A linked package can have its own license below the module root.
        $folders = [Collections.Generic.HashSet[string]]::new([StringComparer]::OrdinalIgnoreCase)
        foreach ($row in $module.Group) {
            $folder = $row.Split('|')[3]
            if ($folder -ne $dir -and -not $folder.StartsWith($dir + '\', [StringComparison]::OrdinalIgnoreCase)) {
                throw "Package outside module directory for $path"
            }
            while ($folders.Add($folder) -and $folder -ne $dir) {
                $folder = [IO.Path]::GetDirectoryName($folder)
            }
        }
        $notices = @(Get-ChildItem -LiteralPath @($folders) -File |
            Where-Object { $_.Name -match '^(LICENSE|LICENCE|COPYING|NOTICE|PATENTS)(?:[._-].*)?$' } | Sort-Object FullName)
        if ($path -eq 'github.com/amnezia-vpn/amneziawg-windows/v3') {
            $notices += Get-Item -LiteralPath (Join-Path $dir 'README.md')
        }
        if ($notices.Count -eq 0) { throw "No license found for $path" }
        $list.Add("$safe  $path  $version")
        if ($path -in 'github.com/xtls/xray-core','github.com/xtls/reality','layeh.com/gopher-luar') {
            $list.Add("  MPL-2.0 source: https://proxy.golang.org/$path/@v/$version.zip")
        }
        foreach ($file in $notices) {
            $relative = [IO.Path]::GetRelativePath($dir, $file.FullName)
            $target = $safe + '-' + ($relative -replace '[^a-zA-Z0-9._-]', '_') + '.txt'
            if (Test-Path -LiteralPath (Join-Path $licenses $target)) { throw "Duplicate notice name: $target" }
            Copy-Item -LiteralPath $file.FullName -Destination (Join-Path $licenses $target)
        }
    }
    $list.Add('')
    $list.AddRange([IO.File]::ReadAllLines((Join-Path $PSScriptRoot 'package/NOTICE.txt')))
    [IO.File]::WriteAllLines((Join-Path $licenses 'THIRD-PARTY.txt'),$list)
    # Copy-Item preserves the read-only attribute of files in GOMODCACHE.
    # Only normalize our copies in the staging directory.
    foreach ($file in Get-ChildItem -LiteralPath $licenses -File) {
        if ($file.IsReadOnly) { $file.IsReadOnly = $false }
    }
}
function New-BundleZip([string] $Directory,[string] $OutputFile,[string[]] $Names) {
    $target = [IO.File]::Open($OutputFile,[IO.FileMode]::Create,[IO.FileAccess]::Write,[IO.FileShare]::None)
    try {
        $zip = [IO.Compression.ZipArchive]::new($target,[IO.Compression.ZipArchiveMode]::Create)
        try {
            foreach ($name in $Names) {
                $entry = $zip.CreateEntry($name, [IO.Compression.CompressionLevel]::Optimal)
                $entry.LastWriteTime = [DateTimeOffset]::new(2000,1,1,0,0,0,[TimeSpan]::Zero)
                $from = [IO.File]::OpenRead((Join-Path $Directory $name))
                try {
                    $to = $entry.Open()
                    try { $from.CopyTo($to) } finally { $to.Dispose() }
                } finally { $from.Dispose() }
            }
        } finally { $zip.Dispose() }
    } finally { $target.Dispose() }
}
$work = $observer = $null
$previousEnvironment = @{}
Push-Location $root
try {
    # Invoking this script from an existing shell must not change its Go
    # toolchain or leave test variables pointing at deleted staging files.
    foreach ($key in $buildEnvironment.Keys) {
        $previousEnvironment[$key] = [Environment]::GetEnvironmentVariable($key)
        Set-Item -LiteralPath "Env:$key" -Value $buildEnvironment[$key]
    }
    if (-not $Version) { $Version = Invoke-GoTool run -mod=readonly ./tools/release }
    $params = @('version',$Version)
    if ($Repository -or $UpdatePublicKey) {
        if (-not ($Repository -and $UpdatePublicKey)) { throw 'Specify both Repository and UpdatePublicKey.' }
        $params += @($Repository,$UpdatePublicKey)
    }
    $numeric = Invoke-GoTool run -mod=readonly ./tools/release @params
    $dest = [IO.Directory]::CreateDirectory((Join-Path $root 'dist')).FullName
    $build = [IO.Directory]::CreateDirectory((Join-Path $root 'build')).FullName
    if ([IO.File]::GetAttributes($build) -band [IO.FileAttributes]::ReparsePoint) {
        throw 'Unexpected build directory link.'
    }
    $work = Join-Path $build ('package-' + [Guid]::NewGuid().ToString('N'))
    $stage = [IO.Directory]::CreateDirectory((Join-Path $work 'portable')).FullName
    $null = [IO.Directory]::CreateDirectory((Join-Path $stage 'licenses'))
    $flags = @('-mod=readonly')
    if ($dev) { $flags += '-tags=tungstendev' }
    Invoke-GoTool list @flags -deps ./cmd/... | Out-Null
    Invoke-GoTool mod verify
    # Keep the reference icon outside the Portable manifest and ZIP.
    $setupIcon = Join-Path $work 'tungsten.ico'
    # Go links every matching .syso in a main package, regardless of build
    # tags. Keep Dev resources and main sources together outside ./cmd.
    # The leading underscore also hides the copies from concurrent ./... runs.
    $resourceRoot = if ($dev) { Join-Path $work '_dev' } else { $root }
    & (Join-Path $PSScriptRoot 'resources/build.ps1') -Version $Version -IconPath $setupIcon -TrafficCheck:$TrafficCheck -Dev:$dev -OutputRoot $resourceRoot
    $commands = './cmd'
    if ($dev) {
        $commands = './' + [IO.Path]::GetRelativePath($root, $resourceRoot).Replace('\','/') + '/cmd'
        foreach ($cmd in 'tungsten','tungsten-service','tungsten-maintenance') {
            Get-ChildItem -LiteralPath (Join-Path $root "cmd/$cmd") -File -Filter '*.go' |
                Copy-Item -Destination (Join-Path $resourceRoot "cmd/$cmd")
        }
    }
    $observer = Invoke-GoTool run -mod=readonly ./tools/observer
    $flags += "-modfile=$observer"
    Copy-DriverFiles (Get-DriverArchive) $stage
    $env:TUNGSTEN_TEST_DLL = Join-Path $stage 'WinDivert.dll'
    if ($Test) {
        Invoke-GoTool test @flags -count=1 ./...
        # The generated conn package is outside the root module's ./... pattern.
        Invoke-GoTool test @flags -count=1 -run '^TestTungstenSend' github.com/amnezia-vpn/amneziawg-go/v3/conn
        Invoke-GoTool vet @flags ./...
    } else {
        Invoke-GoTool test @flags -count=1 ./internal/locales
        Invoke-GoTool test @flags -count=1 -run '^(TestWGMeasurements|TestWGAdaptiveMTU|TestWGRelayConnection|TestPackagedFilters)$' ./internal/engine ./internal/packet
    }
    $flags += @('-trimpath','-buildvcs=false')
    $ld = "-ldflags=-s -w -H=windowsgui -buildid= -X tungsten/internal/model.Version=$Version"
    Invoke-GoTool build @flags $ld -o (Join-Path $stage 'TungstenService.exe') "$commands/tungsten-service"
    # The client already pins the helper, so the helper cannot embed the final
    # client hash. Give it a one-build public key to verify that hash instead.
    $signTool = Join-Path $work 'sign.exe'
    Invoke-GoTool build -mod=readonly -o $signTool ./tools/release
    $start = [Diagnostics.ProcessStartInfo]::new($signTool, 'client-sign')
    $start.UseShellExecute = $false
    $start.CreateNoWindow = $true
    $start.RedirectStandardInput = $true
    $start.RedirectStandardOutput = $true
    $signer = [Diagnostics.Process]::Start($start)
    try {
        $public = $signer.StandardOutput.ReadLine()
        if (!$public) { throw 'Missing client verification key.' }
        $helper = "$ld -X tungsten/internal/maintenance.ClientKey=$public"
        foreach ($entry in @{Service='TungstenService.exe';Dll='WinDivert.dll';Driver='WinDivert64.sys'}.GetEnumerator()) {
            $helper += " -X tungsten/internal/maintenance.$($entry.Key)Digest=$(Get-FileDigest (Join-Path $stage $entry.Value))"
        }
        Invoke-GoTool build @flags $helper -o (Join-Path $stage 'TungstenMaintenance.exe') "$commands/tungsten-maintenance"
        $ld += " -X tungsten/internal/maintenance.HelperDigest=$(Get-FileDigest (Join-Path $stage 'TungstenMaintenance.exe'))"
        if ($Repository) {
            $ld += " -X tungsten/internal/release.Repository=$Repository -X tungsten/internal/release.PublicKey=$UpdatePublicKey"
        }
        if ($TrafficCheck) {
            # Only the VM probe can control this test installation.
            $console = $ld.Replace(' -H=windowsgui','')
            Invoke-GoTool build @flags $console -o (Join-Path $stage 'Tungsten.exe') ./tools/traffic-check
        } else {
            Invoke-GoTool build @flags $ld -o (Join-Path $stage 'Tungsten.exe') "$commands/tungsten"
        }
        $digest = [Security.Cryptography.SHA256]::HashData([IO.File]::ReadAllBytes((Join-Path $stage 'Tungsten.exe')))
        $signer.StandardInput.BaseStream.Write($digest, 0, $digest.Length)
        $signer.StandardInput.Close()
        $signature = $signer.StandardOutput.ReadLine()
        $signer.WaitForExit()
        if ($signer.ExitCode -or !$signature) { throw 'Client signing failed.' }
    } finally {
        if (!$signer.HasExited) { $signer.Kill(); $signer.WaitForExit() }
        $signer.Dispose()
    }
    Write-Notices $stage
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'package/README.txt') -Destination $stage
    $records = @(foreach ($file in Get-ChildItem -LiteralPath $stage -Recurse -File | Sort-Object FullName) {
        $name = [IO.Path]::GetRelativePath($stage,$file.FullName).Replace('\','/')
        [ordered]@{name=$name; sha256=Get-FileDigest $file.FullName}
    })
    $manifest = [ordered]@{version=$version;clientSignature=$signature;files=$records} | ConvertTo-Json -Depth 4
    [IO.File]::WriteAllText((Join-Path $stage 'package-manifest.json'),$manifest)
    $env:TUNGSTEN_TEST_PACKAGE = $stage
    try {
        Invoke-GoTool test @flags $helper -count=1 -run '^TestPackagedClientSignature$' ./internal/maintenance
    } finally { Remove-Item Env:TUNGSTEN_TEST_PACKAGE }
    & (Join-Path $PSScriptRoot 'Test-Bundle.ps1') -Directory $stage | Out-Null
    $expectedProduct = if ($dev) { 'Tungsten Dev' } else { 'Tungsten' }
    foreach ($name in 'Tungsten.exe','TungstenService.exe','TungstenMaintenance.exe') {
        if ([Diagnostics.FileVersionInfo]::GetVersionInfo((Join-Path $stage $name)).ProductName -cne $expectedProduct) {
            throw "Unexpected product name in $name"
        }
    }
    if ($vmBuild) {
        $kind = if ($TrafficCheck) { 'probe' } else { 'client' }
        Write-Output "Isolated VM $kind package: $stage"
        $work = $null # Keep only the requested VM build, separate from Dev.
        return
    }
    # Keep one stable launch path for local tests. Only release builds need
    # versioned names and a ZIP (including the release workflow's -Setup).
    $out = Join-Path $dest 'Tungsten'
    $names = @($records | ForEach-Object { $_.name }) + @('package-manifest.json')
    $archiveName = ''
    if ($package) {
        $basename = "Tungsten-$version-windows-amd64-portable"
        $out = Join-Path $dest $basename
        $archiveName = "$basename.zip"
        $archive = Join-Path $stage $archiveName
        New-BundleZip $stage $archive $names
        $names += $archiveName
    }
    # Export only known files from this isolated staging directory.
    foreach ($p in @($dest,$out,(Join-Path $out 'licenses'))) {
        $info = [IO.Directory]::CreateDirectory($p)
        if ($info.Attributes -band [IO.FileAttributes]::ReparsePoint) { throw 'Unexpected build output link' }
    }
    Copy-StagedFiles -Stage $stage -Directory $out -Names $names -ArchiveName $archiveName
    if ($package) {
        & (Join-Path $PSScriptRoot 'Test-Bundle.ps1') -ZipPath (Join-Path $dest "$basename.zip")
        Write-Output "File: $dest\$basename.zip"
        Write-Output "SHA256: $(Get-FileDigest $archive)"
        Write-Output "Manifest SHA256: $(Get-FileDigest (Join-Path $out 'package-manifest.json'))"
    } else {
        & (Join-Path $PSScriptRoot 'Test-Bundle.ps1') -Directory $out
        Write-Output "File: $out\Tungsten.exe"
    }
    $programs = @('Tungsten.exe','TungstenService.exe','TungstenMaintenance.exe') |
        ForEach-Object { Join-Path $out $_ }
    if ($Setup) {
        & (Join-Path $PSScriptRoot 'setup/build.ps1') -WorkDir $work -Package $out -Version $Version -Numeric $numeric -Destination $dest -IconPath $setupIcon
        $installer = Join-Path $dest "Tungsten-$Version-windows-amd64-setup.exe"
        if ((Get-ProgramIconHash $installer) -cne (Get-ProgramIconHash (Join-Path $out 'Tungsten.exe'))) {
            throw 'Setup and Tungsten.exe have different associated icons.'
        }
        $programs += $installer
    }
    foreach ($size in 16,20,24,32) {
        $expected = Get-ProgramIconHash $setupIcon $size
        foreach ($program in $programs) {
            if ((Get-ProgramIconHash $program $size) -cne $expected) {
                throw "Unexpected ${size}px icon in $program"
            }
        }
    }
    Update-ProgramIcons $programs
} finally {
    Pop-Location
    foreach ($key in $previousEnvironment.Keys) {
        Set-Item -LiteralPath "Env:$key" -Value $previousEnvironment[$key]
    }
    try {
        if ($observer) { Remove-BuildScratch ([IO.Path]::GetDirectoryName($observer)) }
    } finally {
        if ($work) { Remove-BuildScratch $work }
    }
}
