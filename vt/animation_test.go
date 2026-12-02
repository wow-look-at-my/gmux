package vt

import (
	"bytes"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// controls are the commands of some steps.
func controls(steps []PictureStep) []string {
	out := make([]string, 0, len(steps))
	for _, step := range steps {
		out = append(out, step.Control)
	}
	return out
}

func TestAProgramGivesAPictureFrames(t *testing.T) {
	s := New(8, 4, Options{})
	got := replies(s)
	pixels := bytes.Repeat([]byte{7}, 2*2*4)
	s.Write([]byte(graphic("a=T,f=32,s=2,v=2,i=3,c=2,r=1,q=1", pixels)))
	assert.Empty(t, s.Animation(1, 0), "a picture with one frame has no step")

	// A frame arrives whole or in pieces, on a base frame, with the time it shows.
	s.Write([]byte(graphic("a=f,i=3,f=32,s=2,v=2,z=40", pixels)))
	s.Write([]byte("\x1b_Ga=f,i=3,f=32,s=2,v=1,x=0,y=1,c=1,z=80,X=1,m=1;BwcH\x1b\\\x1b_Ga=f,m=0;BwcHBwc=\x1b\\"))
	s.Write([]byte(graphic("a=f,i=3,f=32,s=1,v=1,r=2,q=1", pixels[:4])))
	steps := s.Animation(1, 0)
	assert.Equal(t, []string{
		"a=f,f=32,s=2,v=2,z=40",
		"a=f,f=32,s=2,v=1,x=0,y=1,c=1,z=80,X=1",
		"a=f,f=32,s=1,v=1,r=2",
	}, controls(steps))
	assert.Equal(t, pixels, steps[0].Data)
	assert.Equal(t, pixels[:8], steps[1].Data, "the pieces of a frame are one frame")
	assert.Equal(t, []string{"\x1b_Gi=3;OK\x1b\\", "\x1b_Gi=3;OK\x1b\\"}, *got)
	assert.Equal(t, 3, s.gfx.images[3].frames, "a frame that was drawn over is no new frame")

	// A client that holds some steps hears of the later ones.
	assert.Equal(t, steps[1:], s.Animation(1, steps[0].Seq))
	assert.Empty(t, s.Animation(1, steps[2].Seq))
	assert.Empty(t, s.Animation(99, 0))

	// One frame is drawn onto another, and a frame goes.
	s.Write([]byte(graphic("a=c,i=3,r=1,c=2,x=1,y=0,w=1,h=2,X=0,Y=0,C=1", nil)))
	s.Write([]byte(graphic("a=d,d=f,i=3,r=3", nil)))
	assert.Equal(t, []string{"a=c,r=1,c=2,x=1,y=0,w=1,h=2,X=0,Y=0,C=1", "a=d,d=f,r=3"}, controls(s.Animation(1, steps[2].Seq)))
	assert.Equal(t, 2, s.gfx.images[3].frames)
	assert.Len(t, *got, 2, "a step that worked and carries no frame gets no answer")
}

func TestAProgramRunsAnAnimation(t *testing.T) {
	s := New(8, 4, Options{})
	s.Write([]byte(graphic("a=T,f=100,i=3,c=2,r=1,q=2", png(4, 4)) + graphic("a=f,i=3,f=100,q=2", png(4, 4))))
	frame := s.Animation(1, 0)
	require.Len(t, frame, 1)

	// A program that starts, stops and moves its animation says so often. The last word of each kind stands.
	s.Write([]byte(graphic("a=a,i=3,s=3,v=1", nil)))
	first := s.Animation(1, frame[0].Seq)
	assert.Equal(t, []string{"a=a,s=3,v=1"}, controls(first))
	s.Write([]byte(graphic("a=a,i=3,s=1", nil) + graphic("a=a,i=3,c=2", nil) + graphic("a=a,i=3", nil)))
	assert.Equal(t, []string{"a=f,f=100", "a=a,s=1,v=1,c=2"}, controls(s.Animation(1, 0)))
	assert.Equal(t, []string{"a=a,s=1,v=1,c=2"}, controls(s.Animation(1, first[0].Seq)),
		"a client that holds the step hears that it changed")

	// The time one frame shows is a step of its own, and the next word on the run starts anew.
	s.Write([]byte(graphic("a=a,i=3,r=2,z=120", nil) + graphic("a=a,i=3,s=3", nil)))
	assert.Equal(t, []string{"a=f,f=100", "a=a,s=1,v=1,c=2", "a=a,r=2,z=120", "a=a,s=3"}, controls(s.Animation(1, 0)))
}

func TestAStepOfAnAnimationThatCannotBe(t *testing.T) {
	s := New(8, 4, Options{})
	got := replies(s)
	s.Write([]byte(graphic("a=T,f=100,i=3,c=2,r=1,q=2", png(4, 4))))
	s.Write([]byte(graphic("a=f,i=9,f=100", png(4, 4))))
	s.Write([]byte(graphic("a=f,i=3,f=100,r=2", png(4, 4)) + graphic("a=f,i=3,f=100,c=5", png(4, 4))))
	s.Write([]byte(graphic("a=f,i=3,f=8", png(4, 4)) + graphic("a=f,i=3,f=32", []byte{1, 2, 3, 4})))
	s.Write([]byte(graphic("a=f,i=3,t=f,f=100", []byte("/tmp/frame.png")) + "\x1b_Ga=f,i=3;!!\x1b\\"))
	s.Write([]byte(graphic("a=a,i=3,r=4,z=10", nil) + graphic("a=c,i=3,r=1,c=2", nil) + graphic("a=c,i=3,c=1", nil)))
	s.Write([]byte(graphic("a=d,d=f,i=3,r=1", nil) + graphic("a=d,d=f,i=9,r=1", nil)))
	assert.Equal(t, []string{
		"\x1b_Gi=9;ENOENT:no picture has that id\x1b\\",
		"\x1b_Gi=3,r=2;ENOENT:the picture has no such frame\x1b\\",
		"\x1b_Gi=3;ENOENT:the picture has no such frame\x1b\\",
		"\x1b_Gi=3;EINVAL:a picture is 24 or 32 bit pixels, or a PNG file\x1b\\",
		"\x1b_Gi=3;EINVAL:a picture is between one pixel and 16384 pixels a side\x1b\\",
		"\x1b_Gi=3;EBADF:this terminal reads no file of the program's host\x1b\\",
		"\x1b_Gi=3;EINVAL:the data is not base64\x1b\\",
		"\x1b_Gi=3,r=4;ENOENT:the picture has no such frame\x1b\\",
		"\x1b_Gi=3;ENOENT:the picture has no such frame\x1b\\",
		"\x1b_Gi=3;ENOENT:the picture has no such frame\x1b\\",
	}, *got)
	assert.Empty(t, s.Animation(1, 0), "nothing of it reaches the terminal")
	assert.Equal(t, 1, s.gfx.images[3].frames)

	// A frame in a file is read here, and goes on as data.
	s.OnPictureFile(func(medium byte, name string, size, offset int) ([]byte, error) {
		if name != "/tmp/frame.png" {
			return nil, errors.New("the wrong file")
		}
		return png(4, 4), nil
	})
	s.Write([]byte(graphic("a=f,i=3,t=f,f=100,q=2", []byte("/tmp/frame.png"))))
	steps := s.Animation(1, 0)
	require.Len(t, steps, 1)
	assert.Equal(t, PictureStep{Seq: steps[0].Seq, Control: "a=f,f=100", Data: png(4, 4)}, steps[0])

	// A letter that is none stays here.
	s.Write([]byte("\x1b_Ga=f,i=3,f=100,o=!,q=2;" + "\x1b\\"))
	assert.Equal(t, "a=f,f=100", s.Animation(1, 0)[1].Control)
}

func TestTheFramesOfAPictureCountForItsRoomAndGoWithIt(t *testing.T) {
	s := New(8, 4, Options{})
	s.Write([]byte(graphic("a=T,f=100,i=3,c=2,r=1,q=2", png(4, 4)) + graphic("a=f,i=3,f=100,q=2", png(4, 4))))
	assert.Equal(t, 2*len(png(4, 4)), s.gfx.bytes)
	s.Write([]byte(graphic("a=d,d=I,i=3", nil)))
	assert.Zero(t, s.gfx.bytes)
	assert.Empty(t, s.Animation(1, 0))

	// A picture keeps no more steps than its limit.
	s.Write([]byte(graphic("a=T,f=100,i=4,c=2,r=1,q=2", png(4, 4))))
	got := replies(s)
	for range maxPictureSteps + 1 {
		s.Write([]byte("\x1b_Ga=a,i=4,r=1,z=5\x1b\\"))
	}
	assert.Len(t, s.Animation(2, 0), maxPictureSteps)
	assert.Equal(t, []string{"\x1b_Gi=4,r=1;ENOSPC:the picture has too many frames\x1b\\"}, *got)
}
