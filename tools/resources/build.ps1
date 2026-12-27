#requires -Version 7.0
param(
    # Dev resources require a fresh output directory outside the main packages.
    [string] $OutputRoot,
    [string] $Version,
    [string] $IconPath,
    [switch] $TrafficCheck,
    [switch] $Dev
)

$ErrorActionPreference = 'Stop'
$root = [System.IO.Path]::GetFullPath((Join-Path $PSScriptRoot '../..'))
if (-not $OutputRoot) { $OutputRoot = $root }
$OutputRoot = [System.IO.Path]::GetFullPath($OutputRoot)
if ($Dev -and ($TrafficCheck -or (Test-Path -LiteralPath $OutputRoot))) {
    throw 'Dev resources require a new, separate -OutputRoot and cannot be used with -TrafficCheck.'
}

function Find-ResourceTool([string] $Name, [string[]] $Patterns) {
    $command = Get-Command $Name -CommandType Application -ErrorAction SilentlyContinue |
        Select-Object -First 1
    if ($command) { return $command.Source }
    $candidates = foreach ($pattern in $Patterns) {
        Get-ChildItem -Path $pattern -File -ErrorAction SilentlyContinue
    }
    $tool = $candidates | Sort-Object LastWriteTimeUtc -Descending | Select-Object -First 1
    if (-not $tool) { throw "Не найден $Name. Установите Windows SDK и Visual C++ Build Tools для x64." }
    return $tool.FullName
}

$rc = Find-ResourceTool 'rc.exe' @(
    "${env:ProgramFiles(x86)}\Windows Kits\10\bin\*\x64\rc.exe"
)
$cvtres = Find-ResourceTool 'cvtres.exe' @(
    "$env:ProgramFiles\Microsoft Visual Studio\*\*\VC\Tools\MSVC\*\bin\Hostx64\x64\cvtres.exe",
    "${env:ProgramFiles(x86)}\Microsoft Visual Studio\*\*\VC\Tools\MSVC\*\bin\Hostx64\x64\cvtres.exe"
)
$go = (Get-Command go.exe -CommandType Application -ErrorAction Stop | Select-Object -First 1).Source
$tempRoot = [System.IO.Path]::GetFullPath([System.IO.Path]::GetTempPath()).TrimEnd('\', '/')
$temp = [System.IO.Path]::GetFullPath((Join-Path $tempRoot ("tungsten-resources-" + [Guid]::NewGuid().ToString('N'))))
if ([System.IO.Path]::GetDirectoryName($temp) -ne $tempRoot) { throw 'Недопустимый временный путь.' }
[System.IO.Directory]::CreateDirectory($temp) | Out-Null

try {
    Push-Location $root
    try {
        # A standalone invocation must also ignore any Dev tag in GOFLAGS.
        $options = @('-tags=')
        if ($Dev) { $options[0] = '-tags=tungstendev' }
        if ($Version) { $options += "-ldflags=-X tungsten/internal/model.Version=$Version" }
        & $go run @options ./tools/resources -out $temp -manifest (Join-Path $PSScriptRoot 'app.manifest')
        if ($LASTEXITCODE -ne 0) { throw 'Генератор ресурсов завершился с ошибкой.' }
    } finally { Pop-Location }
    if ($IconPath) {
        Copy-Item -LiteralPath (Join-Path $temp 'tungsten.ico') -Destination $IconPath
    }
    Copy-Item -LiteralPath (Join-Path $PSScriptRoot 'resources.rc') -Destination (Join-Path $temp 'resources.rc')
    Push-Location $temp
    try {
        foreach ($target in @('client', 'service', 'maintenance')) {
            $defines = @()
            if ($target -eq 'maintenance') { $defines += '/dTUNGSTEN_MAINTENANCE' }
            if ($target -eq 'service') { $defines += '/dTUNGSTEN_SERVICE' }
            & $rc /nologo /fo "$target.res" @defines resources.rc
            if ($LASTEXITCODE -ne 0) { throw "rc.exe: ошибка сборки $target." }
            & $cvtres /NOLOGO /MACHINE:X64 "/OUT:$target.obj" "$target.res"
            if ($LASTEXITCODE -ne 0) { throw "cvtres.exe: ошибка сборки $target." }
            # COFF timestamps otherwise depend on the build time.
            $bytes = [System.IO.File]::ReadAllBytes((Join-Path $temp "$target.obj"))
            if ($bytes.Length -lt 20 -or $bytes[0] -ne 0x64 -or $bytes[1] -ne 0x86) {
                throw 'cvtres.exe вернул объект не для AMD64.'
            }
            [Array]::Clear($bytes, 4, 4)
            # CVTRES writes build paths and a random identifier into the
            # discardable debug section. It is unused by Go's PE linker.
            $sectionCount = [BitConverter]::ToUInt16($bytes, 2)
            $sectionOffset = 20 + [BitConverter]::ToUInt16($bytes, 16)
            if ($sectionOffset + 40 * $sectionCount -gt $bytes.Length) {
                throw 'Некорректная таблица секций COFF.'
            }
            for ($i = 0; $i -lt $sectionCount; $i++) {
                $section = $sectionOffset + 40 * $i
                $name = [Text.Encoding]::ASCII.GetString($bytes, $section, 8).TrimEnd([char]0)
                if ($name -eq '.debug$S') {
                    $length = [BitConverter]::ToUInt32($bytes, $section + 16)
                    $start = [BitConverter]::ToUInt32($bytes, $section + 20)
                    if ([uint64]$start + $length -gt $bytes.Length) { throw 'Некорректная debug-секция COFF.' }
                    if ($length -lt 4) { throw 'Empty CodeView header.' }
                    # Preserve the CodeView signature as an empty section.
                    # External linkers used by go test -race also read it.
                    [Array]::Clear($bytes, [int]$start + 4, [int]$length - 4)
                    [BitConverter]::GetBytes([uint32]4).CopyTo($bytes, $section + 16)
                }
            }
            # cvtres emits an absolute @comp.id metadata symbol. Go's internal
            # PE linker rejects it, so mark this unreferenced symbol as debug.
            $symbolOffset = [BitConverter]::ToUInt32($bytes, 8)
            $symbolCount = [BitConverter]::ToUInt32($bytes, 12)
            if ([uint64]$symbolOffset + 18 * [uint64]$symbolCount -gt $bytes.Length) {
                throw 'Некорректная таблица символов COFF.'
            }
            for ($i = 0; $i -lt $symbolCount;) {
                $offset = [int]($symbolOffset + 18 * $i)
                $symbol = [Text.Encoding]::ASCII.GetString($bytes, $offset, 8)
                if ($symbol -eq '@comp.id') {
                    $bytes[$offset + 12] = 0xfe
                    $bytes[$offset + 13] = 0xff
                }
                $i += 1 + $bytes[$offset + 17]
            }
            [System.IO.File]::WriteAllBytes((Join-Path $temp "$target.syso"), $bytes)
        }
    } finally { Pop-Location }

    foreach ($target in @('client', 'service', 'maintenance')) {
        $directory = if ($target -ne 'client') { "cmd/tungsten-$target" }
                     elseif ($TrafficCheck) { 'tools/traffic-check' }
                     else { 'cmd/tungsten' }
        $destination = Join-Path $OutputRoot $directory
        [System.IO.Directory]::CreateDirectory($destination) | Out-Null
        Copy-Item -LiteralPath (Join-Path $temp "$target.syso") -Destination (Join-Path $destination 'resources_windows_amd64.syso') -Force
    }
} finally {
    # Delete only the unique directory created immediately under the system temp root.
    if ([System.IO.Path]::GetDirectoryName($temp) -eq $tempRoot -and
        [System.IO.Path]::GetFileName($temp).StartsWith('tungsten-resources-')) {
        [System.IO.Directory]::Delete($temp, $true)
    }
}
