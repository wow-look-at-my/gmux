// utun.go opens the tunnel interface that macOS has of its own. It carries packets and no ethernet frames.

package forward

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The numbers of Apple for a kernel control, which a utun interface is.
const (
	appleSystem      = 32
	appleControl     = 2
	appleCTLIOCGINFO = 0xc0644e03
	appleUtunName    = 2
	appleInet6       = 30
)

// openMac opens a device of a driver in dir, as ssh does there. A Mac with no such driver gives a utun interface.
func openMac(dir string, mode, unit uint32) (device, string, error) {
	dev, name, err := openNode(dir, mode, unit)
	if mode == modeEthernet || !errors.Is(err, fs.ErrNotExist) {
		return dev, name, err
	}
	return openUtun(unit)
}

// utun is a device of macOS. It has the address family before each packet.
type utun struct {
	*os.File
	in []byte
}

// openUtun is a variable, so that a test can put another in its place.
var openUtun = func(unit uint32) (device, string, error) {
	fd, err := unix.Socket(appleSystem, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC|unix.SOCK_NONBLOCK, appleControl)
	if err != nil {
		return nil, "", fmt.Errorf("open a utun interface: %w", err)
	}
	name, err := attachUtun(fd, unit)
	if err == nil {
		err = raise(name)
	}
	if err != nil {
		unix.Close(fd)
		if errors.Is(err, unix.EPERM) {
			err = fmt.Errorf("macOS lets only root make one: %w", err)
		}
		return nil, "", fmt.Errorf("open a utun interface: %w", err)
	}
	return &utun{os.NewFile(uintptr(fd), name), make([]byte, maxPacket+4)}, name, nil
}

// attachUtun makes the interface of a control socket, and returns its name.
func attachUtun(fd int, unit uint32) (string, error) {
	var info struct {
		id   uint32
		name [96]byte
	}
	copy(info.name[:], "com.apple.net.utun_control")
	if _, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), appleCTLIOCGINFO, uintptr(unsafe.Pointer(&info))); errno != 0 {
		return "", errno
	}
	address := utunAddress(info.id, unit)
	if _, _, errno := unix.Syscall(unix.SYS_CONNECT, uintptr(fd), uintptr(unsafe.Pointer(&address)), unsafe.Sizeof(address)); errno != 0 {
		return "", errno
	}
	var name [unix.IFNAMSIZ]byte
	size := uint32(len(name))
	if _, _, errno := unix.Syscall6(unix.SYS_GETSOCKOPT, uintptr(fd), appleControl, appleUtunName,
		uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&size)), 0); errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(name[:]), nil
}

// utunAddress is a struct sockaddr_ctl after a family as Linux writes one, which the Go runtime gives Apple's form. Its
// unit is one more than the number of the interface. Zero is any.
func utunAddress(id, unit uint32) (address [32]byte) {
	binary.NativeEndian.PutUint16(address[0:], appleSystem)
	binary.NativeEndian.PutUint16(address[2:], appleControl)
	binary.NativeEndian.PutUint32(address[4:], id)
	if unit != anyUnit {
		binary.NativeEndian.PutUint32(address[8:], unit+1)
	}
	return address
}

func (u *utun) Read(b []byte) (int, error) {
	n, err := u.File.Read(u.in)
	if err != nil {
		return 0, err
	}
	return copy(b, u.in[min(n, 4):n]), nil
}

func (u *utun) Write(packet []byte) (int, error) {
	family := uint32(unix.AF_INET)
	if version(packet) == 6 {
		family = appleInet6
	}
	if _, err := u.File.Write(append(binary.BigEndian.AppendUint32(nil, family), packet...)); err != nil {
		return 0, err
	}
	return len(packet), nil
}
