// Package sshhelper has the helper programs of OpenSSH sign with a security key, a smart card or a host key.

package sshhelper

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// The names of the helpers.
const (
	securityKeyHelper = "ssh-sk-helper"
	pkcs11Helper      = "ssh-pkcs11-helper"
	keysignHelper     = "ssh-keysign"
)

// helperVariables has the environment variable ssh reads for a helper. ssh reads none for ssh-keysign.
var helperVariables = map[string]string{
	securityKeyHelper: "SSH_SK_HELPER",
	pkcs11Helper:      "SSH_PKCS11_HELPER",
}

// helperDirs are the directories the packages of OpenSSH put the helpers in.
var helperDirs = []string{
	"/usr/lib/openssh",
	"/usr/libexec/openssh",
	"/usr/libexec",
	"/usr/lib/ssh",
	"/opt/homebrew/opt/openssh/libexec",
	"/usr/local/opt/openssh/libexec",
}

// Find returns the path of a helper. The variable ssh reads for it goes before the directories of OpenSSH.
func Find(name string) (string, error) { return findIn(name, helperDirs) }

// findIn is Find with the directories to look in.
func findIn(name string, dirs []string) (string, error) {
	if variable := helperVariables[name]; variable != "" {
		if said := os.Getenv(variable); said != "" {
			path, err := exec.LookPath(said)
			if err != nil {
				return "", fmt.Errorf("the %s that %s names: %w", name, variable, err)
			}
			return path, nil
		}
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
	}
	return "", fmt.Errorf("no %s on this machine: looked in %s", name, strings.Join(dirs, ", "))
}

// located is the path the caller gave, else what Find returns.
func located(given, name string) (string, error) {
	if given != "" {
		return given, nil
	}
	return Find(name)
}
