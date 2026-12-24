// kex_gss.go holds krb5OID.

package wire

import (
	"crypto"
	"crypto/ecdh"
	"crypto/md5"
	"encoding/asn1"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
)

// krb5OID is Kerberos, the only mechanism OpenSSH has.
var krb5OID, _ = asn1.Marshal(asn1.ObjectIdentifier{1, 2, 840, 113554, 1, 2, 2})

// hostKeyNull is the host key algorithm of a host that only GSSAPI proves.
const hostKeyNull = "null"

// GSSAPIKeyExchangeClient is a GSSAPIClient that can also carry a key
// exchange.
type GSSAPIKeyExchangeClient interface {
	GSSAPIClient
	// VerifyMIC checks the host's MIC of a message.
	VerifyMIC(message, mic []byte) error
	// ContextFlags reports what a finished context has.
	ContextFlags() (mutual, integrity bool)
}

// GSSAPIKeyExchange turns on the key exchanges of RFC 4462 and RFC 8732.
type GSSAPIKeyExchange struct {
	Client GSSAPIKeyExchangeClient
	// Target is the name of the host, without a service.
	Target string
	// Delegate lends the user's credentials to the host.
	Delegate bool
	// Algorithms are names of GSSAPIKeyExchanges, the preferred one first. The default is all.
	Algorithms []string
}

// gssMethod is one key exchange over GSSAPI. The host picks the group when start is nil.
type gssMethod struct {
	name  string
	hash  crypto.Hash
	start startShare
}

var gssMethods = []gssMethod{
	{"gss-group14-sha256-", crypto.SHA256, group14.start},
	{"gss-group16-sha512-", crypto.SHA512, group16.start},
	{"gss-nistp256-sha256-", crypto.SHA256, startCurve(ecdh.P256())},
	{"gss-curve25519-sha256-", crypto.SHA256, startCurve(ecdh.X25519())},
	{"gss-group14-sha1-", crypto.SHA1, group14.start},
	{"gss-gex-sha1-", crypto.SHA1, nil},
}

// GSSAPIKeyExchanges lists the names that GSSAPIKeyExchange.Algorithms can have.
func GSSAPIKeyExchanges() []string {
	var names []string
	for _, method := range gssMethods {
		names = append(names, method.name)
	}
	return names
}

// gssSuffix ends the name of each method on the wire. It names the mechanism.
func gssSuffix() string {
	sum := md5.Sum(krb5OID)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func isGSSKeyExchange(name string) bool { return strings.HasPrefix(name, "gss-") }

// gssState is the GSSAPI side of one connection.
type gssState struct {
	config *GSSAPIKeyExchange
	mu     sync.Mutex
	// ready says that a key exchange left a context, which can sign the user in.
	ready    bool
	signedIn bool
}

// names are the methods to offer.
func (g *gssState) names() []string {
	wanted := g.config.Algorithms
	if len(wanted) == 0 {
		wanted = GSSAPIKeyExchanges()
	}
	var names []string
	for _, name := range wanted {
		if slices.ContainsFunc(gssMethods, func(m gssMethod) bool { return m.name == name }) {
			names = append(names, name+gssSuffix())
		}
	}
	return names
}

// method finds the method of a name on the wire.
func (g *gssState) method(name string) kexAlgorithm {
	for _, method := range gssMethods {
		if name == method.name+gssSuffix() {
			return &gssKex{method, g}
		}
	}
	return nil
}

// mic signs a message with the context of the key exchange.
func (g *gssState) mic(message []byte) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.ready {
		return nil, errors.New("ssh: there is no GSSAPI key exchange to sign in with")
	}
	return g.config.Client.GetMIC(message)
}

// endSignIn drops the context, which only the sign-in needs.
func (g *gssState) endSignIn() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.signedIn = true
	g.release()
}

func (g *gssState) release() {
	if g.ready {
		g.ready = false
		_ = g.config.Client.DeleteSecContext()
	}
}

type kexGSSInitMsg struct {
	Token []byte `sshtype:"30"`
	Share []byte
}

type kexGSSContinueMsg struct {
	Token []byte `sshtype:"31"`
}

type kexGSSCompleteMsg struct {
	Share    []byte `sshtype:"32"`
	MIC      []byte
	HasToken bool
	// Rest holds the last token when there is one.
	Rest []byte `ssh:"rest"`
}

type kexGSSHostKeyMsg struct {
	HostKey []byte `sshtype:"33"`
}

type kexGSSErrorMsg struct {
	Major    uint32 `sshtype:"34"`
	Minor    uint32
	Message  string
	Language string
}

// gssKex runs one method for a connection.
type gssKex struct {
	gssMethod
	state *gssState
}

func (k *gssKex) Client(x *kexRun) (*kexResult, error) {
	k.state.mu.Lock()
	defer k.state.mu.Unlock()
	k.state.release()

	start, parts := k.start, []byte(nil)
	if start == nil {
		group, chosen, err := x.chooseGroup(msgKexGSSGroupRequest, msgKexGSSGroup)
		if err != nil {
			return nil, err
		}
		start, parts = group.start, chosen
	}
	mine, err := start(x.rand)
	if err != nil {
		return nil, err
	}
	// The context exists from the first call on, so an error has to drop it too.
	k.state.ready = true
	result, err := k.run(x, mine, parts)
	if err != nil || k.state.signedIn {
		k.state.release()
	}
	return result, err
}

func (k *gssKex) run(x *kexRun, mine *share, parts []byte) (*kexResult, error) {
	hostKey, done, err := k.talk(x.conn, mine.public)
	if err != nil {
		return nil, err
	}
	client := k.state.config.Client
	if mutual, integrity := client.ContextFlags(); !mutual || !integrity {
		return nil, errors.New("ssh: the GSSAPI context lacks mutual authentication or integrity")
	}
	secret, err := mine.agree(done.Share)
	if err != nil {
		return nil, err
	}
	h := x.exchangeHash(k.hash, hostKey, parts, mine.public, done.Share, secret)
	if err := client.VerifyMIC(h, done.MIC); err != nil {
		return nil, fmt.Errorf("ssh: the host's GSSAPI proof is wrong: %w", err)
	}
	return &kexResult{H: h, K: secret, HostKey: hostKey, Hash: k.hash, proven: true}, nil
}

// talk trades tokens with the host until both contexts are done.
func (k *gssKex) talk(conn packetConn, public []byte) (hostKey []byte, done *kexGSSCompleteMsg, err error) {
	config := k.state.config
	next := func(token []byte) ([]byte, bool, error) {
		return config.Client.InitSecContext("host@"+config.Target, token, config.Delegate)
	}
	token, more, err := next(nil)
	if err != nil {
		return nil, nil, err
	}
	if len(token) == 0 {
		return nil, nil, errors.New("ssh: GSSAPI made no first token")
	}
	if err := conn.writePacket(ssh.Marshal(&kexGSSInitMsg{token, public})); err != nil {
		return nil, nil, err
	}
	for first := true; ; first = false {
		packet, err := conn.readPacket()
		if err != nil {
			return nil, nil, err
		}
		switch packet[0] {
		case msgKexGSSHostKey:
			var msg kexGSSHostKeyMsg
			if err := ssh.Unmarshal(packet, &msg); err != nil {
				return nil, nil, err
			}
			if !first {
				return nil, nil, errors.New("ssh: the GSSAPI host key came late")
			}
			hostKey = msg.HostKey
		case msgKexGSSContinue:
			var msg kexGSSContinueMsg
			if err := ssh.Unmarshal(packet, &msg); err != nil {
				return nil, nil, err
			}
			if !more {
				return nil, nil, errors.New("ssh: a GSSAPI token came after the last one")
			}
			if token, more, err = next(msg.Token); err != nil {
				return nil, nil, err
			}
			if len(token) > 0 {
				if err := conn.writePacket(ssh.Marshal(&kexGSSContinueMsg{token})); err != nil {
					return nil, nil, err
				}
			}
		case msgKexGSSComplete:
			done = new(kexGSSCompleteMsg)
			if err := ssh.Unmarshal(packet, done); err != nil {
				return nil, nil, err
			}
			if done.HasToken {
				last, rest, ok := parseString(done.Rest)
				if !ok || len(rest) > 0 {
					return nil, nil, parseError(msgKexGSSComplete)
				}
				if !more {
					return nil, nil, errors.New("ssh: a GSSAPI token came after the last one")
				}
				if _, more, err = next(last); err != nil {
					return nil, nil, err
				}
			}
			if more {
				return nil, nil, errors.New("ssh: the host ended the GSSAPI exchange early")
			}
			return hostKey, done, nil
		case msgKexGSSError:
			var msg kexGSSErrorMsg
			if err := ssh.Unmarshal(packet, &msg); err != nil {
				return nil, nil, err
			}
			return nil, nil, fmt.Errorf("ssh: GSSAPI error %d.%d of the host: %q", msg.Major, msg.Minor, msg.Message)
		default:
			return nil, nil, unexpectedMessageError(msgKexGSSComplete, packet[0])
		}
	}
}
