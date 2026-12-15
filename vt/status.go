// status.go holds the program status protocol, a later OSC: a program says whether it works, is done, or needs
// its user. A program can keep several records, each under an id.

package vt

import (
	"encoding/base64"
	"slices"
	"strings"
)

// The states of a program status record.
const (
	StatusNone = iota
	StatusIdle
	StatusWorking
	StatusDone
	StatusBlocked
	StatusError
)

// Status is what the programs of a terminal say they do, read as one record.
type Status struct {
	State int
	// Kind is what a blocked program needs: permission, question or auth. It is empty when the program did not say.
	Kind string
	// App is the program's name, and Message its own words.
	App, Message string
}

// The limits of the protocol.
const (
	statusCode    = 7501
	maxStatusSeq  = 4096
	maxStatusRecs = 64
	maxStatusID   = 128
	maxStatusDeep = 8
	maxStatusPart = 32
	maxStatusMsg  = 2048
	maxStatusName = 192
)

var statusStates = map[string]int{
	"idle": StatusIdle, "working": StatusWorking, "done": StatusDone, "blocked": StatusBlocked, "error": StatusError,
}

// statusAnswer is what a terminal that keeps the records says when a program asks.
const statusAnswer = "\x1b]7501;?:states=idle,working,done,blocked,error:kinds=permission,question,auth"

// ProgramStatus is the record that stands for all of them.
func (s *Screen) ProgramStatus() Status { return s.status }

// OnStatus sets the function called when the program status changes.
func (s *Screen) OnStatus(fn func(Status)) { s.onStatus = fn }

// programStatus runs one status command: the question, a report, or a clear.
func (s *Screen) programStatus(data string) {
	if len(data) > maxStatusSeq {
		return
	}
	if strings.TrimSpace(data) == "?" {
		s.answer(statusAnswer + s.terminator())
		return
	}
	pairs := map[string]string{}
	for _, pair := range strings.Split(data, ":") {
		key, value, ok := strings.Cut(pair, "=")
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch {
		case !ok || !statusKey(key):
		case statusValue(value):
			pairs[key] = value
		case key == "id":
			// A record that names its place wrongly is not put in another place.
			return
		}
	}
	id, named := pairs["id"]
	if named && !statusID(id) {
		return
	}
	if pairs["state"] == "clear" {
		s.clearStatus(id, named)
		return
	}
	state, ok := statusStates[pairs["state"]]
	if !ok {
		return
	}
	record := Status{State: state}
	if kind := pairs["kind"]; state == StatusBlocked && (kind == "permission" || kind == "question" || kind == "auth") {
		record.Kind = kind
	}
	if app := pairs["app"]; statusPart(app) {
		record.App = app
	}
	message, ok := statusText(pairs["msg"], maxStatusMsg)
	if !ok {
		return
	}
	if _, ok := statusText(pairs["title"], maxStatusName); !ok {
		return
	}
	record.Message = message
	if _, known := s.statuses[id]; !known && len(s.statuses) >= maxStatusRecs {
		return
	}
	if s.statuses == nil {
		s.statuses = map[string]Status{}
	}
	s.statuses[id] = record
	s.statusChanged()
}

// clearStatus removes a record and the records under it. With no id it removes them all.
func (s *Screen) clearStatus(id string, named bool) {
	for key := range s.statuses {
		if !named || key == id || strings.HasPrefix(key, id+"/") {
			delete(s.statuses, key)
		}
	}
	s.statusChanged()
}

// endStatus drops the records of work in hand. A shell that draws its prompt has the terminal back from the
// program that worked.
func (s *Screen) endStatus() {
	for key, record := range s.statuses {
		if record.State == StatusWorking || record.State == StatusBlocked {
			delete(s.statuses, key)
		}
	}
	s.statusChanged()
}

// statusChanged reads the records as one, and tells of a change.
func (s *Screen) statusChanged() {
	ids := make([]string, 0, len(s.statuses))
	for id := range s.statuses {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	var next Status
	rank := func(record Status, root bool) int {
		switch {
		case record.State == StatusBlocked:
			return 4
		case root:
			return 3
		case record.State == StatusWorking:
			return 2
		}
		return 1
	}
	best := 0
	for _, id := range ids {
		if r := rank(s.statuses[id], id == ""); r > best {
			best, next = r, s.statuses[id]
		}
	}
	if next == s.status {
		return
	}
	s.status = next
	if s.onStatus != nil {
		s.onStatus(next)
	}
}

// statusKey reports whether a key is lower-case letters.
func statusKey(key string) bool {
	for _, r := range key {
		if r < 'a' || r > 'z' {
			return false
		}
	}
	return key != ""
}

// statusValue reports whether a value holds only the characters a value can.
func statusValue(value string) bool {
	for _, r := range value {
		if !statusRune(r) && !strings.ContainsRune(",/=", r) {
			return false
		}
	}
	return true
}

// statusRune reports whether a character can stand in a name.
func statusRune(r rune) bool {
	return r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("_.+-", r)
}

// statusPart reports whether a text is one name: an app, or one segment of an id.
func statusPart(part string) bool {
	for _, r := range part {
		if !statusRune(r) {
			return false
		}
	}
	return part != "" && len(part) <= maxStatusPart
}

// statusID reports whether an id is segments with a slash between.
func statusID(id string) bool {
	parts := strings.Split(id, "/")
	if len(id) > maxStatusID || len(parts) > maxStatusDeep {
		return false
	}
	return !slices.ContainsFunc(parts, func(part string) bool { return !statusPart(part) })
}

// statusText decodes a text a report carries in base64. ok is false for a text the report is refused for: one that
// is no base64, too long, or holds a control character.
func statusText(encoded string, limit int) (text string, ok bool) {
	raw, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(encoded, "="))
	if err != nil || len(raw) > limit {
		return "", false
	}
	text = strings.ToValidUTF8(string(raw), "")
	for _, r := range text {
		if r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0 {
			return "", false
		}
	}
	return text, true
}
