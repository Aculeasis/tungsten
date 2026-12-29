# Relay performance

[Architecture](architecture.md) · [Development checks](development.md)

The original measurements used the relay changes on top of `a6d8006`, before automatic profile failover was added. The Portable 0.2.0 comparison uses the published service as its baseline. A separate [integration check](#integration-with-automatic-failover) uses `dd9ab09` for both builds.

## Idle connections

The [relay](architecture.md#following-a-packet) used to keep a 32 KiB TCP buffer or a 65,535-byte UDP buffer per waiting reply reader. It now reads Xray blocks directly and returns scratch storage to the pool before waiting on a gVisor endpoint. Writers drop their reference to the borrowed bytes as soon as the stack has copied them.

In eight paired runs with the regular service, opening 32 TCP and 16 UDP flows after startup increased Windows private memory by **3.06 MiB, down from 5.37 MiB**. The increase in working set fell from 5.59 to 4.46 MiB. Both changes held in all eight pairs. The service as a whole used 58.22 MiB of private memory on average during that pause, down from 60.50 MiB. All 3,072 flows across the four protocol positions returned a second echo after the pause.

Across two diagnostic pairs with the protocol order reversed, opening 32 TCP and 16 UDP flows increased live Go heap by an average of **0.85 MiB, down from 2.88 MiB**. The reduction ranged from 2.00 to 2.06 MiB across the eight protocol comparisons. Both builds kept the same number of relay goroutines and delivered all 768 follow-up echoes. These values describe the extra live heap for the open connections. Windows can retain pages for reuse after Go releases an object.

## TCP statistics

The [Xray tracker](../internal/engine/tcp_xray.go) reuses the storage for each [Windows TCP query](../internal/tcpinfo/sample_windows_amd64.go) under its existing sampling lock. It clears results before each query and keeps no socket handle in the sampler.

Two diagnostic pairs with SOCKS5 and VLESS held the same 48 flows open for an additional 30 seconds. Each interval recorded 1,440 successful TCP queries. Mean cumulative Go allocations in the service fell from 380 kB to 46 kB per interval. No collection ran in either build during these intervals. This saves temporary allocations without reducing the sampling rate.

## Active transfers

Across two eight-pair runs against `a6d8006`, mean private memory fell from 59.98 to 59.47 MiB. The working set fell from 37.00 to 36.46 MiB. Both were lower in 14 of the 16 pairs. The memory savings matter most with many open connections.

On a fixed 360 MB workload across four tunnels, service CPU time averaged 11.07 seconds before and 10.95 seconds after. Service CPU usage went from 11.53% to 11.40% of the two virtual CPUs. An approximate 95% paired interval for the difference ranged from −0.34 to +0.08 percentage points. The cycle count fell by 0.55% overall and 1.48% for AmneziaWG. The data support no claim of a noticeable CPU improvement.

**Tail latency may increase on a short link.** For AmneziaWG the mean TCP 95th percentile rose by 0.94 ms in the initial eight pairs. In eight independent pairs with the same binaries it rose by 0.28 ms, with four increases and four decreases. Across both runs the mean went from 2.61 to 3.22 ms for TCP and from 2.14 to 2.74 ms for UDP. For SOCKS5 the increase was 0.31 ms for each. VLESS showed increases of 0.17 and 0.19 ms respectively. WireGuard showed a 0.10 ms increase for TCP and a 0.12 ms decrease for UDP. These are averages of per-run percentiles. The periodic probes can coincide with bursts of traffic. This test did not isolate the cause.

In one additional diagnostic pair, average cumulative Go allocations over an 18-second session including warm-up, idle time and transfer fell from 4.35 to 3.18 MiB per protocol. All four protocols allocated less. Two earlier pairs testing the relay alone measured a similar reduction, from 4.34 to 3.22 MiB. These figures measure allocation volume over time. The Windows memory measurements above describe how much the process held at a given time.

The two eight-pair comparisons including the direct control transferred 14.4 GB of checked TCP data. All 19,200 TCP probes and 192,000 UDP echoes returned. No duplicate or reordered UDP echoes were observed.

## Added delay

In four more pairs we added 25 ms to traffic leaving the Ubuntu guest. On AmneziaWG mean TCP p95 went from 28.17 to 28.40 ms. Three pairs had slightly lower values, and one rose by 1.14 ms. On SOCKS5 the mean difference was −0.12 ms. These small samples leave considerable uncertainty. The service used 0.55 MiB less private memory on average, with a decrease in all four pairs.

One extra attempt on the reference service received only one of two SOCKS5 warm-up replies. Its measured interval received all 1,200 UDP replies, but the service counter check failed. We kept the failed attempt separate and repeated the pair with the checks unchanged. All 48,000 measured UDP echoes in the four accepted pairs returned. The original guest queue was restored after each test session.

## Comparison with Portable 0.2.0

In four direct pairs against the published service, the modified service used **59.43 MiB of private memory, down from 61.88 MiB**, averaged across the four tunnels while transferring data. The difference was 0.69 MiB for SOCKS5, 0.93 MiB for VLESS, 4.13 MiB for WireGuard and 4.05 MiB for AmneziaWG. Each was lower in every pair. Most of the difference on the last two protocols predates this work. An independent eight-pair comparison already measured savings of 3.67 and 3.72 MiB at `a6d8006` against the release.

In four separate pairs, the first 48 connections added 6.91 MiB of private memory on 0.2.0 and 3.12 MiB on the modified service. The entire service used 63.66 and 58.19 MiB respectively during that pause. The difference in incremental memory includes earlier changes in the reference branch.

In the transfer comparison service CPU averaged 11.48% for the release and 11.57% for the modified service. The difference changed sign across pairs. Both builds met the configured transfer rates and returned every echo. No increase in speed follows from these results.

## Buffer and batch limits

Keep the current receive buffer and drain up to 32 ready replies. In four pairs a smaller WinDivert receive buffer (65,575 bytes instead of 112,075) saved 0.79% of service cycles. Private memory barely changed. On SOCKS5 the UDP 95th percentile rose in every pair, from a mean of 1.05 to 1.83 ms. Doubling the reply limit to 64 in eight separate pairs saved 0.19% of cycles on average, with opposite effects depending on which build ran first. Both fell short of the 2.5% target set before those tests.

## Measurement method

The reference is the service at `a6d8006` before the relay changes. Measure the published 0.2.0 service separately. All three services use the same WinDivert driver and library. Use the same Windows 11 guest with two virtual CPUs and 4 GiB of RAM and the same Ubuntu peer with one virtual CPU and 2 GiB. Restore the Windows guest for each build. Both guests share an isolated link. The client runs as the service owner through the normal authenticated pipe. Check each package manifest and service hash. Keep the traffic generator separate from the service. Only diagnostic runs use an instrumented service.

- Compare SOCKS5, VLESS over TCP without TLS, WireGuard and AmneziaWG. For each pair, keep the same protocol order on both builds. Rotate the first protocol and alternate which build runs first. For eight pairs repeat each of four protocol orders with the opposite build first.
- Send 75 MB downstream and 15 MB upstream concurrently over 12 seconds. Check each block and both completion replies. Send 1,200 UDP echoes of 256 bytes and 120 TCP echoes of 64 bytes in the same interval. Report loss, duplicates and reordering separately. Exclude the direct connection from tunnel averages.
- Sample service CPU time, private bytes and working set on Windows. Divide CPU seconds by elapsed time and the guest CPU count. Calculate differences within each pair of complete runs. Do not treat the packets or the four protocols in a run as independent observations. Use identical builds in separate pairs to measure run-to-run variation. For example, four such pairs differed by up to 0.29 percentage points of guest CPU on the full workload and up to 2.86 points for a single protocol.
- For the memory test, open 32 TCP and 16 UDP flows per protocol and check an echo on each side of an idle interval. Subtract the pre-connection reading from the reading during the pause. Report the first protocol after startup separately because the allocator can reuse pages committed by previous protocols.
- Use separate diagnostic builds to measure live Go heap after two collections and cumulative allocations over a session. Exclude these runs from CPU and process memory comparisons.

The workload measures resource use at a fixed rate. Hitting the 50/10 Mbit/s cap gives no estimate of maximum throughput. Results on this link do not establish Internet performance.

## Integration with automatic failover

Two paired runs compared `dd9ab09` with the same revision plus the relay changes. We reversed both the build order and the protocol order for the second pair. The first 32 TCP and 16 UDP flows added **3.34 MiB of private memory, down from 5.52 MiB** on average. The saving was 2.24 MiB with SOCKS5 first and 2.11 MiB with AmneziaWG first. All 768 flows across the four runs answered again after the pause. All 19,200 UDP echoes returned in order without duplicates.

Mean service CPU use during transfers rose from 11.11% to 11.95% of the two virtual CPUs. Mean TCP p95 increased by 0.44 ms for SOCKS5 and 0.51 ms for VLESS. It decreased by 0.02 ms for WireGuard and 0.44 ms for AmneziaWG. Three of the 16 transfer intervals had monitoring gaps longer than 62 ms. All idle memory intervals met the sampling target. Two pairs give limited evidence about CPU and latency.
