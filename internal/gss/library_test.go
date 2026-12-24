package gss

import (
	"errors"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// goLibrary has the functions of a GSSAPI library, on a client that reads its own tickets.
type goLibrary struct {
	client *Client
	names  map[uintptr]string
	held   map[unsafe.Pointer][]byte
	last   error
	calls  []string
}

func newGoLibrary(client *Client) *goLibrary {
	return &goLibrary{client: client, names: map[uintptr]string{}, held: map[unsafe.Pointer][]byte{}}
}

// pointer reads an argument that is an address.
func pointer[T any](argument uintptr) *T { return *(**T)(unsafe.Pointer(&argument)) }

func (l *goLibrary) give(argument uintptr, data []byte) {
	if len(data) == 0 {
		return
	}
	out := buffer(data)
	l.held[out.value] = data
	*pointer[cBuffer](argument) = out
}

func given(argument uintptr) []byte {
	b := pointer[cBuffer](argument)
	return unsafe.Slice((*byte)(b.value), b.length)
}

func (l *goLibrary) fail(minor uintptr, err error) uint32 {
	l.last = err
	*pointer[uint32](minor) = 42
	if errors.Is(err, ErrNoTickets) {
		return noCredential
	}
	const failure = 13 << 16
	return failure
}

func (l *goLibrary) call(function string, args ...uintptr) uint32 {
	l.calls = append(l.calls, function)
	switch function {
	case "gss_import_name":
		handle := uintptr(len(l.names) + 1)
		l.names[handle] = string(given(args[1]))
		*pointer[uintptr](args[3]) = handle
	case "gss_release_name":
		*pointer[uintptr](args[1]) = 0
	case "gss_acquire_cred":
		mechanisms := pointer[cOIDSet](args[3])
		if mechanisms.count != 1 || l.names[args[1]] != "alice" {
			return l.fail(args[0], ErrNoTickets)
		}
		*pointer[uintptr](args[5]) = 9
	case "gss_init_sec_context":
		if pointer[cOID](args[4]).length != uint32(len(kerberosMechanism)) || args[5]&(flagMutual|flagIntegrity) != flagMutual|flagIntegrity {
			return l.fail(args[0], ErrNoTickets)
		}
		out, more, err := l.client.InitSecContext(l.names[args[3]], given(args[8]), args[5]&flagDelegate != 0)
		if err != nil {
			return l.fail(args[0], err)
		}
		*pointer[uintptr](args[2]) = 1
		*pointer[uint32](args[11]) = uint32(args[5])
		l.give(args[10], out)
		if more {
			return needContinue
		}
	case "gss_release_cred":
		*pointer[uintptr](args[1]) = 0
	case "gss_delete_sec_context":
		_ = l.client.DeleteSecContext()
		*pointer[uintptr](args[1]) = 0
	case "gss_get_mic":
		mic, err := l.client.GetMIC(given(args[3]))
		if err != nil {
			return l.fail(args[0], err)
		}
		l.give(args[4], mic)
	case "gss_verify_mic":
		if err := l.client.VerifyMIC(given(args[2]), given(args[3])); err != nil {
			return l.fail(args[0], err)
		}
	case "gss_display_status":
		text := "the major text"
		if args[2] == 2 {
			text = l.last.Error()
		}
		l.give(args[5], []byte(text))
	case "gss_release_buffer":
		b := pointer[cBuffer](args[1])
		delete(l.held, b.value)
		*b = cBuffer{}
	default:
		return missing
	}
	return 0
}

// onLibrary makes a client of a Mac whose tickets only its library reads. The library has the tickets given.
func onLibrary(t *testing.T, o Options, lib *goLibrary) (*Client, error) {
	t.Helper()
	mac := testMachine(t, "", nil).with("KRB5CCNAME", "API:1234")
	mac.darwin = true
	mac.library = func() library {
		if lib == nil {
			return nil
		}
		return lib
	}
	return newClient(o, mac)
}

func TestTheLibraryOfTheMachineSignsInWithItsTickets(t *testing.T) {
	kdc := homeRealm(t)
	inner := mustClient(t, Options{}, testMachine(t, "", nil, kdc.ticket("alice", "host/server.example.test", 18, 0, time.Hour)))
	lib := newGoLibrary(inner)
	c, err := onLibrary(t, Options{Client: "alice"}, lib)
	require.NoError(t, err)
	require.NoError(t, c.Check(target))
	mutual, integrity := c.ContextFlags()
	assert.False(t, mutual || integrity, "a check leaves no context")

	s := &service{t: t, keys: kdc.keys}
	establish(t, c, s)
	mutual, integrity = c.ContextFlags()
	assert.True(t, mutual && integrity)
	mic, err := c.GetMIC([]byte("a message"))
	require.NoError(t, err)
	require.NoError(t, s.VerifyMIC([]byte("a message"), mic))
	require.NoError(t, c.VerifyMIC([]byte("from the host"), s.sign("from the host")))
	assert.ErrorContains(t, c.VerifyMIC([]byte("another"), s.sign("from the host")), "the major text: ")
	require.NoError(t, c.DeleteSecContext())
	_, err = c.GetMIC([]byte("late"))
	assert.ErrorIs(t, err, errNoContext)
	assert.NoError(t, c.NotDelegated())
	assert.Empty(t, lib.held, "every buffer goes back")
}

func TestTheLibraryOfTheMachineSaysWhyItFails(t *testing.T) {
	kdc := homeRealm(t)
	inner := mustClient(t, Options{}, testMachine(t, "", nil, kdc.ticket("alice", "krbtgt/"+other, 18, 0, time.Hour)))
	c, err := onLibrary(t, Options{}, newGoLibrary(inner))
	require.NoError(t, err)
	assert.ErrorContains(t, c.Check(target), "gss: no Kerberos tickets: the major text: ")
	assert.Error(t, c.Check("no target"))
	_, _, err = c.InitSecContext(target, nil, false)
	assert.ErrorContains(t, err, "the major text")

	c, err = onLibrary(t, Options{Client: "bob"}, newGoLibrary(inner))
	require.NoError(t, err)
	assert.ErrorIs(t, c.Check(target), ErrNoTickets)

	_, err = onLibrary(t, Options{}, nil)
	assert.ErrorIs(t, err, ErrUnsupportedCache)
}

// This asks the library of the machine, where the build can load it. It has no ticket for the host.
func TestTheKerberosOfTheMachineAnswers(t *testing.T) {
	lib := openLibrary()
	if lib == nil {
		assert.False(t, onDarwin() && canLoad, "macOS has the library")
		return
	}
	err := newNative(lib, "").check("none-such.invalid")
	require.Error(t, err)
	assert.NotEmpty(t, strings.TrimSpace(err.Error()))
	assert.NotContains(t, err.Error(), "GSSAPI error 0x", "the library has a text for it")
	assert.NotContains(t, strings.ToLower(err.Error()), "mechanism", "the library knows Kerberos")
	assert.Error(t, newNative(lib, "nobody@NONE-SUCH.INVALID").check("none-such.invalid"))
	assert.Equal(t, uint32(missing), lib.call("gss_none_such"))
}
