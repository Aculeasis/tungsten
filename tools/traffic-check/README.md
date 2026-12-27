# Live traffic check

**Run the executable only in a disposable Windows 11 x64 VM isolated from the internet and production networks.** The probe cannot verify isolation. A capture failure can send test traffic through the guest's ordinary route.

## Build and test without interception

Run these commands from the repository root. The tests use simulated IPC and a loopback SOCKS5 server. Building the executable does not run the live probe.

```powershell
go test -mod=readonly -count=1 ./tools/traffic-check
go vet -mod=readonly ./tools/traffic-check
pwsh -NoProfile -File .\tools\build.ps1 -TrafficCheck
```

## Run inside the guest

1. Take a clean snapshot. Give the guest an isolated interface with routes to the TEST-NET ranges `192.0.2.0/24`, `198.51.100.0/24` and `203.0.113.0/24`. The probe leaves routes unchanged.
2. [Install the regular Portable package](../../docs/development.md#manual-installation). Keep the profile list empty. In Preferences enable **General → Allow multiple connections** and **Advanced → Hide external IP and location**. Leave all other settings at their defaults. Close the UI.
3. Copy the complete VM package printed by `-TrafficCheck` into a separate directory in the guest. Its only authorized client is the console probe. Use the same version as the regular Portable package in step 2. In an **elevated** PowerShell window under the installation owner's account, run the following from the VM package directory.

```powershell
$sid = [Security.Principal.WindowsIdentity]::GetCurrent().User.Value
$helper = Start-Process -FilePath .\TungstenMaintenance.exe -ArgumentList 'upgrade',$sid -Wait -PassThru -WindowStyle Hidden
if ($helper.ExitCode) { throw 'VM package upgrade failed.' }
```

4. From that directory, run the command below in an **unelevated** PowerShell window as the installation owner. Leave profiles and settings alone until it finishes.

```powershell
.\Tungsten.exe -confirm-isolated-disposable-vm
```

The [probe](workflow_windows.go) creates five temporary profiles restricted to its own executable and different TEST-NET destinations. A loopback SOCKS5 server echoes the data locally. The probe checks TCP and UDP delivery, separate counters and whether one session survives another's disconnection.

Cleanup removes only profiles whose identity and contents the probe can confirm. If the service is unreachable or a profile changed, an entry may remain. After an interruption, check for `traffic-check-` entries from this run. Restore the VM snapshot when finished.
