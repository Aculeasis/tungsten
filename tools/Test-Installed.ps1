#requires -Version 5.1
[CmdletBinding()]
param(
    [switch] $ConfirmIsolatedVM,
    [string] $PackageDir = '',
    [string] $ExpectedManifestSha256 = '',
    [switch] $UserProbe,
    [string] $OwnerSid = '',
    [string] $ProbePipe = ''
)

Set-StrictMode -Version Latest
$ErrorActionPreference = 'Stop'
if (-not $ConfirmIsolatedVM) {
    throw 'This test installs a service and driver components. Explicitly confirm an isolated disposable VM.'
}
if (-not [Environment]::Is64BitOperatingSystem -or -not [Environment]::Is64BitProcess) {
    throw 'Use 64-bit PowerShell on Windows 11 x64.'
}
$identity = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = [Security.Principal.WindowsPrincipal]::new($identity)
$isAdmin = $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)

# Only the explicitly selected probe sends a read-only state request. It checks
# the SCM PID against the named-pipe server before sending any request.
Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;
using System.IO.Pipes;
public static class TungstenAcceptanceNative {
    [StructLayout(LayoutKind.Sequential)] struct SA {
        public int Length; public IntPtr Descriptor; public int Inherit;
    }
    [StructLayout(LayoutKind.Sequential)] struct Status {
        public uint Type, State, Controls, Win32Exit, ServiceExit, Checkpoint, WaitHint, Pid, Flags;
    }
    [DllImport("advapi32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern IntPtr OpenSCManagerW(string machine, string database, uint access);
    [DllImport("advapi32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern IntPtr OpenServiceW(IntPtr scm, string name, uint access);
    [DllImport("advapi32.dll", SetLastError=true)]
    static extern bool QueryServiceStatusEx(IntPtr service, int level, out Status status, uint size, out uint needed);
    [DllImport("advapi32.dll")] static extern bool CloseServiceHandle(IntPtr handle);
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern SafeFileHandle CreateFileW(string path, uint access, uint share, IntPtr security,
        uint disposition, uint flags, IntPtr template);
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern bool GetNamedPipeServerProcessId(SafeFileHandle pipe, out uint pid);
    [DllImport("advapi32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern bool ConvertStringSecurityDescriptorToSecurityDescriptorW(string s, uint rev, out IntPtr sd, out uint size);
    [DllImport("kernel32.dll", CharSet=CharSet.Unicode, SetLastError=true)]
    static extern SafePipeHandle CreateNamedPipeW(string name, uint openMode, uint mode, uint instances,
        uint outSize, uint inSize, uint timeout, ref SA sa);
    [DllImport("kernel32.dll")] static extern IntPtr LocalFree(IntPtr p);
    public static uint ServicePid() {
        IntPtr scm=OpenSCManagerW(null,null,1);
        if (scm==IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
        try {
            IntPtr svc=OpenServiceW(scm,"TungstenService",4);
            if (svc==IntPtr.Zero) throw new Win32Exception(Marshal.GetLastWin32Error());
            try {
                Status s; uint n;
                if (!QueryServiceStatusEx(svc,0,out s,(uint)Marshal.SizeOf(typeof(Status)),out n))
                    throw new Win32Exception(Marshal.GetLastWin32Error());
                if (s.State!=4 || s.Pid==0) throw new InvalidOperationException("Service is not running.");
                return s.Pid;
            } finally { CloseServiceHandle(svc); }
        } finally { CloseServiceHandle(scm); }
    }
    public static SafeFileHandle OpenVerifiedPipe() {
        uint expected=ServicePid();
        SafeFileHandle h=CreateFileW(@"\\.\pipe\Tungsten.v2",0x12019b,0,IntPtr.Zero,3,0x40110000,IntPtr.Zero);
        if (h.IsInvalid) { h.Dispose(); throw new Win32Exception(Marshal.GetLastWin32Error()); }
        uint pid;
        if (!GetNamedPipeServerProcessId(h,out pid) || pid!=expected || ServicePid()!=expected) {
            h.Dispose(); throw new InvalidOperationException("Unexpected IPC server.");
        }
        return h;
    }
    public static NamedPipeServerStream ReportPipe(string name, string owner) {
        IntPtr sd; uint size;
        string s="D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x12019f;;;"+owner+")";
        if (!ConvertStringSecurityDescriptorToSecurityDescriptorW(s,1,out sd,out size))
            throw new Win32Exception(Marshal.GetLastWin32Error());
        try {
            SA sa=new SA {Length=Marshal.SizeOf(typeof(SA)),Descriptor=sd,Inherit=0};
            SafePipeHandle h=CreateNamedPipeW(@"\\.\pipe\"+name,0x40080003,8,1,4096,4096,0,ref sa);
            if (h.IsInvalid) { h.Dispose(); throw new Win32Exception(Marshal.GetLastWin32Error()); }
            return new NamedPipeServerStream(PipeDirection.InOut,true,false,h);
        } finally { LocalFree(sd); }
    }
}
'@

function Read-Exactly([IO.Stream] $Stream, [int] $Count) {
    $buffer = [byte[]]::new($Count)
    $offset = 0
    while ($offset -lt $Count) {
        $task = $Stream.ReadAsync($buffer, $offset, $Count - $offset)
        if (-not $task.Wait(10000)) { throw 'IPC read timed out.' }
        $n = $task.Result
        if ($n -le 0) { throw 'Unexpected end of IPC frame.' }
        $offset += $n
    }
    return ,$buffer
}
function Write-Bounded([IO.Stream] $Stream, [byte[]] $Bytes) {
    $task = $Stream.WriteAsync($Bytes, 0, $Bytes.Length)
    if (-not $task.Wait(10000)) { throw 'IPC write timed out.' }
}

if ($UserProbe) {
    if ($isAdmin -or $OwnerSid -ne $identity.User.Value -or
        $ProbePipe -notmatch '^Tungsten\.Acceptance\.[0-9a-f]{32}$') {
        throw 'Run the probe unelevated as the installation owner with the supplied pipe name.'
    }
    $handle = [TungstenAcceptanceNative]::OpenVerifiedPipe()
    $stream = [IO.FileStream]::new($handle, [IO.FileAccess]::ReadWrite, 1, $true)
    try {
        $request = [Text.Encoding]::UTF8.GetBytes('{"method":"state"}')
        $length = [BitConverter]::GetBytes([uint32]$request.Length)
        try {
            Write-Bounded $stream ($length + $request)
            $stream.Flush()
            $read = $stream.ReadAsync([byte[]]::new(1), 0, 1)
            if (-not $read.Wait(10000)) { throw 'IPC rejection timed out.' }
            if ($read.Result -ne 0) { throw 'Unapproved client received a reply.' }
        } catch {
            $cause = $_.Exception.GetBaseException()
            if ($cause -isnot [IO.IOException] -or ($cause.HResult -band 0xffff) -notin 109,232,233) { throw }
        }
        $report = @{denied=$true; owner=$identity.User.Value}
    } finally { $stream.Dispose(); $handle.Dispose() }
    $client = [IO.Pipes.NamedPipeClientStream]::new('.', $ProbePipe, [IO.Pipes.PipeDirection]::InOut,
        [IO.Pipes.PipeOptions]::Asynchronous, [Security.Principal.TokenImpersonationLevel]::Impersonation)
    try {
        $client.Connect(10000)
        $bytes = [Text.Encoding]::UTF8.GetBytes(($report | ConvertTo-Json -Compress))
        $length = [BitConverter]::GetBytes([uint32]$bytes.Length)
        Write-Bounded $client $length
        Write-Bounded $client $bytes
        if ((Read-Exactly $client 1)[0] -ne 1) { throw 'Probe was rejected.' }
    } finally { $client.Dispose() }
    Write-Output 'Service rejected the unapproved IPC client.'
    return
}

if (-not $isAdmin) { throw 'Run the main test from an elevated PowerShell.' }
if (-not $PackageDir) { throw 'Supply the unpacked package directory.' }
if ($OwnerSid -and $OwnerSid -ne $identity.User.Value) { throw 'The main test must run as the owner account.' }
$OwnerSid = $identity.User.Value
$PackageDir = [IO.Path]::GetFullPath($PackageDir)
$appParent = [Environment]::GetFolderPath([Environment+SpecialFolder]::ProgramFiles)
$dataParent = [Environment]::GetFolderPath([Environment+SpecialFolder]::CommonApplicationData)
$programs = [Environment]::GetFolderPath([Environment+SpecialFolder]::CommonPrograms)
$app = [IO.Path]::Combine($appParent, 'Tungsten Service')
$data = [IO.Path]::Combine($dataParent, 'Tungsten')
$shortcut = [IO.Path]::Combine($programs, 'Tungsten.lnk')
$local = [IO.Path]::Combine([Environment]::GetFolderPath([Environment+SpecialFolder]::LocalApplicationData), 'Tungsten')


function Get-AttributesOrNull([string] $Path) {
    try { return [IO.File]::GetAttributes($Path) }
    catch {
        $e = $_.Exception.GetBaseException()
        if ($e -is [IO.FileNotFoundException] -or $e -is [IO.DirectoryNotFoundException]) { return $null }
        throw
    }
}
function Assert-NoReparse([string] $Path) {
    $p = [IO.Path]::GetFullPath($Path)
    if ($p.StartsWith('\\')) { throw 'Use a local path.' }
    while ($p) {
        $a = Get-AttributesOrNull $p
        if ($null -ne $a -and ($a -band [IO.FileAttributes]::ReparsePoint) -ne 0) {
            throw 'A path contains a reparse point.'
        }
        $parent = [IO.Directory]::GetParent($p)
        if ($null -eq $parent) { break }
        $p = $parent.FullName
    }
}
function Assert-NoService {
    if ($null -ne (Get-CimInstance Win32_Service -Filter "Name='TungstenService'")) {
        throw 'A Tungsten service already exists or remains registered.'
    }
}
function Assert-PrivateAcl([string] $Path, [switch] $DataOnly, [switch] $Offline) {
    Assert-NoReparse $Path
    $acl = Get-Acl -LiteralPath $Path
    $type = [Security.Principal.SecurityIdentifier]
    $trusted = @('S-1-5-18','S-1-5-32-544')
    if ($Offline) { $trusted += $OwnerSid }
    if ($acl.GetOwner($type).Value -notin $trusted) { throw 'Unexpected file owner.' }
    foreach ($ace in $acl.GetAccessRules($true, $true, $type)) {
        if ($ace.AccessControlType -ne [Security.AccessControl.AccessControlType]::Allow) { continue }
        if ($ace.IdentityReference.Value -in $trusted) { continue }
        if ($DataOnly -or (([int]$ace.FileSystemRights -band 0xD0156) -ne 0)) {
            throw 'Unexpected ACL access.'
        }
    }
}
function Get-PackageProductName([string] $Path) {
    return [Diagnostics.FileVersionInfo]::GetVersionInfo($Path).ProductName
}
function Assert-Package([string] $Root) {
    $manifestPath = [IO.Path]::Combine($Root, 'package-manifest.json')
    Assert-NoReparse $manifestPath
    if ([IO.FileInfo]::new($manifestPath).Length -gt 4MB) { throw 'Package manifest exceeds size limit.' }
    $manifest = [IO.File]::ReadAllText($manifestPath) | ConvertFrom-Json
    if ($manifest.version -notmatch '^\d+\.\d+\.\d+(?:-[A-Za-z0-9.-]+)?$' -or
        $manifest.files.Count -lt 7 -or $manifest.files.Count -gt 4096) { throw 'Invalid package manifest.' }
    $hashes = [Collections.Generic.Dictionary[string,string]]::new([StringComparer]::OrdinalIgnoreCase)
    $total = 0L
    foreach ($entry in $manifest.files) {
        $name = [string]$entry.name
        if ($name -notin @('Tungsten.exe','TungstenService.exe','WinDivert.dll','WinDivert64.sys','TungstenMaintenance.exe','README.txt')) {
            if ($name -notmatch '^licenses/[A-Za-z0-9_. -]+(?:/[A-Za-z0-9_. -]+)*$') { throw 'Invalid package path.' }
            foreach ($part in $name.Split('/')) {
                if ($part -in @('.','..') -or $part.EndsWith('.') -or $part.EndsWith(' ') -or
                    $part -match '^(?i:CON|PRN|AUX|NUL|COM[1-9]|LPT[1-9])(?:\.|$)') { throw 'Invalid package path.' }
            }
        }
        if ($entry.sha256 -cnotmatch '^[0-9a-f]{64}$' -or $hashes.ContainsKey($name)) { throw 'Invalid package entry.' }
        $path = [IO.Path]::Combine($Root, $name.Replace('/', '\'))
        Assert-NoReparse $path
        $info = [IO.FileInfo]::new($path)
        if (-not $info.Exists -or $info.Length -gt 512MB) { throw 'Invalid package file.' }
        $total += $info.Length
        if ($total -gt 2GB -or (Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ine $entry.sha256) {
            throw 'Package hash or size mismatch.'
        }
        $hashes.Add($name, [string]$entry.sha256)
    }
    foreach ($required in @('Tungsten.exe','TungstenService.exe','WinDivert.dll','WinDivert64.sys','TungstenMaintenance.exe','README.txt')) {
        if (-not $hashes.ContainsKey($required)) { throw 'Package is incomplete.' }
    }
    # This lifecycle test only inspects the release service. Reject a Dev
    # or mixed bundle before its helper can install a different service.
    foreach ($name in 'Tungsten.exe','TungstenService.exe','TungstenMaintenance.exe') {
        if ((Get-PackageProductName ([IO.Path]::Combine($Root, $name))) -cne 'Tungsten') {
            throw "Expected the release Portable package. Unexpected product in $name."
        }
    }
    return $hashes
}
function Invoke-Maintenance([string] $Action) {
    $path = [IO.Path]::Combine($PackageDir,'TungstenMaintenance.exe')
    Assert-NoReparse $path
    $lock = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::Read, [IO.FileShare]::Read)
    try {
        if ((Get-FileHash -InputStream $lock -Algorithm SHA256).Hash -ine $packageHashes['TungstenMaintenance.exe']) {
            throw 'Helper changed after package validation.'
        }
        $process = Start-Process -FilePath $path -ArgumentList @($Action,$OwnerSid) -Wait -PassThru -WindowStyle Hidden
        if ($process.ExitCode) { throw "Maintenance failed with code $($process.ExitCode)." }
    } finally { $lock.Dispose() }
}
function Assert-Installed {
    $svc = Get-CimInstance Win32_Service -Filter "Name='TungstenService'"
    $expected = '"{0}" --owner {1} --data {2}' -f ([IO.Path]::Combine($app, 'TungstenService.exe')), $OwnerSid, $data
    if ($null -eq $svc -or $svc.State -ne 'Running' -or $svc.StartMode -ne 'Auto' -or
        $svc.StartName -ne 'LocalSystem' -or $svc.ServiceType -ne 'Own Process' -or
        $svc.PathName -ine $expected) { throw 'Unexpected service configuration.' }
    $sc = [IO.Path]::Combine([Environment]::SystemDirectory, 'sc.exe')
    $output = & $sc sdshow TungstenService 2>&1
    if ($LASTEXITCODE -ne 0) { throw 'Cannot inspect service permissions.' }
    $descriptors = @($output | ForEach-Object { ([string]$_).Trim() } | Where-Object { $_ -match '^D:' })
    if ($descriptors.Count -ne 1) { throw 'Invalid service security descriptor.' }
    $descriptor = [Security.AccessControl.RawSecurityDescriptor]::new($descriptors[0])
    $expectedAccess = @{
        'S-1-5-18' = 0xF01FF
        'S-1-5-32-544' = 0xF01FF
    }
    $expectedAccess[$OwnerSid] = 4
    if ($null -eq $descriptor.DiscretionaryAcl -or $descriptor.DiscretionaryAcl.Count -ne 3) {
        throw 'Unexpected service permissions.'
    }
    foreach ($ace in $descriptor.DiscretionaryAcl) {
        if ($ace -isnot [Security.AccessControl.CommonAce] -or
            $ace.AceQualifier -ne [Security.AccessControl.AceQualifier]::AccessAllowed -or
            -not $expectedAccess.ContainsKey($ace.SecurityIdentifier.Value) -or
            $expectedAccess[$ace.SecurityIdentifier.Value] -ne $ace.AccessMask) {
            throw 'Unexpected service access rule.'
        }
        $expectedAccess.Remove($ace.SecurityIdentifier.Value)
    }
    Assert-PrivateAcl $app
    Assert-PrivateAcl $data -DataOnly
    Assert-PrivateAcl ([IO.Path]::Combine($app, 'install-state.json'))
    $state = [IO.File]::ReadAllText([IO.Path]::Combine($app, 'install-state.json')) | ConvertFrom-Json
    if ($state.mode -cne 'portable' -or $state.ownerSid -ne $OwnerSid) { throw 'Unexpected installation owner.' }
    if ($state.clientSHA256 -ine $packageHashes['Tungsten.exe']) { throw 'Unexpected client digest.' }
    $marker = [IO.Path]::Combine($data, 'install-owner.json')
    Assert-PrivateAcl $marker -DataOnly
    $owner = [IO.File]::ReadAllText($marker) | ConvertFrom-Json
    if ($owner.schema -ne 1 -or $owner.owner -ne $OwnerSid) { throw 'Unexpected ownership marker.' }
    foreach ($name in 'TungstenService.exe','WinDivert.dll','WinDivert64.sys') {
        $path = [IO.Path]::Combine($app, $name)
        Assert-PrivateAcl $path
        if ((Get-FileHash -LiteralPath $path -Algorithm SHA256).Hash -ine $packageHashes[$name]) { throw 'Installed file hash mismatch.' }
    }
}

Assert-NoReparse $PackageDir
foreach ($p in @($app, $data, $shortcut, $local)) {
    Assert-NoReparse $p
    if ($null -ne (Get-AttributesOrNull $p)) { throw 'Existing Tungsten files or data found. Use a clean VM snapshot.' }
}
if (@([IO.Directory]::EnumerateFileSystemEntries($appParent, 'Tungsten.*')).Count -ne 0) {
    throw 'Existing Tungsten installation remnants found.'
}
Assert-NoService
$manifestPath = [IO.Path]::Combine($PackageDir, 'package-manifest.json')
Assert-NoReparse $manifestPath
$hash = (Get-FileHash -LiteralPath $manifestPath -Algorithm SHA256).Hash.ToLowerInvariant()
if ($ExpectedManifestSha256 -and ($ExpectedManifestSha256 -notmatch '^[0-9a-fA-F]{64}$' -or $hash -ine $ExpectedManifestSha256)) {
    throw 'Package manifest hash mismatch.'
}
$packageHashes = Assert-Package $PackageDir
Invoke-Maintenance 'install'
Assert-Installed
Invoke-Maintenance 'upgrade'
Assert-Installed
Invoke-Maintenance 'restart'
Assert-Installed
$markerPath = [IO.Path]::Combine($data, 'install-owner.json')
$markerHash = (Get-FileHash -LiteralPath $markerPath -Algorithm SHA256).Hash

$pipeName = 'Tungsten.Acceptance.' + [Guid]::NewGuid().ToString('N')
$server = [TungstenAcceptanceNative]::ReportPipe($pipeName, $OwnerSid)
try {
    $wait = $server.WaitForConnectionAsync()
    $scriptPath = $PSCommandPath.Replace("'", "''")
    Write-Output 'In an UNELEVATED PowerShell under the same account, run this command within 180 seconds'
    Write-Output "& '$scriptPath' -ConfirmIsolatedVM -UserProbe -OwnerSid '$OwnerSid' -ProbePipe '$pipeName'"
    if (-not $wait.Wait(180000)) { throw 'Timed out waiting for the user probe. Review the VM.' }
    $size = [BitConverter]::ToUInt32((Read-Exactly $server 4), 0)
    if ($size -eq 0 -or $size -gt 1024) { throw 'Invalid probe report size.' }
    $report = [Text.Encoding]::UTF8.GetString((Read-Exactly $server ([int]$size))) | ConvertFrom-Json
    # Windows impersonates the client responsible for the last message read.
    $script:probeIdentity = ''
    $script:probeAdmin = $true
    $server.RunAsClient([IO.Pipes.PipeStreamImpersonationWorker]{
        $clientIdentity = [Security.Principal.WindowsIdentity]::GetCurrent($true)
        try {
            $script:probeIdentity = $clientIdentity.User.Value
            $script:probeAdmin = [Security.Principal.WindowsPrincipal]::new($clientIdentity).IsInRole(
                [Security.Principal.WindowsBuiltInRole]::Administrator)
        } finally { $clientIdentity.Dispose() }
    })
    if ($probeIdentity -ne $OwnerSid -or $probeAdmin) { throw 'The probe did not use the unelevated owner token.' }
    if (-not $report.denied -or $report.owner -ne $OwnerSid) { throw 'User probe failed.' }
    Write-Bounded $server ([byte[]]@(1))
} finally { $server.Dispose() }

# The uninstaller must preserve the data. Never delete the data directory here.
Invoke-Maintenance 'remove'
$deadline = [DateTime]::UtcNow.AddSeconds(15)
do {
    $remaining = Get-CimInstance Win32_Service -Filter "Name='TungstenService'"
    if ($null -eq $remaining) { break }
    Start-Sleep -Milliseconds 500
} while ([DateTime]::UtcNow -lt $deadline)
if ($null -ne $remaining) { throw 'Service deletion is still pending. Review the VM.' }
foreach ($p in @($app, $shortcut)) {
    if ($null -ne (Get-AttributesOrNull $p)) { throw 'Uninstall left application files or shortcut.' }
}
Assert-PrivateAcl $markerPath -DataOnly -Offline
if ((Get-FileHash -LiteralPath $markerPath -Algorithm SHA256).Hash -ne $markerHash) {
    throw 'The preserved data marker changed.'
}
Write-Output 'Acceptance passed. The protected data directory remains for VM inspection.'
