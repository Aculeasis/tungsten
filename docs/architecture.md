# Architecture

[Overview](../README.md) · [Development](development.md) · [Design decisions](decisions.md)

The desktop sends commands and displays state. The Windows service owns active sessions, routing policy and packet capture. Once a session starts, packets can flow with both windows closed.

```text
Tungsten.exe                              TungstenService.exe (LocalSystem)
Win32 / WebView2 → Go bridge ── pipes ──► service.Manager
                                            ├─ profile → storage
                                            ├─ routing → published policy
                                            └─ engine sessions

Windows TCP/UDP → WinDivert → flow lookup → route decision
                                              ├─ direct → Windows
                                              ├─ block  → drop
                                              └─ tunnel → gVisor → session.Dial
```

## Process boundaries

[Win32](../internal/desktop/app_windows.go) takes a session mutex before [opening the backend](../cmd/tungsten/main_windows.go). A second launch activates the existing window without opening the store. After exit confirmation, Preferences stops accepting edits until shutdown or a failed disconnect or Setup handoff. The client finishes local writes and cancels outstanding waits for service replies. A command the service already accepted can still finish.

The native panel window owns the tray icon and message queue. A minimized launch can run without WebView2. Each window loads its [embedded page](../internal/desktop/webview_windows.go) on demand. Hiding a window in the tray releases its controller once pending work finishes. Preferences keeps its page for unsaved drafts and open dialogs. Minimizing to the taskbar keeps the page loaded.

The [page binding](../internal/desktop/web/binding.js) checks message size before posting and reserves capacity for the exit response. The [Go bridge](../internal/desktop/bridge_windows.go) handles user file access and translates UI actions into [requests](../internal/model/request.go). Each new page receives a fresh token so late replies cannot resolve requests in a reopened window.

The Windows client embeds the [English](../internal/locales/en.json) and [Russian](../internal/locales/ru.json) catalogs. Native dialogs, the tray and WebView2 share the keys. The host resolves **Automatic** from the Windows UI language and supplies it to both windows. The service sends [error codes and arguments](../internal/model/errors.go) so the client can translate a connection error again after a language change. The diagnostic journal stays in English. Windows and third-party diagnostics can retain their original language.

| Mode | Backend | Store |
| --- | --- | --- |
| Service registered (Portable or Setup) | [Windows service](../cmd/tungsten-service/main_windows.go) via `ipc.Remote` | `%ProgramData%\Tungsten` |
| Before service installation, including `--local` | In-process manager via `ipc.Local` with networking disabled | `%ProgramData%\Tungsten` |

If a registered service is unreachable, the desktop reports a connection error. The editor never takes over a registered service's files. A live editor pins the store directory. The [maintenance helper](../internal/maintenance/install_windows.go) stages validated files with fresh permissions when switching between the owner and SYSTEM. It drops script approvals at this boundary. A service upgrade keeps the private directory intact. The optional [machine-scoped DPAPI protection](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) allows either identity to decrypt profiles. Anyone on this machine with a copy of the encrypted file can also decrypt it. Keep the directory ACL and any backups private.

## Distribution and updates

The service runs from `%ProgramFiles%\Tungsten Service`. Its protected installation state records the owner, mode, version, hashes and Setup client directory. The client checks the maintenance binary against its build-time hash. The helper verifies the service and WinDivert files against embedded hashes. It also checks the SHA-256 digest of the final client against the ML-DSA-87 signature in `package-manifest.json` using an embedded per-build public key. It records that digest before starting the service. This pairs the binaries within one build. It does not authenticate the publisher. The marker in the Setup directory controls the client UI. The helper independently enforces the recorded mode and checks the existing SCM entry.

The desktop owns [update settings](../internal/desktop/updates_windows.go) in `%LOCALAPPDATA%\Tungsten\updates.json`. GitHub checks run only while the UI process is alive. The [release client](../internal/release/github.go) derives URLs from a fixed repository and parsed tags. Only Setup clients may download the matching signed installer. The client verifies the manifest and file, starts Setup and waits for its elevated process to signal readiness before exiting.

The updater requires `update.json.mldsa87`, a detached ML-DSA-87 signature over the exact bytes of `update.json`. It verifies the signature with a release key embedded in the client before fetching the installer. [Package and update signatures](../internal/signing/signing.go) use independent keys and distinct signing contexts. Only the v0.3.0 updater uses the companion Ed25519 signature in `update.json.sig`. A missing or invalid ML-DSA-87 signature stops a new client from downloading the installer.

With **Use VPN for updates** enabled, the desktop asks the [service](../internal/service/update.go) for a route at the start of each check or download. The service returns a session identifier that changes on reconnect. Each HTTPS connection uses the authenticated command pipe to request a stream to an allowed GitHub host on port 443. The pipe carries TLS bytes after the service acknowledges the request. The desktop still handles TLS, redirects, file writes and verification. Closing the pipe cancels the operation, and closing the session interrupts the stream.

The [IPC client](../internal/ipc/pipe_windows.go) checks the named pipe server PID against Windows service status. The regular pipe admits the installation owner, administrators and SYSTEM. The administrative pipe restricts script approval to administrators and SYSTEM. Before reading requests on either pipe, the service obtains the client PID from Windows and [checks the executable](../internal/maintenance/client_windows.go) against the protected client digest. It caches the check for a live process handle. Identical version strings do not grant access. This check cannot protect against code running inside the approved process. [Manager.Call](../internal/service/handler.go) uses the channel to determine privilege.

## Following a profile edit

1. **Parse.** [The submission handler](../internal/service/documents.go) uses `profile.ParseNew` for new raw input, `profile.Parse` for existing text and backup entries, and `profile.Render` for form edits. Render patches the document and parses it again. [Profile](../internal/model/profile.go) separates editable `Source`, form `Fields`, routing `Options` and engine-only `Native`. Proxy `Sections` supply inactive controls when switching modes. The renderer reads the original sections from `Source`.
2. **Validate.** [WG parsing](../internal/profile/wg.go) rebuilds the native sections from recognized fields. [Proxy parsing](../internal/profile/yaml.go) normalizes JSON to YAML for editing and produces JSON containing only `outbounds` for the engine. A preview checks the available engine input and routing options without writing to disk or opening a session.
3. **Commit.** [Storage](../internal/storage/storage.go) writes changed payloads before atomically replacing `index.json`. It checks that replacements can be read before deleting old files. [Metadata-only updates](../internal/storage/metadata.go), such as selecting a profile, reuse existing payloads. If cleanup requires recovery, the manager suspends writes and script execution until a successful reload.
4. **Publish.** [The manager](../internal/service/manager.go) publishes an immutable view. A new revision returns a full [state](../internal/model/state.go). A matching revision returns just the live summaries. Logs have their own revision. Ordinary snapshots omit profile source, credentials and scripts. Read and export are explicit requests.

A running session holds the inputs it started with. Saving can change the stored endpoint while the live endpoint stays the same. [Reconnect](decisions.md#why-can-the-saved-and-active-profiles-differ) controls when the service replaces that session.

[Import](../internal/service/import.go) resolves conflicts in a working copy and maps backup paths to local IDs before committing. Preferences waits for earlier writes before a restore, then merges only fields edited during that operation. When both sides change the same rule list, the restored list wins and the user is asked to repeat the edit. Each desktop settings write includes its starting values. The service compares them under the same lock as the commit, so a delayed write cannot undo a restore that finished after the last poll.

An [editor revision](../internal/service/documents.go) identifies the name, source and fallback ID originally read for a profile. It survives form and text previews. Saving an existing profile requires the same revision under the manager lock. This prevents a stale draft from overwriting an import that reused the ID or restoring a deleted link. Changing only the fallback updates the index and the live reference without reopening the transport.

## Starting and stopping a session

[Lifecycle code](../internal/service/lifecycle.go) compiles policy, checks conflicts against the other sessions and validates the engine configuration. The first activation opens shared capture. The manager publishes the new route before opening its transport. Until a dial function is available, packets assigned to that route are blocked.

| Profile | Engine implementation |
| --- | --- |
| WireGuard and AmneziaWG | [AmneziaWG](../internal/engine/awg_windows.go) with an in-memory interface. Plain WireGuard leaves the protocol extensions disabled. The [Windows wrapper](../internal/wgconf/config_windows.go) translates configuration for the device. |
| Xray and SOCKS5 | [Xray-core](../internal/engine/xray.go) with a separate instance per profile. Client validation limits supported outbounds and rejects settings that could access local files or create listeners. |

The manager serializes mutations. A stop request marks its target before waiting for the management lock. It can cancel an open in progress and prevent a retry while the old transport closes. Stopping all sessions also stops the remainder of an automatic startup group. Reconnecting replaces one session while capture stays open. Stopping the last session closes capture.

In single-connection mode, the same replacement path handles a profile switch. It removes the previous profile ID and publishes the new policy in one route table update. With multiple connections enabled the service checks the other sessions for conflicts and retains them.

[Automatic failover](../internal/service/failover.go) runs after the manager samples all sessions and publishes recovered routes. A slow retry or hook can then run without leaving a recovered profile on its direct route. During an immediate switch, the old route blocks traffic until the service publishes the replacement or rejects the switch. During a scheduled delay or after rejection, the original loss policy applies.

The service validates one replacement at a time and saves the restore group and selection together. A partial automatic startup preserves the previous complete group. The replacement inherits the chain's switch count. The engine's connection timestamp distinguishes continuous recovery from a brief interruption between ticks. An error opening the new transport follows the new profile's policy. The desktop acknowledges rejected switches by event ID. Pending dialogs survive a client restart while the service is running.

The [external IP lookup](../internal/engine/externalip.go) runs asynchronously after confirmation, outside the forwarding and measurement paths. Xray and SOCKS5 use a domain destination on the active outbound. WG and AWG resolve the provider inside the tunnel using profile DNS or, if absent, Cloudflare DNS on that in-memory stack only. The client renders the country flag locally. [Privacy settings and limitations](decisions.md#what-does-the-external-ip-show) apply per machine.

The native bridge marks state polls from the visible main window. The [IP retry schedule](../internal/service/externalip.go) switches to hourly retries when the signal expires after three seconds. Each connected session has its own pending request, provider cooldowns and retry count. A FreeIPAPI timeout starts ipify in the same worker without waiting for another manager tick. An address from ipify schedules one location check five minutes later.

[Lifecycle scripts](../internal/service/scripts_windows.go) run as SYSTEM only after local approval. `PreUp` precedes transport startup. `PostUp` runs once per activation after the connection is confirmed. Shutdown cancels a pending `PostUp` and runs `PreDown` and `PostDown` around transport closure.

## Following a packet

1. [WinDivert filters](../internal/packet/driver_windows.go) select outbound, non-loopback TCP and UDP over IPv4 and IPv6. [Owner lookup](../internal/packet/owner_windows.go) uses socket events or Windows tables for new TCP connections. UDP ports can change hands without a socket event, so capture checks every datagram against the Windows owner table. Packets already received together share one snapshot per address family. A new receive, a UDP CONNECT or a paired UDP CLOSE invalidates the snapshots.
2. [Capture](../internal/packet/capture_windows.go) lets the service's own sockets pass directly to avoid recursion. It drops packets with an unknown PID or executable and retries identification on the next packet. With a known PID and unknown executable, DNS can still use a tunnel. For other processes, `Manager.decide` reads the published routing table without calling the UI or touching disk. It invokes [DNS or Select](../internal/routing/policy.go) depending on the destination port.
3. Direct packets return to Windows. Blocked packets are discarded. For a tunnel, the [in-memory stack](../internal/packet/stack.go) relays TCP or UDP through the selected [session's Dial method](../internal/engine/session.go). Replies go back to Windows through WinDivert. Tungsten creates no Windows network adapter and leaves system routes and DNS settings in place.
4. The capture layer caches the decision per flow. After a table change, `Invalidate` keeps flows with the same block flag, profile and destination. `StopProfile` cancels a session's flows even when a reconnect reuses its ID.

For tunneled TCP, capture tracks which handshake the client acknowledged. A late reset from a previous dial must not cancel a new attempt on the same addresses and ports. Established tunnels survive idle periods. For UDP, after two minutes without outbound traffic, recent replies extend the relay only if the local socket still belongs to the original process.

An ordinary [relay](../internal/packet/stack.go) owns a single reader and writer on each side. A [gVisor reader](../internal/packetbuf/relay.go) returns its scratch buffer before waiting for a notification. In packaged WG and AWG builds the observer exposes an endpoint with its own notification queue, so the tunnel side can do the same. [Xray replies](../internal/engine/replies.go) use the blocks already in the pipe. Each UDP block represents one datagram. TCP bursts use temporary storage for at most 32 KiB at a time. Closing the connection wakes blocked readers and writers. DNS calls still use the ordinary socket methods with deadlines.

All protocols share the [reply queue](../internal/packet/reply_batch_windows.go). The reader drains up to 32 ready packets without waiting for another arrival. It keeps packet boundaries, addresses and order, and checks that each flow still owns its route before injection. UDP sockets carry a capture-local mark through gVisor so a delayed reply or fragment cannot follow a reused socket tuple. This mark never appears on the wire. When a UDP socket event reports System, capture checks the owner table before acting on the hint.

The [packaged WG and AWG transport](../tools/observer/bind.go) uses the in-memory interface queue directly. On Windows with registered I/O it processes ready UDP completions in batches. For one numeric IPv4 peer with an automatic listen port, starting capture in single-connection mode can [reserve one UDP port](../internal/udpport/reservation_windows.go). The network filter then excludes ordinary unfragmented UDP from that port to that exact peer. The reservation spans the filter and socket lifetimes. If the reservation or filter is unavailable, the usual capture and owner checks still apply. A change to another endpoint continues through the usual filter.

[Packet integration tests](../internal/packet/transparent_integration_windows_test.go) exercise this path with simulated capture. Use the [VM probe](../tools/traffic-check/README.md) for real interception.
