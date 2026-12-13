# Top bar design: groups, windows and tabs

A design canvas for how the bars show sessions, windows and pane tabs. It was made to pick a model, and `F-Chosen.dc.html` is the one picked.

## The model that was picked

- The first row has a cell for each host. This machine is the host `local`.
- A host with more than one session has a row of its sessions under the first row.
- The next row has the tabs of the session on screen. A tab is a window.
- A pane has no tabs of its own by default. A tab dropped on the middle of a pane is nested there. The pane then has a row for its tabs. A tab dropped on an edge splits the pane.
- A nested tab dropped back on the tab row is a window again. A tab dropped on a session moves there.
- A window nests whole, with its splits and its own tabs. Tabs nest in tabs to any depth.

The canvas: https://claude.ai/artifact/6tTVAtXzRiuUho4CimxWMk

`project/` holds its source: `canvas.json` is the layout and the notes, and each `.dc.html` file is one artboard.

| Artboard | What it shows |
| --- | --- |
| `Main.dc.html` | The bar as it is now: one green badge, then every window of every session in one row. |
| `A-Groups.dc.html` | Each group has its badge, with its windows and its own `+` after it. |
| `B-Collapsed.dc.html` | Only the group in use shows its windows. Every other group is a badge with a count. |
| `C-Flat.dc.html` | No badge. A gap and an underline colour mark the windows of one group. |
| `D-ThreeBars.dc.html` | One bar for each level: the groups, the windows of the group in use, and each pane's tabs. |
| `E-OneBar.dc.html` | One bar only. A tab is a window, and a pane has no row of tabs until tabs are nested in it. |
| `E-Drop.dc.html` | Option E while a tab is held over a pane: the middle nests it as a tab there, and an edge splits. |
| `F-Chosen.dc.html` | The model that was picked: sessions on the first row, tabs on the second, and no row of tabs in a pane. |
| `Drag.dc.html` | A pane's tab held over the bar of option A, with the places it can land lit. |

## Open questions

- Does a session on another host look different from a local one, past the `@host` in its name?