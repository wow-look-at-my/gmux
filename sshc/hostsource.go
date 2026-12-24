// hostsource.go holds where the keys of a host come from: the files, a program of the config, and the DNS.

package sshc

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net/netip"
	"os/exec"
	"slices"
	"strings"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"github.com/wow-look-at-my/go-tmux/internal/names"
	"github.com/wow-look-at-my/go-tmux/pty"
	"github.com/wow-look-at-my/go-tmux/sshconf"
	"golang.org/x/crypto/ssh"
)

// commandSource is how an entry of KnownHostsCommand names its file.
const commandSource = "KnownHostsCommand-"

func fromCommand(entry hostfile.Entry) bool { return strings.HasPrefix(entry.File, commandSource) }

// entries are the keys the files and KnownHostsCommand have for a name. why tells the program what is asked.
func (h *hostKeys) entries(name, why string, key ssh.PublicKey) ([]hostfile.Entry, error) {
	entries := hostfile.Load(slices.Concat(h.own, h.machine), name)
	if !h.s.conf.Set("knownhostscommand") {
		return entries, nil
	}
	words, err := sshconf.Words(h.s.conf.Value("knownhostscommand"))
	if err != nil {
		return nil, fmt.Errorf("KnownHostsCommand: %w", err)
	}
	more := map[byte]string{'H': name, 'I': why, 't': "NONE", 'f': "NONE", 'K': "NONE"}
	if key != nil {
		more['t'], more['f'] = key.Type(), h.print(key)
		more['K'] = base64.StdEncoding.EncodeToString(key.Marshal())
	}
	for i, word := range words[1:] {
		if words[i+1], err = h.s.conf.Expand(word, true, more); err != nil {
			return nil, fmt.Errorf("KnownHostsCommand: %w", err)
		}
	}
	// The config names a program here, so this is started.
	cmd := exec.CommandContext(h.s.ctx, words[0], words[1:]...)
	if h.s.o.Console != nil {
		cmd.Stderr = h.s.o.Console
	}
	text, err := pty.Output(cmd)
	if err != nil {
		return nil, fmt.Errorf("KnownHostsCommand: %w", err)
	}
	return append(entries, hostfile.Read(string(text), commandSource+why, name)...), nil
}

const certSuffix = "-cert-v01@openssh.com"

// kindOf is the kind of plain key an algorithm signs with.
func kindOf(algorithm string) string {
	if plain, ok := strings.CutSuffix(algorithm, certSuffix); ok {
		if algorithm = plain; strings.HasPrefix(plain, "sk-") {
			algorithm += "@openssh.com"
		}
	}
	if strings.HasPrefix(algorithm, "rsa-sha2-") {
		return ssh.KeyAlgoRSA
	}
	return algorithm
}

// takes reports whether the config accepts a plain key of a host.
func (h *hostKeys) takes(key ssh.PublicKey) bool {
	return slices.ContainsFunc(h.accepted, func(name string) bool {
		return !strings.HasSuffix(name, certSuffix) && kindOf(name) == key.Type()
	})
}

// algorithms are the kinds of key to ask the host for. A kind that is known comes first: a host shows one key. A config
// that writes the whole list also gives its order.
func (h *hostKeys) algorithms() ([]string, error) {
	list, err := h.s.algorithms("hostkeyalgorithms", hostKeyNames)
	if err != nil {
		return nil, failed(Program, "HostKeyAlgorithms: %w", err)
	}
	h.accepted = list
	if own := h.s.conf.Value("hostkeyalgorithms"); own != "" && !strings.ContainsAny(own[:1], "+-^") {
		return list, nil
	}
	entries, err := h.entries(h.name, "ORDER", nil)
	if err != nil {
		return nil, failed(Auth, "%w", err)
	}
	has := func(marker hostfile.Marker, kind string) bool {
		return slices.ContainsFunc(entries, func(entry hostfile.Entry) bool {
			return entry.Marker == marker && (kind == "" || entry.Key.Type() == kind)
		})
	}
	if has(hostfile.Plain, kindOf(list[0])) {
		return list, nil
	}
	var first, last []string
	for _, name := range list {
		if strings.HasSuffix(name, certSuffix) && has(hostfile.Authority, "") || has(hostfile.Plain, kindOf(name)) {
			first = append(first, name)
		} else {
			last = append(last, name)
		}
	}
	return append(first, last...), nil
}

// inDNS asks the DNS for the fingerprint of a key. It is true when the config takes the word of the DNS for it. The
// records are of the name of the host, so they say nothing about a host that goes by an alias.
func (h *hostKeys) inDNS(key ssh.PublicKey) bool {
	conf := h.s.conf
	how := strings.ToLower(conf.Value("verifyhostkeydns"))
	if how == "" || how == "no" || how == "false" || h.alias != "" {
		return false
	}
	if cert, ok := key.(*ssh.Certificate); ok {
		key = cert.Key
	}
	if !h.takes(key) {
		return false
	}
	h.dns, h.dnsHas = true, false
	if _, err := netip.ParseAddr(conf.HostName); err == nil {
		return false
	}
	records, secure, err := names.Fingerprints(h.s.ctx, conf.HostName)
	if err != nil {
		h.s.o.logf("%s: the DNS gives no fingerprints: %v", conf.Name, err)
		return false
	}
	if len(records) == 0 {
		return false
	}
	h.dnsHas = matches(records, key)
	if h.dnsHas {
		return secure && how != "ask"
	}
	h.warnChanged(key)
	h.s.tell("Update the SSHFP RR in DNS with the new host key to get rid of this message.\n")
	return false
}

// matches reports whether a record has the fingerprint of a key, and none for its kind has another.
func matches(records []names.Fingerprint, key ssh.PublicKey) bool {
	kind := uint8(0)
	switch name := key.Type(); {
	case name == ssh.KeyAlgoRSA:
		kind = 1
	case strings.HasPrefix(name, "ecdsa-"):
		kind = 3
	case name == ssh.KeyAlgoED25519:
		kind = 4
	}
	blob, found := key.Marshal(), false
	for _, record := range records {
		if kind == 0 || record.Algorithm != kind {
			continue
		}
		var digest []byte
		switch record.Hash {
		case 1:
			sum := sha1.Sum(blob)
			digest = sum[:]
		case 2:
			sum := sha256.Sum256(blob)
			digest = sum[:]
		default:
			continue
		}
		if len(record.Digest) != len(digest) {
			continue
		}
		if string(digest) != string(record.Digest) {
			return false
		}
		found = true
	}
	return found
}
