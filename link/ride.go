// ride.go speaks to the control master gmux owns for a host, over the master's socket. A session on the master then
// starts no ssh on this machine. OpenSSH's PROTOCOL.mux has the protocol.
//
// The master is an ssh that read the user's config. It decides what of a session's environment and of its
// forwards the config lets through, so a ride offers all of them.

package link

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"syscall"
	"time"
)

// The messages of the protocol.
const (
	muxHello      = 0x00000001
	muxNewSession = 0x10000002
	muxDenied     = 0x80000002
	muxFailure    = 0x80000003
	muxExit       = 0x80000004
	muxOpened     = 0x80000006

	muxVersion = 4
	// muxNoEscape is the escape character of a session with none.
	muxNoEscape = 0xffffffff
	// muxPacketMax is the longest packet either side sends.
	muxPacketMax = 256 << 10
	// muxEnvMax leaves the rest of a packet to the command.
	muxEnvMax = 128 << 10
)

// rideLost is the status of a session whose master gave none, as ssh reports it.
const rideLost = 255

// ride is one session on a control master.
type ride struct {
	conn *net.UnixConn
	once sync.Once
}

// dialMaster connects to a control master and exchanges the greeting. The connection ends when ctx does, until the
// caller calls release.
func dialMaster(ctx context.Context, socket string) (r *ride, release func() bool, err error) {
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, err
	}
	r = &ride{conn: conn.(*net.UnixConn)}
	release = context.AfterFunc(ctx, r.close)
	kind, body, err := r.read()
	if err == nil && (kind != muxHello || len(body) < 4 || binary.BigEndian.Uint32(body) != muxVersion) {
		err = errors.New("the control master speaks another protocol")
	}
	if err != nil {
		release()
		r.close()
		return nil, nil, err
	}
	return r, release, nil
}

// startRide opens a session on a control master that runs a line of the host's shell. The master takes the files as
// the session's input, output and error, and the caller closes its own copies.
func startRide(ctx context.Context, socket, line string, files [3]*os.File) (*ride, error) {
	r, release, err := dialMaster(ctx, socket)
	if err != nil {
		return nil, err
	}
	defer release()
	if err := r.open(line, files); err != nil {
		r.close()
		return nil, err
	}
	return r, nil
}

func (r *ride) open(line string, files [3]*os.File) error {
	const request = 1
	if err := r.send(muxHello, words(muxVersion)); err != nil {
		return err
	}
	body := words(request)
	body = text(body, "")
	// No terminal. X11 and the agent are forwarded when the user's config says so. No subsystem.
	body = append(body, words(0, 1, 1, 0, muxNoEscape)...)
	body = text(text(body, os.Getenv("TERM")), line)
	for _, entry := range os.Environ() {
		if len(body)+len(entry) < muxEnvMax+len(line) {
			body = text(body, entry)
		}
	}
	if err := r.send(muxNewSession, body); err != nil {
		return err
	}
	for _, file := range files {
		if err := r.pass(file); err != nil {
			return err
		}
	}
	kind, answer, err := r.read()
	if err != nil {
		return err
	}
	if kind == muxOpened {
		return nil
	}
	if (kind == muxDenied || kind == muxFailure) && len(answer) >= 8 {
		return fmt.Errorf("the control master opened no session: %s", answer[8:])
	}
	return fmt.Errorf("the control master answered with message %#x", kind)
}

// wait returns the exit status of the session's command once the session is over.
func (r *ride) wait() int {
	status := rideLost
	for {
		kind, body, err := r.read()
		if err != nil {
			r.close()
			return status
		}
		// The master closes the connection after this, once all output is written.
		if kind == muxExit && len(body) >= 8 {
			status = int(binary.BigEndian.Uint32(body[4:]))
		}
	}
}

// close ends the session, if it still runs.
func (r *ride) close() { r.once.Do(func() { r.conn.Close() }) }

func (r *ride) send(kind uint32, body []byte) error {
	packet := append(words(uint32(4+len(body)), kind), body...)
	_, err := r.conn.Write(packet)
	return err
}

func (r *ride) read() (kind uint32, body []byte, err error) {
	var size [4]byte
	if _, err := io.ReadFull(r.conn, size[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(size[:])
	if length < 4 || length > muxPacketMax {
		return 0, nil, fmt.Errorf("a packet of %d bytes from the control master", length)
	}
	packet := make([]byte, length)
	if _, err := io.ReadFull(r.conn, packet); err != nil {
		return 0, nil, err
	}
	return binary.BigEndian.Uint32(packet), packet[4:], nil
}

// pass gives the master a file. The master reads one byte for each.
func (r *ride) pass(file *os.File) error {
	raw, err := file.SyscallConn()
	if err != nil {
		return err
	}
	var sent error
	err = raw.Control(func(fd uintptr) {
		_, _, sent = r.conn.WriteMsgUnix([]byte{0}, syscall.UnixRights(int(fd)), nil)
	})
	return errors.Join(err, sent)
}

func words(values ...uint32) []byte {
	var out []byte
	for _, value := range values {
		out = binary.BigEndian.AppendUint32(out, value)
	}
	return out
}

func text(body []byte, value string) []byte {
	return append(binary.BigEndian.AppendUint32(body, uint32(len(value))), value...)
}

// MasterRuns reports whether the control master gmux owns for an "ssh" transport runs. A master that gives no
// answer before ctx is done runs.
func (t Transport) MasterRuns(ctx context.Context) bool {
	if t.Native.Live() {
		return true
	}
	if t.Kind != "ssh" || t.Master == "" {
		return false
	}
	r, release, err := dialMaster(ctx, t.Master)
	if err != nil {
		return ctx.Err() != nil
	}
	release()
	r.close()
	return true
}

// rideWait bounds the time the pipes of a session that is over stay open.
const rideWait = time.Second

// Ride runs one command on the control master gmux owns for the host, as Once does. It signs in nowhere, and it
// starts no program on this machine.
func (t Transport) Ride(ctx context.Context, remote []string, input string) (string, error) {
	if t.Native.Live() {
		return t.nativeOnce(ctx, remote, input, false)
	}
	// ours are the ends this process keeps of the session's input, output and error.
	var ours, theirs [3]*os.File
	defer func() {
		for _, file := range append(ours[:], theirs[:]...) {
			if file != nil {
				file.Close()
			}
		}
	}()
	for i := range ours {
		read, write, err := os.Pipe()
		if err != nil {
			return "", &OnceError{Failure: Unknown, Status: -1, Message: cut(err.Error())}
		}
		ours[i], theirs[i] = read, write
		if i == 0 {
			ours[i], theirs[i] = write, read
		}
	}
	r, err := startRide(ctx, t.Master, remoteLine(remote), theirs)
	if err != nil {
		if ctx.Err() != nil {
			return "", &OnceError{Failure: Network, Status: -1, Message: "no answer in time"}
		}
		return "", &OnceError{Failure: Network, Status: -1, Message: cut(err.Error())}
	}
	defer context.AfterFunc(ctx, r.close)()
	for _, file := range theirs {
		file.Close()
	}
	go func() {
		_, _ = io.WriteString(ours[0], input)
		ours[0].Close()
	}()
	var stdout, stderr bytes.Buffer
	var copies sync.WaitGroup
	copies.Go(func() { _, _ = io.Copy(&stdout, ours[1]) })
	copies.Go(func() { _, _ = io.Copy(&stderr, ours[2]) })
	status := r.wait()
	// The master holds the other ends. One that hangs must not hold the caller.
	limit := time.AfterFunc(rideWait, func() {
		ours[1].Close()
		ours[2].Close()
	})
	copies.Wait()
	limit.Stop()
	if status == 0 {
		return stdout.String(), nil
	}
	return stdout.String(), ended(ctx, status, strings.TrimSpace(stderr.String()))
}
