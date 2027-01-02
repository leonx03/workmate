# Workmate

One place for your AI sessions, on every device and with every model.

Start a session with Claude, ChatGPT or a model you run yourself, in the folders of your computer. With a server of your own you follow it on your phone and go on with it on another computer. You run Workmate yourself: your sessions stay on your own computer or server.

**Status: early version, for testing.** Claude, ChatGPT or a local model in the folders you link, directly on the computer or, if you choose that for a session, in a sandbox, followed and answered from a phone. Read [Safety](docs/plan.md#safety) before you use it for real work.

## What it is built around

1. **Every device.** Windows and Linux get an app, a phone needs only its browser. macOS is meant to follow.
2. **Easy to take over.** If a computer goes off, another one goes on with the same conversation and files.
3. **Every model.** Claude Code and Codex do the work, also with models you run yourself. Workmate drives them; it has no agent of its own.

## Two downloads

| | What it is | For |
| --- | --- | --- |
| `workmate` | The app: the screen, linked folders and the part that starts agents. It can keep the sessions itself | Computers you work on |
| `workmate-server` | Only the server, without a window | A container or a computer that is always on, for a phone or more computers |

## Try it

### On one computer

You need the app, and [Claude Code](https://code.claude.com/docs), [Codex](https://developers.openai.com/codex) or both.

1. **Where.** Start `workmate` and choose **Work here**. Your sessions, notes and shared files stay on this computer.
2. **Folder.** Choose one folder for all your work. A folder in it gets another name behind its gear, with **Rename**, also on your phone: its sessions and notes go along, and you can put it back. **Move** puts it in another linked folder, in the window of its computer only. You first see which rules change there, and choose to follow those or to keep what counts now.
3. **Account.** Sign in to Claude or ChatGPT, or fill in the address of a server with local models.

There is no copy of your sessions anywhere else. **Settings** says where they are, under **Where your work is kept**.

### With a server

For a phone, or for more than one computer. You need [Tailscale](https://tailscale.com) (a free account is enough), Docker for the server, and on the computer that does the work [Claude Code](https://code.claude.com/docs), [Codex](https://developers.openai.com/codex) or both.

1. **Server.** In this folder: `docker compose up --build -d`, then `docker compose logs`. Open the link you see there and sign in.
2. **Phone.** Switch Tailscale on and open the address from the log, such as `http://workmate.example.ts.net/`. The page says that it waits. Add it to your home screen, so you type this only once. The short `http://workmate/` works on most computers, but not on every phone. As an app, without an address bar: see [Install it on a phone](#install-it-on-a-phone).
3. **Approve the phone.** `docker compose exec server workmate-server approve`
4. **App.** Start `workmate` on the computer and sign in once in the browser that opens. On the phone, choose **Link**.
5. **Accounts.** In the app: **Settings**. Add the accounts of Claude and ChatGPT that you want to use, or the address of a server with local models.
6. **Folder.** In the same place, choose a folder and who may work in it. Sessions work directly on that computer. Until you choose otherwise on top of **Settings**, each command there asks you first, except for an account for which you turn on auto mode in a folder. Behind the gear of the folder you can link it to a repository on GitHub, or make a new one from it. With **From GitHub**, on New session, you begin in a repository that is not on the computer yet, or in a new one, also from a phone. All of that uses the sign-in of `gh` on that computer.
7. **Sandbox**, only if you want it. It is an option for a session, or for all new sessions in a folder. It needs Docker on that computer, and once per account a second sign-in: in **Settings**, under **Sandbox**, choose **Sign in for the sandbox**. Making it takes some minutes, the first time that you use it.

Tailscale signs devices out after a while. For the server, choose **Disable key expiry** in Tailscale's list of machines.

### Administrator rights on Windows

Off, unless you switch it on. With **Admin** in the bar of a session, that session runs commands as administrator without the prompt of Windows. The first time you do that at the computer, and Windows asks once. Keep `workmate-admin.exe` in the same folder as `workmate.exe`; it is in the same release or build, and Workmate takes no other one. Read [what it does not stop](docs/plan.md#safety) first.

### Get the app

Download it from [the newest release](https://github.com/leonx03/workmate/releases/latest) and open it: `workmate.exe` on Windows, which asks whether it may be [put on the computer](docs/plan.md#the-first-install-on-windows), and `workmate` on Linux, which you first make executable with `chmod +x workmate`. After that the app [finds new versions by itself](#with-a-release).

At the first start Windows says "Windows protected your PC", because it does not know who made the program: it has no paid signature.
Choose **More info** and then **Run anyway**. That is once, for the download.

Is there no release on that page yet? Then take the app from the latest [build of `main` that succeeded](https://github.com/leonx03/workmate/actions/workflows/build.yml?query=branch%3Amain+is%3Asuccess); one that failed can hold a program too, but not all of its tests passed.

You can also build it with Go, in this folder. The file `cmd/workmate/tags` says which parts of the network library stay out, so that you get a program that works the same as the one that people download. It is larger, because its page is not packed (0.4 MB) and, on Windows, it keeps methods that nothing calls (6.9 MB):

| | Command |
| --- | --- |
| Windows, in PowerShell | `go generate ./cmd/workmate; $env:CGO_ENABLED=0; go build -trimpath -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w -H windowsgui" ./cmd/workmate` |
| Windows, for Admin | `$env:CGO_ENABLED=0; go build -trimpath -ldflags="-s -w -H windowsgui" ./cmd/workmate-admin`. Do this first, and give the app its hash: put ` -X github.com/leonx03/workmate/internal/admin.Mark=workmate-admin-sha256:$((Get-FileHash workmate-admin.exe).Hash.ToLower())` behind `windowsgui` above. Without that the app works, but does not set up Admin |
| Linux | `go build -trimpath -tags "$(cat cmd/workmate/tags)" -ldflags="-s -w" ./cmd/workmate`, with the development files of GTK 4 and WebKitGTK 6 |

`sh check/build.sh windows` and `sh check/build.sh linux` do the same with the page packed, with [two options](docs/plan.md#size) that make the app smaller, and without [the methods that nothing calls](docs/plan.md#size), and with `workmate-update` and [`workmate-release`](#release-it) beside it, for Windows also `workmate-admin`, on that system, and look whether the result is right and small enough. The checks and [the releases](docs/plan.md#how-a-release-is-made) are built with that script.

To work on Workmate, `go build ./...` without tags is fine too: that program is only larger. `go generate ./cmd/workmate` makes [the program that holds agents](docs/plan.md#a-program-that-holds-agents), which the app for Windows carries. Without it the app works too, and says in its settings that it has none. Do it again after each change in `internal/holder`; `go run ./internal/packed/make workmate.exe` looks whether an app carries what the source gives now.

### Install it on a phone

Chrome on Android installs the page as an app only from an https address.

1. In Tailscale's admin console, under **DNS**, switch on **MagicDNS** and **HTTPS Certificates**. The name of the server and of your network then appear in the public list of certificates. What is on the server stays private.
2. Wait until `docker compose logs` says that https works. No restart is needed. After a failure the next try waits 10 minutes, and later ones longer; switching HTTPS Certificates off for a minute and on again starts over.
3. Open the https address on the phone, such as `https://workmate.example.ts.net/`, and choose **Install** in the menu of Chrome. Remove an old shortcut to the http address.

Once a linked device has opened the page on https, browsers that open it by name on http go to https. If https ever fails, open the server by its address, such as `http://100.64.0.1/`: that stays on http. The address is in Tailscale's list of machines. The browser keeps what it remembers for each address apart, so send unfinished messages first: a draft from http does not come along. Sessions, files and approved devices are on the server and stay. The apps keep using http, inside Tailscale's own encryption. If the access rules of your network name ports, allow 443 next to 80.

## Update it while sessions are at work

`workmate-update` replaces the app, the server or both. It waits until each session is at a safe point, replaces, and the sessions go on by themselves. If the new version does not work, it puts the old one back. With [a release](#with-a-release) the app fetches and starts it by itself. For a build of your own it is in the same download as that build, for Windows and Linux.

Both have to know this already. An app or server from before it is replaced by hand once, with all sessions quiet.

Do this in a window of your own on the computer with the app, never from a session: its own agent is stopped for it. For the server, stand in the folder with `compose.yaml`.

1. **Get the new app**, and put it in a folder of its own, not over the old one.
2. **Get the new server ready**, if you replace that too. First keep the one that runs, then make the new one. This replaces nothing yet, and you can do it again. On Windows, use PowerShell. If a line fails, stop there:

   ```
   docker tag $(docker compose images -q server) workmate-server:before
   git pull
   docker compose build
   ```

   To see later which version it is, set `WORKMATE_COMMIT` to the commit before the last line.
3. **Write down how the old server comes back**, in a file `back.cmd` on Windows, or `back.sh` on Linux, beside the new app:

   ```
   docker tag workmate-server:before workmate-server
   docker compose up -d --no-build
   ```

4. **Start it.** On Windows, on one line:

   ```
   C:\New\workmate-update.exe -app C:\Workmate\workmate.exe -new C:\New\workmate.exe -server "docker compose exec -T server workmate-server" -replace "docker compose up -d --no-build" -back "cmd /c C:\New\back.cmd"
   ```

   On Linux the same, with `-back "sh /home/me/new/back.sh"` and the paths there. Always give the full path of a file of your own: by its name alone, another one with that name can start. A path with spaces stands between quotes; inside a command use single ones.
   - **Only the app:** leave out `-replace` and `-back`.
   - **Only the server:** leave out `-app` and `-new`.
   - **The app is its own server:** give only `-app` and `-new`.
   - **More than one computer:** nothing to add. Only the sessions of this one come to rest, and an update of another one is left alone. Only if two have the same name it asks for `-computer` with the ID, and shows both.
5. **Wait.** It says what it waits for. If something takes very long, it asks you to choose. With `-apart` it goes on without the window, and you choose on the page of Workmate.
6. **Look how it went**: in the window, or in `replace.json` in the settings, `%AppData%\workmate` on Windows and `~/.config/workmate` on Linux. `outcome` is `replaced`, `back` (the old version is there again, and `why` says the reason), `server` (only the server is new) or `nothing`.

Was it cut off, for example because the power failed, or does it say that not all is back? Start it again with the same words, before you do step 2 again. It first repairs what was half done. If you began with [the button](#with-the-button-in-workmate) and not all is back, press that again.
The old app stays beside the new one as `workmate.exe.before` or `workmate.before`, until the next update that works. To go back to it by hand, close nothing and do the same with that file as the new app: `-new C:\Workmate\workmate.exe.before`. The version that you leave is then the one that is kept.

### With the button in Workmate

Let your own build script put each new version ready. Give the same words as above, with `-ready` at the end:

```
C:\New\workmate-update.exe -app C:\Workmate\workmate.exe -new C:\New\workmate.exe -server "docker compose exec -T server workmate-server" -replace "docker compose up -d --no-build" -back "cmd /c C:\New\back.cmd" -ready
```

This replaces nothing yet. The window of Workmate on this computer then has a button **Update** under the list, with two choices:

- **Update when the steps are done** waits, as above.
- **Update now** waits for nothing. The steps that run are cut off. Each session goes on by itself, and hears what was cut off.

Good to know:

- Put a version ready again after each build. If the new app, `workmate-update` or a script that a command names changes afterwards, nothing of it is used, and the button goes away.
- Workmate has to be open on this computer, and its server has to answer. Else nothing is put ready, and it says why. What was ready before stays.
- The commands for the server run in the folder where you put the version ready.
- Give `-commit` with the commit if you build without Git beside it. The button shows it.
- Only the window on this computer can start it. A phone only shows that there is a new version.
- If it did not work, the page says why. In `replace.json`, `code` is what the program ended with, and `offer` is which version it was.

### With a release

You do nothing for it until the button **Update** is there. The app [looks at GitHub](docs/plan.md#how-the-app-finds-a-release) some minutes after its start and then every 6 hours, and takes only what is signed with the key of Workmate. The button says what is new. In **Settings**, under **Updates**, you can look at once with **Look now**, or switch it off: then nothing is asked of GitHub. A build of your own takes a release only if that is newer.

By hand you give its `release.signed`, with the files of the release beside it, and no commands:

```
C:\New\workmate-update.exe -app C:\Workmate\workmate.exe -release C:\New\release.signed -ready
```

If your server runs in Docker on the same computer, it is replaced together with the app. That works only for a server that `docker compose up` made from `compose.yaml` of Workmate, as [above](#with-a-server), and that Docker Compose would make the same way again now. So if you change `compose.yaml` or `.env`, first run `docker compose up -d` yourself. If something does not fit, nothing is put ready and it says what. The way with your own commands still works then. If the new version does not work, the old server comes back by itself, and it stays in Docker as `workmate-server:before`. The volume with your data is never touched.

Your conversations are never put back to an older state. The settings of the app only are if the new app never linked, and if nothing in them changed that could be a right: what you switched off meanwhile stays off.

## Release it

Only for the owner of the project. GitHub builds, signs and publishes a release. Press **Run workflow** at [the workflow release](https://github.com/leonx03/workmate/actions/workflows/release.yml), or run `gh workflow run release.yml`. The checks of the newest `main` have to be green. After that first one it also releases at night, if something changed for people.

- **It needs a key**, which is made once, from your own copy of `main`: `go run ./cmd/workmate-release-key`. It needs [`gh`](https://cli.github.com), signed in as the owner. The private half goes straight to GitHub and nobody has a copy. Put the line that it prints in `internal/release/keys.go`.
- **It failed?** Nothing is released then. The run says why, and you can start it again.
- **No release of the night?** The run says why. Mostly nothing changed for people, or the checks were not green.
- **Who can act as you at GitHub can release**, also an agent that uses your account. So keep that account safe.

[How a release is made](docs/plan.md#how-a-release-is-made) says what each step does. `workmate-release` is for an own key of the owner, and [not in use](docs/plan.md#how-the-owner-releases).

## Test it

`go test ./...` takes some minutes. `go test -tags check -v ./check` tries everything together: the server in its container, the app, Claude Code and a phone, on a made-up network with a fake model. It also lets the agents try to get out of the sandbox.

GitHub runs all of it for each pull request, in parts beside each other: `linux` and `windows` are green only when all their parts are. On `main` it only builds the programs if a pull request was green already with exactly the same files; else, and once each night, it runs all of it there too. A newer commit on a pull request stops the run of the one before. The tests go in parts, on Linux and on Windows: `go run ./check/part 1 4` runs the first of four parts of `go test ./...`. They are dealt out by the time that each test took at GitHub before, from `check/part/times.txt`, and run in short rounds beside each other. A new test is in one part by itself. If the parts take unequal time, measure again: `check/part/main.go` says how. In parts too are the pictures of the page: `node check/look.js --part 1 2`. On GitHub, all tests are built with the tags of the app that people get. To do the same here: `go test -tags "$(cat cmd/workmate/tags)" ./...`.

No Go on the computer? `sh check/go.sh 'go test ./internal/...'` runs it in a container. Its caches are Docker volumes on disk and nothing goes to `/tmp`, which is memory on many Linux systems.

## Read more

- [The plan](docs/plan.md): how it works, what comes first and what is not proven yet
- [The brandbook](design/): what Workmate looks and sounds like; open `design/brandbook.html` in a browser
- [The prototype](prototype/): open `prototype/index.html` in a browser. Its text is in Dutch

## Licence

[MIT](LICENSE)
