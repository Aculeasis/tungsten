# Engine compatibility checks

This separate Go module exercises upstream packages on Windows x64. It builds the Windows bindings together, parses synthetic configurations and connects an AmneziaWG peer to a WireGuard peer in memory. It needs no service, driver or real profile.

From the repository root in PowerShell, run

```powershell
go -C ./tools/engine-check test -mod=readonly -count=1 -v .
go -C ./tools/engine-check vet -mod=readonly .
go -C ./tools/engine-check mod verify
```

The root module's `go test ./...` skips this directory. When changing a dependency, compare the selected versions in [this module](go.mod) and [the client](../../go.mod).

```powershell
$engines = @('github.com/xtls/xray-core', 'github.com/amnezia-vpn/amneziawg-go/v3', 'github.com/amnezia-vpn/amneziawg-windows/v3')
go list -m @engines
go -C ./tools/engine-check list -m @engines
```

- [Compatibility tests](compat_windows_test.go) check modern and legacy Xray input, Windows parser behavior, commented directives and which AmneziaWG fields reach the device configuration.
- [Interoperability tests](interop_windows_test.go) confirm a handshake before application traffic and data exchange in both directions.

If a parser starts accepting a field, check whether the device receives it. Then run the [client tests and package build](../../docs/development.md) to check form edits, unknown fields and the pinned receive observer.
