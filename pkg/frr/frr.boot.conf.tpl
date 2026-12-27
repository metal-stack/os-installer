# {{ .Comment }}
[Service]
ExecStartPre=-/usr/bin/cp {{ .BootConfig }} {{ .Config }}
