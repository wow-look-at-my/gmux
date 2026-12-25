package sshc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-containers/set"
	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// elsewhere has each setting that this client reads and does nothing with, by the reason.
var elsewhere = map[string]string{
	"the caller of a session says what it runs, and on which terminal": "enableescapecommandline escapechar forkafterauthentication remotecommand requesttty stdinnull",
	"gmux has a log of its own":                                        "logverbose syslogfacility",
	"gmux shares its own connections, not the user's":                  "controlmaster controlpersist",
	"ssh-keysign reads it itself":                                      "enablesshkeysign",
	"the reader is done with it":                                       "ignoreunknown refuseconnection",
	"only the ssh program uses a Kerberos ticket":                      "gssapiclientidentity gssapidelegatecredentials gssapikexalgorithms gssapirenewalforcesrekey gssapiserveridentity gssapitrustdns",
}

// A new setting of ssh goes to a use or to the list above. This fails for one that goes to neither.
func TestEachSettingOfSSHIsUsedOrHasAReason(t *testing.T) {
	var code strings.Builder
	for _, dir := range []string{".", "../internal/forward", "../sshconf"} {
		files, err := filepath.Glob(filepath.Join(dir, "*.go"))
		require.NoError(t, err)
		require.NotEmpty(t, files, dir)
		for _, file := range files {
			switch name := filepath.Base(file); {
			case strings.HasSuffix(name, "_test.go"), dir == "../sshconf" && name != "config.go" && name != "resolve.go" && name != "match.go":
				continue
			}
			text, err := os.ReadFile(file)
			require.NoError(t, err)
			code.Write(text)
		}
	}
	left := set.New[string]()
	for _, names := range elsewhere {
		for _, name := range strings.Fields(names) {
			left.Add(name)
		}
	}
	// The defaults name a setting too, and that is no use of it.
	text := code.String()
	from := strings.Index(text, "var defaults = map")
	to := strings.Index(text[from:], "\n}\n")
	text = text[:from] + text[from+to:]
	for _, name := range sshconf.Keywords() {
		used := strings.Contains(text, `"`+name+`"`)
		assert.True(t, used || left.Contains(name), "%s is read, and nothing uses it", name)
		assert.False(t, used && left.Contains(name), "%s has a use, and the list says it has none", name)
	}
}
