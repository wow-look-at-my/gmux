// host.go holds dnsWait.

package gss

import (
	"context"
	"fmt"
	"iter"
	"net"
	"slices"
	"strings"
	"time"
)

// dnsWait limits the questions about the name of one host.
const dnsWait = 10 * time.Second

// serviceHost is the host of a "host@NAME" target, after the options that change it.
func (c *Client) serviceHost(ctx context.Context, target string) (string, error) {
	service, host, ok := strings.Cut(target, "@")
	if !ok || service != "host" || host == "" {
		return "", fmt.Errorf("%q is no target of the form host@NAME", target)
	}
	if c.options.Server != "" {
		return hostName(c.options.Server), nil
	}
	if c.options.TrustDNS {
		if name := c.reverseName(ctx, host); name != "" {
			host = name
		}
	}
	return hostName(host), nil
}

// hostName writes a host as principals do.
func hostName(host string) string {
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// reverseName is the name of the first address of a host. The name counts only when it leads back to the address.
func (c *Client) reverseName(ctx context.Context, host string) string {
	ctx, cancel := context.WithTimeout(ctx, dnsWait)
	defer cancel()
	addresses := c.addresses(ctx, host)
	if len(addresses) == 0 {
		return ""
	}
	names, _ := c.machine.resolver.LookupAddr(ctx, addresses[0])
	for _, name := range names {
		if slices.Contains(c.addresses(ctx, name), addresses[0]) {
			return name
		}
	}
	return ""
}

func (c *Client) addresses(ctx context.Context, host string) []string {
	if net.ParseIP(host) != nil {
		return []string{host}
	}
	found, _ := c.machine.resolver.LookupHost(ctx, host)
	return found
}

// hostNames gives the names that a host can have in its principal, as dns_canonicalize_hostname says.
func (c *Client) hostNames(ctx context.Context, host string) iter.Seq[string] {
	mode, _ := c.conf.root.first("libdefaults", "dns_canonicalize_hostname")
	return func(yield func(string) bool) {
		plain := c.qualified(host)
		if strings.EqualFold(mode, "fallback") {
			if !yield(plain) {
				return
			}
			if name := c.canonicalName(ctx, host); name != plain && name != host {
				yield(name)
			}
			return
		}
		if c.conf.flag("dns_canonicalize_hostname", true) {
			if name := c.canonicalName(ctx, host); name != host {
				plain = name
			}
		}
		yield(plain)
	}
}

// qualified adds the domain that krb5.conf has for names with no dot.
func (c *Client) qualified(host string) string {
	domain, _ := c.conf.root.first("libdefaults", "qualify_shortname")
	if domain == "" || strings.Contains(host, ".") {
		return host
	}
	return host + "." + domain
}

// canonicalName is the name that DNS has for a host, and with rdns the name of its address.
func (c *Client) canonicalName(ctx context.Context, host string) string {
	ctx, cancel := context.WithTimeout(ctx, dnsWait)
	defer cancel()
	addresses := c.addresses(ctx, host)
	if len(addresses) == 0 {
		return host
	}
	name := host
	if addresses[0] != host {
		if full, err := c.machine.resolver.LookupCNAME(ctx, host); err == nil && full != "" {
			name = full
		}
	}
	if c.conf.flag("rdns", true) {
		if names, err := c.machine.resolver.LookupAddr(ctx, addresses[0]); err == nil && len(names) > 0 {
			name = names[0]
		}
	}
	return hostName(name)
}

// realmOf is the realm of a host from krb5.conf, or from DNS when krb5.conf allows that. It is empty when neither knows it.
func (c *Client) realmOf(ctx context.Context, host string) string {
	if realm := c.conf.hostRealm(host); realm != "" {
		return realm
	}
	if !c.conf.flag("dns_lookup_realm", false) {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, dnsWait)
	defer cancel()
	for name := host; name != ""; _, name, _ = strings.Cut(name, ".") {
		if texts, err := c.machine.resolver.LookupTXT(ctx, "_kerberos."+name+"."); err == nil && len(texts) > 0 {
			return texts[0]
		}
	}
	return ""
}

// domainRealm guesses that the realm of a host is its domain in capitals.
func domainRealm(host string) string {
	_, domain, _ := strings.Cut(host, ".")
	if net.ParseIP(host) != nil {
		return ""
	}
	return strings.ToUpper(domain)
}
