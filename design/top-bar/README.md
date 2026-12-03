# Top bar design: groups, windows and tabs

A design canvas for how the window row shows sessions, windows and pane tabs. Nothing here is built yet. It exists to pick a model.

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
| `Drag.dc.html` | A pane's tab held over the bar of option A, with the places it can land lit. |

## Open questions

- Which model: A, B, C, D or E? E is the owner's own proposal.
- Under E, where do the session actions go once the badge is gone: rename, end, detach?
- Does a group on another host look different from a local one, past the `@host` in its name?
- Does a pane's tab drag to a window's tab, to a group's `+`, and to `+ group`, as `Drag.dc.html` shows?
