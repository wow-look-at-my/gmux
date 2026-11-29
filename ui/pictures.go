// pictures.go holds the pictures of the panes on the client's terminal. The terminal gets each picture one time,
// and the pane's widget then draws the placeholder cells that the terminal fills with it.

package ui

import (
	"strconv"
	"time"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/mux"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml"
	"github.com/wow-look-at-my/tml/cell"
)

// forgetPicture is how long a picture stays in the terminal after it was last on screen.
const forgetPicture = 30 * time.Second

// pictureOf names a picture of a pane.
type pictureOf struct {
	pane int
	key  uint32
}

// shownPicture is a picture the terminal holds: the id it has there.
type shownPicture struct {
	id   uint32
	seen time.Time
	step uint64
}

// pictures is what the client's terminal holds of the pictures in the panes.
type pictures struct {
	// on is set for a terminal that draws a picture in placeholder cells.
	on bool
	// send hands one graphics command to the terminal. A test replaces it.
	send func(control string, payload []byte)
	sent map[pictureOf]*shownPicture
	// places are the texts of placeholder cells, by row and column.
	places map[[2]int]string
}

// syncPictures sends the terminal each picture. The panes on screen show that it does not hold yet, and
// takes back the ones no pane has shown for a while.
func (c *Client) syncPictures(p *tml.Program) {
	pics := &c.pics
	if !pics.on {
		return
	}
	if pics.send == nil {
		pics.send = p.Graphics
	}
	if pics.sent == nil {
		pics.sent = map[pictureOf]*shownPicture{}
	}
	now := c.now()
	view := c.mux.View(c.session)
	for _, shown := range append(append([]mux.PaneView(nil), view.Panes...), view.Floats...) {
		pane := shown.Pane
		news := pane.Pictures(func(key uint32) (uint64, bool) {
			known := pics.sent[pictureOf{pane.ID, key}]
			if known == nil {
				return 0, false
			}
			known.seen = now
			return known.step, true
		})
		for _, picture := range news {
			of := pictureOf{pane.ID, picture.Key}
			if picture.Fresh {
				pics.sent[of] = &shownPicture{id: pics.freeID(), seen: now}
				pics.send(transmit(pics.sent[of].id, picture.Picture), picture.Data)
			}
			// The terminal plays the animation. It gets each step as the program sent it, for its own picture.
			shown := pics.sent[of]
			for _, step := range picture.Steps {
				pics.send(step.Control+",q=2,i="+strconv.FormatUint(uint64(shown.id), 10), step.Data)
				shown.step = step.Seq
			}
		}
	}
	for of, shown := range pics.sent {
		if now.Sub(shown.seen) > forgetPicture {
			pics.send("a=d,d=I,q=2,i="+strconv.FormatUint(uint64(shown.id), 10), nil)
			delete(pics.sent, of)
		}
	}
}

// firstPictureID is the lowest id a picture gets.
const firstPictureID = 16

// freeID is the lowest id no picture in the terminal has.
func (pics *pictures) freeID() uint32 {
	used := set.New[uint32]()
	for _, shown := range pics.sent {
		used.Add(shown.id)
	}
	id := uint32(firstPictureID)
	for used.Contains(id) {
		id++
	}
	return id
}

// pictureColour is the colour that names a picture in a cell: a palette colour while the id is one.
func pictureColour(id uint32) cell.Color {
	if id < 256 {
		return cell.Indexed(uint8(id))
	}
	return cell.RGB(uint8(id>>16), uint8(id>>8), uint8(id))
}

// transmit is the command that gives the terminal a picture under an id, to be drawn in placeholder cells.
func transmit(id uint32, picture vt.Picture) string {
	number := func(key string, n int) string { return "," + key + "=" + strconv.Itoa(n) }
	control := "a=T,U=1,q=2,i=" + strconv.FormatUint(uint64(id), 10) + number("f", picture.Format) +
		number("c", picture.Cols) + number("r", picture.Rows)
	if picture.Format != 100 {
		control += number("s", picture.Width) + number("v", picture.Height)
	}
	if picture.Zlib {
		control += ",o=z"
	}
	for _, part := range []struct {
		key string
		n   int
	}{{"x", picture.X}, {"y", picture.Y}, {"w", picture.W}, {"h", picture.H}} {
		if part.n > 0 {
			control += number(part.key, part.n)
		}
	}
	return control
}

// dropPictures takes every picture of this client out of the terminal, which keeps them past the client's end.
func (c *Client) dropPictures() {
	if c.pics.send == nil {
		return
	}
	for of, shown := range c.pics.sent {
		c.pics.send("a=d,d=I,q=2,i="+strconv.FormatUint(uint64(shown.id), 10), nil)
		delete(c.pics.sent, of)
	}
}

// pictureGlyph is what a pane draws for the cell of a picture. This covers the placeholder the terminal fills
// with the part of the picture, or a blank for a picture the terminal does not hold.
func (c *Client) pictureGlyph(pane int, at vt.PictureCell) cell.Glyph {
	shown := c.pics.sent[pictureOf{pane, at.Key}]
	if shown == nil {
		return cell.Glyph{Text: " ", Width: 1}
	}
	place := [2]int{at.Row, at.Col}
	text, ok := c.pics.places[place]
	if !ok {
		if c.pics.places == nil {
			c.pics.places = map[[2]int]string{}
		}
		text = vt.PlaceholderText(at.Row, at.Col)
		c.pics.places[place] = text
	}
	return cell.Glyph{Text: text, Width: 1, Style: cell.Style{Fg: pictureColour(shown.id)}}
}
