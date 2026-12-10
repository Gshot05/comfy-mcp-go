//go:build !windows && !darwin && !linux

package gpu

import (
	"fmt"
	"os"
	"runtime"
)

func tryLockFile(_ *os.File) error {
	return fmt.Errorf("GPU file locking is unsupported on %s", runtime.GOOS)
}

func unlockFile(_ *os.File) error {
	return nil
}
