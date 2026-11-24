//go:build !darwin || ios

package resourcediag

import "os"

func execLimitedTool([]string, ToolLimits, *os.File) error {
	return errSamplerUnavailable
}
