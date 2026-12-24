// library.go is a client on the Kerberos library of the machine, for tickets that this package cannot read. macOS keeps
// those of its user in a store that only its library opens.

package gss

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"unsafe"
)

// The flags and the results of GSSAPI, RFC 2744.
const (
	needContinue = 1
	// failed has the bits of a result that is an error.
	failed = 0xffff0000
	// routineError has the bits of the kind of an error, and noCredential is the one of GSS_S_NO_CRED.
	routineError = 0xff0000
	noCredential = 7 << 16
	// missing is the result of a function that the library does not have: GSS_S_UNAVAILABLE.
	missing = 16 << 16

	initiateOnly = 1
	forever      = 0xffffffff
)

// The object identifiers of GSSAPI, without their DER header.
var (
	kerberosMechanism = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 0x01, 0x02, 0x02}
	hostBasedName     = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 0x01, 0x02, 0x01, 0x04}
	userName          = []byte{0x2a, 0x86, 0x48, 0x86, 0xf7, 0x12, 0x01, 0x02, 0x01, 0x01}
)

// library calls the functions of a GSSAPI library by name.
type library interface {
	call(function string, args ...uintptr) uint32
}

// cBuffer is a gss_buffer_desc, and cOID a gss_OID_desc.
type (
	cBuffer struct {
		length uintptr
		value  unsafe.Pointer
	}
	cOID struct {
		length   uint32
		elements unsafe.Pointer
	}
	cOIDSet struct {
		count    uintptr
		elements unsafe.Pointer
	}
)

// words is what the library reads and writes. It is on the heap, where Go moves nothing.
type words struct {
	mechanism, kind cOID
	mechanisms      cOIDSet
	in, mic, out    cBuffer

	context, credential, name uintptr

	minor, flags, more uint32
}

// native is one security context of the library.
type native struct {
	lib    library
	client string
	w      *words
	flags  uint32
	up     bool
}

func newNative(lib library, client string) *native {
	return &native{lib: lib, client: client, w: &words{mechanism: oid(kerberosMechanism)}}
}

func oid(der []byte) cOID { return cOID{uint32(len(der)), unsafe.Pointer(&der[0])} }

func buffer(data []byte) cBuffer {
	if len(data) == 0 {
		return cBuffer{}
	}
	return cBuffer{uintptr(len(data)), unsafe.Pointer(&data[0])}
}

func at[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

// run calls a function whose first argument is the place of the minor status. The library keeps the text of an error for the
// thread that got it.
func (n *native) run(function string, args ...uintptr) (uint32, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	major := n.lib.call(function, append([]uintptr{at(&n.w.minor)}, args...)...)
	if major&failed == 0 {
		return major, nil
	}
	const ofMajor, ofMechanism = 1, 2
	minor := n.w.minor
	text := n.text(major, ofMajor)
	if detail := n.text(minor, ofMechanism); minor != 0 && detail != "" {
		text += ": " + detail
	}
	if major&routineError == noCredential {
		return major, fmt.Errorf("%w: %s", ErrNoTickets, text)
	}
	return major, errors.New(text)
}

// text is what the library says of a status.
func (n *native) text(status uint32, kind uintptr) string {
	n.w.more = 0
	major := n.lib.call("gss_display_status", at(&n.w.minor), uintptr(status), kind, at(&n.w.mechanism), at(&n.w.more), at(&n.w.out))
	if major&failed != 0 {
		return fmt.Sprintf("GSSAPI error %#x", status)
	}
	return strings.TrimSpace(string(n.take()))
}

// take copies the output of a call, and gives the library its memory back.
func (n *native) take() []byte {
	var data []byte
	if n.w.out.value != nil {
		data = append(data, unsafe.Slice((*byte)(n.w.out.value), n.w.out.length)...)
	}
	n.lib.call("gss_release_buffer", at(&n.w.minor), at(&n.w.out))
	n.w.out = cBuffer{}
	return data
}

// importName makes a name of the library.
func (n *native) importName(name string, kind []byte, to *uintptr) error {
	data := []byte(name)
	n.w.in, n.w.kind = buffer(data), oid(kind)
	_, err := n.run("gss_import_name", at(&n.w.in), at(&n.w.kind), at(to))
	n.w.in = cBuffer{}
	return err
}

func (n *native) releaseName() {
	if n.w.name != 0 {
		n.lib.call("gss_release_name", at(&n.w.minor), at(&n.w.name))
		n.w.name = 0
	}
}

// acquire takes the tickets of the user that the config names. The library picks the tickets for a config that names nobody.
func (n *native) acquire() error {
	if n.client == "" || n.w.credential != 0 {
		return nil
	}
	defer n.releaseName()
	if err := n.importName(n.client, userName, &n.w.name); err != nil {
		return err
	}
	n.w.mechanisms = cOIDSet{1, unsafe.Pointer(&n.w.mechanism)}
	_, err := n.run("gss_acquire_cred", n.w.name, forever, at(&n.w.mechanisms), initiateOnly, at(&n.w.credential), 0, 0)
	return err
}

// step makes the next token of the context with a host.
func (n *native) step(host string, token []byte, delegate bool) (out []byte, more bool, err error) {
	if err := n.acquire(); err != nil {
		return nil, false, err
	}
	defer n.releaseName()
	if err := n.importName("host@"+host, hostBasedName, &n.w.name); err != nil {
		return nil, false, err
	}
	flags := uintptr(flagMutual | flagIntegrity)
	if delegate {
		flags |= flagDelegate
	}
	n.w.in = buffer(token)
	major, err := n.run("gss_init_sec_context", n.w.credential, at(&n.w.context), n.w.name, at(&n.w.mechanism), flags, 0, 0,
		at(&n.w.in), 0, at(&n.w.out), at(&n.w.flags), 0)
	n.w.in = cBuffer{}
	out = n.take()
	if err != nil {
		n.release()
		return nil, false, err
	}
	n.flags, n.up = n.w.flags, major&needContinue == 0
	return out, !n.up, nil
}

// check starts a context with a host and drops it. That fails with no ticket for the host.
func (n *native) check(host string) error {
	_, _, err := n.step(host, nil, false)
	n.release()
	return err
}

func (n *native) sign(message []byte) ([]byte, error) {
	n.w.in = buffer(message)
	_, err := n.run("gss_get_mic", n.w.context, 0, at(&n.w.in), at(&n.w.out))
	n.w.in = cBuffer{}
	out := n.take()
	return out, err
}

func (n *native) verify(message, mic []byte) error {
	n.w.in, n.w.mic = buffer(message), buffer(mic)
	_, err := n.run("gss_verify_mic", n.w.context, at(&n.w.in), at(&n.w.mic), 0)
	n.w.in, n.w.mic = cBuffer{}, cBuffer{}
	return err
}

// release drops the context.
func (n *native) release() {
	if n.w.context != 0 {
		n.lib.call("gss_delete_sec_context", at(&n.w.minor), at(&n.w.context), 0)
		n.w.context = 0
	}
	if n.w.credential != 0 {
		n.lib.call("gss_release_cred", at(&n.w.minor), at(&n.w.credential))
		n.w.credential = 0
	}
	n.up, n.flags = false, 0
}

// useLibrary makes the client one on the library of the machine. It reports false for a machine with none.
func (c *Client) useLibrary() bool {
	if c.machine.library == nil {
		return false
	}
	lib := c.machine.library()
	if lib == nil {
		return false
	}
	c.native = newNative(lib, c.options.Client)
	return true
}

func (c *Client) checkNative(target string) error {
	host, err := c.serviceHost(context.Background(), target)
	if err != nil {
		return err
	}
	return c.native.check(host)
}

func (c *Client) stepNative(target string, token []byte, delegate bool) ([]byte, bool, error) {
	host, err := c.serviceHost(context.Background(), target)
	if err != nil {
		return nil, false, err
	}
	return c.native.step(host, token, delegate || c.options.Delegate)
}
