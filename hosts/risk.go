// risk.go holds what the gmux of a host says can end it with every session it holds.

package hosts

import (
	"sort"
	"strings"
	"time"

	"github.com/wow-look-at-my/go-tmux/tmuxctl"
)

// standingFormat asks a gmux for its risk and for the shell line that ends it there. tmux knows neither variable.
const standingFormat = "#{gmux_risk}\t#{gmux_shield}"

// riskBeat is how often a host with a risk is asked whether the risk is over.
const riskBeat = 5 * time.Second

// Risk is a host whose gmux server something can end with all its sessions.
type Risk struct {
	// Host names the host, and Risk says what can end its server.
	Host, Risk string
	// Shield is the shell line that ends the risk when it runs on the host.
	Shield string
}

// stands keeps what the gmux of this connection said of itself. A host with a risk is asked again until it is over.
func (h *host) stands(risk, shield string) {
	h.mu.Lock()
	had := h.risk != ""
	h.risk, h.shield = risk, shield
	c := h.client
	h.mu.Unlock()
	if risk != "" && !had && c != nil {
		go h.watchRisk(c)
	}
	if (risk != "") != had {
		h.poke()
	}
}

// watchRisk asks the gmux of a connection where it stands, until its risk is over or the connection is.
func (h *host) watchRisk(c *tmuxctl.Client) {
	ticker := time.NewTicker(riskBeat)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
		case <-h.stop:
			return
		}
		h.mu.Lock()
		over := h.client != c || h.risk == ""
		h.mu.Unlock()
		if over {
			return
		}
		_ = c.Send(func(r []tmuxctl.Result) {
			if r[0].Err || len(r[0].Lines) == 0 || h.current() != c {
				return
			}
			fields := append(strings.Split(r[0].Lines[0], "\t"), "")
			h.stands(fields[0], fields[1])
		}, tmuxctl.Cmd{"display-message", "-p", standingFormat})
	}
}

// Risks are the hosts whose gmux server said that something can end it with all its sessions, sorted by name.
func (m *Manager) Risks() []Risk {
	var risks []Risk
	for name, l := range m.byName() {
		for _, h := range append([]*host{l.keeper}, l.mirrors...) {
			if h == nil {
				continue
			}
			h.mu.Lock()
			risk, shield := h.risk, h.shield
			h.mu.Unlock()
			if risk != "" {
				risks = append(risks, Risk{Host: name, Risk: risk, Shield: shield})
				break
			}
		}
	}
	sort.Slice(risks, func(i, j int) bool { return risks[i].Host < risks[j].Host })
	return risks
}
