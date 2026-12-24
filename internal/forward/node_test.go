package forward

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestADeviceInDevIsOpenedAsSSHOpensIt(t *testing.T) {
	t.Serial("raise is a package variable, and each test that opens a tunnel calls it")
	real := raise
	t.Cleanup(func() { raise = real })
	var raised []string
	raise = func(name string) error {
		raised = append(raised, name)
		return nil
	}
	dir := t.TempDir()
	for _, name := range []string{"tun0", "tun7", "tap3"} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), nil, 0o600))
	}
	for _, one := range []struct {
		mode, unit uint32
		want       string
	}{
		{modePoint, 0, "tun0"}, {modePoint, anyUnit, "tun7"}, {modeEthernet, 3, "tap3"}, {modeEthernet, anyUnit, "tap3"},
		{modePoint, 3, ""}, {modeEthernet, 7, ""},
	} {
		dev, name, err := openNode(dir, one.mode, one.unit)
		assert.Equal(t, one.want, name)
		if one.want == "" {
			assert.ErrorIs(t, err, os.ErrNotExist)
			continue
		}
		require.NoError(t, err)
		dev.Close()
	}
	assert.Equal(t, []string{"tun0", "tun7", "tap3", "tap3"}, raised)

	raise = func(string) error { return errors.New("only root brings it up") }
	_, _, err := openNode(dir, modePoint, 0)
	assert.ErrorContains(t, err, "only root")
	_, _, err = openNode(t.TempDir(), modePoint, anyUnit)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestAnInterfaceThatIsNotThereIsNotRaised(t *testing.T) {
	assert.Error(t, raise("none-such0"))
}
