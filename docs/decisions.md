# Design decisions

[Overview](../README.md) · [Development](development.md) · [Architecture](architecture.md)

These are intentional behaviors that affect users or constrain future changes. Each example names the condition that matters and the outcome to preserve.

## Why can the saved and active profiles differ?

The main panel controls one selected profile. In single-connection mode (the default), selecting another profile while connected switches the session. The service validates the new profile before replacing the old one and keeps capture open across the switch. Idle selection does not start a connection. Enabling **Allow multiple connections** keeps up to five sessions independent of panel selection. To disable it, leave at most one running. That profile becomes the panel selection.

In single-connection mode, a single click in Preferences opens the profile card. A double-click selects another profile or toggles the currently selected one.

With multiple connections enabled, the panel and profile list share a selection. Double-clicking a row toggles only that connection. A selection change leaves an open editor intact.

Single-connection startup uses the first explicitly configured ID. Restoring a previous group prefers the selected profile if present, then the first ID in the group. Changing modes preserves the configured startup list. An incomplete automatic startup leaves the previous restore group intact. A manual disconnect updates the group.

Saving without reconnecting updates the document. The session keeps its original endpoint, transport and effective rules, including the LAN bypass setting. Changes to the global outage policy and the fallback profile take effect immediately. A reconnect checks the replacement before it tears down the old transport. A validation conflict leaves the old session running. If the replacement fails to open after the save, the new document stays saved.

An established TCP connection cannot move to another server. Changing its route cancels that flow. Flows with unchanged routes survive changes to other profiles. See [edit tests](../internal/service/edits_test.go) and [flow tests](../internal/packet/capture_windows_test.go).

## Which profile wins?

Each profile uses one complete set of application and network lists. Local rules are enabled by default and replace all global lists. Disable local rules to use enabled global rules. If both are off, the lists stay saved and inactive. LAN bypass is inherited separately.

All four protocols and the global rules require at least one destination. The defaults are `0.0.0.0/0` for IPv4 and `::/0` for IPv6. An empty application list matches all apps. To tunnel one app to all destinations, keep both networks and add the app. To limit it to a subnet, replace the defaults with that subnet. WireGuard and AmneziaWG require routes for each peer.

Tungsten reads empty proxy and global network lists from 0.1.0 as both default networks, including in backups. It preserves any nonempty list. New proxy imports without routing directives get both networks. Removing the last destination in the editor is rejected.

Every nonempty allow list must match. A matching exclusion removes just that profile. Other profiles can still carry the traffic. The service prefers a combined application and network match, followed by network alone, application alone and finally the default. A `/0` prefix covers an address family without increasing the rule's priority.

Consider these five active profiles with LAN bypass off. The order in which they start is irrelevant.

| Traffic | Winning profile | Its rule |
| --- | --- | --- |
| `chrome.exe` → `10.1.2.3` | Browser on intranet | `chrome` and `10.0.0.0/8` |
| `firefox.exe` → `10.1.2.3` | Lab | `10.1.0.0/16` |
| `firefox.exe` → `10.3.2.1` | Intranet | `10.0.0.0/8` |
| `chrome.exe` → `2001:db8::1` | Browser | `chrome.exe` |
| `other.exe` → `192.0.2.5` | Default | No restrictions |

Within one priority class, the longest network prefix wins first. Application matches then favor the exact executable path, the most specific directory and finally the short name. Application names, file paths and folders are case-sensitive in both inclusion and exclusion rules. Short names may omit the lowercase `.exe` suffix. If no profile matches, Windows handles the traffic.

To avoid making startup order decide ownership, the service rejects duplicate claims, including two defaults for the same address family. Two WG or AWG profiles also cannot share an explicit nonzero UDP `ListenPort` on the same host. The service checks a startup group's rules before starting its first member. See [selection tests](../internal/routing/policy_test.go) and [port tests](../internal/routing/listenport_test.go).

## Which profile handles updates?

**Preferences → Advanced → Use VPN for updates** is off by default. When enabled, automatic and manual checks and Setup downloads use the selected active profile or the first available connection in saved order. With multiple connections enabled, you can pin a profile. If another tunnel is active and the pinned profile is unavailable, the request fails. With no active sessions, the usual Windows networking rules apply.

The updater waits up to 30 seconds for a starting tunnel. A failed operation never switches to a direct connection. A new attempt selects the route again. The profile must be able to reach GitHub and its release asset hosts. WireGuard peer routes still apply. **Open release on GitHub** opens the default browser, whose own routing rules apply in both Portable and Setup.

## Which profile handles DNS?

When an app sends its own TCP or UDP query to port 53, [the split rules](../internal/routing/policy.go) match the app and the original resolver IP. Unmatched queries go directly to that resolver. The winning profile uses its own DNS servers if configured. In that case LAN bypass and LAN exclusions do not prevent redirection of a query addressed to the router. With an empty DNS field, ordinary routing applies.

Windows can send queries for several apps through one service. For shared queries from `svchost.exe` or when the executable is unknown, the first active profile with DNS in saved list order handles the query, even for apps outside the tunnel. Capture drops queries with no known PID. If only the executable is unknown, capture allows a tunnel route and blocks direct DNS. Names known only to the router may stop resolving.

New SOCKS5 and Xray profiles default to `1.1.1.1, 1.0.0.1`. Tungsten prefers the original address family and retries unanswered queries through the same profile. A failed tunnel follows its outage policy below. The service resolves its own server names outside the tunnel to avoid recursion. Windows DNS settings stay unchanged.

## What happens when a tunnel fails?

The profile card follows the editor's tab order. Open **Advanced** in the editor to set **On connection loss** and **Fallback profile**. The first setting controls traffic while a profile remains in error. The second selects its replacement.

By default there is no replacement. If the fallback is absent or already active, the service retries the original transport. Otherwise the service checks the replacement against the other active profiles, excluding the one it would stop. A conflict leaves the original in place for normal retries. The service logs the rejection and the client shows a dialog even with notifications off.

After a successful check, the replacement takes over with its own rules and loss policy. Existing streams on the failed profile close. Use matching rules on both profiles to keep the same traffic covered. The first switch is immediate. Further failures in the chain delay the next switch by 10, 20, 40, 80, 160 and then 300 seconds. A minute in **Connected** resets the delay. **Ready** alone does not reset it. Profiles can point to each other. The service returns to a previous profile only if another failure takes it there or you switch manually.

Suppose **Browser** wins for a request and **Default** could also handle it. Under **Preferences → Network → On connection loss**, the default action starts at **Direct**. Changing it immediately updates running profiles that inherit it. An explicit setting on the profile takes priority. The winning profile's `OnFailure` setting determines what happens to new traffic.

| Setting | Result while Browser has failed |
| --- | --- |
| `direct` (default) | Windows handles it directly, bypassing Default as well. |
| `block` (kill switch) | Drop matching traffic even though Default is available. |

Tungsten converts the former `OnFailure = fallback` setting to `block` when reading saved settings, profiles and backups. Profiles set to **Default** still inherit the global setting. Fallback profile links are stored by ID in the local index. A full backup carries them by archive path, including cycles. An individual profile file contains no link. Deleting a target clears references to it.

Manually disconnecting Browser removes its rule. A service or driver failure can stop capture altogether, so blocking cannot be guaranteed across that failure or a reboot. See [outage tests](../internal/service/manager_test.go).

## Why can a profile be saved but fail to start?

The editor preserves input that the service cannot apply safely. Dropping an unsupported routing option could silently change where packets go. [Parsing](../internal/profile/profile.go) can therefore produce an editable `Source` with warnings and an empty `Native`. [Engine validation](../internal/engine/session.go) rejects empty input at startup.

- Keep `#@wt:` comments when editing a profile externally. They carry options such as `#@wt:OnFailure = block`. Removing that line restores inheritance from Network.
- Multiple WG peers require text editing. Assigning separate peers' rules to one shared form would lose their scope.
- Xray's form edits the first outbound and preserves additional ones. A root `routing` or `dns` section prevents startup because Tungsten owns those decisions. Supported local listener declarations can remain in the text without opening a listening socket.
- Switching transport or security mode restores its own saved controls. Editing a WebSocket path leaves a separate gRPC service name intact. Clearing a new proxy's DNS field is an explicit choice that survives switching to text and restoring a backup.

[Profile tests](../internal/profile/profile_test.go) cover these boundaries. [Round-trip tests](../internal/profile/roundtrip_test.go) check what survives an edit.

## Why does a restore require new approvals?

[Exports](../internal/storage/archive.go) are portable plaintext, including keys, passwords and any script text. Optional machine-scoped DPAPI protects local profile files across the switch between the owner and SYSTEM. Directory permissions protect the index and limit who can obtain the encrypted payloads. A backup must remain usable on another installation without carrying permission to run commands there.

Restoring settings keeps the receiving machine's encryption and sign-in launch preferences and disables automatic connections. [Script approval](../internal/service/scripts_windows.go) binds the local profile ID, the four hook commands and their timeout. Replacing a profile by import or changing a command or timeout requires fresh approval. Revocation affects future events.

The card shows script status under **Local interface**. For a profile with saved commands, edit the profile and open **Local interface → Scripts** to change permission. The service confirms the change separately and applies it to the saved commands. Unsaved edits stay in the editor.

The receiving machine keeps its connection mode and external IP privacy setting.

Backup startup lists refer to files. Keeping both copies maps each reference to the newly named copy. Skipping a conflict uses the existing profile of the same kind. If a referenced profile cannot be imported or replaced, restoring settings stops before any of the changes are written.

## What does the external IP show?

As soon as a session reaches Connected, the service requests the external IP, country code and approximate city from [FreeIPAPI](https://freeipapi.com/docs/api-reference/get-ip-info). Each provider has a five-second deadline for the entire request, including TCP setup. A FreeIPAPI timeout immediately starts a request to [ipify](https://www.ipify.org/) unless it is rate-limited. Other failures use the retry schedule below. Both use HTTPS through that session. There is no direct fallback. A different destination, IP family or WireGuard peer may have a different exit. A restricted profile may have no route to either provider.

While the address is unknown and the panel is visible, retries alternate providers after 5 seconds, then 1 minute, then every 5 minutes. With the panel closed or minimized, retries run hourly. Reopening the panel triggers a retry if the address is still unknown and no request is pending. HTTP 429 pauses requests to that provider for the period specified by `Retry-After` or 5 minutes if no valid delay is available. The journal records the provider and duration of each completed attempt. Repeated identical warnings from the same provider appear at debug level. A lookup failure leaves the connection status unchanged.

A successful FreeIPAPI response ends the checks. If ipify supplies the address, Tungsten displays it and tries FreeIPAPI once more after five minutes, respecting any longer rate limit. Location details are added only when both services report the same address. A failed location check leaves the address visible.

**Hide external IP and location** cancels the request and clears the result on the panel and in the tray. Re-enabling it requests fresh data for connected profiles. The result lives only in memory. Lookups never confirm a session, trigger PostUp, change application byte counters or supply TCP quality samples.

## Why can a connected profile show a dash?

A dash means no current sample. A measured zero is a valid result.

- **WireGuard and AmneziaWG.** A completed handshake confirms the session. After a timeout, a single peer can resume on the same session. New authenticated traffic from that peer restores **Connected** without waiting for another handshake. Ping times a locally initiated handshake. [Inbound loss](../internal/engine/quality.go) estimates gaps in accepted packet numbers for each peer and counter generation. Receiving `100, 103` gives two gaps out of four. A late `101` reduces the estimate from 50% to 25%. The panel shows loss over the [last 10 minutes](../internal/service/quality.go) or since connection if the session is shorter. Hover over the label to see the percentage and packet counts for the whole session.
- **Xray and SOCKS5.** Ready means the profile accepts traffic and occupies a slot. Receiving data confirms the connection. Ping shows the [round-trip time reported by Windows](../internal/engine/tcp_xray.go) for TCP connections to the proxy. Tungsten averages fresh readings across connections and keeps the last value when idle. TCP timeouts count retransmission timeout episodes across observed connections. UDP traffic alone may provide no TCP sample.

## Why does an empty MTU differ from 1420?

The upstream Windows parser supplies 1420 when MTU is omitted. [Tungsten's wrapper](../internal/wgconf/config_windows.go) preserves the empty field for [automatic sizing](../internal/engine/wg_mtu_windows.go). An explicit `MTU = 1420` stays 1420 and skips discovery.

All peers share one in-memory link. Tungsten takes the smallest limit across peers. It reserves 80 bytes plus AWG `S4` on the local adapter and IP interface, with a ceiling of 1500 bytes before encapsulation. A smaller [Windows path MTU](../internal/engine/mtu_windows.go) can further limit the packet. Its budget uses the actual outer IP header (20 bytes for IPv4 or 40 for IPv6), 8 bytes for UDP, 32 for WireGuard and `S4` once.

A peer with a larger interface can [pad the inner packet](https://www.wireguard.com/protocol/) to a multiple of 16 bytes. Tungsten rounds the smaller path budget down to fit that padding. For example, a 1400-byte IPv4 path with `S4 = 20` leaves `1400 − 60 − 20 = 1320` bytes. The largest whole block boundary is 1312. Padding a 1320-byte packet to 1328 would exceed the path limit by 8 bytes. The tunnel minimum is 576 bytes, or 1280 when the tunnel has an IPv6 address.

After a peer authenticates, Tungsten can send one zero-filled ICMP echo directly to its endpoint at the proposed outer packet size. IPv4 uses Don't Fragment. Only a smaller numeric limit from Windows changes the MTU. An unanswered echo and packet loss are inconclusive. The engine periodically rereads local route information without sending more probes. A decrease affects new TCP connections. Reconnecting calculates the size afresh.

Xray and SOCKS5 use the TCP MSS reported by Windows. [Native UDP estimates](../internal/engine/proxy_mtu.go) use the route to the relay, the proxy header for the final destination and the Xray buffer limit. Opening a proxy socket sends no ICMP probe.
