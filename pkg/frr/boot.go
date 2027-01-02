package frr

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/spf13/afero"

	renderer "github.com/metal-stack/os-installer/pkg/template-renderer"

	_ "embed"
)

// FRRBootDropInPath is the path of the systemd drop-in, see WriteBootDropIn
const FRRBootDropInPath = "/etc/systemd/system/frr.service.d/10-distance.conf"

//go:embed frr.boot.conf.tpl
var bootDropInTemplateString string

// WriteBootDropIn writes a systemd drop-in that resets the FRR configuration to the one with the longest distance
// when the service starts. It does nothing as long as there is no boot configuration (see Config.WriteBootConfig).
// Reloads of the service are not affected. If the drop-in has changed, systemd has to reload its units.
//
// This must only be called by a controller that configures the actual distance whenever the service was started.
// A controller that does not know distances would keep the longest one and reload the service again and again.
func WriteBootDropIn(ctx context.Context, log *slog.Logger, fs afero.Fs) (changed bool, err error) {
	r, err := renderer.New(&renderer.Config{
		Log:            log,
		TemplateString: bootDropInTemplateString,
		Data: map[string]string{
			"Comment":    comment,
			"BootConfig": frrBootConfigPath,
			"Config":     frrConfigPath,
		},
		Fs: fs,
	})
	if err != nil {
		return false, err
	}

	if fs == nil {
		fs = afero.NewOsFs()
	}

	if err := fs.MkdirAll("/etc/systemd/system/frr.service.d", 0755); err != nil {
		return false, fmt.Errorf("unable to create drop-in directory: %w", err)
	}

	return r.Render(ctx, FRRBootDropInPath)
}
