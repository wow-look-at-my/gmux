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
	none := func(uint32) (uint64, bool) { return 0, false }
	assert.Empty(t, pane.Pictures(none))

	file := pngFile(20, 20)
	command := `printf '\033_Ga=T,f=100,i=4,c=2,r=1,q=2;` + base64.StdEncoding.EncodeToString(file) + `\033\\'`
	typeLine(m, s, command)
	var found []PictureNews
	require.Eventually(t, func() bool {
		found = pane.Pictures(none)
		return len(found) == 1
	}, wait, 10*time.Millisecond)
	key := found[0].Key
	assert.Equal(t, PictureNews{
		Picture: vt.Picture{Key: key, Format: 100, Width: 20, Height: 20, Data: file, Cols: 2, Rows: 1}, Fresh: true,
	}, found[0])

	var asked []uint32
	holds := func(step uint64) func(uint32) (uint64, bool) {
		return func(key uint32) (uint64, bool) { asked = append(asked, key); return step, true }
	}
	assert.Empty(t, pane.Pictures(holds(0)), "a picture the client holds is not handed over again")
	assert.Equal(t, []uint32{key}, asked, "and the client hears that the pane still shows it")

	// The frames a program adds are news for a client that holds the picture, from the last step it has on.
	frame := base64.StdEncoding.EncodeToString(pngFile(20, 20))
	typeLine(m, s, `printf '\033_Ga=f,i=4,f=100,z=40,q=2;`+frame+`\033\\\033_Ga=a,i=4,s=3,q=2\033\\'`)
	require.Eventually(t, func() bool {
		found = pane.Pictures(holds(0))
		return len(found) == 1 && len(found[0].Steps) == 2
	}, wait, 10*time.Millisecond)
	assert.Equal(t, vt.Picture{Key: key}, found[0].Picture, "the picture itself is not sent again")
	assert.False(t, found[0].Fresh)
	assert.Equal(t, "a=f,f=100,z=40", found[0].Steps[0].Control)
	assert.Equal(t, pngFile(20, 20), found[0].Steps[0].Data)
	assert.Equal(t, "a=a,s=3", found[0].Steps[1].Control)
	later := pane.Pictures(holds(found[0].Steps[0].Seq))
	require.Len(t, later, 1)
	assert.Equal(t, found[0].Steps[1:], later[0].Steps)
	assert.Empty(t, pane.Pictures(holds(found[0].Steps[1].Seq)))

	// A client that comes later gets the picture and every step.
	whole := pane.Pictures(none)
	require.Len(t, whole, 1)
	assert.True(t, whole[0].Fresh)
	assert.Equal(t, found[0].Steps, whole[0].Steps)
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
