//go:build darwin || linux

package session

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sys/unix"
)

// speeds are the speeds as termios names them.
var speeds = map[int]uint32{
	1200: unix.B1200, 2400: unix.B2400, 4800: unix.B4800, 9600: unix.B9600,
	19200: unix.B19200, 38400: unix.B38400, 57600: unix.B57600, 115200: unix.B115200,
}

const (
	// readTenths is how long a read waits for input, in tenths of a second
	// (VTIME), before it returns without any: Close ends a read within it.
	readTenths = 1
	// A read that returns without input sooner than hungUp, emptyReads
	// times in a row, is one of a device that is gone.
	hungUp     = 10 * time.Millisecond
	emptyReads = 5
)

// OpenSerial opens the serial device of port and returns it as a stream
// for New, with Options.Console set. It leaves the speed of the switch as
// it is.
func OpenSerial(port Serial) (io.ReadWriteCloser, error) {
	baud := cmp.Or(port.Baud, DefaultBaud)
	speed, ok := speeds[baud]
	if !ok {
		return nil, fmt.Errorf("serial %s: %w", port.Device, CheckBaud(baud))
	}
	// Non-blocking, so that the open does not wait for a carrier signal,
	// which a console cable does not carry.
	fd, err := unix.Open(port.Device, unix.O_RDWR|unix.O_NOCTTY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("serial %s: %w", port.Device, err)
	}
	if err := configure(fd, speed); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("serial %s: %w", port.Device, err)
	}
	return &serialPort{fd: fd, name: port.Device}, nil
}

// configure makes fd a raw line at speed, 8N1 without flow control, whose
// reads wait readTenths for input. It takes the device for itself: a lock
// keeps a second session of these tools off it, and the exclusive mode of
// the terminal the open of any other program, where the system heeds it.
func configure(fd int, speed uint32) error {
	if err := unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); errors.Is(err, unix.EWOULDBLOCK) {
		return errors.New("in use by another session")
	}
	t, err := unix.IoctlGetTermios(fd, ioctlGetTermios)
	if err != nil {
		return fmt.Errorf("not a terminal device: %w", err)
	}
	if err := unix.IoctlSetInt(fd, unix.TIOCEXCL, 0); err != nil {
		return fmt.Errorf("exclusive use: %w", err)
	}
	t.Iflag = unix.IGNBRK
	t.Oflag = 0
	t.Lflag = 0
	t.Cflag &^= unix.CSIZE | unix.PARENB | unix.PARODD | unix.CSTOPB | unix.CRTSCTS | unix.HUPCL
	t.Cflag |= unix.CS8 | unix.CREAD | unix.CLOCAL
	t.Cc[unix.VMIN] = 0
	t.Cc[unix.VTIME] = readTenths
	setSpeed(t, speed)
	err = unix.IoctlSetTermios(fd, ioctlSetTermios, t)
	if err == nil {
		// Blocking from here on: the reads wait as VTIME says.
		err = unix.SetNonblock(fd, false)
	}
	if err != nil {
		_ = unix.IoctlSetInt(fd, unix.TIOCNXCL, 0)
		return fmt.Errorf("line settings: %w", err)
	}
	return nil
}

// serialPort is an open serial device.
type serialPort struct {
	fd   int
	name string
	// mu is held for reading by a call that uses fd, and for writing to
	// close it.
	mu     sync.RWMutex
	closed atomic.Bool
}

func (p *serialPort) Read(b []byte) (int, error) {
	empty := 0
	for {
		start := time.Now()
		n, err := p.use(func() (int, error) { return unix.Read(p.fd, b) })
		switch {
		case errors.Is(err, unix.EINTR), errors.Is(err, unix.EAGAIN):
		case err != nil:
			return 0, fmt.Errorf("serial %s: read: %w", p.name, err)
		case n > 0:
			return n, nil
		case time.Since(start) >= hungUp:
			empty = 0
		default:
			if empty++; empty == emptyReads {
				return 0, fmt.Errorf("serial %s: %w", p.name, io.EOF)
			}
		}
	}
}

func (p *serialPort) Write(b []byte) (int, error) {
	done := 0
	for done < len(b) {
		n, err := p.use(func() (int, error) { return unix.Write(p.fd, b[done:]) })
		switch {
		case errors.Is(err, unix.EINTR), errors.Is(err, unix.EAGAIN):
		case err != nil:
			return done, fmt.Errorf("serial %s: write: %w", p.name, err)
		}
		done += max(n, 0)
	}
	return done, nil
}

// use runs a call on the device unless it is closed.
func (p *serialPort) use(call func() (int, error)) (int, error) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed.Load() {
		return 0, os.ErrClosed
	}
	return call()
}

// Close closes the device; a read in progress ends within readTenths.
func (p *serialPort) Close() error {
	if p.closed.Swap(true) {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	_ = unix.IoctlSetInt(p.fd, unix.TIOCNXCL, 0)
	return unix.Close(p.fd)
}
