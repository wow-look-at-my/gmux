// animation.go holds the animation of a picture. A screen draws no frame: it keeps each step a program sent, and
// the terminal that draws the screen plays them.

package vt

import (
	"slices"
	"strconv"
	"strings"
)

// maxPictureSteps is how many steps of an animation a screen keeps for one picture.
const maxPictureSteps = 8192

// PictureStep is one step of a picture's animation: a command of the graphics
// protocol and its data.
type PictureStep struct {
	// Seq orders the steps of a screen. A later step has a higher one.
	Seq     uint64
	Control string
	// Data is the screen's own and stays as it is.
	Data []byte
}

// Animation are the steps of a picture's animation that came after a step.
func (s *Screen) Animation(key uint32, after uint64) []PictureStep {
	p := s.gfx.pictures[key]
	if p == nil {
		return nil
	}
	steps := p.img.steps
	first := len(steps)
	for first > 0 && steps[first-1].Seq > after {
		first--
	}
	// The last step can change in its place, so the caller gets steps of its own.
	return slices.Clone(steps[first:])
}

// keys writes the keys a command has out of names, each after a comma.
func (c *command) keys(names string) string {
	var b []byte
	for i := range len(names) {
		key := names[i]
		if !c.has[key] {
			continue
		}
		if strings.IndexByte(letters, key) < 0 {
			b = strconv.AppendInt(append(b, ',', key, '='), c.value[key], 10)
			continue
		}
		// A letter goes on to another terminal, so it is a letter and nothing else.
		if v := byte(c.value[key]); v >= 'a' && v <= 'z' || v >= 'A' && v <= 'Z' {
			b = append(b, ',', key, '=', v)
		}
	}
	return string(b)
}

// frame is the number of a frame a command names under key, and whether the picture has it. Zero names none.
func (c *command) frame(key byte, img *image) (int, bool) {
	n := c.get(key, 0)
	return n, n >= 0 && n <= img.frames
}

// animate runs a command about the frames of a picture: a new frame, how the animation runs, or one frame drawn
// onto another.
func (s *Screen) animate(action byte, cmd *command, encoded []byte) {
	img := s.findImage(cmd)
	if img == nil {
		s.graphicsReply(cmd, "ENOENT:no picture has that id")
		return
	}
	if len(img.steps) >= maxPictureSteps {
		s.graphicsReply(cmd, "ENOSPC:the picture has too many frames")
		return
	}
	edited, has := cmd.frame('r', img)
	other, hasOther := cmd.frame('c', img)
	switch action {
	case 'f':
		if !has || !hasOther {
			s.graphicsReply(cmd, "ENOENT:the picture has no such frame")
			return
		}
		data, problem := s.frameData(cmd, encoded)
		if problem != "" {
			s.graphicsReply(cmd, problem)
			return
		}
		if edited == 0 {
			img.frames++
		}
		s.addStep(img, "a=f"+cmd.keys("fosvxyczrXY"), data)
		s.graphicsReply(cmd, "OK")
	case 'a':
		// The frame a program moves to is told to the terminal as it is: the terminal knows its frames.
		if !has {
			s.graphicsReply(cmd, "ENOENT:the picture has no such frame")
			return
		}
		s.runAnimation(img, cmd)
	case 'c':
		if !has || !hasOther || edited == 0 || other == 0 {
			s.graphicsReply(cmd, "ENOENT:the picture has no such frame")
			return
		}
		s.addStep(img, "a=c"+cmd.keys("rcxywhXYC"), nil)
	}
}

// frameData is the pixels of a frame, checked as far as a screen that draws none can check them.
func (s *Screen) frameData(cmd *command, encoded []byte) ([]byte, string) {
	format := cmd.get('f', 32)
	if format != 24 && format != 32 && format != 100 {
		return nil, "EINVAL:a picture is 24 or 32 bit pixels, or a PNG file"
	}
	data, problem := s.pictureData(cmd, encoded)
	if problem != "" {
		return nil, problem
	}
	if len(data) == 0 || format == 100 {
		return data, ""
	}
	width, height := cmd.get('s', 0), cmd.get('v', 0)
	if width <= 0 || height <= 0 || width > maxPictureSide || height > maxPictureSide {
		return nil, "EINVAL:a picture is between one pixel and " + strconv.Itoa(maxPictureSide) + " pixels a side"
	}
	return data, ""
}

// addStep keeps one step of a picture's animation.
func (s *Screen) addStep(img *image, control string, data []byte) {
	g := &s.gfx
	g.seq++
	img.steps = append(img.steps, PictureStep{Seq: g.seq, Control: control, Data: data})
	img.state = nil
	img.extra += len(data)
	g.bytes += len(data)
	s.dirty = true
	if g.bytes > maxPictureBytes {
		s.sweepPictures(true)
	}
}

// runAnimation keeps a step that says how the animation runs. A program that stops and starts its animation
// says so many times, so a step that follows another of its kind takes that one's place.
func (s *Screen) runAnimation(img *image, cmd *command) {
	const names = "svc"
	if cmd.has['r'] {
		// The time a frame shows is said frame by frame.
		s.addStep(img, "a=a"+cmd.keys("rz"+names), nil)
		return
	}
	if cmd.keys(names) == "" {
		return
	}
	if img.state == nil {
		img.steps = append(img.steps, PictureStep{})
		img.state = &command{}
	}
	for i := range len(names) {
		if key := names[i]; cmd.has[key] {
			img.state.value[key], img.state.has[key] = cmd.value[key], true
		}
	}
	s.gfx.seq++
	img.steps[len(img.steps)-1] = PictureStep{Seq: s.gfx.seq, Control: "a=a" + img.state.keys(names)}
	s.dirty = true
}

// deleteFrame takes one frame out of a picture's animation. The first frame stays while it is the only one.
func (s *Screen) deleteFrame(img *image, cmd *command) {
	if img == nil || img.frames < 2 || len(img.steps) >= maxPictureSteps {
		return
	}
	if n, has := cmd.frame('r', img); !has || n == 0 {
		return
	}
	img.frames--
	s.addStep(img, "a=d,d=f"+cmd.keys("r"), nil)
}
