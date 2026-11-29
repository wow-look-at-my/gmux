// picture.go holds what the multiplexer does for the pictures in its panes. What it learns of the terminal that
// draws them. The files a program leaves a picture in, and the pictures a client has to send to its terminal.

package mux

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/vt"
	"github.com/wow-look-at-my/tml/cell"
)

const PicturesEnv = "GMUX_PICTURES"

// knownVersion is the version a pane gives for a terminal that named none.
const knownVersion = "1.2.0"

// ShowsPictures reports whether the terminal with this environment draws the pictures of the kitty graphics
// protocol in placeholder cells. This is how a pane's pictures reach it.
func ShowsPictures(env []string) bool {
	// A cell names its picture by a colour of the palette.
	if cell.DetectProfile(func(name string) string { return lookupEnv(env, name) }, true) > cell.ANSI256 {
		return false
	}
	switch lookupEnv(env, PicturesEnv) {
	case "1":
		return true
	case "0":
		return false
	}
	switch lookupEnv(env, "TERM") {
	case "xterm-ghostty", "xterm-kitty":
		return true
	}
	return lookupEnv(env, "TERM_PROGRAM") == "ghostty" || lookupEnv(env, "GHOSTTY_RESOURCES_DIR") != "" ||
		lookupEnv(env, "KITTY_WINDOW_ID") != ""
}

// identityOf is the name and version a pane gives a program that asks which terminal it runs on. A pane on a
// terminal that shows pictures can do what Ghostty can, and programs pick what they do by that name.
func identityOf(env []string) string {
	if !ShowsPictures(env) {
		return vt.DefaultIdentity
	}
	version := knownVersion
	if lookupEnv(env, "TERM_PROGRAM") == "ghostty" && lookupEnv(env, "TERM_PROGRAM_VERSION") != "" {
		version = lookupEnv(env, "TERM_PROGRAM_VERSION")
	}
	return "ghostty " + version
}

// SetTerminal records what a client's environment says of its terminal: whether it shows pictures, and the name
// a pane gives for it.
func (m *Mux) SetTerminal(env []string) {
	m.SetPictures(ShowsPictures(env))
	identity := identityOf(env)
	m.out.mu.Lock()
	changed := m.out.identity != identity
	m.out.identity = identity
	m.out.mu.Unlock()
	if !changed {
		return
	}
	for _, p := range m.everyPane() {
		p.mu.Lock()
		p.screen.SetIdentity(identity)
		p.mu.Unlock()
	}
}

// identity is the name a pane gives for the terminal.
func (m *Mux) identity() string {
	m.out.mu.Lock()
	defer m.out.mu.Unlock()
	if m.out.identity == "" {
		return vt.DefaultIdentity
	}
	return m.out.identity
}

// named are the variables a program reads the terminal's name from, when the pane has a name programs know.
// A program picks what it can do by them.
func (m *Mux) named() []string {
	identity := m.identity()
	if identity == vt.DefaultIdentity {
		return nil
	}
	name, version, _ := strings.Cut(identity, " ")
	return []string{"TERM_PROGRAM=" + name, "TERM_PROGRAM_VERSION=" + version}
}

// cellSizer is a backend whose program reads the size of its terminal in pixels from the terminal itself.
type cellSizer interface {
	SetCellSize(width, height int)
}

// SetCellSize records how many pixels a cell of the terminal is. A program in a pane then learns the size of
// its pane in pixels, and a picture takes the cells its pixels cover.
func (m *Mux) SetCellSize(width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	m.out.mu.Lock()
	changed := m.out.cell != [2]int{width, height}
	m.out.cell = [2]int{width, height}
	m.out.mu.Unlock()
	if !changed {
		return
	}
	for _, p := range m.everyPane() {
		p.mu.Lock()
		p.screen.SetCellSize(width, height)
		backend := p.backend
		p.mu.Unlock()
		if sizer, ok := backend.(cellSizer); ok {
			sizer.SetCellSize(width, height)
		}
	}
}

// cellSize is the size of a cell the terminal reported, or zeros.
func (m *Mux) cellSize() (width, height int) {
	m.out.mu.Lock()
	defer m.out.mu.Unlock()
	return m.out.cell[0], m.out.cell[1]
}

// PictureNews is what a client's terminal lacks of one picture a pane shows.
type PictureNews struct {
	// Picture is whole for a picture the terminal does not hold. For one it holds, only the key is set.
	vt.Picture
	Fresh bool
	// Steps are the steps of the picture's animation the terminal has not played.
	Steps []vt.PictureStep
}

// Pictures is the news of the pictures the pane's view shows now. held says whether the client's terminal holds
// a picture, and the last step of its animation it played. A client sends the news to its terminal before it
// draws the pane.
func (p *Pane) Pictures(held func(key uint32) (step uint64, ok bool)) []PictureNews {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.screen.HasPictures() {
		return nil
	}
	frame := Frame{Screen: p.screen, Offset: p.offset}
	var found []PictureNews
	seen := set.New[uint32]()
	for y := range p.rows {
		var left vt.PictureCell
		for _, c := range frame.Row(y) {
			if !c.IsPicture() {
				left = vt.PictureCell{}
				continue
			}
			at, ok := p.screen.PictureAt(c, left)
			left = at
			if !ok || seen.Contains(at.Key) {
				continue
			}
			seen.Add(at.Key)
			step, has := held(at.Key)
			if has {
				if steps := p.screen.Animation(at.Key, step); len(steps) > 0 {
					found = append(found, PictureNews{Picture: vt.Picture{Key: at.Key}, Steps: steps})
				}
				continue
			}
			if picture, ok := p.screen.Picture(at.Key); ok {
				found = append(found, PictureNews{Picture: picture, Fresh: true, Steps: p.screen.Animation(at.Key, 0)})
			}
		}
	}
	return found
}

// Pointer is the shape the pane's program asked the mouse pointer to take over it, or "" for the terminal's own.
func (p *Pane) Pointer() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.screen.Pointer()
}

// maxPictureFile is the largest file a program may leave a picture in.
const maxPictureFile = 256 << 20

// temporaryMark is what the name of a file holds that the terminal removes once it has read the picture.
const temporaryMark = "tty-graphics-protocol"

// readPicture reads a picture that a program on this machine left in a file, in a temporary file, or in shared
// memory. A temporary file and shared memory are removed once read, as the protocol says.
func readPicture(medium byte, name string, size, offset int) ([]byte, error) {
	path, remove := name, false
	switch medium {
	case 's':
		if name == "" || strings.ContainsRune(strings.TrimPrefix(name, "/"), '/') {
			return nil, errors.New("that is no name of shared memory")
		}
		path, remove = filepath.Join("/dev/shm", name), true
	case 't':
		remove = strings.Contains(name, temporaryMark) && temporary(name)
	}
	if !filepath.IsAbs(path) {
		return nil, errors.New("the picture's file has no whole path")
	}
	path = filepath.Clean(path)
	for _, kept := range []string{"/proc/", "/sys/", "/dev/"} {
		if strings.HasPrefix(path, kept) && !strings.HasPrefix(path, "/dev/shm/") {
			return nil, errors.New("no picture is read from " + kept)
		}
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("the picture's file does not open")
	}
	defer file.Close()
	if remove {
		defer os.Remove(path)
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, errors.New("the picture is in no plain file")
	}
	length := info.Size() - int64(max(offset, 0))
	if size > 0 {
		length = min(length, int64(size))
	}
	if length <= 0 || length > maxPictureFile {
		return nil, errors.New("the picture's file is empty or too large")
	}
	data := make([]byte, length)
	if _, err := io.ReadFull(io.NewSectionReader(file, int64(max(offset, 0)), length), data); err != nil {
		return nil, errors.New("the picture's file does not read")
	}
	return data, nil
}

// temporary reports whether a file is in a directory for temporary files.
func temporary(path string) bool {
	path = filepath.Clean(path)
	for _, dir := range []string{os.TempDir(), "/tmp", "/var/tmp", "/dev/shm"} {
		if dir != "" && strings.HasPrefix(path, filepath.Clean(dir)+"/") {
			return true
		}
	}
	return false
}
