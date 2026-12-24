// kcm.go holds kcmSocket.

package gss

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"time"
)

// kcmSocket is where the KCM daemons of sssd and of Heimdal listen.
const kcmSocket = "/var/run/.heim_org.h5l.kcm-socket"

// The operations of the KCM protocol that read.
const (
	kcmGetPrincipal     = 8
	kcmGetCredUUIDList  = 9
	kcmGetCredByUUID    = 10
	kcmGetCacheUUIDList = 18
	kcmGetCacheByUUID   = 19
	kcmGetDefaultCache  = 20
	kcmGetKDCOffset     = 22
)

const (
	kcmWait     = 10 * time.Second
	kcmMaxReply = 10 << 20
	uuidSize    = 16
)

// kcmError is a status that is not zero.
type kcmError int32

func (e kcmError) Error() string {
	return fmt.Sprintf("the KCM daemon answered with status %d", int32(e))
}

// kcm is one connection to the daemon.
type kcm struct{ conn net.Conn }

// call sends one operation. An argument is a name with its zero byte, or a UUID.
func (k kcm) call(op uint16, args ...[]byte) ([]byte, error) {
	body := binary.BigEndian.AppendUint16([]byte{2, 0}, op)
	for _, arg := range args {
		body = append(body, arg...)
	}
	message := append(binary.BigEndian.AppendUint32(nil, uint32(len(body))), body...)
	if _, err := k.conn.Write(message); err != nil {
		return nil, err
	}
	head := make([]byte, 8)
	if _, err := io.ReadFull(k.conn, head); err != nil {
		return nil, err
	}
	size, status := binary.BigEndian.Uint32(head), int32(binary.BigEndian.Uint32(head[4:]))
	if status != 0 {
		return nil, kcmError(status)
	}
	if size < 4 || size > kcmMaxReply {
		return nil, fmt.Errorf("the KCM daemon answered with %d bytes", size)
	}
	reply := make([]byte, size)
	if _, err := io.ReadFull(k.conn, reply); err != nil {
		return nil, err
	}
	// The connection has one status, and the operation has its own at the start of the reply.
	if status := int32(binary.BigEndian.Uint32(reply)); status != 0 {
		return nil, kcmError(status)
	}
	return reply[4:], nil
}

func zeroEnded(name string) []byte { return append([]byte(name), 0) }

// uuids asks for a list of identifiers.
func (k kcm) uuids(op uint16, args ...[]byte) ([][]byte, error) {
	reply, err := k.call(op, args...)
	if err != nil {
		return nil, err
	}
	var ids [][]byte
	for ; len(reply) >= uuidSize; reply = reply[uuidSize:] {
		ids = append(ids, reply[:uuidSize])
	}
	return ids, nil
}

// names lists the caches of the user, the default one first.
func (k kcm) names() ([]string, error) {
	reply, err := k.call(kcmGetDefaultCache)
	if err != nil {
		return nil, err
	}
	names := []string{strings.TrimRight(string(reply), "\x00")}
	ids, err := k.uuids(kcmGetCacheUUIDList)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		reply, err := k.call(kcmGetCacheByUUID, id)
		if _, gone := err.(kcmError); gone {
			continue
		}
		if err != nil {
			return nil, err
		}
		if name := strings.TrimRight(string(reply), "\x00"); name != names[0] {
			names = append(names, name)
		}
	}
	return names, nil
}

// cache reads one cache. A kcmError means that the daemon has no such cache.
func (k kcm) cache(name string) (*cache, error) {
	reply, err := k.call(kcmGetPrincipal, zeroEnded(name))
	if err != nil {
		return nil, err
	}
	c := &cache{name: "KCM:" + name}
	if c.owner, err = parsePrincipal(reply); err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	if reply, err := k.call(kcmGetKDCOffset, zeroEnded(name)); err == nil && len(reply) >= 4 {
		c.offset = time.Duration(int32(binary.BigEndian.Uint32(reply))) * time.Second
	}
	ids, err := k.uuids(kcmGetCredUUIDList, zeroEnded(name))
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		reply, err := k.call(kcmGetCredByUUID, zeroEnded(name), id)
		if _, gone := err.(kcmError); gone {
			continue
		}
		if err != nil {
			return nil, err
		}
		cred, err := parseCredential(reply)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.name, err)
		}
		if cred != nil {
			c.creds = append(c.creds, cred)
		}
	}
	return c, nil
}

// kcmCaches reads the caches of the KCM daemon, or only the one that is named.
func kcmCaches(conf config, name string) ([]*cache, error) {
	path := kcmSocket
	if set, ok := conf.root.first("libdefaults", "kcm_socket"); ok {
		path = set
	}
	conn, err := net.DialTimeout("unix", path, kcmWait)
	if err != nil {
		return nil, fmt.Errorf("%w: no KCM daemon answers: %w", ErrNoTickets, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(kcmWait))
	k := kcm{conn}
	names := []string{name}
	if name == "" {
		if names, err = k.names(); err != nil {
			return nil, noCache("KCM:", err)
		}
	}
	var found []*cache
	var last error
	for _, name := range names {
		c, err := k.cache(name)
		if err == nil {
			found = append(found, c)
			continue
		}
		if last = noCache("KCM:"+name, err); !errors.Is(last, ErrNoTickets) {
			return nil, last
		}
	}
	if len(found) > 0 {
		last = nil
	}
	return found, last
}

// noCache reads a status of the daemon as a cache that is not there.
func noCache(name string, err error) error {
	var status kcmError
	if errors.As(err, &status) {
		return fmt.Errorf("%w: %s: %w", ErrNoTickets, name, err)
	}
	return fmt.Errorf("%s: %w", name, err)
}
