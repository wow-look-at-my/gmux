---
name: server-shield
description: How the gmux server keeps off what ends it with all its sessions on Linux - the kernel's out-of-memory killer, systemd-oomd, the stop of a unit, the last sign-out. Read before changing pty/group.go, pty/scope.go, pty/oom.go, cli/shield.sh or cli/server_shield.go.
---

# The shield of the server

The server holds every session. Whatever ends the server ends all of them. The server keeps to a place where nothing ends many processes at once.

## What ends many processes at once

| What | What it ends | What keeps it off |
| --- | --- | --- |
| The out-of-memory killer of the kernel | one process, by its score | the score that is never taken, which only root gives |
| systemd-oomd | every process of one control group | a group it does not pick |
| The stop of a systemd unit | every process of the unit | no unit, or a scope of the server's own |
| The last sign-out | the systemd of the user, and every scope in it | no unit, or a user who lingers |
| A sign-out, where logind is told to end the user's processes | every process of that sign-in | a scope of the user's systemd |

## The score of what the server starts

A program takes the score of its parent when it starts, and so does all that it starts. The server holds the score it wants a program to have for the moment of the start (`pty.offer`).

- A program of a pane has the ordinary score once the killer never takes the server. A server that can still be taken offers its panes first, a fixed step above its own score (`pty.offered`).
- Any other program has the score of the server, and never the one that is never taken (`pty.plain`). An ssh of a link, or the tmux or gmux of a host on this machine, starts many more programs. Each such start goes through `pty/oom.go`. `pty/begin_test.go` reads the source of each package of the server and fails on a plain start. The host readings run in the server too: simple-stats-api starts its `nvidia-smi` streams through `hoststats.Options.Start`, which `stats.Start` sets to `pty.Begin`.
- A server that becomes exempt gives the ordinary score to the programs it offered first before (`pty.Ease`). It can lower a score only as far as the kernel lets a user.

## What systemd-oomd picks

These facts are read from `src/oom/oomd-manager.c` and `src/oom/oomd-util.c`. The release Ubuntu 22.04 ships and a release three years later have the same code there.

- It walks the groups under each group it watches. Ubuntu watches the systemd of each user for memory pressure, and the root group for swap.
- A group it can end has no group inside it, or has `memory.oom.group` set.
- It reads `memory.oom.group` of each group inside a group. When it cannot read one, it leaves that group and all beside it.
- It needs the memory figures of a group to rank it. A group with none is never one it ends.
- It ends the group it picked and every group inside it. It never ends the root group, which is where its walk starts.
- A mark `user.oomd_omit` on a group counts only when root owns the group. A later release also takes the mark of the user who owns the watched group. The swap watch starts at the root group, so there the mark of a user never counts.

## Where the server keeps

There are places. The first holds on every machine, and takes root one time.

1. **The root control group.** The helper of root moves the server and the programs of its panes there (`cli/shield.sh`). No unit of systemd holds them, so no stop and no sign-out ends them. oomd picks nothing there. A program a pane starts later is born there.
2. **A group with no memory figures, in a scope of its own.** `pty.OwnGroup` makes `gmux-server` in the scope the server is alone in, and takes the memory figures from the groups of that scope (`-memory` in `cgroup.subtree_control`). The programs of the panes are in that group too. Its scope has a group inside it, so oomd does not pick the scope either.

A server gets its scope from `systemd-run --user --scope` when a client starts it (`client.scoped`). A server that finds itself in the group of another program asks systemd for a scope with `busctl` (`pty.startScope`). This holds for a server whose terminal started it with no scope, and for a server that replaced a program from before any of this. The programs of its panes move with it.

A scope systemd gives holds the whole family beside `gmux-server`. A gmux before this one made a group for each pane, `gmux-pane-…`. `pty.OwnGroup` takes each process of the family from the scope and from those groups into `gmux-server`, and removes the empty groups (`machine.gather`). A program that left the scope stays where it went.

A scope of the systemd of a user ends at the last sign-out. The server asks that the user linger (`loginctl enable-linger`).

A tmux that a keeper starts on another host takes the same kind of place, when that host runs systemd-oomd (`apart` in `hosts/sh/tmux.sh`). It makes the group `gmux-server` in a scope of the user's systemd and starts tmux in it. It does so only for a user who lingers already: gmux changes no setting on a host. On a host that ends the processes of a user who signs out, the tmux starts in such a scope too. That host is with no group of its own.

## The helper of root

`gmux server shield` installs `/usr/local/libexec/gmux-shield` and a sudo rule, one time. A server runs it with `sudo -n` each time it starts.

- The helper is given the server first, then the programs of its panes. It refuses a first process that is not the asker's, and passes by a later one.
- The line `does=N` in it says what it can do. gmux reads that line, and never compares the text. A later gmux uses the helper that is there.
- Raise `shieldMoves` only when a server cannot be safe with the helper before. Every user is then asked for sudo one more time.
- A helper with no such line is the first one, which only set a score.

## What the user sees

`pty.Stand` says where a process stands, and what can still end it with its group. While it names a risk for the server, the group row has a warning cell (`Client.riskChip`). A click runs `gmux server shield` in a window. The main menu has "Shield gmux…" while the command still has something to do.

A session can be on another host, whose gmux server has its own standing. That server says its risk in the answer to the first question of a link (`#{gmux_risk}`, `#{gmux_shield}`, from `Server.standing`). tmux knows neither variable and leaves both empty. `hosts.Manager.Risks` lists the hosts that said so, and asks each again until its risk is over. The cell then names the host. A click runs the line that host gave on that host, in a session of its own.

## Tests

- `pty/group_test.go` reads a machine of files for each case of `Stand`, and moves this process between real groups where the user may make one.
- `cli/oomd_test.go` runs the systemd-oomd of Ubuntu 22.04 itself, in a container whose first process is the systemd of that release (`cli/testdata/oomd.sh`). A server with a pane stands in a slice oomd watches. That server is under memory pressure that stays. Oomd must end the plain group beside it, more than once, and never the server or its pane. A Linux runner must run it: it never skips there.
- `cli/server_group_test.go` runs a real server. `oomdPicks` there walks the real groups as oomd does. A runner of the project has a root. This holds with no password and a systemd, so the tests of the helper and of the scope run for real there.
