// edit.go changes the hosts the user named, for a client that has no command line.

package hosts

import (
	"errors"
	"fmt"
)

// Entry is a host as the user named it. ok is false for a name nobody registered.
func (m *Manager) Entry(name string) (h Host, ok bool) {
	reg, err := m.o.Registry()
	if err != nil {
		return Host{}, false
	}
	for _, h := range reg.Hosts {
		if h.Name == name {
			return h, true
		}
	}
	return Host{}, false
}

// Put names a host, or replaces the host of that name. A host this server already reached keeps the way it was
// reached until the server starts again.
func (m *Manager) Put(h Host) error {
	if err := h.Check(); err != nil {
		return err
	}
	return m.change(func(reg *Registry) error {
		reg.Put(h)
		return nil
	})
}

// Forget takes a host out of the hosts the user named. Its programs keep running there.
func (m *Manager) Forget(name string) error {
	return m.change(func(reg *Registry) error {
		if !reg.Remove(name) {
			return fmt.Errorf("no host is named %s", name)
		}
		return nil
	})
}

// change reads the hosts, changes them and writes them back.
func (m *Manager) change(edit func(*Registry) error) error {
	if m.o.Save == nil {
		return errors.New("this server keeps no file of hosts")
	}
	m.editMu.Lock()
	defer m.editMu.Unlock()
	reg, err := m.o.Registry()
	if err != nil {
		return err
	}
	if err := edit(&reg); err != nil {
		return err
	}
	return m.o.Save(reg)
}
