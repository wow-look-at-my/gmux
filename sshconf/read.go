// read.go reads the files and the command line of an ssh client into a Config.

package sshconf

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
)

// The kinds of setting, by how many values it takes and which of them stand.
type kind int

const (
	// one takes a value, and the first stands.
	one kind = iota + 1
	// line takes several values, and those of the first line stand.
	line
	// every takes a value, and all of them stand.
	every
	// rest takes the rest of its line as it is written, and the first stands.
	rest
	// ignored is a setting ssh no longer has.
	ignored
)

// keywords are the settings of ssh. A setting that is not here leaves the config to the ssh program.
var keywords = func() map[string]kind {
	table := map[string]kind{}
	for k, names := range map[kind]string{
		one: `addressfamily batchmode bindaddress bindinterface canonicalizefallbacklocal canonicalizehostname
			canonicalizemaxdots casignaturealgorithms checkhostip ciphers clearallforwardings compression
			connectionattempts connecttimeout controlmaster controlpath controlpersist enableescapecommandline
			enablesshkeysign escapechar exitonforwardfailure fingerprinthash forkafterauthentication forwardagent
			forwardx11 forwardx11timeout forwardx11trusted gatewayports gssapiauthentication gssapiclientidentity
			gssapidelegatecredentials gssapikexalgorithms gssapikeyexchange gssapirenewalforcesrekey
			gssapiserveridentity gssapitrustdns hashknownhosts hostbasedacceptedalgorithms hostbasedauthentication
			hostkeyalgorithms hostkeyalias hostname identitiesonly identityagent ignoreunknown
			kbdinteractiveauthentication kbdinteractivedevices kexalgorithms loglevel macs
			nohostauthenticationforlocalhost numberofpasswordprompts obscurekeystroketiming passwordauthentication
			permitlocalcommand pkcs11provider port preferredauthentications proxyusefdpass pubkeyacceptedalgorithms
			pubkeyauthentication requesttty requiredrsasize refuseconnection securitykeyprovider serveralivecountmax
			serveraliveinterval sessiontype stdinnull streamlocalbindmask streamlocalbindunlink
			stricthostkeychecking syslogfacility tag tcpkeepalive tunnel tunneldevice updatehostkeys usekeychain
			user verifyhostkeydns visualhostkey warnweakcrypto xauthlocation`,
		line: `addkeystoagent canonicaldomains canonicalizepermittedcnames channeltimeout globalknownhostsfile ipqos
			logverbose permitremoteopen rekeylimit revokedhostkeys setenv userknownhostsfile`,
		every: `certificatefile dynamicforward identityfile localforward remoteforward sendenv`,
		rest:  `knownhostscommand localcommand proxycommand proxyjump remotecommand versionaddendum`,
		ignored: `afstokenpassing cipher compressionlevel fallbacktorsh globalknownhostsfile2 kerberosauthentication
			kerberostgtpassing protocol rhostsauthentication rhostsrsaauthentication rsaauthentication
			useprivilegedport userknownhostsfile2 useroaming usersh`,
	} {
		for _, name := range strings.Fields(names) {
			table[name] = k
		}
	}
	return table
}()

// Keywords are the settings that say something to an ssh client of today, by their newest names.
func Keywords() []string {
	var names []string
	for name, k := range keywords {
		if k != ignored {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names
}

// aliases are the older names of settings.
var aliases = map[string]string{
	"challengeresponseauthentication": "kbdinteractiveauthentication", "dsaauthentication": "pubkeyauthentication",
	"hostbasedkeytypes": "hostbasedacceptedalgorithms", "identityfile2": "identityfile",
	"pubkeyacceptedkeytypes": "pubkeyacceptedalgorithms", "skeyauthentication": "kbdinteractiveauthentication",
	"keepalive": "tcpkeepalive", "smartcarddevice": "pkcs11provider", "tisauthentication": "kbdinteractiveauthentication",
}

// blank are the characters between the words of a line.
const blank = " \t"

// maxDepth bounds how deep Include lines are followed, as ssh bounds it.
const maxDepth = 16

// reader reads the files of one host.
type reader struct {
	c *Config
	// host is what a Host line matches.
	host string
	// tag is the value of Tag or -P so far.
	final, again bool
	// typed is set for a user that -l or the destination names.
	typed bool
}

// block says which lines of a file count.
type block struct {
	active bool
	// never is set inside a block that does not match. Nothing in a file included there counts.
	never bool
	// own is set for a file of the user, and not for one of the machine.
	own bool
}

// first sets a value, unless it is set.
func (c *Config) first(keyword, value string) {
	if _, ok := c.values[keyword]; !ok {
		c.values[keyword] = value
	}
}

// systemDir is the directory of the machine's config: the one that belongs to the ssh on the PATH.
func systemDir() string {
	if program, err := exec.LookPath("ssh"); err == nil {
		dir := filepath.Join(filepath.Dir(filepath.Dir(program)), "etc", "ssh")
		if _, err := os.Stat(filepath.Join(dir, "ssh_config")); err == nil {
			return dir
		}
	}
	return "/etc/ssh"
}

func (r *reader) files() error {
	all := block{active: true, own: true}
	if file := r.c.file; file != "" {
		if strings.EqualFold(file, "none") {
			return nil
		}
		return r.file(file, all, 0, false)
	}
	own := filepath.Join(r.c.home, ".ssh", "config")
	if err := r.file(own, all, 0, true); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	machine := filepath.Join(systemDir(), "ssh_config")
	if err := r.file(machine, block{active: true}, 0, false); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

func (r *reader) file(path string, b block, depth int, guarded bool) error {
	if depth > maxDepth {
		return fmt.Errorf("%s: too many levels of Include", path)
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if guarded {
		// ssh reads no config that another user can write to.
		info, err := f.Stat()
		if err != nil {
			return err
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if info.Mode().Perm()&0o022 != 0 || ok && stat.Uid != 0 && int(stat.Uid) != os.Getuid() {
			return fmt.Errorf("%s: another user can write to it", path)
		}
	}
	scan := bufio.NewScanner(f)
	scan.Buffer(nil, 1<<20)
	for number := 1; scan.Scan(); number++ {
		if err := r.line(scan.Text(), &b, depth); err != nil {
			return fmt.Errorf("%s: line %d: %w", path, number, err)
		}
	}
	return scan.Err()
}

func (r *reader) line(text string, b *block, depth int) error {
	text = strings.Trim(text, " \t\r\n\f")
	if text == "" || text[0] == '#' {
		return nil
	}
	end := strings.IndexAny(text, blank+"=")
	if end < 0 {
		return fmt.Errorf("no argument after keyword %q", text)
	}
	keyword, raw := strings.ToLower(text[:end]), strings.TrimLeft(text[end:], blank)
	raw = strings.TrimLeft(strings.TrimPrefix(raw, "="), blank)
	words, err := split(raw)
	if err != nil {
		return err
	}
	if len(words) == 0 {
		return fmt.Errorf("no argument after keyword %q", keyword)
	}
	switch keyword {
	case "host":
		return r.hostLine(words, b)
	case "match":
		return r.matchLine(words, b)
	case "include":
		return r.include(words, *b, depth)
	}
	return r.set(keyword, raw, words, b.active)
}

// set takes one setting. A block that does not match still has to be written right.
func (r *reader) set(keyword, raw string, words []string, active bool) error {
	if name, ok := aliases[keyword]; ok {
		keyword = name
	}
	c := r.c
	k, known := keywords[keyword]
	if !known {
		if matchList(keyword, c.values["ignoreunknown"], true) == 1 {
			return nil
		}
		return fmt.Errorf("the setting %q is not known here", keyword)
	}
	most := len(words)
	switch {
	case keyword == "localforward" || keyword == "remoteforward":
		most = 2
	case k == one || k == every && keyword != "sendenv":
		most = 1
	}
	if len(words) > most {
		return fmt.Errorf("%q has more than one argument", keyword)
	}
	if err := check(keyword, words); err != nil {
		return err
	}
	if !active || k == ignored {
		return nil
	}
	switch {
	case keyword == "refuseconnection":
		return fmt.Errorf("%w: %s", ErrRefused, words[0])
	case keyword == "proxyjump":
		r.jump(raw)
	case keyword == "proxycommand" && c.values["proxyjump"] != "":
		// A ProxyJump that came first stands, and none is one too.
	case keyword == "sendenv":
		c.sendEnv(words)
	case k == one:
		c.first(keyword, words[0])
	case k == rest:
		c.first(keyword, raw)
	case k == line:
		if len(c.lists[keyword]) == 0 {
			c.lists[keyword] = once(keyword, words)
		}
	case k == every:
		// ssh reads both words of a forward as one specification, with a colon between them.
		if value := strings.Join(words, ":"); !slices.Contains(c.lists[keyword], value) {
			c.lists[keyword] = append(c.lists[keyword], value)
		}
	}
	return nil
}

// jump takes a ProxyJump. The first of it and a ProxyCommand stands.
func (r *reader) jump(raw string) {
	c := r.c
	spec, _, _ := strings.Cut(raw, "#")
	spec = strings.TrimRight(spec, blank)
	if strings.EqualFold(spec, "none") {
		c.first("proxyjump", "none")
		return
	}
	if c.values["proxyjump"] == "" && c.values["proxycommand"] == "" {
		c.values["proxyjump"], c.values["proxycommand"] = spec, "none"
	}
}

// sendEnv takes the patterns of a SendEnv. One with a dash takes earlier patterns away.
func (c *Config) sendEnv(words []string) {
	for _, word := range words {
		gone, removes := strings.CutPrefix(word, "-")
		if !removes {
			c.lists["sendenv"] = append(c.lists["sendenv"], word)
			continue
		}
		c.lists["sendenv"] = slices.DeleteFunc(c.lists["sendenv"], func(have string) bool { return MatchPattern(have, gone) })
	}
}

func (r *reader) include(words []string, b block, depth int) error {
	base := systemDir()
	if b.own {
		base = filepath.Join(r.c.home, ".ssh")
	}
	inner := b
	inner.never = b.never || !b.active
	for _, word := range words {
		path, err := expand(word, r.sofar(), true)
		if err != nil {
			return err
		}
		if strings.HasPrefix(path, "~") {
			if !b.own {
				return fmt.Errorf("bad include path %q", word)
			}
			if path, err = r.c.tilde(path); err != nil {
				return err
			}
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(base, path)
		}
		matches, err := glob(path)
		if err != nil {
			return err
		}
		for _, match := range matches {
			if err := r.file(match, inner, depth+1, b.own); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

// glob finds the files of a pattern as glob(3) does: a star matches no dot at the start of a name. An exclamation
// mark turns a set around. It leaves out directories, which hold no line.
func glob(pattern string) ([]string, error) {
	pattern = filepath.Clean(pattern)
	found, err := filepath.Glob(strings.ReplaceAll(pattern, "[!", "[^"))
	if err != nil {
		return nil, err
	}
	parts := strings.Split(pattern, "/")
	return slices.DeleteFunc(found, func(path string) bool {
		for i, name := range strings.Split(path, "/") {
			if strings.HasPrefix(name, ".") && i < len(parts) && !strings.HasPrefix(parts[i], ".") {
				return true
			}
		}
		info, err := os.Stat(path)
		return err == nil && info.IsDir()
	}), nil
}

// Words cuts a line as ssh cuts the arguments of a setting.
func Words(text string) ([]string, error) { return split(text) }

// split cuts the rest of a line into words. A quote holds a word together, and a hash that starts a word starts a
// comment.
func split(text string) ([]string, error) {
	var words []string
	for i := 0; i < len(text); {
		if text[i] == ' ' || text[i] == '\t' {
			i++
			continue
		}
		if text[i] == '#' {
			break
		}
		var word []byte
		var quote byte
		for ; i < len(text); i++ {
			char := text[i]
			if char == '\\' && i+1 < len(text) {
				if next := text[i+1]; next == '\'' || next == '"' || next == '\\' || quote == 0 && next == ' ' {
					word = append(word, next)
					i++
					continue
				}
			}
			switch {
			case quote == 0 && (char == ' ' || char == '\t'):
			case quote == 0 && (char == '"' || char == '\''):
				quote = char
				continue
			case quote != 0 && char == quote:
				quote = 0
				continue
			default:
				word = append(word, char)
				continue
			}
			break
		}
		if quote != 0 {
			return nil, errors.New("a quote is not closed")
		}
		words = append(words, string(word))
	}
	return words, nil
}
