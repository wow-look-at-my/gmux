// git.go reads what a directory's git checkout says, from the files of the checkout. It runs no git.

package prs

import (
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Checkout is the branch a directory has checked out, and where that branch goes on GitHub.
type Checkout struct {
	// Repo is the repository on github.com as owner/name, and Branch the branch.
	Repo, Branch string
}

// maxFile is the most of one file of a checkout that is read.
const maxFile = 1 << 20

// githubHost is the host whose pull requests are read.
const githubHost = "github.com"

// Find is the checkout a directory is in. ok is false for a directory in no checkout, a checkout on no branch, and
// a branch whose remote is not on GitHub.
func Find(dir string) (Checkout, bool) {
	if dir == "" || !filepath.IsAbs(dir) {
		return Checkout{}, false
	}
	for at := filepath.Clean(dir); ; at = filepath.Dir(at) {
		if gitDir, ok := gitDirOf(at); ok {
			return read(gitDir)
		}
		if filepath.Dir(at) == at {
			return Checkout{}, false
		}
	}
}

// gitDirOf is the directory that holds the checkout's own files, when a directory is the top of a checkout. A
// worktree has a file that names it.
func gitDirOf(top string) (string, bool) {
	path := filepath.Join(top, ".git")
	info, err := os.Stat(path)
	if err != nil {
		return "", false
	}
	if info.IsDir() {
		return path, true
	}
	named, ok := strings.CutPrefix(strings.TrimSpace(readFile(path)), "gitdir:")
	if !ok {
		return "", false
	}
	return against(top, strings.TrimSpace(named)), true
}

// against is a path a file names, taken from the directory of the file when it is relative.
func against(base, path string) string {
	if filepath.IsAbs(path) {
		return filepath.Clean(path)
	}
	return filepath.Join(base, path)
}

// readFile is the start of a file, or nothing.
func readFile(path string) string {
	file, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxFile))
	if err != nil {
		return ""
	}
	return string(data)
}

// read is the checkout of a git directory.
func read(gitDir string) (Checkout, bool) {
	branch, ok := strings.CutPrefix(strings.TrimSpace(readFile(filepath.Join(gitDir, "HEAD"))), "ref: refs/heads/")
	if !ok || branch == "" {
		return Checkout{}, false
	}
	// A worktree keeps its branch, and reads the remotes from the checkout it came from.
	shared := gitDir
	if common := strings.TrimSpace(readFile(filepath.Join(gitDir, "commondir"))); common != "" {
		shared = against(gitDir, common)
	}
	sections := config(readFile(filepath.Join(shared, "config")))
	remote := sections[`branch "`+branch+`"`]["remote"]
	if remote == "" {
		remote = "origin"
	}
	repo, ok := slug(sections[`remote "`+remote+`"`]["url"])
	if !ok {
		return Checkout{}, false
	}
	return Checkout{Repo: repo, Branch: branch}, true
}

// config reads the sections of a git config file: the name of a section as the file writes it, then its keys in
// lower case.
func config(text string) map[string]map[string]string {
	sections := map[string]map[string]string{}
	name := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name = line[1 : len(line)-1]
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if sections[name] == nil {
			sections[name] = map[string]string{}
		}
		sections[name][strings.ToLower(strings.TrimSpace(key))] = strings.TrimSpace(value)
	}
	return sections
}

// slug is the owner/name of a repository on GitHub, from the address of a remote. Over ssh, over https, or as
// git writes an ssh address with a colon.
func slug(address string) (string, bool) {
	at := strings.Index(address, githubHost)
	if at < 0 {
		return "", false
	}
	// The host is the whole name of the host: not the end of another name.
	if at > 0 && !strings.ContainsRune("@/", rune(address[at-1])) {
		return "", false
	}
	rest := address[at+len(githubHost):]
	if !strings.HasPrefix(rest, ":") && !strings.HasPrefix(rest, "/") {
		return "", false
	}
	rest = strings.TrimSuffix(strings.Trim(rest[1:], "/"), ".git")
	owner, name, ok := strings.Cut(rest, "/")
	if !ok || owner == "" || name == "" || strings.Contains(name, "/") {
		return "", false
	}
	return owner + "/" + name, true
}
