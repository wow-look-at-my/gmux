// transport.go holds packetConn.

package wire

import (
	"bufio"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

// packetConn carries whole packets.
type packetConn interface {
	// writePacket encrypts and sends a packet. It can change the packet's bytes.
	writePacket(packet []byte) error

	// readPacket waits for the next packet, which is never empty.
	readPacket() ([]byte, error)

	Close() error
}

// transport is the packet protocol over a stream.
type transport struct {
	reader connectionState
	writer connectionState

	bufReader *bufio.Reader
	bufWriter *bufio.Writer
	rand      io.Reader
	io.Closer

	strictMode     bool
	initialKEXDone bool
}

// packetCipher encrypts and authenticates packets of one direction.
type packetCipher interface {
	// writeCipherPacket encrypts the packet in place and writes it to w.
	writeCipherPacket(seqnum uint32, w io.Writer, rand io.Reader, packet []byte) error

	// readCipherPacket reads and decrypts a packet. The next call can overwrite it.
	readCipherPacket(seqnum uint32, r io.Reader) ([]byte, error)
}

// packetCodec compresses or expands the payloads of one direction, as one stream.
type packetCodec interface {
	// process returns a payload that the next call can overwrite.
	process(payload []byte) ([]byte, error)
}

// newKeys is what one direction uses after its next msgNewKeys.
type newKeys struct {
	packetCipher
	compression string
}

// connectionState is one direction of the transport.
type connectionState struct {
	packetCipher
	seqNum           uint32
	dir              direction
	pendingKeyChange chan newKeys

	compression string
	// codec is nil while the direction does not compress.
	codec    packetCodec
	newCodec func() packetCodec
	signedIn bool
}

// change takes the pending keys. Compression starts afresh with them.
func (s *connectionState) change(strictMode bool) error {
	select {
	case keys := <-s.pendingKeyChange:
		s.packetCipher, s.compression, s.codec = keys.packetCipher, keys.compression, nil
		s.startCodec()
		if strictMode {
			s.seqNum = 0
		}
		return nil
	default:
		return errors.New("ssh: got bogus newkeys message")
	}
}

// startCodec starts the agreed compression when its time has come.
func (s *connectionState) startCodec() {
	if s.codec == nil && (s.compression == InsecureCompressionZlib || s.compression == CompressionZlibOpenSSH && s.signedIn) {
		s.codec = s.newCodec()
	}
}

// setSignedIn starts the compression that waits for the sign-in.
func (t *transport) setSignedIn() {
	for _, s := range []*connectionState{&t.reader, &t.writer} {
		s.signedIn = true
		s.startCodec()
	}
}

// setStrictMode resets the sequence numbers at each msgNewKeys from now on.
func (t *transport) setStrictMode() error {
	if t.reader.seqNum != 1 {
		return errors.New("ssh: sequence number != 1 when strict KEX mode requested")
	}
	t.strictMode = true
	return nil
}

func (t *transport) setInitialKEXDone() {
	t.initialKEXDone = true
}

// prepareKeyChange makes the keys that the next msgNewKeys of each direction puts in use.
func (t *transport) prepareKeyChange(algs *NegotiatedAlgorithms, kexResult *kexResult) error {
	for _, half := range []struct {
		state *connectionState
		algs  DirectionAlgorithms
	}{{&t.reader, algs.Read}, {&t.writer, algs.Write}} {
		ciph, err := newPacketCipher(half.state.dir, half.algs, kexResult)
		if err != nil {
			return err
		}
		select {
		case half.state.pendingKeyChange <- newKeys{ciph, half.algs.Compression}:
		default:
			return errors.New("ssh: a key change is pending")
		}
	}
	return nil
}

func (t *transport) readPacket() (p []byte, err error) {
	for {
		p, err = t.reader.readPacket(t.bufReader, t.strictMode)
		if err != nil {
			break
		}
		// In strict mode the first key exchange has to see msgIgnore and msgDebug.
		if (t.strictMode && !t.initialKEXDone) || (p[0] != msgIgnore && p[0] != msgDebug) {
			break
		}
	}
	return p, err
}

func (s *connectionState) readPacket(r *bufio.Reader, strictMode bool) ([]byte, error) {
	packet, err := s.packetCipher.readCipherPacket(s.seqNum, r)
	s.seqNum++
	if err == nil && s.codec != nil {
		packet, err = s.codec.process(packet)
	}
	if err != nil {
		return nil, err
	}
	if len(packet) == 0 {
		return nil, errors.New("ssh: zero length packet")
	}

	switch packet[0] {
	case msgNewKeys:
		if err := s.change(strictMode); err != nil {
			return nil, err
		}
	case msgDisconnect:
		var msg disconnectMsg
		if err := ssh.Unmarshal(packet, &msg); err != nil {
			return nil, err
		}
		return nil, &msg
	}

	// The packet can be in a buffer of the cipher.
	return append([]byte(nil), packet...), nil
}

func (t *transport) writePacket(packet []byte) error {
	return t.writer.writePacket(t.bufWriter, t.rand, packet, t.strictMode)
}

func (s *connectionState) writePacket(w *bufio.Writer, rand io.Reader, packet []byte, strictMode bool) error {
	changeKeys := len(packet) > 0 && packet[0] == msgNewKeys
	if s.codec != nil {
		var err error
		if packet, err = s.codec.process(packet); err != nil {
			return err
		}
	}
	if err := s.packetCipher.writeCipherPacket(s.seqNum, w, rand, packet); err != nil {
		return err
	}
	if err := w.Flush(); err != nil {
		return err
	}
	s.seqNum++
	if changeKeys {
		return s.change(strictMode)
	}
	return nil
}

func newTransport(rwc io.ReadWriteCloser, rand io.Reader) *transport {
	state := func(dir direction, codec func() packetCodec) connectionState {
		return connectionState{
			packetCipher:     &streamPacketCipher{cipher: noneCipher{}},
			dir:              dir,
			pendingKeyChange: make(chan newKeys, 1),
			newCodec:         codec,
		}
	}
	return &transport{
		bufReader: bufio.NewReader(rwc),
		bufWriter: bufio.NewWriter(rwc),
		rand:      rand,
		reader:    state(serverKeys, func() packetCodec { return new(inflater) }),
		writer:    state(clientKeys, func() packetCodec { return newDeflater() }),
		Closer:    rwc,
	}
}

// direction has the letters that key derivation uses for one direction.
type direction struct {
	ivTag     []byte
	keyTag    []byte
	macKeyTag []byte
}

var (
	serverKeys = direction{[]byte{'B'}, []byte{'D'}, []byte{'F'}}
	clientKeys = direction{[]byte{'A'}, []byte{'C'}, []byte{'E'}}
)

// newPacketCipher makes the cipher of one direction with keys of a key exchange.
func newPacketCipher(d direction, algs DirectionAlgorithms, kex *kexResult) (packetCipher, error) {
	mode := cipherModes[algs.Cipher]
	if mode == nil {
		return nil, fmt.Errorf("ssh: unsupported cipher %v", algs.Cipher)
	}

	iv := make([]byte, mode.ivSize)
	key := make([]byte, mode.keySize)
	generateKeyMaterial(iv, d.ivTag, kex)
	generateKeyMaterial(key, d.keyTag, kex)

	var macKey []byte
	if !aeadCiphers.Contains(algs.Cipher) {
		mac := macModes[algs.MAC]
		if mac == nil {
			return nil, fmt.Errorf("ssh: unsupported MAC %v", algs.MAC)
		}
		macKey = make([]byte, mac.keySize)
		generateKeyMaterial(macKey, d.macKeyTag, kex)
	}

	return mode.create(key, iv, macKey, algs)
}

func generateKeyMaterial(out, tag []byte, r *kexResult) {
	var digestsSoFar []byte

	h := r.Hash.New()
	for len(out) > 0 {
		h.Reset()
		h.Write(r.K)
		h.Write(r.H)

		if len(digestsSoFar) == 0 {
			h.Write(tag)
			h.Write(r.SessionID)
		} else {
			h.Write(digestsSoFar)
		}

		digest := h.Sum(nil)
		n := copy(out, digest)
		out = out[n:]
		if len(out) > 0 {
			digestsSoFar = append(digestsSoFar, digest...)
		}
	}
}
