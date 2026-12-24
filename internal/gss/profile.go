// profile.go holds node.

package gss

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// node is one section or one relation of a krb5.conf.
type node struct {
	name    string
	value   string
	section bool
	kids    []*node
}

// child finds a section by its name, and adds it when it is new.
func (n *node) child(name string) *node {
	for _, kid := range n.kids {
		if kid.section && kid.name == name {
			return kid
		}
	}
	kid := &node{name: name, section: true}
	n.kids = append(n.kids, kid)
	return kid
}

// values lists each value of a relation, in the order of the files.
func (n *node) values(path ...string) []string {
	var found []string
	for _, kid := range n.kids {
		switch {
		case kid.name != path[0]:
		case len(path) == 1 && !kid.section:
			found = append(found, kid.value)
		case len(path) > 1 && kid.section:
			found = append(found, kid.values(path[1:]...)...)
		}
	}
	return found
}

// first is the value that counts for a relation with one value.
func (n *node) first(path ...string) (string, bool) {
	if found := n.values(path...); len(found) > 0 {
		return found[0], true
	}
	return "", false
}

// profileReader reads krb5.conf files into one tree.
type profileReader struct {
	root  *node
	depth int
}

// includeDepth ends a file that includes itself.
const includeDepth = 16

// readProfile reads the files that exist. An earlier file wins over a later one.
func readProfile(paths []string) (*node, error) {
	r := profileReader{root: &node{section: true}}
	for _, path := range paths {
		if err := r.file(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return r.root, nil
}

func (r *profileReader) file(path string) error {
	text, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if r.depth++; r.depth > includeDepth {
		return fmt.Errorf("%s: too many nested includes", path)
	}
	defer func() { r.depth-- }()
	open := []*node{r.root}
	for i, line := range strings.Split(string(text), "\n") {
		if open, err = r.line(strings.TrimSpace(line), open); err != nil {
			return fmt.Errorf("%s line %d: %w", path, i+1, err)
		}
	}
	return nil
}

// line reads one line. The last of the open nodes takes what the line says.
func (r *profileReader) line(line string, open []*node) ([]*node, error) {
	verb, rest, _ := strings.Cut(strings.ReplaceAll(line, "\t", " "), " ")
	rest = strings.TrimSpace(rest)
	in := open[len(open)-1]
	switch {
	case line == "" || line[0] == '#' || line[0] == ';' || line == "{" || verb == "module":
		return open, nil
	case verb == "include" && filepath.IsAbs(rest):
		return open, included(r.file(rest))
	case verb == "includedir" && filepath.IsAbs(rest):
		return open, included(r.dir(rest))
	case line[0] == '[':
		name, _, ok := strings.Cut(line[1:], "]")
		if !ok || len(open) > 2 {
			return open, errors.New("a section head is out of place")
		}
		return []*node{r.root, r.root.child(name)}, nil
	case line[0] == '}':
		if len(open) < 3 {
			return open, errors.New("a brace closes nothing")
		}
		return open[:len(open)-1], nil
	}
	tag, value, ok := strings.Cut(line, "=")
	tag = strings.TrimSuffix(strings.TrimSpace(tag), "*")
	if !ok || tag == "" || len(open) < 2 {
		return open, errors.New("the line is no relation")
	}
	value = strings.TrimSpace(value)
	if value == "" || value == "{" {
		return append(open, in.child(tag)), nil
	}
	in.kids = append(in.kids, &node{name: tag, value: unquoted(value)})
	return open, nil
}

// included keeps an include of a missing file from reading as a missing krb5.conf.
func included(err error) error {
	if err == nil {
		return nil
	}
	return errors.New(err.Error())
}

// includable matches the file names that an includedir takes.
var includable = regexp.MustCompile(`^([A-Za-z0-9_-]+|[^.].*\.conf)$`)

func (r *profileReader) dir(path string) error {
	entries, err := os.ReadDir(path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !includable.MatchString(entry.Name()) {
			continue
		}
		if err := r.file(filepath.Join(path, entry.Name())); err != nil {
			return err
		}
	}
	return nil
}

var escapes = strings.NewReplacer(`\n`, "\n", `\t`, "\t", `\b`, "\b", `\\`, `\`, `\"`, `"`)

func unquoted(value string) string {
	if value[0] != '"' {
		return value
	}
	return escapes.Replace(strings.TrimSuffix(value[1:], `"`))
}
