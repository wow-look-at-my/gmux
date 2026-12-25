package gss

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The files in testdata come from kinit and kvno of MIT Kerberos, against a KDC that is gone.
func TestTheFilesOfMITAreRead(t *testing.T) {
	for _, name := range []string{"mit-v3.ccache", "mit-v4.ccache"} {
		data, err := os.ReadFile(filepath.Join("testdata", name))
		require.NoError(t, err)
		c, err := parseCache(name, data)
		require.NoError(t, err)
		assert.Equal(t, "alice@"+home, c.owner.String())
		assert.Equal(t, "krbtgt/EXAMPLE.TEST@EXAMPLE.TEST host/server.example.test@EXAMPLE.TEST", servers(c))
		granting := c.creds[0]
		assert.Equal(t, home, granting.grantsFor())
		assert.Empty(t, c.creds[1].grantsFor())
		assert.EqualValues(t, 18, granting.key.KeyType)
		assert.Len(t, granting.key.KeyValue, 32)
		assert.NotZero(t, granting.flags&forwardable)
		assert.Equal(t, 10*time.Hour, granting.end.Sub(granting.start))
		assert.Equal(t, 48*time.Hour, granting.renew.Sub(granting.start))
		assert.Equal(t, home, granting.ticket.Realm)
		assert.True(t, granting.valid(granting.start))
		assert.False(t, granting.valid(granting.end))
	}
}

func TestEachVersionAndEncryptionTypeOfAFileIsRead(t *testing.T) {
	kdc := homeRealm(t)
	for _, version := range []int{3, 4} {
		for _, etype := range signingTypes {
			held := kdc.ticket("alice", "host/server.example.test", etype, forwardable, time.Hour)
			c, err := parseCache("x", writeCache(t, version, -90, held))
			require.NoError(t, err)
			require.Len(t, c.creds, 1)
			assert.Equal(t, held, c.creds[0])
			if version == 4 {
				assert.Equal(t, -90*time.Second, c.offset)
			}
		}
	}
}

func TestAFileThatIsNoCacheIsAnError(t *testing.T) {
	kdc := homeRealm(t)
	whole := writeCache(t, 4, 0, kdc.granting("alice"), kdc.granting("alice"))
	for size := range whole {
		c, err := parseCache("x", whole[:size])
		if err == nil {
			assert.LessOrEqual(t, len(c.creds), 1, "a cut file has no more than its whole entries")
		}
	}
	_, err := parseCache("x", []byte{5, 9, 0})
	assert.ErrorContains(t, err, "not within 1 to 4")
	_, err = parseCache("x", []byte("text"))
	assert.ErrorContains(t, err, "no credential cache")

	odd := kdc.granting("alice")
	data := writeCache(t, 4, 0, odd)
	ticket, err := odd.ticket.Marshal()
	require.NoError(t, err)
	data[len(data)-4-len(ticket)] = 0
	_, err = parseCache("x", data)
	assert.ErrorContains(t, err, "the ticket for krbtgt/")
}

func write(t *testing.T, path string, data []byte) {
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func TestADirectoryGivesItsPrimaryCacheFirst(t *testing.T) {
	kdc := homeRealm(t)
	dir := t.TempDir()
	write(t, filepath.Join(dir, "tkt"), writeCache(t, 4, 0, kdc.granting("alice")))
	write(t, filepath.Join(dir, "tktB"), writeCache(t, 3, 0, kdc.granting("bob")))
	write(t, filepath.Join(dir, "tktEmpty"), nil)
	write(t, filepath.Join(dir, "notes"), []byte("text"))
	m := testMachine(t, "", nil).with("KRB5CCNAME", "DIR:"+dir)
	owners := func(o Options) []string {
		var all []string
		for _, c := range mustClient(t, o, m).caches {
			all = append(all, c.owner.String())
		}
		return all
	}
	assert.Equal(t, []string{"alice@" + home, "bob@" + home}, owners(Options{}))
	write(t, filepath.Join(dir, "primary"), []byte("tktB\n"))
	assert.Equal(t, []string{"bob@" + home, "alice@" + home}, owners(Options{}))
	assert.Equal(t, []string{"alice@" + home}, owners(Options{Client: "alice"}))
	assert.Equal(t, []string{"alice@" + home}, owners(Options{Client: "alice@" + home}))
	m = m.with("KRB5CCNAME", "DIR::"+filepath.Join(dir, "tkt"))
	assert.Equal(t, []string{"alice@" + home}, owners(Options{}))

	for _, wrong := range []string{"carol", "alice@" + other} {
		_, err := newClient(Options{Client: wrong}, m)
		assert.ErrorIs(t, err, ErrNoTickets)
		assert.ErrorContains(t, err, "no tickets of "+wrong)
	}
	write(t, filepath.Join(dir, "primary"), []byte("../tkt\n"))
	_, err := newClient(Options{}, m.with("KRB5CCNAME", "DIR:"+dir))
	assert.ErrorContains(t, err, "names no cache file")
	write(t, filepath.Join(dir, "primary"), []byte("tkt"))
	write(t, filepath.Join(dir, "tktBad"), []byte("text"))
	_, err = newClient(Options{}, m.with("KRB5CCNAME", "DIR:"+dir))
	assert.ErrorContains(t, err, "no credential cache")
}

func TestAUserWithoutGoodTicketsHasNone(t *testing.T) {
	kdc := homeRealm(t)
	m := testMachine(t, "kcm_socket = /no/such/socket", nil)
	empty := filepath.Join(t.TempDir(), "empty")
	write(t, empty, nil)
	for _, name := range []string{"/no/such/file", "FILE:/no/such/file", "DIR:/no/such/dir", "KCM:", "KCM:1000", empty} {
		_, err := newClient(Options{}, m.with("KRB5CCNAME", name))
		assert.ErrorIs(t, err, ErrNoTickets, name)
	}
	_, err := newClient(Options{}, testMachine(t, "", nil, kdc.ticket("alice", "krbtgt/"+home, 18, 0, -time.Minute)))
	assert.ErrorIs(t, err, ErrNoTickets)
	assert.ErrorContains(t, err, "the tickets of alice@EXAMPLE.TEST ended at")

	odd := kdc.granting("alice")
	odd.key.KeyType = 16
	_, err = newClient(Options{}, testMachine(t, "", nil, odd))
	assert.ErrorIs(t, err, ErrNoTickets)
	assert.ErrorContains(t, err, "encryption type")

	_, err = newClient(Options{}, m.with("KRB5CCNAME", t.TempDir()))
	assert.Error(t, err)
	assert.NotErrorIs(t, err, ErrNoTickets, "a file that cannot be read is another error")
}

func TestTheStoreOfMacOSGivesAnErrorThatNamesIt(t *testing.T) {
	m := testMachine(t, "", nil)
	for _, name := range []string{"API:", "API:1234-5678"} {
		_, err := newClient(Options{}, m.with("KRB5CCNAME", name))
		assert.ErrorIs(t, err, ErrUnsupportedCache)
		assert.ErrorContains(t, err, name+" is in the credential store of macOS")
	}
	_, err := newClient(Options{}, m.with("KRB5CCNAME", "MEMORY:x"))
	assert.ErrorIs(t, err, ErrUnsupportedCache)

	m.uid = 987654321
	m.darwin = true
	_, err = newClient(Options{}, m.with("KRB5CCNAME", ""))
	assert.ErrorIs(t, err, ErrNoTickets)
	assert.ErrorContains(t, err, "API:")
}

func TestTheHeaderOffsetMovesTheClock(t *testing.T) {
	kdc := homeRealm(t)
	path := filepath.Join(t.TempDir(), "cc")
	// The KDC is a couple of hours behind, where a ticket that ended an hour ago is still good.
	write(t, path, writeCache(t, 4, -7200, kdc.ticket("alice", "krbtgt/"+home, 18, 0, -time.Hour)))
	c := mustClient(t, Options{}, testMachine(t, "", nil).with("KRB5CCNAME", path))
	auth, err := c.authenticator(c.caches[0])
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now().Add(-2*time.Hour), auth.CTime, 5*time.Second)
}
