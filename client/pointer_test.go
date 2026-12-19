package client

import (
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/internal/ttytest"
	"github.com/wow-look-at-my/go-tmux/server"
	"github.com/wow-look-at-my/go-tmux/vt"
)

func TestAProgramThatTakesThePointerReadsOnlyThePointer(t *testing.T) {
	_, socket := serve(t)
	term := ttytest.Open(t, 100, 24)
	attach(socket, server.Request{Create: true, Name: "pointer", Env: env()}, term)
	term.Shows("sh ×")

	// The modes of a program made with crossterm: every key as a report, every move, the focus, a paste.
	term.Send(`printf '\033[>11u\033[?1000h\033[?1002h\033[?1003h\033[?1015h\033[?1006h\033[?2004h\033[?1004h'; ` +
		"stty raw -echo; echo reader-is-\"up\"; cat -v\r")
	term.Shows("reader-is-up")
	require.Eventually(t, func() bool { return term.Modes().Mouse == vt.MouseAny }, ttytest.Wait, 10*time.Millisecond)

	x, y := term.Find("reader-is-up")
	for i := range 6 {
		term.Move(x+3*i, y+2+i)
	}
	term.Send("\x1b[122u")
	term.Shows("^[[122u")

	read := strings.ReplaceAll(term.Text(), "\n", "")
	read = read[strings.Index(read, "reader-is-up")+len("reader-is-up"):]
	read = read[:strings.Index(read, "^[[122u")]
	read = regexp.MustCompile(`\^\[\[<35;\d+;\d+M`).ReplaceAllString(strings.ReplaceAll(read, " ", ""), "")
	assert.Empty(t, read, "the program read something that is no move of the pointer:\n%s", term.Text())
}
