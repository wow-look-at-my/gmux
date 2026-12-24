package gss

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jcmturner/gofork/encoding/asn1"
	"github.com/jcmturner/gokrb5/v8/asn1tools"
	"github.com/jcmturner/gokrb5/v8/crypto"
	"github.com/jcmturner/gokrb5/v8/iana/asnAppTag"
	"github.com/jcmturner/gokrb5/v8/iana/errorcode"
	"github.com/jcmturner/gokrb5/v8/iana/keyusage"
	"github.com/jcmturner/gokrb5/v8/iana/msgtype"
	"github.com/jcmturner/gokrb5/v8/iana/patype"
	"github.com/jcmturner/gokrb5/v8/keytab"
	"github.com/jcmturner/gokrb5/v8/messages"
	"github.com/jcmturner/gokrb5/v8/types"
	"github.com/stretchr/testify/require"
)

const (
	home  = "EXAMPLE.TEST"
	other = "OTHER.TEST"
)

// realm is a KDC on gokrb5's types that answers ticket-granting requests on a loopback port.
type realm struct {
	t       *testing.T
	name    string
	keys    *keytab.Keytab
	service map[string]string
	address string
	etype   int32
	// udpError is the error that every datagram gets, when it is not zero.
	udpError int32
	streams  atomic.Int32
	asked    chan messages.KDCReqBody
	change   func(*messages.EncKDCRepPart, *messages.TGSRep)
}

// newRealm starts a KDC. The services map from a principal to the realm that
// has it, which can be another.
func newRealm(t *testing.T, name string, services map[string]string) *realm {
	r := &realm{t: t, name: name, keys: keytab.New(), service: services, etype: 18, asked: make(chan messages.KDCReqBody, 32)}
	for _, realm := range []string{home, other} {
		r.addKey("krbtgt/"+realm, name)
		r.addKey("krbtgt/"+name, realm)
	}
	for service := range services {
		r.addKey(service, name)
	}
	var stream net.Listener
	var datagrams net.PacketConn
	require.Eventually(t, func() bool {
		var err error
		stream, err = net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		datagrams, err = net.ListenPacket("udp", stream.Addr().String())
		if err != nil {
			stream.Close()
		}
		return err == nil
	}, 5*time.Second, time.Millisecond)
	r.address = stream.Addr().String()
	t.Cleanup(func() { stream.Close(); datagrams.Close() })
	go r.serveStream(stream)
	go r.serveDatagrams(datagrams)
	return r
}

// addKey gives a service a key of each type. The key of a cross-realm service is the same in both realms.
func (r *realm) addKey(service, realm string) {
	for _, etype := range signingTypes {
		require.NoError(r.t, r.keys.AddEntry(service, realm, "secret of "+service, time.Now(), 1, etype))
	}
}

func (r *realm) serveDatagrams(conn net.PacketConn) {
	buffer := make([]byte, 1<<16)
	for {
		size, from, err := conn.ReadFrom(buffer)
		if err != nil {
			return
		}
		if r.udpError != 0 {
			conn.WriteTo(r.refuse(r.udpError), from)
			continue
		}
		conn.WriteTo(r.answer(buffer[:size]), from)
	}
}

func (r *realm) serveStream(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		r.streams.Add(1)
		head := make([]byte, 4)
		io.ReadFull(conn, head)
		request := make([]byte, binary.BigEndian.Uint32(head))
		io.ReadFull(conn, request)
		reply := r.answer(request)
		conn.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(reply))), reply...))
		conn.Close()
	}
}

func (r *realm) refuse(code int32) []byte {
	refused := messages.NewKRBError(grantingService(r.name), r.name, code, "")
	b, _ := refused.Marshal()
	return b
}

// answer checks a request as a KDC does, and gives the ticket or a referral.
func (r *realm) answer(message []byte) []byte {
	var request messages.TGSReq
	var proof messages.APReq
	if request.Unmarshal(message) != nil || proof.Unmarshal(request.PAData[0].PADataValue) != nil {
		return r.refuse(errorcode.KRB_ERR_GENERIC)
	}
	if ok, err := proof.Verify(r.keys, time.Minute, types.HostAddress{}, nil); !ok {
		r.t.Log("the kdc refuses the granting ticket:", err)
		return r.refuse(errorcode.KRB_AP_ERR_BAD_INTEGRITY)
	}
	granting := proof.Ticket.DecryptedEncPart
	body, _ := request.ReqBody.Marshal()
	etype, _ := crypto.GetEtype(granting.Key.KeyType)
	sum := proof.Authenticator.Cksum.Checksum
	if granting.CRealm != proof.Authenticator.CRealm || request.PAData[0].PADataType != patype.PA_TGS_REQ ||
		!etype.VerifyChecksum(granting.Key.KeyValue, body, sum, keyusage.TGS_REQ_PA_TGS_REQ_AP_REQ_AUTHENTICATOR_CHKSUM) {
		return r.refuse(errorcode.KRB_AP_ERR_MODIFIED)
	}
	want := request.ReqBody
	r.asked <- want
	server := want.SName
	if want.SName.NameString[0] != "krbtgt" {
		switch at := r.service[want.SName.PrincipalNameString()]; at {
		case r.name:
		case "":
			return r.refuse(errorcode.KDC_ERR_S_PRINCIPAL_UNKNOWN)
		default:
			server = grantingService(at)
		}
	}
	flags := bits(bitsValue(want.KDCOptions) & (forwardable | forwarded | renewable))
	reply, err := r.issue(granting, server, want, flags)
	if err != nil {
		r.t.Log("the kdc fails:", err)
		return r.refuse(errorcode.KRB_ERR_GENERIC)
	}
	return reply
}

// keySizes are the sizes of the keys of each type.
var keySizes = map[int32]int{17: 16, 18: 32, 19: 16, 20: 32, 23: 16}

// newTicket seals a ticket for a service, with a new session key in it.
func (r *realm) newTicket(server types.PrincipalName, etype int32, part messages.EncTicketPart) (messages.Ticket, types.EncryptionKey, error) {
	var none messages.Ticket
	session, err := newKey(types.EncryptionKey{KeyType: etype, KeyValue: make([]byte, keySizes[etype])})
	if err != nil {
		return none, session, err
	}
	part.Key = session
	plain, err := asn1.Marshal(part)
	if err != nil {
		return none, session, err
	}
	key, _, err := r.keys.GetEncryptionKey(server, r.name, 1, etype)
	if err != nil {
		return none, session, err
	}
	sealed, err := crypto.GetEncryptedData(asn1tools.AddASNAppTag(plain, asnAppTag.EncTicketPart), key, keyusage.KDC_REP_TICKET, 1)
	return messages.Ticket{TktVNO: 5, Realm: r.name, SName: server, EncPart: sealed}, session, err
}

func (r *realm) issue(granting messages.EncTicketPart, server types.PrincipalName, want messages.KDCReqBody, flags asn1.BitString) ([]byte, error) {
	now := time.Now().UTC().Truncate(time.Second)
	ticket, key, err := r.newTicket(server, r.etype, messages.EncTicketPart{
		Flags: flags, CName: granting.CName, CRealm: granting.CRealm,
		AuthTime: granting.AuthTime, StartTime: now, EndTime: want.Till, RenewTill: want.RTime,
	})
	if err != nil {
		return nil, err
	}
	part := messages.EncKDCRepPart{
		Key: key, LastReqs: []messages.LastReq{{LRValue: now}}, Nonce: want.Nonce, Flags: flags,
		AuthTime: granting.AuthTime, StartTime: now, EndTime: want.Till, RenewTill: want.RTime, SRealm: r.name, SName: server,
	}
	reply := messages.TGSRep{KDCRepFields: messages.KDCRepFields{
		PVNO: 5, MsgType: msgtype.KRB_TGS_REP, CRealm: granting.CRealm, CName: granting.CName, Ticket: ticket,
	}}
	if r.change != nil {
		r.change(&part, &reply)
	}
	plain, err := part.Marshal()
	if err != nil {
		return nil, err
	}
	if reply.EncPart, err = crypto.GetEncryptedData(plain, granting.Key, keyusage.TGS_REP_ENCPART_SESSION_KEY, 0); err != nil {
		return nil, err
	}
	return reply.Marshal()
}

// ticket makes a ticket of a user for a service of this realm, as kinit and kvno keep it.
func (r *realm) ticket(user, service string, etype int32, flags uint32, left time.Duration) *credential {
	owner := principal{types.NewPrincipalName(1, user), r.name}
	now := time.Now().UTC().Truncate(time.Second)
	c := &credential{
		client: owner, server: principal{types.NewPrincipalName(2, service), r.name},
		auth: now.Add(-time.Hour), start: now.Add(-time.Hour), end: now.Add(left), renew: now.Add(48 * time.Hour), flags: flags,
	}
	var err error
	c.ticket, c.key, err = r.newTicket(c.server.name, etype, messages.EncTicketPart{
		Flags: bits(flags), CName: owner.name, CRealm: r.name, AuthTime: c.auth, StartTime: c.start, EndTime: c.end, RenewTill: c.renew,
	})
	require.NoError(r.t, err)
	return c
}

func (r *realm) granting(user string) *credential {
	return r.ticket(user, "krbtgt/"+r.name, 18, forwardable|renewable, time.Hour)
}

// writePrincipal writes a principal as each kind of cache keeps it.
func writePrincipal(p principal) []byte {
	b := binary.BigEndian.AppendUint32(nil, uint32(p.name.NameType))
	b = binary.BigEndian.AppendUint32(b, uint32(len(p.name.NameString)))
	for _, part := range append([]string{p.realm}, p.name.NameString...) {
		b = append(binary.BigEndian.AppendUint32(b, uint32(len(part))), part...)
	}
	return b
}

func writeCredential(t *testing.T, version int, c *credential) []byte {
	b := append(writePrincipal(c.client), writePrincipal(c.server)...)
	b = binary.BigEndian.AppendUint16(b, uint16(c.key.KeyType))
	if version == 3 {
		b = binary.BigEndian.AppendUint16(b, uint16(c.key.KeyType))
	}
	b = append(binary.BigEndian.AppendUint32(b, uint32(len(c.key.KeyValue))), c.key.KeyValue...)
	for _, at := range []time.Time{c.auth, c.start, c.end, c.renew} {
		b = binary.BigEndian.AppendUint32(b, uint32(at.Unix()))
	}
	b = binary.BigEndian.AppendUint32(append(b, 0), c.flags)
	// One IPv4 address, and one element of authorization data.
	b = append(b, 0, 0, 0, 1, 0, 2, 0, 0, 0, 4, 127, 0, 0, 1)
	b = append(b, 0, 0, 0, 1, 0, 1, 0, 0, 0, 1, 7)
	ticket, err := c.ticket.Marshal()
	require.NoError(t, err)
	b = append(binary.BigEndian.AppendUint32(b, uint32(len(ticket))), ticket...)
	return binary.BigEndian.AppendUint32(b, 0)
}

// writeCache writes a FILE cache whose clock differs from the KDC by an offset.
func writeCache(t *testing.T, version int, offset int32, creds ...*credential) []byte {
	b := []byte{5, byte(version)}
	if version == 4 {
		b = append(b, 0, 12, 0, 1, 0, 8)
		b = binary.BigEndian.AppendUint32(b, uint32(offset))
		b = binary.BigEndian.AppendUint32(b, 0)
	}
	b = append(b, writePrincipal(creds[0].client)...)
	for _, c := range creds {
		b = append(b, writeCredential(t, version, c)...)
	}
	return b
}

// names answers DNS questions from maps. The key of srv is "udp REALM.".
type names struct {
	hosts, reverse, texts map[string][]string
	canonical             map[string]string
	srv                   map[string][]*net.SRV
}

func answerFrom(m map[string][]string, name string) ([]string, error) {
	if found, ok := m[name]; ok {
		return found, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (n names) LookupHost(_ context.Context, host string) ([]string, error) {
	return answerFrom(n.hosts, host)
}
func (n names) LookupAddr(_ context.Context, addr string) ([]string, error) {
	return answerFrom(n.reverse, addr)
}
func (n names) LookupTXT(_ context.Context, name string) ([]string, error) {
	return answerFrom(n.texts, name)
}

func (n names) LookupCNAME(_ context.Context, host string) (string, error) {
	if found, ok := n.canonical[host]; ok {
		return found, nil
	}
	return host + ".", nil
}

func (n names) LookupSRV(_ context.Context, service, network, name string) (string, []*net.SRV, error) {
	if found, ok := n.srv[network+" "+name]; ok && service == "kerberos" {
		return "", found, nil
	}
	return "", nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

// testMachine has a krb5.conf that names the KDCs, and a cache file with the tickets.
func testMachine(t *testing.T, defaults string, realms []*realm, creds ...*credential) machine {
	dir := t.TempDir()
	conf := "[libdefaults]\ndefault_realm = " + home + "\n" + defaults + "\n[realms]\n"
	for _, r := range realms {
		conf += fmt.Sprintf("%s = {\nkdc = %s\n}\n", r.name, r.address)
	}
	conf += "[domain_realm]\n.example.test = " + home + "\n.other.test = " + other + "\n"
	path := filepath.Join(dir, "krb5.conf")
	require.NoError(t, os.WriteFile(path, []byte(conf), 0o600))
	env := map[string]string{"KRB5_CONFIG": path, "KRB5CCNAME": filepath.Join(dir, "cc")}
	if len(creds) > 0 {
		require.NoError(t, os.WriteFile(env["KRB5CCNAME"], writeCache(t, 4, 0, creds...), 0o600))
	}
	return machine{getenv: func(name string) string { return env[name] }, resolver: names{}, uid: 1000, userName: "alice", home: dir, temp: "/tmp"}
}

// with changes one variable of the environment.
func (m machine) with(name, value string) machine {
	before := m.getenv
	m.getenv = func(asked string) string {
		if asked == name {
			return value
		}
		return before(asked)
	}
	return m
}

func mustClient(t *testing.T, o Options, m machine) *Client {
	c, err := newClient(o, m)
	require.NoError(t, err)
	return c
}

func servers(c *cache) string {
	var all []string
	for _, cred := range c.creds {
		all = append(all, cred.server.String())
	}
	return strings.Join(all, " ")
}
