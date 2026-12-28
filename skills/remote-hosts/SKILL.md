---
name: remote-hosts
description: How gmux runs panes on other hosts through tmux control mode - the keeper session, the link, resync, save and restore, ssh masters, mirrors, and the tmux facts it relies on. Read before changing link/, tmuxctl/ or hosts/.
---

# Remote hosts

A pane's program can run on another host. The gmux or the tmux on that host keeps the program alive between connections. A host with neither keeps it with `script`. Otherwise, runs it on the terminal of a connection. gmux installs no file and no binary on the host.

## The pieces

| Package | What it does |
| --- | --- |
| `mux` | A pane runs on a backend: a local pty or a remote program. |
| `link` | One transport process to one host: its console pty, the state machine, the failure class, the fixed retry. |
| `tmuxctl` | tmux control mode: reply blocks, quoting, keys, layout strings, resync. |
| `hosts` | The registry, the manager that is `mux.Hosts`, one keeper link per host, and the mirrors. |

## The keeper

One control client per host carries every program of this server there.

```
ssh -T DEST -- sh -c '... exec tmux -L gmux-OWNER -u -C attach-session -t $ID'
```

- A keeper runs only while this server keeps something on the host: a program, an end of a program to deliver. Otherwise, the keeper runs a window of its own that no pane holds yet. `Manager.keep` adds such a thing to a host in the same step that finds or starts its keeper.
- A mark knows the session of a server, not by a name. The session has the option `@gmux_keeper = OWNER`. Its anchor window has `@gmux_internal`. A session of the user's can have any name, `gmux` too, and is never the keeper's.
- The keeper line (`hosts/sh/tmux.sh`) looks for the programs of this server in this order. First the socket of this server, `gmux-OWNER`, for the session with its mark. Then the socket `gmux`, which every server shared before, for a window with a tag of this server. Then the user's socket, only for the window of a program a pane already holds. It attaches where it finds them.
- When it finds none, it makes a session on the socket of this server (`fresh`). The name holds the owner and a process id. It is no name a user picks. The line sets both marks before the keeper attaches. The tmux is the program of the user's running server when one runs, so no older client is chosen.
- A tmux that fails while this server started programs ends the line with its words. The next try asks again. The line never takes a failed listing for an empty host.
- A keeper in a session of the user's sets no option on it, and takes back no window there that no pane holds (`host.shared`). A mirror shows such a window.
- A keeper attaches to the session with the mark of its server with `-d`. That session has no client but its keeper, so a client that a lost connection left behind goes. A session of the user's is attached with no `-d`.
- On a host with systemd-oomd, a tmux the keeper starts runs where that daemon ends no group (`apart` in `hosts/sh/tmux.sh`). That place is a group with no memory figures, in a scope of the user's systemd. Only a user who lingers has a scope that outlives the last sign-out. gmux changes no such setting on a host. A host that gives no such scope gets its tmux as before, and the console of the link says so.
- A host whose logind ends the processes of a user who signs out (`KillUserProcesses`) ends a tmux with the connection that started it. There too `apart` starts the tmux in a scope of the user's systemd, for a user who lingers. The console of the link says so on a host whose user does not.
- The anchor window runs `tmux wait-for`, so the session survives while one program ends and another starts.
- When the host keeps nothing more, `Manager.retire` drops the link. Then one tmux command on the host (`unanchor`) kills the session, by its id, only if it has the mark of this server. It holds nothing but its anchor. Any other session stays as it is. A host where this server let programs go keeps their session for the next server.
- Looking creates nothing. `Manager.Sessions` and the check that `Manager.Connect` makes on a host with no keeper are one-shot commands through the host's transport (`link.Transport.Once`). This covers no terminal, ssh in batch mode, `sessionsWait` at most. A question from ssh fails. The message says to open a pane on the host. A tmux with no server running has no sessions. A gmux host is asked `gmux session list --names`, which starts no server.
- `Manager.Connect` starts a keeper on such a host only when gmux's session there holds a window of this server.
- Each program is one window of that session, tagged with the option `@gmux = OWNER/KEY`. `OWNER` hashes this machine's name and the server's socket, so servers never take each other's windows.
- Every option gmux sets is on its own session or window, not `-g`.
- A heartbeat runs `list-panes` every second. Any byte from the host counts as an answer. A host that sends nothing for `beatLimit` drops the connection. The link starts it again. The limit is long: a busy host answers late. The keepalive of ssh and `link.ConnectWait` are as long. A shorter one of them drops a busy host all the same.
- On a connect, `claim` matches tagged windows to programs by key. A program whose window is gone ended while the host was out of reach. A tagged window with no program is an orphan: the server adopts it into a session named after the host.

## Resync

After a connect, a `%pause`, and 400 ms after a resize, a pane is read again. Pause the pane, read its state and its captures, continue it. `tmuxctl.ParseResync` turns the answers into bytes for a fresh `vt.Screen`, and `Pane.Replace` swaps it in.

## The link

- The transport's stdin and stdout carry the protocol. Its stderr and its controlling terminal are a pty: the console. ssh's prompts show there. The pane draws the console while the link waits for the user.
- Every failure retries forever at one fixed interval: Network, Auth, Missing, Protocol and Unknown. The pane shows the host as down, with the last failure's line, until an try knows more. Only a prompt on the console and a link the user disconnected wait for the user. Enter in the pane connects a disconnected link again, and with it every other link to its host (`Manager.resume`).
- Input while the link is down is dropped. Input before a new program starts waits for it.
- The link learns that the transport exited from `waitid`, which leaves the leader unreaped while its group can still get a signal. A host that fails that call ends the try as Unknown: the link kills the group and names the error.

## gmux's own ssh

- gmux reaches an ssh host with a client of its own, in its own process. `sshconf/` reads the user's config, `sshc/` connects and signs in, and `link/native.go` shares the connections. Each keeper, mirror and one-shot command is a session on one connection to the host.
- Its tests compare it with `ssh -G`. It gives an error for anything it does not follow to the letter, and never a guess. The settings, their values and the rules for keys are those of the development source of OpenSSH after 10.6p2.
- An error of the kind `sshc.Program` hands the host to the ssh program. The log says why. This is a config that this client does not read to the end, such as one with a setting of a newer release. The section "The ssh program" below then holds. gmux reads the config again after `programFor`.
- A host whose `ssh` field names another program than `ssh` always goes to that program. A test uses that to drive the program.
- The questions of a sign-in show on the console of the link (`link/asker.go`). A program with a connection of its own asks in its pane (`link/program.go`).
- An extra start of a program is left only where the config names one, such as a `ProxyCommand`.
- On a Mac the names of a VPN and of the local network are not in `resolv.conf`. `internal/names` asks mDNSResponder over its socket.
- The protocol is `golang.org/x/crypto/ssh` from the org's fork, `go-crypto`. The fork adds each algorithm and extension of the client of OpenSSH, whose source is what its behaviour follows. `ssh.Config.OpenSSHCompat` turns on the patience with old hosts. `sshc/algorithms.go` has the lists of OpenSSH, since the library has its own order. `sshc/testdata/defaults` is what its `ssh -G` says, and a test compares the lists with it.
- `internal/sshhelper` runs the helpers of OpenSSH for a security key, a PKCS#11 token and a host key of this machine. They are the programs that ssh itself starts. gmux has no Kerberos of its own. A user with a ticket goes to the ssh program, where the config asks for GSSAPI and the host takes it.
- `UseKeychain` runs Apple's `ssh-add`, which is the only program the keychain opens for (`sshc/keychain.go`).
- `internal/forward` opens X11, the ports and the tunnel of the config. Ports and the tunnel open only for a host with `Forwards`, on one connection of the host. On a Mac a tunnel is a driver at `/dev/tunN`, as for ssh, or else a utun interface of macOS (`internal/forward/utun.go`). Only root makes one.
- A host with `Share` runs on the connection of the control master at the `ControlPath` of the config (`sshc/usermaster.go`). gmux starts no such master. It ends none. With none open, or with one that opens no session, gmux signs in for itself. The log says so. One session there echoes what gmux writes. That tells a host that went silent. A host with `Forwards` too has the master open the ports of the config (`internal/sshmux/forward.go`). The ports then stay with the master. An `ssh` of the user with no `ControlPersist` stays open until gmux is off its connection.
- A host with `Lend` is a control master for each `ssh` of the user (`sshc/lend.go`, `internal/sshmux/serve.go`). It listens at the `ControlPath` where the config has a `ControlMaster`, and no other master has the socket. `ssh -O exit` ends what is lent, and the connection of gmux stays. The proxy mode joins each channel of the `ssh` to one of its own on the host (`sshc/proxied.go`). A connection that is lent does not close for want of use. An upgrade or the end of the server ends the `ssh` commands on it. The switch is off by default.
- A session that is lent reads the terminal of the `ssh` only while it runs (`wakeable`). A read that went on takes the next key from the shell of the user.
- `internal/sshmux` opens each session on a master as `ssh` itself does. Never use the proxy mode of PROTOCOL.mux. A master of OpenSSH ends with all its sessions when a client of that mode leaves while a channel of it is not open.
- `sshc/keywords_test.go` fails for a setting that is read and not used. A setting with no use here has its reason in that file.
- The rules of `check_host_key` in OpenSSH check the key of a host (`sshc/hostkey.go`). `internal/hostfile` reads and changes the `known_hosts` files, `internal/krl` reads the file of `RevokedHostKeys`, and `internal/names` asks the DNS for `VerifyHostKeyDNS`. A host key that is not the known one, which `StrictHostKeyChecking no` takes all the same, turns off passwords, the agent and the forwards.
- A connection on which nothing arrives for `aliveLimit` ends. The same limit holds for each answer of the host in the sign-in. The time of a question to the user does not count. One with no session closes after `masterPersist`.

## The ssh program

This section is for a host that gmux's own ssh hands to the ssh program.

- gmux runs `ssh -T DEST --` with options of its own (`link.Transport`). To a gmux host it adds `-o Compression=no`, because that host compresses the stream itself. A host's `SSH` field replaces `ssh`, for example `ssh -F file`.
- Every connection of gmux rides a control master gmux owns, or none. The ssh program never rides the control master of the config of the user. gmux never sends that master `-O stop` or `-O exit`.
- `ClearAllForwardings=yes` keeps a connection of gmux from opening the port forwards of the user's config. The user's connection holds those ports. A host with `Forwards` leaves it out.
- ssh ends a connection of gmux whose host stops answering: `ServerAliveInterval` and `ServerAliveCountMax` (`link.AliveEvery`, `link.AliveMisses`). `ConnectTimeout` bounds a try to a host out of reach (`link.ConnectWait`). A host behind a jump host or a proxy command gets `link.ProxyWait`: ssh counts the sign-in there as part of the connect. The proxy command also gets that sign-in can wait for a person. A connect that hangs there still ends. `sshConfig` asks `ssh -G`. Only the try that connects asks (`link.Transport.Probe`), with no lock held, and an answer stands for `configFresh`. An ssh config can pick a jump host by the network of the moment. A `ConnectTimeout` of the config takes the place of gmux's. gmux turns a `RemoteCommand` of the config off. This is because ssh runs no other command beside one. The master of gmux ends the same way, so a try never rides a dead master for long.
- A connection that stopped answering ends at once, and the link starts the next try. Nothing waits for a master in between.
- A program on a plain shell ends with its connection. That connection has no master and no such limit of gmux's (`link.Transport.Terminal`).
- A transport that writes nothing for `Options.Patience` ends as "no answer". An ssh that no master carries is the exception (`Link.signsIn`, asked with `link.Transport.MasterRuns`). It signs in by itself, and a key agent that waits for a touch makes ssh write nothing. The link says so on the console, raises the prompt and waits. An ssh ended there leaves the agent's question open, and the next try waits behind it. Ctrl-C in the console starts ssh again.
- One sign-in serves every connection of gmux to a host for at least `masterPersist`. A socket path that is too long leaves the host with no master (`Manager.mastered`). Each connection then signs in for itself, and the log says so.
- A one-shot command takes the gate of its host too (`once` in `hosts/look.go`), so gmux has one sign-in to a host in flight at most. A look that gets no turn in time fails, and says that a link signs in.
- The links to one ssh destination share a `link.Gate` (`Manager.gate`). One of them signs in at a time, and it holds the gate until its host answers or its transport is gone. A keeper and a mirror that start together then make one connection.
- The gate lets one sign-in that fails through in each retry interval (`link.Paced`). A host that is down gets one try in that time, however many links wait for it.
- A try that a running master carries signs in nowhere, so it takes no turn at the gate (`Link.carried`). The links to a host then come back together after a sleep, and none waits behind a try with no answer. A one-shot command does the same (`carried` in `hosts/look.go`).
- Such a try starts no ssh. gmux speaks the protocol of ssh to the socket of the master (`link/ride.go`, `internal/sshmux`) and opens a session there. It makes no master and signs in nowhere. It ends at once when the master is gone. A host that is connected therefore costs no start of a program, however frequently gmux looks at it.
- The master is the user's ssh. It is what applies the user's config. This covers the jump host, the proxy command, the keys and the agent. A ride offers the master the whole environment and both forwards. An ssh that makes a master beside another says "ControlSocket already exists, disabling multiplexing" and signs in alone. The try after a ride that failed takes its turn at the gate (`Link.walks`).
- A link that comes up starts each link of its gate that waits for its next try (`Gate.wake`). A link the user stopped stays stopped.
- The socket of the master gmux owns is `masterSocket` under `DefaultControlDir`: a short hash of the host's name and of how ssh reaches it (`Host.masterKey`). The master ends `masterPersist` after its last connection. ssh's own `%C` is too long for a Mac. This holds where a socket path is shorter than on Linux and the temporary directory is long. `checkMasterSocket` refuses a path longer than `maxMasterSocket` before ssh starts, because ssh ends with no master then.

## Save and restore

- The server writes the sessions that hold a remote pane to `$XDG_STATE_HOME/gmux/<owner>.json`, 500 ms after a change, atomically.
- A new server restores them before it serves: hosts are held, every program is adopted by key, then the hosts connect. A local pane comes back as a shell in its directory.
- `server kill --keep-remote` saves, then releases every remote program. A plain kill ends them, and the ends of programs on hosts out of reach stay in the file as pending kills.

## Mirrors

`session attach --host H -t S` shows the tmux session `S` with tmux's own structure, over a control client of its own (`attach-session -t =S`). A session of a gmux shows over the connection to that gmux instead: see "gmux on both ends".

- `Manager.MirrorAll` reaches a host and mirrors each tmux session no mirror shows yet. `gmux host mirror H` and "Connect to a host…" in the menus call it. A tmux session made on the host later shows after the next call.
- The server calls `Manager.Follow` for each followed host at a fixed interval (`server/follow.go`). A followed host has a link that is up, or is the host of an ssh command in the foreground of a local pane. Each look is one listing of the sessions: ssh in batch mode, which asks the user nothing. Nobody asked for it, so it also signs in with no key of a security key (`link.Transport.NoTouch`, `-o PubkeyAcceptedKeyTypes=-sk-*`). It waits at the host's `link.Gate` while a link signs in. A host that needs a password or a touch and has no master gives no answer, and shows nothing.
- `hosts.FromSSH` reads the host from the arguments of the user's ssh command. It keeps the options that say how the host is reached: the port, the user, the key, the config file, the jump host and `-o`. `Manager.Note` keeps that host for this server only. A registered host of the same name stands over it.
- `Manager.Follow` shows a session one time. A session that closed when the user disconnected its host comes back only after the host was not followed for a time. Otherwise, the session comes when the user asks for it. A look that was out while the user disconnected shows nothing (`follower.left`).
- A host is connected whole. `Manager.Disconnect` closes every mirror of the host and stops its keeper link.
- A mirror closes alone too: the menu line "Close this view" and `session kill`. It only stops showing. The session keeps running on the host. The host stays connected. `Manager.Follow` leaves it closed while the host keeps the session, through a dropped connection too. `Manager.MirrorAll` shows it again.
- A mirror shows each window of the user's one time (`structure`). It leaves out a window that is gmux's own: one with `@gmux_internal`, or one that runs the anchor's command. It leaves out a window whose program a pane of this server holds (`Manager.holder`). A window another server tagged is the user's to see, and shows.
- The list of sessions is read from the windows (`listFormat`, `tmuxNames`). A session with the mark of a keeper is not listed. A session with no window to show is not listed.
- A gmux lists no mirror to another gmux. Servers that follow each other otherwise show each view as a session again, without end. `session list --names` and `list-sessions` leave out each session with a host. The plain listing of an older gmux marks a mirror with `@HOST` at the end of its line. That line is skipped.
- A gmux also refuses to show a mirror by name (`Server.own`). The refusal says "has no session named", so the view on the other side closes. Views of views in a state file go away this way.
- Each server process has an id of its own (`hosts.Options.ID`). `session list --names --unless-server ID` prints nothing when that server answers, and a mirror whose host says the same id closes (`ServerVar`). `Owner` cannot do this: machines with one name have the same. The sessions of a tmux on the same machine still show.
- A mirror follows a rename of its session (`host.renamed`): the next connection attaches by the new name. A mirror whose host no longer has the session ends (`host.vanished`), and a later look shows the session if the host has it again.
- A client that tmux moved to another session lost its own (`%session-changed`). A mirror then ends, and a keeper connects again.
- tmux owns the structure.
- A change the user makes goes to tmux through `mux.Authority`: split, zoom, swap, `select-layout`, rename, `swap-window`, `refresh-client -C`. tmux reports the result.
- A mirror sets nothing on the user's session but its own client's size and flags. Closing the gmux session detaches, which a disconnect of the host does. `%exit` ends the mirror.
- A mirror says a size to tmux only while a client here shows it (`host.prepareMirror`, `Mux.fit`). A control client with no size takes no part in how tmux sizes the windows. A session nobody looks at here keeps the size its user sees on the host.
- `mux.SessionInfo` names a mirror's host and target. The sessions menu and `session list -a` use them to list a host's session once. A host is asked only while it is up (`Manager.Up`): its keeper link or one of its mirror links is up.
- A mirror attaches to the user's session and makes no session. A host with mirrors only is in `Manager.Status` with `Mirrors` set, and its line in `gmux host list` ends in the count of its mirrors.

## What a host runs

A host with no `Gmux` and no `Tmux` in its entry picks for itself (`hosts/auto.go`). An ssh destination nobody registered is such a host. Every command to it is one `sh -c` line, with no line break and no `!`. This is because a login shell that is csh reads both in its own way.

| Line | What it runs on the host |
| --- | --- |
| `autoKeeper` | The tmux that holds programs of this server, when one does. Else `gmux server control` when the host has a `gmux`. Else the tmux keeper. Else the keeper of a host with neither. |
| `autoMirror` | `gmux server control --attach S` when the gmux there lists `S`. Else `tmux attach-session -t =S`. |
| `autoSessions` | The sessions of the gmux, then those of the tmux. A name both have is listed once, and it is the gmux's. |
| `autoProbe`, `autoWindows` | What `Manager.Connect` asks before it starts a keeper. |

- gmux keeps its session on a tmux socket of the server alone (`keeperPrefix`). The default socket stays the user's. A mirror and the list of sessions read the default socket.
- The tmux of a socket is the program of the tmux server that listens on it, when one runs (`srvbin` in `tmuxFunc`). Linux names it in `/proc`: the listening socket in `/proc/net/unix`, the process that holds it, and that process's `exe`. A server whose file is gone runs clients from `/proc/PID/exe`. Else it is the `tmux` on the `PATH`, or the one in a user or Homebrew bin directory (`binDirs`). `unanchor` uses the same program (`autoUnanchor`).
- A socket file is no server. A line asks the tmux of a socket, and a tmux with no server there has no session. A tmux server can also run with no session: `exit-empty off` keeps one, and so does a client that stays.
- The gmux of a socket is found the same way (`sockBin`), with one step before `exe`. A gmux runs under a loader, so its `exe` is the loader, which starts no program from `--help`. Its own file is the first word of `/proc/PID/cmdline`, and that word comes first when it is the path of a program.
- The gmux of such a host is the newest of those the host has (`gmuxBin`). It looks on the `PATH`, at the program of the listening gmux server socket, and in a user or Homebrew bin directory. A host with one gmux runs that one. A line that finds that socket exports `GMUX_SOCKET`, which a non-interactive ssh session frequently leaves out.
- `gmux server control` asks the server for its release. A server of an older release replaces itself with the gmux that asks, and keeps every session (`renew`). A server of a newer release stays. A server that cannot change stays too, with its sessions whole. gmux copies no program to a host.
- A keeper can start and then end with no answer. When it does so again, the host passes it by (`host.passBy`, `missLimit`). The host passes its gmux by first, and then its tmux. It never passes by a tmux that holds the session of an earlier keeper. The state of the link carries the exit status of the transport, which tells a failed ssh from a failed keeper. The host passes nothing by once one of its programs started.
- A program counts only when it starts. `gmuxruns` asks a gmux for its help text, and `tmuxruns` asks a tmux for its version. One that fails is passed by, and the line goes on to the next place and then to the next kind. The line writes why on its standard error, which is the console of the link.
- The gmux of a host comes first. `autoSessions` and `autoWindows` print `gmuxHere` before they ask the tmux, so a tmux that fails takes nothing from the answer of the gmux (`gmuxAnswered`). The log names the reason one time (`Manager.tmuxSaid`), and `Manager.Follow` keeps closed what the user closed. On a host with no gmux, a tmux that fails is an error.
- A tmux with no session is no failure (`noSessions`). No server runs, or one runs whose last session ended. That one says `no current target`. A host with neither program has no sessions.
- The link learns what answered from the version (`host.gmux`). A mirror gets its floating panes and tabs then (`mux.MirrorHas`).
- `Gmux` in an entry forces the gmux, and `Tmux` names the command. Such a host runs that command with no `sh`.
- ssh gets `Compression=no` only for a host with `Gmux` set.

## A host with no gmux and no tmux

Such a host still runs programs (`hosts/bare.go`). The order is: its gmux, its tmux, `script`, a plain shell.

- The keeper line ends in `sh/keeper.sh`. Its first line is `%gmux-bare 1 KIND`. `linux` and `bsd` name the `script` the host has, and `raw` is a host with no `script` or without a tool the scripts need. `host.Run` reads that line before tmux's protocol starts.
- The keeper then answers commands, a line each. The beat sends `list`, and a keeper that stops answering ends the connection as a tmux does.

  ```
  client                    keeper
  list                      KEY run JOB<TAB>NAME<TAB>DIR     a line for each program
                            KEY exit STATUS TOTAL
                            KEY dead
                            .
  size KEY COLS ROWS        (no answer)
  kill KEY                  (no answer)
  ```
- Each program has a carrier (`carrier` in `hosts/bare.go`). `remote` hands its calls to it. The pane's own screen answers the program, since no tmux does.
- A host that keeps a program with script stays such a host while it keeps one, also after it got a tmux (`keptAny`).
- `Manager.Disconnect` drops the link of each kept program with the host's own, and `Manager.Connect` starts them again. A program on a plain shell keeps its connection, because the program ends with it.

### script keeps a program

- `sh/kept.sh` is one connection to one program, on a link of its own (`hosts/kept.go`). Its first input line says what to do. It answers with one line. All after that is the program's output, and its input is the keys.

  ```
  client                                        script
  start KEY OFFSET COLS ROWS DIR N ENV.. CMD..  %gmux-shell 1 run OFFSET TOTAL
  attach KEY OFFSET COLS ROWS                   %gmux-shell 1 run OFFSET TOTAL
                                                %gmux-shell 1 exit STATUS OFFSET TOTAL
                                                %gmux-shell 1 gone
                                                %gmux-shell 1 fail WHY
  ```
- A word of the program reaches the host as `printf` escapes (`encode`), so no login shell reads it.
- `sh/holder.sh` outlives the connection. It runs the program under `script`, and `split` cuts the output into files of a fixed size. The holder keeps the newest files. `sh/tramp.sh` runs inside the terminal, sizes it and becomes the program.
- The holder is the foreground of the connection that started it. The reader is the background job. A background job of a shell ignores the interrupt key, and a program in the background inherits that.
- sshd keeps a connection open while its first process runs. That process waits for the holder. The reader ends it when it is done. The client then sees the end of the output and connects again.
- A holder that is gone with no status left a dead program. The keeper says `dead`. The pane ends with that reason, and `kill` takes the directory away. Such a directory does not hold a host to script (`holds` in `sh/lib.sh`).
- The directory is `$TMPDIR/gmux-UID/kept/OWNER/KEY`, for the user only. It goes when the program is over and this server has all its output, and when the pane closes.
- The reader's offset is this server's (`kept.offset`). A connection ends when the file it reads is full, or the program is over. `Run` then returns `link.ErrAgain`. The link starts the next connection at once, from that offset. No byte comes more than one time, and none is lost while the host still has it.
- A pane with no screen yet takes the kept output as its content (`Sink.Replace`). Nothing in it is answered. That is the case after a new server took the program back.
- Input in the moment between a pair of connections waits (`keptGrace`). Input while the link is down is dropped, as for tmux.

### A plain shell

- A host with no `script` keeps nothing (`hosts/raw.go`). The program runs on a terminal of this machine: `link.Transport.Terminal`, which is `ssh -tt -e none` for an ssh host. ssh asks its questions in the pane.
- The program ends with its connection. A new server finds none of them, and a pane of such a program ends with its reason.

## gmux on both ends

A host with `Gmux` set, or one that picked its gmux, keeps the programs with a gmux of its own. The keeper runs `gmux server control` there instead of tmux.

- `server/control.go` speaks the part of control mode the keeper sends. Each kept program is a session of that server, so a user there sees it with `gmux session list`. That session is `Kept`: no pane moves into or out of it.
- The version is `gmux`, and the keeper then resyncs with `capture-pane -p -X`: the size, then `vt.Screen.Replay` in base64. The answer goes out under the pane's lock. The same lock its output tap takes, so output after it joins it exactly and needs no pause.
- The keeper and a mirror send `compress zstd` first (`tmuxctl/pack.go`). After the answer, all the host writes is one zstd stream, flushed after each write, so an update can point at the updates before it. In that stream output is `%data` with raw bytes. A replay is raw, and a line with a line break goes by length after `%bin N`. A gmux that does not know the command answers with an error and stays plain. What the keeper sends is never compressed. The line of such a host in `gmux host list` says `zstd`.
- One connection reaches a gmux host: the keeper's. Each mirror of a session of that gmux rides it as a channel. The far side runs a control session for each channel, as `--attach` does on a connection of its own.

  ```
  client                    host
  open-channel ID NAME      an answer, then the control session of NAME on channel ID
  close-channel ID          an answer, after the %exit of the channel
  >ID LINE                  (LINE is a command line of the channel's control session)
                            %bin N, then: %chan ID BYTES   what that control session wrote
  ```
- A channel has no zstd stream of its own. Its bytes go into the stream of the connection, in the packed form. Every session of a host shares one window: what one session wrote is cheap for the next.
- The keeper of such a host stays while a mirror rides it (`host.riders`, `host.idle`). A keeper with nothing to keep runs `autoCarrier` on a host that picks for itself. That line starts no server and no session: it fails where no gmux lists a session.
- A mirror takes a link of its own, the way of tmux, when its host cannot carry it (`host.alone`). That is a keeper that answered as tmux or as a host with neither, a gmux that did not compress. A gmux from before channels, and a session the gmux there does not have. A host with `Tmux` set never carries.
- A mirror with no channel shows the state and the console of the keeper's link. It opens its channel again after each connect of the keeper.
- Past 8 MB of queued output a pane's output stops with `%pause`, and the next replay resumes it.
- A server with a control client does not end with its last session.
- A control client that sends nothing for `controlIdle` ends (`server/control.go`). A keeper asks about its panes every second, so only a client of a connection that is gone is that silent. No such client stays behind on the host.
- `gmux server control --attach NAME` mirrors a session of that server (`server/control_mirror.go`). It reports the structure from `mux.Structure`, says `%layout-change` when it changes, and runs the mirror's commands through the multiplexer.
- Floating panes cross only between a pair of gmux, since tmux has none (`tmuxctl/float.go`). `list-windows` expands `#{gmux_floats}` to `%N:X,Y,W,H` for each, the front one last, and `list-panes` lists them.
- Tabs cross only between a pair of gmux too (`tmuxctl/tabs.go`). `list-windows` expands `#{gmux_tabs}` to `%SHOWN:%A,%B` for each place that holds several panes, and `#{gmux_tabrows}` to the rows a pane keeps for its tabs. `list-panes` lists the panes behind a tab. `new-tab` and `move-tab` change them, and `select-pane` brings a pane to the front of its place.
- `#{gmux_gutter}` is the scrollbar column the far session keeps in each pane. The mirror keeps the same gutter, so its terminals are as wide as the programs' own. Without it a long line wraps one column later here than there.
- A pane the far session shows in several windows is in each window's layout with one id. The mirror shows one pane in each (`mirrorLeaf` in `mux/mirror.go`). A mirror of tmux refuses a pane reported twice.
- The server answers a control request before the protocol starts, so a session that is not there fails on the far side with its reason.
- A mirror is saved in the state file as its host and its session there, and the next server shows it again.

## tmux facts the code relies on

Checked on tmux 3.2a, 3.4 and 3.8, and run in CI on the runner's tmux 3.6.

- tmux before 3.2 has no client flags and pauses no pane (`tmuxctl.Pauses`). gmux sends it no `refresh-client -f`. A resync of it has no pause: the commands of one line still run with nothing from the pane between them. Such a tmux keeps all the output a slow reader has not taken.
- tmux 3.0a keeps a control client whose session ended, and says only `%sessions-changed`. A mirror then asks `has-session`, and ends when the session is gone.
- One reply block per command. A failed command skips the rest of its line, with no block for the skipped commands.
- A word that starts with `%` and is not `%` and digits is a parser directive, so it is quoted.
- tmux 3.4 gives a word back with a backslash before each dollar sign that a letter, `_` or `{` follows. That word is in an option and in a message, from any client. `$HOME` reads back as `\$HOME`. tmux 3.2a and 3.8 store the word as it is. gmux stores no such word.
- `refresh-client -A '%P:off'` crashes the tmux server. Use `pause` and `continue`.
- `-t =name` fails for `set-option`: use the session id `$N`.
- `capture-pane -a` returns the saved primary screen while the alternate screen is on.
- `resize-window` sets `window-size manual` on that window.
- A program starts with an empty `TMUX`, from a `-e` of `new-window`. A tmux it runs is then a server of its own, on the default socket. tmux sets `TMUX_PANE`. This holds after the `-e` entries, so that one stays.
- tmux puts `TERM_PROGRAM=tmux` in a new window's environment. A `-e` of `new-window` stands over it, which is how a remote program reads the name of the terminal around gmux.
- `#{set-clipboard}` in a format is the server's option. While it is `external`, its default, tmux gives a program's OSC 52 question no answer, and the pane takes the question to the clients' terminals. While it is `on`, tmux answers from its own buffer. The pane stays out of it (`remote.AnswersClipboard`).
- `#{window_layout}` is the unzoomed layout, and `#{window_zoomed_flag}` says the window is zoomed.
- A pause of your own sends `%pause` inside its own reply block.
- tmux stops reading a pane while every client attached to its session is a control client with output still queued. Alone, gmux therefore holds a program back and gets a `%pause` only by chance. tmux pauses a pane for gmux. This holds while another client keeps the pane read, such as a `tmux attach` on the host. It checks `pause-after` only when new output arrives.
- tmux 3.8 holds a notification back while it answers a command. The `%pause` of a resync's own pause then comes after the answer, like a pause tmux chose. A remote program ignores a `%pause` while a resync of it has no answer yet (`remote.paused`).
- tmux 3.8 keeps the `%pause` of a reader that fell behind until it writes something else to that client. The beat's command each second brings it out.
- tmux queues the answer to a command behind the output a slow reader has not taken. When it then pauses the pane, tmux 3.4 and tmux 3.8 keep that answer, and the `%pause` after it, until a later command arrives. A client that waits for one answer before it sends again never gets it. The beat waits for none.
- tmux 3.8 writes `#{window_layout}` as JSON for every client but a control client. Which still gets the layout with a checksum. gmux reads layouts through its control client alone.

## Tests

- A test that drives tmux runs it on a private socket through a `local` host. `GMUX_TEST_TMUX` names more tmux binaries to run every such test against. CI builds tmux 3.0a, 3.2a and 3.8 for it.
- `internal/sshtest` starts a loopback sshd with its own keys and ssh config. A missing OpenSSH fails the test. It takes the `sshd` of the PATH first, so a PATH that starts with another OpenSSH tests against that one. `sshtest.Kinds` lists the kinds of key that the installed one makes. The files in `made/` stand in for the kinds it does not have. `make.sh` there makes them again.
