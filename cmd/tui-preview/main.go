// Command tui-preview runs the Virtual Private Node TUI locally with mock
// data for interactive design and UX testing without a VPS or vpnd daemon.
//
// Usage:
//
//	go run ./cmd/tui-preview
//	go run ./cmd/tui-preview -warnings
//	go run ./cmd/tui-preview -light -monero-disabled
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/virtpriv/node/internal/tui"
)

func main() {
	light := flag.Bool("light", false, "start in light theme")
	moneroDisabled := flag.Bool("monero-disabled", false, "preview Monero add-on in Not enabled state")
	warnings := flag.Bool("warnings", false, "include sample Promises warning, reboot notice, and update badge")
	flag.Parse()

	err := tui.RunPreview(tui.PreviewOptions{
		Light:          *light,
		MoneroDisabled: *moneroDisabled,
		WithWarnings:   *warnings,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "tui-preview: %v\n", err)
		os.Exit(1)
	}
}
