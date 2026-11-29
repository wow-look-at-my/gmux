// pictures_test.go covers the pictures of a pane on the client's terminal.

package ui

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/cell"
)

// sentCommand is one graphics command a client handed to its terminal.
type sentCommand struct {
	control string
	payload []byte
}

// pngHead is the start of a PNG file of a size, which is what a pane reads of one.
func pngHead(width, height int) []byte {
	head := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	head = binary.BigEndian.AppendUint32(head, uint32(width))
	return append(binary.BigEndian.AppendUint32(head, uint32(height)), "pixels"...)
}

// pictureRig is a rig whose terminal shows pictures, with the commands its client sent to that terminal.
func pictureRig(t *testing.T) (*rig, *[]sentCommand) {
	r := newRig(t, 60, 12)
	var sent []sentCommand
	r.mux.SetPictures(true)
	r.client.pics.on = true
	r.client.pics.send = func(control string, payload []byte) {
		sent = append(sent, sentCommand{control, append([]byte(nil), payload...)})
	}
	return r, &sent
}

// find is the first cell of the frame with a text.
func (r *rig) find(text string) (x, y int, found bool) {
	frame := r.frame()
	for y := range r.height {
		for x := range r.width {
			if frame.At(x, y).Text == text {
				return x, y, true
			}
		}
	}
	return 0, 0, false
}

func TestAPaneShowsAPictureThroughTheTerminal(t *testing.T) {
	r, sent := pictureRig(t)
	file := pngHead(30, 40)
	r.typeLine(`printf '\033_Ga=T,f=100,i=4,c=3,r=2,q=2;` + base64.StdEncoding.EncodeToString(file) + `\033\\'`)
	r.eventually(func() bool {
		r.send(frameMsg{})
		return len(*sent) == 1
	}, "the picture never reached the terminal")
	assert.Equal(t, sentCommand{"a=T,U=1,q=2,i=16,f=100,c=3,r=2", file}, (*sent)[0],
		"the terminal gets the picture as the pane got it, under an id of the client's, for placeholder cells")

	// The pane draws the placeholders the terminal fills: each cell names the picture by colour and its own place.
	x, y, found := r.find(vt.PlaceholderText(0, 0))
	require.True(t, found, "no cell of the picture on screen:\n%v", r.lines())
	frame := r.frame()
	for row := range 2 {
		for col := range 3 {
			drawn := frame.At(x+col, y+row)
			assert.Equal(t, vt.PlaceholderText(row, col), drawn.Text, "row %d, column %d", row, col)
			assert.Equal(t, cell.Indexed(16), drawn.Style.Fg, "a palette colour, which every terminal writes the same way")
		}
	}
	assert.NotEqual(t, vt.PlaceholderText(0, 3), frame.At(x+3, y).Text)

	// A picture goes out one time, however many frames show it.
	r.send(frameMsg{})
	r.send(frameMsg{})
	assert.Len(t, *sent, 1)

	// A picture nothing shows any more leaves the terminal after a while.
	r.typeLine(`printf '\033[2J\033[H'`)
	r.eventually(func() bool { _, _, found := r.find(vt.PlaceholderText(0, 0)); return !found }, "the screen never cleared")
	r.now = r.now.Add(forgetPicture + time.Second)
	r.send(frameMsg{})
	require.Len(t, *sent, 2)
	assert.Equal(t, "a=d,d=I,q=2,i=16", (*sent)[1].control)

	// Past the palette a true colour names the picture.
	assert.Equal(t, cell.Indexed(255), pictureColour(255))
	assert.Equal(t, cell.RGB(0, 1, 0), pictureColour(256))
}

func TestTheTerminalPlaysTheAnimationOfAPicture(t *testing.T) {
	r, sent := pictureRig(t)
	file := base64.StdEncoding.EncodeToString(pngHead(30, 40))
	r.typeLine(`printf '\033_Ga=T,f=100,i=4,c=3,r=2,q=2;` + file + `\033\\\033_Ga=f,i=4,f=100,z=40,q=2;` + file + `\033\\'`)
	r.eventually(func() bool {
		r.send(frameMsg{})
		return len(*sent) == 2
	}, "the picture and its frame never reached the terminal")
	assert.Equal(t, sentCommand{"a=f,f=100,z=40,q=2,i=16", pngHead(30, 40)}, (*sent)[1],
		"a frame goes on as the program sent it, for the terminal's own picture")

	// What the program says of the run goes on too, one time each.
	r.typeLine(`printf '\033_Ga=a,i=4,s=3,v=1,q=2\033\\'`)
	r.eventually(func() bool {
		r.send(frameMsg{})
		return len(*sent) == 3
	}, "the start of the animation never reached the terminal")
	assert.Equal(t, sentCommand{"a=a,s=3,v=1,q=2,i=16", nil}, (*sent)[2])
	r.send(frameMsg{})
	assert.Len(t, *sent, 3)

	// A terminal that lost the picture gets it again, with every step.
	r.client.dropPictures()
	*sent = nil
	r.send(frameMsg{})
	require.Len(t, *sent, 3)
	assert.Equal(t, "a=T,U=1,q=2,i=16,f=100,c=3,r=2", (*sent)[0].control)
	assert.Equal(t, "a=f,f=100,z=40,q=2,i=16", (*sent)[1].control)
	assert.Equal(t, "a=a,s=3,v=1,q=2,i=16", (*sent)[2].control)
}

func TestAClientTakesItsPicturesWithIt(t *testing.T) {
	r, sent := pictureRig(t)
	pixels := base64.StdEncoding.EncodeToString(make([]byte, 2*1*4))
	r.typeLine(`printf '\033_Ga=T,f=32,s=2,v=1,c=1,r=1,x=1,w=1,q=2;` + pixels + `\033\\'`)
	r.eventually(func() bool {
		r.send(frameMsg{})
		return len(*sent) == 1
	}, "the picture never reached the terminal")
	assert.Equal(t, "a=T,U=1,q=2,i=16,f=32,c=1,r=1,s=2,v=1,x=1,w=1", (*sent)[0].control,
		"raw pixels go with their size, and a part of a picture with its place")

	r.client.dropPictures()
	require.Len(t, *sent, 2)
	assert.Equal(t, "a=d,d=I,q=2,i=16", (*sent)[1].control)
	r.client.dropPictures()
	assert.Len(t, *sent, 2, "a picture goes one time")
}

func TestATerminalWithNoPicturesGetsNone(t *testing.T) {
	r := newRig(t, 60, 12)
	r.mux.SetPictures(true)
	sent := 0
	r.client.pics.send = func(string, []byte) { sent++ }
	r.typeLine(`printf '\033_Ga=T,f=100,i=4,c=3,r=2,q=2;` + base64.StdEncoding.EncodeToString(pngHead(30, 40)) + `\033\\done'`)
	r.shows("done")
	r.send(frameMsg{})
	assert.Zero(t, sent)
	_, _, found := r.find(vt.PlaceholderText(0, 0))
	assert.False(t, found, "the cells of the picture are blank on a terminal that draws none")
}
