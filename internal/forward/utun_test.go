package forward

import (
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

func TestAMacWithNoDriverGivesAUtunInterface(t *testing.T) {
	t.Serial("openUtun and raise are package variables, and any other test that opens a device calls them")
	realOpen, realRaise := openUtun, raise
	t.Cleanup(func() { openUtun, raise = realOpen, realRaise })
	raise = func(string) error { return nil }
	var asked []uint32
	openUtun = func(unit uint32) (device, string, error) {
		asked = append(asked, unit)
		return &wires{closed: make(chan struct{})}, "utun9", nil
	}
	dir := t.TempDir()
	for _, unit := range []uint32{9, anyUnit} {
		dev, name, err := openMac(dir, modePoint, unit)
		require.NoError(t, err)
		assert.Equal(t, "utun9", name)
		dev.Close()
	}
	assert.Equal(t, []uint32{9, anyUnit}, asked)
	_, _, err := openMac(dir, modeEthernet, 0)
	assert.ErrorIs(t, err, os.ErrNotExist, "a utun interface carries no ethernet")

	// A driver comes first, as it is the one that ssh uses.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "tun0"), nil, 0o600))
	dev, name, err := openMac(dir, modePoint, 0)
	require.NoError(t, err)
	assert.Equal(t, "tun0", name)
	dev.Close()
	assert.Len(t, asked, 2)
}

// This asks the real system. Only root on a Mac gets an interface.
func TestAUtunInterfaceComesUpOrSaysWhyNot(t *testing.T) {
	dev, name, err := openUtun(anyUnit)
	if err != nil {
		assert.ErrorContains(t, err, "open a utun interface")
		return
	}
	defer dev.Close()
	assert.True(t, onDarwin)
	assert.Contains(t, name, "utun")
}

func TestTheAddressOfAUtunNamesItsUnit(t *testing.T) {
	address := utunAddress(5, 7)
	want := make([]byte, 32)
	binary.NativeEndian.PutUint16(want[0:], 32)
	binary.NativeEndian.PutUint16(want[2:], 2)
	binary.NativeEndian.PutUint32(want[4:], 5)
	binary.NativeEndian.PutUint32(want[8:], 8)
	assert.Equal(t, want, address[:])
	address = utunAddress(5, anyUnit)
	assert.Zero(t, binary.NativeEndian.Uint32(address[8:]))
	_, err := attachUtun(-1, 0)
	assert.ErrorIs(t, err, unix.EBADF)
}

func TestAUtunHasTheFamilyOfAppleBeforeEachPacket(t *testing.T) {
	read, written, err := os.Pipe()
	require.NoError(t, err)
	defer read.Close()
	out, in := &utun{File: written}, &utun{File: read, in: make([]byte, 100)}
	for family, packet := range map[uint32][]byte{2: packet4("four"), 30: packet6("six")} {
		n, err := out.Write(packet)
		require.NoError(t, err)
		assert.Equal(t, len(packet), n)
		raw := make([]byte, 4+len(packet))
		_, err = io.ReadFull(read, raw)
		require.NoError(t, err)
		assert.Equal(t, withFamily(family, packet), raw)
		_, err = written.Write(raw)
		require.NoError(t, err)
		got := make([]byte, 100)
		n, err = in.Read(got)
		require.NoError(t, err)
		assert.Equal(t, packet, got[:n])
	}
	written.Close()
	_, err = in.Read(nil)
	assert.Error(t, err)
	_, err = out.Write(packet4("late"))
	assert.Error(t, err)
}
