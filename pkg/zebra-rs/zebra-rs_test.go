package zebrars

import (
	"embed"
	"flag"
	"log/slog"
	"os"
	"path"
	"testing"

	"github.com/google/go-cmp/cmp"
	apiv2 "github.com/metal-stack/api/go/metalstack/api/v2"
	"github.com/metal-stack/os-installer/pkg/network"
	"github.com/metal-stack/os-installer/pkg/test"
	"github.com/spf13/afero"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var (
	//go:embed test
	expectedFiles embed.FS

	update = flag.Bool("update", false, "update golden files in test/")

	machineAllocation = &apiv2.MachineAllocation{
		Hostname:       "machine",
		Project:        "project-a",
		AllocationType: apiv2.MachineAllocationType_MACHINE_ALLOCATION_TYPE_MACHINE,
		Networks: []*apiv2.MachineNetwork{
			{
				Network:     "379d294d-22e8-4aed-82e1-62c6c2f08d6a",
				Project:     new("project-a"),
				NetworkType: apiv2.NetworkType_NETWORK_TYPE_CHILD,
				Prefixes:    []string{"10.0.16.0/22"},
				Ips:         []string{"10.0.17.2"},
				Vrf:         3981,
				Asn:         4200003073,
			},
			{
				Network:             "internet",
				NetworkType:         apiv2.NetworkType_NETWORK_TYPE_EXTERNAL,
				Ips:                 []string{"185.1.2.3"},
				Prefixes:            []string{"185.1.2.0/24", "185.27.0.0/22"},
				DestinationPrefixes: []string{"0.0.0.0/0"},
				Vrf:                 104009,
				Asn:                 4200003073,
				NatType:             apiv2.NATType_NAT_TYPE_IPV4_MASQUERADE,
			},
			{
				Network:             "mpls",
				NetworkType:         apiv2.NetworkType_NETWORK_TYPE_EXTERNAL,
				Prefixes:            []string{"100.127.129.0/24"},
				Ips:                 []string{"100.127.129.1"},
				DestinationPrefixes: []string{"100.127.1.0/24"},
				Vrf:                 104010,
				Asn:                 4200003073,
				NatType:             apiv2.NATType_NAT_TYPE_IPV4_MASQUERADE,
			},
		},
	}

	machineIPv6Allocation = &apiv2.MachineAllocation{
		Hostname:       "machine",
		Project:        "project-a",
		AllocationType: apiv2.MachineAllocationType_MACHINE_ALLOCATION_TYPE_MACHINE,
		Networks: []*apiv2.MachineNetwork{
			{
				Network:     "379d294d-22e8-4aed-82e1-62c6c2f08d6a",
				Project:     new("project-a"),
				NetworkType: apiv2.NetworkType_NETWORK_TYPE_CHILD,
				Prefixes:    []string{"2002::/64"},
				Ips:         []string{"2002::1"},
				Vrf:         3981,
				Asn:         4200003073,
			},
		},
	}
)

func TestRender(t *testing.T) {
	tests := []struct {
		name         string
		allocation   *apiv2.MachineAllocation
		wantFilePath string
		wantErr      error
	}{
		{
			name:         "render machine",
			allocation:   machineAllocation,
			wantFilePath: "zebra-rs.conf.machine",
		},
		{
			name:         "render machine with ipv6 primary network",
			allocation:   machineIPv6Allocation,
			wantFilePath: "zebra-rs.conf.machine_ipv6",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := afero.Afero{Fs: afero.NewMemMapFs()}

			_, gotErr := Render(t.Context(), &Config{
				Log:      slog.Default(),
				fs:       fs,
				Network:  network.New(tt.allocation),
				Validate: false,
			})

			if diff := cmp.Diff(tt.wantErr, gotErr, test.ErrorStringComparer()); diff != "" {
				t.Errorf("error diff (+got -want):\n%s", diff)
			}

			if tt.wantErr != nil {
				return
			}

			content, err := fs.ReadFile(zebraRsConfigPath)
			require.NoError(t, err)

			if *update {
				require.NoError(t, os.WriteFile(path.Join("test", tt.wantFilePath), content, 0o600))
				return
			}

			assert.Equal(t, mustReadExpected(tt.wantFilePath), string(content))
		})
	}
}

func mustReadExpected(name string) string {
	content, err := expectedFiles.ReadFile(path.Join("test", name))
	if err != nil {
		panic(err)
	}

	return string(content)
}
