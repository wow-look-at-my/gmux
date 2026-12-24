// resolve.go settles what the config of a host says, in the order ssh does it.

package sshconf

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os/user"
	"strings"

	"github.com/wow-look-at-my/go-tmux/internal/names"
)

// lookup finds the addresses of a host. A test puts another in its place.
var lookup = names.Lookup

// ErrRefused is for a host whose config has a RefuseConnection.
var ErrRefused = errors.New("the ssh config refuses the connection")

// Resolve reads what the config says of a destination. args are the options of the ssh command, without its name.
// The end of ctx ends a look-up of a name.
func Resolve(ctx context.Context, args []string, dest string) (*Config, error) {
	me, err := user.Current()
	if err != nil {
		return nil, err
	}
	c := &Config{values: map[string]string{}, lists: map[string][]string{}, home: me.HomeDir, local: me.Username, uid: me.Uid}
	r := &reader{c: c}
	if err := r.commandLine(args); err != nil {
		return nil, err
	}
	to, err := parseDest(dest, false)
	if err != nil {
		return nil, err
	}
	c.Name, c.HostName, r.host = to.Host, to.Host, to.Host
	if to.User != "" {
		r.typed = r.typed || c.values["user"] == ""
		c.first("user", to.User)
	}
	if to.Port != 0 {
		c.first("port", fmt.Sprint(to.Port))
	}
	if err := r.files(); err != nil {
		return nil, err
	}
	if err := r.name(ctx); err != nil {
		return nil, err
	}
	if r.again {
		r.final, r.host = true, c.HostName
		if err := r.files(); err != nil {
			return nil, err
		}
	}
	return c, r.settle()
}

// name works out the host to connect to: HostName, and then the rules for its canonical form.
func (r *reader) name(ctx context.Context) error {
	c := r.c
	if name := c.values["hostname"]; name != "" {
		host, err := expand(name, map[byte]string{'h': c.Name}, false)
		if err != nil {
			return err
		}
		c.HostName = host
	}
	if address, err := netip.ParseAddr(c.HostName); err == nil {
		c.HostName = address.String()
		r.again = r.again || c.canonicalizes()
		return nil
	}
	c.HostName = strings.ToLower(c.HostName)
	if err := r.canonicalize(ctx); err != nil {
		return err
	}
	// ssh reads the files again for each host whose name it may change.
	r.again = r.again || c.canonicalizes()
	return nil
}

func (c *Config) canonicalizes() bool {
	return c.Yes("canonicalizehostname") || strings.EqualFold(c.Value("canonicalizehostname"), "always")
}

// canonicalize finds the full name of a host in the domains of the config, and follows its aliases.
func (r *reader) canonicalize(ctx context.Context) error {
	c := r.c
	direct := !c.Set("proxycommand") && !c.Set("proxyjump")
	always := strings.EqualFold(c.Value("canonicalizehostname"), "always")
	family := c.Network()
	if c.canonicalizes() && (direct || always) {
		dots, err := number(c.Value("canonicalizemaxdots"))
		if err != nil {
			return fmt.Errorf("CanonicalizeMaxDots: %w", err)
		}
		var tries []string
		switch {
		case strings.HasSuffix(c.HostName, "."):
			tries = []string{c.HostName}
		case strings.Count(c.HostName, ".") > dots:
			return r.follow(ctx, family, direct, always)
		default:
			for _, domain := range c.lists["canonicaldomains"] {
				if strings.EqualFold(domain, "none") {
					break
				}
				tries = append(tries, c.HostName+"."+strings.ToLower(strings.TrimSuffix(domain, "."))+".")
			}
		}
		for _, full := range tries {
			found, err := lookup(ctx, family, full)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				continue
			}
			c.HostName = strings.TrimSuffix(full, ".")
			if direct || always {
				c.alias(found.Canonical)
			}
			return nil
		}
		if !c.Yes("canonicalizefallbacklocal") {
			return fmt.Errorf("could not resolve host %q", c.HostName)
		}
	}
	return r.follow(ctx, family, direct, always)
}

// follow takes the alias of a host that no domain was found for, when the config permits aliases.
func (r *reader) follow(ctx context.Context, family string, direct, always bool) error {
	rules := r.c.lists["canonicalizepermittedcnames"]
	if len(rules) == 0 || strings.EqualFold(rules[0], "none") || !direct && !always {
		return nil
	}
	found, err := lookup(ctx, family, r.c.HostName)
	if err != nil {
		if direct {
			return fmt.Errorf("could not resolve hostname %s: %w", r.c.HostName, err)
		}
		return nil
	}
	if r.c.canonicalizes() {
		r.c.alias(found.Canonical)
	}
	return nil
}

// alias makes the name at the end of the aliases the host, where a rule of the config permits it.
func (c *Config) alias(canonical string) {
	canonical = strings.ToLower(canonical)
	if canonical == "" || canonical == c.HostName {
		return
	}
	for _, rule := range c.lists["canonicalizepermittedcnames"] {
		from, to, _ := strings.Cut(rule, ":")
		if rule == "*" {
			from, to = "*", "*"
		}
		if to != "" && matchList(c.HostName, from, true) == 1 && matchList(canonical, to, true) == 1 {
			c.HostName = canonical
			return
		}
	}
}

// settle works out the user and the port. A user typed on the command line has no tokens.
func (r *reader) settle() error {
	c := r.c
	c.Port = 22
	if text := c.values["port"]; text != "" {
		port, err := parsePort(text)
		if err != nil {
			return err
		}
		c.Port = port
	}
	c.User = c.local
	name := c.values["user"]
	if name == "" {
		return nil
	}
	c.User = name
	if !r.typed {
		tokens := c.tokens()
		// A user is part of what %C says, so neither can be in it.
		delete(tokens, 'r')
		delete(tokens, 'C')
		full, err := expand(name, tokens, true)
		if err != nil {
			return err
		}
		if full == name {
			return nil
		}
		c.User = full
	}
	if !plainUser(c.User) {
		return fmt.Errorf("the user %q has characters ssh does not take", c.User)
	}
	return nil
}

// plainUser reports whether a user that was typed or put together is one ssh takes.
func plainUser(name string) bool {
	if name == "" || name[0] == '-' || strings.HasSuffix(name, `\`) || strings.ContainsAny(name, "'`\";&<>|(){}") {
		return false
	}
	for i := 0; i < len(name); i++ {
		if name[i] < ' ' || name[i] == 0x7f || name[i] == ' ' && i+1 < len(name) && name[i+1] == '-' {
			return false
		}
	}
	return true
}

// Network is the kind of address the config allows, as package net names it.
func (c *Config) Network() string {
	switch strings.ToLower(c.Value("addressfamily")) {
	case "inet":
		return "tcp4"
	case "inet6":
		return "tcp6"
	}
	return "tcp"
}
