package gss

import (
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/jcmturner/gokrb5/v8/iana/errorcode"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const far = "host@far.other.test"

// deadAddress is a loopback port where nothing listens.
func deadAddress(t *testing.T) string {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer listener.Close()
	return listener.Addr().String()
}

// question is the next request that a KDC got, or none.
func question(r *realm) string {
	select {
	case body := <-r.asked:
		return body.SName.PrincipalNameString() + "@" + body.Realm
	default:
		return ""
	}
}

func TestATicketComesFromTheKDCOneTime(t *testing.T) {
	kdc := homeRealm(t)
	c := mustClient(t, Options{}, testMachine(t, "", []*realm{kdc}, kdc.granting("alice")))
	require.NoError(t, c.Check(target))
	body := <-kdc.asked
	assert.Equal(t, "host/server.example.test", body.SName.PrincipalNameString())
	assert.Equal(t, signingTypes, body.EType)
	assert.NotZero(t, bitsValue(body.KDCOptions)&canonicalize)
	assert.Zero(t, kdc.streams.Load(), "a small request goes over udp")
	establish(t, c, &service{t: t, keys: kdc.keys})
	assert.Empty(t, question(kdc))
}

func TestAKDCIsReachedOverEachTransport(t *testing.T) {
	kdc := homeRealm(t)
	reach := func(defaults string) error {
		return mustClient(t, Options{}, testMachine(t, defaults, []*realm{kdc}, kdc.granting("alice"))).Check(target)
	}
	require.NoError(t, reach("udp_preference_limit = 1"))
	assert.EqualValues(t, 1, kdc.streams.Load(), "a request over the limit goes over tcp")

	kdc.udpError = errorcode.KRB_ERR_RESPONSE_TOO_BIG
	require.NoError(t, reach(""))
	assert.EqualValues(t, 2, kdc.streams.Load())

	kdc.udpError = errorcode.KDC_ERR_SVC_UNAVAILABLE
	require.NoError(t, reach(""))
	assert.EqualValues(t, 3, kdc.streams.Load())
}

func TestAServerThatDoesNotAnswerDoesNotHoldTheOthersBack(t *testing.T) {
	kdc := homeRealm(t)
	silent, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer silent.Close()
	m := testMachine(t, "", []*realm{{name: home, address: silent.LocalAddr().String() + "\nkdc = " + deadAddress(t) + "\nkdc = tcp/" + kdc.address}},
		kdc.granting("alice"))
	begun := time.Now()
	require.NoError(t, mustClient(t, Options{}, m).Check(target))
	assert.Less(t, time.Since(begun), kdcWait/2)

	m = testMachine(t, "udp_preference_limit = 0", []*realm{{name: home, address: "tcp/" + deadAddress(t)}}, kdc.granting("alice"))
	err = mustClient(t, Options{}, m).Check(target)
	assert.ErrorContains(t, err, "no kdc of the realm "+home+" answers")
}

func TestTheServersOfARealmComeFromTheConfigurationOrFromDNS(t *testing.T) {
	kdc := homeRealm(t)
	host, port, err := net.SplitHostPort(kdc.address)
	require.NoError(t, err)
	number, err := strconv.Atoi(port)
	require.NoError(t, err)
	records := []*net.SRV{{Target: "."}, {Target: host + ".", Port: uint16(number)}}
	for _, network := range []string{"udp", "tcp"} {
		m := testMachine(t, "", nil, kdc.granting("alice"))
		m.resolver = names{srv: map[string][]*net.SRV{network + " " + home + ".": records}}
		require.NoError(t, mustClient(t, Options{}, m).Check(target), network)
	}
	assert.EqualValues(t, 1, kdc.streams.Load())

	err = mustClient(t, Options{}, testMachine(t, "", nil, kdc.granting("alice"))).Check(target)
	assert.ErrorContains(t, err, "neither krb5.conf nor DNS names a kdc")
	err = mustClient(t, Options{}, testMachine(t, "dns_lookup_kdc = false", nil, kdc.granting("alice"))).Check(target)
	assert.ErrorContains(t, err, "names no kdc")
	proxy := []*realm{{name: home, address: "https://kdc.example.test/KdcProxy"}}
	err = mustClient(t, Options{}, testMachine(t, "", proxy, kdc.granting("alice"))).Check(target)
	assert.ErrorContains(t, err, "https")

	for name, want := range map[string]string{
		"kdc.test": "kdc.test:88", "kdc.test:750": "kdc.test:750", "udp/kdc.test": "kdc.test:88",
		"[::1]": "[::1]:88", "[::1]:750": "[::1]:750", "::1": "[::1]:88", "tcp/kdc.test": "",
	} {
		got, ok := namedKDC(name, "udp")
		assert.Equal(t, want, got.address, name)
		assert.Equal(t, want != "", ok, name)
	}
}

// twoRealms are a home realm that refers to another, which has the host.
func twoRealms(t *testing.T) (*realm, *realm) {
	near := newRealm(t, home, map[string]string{"host/far.other.test": other})
	return near, newRealm(t, other, map[string]string{"host/far.other.test": other})
}

func TestAHostInAnotherRealmIsReachedThroughItsRealm(t *testing.T) {
	near, away := twoRealms(t)
	m := testMachine(t, "", []*realm{near, away}, near.granting("alice"))
	c := mustClient(t, Options{Delegate: true}, m)
	require.NoError(t, c.Check(far))
	assert.Equal(t, "krbtgt/OTHER.TEST@"+home, question(near), "domain_realm names the realm")
	assert.Equal(t, "host/far.other.test@"+other, question(away))

	token, _, err := c.InitSecContext(far, nil, false)
	require.NoError(t, err)
	s := &service{t: t, keys: away.keys}
	answer, user, _, err := s.AcceptSecContext(token)
	require.NoError(t, err)
	assert.Equal(t, "alice@"+home, user)
	_, _, err = c.InitSecContext(far, answer, false)
	require.NoError(t, err)
	require.NotNil(t, s.forwarded)
	assert.Equal(t, "krbtgt/"+home+"@"+home, question(near), "the forwarded ticket is of the realm of the user")
}

func TestTheRealmOfAHostIsFoundWithoutTheConfiguration(t *testing.T) {
	near, away := twoRealms(t)
	check := func(m machine) error {
		c := mustClient(t, Options{}, m)
		for _, section := range c.conf.root.kids {
			if section.name == "domain_realm" {
				section.kids = nil
			}
		}
		return c.Check(far)
	}
	realms := []*realm{near, away}
	require.NoError(t, check(testMachine(t, "", realms, near.granting("alice"))))
	assert.Equal(t, "host/far.other.test@"+home, question(near), "the home realm refers to the other")
	assert.Equal(t, "host/far.other.test@"+other, question(away))

	delete(near.service, "host/far.other.test")
	require.NoError(t, check(testMachine(t, "", realms, near.granting("alice"))))
	assert.Equal(t, "host/far.other.test@"+home, question(near))
	assert.Equal(t, "krbtgt/OTHER.TEST@"+home, question(near), "the domain in capitals is the last guess")

	m := testMachine(t, "dns_lookup_realm = true", realms, near.granting("alice"))
	m.resolver = names{texts: map[string][]string{"_kerberos.other.test.": {other}}}
	require.NoError(t, check(m))
	assert.Equal(t, "krbtgt/OTHER.TEST@"+home, question(near), "a TXT record names the realm")

	m.resolver = names{}
	delete(away.service, "host/far.other.test")
	err := check(m)
	var refused messages.KRBError
	require.ErrorAs(t, err, &refused)
	assert.Equal(t, errorcode.KDC_ERR_S_PRINCIPAL_UNKNOWN, refused.ErrorCode)
}

func TestRealmsThatReferToEachOtherEnd(t *testing.T) {
	near, away := twoRealms(t)
	away.service["host/far.other.test"] = home
	c := mustClient(t, Options{}, testMachine(t, "", []*realm{near, away}, near.granting("alice")))
	assert.ErrorContains(t, c.Check(far), "too many others")
}

func TestAFallbackNameIsAskedForAfterTheFirst(t *testing.T) {
	kdc := homeRealm(t)
	m := testMachine(t, "dns_canonicalize_hostname = fallback\nrdns = false", []*realm{kdc}, kdc.granting("alice"))
	m.resolver = names{hosts: map[string][]string{"alias.example.test": {"10.0.0.1"}}, canonical: map[string]string{"alias.example.test": "server.example.test."}}
	c := mustClient(t, Options{}, m)
	require.NoError(t, c.Check("host@alias.example.test"))
	assert.Equal(t, "host/alias.example.test@"+home, question(kdc))
	assert.Equal(t, "host/server.example.test@"+home, question(kdc))
	assert.NoError(t, c.Check("host@alias.example.test"))
	assert.Equal(t, "host/alias.example.test@"+home, question(kdc))
	assert.Empty(t, question(kdc), "the ticket of the other name is there")
}

func TestTheCacheOfTheRealmOfTheHostIsUsed(t *testing.T) {
	near, away := twoRealms(t)
	c := &Client{conf: confOf(t, ""), caches: []*cache{{owner: near.granting("alice").client}, {owner: away.granting("alice").client}}}
	assert.Same(t, c.caches[0], c.cacheFor("far.other.test"))
	c.conf.root.child("domain_realm").kids = []*node{{name: ".other.test", value: other}}
	assert.Same(t, c.caches[1], c.cacheFor("far.other.test"))
	assert.Same(t, c.caches[0], c.cacheFor("server.example.test"))
}

func TestAnAnswerOfTheKDCIsHeldAgainstTheRequest(t *testing.T) {
	kdc := homeRealm(t)
	check := func() error {
		return mustClient(t, Options{}, testMachine(t, "", []*realm{kdc}, kdc.granting("alice"))).Check(target)
	}
	for want, change := range map[string]func(*messages.EncKDCRepPart, *messages.TGSRep){
		"another request":        func(p *messages.EncKDCRepPart, _ *messages.TGSRep) { p.Nonce++ },
		"a ticket of bob":        func(_ *messages.EncKDCRepPart, r *messages.TGSRep) { r.CName = types.NewPrincipalName(1, "bob") },
		"in the place of host/x": func(p *messages.EncKDCRepPart, _ *messages.TGSRep) { p.SName = types.NewPrincipalName(3, "host/x") },
		"a ticket for host/y": func(p *messages.EncKDCRepPart, r *messages.TGSRep) {
			p.SName = types.NewPrincipalName(3, "host/y")
			r.Ticket.SName = p.SName
		},
		"a key of type 16": func(p *messages.EncKDCRepPart, _ *messages.TGSRep) { p.Key.KeyType = 16 },
	} {
		kdc.change = change
		assert.ErrorContains(t, check(), want)
	}
	kdc.change = nil
	kdc.addKey("http/server.example.test", home)
	held := kdc.ticket("alice", "http/server.example.test", 18, 0, time.Hour)
	c := mustClient(t, Options{}, testMachine(t, "", []*realm{kdc}, held))
	assert.ErrorIs(t, c.Check(target), ErrNoTickets, "without a granting ticket no other can be had")
}
