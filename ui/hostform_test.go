package ui

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/wow-look-at-my/go-tmux/hosts"
	"github.com/wow-look-at-my/go-tmux/mux"
)

// pick clicks the item of the open menu with a label.
func (r *rig) pick(label string) {
	r.t.Helper()
	labels := r.menuLabels()
	index := indexOf(labels, label)
	require.GreaterOrEqual(r.t, index, 0, "the menu has no item %q; it has %q", label, labels)
	r.clickItem(index)
}

// typed types text, a key for each letter.
func (r *rig) typed(text string) {
	r.t.Helper()
	for _, letter := range text {
		r.keys(string(letter))
	}
}

func TestTheMainMenuListsEveryHostAndWhatItCanDo(t *testing.T) {
	fake := &fakeHosts{named: map[string]hosts.Host{"web": {Name: "web"}}}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	r.clickOn(idMainMenu)
	r.pick("Hosts…")
	assert.Equal(t, []string{"web · ssh web · tmux 3.2a", "db · ssh db · tmux 3.2a", "Add a host…"}, r.menuLabels())

	// A host the user named can be forgotten, and one from the ssh config cannot.
	r.pick("db · ssh db · tmux 3.2a")
	assert.Contains(t, r.menuLabels(), "New session on db")
	assert.Contains(t, r.menuLabels(), "Settings of db…")
	assert.NotContains(t, r.menuLabels(), "Forget db")
	r.keys("esc")

	r.keys(prefixKey, "H")
	r.pick("web · ssh web · tmux 3.2a")
	r.pick("Forget web")
	_, named := fake.Entry("web")
	assert.False(t, named, "the host is forgotten")
}

func TestAHostIsNamedInTheForm(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	r.keys(prefixKey, "H")
	r.pick("Add a host…")
	require.Equal(t, "form", r.client.overlay())
	assert.Contains(t, strings.Join(r.lines(), "\n"), "a new host")

	// The keys start in the name, tab goes to the next field, and a click checks a box.
	r.typed("box")
	r.keys("tab")
	r.typed("me@example.com")
	r.keys("tab", "tab")
	r.typed("tmux -L work")
	r.clickOn("form-gmux")
	// Enter saves from a field. On a box it checks the box.
	r.clickOn("form-name")
	r.keys("enter")
	require.Equal(t, "", r.client.overlay(), "the form closed; it said %q", formFailure(r))
	saved, ok := fake.Entry("box")
	require.True(t, ok, "the host is saved")
	assert.Equal(t, hosts.Host{Name: "box", Dest: "me@example.com", Tmux: []string{"tmux", "-L", "work"}, Gmux: true}, saved)
	_, info := r.bars()
	assert.Contains(t, info, "saved the host box")
}

func TestAHostThatCannotBeSavedStaysInTheFormWithTheReason(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	r.keys(prefixKey, "H")
	r.pick("Add a host…")
	r.typed("local")
	r.clickOn("form-save")
	require.Equal(t, "form", r.client.overlay())
	assert.Contains(t, strings.Join(r.lines(), "\n"), "local names this machine")

	// Escape leaves the hosts as they were.
	r.keys("esc")
	assert.Equal(t, "", r.client.overlay())
	assert.Empty(t, fake.named)
}

func TestTheSettingsOfAHostChangeItAndItsName(t *testing.T) {
	fake := &fakeHosts{named: map[string]hosts.Host{"web": {Name: "web", Kind: "command", Via: []string{"docker", "exec", "-i", "web"}}}}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	r.keys(prefixKey, "H")
	r.pick("web · ssh web · tmux 3.2a")
	r.pick("Settings of web…")
	assert.Contains(t, strings.Join(r.lines(), "\n"), "docker exec -i web")
	r.typed("2")
	r.clickOn("form-save")
	require.Equal(t, "", r.client.overlay(), "the form closed; it said %q", formFailure(r))
	_, old := fake.Entry("web")
	assert.False(t, old, "the old name is gone")
	renamed, ok := fake.Entry("web2")
	require.True(t, ok)
	assert.Equal(t, []string{"docker", "exec", "-i", "web"}, renamed.Via)
}

func TestTheSessionMenuStartsASessionOnAHostAndEndsOne(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	r.keys(prefixKey, "s")
	r.pick("New session on…")
	r.pick("db")
	assert.Equal(t, []string{"db"}, fake.spawned)
	require.Len(t, r.mux.List(), 2)

	// The end of a session is asked about first.
	r.keys(prefixKey, "s")
	r.pick("End this session…")
	assert.Len(t, r.mux.List(), 2)
	r.pick("Keep the session")
	assert.Len(t, r.mux.List(), 2)
	r.keys(prefixKey, "s")
	r.pick("End this session…")
	r.pick("End the session and its programs")
	assert.Len(t, r.mux.List(), 1)
}

func TestTheMainMenuStopsTheServerAndCanKeepRemotePrograms(t *testing.T) {
	fake := &fakeHosts{}
	r := newRigOn(t, 100, 40, mux.Config{Hosts: fake}, fake)
	var stops []bool
	r.client.stopServer = func(keepRemote bool) { stops = append(stops, keepRemote) }
	r.clickOn(idMainMenu)
	r.pick("Stop gmux…")
	r.pick("Keep gmux running")
	assert.Empty(t, stops)
	r.clickOn(idMainMenu)
	r.pick("Stop gmux…")
	r.pick("Stop gmux, but keep the programs on other hosts")
	r.clickOn(idMainMenu)
	r.pick("Stop gmux…")
	r.pick("Stop gmux, and end every program")
	assert.Equal(t, []bool{true, false}, stops)
}

// formFailure is why the open form did not save.
func formFailure(r *rig) string {
	if r.client.form == nil {
		return ""
	}
	return r.client.form.failed
}
