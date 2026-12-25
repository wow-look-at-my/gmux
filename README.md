# gmux

A terminal multiplexer in Go, in the spirit of tmux. Sessions run on a server and outlive the terminal. Windows split into panes. The window row at the top and the information row at the bottom take the mouse, and show what the host does.

The interface is [tml](https://github.com/wow-look-at-my/tml). The host readings come from [simple-stats-api](https://github.com/wow-look-at-my/simple-stats-api), run inside the server.

## Use

```bash
gmux                      # start a session and attach: it takes the directory's name
gmux session new -s work      # start a session with a name of your own
gmux session attach -t work   # attach to a session that runs
gmux session list             # list the sessions
gmux session rename -t work job
gmux session kill -t job
gmux server kill              # end the server and every session
gmux server upgrade           # run the gmux you just installed, and keep every session
gmux server shield            # Linux: make the out-of-memory killer never take the server, now and at every start
gmux version
```

The commands are in groups. A group with no command after it lists its commands.

A new gmux takes over without ending anything. After `brew upgrade gmux`, run `gmux server upgrade`, or just attach: an attach from another release upgrades the server first. Programs, screens and history stay, and an attached terminal blinks and comes back. The server you upgrade from must already have this command.

`ctrl+b` is the prefix, as in tmux. `ctrl+b ?` lists every key. The common ones:

| Key | Does |
| --- | --- |
| `c` `n` `p` `1`-`9` | new tab, next tab, previous, by number |
| `C` `N` `P` | new tab inside the pane, next of those, previous |
| `%` `"` | split right, split down |
| arrows | focus the pane on that side |
| `z` `x` | zoom the pane, close the pane |
| `f` `F` | float a new pane, float or tile the pane in focus |
| `!` `m` | move the pane to a new window, or to any window of any session |
| `L` | show the pane in another window or session too |
| `b` `B` | type into this pane with the others you add, stop typing into many |
| `a` `q` `Q` | next stopped pane, this pane to the back of that list, this pane off it |
| `[` | scroll back |
| `d` | detach |

## The bars

A couple of rows are at the top of the screen. The first holds the menu, a cell for each session, and the cells that act on your view. The second holds a tab for each window of the session you are in. The information row is at the bottom. It holds the working directory, the pull request of its branch, the running program, the pane size, the host's load and the clock. It also keeps the last thing gmux said.

Click that line for the log: the newest line is first. The wheel moves the list, and what you type filters it.

Each pane has its own row of tabs. A tab is one program, and the pane shows one of its tabs at a time.

```text
 ≡  work  notes  deploy @web  +                                □  ─
 1:vim ×  2:sh ×  3:logs ×  +
```

- A click on a session's cell shows that session, and `+` after the cells makes one. The wheel over the row turns through the sessions.
- Drag a session's cell along the row to move it. A second click on it renames the session. The held cell lights, and so does the place it takes. "Move this session" in the session menu does it from the keys. The order is kept across an upgrade and a restart.
- `+` after the tabs adds a tab, which is a window. `×` on a tab closes it.
- A pane has no tabs of its own until you nest some. Drag a tab onto the middle of a pane: it becomes a tab of that pane. The pane gets a row for its tabs. Drag it to the left, right, top or bottom of a pane. It takes that half as a pane of its own. The cells it takes are marked while you hold it.
- Drag a pane's tab up to the tab row to make it a window again, or onto a session's cell to move it there. A window's tab moves to another session the same way.
- While you hold a tab, the cell of each session it can go to lights up. The one under the pointer takes the colour of the held tab. The last row names it.
- A window moves whole, with its splits and its own tabs. Nested in a pane it is one tab there, with the count of its panes after its name. Its own rows of tabs show inside it, so tabs nest as deep as you like.
- A split divides the pane you are in. In a tab it stays inside that tab. The tab then holds both panes. `×` on such a tab closes all of its panes, and asks first when something runs in one.

- `≡` opens the menu. It has one line each for the window, the pane, the session, the hosts and gmux itself. A line with `>` opens a submenu beside it when the pointer is on it. "Pane" holds split, float, zoom, move, scroll back, copy, paste and close. The bars keep their clicks. The menu works when the program in a pane takes the mouse for itself.
- In a menu, the arrow keys move, right opens a submenu, left closes it, and enter runs a line.
- A bell or a notification you did not see marks its tab red with `!`. The red mark flashes. New output marks it orange with `#`. The mark goes up to the session's cell, the cell of its host, and any `+N …` cell that hides it. `! N` on the first row counts the stopped panes and the panes that rang. Click it or press `ctrl+b a` to go to the next one. "Stopped panes" in the menu lists them.
- `─` detaches: gmux leaves the terminal, and the session and its programs keep running until `gmux session attach`.
- A session attached from several terminals fits the smallest of them. A terminal with no keys or clicks for a couple of minutes longer than another stops counting, until you type in it again. `ctrl+b D`, or "Size to this terminal" in the session's menu, fits the session to your terminal now. Set `GMUX_IDLE` before the server starts to change the time, for example `GMUX_IDLE=10m`. `GMUX_IDLE=0` always fits the smallest terminal.
- `□` zooms the pane in focus to the whole window, and `❐` brings the other panes back. The cell shows only when the window has more than one pane.
- Rest the pointer on any cell of a bar for a second, and the cell says what it does.
- Click a tab to show it. Turn the wheel over a row of tabs to go through them. The middle button closes a tab.
- A tab drags along its row, and a second click renames its window.
- Right-click a tab, the session or a pane for a menu.
- Click the working directory to copy it. Click the clock for the date. Click a reading of the host for a box of graphs over the window. The box takes no key, and a click on it or on a reading closes it.
- Drag the line between a pair of panes to resize them. Click a pane to focus it.
- A floating pane sits over the tiled panes, in a frame with round corners. Drag its frame to move it, and its right or bottom edge to size it. Let it go on a tab to move it into that window. It runs on any host, and comes back on a restore.
- A pane moves to another window or session from the keys, its menu or `gmux pane move`. Its program keeps running, on whatever host it runs.
- One pane can show in several windows and sessions at once (`ctrl+b L`, `gmux pane share`). One program runs: keys from any place reach it, and its terminal fits the smallest place on screen. A shared pane shows `⧉`. "Remove from here" in its menu takes it out of one window. Closing a session or window that only shows it leaves it running in the others.
- Panes you add with `ctrl+b b` take each other's keys and pastes, in any window or session, on any host. Each shows `⇉`, and `⇉N` on the window row counts them: click it to stop.
- Drag in a pane to select text. The selection is copied when the button comes up, and the middle button pastes it.
- The wheel in a pane scrolls its history, and so do page up and page down. A pane with history shows a scrollbar at its right edge: drag the thumb, or click the track.
- A program that asks for the mouse gets it, and shift takes it back.
- A narrower pane rewraps its text, and a wider one joins the lines again.

## The pull request of a branch

A pane in a git checkout shows the pull request of its branch on the information row. `#53 ✓` when its checks passed, `✗` when one failed, `…` while they run. "approved" or "changes" follows when a review decided. A merged or closed one says so. Click the cell to copy its link, and `gmux pane list` prints the same.

gmux reads the branch from the files of the checkout and asks GitHub through `gh`, so `gh` has to be installed and signed in. A pane on another host shows none. `GMUX_PRS=off`, set before the server starts, keeps gmux from asking.

## Stopped panes

With several agents at work, the one that stopped is rarely in the pane on screen. gmux keeps a list of the stopped panes. Those agents are across every session.

- A tab ends in `…` while its program works. It ends in `!` when the program is done, and in `?` when it stopped to ask. A session's cell says the same of its windows. The first row counts the stopped panes: `! N`, or `? N` when one asks.
- `ctrl+b a` goes to the next stopped pane. A pane that asks comes first. Then the pane that stopped longest ago. `ctrl+b q` puts the pane you are in at the back, `ctrl+b Q` takes it off the list, and `ctrl+b e` snoozes it.
- `ctrl+b A` makes an answer move on. Send a line or pick a choice, and gmux shows the next stopped pane. `»` on the first row says that it is on.
- A program says what it does through its terminal, with the program status protocol (`OSC 7501`). Claude Code does. There is nothing to set up.
- A bell, a notification or the end of a progress report puts a pane on the list too. This happens when it comes from a pane you do not look at.
- A program that speaks none of that says it with a command, from a hook or a script:

```bash
gmux pane state working                             # the pane this runs in
gmux pane state asking --note 'Run the migration?'
gmux pane state waiting
gmux pane state idle                                # off the list
```

## The terminal around gmux

gmux works with the terminal that shows it. [Ghostty](https://ghostty.org) (MIT) does all of this, and each part works alone on a terminal that does less.

- The window takes the name of the pane in focus, and learns its directory, so a new tab of the terminal opens there.
- A notification or a progress report from a program in a pane goes out to the terminal. So does the bell, from any session.
- A program that asks for the kitty keyboard protocol gets it: `shift+enter`, a distinct escape, keys that come up.
- A pane hears when the terminal window gains or loses the focus.
- The bars follow the terminal's light or dark scheme. `GMUX_THEME=light` or `GMUX_THEME=dark` fixes them.
- A program that asks for the terminal's colours gets the real ones.
- A program that gives its terminal other colours changes its own pane and no other. The palette, the text, the background and the cursor each take a colour.
- A program that asks what the clipboard holds reads the terminal's clipboard. The terminal decides whether to tell, by its own setting: `clipboard-read` in Ghostty.
- A link a program prints stays a link, and an underline keeps its shape and colour.

A shell that marks its prompts gets more. The information row shows how the last command ended.

| Key | Does |
| --- | --- |
| `ctrl+b shift+up` | go to the prompt before |
| `ctrl+b shift+down` | go to the prompt after |
| `ctrl+b y` | copy the last command's output |

```bash
gmux ghostty config >> ~/.config/ghostty/config
```

That adds key bindings to Ghostty that make its own shortcuts act on gmux. This covers `super+t` for a new window, `super+d` to split, `super+w` to close the pane, `super+1` to `super+9` for a window by number. Outside gmux those keys do nothing useful.

A pane's `TERM` is `xterm-256color`, on this machine and on every host you reach from a pane, because every host has that entry. What a pane can do past it (true colour, underline shapes and colours, the clipboard, the cursor shape) is in a copy of the entry that gmux builds with `infocmp` and `tic`. When its server starts. Programs on this machine read the copy through `TERMINFO`. gmux puts no entry on another host. Set `GMUX_TERM` before the server starts to give panes another `TERM`.

A pane shows pictures. A program that speaks the kitty graphics protocol draws them in a pane as it does in Ghostty. A picture scrolls with the text around it. gmux hands each picture to the terminal around it. That terminal has to draw the protocol's placeholder cells: Ghostty and kitty do. gmux reads that from the terminal's own variables. Set `GMUX_PICTURES=1` where it guesses incorrect, for example in a terminal you reach over ssh, and `GMUX_PICTURES=0` to turn pictures off. A colour of the palette names a picture, so the terminal's `TERM` has to be one with the whole palette, such as `xterm-256color`.

A picture with frames moves. The terminal plays the animation: gmux hands it each frame as the program sent it.

On such a terminal a pane answers a program that asks which terminal it runs on with Ghostty's name. A program that reads `TERM_PROGRAM` finds it there, on this machine and on a host reached through tmux. Programs pick what they do by that name. A pane can do what Ghostty can.

A close that ends something asks first. Closing a tab or a pane whose program is more than a shell at its prompt opens a menu at the pointer. Its first item closes, so a second click in the same place goes through. The commands of a script ask nothing.

## Scripting

```bash
gmux session new -d -s build -- make watch
gmux pane send -t build 'make test' Enter
gmux pane capture -t build
gmux session new -d -s wide -x 160 -y 48   # a detached session at a size of your own
gmux pane list                      # every pane: SESSION:WINDOW %PANE, program, directory, size, pull request
gmux pane list --json               # the same for a script, as session list --json
gmux pane capture -t build:2        # the pane in focus of window 2
gmux pane capture -t %7 --all       # pane 7, with all the text above its screen
gmux pane wait --timeout 5m build   # until a program of build rings, sends a notification or stops
gmux pane float -t build -- htop    # htop in a pane over the window
gmux pane move -t build --to work   # move the pane in focus to a new window of work
gmux pane share -t build --to work  # show it in a new window of work as well
```

## Remote hosts

A pane can run its program on another host. gmux connects, keeps the connection. And connects again after a drop. The gmux on the host keeps the program alive in between, or its tmux when the host has no gmux that works. You do not say which: the host is asked, and gmux installs and uploads nothing there.

A host with neither still works. Where it has `script`, as almost every Linux. Every Mac does, a small shell script keeps the program alive, and gmux picks its output up where the connection ended. Where it has not, the program runs in a plain ssh terminal and ends with the connection. `gmux host list` says which of these a host does.

On a host with tmux, gmux keeps its programs in a tmux server of its own. A `tmux` you type in a pane there is your own tmux, with your own sessions.

Everything about hosts is in the menus. "Hosts" in the main menu, or `ctrl+b H`, lists every host with the state of its link. A list longer than the screen scrolls with the arrow keys and the wheel. The submenu of a host starts a session or a pane there, shows its sessions, connects again, and forgets the host. "Add a host…" and "Settings of…" open a form for how the host is reached. "Stop gmux" in the main menu ends the server, and can leave the remote programs running.

The same from a shell:

```bash
gmux session new --host web               # a session whose programs run on web, over ssh
gmux host add db --dest admin@db.example  # name a host; an unnamed one is an ssh destination
gmux host add box -- docker exec -i box   # a host reached by a command
gmux host add lab --gmux --tmux /opt/gmux # a host whose gmux is not on its PATH
gmux host add nas --forwards              # gmux also opens the ports your ssh config forwards
gmux host add big --share                 # run on the ssh connection you have open to it
gmux host add big --lend                  # let your own ssh commands use the connection of gmux
gmux host list                            # how each host is reached, and its link
gmux session list --host web              # the sessions already on web, of its gmux and its tmux
gmux session list -a                      # every session here, then those of each host that is up
gmux session attach --host web -t work    # show one with the windows and splits it has there
gmux host mirror web                      # show every session web has, each a session here
gmux server kill --keep-remote            # leave the remote programs running for the next server
```

- gmux has an ssh client of its own that reads your `~/.ssh/config` and follows each setting in it, as `ssh` does. One sign-in serves every connection of gmux to a host. A setting that only a newer `ssh` knows makes gmux run `ssh`, and its log says so.
- gmux makes a connection of its own and leaves a `ControlMaster` of your config alone. `gmux host add NAME --share`, or the box in the settings of a host, runs gmux on that connection while it is open. gmux never ends it. `--lend` is the other way round: your `ssh` commands run on the connection of gmux, at the `ControlPath` of your config. They end with gmux, or when it is upgraded.
- gmux leaves the port forwards and the tunnel of your config closed, because an `ssh` of yours can hold the same ports. `gmux host add NAME --forwards`, or the box in the settings of a host, opens them. On a host with `--share` too, your open `ssh` connection opens the ports and keeps them after gmux leaves. A tunnel on a Mac needs gmux to run as root.
- A link that goes dead is found in seconds, and gmux tries again every second. The programs keep running on the host meanwhile, and each pane comes back as it was.
- A pane whose host is down keeps its last screen, faint. The pane says how long the host was gone. The pane also says why. gmux keeps trying to connect, whatever the failure. ssh's password, key and host-key questions show in the pane. You answer them there.
- The menu of a host is short: "Connect", "Disconnect", "New session on" the host, and its settings. A new window or pane runs where the pane in focus runs. You make one on a host from a session of that host. The commands still take `--host`.
- A host that runs a gmux of its own gets one connection for all its sessions, compressed with zstd as one stream. A host with tmux alone works as before, with stock tmux. gmux installs nothing on a host.
- A host is connected whole. A right click on its cell of the first row opens its menu. "Disconnect" there closes every session of the host at once, and its programs keep running on the host. "Connect" shows them again.
- "Close this view" in the menu of a session of a host, or `gmux session kill`, stops showing that one session. It keeps running on the host. The host stays connected.
- A session of your own tmux shows with every window it has there, whatever its name. Your own `tmux ls` and `tmux attach` on the host see what they saw before.
- The sessions that hold remote programs come back when the server starts again, after a crash or a reboot.
- "Connect to a host…" in the hosts menu and in the sessions menu asks for a host or an ssh destination. It then shows every session that host has, of its gmux and of its tmux. Each is a session on the first row. A host with no session gets a new one. A connect always ends on the host.
- The sessions menu (`ctrl+b s`) lists the sessions of each connected host after your own, as `work @web`. Pick one to show it here. A session shown from a host carries `@host` on the window row.

## Platforms

The binary is one portable executable. The tests run on Linux and on a Mac. Windows has no pseudo-terminals: the binary starts there and reports that it cannot open one.

On Linux, things can end the server and every session at once. This is the out-of-memory killer of the kernel, and systemd-oomd, which ends a whole control group. `gmux server shield` keeps both off. It runs sudo one time and installs a small helper of root with a sudo rule for you. The kernel then never takes the server. A program in a pane is an ordinary program to it: no more likely to go than any other on the machine.

The server and its panes also move out of every control group, so systemd-oomd and a sign-out end none of them.

You run it one time for a machine. Every server you start later shields itself through the helper and asks nothing, and so does every gmux you install later. `--once` installs nothing, and `--remove` takes the helper away. The Debian package installs the helper for every user. On any other install, the first attach from a terminal asks for the sudo password one time. `GMUX_SHIELD=off` keeps an attach from asking.

With no helper the server still keeps to a control group of its own that systemd-oomd does not pick, where systemd gives it one. While something can still end the server with everything around it, the first row shows a black `⚠` on yellow. Its tooltip says what the risk is. A click runs the command in a new window, and so does "Shield gmux…" in the main menu.

Some killers take a whole control group and not one process: systemd-oomd does. Where systemd gives the server a scope of its own, the server keeps to a control group of its own. The server starts each pane in another. Such a killer then takes the pane with the build. The server stays. The log of the server says whether it has that.

## Build

```bash
go-toolchain
```

`AGENTS.md` describes the code.
