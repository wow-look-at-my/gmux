// device.go opens the tun or tap device of a tunnel.

package forward

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// device gives and takes one packet or frame in each call. A packet has no header before it.
type device interface {
	io.ReadWriteCloser
}

// openDevice opens the device of a unit, or one of the system's choice. A test puts another in its place.
var openDevice = func(mode, unit uint32) (device, string, error) {
	if onDarwin {
		return openUtun(mode, unit)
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

const (
	appleSystem      = 32
	appleControl     = 2
	appleCTLIOCGINFO = 0xc0644e03
	appleUtunName    = 2
	appleInet6       = 30
)

// utun is a device of macOS. It has the address family before each packet.
type utun struct {
	*os.File
	in []byte
}

// openUtun opens a device of macOS, which has none for ethernet.
func openUtun(mode, unit uint32) (device, string, error) {
	if mode == modeEthernet {
		return nil, "", errors.New("macOS has no ethernet tunnel device")
	}
	fd, err := unix.Socket(appleSystem, unix.SOCK_DGRAM, appleControl)
	if err != nil {
		return nil, "", fmt.Errorf("open a utun device: %w", err)
	}
	unix.CloseOnExec(fd)
	name, err := attachUtun(fd, unit)
	if err == nil {
		err = unix.SetNonblock(fd, true)
	}
	if err != nil {
		unix.Close(fd)
		return nil, "", fmt.Errorf("open a utun device: %w", err)
	}
	return &utun{os.NewFile(uintptr(fd), name), make([]byte, maxPacket+4)}, name, nil
}

// attachUtun makes the interface of a control socket and returns its name.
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
	var name [16]byte
	size := uint32(len(name))
	if _, _, errno := unix.Syscall6(unix.SYS_GETSOCKOPT, uintptr(fd), appleControl, appleUtunName,
		uintptr(unsafe.Pointer(&name)), uintptr(unsafe.Pointer(&size)), 0); errno != 0 {
		return "", errno
	}
	return unix.ByteSliceToString(name[:]), nil
}

// utunAddress is a struct sockaddr_ctl. Its unit is one more than the number of the interface, and a value of zero is any.
func utunAddress(id, unit uint32) [32]byte {
	var address [32]byte
	address[0], address[1] = byte(len(address)), appleSystem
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
