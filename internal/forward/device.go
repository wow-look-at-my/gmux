// device.go opens the tun or tap device of a tunnel.

package forward

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// device gives and takes one packet or frame in each call. A packet has no header before it.
type device interface {
	io.ReadWriteCloser
}

// openDevice opens the device of a unit, or one of the system's choice. A test puts another in its place.
var openDevice = func(mode, unit uint32) (device, string, error) {
	if onDarwin {
		return openNode("/dev", mode, unit)
	}
	return openTun(mode, unit)
}

// openTun opens a device of Linux.
func openTun(mode, unit uint32) (device, string, error) {
	const path = "/dev/net/tun"
	prefix, flags := "tun", uint16(unix.IFF_TUN)
	if mode == modeEthernet {
		prefix, flags = "tap", unix.IFF_TAP
	}
	name := ""
	if unit != anyUnit {
		name = fmt.Sprintf("%s%d", prefix, unit)
	}
	request, err := unix.NewIfreq(name)
	if err != nil {
		return nil, "", fmt.Errorf("tunnel unit %d: %w", unit, err)
	}
	request.SetUint16(flags | unix.IFF_NO_PI)
	fd, err := unix.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if err != nil {
		return nil, "", &os.PathError{Op: "open", Path: path, Err: err}
	}
	if err := unix.IoctlIfreq(fd, unix.TUNSETIFF, request); err != nil {
		unix.Close(fd)
		return nil, "", fmt.Errorf("open tunnel device %s: %w", name, err)
	}
	return os.NewFile(uintptr(fd), path), request.Name(), nil
}

// version is the IP version of a packet.
func version(packet []byte) byte {
	if len(packet) == 0 {
		return 0
	}
	return packet[0] >> 4
}

// unitName reads one side of TunnelDevice.
func unitName(text string) (uint32, error) {
	if strings.EqualFold(text, "any") {
		return anyUnit, nil
	}
	unit, err := strconv.ParseUint(text, 10, 32)
	if err != nil || unit > anyUnit-2 {
		return 0, fmt.Errorf("%q is not a tunnel device", text)
	}
	return uint32(unit), nil
}
