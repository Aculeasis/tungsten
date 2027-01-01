# Development

[Overview](../README.md) · [Architecture](architecture.md) · [Design decisions](decisions.md)

Use Windows 11 x64 and PowerShell 7. Run commands from the repository root unless a step names another directory. Use synthetic profiles and keep real credentials, addresses, dumps and personal paths out of fixtures and reports.

| What changed | Start here | What the check covers |
| --- | --- | --- |
| Go code, routing, profiles or storage | [Standalone tests](#standalone-tests) | Behavior with temporary stores, local peers and simulated capture |
| Desktop or editor | [Window checks](#window-checks) | UI state, native bridge, layout and keyboard access |
| Protocol dependency | [Engine checks](../tools/engine-check/README.md) | Compatibility with the Windows wrapper and upstream parsers |
| Resources, observer or package | [Package build](#package-build) | The actual binaries, DLL helpers and ZIP contents |
| Service installation or live capture | [Disposable VM](#installed-client-in-a-vm) | Service permissions and traffic interception |

## Standalone tests

Use the Go version in [go.mod](../go.mod). Format the Go files you touched with `gofmt -w`. These checks run without installing Tungsten.

```powershell
go test -mod=readonly -count=1 ./...
go vet -mod=readonly ./...
pwsh -NoProfile -File .\tools\Test-InstallerFiles.ps1
```

The tests use loopback sockets, local named pipes and machine-scoped DPAPI on synthetic profiles. The installer check parses PowerShell and runs package validation against temporary files. Go tests cover the installation policy, directory rollback, offline permissions, signed downloads and cancellation. The root Go command skips the separate module under `tools/engine-check`.

For changes to concurrent code, also run `go test -race -mod=readonly -count=1 ./...` with cgo enabled and a compatible Windows C compiler. Run this separately from the package build, which disables cgo.

For a routing change, start with `internal/routing`, then test the service decision and packet handling together. For a profile change, follow a document from import through a form edit, save, reopen and export. Verify that unrelated fields, comments and disabled options survive. Never run commands from imported profiles.

```powershell
go test -mod=readonly -count=1 ./internal/routing ./internal/service ./internal/packet
go test -mod=readonly -count=1 ./internal/profile ./internal/storage
```

To compare relay latency, run `go test -mod=readonly ./internal/packet -run '^$' -bench '^BenchmarkPathLatency$' -benchtime=3000x -count=3`. This measures a loopback baseline and an in-memory path through gVisor and SOCKS5. Live driver latency requires a VM.

To measure UDP owner lookup and classification, run `go test -mod=readonly ./internal/packet -run '^$' -bench '^BenchmarkUDPBatchOwner$' -count=3`. Compare `ns/datagram` across batches of 1, 4, 8 and 32. The benchmark queries Windows for its own loopback socket and sends no packets. Other processes also require an image lookup.

## Window checks

Edit both [locale catalogs](../internal/locales/) together. Use the same key with `locales.Text` in Go and `t` in WebView2. Field descriptions use `help.` keys. For a service error or profile warning, pass the code without `error.` to `model.Problem` and provide plain string arguments for the translation's `%s` placeholders. Never include secrets in those arguments. Run `go test -mod=readonly ./internal/locales` to check key parity, duplicate keys and placeholder order. Package builds run this check automatically.

The JavaScript tests use Node.js and its built-in test runner. The native check needs the WebView2 Runtime and an interactive desktop.

```powershell
node --test ./internal/desktop/webtest/ui.test.cjs
go run -tags uitest ./tools/ui-check
```

The [native harness](../internal/desktop/check_windows.go) opens two hidden windows with synthetic state, exercises the Go bridge and writes captures to `.research/ui-native`. Check the compact panel, profile card and five AmneziaWG editor tabs. For headless layout checks, install Edge and make `playwright` available to Node, then run `node ./internal/desktop/webtest/browser-check.cjs`.

Check both languages at 100%, 125% and 150%. Verify keyboard focus and that the action buttons stay visible. In the [local editor](#package-build), import both YAML profiles from [the service test data](../internal/service/testdata/). Toggle **Applications** and **Networks** with Enter and Space and compare both columns with the YAML rules. Test tray actions and system dialogs separately.

## Package build

Install Go 1.27.5, the Windows SDK with `rc.exe` and Visual C++ Build Tools with `cvtres.exe`. The first build fetches missing Go dependencies and the pinned WinDivert archive. Pass `-WinDivertArchive` with a local ZIP path to use an existing copy.

```powershell
pwsh -NoProfile -File .\tools\build.ps1 -Test
```

Local builds update **Tungsten Dev** in `dist\Tungsten\` in place. Run `dist\Tungsten\Tungsten.exe` directly. Close only the Dev client before rebuilding. Keep the current project version for local tests.

The script selects the `tungstendev` build tag for the local client, helper and service. They use separate windows, IPC, a sign-in entry and data under `%ProgramData%\Tungsten Dev` and `%LocalAppData%\Tungsten Dev`. The Dev client starts with an empty store and automatic update checks disabled. Its portable service, `TungstenDevService`, runs from `%ProgramFiles%\Tungsten Dev Service`. Installation starts it immediately. After a reboot, use **Preferences → Service → Start**. The `-Zip`, `-Setup`, `-VMClient` and `-TrafficCheck` builds keep the release identity.

The script compiles Dev executables with their own Windows resources in a temporary directory. An interrupted Dev build leaves the resources under `cmd` untouched. The script restores the caller's build environment and removes its temporary package and observer directories. The shared dependency cache remains available.

For an isolated VM, run `tools\build.ps1 -VMClient` to build a regular Portable client with the release identity. Run `tools\build.ps1 -TrafficCheck` separately to build its console probe. Each command prints the directory of its verified package under `build`. Neither creates a ZIP or changes the Dev client in `dist\Tungsten\`. Transfer each complete directory separately. Use the regular client first and install the probe only for the traffic checks.

[The build script](../tools/build.ps1) verifies dependencies, embeds Windows resources and runs [the observer tool](../tools/observer/main.go) on a verified copy of AmneziaWG. A plain `go build` uses the initial route estimate and omits the hooks for receive counters, live MTU changes, direct queue reads, Windows registered I/O batches and UDP port reservations. The packaged engine tests verify the advertised TCP MSS and transfer data between in-memory peers over a simulated path with a smaller MTU.

With `-Test`, Go tests and vet run against the observer build. The script checks the WinDivert archive hash and driver signature. The packaged filter tests call DLL helpers without opening capture. [Test-Bundle.ps1](../tools/Test-Bundle.ps1) verifies the files against the manifest and checks the ZIP when requested.

For releases, `-Zip` creates a versioned Portable ZIP and directory in `dist`. The `-Setup` switch creates both and compiles the installer with the pinned Inno Setup archive from NuGet. The [project version](../internal/model/state.go) or explicit release `-Version` applies to the client, service, maintenance helper, manifest and Setup. Each build generates a fresh key and signs the client's SHA-256 digest. Keep the whole package together, including `package-manifest.json`. Rebuilding the same version requires updating the service in the VM.

Before service installation, try `.\dist\Tungsten\Tungsten.exe --local`. Use a clean test account. The editor uses the same profile store as the service. Keep test profiles outside the package directory.

## Signing updates

The [Windows workflow](../.github/workflows/windows.yml) embeds the repository variable `TUNGSTEN_MLDSA_PUBLIC_KEY` in tagged clients. Only the signing step in the `release` environment receives the corresponding secret `TUNGSTEN_MLDSA_SEED`. Both values use standard Base64. The [release tool](../tools/release/main.go) signs the exact manifest bytes and verifies the result against the public key before writing the release assets.

For initial setup, `go run -mod=readonly ./tools/release keygen` prints the ML-DSA-87 public key and creates `.private/update-mldsa87.key` with access restricted to the current account and SYSTEM. The file contains the Base64 seed. Back it up securely. Replacing the public key without a transition release prevents installed clients from authenticating later updates.

While v0.3.0 is the latest published client, preserve its repository variable `TUNGSTEN_UPDATE_PUBLIC_KEY` and environment secret `TUNGSTEN_UPDATE_SEED`. Publish both `update.json.sig` and `update.json.mldsa87` alongside the same `update.json`. The first upgrade from v0.3.0 relies on Ed25519. Once a client with the ML-DSA-87 key is the latest published version, retire the companion signing step and asset together.

## Redistributing a build

The [MIT License](../LICENSE) covers Tungsten's original code and documentation. Keep the entire `licenses` directory with the binaries. The tag workflow includes a matching `Tungsten-<version>-source.zip` at no extra charge. [source.ps1](../tools/release/source.ps1) archives HEAD and adds the upstream source archives under `third-party-source`.

- **Tungsten and WinDivert.** Include the exact project sources, module files, build scripts, `tools/observer` and [matching WinDivert sources](https://reqrypt.org/windivert.html). The [service](../internal/packet/verify_windows.go) checks the DLL and driver hashes. Replacing just the DLL will fail, so provide the materials needed to rebuild with a modified library under [LGPLv3 Section 4(d)(0)](https://github.com/basil00/WinDivert/blob/v2.2.2/LICENSE#L76-L117).
- **Xray-core, REALITY and gopher-luar.** Include the [MPL 2.0](https://www.mozilla.org/en-US/MPL/2.0/) sources and any changes to covered files. `licenses/THIRD-PARTY.txt` lists the exact versions and upstream source archives.
- **juju/ratelimit.** Preserve its [LGPLv3 linking exception](https://github.com/juju/ratelimit/blob/v1.0.2/LICENSE). The exception applies only to that library.

To rebuild with a compatible WinDivert variant, keep the archive layout (`WinDivert-2.2.2-A/LICENSE` and both files under `WinDivert-2.2.2-A/x64/`). Set `$driverDigest` in [build.ps1](../tools/build.ps1) to the new ZIP's SHA-256 and update the component hashes in [verify_windows.go](../internal/packet/verify_windows.go). Use a signed driver and run the [package build](#package-build) with `-WinDivertArchive` pointing to the new ZIP.

After a dependency change, check the notices and source links against the actual binaries. Before publishing, rebuild from the source archive in a clean directory.

## Installed client in a VM

**Use an isolated, disposable Windows 11 x64 VM.** Take a clean snapshot before each scenario. Keep the guest off production networks. Restore the snapshot afterward. The tests above do not establish that the driver intercepts real traffic.

### Manual installation

1. In a clean guest, extract the entire trusted Portable ZIP. Open the client as an ordinary user. Import synthetic samples, optionally enable encryption and save a selection. Use **Configure service → Install service**. Check cancellation first, then approve UAC. Verify the same profiles, selection and settings remain available. No scripts should be approved.
2. Keep the service under `%ProgramFiles%\Tungsten Service` and the profile directory under `%ProgramData%\Tungsten`. Enable sign-in launch, exit the client via the tray, move the Portable directory and try a newer build. Confirm that the owner's sign-in entry now points to the new client. Upgrade, restart and remove the service under **Preferences → Service**. Verify the obsolete sign-in entry is gone. Reopen offline and verify the profiles. Check that a different standard user cannot open the original store.
3. On a new snapshot run Setup, select a protected local client path and confirm the Start menu shortcut, the registered service and the Windows uninstall entry. Open a separate Portable copy after exiting the installed client. Verify manual service management is unavailable and enabling sign-in launch selects the installed client. Test an upgrade from beta to stable, a refused downgrade and an interrupted installation. Check the original owner, profile data and client location.
4. Remove Setup through Windows Settings. Verify that the service is gone and the original profiles open in Portable. On a separate snapshot test explicit data deletion. Before maintenance, stop sensitive traffic. A stopped service cannot guarantee blocking.
5. Test explicit deletion with a read handle that prevents renaming the profile directory. After the retries, verify that removal stops, the original store is intact and a previously running service restarts. Release the handle and try again. On a fresh snapshot, add an unrelated text file to the store. Verify that the service is removed and the warning identifies the retained folder containing the untouched file.

### Integration checks

Use a fresh snapshot for each check.

- **Side-by-side debugging.** Install a release and the local Dev service. Launch both clients and check that a second launch of each activates its own window. Upgrade, restart and remove Dev while verifying the release service PID, profiles and sign-in entry stay unchanged. Both services use the same Windows network stack. Use disjoint rules and listen ports. The release sees packets first, including DNS. Dev skips the release service's own upstream connections.
- **Installer lifecycle.** In a clean guest, run `.\tools\Test-Installed.ps1 -ConfirmIsolatedVM -PackageDir 'C:\TestPackage'` from the repository in elevated 64-bit PowerShell. Point `-PackageDir` at the extracted release Portable ZIP. The script rejects Dev and mixed packages before installation. Within 180 seconds, run the printed probe in an unelevated shell under the same account. The script installs, upgrades, checks the installed client digest, verifies that the service rejects PowerShell even under the owner account, and uninstalls. It never connects a profile.
- **Live TCP, UDP and updates.** Follow the [traffic-check instructions](../tools/traffic-check/README.md) on a fresh installation with multiple connections enabled and external IP lookup hidden. Use the same probe package on a fresh snapshot for each mode below.
- **Policy changes.** In single-connection mode verify switching and canceling a switch. Enable **Allow multiple connections** before exercising the [routing example](decisions.md#which-profile-wins) against local test peers. Check both IP families, DNS, a failed transport, a manual disconnect and recovery. Record what happens when capture itself stops separately.

Report the build, standalone checks and VM results separately. For any failure, record the version, scenario, expected result and observed result without including source profiles or secrets.

### Traffic probe modes

Run the probe as the unelevated installation owner inside the isolated guest. The standard command checks WireGuard, AmneziaWG, SOCKS5, VMess over TCP and VLESS over XHTTP. Append `-xray` to check five Xray profiles instead. These use VLESS over XHTTP with TLS, VLESS over gRPC with TLS, Trojan with TLS, Shadowsocks and VLESS with REALITY.

On a fresh isolated snapshot, run `.\Tungsten.exe -confirm-isolated-disposable-vm -failover` to check transport errors and automatic profile replacement. Allow up to six minutes for the full WireGuard retry sequence and the other scenarios. Check the reported error codes, delayed reverse switch, active and conflicting destinations, and survival of an unrelated TCP stream.

In the standard and Xray modes each peer checks the original destination and echoes a 32 KiB TCP transfer and a single 1200-byte UDP datagram. The probe also asks the installed service for a pinned update route through each session. Each peer serves its own synthetic HTTPS release, signed manifest and redirected asset. Only the probe trusts these temporary certificates. No asset is executed. Disconnecting the first tunnel during a redirect must reject that request and leave the other four TCP streams usable. On reconnect the old session token must fail and the new one must complete the download.

Expect five `PASS` lines for the protocols, then `PASS interrupted redirect`, `PASS isolation reconnect` and exit code 0. The optional TCP sample is a passive measurement. Check that the temporary profiles are gone, then restore the clean snapshot.

The standalone `TestWorkflowWithSyntheticIPC` uses in-memory connections and signed test releases. The real client libraries can bind UDP on all interfaces even when their peers use loopback. Run `TestWorkflowWithLocalEngines` and `TestLocalWGPeers` only in an isolated disposable guest. They simulate IPC and need no installed service or driver. Compile the test executable on the build machine, then copy it to the guest.

```powershell
go test -mod=readonly -c -o .\build\traffic-check.test.exe ./tools/traffic-check
```

In the guest, run the following command. To investigate concurrency, add `-race` to the build command above and repeat the guest run with `-test.count=10`.

```powershell
.\traffic-check.test.exe -test.v -confirm-isolated-disposable-vm
```

### Packet and transport regression tests in a VM

Compile the following test binaries on the build machine with the packaged module. The commands leave the observer's temporary module under `build`.

```powershell
$mod = go run -mod=readonly ./tools/observer
if ($LASTEXITCODE) { throw 'Observer preparation failed' }
go test -mod=readonly "-modfile=$mod" -c -o .\build\packet.test.exe ./internal/packet
go test -mod=readonly "-modfile=$mod" -c -o .\build\udpport.test.exe ./internal/udpport
go test -mod=readonly "-modfile=$mod" -tags tungstenriotest -c -o .\build\rio.test.exe ./internal/engine
```

Copy only the test executables into the isolated guest. Run these commands there. The SOCKS5 and Xray checks exercise process selection and real local proxies with simulated packet capture. The transport tests open real UDP sockets, including wildcard binds. A skipped registered I/O test means that the backend still needs verification on a supported guest.

```powershell
$env:TUNGSTEN_TEST_PROXY_VM = '1'
.\packet.test.exe -test.v -test.run '^TestProcessProxyReplyBatches$'
$env:TUNGSTEN_REQUIRE_OBSERVER = '1'
$env:TUNGSTEN_TEST_UDP_RESERVATION = '1'
.\udpport.test.exe -test.v -test.run '^TestWindowsReservedBinds$'
$env:TUNGSTEN_TEST_RIO_VM = '1'
.\rio.test.exe -test.v -test.run '^TestRIOBatches$'
```
