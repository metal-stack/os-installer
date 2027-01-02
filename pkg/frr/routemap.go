package frr

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strings"

	apiv2 "github.com/metal-stack/api/go/metalstack/api/v2"
	nwutil "github.com/metal-stack/os-installer/pkg/network"
)

const (
	// permit defines an access policy that allows access.
	permit accessPolicy = "permit"
	// deny defines an access policy that forbids access.
	deny accessPolicy = "deny"

	distanceRouteMapName = "FIREWALL-DISTANCE"
)

type (
	// accessPolicy is a type that represents a policy to manage access roles.
	accessPolicy string

	importPrefix struct {
		Prefix    netip.Prefix
		Policy    accessPolicy
		SourceVRF string
	}

	importRule struct {
		TargetVRF              string
		ImportVRFs             []string
		ImportPrefixes         []importPrefix
		ImportPrefixesNoExport []importPrefix
	}
)

func importRulesForNetwork(cfg *Config, network *apiv2.MachineNetwork) (*importRule, error) {
	vrfName := vrfNameOf(network)
	i := importRule{
		TargetVRF: vrfName,
	}
	privatePrimaryNet, err := cfg.Network.PrivatePrimaryNetwork()
	if err != nil {
		return nil, err
	}

	externalNets := cfg.Network.GetNetworks(apiv2.NetworkType_NETWORK_TYPE_EXTERNAL)
	privateSecondarySharedNets := cfg.Network.PrivateSecondarySharedNetworks()

	if network.Network == privatePrimaryNet.Network {
		// reach out from private network into public networks
		i.ImportVRFs = vrfNamesOf(externalNets)
		i.ImportPrefixes = getDestinationPrefixes(externalNets)

		// deny public address of default network
		defaultNet, err := cfg.Network.GetDefaultRouteNetwork()
		if err != nil {
			return nil, err
		}
		for _, ip := range defaultNet.Ips {
			if parsed, err := netip.ParseAddr(ip); err == nil {
				var bl = 32
				if parsed.Is6() {
					bl = 128
				}
				i.ImportPrefixes = append(i.ImportPrefixes, importPrefix{
					Prefix:    netip.PrefixFrom(parsed, bl),
					Policy:    deny,
					SourceVRF: vrfNameOf(defaultNet),
				})
			}
		}

		// permit external routes
		i.ImportPrefixes = append(i.ImportPrefixes, prefixesOfNetworks(externalNets)...)

		// reach out from private network into shared private networks
		i.ImportVRFs = append(i.ImportVRFs, vrfNamesOf(privateSecondarySharedNets)...)
		i.ImportPrefixes = append(i.ImportPrefixes, prefixesOfNetworks(privateSecondarySharedNets)...)

		// reach out from private network to destination prefixes of private secondary shared networks
		for _, n := range privateSecondarySharedNets {
			for _, pfx := range n.DestinationPrefixes {
				ppfx := netip.MustParsePrefix(pfx)
				var exists bool
				for _, i := range i.ImportPrefixes {
					if i.Prefix == ppfx {
						exists = true
					}
				}
				if !exists {
					i.ImportPrefixes = append(i.ImportPrefixes, importPrefix{
						Prefix:    ppfx,
						Policy:    permit,
						SourceVRF: vrfNameOf(n),
					})
				}
			}
		}

		return &i, nil
	}

	switch network.NetworkType {
	case apiv2.NetworkType_NETWORK_TYPE_CHILD_SHARED:
		// reach out from private shared networks into private primary network
		i.ImportVRFs = []string{vrfNameOf(privatePrimaryNet)}
		i.ImportPrefixes = slices.Concat(prefixesOfNetwork(privatePrimaryNet, vrfNameOf(privatePrimaryNet)), prefixesOfNetwork(network, vrfNameOf(privatePrimaryNet)))

		// import destination prefixes of dmz networks from external networks
		if len(network.DestinationPrefixes) > 0 {
			for _, pfx := range network.DestinationPrefixes {
				for _, e := range externalNets {
					importExternalNet := false
					for _, epfx := range e.DestinationPrefixes {
						if pfx == epfx {
							importExternalNet = true
							i.ImportPrefixes = append(i.ImportPrefixes, importPrefix{
								Prefix:    netip.MustParsePrefix(pfx),
								Policy:    permit,
								SourceVRF: vrfNameOf(e),
							})
						}
					}
					if importExternalNet {
						i.ImportVRFs = append(i.ImportVRFs, vrfNameOf(e))
						i.ImportPrefixes = append(i.ImportPrefixes, prefixesOfNetwork(e, vrfNameOf(e))...)
					}
				}
			}
		}
	case apiv2.NetworkType_NETWORK_TYPE_EXTERNAL:
		// reach out from public into private and other public networks
		i.ImportVRFs = []string{vrfNameOf(privatePrimaryNet)}
		i.ImportPrefixes = prefixesOfNetwork(network, vrfNameOf(privatePrimaryNet))

		nets := []*apiv2.MachineNetwork{privatePrimaryNet}

		if nwutil.ContainsDefaultRoute(network.DestinationPrefixes) {
			for _, r := range privateSecondarySharedNets {
				if nwutil.ContainsDefaultRoute(r.DestinationPrefixes) {
					nets = append(nets, r)
					i.ImportVRFs = append(i.ImportVRFs, vrfNameOf(r))
				}
			}
		}

		for _, prefix := range prefixesOfNetworks(nets) {
			if isRoutedWithoutNAT(prefix.Prefix) {
				i.ImportPrefixes = append(i.ImportPrefixes, prefix)
			} else {
				i.ImportPrefixesNoExport = append(i.ImportPrefixesNoExport, prefix)
			}
		}
	}

	return &i, nil
}

// isRoutedWithoutNAT returns true for prefixes that have to be announced beyond the leaf switches, because the firewall
// does not translate their addresses. This is the case for IPv6, except for unique local addresses, which are not
// reachable from external networks.
func isRoutedWithoutNAT(prefix netip.Prefix) bool {
	return prefix.Addr().Is6() && !prefix.Addr().IsPrivate()
}

func (i *importRule) prefixLists() []ipPrefixList {
	var (
		result []ipPrefixList
		seed   = ipPrefixListSeqSeed
		afs    = []apiv2.NetworkAddressFamily{apiv2.NetworkAddressFamily_NETWORK_ADDRESS_FAMILY_V4, apiv2.NetworkAddressFamily_NETWORK_ADDRESS_FAMILY_V6}
	)

	for _, af := range afs {
		pfxList := prefixLists(i.ImportPrefixesNoExport, af, false, seed, i.TargetVRF)
		result = append(result, pfxList...)

		seed = ipPrefixListSeqSeed + len(result)
		result = append(result, prefixLists(i.ImportPrefixes, af, true, seed, i.TargetVRF)...)
	}

	return result
}

func prefixLists(
	prefixes []importPrefix,
	af apiv2.NetworkAddressFamily,
	isExported bool,
	seed int,
	vrf string,
) []ipPrefixList {
	afString := "ip"
	if af == apiv2.NetworkAddressFamily_NETWORK_ADDRESS_FAMILY_V6 {
		afString = "ipv6"
	}

	var result []ipPrefixList

	for _, p := range prefixes {
		if af == apiv2.NetworkAddressFamily_NETWORK_ADDRESS_FAMILY_V4 && !p.Prefix.Addr().Is4() {
			continue
		}

		if af == apiv2.NetworkAddressFamily_NETWORK_ADDRESS_FAMILY_V6 && !p.Prefix.Addr().Is6() {
			continue
		}

		specs := p.buildSpecs(seed)
		for _, spec := range specs {
			// self-importing prefixes is nonsense
			if vrf == p.SourceVRF {
				continue
			}
			name := p.name(vrf, isExported)

			prefixList := ipPrefixList{
				Name:          name,
				Spec:          spec,
				AddressFamily: afString,
				SourceVRF:     p.SourceVRF,
			}

			result = append(result, prefixList)
		}
		seed++
	}
	return result
}

func convertToImportPrefixes(prefixes []string, sourceVrf string) []importPrefix {
	var result []importPrefix
	for _, prefix := range prefixes {
		ipp, err := netip.ParsePrefix(prefix)
		if err != nil {
			continue
		}
		result = append(result, importPrefix{
			Prefix:    ipp,
			Policy:    permit,
			SourceVRF: sourceVrf,
		})
	}
	return result
}

func getDestinationPrefixes(networks []*apiv2.MachineNetwork) []importPrefix {
	var result []importPrefix
	for _, network := range networks {
		result = append(result, convertToImportPrefixes(network.DestinationPrefixes, vrfNameOf(network))...)
	}
	return result
}

func prefixesOfNetworks(networks []*apiv2.MachineNetwork) []importPrefix {
	var result []importPrefix
	for _, network := range networks {
		result = append(result, prefixesOfNetwork(network, vrfNameOf(network))...)
	}
	return result
}

func prefixesOfNetwork(network *apiv2.MachineNetwork, sourceVrf string) []importPrefix {
	return convertToImportPrefixes(network.Prefixes, sourceVrf)
}

func vrfNameOf(n *apiv2.MachineNetwork) string {
	return fmt.Sprintf("vrf%d", n.Vrf)
}

func vrfNamesOf(networks []*apiv2.MachineNetwork) []string {
	var result []string
	for _, n := range networks {
		result = append(result, vrfNameOf(n))
	}

	return result
}

func byName(prefixLists []ipPrefixList) map[string]ipPrefixList {
	byName := map[string]ipPrefixList{}
	for _, prefixList := range prefixLists {
		if _, isPresent := byName[prefixList.Name]; isPresent {
			continue
		}

		byName[prefixList.Name] = prefixList
	}

	return byName
}

func (i *importRule) routeMaps() []routeMap {
	var result []routeMap

	order := routeMapOrderSeed
	byName := byName(i.prefixLists())

	names := []string{}
	for n := range byName {
		names = append(names, n)
	}
	sort.Sort(sort.Reverse(sort.StringSlice(names)))

	for _, n := range names {
		prefixList := byName[n]

		matchVrf := fmt.Sprintf("match source-vrf %s", prefixList.SourceVRF)
		matchPfxList := fmt.Sprintf("match %s address prefix-list %s", prefixList.AddressFamily, n)
		entries := []string{matchVrf, matchPfxList}
		if strings.HasSuffix(n, ipPrefixListNoExportSuffix) {
			entries = append(entries, "set community additive no-export")
		}

		routeMap := routeMap{
			Name:    routeMapName(i.TargetVRF),
			Policy:  permit,
			Order:   order,
			Entries: entries,
		}
		order += routeMapOrderSeed

		result = append(result, routeMap)
	}

	routeMap := routeMap{
		Name:   routeMapName(i.TargetVRF),
		Policy: deny,
		Order:  order,
	}

	result = append(result, routeMap)

	return result
}

// distanceRouteMap returns the route-map for the routes that a firewall announces to the EVPN.
//
// It is applied at the export of a VRF such that it covers the routes that were imported from other VRFs and
// the connected ones (e.g. IPs for SNAT). The route-map is also required for the shortest distance: if it was
// only referenced on demand, changing the distance would withdraw all routes for a moment.
func distanceRouteMap(asn int64, distance uint8) routeMap {
	rm := routeMap{
		Name:   distanceRouteMapName,
		Policy: permit,
		Order:  routeMapOrderSeed,
	}

	if distance > 0 {
		asns := slices.Repeat([]string{fmt.Sprintf("%d", asn)}, int(distance))
		rm.Entries = append(rm.Entries, "set as-path prepend "+strings.Join(asns, " "))
	}

	return rm
}

func routeMapName(vrfName string) string {
	return vrfName + "-import-map"
}

func (i *importPrefix) buildSpecs(seq int) []string {
	var (
		result []string
		spec   string
	)

	if i.Prefix.Bits() == 0 {
		spec = fmt.Sprintf("%s %s", i.Policy, i.Prefix)
	} else {
		spec = fmt.Sprintf("seq %d %s %s le %d", seq, i.Policy, i.Prefix, i.Prefix.Addr().BitLen())
	}

	result = append(result, spec)
	return result
}

func (i *importPrefix) name(targetVrf string, isExported bool) string {
	suffix := ""

	if i.Prefix.Addr().Is6() {
		suffix = "-ipv6"
	}
	if !isExported {
		suffix += ipPrefixListNoExportSuffix
	}

	return fmt.Sprintf("%s-import-from-%s%s", targetVrf, i.SourceVRF, suffix)
}
