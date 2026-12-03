package tmuxctl

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestALineOfQuotedWordsReadsBackAsTheWords(t *testing.T) {
	words := []string{
		"plain", "a b", "it's", `double "quotes"`, "semi;colon ;", "$HOME and ~", "{braces}", `back\slash`,
		"tab\there", "héllo wörld €", "#{pane_id} ## #", "-dash", "--", "%if", "%3:pause", "%3", "",
	}
	var quoted []string
	for _, w := range words {
		q, err := Quote(w)
		require.NoError(t, err, w)
		quoted = append(quoted, q)
	}
	cmds, err := ParseLine("send-keys " + strings.Join(quoted, " ") + " ; kill-window -t @3")
	require.NoError(t, err)
	require.Len(t, cmds, 2)
	assert.Equal(t, Cmd(append([]string{"send-keys"}, words...)), cmds[0])
	assert.Equal(t, Cmd{"kill-window", "-t", "@3"}, cmds[1])

	cmds, err = ParseLine(`display-message -p "a \"b\" c" x\ y`)
	require.NoError(t, err)
	assert.Equal(t, []Cmd{{"display-message", "-p", `a "b" c`, "x y"}}, cmds)
	_, err = ParseLine("bad 'quote")
	assert.Error(t, err)
}

func TestOutputEscapesAndReadsBack(t *testing.T) {
	data := []byte("plain\r\n\x1b[31mred\\\x00\x7f é")
	escaped := Escape(data)
	assert.NotContains(t, escaped, "\n")
	assert.Equal(t, data, Unescape(nil, escaped))
}

func TestAReplayReadsBack(t *testing.T) {
	screen, err := ParseReplay([]Result{{Lines: ReplayLines(80, 24, []byte("\x1b[0mhello\r\n"), false)}})
	require.NoError(t, err)
	assert.Equal(t, Screen{Cols: 80, Rows: 24, Bytes: []byte("\x1b[0mhello\r\n")}, screen)
	_, err = ParseReplay([]Result{{Err: true, Lines: []string{"no such pane"}}})
	assert.Error(t, err)
}
