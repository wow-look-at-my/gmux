// messages.go holds msgDisconnect.

package wire

import (
	"fmt"

	"golang.org/x/crypto/ssh"
)

// The message numbers of RFC 4253, RFC 8308 and OpenSSH's PROTOCOL file.
const (
	msgDisconnect    = 1
	msgIgnore        = 2
	msgUnimplemented = 3
	msgDebug         = 4
	msgServiceAccept = 6
	msgExtInfo       = 7
	msgKexInit       = 20
	msgNewKeys       = 21
	msgPing          = 192
	msgPong          = 193
)

// The message numbers of the key exchanges. The methods share them.
const (
	msgKexInitShare             = 30
	msgKexReply                 = 31
	msgKexDHGexGroup            = 31
	msgKexDHGexInit             = 32
	msgKexDHGexReply            = 33
	msgKexDHGexRequest          = 34
	msgKexGSSContinue           = 31
	msgKexGSSComplete           = 32
	msgKexGSSHostKey            = 33
	msgKexGSSError              = 34
	msgKexGSSGroupRequest       = 40
	msgKexGSSGroup              = 41
	msgUserAuthFirst            = 50
	msgUserAuthLast             = 79
	msgUserAuthFailure          = 51
	msgUserAuthSuccess          = 52
	msgUserAuthBanner           = 53
	msgUserAuthPubKeyOk         = 60
	msgUserAuthPasswdReq        = 60
	msgUserAuthInfoRequest      = 60
	msgUserAuthGSSAPIReply      = 60
	msgUserAuthGSSAPIToken      = 61
	msgUserAuthGSSAPIError      = 64
	msgUserAuthGSSAPIErrorToken = 65
)

// The message numbers of the connection protocol, RFC 4254.
const (
	msgGlobalRequest       = 80
	msgRequestSuccess      = 81
	msgRequestFailure      = 82
	msgChannelOpen         = 90
	msgChannelOpenConfirm  = 91
	msgChannelOpenFailure  = 92
	msgChannelWindowAdjust = 93
	msgChannelData         = 94
	msgChannelExtendedData = 95
	msgChannelEOF          = 96
	msgChannelClose        = 97
	msgChannelRequest      = 98
	msgChannelSuccess      = 99
	msgChannelFailure      = 100
)

// disconnectMsg is also the error of a connection the host ended.
type disconnectMsg struct {
	Reason   uint32 `sshtype:"1"`
	Message  string
	Language string
}

func (d *disconnectMsg) Error() string {
	return fmt.Sprintf("ssh: disconnect, reason %d: %q", d.Reason, d.Message)
}

type kexInitMsg struct {
	Cookie                  [16]byte `sshtype:"20"`
	KexAlgos                []string
	ServerHostKeyAlgos      []string
	CiphersClientServer     []string
	CiphersServerClient     []string
	MACsClientServer        []string
	MACsServerClient        []string
	CompressionClientServer []string
	CompressionServerClient []string
	LanguagesClientServer   []string
	LanguagesServerClient   []string
	FirstKexFollows         bool
	Reserved                uint32
}

type serviceRequestMsg struct {
	Service string `sshtype:"5"`
}

type serviceAcceptMsg struct {
	Service string `sshtype:"6"`
}

type extInfoMsg struct {
	NumExtensions uint32 `sshtype:"7"`
	Payload       []byte `ssh:"rest"`
}

type pingMsg struct {
	Data []byte `sshtype:"192"`
}

type pongMsg struct {
	Data []byte `sshtype:"193"`
}

type userAuthRequestMsg struct {
	User    string `sshtype:"50"`
	Service string
	Method  string
	Payload []byte `ssh:"rest"`
}

type userAuthFailureMsg struct {
	Methods        []string `sshtype:"51"`
	PartialSuccess bool
}

type userAuthBannerMsg struct {
	Message string `sshtype:"53"`
	// Rest holds the language, which nothing reads.
	Rest []byte `ssh:"rest"`
}

type channelOpenMsg struct {
	ChanType         string `sshtype:"90"`
	PeersID          uint32
	PeersWindow      uint32
	MaxPacketSize    uint32
	TypeSpecificData []byte `ssh:"rest"`
}

type channelOpenConfirmMsg struct {
	PeersID          uint32 `sshtype:"91"`
	MyID             uint32
	MyWindow         uint32
	MaxPacketSize    uint32
	TypeSpecificData []byte `ssh:"rest"`
}

type channelOpenFailureMsg struct {
	PeersID  uint32 `sshtype:"92"`
	Reason   RejectionReason
	Message  string
	Language string
}

type channelRequestMsg struct {
	PeersID             uint32 `sshtype:"98"`
	Request             string
	WantReply           bool
	RequestSpecificData []byte `ssh:"rest"`
}

type channelRequestSuccessMsg struct {
	PeersID uint32 `sshtype:"99"`
}

type channelRequestFailureMsg struct {
	PeersID uint32 `sshtype:"100"`
}

type channelCloseMsg struct {
	PeersID uint32 `sshtype:"97"`
}

type channelEOFMsg struct {
	PeersID uint32 `sshtype:"96"`
}

type globalRequestMsg struct {
	Type      string `sshtype:"80"`
	WantReply bool
	Data      []byte `ssh:"rest"`
}

type globalRequestSuccessMsg struct {
	Data []byte `ssh:"rest" sshtype:"81"`
}

type globalRequestFailureMsg struct {
	Data []byte `ssh:"rest" sshtype:"82"`
}

type windowAdjustMsg struct {
	PeersID         uint32 `sshtype:"93"`
	AdditionalBytes uint32
}

func unexpectedMessageError(expected, got uint8) error {
	return fmt.Errorf("ssh: unexpected message type %d (expected %d)", got, expected)
}

func parseError(tag uint8) error {
	return fmt.Errorf("ssh: parse error in message type %d", tag)
}

// decode reads a message of the connection protocol.
func decode(packet []byte) (any, error) {
	var msg any
	switch packet[0] {
	case msgGlobalRequest:
		msg = new(globalRequestMsg)
	case msgRequestSuccess:
		msg = new(globalRequestSuccessMsg)
	case msgRequestFailure:
		msg = new(globalRequestFailureMsg)
	case msgChannelOpenConfirm:
		msg = new(channelOpenConfirmMsg)
	case msgChannelOpenFailure:
		msg = new(channelOpenFailureMsg)
	case msgChannelWindowAdjust:
		msg = new(windowAdjustMsg)
	case msgChannelRequest:
		msg = new(channelRequestMsg)
	case msgChannelSuccess:
		msg = new(channelRequestSuccessMsg)
	case msgChannelFailure:
		msg = new(channelRequestFailureMsg)
	default:
		return nil, unexpectedMessageError(0, packet[0])
	}
	if err := ssh.Unmarshal(packet, msg); err != nil {
		return nil, err
	}
	return msg, nil
}
