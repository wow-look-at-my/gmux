// node.go opens the tunnel devices that a driver of macOS puts in /dev, as ssh does there. macOS has no such driver of
// its own.

package forward

import (
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// lastNode is the first unit that is tried when the config names none.
	lastNode = 100

	appleSIOCGIFFLAGS = 0xc0206911
	appleSIOCSIFFLAGS = 0x80206910
)

// openNode opens the device of a unit in dir, or the last one that is free, and brings its interface up.
func openNode(dir string, mode, unit uint32) (device, string, error) {
	base := "tun"
	if mode == modeEthernet {
		base = "tap"
	}
	first, last := unit, unit
	if unit == anyUnit {
		first, last = 0, lastNode
	}
	for n := last; ; n-- {
		name := fmt.Sprintf("%s%d", base, n)
		file, err := os.OpenFile(filepath.Join(dir, name), os.O_RDWR, 0)
		if err != nil && n > first {
			continue
		}
		if err != nil {
			return nil, "", fmt.Errorf("open a tunnel device: %w", err)
		}
		if err := raise(name); err != nil {
			file.Close()
			return nil, "", fmt.Errorf("bring up %s: %w", name, err)
		}
		return file, name, nil
	}
}

// raise brings an interface up. A test puts another in its place.
var raise = func(name string) error {
	fd, err := unix.Socket(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	// This is a struct ifreq of Apple: the name, and then the flags.
	var request [32]byte
	copy(request[:unix.IFNAMSIZ-1], name)
	call := func(number uintptr) error {
		if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), number, uintptr(unsafe.Pointer(&request))); errno != 0 {
			return errno
		}
		return nil
	}
	if err := call(appleSIOCGIFFLAGS); err != nil {
		return err
	}
	flags := binary.NativeEndian.Uint16(request[unix.IFNAMSIZ:])
	if flags&unix.IFF_UP != 0 {
		return nil
	}
	binary.NativeEndian.PutUint16(request[unix.IFNAMSIZ:], flags|unix.IFF_UP)
	return call(appleSIOCSIFFLAGS)
}
