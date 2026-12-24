// auth.go holds maxAuthClientTried.

package wire

import (
	"errors"
	"fmt"
	"io"
	"slices"

	"golang.org/x/crypto/ssh"
)

type authResult int

const (
	authFailure authResult = iota
	authPartialSuccess
	authSuccess
)

// maxAuthClientTried is how many tries a sign-in has, so that an AuthCallback cannot go on forever.
const maxAuthClientTried = 64

// ClientAuthContext is where a sign-in is. An AuthCallback gets it.
type ClientAuthContext struct {
	// Metadata is the connection. It has the host key and the session ID, as an agent needs them for session-bind.
	Metadata HandshakeMetadata

	// Algorithms are the ones both sides agreed on.
	Algorithms NegotiatedAlgorithms

	// AllowedMethods are the ways to sign in that the host takes now.
	AllowedMethods []string

	// PartialSuccessMethods are the ways that worked, where the host wants more than one.
	PartialSuccessMethods []string

	// TriedMethods are the ways that failed, one entry for each try.
	TriedMethods []string
}

// ClientAuthCallback picks the next way to sign in. With no way and no error, ClientConfig.Auth has the next one.
type ClientAuthCallback func(ctx *ClientAuthContext) (AuthMethod, error)

// An AuthMethod is one way to sign in. CustomAuth makes one outside this package.
type AuthMethod interface {
	// auth tries to sign in. The names are the ways the host takes next. Nil leaves them as they were.
	auth(x *authExchange) (authResult, []string, error)

	// method is the name of the way in the protocol.
	method() string
}

// clientAuthenticate signs in, by RFC 4252.
func (c *connection) clientAuthenticate(config *ClientConfig) error {
	x := &authExchange{c: c, config: config}
	if err := x.writePacket(ssh.Marshal(&serviceRequestMsg{serviceUserAuth})); err != nil {
		return err
	}
	packet, err := x.readPacket()
	if err != nil {
		return err
	}
	// Some old hosts leave out the name of the service, and OpenSSH takes that.
	if len(packet) != 1 || packet[0] != msgServiceAccept {
		var serviceAccept serviceAcceptMsg
		if err := ssh.Unmarshal(packet, &serviceAccept); err != nil {
			return err
		}
	}

	// The method none comes first. Its answer names the ways the host takes.
	var tried []string
	var lastMethods []string
	var partialSuccess []string

	for auth := AuthMethod(noneAuth{}); auth != nil; {
		ok, methods, err := auth.auth(x)
		if x.broken != nil {
			return x.broken
		}
		if err != nil {
			// The error counts only when no other way is left.
			ok = authFailure
		}

		switch ok {
		case authSuccess:
			return nil
		case authPartialSuccess:
			partialSuccess = append(partialSuccess, auth.method())
		case authFailure:
			tried = append(tried, auth.method())
		}
		if len(partialSuccess)+len(tried) > maxAuthClientTried {
			return fmt.Errorf("ssh: too many authentication attempts (%d), aborting",
				len(partialSuccess)+len(tried))
		}

		if methods == nil {
			methods = lastMethods
		}
		lastMethods = methods

		if config.AuthCallback != nil {
			altAuth, cbErr := config.AuthCallback(&ClientAuthContext{
				Metadata:              c,
				Algorithms:            c.Algorithms(),
				AllowedMethods:        slices.Clone(methods),
				PartialSuccessMethods: slices.Clone(partialSuccess),
				TriedMethods:          slices.Clone(tried),
			})
			if cbErr != nil {
				return cbErr
			}
			if altAuth != nil {
				auth = altAuth
				continue
			}
		}

		auth = nil
		for _, a := range config.Auth {
			if !slices.Contains(tried, a.method()) && slices.Contains(methods, a.method()) {
				auth = a
				break
			}
		}

		if auth == nil && err != nil {
			return err
		}
	}
	return fmt.Errorf("ssh: unable to authenticate, attempted methods %v, no supported methods remain", tried)
}

// authExchange is the sign-in of one connection.
type authExchange struct {
	c      *connection
	config *ClientConfig
	// infos counts the msgExtInfo messages of the host.
	infos int
	// broken is why the connection itself ended.
	broken error
}

func (x *authExchange) writePacket(packet []byte) error {
	err := x.c.transport.writePacket(packet)
	if err != nil {
		x.broken = err
	}
	return err
}

// next waits for a packet of the host.
func (x *authExchange) next() ([]byte, error) {
	if x.config.Waits != nil {
		x.config.Waits(true)
		defer x.config.Waits(false)
	}
	packet, err := x.c.transport.readPacket()
	if err != nil {
		x.broken = err
	}
	return packet, err
}

// readPacket returns the next packet that a way to sign in has to see. It takes banners and extensions itself.
func (x *authExchange) readPacket() ([]byte, error) {
	for {
		packet, err := x.next()
		if err != nil {
			return nil, err
		}
		switch packet[0] {
		case msgUserAuthBanner:
			var msg userAuthBannerMsg
			if err := ssh.Unmarshal(packet, &msg); err != nil {
				return nil, err
			}
			if x.config.BannerCallback != nil {
				if err := x.config.BannerCallback(msg.Message); err != nil {
					return nil, err
				}
			}
		case msgExtInfo:
			if err := x.addExtensions(packet); err != nil {
				return nil, err
			}
		case msgPing, msgPong, msgUnimplemented:
			// OpenSSH too answers no ping before the sign-in is over.
		default:
			return packet, nil
		}
	}
}

const (
	// maxExtInfos is one message after the first key exchange, and one before the end of the sign-in.
	maxExtInfos   = 2
	maxExtensions = 1024

	extServerSigAlgs = "server-sig-algs"
	extHostBound     = "publickey-hostbound@openssh.com"
	extPing          = "ping@openssh.com"
)

// addExtensions keeps what a msgExtInfo message says, RFC 8308.
func (x *authExchange) addExtensions(packet []byte) error {
	if x.infos++; x.infos > maxExtInfos {
		return unexpectedMessageError(msgUserAuthSuccess, msgExtInfo)
	}
	var msg extInfoMsg
	if err := ssh.Unmarshal(packet, &msg); err != nil {
		return err
	}
	if msg.NumExtensions >= maxExtensions {
		return parseError(msgExtInfo)
	}
	rest := msg.Payload
	for range msg.NumExtensions {
		name, value, ok := []byte(nil), []byte(nil), false
		if name, rest, ok = parseString(rest); !ok {
			return parseError(msgExtInfo)
		}
		if value, rest, ok = parseString(rest); !ok {
			return parseError(msgExtInfo)
		}
		if x.infos > 1 && (string(name) == extHostBound || string(name) == extPing) {
			// Only the first message can turn these on.
			continue
		}
		x.c.extensions[string(name)] = value
	}
	return nil
}

// request sends a request of a way to sign in. The payload is what comes after the name of the way.
func (x *authExchange) request(method string, payload []byte) error {
	return x.writePacket(ssh.Marshal(&userAuthRequestMsg{
		User: x.c.user, Service: serviceSSH, Method: method, Payload: payload,
	}))
}

// signedData is a request as a signature covers it: the session ID and then the message.
func (x *authExchange) signedData(method string, payload []byte) []byte {
	return append(wireString(x.c.sessionID), ssh.Marshal(&userAuthRequestMsg{
		User: x.c.user, Service: serviceSSH, Method: method, Payload: payload,
	})...)
}

// outcome reads the packet that ends a try. It reports false for any other packet.
func outcome(packet []byte) (authResult, []string, bool, error) {
	switch packet[0] {
	case msgUserAuthSuccess:
		return authSuccess, nil, true, nil
	case msgUserAuthFailure:
		var msg userAuthFailureMsg
		if err := ssh.Unmarshal(packet, &msg); err != nil {
			return authFailure, nil, true, err
		}
		if msg.PartialSuccess {
			return authPartialSuccess, msg.Methods, true, nil
		}
		return authFailure, msg.Methods, true, nil
	default:
		return authFailure, nil, false, nil
	}
}

// finish waits for the end of a try.
func (x *authExchange) finish() (authResult, []string, error) {
	packet, err := x.readPacket()
	if err != nil {
		return authFailure, nil, err
	}
	result, methods, ok, err := outcome(packet)
	if !ok {
		return authFailure, nil, unexpectedMessageError(msgUserAuthSuccess, packet[0])
	}
	return result, methods, err
}

type noneAuth struct{}

func (noneAuth) auth(x *authExchange) (authResult, []string, error) {
	if err := x.request("none", nil); err != nil {
		return authFailure, nil, err
	}
	return x.finish()
}

func (noneAuth) method() string { return "none" }

type retryableAuthMethod struct {
	AuthMethod
	maxTries int
}

func (r *retryableAuthMethod) auth(x *authExchange) (ok authResult, methods []string, err error) {
	for i := 0; r.maxTries <= 0 || i < r.maxTries; i++ {
		ok, methods, err = r.AuthMethod.auth(x)
		if ok != authFailure || err != nil || methods != nil && !slices.Contains(methods, r.method()) {
			return ok, methods, err
		}
	}
	return ok, methods, err
}

// RetryableAuthMethod tries a way to sign in up to maxTries times before it counts as failed. Zero is no limit.
func RetryableAuthMethod(auth AuthMethod, maxTries int) AuthMethod {
	return &retryableAuthMethod{auth, maxTries}
}

// AuthExchange is what a CustomAuth talks to the host with.
type AuthExchange interface {
	// Metadata is the connection, with the session ID, the user and the host key.
	Metadata() HandshakeMetadata

	// WritePacket sends a message of the sign-in, and refuses any other.
	WritePacket(packet []byte) error

	// ReadPacket returns the next message of the sign-in. After a success it returns io.EOF.
	ReadPacket() ([]byte, error)
}

type customAuth struct {
	name string
	run  func(AuthExchange) error
}

// CustomAuth is a way to sign in that the caller writes. When run returns,
// the last message it read says how the try ended.
func CustomAuth(method string, run func(AuthExchange) error) AuthMethod {
	return &customAuth{method, run}
}

func (a *customAuth) method() string { return a.name }

func (a *customAuth) auth(x *authExchange) (authResult, []string, error) {
	custom := &customExchange{x: x}
	if err := a.run(custom); err != nil && !(custom.over && custom.result == authSuccess) {
		return authFailure, custom.methods, err
	}
	if custom.over {
		return custom.result, custom.methods, nil
	}
	return x.finish()
}

// customExchange keeps how the last try ended.
type customExchange struct {
	x       *authExchange
	over    bool
	result  authResult
	methods []string
}

func (e *customExchange) Metadata() HandshakeMetadata { return e.x.c }

func (e *customExchange) WritePacket(packet []byte) error {
	if len(packet) == 0 || packet[0] < msgUserAuthFirst || packet[0] > msgUserAuthLast {
		return errors.New("ssh: not a message of the sign-in")
	}
	if e.over && e.result == authSuccess {
		return io.EOF
	}
	e.over = false
	// The transport changes the bytes it gets.
	return e.x.writePacket(slices.Clone(packet))
}

func (e *customExchange) ReadPacket() ([]byte, error) {
	if e.over && e.result == authSuccess {
		return nil, io.EOF
	}
	packet, err := e.x.readPacket()
	if err != nil {
		return nil, err
	}
	e.result, e.methods, e.over, err = outcome(packet)
	return packet, err
}
