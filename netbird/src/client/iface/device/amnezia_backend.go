package device

import (
	"os"
	"runtime"
)

// AmneziaKernelEnabled reports whether the daemon was asked to use the Linux module.
func AmneziaKernelEnabled() bool {
	return runtime.GOOS == "linux" && os.Getenv("NB_AWG_KERNEL") == "true"
}
