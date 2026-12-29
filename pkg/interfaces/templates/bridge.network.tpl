# {{ .Comment }}
[Match]
Name=bridge

[Network]
IPv6AcceptRA=no
{{- range .EVPNIfaces }}
VLAN=vlan{{ .VrfID }}
{{- end }}
{{- range .EVPNIfaces }}

[BridgeVLAN]
VLAN={{ .VlanID }}
{{- end }}
