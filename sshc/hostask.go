// hostask.go holds the questions and the warnings about the key of a host, in the words of OpenSSH.

package sshc

import (
	"fmt"
	"net"
	"slices"
	"strings"

	"github.com/wow-look-at-my/go-tmux/internal/hostfile"
	"golang.org/x/crypto/ssh"
)

const (
	bar  = "@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@@\n"
	swap = bar + "@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\n" + bar
	gone = bar + "@       WARNING: REVOKED HOST KEY DETECTED!               @\n" + bar
	fake = bar + "@       WARNING: POSSIBLE DNS SPOOFING DETECTED!          @\n" + bar
	// maxOtherNames is how many other names of a key a question lists.
	maxOtherNames = 8
)

// question asks the user about a key no file has.
func (h *hostKeys) question(key ssh.PublicKey, remote net.Addr) string {
	ip := ipOf(remote)
	if ip == "" {
		ip = "<no hostip for proxy command>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The authenticity of host '%s (%s)' can't be established.\n%s key fingerprint is: %s\n",
		h.name, ip, hostfile.Type(key), h.print(key))
	if h.s.conf.Yes("visualhostkey") {
		b.WriteString(h.picture(key) + "\n")
	}
	if h.dns {
		has := "No matching"
		if h.dnsHas {
			has = "Matching"
		}
		b.WriteString(has + " host key fingerprint found in DNS.\n")
	}
	others := hostfile.Others(slices.Concat(h.own, h.machine), h.name, h.address, key)
	if len(others) == 0 {
		b.WriteString("This key is not known by any other names.\n")
	} else {
		b.WriteString("This host key is known by the following other names/addresses:\n")
	}
	for _, other := range others[:min(len(others), maxOtherNames)] {
		b.WriteString("    " + other + "\n")
	}
	if more := len(others) - maxOtherNames; more > 0 {
		fmt.Fprintf(&b, "    (%d additional names omitted)\n", more)
	}
	return b.String() + "Are you sure you want to continue connecting (yes/no/[fingerprint])? "
}

// confirm asks a question for a yes. print is a fingerprint that stands for a yes too, or empty.
func (h *hostKeys) confirm(prompt, print string) error {
	name := h.s.conf.Name
	if !h.s.asks() {
		return h.s.refuse(Auth, "Host key verification failed: the key of %s is not known yet", name)
	}
	for {
		answer, err := h.s.o.Console.Ask(h.s.ctx, prompt, false)
		if err != nil {
			return h.s.refuse(Auth, "%w", err)
		}
		switch answer = strings.TrimSpace(answer); {
		case strings.EqualFold(answer, "yes"), print != "" && answer == print:
			return nil
		case answer == "", strings.EqualFold(answer, "no"):
			return h.s.refuse(Auth, "Host key verification failed: the key of %s was not accepted", name)
		}
		prompt = "Please type 'yes' or 'no': "
		if print != "" {
			prompt = "Please type 'yes', 'no' or the fingerprint: "
		}
	}
}

func (h *hostKeys) print(key ssh.PublicKey) string {
	return hostfile.Fingerprint(key, h.s.conf.Value("fingerprinthash"))
}

func (h *hostKeys) picture(key ssh.PublicKey) string {
	return hostfile.Picture(key, h.s.conf.Value("fingerprinthash"))
}
