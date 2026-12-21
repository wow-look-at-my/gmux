// channel.go holds the channels of a packed stream: the control sessions that share one connection to a gmux host.

package tmuxctl

import (
	"strconv"
	"strings"
)

const (
	// ChannelNote is the notification that carries what a channel's control session wrote.
	ChannelNote = "chan"
	// channelMark starts a command line that goes to a channel's control session.
	channelMark = ">"
)

// OpenChannel asks a gmux host for a control session of its own for one of
// its sessions, on this connection. The client names the channel.
func OpenChannel(id int, session string) Cmd {
	return Cmd{"open-channel", strconv.Itoa(id), Literal(session)}
}

// CloseChannel ends the control session of a channel.
func CloseChannel(id int) Cmd { return Cmd{"close-channel", strconv.Itoa(id)} }

// ChannelLines marks each command line of lines for a channel. lines ends in a line break.
func ChannelLines(id int, lines []byte) []byte {
	mark := channelMark + strconv.Itoa(id) + " "
	var out []byte
	for _, line := range strings.SplitAfter(string(lines), "\n") {
		if line != "" {
			out = append(append(out, mark...), line...)
		}
	}
	return out
}

// ParseChannelLine reads a command line that goes to a channel: the channel and the line for its session.
func ParseChannelLine(line string) (id int, rest string, ok bool) {
	number, rest, found := strings.Cut(line, " ")
	if !found || !strings.HasPrefix(number, channelMark) {
		return 0, "", false
	}
	id, err := strconv.Atoi(number[len(channelMark):])
	return id, rest, err == nil && id >= 0
}

// PackChannel is the line that carries what a channel's control session wrote. It goes by length, so the bytes are
// as the session wrote them.
func PackChannel(id int, data string) string {
	line := "%" + ChannelNote + " " + strconv.Itoa(id) + " " + data
	return binMark + strconv.Itoa(len(line)) + "\n" + line
}

// ParseChannel reads the rest of a channel notification: the channel, and what its control session wrote.
func ParseChannel(rest string) (id int, data string, ok bool) {
	number, data, found := strings.Cut(rest, " ")
	if !found {
		return 0, "", false
	}
	id, err := strconv.Atoi(number)
	return id, data, err == nil && id >= 0
}
