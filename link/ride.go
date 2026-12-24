// ride.go runs sessions on the control master gmux owns for a host. Such a session starts no ssh on this machine.

package link

import (
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/sshmux"
)

// MasterRuns reports whether the control master gmux owns for an "ssh" transport runs. A master that gives no
// answer before ctx is done runs.
func (t Transport) MasterRuns(ctx context.Context) bool {
	if t.Native.Live() {
		return true
	}
	if t.Kind != "ssh" || t.Master == "" {
		return false
	}
	return sshmux.Runs(ctx, t.Master)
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
	r, err := sshmux.Start(ctx, t.Master, sshmux.Command{Line: remoteLine(remote), Files: theirs})
	if err != nil {
		if ctx.Err() != nil {
			return "", &OnceError{Failure: Network, Status: -1, Message: "no answer in time"}
		}
		return "", &OnceError{Failure: Network, Status: -1, Message: cut(err.Error())}
	}
	defer context.AfterFunc(ctx, r.Close)()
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
	status := r.Wait()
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
