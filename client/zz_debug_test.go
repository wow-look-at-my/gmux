package client

import (
	"testing"
	"time"

	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/server"
)

func TestZZDebugRows(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 100, 24)
	attach(socket, server.Request{Create: true, Name: "e2e", Env: env()}, term)
	term.Shows("sh ×")
	time.Sleep(500 * time.Millisecond)
	t.Logf("\n%q", term.Text())
	t.Fail()
}
