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
| `[` | scroll back |
| `d` | detach |

## The bars

The window row is at the top of the screen. It holds the menu, the session, a tab for each window, and the cells that act on your view. The information row is at the bottom. It holds the working directory, the running program, the pane size, the host's load and the clock.

```text
 ≡  work  1:sh ×  2:logs ×  +                                  □  ─
```

- `≡` opens the menu: new window, split right, split down, zoom, close the pane, sessions, detach, keys. The bars keep their clicks. The menu works when the program in a pane takes the mouse for itself.
- `×` on a tab closes that tab's window. `+` adds a window.
- `─` detaches: gmux leaves the terminal, and the session and its programs keep running until `gmux session attach`.
- `□` zooms the pane in focus to the whole window, and `❐` brings the other panes back. The cell shows only when the window has more than one pane.
- Rest the pointer on any cell of a bar for a second, and the cell says what it does.
- Click a tab to show its window. Turn the wheel over the tabs to go through the windows.
- Drag a tab to move its window. Click it with the middle button to close it. Click it again to rename it.
- Right-click a tab, the session or a pane for a menu.
- Click the working directory to copy it. Click the clock for the date. Click a reading of the host for a box of graphs over the window. The box takes no key, and a click on it or on a reading closes it.
- Drag the line between a pair of panes to resize them. Click a pane to focus it.
- Drag in a pane to select text. The selection is copied when the button comes up, and the middle button pastes it.
- The wheel in a pane scrolls its history, and so do page up and page down. A pane with history shows a scrollbar at its right edge: drag the thumb, or click the track.
- A program that asks for the mouse gets it, and shift takes it back.
- A narrower pane rewraps its text, and a wider one joins the lines again.

## The terminal around gmux

gmux works with the terminal that shows it. [Ghostty](https://ghostty.org) (MIT) does all of this, and each part works alone on a terminal that does less.

- The window takes the name of the pane in focus, and learns its directory, so a new tab of the terminal opens there.
- A notification or a progress report from a program in a pane goes out to the terminal. So does the bell.
- A program that asks for the kitty keyboard protocol gets it: `shift+enter`, a distinct escape, keys that come up.
- A pane hears when the terminal window gains or loses the focus.
- The bars follow the terminal's light or dark scheme. `GMUX_THEME=light` or `GMUX_THEME=dark` fixes them.
- A program that asks for the terminal's colours gets the real ones.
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

A pane's `TERM` is `gmux-256color`, an entry gmux compiles with `tic` when its server starts. A host you reach over ssh does not have the entry. Set `GMUX_TERM=xterm-256color` before the server starts to use the entry every host has.

## Scripting

```bash
gmux session new -d -s build -- make watch
gmux pane send -t build 'make test' Enter
gmux pane capture -t build
```

## Platforms

The binary is one portable executable. It is tested on Linux. The macOS side has not been run, and the host readings need `/proc`, so the bars leave them out there. Windows has no pseudo-terminals: the binary starts there and reports that it cannot open one.

## Build

```bash
go-toolchain
```

`AGENTS.md` describes the code.
