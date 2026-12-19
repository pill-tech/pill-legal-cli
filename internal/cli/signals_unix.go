//go:build !windows

package cli

import (
	"os"
	"syscall"
)

// stopSignals cancel the run so no rate-limit state is left mid-update.
func stopSignals() []os.Signal { return []os.Signal{os.Interrupt, syscall.SIGTERM, syscall.SIGHUP} }
