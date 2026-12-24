package gss

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/iana/errorcode"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

var (
	_ ssh.GSSAPIClient = (*Client)(nil)
	_ ssh.GSSAPIServer = (*service)(nil)
)

const target = "host@server.example.test"

func homeRealm(t *testing.T) *realm {
	return newRealm(t, home, map[string]string{"host/server.example.test": home})
}

// establish runs the exchange between a client and a service to its end.
func establish(t *testing.T, c *Client, s *service) {
	token, more, err := c.InitSecContext(target, nil, false)
	require.NoError(t, err)
	require.True(t, more)
	answer, user, more, err := s.AcceptSecContext(token)
	require.NoError(t, err)
	require.False(t, more)
	assert.Equal(t, "alice@"+home, user)
	token, more, err = c.InitSecContext(target, answer, false)
	require.NoError(t, err)
	assert.False(t, more)
	assert.Empty(t, token)
}

func TestAContextSignsBothWaysWithEachEncryptionType(t *testing.T) {
	kdc := homeRealm(t)
	for _, etype := range signingTypes {
		for _, ownKey := range []bool{false, true} {
			held := kdc.ticket("alice", "host/server.example.test", etype, 0, time.Hour)
			c := mustClient(t, Options{}, testMachine(t, "", nil, held))
			s := &service{t: t, keys: kdc.keys, ownKey: ownKey}
			establish(t, c, s)
			assert.Equal(t, uint32(flagMutual|flagIntegrity), s.flags)
			assert.Nil(t, s.forwarded)
			for _, message := range []string{"", "a message", "another"} {
				mic, err := c.GetMIC([]byte(message))
				require.NoError(t, err)
				require.NoError(t, s.VerifyMIC([]byte(message), mic), "type %d, message %q", etype, message)
				require.NoError(t, c.VerifyMIC([]byte(message), s.sign(message)))
				assert.ErrorIs(t, c.VerifyMIC([]byte(message+"x"), s.sign(message)), errBadMIC)
				assert.ErrorIs(t, c.VerifyMIC([]byte(message), mic), errBadMIC, "a signature of the client itself")
			}
			assert.ErrorIs(t, c.VerifyMIC(nil, []byte("short")), errBadMIC)
		}
	}
	assert.Empty(t, kdc.asked, "a ticket in the cache needs no kdc")
}

func TestTheServerGetsAForwardedTicketOnlyWhenOneIsAskedFor(t *testing.T) {
	kdc := homeRealm(t)
	c := mustClient(t, Options{Delegate: true}, testMachine(t, "", []*realm{kdc}, kdc.granting("alice")))
	s := &service{t: t, keys: kdc.keys}
	establish(t, c, s)
	require.NoError(t, c.NotDelegated())
	assert.Equal(t, uint32(flagDelegate|flagMutual|flagIntegrity), s.flags)
	require.NotNil(t, s.forwarded)
	require.Len(t, s.forwarded.DecryptedEncPart.TicketInfo, 1)
	info := s.forwarded.DecryptedEncPart.TicketInfo[0]
	assert.Equal(t, "alice@"+home, principal{info.PName, info.PRealm}.String())
	assert.Equal(t, "krbtgt/"+home+"@"+home, principal{info.SName, info.SRealm}.String())
	assert.EqualValues(t, forwarded|forwardable, bitsValue(info.Flags)&(forwarded|forwardable))

	// The key in the message has to be the one in the ticket.
	require.Len(t, s.forwarded.Tickets, 1)
	ticket := s.forwarded.Tickets[0]
	require.NoError(t, ticket.DecryptEncPart(kdc.keys, nil))
	assert.Equal(t, ticket.DecryptedEncPart.Key, info.Key)

	require.NoError(t, c.DeleteSecContext())
	c.options.Delegate = false
	s = &service{t: t, keys: kdc.keys}
	establish(t, c, s)
	assert.Nil(t, s.forwarded)
	assert.NoError(t, c.NotDelegated())
}

func TestASignInGoesOnWithoutATicketToForward(t *testing.T) {
	kdc := homeRealm(t)
	granting := kdc.ticket("alice", "krbtgt/"+home, 18, 0, time.Hour)
	c := mustClient(t, Options{Delegate: true}, testMachine(t, "", []*realm{kdc}, granting))
	s := &service{t: t, keys: kdc.keys}
	establish(t, c, s)
	assert.Nil(t, s.forwarded)
	assert.ErrorContains(t, c.NotDelegated(), "not forwardable")

	held := kdc.ticket("alice", "host/server.example.test", 18, 0, time.Hour)
	c = mustClient(t, Options{Delegate: true}, testMachine(t, "", nil, held))
	establish(t, c, &service{t: t, keys: kdc.keys})
	assert.ErrorContains(t, c.NotDelegated(), "no ticket-granting ticket")
}

// signIn runs a whole ssh sign-in with gssapi-with-mic between x/crypto's client and its server.
func signIn(t *testing.T, c *Client, s *service) error {
	_, private, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	hostKey, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)
	config := &ssh.ServerConfig{GSSAPIWithMICConfig: &ssh.GSSAPIWithMICConfig{
		Server: s,
		AllowLogin: func(conn ssh.ConnMetadata, user string) (*ssh.Permissions, error) {
			assert.Equal(t, "root", conn.User())
			assert.Equal(t, "alice@"+home, user)
			return nil, nil
		},
	}}
	config.AddHostKey(hostKey)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		if served, channels, requests, err := ssh.NewServerConn(conn, config); err == nil {
			go ssh.DiscardRequests(requests)
			go func() {
				for channel := range channels {
					channel.Reject(ssh.Prohibited, "")
				}
			}()
			served.Wait()
		}
	}()
	conn, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{
		User:            "root",
		Auth:            []ssh.AuthMethod{ssh.GSSAPIWithMICAuthMethod(c, "server.example.test")},
		HostKeyCallback: ssh.FixedHostKey(hostKey.PublicKey()),
	})
	if err != nil {
		return err
	}
	return conn.Close()
}

func TestAnSSHServerTakesTheSignIn(t *testing.T) {
	kdc := homeRealm(t)
	for _, delegate := range []bool{false, true} {
		c := mustClient(t, Options{Delegate: delegate}, testMachine(t, "", []*realm{kdc}, kdc.granting("alice")))
		s := &service{t: t, keys: kdc.keys, ownKey: true}
		require.NoError(t, signIn(t, c, s))
		assert.True(t, s.deleted)
		assert.Equal(t, delegate, s.forwarded != nil)
	}
	c := mustClient(t, Options{}, testMachine(t, "", []*realm{kdc}, kdc.granting("alice")))
	stranger := newRealm(t, home, nil)
	assert.Error(t, signIn(t, c, &service{t: t, keys: stranger.keys}))
}

func TestAnAnswerThatDoesNotProveTheServerEndsTheContext(t *testing.T) {
	kdc := homeRealm(t)
	held := kdc.ticket("alice", "host/server.example.test", 18, 0, time.Hour)
	c := mustClient(t, Options{}, testMachine(t, "", nil, held))
	start := func(s *service) []byte {
		token, _, err := c.InitSecContext(target, nil, false)
		require.NoError(t, err)
		answer, _, _, err := s.AcceptSecContext(token)
		require.NoError(t, err)
		return answer
	}
	late := start(&service{t: t, keys: kdc.keys, change: func(p *messages.EncAPRepPart) { p.CTime = p.CTime.Add(time.Second) }})
	_, _, err := c.InitSecContext(target, late, false)
	assert.ErrorContains(t, err, "another request")
	_, err = c.GetMIC(nil)
	assert.ErrorIs(t, err, errNoContext)
	assert.ErrorIs(t, c.VerifyMIC(nil, nil), errNoContext)

	odd := start(&service{t: t, keys: kdc.keys, change: func(p *messages.EncAPRepPart) {
		p.Subkey = types.EncryptionKey{KeyType: 3, KeyValue: make([]byte, 8)}
	}})
	_, _, err = c.InitSecContext(target, odd, false)
	assert.ErrorContains(t, err, "key of type 3")

	answer := start(&service{t: t, keys: kdc.keys})
	answer[len(answer)-1] ^= 1
	_, _, err = c.InitSecContext(target, answer, false)
	assert.Error(t, err)

	start(&service{t: t, keys: kdc.keys})
	_, _, err = c.InitSecContext(target, refusalToken(t, errorcode.KRB_AP_ERR_SKEW), false)
	var refused messages.KRBError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, errorcode.KRB_AP_ERR_SKEW, refused.ErrorCode)

	for _, malformed := range []string{"x", "\x60\x02\x06\x09", string(frame(tokenAPRep, []byte("x"))), string(frame(tokenMIC, nil)), string(frame(tokenError, nil))} {
		start(&service{t: t, keys: kdc.keys})
		_, _, err = c.InitSecContext(target, []byte(malformed), false)
		assert.Error(t, err, "%x", malformed)
	}
}

func TestTokensOutOfTurnAreErrors(t *testing.T) {
	kdc := homeRealm(t)
	held := kdc.ticket("alice", "host/server.example.test", 18, 0, time.Hour)
	c := mustClient(t, Options{}, testMachine(t, "", nil, held))
	_, _, err := c.InitSecContext(target, []byte("x"), false)
	assert.ErrorContains(t, err, "before the context started")
	_, _, err = c.InitSecContext(target, nil, false)
	require.NoError(t, err)
	_, _, err = c.InitSecContext(target, nil, false)
	assert.ErrorContains(t, err, "refused the context")
	establish(t, c, &service{t: t, keys: kdc.keys})
	_, _, err = c.InitSecContext(target, []byte("x"), false)
	assert.ErrorContains(t, err, "is established")
	for _, wrong := range []string{"server.example.test", "http@server.example.test", "host@"} {
		_, _, err = c.InitSecContext(wrong, nil, false)
		assert.ErrorContains(t, err, "no target")
	}
}
