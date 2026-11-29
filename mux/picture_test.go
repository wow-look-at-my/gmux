package mux

import (
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/vt"
)

func TestTheTerminalsVariablesSayWhetherItShowsPictures(t *testing.T) {
	for _, c := range []struct {
		env      []string
		shows    bool
		identity string
	}{
		{nil, false, "gmux"},
		{[]string{"TERM=xterm-256color", "TERM_PROGRAM=Apple_Terminal"}, false, "gmux"},
		{[]string{"TERM=xterm-ghostty"}, true, "ghostty " + knownVersion},
		{[]string{"TERM=xterm-kitty"}, true, "ghostty " + knownVersion},
		{[]string{"TERM=xterm-256color", "KITTY_WINDOW_ID=3"}, true, "ghostty " + knownVersion},
		{[]string{"TERM=xterm-256color", "GHOSTTY_RESOURCES_DIR=/r"}, true, "ghostty " + knownVersion},
		{[]string{"TERM_PROGRAM=ghostty", "TERM_PROGRAM_VERSION=9.8.7"}, true, "ghostty 9.8.7"},
		{[]string{"TERM=xterm-256color", PicturesEnv + "=1"}, true, "ghostty " + knownVersion},
		{[]string{"TERM=xterm-ghostty", PicturesEnv + "=0"}, false, "gmux"},
		// A terminal that is written fewer colours than the palette has gets no picture, whatever it says.
		{[]string{"TERM=linux", PicturesEnv + "=1"}, false, "gmux"},
		{[]string{"TERM=xterm-ghostty", "NO_COLOR=1"}, false, "gmux"},
		{[]string{"TERM=linux", "TERM=xterm-256color", PicturesEnv + "=1"}, true, "ghostty " + knownVersion},
	} {
		assert.Equal(t, c.shows, ShowsPictures(c.env), "%v", c.env)
		assert.Equal(t, c.identity, identityOf(c.env), "%v", c.env)
	}
}

// pngFile is the start of a PNG file of a size.
func pngFile(width, height int) []byte {
	head := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	head = binary.BigEndian.AppendUint32(head, uint32(width))
	return append(binary.BigEndian.AppendUint32(head, uint32(height)), "pixels"...)
}

func TestAPaneOnATerminalWithPicturesSaysSoToItsPrograms(t *testing.T) {
	m := newMux(t)
	env := append(without(os.Environ(), "TERM_PROGRAM", "TERM_PROGRAM_VERSION"), "PS1=$ ", "ENV=")

	// Before any terminal said what it shows, a pane knows no pictures and names itself.
	plain := newSession(t, m, SessionOptions{Name: "plain", Env: env})
	typeLine(m, plain, `printf '\033[>q\033_Ga=q,i=5,s=1,v=1,f=24;AAAA\033\\'; echo :${TERM_PROGRAM-none}:; cat -v`)
	shows(t, m, plain, ":none:")
	shows(t, m, plain, "^[P>|gmux^[\\")
	assert.NotContains(t, screenText(m, plain), "_Gi=5", "a question about pictures gets no answer")

	// A terminal that shows pictures makes every pane answer, by the name programs pick their abilities from.
	m.SetTerminal([]string{"TERM=xterm-ghostty"})
	m.SetCellSize(8, 16)
	m.SetCellSize(0, 0)
	ghostty := newSession(t, m, SessionOptions{Name: "ghostty", Env: env})
	typeLine(m, ghostty, `printf '\033[>q\033[16t\033_Ga=q,i=5,s=1,v=1,f=24;AAAA\033\\'; echo :$TERM_PROGRAM $TERM_PROGRAM_VERSION:; stty size; cat -v`)
	shows(t, m, ghostty, ":ghostty "+knownVersion+":")
	shows(t, m, ghostty, "^[P>|ghostty "+knownVersion+"^[\\")
	shows(t, m, ghostty, "^[[6;16;8t")
	shows(t, m, ghostty, "^[_Gi=5;OK^[\\")

	// The name the session's own terminal gave stays as it is.
	named := newSession(t, m, SessionOptions{Name: "named", Env: append(env, "TERM_PROGRAM=WezTerm")})
	typeLine(m, named, "echo :$TERM_PROGRAM:")
	shows(t, m, named, ":WezTerm:")

	// The panes that were there hear of the change too.
	typeLine(m, plain, "")
	m.ActivePane(plain).Input([]byte("\x04"))
	typeLine(m, plain, `printf '\033_Ga=q,i=6,s=1,v=1,f=24;AAAA\033\\'; cat -v`)
	shows(t, m, plain, "^[_Gi=6;OK^[\\")
}

func TestAClientLearnsThePicturesAPaneShows(t *testing.T) {
	m := newMux(t)
	m.SetTerminal([]string{"TERM=xterm-ghostty"})
	s := newSession(t, m, SessionOptions{})
	pane := m.ActivePane(s)
	assert.Empty(t, pane.Pictures(func(uint32) bool { return false }))

	file := pngFile(20, 20)
	command := `printf '\033_Ga=T,f=100,i=4,c=2,r=1,q=2;` + base64.StdEncoding.EncodeToString(file) + `\033\\'`
	typeLine(m, s, command)
	var found []vt.Picture
	require.Eventually(t, func() bool {
		found = pane.Pictures(func(uint32) bool { return false })
		return len(found) == 1
	}, wait, 10*time.Millisecond)
	assert.Equal(t, vt.Picture{Key: found[0].Key, Format: 100, Width: 20, Height: 20, Data: file, Cols: 2, Rows: 1}, found[0])

	var asked []uint32
	assert.Empty(t, pane.Pictures(func(key uint32) bool { asked = append(asked, key); return true }),
		"a picture the client holds is not handed over again")
	assert.Equal(t, []uint32{found[0].Key}, asked, "and the client hears that the pane still shows it")
}

func TestAProgramLeavesAPictureInAFile(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "picture.png")
	require.NoError(t, os.WriteFile(file, []byte("0123456789"), 0o600))

	data, err := readPicture('f', file, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "0123456789", string(data))
	data, err = readPicture('f', file, 4, 3)
	require.NoError(t, err)
	assert.Equal(t, "3456", string(data), "a part of the file, from an offset")
	assert.FileExists(t, file, "a plain file stays")

	// A temporary file goes once it is read, when its name says it was made for this.
	temporary := filepath.Join(os.TempDir(), "gmux-test-"+temporaryMark+"-"+filepath.Base(dir))
	require.NoError(t, os.WriteFile(temporary, []byte("abc"), 0o600))
	t.Cleanup(func() { os.Remove(temporary) })
	data, err = readPicture('t', temporary, 0, 0)
	require.NoError(t, err)
	assert.Equal(t, "abc", string(data))
	assert.NoFileExists(t, temporary)
	_, err = readPicture('t', file, 0, 0)
	require.NoError(t, err)
	assert.FileExists(t, file, "a file with another name is nobody's to remove")

	for name, why := range map[string]string{
		"relative.png":                  "no whole path",
		filepath.Join(dir, "missing"):   "does not open",
		dir:                             "no plain file",
		"/proc/self/environ":            "no picture is read from /proc/",
		"/dev/zero":                     "no picture is read from /dev/",
		"/sys/kernel/../kernel/version": "no picture is read from /sys/",
	} {
		_, err := readPicture('f', name, 0, 0)
		require.ErrorContains(t, err, why, name)
	}
	_, err = readPicture('f', file, 0, 99)
	require.ErrorContains(t, err, "empty or too large")
	_, err = readPicture('s', "../etc/passwd", 0, 0)
	require.ErrorContains(t, err, "no name of shared memory")
	_, err = readPicture('s', "gmux-test-no-such-memory", 0, 0)
	require.Error(t, err)
}

func TestAProgramReadsThePixelsOfItsTerminal(t *testing.T) {
	m := newMux(t)
	m.SetCellSize(9, 18)
	s := newSession(t, m, SessionOptions{Cols: 80, Rows: 24})
	// The size a program reads from its terminal is in cells and in pixels.
	typeLine(m, s, `printf '\033[14t'; cat -v`)
	pane := m.ActivePane(s)
	info := pane.Info()
	shows(t, m, s, "^[[4;"+strconv.Itoa(info.Rows*18)+";"+strconv.Itoa(info.Cols*9)+"t")
	backend := pane.backend.(*localBackend)
	backend.size.Lock()
	defer backend.size.Unlock()
	assert.Equal(t, [2]int{9, 18}, [2]int{backend.cellWidth, backend.cellHeight})
}
