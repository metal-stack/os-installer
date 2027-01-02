{{- $ASN := .ASN -}}
{{- $RouterId := .RouterID -}}
# {{ .Comment }}
frr version {{ .FRRVersion }}
frr defaults datacenter
hostname {{ .Hostname }}
allow-reserved-ranges
!
log syslog debugging
debug bgp updates
debug bgp nht
debug bgp update-groups
debug bgp zebra
!
interface lan0
 ipv6 nd ra-interval 6
 no ipv6 nd suppress-ra
!
interface lan1
 ipv6 nd ra-interval 6
 no ipv6 nd suppress-ra
!
no zebra nexthop kernel enable
!
router bgp {{ .ASN }}
 bgp router-id {{ .RouterID }}
 bgp bestpath as-path multipath-relax
{{- /*
  Use both leaf switches, even if one of them announces a longer path, e.g. because a firewall lost one of its links.
  Otherwise, the traffic moves to a single port, and Linux drops the masqueraded connections of pods that used the other one.
  This requires the weight in the route-map local-in, see below.
*/}}
 bgp bestpath as-path ignore
 neighbor TOR peer-group
 neighbor TOR remote-as external
 neighbor TOR timers 2 8
 neighbor lan0 interface peer-group TOR
 neighbor lan1 interface peer-group TOR
 neighbor LOCAL peer-group
 neighbor LOCAL remote-as internal
 neighbor LOCAL timers 2 8
 neighbor LOCAL route-map local-in in
 bgp listen range 0.0.0.0/0 peer-group LOCAL
 !
 address-family ipv4 unicast
  redistribute connected
  redistribute kernel
  neighbor TOR route-map only-self-out out
 exit-address-family
 !
 address-family ipv6 unicast
  redistribute connected
  redistribute kernel
  neighbor TOR route-map only-self-out out
  neighbor TOR activate
 exit-address-family
!
bgp as-path access-list SELF permit ^$
!
{{- /*
  Prefer the routes of local speakers, e.g. for service IPs. As the path length is ignored, the machine would otherwise
  select the route of another machine for the same IP and stop announcing its own one.
*/}}
route-map local-in permit 10
  set weight 32768
!
route-map only-self-out permit 10
 match as-path SELF
!
route-map only-self-out deny 99
!
