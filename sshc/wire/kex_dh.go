// kex_dh.go holds prime1.

package wire

import (
	"crypto/rand"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"

	"golang.org/x/crypto/ssh"
)

// The primes are the MODP groups of RFC 2409 and RFC 3526.
var (
	//go:embed groups/group1.hex
	prime1 string
	//go:embed groups/group14.hex
	prime14 string
	//go:embed groups/group16.hex
	prime16 string
	//go:embed groups/group18.hex
	prime18 string

	group1  = modpGroup(prime1)
	group14 = modpGroup(prime14)
	group16 = modpGroup(prime16)
	group18 = modpGroup(prime18)
)

var bigOne = big.NewInt(1)

// modpGroup is the group of a prime in hexadecimal. A broken prime ends the program at once.
func modpGroup(prime string) *dhGroup {
	p, ok := new(big.Int).SetString(strings.Join(strings.Fields(prime), ""), 16)
	if !ok {
		panic("ssh: a built-in prime is not a number")
	}
	return newDHGroup(big.NewInt(2), p)
}

// dhGroup is a group for Diffie-Hellman.
type dhGroup struct {
	g, p, pMinus1 *big.Int
}

func newDHGroup(g, p *big.Int) *dhGroup {
	return &dhGroup{g: g, p: p, pMinus1: new(big.Int).Sub(p, bigOne)}
}

func (group *dhGroup) start(randSource io.Reader) (*share, error) {
	var x *big.Int
	for {
		var err error
		if x, err = rand.Int(randSource, group.pMinus1); err != nil {
			return nil, err
		}
		if x.Sign() > 0 {
			break
		}
	}
	X := new(big.Int).Exp(group.g, x, group.p)
	return &share{mpint(X)[4:], func(theirs []byte) ([]byte, error) {
		secret, err := group.diffieHellman(theirs, x)
		if err != nil {
			return nil, err
		}
		return mpint(secret), nil
	}}, nil
}

func (group *dhGroup) diffieHellman(theirs []byte, myPrivate *big.Int) (*big.Int, error) {
	var number struct{ N *big.Int }
	if err := ssh.Unmarshal(wireString(theirs), &number); err != nil {
		return nil, err
	}
	if !group.inside(number.N) {
		return nil, errors.New("ssh: DH parameter out of bounds")
	}
	secret := new(big.Int).Exp(number.N, myPrivate, group.p)
	if !group.inside(secret) {
		return nil, errors.New("ssh: derived k is not safe")
	}
	return secret, nil
}

func (group *dhGroup) inside(n *big.Int) bool {
	return n.Cmp(bigOne) > 0 && n.Cmp(group.pMinus1) < 0
}

const (
	minGroupBits = 2048
	maxGroupBits = 8192
)

type kexGroupRequestMsg struct {
	MinBits       uint32 `sshtype:"34|40"`
	PreferredBits uint32
	MaxBits       uint32
}

type kexGroupMsg struct {
	P *big.Int `sshtype:"31|41"`
	G *big.Int
}

// chooseGroup asks the host for a group. It also returns what the exchange hash takes of that.
func (x *kexRun) chooseGroup(request, answer byte) (*dhGroup, []byte, error) {
	ask := kexGroupRequestMsg{MinBits: minGroupBits, PreferredBits: x.groupBits, MaxBits: maxGroupBits}
	if err := x.send(request, &ask); err != nil {
		return nil, nil, err
	}
	var msg kexGroupMsg
	if err := x.receive(answer, &msg); err != nil {
		return nil, nil, err
	}
	if msg.P.Sign() <= 0 || msg.P.BitLen() < minGroupBits || msg.P.BitLen() > maxGroupBits {
		return nil, nil, fmt.Errorf("ssh: server-generated gex p is out of range (%d bits)", msg.P.BitLen())
	}
	group := newDHGroup(msg.G, msg.P)
	if !group.inside(msg.G) {
		return nil, nil, errors.New("ssh: server provided gex g is not safe")
	}
	// The hash takes both messages without their numbers.
	return group, append(ssh.Marshal(&ask)[1:], ssh.Marshal(&msg)[1:]...), nil
}
