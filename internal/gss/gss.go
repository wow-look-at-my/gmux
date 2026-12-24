// Package gss is the client side of GSSAPI over Kerberos that ssh needs. It is plain Go. It reads the tickets that the user
// has, asks the KDC for the ticket of the ssh host. And signs with the key that the host and the user share.
package gss

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jcmturner/gokrb5/v8/types"
)

var (
	// ErrNoTickets means that the user has no Kerberos ticket that is still good.
	ErrNoTickets = errors.New("no Kerberos tickets")
	// ErrUnsupportedCache means that the tickets are in a store that this package cannot read.
	ErrUnsupportedCache = errors.New("credential cache type not supported")
)

// Options are the GSSAPI options of ssh_config.
type Options struct {
	Delegate bool
	Client   string
	Server   string
	TrustDNS bool
}

// Client opens a security context with one server at a time. It is for one goroutine.
type Client struct {
	options Options
	machine machine
	conf    config
	caches  []*cache
	context *securityContext
	refusal error
	// native is set in place of caches when only the library of the machine reads the tickets.
	native *native
}

// securityContext is one exchange with a server.
type securityContext struct {
	service     *credential
	auth        types.Authenticator
	signer      signer
	sequence    uint64
	established bool
}

// New finds the tickets of the user. The error is ErrNoTickets when there are none.
func New(o Options) (*Client, error) {
	return newClient(o, thisMachine())
}

func newClient(o Options, m machine) (*Client, error) {
	root, err := readProfile(m.configPaths())
	if err != nil {
		return nil, fmt.Errorf("gss: %w", err)
	}
	c := &Client{options: o, machine: m, conf: config{root}}
	name, set := m.cacheName(c.conf)
	all, err := m.caches(c.conf, name)
	if err == nil {
		c.caches, err = usable(all, o.Client, c.conf.defaultRealm(), time.Now())
	}
	switch {
	case err != nil && m.darwin && (!set || errors.Is(err, ErrUnsupportedCache)):
		// macOS keeps the tickets of its user in a store that only its own library reads.
		if c.useLibrary() {
			return c, nil
		}
		return nil, fmt.Errorf("gss: %w (this build cannot read the tickets that macOS keeps in its API: store)", err)
	case err != nil:
		return nil, fmt.Errorf("gss: %w", err)
	}
	return c, nil
}

// now is the time of the KDC that gave the tickets.
func (c *Client) now(from *cache) time.Time { return time.Now().Add(from.offset) }

// cacheFor is the cache of the realm that the host is in, or else the first one.
func (c *Client) cacheFor(host string) *cache {
	if realm := c.conf.hostRealm(host); realm != "" {
		for _, one := range c.caches {
			if one.owner.realm == realm {
				return one
			}
		}
	}
	return c.caches[0]
}

// ticketFor gets the ticket of the host in a "host@NAME" target.
func (c *Client) ticketFor(ctx context.Context, target string) (*cache, *credential, error) {
	host, err := c.serviceHost(ctx, target)
	if err != nil {
		return nil, nil, err
	}
	from := c.cacheFor(host)
	service, err := c.serviceTicket(ctx, from, host)
	return from, service, err
}

// ContextFlags reports what the context has. The server proves itself in each
// that is established.
func (c *Client) ContextFlags() (mutual, integrity bool) {
	if c.native != nil {
		return c.native.up && c.native.flags&flagMutual != 0, c.native.up && c.native.flags&flagIntegrity != 0
	}
	up := c.context != nil && c.context.established
	return up, up
}

// Check tells whether the user has or can get a ticket for the target. The context then uses that ticket. ssh offers GSSAPI
// to a server only after this check.
func (c *Client) Check(target string) error {
	var err error
	if c.native != nil {
		err = c.checkNative(target)
	} else {
		_, _, err = c.ticketFor(context.Background(), target)
	}
	if err != nil {
		return fmt.Errorf("gss: %w", err)
	}
	return nil
}

// InitSecContext starts the context when the token is empty, and ends it with the answer of the server. It asks for mutual
// authentication and integrity.
func (c *Client) InitSecContext(target string, token []byte, isGSSDelegCreds bool) (outputToken []byte, needContinue bool, err error) {
	switch {
	case c.native != nil:
		outputToken, needContinue, err = c.stepNative(target, token, isGSSDelegCreds)
	case c.context == nil && len(token) == 0:
		outputToken, err = c.start(target, isGSSDelegCreds || c.options.Delegate)
		needContinue = err == nil
	case c.context == nil:
		err = errors.New("the server sent a token before the context started")
	case c.context.established:
		err = errors.New("the context is established")
	case len(token) == 0:
		err = errors.New("the server refused the context and gave no reason")
	default:
		err = c.context.finish(token)
	}
	if err != nil {
		c.context = nil
		return nil, false, fmt.Errorf("gss: %w", err)
	}
	return outputToken, needContinue, nil
}

func (c *Client) start(target string, delegate bool) ([]byte, error) {
	ctx := context.Background()
	from, service, err := c.ticketFor(ctx, target)
	if err != nil {
		return nil, err
	}
	var forward []byte
	c.refusal = nil
	if delegate {
		// Without a ticket to forward the sign-in goes on, as it does in OpenSSH.
		forward, c.refusal = c.forwardMessage(ctx, from, service)
	}
	auth, err := c.authenticator(from)
	if err != nil {
		return nil, err
	}
	if auth.SubKey, err = newKey(service.key); err != nil {
		return nil, err
	}
	auth.Cksum = contextChecksum(forward)
	token, err := firstToken(service, auth)
	if err != nil {
		return nil, err
	}
	c.context = &securityContext{service: service, auth: auth, sequence: uint64(auth.SeqNumber)}
	return token, nil
}

func (s *securityContext) finish(token []byte) error {
	answer, err := openAnswer(token, s.service, s.auth)
	if err != nil {
		return err
	}
	s.signer = signer{key: s.auth.SubKey}
	if len(answer.Subkey.KeyValue) > 0 {
		s.signer = signer{key: answer.Subkey, acceptorKey: true}
	}
	if !slices.Contains(signingTypes, s.signer.key.KeyType) {
		return fmt.Errorf("the server chose a key of type %d, which is not supported", s.signer.key.KeyType)
	}
	s.established = true
	return nil
}

var errNoContext = errors.New("gss: the context is not established")

// GetMIC signs a message with the key of the context.
func (c *Client) GetMIC(micFiled []byte) ([]byte, error) {
	if c.native != nil && c.native.up {
		mic, err := c.native.sign(micFiled)
		if err != nil {
			return nil, fmt.Errorf("gss: %w", err)
		}
		return mic, nil
	}
	if c.context == nil || !c.context.established {
		return nil, errNoContext
	}
	mic, err := c.context.signer.sign(micFiled, c.context.sequence, initiator)
	if err != nil {
		return nil, fmt.Errorf("gss: %w", err)
	}
	c.context.sequence++
	return mic, nil
}

// VerifyMIC checks a signature that the server made with the key of the context.
func (c *Client) VerifyMIC(message, mic []byte) error {
	if c.native != nil && c.native.up {
		if err := c.native.verify(message, mic); err != nil {
			return fmt.Errorf("gss: %w", err)
		}
		return nil
	}
	if c.context == nil || !c.context.established {
		return errNoContext
	}
	if err := c.context.signer.verify(message, mic, acceptor); err != nil {
		return fmt.Errorf("gss: %w", err)
	}
	return nil
}

// DeleteSecContext forgets the context. The client can then start another.
func (c *Client) DeleteSecContext() error {
	if c.native != nil {
		c.native.release()
	}
	c.context = nil
	return nil
}

// KeepTickets forwards no ticket from now on, whatever the options say.
func (c *Client) KeepTickets() { c.options.Delegate = false }

// NotDelegated says why the last context forwards no ticket when one was asked for, and is nil when it does.
func (c *Client) NotDelegated() error {
	if c.refusal == nil {
		return nil
	}
	return fmt.Errorf("gss: no ticket is forwarded: %w", c.refusal)
}
