<h1 align="center">
  <img src="docs/images/tungsten.svg" width="64" height="64" alt=""><br>
  Tungsten
</h1>

<p align="center">
  <strong>A VPN and proxy client for Windows 11 with split tunneling</strong><br>
  WireGuard · AmneziaWG · Xray · SOCKS5
</p>

<p align="center">
  <a href="https://github.com/Aculeasis/tungsten/releases"><img src="https://badgen.net/github/release/Aculeasis/tungsten?label=Release&amp;labelColor=203449&amp;color=1279ad" alt="Latest release"></a>
  <a href="https://github.com/Aculeasis/tungsten/actions?query=branch%3Amain+event%3Apush"><img src="https://img.shields.io/badge/dynamic/json?url=https://api.github.com/repos/Aculeasis/tungsten/actions/runs?branch=main%26event=push%26status=completed%26per_page=1&amp;query=$.workflow_runs[0].conclusion&amp;label=CI&amp;labelColor=203449&amp;color=1279ad" alt="Last completed build on main"></a>
  <a href="LICENSE"><img src="https://badgen.net/badge/License/MIT/1279ad?labelColor=203449" alt="MIT License"></a>
</p>

<p align="center">
  <a href="#installation"><strong>Download</strong></a> ·
  <a href="#quick-start">Quick start</a> ·
  <a href="README.ru.md" lang="ru">Русский</a>
</p>

Route your browser through WireGuard, send Telegram through SOCKS5, and keep your games on a direct connection. Tungsten picks a route by application and destination IP. You can run **up to five profiles at once**.

![Four active profiles on the main panel and WireGuard rules for Firefox and Chrome](docs/images/routing-en.png)

## Features

- Set **rules and exclusions** by executable name, file path, folder, IP address or subnet.
- **If a tunnel fails**, block matching traffic, try another matching profile or go direct.
- Check **transfer rates, totals, latency and external IP** on the main panel. Xray and SOCKS5 also show a latency chart for the last minute.
- **Edit profiles** in a form or as text, import share links and create backups.
- Manage connections from the **system tray**, connect automatically at startup and choose a light, dark or system theme.

Tungsten uses WinDivert to route outbound TCP and UDP traffic without creating a virtual network adapter or changing Windows routes or DNS settings.

## One PC, multiple routes

| App or network | Route |
| --- | --- |
| `firefox.exe`, `chrome.exe` | WireGuard |
| `Telegram.exe` | SOCKS5 |
| `Discord.exe` | Xray |
| Office network `10.20.0.0/16` | AmneziaWG |
| Everything else | Direct |

Firefox reaches the internal site at `10.20.1.5` through AmneziaWG and a public site through WireGuard. [A subnet rule takes priority over an app-only rule](docs/decisions.md#which-profile-wins). For this example, turn off **Bypass local network** in the AmneziaWG profile.

By default, selecting another profile on the main panel or in the tray switches the active connection. To run the profiles above together, enable **Preferences → General → Allow multiple connections**. The panel switch then controls only the selected profile.

## Installation

Choose a file under **Assets** on the [releases page](https://github.com/Aculeasis/tungsten/releases). If no release is available yet, [build Tungsten from source](docs/development.md#package-build).

| Package | How to install |
| --- | --- |
| **Setup EXE** (recommended) | Run `*-setup.exe`. Setup installs the client and Windows service and adds a Start menu shortcut. |
| **Portable ZIP** | Extract the entire `*-portable.zip` archive. Run `Tungsten.exe` as a regular user, choose **Configure service → Install service** and approve the Windows prompt. |

Both packages need the Windows service and WinDivert driver to connect. You can move the Portable client folder. The service stays installed even if you delete the folder.

## Quick start

To route Firefox and Chrome through WireGuard, start with a configuration file that has one peer. For other protocols, see [profile formats](#profile-formats).

> [!WARNING]
> **The kill switch is off by default.** If the tunnel fails, new connections that match its rules go directly through Windows. To block them, choose **Preferences → Network → On connection loss → Block (Kill Switch)** before connecting. A profile can override this setting.

1. Choose **Add profile → From files** and open your WireGuard `.conf` file. Use **Import** for subsequent profiles.
2. Select the profile on the main panel. Next to **Split tunneling**, choose **Edit → Use profile rules**.
3. Make sure **Use profile rules** is checked. Under **Tunneled applications**, enter `firefox.exe` and press Enter. Repeat for `chrome.exe`.
4. Choose **Save and close**, then turn on the profile on the main panel.

For this profile to match, the app must be on the list and the destination must fall within `AllowedIPs`. An empty app list matches all apps. Reconnect an active profile after changing its rules.

## Profile formats

| Profile | How to add it |
| --- | --- |
| WireGuard, AmneziaWG | A `.conf` file |
| Xray | A YAML or JSON file with an `outbounds` section. [Import limitations](docs/decisions.md#why-can-a-profile-be-saved-but-fail-to-start) |
| Xray share link | Copy one `vless://`, `vmess://`, `trojan://` or `ss://` link and choose **From clipboard** |
| SOCKS5 | A YAML or JSON file. To enter a server and port manually, choose **Create SOCKS5** |

Tungsten stores profile settings in `#@wt:` comments. Keep these lines when editing a file elsewhere.

## Things to know

- The [kill switch](docs/decisions.md#what-happens-when-a-tunnel-fails) requires a running service and driver. If you disconnect a profile manually, its rules stop applying.
- [Shared Windows DNS queries](docs/decisions.md#which-profile-handles-dns) can go through the first active profile with DNS configured, even for apps outside the tunnel.
- **External IP and location** lookups go through the tunnel to FreeIPAPI. If the service is unavailable, ipify can supply the address. To disable these requests, choose **Preferences → Advanced → Appearance → Hide external IP and location**.
- **Exported files and backup ZIPs contain plaintext keys and passwords**, even with DPAPI enabled.

## FAQ

<details>
<summary>What if Tungsten fails to start with a WebView2 error?</summary>

Windows 11 includes the WebView2 Runtime. If it was removed, [install it from Microsoft](https://developer.microsoft.com/microsoft-edge/webview2/consumer/) and start Tungsten again.

</details>

<details>
<summary>Why does an Xray or SOCKS5 profile say “Ready”?</summary>

The profile can already accept traffic. Open a site or app that matches its rules. The status changes to “Connected” once data comes back through the proxy.

</details>

<details>
<summary>How do I update Tungsten?</summary>

Choose **Preferences → About → Check for updates**. Service updates disconnect tunnels, so pause sensitive traffic first.

- With **Setup**, choose **Download and install** when an update is available.
- With **Portable**, extract the new ZIP into a separate folder, exit the old client and run the new one. Choose **Preferences → Service → Update service**.

</details>

<details>
<summary>How do I uninstall Tungsten?</summary>

- If you used **Setup**, uninstall Tungsten from **Windows Settings → Apps**.
- With **Portable**, choose **Preferences → Service → Remove service** first, then exit the client and delete its folder.

</details>

## Development

[Build and test Tungsten](docs/development.md) · [Architecture](docs/architecture.md) · [Design decisions](docs/decisions.md)

## License

Tungsten's original code and documentation are available under the [MIT License](LICENSE). Third-party components retain their own licenses. See [redistributing a build](docs/development.md#redistributing-a-build) before sharing the Windows package.
