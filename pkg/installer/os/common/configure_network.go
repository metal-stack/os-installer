package oscommon

import (
	"context"
	"fmt"
	"strings"

	"github.com/metal-stack/os-installer/pkg/frr"
	"github.com/metal-stack/os-installer/pkg/interfaces"
	"github.com/metal-stack/os-installer/pkg/nftables"
)

// firewallControllerSeedKubeconfig is part of the userdata of firewalls managed by the firewall-controller-manager
const firewallControllerSeedKubeconfig = "/etc/firewall-controller/.seed-kubeconfig"

func (d *CommonTasks) ConfigureNetwork(ctx context.Context) error {
	if err := interfaces.ConfigureInterfaces(ctx, &interfaces.Config{
		Log:     d.log,
		Network: d.network,
		Nics:    d.details.Nics,
	}); err != nil {
		return fmt.Errorf("error configuring interfaces: %w", err)
	}

	frrConfig := &frr.Config{
		Log:      d.log,
		Reload:   false,
		Validate: true,
		Network:  d.network,
	}

	if d.hasFirewallController() {
		// other firewalls may already carry traffic, so the firewall must not attract any
		// until the firewall-controller has configured the rules and the actual distance
		frrConfig.Distance = frr.LongestDistance
		frrConfig.WriteBootConfig = true

		if err := frr.WriteBootDropIn(ctx, d.log, d.fs); err != nil {
			return fmt.Errorf("unable to write frr drop-in: %w", err)
		}
	}

	if _, err := frr.Render(ctx, frrConfig); err != nil {
		return fmt.Errorf("unable to render frr config: %w", err)
	}

	if d.network.IsMachine() {
		return nil
	}

	if _, err := nftables.Render(ctx, &nftables.Config{
		Log:            d.log,
		Reload:         false,
		Validate:       true,
		Network:        d.network,
		EnableDNSProxy: false,
		ForwardPolicy:  nftables.ForwardPolicyDrop,
	}); err != nil {
		return fmt.Errorf("unable to render nftables config: %w", err)
	}

	return nil
}

// hasFirewallController returns true if the userdata connects the firewall to a firewall-controller-manager.
func (d *CommonTasks) hasFirewallController() bool {
	if d.network.IsMachine() || !d.fileExists(UserdataPath) {
		return false
	}

	content, err := d.fs.ReadFile(UserdataPath)
	if err != nil {
		d.log.Error("unable to read userdata, assuming that there is no firewall-controller", "error", err)
		return false
	}

	return strings.Contains(string(content), firewallControllerSeedKubeconfig)
}
