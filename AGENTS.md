# gmux

A terminal multiplexer whose panes run on this machine or on other hosts, where tmux keeps them alive between connections. The binary is `gmux` (`cmd/gmux`). The interface is tml. The host readings are simple-stats-api's sources run in-process.

## Build and test

```bash
go-toolchain
```

It tidies, vets, runs the Go tests with coverage, builds `build/gmux` and runs `dats/*.dats` against it. Never run a bare `go` command. Never pipe or redirect its output.

## Processes

- The **server** owns the sessions, the ptys and the links to other hosts. A client starts it on demand (`client.Start`), through `/bin/sh`, in a session of its own. It saves the sessions with remote panes, and restores them when it starts.
- A **client** connects to the server's unix socket and passes its terminal's file descriptors over it. The server then runs a `tml.Program` straight on that terminal. The client only waits, and reports a resize.
- They share the `mux.Mux`.

## Packages

- `vt/` — the terminal emulator: parser, grid, scrollback, modes, pictures. Not goroutine-safe: the pane locks.
- `pty/` — open a pty, start a program on it, resize it, read the foreground process.
- `link/` — one transport to one host: its process, its console pty, the state machine, failure classes, fixed retry.
- `sshconf/` — reads the ssh config of the user as ssh itself does. `sshc/` — the ssh client: connect, host keys, sign-in, sessions. The ssh protocol under it is `golang.org/x/crypto/ssh`, from the fork `go-crypto` that the `replace` line in go.mod names. A change of the protocol goes there.
- `tmuxctl/` — tmux control mode: reply blocks, quoting, keys, layout strings, resync.
- `hosts/` — the host registry, the manager that is `mux.Hosts`, the keeper link of each host, mirrors, save and use. `hosts/sh/` holds the shell scripts of a host with no gmux and no tmux.
- `layout/` — the split tree of one window and its geometry. Pure.
- `keys/` — tml input values back into the bytes a program reads.
- `mux/` — sessions, windows, panes. `Mux.mu` guards the structure and each `Pane` guards its screen. Take `Mux.mu` first.
- `stats/` — the host readings as the bar writes them.
- `prs/` — the pull request of the branch a directory checked out. This covers the files of the checkout, one question to GitHub through `gh`, the answers it keeps.
- `ui/` — one attached client: `assets/screen.tml`, the pane widget, keys, pointer, menus.
- `server/` — the socket protocol, the requests, the attach, the state file, and the control-mode server a gmux on another host keeps programs through.
- `client/` — find or start the server, hand the terminal over.
- `terminfo/` — a pane's `TERM` and the richer copy of its entry that local programs read through `TERMINFO`.
- `cli/` — cobra commands, one self-registering command per file. A command is `gmux <group> <verb>`. A file is named `<group>_<verb>.go`.
- `internal/hostfile/` — `known_hosts` files, and the fingerprint and the picture of a key. `internal/krl/` — lists of revoked keys. `internal/names/` — the addresses of a host, and its key fingerprints in the DNS.
- `internal/forward/` — the ports, X11 and the tunnel of an ssh config. `internal/sshhelper/` — security keys, PKCS#11 tokens and `ssh-keysign`.
- `internal/sshmux/` — the protocol of the control masters of OpenSSH: sessions on one, and a master for `ssh`.
- `internal/ttytest/` — a pty as a client's terminal, read back through `vt`, for tests.
- `internal/tmuxtest/`, `internal/sshtest/` — a tmux server on a private socket, and a loopback sshd, for tests.

design/top-bar/README.md — the design canvas for the bars, and the model that was picked. The design sessions on the first row, tabs on the second.

skills/server-shield/SKILL.md — what ends the server with all its sessions on Linux, what systemd-oomd picks, the root helper and its contract.

skills/remote-hosts/SKILL.md — remote panes. The keeper session, the link, resync, ssh masters, save and restore, mirrors, and the tmux facts the code relies on.

## Invariants

- A watcher given to `Mux.Watch` must not block and must not call back into the multiplexer.
- `mux` imports no host code: a remote program is a `Backend` from `mux.Hosts`. Lock order: `Mux.mu`, a pane, a host, a remote program. A backend calls its `Sink` with none of its own locks held.
- gmux installs nothing on a remote host. It sets options only on its own session and windows, and a mirror sets none on the user's session. Only a host with no gmux and no tmux gets files. They hold the output of each program that script keeps there. They are in a directory of the user, and they go when the program is over (`hosts/sh/`).
- Never send `refresh-client -A '%P:off'`: it crashes tmux. A resync pauses and continues the pane.
- A test that drives tmux or sshd fails when the binary is missing. It never skips.
- A pane's input goes through its queue (`Pane.Input`). Nothing writes to a pty while it holds a lock.
- One call of `Pane.Input` is one write to the program, and one command to a host (`tmuxctl.Keys`). A program reads an escape that comes apart from its sequence as the escape key.
- Pane output asks for at most one frame per `ui.minFrame`. Input asks at once.
- A change that is not this client's own input waits `ui.settleTime` (`ui/steady.go`). `Client.changed` asks for one frame for all of them. `Client.steady` holds the name and the mark of each tab and cell. The client's own input shows everything at once.
- tml reports the pointer only for widgets. A clickable piece of a bar is a `<Hit>` around its content.
- The group row is the first row of the screen, the window row the second, and the information row the last (`ui.topRows`, `ui.bottomRows`). A host with more than one session has the session row between the group row and the window row. A pane's rows count from the top of the window area, so `Client.mouse` moves a pointer event up by `Client.top` before it reaches a pane.
- The group row has one cell for each host. This machine is a host named `local`. A session is of the host it mirrors, or of the host all its programs run on, and else of this machine (`mux.SessionInfo.On`). The sessions of a host share its cell, at the place of the first. The session row has a tab for each of them. The cell shows the one this client showed last.
- A right click on the empty group row, or on the cell that makes a session, opens the menu of the row (`Client.rowMenu`). This covers a new session, and a line to connect to each host. A right click on the cell of a host other than this machine opens that host's menu, on screen or not (`Client.cellMenu`). A right click on a tab of the session row opens that session's menu (`Client.groupMenu`).
- One connection reaches a gmux on another host: its keeper's. Each mirror of a session of that gmux is a channel of it, inside its one zstd stream (`hosts/ride.go`, `server/control_channel.go`). A tmux there is tmux as it is: each mirror of a tmux session has a control client of its own. gmux starts. It installs nothing on a host to carry mirrors.
- A host is connected whole. `Manager.Disconnect` drops every link to it and closes each session that mirrors one of its sessions. A session of this server stays, with its programs on the host. Enter in a pane of a stopped link starts every link to its host (`link.Options.Resume`).
- A session that mirrors a session of a host closes alone (`Client.endItems`, `OpKillSession`). It only stops showing: the session keeps running on the host. The host stays connected. It stays closed while the host keeps the session, until a connect asks for the host again.
- Its mark knows the session of this server on a tmux host, and its anchor window by a mark of its own (`keeperMark`, `innerMark` in `hosts/auto.go`). No name makes a session gmux's. The tag of its window finds a program. The keeper makes its session on a tmux socket of this server alone (`hosts/sh/tmux.sh`). Only a session with the mark of this server is ever taken away (`unanchor`).
- A mirror shows each window of the user's one time. It leaves out a window that is gmux's own, and a window whose program a pane of this server holds (`structure`, `Manager.holder`). A session with no other window is not listed (`tmuxNames`).
- A mirror follows its session through a rename on the host (`host.renamed`). A gmux host says the new name as tmux does (`mirrorWatch`). A mirror whose host no longer has the session ends (`host.vanished`). A client that a `switch-client` on the host moved attaches to its own session again (`host.movedAway`).
- A mirror says a size to tmux only while a client here shows it. A session nobody looks at here keeps the size it has on its host. A client that comes back to it says its size again (`Mux.Detach`).
- No client of gmux stays on a host behind a lost connection. A keeper attaches to its own session with `-d`. Keepers of this server in one session, such as multiple names of one machine, leave `-d` out (`Manager.lone`). A gmux server ends a control client that sends nothing (`controlIdle`).
- The keeper makes and marks its session in one tmux command (`fresh` in `hosts/sh/tmux.sh`). A `tmux.conf` that ends what has no client ends neither that session nor a tmux server of this server alone.
- A session with no mark of this server is the user's (`host.shared`). gmux sets no option on it and adopts nothing from it. The keeper is in one only for a program a pane holds.
- gmux reaches a host with an ssh client of its own (`sshc/`, `link/native.go`). The ssh program stands in only where the config needs it (`sshc.Program`). The log says why. The program then rides a control master gmux owns, or none (`link.Transport`). A master of the config of the user carries gmux only for a host with `Share` (`sshc/usermaster.go`), and gmux never asks one to end. It opens the port forwards of that config only for a host with `Forwards`.
- A question that comes every few seconds starts no program: a start can cost far more than the answer. The kernel answers about a process inside this one (`pty/describe.go`). A command on a connected host is a session on the connection there is (`link/native.go`, `link/ride.go`). A host with no link that refuses a look is left alone for `missedLooks` intervals (`server/follow.go`).
- A connection whose host sends nothing for `beatLimit` ends. ssh ends one too, by its keepalive (`link.AliveEvery`, `link.AliveMisses`). Both limits are several seconds, and so is `link.ConnectWait`: a busy host answers late. The shortest limit is the one that drops it. Its link starts again after `link.DefaultRetry`. A host gets one sign-in that fails in each interval, however many links wait (`link.Paced`).
- The time of a connection is the time since the process started (`sinceStart`), which a sleep or a new wall clock does not move. A mirror on a channel hears with the connection that carries it (`host.lastHeard`).
- A program with a connection of its own ends only with that connection. A keeper that goes silent ends none (`raw.lost`).
- A host that the user's ssh config reaches through a jump host or a proxy command gets the longer `link.ProxyWait`. For its connect (`sshConfig`, `link.Config`). A `ConnectTimeout` of that config comes first. ssh counts the sign-in at the jump host as part of the connect.
- For a host the ssh program reaches, only a try that connects asks ssh what its config says (`link.Transport.Probe`, `Manager.configNow`). `Manager.mastered` runs no program: its caller can hold the locks of the multiplexer. An answer stands for `configFresh`.
- The keeper looks for the session of each program a pane holds, and of each one that is to end (`host.startedKeys`).
- Each try makes the directory of the master's socket (`link.Transport.Ready`).
- `gmux server control` brings a server of an older release up to its own, with every session kept (`renew` in `cli/server_control.go`). The line of a host runs the newest gmux that the host has (`gmuxBin`). gmux copies no program to a host.
- The bars never give a click to a pane's program. The menu of the group row (`Client.mainMenu`) has the pane's menu under its "Pane" line, for a program that takes the pointer.
- A menu is a tree of `tml.MenuItem`, shown by a `tml.Cascade`. The main menu has one line for each thing: the window, the pane, the session, the stopped panes, the hosts, the server. What acts on a thing is in the submenu of its line, not beside the line. An action that ends something is a step away, in a submenu.
- A line that opens a submenu ends in no `…`. A line that asks for more in a prompt or a form ends in `…`.
- A menu of fixed items fits a short terminal when it is at its longest, and so does each submenu. `ui/menufit_test.go` holds that down, on the classic terminal size. An item that does not fit goes one level down, not on the end. A menu of a list, such as the hosts, can have more items than rows. The `tml.Cascade` then shows them from a first item on: the keys keep the marked item in view. The wheel moves the list (`ui/menuscroll_test.go`).
- A colour is a `<Color>` of `ui/assets/theme.tml` with a `for` that says what it is used for. Nothing else names a colour: the pane widget reads its own from `View.Theme()`.
- Every cell of a bar has a `tooltip`.
- A reading on the information row keeps its width while its value changes (`stats.Fixed`).
- A cell of the information row has a column of its own: in `infoColumns` of `screen.tml`, in the columns `Client.Props` writes, and in `collapse`.
- Only `prs.Tracker` asks GitHub about pull requests: one question for every checkout that is due, while a client looks or a listing asks (`Server.watchPRs`). `Tracker.Watch` never waits for the answer. No test asks GitHub: a test server sets `NoPRs`, and `dats/with-socket.sh` sets `GMUX_PRS=off`.
- What a client says goes to its log (`Client.say`, `ui/said.go`). The last line stays in its cell of the information row. A click lists the log, the newest first, and a key that types filters the list.
- The detail view of the host (`ui/statsbox.go`) is not an overlay: the keys stay with the pane.
- A pointer move inside one element asks tml for no frame. A move that changes what the element draws sends `frameMsg`.
- A control tml has is tml's: the menu is its `<Menu>`, and a pane's scrollbar is its `widget.Scrollbar`. A missing one is added there, not built here.
- A pane's terminal is narrower than the pane by `ui.Gutter`, the column of its scrollbar. The server sets `mux.Config.Gutter`.
- A pane can show in several windows (`mux/share.go`). `Pane.windows` lists them, its own first, and is replaced under `Mux.mu`, not changed in place: the pane's goroutines read it with no lock. Code that reads `Pane.window` holds `Mux.mu`.
- A node of the layout tree is a pane, a split, or a set of tabs (`layout/tree.go`). A tab is any node, so tabs nest to any depth. A tab that holds more than a pane is a group, and its id is below zero (`layout.Group`). `Tree.Panes` is the panes on screen. `Tree.All` has the panes behind a tab too.
- A set of tabs keeps `mux.Config.TabRows` rows over its place (`layout.Frame.Bars`). A pane's rect has no row of tabs in it. `Frame.Behind` sizes the panes behind a tab. The server sets the rows from `ui.TabRows`. A mirror takes the rows its host reports, and a mirror of tmux has none.
- A split of a pane that is one tab of several stays inside that tab (`Tree.Split`). A tab moved to a side of a tab of its own row leaves the row, and goes beside all of it (`Tree.MoveSplit`).
- A tab closes whole: `Mux.KillTab` ends the program of each pane of a group. The close cell asks first about all of them (`Mux.TabRunning`).
- A window with a group says its whole layout to a gmux on another host, as JSON (`tmuxctl.TreeVar`, `mux.MirrorWindow.Tree`). A group keeps its id across the link, and `new-tab` and `move-tab` name it by its key (`tmuxctl.GroupKey`). An older gmux gets the rows whose tabs are all panes (`Window.savedStacks`).
- A gmux lists and shows only its own sessions to another gmux, not a mirror. A server mirrors no session of itself: it knows its own process by `hosts.Options.ID`. `cli/mirror_loop_test.go` holds down pairs, rings and a server alone.
- A gmux host from before `session list --names` is asked for its plain listing (`hosts.gmuxNames`).
- A pane's row of tabs is tml elements on a layer over the window (`ui/panetabs.go`, `PaneBar` in `screen.tml`). The pane widget draws the terminal under it. The window row always shows a tab for each window. The cell that adds one.- A tab moves with `Mux.MoveTab`: among the tabs of a place. Otherwise, the cell moves to a side of a pane as a place of its own. A gmux on another host gets the move as `move-tab` (`tmuxctl/tabs.go`).
- A floating pane is in `Window.panes` and `Window.floats`, not in the tree. A window keeps one tiled pane. A mirror has them only when its host is a gmux (`mux.Mirror.Floats`).
- A tab or a cell of the group row that asks for the user flashes: `Client.records` gives it its `.lit` look on every other `tickMsg`.
- Output and a bell that no client sees mark their pane and window (`Pane.looked`). A session that no client shows is out of sight as a whole (`Session.watched`). Output that answers a new size, such as a prompt drawn again, marks nothing (`redrawGrace`). A mark goes up to every cell that holds it: a session's cell, a host's cell, a `+N …` cell (`ui/attention.go`). A bell rings every client's terminal one time.
- A pane has a status (`mux/status.go`): what its program said last. A program says it through its terminal (`vt/status.go`, OSC 7501), with `gmux pane state`, or by its progress reports. A status that was said stands until the program says another, its user answers (`Mux.Answered`). The program goes quiet past a limit, or another program has the terminal (`Pane.settle`, from `Mux.Refresh`).
- The queue (`Mux.Queue`) is the panes of every session that wait or ask, and the panes that rang out of sight. A pane that asks is first, then the longest wait. A snoozed pane is out of it. The alert cell counts it and `ctrl+b a` goes through it (`ui/attention.go`). `ui/waiting.go` has the rest of its keys and its menu.
- A pane's goroutine reads no clock. Output sets `Pane.drew` and a bell sets `Pane.belled`: `Pane.settle` gives each its time.
- An element id in `screen.tml` is unique in the frame. A duplicate fails the frame, and that ends the program.
- The cli keeps flags in package variables. A cli test calls `t.Serial`.
- The menus do everything a command does to a session, a window, a pane, a host or the server. `cli/menus_test.go` lists each command with its menu item, and fails on a command with no line.
- The host form (`ui/hostform.go`) names a host and changes one. The id of each element in it starts with `form`.
- `Client.sync` (`ui/outer.go`) runs after every message. It is the one place that tells the outer terminal of a change: title, directory, progress, key reports, focus.
- What the outer terminal reports goes to the multiplexer (`mux/terminal.go`), and every pane answers from it. A fact nobody reported gets no answer.
- A pane's keys take the form its program asked for (`keys.Encode`). The outer terminal is asked for those reports and no more (`keys.Outer`).
- A key with no prefix is an entry of `ui.direct`. `gmux ghostty config` prints that same list.
- A mark of a shell is on the cell that was printed after it (`vt.Cell.Mark`). It moves with the text.
- A pane's `TERM` is one every host has (`vt.Name`). What a pane can do past it is told on this machine only, through `TERMINFO`. Nothing about the terminal is written on another host.
- A picture in a pane is cells (`vt/graphics.go`): each cell names its picture and its place, so a picture scrolls and goes with the text. A program's own placeholder cells are read the same way (`vt.Screen.PictureAt`).
- A screen speaks the graphics protocol only while its terminal is known to show pictures (`mux.SetPictures`). On any other terminal a program gets no answer, and draws what it draws there.
- `Client.sync` sends the terminal each picture its panes show, one time (`ui/pictures.go`). The pane's widget draws placeholder cells and never a picture's bytes.
- A program on another host names no file this server reads: only a local pane reads a picture from a file (`mux.readPicture`).
- A screen draws no frame of an animation. It keeps each step as the program sent it (`vt/animation.go`), and `Client.sync` hands the steps to the terminal for the terminal's own picture.
- The log of a server is `client.LogPath`, which is also its stderr. `cli/server_log.go` cuts it in place at `logLimit`.
- A colour a program sets is its pane's (`vt/palette.go`). The pane's widget draws it as a true colour, and the palette of the terminal around gmux stays as it is.
- Only a terminal says what the clipboard holds. A program's question waits in its pane (`mux/clipboard.go`). Every client asks its terminal (`ui/clipboard.go`). The first answer is the program's. gmux never answers from what it copied itself.
- A session fits the smallest client that counts (`Mux.fit`). A client stops counting when it is `Config.Idle` behind the newest input of the session, or after a `Mux.Claim` by another client. A client reports input with `Mux.Input`. No timer runs: only input or an attach changes who counts.
- The cell of the host on screen is `session`, and the cell of another host is `group-ID`, with the id of its first session (`ui/groups.go`). A tab of the session row is `host-tab-ID`. The window row has the windows of the session on screen only. A client whose session ends moves to another, and ends with the last.
- While a tab is held, the cell of each host and the tab of each session that takes it is `chip.group.target`. The one under the pointer is `chip.group.drop` (`Client.dropGroup`). A session that keeps its panes takes none (`mux.SessionInfo.Held`), and stays plain. The mode cell of the information row names where the tab goes.
- The group row is in the order of `Mux.sessions`, and `Mux.List` keeps it. `Mux.MoveSession` changes it. A drag of a cell (`Client.movingGroup`) and the menu of a cell move a host with all its sessions. The session menu moves one session among those of its host (`Client.stepSession`). The order is saved (`State.Order`). A session that comes back later, such as a mirror, takes its place by that order (`Mux.addSession`).
- A window is a tab of the window row. Its tab dropped on a pane makes it a tab or a split there, and on a session moves it there (`Mux.NestWindow`, `Mux.SendWindow` in `mux/nest.go`). A window goes whole, with its splits and its own tabs, as one tab or one side of a split. A tab dropped on the bars is a window again. A group comes out whole (`Mux.Unnest`).
- The server asks Linux's out-of-memory killer to pass it over (`pty.Shield`, from `gmux server run`), and `pty.Start` gives each program of a pane. A score above the server's. Once the killer never takes the server, a pane's program has the ordinary score. The server starts every other program through `pty/oom.go`, so no program takes the score that is never taken (`pty/begin_test.go`). Only root gives the score that is never taken. `gmux server shield` installs a helper of root (`cli/shield.sh`) with a sudo rule. A server runs it with `sudo -n` when it starts (`shieldSelf`). A server never runs sudo on a machine with no helper. The package installs the helper for every user (`gmux server shield --system`). Else the first attach from a terminal asks for it one time (`offerShield`), and `GMUX_SHIELD=off` stops that. The main menu runs the command in a window while it has something to do (`Server.shield`, `ui.shieldLabel`).
- The helper also moves the server and the programs of its panes to the root control group, where systemd-oomd picks nothing. No unit holds them. gmux reads the `does=` line of the helper and never compares its text. A later gmux uses the helper that is there (`shieldMoves`).
- With no helper, the server keeps to `gmux-server`. A group with no memory figures in a scope of its own (`pty.OwnGroup`). systemd-oomd picks no such group. The programs of the panes are in it too. A client starts the server in that scope with `systemd-run --user` (`client.scoped`). A server in the group of another program asks systemd for one (`pty.startScope`).
- While something can still end the server with its whole group, the group row has the cell `risk` (`pty.Stand`, `Client.riskChip`). A click runs `gmux server shield`. A gmux on another host says its own risk over its link. The cell then names that host (`hosts.Manager.Risks`, `Client.shieldHost`).
- An upgrade is an exec in the server's own process (`server/upgrade.go`, `mux/handoff.go`), through `/bin/sh` as every start of gmux is. The panes' programs stay its children, and the next server adopts their terminals by descriptor and process id. A pane keeps its id.
- The handoff file is beside the socket, mode 0600. The next server reads only a regular file of its own user. `HandoffEnv` is unset before any program starts.
- `localBackend.freeze` keeps output from the screen once the screen is copied. That output crosses an upgrade as `SavedPane.Late`. The reader stops where the host can interrupt a read. Where it cannot, output read in the last moment before the exec is lost.
- The server follows each host the user has a connection to (`server/follow.go`). Such a host has a link that is up, or an ssh command in the foreground of a local pane reaches it (`mux.Jobs`, `hosts.FromSSH`). At a fixed interval `Manager.Follow` shows each session the host did not have at the last look. A session the user closed stays closed while the host keeps it. A host whose link dropped and tries again keeps what it had (`Manager.Linked`).
- `Hosts.MirrorAll` shows each session of a host that no session shows yet, of its gmux and of its tmux. "Connect to a host…" and `gmux host mirror` call it. "Connect to a host…" always ends on the host. With nothing new to show it goes to a session that is on the host, or starts one there (`Client.mirrored`).
- A host with no `Gmux` and no `Tmux` in its entry picks for itself (`hosts/auto.go`). One `sh -c` line on the host runs its gmux, else its tmux. A program that is there and does not start counts as not there, and the line goes on to the next. The host also goes on past a keeper that started and ended with no answer more than once in a row (`host.passBy`). It does that only before any of its programs starts. The screen never asks which a host has. On a host with a gmux, no failure of its tmux hides a session of that gmux or keeps a pane from it (`gmuxHere`, `host.inGmux`).
- Consider a mirror of such a host. That mirror asks its gmux first (`autoMirror`). tmux shows the session only when the gmux does not list it and tmux holds it. A session that neither holds is the gmux's to answer for, in its own words. tmux answers only for a host with no gmux.
- A host with neither still runs programs (`hosts/bare.go`). With `script`, each program has a holder that outlives the connection. A link of its own reads the output from the offset this server has (`hosts/kept.go`). With no `script`, the program runs on the terminal of a connection of its own, and ends with it (`hosts/raw.go`). The scripts of such a host are files in `hosts/sh/`, joined into one line.
- The sessions menu lists the sessions of each host that is up after the local ones (`ui/remote.go`). It draws from a cache and never waits: an answer from a host draws the open menu again. A session a mirror shows is listed once, with `@host`.
- A pane target is a session, `SESSION:WINDOW` or `%PANE` (`Mux.FindPane`). `pane send` and `pane capture` take one. `pane list` prints both forms, and `--json` on it and on `session list` is the form a script reads.
- `pane wait` answers with the first bell or notification after it starts (`server/panes.go`). A pane counts its bells (`PaneLine.Bells`), for a script that must not miss one between a pair of waits.
- A close from the screen that ends something asks first (`Client.askToClose`, from `mux.Running`). A command asks nothing.

## Tests

- Go tests start real shells on real ptys. `ui` tests drive a `Client` with no terminal and read frames back.
- Tests that drive tmux run against the tmux on `PATH` and each binary in `GMUX_TEST_TMUX`. CI builds tmux 3.0a, 3.2a and 3.8 for it.
- `client` and `cli` tests attach through `internal/ttytest`.
- `dats/cli.dats` is the command-line contract. Each test gets a server of its own through `dats/with-socket.sh`, whose `tmuxhost` registers a host on a private tmux server.
