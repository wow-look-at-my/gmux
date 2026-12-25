// xauth.go finds the cookie of an X display, in the authority file or with the xauth program.

package forward

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// magicCookie is the protocol of a cookie ssh makes itself.
const magicCookie = "MIT-MAGIC-COOKIE-1"

// xauthWait bounds one run of the xauth program.
var xauthWait = 10 * time.Second

// xauthSlack is how many seconds an untrusted cookie outlives the time ssh forwards for.
const xauthSlack = 60

// The families of an address in the authority file.
const (
	familyInternet  = 0
	familyInternet6 = 6
	familyLocal     = 256
	familyWild      = 65535
)

// cookie is what an X server takes as proof.
type cookie struct {
	protocol string
	data     []byte
}

// authority is an entry of the authority file.
type authority struct {
	family                uint16
	address, number, name string
	data                  []byte
}

// readAuthority reads the entries of an authority file. A broken entry ends them.
func readAuthority(in io.Reader) []authority {
	text := func() (string, error) {
		var size uint16
		if err := binary.Read(in, binary.BigEndian, &size); err != nil {
			return "", err
		}
		b := make([]byte, size)
		_, err := io.ReadFull(in, b)
		return string(b), err
	}
	var entries []authority
	for {
		var a authority
		var data string
		if binary.Read(in, binary.BigEndian, &a.family) != nil {
			return entries
		}
		for _, field := range []*string{&a.address, &a.number, &a.name, &data} {
			var err error
			if *field, err = text(); err != nil {
				return entries
			}
		}
		a.data = []byte(data)
		entries = append(entries, a)
	}
}

// matches reports whether an entry is for an address of a display, as xauth list decides it.
func (a authority) matches(of authority) bool {
	if a.family != familyWild && (a.family != of.family || a.address != of.address) {
		return false
	}
	return a.number == "" || a.number == of.number
}

// addressesOf are the addresses the entries of a display can have.
func addressesOf(ctx context.Context, name string) ([]authority, error) {
	host, number, ok := cutNumber(name)
	if !ok {
		return nil, fmt.Errorf("%q names no display", name)
	}
	digits := strconv.Itoa(number)
	if socketOf(name) != "" {
		// The entry of a socket of launchd has the program's name, which is in the name of the socket.
		id, _, _ := strings.Cut(filepath.Base(name), ":")
		if id == "" {
			id = name
		}
		return []authority{{family: familyLocal, address: id, number: digits}}, nil
	}
	machine, err := os.Hostname()
	if err != nil {
		return nil, err
	}
	local := authority{family: familyLocal, address: machine, number: digits}
	if host == "" {
		return []authority{local}, nil
	}
	found, err := names.Lookup(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}
	var out []authority
	for _, address := range found.Addresses {
		out = append(out, addressEntry(address.Unmap(), local))
	}
	return out, nil
}

// addressEntry is the entry of one address. The loopback address stands for the machine itself.
func addressEntry(address netip.Addr, local authority) authority {
	if address == netip.IPv6Loopback() || address == netip.AddrFrom4([4]byte{127, 0, 0, 1}) {
		return local
	}
	entry := authority{family: familyInternet, address: string(address.AsSlice()), number: local.number}
	if address.Is6() {
		entry.family = familyInternet6
	}
	return entry
}

var errNoCookie = errors.New("no cookie for the display")

// cookieIn finds the cookie of a display in an authority file.
func cookieIn(ctx context.Context, file, name string) (cookie, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return cookie{}, err
	}
	wanted, err := addressesOf(ctx, name)
	if err != nil {
		return cookie{}, err
	}
	for _, entry := range readAuthority(bytes.NewReader(raw)) {
		for _, of := range wanted {
			if entry.matches(of) {
				if entry.name == "" || len(entry.data) == 0 {
					return cookie{}, errNoCookie
				}
				return cookie{entry.name, entry.data}, nil
			}
		}
	}
	return cookie{}, errNoCookie
}

// authorityFile is the file of the user's cookies.
func authorityFile() (string, error) {
	if file := os.Getenv("XAUTHORITY"); file != "" {
		return file, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".Xauthority"), err
}

// xauthProgram finds the xauth of the config, or the one of the machine.
func xauthProgram(conf *sshconf.Config) (string, error) {
	program := conf.Value("xauthlocation")
	path, err := exec.LookPath(program)
	if err == nil || conf.Set("xauthlocation") {
		return path, err
	}
	for _, usual := range []string{"/usr/bin/xauth", "/opt/X11/bin/xauth", "/usr/X11R6/bin/xauth"} {
		if _, err := os.Stat(usual); err == nil {
			return usual, nil
		}
	}
	return "", err
}

// runXauth runs the program with a time limit and returns what it says.
func runXauth(ctx context.Context, program string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, xauthWait)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	// A child of the program can hold its output open past its end.
	cmd.WaitDelay = time.Second
	out, err := pty.Output(cmd)
	if ctx.Err() != nil {
		err = fmt.Errorf("%s gave no answer in %s", program, xauthWait)
	}
	return string(out), err
}

// listed asks the xauth program for the cookie of a display. The first line of its answer counts.
func listed(ctx context.Context, program, name string) (cookie, error) {
	out, err := runXauth(ctx, program, "list", name)
	if err != nil {
		return cookie{}, err
	}
	line, _, _ := strings.Cut(out, "\n")
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return cookie{}, errNoCookie
	}
	data, err := hex.DecodeString(fields[2])
	return cookie{fields[1], data}, err
}

// untrusted has the X server make a cookie that gives less than the user has.
func untrusted(ctx context.Context, conf *sshconf.Config, name string, limit int64) (cookie, error) {
	program, err := xauthProgram(conf)
	if err != nil {
		return cookie{}, err
	}
	dir, err := os.MkdirTemp("", "ssh-")
	if err != nil {
		return cookie{}, err
	}
	defer os.RemoveAll(dir)
	file := filepath.Join(dir, "xauthfile")
	// Without a time of its own a cookie goes when nothing uses it for a minute. Zero is a cookie that stays.
	life := int64(0)
	if limit > 0 {
		life = limit + xauthSlack
	}
	args := []string{"-f", file, "generate", name, magicCookie, "untrusted", "timeout", strconv.FormatInt(life, 10)}
	if _, err := runXauth(ctx, program, args...); err != nil {
		return cookie{}, err
	}
	return cookieIn(ctx, file, name)
}

// trusted finds the cookie the user has for a display.
func trusted(ctx context.Context, conf *sshconf.Config, name string) (cookie, error) {
	if conf.Set("xauthlocation") {
		program, err := xauthProgram(conf)
		if err != nil {
			return cookie{}, err
		}
		return listed(ctx, program, name)
	}
	file, err := authorityFile()
	if err != nil {
		return cookie{}, err
	}
	return cookieIn(ctx, file, name)
}
