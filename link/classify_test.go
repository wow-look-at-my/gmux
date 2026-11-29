package link

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestClassifyReadsWhatTheTransportWrote(t *testing.T) {
	cases := []struct {
		name    string
		exit    int
		console string
		want    Failure
	}{
		{"unresolved host", 255, "ssh: Could not resolve hostname box: Name or service not known\r\n", Network},
		{"refused", 255, "ssh: connect to host box port 22: Connection refused\r\n", Network},
		{"timed out", 255, "ssh: connect to host box port 22: Connection timed out\r\n", Network},
		{"dropped", 255, "kex_exchange_identification: read: Connection reset by peer\r\n", Network},
		{"refused sign-in", 255, "user@box: Permission denied (publickey,password).\r\n", Auth},
		{"host key", 255, "Host key verification failed.\r\n", Auth},
		{
			"refused sign-in that closed the connection", 255,
			"Received disconnect from box: Too many authentication failures\r\nConnection closed by remote host\r\n", Auth,
		},
		{"permission denied before connection closed", 255, "Permission denied\r\nConnection closed by remote host\r\n", Auth},
		{"missing command by status", 127, "sh: 1: tmux: not found\r\n", Missing},
		{"missing command by text", 1, "bash: line 1: tmux: command not found\r\n", Missing},
		{"missing file", 1, "exec: /opt/tmux: No such file or directory\r\n", Missing},
		{"unknown text", 1, "something else went wrong\r\n", Unknown},
		{"nothing written", 255, "", Unknown},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, Classify(c.exit, c.console), c.name)
	}
}

func TestLastLineIsThePlainLastLineWithText(t *testing.T) {
	assert.Equal(t, "Permission denied.", lastLine([]byte("Password: \r\n\x1b[1mPermission denied.\x1b[0m\r\n\r\n")))
	assert.Equal(t, "Password:", lastLine([]byte("Password: ")))
	assert.Empty(t, lastLine([]byte("\r\n \r\n")))
	long := make([]byte, messageMax*2)
	for i := range long {
		long[i] = 'x'
	}
	assert.Len(t, []rune(lastLine(long)), messageMax)
}
