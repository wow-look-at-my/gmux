// asker.go holds the terminal a sign-in of gmux's own ssh asks its questions on.

package link

import (
	"bytes"
	"context"
	"errors"
	"io"
)

// asker is sshc.Console over a screen and the keys of a user.
type asker struct {
	// say shows a text of the sign-in, and echo what the user types.
	say, echo func([]byte)
	typed     chan byte
	// interrupt ends the sign-in.
	interrupt func()
}

func newAsker(say, echo func([]byte), interrupt func()) *asker {
	return &asker{say: say, echo: echo, typed: make(chan byte, 1<<10), interrupt: interrupt}
}

// input takes what the user types. Ctrl-C ends the sign-in, and keys past what the buffer holds are lost.
func (c *asker) input(keys []byte) {
	for _, char := range keys {
		if char == ctrlC {
			c.interrupt()
			return
		}
		select {
		case c.typed <- char:
		default:
		}
	}
}

func (c *asker) Write(b []byte) (int, error) {
	c.say(bytes.ReplaceAll(bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n")), []byte("\n"), []byte("\r\n")))
	return len(b), nil
}

// Ask is sshc.Console.
func (c *asker) Ask(ctx context.Context, prompt string, hidden bool) (string, error) {
	_, _ = io.WriteString(c, prompt)
	echo := c.echo
	if hidden {
		echo = func([]byte) {}
	}
	var line []byte
	for {
		select {
		case <-ctx.Done():
			return "", errors.New("the sign-in was stopped")
		case char := <-c.typed:
			switch {
			case char == '\r' || char == '\n':
				_, _ = io.WriteString(c, "\n")
				return string(line), nil
			case char == 0x7f || char == '\b':
				if len(line) > 0 {
					line = trimRune(line)
					echo([]byte("\b \b"))
				}
			case char >= ' ':
				line = append(line, char)
				echo([]byte{char})
			}
		}
	}
}

// trimRune takes the last character off a line of UTF-8.
func trimRune(line []byte) []byte {
	end := len(line) - 1
	for end > 0 && line[end]&0xc0 == 0x80 {
		end--
	}
	return line[:end]
}
