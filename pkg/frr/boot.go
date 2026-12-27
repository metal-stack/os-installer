package frr

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/spf13/afero"

	renderer "github.com/metal-stack/os-installer/pkg/template-renderer"

	_ "embed"
)

const frrBootDropInPath = "/etc/systemd/system/frr.service.d/10-distance.conf"

//go:embed frr.boot.conf.tpl
var bootDropInTemplateString string

// WriteBootDropIn writes a systemd drop-in that resets the FRR configuration to the one with the longest distance
// when the service starts. It does nothing as long as there is no boot configuration (see Config.WriteBootConfig).
// Reloads of the service are not affected.
func WriteBootDropIn(ctx context.Context, log *slog.Logger, fs afero.Fs) error {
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
		return err
	}

	if fs == nil {
		fs = afero.NewOsFs()
	}

	if err := fs.MkdirAll("/etc/systemd/system/frr.service.d", 0755); err != nil {
		return fmt.Errorf("unable to create drop-in directory: %w", err)
	}

	_, err = r.Render(ctx, frrBootDropInPath)

	return err
}
