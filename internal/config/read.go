package config

import (
	"context"
	"fmt"
	"io"
	"os"
	"syscall"
)

// maxConfigBytes bounds a configuration file read on startup and reload.
const maxConfigBytes = 1 << 20

// readConfig reads a bounded regular file, checking ctx between chunks. The
// descriptor is opened nonblocking and re-checked after opening so a path that
// was swapped to a FIFO cannot hang the caller, and a rename or symlink race
// cannot bypass the regular-file check.
func readConfig(ctx context.Context, path string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	stat, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() {
		return nil, fmt.Errorf("configuration must be a regular file")
	}
	if stat.Size() > maxConfigBytes {
		return nil, fmt.Errorf("configuration exceeds 1 MiB")
	}

	data := make([]byte, 0, stat.Size())
	chunk := make([]byte, 32<<10)

	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		n, err := f.Read(chunk)
		if len(data)+n > maxConfigBytes {
			return nil, fmt.Errorf("configuration exceeds 1 MiB")
		}
		data = append(data, chunk[:n]...)

		if err == io.EOF {
			return data, nil
		}
		if err != nil {
			return nil, err
		}
	}
}
