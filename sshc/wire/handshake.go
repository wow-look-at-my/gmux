// handshake.go holds firstExchange.

package wire

import (
	"crypto/sha256"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
)

const (
	// chanSize is how many packets wait between parts of a connection.
	chanSize = 16

	// maxPendingPackets is how many packets wait for the end of a key exchange.
	maxPendingPackets = 64

	// packetRekeyThreshold keeps the packet counters from an overflow.
	packetRekeyThreshold = 1 << 31
)

// firstExchange is what the first key exchange of a connection proved. It does not change later.
type firstExchange struct {
	hostKey     PublicKey
	hostKeyBlob []byte
	hash        []byte
	signature   []byte
}

// handshakeTransport runs the key exchanges on a transport. Its writePacket is safe for concurrent use.
type handshakeTransport struct {
	conn   *transport
	config *Config

	serverVersion []byte
	clientVersion []byte

	hostKeyAlgorithms []string

	// incoming closes on a read error, after readError is set.
	incoming  chan []byte
	readError error

	mu sync.Mutex
	// writeCond tells of the end of a key exchange, and of a write error.
	writeCond      *sync.Cond
	writeError     error
	sentInitPacket []byte
	sentInitMsg    *kexInitMsg
	// pendingPackets wait for the end of the key exchange that runs.
	pendingPackets   [][]byte
	writePacketsLeft uint32
	writeBytesLeft   int64

	// requestKex asks the write side to start a key exchange.
	requestKex chan struct{}
	clock      *rekeyClock

	// startKex has the host's kexInit packet for the write side.
	startKex    chan *pendingKex
	kexLoopDone chan struct{}

	hostKeyCallback HostKeyCallback
	dialAddress     string
	remoteAddr      net.Addr

	// acceptedHostKey is the hash of the last host key that was accepted.
	acceptedHostKey [sha256.Size]byte

	// algorithms are those of the last key exchange.
	algorithms atomic.Pointer[NegotiatedAlgorithms]

	// Only readLoop uses these counters.
	readPacketsLeft uint32
	readBytesLeft   int64

	// first is nil until the first key exchange is over. first.hash is the session ID.
	first *firstExchange

	// strictMode says that the host follows OpenSSH's strict key exchange.
	strictMode bool

	// signedIn says that the host let the user in. Before that, only the host asks for new keys.
	signedIn atomic.Bool

	// gss is nil when GSSAPI key exchange is off.
	gss *gssState
}

type pendingKex struct {
	otherInit []byte
	done      chan error
}

func newClientTransport(conn *transport, clientVersion, serverVersion []byte, config *ClientConfig, dialAddr string, addr net.Addr) *handshakeTransport {
	t := &handshakeTransport{
		conn:              conn,
		serverVersion:     serverVersion,
		clientVersion:     clientVersion,
		incoming:          make(chan []byte, chanSize),
		requestKex:        make(chan struct{}, 1),
		startKex:          make(chan *pendingKex),
		kexLoopDone:       make(chan struct{}),
		config:            &config.Config,
		dialAddress:       dialAddr,
		remoteAddr:        addr,
		hostKeyCallback:   config.HostKeyCallback,
		hostKeyAlgorithms: config.HostKeyAlgorithms,
	}
	if config.GSSAPIKeyExchange != nil {
		t.gss = &gssState{config: config.GSSAPIKeyExchange}
	}
	t.writeCond = sync.NewCond(&t.mu)
	t.clock = &rekeyClock{interval: config.RekeyInterval, request: t.requestKeyExchange}
	t.resetReadThresholds()
	t.resetWriteThresholds()

	// Every connection starts with a key exchange.
	t.requestKex <- struct{}{}
	go t.readLoop()
	go t.kexLoop()
	return t
}

func (t *handshakeTransport) getSessionID() []byte {
	if t.first == nil {
		return nil
	}
	return t.first.hash
}

func (t *handshakeTransport) getAlgorithms() NegotiatedAlgorithms {
	return *t.algorithms.Load()
}

// waitSession waits for the end of the first key exchange.
func (t *handshakeTransport) waitSession() error {
	p, err := t.readPacket()
	if err != nil {
		return err
	}
	if p[0] != msgNewKeys {
		return errors.New("ssh: first packet should be msgNewKeys")
	}
	return nil
}

func (t *handshakeTransport) readPacket() ([]byte, error) {
	p, ok := <-t.incoming
	if !ok {
		return nil, t.readError
	}
	return p, nil
}

func (t *handshakeTransport) readLoop() {
	first := true
	for {
		signedIn := t.signedIn.Load()
		p, err := t.readOnePacket(first)
		first = false
		if err == nil && signedIn && !knownAfterSignIn(p[0]) {
			// OpenSSH says that it does not know a message, and goes on.
			if err = t.writePacket(ssh.Marshal(&unimplementedMsg{t.conn.reader.seqNum - 1})); err == nil {
				continue
			}
		}
		if err != nil {
			t.readError = err
			close(t.incoming)
			break
		}
		// In the first key exchange of strict mode, a skipped message could hide a shifted sequence number.
		if !(t.first == nil && t.strictMode) && (p[0] == msgIgnore || p[0] == msgDebug) {
			continue
		}
		t.incoming <- p
	}

	// Writers stop too.
	t.recordWriteError(t.readError)

	// The write side can wait for this.
	close(t.startKex)
}

type unimplementedMsg struct {
	Sequence uint32 `sshtype:"3"`
}

// knownAfterSignIn reports whether a message has a place once the sign-in is over.
func knownAfterSignIn(kind byte) bool {
	switch kind {
	case msgIgnore, msgUnimplemented, msgDebug, msgGlobalRequest, msgRequestSuccess, msgRequestFailure, msgPing, msgPong:
		return true
	}
	return kind >= msgChannelOpen && kind <= msgChannelFailure
}

func (t *handshakeTransport) getWriteError() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.writeError
}

func (t *handshakeTransport) recordWriteError(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.writeError == nil && err != nil {
		t.writeError = err
		t.writeCond.Broadcast()
	}
}

// requestKeyExchange asks for new keys. OpenSSH waits for the sign-in too, as compression can start with it.
func (t *handshakeTransport) requestKeyExchange() {
	if !t.signedIn.Load() {
		return
	}
	select {
	case t.requestKex <- struct{}{}:
	default:
		// A request waits already.
	}
}

// rekeyBytes is how many bytes go one way with one key.
func (t *handshakeTransport) rekeyBytes(way func(*NegotiatedAlgorithms) *DirectionAlgorithms) int64 {
	limit := int64(1 << 30)
	if algs := t.algorithms.Load(); algs != nil {
		limit = way(algs).rekeyBytes()
	}
	if asked := t.config.RekeyThreshold; asked > 0 && asked < uint64(limit) {
		return int64(asked)
	}
	return limit
}

func (t *handshakeTransport) resetWriteThresholds() {
	t.writePacketsLeft = packetRekeyThreshold
	t.writeBytesLeft = t.rekeyBytes(func(a *NegotiatedAlgorithms) *DirectionAlgorithms { return &a.Write })
}

func (t *handshakeTransport) resetReadThresholds() {
	t.readPacketsLeft = packetRekeyThreshold
	t.readBytesLeft = t.rekeyBytes(func(a *NegotiatedAlgorithms) *DirectionAlgorithms { return &a.Read })
}

func (t *handshakeTransport) readOnePacket(first bool) ([]byte, error) {
	p, err := t.conn.readPacket()
	if err != nil {
		return nil, err
	}

	if t.readPacketsLeft > 0 {
		t.readPacketsLeft--
	} else {
		t.requestKeyExchange()
	}

	if t.readBytesLeft > 0 {
		t.readBytesLeft -= int64(len(p))
	} else {
		t.requestKeyExchange()
	}
	t.clock.packet()

	if first && p[0] != msgKexInit {
		return nil, errors.New("ssh: first packet should be msgKexInit")
	}

	if p[0] == msgUserAuthSuccess && !t.signedIn.Load() {
		// The next packet of each side can be compressed.
		t.mu.Lock()
		t.conn.setSignedIn()
		t.signedIn.Store(true)
		t.mu.Unlock()
	}

	if p[0] != msgKexInit {
		return p, nil
	}

	firstKex := t.first == nil
	kex := pendingKex{
		done:      make(chan error, 1),
		otherInit: p,
	}
	t.startKex <- &kex
	if err := <-kex.done; err != nil {
		return nil, err
	}

	t.resetReadThresholds()

	// Only waitSession hears of a key exchange, and only of the first.
	if firstKex {
		return []byte{msgNewKeys}, nil
	}
	return []byte{msgIgnore}, nil
}

// waitForRoom holds up a writer of data while a key exchange has its fill of packets that wait. Only data comes here:
// the read loop answers the host, and the key exchange ends only while that loop runs.
func (t *handshakeTransport) waitForRoom() {
	t.mu.Lock()
	defer t.mu.Unlock()
	for t.sentInitMsg != nil && t.writeError == nil && len(t.pendingPackets) >= maxPendingPackets {
		t.writeCond.Wait()
	}
}

func (t *handshakeTransport) writePacket(p []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()

	switch p[0] {
	case msgKexInit:
		return errors.New("ssh: only handshakeTransport can send kexInit")
	case msgNewKeys:
		return errors.New("ssh: only handshakeTransport can send newKeys")
	}

	if t.writeError != nil {
		return t.writeError
	}

	if t.sentInitMsg != nil {
		// The caller can use its buffer again.
		t.pendingPackets = append(t.pendingPackets, append([]byte(nil), p...))
		return nil
	}

	if t.writeBytesLeft > 0 {
		t.writeBytesLeft -= int64(len(p))
	} else {
		t.requestKeyExchange()
	}

	if t.writePacketsLeft > 0 {
		t.writePacketsLeft--
	} else {
		t.requestKeyExchange()
	}
	t.clock.packet()

	if err := t.conn.writePacket(p); err != nil {
		t.writeError = err
		t.writeCond.Broadcast()
		return err
	}

	return nil
}

func (t *handshakeTransport) Close() error {
	// readLoop fails on this, and then ends kexLoop.
	err := t.conn.Close()
	// It can also wait for a reader that is gone.
	for range t.incoming {
	}
	<-t.kexLoopDone
	return err
}
