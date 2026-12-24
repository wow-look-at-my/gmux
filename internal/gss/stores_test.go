package gss

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeKCM is a KCM daemon with caches in memory. The first one is the default.
type fakeKCM struct {
	names   []string
	caches  map[string][][]byte
	owners  map[string][]byte
	refusal uint32
}

// listen serves on a socket and gives the krb5.conf line that names it.
func (k *fakeKCM) listen(t *testing.T) string {
	// The path of a socket has a small limit, so the directory is short.
	dir, err := os.MkdirTemp("", "kcm")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s")
	listener, err := net.Listen("unix", path)
	require.NoError(t, err)
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go k.serve(conn)
		}
	}()
	return "kcm_socket = " + path
}

func (k *fakeKCM) serve(conn net.Conn) {
	defer conn.Close()
	for {
		head := make([]byte, 4)
		if _, err := io.ReadFull(conn, head); err != nil {
			return
		}
		request := make([]byte, binary.BigEndian.Uint32(head))
		if _, err := io.ReadFull(conn, request); err != nil || request[0] != 2 || request[1] != 0 {
			return
		}
		status, payload := k.answer(binary.BigEndian.Uint16(request[2:]), request[4:])
		reply := binary.BigEndian.AppendUint32(nil, uint32(4+len(payload)))
		reply = binary.BigEndian.AppendUint32(reply, 0)
		reply = binary.BigEndian.AppendUint32(reply, status)
		conn.Write(append(reply, payload...))
	}
}

func uuid(number int) []byte { return append(make([]byte, uuidSize-1), byte(number)) }

func (k *fakeKCM) answer(op uint16, args []byte) (uint32, []byte) {
	const noCache, noOperation = 0x96c73a83, 0x96c73a8d
	name, rest, _ := bytes.Cut(args, []byte{0})
	creds, known := k.caches[string(name)]
	switch op {
	case kcmGetDefaultCache:
		if k.refusal != 0 {
			return k.refusal, nil
		}
		return 0, zeroEnded(k.names[0])
	case kcmGetCacheUUIDList:
		var ids []byte
		for i := range k.names {
			ids = append(ids, uuid(i)...)
		}
		// This cache goes away before the client asks for its name.
		return 0, append(ids, uuid(99)...)
	case kcmGetCacheByUUID:
		if number := int(args[uuidSize-1]); number < len(k.names) {
			return 0, zeroEnded(k.names[number])
		}
		return noCache, nil
	}
	if !known {
		return noCache, nil
	}
	switch op {
	case kcmGetPrincipal:
		return 0, k.owners[string(name)]
	case kcmGetKDCOffset:
		return 0, binary.BigEndian.AppendUint32(nil, 30)
	case kcmGetCredUUIDList:
		var ids []byte
		for i := range creds {
			ids = append(ids, uuid(i)...)
		}
		return 0, append(ids, uuid(99)...)
	case kcmGetCredByUUID:
		if number := int(rest[uuidSize-1]); number < len(creds) {
			return 0, creds[number]
		}
		return noCache, nil
	}
	return noOperation, nil
}

func TestTheCachesOfAKCMDaemonAreRead(t *testing.T) {
	kdc := homeRealm(t)
	daemon := &fakeKCM{names: []string{"1000:7", "1000"}, caches: map[string][][]byte{}, owners: map[string][]byte{}}
	for name, user := range map[string]string{"1000": "alice", "1000:7": "bob"} {
		granting := kdc.granting(user)
		service := kdc.ticket(user, "host/server.example.test", 23, 0, time.Hour)
		daemon.owners[name] = writePrincipal(granting.client)
		daemon.caches[name] = [][]byte{writeCredential(t, 4, granting), writeCredential(t, 4, service)}
	}
	m := testMachine(t, daemon.listen(t), nil)
	c := mustClient(t, Options{}, m.with("KRB5CCNAME", "KCM:"))
	require.Len(t, c.caches, 2)
	assert.Equal(t, "KCM:1000:7", c.caches[0].name)
	assert.Equal(t, "bob@"+home, c.caches[0].owner.String())
	assert.Equal(t, 30*time.Second, c.caches[0].offset)
	assert.Equal(t, "krbtgt/EXAMPLE.TEST@EXAMPLE.TEST host/server.example.test@EXAMPLE.TEST", servers(c.caches[1]))

	c = mustClient(t, Options{Client: "alice"}, m.with("KRB5CCNAME", "KCM:"))
	establish(t, c, &service{t: t, keys: kdc.keys})
	c = mustClient(t, Options{}, m.with("KRB5CCNAME", "KCM:1000"))
	establish(t, c, &service{t: t, keys: kdc.keys})

	_, err := newClient(Options{}, m.with("KRB5CCNAME", "KCM:77"))
	assert.ErrorIs(t, err, ErrNoTickets)
	assert.ErrorContains(t, err, "KCM:77")
	daemon.caches["1000"] = [][]byte{{1, 2, 3}}
	_, err = newClient(Options{}, m.with("KRB5CCNAME", "KCM:1000"))
	assert.ErrorIs(t, err, errShort)
	daemon.refusal = 13
	_, err = newClient(Options{}, m.with("KRB5CCNAME", "KCM:"))
	assert.ErrorIs(t, err, ErrNoTickets)
	assert.ErrorContains(t, err, "status 13")
}

// fakeKeys are the keyrings of a kernel. A key with no content is a keyring.
type fakeKeys map[int]fakeKey

type fakeKey struct {
	name    string
	ring    []int
	content []byte
}

var errNoKey = errors.New("no such key")

func (k fakeKeys) anchor(name string, uid int) (int, error) {
	switch name {
	case "persistent":
		return uid, nil
	case "user", "session", "legacy":
		return 1, nil
	}
	return 0, errAnchor
}

func (k fakeKeys) search(ring int, kind, name string) (int, error) {
	for _, id := range k[ring].ring {
		if got, title, _ := k.describe(id); got == kind && title == name {
			return id, nil
		}
	}
	return 0, errNoKey
}

func (k fakeKeys) read(key int) ([]byte, error) {
	found, ok := k[key]
	if !ok {
		return nil, errNoKey
	}
	content := found.content
	for _, id := range found.ring {
		content = binary.NativeEndian.AppendUint32(content, uint32(id))
	}
	return content, nil
}

func (k fakeKeys) describe(key int) (string, string, error) {
	found, ok := k[key]
	switch {
	case !ok:
		return "", "", errNoKey
	case found.ring != nil:
		return "keyring", found.name, nil
	}
	return "user", found.name, nil
}

func TestTheKeyringsOfTheKernelAreRead(t *testing.T) {
	kdc := homeRealm(t)
	alice, bob := kdc.granting("alice"), kdc.granting("bob")
	keys := fakeKeys{
		1:    {name: "_uid.1000", ring: []int{2}},
		1000: {name: "_persistent.1000", ring: []int{3}},
		2:    {name: "_krb_work", ring: []int{10, 11, 12}},
		3:    {name: "_krb", ring: []int{10, 11, 12, 404}},
		10:   {name: "krb_ccache:primary", content: []byte("\x00\x00\x00\x01\x00\x00\x00\x03two")},
		11:   {name: "one", ring: []int{20, 21, 22}},
		12:   {name: "two", ring: []int{30, 31, 404}},
		20:   {name: ringPrincipal, content: writePrincipal(alice.client)},
		21:   {name: ringOffsets, content: []byte{0, 0, 0, 5, 0, 0, 0, 0}},
		22:   {name: "krbtgt", content: writeCredential(t, 4, alice)},
		30:   {name: ringPrincipal, content: writePrincipal(bob.client)},
		31:   {name: "krbtgt", content: writeCredential(t, 4, bob)},
	}
	m := testMachine(t, "", nil)
	m.keys = keys
	found := func(name string) (all []string) {
		for _, c := range mustClient(t, Options{}, m.with("KRB5CCNAME", name)).caches {
			all = append(all, c.name+" "+c.owner.String()+" "+c.offset.String())
		}
		return all
	}
	for _, start := range []string{"KEYRING:persistent:1000", "KEYRING:persistent:", "KEYRING:user:work", "KEYRING:session:work"} {
		assert.Equal(t, []string{start + ":two bob@" + home + " 0s", start + ":one alice@" + home + " 5s"}, found(start))
	}
	assert.Equal(t, []string{"KEYRING:user:work:one alice@" + home + " 5s"}, found("KEYRING:user:work:one"))
	assert.Len(t, found("KEYRING:work"), 2)

	for _, name := range []string{"KEYRING:user:play", "KEYRING:persistent:x", "KEYRING:persistent:7", "KEYRING:odd:work", "KEYRING:user:work:three"} {
		_, err := newClient(Options{}, m.with("KRB5CCNAME", name))
		assert.ErrorIs(t, err, ErrNoTickets, name)
	}
	keys[31] = fakeKey{name: "krbtgt", content: []byte("x")}
	_, err := newClient(Options{}, m.with("KRB5CCNAME", "KEYRING:user:work"))
	assert.ErrorIs(t, err, errShort)

	assert.Equal(t, "work", primaryName(fakeKeys{}, 2, "work"))
	assert.Equal(t, "tkt", primaryName(fakeKeys{}, 2, ""))
}
