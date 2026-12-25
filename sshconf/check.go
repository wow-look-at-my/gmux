// check.go refuses a value that ssh refuses, in each block, whether it matches or not.

package sshconf

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/wow-look-at-my/go-containers/set"
)

// words are the values of the settings that take one of a few.
var values = func() map[string]set.Set[string] {
	table := map[string]set.Set[string]{}
	for names, words := range map[string]string{
		`batchmode canonicalizefallbacklocal checkhostip clearallforwardings compression enableescapecommandline
		enablesshkeysign exitonforwardfailure forkafterauthentication forwardx11 forwardx11trusted gatewayports
		gssapiauthentication gssapidelegatecredentials gssapikeyexchange gssapirenewalforcesrekey gssapitrustdns
		hashknownhosts hostbasedauthentication identitiesonly kbdinteractiveauthentication
		nohostauthenticationforlocalhost passwordauthentication permitlocalcommand proxyusefdpass stdinnull
		streamlocalbindunlink usekeychain visualhostkey`: "yes no true false",
		"addressfamily":         "any inet inet6",
		"canonicalizehostname":  "yes no true false always",
		"controlmaster":         "yes no true false auto ask autoask",
		"fingerprinthash":       "md5 sha256",
		"pubkeyauthentication":  "yes no true false unbound host-bound",
		"requesttty":            "yes no true false force auto",
		"sessiontype":           "none subsystem default",
		"stricthostkeychecking": "yes no true false ask off accept-new",
		"tcpkeepalive":          "yes no true false transport all",
		"tunnel":                "yes no true false ethernet point-to-point",
		"updatehostkeys":        "yes no true false ask",
		"verifyhostkeydns":      "yes no true false ask",
		"warnweakcrypto":        "yes no true false no-pq-kex",
	} {
		for _, name := range strings.Fields(names) {
			table[name] = set.Of(strings.Fields(words)...)
		}
	}
	return table
}()

// numbers are the settings that take a number.
var numbers = set.Of("canonicalizemaxdots", "connectionattempts", "numberofpasswordprompts", "requiredrsasize", "serveralivecountmax")

func check(keyword string, words []string) error {
	word := words[0]
	if known, ok := values[keyword]; ok && !known.Contains(strings.ToLower(word)) {
		return fmt.Errorf("%s does not take %q", keyword, word)
	}
	if numbers.Contains(keyword) {
		if _, err := number(word); err != nil {
			return fmt.Errorf("%s: %w", keyword, err)
		}
	}
	switch keyword {
	case "setenv":
		for _, entry := range words {
			if !strings.Contains(entry, "=") {
				return fmt.Errorf("SetEnv has no value for %q", entry)
			}
		}
	case "sendenv":
		if slices.ContainsFunc(words, func(name string) bool { return strings.Contains(name, "=") }) {
			return fmt.Errorf("SendEnv takes names and no values")
		}
	case "connecttimeout", "serveraliveinterval", "forwardx11timeout":
		if _, err := Seconds(word); err != nil && !strings.EqualFold(word, "none") {
			return fmt.Errorf("%s: %w", keyword, err)
		}
	}
	return nil
}

// once drops a second value for a variable of SetEnv. Any other list stays.
func once(keyword string, words []string) []string {
	if keyword != "setenv" {
		return words
	}
	seen := set.New[string]()
	return slices.DeleteFunc(slices.Clone(words), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return !seen.Add(name)
	})
}

// Seconds reads a time as ssh writes one: a number of seconds, or numbers with the units s, m, h, d and w.
func Seconds(text string) (int64, error) {
	units := map[byte]int64{'s': 1, 'm': 60, 'h': 3600, 'd': 86400, 'w': 604800}
	var total int64
	rest := strings.ToLower(text)
	for rest != "" {
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		n, err := strconv.ParseInt(rest[:end], 10, 32)
		if err != nil {
			return 0, fmt.Errorf("%q is not a time", text)
		}
		if end == len(rest) {
			return total + n, nil
		}
		unit, ok := units[rest[end]]
		if !ok {
			return 0, fmt.Errorf("%q is not a time", text)
		}
		total, rest = total+n*unit, rest[end+1:]
	}
	if text == "" {
		return 0, fmt.Errorf("an empty time")
	}
	return total, nil
}
