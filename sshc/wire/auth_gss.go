// auth_gss.go holds GSSAPIWithMICAuthMethod.

package wire

import (
	"errors"
	"fmt"

	"golang.org/x/crypto/ssh"
)

type gssAPIWithMICCallback struct {
	gssAPIClient GSSAPIClient
	target       string
}

// GSSAPIWithMICAuthMethod signs in with GSSAPI. The target is the name of the host.
func GSSAPIWithMICAuthMethod(gssAPIClient GSSAPIClient, target string) AuthMethod {
	if gssAPIClient == nil {
		panic("gss-api client must be not nil with enable gssapi-with-mic")
	}
	return &gssAPIWithMICCallback{gssAPIClient: gssAPIClient, target: target}
}

func (g *gssAPIWithMICCallback) method() string { return "gssapi-with-mic" }

type gssapiTokenMsg struct {
	Token []byte `sshtype:"61"`
}

type gssapiMICMsg struct {
	MIC []byte `sshtype:"66"`
}

type gssapiErrorMsg struct {
	Major    uint32 `sshtype:"64"`
	Minor    uint32
	Message  string
	Language string
}

// gssapiErrorTokenMsg is an error for the library of the other side.
type gssapiErrorTokenMsg struct {
	Token []byte `sshtype:"65"`
}

// gssRead reads the answers of the host, and keeps what it says of an error. The end of the try comes after that.
type gssRead struct {
	x    *authExchange
	said string
}

func (g *gssRead) next() ([]byte, error) {
	for {
		packet, err := g.x.readPacket()
		if err != nil {
			return nil, err
		}
		switch packet[0] {
		case msgUserAuthGSSAPIError:
			var msg gssapiErrorMsg
			if err := ssh.Unmarshal(packet, &msg); err != nil {
				return nil, err
			}
			g.said = msg.Message
		case msgUserAuthGSSAPIErrorToken:
			if g.said == "" {
				g.said = "it refuses the ticket"
			}
		default:
			return packet, nil
		}
	}
}

// ended is the end of the try, for a packet that is no token.
func (g *gssRead) ended(packet []byte) (authResult, []string, error) {
	result, methods, ok, err := outcome(packet)
	if !ok {
		return result, methods, unexpectedMessageError(msgUserAuthGSSAPIToken, packet[0])
	}
	if err == nil && result == authFailure && g.said != "" {
		err = fmt.Errorf("ssh: GSSAPI error of the host: %s", g.said)
	}
	return result, methods, err
}

func (g *gssAPIWithMICCallback) auth(x *authExchange) (authResult, []string, error) {
	mechanisms := ssh.Marshal(struct {
		Count uint32
		OID   []byte
	}{1, krb5OID})
	if err := x.request(g.method(), mechanisms); err != nil {
		return authFailure, nil, err
	}
	host := gssRead{x: x}
	packet, err := host.next()
	if err != nil {
		return authFailure, nil, err
	}
	if packet[0] != msgUserAuthGSSAPIReply {
		return host.ended(packet)
	}

	// Both sides trade tokens until the context is done.
	var token []byte
	defer g.gssAPIClient.DeleteSecContext()
	for {
		nextToken, needContinue, err := g.gssAPIClient.InitSecContext("host@"+g.target, token, false)
		if err != nil {
			return authFailure, nil, err
		}
		if len(nextToken) > 0 {
			if err := x.writePacket(ssh.Marshal(&gssapiTokenMsg{nextToken})); err != nil {
				return authFailure, nil, err
			}
		}
		if !needContinue {
			break
		}
		if packet, err = host.next(); err != nil {
			return authFailure, nil, err
		}
		if packet[0] != msgUserAuthGSSAPIToken {
			return host.ended(packet)
		}
		var msg gssapiTokenMsg
		if err := ssh.Unmarshal(packet, &msg); err != nil {
			return authFailure, nil, err
		}
		token = msg.Token
	}
	mic, err := g.gssAPIClient.GetMIC(x.signedData(g.method(), nil))
	if err != nil {
		return authFailure, nil, err
	}
	if err := x.writePacket(ssh.Marshal(&gssapiMICMsg{mic})); err != nil {
		return authFailure, nil, err
	}
	if packet, err = host.next(); err != nil {
		return authFailure, nil, err
	}
	return host.ended(packet)
}

type gssapiKeyexAuth struct{}

// GSSAPIKeyexAuthMethod signs in with the context of a GSSAPI key exchange. ClientConfig.GSSAPIKeyExchange turns that on.
func GSSAPIKeyexAuthMethod() AuthMethod { return gssapiKeyexAuth{} }

func (g gssapiKeyexAuth) method() string { return "gssapi-keyex" }

func (g gssapiKeyexAuth) auth(x *authExchange) (authResult, []string, error) {
	if x.c.transport.gss == nil {
		return authFailure, nil, errors.New("ssh: gssapi-keyex needs a GSSAPI key exchange")
	}
	mic, err := x.c.transport.gss.mic(x.signedData(g.method(), nil))
	if err != nil {
		return authFailure, nil, err
	}
	if err := x.request(g.method(), wireString(mic)); err != nil {
		return authFailure, nil, err
	}
	return x.finish()
}
