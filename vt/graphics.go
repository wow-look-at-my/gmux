// graphics.go holds the kitty graphics protocol: the pictures a program sends, and where it puts them. A picture
// on the screen is cells: each stands for one part of it, and scrolls, wraps and goes with the text around it.
package vt

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"github.com/wow-look-at-my/go-containers/set"
	"io"
	"strconv"
)

const (
	// maxPictureBytes is how much picture data one screen keeps before it drops the pictures nothing shows.
	maxPictureBytes = 256 << 20
	// maxPictureString is the longest graphics command the parser keeps.
	maxPictureString = 96 << 20
	// maxPictureSide is the most pixels along one side of a picture.
	maxPictureSide = 16384
	// sweepEvery is how many placements pass between looks for pictures that nothing shows.
	sweepEvery = 64
	// The size of a cell in pixels, for a terminal that reported none.
	defaultCellWidth, defaultCellHeight = 10, 20
)

// image is the pixels a program sent.
type image struct {
	id, number    uint32
	format        int
	zlib          bool
	width, height int
	data          []byte
	// shown is set once a placement used the image, and refs counts the placements that still do.
	shown bool
	refs  int
	seq   uint64
	// steps are the steps of the picture's animation, frames counts its frames, and extra the bytes of the steps.
	steps  []PictureStep
	frames int
	extra  int
	// state holds the keys of the last step while that step only says how the animation runs.
	state *command
}

// picture is one placement of an image: the part of it that shows, in a box of cells.
type picture struct {
	key        uint32
	img        *image
	cols, rows int
	x, y, w, h int
	// virtual is a placement the program draws itself, with placeholder characters. place is its id, or zero.
	virtual bool
	place   uint32
}

// Picture is a picture as the terminal that draws the screen needs it.
type Picture struct {
	// Key names the picture on its screen. A key is never given to another picture.
	Key uint32
	// Zlib says the data is deflated.
	Format        int
	Zlib          bool
	Width, Height int
	// Data is the screen's own and stays as it is: read it, never change it.
	Data []byte
	// Cols and Rows are the box of cells the picture fits in.
	Cols, Rows int
	// X, Y, W and H cut a part out of the image, in pixels. A zero W or H runs to the edge.
	X, Y, W, H int
}

// graphics is the pictures of one screen.
type graphics struct {
	images   map[uint32]*image
	numbers  map[uint32]uint32
	pictures map[uint32]*picture
	// virtual finds a placement the program draws itself by its image and its own id.
	virtual               map[[2]uint32]uint32
	lastKey, lastID       uint32
	seq                   uint64
	bytes, sincePlace     int
	cellWidth, cellHeight int
	pending               *command
	payload               []byte
	onFile                func(medium byte, name string, size, offset int) ([]byte, error)
	onReply               func([]byte)
	// off is set for a screen whose terminal shows no pictures.
	off bool
}

// SetPictures says whether the terminal that draws the screen shows pictures.
func (s *Screen) SetPictures(on bool) { s.gfx.off = !on }

// command is one graphics command: its keys, by letter.
type command struct {
	value [128]int64
	has   [128]bool
}

// letters are the keys whose value is a letter.
const letters = "atod"

func parseCommand(control []byte) *command {
	cmd := &command{}
	for _, field := range bytes.Split(control, []byte{','}) {
		if len(field) < 3 || field[1] != '=' || field[0] >= 128 {
			continue
		}
		key, text := field[0], field[2:]
		if bytes.IndexByte([]byte(letters), key) >= 0 {
			cmd.value[key], cmd.has[key] = int64(text[0]), true
			continue
		}
		if n, err := strconv.ParseInt(string(text), 10, 64); err == nil {
			cmd.value[key], cmd.has[key] = n, true
		}
	}
	return cmd
}

func (c *command) get(key byte, missing int) int {
	if !c.has[key] {
		return missing
	}
	return int(min(max(c.value[key], -1<<31), 1<<31-1))
}

func (c *command) id(key byte) uint32 {
	if !c.has[key] || c.value[key] < 0 || c.value[key] > 1<<32-1 {
		return 0
	}
	return uint32(c.value[key])
}

func (c *command) letter(key, missing byte) byte {
	if !c.has[key] {
		return missing
	}
	return byte(c.value[key])
}

// OnPictureFile sets the function that reads a picture a program left in a
// file or in shared memory.
func (s *Screen) OnPictureFile(fn func(medium byte, name string, size, offset int) ([]byte, error)) {
	s.gfx.onFile = fn
}

// OnPictureReply sets the function that receives the answers to graphics commands.
func (s *Screen) OnPictureReply(fn func([]byte)) { s.gfx.onReply = fn }

// SetCellSize tells the screen how many pixels a cell of its terminal is.
func (s *Screen) SetCellSize(width, height int) {
	s.gfx.cellWidth, s.gfx.cellHeight = max(width, 0), max(height, 0)
}

// CellSize is the size of a cell in pixels. known is false for a terminal that reported none.
func (s *Screen) CellSize() (width, height int, known bool) {
	if s.gfx.cellWidth <= 0 || s.gfx.cellHeight <= 0 {
		return defaultCellWidth, defaultCellHeight, false
	}
	return s.gfx.cellWidth, s.gfx.cellHeight, true
}

// HasPictures reports whether the screen keeps any picture.
func (s *Screen) HasPictures() bool { return len(s.gfx.pictures) > 0 }

// Picture is the picture of a key.
func (s *Screen) Picture(key uint32) (Picture, bool) {
	p := s.gfx.pictures[key]
	if p == nil {
		return Picture{}, false
	}
	return Picture{
		Key: p.key, Format: p.img.format, Zlib: p.img.zlib, Width: p.img.width, Height: p.img.height, Data: p.img.data,
		Cols: p.cols, Rows: p.rows, X: p.x, Y: p.y, W: p.w, H: p.h,
	}, true
}

// AdoptPictures takes the pictures of a screen. The placeholders a program
// printed find their pictures again.
func (s *Screen) AdoptPictures(from *Screen) {
	mine := s.gfx
	s.gfx = from.gfx
	s.gfx.pending, s.gfx.payload = nil, nil
	s.gfx.cellWidth, s.gfx.cellHeight, s.gfx.onFile, s.gfx.onReply, s.gfx.off = mine.cellWidth, mine.cellHeight, mine.onFile, mine.onReply, mine.off
	from.gfx = graphics{}
}

// clear drops every picture. What the screen was told of its terminal stays.
func (g *graphics) clear() {
	*g = graphics{cellWidth: g.cellWidth, cellHeight: g.cellHeight, onFile: g.onFile, onReply: g.onReply, off: g.off, lastKey: g.lastKey}
}

func (g *graphics) virtualKey(id, place uint32) (uint32, bool) {
	if id == 0 {
		return 0, false
	}
	key, ok := g.virtual[[2]uint32{id, place}]
	return key, ok
}

// dispatchAPC runs a complete application command. The one it knows is a graphics command.
func (s *Screen) dispatchAPC() {
	if len(s.osc) == 0 || s.osc[0] != 'G' || s.gfx.off {
		return
	}
	g := &s.gfx
	control, payload, _ := bytes.Cut(s.osc[1:], []byte{';'})
	cmd := parseCommand(control)
	if g.pending != nil {
		// A later piece of a picture says only whether more follow.
		if len(g.payload)+len(payload) > maxPictureString {
			pending := g.pending
			g.pending, g.payload = nil, nil
			s.graphicsReply(pending, "EFBIG:the picture is too large")
			return
		}
		g.payload = append(g.payload, payload...)
		if cmd.get('m', 0) == 1 {
			return
		}
		pending, data := g.pending, g.payload
		g.pending, g.payload = nil, nil
		s.graphicsCommand(pending, data)
		return
	}
	if action := cmd.letter('a', 't'); cmd.get('m', 0) == 1 && (action == 't' || action == 'T' || action == 'q' || action == 'f') {
		g.pending, g.payload = cmd, append([]byte(nil), payload...)
		return
	}
	s.graphicsCommand(cmd, payload)
}

// graphicsCommand runs one command whose data is whole.
func (s *Screen) graphicsCommand(cmd *command, encoded []byte) {
	switch action := cmd.letter('a', 't'); action {
	case 'q', 't', 'T':
		if cmd.id('i') != 0 && cmd.id('I') != 0 {
			s.graphicsReply(cmd, "EINVAL:a picture has an id or a number, not both")
			return
		}
		img, problem := s.loadImage(cmd, encoded)
		if problem != "" {
			s.graphicsReply(cmd, problem)
			return
		}
		if action == 'q' {
			s.graphicsReply(cmd, "OK")
			return
		}
		s.storeImage(img, cmd)
		if action == 'T' {
			s.placeImage(img, cmd)
		}
		s.graphicsReply(cmd, "OK")
	case 'p':
		img := s.findImage(cmd)
		if img == nil {
			s.graphicsReply(cmd, "ENOENT:no picture has that id")
			return
		}
		s.placeImage(img, cmd)
		s.graphicsReply(cmd, "OK")
	case 'd':
		s.deletePictures(cmd)
	case 'f', 'a', 'c':
		s.animate(action, cmd, encoded)
	default:
		s.graphicsReply(cmd, "EINVAL:the terminal knows no such command")
	}
}

// graphicsReply answers a command, unless the program asked for silence or named no picture to answer about.
func (s *Screen) graphicsReply(cmd *command, message string) {
	quiet := cmd.get('q', 0)
	if quiet == 2 || quiet == 1 && message == "OK" {
		return
	}
	id, number := cmd.id('i'), cmd.id('I')
	if id == 0 && number == 0 {
		return
	}
	reply := []byte("\x1b_G")
	if id != 0 {
		reply = strconv.AppendUint(append(reply, "i="...), uint64(id), 10)
	}
	if number != 0 {
		if id != 0 {
			reply = append(reply, ',')
		}
		reply = strconv.AppendUint(append(reply, "I="...), uint64(number), 10)
	}
	if place := cmd.id('p'); place != 0 {
		reply = strconv.AppendUint(append(reply, ",p="...), uint64(place), 10)
	}
	if action := cmd.letter('a', 't'); cmd.has['r'] && (action == 'f' || action == 'a') {
		// The answer about a frame names the frame.
		reply = strconv.AppendInt(append(reply, ",r="...), int64(cmd.get('r', 0)), 10)
	}
	reply = append(append(append(reply, ';'), message...), "\x1b\\"...)
	if s.gfx.onReply != nil {
		s.gfx.onReply(reply)
		return
	}
	s.reply = append(s.reply[:0], reply...)
	s.sendReply()
}

// decode64 reads base64 with or without its padding.
func decode64(encoded []byte) ([]byte, bool) {
	encoded = bytes.TrimRight(encoded, "=")
	data := make([]byte, base64.RawStdEncoding.DecodedLen(len(encoded)))
	n, err := base64.RawStdEncoding.Decode(data, encoded)
	return data[:n], err == nil
}

// pictureData is the data a command carries, or the data in the file it points at. It returns what is wrong, or "".
func (s *Screen) pictureData(cmd *command, encoded []byte) ([]byte, string) {
	data, ok := decode64(encoded)
	if !ok {
		return nil, "EINVAL:the data is not base64"
	}
	switch medium := cmd.letter('t', 'd'); medium {
	case 'd':
		return data, ""
	case 'f', 't', 's':
		if s.gfx.onFile == nil {
			return nil, "EBADF:this terminal reads no file of the program's host"
		}
		read, err := s.gfx.onFile(medium, string(data), cmd.get('S', 0), cmd.get('O', 0))
		if err != nil {
			return nil, "EBADF:" + err.Error()
		}
		return read, ""
	}
	return nil, "EINVAL:the terminal knows no such way to send a picture"
}

// loadImage reads the picture a command carries or points at. It returns what is wrong with it, or "".
func (s *Screen) loadImage(cmd *command, encoded []byte) (*image, string) {
	img := &image{format: cmd.get('f', 32), zlib: cmd.letter('o', 0) == 'z', width: cmd.get('s', 0), height: cmd.get('v', 0), frames: 1}
	if img.format != 24 && img.format != 32 && img.format != 100 {
		return nil, "EINVAL:a picture is 24 or 32 bit pixels, or a PNG file"
	}
	data, problem := s.pictureData(cmd, encoded)
	if problem != "" {
		return nil, problem
	}
	if img.format == 100 {
		if img.zlib {
			inflated, whole := inflate(data, maxPictureString)
			if !whole {
				return nil, "EBADPNG:the file does not inflate"
			}
			data, img.zlib = inflated, false
		}
		width, height, ok := pngSize(data)
		if !ok {
			return nil, "EBADPNG:the data is no PNG file"
		}
		img.width, img.height = width, height
	}
	if img.width <= 0 || img.height <= 0 || img.width > maxPictureSide || img.height > maxPictureSide {
		return nil, "EINVAL:a picture is between one pixel and " + strconv.Itoa(maxPictureSide) + " pixels a side"
	}
	if img.format != 100 {
		need := img.width * img.height * img.format / 8
		switch {
		case img.zlib:
			if inflated, _ := inflate(data, need); len(inflated) < need {
				return nil, "ENODATA:the picture has fewer pixels than its size says"
			}
		case len(data) < need:
			return nil, "ENODATA:the picture has fewer pixels than its size says"
		default:
			data = data[:need]
		}
	}
	img.data = data
	return img, ""
}

// inflate reads up to limit bytes of deflated data. whole is false for data that is damaged or longer.
func inflate(data []byte, limit int) (out []byte, whole bool) {
	reader, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, false
	}
	defer reader.Close()
	out, err = io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil || len(out) > limit {
		return out[:min(len(out), limit)], false
	}
	return out, true
}

// pngSize reads the size of a picture from the head of a PNG file.
func pngSize(data []byte) (width, height int, ok bool) {
	if len(data) < 24 || string(data[:8]) != "\x89PNG\r\n\x1a\n" || string(data[12:16]) != "IHDR" {
		return 0, 0, false
	}
	return int(binary.BigEndian.Uint32(data[16:20])), int(binary.BigEndian.Uint32(data[20:24])), true
}

// storeImage keeps a picture under the id its command names. A picture with a number, or with no name, gets an
// id of the screen's choosing. The command hears it.
func (s *Screen) storeImage(img *image, cmd *command) {
	g := &s.gfx
	if g.images == nil {
		g.images, g.numbers = map[uint32]*image{}, map[uint32]uint32{}
		g.pictures, g.virtual = map[uint32]*picture{}, map[[2]uint32]uint32{}
	}
	img.id, img.number = cmd.id('i'), cmd.id('I')
	if img.id == 0 {
		for {
			g.lastID--
			if g.lastID != 0 && g.images[g.lastID] == nil {
				break
			}
		}
		img.id = g.lastID
		if img.number != 0 {
			g.numbers[img.number] = img.id
			cmd.value['i'], cmd.has['i'] = int64(img.id), true
		}
	}
	if old := g.images[img.id]; old != nil {
		s.dropImage(old)
	}
	g.seq++
	img.seq = g.seq
	g.images[img.id] = img
	g.bytes += len(img.data)
	if g.bytes > maxPictureBytes {
		s.sweepPictures(true)
	}
}

// findImage is the picture a command names by id or by number.
func (s *Screen) findImage(cmd *command) *image {
	id := cmd.id('i')
	if id == 0 {
		id = s.gfx.numbers[cmd.id('I')]
	}
	return s.gfx.images[id]
}

// dropImage forgets a picture and its placements. The cells that showed it show nothing.
func (s *Screen) dropImage(img *image) {
	g := &s.gfx
	for key, p := range g.pictures {
		if p.img == img {
			s.dropPicture(key)
		}
	}
	if g.images[img.id] == img {
		delete(g.images, img.id)
		g.bytes -= len(img.data) + img.extra
	}
	if img.number != 0 && g.numbers[img.number] == img.id {
		delete(g.numbers, img.number)
	}
}

func (s *Screen) dropPicture(key uint32) {
	g := &s.gfx
	p := g.pictures[key]
	if p == nil {
		return
	}
	delete(g.pictures, key)
	p.img.refs--
	if p.virtual {
		for _, place := range []uint32{p.place, 0} {
			if at := [2]uint32{p.img.id, place}; g.virtual[at] == key {
				delete(g.virtual, at)
			}
		}
	}
	s.dirty = true
}

// newPicture gives a placement its key.
func (s *Screen) newPicture(p *picture) {
	g := &s.gfx
	for {
		g.lastKey = (g.lastKey + 1) & 0xffffff
		if g.lastKey != 0 && g.pictures[g.lastKey] == nil {
			break
		}
	}
	p.key = g.lastKey
	g.pictures[p.key] = p
	p.img.refs++
	p.img.shown = true
	s.dirty = true
}

// cells is how many cells cover a length of pixels.
func cells(pixels, cell int) int { return (pixels + cell - 1) / cell }

// placeImage puts a picture on the screen at the cursor, or keeps it for the placeholders the program prints.
func (s *Screen) placeImage(img *image, cmd *command) {
	g := &s.gfx
	p := &picture{img: img, x: max(cmd.get('x', 0), 0), y: max(cmd.get('y', 0), 0), w: max(cmd.get('w', 0), 0),
		h: max(cmd.get('h', 0), 0), place: cmd.id('p'), virtual: cmd.get('U', 0) == 1}
	width, height := p.w, p.h
	if width == 0 {
		width = max(img.width-p.x, 1)
	}
	if height == 0 {
		height = max(img.height-p.y, 1)
	}
	cellWidth, cellHeight, _ := s.CellSize()
	p.cols, p.rows = cmd.get('c', 0), cmd.get('r', 0)
	switch {
	case p.cols <= 0 && p.rows <= 0:
		p.cols = cells(width+max(cmd.get('X', 0), 0), cellWidth)
		p.rows = cells(height+max(cmd.get('Y', 0), 0), cellHeight)
	case p.cols <= 0:
		p.cols = cells(p.rows*cellHeight*width/height, cellWidth)
	case p.rows <= 0:
		p.rows = cells(p.cols*cellWidth*height/width, cellHeight)
	}
	p.cols, p.rows = min(max(p.cols, 1), MaxPictureCells), min(max(p.rows, 1), MaxPictureCells)

	// A placement with the id of an earlier one takes its place.
	for key, old := range g.pictures {
		if old.img == img && old.virtual == p.virtual && (old.place == p.place && p.place != 0 || p.virtual && old.place == p.place) {
			s.dropPicture(key)
		}
	}
	s.newPicture(p)
	if p.virtual {
		g.virtual[[2]uint32{img.id, p.place}] = p.key
		if _, any := g.virtual[[2]uint32{img.id, 0}]; !any {
			// A placeholder that names no placement shows any one of the picture.
			g.virtual[[2]uint32{img.id, 0}] = p.key
		}
		return
	}
	s.drawPicture(p, cmd.get('C', 0) == 1)
	if g.sincePlace++; g.sincePlace >= sweepEvery {
		s.sweepPictures(false)
	}
}

// drawPicture gives the cells under a picture to it, from the cursor on. The cursor then stands after the
// picture on its last row, and the screen scrolls for a picture that runs past the bottom. A program that asked
// for a still cursor gets it back, and the picture stops at the bottom.
func (s *Screen) drawPicture(p *picture, still bool) {
	x, y, wrap := s.x, s.y, s.pendingWrap
	s.pendingWrap = false
	fg := RGB(uint8(p.key>>16), uint8(p.key>>8), uint8(p.key))
	for row := range p.rows {
		line := s.g.rows[s.y]
		for col := 0; col < p.cols && x+col < s.cols; col++ {
			s.splitWide(line, x+col)
			at := uint32(row)<<12 | uint32(col)
			line[x+col] = Cell{r: placed, Width: 1, Style: Style{Fg: fg, Bg: RGB(uint8(at>>16), uint8(at>>8), uint8(at))}}
		}
		if row == p.rows-1 {
			break
		}
		if still && s.y >= s.rows-1 {
			break
		}
		s.index()
	}
	if still {
		s.x, s.y, s.pendingWrap = x, y, wrap
		return
	}
	s.x = x + p.cols
	if s.x >= s.cols {
		s.x = 0
		s.index()
	}
}

// eraseVisible blanks the cells on the screen that show a picture match picks.
func (s *Screen) eraseVisible(match func(key uint32, x, y int) bool) {
	for y, row := range s.g.rows {
		for x := range row {
			if row[x].r == placed && match(colourNumber(row[x].Style.Fg), x, y) {
				row[x] = Cell{Width: 1}
				s.dirty = true
			}
		}
	}
}

// keysAt are the pictures that have a cell on the screen where at says so.
func (s *Screen) keysAt(at func(x, y int) bool) map[uint32]bool {
	found := map[uint32]bool{}
	for y, row := range s.g.rows {
		for x := range row {
			if row[x].r == placed && at(x, y) {
				found[colourNumber(row[x].Style.Fg)] = true
			}
		}
	}
	return found
}

// deletePictures runs a delete command. A small letter takes placements off the screen, and a capital letter
// also frees the pictures nothing shows any more.
func (s *Screen) deletePictures(cmd *command) {
	g := &s.gfx
	what := cmd.letter('d', 'a')
	free := what >= 'A' && what <= 'Z'
	byImage := func(img *image) {
		if img == nil {
			return
		}
		place := cmd.id('p')
		for key, p := range g.pictures {
			if p.img == img && (place == 0 || p.place == place) {
				s.dropPicture(key)
			}
		}
		if free && img.refs == 0 {
			s.dropImage(img)
		}
	}
	touching := func(at func(x, y int) bool) {
		keys := s.keysAt(at)
		s.eraseVisible(func(key uint32, _, _ int) bool { return keys[key] })
	}
	switch what | 0x20 {
	case 'a':
		s.eraseVisible(func(uint32, int, int) bool { return true })
	case 'i':
		byImage(g.images[cmd.id('i')])
	case 'f':
		s.deleteFrame(s.findImage(cmd), cmd)
	case 'n':
		byImage(g.images[g.numbers[cmd.id('I')]])
	case 'r':
		first, last := cmd.id('x'), cmd.id('y')
		for id, img := range g.images {
			if id >= first && id <= last {
				byImage(img)
			}
		}
	case 'c':
		touching(func(x, y int) bool { return x == s.x && y == s.y })
	case 'p', 'q':
		col, row := cmd.get('x', 1)-1, cmd.get('y', 1)-1
		touching(func(x, y int) bool { return x == col && y == row })
	case 'x':
		col := cmd.get('x', 1) - 1
		touching(func(x, _ int) bool { return x == col })
	case 'y':
		row := cmd.get('y', 1) - 1
		touching(func(_, y int) bool { return y == row })
	}
	if free {
		s.sweepPictures(false)
	}
}

// sweepPictures forgets the placements no cell shows any more, and the pictures that were shown and have no
// placement left. hard also forgets the oldest pictures nobody placed yet, until the rest fits.
func (s *Screen) sweepPictures(hard bool) {
	g := &s.gfx
	g.sincePlace = 0
	live := set.New[uint32]()
	rows := func(rows [][]Cell) {
		for _, row := range rows {
			for i := range row {
				if row[i].r == placed {
					live.Add(colourNumber(row[i].Style.Fg))
				}
			}
		}
	}
	rows(s.pri.rows)
	rows(s.alt.rows)
	rows(s.hist.lines)
	for key, p := range g.pictures {
		if !p.virtual && !live.Contains(key) {
			s.dropPicture(key)
		}
	}
	for _, img := range g.images {
		if img.shown && img.refs == 0 {
			s.dropImage(img)
		}
	}
	for hard && g.bytes > maxPictureBytes {
		var oldest *image
		for _, img := range g.images {
			if oldest == nil || img.seq < oldest.seq {
				oldest = img
			}
		}
		if oldest == nil {
			break
		}
		s.dropImage(oldest)
	}
}
