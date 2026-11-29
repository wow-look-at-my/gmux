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
gmux version
```

The commands are in groups. A group with no command after it lists its commands.

`ctrl+b` is the prefix, as in tmux. `ctrl+b ?` lists every key. The common ones:

| Key | Does |
| --- | --- |
| `c` `n` `p` `1`-`9` | new window, next, previous, by number |
| `%` `"` | split right, split down |
| arrows | focus the pane on that side |
| `z` `x` | zoom the pane, close the pane |
| `f` `F` | float a new pane, float or tile the pane in focus |
| `!` `m` | move the pane to a new window, or to any window of any session |
| `L` | show the pane in another window or session too |
| `b` `B` | type into this pane with the others you add, stop typing into many |
| `[` | scroll back |
| `d` | detach |

## The bars

The window row is at the top of the screen. It holds the menu, the session, a tab for each window, and the cells that act on your view. The information row is at the bottom. It holds the working directory, the running program, the pane size, the host's load and the clock.

```text
 ≡  work  1:sh ×  2:logs ×  +                                  □  ─
```

- `≡` opens the menu: new window, split right, split down, float a pane, zoom, close the pane, sessions, detach, keys. The bars keep their clicks. The menu works when the program in a pane takes the mouse for itself.
- `×` on a tab closes that tab's window. `+` adds a window.
- `─` detaches: gmux leaves the terminal, and the session and its programs keep running until `gmux session attach`.
- `□` zooms the pane in focus to the whole window, and `❐` brings the other panes back. The cell shows only when the window has more than one pane.
- Rest the pointer on any cell of a bar for a second, and the cell says what it does.
- Click a tab to show its window. Turn the wheel over the tabs to go through the windows.
- Drag a tab to move its window. Click it with the middle button to close it. Click it again to rename it.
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

## Scripting

```bash
gmux session new -d -s build -- make watch
gmux pane send -t build 'make test' Enter
gmux pane capture -t build
gmux pane float -t build -- htop    # htop in a pane over the window
gmux pane move -t build --to work   # move the pane in focus to a new window of work
gmux pane share -t build --to work  # show it in a new window of work as well
```

## Remote hosts

A pane can run its program on another host. gmux connects, keeps the connection. And connects again after a drop. tmux on the host keeps the program alive in between. The host needs tmux 3.2 or later and nothing else: gmux installs and uploads nothing there.

```bash
gmux session new --host web               # a session whose programs run on web, over ssh
gmux host add db --dest admin@db.example  # name a host; an unnamed one is an ssh destination
gmux host add box -- docker exec -i box   # a host reached by a command
gmux host add lab --gmux                  # a host that keeps the programs with a gmux of its own
gmux host list                            # how each host is reached, and its link
gmux session list --host web              # the tmux sessions already on web
gmux session attach --host web -t work    # show one with tmux's own windows and splits
gmux server kill --keep-remote            # leave the remote programs running for the next server
```

- gmux runs plain `ssh`, so your `~/.ssh/config` decides everything, `ControlMaster` included. `--own-master` makes gmux keep a master for a host that has none.
- A pane whose host is out of reach keeps its last screen, faint. The pane says how long the host was gone. ssh's password, key and host-key questions show in the pane. You answer them there.
- "New window on…" and "Split right on…" in the menus pick the host of a new pane. A new pane otherwise runs where the pane in focus runs.
- The sessions that hold remote programs come back when the server starts again, after a crash or a reboot.

## Platforms

The binary is one portable executable. It is tested on Linux. The macOS side has not been run, and the host readings need `/proc`, so the bars leave them out there. Windows has no pseudo-terminals: the binary starts there and reports that it cannot open one.

`GMUX_THEME=light` draws the bars for a terminal with a light background.

## Build

```bash
go-toolchain
```

`AGENTS.md` describes the code.
