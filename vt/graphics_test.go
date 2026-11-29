package vt

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// png is the head of a PNG file of a size, which is all the screen reads of one.
func png(width, height int) []byte {
	head := []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\x0dIHDR")
	head = binary.BigEndian.AppendUint32(head, uint32(width))
	head = binary.BigEndian.AppendUint32(head, uint32(height))
	return append(head, "the rest of the file"...)
}

// graphic is one graphics command.
func graphic(control string, data []byte) string {
	return "\x1b_G" + control + ";" + base64.StdEncoding.EncodeToString(data) + "\x1b\\"
}

// pictureCells reads a row as the parts of pictures it shows: "key:row,col" for a cell of one, "." for another.
func pictureCells(s *Screen, y int) string {
	var out []string
	var left PictureCell
	for _, c := range s.Row(y) {
		at, ok := s.PictureAt(c, left)
		left = at
		if !ok {
			out = append(out, ".")
			continue
		}
		out = append(out, strconv.Itoa(int(at.Key))+":"+strconv.Itoa(at.Row)+","+strconv.Itoa(at.Col))
	}
	return strings.Join(out, " ")
}

func TestAProgramAsksWhetherTheTerminalShowsPictures(t *testing.T) {
	s := New(10, 4, Options{})
	got := replies(s)
	s.Write([]byte(graphic("i=31,s=1,v=1,a=q,t=d,f=24", []byte{1, 2, 3})))
	assert.Equal(t, []string{"\x1b_Gi=31;OK\x1b\\"}, *got)
	assert.False(t, s.HasPictures(), "a question keeps nothing")

	// A program that asks through a multiplexer in the pane doubles the escapes inside that one's string.
	*got = nil
	inner := strings.ReplaceAll(graphic("i=3,s=1,v=1,a=q,f=24", []byte{1, 2, 3}), "\x1b", "\x1b\x1b")
	s.Write([]byte("\x1bPtmux;" + inner + "\x1b\\after"))
	assert.Equal(t, []string{"\x1b_Gi=3;OK\x1b\\"}, *got)
	assert.Equal(t, "after", strings.TrimRight(s.String(), "\n"), "the text after the string prints")
}

func TestAScreenWhoseTerminalShowsNoPicturesKnowsNoProtocol(t *testing.T) {
	s := New(10, 4, Options{})
	got := replies(s)
	s.SetPictures(false)
	s.Write([]byte(graphic("i=31,s=1,v=1,a=q,f=24", []byte{1, 2, 3}) + graphic("a=T,f=100,i=5", png(20, 40)) + "text"))
	assert.Empty(t, *got, "the program gets no answer, and draws what it draws on a terminal with no pictures")
	assert.False(t, s.HasPictures())
	assert.Equal(t, "text", strings.TrimRight(s.String(), "\n"))

	// The fact outlives a reset, which is the program's and not the terminal's.
	s.Write([]byte("\x1bc" + graphic("i=31,s=1,v=1,a=q,f=24", []byte{1, 2, 3})))
	assert.Empty(t, *got)
	s.SetPictures(true)
	s.Write([]byte(graphic("i=31,s=1,v=1,a=q,f=24", []byte{1, 2, 3})))
	assert.Len(t, *got, 1)
}

func TestAPictureTakesTheCellsItsPixelsCover(t *testing.T) {
	s := New(6, 4, Options{})
	got := replies(s)
	file := png(20, 40)
	// The picture arrives in pieces, as a long one does.
	s.Write([]byte("ab" + graphic("a=T,f=100,i=5,m=1", file[:9]) + graphic("m=0", file[9:]) + "c"))

	assert.Equal(t, []string{"\x1b_Gi=5;OK\x1b\\"}, *got)
	require.True(t, s.HasPictures())
	assert.Equal(t, ". . 1:0,0 1:0,1 . .", pictureCells(s, 0))
	assert.Equal(t, ". . 1:1,0 1:1,1 . .", pictureCells(s, 1), "a cell is ten pixels by twenty until the terminal says")
	assert.Equal(t, "ab\n    c", strings.TrimRight(s.String(), "\n"), "a picture's cell reads as a blank, and the cursor stands after it")

	picture, ok := s.Picture(1)
	require.True(t, ok)
	assert.Equal(t, Picture{Key: 1, Format: 100, Width: 20, Height: 40, Data: file, Cols: 2, Rows: 2}, picture)
	assert.True(t, s.Row(0)[2].IsPicture())
	assert.False(t, s.Row(0)[0].IsPicture())

	// The cells are the terminal's own: with a known cell size the same picture takes other cells.
	s.SetCellSize(20, 20)
	s.Write([]byte("\x1b[H\x1b[2J" + graphic("a=p,i=5,q=1", nil)))
	assert.Equal(t, "2:0,0 . . . . .", pictureCells(s, 0))
	assert.Equal(t, "2:1,0 . . . . .", pictureCells(s, 1))
	assert.Equal(t, []string{"\x1b_Gi=5;OK\x1b\\"}, *got, "a quiet command that worked says nothing")
}

func TestAPictureScrollsWithTheText(t *testing.T) {
	s := New(4, 3, Options{})
	s.Write([]byte("top\r\n\n" + graphic("a=T,f=100,c=2,r=3", png(8, 8)) + "x"))
	assert.Equal(t, 2, s.HistoryLen(), "a picture that runs past the bottom scrolls the screen")
	assert.Equal(t, "1:0,0 1:0,1 . .", pictureCells(s, 0))
	assert.Equal(t, "1:2,0 1:2,1 . .", pictureCells(s, 2))
	assert.Equal(t, Cursor{X: 3, Y: 2, Visible: true}, s.Cursor(), "the cursor is after the picture, on its last row")

	// A program that wants the cursor left alone gets it back, and the picture stops at the bottom.
	s = New(4, 3, Options{})
	s.Write([]byte("\x1b[2;2H" + graphic("a=T,f=100,c=9,r=9,C=1", png(8, 8))))
	assert.Equal(t, ". . . .", pictureCells(s, 0))
	assert.Equal(t, ". 1:0,0 1:0,1 1:0,2", pictureCells(s, 1), "a picture is cut at the edge of the screen")
	assert.Equal(t, ". 1:1,0 1:1,1 1:1,2", pictureCells(s, 2))
	assert.Equal(t, 0, s.HistoryLen())
	assert.Equal(t, Cursor{X: 1, Y: 1, Visible: true}, s.Cursor())
}

func TestAPictureOfPixels(t *testing.T) {
	s := New(8, 4, Options{})
	got := replies(s)
	pixels := bytes.Repeat([]byte{9}, 2*2*4)
	var packed bytes.Buffer
	w := zlib.NewWriter(&packed)
	_, _ = w.Write(pixels)
	require.NoError(t, w.Close())

	s.Write([]byte(graphic("a=t,f=32,s=2,v=2,i=1", pixels) + graphic("a=t,f=32,s=2,v=2,i=2,o=z", packed.Bytes())))
	s.Write([]byte(graphic("a=t,f=32,s=3,v=2,i=3", pixels) + graphic("a=t,f=32,s=3,v=2,i=4,o=z", packed.Bytes())))
	s.Write([]byte(graphic("a=t,f=24,i=5", pixels) + graphic("a=t,f=7,s=1,v=1,i=6", pixels) + "\x1b_Ga=t,s=1,v=1,i=7;!!\x1b\\"))
	s.Write([]byte(graphic("a=t,f=100,i=8", pixels) + graphic("a=t,i=9,I=9,s=1,v=1", pixels) + graphic("a=t,t=x,i=10,s=1,v=1", pixels)))
	s.Write([]byte(graphic("a=p,i=77", nil) + graphic("a=z,i=1", nil)))
	assert.Equal(t, []string{
		"\x1b_Gi=1;OK\x1b\\",
		"\x1b_Gi=2;OK\x1b\\",
		"\x1b_Gi=3;ENODATA:the picture has fewer pixels than its size says\x1b\\",
		"\x1b_Gi=4;ENODATA:the picture has fewer pixels than its size says\x1b\\",
		"\x1b_Gi=5;EINVAL:a picture is between one pixel and 16384 pixels a side\x1b\\",
		"\x1b_Gi=6;EINVAL:a picture is 24 or 32 bit pixels, or a PNG file\x1b\\",
		"\x1b_Gi=7;EINVAL:the data is not base64\x1b\\",
		"\x1b_Gi=8;EBADPNG:the data is no PNG file\x1b\\",
		"\x1b_Gi=9,I=9;EINVAL:a picture has an id or a number, not both\x1b\\",
		"\x1b_Gi=10;EINVAL:the terminal knows no such way to send a picture\x1b\\",
		"\x1b_Gi=77;ENOENT:no picture has that id\x1b\\",
		"\x1b_Gi=1;EINVAL:the terminal knows no such command\x1b\\",
	}, *got)

	// Deflated pixels go on to the terminal as they came.
	s.Write([]byte(graphic("a=p,i=2,c=1,r=1,q=2", nil)))
	picture, ok := s.Picture(1)
	require.True(t, ok)
	assert.Equal(t, Picture{Key: 1, Format: 32, Zlib: true, Width: 2, Height: 2, Data: packed.Bytes(), Cols: 1, Rows: 1}, picture)
}

func TestAPictureWithANumberOrNoName(t *testing.T) {
	s := New(8, 2, Options{})
	got := replies(s)
	s.Write([]byte(graphic("a=T,I=4,f=100,c=1,r=1", png(1, 1)) + graphic("a=T,f=100,c=1,r=1", png(1, 1))))
	require.Len(t, *got, 1, "a picture with no name gets no answer")
	assert.Regexp(t, `^\x1b_Gi=\d+,I=4;OK\x1b\\$`, (*got)[0], "a picture with a number hears the id it got")
	assert.Equal(t, "1:0,0 2:0,0 . . . . . .", pictureCells(s, 0))

	// The number names the picture afterwards.
	s.Write([]byte(graphic("a=p,I=4,c=2,r=1,p=3", nil)))
	assert.Regexp(t, `^\x1b_GI=4,p=3;OK\x1b\\$`, (*got)[1])
	assert.Equal(t, "1:0,0 2:0,0 3:0,0 3:0,1 . . . .", pictureCells(s, 0))
}

func TestAPictureInAFile(t *testing.T) {
	s := New(8, 2, Options{})
	got := replies(s)
	s.Write([]byte(graphic("a=T,t=f,f=100,i=1", []byte("/tmp/picture.png"))))
	assert.Equal(t, []string{"\x1b_Gi=1;EBADF:this terminal reads no file of the program's host\x1b\\"}, *got)

	var asked []any
	s.OnPictureFile(func(medium byte, name string, size, offset int) ([]byte, error) {
		asked = append(asked, string(medium), name, size, offset)
		if name == "/missing" {
			return nil, errors.New("no such file")
		}
		return png(10, 20), nil
	})
	*got = nil
	s.Write([]byte(graphic("a=T,t=t,f=100,i=1,S=5,O=2", []byte("/tmp/picture.png")) + graphic("a=T,t=s,f=100,i=2", []byte("/missing"))))
	assert.Equal(t, []string{"\x1b_Gi=1;OK\x1b\\", "\x1b_Gi=2;EBADF:no such file\x1b\\"}, *got)
	assert.Equal(t, []any{"t", "/tmp/picture.png", 5, 2, "s", "/missing", 0, 0}, asked)
	assert.Equal(t, "1:0,0 . . . . . . .", pictureCells(s, 0))

	// The answers of a picture can go their own way, for a screen whose other answers go nowhere.
	var own []string
	s.OnPictureReply(func(b []byte) { own = append(own, string(b)) })
	*got = nil
	s.Write([]byte(graphic("a=q,i=6,s=1,v=1,f=24", []byte{1, 2, 3})))
	assert.Empty(t, *got)
	assert.Equal(t, []string{"\x1b_Gi=6;OK\x1b\\"}, own)
}

func TestAProgramDrawsAPictureWithPlaceholders(t *testing.T) {
	s := New(6, 3, Options{})
	got := replies(s)
	s.Write([]byte(graphic("a=T,U=1,i=7,c=3,r=2,f=100", png(30, 40))))
	assert.Equal(t, []string{"\x1b_Gi=7;OK\x1b\\"}, *got)
	assert.Equal(t, Cursor{Visible: true}, s.Cursor(), "a picture the program draws itself moves nothing")
	assert.Equal(t, ". . . . . .", pictureCells(s, 0))

	// The first cell of a row numbers its place, and the cells after it go on from there.
	row := func(n int) string {
		return string([]rune{Placeholder, marks[n], marks[0], Placeholder, Placeholder, marks[n], marks[2]}) + string(Placeholder)
	}
	s.Write([]byte("\x1b[38;5;7m" + row(0) + "\r\n" + row(1) + "\x1b[m\r\n" + string(Placeholder)))
	assert.Equal(t, "1:0,0 1:0,1 1:0,2 1:0,3 . .", pictureCells(s, 0))
	assert.Equal(t, "1:1,0 1:1,1 1:1,2 1:1,3 . .", pictureCells(s, 1))
	assert.Equal(t, ". . . . . .", pictureCells(s, 2), "a placeholder with no colour names no picture")
	assert.Equal(t, PlaceholderText(1, 2), s.Text(s.Row(1)[2]))

	picture, ok := s.Picture(1)
	require.True(t, ok)
	assert.Equal(t, 3, picture.Cols)
	assert.Equal(t, 2, picture.Rows)

	// A true colour names a picture with a larger id, and the underline's colour names one placement of it.
	s.Write([]byte("\x1b[H\x1b[2J" + graphic("a=T,U=1,i=66000,p=9,c=1,r=1,f=100,q=1", png(1, 1))))
	s.Write([]byte("\x1b[38;2;1;1;208;58;5;9m" + string(Placeholder) + "\x1b[59m" + string(Placeholder) + "\x1b[58;5;8m" + string(Placeholder)))
	assert.Equal(t, "2:0,0 2:0,0 . . . .", pictureCells(s, 0), "a placeholder that names no placement shows any one")

	// A screen that takes the place of this after a resync finds the pictures of its placeholders again.
	next := New(6, 3, Options{})
	next.Write([]byte("\x1b[38;5;7m" + row(1)))
	next.AdoptPictures(s)
	assert.Equal(t, "1:1,0 1:1,1 1:1,2 1:1,3 . .", pictureCells(next, 0))
	assert.False(t, s.HasPictures())
}

func TestAProgramTakesPicturesAway(t *testing.T) {
	place := func() (*Screen, *[]string) {
		s := New(6, 3, Options{})
		got := replies(s)
		s.Write([]byte(graphic("a=T,f=100,i=1,c=2,r=1,q=1", png(1, 1)) + graphic("a=T,f=100,i=2,c=2,r=1,p=5,q=1", png(1, 1))))
		require.Equal(t, "1:0,0 1:0,1 2:0,0 2:0,1 . .", pictureCells(s, 0))
		return s, got
	}

	s, _ := place()
	s.Write([]byte(graphic("a=d", nil)))
	assert.Equal(t, ". . . . . .", pictureCells(s, 0), "every picture leaves the screen")
	assert.True(t, s.HasPictures(), "and can be put back")
	s.Write([]byte(graphic("a=d,d=A", nil) + graphic("a=p,i=1", nil)))
	assert.False(t, s.HasPictures(), "a capital letter frees them")

	s, _ = place()
	s.Write([]byte(graphic("a=d,d=i,i=1", nil)))
	assert.Equal(t, ". . 2:0,0 2:0,1 . .", pictureCells(s, 0))
	s.Write([]byte(graphic("a=p,i=1,c=1,r=1", nil)))
	assert.Equal(t, ". . 2:0,0 2:0,1 3:0,0 .", pictureCells(s, 0), "a small letter keeps the picture")
	s.Write([]byte(graphic("a=d,d=I,i=2,p=4", nil)))
	assert.Equal(t, ". . 2:0,0 2:0,1 3:0,0 .", pictureCells(s, 0), "another placement of the picture is not this one")
	s.Write([]byte(graphic("a=d,d=I,i=2,p=5", nil) + graphic("a=p,i=2", nil)))
	assert.Equal(t, ". . . . 3:0,0 .", pictureCells(s, 0))

	s, _ = place()
	s.Write([]byte("\x1b[1;4H" + graphic("a=d,d=c", nil)))
	assert.Equal(t, "1:0,0 1:0,1 . . . .", pictureCells(s, 0), "the picture under the cursor goes whole")
	s.Write([]byte(graphic("a=d,d=p,x=2,y=1", nil)))
	assert.Equal(t, ". . . . . .", pictureCells(s, 0))

	s, _ = place()
	s.Write([]byte(graphic("a=d,d=x,x=1", nil)))
	assert.Equal(t, ". . 2:0,0 2:0,1 . .", pictureCells(s, 0))
	s.Write([]byte(graphic("a=d,d=y,y=1", nil)))
	assert.Equal(t, ". . . . . .", pictureCells(s, 0))

	s, _ = place()
	s.Write([]byte(graphic("a=d,d=R,x=2,y=9", nil)))
	assert.Equal(t, "1:0,0 1:0,1 . . . .", pictureCells(s, 0))

	// A picture sent again under its id takes the place of the one, and a reset drops them all.
	s, _ = place()
	s.Write([]byte(graphic("a=t,f=100,i=1,q=1", png(2, 2))))
	assert.Equal(t, ". . 2:0,0 2:0,1 . .", pictureCells(s, 0))
	s.Write([]byte("\x1bc"))
	assert.False(t, s.HasPictures())
}

func TestPicturesNothingShowsAreForgotten(t *testing.T) {
	s := New(4, 2, Options{Scrollback: -1})
	s.Write([]byte(graphic("a=T,f=100,i=1,c=2,r=1", png(1, 1)) + graphic("a=t,f=100,i=2", png(1, 1))))
	s.sweepPictures(false)
	assert.True(t, s.HasPictures(), "a picture on the screen stays")

	s.Write([]byte("\r\n\r\n\r\n"))
	s.sweepPictures(false)
	assert.False(t, s.HasPictures(), "a picture that scrolled away for good goes")
	_, kept := s.gfx.images[2]
	assert.True(t, kept, "a picture nobody placed yet waits for its place")
	_, kept = s.gfx.images[1]
	assert.False(t, kept)

	// A long row of placements is looked through without being asked.
	for range sweepEvery {
		s.Write([]byte("\x1b[H" + graphic("a=T,f=100,c=1,r=1", png(1, 1))))
	}
	assert.Len(t, s.gfx.pictures, 1)
	assert.Len(t, s.gfx.images, 2)
}

func TestAProgramAsksForASetting(t *testing.T) {
	s := New(10, 5, Options{})
	got := replies(s)
	s.Write([]byte("\x1b[4:3m\x1bP$qm\x1b\\"))
	s.Write([]byte("\x1b[0;1;53;38;5;4;48;2;1;2;3;58:2::7:8:9m\x1bP$qm\x1b\\"))
	s.Write([]byte("\x1b[5 q\x1bP$q q\x1b\\\x1b[2;4r\x1bP$qr\x1b\\\x1bP$qx\x1b\\"))
	assert.Equal(t, []string{
		"\x1bP1$r4:3m\x1b\\",
		"\x1bP1$r1;53;38:5:4;48:2::1:2:3;58:2::7:8:9m\x1b\\",
		"\x1bP1$r5 q\x1b\\",
		"\x1bP1$r2;4r\x1b\\",
		"\x1bP0$r\x1b\\",
	}, *got)
	assert.NotZero(t, s.style.Attrs&Overline)
	s.Write([]byte("\x1b[55m"))
	assert.Zero(t, s.style.Attrs&Overline)
}

func TestAProgramAsksForKeysAndThePointerInFinerForms(t *testing.T) {
	s := New(10, 5, Options{})
	got := replies(s)
	s.Write([]byte("\x1b[?4m\x1b[>4;2m\x1b[?4m\x1b[>4;9m\x1b[?4m\x1b[>4m\x1b[?4m\x1b[>4;1m\x1b[>4n\x1b[?4m"))
	assert.Equal(t, []string{"\x1b[>4;0m", "\x1b[>4;2m", "\x1b[>4;2m", "\x1b[>4;0m", "\x1b[>4;0m"}, *got)
	s.Write([]byte("\x1b[>4;1m"))
	assert.Equal(t, 1, s.Modes().OtherKeys)

	*got = nil
	s.Write([]byte("\x1b[?1016$p\x1b[?1016h\x1b[?1016$p"))
	assert.Equal(t, []string{"\x1b[?1016;2$y", "\x1b[?1016;1$y"}, *got)
	assert.True(t, s.Modes().MousePixels)
	s.Write([]byte("\x1bc"))
	assert.Equal(t, Modes{AutoWrap: true, Clusters: true}, s.Modes(), "a reset puts both back")
}

func TestAProgramShapesThePointer(t *testing.T) {
	s := New(10, 2, Options{})
	assert.Equal(t, "", s.Pointer())
	s.Write([]byte("\x1b]22;col-resize\x1b\\"))
	assert.Equal(t, "col-resize", s.Pointer())
	s.Write([]byte("\x1b]22;Not A Shape\x07"))
	assert.Equal(t, "", s.Pointer(), "a name that is no shape is the terminal's own")
	s.Write([]byte("\x1b]22;text\x07\x1bc"))
	assert.Equal(t, "", s.Pointer(), "a reset gives the pointer back")
}

func TestAProgramAsksForTheSizeInPixels(t *testing.T) {
	s := New(10, 5, Options{})
	got := replies(s)
	s.Write([]byte("\x1b[14t\x1b[16t\x1b[18t"))
	assert.Equal(t, []string{"\x1b[8;5;10t"}, *got, "a size nobody reported gets no answer")

	s.SetCellSize(8, 16)
	*got = nil
	s.Write([]byte("\x1b[14t\x1b[16t\x1b[?2048$p\x1b[?2048h\x1b[?2048$p"))
	assert.Equal(t, []string{"\x1b[4;80;80t", "\x1b[6;16;8t", "\x1b[?2048;2$y", "\x1b[48;5;10;80;80t", "\x1b[?2048;1$y"}, *got)
	*got = nil
	s.Resize(20, 6)
	assert.Equal(t, []string{"\x1b[48;6;20;96;160t"}, *got, "a program that asked hears of each new size")
}
