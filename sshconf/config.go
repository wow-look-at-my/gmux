// Package sshconf reads the config of an OpenSSH client in this process, as ssh itself reads it.
//
// Resolve gives an error for a config it does not follow to the letter. The ssh program is then the one to use.
package sshconf

import (
	"cmp"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
)

// Config is what the user's config says of one host.
type Config struct {
	// Name is the host as the user wrote it, and HostName the one to connect to.
	Name, HostName string
	User           string
	Port           int

	// file is the config file the user named, as ssh takes it for -F. Empty is the files ssh reads by itself.
	file string
	// values holds the settings with one value, and lists the settings with several, by lower-case keyword.
	values map[string]string
	lists  map[string][]string
	home   string
	local  string
	uid    string
}

// Hop is a jump host of a ProxyJump.
type Hop struct {
	User, Host string
	Port       int
}

// defaults are the values of ssh for a setting the config leaves out.
var defaults = map[string]string{
	"addressfamily": "any", "connectionattempts": "1", "stricthostkeychecking": "ask", "numberofpasswordprompts": "3",
	"pubkeyauthentication": "yes", "passwordauthentication": "yes", "kbdinteractiveauthentication": "yes",
	"serveralivecountmax": "3", "requiredrsasize": "1024", "canonicalizehostname": "no", "canonicalizemaxdots": "1",
	"canonicalizefallbacklocal": "yes", "fingerprinthash": "sha256", "forwardx11timeout": "1200", "tcpkeepalive": "yes",
	"forwardx11trusted": trustedX11(), "xauthlocation": "xauth", "streamlocalbindmask": "0177", "warnweakcrypto": "yes", "enableescapecommandline": "no",
}

// Debian's ssh has it on, and every other has it off.
func trustedX11() string {
	if _, err := os.Stat("/etc/debian_version"); err == nil {
		return "yes"
	}
	return "no"
}

// Value is a setting with one value, or ssh's default for it.
func (c *Config) Value(keyword string) string {
	if value, ok := c.values[keyword]; ok {
		return value
	}
	return defaults[keyword]
}

// Set reports whether the config has a value of its own for a setting, other than none.
func (c *Config) Set(keyword string) bool {
	value, ok := c.values[keyword]
	return (ok && !strings.EqualFold(value, "none")) || len(c.lists[keyword]) > 0
}

// Yes reports whether a setting is switched on.
func (c *Config) Yes(keyword string) bool {
	switch strings.ToLower(c.Value(keyword)) {
	case "yes", "true":
		return true
	}
	return false
}

// List is a setting with several values, as the config writes them.
func (c *Config) List(keyword string) []string { return c.lists[keyword] }

// defaultIdentities are the keys ssh tries when the config names none.
var defaultIdentities = []string{
	"id_mldsa44_ed25519", "id_mldsa87_p384", "id_ecdsa384_sk", "id_ecdsa_sk", "id_ecdsa", "id_ed25519_sk", "id_ed25519", "id_rsa",
}

// Identities are the files of the user's keys. named is false when they are the ones ssh tries by itself.
func (c *Config) Identities() (files []string, named bool, err error) {
	for _, file := range c.lists["identityfile"] {
		if strings.EqualFold(file, "none") {
			named = true
			continue
		}
		path, err := c.Path(file)
		if err != nil {
			return nil, true, err
		}
		files, named = append(files, path), true
	}
	if !named {
		for _, name := range defaultIdentities {
			files = append(files, filepath.Join(c.home, ".ssh", name))
		}
	}
	return files, named, nil
}

// Paths are the files a setting with several values names.
func (c *Config) Paths(keyword string) ([]string, error) {
	var paths []string
	for _, file := range c.lists[keyword] {
		if strings.EqualFold(file, "none") {
			return nil, nil
		}
		path, err := c.Path(file)
		if err != nil {
			return nil, err
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// KnownHosts are the files that name the keys of hosts: the user's, and those of the machine.
func (c *Config) KnownHosts() (own, machine []string, err error) {
	if own, err = c.Paths("userknownhostsfile"); err != nil {
		return nil, nil, err
	}
	if len(c.lists["userknownhostsfile"]) == 0 {
		own = []string{filepath.Join(c.home, ".ssh", "known_hosts"), filepath.Join(c.home, ".ssh", "known_hosts2")}
	}
	if machine, err = c.Paths("globalknownhostsfile"); err != nil {
		return nil, nil, err
	}
	if len(c.lists["globalknownhostsfile"]) == 0 {
		dir := systemDir()
		machine = []string{filepath.Join(dir, "ssh_known_hosts"), filepath.Join(dir, "ssh_known_hosts2")}
	}
	return own, machine, nil
}

// Path is a file a setting names, with its home directory, its tokens and its variables put in.
func (c *Config) Path(file string) (string, error) {
	path, err := expand(file, c.tokens(), true)
	if err != nil {
		return "", err
	}
	return c.tilde(path)
}

func (c *Config) tilde(path string) (string, error) {
	if !strings.HasPrefix(path, "~") {
		return path, nil
	}
	name, rest, _ := strings.Cut(path[1:], "/")
	if name == "" {
		return filepath.Join(c.home, rest), nil
	}
	other, err := user.Lookup(name)
	if err != nil {
		return "", err
	}
	return filepath.Join(other.HomeDir, rest), nil
}

// Command is the text of a setting that holds a command, with its tokens put in.
func (c *Config) Command(keyword string) (string, error) {
	return expand(c.Value(keyword), c.tokens(), false)
}

// tokens are the values of the % tokens. A token that is left out is an error where a setting uses it.
func (c *Config) tokens() map[byte]string {
	machine, _ := os.Hostname()
	short, _, _ := strings.Cut(machine, ".")
	key := c.Name
	if alias := c.Value("hostkeyalias"); alias != "" {
		key = strings.ToLower(alias)
	}
	jump := ""
	if hops, err := parseHops(c.values["proxyjump"]); err == nil && len(hops) > 0 {
		jump = hops[len(hops)-1].Host
	}
	port := strconv.Itoa(c.Port)
	sum := sha1.Sum([]byte(machine + c.HostName + port + c.User + jump))
	return map[byte]string{
		'h': c.HostName, 'n': c.Name, 'p': port, 'r': c.User, 'u': c.local, 'i': c.uid, 'd': c.home,
		'l': machine, 'L': short, 'k': key, 'j': jump, 'C': hex.EncodeToString(sum[:]),
	}
}

// Expand puts the tokens in a text, and with env its variables. more has the tokens only the caller knows.
func (c *Config) Expand(text string, env bool, more map[byte]string) (string, error) {
	tokens := c.tokens()
	maps.Copy(tokens, more)
	return expand(text, tokens, env)
}

// Environment are the variables of SetEnv, with their tokens put in.
func (c *Config) Environment() ([]string, error) {
	var out []string
	for _, entry := range c.lists["setenv"] {
		name, value, _ := strings.Cut(entry, "=")
		value, err := expand(value, c.tokens(), true)
		if err != nil {
			return nil, err
		}
		out = append(out, name+"="+value)
	}
	return out, nil
}

// Hops are the jump hosts on the way, the nearest to this machine first.
func (c *Config) Hops() ([]Hop, error) {
	spec, err := expand(c.values["proxyjump"], c.tokens(), false)
	if err != nil {
		return nil, err
	}
	return parseHops(spec)
}

func parseHops(spec string) ([]Hop, error) {
	if spec == "" || strings.EqualFold(spec, "none") {
		return nil, nil
	}
	var hops []Hop
	for _, one := range strings.Split(spec, ",") {
		hop, err := parseDest(strings.TrimSpace(one), true)
		if err != nil {
			return nil, err
		}
		hops = append(hops, hop)
	}
	return hops, nil
}

// Jump resolves the last jump host, through which the host is reached. It is nil for a host with none. A jump host
// has settings of its own, and only the config file of the command line stands for it too.
func (c *Config) Jump(ctx context.Context) (*Config, error) {
	hops, err := c.Hops()
	if len(hops) == 0 || err != nil {
		return nil, err
	}
	last := hops[len(hops)-1]
	if last.Host == c.HostName && cmp.Or(last.Port, 22) == c.Port && cmp.Or(last.User, c.User) == c.User {
		return nil, fmt.Errorf("the jump host %s is the host itself", last.Host)
	}
	var args []string
	if c.file != "" {
		args = append(args, "-F", c.file)
	}
	if last.User != "" {
		args = append(args, "-l", last.User)
	}
	if last.Port != 0 {
		args = append(args, "-p", strconv.Itoa(last.Port))
	}
	if extra := strings.LastIndexByte(c.values["proxyjump"], ','); extra >= 0 {
		args = append(args, "-J", c.values["proxyjump"][:extra])
	}
	return Resolve(ctx, args, last.Host)
}

// parseDest reads a destination: a host with an optional user, an ssh:// address, and with ports a port too.
func parseDest(dest string, ports bool) (Hop, error) {
	var hop Hop
	rest, uri := strings.CutPrefix(dest, "ssh://")
	rest = strings.TrimSuffix(rest, "/")
	if at := strings.LastIndexByte(rest, '@'); at >= 0 {
		hop.User, rest = rest[:at], rest[at+1:]
		if hop.User == "" {
			return hop, fmt.Errorf("the destination %q has an empty user", dest)
		}
	}
	port := ""
	if uri || ports {
		if after, ok := strings.CutPrefix(rest, "["); ok {
			host, tail, closed := strings.Cut(after, "]")
			if !closed || (tail != "" && tail[0] != ':') {
				return hop, fmt.Errorf("the destination %q has no closing bracket", dest)
			}
			rest, port = host, strings.TrimPrefix(tail, ":")
		} else if strings.Count(rest, ":") == 1 {
			rest, port, _ = strings.Cut(rest, ":")
		}
	}
	if port != "" {
		number, err := parsePort(port)
		if err != nil {
			return hop, err
		}
		hop.Port = number
	}
	if rest == "" || rest[0] == '-' || strings.ContainsAny(rest, "/ \t\"'`$\\;&<>|(){}") {
		return hop, fmt.Errorf("the destination %q names no host", dest)
	}
	hop.Host = rest
	return hop, nil
}

func number(text string) (int, error) {
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%q is not a number", text)
	}
	return n, nil
}

func parsePort(text string) (int, error) {
	port, err := strconv.Atoi(text)
	if err != nil || port < 1 || port > 65535 {
		return 0, fmt.Errorf("%q is not a port", text)
	}
	return port, nil
}
