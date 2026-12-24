// handshake_kex.go holds kexLoop.

package wire

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	extInfoClient   = "ext-info-c"
	kexStrictClient = "kex-strict-c-v00@openssh.com"
	kexStrictServer = "kex-strict-s-v00@openssh.com"
)

// kexLoop runs one key exchange after the other.
func (t *handshakeTransport) kexLoop() {
write:
	for t.getWriteError() == nil {
		var request *pendingKex
		var sent bool

		for request == nil || !sent {
			var ok bool
			select {
			case request, ok = <-t.startKex:
				if !ok {
					break write
				}
			case <-t.requestKex:
			}

			if !sent {
				if err := t.sendKexInit(); err != nil {
					t.recordWriteError(err)
					break
				}
				sent = true
			}
		}

		if err := t.getWriteError(); err != nil {
			if request != nil {
				request.done <- err
			}
			break
		}

		// The host sends no kexInit before readLoop gets request.done, so startKex can wait.
		err := t.enterKeyExchange(request.otherInit)
		t.endKeyExchange(request, err)
	}

	t.clock.stop()

	// readLoop fails on this.
	t.conn.Close()

	for request := range t.startKex {
		request.done <- t.getWriteError()
	}

	close(t.kexLoopDone)
}

// endKeyExchange lets the packets go that waited for the new keys.
func (t *handshakeTransport) endKeyExchange(request *pendingKex, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.writeError = err
	t.sentInitPacket = nil
	t.sentInitMsg = nil

	t.resetWriteThresholds()
	t.clock.reset()

	// This key exchange answers a request that came while it ran. readLoop still waits, so none is lost.
	select {
	case <-t.requestKex:
	default:
	}

	request.done <- t.writeError

	// These packets do not count, or they could start the next key exchange at once.
	if t.writeError == nil {
		for _, p := range t.pendingPackets {
			if t.writeError = t.conn.writePacket(p); t.writeError != nil {
				break
			}
		}
	}
	t.pendingPackets = t.pendingPackets[:0]
	t.writeCond.Broadcast()
}

// software is the name and the release in a version line.
func software(version []byte) string {
	_, rest, _ := strings.Cut(string(version), "-")
	_, name, _ := strings.Cut(rest, "-")
	return name
}

// keyExchanges are the methods to offer.
func (t *handshakeTransport) keyExchanges() []string {
	names, host := slices.Clone(t.config.KeyExchanges), software(t.serverVersion)
	if strings.HasPrefix(host, "OpenSSH_6.5") || strings.HasPrefix(host, "OpenSSH_6.6") && !strings.HasPrefix(host, "OpenSSH_6.6.1") {
		names = slices.DeleteFunc(names, func(name string) bool { return name == KeyExchangeCurve25519LibSSH })
	}
	return names
}

// groupBits is the size of group to ask for. Cisco's server refuses a larger one than this.
func (t *handshakeTransport) groupBits(algs *NegotiatedAlgorithms) uint32 {
	if strings.HasPrefix(software(t.serverVersion), "Cisco-1.") {
		return min(algs.groupBits(), 4096)
	}
	return algs.groupBits()
}

// sendKexInit starts a key exchange, or answers one. It sends nothing when it did already.
func (t *handshakeTransport) sendKexInit() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sentInitMsg != nil {
		return nil
	}

	msg := &kexInitMsg{
		KexAlgos:                t.keyExchanges(),
		ServerHostKeyAlgos:      t.hostKeyAlgorithms,
		CiphersClientServer:     t.config.Ciphers,
		CiphersServerClient:     t.config.Ciphers,
		MACsClientServer:        t.config.MACs,
		MACsServerClient:        t.config.MACs,
		CompressionClientServer: t.config.Compressions,
		CompressionServerClient: t.config.Compressions,
	}
	if _, err := io.ReadFull(t.config.Rand, msg.Cookie[:]); err != nil {
		return err
	}
	if t.gss != nil {
		msg.KexAlgos = append(t.gss.names(), msg.KexAlgos...)
		msg.ServerHostKeyAlgos = append(slices.Clone(msg.ServerHostKeyAlgos), hostKeyNull)
	}
	if t.first == nil {
		// These names ask for msgExtInfo and for strict mode.
		msg.KexAlgos = append(msg.KexAlgos, extInfoClient, kexStrictClient)
	}

	packet := ssh.Marshal(msg)

	// writePacket changes the bytes it gets.
	if err := t.conn.writePacket(slices.Clone(packet)); err != nil {
		return err
	}

	t.sentInitMsg = msg
	t.sentInitPacket = packet

	return nil
}

func (t *handshakeTransport) enterKeyExchange(otherInitPacket []byte) error {
	serverInit := &kexInitMsg{}
	if err := ssh.Unmarshal(otherInitPacket, serverInit); err != nil {
		return err
	}
	clientInit := t.sentInitMsg

	algs, err := findAgreedAlgorithms(clientInit, serverInit)
	if err != nil {
		return err
	}

	firstKeyExchange := t.first == nil
	if firstKeyExchange && slices.Contains(serverInit.KexAlgos, kexStrictServer) {
		t.strictMode = true
		if err := t.conn.setStrictMode(); err != nil {
			return err
		}
	}

	if serverInit.FirstKexFollows && (clientInit.KexAlgos[0] != serverInit.KexAlgos[0] || clientInit.ServerHostKeyAlgos[0] != serverInit.ServerHostKeyAlgos[0]) {
		if _, err := t.conn.readPacket(); err != nil {
			return err
		}
	}

	kex := kexAlgoMap[algs.KeyExchange]
	if kex == nil && t.gss != nil {
		kex = t.gss.method(algs.KeyExchange)
	}
	if kex == nil {
		return fmt.Errorf("ssh: unexpected key exchange algorithm %v", algs.KeyExchange)
	}

	result, hostKey, err := t.exchange(kex, algs, &kexRun{
		conn: t.conn, rand: t.config.Rand, groupBits: t.groupBits(algs),
		magics: &handshakeMagics{
			clientVersion: t.clientVersion,
			serverVersion: t.serverVersion,
			clientKexInit: t.sentInitPacket,
			serverKexInit: otherInitPacket,
		},
	})
	if err != nil {
		return err
	}

	if firstKeyExchange {
		t.first = &firstExchange{
			hostKey: hostKey, hostKeyBlob: result.HostKey, hash: result.H, signature: result.Signature,
		}
	}
	result.SessionID = t.first.hash

	if err := t.conn.prepareKeyChange(algs, result); err != nil {
		return err
	}
	if err = t.conn.writePacket([]byte{msgNewKeys}); err != nil {
		return err
	}

	if packet, err := t.conn.readPacket(); err != nil {
		return err
	} else if packet[0] != msgNewKeys {
		return unexpectedMessageError(msgNewKeys, packet[0])
	}

	if firstKeyExchange {
		t.conn.setInitialKEXDone()
	}

	t.algorithms.Store(algs)

	return nil
}

// exchange runs a method and makes sure of the host. The host key is nil when GSSAPI proves a host with none.
func (t *handshakeTransport) exchange(kex kexAlgorithm, algs *NegotiatedAlgorithms, x *kexRun) (*kexResult, PublicKey, error) {
	result, err := kex.Client(x)
	if err != nil {
		return nil, nil, err
	}
	if result.proven && len(result.HostKey) == 0 {
		return result, nil, nil
	}

	hostKey, err := ssh.ParsePublicKey(result.HostKey)
	if err != nil {
		return nil, nil, err
	}

	if !result.proven {
		if err := verifyHostKeySignature(hostKey, algs.HostKey, result); err != nil {
			return nil, nil, err
		}
		if keyID(result.HostKey) != t.acceptedHostKey {
			if err := t.hostKeyCallback(t.dialAddress, t.remoteAddr, hostKey); err != nil {
				return nil, nil, err
			}
		}
	}
	t.acceptedHostKey = keyID(result.HostKey)

	return result, hostKey, nil
}

// verifyHostKeySignature checks the host's signature. The algorithm can be one of a certificate.
func verifyHostKeySignature(hostKey PublicKey, algo string, result *kexResult) error {
	sig, ok := parseSignature(result.Signature)
	if !ok {
		return errors.New("ssh: signature parse error")
	}

	if a := underlyingAlgo(algo); sig.Format != a {
		return fmt.Errorf("ssh: invalid signature algorithm %q, expected %q", sig.Format, a)
	}

	return hostKey.Verify(result.H, sig)
}
