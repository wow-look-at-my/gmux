// Package forward carries the forwards of an ssh connection: ports, sockets, SOCKS, X11 and tunnels, as ssh does them.
package forward

import (
	"fmt"
	"net"

	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"

	"github.com/wow-look-at-my/go-tmux/sshconf"
)

// Kind is the direction of a forward, and whether SOCKS names its target.
type Kind int

const (
	Local Kind = iota + 1
	Remote
	Dynamic
	RemoteDynamic
)

// Rule is one forward: where it listens, and where its connections go.
type Rule struct {
	Kind Kind
	// ListenHost is empty when the config names no address. "*" is every address.
	ListenHost string
	ListenPort int
	// ListenPath is a socket that takes the place of the listen host and port. Path is one for the target.
	ListenPath string
	Host       string
	Port       int
	Path       string
}

// remote reports whether the host listens.
func (r Rule) remote() bool { return r.Kind == Remote || r.Kind == RemoteDynamic }

// socks reports whether the target comes from the connection.
func (r Rule) socks() bool { return r.Kind == Dynamic || r.Kind == RemoteDynamic }

// Listens is where the forward listens, for a message.
func (r Rule) Listens() string {
	if r.ListenPath != "" {
		return r.ListenPath
	}
	host := r.ListenHost
	if host == "" {
		host = "localhost"
	}
	return net.JoinHostPort(host, strconv.Itoa(r.ListenPort))
}

// Target is where its connections go, for a message.
func (r Rule) Target() string {
	switch {
	case r.socks():
		return "socks"
	case r.Path != "":
		return r.Path
	}
	return net.JoinHostPort(r.Host, strconv.Itoa(r.Port))
}

// Rules reads the forwards of a config, with tokens and variables put in. ClearAllForwardings leaves none.
func Rules(conf *sshconf.Config) ([]Rule, error) {
	if conf.Yes("clearallforwardings") {
		return nil, nil
	}
	var rules []Rule
	seen := set.New[Rule]()
	for _, from := range []struct {
		keyword string
		kinds   []Kind
	}{
		{"localforward", []Kind{Local}},
		{"dynamicforward", []Kind{Dynamic}},
		{"remoteforward", []Kind{Remote, RemoteDynamic}},
	} {
		for _, entry := range conf.List(from.keyword) {
			rule, err := readRule(conf, entry, from.kinds)
			if err != nil {
				return nil, fmt.Errorf("%s %s: %w", from.keyword, entry, err)
			}
			if seen.Add(rule) {
				rules = append(rules, rule)
			}
		}
	}
	return rules, nil
}

// readRule reads one line as the first kind that fits it.
func readRule(conf *sshconf.Config, entry string, kinds []Kind) (Rule, error) {
	// The variables go in before the fields are read. A doubled % comes out as it was.
	spec, err := conf.Expand(strings.ReplaceAll(entry, "%", "%%"), true, nil)
	if err != nil {
		return Rule{}, err
	}
	for _, kind := range kinds {
		rule, ok := parseRule(strings.TrimLeft(spec, " \t"), kind)
		if !ok {
			continue
		}
		for _, path := range []*string{&rule.ListenPath, &rule.Path} {
			if *path, err = conf.Expand(*path, false, nil); err != nil {
				return Rule{}, err
			}
		}
		return rule, nil
	}
	return Rule{}, fmt.Errorf("a bad forwarding specification")
}

// field is one part of a specification. A field with a slash is a path.
type field struct {
	text string
	path bool
}

// cutField takes the first field off a specification. Brackets hold a field whose text has colons.
func cutField(text string) (f field, rest string, ok bool) {
	if after, bracket := strings.CutPrefix(text, "["); bracket {
		inside, rest, closed := strings.Cut(after, "]")
		if !closed || rest != "" && rest[0] != ':' {
			return f, "", false
		}
		return field{inside, strings.Contains(inside, "/")}, strings.TrimPrefix(rest, ":"), true
	}
	var out strings.Builder
	for i := 0; i < len(text); i++ {
		switch text[i] {
		case '\\':
			if i++; i == len(text) {
				return f, "", false
			}
		case '/':
			f.path = true
		case ':':
			f.text = out.String()
			return f, text[i+1:], true
		}
		out.WriteByte(text[i])
	}
	f.text = out.String()
	return f, "", true
}

// parseRule reads a specification with ssh's rules for which field is what.
func parseRule(spec string, kind Kind) (Rule, bool) {
	rule := Rule{Kind: kind}
	var fields []field
	for rest := spec; rest != "" && len(fields) < 4; {
		next, after, ok := cutField(rest)
		if !ok || len(fields) == 3 && after != "" {
			return rule, false
		}
		fields, rest = append(fields, next), after
	}
	// The listening side is a path, a port, or a host and a port. The target is what follows it.
	targets := 2
	if rule.socks() {
		targets = 0
	} else if n := len(fields); n > 0 && fields[n-1].path {
		targets = 1
	}
	split := len(fields) - targets
	if split < 1 {
		return rule, false
	}
	listen, target := fields[:split], fields[split:]
	ok := true
	switch {
	case len(listen) == 1 && listen[0].path:
		rule.ListenPath = listen[0].text
	case len(listen) == 1:
		rule.ListenPort, ok = parsePort(listen[0].text)
	case len(listen) == 2 && !listen[0].path:
		rule.ListenHost = listen[0].text
		if rule.ListenHost == "" {
			rule.ListenHost = "*"
		}
		rule.ListenPort, ok = parsePort(listen[1].text)
	default:
		return rule, false
	}
	if !ok || rule.ListenPath == "" && rule.ListenPort == 0 && !rule.remote() {
		return rule, false
	}
	switch len(target) {
	case 1:
		rule.Path = target[0].text
	case 2:
		rule.Host = target[0].text
		if rule.Port, ok = parsePort(target[1].text); !ok || rule.Port == 0 {
			return rule, false
		}
	}
	return rule, len(rule.ListenPath) < maxPath() && len(rule.Path) < maxPath()
}

// parsePort reads a port by its number or by the name of its service.
func parsePort(text string) (int, bool) {
	if text == "" {
		return 0, false
	}
	port, err := net.LookupPort("tcp", text)
	return port, err == nil
}

// maxPath is the room the system has for the path of a socket.
func maxPath() int {
	if onDarwin {
		return 104
	}
	return 108
}

// permit is an entry of PermitRemoteOpen. The port 0 is every port.
type permit struct {
	host string
	port int
}

// permits are the targets a remote SOCKS forward may reach. all is true when the config does not bound them.
func permits(conf *sshconf.Config) (list []permit, all bool, err error) {
	entries := conf.List("permitremoteopen")
	if len(entries) == 0 || len(entries) == 1 && strings.EqualFold(entries[0], "any") {
		return nil, true, nil
	}
	if len(entries) == 1 && strings.EqualFold(entries[0], "none") {
		return nil, false, nil
	}
	for _, entry := range entries {
		next, port, ok := cutField(entry)
		number := 0
		if port != "*" {
			number, ok = parsePort(port)
			ok = ok && number > 0
		}
		if !ok || next.text == "" {
			return nil, false, fmt.Errorf("permitremoteopen: %q is not a host and a port", entry)
		}
		list = append(list, permit{next.text, number})
	}
	return list, false, nil
}

func (p permit) allows(host string, port int) bool {
	return (p.host == "*" || p.host == host) && (p.port == 0 || p.port == port)
}
