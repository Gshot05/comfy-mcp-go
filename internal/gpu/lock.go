package gpu

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const DefaultLockID = "default"

var ErrBusy = errors.New("generator is busy")

var lockIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type Lock struct {
	path string
}

func UserLockDir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve GPU lock directory: %w", err)
	}
	return filepath.Join(base, "comfy-mcp-go", "locks"), nil
}

func NewLock(directory, id string) (*Lock, error) {
	if !lockIDPattern.MatchString(id) {
		return nil, fmt.Errorf("invalid GPU lock ID %q: use 1 to 64 ASCII letters, digits, underscores, or hyphens", id)
	}
	if !filepath.IsAbs(directory) {
		return nil, errors.New("GPU lock directory must be absolute")
	}
	return &Lock{path: filepath.Join(directory, "gpu-"+strings.ToLower(id)+".lock")}, nil
}

func (lock *Lock) TryAcquire() (func() error, error) {
	if err := os.MkdirAll(filepath.Dir(lock.path), 0o700); err != nil {
		return nil, fmt.Errorf("create GPU lock directory: %w", err)
	}
	file, err := os.OpenFile(lock.path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open GPU lock file: %w", err)
	}
	if err := tryLockFile(file); err != nil {
		file.Close()
		if errors.Is(err, ErrBusy) {
			return nil, ErrBusy
		}
		return nil, fmt.Errorf("acquire GPU lock: %w", err)
	}
	return func() error {
		return errors.Join(unlockFile(file), file.Close())
	}, nil
}
