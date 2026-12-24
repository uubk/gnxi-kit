//go:build !darwin && !linux

package session

import (
	"errors"
	"io"
)

var speeds = map[int]uint32{DefaultBaud: 0}

// OpenSerial opens the serial device of port; only macOS and Linux have it.
func OpenSerial(Serial) (io.ReadWriteCloser, error) {
	return nil, errors.New("serial devices are supported on macOS and Linux only")
}
