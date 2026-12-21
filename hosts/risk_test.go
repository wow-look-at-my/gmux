package hosts

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// The gmux of a host says in its first answer whether something can end it. The manager lists the host for as
// long as it does, a host one time however many links say so.
func TestAHostWhoseGmuxIsAtRiskIsListedUntilTheRiskIsOver(t *testing.T) {
	m := New(Options{Owner: "one", Logf: t.Logf})
	t.Cleanup(func() { m.Shutdown(time.Second) })
	keeper := newHost(m, Host{Name: "web", Kind: "local"})
	mirror := newHost(m, Host{Name: "web", Kind: "local"})
	safe := newHost(m, Host{Name: "db", Kind: "local"})
	m.mu.Lock()
	m.hosts["web"], m.hosts["db"] = keeper, safe
	m.mirrors = append(m.mirrors, mirror)
	m.mu.Unlock()
	assert.Empty(t, m.Risks(), "no host said anything of a risk")

	risk := "systemd-oomd can end the control group /a.scope whole, and gmux with it"
	keeper.stands(risk, "the line of web")
	mirror.stands(risk, "the line of web")
	safe.stands("", "")
	assert.Equal(t, []Risk{{Host: "web", Risk: risk, Shield: "the line of web"}}, m.Risks())

	// A tmux knows neither variable of the question, and its answer has both empty.
	keeper.stands("", "")
	assert.Equal(t, []Risk{{Host: "web", Risk: risk, Shield: "the line of web"}}, m.Risks(), "the mirror still says so")
	mirror.stands("", "")
	assert.Empty(t, m.Risks(), "the risk is over once no link says so")
}
