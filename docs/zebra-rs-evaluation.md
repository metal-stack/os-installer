# zebra-rs instead of FRR on metal-stack machines — gap analysis and plan

> Status: machines tested successfully in the mini-lab (user-reported, 2027-01); firewall under evaluation.
> - First research: 2026-12-03 against zebra-rs 26.12.1.
> - Machine section re-checked: 2026-12-15 against **v26.12.3** (tag `v26.12.3`, commit `69eda4c`), by reading the source (`zebra-rs/yang/config.yang`, `zebra-rs/src/bgp/route.rs`, `vtyctl/src/main.rs`). See **Re-check v26.12.3**.
> - Machine section re-checked again: 2026-12-22 against **v26.12.4** (tag `v26.12.4`, commit `916c1d1`). See **Re-check v26.12.4**.
> - `redistribute kernel` re-checked: 2026-12-22 against zebra-rs **main** (`062b30e`, merge of PR #2922 for issue #2919). **Not in a release yet.** See **Re-check main: `redistribute kernel` merged**.
> - Firewall re-evaluated and machine gaps re-checked: 2027-01-01 against **v26.12.5** (tag `v26.12.5`, commit `3fa47f2`), by reading the source and the book. Also compared with the hand conversion in `docs/zebra-rs-firewall.conf`. See **Re-check v26.12.5**.
> - Re-check the zebra-rs gaps before implementing; the project moves fast.

## Context
Machines get their BGP config from os-installer: `pkg/frr/frr.go` renders `frr.machine.tpl` into `/etc/frr/frr.conf`, checks it with `vtysh --dryrun` and gets called from `pkg/installer/os/common/configure_network.go:21-28`. The question is whether zebra-rs (https://github.com/zebra-rs/zebra-rs, Rust, AGPL-3.0, release 26.12.1) can replace FRR for the **machine** config (`pkg/frr/test/frr.conf.machine`). Firewalls (`pkg/frr/test/frr.conf.firewall`) are covered in the dedicated section **Firewall findings**.

Research sources: the zebra-rs YANG modules (`zebra-rs/yang/*.yang`), `docs/schema-paths.txt`, `CHANGELOG.yaml`, `packaging/`, `docs/design/bgp-multipath.md`. The docs site could not be read. Anything marked "unverified" needs a lab test.

## Gap analysis: machine config, line by line

| FRR construct (frr.conf.machine) | zebra-rs equivalent | Status |
|---|---|---|
| `frr defaults datacenter` | No profile. Every implied default must be set explicitly: `maximum-paths` (zebra-rs default **1**), timers, RFC 8212 ebgp-requires-policy behaviour (unverified) | ⚠ manual |
| `hostname`, `bgp router-id`, 4-byte ASN | `global/router-id`, `global/as` | ✅ |
| `allow-reserved-ranges` | Not found | ❓ verify whether needed |
| `log syslog debugging`, `debug bgp …` | journald only; per-neighbor `tracing` leaves | ✅ (different) |
| `interface lanX` / `no ipv6 nd suppress-ra` | `interface lanX { ipv6 { router-advertisements { send-advertisements true; } } }` | ✅ |
| `ipv6 nd ra-interval 6` | No knob; runtime defaults (3 initial RAs, RS answered in under 500 ms) | ⚠ minor |
| `no zebra nexthop kernel enable` | No equivalent found. zebra-rs uses kernel nexthop objects (26.11.2) | ❓ verify behaviour |
| `neighbor lanX interface peer-group TOR`, `remote-as external` | `interface-neighbor lanX { remote-as external; }`. RFC 8950 is automatic. The session comes up only after an RA from the TOR | ✅ (added 2026-08, young) |
| peer-group `TOR` | `neighbor-group TOR { policy { out …; } afi-safi …; }` + `interface-neighbor lanX { remote-as external; neighbor-group TOR; }`. The interface-neighbor inherits the group's policy and afi-safi (`zebra-bgp-interface-neighbor.yang`, leaf `neighbor-group`) | ✅ |
| `timers 2 8` | Only `hold-time 8`; keepalive is derived as hold/3, which gives 2 | ✅ |
| `bestpath as-path multipath-relax` | `afi-safi <af> { maximum-paths 64; bestpath { as-path { multipath-relax true; } } }` | ✅ (ECMP via RTA_MULTIPATH, 26.8.4) |
| `bgp listen range 0.0.0.0/0 peer-group LOCAL`, `remote-as internal` | `dynamic-neighbors { listen-limit N; listen-range 0.0.0.0/0 { neighbor-group LOCAL; } }`. The group needs a **numeric** remote-as (the machine ASN, which we have). iBGP accepted by the schema. Since 26.12.2 a silent connection gets NOTIFICATION after 240 s in OpenSent, so it no longer holds a `listen-limit` slot forever | ⚠ verify iBGP and raise listen-limit |
| `redistribute connected` | `afi-safi/redistribute/connected` | ✅ |
| **`redistribute kernel`** (global VRF) | `router bgp { afi-safi ipv4\|ipv6 { redistribute { kernel { policy …; metric …; } } } }`. Merged on zebra-rs main (PR #2922, commit `0de29b6`) after v26.12.4. Up to v26.12.4 it was only available per VRF. A few semantic differences from FRR (`proto dhcp`, `proto bgp`, IPv4 device routes) are covered in **Re-check main: `redistribute kernel` merged** | ✅ on main, **awaiting a release** (was ❌) |
| `bgp as-path access-list SELF permit ^$` | `as-path-set SELF { members "…"; }`, FRR-compatible regex including `_` (`config.yang`, `list as-path-set`) | ✅ syntax, see next row for semantics |
| `route-map only-self-out` (no transit through the machine) | `policy only-self-out { entry 10 { match { as-path SELF; } action permit; } entry 99 { action deny; } }` attached via `neighbor-group TOR policy out`. **Difference from FRR:** zebra-rs prepends the local AS (`ebgp_egress_aspath`, `route.rs:17610` in `route_update_ipv4` in v26.12.3; `route.rs:17981` in v26.12.4, unchanged) **before** it runs the outbound policy (`route_apply_policy_out`). An FRR outbound route-map sees the path before the prepend. A literal `^$` would therefore match nothing and the TOR would get **no routes**. The equivalent is `^<machine-ASN>$` (e.g. `^4200003073$`), which the template can render from `.ASN` | ⚠ **workaround, verify in lab** (was ❌) |
| `route-map local-in` / `set weight 32768` (locally announced service IPs from LOCAL beat the same prefix from the TOR) | `policy local-in { entry 10 { set { weight 32768; } action permit; } }` attached via `neighbor-group LOCAL policy in`. Dynamic neighbors inherit the policy of the group their listen-range names. `set local-preference`, `set community … additive`, `match weight` also exist | ✅ (was ❌; check path selection in the lab) |
| `address-family ipv6 unicast` / `neighbor TOR activate` | per-neighbor `afi-safi … enabled` | ✅ |

### Gaps in operations and integration
- **No offline validation.** There is no `--dryrun`. os-installer validates with `Validate: true` (`frr.go:193-201`), and `validate.sh`/`validate_os.sh`/`Dockerfile.validate` depend on `vtysh`. The options are to start the daemon in a throwaway netns and `commit`, or to rely on golden-file tests only.
- **Packaging**: zebra-rs ships `.deb` packages for Ubuntu 22.04/24.04/26.04 only. There is **no Debian 13**, and metal-stack builds Debian images. The package would have to come from metal-images or a custom build.
- **Reload**: the unit (`packaging/systemd/zebra-rs.service`) has no `ExecReload`. Today `frr.go:166-170` does a dbus Reload. Applying config needs `vtyctl apply <doc>`, or a restart, which drops BGP sessions.
- **Config**: `/etc/zebra-rs/zebra-rs.conf`, brace/JSON/YAML format. If a startup config contains an invalid item, zebra-rs only logs a warning and starts anyway, so errors are silent.
- `pkg/services/tailscale/tailscaled.service.tpl:4-5` has a hard `After=/Wants=frr.service`.
- **Maturity**: the unnumbered and ECMP features date from 2026-08, there are many breaking upgrade notes from Oct–Dec 2026, and the project has about 80 stars. License AGPL-3.0 needs a check before shipping it in images.
- Anything else on a machine that talks to FRR (metal-core does not; but customer CNIs such as Cilium/MetalLB peer via `LOCAL`) keeps working only if the LOCAL dynamic iBGP behaves the same way.

## Re-check v26.12.3 (2026-12-15)

Two releases since the first research: 26.12.2 (2026-12-06) and 26.12.3 (2026-12-10).

### Correction: the policy language was there all along
The first research only read `ietf-routing-policy@2021-10-11.yang` (RFC 9067). zebra-rs has its **own FRR-like policy language** in `zebra-rs/yang/config.yang`, documented in book chapters `book/src/ch-05-0*-policy*.md`. It has:
- `list policy { entry N { match {…} set {…} action permit|deny|next; } }`
- `as-path-set` (regex), `prefix-set` (`le`/`ge`/`eq`), `community-set`, `ext-community-set`, `large-community-set`
- match: `prefix-set`, `as-path`, `community`, `med`, `local-preference`, `weight`, `as-path-len`, `origin`, `tag`, `rpki`, `aspa`, `evpn`
- set: `local-preference`, `med`, `weight`, `next-hop`, `origin`, `tag`, `community/ext-community/large-community` (`additive`/`delete`), `as-path-prepend`
- Policies attach via `policy { in; out; }` on neighbors and neighbor-groups. Interface-neighbors and dynamic neighbors inherit them from their group.

So two of the three machine blockers were wrong conclusions from incomplete research, not missing features.

### Machine gap status

| Gap | 26.12.1 status | v26.12.3 status |
|---|---|---|
| `only-self-out` (AS-path `^$`) | ❌ blocker | ⚠ **possible with a different regex**: the outbound policy sees the path *after* the local-AS prepend (`route.rs:17610` before `route_apply_policy_out`), so render `^<ASN>$` instead of `^$`. This comes from reading the code; prove it in the lab (TOR receives own and LOCAL routes, but no routes learned from the other TOR) |
| `set weight 32768` on LOCAL | ❌ blocker | ✅ `set weight` exists, inherited by dynamic neighbors |
| `redistribute kernel` (default VRF) | ❌ gap | ❌ still open in v26.12.3/v26.12.4. **Merged on main afterwards** (see **Re-check main**) |
| Offline validation | ❌ | ❌ still none. `vtyctl` has `apply/clear/show/watch/vtysh/mcp/config-db` and no check/dry-run; `apply` needs a running daemon |
| Debian 13 package | ❌ | ❌ still Ubuntu 22.04/24.04/26.04 only (`.github/workflows/release.yaml`) |
| RA interval knob | ⚠ | ⚠ unchanged, only `send-advertisements` |
| Keepalive knob | ✅ (derived) | unchanged |
| `remote-as internal` on a group | ⚠ numeric only | unchanged |

### `redistribute static` vs FRR `redistribute kernel`
They mean different things. zebra-rs `static` is FRR `static` (staticd), not FRR `kernel`.

How zebra-rs classifies a route it reads from the kernel (`zebra-rs/src/fib/netlink/handle.rs`, around line 6905, `kernel_protocol`):

| Kernel `proto` of the route | zebra-rs RIB type | Picked up by |
|---|---|---|
| `RTPROT_ZEBRA` (11): statics zebra-rs installed from **its own** config | `Static` | `redistribute static` |
| `boot`, `static` (iproute2 default / `proto static`), `kernel`, CNI/bird/other numbers: routes **someone else** installed | `Kernel` | only `redistribute kernel` (`BgpRedistSource::Kernel`), and only per VRF today |
| `RTPROT_RA` not installed by zebra-rs | `Kernel` | same as above |
| `RTPROT_DHCP` not installed by zebra-rs | `Dhcp` | **nothing**. BGP's `redist_source()` (`src/bgp/inst.rs:7997`) maps only Kernel/Connected/Static/Isis/Ospf. FRR treats such routes as kernel routes |

The `bdd/docs/bgp_vrf_redistribute.md` scenario agrees: its "static" route is `10.2.0.0/24 via 10.1.0.2` from the zebra-rs config file (`z1-1.yaml`), not one added with `ip route`.

One exception: on startup, zebra-rs may **adopt** an `RTPROT_STATIC` route (`legacy_static`, from an older zebra-rs) when its own static config has the same route. Otherwise an operator's `proto static` route stays `Kernel`.

What this means for us:
- `redistribute static` would only replace `redistribute kernel` if os-installer (or whoever installs those routes today) wrote them into the zebra-rs config instead of the kernel. That doesn't work for routes created at runtime by customer software (CNI, keepalived, …).
- *(Resolved on zebra-rs main, PR #2922; see **Re-check main: `redistribute kernel` merged**. Kept for history.)* The missing piece upstream is small. The default instance already has all the internal plumbing: `BgpRedistSource::Kernel`, `REDIST_SOURCES` in `src/bgp/config.rs:3697`, the RIB mapping, and the per-row redistribute policy. Only the YANG `container kernel` under global `afi-safi/redistribute` and its config callback are missing. The VRF variant has them (`config.rs:6235`, `vrf_config.rs:1813`). This is a good candidate for an upstream PR. It should also decide whether `RTPROT_DHCP` routes count as kernel routes, as they do in FRR.

### New in 26.12.2 / 26.12.3 that matters for machines
- **Redistribute policies are now applied (26.12.3).** Before, `redistribute <src> policy <name>` was stored but never evaluated. An unresolved policy name now denies every route of that redistribute row. Redistributed routes get weight 32768, like in FRR.
- **VRF device ownership (26.12.3), new risk.** "Every VRF device in zebra-rs's network namespace is its own":
  - A VRF device the configuration does not name is **deleted by the leftover sweep 120 s after start**, even if a person or another program created it.
  - A named one is removed when the daemon stops.
  - Only `--feature sonic` turns this off.
  - Machines have no VRFs from os-installer, but a customer workload that creates VRF devices in the host namespace would lose them. Accept that or ask upstream for an opt-out. This matters even more for firewalls, whose VRFs come from systemd-networkd (see Firewall findings).
- **Host-wide sysctl (26.12.2).** zebra-rs sets `net.ipv4.udp_l3mdev_accept=1` (and `tcp_l3mdev_accept`) at startup. It is harmless on a VRF-less machine but changes host behaviour.
- **BGP stability fixes:** a 240 s OpenSent hold timer (good for the open `0.0.0.0/0` listen-range), collision handling, and next-hop/BFD interface selection.
- **SIGTERM shuts down in order (26.12.3).** `systemctl stop` now removes the routes zebra-rs installed. Before, they were left behind. A restart therefore briefly removes BGP routes, the same as FRR.
- No new upgrade note affects the machine constructs in the mapping table. The next releases may still break config syntax (26.12.2 renamed DHCP keys without an alias), so pin the version.

## Re-check v26.12.4 (2026-12-22)

One release since the last check: 26.12.4 (2026-12-21). Checked by reading the source at tag `v26.12.4` and its `CHANGELOG.yaml` entry.

### Machine gap status: unchanged

| Gap | v26.12.3 | v26.12.4 | Evidence |
|---|---|---|---|
| `redistribute kernel` (default VRF) | ❌ | ❌ **still open** | `docs/schema-paths.txt`: global `afi-safi/redistribute` still only has `connected`, `isis`, `ospf`, `static`; no `container kernel` in `zebra-bgp-redistribute.yang` |
| `only-self-out` needs `^<ASN>$` | ⚠ | ⚠ **unchanged** | `route_update_ipv4` still calls `ebgp_egress_aspath` (`route.rs:17981`) before `compute_advertise_outcome` runs `route_apply_policy_out` (`route.rs:6518`). `match_as_path_set` is unchanged |
| `set weight` / `as-path-set` | ✅ | ✅ | `config.yang` `list as-path-set`, `set weight` |
| Offline validation | ❌ | ❌ | `vtyctl` gained `monitor`, but there is still no check/dry-run subcommand |
| Debian 13 package | ❌ | ❌ | `release.yaml`: Ubuntu 22.04/24.04/26.04 only |
| Reload hook | ❌ | ❌ | `packaging/systemd/zebra-rs.service`: still no `ExecReload` |
| RA interval knob | ⚠ | ⚠ | `zebra-ipv6-router-advertisements.yang`: only `send-advertisements` |
| `remote-as internal` on a group | ⚠ | ⚠ | `neighbor-group/remote-as` is still `inet:as-number` |
| VRF device sweep | ⚠ new risk | ⚠ unchanged | no changelog entry; no opt-out apart from `--feature sonic` |
| `udp_l3mdev_accept=1` | ⚠ | ⚠ | `src/fib/netlink/sysctl.rs:37` |

All config paths the draft config uses still exist in `docs/schema-paths.txt` of v26.12.4.

### New in 26.12.4 that matters for machines
- **Best path now compares IGP cost (upgrade note).** The order is: eBGP over iBGP, then lower IGP cost to the next hop, then the shorter CLUSTER_LIST, then the lower neighbor address. Before, the configuration order decided. **Multipath now needs an equal IGP cost** (test `multipath_needs_the_same_igp_cost`, `route.rs:40501`). The two TOR paths use connected link-local next hops on lan0/lan1, which should resolve at equal cost. If they don't, a machine silently loses ECMP and installs one leg, so this is a lab check.
- **`afi-safi <af> redistribute <source> multipath` removed (upgrade note).** A saved config with it no longer parses. The draft config doesn't use it, and the template must not render it.
- **RIB: gateways after a link flap.** A BGP gateway is now resolved through the preferred route, and the kernel nexthop object moves back to its own link after a flap. Before, routes stayed on the link used during the outage. This is directly relevant to the dual-homed lan0/lan1 setup, and good news.
- **Next-hop tracking follows a next hop that an inbound policy sets.** The machine policies don't set one, so this doesn't affect us.
- **UPDATE errors are answered with a NOTIFICATION and logged**, instead of the connection being dropped silently. This helps debugging against the TORs.
- **`vtyctl monitor` / `monitor bgp …`**: a live event and trace stream, filterable and with JSON output. It is a practical replacement for the `debug bgp updates|nht|update-groups|zebra` lines of the FRR template, without changing the config.
- SRv6 transposition, VPNv4 extended next hop (RFC 8950 for VPNv4 is not negotiated on unnumbered neighbors), SNMP/AgentX and the IS-IS fixes don't affect the machine config (plain IPv4/IPv6 unicast, no VPN).

## Re-check main: `redistribute kernel` merged (2026-12-22)

Upstream issue [zebra-rs#2919](https://github.com/zebra-rs/zebra-rs/issues/2919) (our request) was answered with:
- PR #2922, commit `0de29b6` "bgp: redistribute kernel in the default instance", merged as `062b30e` on main.
- The design doc `docs/design/redistribute-kernel.md`.
- The book chapter `book/src/ch-02-53-bgp-redistribution.md`.
- BDD features `bdd/tests/features/bgp_redistribute_kernel.feature` and `…_restart.feature`.

Status: on **main only**, after v26.12.4. The CHANGELOG has no entry yet, and no tag contains the commit. We need a release after v26.12.4 (expected 26.12.5 or 27.1.x) before we can rely on it.

### What was built
- `docs/schema-paths.txt` now has `/router/bgp/afi-safi/redistribute/kernel` with `policy` and `metric`, the same leaves as `connected`/`static`.
- IPv4 and IPv6.
- Routes are announced when they appear in the main table and withdrawn when they are deleted. Routes already in the table at startup are announced too.
- Tested (BDD scenarios):
  - a kernel route found at startup and one added later both go out
  - routes that are not kernel routes stay out
  - a deleted kernel route is withdrawn
  - the row's policy and metric apply
  - without `redistribute kernel` nothing is announced
  - after a restart, routes zebra-rs left behind are not re-originated

### Semantics compared with FRR `redistribute kernel` (from the book chapter and the design doc)

| Route in the main table | FRR `redistribute kernel` | zebra-rs `redistribute kernel` | Impact for metal-stack machines |
|---|---|---|---|
| `ip route add … via G` (`proto boot`), `proto static`, CNI/keepalived routes with a gateway | announced | announced (`K`) | ✅ same |
| IPv6 `… dev X` (no gateway) | announced | announced (`K`) | ✅ same |
| IPv4 `… dev X` (no gateway), e.g. CNI pod routes `10.244.0.12 dev lxc0` | announced (kernel) | typed as **connected** (`C`), announced by `redistribute connected` | ✅ same outcome, because the machine config also has `redistribute connected`. A policy on the kernel row would not filter these routes; a policy on the connected row would |
| `proto dhcp` | announced (kernel) | **not announced**. Typed `D`, a planned separate `redistribute dhcp` source (design decision D1, not built yet) | ⚠ only matters if a machine relies on announcing a DHCP-installed route. Metal machines normally don't use DHCP for routes; check in the lab |
| `proto bgp` from another daemon, or left by an earlier run | not a kernel route | **not announced**, by any protocol (D5). It stays in the RIB as `K` for next-hop resolution | ✅ same as FRR; also prevents stale re-origination |
| zebra-rs's own routes (including leftovers from a restart) | n/a | not announced | ✅ |
| `proto ra` (RA host routes not installed by zebra-rs) | announced (kernel) | the book lists them as `K` → announced; routes from zebra-rs's own RA host (`RibType::Ra`) stay out | ✅ |
| a kernel **default route** | announced | announced | ⚠ same as FRR. A default route added locally (provisioning, DHCP-less static) would be advertised to the TORs. This is no change from today, but worth a guard prefix-set in the policy |

### Machine gap status with zebra-rs main

| Gap | v26.12.4 | main `062b30e` |
|---|---|---|
| `redistribute kernel` (default VRF) | ❌ | ✅ **merged**, awaiting a release |
| `only-self-out` needs `^<ASN>$` | ⚠ | ⚠ unchanged: `ebgp_egress_aspath` (`route.rs:17994`) still runs before `route_apply_policy_out` (`route.rs:6518`) |
| Offline validation | ❌ | ❌ `vtyctl` subcommands unchanged (`apply/clear/show/config-db/watch/monitor/vtysh/mcp`) |
| Debian 13 package | ❌ | ❌ Ubuntu 22.04/24.04/26.04 only |
| Reload hook | ❌ | ❌ no `ExecReload` in `zebra-rs.service` |
| RA interval knob | ⚠ | ⚠ only `send-advertisements` |
| `remote-as internal` on a group | ⚠ | ⚠ still `inet:as-number` |
| VRF device sweep | ⚠ | ⚠ no change found |

All paths of the draft config, including `afi-safi/redistribute/kernel{,/policy,/metric}`, exist in `docs/schema-paths.txt` on main.

### Draft machine config for the lab (v26.12.3 syntax, unverified; still valid for v26.12.4; `redistribute kernel` needs main or the next release)
```
interface lan0 { ipv6 { router-advertisements { send-advertisements true; } } }
interface lan1 { ipv6 { router-advertisements { send-advertisements true; } } }
as-path-set SELF { members "^4200003073$"; }   # NOT ^$ — see above
policy only-self-out {
  entry 10 { match { as-path SELF; } action permit; }
  entry 99 { action deny; }
}
policy local-in { entry 10 { set { weight 32768; } action permit; } }
router bgp {
  global { as 4200003073; router-id 10.0.17.2; }
  neighbor-group TOR {
    policy { out only-self-out; }
    afi-safi ipv4 { enabled true; }
    afi-safi ipv6 { enabled true; }
  }
  interface-neighbor lan0 { remote-as external; neighbor-group TOR; timers { hold-time 8; } }
  interface-neighbor lan1 { remote-as external; neighbor-group TOR; timers { hold-time 8; } }
  neighbor-group LOCAL { remote-as 4200003073; policy { in local-in; } }
  dynamic-neighbors { listen-limit 1000; listen-range 0.0.0.0/0 { neighbor-group LOCAL; } }
  afi-safi ipv4 {
    maximum-paths 64;
    bestpath { as-path { multipath-relax true; } }
    redistribute { connected; kernel; }   # kernel: zebra-rs main / next release
  }
  afi-safi ipv6 {
    maximum-paths 64;
    bestpath { as-path { multipath-relax true; } }
    redistribute { connected; kernel; }
  }
}
```
The paths `global/as`, `global/router-id`, `neighbor-group/{remote-as,policy,afi-safi}`, `interface-neighbor/{remote-as,neighbor-group,timers}` and `dynamic-neighbors/{listen-limit,listen-range}` were checked against `docs/schema-paths.txt` of v26.12.3. The exact brace rendering and value syntax were not; check them with `vty` (tab completion) or `vtyctl apply` on a lab box.

## Firewall findings (`pkg/frr/test/frr.conf.firewall`)

The firewall template (`pkg/frr/frr.firewall.tpl`) is an EVPN/VXLAN VTEP. It has one default BGP instance towards the fabric and one BGP instance per tenant VRF. It also leaks routes between local VRFs, filtered by prefix-lists. The kernel devices (VRF, VXLAN, bridge, SVI) come from systemd-networkd (`pkg/interfaces/templates/`). Route-leak rules are computed in `pkg/frr/routemap.go`.

Extra sources for this section:
- `zebra-bgp-vrf.yang`, `zebra-bgp-evpn.yang`, `zebra-bgp-redistribute.yang`, `zebra-bgp-enforce-first-as.yang`
- `ietf-routing-policy@2021-10-11.yang`
- `docs/evpn-kernel-integration.md`, `CHANGELOG.yaml`

> **Note (2026-12-15):** the policy rows below assumed RFC 9067 was the only policy language. zebra-rs also has its own FRR-like policy language (see **Re-check v26.12.3**). So `prefix-set` with `le`, `set community … additive`, `match community`/`ext-community` and AS-path regex **do exist**. `match source-vrf`, `import vrf` with a route-map, and NO_EXPORT handling are still unverified or missing. New in 26.12.3: zebra-rs claims every VRF device in its namespace. The systemd-networkd VRFs must be named in its config, and it removes them when it stops. Re-check the firewall section before relying on it.

### Construct mapping

| FRR construct (frr.conf.firewall) | zebra-rs equivalent | Status |
|---|---|---|
| `vrf vrfX` / `vni X` | Top-level `vrf X` plus `router bgp vrf X evpn l3vni X`. zebra-rs **adopts existing** kernel VRF/bridge/VXLAN devices, whatever tool created them (`evpn-kernel-integration.md`), so the systemd-networkd devices can stay as they are (UDP 4789 required, already in use) | ✅ (whether zebra-rs creates the VRF device itself on commit is unverified) |
| router MAC (FRR derives it from the SVI) | `router bgp vrf X evpn router-mac`. Defaults to the VRF master device MAC | ✅ |
| `encapsulation` (implicit VXLAN in FRR) | `router bgp vrf X encapsulation vxlan`. **Default is `mpls`**, so it must be set | ⚠ manual |
| `neighbor FABRIC … interface` + `address-family l2vpn evpn` / `neighbor FABRIC activate` | Unnumbered `interface-neighbor` has only `remote-as`, `neighbor-group` and `timers`. EVPN `afi-safi` exists on `neighbor-group`, but nothing documents or tests whether an interface-neighbor inherits it. The doc example only shows numbered EVPN peers | ❓ **critical to verify** |
| `advertise-all-vni` | `afi-safi evpn advertise-all-vni true`. Auto RD `<router-id>:<VNI>` and RT `<AS>:<VNI>`, the same scheme as FRR | ✅ |
| `router bgp ASN vrf X` + `bgp router-id` | `router bgp vrf X { router-id …; }` | ✅ |
| `bgp bestpath as-path multipath-relax` (per VRF) | Not available per VRF. The multipath module only augments the global `afi-safi` | ❌ gap (only matters with ECMP inside a tenant VRF; normally Type-5 from several VTEPs) |
| `redistribute connected` (per VRF, v4+v6) | `router bgp vrf X afi-safi ipv4\|ipv6 redistribute connected` | ✅ |
| `advertise ipv4 unicast` / `advertise ipv6 unicast` (Type-5) | `router bgp vrf X evpn advertise-ipv4 true` / `advertise-ipv6 true`. **Requires an explicit `rd`.** Type-5 RTs are set via `vrf X ipv4\|ipv6 route-target import\|export`; no auto-derivation documented. The template must render RD/RT explicitly (e.g. `<router-id>:<vni>` / `<asn>:<vni>`) so they match what the FRR/SONiC leaves expect | ⚠ manual, interop risk |
| Type-5 install into kernel | `afi-safi evpn kernel-route-exchange true`. Installs through the L3-VNI bridge with the remote VTEP as gateway and RMAC FDB/neighbor entries | ✅ (must be enabled) |
| `redistribute connected route-map LOOPBACKS` (`match interface lo`) | `redistribute connected { policy LOOPBACKS; }` + ietf `match-interface lo`. The YANG says policy hooks "land in a follow-up"; the changelog (26.7.1) claims route-map filtering on redistribute. Not checked whether the interface match is enforced | ❓ verify. If it doesn't work, the firewall would announce **all** connected underlay/lan routes to the fabric |
| `neighbor FABRIC route-map only-self-out out` (`as-path ^$`) | Same as the machine section: not in RFC 9067; the 26.7.2 regex has no documented syntax | ❌/❓ blocker until verified |
| `import vrf vrfY` (local leak between VRFs on one box) | **No `import vrf` construct.** The only way is RT-based import/export through the VPN RIB (26.7.1, "per-VRF RT-based import"; 26.10.1, "export-RT change re-runs the local leak"). A leak would need extra export/import RTs per VRF pair, and those RTs would also leave the box via EVPN unless filtered | ❌ **blocker** (needs a redesign of the leak model) |
| `import vrf route-map vrfX-import-map` | No import policy on VRF import found | ❌ **blocker** |
| `match source-vrf vrfY` | Not in the RFC 9067 conditions. A per-source-VRF RT could stand in for it (match extended community), but extcommunity matching was not found in the schema | ❌ **blocker** |
| `ip/ipv6 prefix-list … seq N permit\|deny P le 32` | ietf `prefix-set` with `mask-length-lower/upper` (`le 32` → upper bound 32), separate IPv4/IPv6 modes. Order and deny via `ordered-by user` statements with `accept-route`/`reject-route`. The deny-before-permit entry (e.g. `deny 185.1.2.3/32` before `permit 185.1.2.0/24`) has to become separate policy statements, not one prefix-set | ⚠ restructure `routemap.go` output |
| `set community additive no-export` (private primary routes leaked into external VRFs must not leave the firewall) | Not in the RFC 9067 actions. Changelog: route-map `set` for extended/large communities only (26.7.2). That NO_EXPORT is honoured towards eBGP is documented only for flowspec | ❌ **blocker** (security relevant: without it private tenant prefixes would leak to the internet/MPLS upstream) |
| `no bgp enforce-first-as` (FRR ≥ 10, `frr.go` version switch) | `enforce-first-as` is opt-in (a presence container per neighbor/group), so the default already behaves like `no bgp enforce-first-as`. The FRR version detection (`frr_version.go`) is not needed | ✅ |
| `line vty`, `log syslog`, `debug bgp …` | n/a / journald / `tracing` | ✅ (different) |

### Firewall verdict
**Not feasible today.**
- The EVPN building blocks are there: L3VNI, Type-5, adoption of existing devices, `advertise-all-vni`, kernel route exchange.
- The tenant isolation and route-leak model that `routemap.go` builds is not:
  - `import vrf` with a route-map
  - `match source-vrf`
  - `set community no-export`
  - a working AS-path `^$` filter
- Expressing the leak model with RT import/export would mean a redesign of `routemap.go`. That redesign needs:
  - a per-VRF-pair RT scheme
  - policies on VPN import that filter by prefix and by RT (extcommunity match, not found)
  - a guarantee that leak-only RTs are not exported to the fabric
- EVPN over **unnumbered** fabric sessions is undocumented and needs proving before anything else.
- Firewall EVPN interop has only been tested against Arista cEOS and zebra-rs↔zebra-rs. SONiC/FRR leaves have not been tested, and FRR EVPN multihoming interop is only planned.

Firewall gaps to raise upstream:
- `import vrf` + import policy (or a VPN-import policy with extcommunity match)
- `match source-vrf`
- `set community [additive] no-export`, and NO_EXPORT honoured on eBGP export
- AS-path regex in route policy
- per-VRF `multipath-relax`/`maximum-paths`
- EVPN `afi-safi` on `interface-neighbor`
- auto RD/RT for Type-5

Lab checks if this is pursued (after the machine spike):
1. EVPN session over unnumbered lan0/lan1 towards the SONiC mini-lab leaves. Type-5 for a tenant VRF in both directions; kernel routes in the VRF table via the L3-VNI bridge.
2. `redistribute connected` + `match-interface lo` announces only the loopback.
3. A prototype leak between two local VRFs using RTs, with prefix filtering. Check that private prefixes are not announced via the external VRF.

## Re-check v26.12.5 (2027-01-01)

zebra-rs 26.12.5 (2026-12-31) closes several gaps raised in this evaluation. Several of the fixes were contributed by @majst01.

### Machine impact (short)
- **Outbound policy ordering is now as in FRR.** The outbound policy runs before the local AS is prepended (upgrade note; the comment at `route.rs:18733` now says "AS_PATH: `ebgp_egress_aspath`, after the outbound policy"). **`^$` is correct again, and the `^<ASN>$` workaround from the earlier re-checks is now wrong:** it would match nothing. `pkg/zebra-rs/test/zebra-rs.conf.machine` already uses `^$`. AS-path patterns also match 4-octet ASes in asplain now, as FRR does.
- **Offline validation exists:** `zebra-rs --check-config FILE` (and `--dump-schema`). This closes the "no offline validation" gap, so os-installer can keep `Validate: true`.
- **Debian 13 (trixie) packages** for amd64/arm64. This closes the packaging gap.
- **IPv4 device routes without a gateway** (`ip route add 10.244.0.12 dev lxc0`) are now **kernel** routes, no longer connected ones, the same as FRR. The machine config needs `redistribute kernel`, which `zebra-rs.conf.machine` already has.
- **`redistribute kernel` (default instance) and `redistribute dhcp`** are released.
- **Unnumbered interop with FRR:** IPv4 routes on an unnumbered session no longer carry an IPv4 NEXT_HOP, which FRR refused to install, and all Extended Next Hop capabilities in an OPEN are read.
- **Block format:** a value containing `^`, `$`, `[` or a leading `_` now survives a save and restart. Before, `^$` could silently become an empty string.
- Still open for machines: the reload hook (`ExecReload`), the RA interval knob, the VRF device sweep (not relevant on VRF-less machines).

### Firewall: what changed in 26.12.5
- **VRF import/export policies:** `router bgp vrf X afi-safi ipv4|ipv6|evpn policy import|export` (book `ch-05-00-policy.md`, "The routes a VRF imports and exports").
  - `match` sees the route as received, **with its route targets**, so an `ext-community-set` with `rt:ASN:NN` members can identify where a route came from.
  - Denied routes stay in the VPN/EVPN table.
  - `ipv4`/`ipv6` policies cover VPN (leaked) routes, `evpn` covers Type-5 routes. Neither stands in for the other.
- **Separate route targets for the fabric and for VPN/leaking:** `vrf X evpn route-target import|export` applies to Type-5 routes only. With it set, `vrf X ipv4|ipv6 route-target` applies to VPN routes only (`config.yang`, VRF container `evpn`). This removes the concern in `docs/zebra-rs-firewall.conf` that leak RTs would also import every fabric route with that RT.
- **`router bgp vrf X evpn` moved to `router bgp vrf X afi-safi evpn`.** The old path (used in `docs/zebra-rs-firewall.conf`) is still accepted with a warning.
- **`afi-safi evpn default-encapsulation vxlan`** on a neighbor/neighbor-group reads a Type-5 route without the Encapsulation community as VXLAN. Before, its VNI was taken for an MPLS label. This may matter for SONiC interop.
- **Type-5 next-hop resolution:** a VRF uses a Type-5 route only while its next hop resolves, and a default route doesn't count. The remote VTEPs must be reachable via specific underlay routes (they are: /32 loopbacks from the fabric).
- **Policy fixes:** `additive`/`delete` of `set community` were lost when committed together with the name. Deleted matches and edited sets now take effect.
- `gateway-pe` (EVPN fabric ↔ VPN core in one VRF) was added, with D-PATH. See the leak model below for why this may matter.

### Firewall construct mapping, v26.12.5
(Replaces the status column of **Firewall findings → Construct mapping**, which was written against 26.12.1 under the wrong RFC 9067 assumption.)

| FRR construct | zebra-rs v26.12.5 | Status (was) |
|---|---|---|
| `vrf vrfX` / `vni X` | `vrf X` + `router bgp vrf X afi-safi evpn l3vni X`. Existing systemd-networkd VRF/VXLAN/bridge devices are used | ✅ (✅) |
| VRF devices owned by systemd-networkd | zebra-rs claims every VRF device in its namespace: unnamed ones are swept after 120 s and named ones are removed on stop (26.12.3). The only opt-out is `--feature sonic` (`rib.vrf_devices_foreign`, `src/main.rs:334`), which also changes other behaviour | ⚠ **gap**: ask upstream for a standalone "VRF devices are foreign" flag (new) |
| router MAC | `afi-safi evpn router-mac` (it must be the MAC of the VXLAN bridge; without it no Type-5 is advertised) | ⚠ must be rendered (✅) |
| encapsulation | `encapsulation vxlan` (the default is still `mpls`) | ⚠ manual (⚠) |
| `neighbor FABRIC … interface` + `l2vpn evpn activate` | `neighbor-group FABRIC { afi-safi evpn { enabled true; } }` + `interface-neighbor lanX { neighbor-group FABRIC; }`. Interface-neighbors inherit the group's MP families ("it drives every inheritable attribute (afi-safi today)", `src/bgp/interface_neighbor.rs:257`). No BDD test covers EVPN on an unnumbered peer | ⚠ plausible from the code, **lab** (❓) |
| `advertise-all-vni` | `afi-safi evpn advertise-all-vni true` | ✅ (✅) |
| `router bgp ASN vrf X` + `router-id` | `router bgp vrf X router-id` | ✅ (✅) |
| `multipath-relax` per VRF | still not available per VRF (`zebra-bgp-multipath.yang` augments only the global `afi-safi`) | ❌ gap (❌) |
| `redistribute connected` per VRF | ✅; a per-VRF redistribute has no `policy` leaf (not needed) | ✅ (✅) |
| Type-5 `advertise ipv4\|ipv6 unicast` | `afi-safi evpn advertise-ipv4\|ipv6 true` + `rd` + `vrf X evpn route-target` (explicit; no FRR-style auto RT). `docs/zebra-rs-firewall.conf` derives the RT as `<AS & 0xffff>:<VNI>`, matching FRR | ⚠ manual, interop risk (⚠) |
| `redistribute connected route-map LOOPBACKS` (`match interface lo`) | zebra-rs policies still have **no `match interface`** (match leaves: prefix-set, community, ext-community, large-community, as-path, next-hop, med, as-path-len(-uniq), local-preference, weight, origin, tag, rpki, aspa, color, evpn). Workaround: a `prefix-set` of the loopback addresses (router-id /32 + lo IPv6 /128), as in `docs/zebra-rs-firewall.conf` | ⚠ workaround (❓) |
| `only-self-out` (`^$`) | `^$` works (26.12.5 ordering fix). A neighbor-group policy applies to every family, so EVPN routes need explicit permit entries (`match evpn route-type …`), as `docs/zebra-rs-firewall.conf` does. Since 26.12.5 an entry with `match evpn` no longer matches unicast routes | ✅ (❌) |
| `import vrf vrfY` (local leak) | RT-based local leak through the VPN table: source VRF exports `vrf Y ipv4\|ipv6 route-target export`, target VRF imports it (`releak_retagged_v4` → `BgpVrfMsg::ImportV4 { source: Vpn }`, `src/bgp/inst.rs:5449`). With `vrf X evpn route-target` set, these RTs stay off the fabric. **Limits:** see leak model below | ⚠ **possible, with open questions** (❌) |
| `import vrf route-map vrfX-import-map` | `router bgp vrf X afi-safi ipv4\|ipv6 policy import <map>` | ✅ (❌) |
| `match source-vrf vrfY` | `match ext-community <set>` with `rt:<leak-RT of vrfY>`: each source VRF exports a unique leak RT | ✅ via RT (❌) |
| `ip/ipv6 prefix-list … permit\|deny … le 32` | `prefix-set` with `le`. FRR's deny-before-permit entries (`deny 185.1.2.3/32` before `permit 185.1.2.0/24`) become a separate prefix-set with an earlier `action deny` entry | ⚠ restructure (⚠) |
| `set community additive no-export` | `set community { name …; additive; }` (the 26.12.5 fix makes `additive` reliable). NO_EXPORT is honoured on egress (`route.rs:18430`, RFC 1997), so a leaked private prefix tagged no-export stays off eBGP peers (the leaves), as in FRR. Check that this also applies to Type-5 egress | ⚠ lab (❌) |
| `no bgp enforce-first-as` | enforce-first-as is opt-in | ✅ (✅) |

### Leak model with zebra-rs (proposal for `routemap.go`)
```
vrf:
- name: vrf3981                          # private primary
  evpn: {route-target: {import: ["<AS16>:3981"], export: ["<AS16>:3981"]}}   # fabric
  ipv4: {route-target: {export: ["65535:3981"], import: ["65535:104009", "65535:104010", "65535:3982"]}}  # local leak
ext-community-set:
- {name: FROM-vrf104009, members: ["rt:65535:104009"]}
policy:
- name: vrf3981-import-map               # = FRR route-map vrf3981-import-map
  entry:
  - {number: 10, action: permit, match: {ext-community: FROM-vrf3982,   prefix-set: vrf3981-import-from-vrf3982}}
  - {number: 25, action: deny,   match: {ext-community: FROM-vrf104009, prefix-set: vrf3981-import-from-vrf104009-deny}}
  - {number: 30, action: permit, match: {ext-community: FROM-vrf104009, prefix-set: vrf3981-import-from-vrf104009}}
  - {number: 40, action: deny}
router: {bgp: {vrf: [{name: vrf3981, afi-safi: {ipv4: {policy: {import: vrf3981-import-map}}}}]}}
```
(`65535:<vni>` is only an example of a box-local leak RT namespace. It must not collide with the fabric RTs. The no-export entries add `set: {community: {name: NO-EXPORT, additive: true}}`.)

**Open questions, lab and/or upstream, in order of importance:**

Questions 1–4 were asked upstream on 2027-01-01: [zebra-rs#3018](https://github.com/zebra-rs/zebra-rs/issues/3018). VRF device ownership (question 5 of the gap table) is deferred until #3018 has an answer.
1. **Routes a VRF learned from the fabric are not leaked.** The local leak only takes the source VRF's **originated** rows (`ORIGINATED_PEER`, `src/bgp/inst.rs` around line 5590). FRR `import vrf` leaks the source VRF's best routes, including EVPN-learned ones. metal-stack depends on that: the **default route** of the internet VRF, learned via Type-5 from the exit routers, is leaked into the private VRF.
2. **Leaked routes are not re-advertised as Type-5.** "An ordinary VRF never re-originates an imported route" (`vrf_exports`, `src/bgp/vrf/inst.rs` around line 548). metal-stack depends on that: the tenant's public prefixes leaked into the internet VRF must be announced from there to the fabric, and the private VRF announces the leaked default route to its leaves.
   - **Possible answer for 1 and 2:** `gateway-pe true` re-exports EVPN-imported routes to the VPN table and VPN-imported routes to EVPN ("a route from one side goes to the other and not back to its own", book `ch-02-06`). That is exactly the FRR `import vrf` + Type-5 behaviour, but it uses a feature built for a fabric↔VPN-core gateway, with D-PATH loop protection designed for that case. Ask upstream whether `gateway-pe` is meant to work for local leaks between EVPN VRFs, or whether a dedicated `import vrf` is planned.
3. **Do VXLAN VRFs export to the VPN table at all** (rd set, `encapsulation vxlan`, no VPNv4 neighbors)? The local leak runs through the VPN table keyed by RD. Not determined from the code; lab.
4. **NO_EXPORT on Type-5 egress** (see table).
5. **EVPN over unnumbered interface-neighbors** against SONiC leaves (see table).

### Firewall gap status

| Gap (from **Firewall verdict**) | 26.12.1 | 26.12.5 |
|---|---|---|
| `import vrf` with a route-map | ❌ | ⚠ RT leak + VRF import policy; open questions 1–3 |
| `match source-vrf` | ❌ | ✅ via per-VRF leak RT + `match ext-community` |
| `set community no-export` | ❌ | ✅ set works; ⚠ honouring on Type-5 egress in the lab |
| AS-path `^$` | ❌ | ✅ |
| `match interface lo` | ❓ | ⚠ prefix-set workaround |
| per-VRF `multipath-relax` | ❌ | ❌ |
| EVPN on `interface-neighbor` | ❓ | ⚠ inherited from the group per the code; lab |
| auto RD/RT for Type-5 | ❌ | ❌ explicit (renderable) |
| VRF device ownership vs systemd-networkd | — | ⚠ only `--feature sonic` |
| offline validation / Debian 13 | ❌ | ✅ `--check-config` / trixie packages |

## Verdict
**Update 2027-01-01 (v26.12.5):** machines tested successfully in the mini-lab (user-reported). The `^<ASN>$` workaround below is obsolete, because `^$` works again. Offline validation (`--check-config`) and Debian 13 packages exist. Remaining for machines: the reload hook and the RA interval knob. See **Re-check v26.12.5**.

Earlier verdict, for history. For machines (as of v26.12.4 + zebra-rs main `062b30e`) it is **close, but not a drop-in replacement**:
- **Resolved:** the AS-path filter and `set weight` exist in zebra-rs's own policy language. The first research missed it.
- **Workaround needed:** `only-self-out` must match `^<ASN>$` instead of `^$`, because the outbound policy runs after the local-AS prepend. This comes from reading the code and needs a lab test.
- **Resolved upstream (not released yet):** `redistribute kernel` in the default instance, merged on main (PR #2922, our issue #2919). Differences from FRR: `proto dhcp` routes are not kernel routes, and IPv4 device-only routes count as connected. Neither matters for the machine config.
- **No functional BGP gap left** for the machine config, apart from the `^<ASN>$` workaround.
- **Remaining ops gaps:** no Debian 13 package, no offline validation, no reload hook.
- **New risk:** zebra-rs deletes VRF devices it doesn't own.

For firewalls (as of v26.12.5) it is **possible in principle, but not proven**. 26.12.5 brings VRF import/export policies, route-target matching (which stands in for `match source-vrf`), separate fabric and leak RTs, a working `^$` and reliable `set community additive`. The open point is the leak semantics: zebra-rs leaks only a VRF's own originated routes and doesn't re-advertise leaked routes as Type-5, unless `gateway-pe` is used for this (unverified, ask upstream). Plus VRF device ownership versus systemd-networkd, and EVPN over unnumbered sessions. See **Re-check v26.12.5 → Leak model**.

Earlier firewall verdict (26.12.1), for history: it is **not feasible today**. The EVPN/VXLAN basics exist, but local VRF route leaking with filtering (`import vrf` + route-map, `match source-vrf`) does not exist. Setting `no-export` is possible since the policy-language correction, but whether NO_EXPORT is honoured towards eBGP is unverified. That is the core of tenant isolation. See **Firewall findings**.

## Plan
### Phase 0: spike in the lab (no os-installer code)
1. Build a containerlab or mini-lab setup: 2 TORs (SONiC/FRR, as in metal-stack mini-lab) plus a machine VM running Ubuntu 24.04 with the zebra-rs `.deb`.
2. Write `/etc/zebra-rs/zebra-rs.conf` by hand from the mapping table and check:
   - unnumbered sessions on lan0/lan1
   - IPv4 over IPv6 next-hop
   - ECMP route in the kernel (`ip route`), with **both** legs present. Since v26.12.4, multipath requires equal IGP cost to the next hop. Check `show bgp <prefix>` (`IGP metric`, and the reason the best path won)
   - after a link flap on lan0, routes return to both legs (26.12.4 RIB fix)
   - hold-time 8
   - BFD not needed
3. Test the open points (start from the draft config in **Re-check v26.12.3**):
   - `only-self-out` with `^<ASN>$`: the TOR gets connected and LOCAL-learned routes, but none of the routes learned from the other TOR (no transit). Also confirm that `^$` matches nothing, to prove the prepend order.
   - A MetalLB/GoBGP peer on the LOCAL listen range comes up via iBGP, and its route wins against the same prefix from a TOR (`set weight 32768`).
   - `redistribute kernel` (build from main, or the first release after v26.12.4):
     - routes added with `ip route add … via …` (`proto boot`/`static`) reach the TOR and are withdrawn on delete;
     - CNI IPv4 device routes (`dev lxc…`) are announced through `redistribute connected`;
     - no `proto bgp` or zebra-rs-installed route is re-originated;
     - run `ip -d route show table main` on a real machine to check whether any needed route is `proto dhcp` (zebra-rs would not announce it until `redistribute dhcp` exists).
   - VRF sweep: confirm that a VRF device not in the config disappears after 120 s, and decide whether that is acceptable on machines.
4. Open upstream issues/PRs for: an opt-out from the VRF sweep without `--feature sonic`, RA interval, an offline config check, and a Debian 13 package. Also ask upstream to document (or make configurable) that outbound policies see the prepended AS_PATH, which is FRR-incompatible.

### Phase 1: os-installer support (only once Phase 0 is green)
- New package `pkg/zebrars/` that mirrors `pkg/frr/`. Reuse:
  - `renderer.New/Render` (`pkg/template-renderer/renderer.go`)
  - the `routerID()` logic (`frr.go:178-190`)
  - `network.PrivatePrimaryNetwork()`
- New template `zebrars.machine.tpl`, rendered to `/etc/zebra-rs/zebra-rs.conf`.
- Validator: `zebra-rs --check-config <staging file>` (v26.12.5+), the same pattern as `vtysh --dryrun` in `frr.go:193-201`.
- The template renders `as-path-set SELF` as `^$`, the same as FRR (v26.12.5+; the earlier `^<ASN>$` workaround is obsolete).
- Reload: run `vtyctl apply` instead of the dbus reload.
- `pkg/installer/os/common/configure_network.go`: pick the daemon by `exec.LookPath("zebra-rs")`, or add an explicit install.yaml field; FRR stays the default.
- Make `tailscaled.service.tpl` depend on whichever routing daemon is in use.
- Tests: golden file `pkg/zebrars/test/zebra-rs.conf.machine`, using the same table-driven pattern as `frr_test.go:357-440`.
- metal-images, outside this repo: an image variant that installs zebra-rs instead of FRR.
- Pin zebra-rs ≥ v26.12.5 (`redistribute kernel`, `^$` ordering, `--check-config`, Debian 13).

## Verification
- Phase 0: in the lab, `vty` `show bgp summary`, `ip route show` (ECMP legs via lan0/lan1), a no-transit check on the TOR RIB, and a LOCAL peer route preference test.
- Phase 1: `go test ./pkg/zebrars/...` against the golden file; extend `make validate` once a validator exists; mini-lab end-to-end machine provisioning with the zebra-rs image.
