// control_keeps.go holds what the server knows of the sessions control clients made.

package server

import "sync"

// keeps is what the server knows of the sessions control clients made: their tags, by session id.
type keeps struct {
	mu   sync.Mutex
	tags map[int]string
}

func (k *keeps) set(id int, tag string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.tags == nil {
		k.tags = map[int]string{}
	}
	k.tags[id] = tag
}

func (k *keeps) tag(id int) (string, bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	tag, ok := k.tags[id]
	return tag, ok
}

// forget drops a session that ended, and reports whether a control client made it.
func (k *keeps) forget(id int) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	_, ok := k.tags[id]
	delete(k.tags, id)
	return ok
}
