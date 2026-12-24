package session

import (
	"fmt"
	"maps"
	"slices"
)

// DefaultBaud is the speed of the console of an ICX as shipped.
const DefaultBaud = 9600

// Serial says how to reach the console of a switch through a serial device.
type Serial struct {
	// Device is the path of the device, as "/dev/ttyUSB0" or
	// "/dev/cu.usbserial-1420".
	Device string
	// Baud is the speed, DefaultBaud when zero. The line runs with 8 data
	// bits, no parity, one stop bit and no flow control.
	Baud int
}

// bauds are the speeds a serial device can be opened at.
func bauds() []int { return slices.Sorted(maps.Keys(speeds)) }

// CheckBaud refuses a speed OpenSerial does not take.
func CheckBaud(baud int) error {
	if _, ok := speeds[baud]; !ok {
		return fmt.Errorf("%d baud is not one of %v", baud, bauds())
	}
	return nil
}
