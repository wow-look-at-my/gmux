// change.go opens and ends one forward while the others go on.

package forward

import (
	"errors"
	"slices"
)

// ErrNotOpen is the error of a forward that is not there.
var ErrNotOpen = errors.New("port not forwarded")

// hear takes the channels that the host opens for some rules. The type is
// taken for local forwards too: its end is how they learn that the connection
// is over.
func (f *Forwards) hear(rules ...Rule) error {
	kinds := []string{"forwarded-tcpip"}
	if slices.ContainsFunc(rules, func(r Rule) bool { return r.remote() && r.ListenPath != "" }) {
		kinds = append(kinds, "forwarded-streamlocal@openssh.com")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, kind := range kinds {
		if f.kinds[kind] {
			continue
		}
		opens := f.client.HandleChannelOpen(kind)
		if opens == nil {
			return errors.New("the connection has its forwards already")
		}
		f.kinds[kind] = true
		f.work.Go(func() { f.answer(opens) })
	}
	return nil
}

// Add opens one more forward. One that is open already stays as it is. The rule it gives has the port of the host.
func (f *Forwards) Add(rule Rule) (Rule, error) {
	if slices.Contains(f.Bound(), rule) {
		return rule, nil
	}
	if err := f.hear(rule); err != nil {
		return rule, err
	}
	if rule.remote() {
		return f.ask(rule)
	}
	return f.listen(rule)
}

// Cancel ends one forward. Its connections stay.
func (f *Forwards) Cancel(rule Rule) error {
	f.mu.Lock()
	at := slices.Index(f.bound, rule)
	if at < 0 {
		f.mu.Unlock()
		return ErrNotOpen
	}
	f.bound = slices.Delete(f.bound, at, at+1)
	listeners := f.listeners[rule]
	delete(f.listeners, rule)
	f.mu.Unlock()
	for _, listener := range listeners {
		listener.Close()
	}
	if rule.remote() {
		return f.cancel(rule)
	}
	return nil
}

// cancel has the host end a remote forward.
func (f *Forwards) cancel(rule Rule) error {
	kind := "cancel-tcpip-forward"
	if rule.ListenPath != "" {
		kind = "cancel-streamlocal-forward@openssh.com"
	}
	_, _, err := f.client.SendRequest(kind, true, spot(rule))
	return err
}
