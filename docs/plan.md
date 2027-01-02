# Plan

Status on 23 December 2026: version 0.1 is built and works from a real phone on mobile data. Version 0.2, and the folder rights and the sandbox of 0.5, are built and pass their checks on a made-up network. ChatGPT and local models were only tried with a fake model.

**Workmate is one small codebase with two downloads: an app for the computers you work on, and a server that keeps the sessions.** The app starts agents that already exist (Claude Code, Codex). The server keeps every conversation itself, so another computer or model can go on with it.

## Parts

What the words mean is in the [glossary](glossary.md).

```mermaid
flowchart LR
  phone["Phone or tablet: browser only"] --> server
  a["Computer A: workmate app"] -->|connects out| server["workmate-server: sessions, page, rules"]
  b["Computer B: workmate app"] -->|connects out| server
  a --> fa["linked folders and agents on A"]
  b --> fb["linked folders and agents on B"]
```

| Part | Does | Does not |
| --- | --- | --- |
| **App** (`workmate`) | Shows the screen, links folders, starts agents on that computer. Stays in the system tray, so work goes on when the window closes | Open a port |
| **Server** (`workmate-server`) | Keeps sessions and file snapshots, serves the page to phones, passes messages, checks who may do what | Run agents, or see folders of the computer it runs on |
| **Phone** | Opens the page in the browser | Need a Workmate app |

**Does every computer need a server? No.** With more computers or a phone there is one server. Every computer that runs agents has the app, and the app connects out to the server. No open port, no port forwarding and no address to type on each computer.

The app can also be the server, for someone with one computer. It is the same server code [inside the app](#the-server-inside-the-app), and it needs no Tailscale. [The first start](#the-first-start) asks where you want to work. Moving work from there to a separate server comes later.

## Installing

| | How | Needs |
| --- | --- | --- |
| App on Windows | Download `workmate.exe` and open it. It [asks once](#the-first-install-on-windows) whether it may be put on the computer | Nothing else. The window uses WebView2, which is part of Windows 11 |
| App on Linux | Package or one file | WebKitGTK 6, or use the page in a browser instead |
| Server with Docker | One container with one data volume. No published port | Docker, on Windows or Linux |
| Server without Docker | One file, started as a background service | Nothing else |
| macOS | Later. The server part builds for it, but nothing is tested there | |

The app runs directly on the computer and not in a container, because it has to reach the linked folders and the sign-ins of the agents. The server fits well in a container: it only needs its own data folder.

Someone who works on one computer needs only the app. The two rows for a server are for more computers, or for a phone.

A container stops with the computer it runs on. While that computer is off, the page cannot be opened and nothing can be taken over. For taking over at any time, the server belongs on a computer that is always on.

### The first install on Windows

There is no installer. The program that somebody downloaded asks **Put Workmate on this computer?**, with **Install** and **Only open it**. The code is in `cmd/workmate/install.go`, and what Windows does for it in `install_windows.go`.

**Who gets the question:** only a program that does not stand in its place, on a computer without settings, and without `WORKMATE_DIR`. Anything in the folder of the settings counts, also what cannot be read. So who used Workmate before is never asked, and neither is an app that an update starts. Who closes the window is asked again the next time, and nothing was kept until then: the question comes before any setting is made and before anything of the network begins.

**Install**, for the one user and without an administrator:

| What | Where |
| --- | --- |
| The program | `%LocalAppData%\Programs\Workmate\workmate.exe`, whatever the download was called |
| Start menu | `Workmate` |
| App Paths | So `start workmate` in a terminal opens it too, and no path needs to change |
| List of installed apps | Without a version or a size, because an update replaces only the program and would leave a wrong one there. Settings shows the version |

- **Whole or not at all.** The files are first copied under another name. What fails is taken back, and one sentence says why: the disk is full, the Workmate in that place is in use, or the Start menu cannot be written. After a cut the question comes again, and Install makes it whole.
- **Only the program that the person opened comes along.** A `workmate-admin.exe` beside the download is left where it is and not named: a web page can put a file in that folder, and the app starts [this helper](#administrator-rights-on-windows) as administrator. Without it all works but the setup of Admin, which says that the file is missing and what to do. An update lays the one beside the app that matches it.
- **The mark of a download stays behind**, so Windows warns at the first start and not at each one from the Start menu.
- **One at a time.** The window of the question opens the other program with `-open` and closes. That one waits until the first has ended.
- **Only open it** does the same with the program where it is, and installs nothing. After that there are settings, so the question does not come back.

**Remove** is in the list of installed apps, which starts the program with `-remove`. It asks once and says where the settings, sign-ins, sessions and files stay: `%AppData%\workmate`. It takes away the entries, the program, and what updates left there, such as the helper for Admin. Other files in that folder stay, and so does what the browser engine keeps of the window, in `%AppData%\workmate.exe`.

- It refuses while Workmate is open, while an update is not over, and while the helper for Admin is set up: only the app can take that off, with **Remove the helper** in Settings.
- Windows does not let a program delete itself. So it moves to the folder for temporary files, and `cmd.exe` deletes it there once it has ended.

**Who has settings already** is never asked: after **Only open it**, after removing, and with a build of their own. For them Settings has a row **Put Workmate on this computer** under This computer, with **Install**. It does the same install, and stands there only in the window of the app, on Windows, while the program that runs is not in its place, none is installed, and there is no `WORKMATE_DIR`. No server has the route, so no phone and no other computer can press it. While a session has the mouse, the app refuses it.

- **Nothing stops.** The row copies the program and makes the entries, and the window that is open goes on, with its sessions. It then says to quit Workmate in its tray, when no session is at work, and to open it from the Start menu. Until then the Start menu shows the window that is open: there is never more than one, so never two on the same settings.
- **There are two copies after it**, and the row says so. The entries of Windows belong to the installed one. A link, a script or a start at sign-in that somebody made goes on with the other one. An update goes to the one that is open, and that of an own script to the one that it names.
- **What a person made stays.** If the Start menu, App Paths or the list of installed apps has a Workmate that leads elsewhere, nothing is installed and the row says where it leads.
- **Never over a newer one.** If a program stands in the place that was not installed, the times of the commits decide, as for [an own build](#the-proof-of-a-release). If one of them has no time and they are not the same file, nothing is installed.
- The helper for Admin works with one program. If it is set up, the row says to remove it before going on with the installed one.
- What only the window keeps, such as Light or dark, is by the name of the program file. So it begins anew if the download had another name than `workmate.exe`.

The tests use a made-up place and registry. Only `TestRealInstall` does it for real: it presses the buttons of the program that people download, also the one in Settings, updates it with `workmate-update` and removes it. It runs in `windows-build` at GitHub, and nowhere without `WORKMATE_TEST_INSTALL=1`.

### The intended setup

A computer you work on gets the app. A computer that is always on gets only `workmate-server`.

You can start with both on one computer: the app, and the server in a container beside it. Moving the server later takes three steps: stop it, copy its data folder to the other computer, start it there. Its network identity is in that folder, so the address and the linked computers stay the same. The old server must not start again with its copy of that folder: nothing can [stop it](#never-lose-anything).

## Testing without a release

During development the server runs in a container on a computer you work on. That container stands in for the always-on server, so a change can be tried there without release steps.

- **One command.** `docker compose up --build -d` builds the server from the working copy and replaces the running one. No version number, no release, no installer. The data volume stays.
- **The same everywhere.** One image and one compose file for both places. Only a small settings file differs: the name on the network and where the data goes. The always-on server runs an image that passed the test, not a new build of it.
- **Its own name and data.** Once there is a real server, the test server uses another name, such as `workmate-test`, and its own volume. A test can then never touch real sessions.
- **A quick check after starting.** A script opens the page, links a test app, sends a message through a fake model, restarts the container and checks that the session is still there. It needs no account and no tokens. It is `go test -tags check -v ./check`, and it runs the real Claude Code and the real Codex.
- **No window of the firewall.** Windows asks a person about each new program that listens on more than the computer itself, and each test program is new. So tests listen on 127.0.0.1. What cannot, such as the network library, first calls `internal/madeup`: on Windows that skips the test, unless `WORKMATE_TEST_LISTEN=1`. GitHub has that setting and runs them all. A test that goes around it fails the checks.
- **What a broken-off run leaves behind.** The tests of the app and those in `check` keep all their temporary files in one folder with a name and a mark that nothing else has, and so does `check/part`. Each such run first takes away the folders with both that are older than a day. It follows no link, also not one that comes in the place of the folder meanwhile. It passes over a folder that is not of this user, or that others may write to, and one that a run still holds: that has a lock, which the system lets go of when the run ends. What cannot go stays for the next run, and fails no test. Folders without the mark, also those from before it, are for a person.
- **Not twice.** After a merge, `main` often has exactly the files that the pull request was tested with. Then the checks there only build the programs, so people can still take them from `main`. The run of a pull request leaves the name of the commit that it tested behind, and `check/green` asks GitHub whether that is a merge of the same head, with the same tree. It counts only a green run of `build.yml`, for a pull request from this repository. In doubt all runs. Once each night all runs on `main`, whatever was left out, because the agents and browsers that the checks fetch change without a change here.
- **The app alone, without a network.** `TestAlone` is there twice. The one in `internal/app` runs everywhere, with a made-up agent. The one in `check` has the real Claude Code and a real browser, and goes from the first question to an answer. It only runs in a network of its own with nothing but loopback, and fails anywhere else, so it cannot pass by mistake. `build.yml` makes that network, and also starts the real program in one, on an empty folder.

What a container on a work computer does not show honestly:

| Difference | Why it matters | Where it is tested |
| --- | --- | --- |
| Network. Docker on Windows runs inside WSL 2, behind extra layers | Speed, and whether devices connect directly or through a relay, can differ | On the always-on computer, before 0.5 |
| It sleeps, restarts and stops with the computer. WSL can also stop when nothing uses it | A dropped connection may be the computer and not a fault in Workmate | A run of several days on the always-on computer |
| App and server share one computer | A cut connection or a server that is off looks different when they are apart. Memory and disk are shared too | Taking over is always tested with a second computer |
| Disk. A volume in WSL behaves differently from a server disk after a power cut | Saved sessions must survive one | A hard stop during writing, on the always-on computer |
| Processor. An always-on computer may be ARM | The image must exist for both | Built for both kinds each time |

The page and the connection use the same path in both places, because the server makes its own network connection and publishes no port.

**A session without a folder has a check of its own**, `TestApart`, because no container has the home folder of a person. It runs the real app, server and Claude Code with the fake model, and a made-up home folder. A session is refused, a person switches it on, and it starts from a phone and makes a file in its own folder. It reads its own skill and a long answer that was kept, and nothing else in those closed folders. Then it is switched off while it works, which stops it and the command that it runs. GitHub runs it on Linux and on Windows.

## Linking a computer

### The first start

An app that nobody used yet asks three things, one on each page. On Windows [another question](#the-first-install-on-windows) can come before these.

1. **Where do you want to work?** On this computer, or with a Workmate server that you already have.
2. **Where is your work?** The work folder. **Back** goes to the first question, as long as [the choice can change](#the-server-inside-the-app).
3. **Who does the work?** Claude, ChatGPT or a model of your own. If Claude Code or Codex is not on the computer, the page says so and opens the page of its maker that tells how to install it. Workmate installs neither. This one can wait: **Later, in Settings**.

Then the usual page is there, with what is still open in a few lines: no account yet, and [how agents work](#how-agents-work-on-a-computer), which asks first until you choose.

Whoever chooses a server gives its name and signs in to Tailscale. These pages stay, with **Choose again**, until the computer was linked for the first time. The page asks and shows; the app decides. It refuses each of these steps while a session uses the [desktop](#the-desktop), and a choice that would put other data over work that is there.

A computer that uses a server already sees none of this, and nothing else on its page changed.

### A computer with a server

1. Install the app and choose **Use my server**, if it asks.
2. Sign in to Tailscale once in the browser that opens.
3. Approve the new computer on a device that is already linked. The first one is approved on the server itself.
4. Add your accounts in **Settings** on that computer. See [Models](#models).

There are no passwords or codes to copy. Workmate carries its own connection through Tailscale's library, so a computer does not need Tailscale installed. A phone does need the Tailscale app, switched on. That connection starts with the first request to a server, so an app that uses none does not start it.

The server knows each app by its own network identity and an own key made at the first start. Removing a computer in the settings makes that key worthless. It also takes away the ticks of that computer for [tools](#tools). Linked again it begins with all tools off, and its yes from before does not count.

**Without a connection** the window says so, and after 15 seconds also why, as far as the app can know, and what to do: not signed in to Tailscale or not approved there, the name is not found, no answer, refused, an error from the server, the disk of the server is full, can only be read or gives errors, or the part for Tailscale does not start. That last one does not end the app. It does not guess: a computer that is off and a server that hangs both give no answer. The app keeps trying each second, and gives each try 10 seconds for the first answer. The last error and its time stay in `/app/status` until there is a link again.

**A disk that can only be read** is what a Linux makes of its own disk once it cannot write to it, such as in a virtual machine or WSL when the drive of the computer under it is full. Then nothing is kept until that system starts again, and making room alone does not help. So the server has an answer of its own for it, and another one for a disk that gives errors, beside the one for a full disk. What the page says is the same for each thing that is written: what is wrong, to check that drive, and to start that system again. It does not need the log, which can be on the same disk. It names no system, because a server in a container does not know the one around it.

The app also keeps `workmate.log` in its data folder: start, stop, link up and down, and each new error. At 128 KB it becomes `workmate.old.log`, in the place of the one before, and a new one begins. It holds no text of conversations, no keys and no addresses that were asked for.

### The server inside the app

The app can carry the server itself, so that it works alone. A person chooses that at [the first start](#the-first-start).

- **No address.** App and server talk over a connection in the memory of the program. There is no port, also not on the computer itself, where every other program could knock. Only [an update](#with-sessions-at-work) comes in from outside, over a socket in the folder that knows nothing else.
- **Who is the person.** There are two ends, and only this program holds them: one for the app, with all that an agent can bring about, and one for its window. The window has the number of the app and may also do what a phone may, such as deleting sessions and shared files, each after a question. Only the connection says which end it is, never a header, a key or a name in a request.
- **An agent with the mouse is not the person.** While a session uses the [desktop](#the-desktop), the window goes through the end of the app, which may not do those things. The page says so, and what to do: stop that session first.
- **The desktop stays closed to the window**: its picture, and Go on, Skip and Take over. An agent with the mouse could press them, and who sits there sees the screen already.
- The only computer cannot be removed.

**Where the work is** stands in `config.json` of the app as `home`:

| `home` | Means |
| --- | --- |
| `server` | With a server on the network. Every computer from before this word has this |
| `here` | On this computer, in the folder `server` beside `config.json`. It has the same files as the data folder of `workmate-server` |
| `ask` | Nobody chose yet. Nothing starts and nothing is asked of a network. Only for a program that asks (`Options.Ask`), as `cmd/workmate` does |

- An older version drops that word when it saves. So without it the folder tells: with sessions in `server` it is `here`. Going back a version and forward again then does not end with an empty Workmate.
- **The choice can change as long as nothing can get lost by it**: away from a server only if this computer was never linked, and away from `here` only if there is no session, note, shared file or step that waits. The app checks that itself. It moves no work and removes none. As long as it can change, **Settings** has **Use my server instead**.
- **Settings, Where your work is kept** gives the path of that folder, and says that there is no copy anywhere else.
- **The page names no phone and no server** where there is none: a question that waits for the mouse says to stop that session, and a session does not wait for a computer that is not reachable but for this one to be ready.
- **Something wrong with the data** does not end the app. The window says what: another Workmate uses the same data, a file cannot be read, or the disk is full, can only be read or gives errors. Nothing is changed, and it goes on by itself once that is over.
- **Agents that work directly on the computer** have the conversations and notes within reach there. Their tools for reading and writing are refused in that folder, as in all of the settings of Workmate. A command that names it asks a person each time, under every choice of [how agents work](#how-agents-work-on-a-computer), and cannot be approved for longer. Workmate only reads the text of a command, so that is a warning and [no wall](#reading). **This is less of a wall than a server on another computer.**
- There is no copy of that folder yet.

## Linking folders

**One work folder.** At the first start you choose one folder for all your work, on the disk that you want. Workmate shows [the folders in it](#folders-and-groups-in-the-list), and a session can start in each of them. Workmate only knows that folder and, from before, folders that were linked one by one. Linking more of those is out of sight for now; the code for it stays, for folders on other computers. If you choose another work folder, the rights move along, and sessions in the old one stop. A whole disk or your home folder can be linked too. What holds sign-ins or keys cannot, and [stays closed](#reading) inside a larger folder.

**The folder in which a session starts decides.** The only sessions without a linked one are [those that a person allowed on that computer](#sessions-without-a-folder). For each folder you set:

- where sessions work: in the [sandbox](#sandbox), directly on the computer, or both. With both, a session works directly on the computer, unless you choose the sandbox for it
- whether each account may work there: [yes, ask first, or never](#yes-ask-first-or-never), and where needed for one model apart
- for each account: change files, run commands, use the internet and push, each with yes, ask each time, or no

**Behind the gear of a folder**, next to its name in the [second sidebar](#folders-and-groups-in-the-list), is everything about that folder on one page: what new sessions begin with, the rules above, and its [notes](#instructions-skills-and-memory). The same rules are in **Settings, Folders**.

**What a new session begins with.** For each folder you can choose the model with its effort, the account, where the session works, and its kind: ordinary or lead. You can still choose something else on the page of a new session, and that counts for that session only: the page remembers the last model and effort, but not the account. A folder without a choice of its own follows the nearest folder around it that has one, as a whole. So choosing only an account in it copies the rest to it, and the page says so. If you take that account away again and nothing else differs, it follows again. The server keeps it by the [name](#linking-folders) of the folder, with accounts by kind and name, so it counts on every computer. It gives no rights. A model that is not there is passed over. **The account** goes by itself: without a choice for it, a folder follows the nearest folder around it that has one, and else [the computer](#how-agents-work-on-a-computer), also if it chose its own model or place. Automatic is such a choice too. It is the only part that also counts for a session that a [coordinator or lead](#coordinator-and-lead) starts. [You choose](#models) says when a set account does not count; the page then says why. **The place** is directly on the computer, unless the folder begins in the sandbox or you tick **Work in the sandbox** on that page. That choice counts for one session, and another folder begins again. A place that the rules do not allow is not replaced: the page says which rule or setting that is, and nothing starts before you choose what is allowed or take another folder. An agent cannot change it. This is only for that page: a session that a coordinator or lead starts does not use the model, the place or the kind, and works where the one that starts it does. So a folder where every session has to be in the sandbox, or has to use the VPN, needs a rule: switch off **Directly on the computer** in the rules of that folder. A start in the sandbox is not enough.

**A folder follows the one around it.** The rights of a folder are its own, or those of the nearest folder around it that has its own. In **Settings, Folders** you give a folder its own rules. From then on [what you set there](#how-agents-work-on-a-computer) counts there, and all else still follows. Taking own rules away counts as giving more if the folder around it allows more, and also if a session in the folder around it can read there without a question from then on, where it could not before. That goes for every kind of account, wherever it came from that it asked: a rule of the folder, one of the folder around it, the choice Ask first, or a yes that is only for the models of that moment. Then it is only possible in the Workmate window on that computer, and a phone or another device gets a no that says so. In all other cases those can do it too. A session higher up keeps to the rules of the folders below when it changes files there directly on the computer: what is [never](#yes-ask-first-or-never) there gets a no, and what asks first there asks for each change.

**Not a way out.** The app checks the folder of a session by its real path, for each message: a link, `..`, or a folder of git or of Workmate itself does not count as a folder in the work folder.

What nobody set goes by [how agents work on the computer](#how-agents-work-on-a-computer). Until a person chose that, the work folder of a new computer begins with both places on, and [one from before](#how-agents-work-on-a-computer) with only the sandbox. Your local models may work there: files, and commands in the sandbox, go without a question. The internet, pushing and each command directly on the computer ask, the last one [unless a person turned on auto mode](#how-agents-work-on-a-computer) for that account. Outside accounts ask first. A [tool](#tools) has rights of its own, apart from those of the folder, and never opens a folder.

| | In the sandbox | Directly on the computer |
| --- | --- | --- |
| Read files | In its own copy. Elsewhere [only after a yes](#reading) | In the folder and all that is below it. Elsewhere [only after a yes](#reading) |
| Change files | In its own copy, nowhere else | In its own copy, and in the folder for its own loose files. Elsewhere, and in the files of git itself, it asks, unless commands [go on by themselves](#how-agents-work-on-a-computer) |
| Run commands | Yes means without a question: the sandbox is the wall | Asks, also with yes, because there is no wall, unless agents [go on by themselves](#how-agents-work-on-a-computer) or you approved [its kind](#not-asking-again). Claude Code runs a command that only reads in the folder itself without a question |
| Use the internet | No means closed. Ask means once for each host and session, also after a start of the app | Only for the agent's own tools; a command that you approve can do it anyway |
| Push | Through Workmate only. The sign-in stays outside | Through Workmate, or with a command that you approve |
| [Use the desktop](#the-desktop) | Never | Never, or ask for each task |

A command can change files, so it never gets more than the right to change files. The levels are looked up for each action, so a change counts at once, also in a session that is busy. Whoever loses the folder is stopped.

Switching off the sandbox or direct work therefore stops the sessions that are at work there, also in the middle of a turn. The page first says how many that are, and a no changes nothing. It counts the folders inside that follow the folder, and for direct work also other computers that are on and have the folder, because that counts there too. The same session goes on with your next message once that place is allowed again.

Taking own rules away and putting the setup back say the same if a place to work goes away with it. Not counted there: sessions that stop because their account or model gets less. Nowhere counted: a session whose turn has ended. Its agent goes too, and a command that it left running in the background ends with it, within some 10 seconds. The conversation says so then.

### How agents work on a computer

One choice for each computer, on top of **Settings** in its own window. It counts for all folders, accounts and models, also those that come later.

| Where nobody set anything | Go on by themselves | Ask first | Only in the sandbox |
| --- | --- | --- | --- |
| Where sessions work | in the sandbox and directly | the same; [on a computer from before](#how-agents-work-on-a-computer) only in the sandbox until a person allows more | in the sandbox, also where a folder says otherwise |
| Starting with an account or model | goes on | asks once in each session | goes on |
| Changing files, commands in the sandbox | go on | go on; in a home folder or on a whole disk they ask | go on |
| The internet, pushing | go on | ask | go on |
| Commands directly on the computer | go on, unless one of the four rights asks there | ask; where a person turned on auto mode for an account they go on | not possible |
| [Use from sessions](#another-computer-from-a-session) | on | stays as it was | off |
| [The desktop](#the-desktop) | with its switch on, each task asks | the same | not possible |

- **Only a person in the window of that computer chooses.** No agent can propose it, and no phone and no server can change it. What opens direct work asks once more, because there is no wall directly on the computer: Go on by themselves, and Ask first where it was not possible yet. Ask first also asks where a rule for auto mode lets commands go on.
- **What a person set in a folder counts there, under each choice.** Such a thing has a mark. All that has no mark follows the nearest folder around it that has one for it, or else the choice. A yes that says the same as that is no rule. The list on top of Settings shows each folder with a rule, with a button to take the rules away. Taking one away can give more, so it is only possible there.
- **The desktop has a switch of its own.** No choice gives it to an account. With the switch on every account may ask for it, also a new one and in a new folder. Never is a rule of a folder like the others, with a mark, and the folders in it follow.
- **A folder only for some accounts** stays that: an account that is added later gets never there.
- **From elsewhere.** A session keeps to the rules of another linked folder. What is never there is refused, without a question. What asks there asks, and a person can say yes to it for that session. So does a folder that is only in the sandbox, or where commands ask, for a session directly on the computer. This also counts for a command that names a path in that folder, as far as the text shows it. The message of a commit and a text to look for do not count. **It is no wall**, as with all that goes directly on the computer.
- **The account for new sessions** is a line of its own under that choice, if there are two or more accounts of Claude or of ChatGPT: Automatic, as it is from the start, or one account. It says which folders have [another one](#linking-folders). Only the window of that computer changes it, and no agent can propose it. The server keeps it with that computer, so it goes when the computer is removed. Directly on the computer there is no wall around it.
- **What still asks** when they go on by themselves is under [who goes on by themselves](#who-goes-on-by-themselves).

**How it is kept.** `mode`, `chosen` and `direct` are in the configuration of the app. The marks are in `set` of each folder, by account, and under the empty name for the folder itself. The app fills in all the rest in the same list of folders as before. So what looks up a right, an older server and an older page have nothing to do with this.

**The first start with this.** A computer that was there already gets the choice that fits it, once:

- Go on by themselves, if an account had it all in the work folder: direct work, auto mode, all commands, and yes for everything. Else Ask first.
- Nobody gets more by that. Each never stays never, and what differs from the choice gets a mark. Who asked first there, or was not set, still asks first.
- Auto mode without all commands lets commands directly on the computer ask, because auto mode now means that they go on.
- **It is not confirmed until a person presses Continue** or chooses something else. Until then a new account or folder begins as it did, Use from sessions stays as it was, and a command that names a place with sign-ins asks. After it, such a command goes on where commands go on, so also in another folder. The file tools never reach those places.

**Ask first gave only the sandbox before**, and an update changes no rights. It gives direct work too:

- On a new computer, from its very first start: nobody had less there. A folder that is linked before a person chose has both places too.
- On a computer from before, after a person presses **Also allow direct work** on top of Settings, or changes from another choice to Ask first. The page says first what that opens, and in which folders. Pressing Continue does not open it. A folder with a rule for the place keeps that.
- **A rule for auto mode stays too**, also one from when the folder was only in the sandbox. Then commands of that account go on directly on the computer, and nobody looks first. So the question names each folder and account for which that is so, apart from where each command asks. The app works that list out from the rights as they will be, and the page sends back what it showed. If it is not the same any more, nothing opens and the page shows the new one.
- It is in `direct`. Without it, or with a choice that the app does not know, sessions stay in the sandbox. An older app does not know it, and fills in only the sandbox at its next change. If it saved the configuration, this one does so at its start, so that the page and the folders say the same. An older page does not send it, so it opens nothing.
- Under Go on by themselves a folder that is linked before a person confirmed that still begins with only the sandbox.

The history of the setup keeps the choice too, and Put back puts it back. A line from before there was a choice comes back with marks under the choice of now.

### Sessions without a folder

A session can also work directly on a computer without a linked folder, for work that belongs to the computer and not to a project. It came with [#133](https://github.com/leonx03/workmate/issues/133).

- **Off, until a person chooses accounts.** That is so for every computer, also a new one. An empty list is off. An account that comes later is not in it.
- **Only in the window of that computer.** It is no change of the setup like the others, so no agent can propose it, and no phone and no server can carry it. While a session uses the desktop, the window does not take it either. The server hears which accounts may, and where the folders of these sessions are.
- **Only where direct work is on.** With Only in the sandbox nobody may, and also with an Ask first that [gives only the sandbox](#how-agents-work-on-a-computer). The choice of accounts is kept meanwhile, and counts again when direct work is back.
- **Put back only takes away.** Of what the older setup says and what counts now, the narrower counts.

It is in `apart` of the configuration of the app and of its history. An older app does not know it and drops it, so after that it is off.

**The switch** is **Sessions without a folder**, in Settings in that window, under Use from sessions. It opens a choice: which accounts may do this. Ticked beforehand are those that no linked folder is closed to; at another one stands which folder that is. Above them the page says what such a session can change and read, that the provider of its model sees what it reads, whether anybody looks first, and for which of the ticked accounts if that is not the same for all, and that a command can get around a folder that you closed. What you ticked, and what you typed elsewhere in Settings, stays while the page changes. On, it names the accounts, with **Change** beside it. If switching it off or taking an account out stops work, the page asks that first. So it does when an older setup is put back, or when a linked folder around these sessions loses direct work. With Only in the sandbox it is off and says why.

**Where it works.** Each has a new, empty folder of its own: `workmate-sessions` in your home folder, and in it the first 8 characters of the name of the session. The app makes that name itself and refuses a message with any other folder, a link in its place, a folder with something in it already, a role, a branch or the sandbox. It never works in the home folder itself, because then all your files would count as its own. A session never changes between with and without a linked folder. If its folder is gone, it says so and does not get a new one.

**Who starts one.** Only a person: from the Workmate window of a linked computer, or from a device that may approve. A browser on a computer with agents may not, because an agent could be using it. That goes for each thing that gives its agent work: starting, a message, going on and summarising.

- The request says so with `apart`, and names no folder, role or sandbox. The server makes the name of the folder from what the computer tells and the name of the session, and marks the session. That mark is in its first step, goes along with each message, and never changes.
- **Only a chosen account.** The server refuses another one. Automatic only chooses among those that may, also if another one has more left. That goes for work that goes on by itself after [a usage limit](#a-usage-limit) too; without a linked folder around it, that only goes on with its own account. If a linked folder around it refuses an account, or only allows the sandbox, that counts here too.
- **It says what is wrong**: that the computer is not reachable, that Workmate has to be updated there first, or that a person has to switch it on there, and where. The app looks at all of this once more by itself, so the server cannot let anybody in.
- **No session starts or reaches one.** A coordinator or lead cannot start work in its folder, and does not see, read, write to, stop or archive it, also not with the home folder linked.
- An app from before this never gets a message of such a session, because it would take it for one in a linked folder. The message waits until that app is updated.

**On the page.** The choice of a folder for [a new session](#folders-and-groups-in-the-list) ends with **No folder**, with the name of the computer if there is more than one. The page of a computer has **+ New session** for it too. If nothing is linked, that page offers **Start without a folder** beside the way to link one.

- The form then has no place, role or new folder to choose. It offers only the accounts that may, and says that the session gets a new, empty folder and can use the rest of that computer.
- **If it cannot, the form says why and what to do**: this is not switched on yet, that computer is not reachable, Workmate has to be updated there, or no chosen account can do it because of a linked folder around it. Only the window of that computer has a button to its Settings, and comes back to the form after it. A form that was open stays where it is, with what you typed and added, and begins to work when the switch goes on. It sends nothing before that.
- **The choice stays with what you typed.** On each way out of the form and back, also after the page loaded itself again, it has the same place, account and model. That stands in its step in the history of the browser. A new form that still holds a text or a file for "No folder" begins there too. If its computer is gone, it sends nothing until you choose a place. So what was meant to go without a folder never becomes an ordinary session by itself.
- The session says "no folder" where others name theirs. Where it works is under that line. A line at its top says why it cannot go on: it is switched off, its account may not any more, or its folder is gone.

**What it may do.** The app makes the rights of that folder anew each time it judges something, and they are nowhere to set or to see as those of a folder:

- An account that was not chosen may do nothing, also if a linked folder around it says yes.
- For all else it goes as in a linked folder without rules of its own: by [the setting of the computer](#how-agents-work-on-a-computer). Until a person confirmed that setting, everything asks. A yes can count once or for the session. **Always** is not possible: there is no folder to keep it with.
- If a linked folder lies around it, such as the home folder, its rules count too: never, ask first, only the sandbox, and staying away from GitHub. Auto mode counts too: if commands of an account [go on by themselves](#who-goes-on-by-themselves) in the home folder, they also do that here, even if the choice for the computer is Ask first. The switch, the form and the question before the start say so. Other things that you approved for good there do not count here. That goes by [every name](#reading) of those folders: if its folder is, by another name, also in a linked folder with stricter rules, no session works there.
- Outside its folder it goes by the same rules as each session directly on the computer: a linked folder that is never for its account gets a no, one that asks gets a question, and [sign-ins and keys](#reading) stay closed. Its agent hears at its start of all those closed places, and not only of what is in its own folder. Two of them hold [files of its own](#reading): the folder of Workmate and that of its account. Of those two it hears only the files right in them, such as a sign-in. For all else there the app decides: it refuses the reading and writing tools what is not the session's own. A command is another matter. One that names a closed place asks until a person confirmed Go on by themselves, and [goes on after that](#how-agents-work-on-a-computer) where commands go on, as in a linked folder. Only Claude Code takes such a list; for Codex the app decides.
- It has no shared files, no coordinator or lead, and no repositories, Workmate merges no pull request for it, and it cannot propose a change of the setup or a note, or put work back. You can add files to a message. It gets the [notes](#instructions-skills-and-memory) that count everywhere, and none of a folder. Another computer and the desktop go as for other direct sessions.
- Another session cannot start in its folder by any name, unless you linked that yourself, and deleting something in it asks.

**What stops it.** Switching it off, taking its account out, or going to only the sandbox stops it at once, also in the middle of a turn. Its next message says why, until it may again.

**Deleting it** takes its folder away if that is empty. With something in it, it stays, and the app tells the server where that is (`left` of a computer): each folder there with something in it whose session is gone. It looks again each minute, so a folder that you clear away is no longer told. Settings lists them under **Folders without a session**. The app cannot tell whether a session left such a folder or you made it there yourself, so the page says that it can be both. Git around its folder is never touched, and git that it makes in there gets no [copy](#a-copy-for-each-session).

**What is a wall here, and what is not.** That nobody but a person at that computer can switch it on, that an account that was not chosen gets nothing, and in which folder it starts: the app holds those, whatever a model says. That it stays out of a folder that is closed to its account is **not a wall**. The reading and writing tools of the agent refuse it, and so does a command that names the folder. A command that hides the path, or a program that opens files by itself, gets past that, as for [each session directly on the computer](#reading). Such a session is only more likely to work outside its own folder. So choose only accounts that you would trust with the whole computer.

### Not asking again

An approval can count for longer than once. A question then says in plain words what else it would allow, such as "commands that begin with git fetch" or "read from docs.example.com".

- **Once**, **for this session**, or **always**: in the folder whose rights count, for that account. Always gives more rights, so it is only possible in the window of that computer. On a phone you can approve once or for the session.
- What you approved for good is with the rights of the folder, under **Without a question**, and in the history of the setup. You can take it back there, also on a phone.
- **A kind is not the exact text**, because agents write each command a little differently. It is the program, with its first word if that matters (`git fetch`, `npm run build`), a site to read from, changing the files of the session, putting files from the sandbox in the folder, or one sort of change in one repository [at GitHub](#github).
- **A yes for searching the web is for searching.** A command in the sandbox reaches a site by a yes for commands at that site, or if the internet is on yes.
- **All parts must be fine.** Workmate reads the command as the shell would. Each command in it needs a kind that you approved. What it cannot tell beforehand is asked each time: the output of another command as an argument, variables from elsewhere, writing to a file with `>`, another shell in it, programs that start what is in their arguments, and `curl` that sends or saves something. In PowerShell it only follows plain words and quotes.
- Directly on the computer, all paths in the command must also be in the folder of the session or in that for temporary files, and not in a place with sign-ins. What asks first or is never in a folder below stays so.
- **A linked folder below** counts as follows. An approved kind goes on there if that folder follows this one. If it has a rule of its own, or follows one in between, with which commands or changing files ask or are never, or with which it is only in the sandbox, a command that names it has no kind: `make -C client` and `cd client && make` ask each time. Its copy in the session's own copy is not that folder.
- A comma can stand between two paths or in the name of one. Workmate reads a word in each of those ways, and every path that comes out has to be fine. A word with so many commas that this takes more than 500 looks asks.
- Pushing with a command, everything of `gh` directly on the computer that does more than read, and merging have no kind. Only [where commands go on](#who-goes-on-by-themselves) there is one for merging and pushing to the main branch, per project.
- An action of a [tool](#tools) has no kind either. It asks as a person chose for that action, on the page of the tool.
- **All commands** can go without a question too: see [below](#all-commands). That also counts for [the use of this computer from a session](#another-computer-from-a-session).

**This is not a wall.** It saves questions; it does not hold a program. `npm test` runs whatever the project says, and an agent can write that. Directly on the computer such a command can reach everything that you can, also the rights that Workmate keeps there. Only the sandbox is a wall.

#### All commands

For one account in one folder you can switch on **All commands directly on the computer**. It does what [auto mode](#auto-mode) does there, and switches that on too. On top of it, a command that deletes or that names a place with sign-ins and keys goes on. Nobody looks first. It counts as long as none of the four rights asks, and running commands and changing files are both on yes.

- The file tools of the agent, and `read_outside`, also read and write outside the folder of the session. They still refuse sign-ins and keys, and a folder where this account may never work. A linked folder where it asks first keeps asking.
- The merge tool of a [coordinator or lead](#coordinator-and-lead) goes by [the project](#who-goes-on-by-themselves), where pushing is on yes: for that session, and in the folder of the pull request, where commands go on too. For a lead under a coordinator that has to be so for both.

What still asks:

1. Changing rights, instructions, skills and memory. An agent never widens its own rights. Remembering things goes on by itself only in [auto mode](#auto-mode).
2. A release, and a merge or a push to the main branch, as [below](#who-goes-on-by-themselves).
3. Whether an account or model may work here at all, and starting a session with less of a wall.
4. What is about others: another computer, a file from a session on a local model, and what such a session tells others.
5. The internet, for the agent's own tools, if that is on ask.
6. A place that cannot be told, such as a link that leads nowhere.
7. An action of a [tool](#tools), as a person chose for that action on the page of the tool.
8. Using the [desktop](#the-desktop) with the tool of Workmate, for each task. A session that left the sandbox does not get it at all.

What is on never stays never, and a folder that is [unlinked from GitHub](#linked-to-github-or-not) stays that. A deeper folder with rules of its own has a switch of its own. Only a person can switch it on, in the window of that computer; any device can switch it off, and that counts at once. In the sandbox nothing changes, except that a session there can ask once whether it may [leave it](#another-computer-from-a-session).

#### Who goes on by themselves

Commands of an account go on in a folder if auto mode and direct work are on there, changing files and commands are on yes, and the internet and pushing do not ask. That is so everywhere with [Go on by themselves](#how-agents-work-on-a-computer), where nobody set something else. A command directly on the computer goes in this order:

1. What is never is refused, and the agent hears why. A push or a merge follows the right to push of the linked folder where it runs, also if that is another one than the folder of the session. So does a command with `gh` that changes something at GitHub, such as an issue or a pull request; reading there goes on. In a copy of a linked repository, in its clone, and for a command that names it, [the rules of that repository](#repositories-from-github) count. A merge never gets more than the right to change files either, and its refusal says which folder has the rule, if the session may work there. A command that names a folder where the account may not work is refused too.
2. **A release to production asks, each time.** Also in the sandbox, unless the choice is Ask first and the account does not go on there. It cannot be approved for good.
3. **A merge of a pull request, and a push to the main branch, ask until a person chooses Always for that project.** Workmate cannot know whether a merge goes live by itself, because a host can watch the repository from outside. So it asks that: "Does a merge in owner/name go live by itself? Then approve it once each time. If not, choose Always and it never asks here again."
4. A command that names a [folder with a rule of its own](#how-agents-work-on-a-computer) asks if that folder asks.
5. Without all commands, [some deleting](#deleting-in-auto-mode) asks, and so does a command that names a place with sign-ins until a person confirmed the choice.
6. All else goes on, such as pushing another branch, also by force, and opening a pull request. This is about commands and files: each task on the [desktop](#the-desktop) still asks.

**The tools of Workmate go by the same order.** With Go on by themselves, reading outside the folder, using a computer, starting or messaging a session, putting files back and changes at GitHub go on too. What of that leaves the sandbox first asks once whether the session may [leave it](#another-computer-from-a-session).

- **What a release is** stands in one list, `internal/kinds/release.go`: publishing a package or an image, changing infrastructure, a deploy to a host, a script of the project that is called `deploy`, `release` or `publish`, a release or a workflow at GitHub, and pushing a tag. A tag that is sent under another name counts too, and so does one of which the repository shows that it goes along because of `push.followTags`. Not with `--dry-run`, and not if the name of the script has `preview`, `staging`, `dev` or `test` in it. It looks at each program with its own words, so a message or a `grep` with such a word does not ask.
- **The main branch** is the one that `origin/HEAD` names, and also the one that the `HEAD` of the remote names where the push goes, if that is another one. If a remote has no `HEAD` here, `main` and `master` count for it. A merge of a pull request counts whatever branch it goes to. A push of which the branch cannot be told counts too. `HEAD`, and a question to git for the current branch such as `$(git branch --show-current)`, or in PowerShell `(git branch --show-current)`, is the branch that the folder is on, so that asks only on the main branch. A name counts in every way that git can read it, so `main`, `heads/main` and `refs/heads/main` are the same promise, and so are the ways to write a tag. The settings of git count for where a push goes: for one that names no branch, and for a branch that is named without a colon, after a step to another branch by those of that one. If they do not send it to surely one branch, or if the command gives git settings of its own that can change where it goes, it cannot be told. The same is so after a step to another branch that Workmate cannot read.
- **What git does not say asks.** An error of git, or no answer within five seconds, is never a no. So a push asks as one to the main branch if git refuses the folder, if there may be no look in it, if it is not there yet or is no repository, and if branches of a remote are known here but not which one is the main one. Always for the project counts then too, if the project is known. If git does not say whether a name is a tag, that asks as a release, each time. Deleting a branch at GitHub asks too if git does not say what the main branch is; there the main branch of `origin` counts, and that of each remote that leads to the repository of the request.
- **More than one project in a command.** Each merge and push is judged by the folder where it runs: by the branch that the command went to in that copy, and the tags it made in that repository. If it can run in more than one folder, such as after a condition, it is judged in each. A step to another folder or branch counts only where it surely ran before. If it cannot be told which folder or branch it is, it asks. That is so after `popd`, in a function, after a loop that goes elsewhere, and after a step to another branch that may not have run. Where the folder cannot be told, the right to push of each folder that the command goes to counts: if one is never, it is refused. The disk says whether two folders are one repository, only where there may be a look.
- **The project of a merge** is the one of `--repo` or of the address of the pull request, and else the one of the folder. A text in the command, such as that of `--body`, never names it. If the command names two for one merge, another host than GitHub, an option that Workmate does not know, or quotes that can end the text elsewhere, the project cannot be told.
- **Always for a project** counts for every account and in every folder of the computer. It is kept under the empty account name in `always` of a folder. Only a person can give it, in the window of that computer, and any device can take it back. A project that is not at GitHub is named by the address that it is pushed to, without a sign-in, or by its folder. If the project cannot be told, the question can only be approved once.
- **The merge tool** of a coordinator or lead goes by the same Always, also from the sandbox. It still stops if the pull request changed.
- **The folder of a session is never outside.** From the sandbox, `read_outside` in the linked folder where the session was started does not ask, and that does not count as leaving the sandbox. That includes files that git ignores, such as `.env`. Places with sign-ins stay closed, a folder in it that refuses this account stays refused, and one that asks first still asks.
- In the sandbox there is no sign-in to merge or push with, so there only a release asks.

This reads the text of a command, so it is no wall. Only the sandbox is one.

### Auto mode

For one account in one folder you can switch on **auto mode**. It is on everywhere with [Go on by themselves](#how-agents-work-on-a-computer). What would ask then goes on by itself, the same for Claude, ChatGPT and local models: commands, also directly on the computer, files, putting files back, remembering things, and issues, pull requests, comments and labels at GitHub. **As long as changing files, commands, the internet or pushing is on ask, it does not count**, and the page says which one it is. What is on never stays never, and the file tools keep out of places with sign-ins.

A person still decides on:

1. What asks for [who goes on by themselves](#who-goes-on-by-themselves): a release, the main branch, and a folder with a rule of its own.
2. Deleting a branch at GitHub with the tools of Workmate, where the choice is not Go on by themselves; there only deleting the main branch asks. Also files from a session on a local model, and putting back work that removes more than 20 files from a folder without git.
3. Rights, skills and instructions, whether an account or model may work here, and what a session on a local model wants to tell others, also as a memory.
4. Leaving the sandbox, once for each session, and another computer that asks.
5. An action of a [tool](#tools) that asks. Auto mode changes nothing for a tool, in either direction: what asks goes on asking, and what is by itself was that already.
5. Directly on the computer, a command that deletes, except [some of its own](#deleting-in-auto-mode).
6. Using the [desktop](#the-desktop), for each task.

**Words are not enough to ask.** A rule looks at one command at a time, and at what that command does. This counts for a merge where pushing is not on yes, and for a place with sign-ins:

- Only a real merge asks: `gh pr merge`, the address for merging with a method that changes something, and a question to GitHub that merges. Reading whether a pull request can be merged goes on, and so does `git merge-base`.
- Words of two separate commands do not count together, except where a pipe is what the rule is about.
- What a command only says does not count as using a place: the text that `grep` looks for, the message of a commit, the title and text of a pull request or issue, and notes that go to a `.md` or `.txt` file. That is only so if the whole command is `git`, `gh`, `cd`, `echo` and programs that read, and a shell fills in nothing.
- A text that a command only writes to a file is not a command either. For every rule about commands it is left out, and the place that it is written to stays. That is only so directly on the computer, where commands go on by themselves, if the whole command surely does nothing but write files, and if the tool for files might write to each of those places without a question. It knows few forms: in a Unix shell `cat` or `tee` with a text between marks in quotes, and `echo` or `printf` to a file; in PowerShell `Set-Content`, `Add-Content` or `Out-File` with a text between `@'` and `'@`. Beside those there may only be `cd`, `mkdir` and showing something. If it also runs something, if a shell fills in anything, or if it is not sure in which folder it begins, all of the text counts. The question always shows the whole command.
- Where Workmate cannot tell the separate commands, such as with a function or an alias, all of the text counts, as before.

**Each question says why**, in one plain sentence above what it is about: "This is a release to production", or "The folder X has a rule of its own". That counts for every question of Workmate, under each choice, and the line that is left after the answer says it too.

Auto mode gives more rights, so it is switched on in the window of that computer only. Any device can switch it off, and that counts at once. A session shows that it is in auto mode. It stays on until a person switches it off: a restart, another rule or a message from another session does not change it.

It can still be off where you expect it, and then the page says why: who switched it off and when, that it is on for another account than the one at work (also if Workmate [chose that account](#models)), or that the folder has [rules of its own](#linking-folders) in which it is off.

In the sandbox there is a wall, so there every command goes on. It can then also send what is in its copy to any site; set the internet to never if it must not. Directly on the computer Workmate reads only the text of a command, so one that should ask can slip through. The auto modes of the agents themselves let another model of the provider judge each step. Workmate does not use those: local models have none, and the [rights per model](#yes-ask-first-or-never) would not hold for the judge.

#### Deleting in auto mode

Directly on the computer, deleting folders goes on without a question in three places, also as a part of a longer command:

- **The session's own copy.** Everything in it may go, also by a pattern such as `build/*` and also a repository that the session made there. Not the whole copy, nor the `.git` that makes it one: without that, git would work in the linked folder.
- **The folder for temporary files** that Claude Code gives to that conversation (`scratchpad`), except all of it and what holds a repository.
- **What programs make in the linked folder**, for a session that works there itself: `build`, `dist`, `target`, `node_modules`, `coverage`, `__pycache__`, and the folders for a cache of the usual programs, such as `.next` and `.pytest_cache`. Only if git ignores such a folder and holds no file in it, and there is no repository in it. Everything else there asks.

Everywhere, a folder with rules of its own, also its place in the copy, a closed place and the place of another session ask.

**Workmate must be able to tell what goes.** It reads the command step by step: `rm`, `git rm`, `find`, `rimraf` and `Remove-Item`, with the folders that each step can be in, because a `cd` stays for the next one. Claude Code tells for each command in a Unix shell where it starts, and Codex tells it too. If that is not known, as in PowerShell with Claude Code, only a full path will do. It asks if:

- a path is in a variable or in what another command says, or the deletion is in another program, such as a script in the command or `xargs`;
- there is a link on the way to it, or the command makes one first. A link that is itself deleted is no problem: only the link goes. On Windows and in PowerShell it also asks for that, and for a link in the folder that leads out of the copy;
- a program ran before it and the path goes through a folder that is not there yet: that could be a link by then;
- a name is not written as it is on the disk;
- there are more than 200,000 files and folders to look at, or that takes more than five seconds.

**A text is no command.** What a command only says, reads or writes to a file, such as `grep`, a message for `git commit` or the text of a pull request, may have a word for deleting in it. It does count when the same command gives that text to a shell or another program. A single file is no folder: `rm` without an option for folders goes on. What a person [approved before](#not-asking-again), such as all commands or those that begin with `rm`, still goes on by the rules of that.

**Other temporary folders ask**, also if the session made them. Such a name can be of another session by now, and that cannot be told for sure.

**Moving** follows the same rules, for what is moved and for where it goes. Otherwise the work of others would go with the next deletion. So something may be moved inside the own copy and the folder for temporary files, and inside the linked folder by a session that works there, but not into a folder of the list above. A single file that is there may be moved from anywhere, as it may be deleted.

**Throwing away work** that is not committed, such as with `git reset --hard`, goes on only where Workmate knows that it runs in the own copy. **Throwing away a stash and deleting a branch by force always ask**, also from an own copy, because all copies of a repository share these. `git branch -d` goes on: git refuses it for work that is not merged.

This reads the text of a command and then looks at the disk. It is no wall: a program can hide what it deletes, and something else can change the disk between the look and the deletion.

### Yes, ask first, or never

You set this per account, for example your Claude account. Under **Per model** you can let one model differ.

- **Yes**: a session starts without a question.
- **Ask first**: before the agent starts, Workmate asks once in each session, with the account, the model and the folder. Another model in the same session asks again. Before a yes the agent does not run, and its provider sees nothing.
- **Never**: a session cannot start with it, and it does not show in the list of models. A session in a folder above cannot read or change files there with its file tools either, also not after a question.

**Other folders than its own.** The question is about the folder in which the session starts. Repositories that come from a folder around it, and sessions that a coordinator leads in a folder inside it, need a yes there.

**What came later asks first**, unless a person [chose that agents go on](#how-agents-work-on-a-computer), in every folder or only in the sandbox. Then a new model or account goes on, except in a folder that is only for others. Else a yes for an account holds for the models that it has at that moment. A new model, a new account, and a model that Workmate does not know get no more than a question. The folder shows which models are new, with a button to say yes to those too. Short names such as "opus" mean another model after a release, so the rights go by the full name.

**A message that names no model** keeps to the setting of the model that does it. Workmate looks up which one the agent would take by itself, and starts the agent with that name. So another one cannot take its place, a question names it, and its rule counts in every linked folder that the session reaches, also on another computer. If Workmate cannot tell which one it is, or does not know the name in the message, it asks first and says so. In a folder where one of the account is on never, it then refuses: the session does not start there, and one from elsewhere gets nothing there. Where one of a local account asks first, such a model asks first there too, because it can be that one. An earlier yes without a known model changes nothing about that.

**Only these models.** A folder can be kept for some models. Every other one may not work there, also one that comes out later, one that Workmate does not know, and an account that is added later. The card of the folder says which ones may, and has the button for it.

- It is no right of its own, so an older app keeps to it too: each account is on Never in that folder, the models with a tick have a yes, and no later account may come. The app reads it back from that (`internal/rights/models.go`). A folder where later accounts may still come, or where one account asks first, is not one of these.
- The window saves it in one step, with one line in the history. A session at work with another model stops, and one with a tick goes on. Who is refused hears which models may.
- **The page chooses in one step**, with one block and one Save. Accounts of one provider with the same rights share their ticks, and you press which of them go along. Accounts with other rights stand apart, so one tick never gives an account more than the block says. Before you save it says which models get a yes, which accounts may not work there any more, and which sessions stop: those in the folder, those at work directly in a folder around it for which what they reach changes, and those on other computers with the folder. It says that a session elsewhere with a copy of a repository can stop too, because the page cannot see which. The page works that out in the same way as the app (`enforce`, `spread`).
- **Save gives nothing that the block did not show.** News about the rights is drawn at once, also while a tick has the focus. If they changed in a way that the block did not show yet, Save sends nothing, shows it, and you save again.
- **The card reads what counts from the rights that the computer tells**, never from the ticks that were just sent. A choice from a phone first shows as on its way, until all folders that go along are as it makes them. If the folder is not kept for those models after that, or the computer does not say so in time, the card says that. After a refusal the ticks are still there.
- An empty choice, an unknown account and a short name are refused. A model that no account offers any more can keep its tick.
- Folders inside with rules of their own can go along. One where the same models could work gets the choice whole. Any other one only loses what has no tick. If they do not go along, one still follows this folder for each account that has no rule there. It gets no tick by that. So that account can only work there with a model that has a yes in that folder itself. It can have one without anybody having given it there: a folder that is linked inside another one takes over the yes for a model of that moment, and it stays. The card of that folder shows it.
- **Every model** gives the accounts with a tick all their models again. An account where each of those asked first keeps asking. The others stay on Never, and later ones still may not come.
- On other computers with the folder only what was taken away counts. A tick gives no model more there: if it asked first or was on Never on that computer, nothing can work there until a person ticks it in the window of that one. Every model takes nothing away, so nothing of it goes there.
- **The name that was checked.** There the agent starts with the full name of its model, never with a short one such as "opus", which it would look up itself. If only a short name is known, the answer is no, also if that one has a tick. A session elsewhere does not reach the folder with it either, and gets no question. From another computer the name counts that the computer of the session says. If that is another model than here, or an older app there only gives a short name, the answer is no too.
- **Another model is a new agent there.** So is the first message after the folder is kept, or no longer. A message for another model waits for the turn at work, and then a new agent gets it. A session at work with a tick goes on with the agent that it has until its turn ends, and that agent goes then. One at rest goes at once, because it can begin a turn by itself when something in its background ends. What still ran there ends with it, and the conversation says so. The next message goes on with the same conversation. In the sandbox the last commits can stay there until the turn after that. The conversation says so if its sandbox closed before Workmate could look for them.
- **An agent that answers with another model is stopped**, with a reason that names both. Workmate looks at what the agent says of itself, in each answer. A date or a size behind the name, such as `[1m]`, makes no difference; for a local model each difference counts. It only hears that once the other model began to answer, so by then the message and what goes with it have gone to that model already. For helpers nothing is stopped: that another model worked is only told after the turn, as is said below.
- **A session that works in another folder**, and only reaches this one, needs a tick here for its model. Its helpers are not held to that, because that goes by its own folder: there they can use other models, and those can then read what is in this one.
- **A copy of a repository goes with its model.** If a clone is kept for some models, or the folder that it is linked to, a session that has a copy of it does not go on with another model, on the computer and in the sandbox. It hears why, and which models may. One that asks first there may not either, because nobody is asked about a copy: a yes in the window of that computer helps. One at work with such a model stops. The same counts for a clone that is on Never for its account. Leaving out only that copy would be no wall, because a command reaches it and a sandbox holds it. The copy stays as it is, with work that is nowhere else, and the session goes on once a model with a tick does. A lost copy is not made again for another model.
- **A phone** can take ticks away, and can begin with models that may work there already. One that asks first keeps asking, and is still refused for a session with a copy, as is said above. A choice with a model that may not work there now is refused as a whole, and so is Every model: those are for the window of that computer. A computer with agents can do none of it.
- What a phone chooses goes as the narrowings of below, all of them or none, in an order in which no step gives more, wherever it breaks off. The app looks at each one again by its own rights and can refuse it. So the answer to the phone only says that it was sent, and the rights that the computer tells say what came of it. Until that is so, for at most half a minute, a second choice for the same computer is refused (409). It does not wait: the person looks at the folder again and makes it once more. One for another computer goes on.
- **It is one change on the computer**, with one line in the history that puts back all of it. Each narrowing says how many of the same choice still follow, and the app does them together once the last is there. If the connection breaks before that, none counts yet, and all of them come again. An older app does each by itself, and so does a new one if an older server does not say how many follow.
- **An account that is added while a choice is on its way** is not in it, so it keeps the rights that it begins with. The folder is then not kept for some models, though the phone heard that the choice was sent (204). The rights that the computer tells show that, and choosing once more closes that account too.
- **A supervisor** sees in its list of folders which models may work there, and also where single ones never may or ask first. If it starts a session with a model that may not, or writes to one, nothing starts or goes. It hears which models the rules leave, and that only the user can change that. That is no promise: the app decides. So a start that names no model goes on to the app, unless the account may not work there with any. Only a supervisor that does not say its own model starts nothing in a folder that is kept for some, also if its usual model has a tick: the server does not know which one that is. It hears that the user can choose a model for it.

**A turn keeps its account and model.** The rights of a session follow the account and model of the turn at work. A message for another model waits for that turn, and the rights change when its own turn begins, by the rules of that moment. A message for another account is refused while an agent is at work, and then nothing changes. One at rest goes only once it is clear that this account may work there, and that the message is not refused for another reason: the server gives no instructions, the account did not sign in for the sandbox, or git takes the copy of the session for another one. Until then, and after a no, it stays with all that it left running. If a message that waited may not begin any more, only that one is refused, with the reason. What waited behind it goes on in the same order, and the agent keeps what it runs in the background.

**Subagents get no other model.** Claude Code gives each subagent the model of the session, whatever is asked for it, and does not go to another model by itself when one refuses. To keep that order, the app leaves what waited with the server, and also all that is newer and has not begun. All of it then comes again as it was sent. Until then none of it joins a turn, also not with **Send now**, and what a person removes or changes meanwhile does not come again. Codex cannot hold its subagents to a model, so there they are off. Some small things are left: Claude Code can let the smallest model of the same account summarize a web page or make a title, and in a session with Fable the helper that explores can work with Opus. If a whole provider has to stay out, set the account to never.

In a folder that is kept for some models those are held too, for an account of Claude, on the computer and in the sandbox. Claude Code then starts with these variables (`internal/agent/only.go`; the names are from [its documentation](https://code.claude.com/docs/en/env-vars), 2026-12-28):

| Variable | What it holds to the model of the session |
| --- | --- |
| `ANTHROPIC_DEFAULT_HAIKU_MODEL` | small work, such as a title or a web page |
| `CLAUDE_CODE_SUBAGENT_MODEL` | every helper, also the one that explores |
| `CLAUDE_CODE_WEB_SEARCH_MODEL=inherit` | searching the web |
| `CLAUDE_CODE_DISABLE_MODEL_ACCESS_FALLBACK=1` | no other model if the account may not use this one |
| `CLAUDE_CODE_DISABLE_LEGACY_MODEL_REMAP=1` | no newer model in the place of an old one |
| `CLAUDE_CODE_DISABLE_ADVISOR_TOOL=1` | no adviser on another model |

**This is a setting of Claude Code and no wall.** An older or a newer version can do something else, and a program that a command starts is not held at all. So after each turn Workmate looks which models Claude Code says that it used, and keeps the names of others with the turn (`others`). It only tells of them, with a line in the conversation. `TestSubagentModelOfAKeptFolder` sees with the real Claude Code and a made-up model that one name is asked for, also for a helper, for the one that explores and for a web page.

In no folder a variable of the computer gives a name another model than Workmate looked up: `ANTHROPIC_DEFAULT_MODEL`, `ANTHROPIC_DEFAULT_*_MODEL` and `ANTHROPIC_SMALL_FAST_MODEL` do not come along.

### Reading

A session may read the folder in which it started, and everything below that. For anything else a person has to say yes.

- The agent asks with a tool of Workmate. Where agents [go on by themselves](#who-goes-on-by-themselves) that is no question, except to [leave the sandbox](#another-computer-from-a-session) and for a folder that asks. Only in the sandbox refuses it, except in the linked folder of the session. Else the question shows the real path, the account and the folder of the session. A yes counts for that file, or that folder and all below it, until the session is deleted, and for no other session.
- In the sandbox this is the only way: the container has no files of the computer, and Workmate hands over what you allowed. Directly on the computer the agent's own reading tools go by the same rule.
- **A folder inside another one.** You can link both, with other accounts. A model that may work in the outer one and asks first in the inner one needs a yes for the inner one. With never it cannot read there at all. If both are the same repository, it does not start in the sandbox. A local model that asks first in the inner one, while nobody set that, reads both, because what it reads stays with you. What is set in the inner one for one model counts for that one. A model that Workmate does not know can be any of them: if one asks first there it asks too, and does not read there from the outer one, and if one is on never it reaches nothing there.
- **In the copy of a session the same rules count for reading**, also if it is the copy of another session. A place in the copy gets the same answer as that place in the folder, or the clone, that was copied: no, or a question about the rules of that folder (`twins` in `internal/app/reading.go`). That also holds for places with sign-ins. A yes to `read_outside` for reading it there counts in the copy too; `use_computer` asks for each place apart. A search in the copy of another session, or among the copies in `.workmate`, is refused if such a place is there in one of them, and a search in a folder beside it goes on. A search from the linked folder itself goes on: the agent hears at its start to leave those places out in every copy, also in one that comes later, beside each folder that has a `.workmate` by then (`toldPlaces`). With a yes for a folder in such a copy, a search in that folder goes on. Only Claude Code takes such a list. If it is too long for a command line, Claude Code gets it in a file in the folder of Workmate, until the session is deleted (`fitting` in `internal/agent/claude.go`). A folder that is only in the copy, and has no rules there, is read like the rest of it.
- **Changing files there, and a command that names such a place,** go by who may work in the folder that was copied: where that is never they get a no, and where somebody set that it asks they ask. Where it asks only by the setting of the computer, they do not ask because of that. A file at a place with sign-ins is not changed there. Other rules of a folder in it, such as Ask for changing files, are about that folder and not about a copy: there a session changes files as in the rest of its own copy. For a command this is no wall, as everywhere.
- **Two things outside its folder a session may use**, directly on the computer, although they are in places that are closed or not its own:
  - the files of its own skills, that Workmate put ready: reading, and starting them with a command. A folder with a link in it does not count, and neither does one that is reached through a link inside the folder of Workmate;
  - its own output, only to read: Claude Code keeps long answers of tools, and what tasks in the background say, in files of its own. The conversation that they are of may read them. Which conversation that is, the program says and not the model.

  A session in a linked home folder or disk is still an exception: there Claude Code itself refuses these files with its reading tools, because it hears that the folder of Workmate is closed, and a search in that folder goes by what it heard.

  The reading tools of the agent do this without a question in every mode, not only in [auto mode](#auto-mode). A command that names such a file does not ask because of that any more, **but only if all of the command is plain**. It goes on where commands go on without a question: in auto mode, or with [all commands](#not-asking-again). Elsewhere, and if something else in it asks, it asks like before. Plain means:
  - each part is a program that only reads, a file of a skill, started by itself or right after `bash`, `sh`, `node`, `python` or `python3`, or `cd` or `echo`;
  - between the parts stand only `;`, `&&`, `||`, a new line, or a pipe to a program that only reads;
  - nothing goes to a file, and there is nothing that a shell fills in, such as a pattern or the output of another command, and no `..`. A variable is fine if the command itself gave it a plain text, once and before its use, such as `D="<folder of the skills>"; bash "$D/plan/x.sh"`;
  - the own files are named with their full path, and only to read or to start them. So `cd` to the folder of a skill, `echo` with an own file, and an own file as an argument of a script ask.

  The programs that only read are `cat`, `head`, `tail`, `ls`, `wc`, `grep` and `diff`. In PowerShell they are `head`, `tail`, `wc`, `grep` and its own `Get-Content`, `Get-ChildItem` and `Select-String`; the first two of those not after a pipe. The short names of those three count too: `gc`, `cat` and `type`, `gci`, `dir` and `ls`, and `sls`. Each has a short list of options in `internal/kinds/own.go`, and any other option asks. `jq` is not one of them, because it runs a program of its own.

  In every other command an own file is a closed place like the rest. A command with a word for deleting in it is never plain. Changing these files asks, and those of another session or conversation, and all else in those places, stay closed. What a skill does once it runs, Workmate does not see: a person approved its files, and directly on the computer there is no wall around them.
- **Sign-ins and keys stay closed**, also after a yes and also for writing: those of the agents, git, clouds, password managers and browsers, and the folders of Workmate. The list is in `internal/app/reading.go`. It holds the usual places, so a key that you keep elsewhere is not on it.

  A place that you moved, with a junction or a symbolic link where it was, is closed under both names, also on another disk and also if only a folder around it was moved. On Windows the app asks the system for the real name of a path for that (`internal/app/names_windows.go`). It keeps none of this between two questions, so a link that you make later counts at once. If a disk gives no such name, the app reads the links itself. Every other name that Windows takes for a place counts too (`internal/app/shares_windows.go`). If the app cannot tell what a path on this computer leads to, it is not free outside the folder of the session. Shares of other computers are treated as any other folder. The rules of a linked folder hold by every name in the same way (`internal/app/rules.go`): of all linked folders that a path leads to, the strictest rule counts, and a session does not start in a folder by a name that gives more. For a [session without a folder](#sessions-without-a-folder) its own folder is one of those that count. A path on the network is only opened when that is allowed: in a folder that you linked, where you let the session read, or where commands go on by themselves (`internal/app/opens.go`). Before that the app goes by the text, the links on this disk and what Windows knows of its letters and shares. After a yes it looks once more, and what is closed stays closed. For a command it looks only at the paths that stand in its text. The agent itself hears at its start what is closed in its own folder. A search in another folder with a closed place in it is refused, also after a yes to read there. It can search in a folder deeper.
- A whole disk or home folder holds more than one project, so there every change and command asks at first. It has no git, so sessions work in it directly, or in the sandbox on [a copy](#a-folder-without-git-in-the-sandbox) if it is not too large.

**What is a wall here, and what is not.** The sandbox is a wall. Directly on the computer it is Workmate that refuses, and only for the reading and writing tools of the agent. A command runs with all your rights, on every system. That is why it asks, and why a yes to a command can reach a closed place too. A wall for that needs a second user on the computer.

**Widening counts on one computer, narrowing counts everywhere.** Linking a folder or giving more rights is only possible in the window of the computer that has the folder. A phone shows the rights and can take them away; that counts for every linked folder with the same name, on every computer, also on one that is not reachable and comes back later. Accounts are matched by kind and name. Unlinking, and switching the sandbox on or off, stay on one computer. One lost phone therefore cannot open a folder. There are two exceptions, and both need a device that may approve: [Admin](#administrator-rights-on-windows), which a phone can switch on once it was set up at the computer, and [a tool that is there already](#a-tool-from-a-phone), which it can turn on for one session.

**Where it is kept.** The rights are on the computer, next to the link itself and [the choice for the computer](#how-agents-work-on-a-computer), with a history of every change that you can put back. The server only passes narrowings on, in a numbered list. It holds no rights that it could give, so whoever takes over the server cannot widen anything. The price: a new computer starts without the rules of the others.

**Deleting a folder.** At the bottom of the page of a folder you can delete it, in the window of the computer that has it. No agent and no phone can.

- You first see what goes: how many files, which sessions work in it, and above all **work that is nowhere else**: files that are not in a commit, and commits that no remote has, for each repository and worktree in it. A submodule with a change counts as one file, and so does one that was never filled if there are files in its folder: git itself says nothing of those. If it says that some files may not be changed, the folder names a program of its own to read them, and Workmate [does not start that](#repositories-from-github). A file counts then, unless it is byte for byte what the commit holds. So the number can be too high, and not too low.
- **It can be put back.** Workmate moves the folder aside in one step: to `.workmate/deleted` in the outermost linked folder around it, or to `.workmate-deleted` next to it if there is none. That is the same disk, so it works for large folders too, and it does not depend on a recycle bin that some disks do not have. **Settings, Deleted folders** puts it back with its rules, or removes it for good. Nothing is removed by itself, so until then it takes its space.
- That place is closed for agents, like the places with sign-ins. For a command directly on the computer that is [no wall](#reading).
- Its sessions are archived, and come back with the folder. A session that is still at work has to be stopped first. While Workmate still cleans up after a session there that you deleted, it says that you can try it again after that. If another program holds the folder, nothing changes.
- The clone of a linked repository is unlinked with it, or it would come back.
- The work folder, a disk, a home folder and what holds sign-ins cannot be deleted here.
- A folder that is linked by itself has **Only unlink** as the first choice: it goes out of Workmate and its files stay.

**Unlinking a folder** takes it out of the list on every open page at once, also if it has sessions. None of those is lost: they stand [in Settings, under Archived sessions](#archiving-and-deleting), and are back in their place when the folder is linked again. A [thread](#coordinator-and-lead) stays in the column of its supervisor. A session that is still at work has to be stopped first; a message that waits for its turn or for your yes counts as work. Only the folder that you chose goes, also if another one on that computer has the same name. The same goes for unlinking from a phone, for a proposal of an agent, for putting the setup back and for choosing another work folder. If work begins just after a phone was allowed to unlink, that work stops. Taking the rights of an account away never waits, also not from a phone: that counts at once, and stops its sessions there. The server remembers the paths of the linked folders of each computer, and nothing of their rules, so the folder also stays away while that computer is not reachable. Every device that you approved sees those paths, also a computer with agents.

**A folder that is not on the disk** any more shows as not found, with a button to unlink it. Workmate never unlinks it by itself, also not when you put the setup back, because a disk that is not connected looks the same. The app looks once a minute, and when something goes wrong with a folder, whether the linked folders and those with a session are there. When the folder is back, the mark goes. A message in it stops with an error that says so. The work folder has no such button: you choose another one in Settings.

**Its name.** A folder is called by its path from the outermost linked folder around it, in small letters, such as `work/shop`. Two folders on two computers with the same name are the same folder to Workmate: narrowings and [notes](#instructions-skills-and-memory) count for both.

**A folder that gets another name or place.** The app can give a folder on the disk another name in the folder that it is in, with all that Workmate knows about it (`internal/app/rename.go`). The app can also give it a place in another folder, as told below. **Rename** stands on the page of a folder, in the Workmate window on its computer and on a phone that you approved, as told below. **Move** stands beside it in that window only. Any other page says where it can be done.

- **The page shows it before the press**: what goes along, by number, and what other computers with a folder of that name lose, by the name of the computer. One that is not reachable is named too, because nobody can look there. It also says which packages have to be installed again after it. What is in the way stands there with its way out, such as "Stop it" and "Open it", and the button waits until nothing is. The page asks one look at a time, because a look opens the folder for a moment. After a session there stopped it looks again by itself.
- **The press goes by what the page showed.** It sends that look along as `saw`. The app compares it with its own look, and once more with what the server says when it holds the folder. If another computer loses something that the page did not name, or if more counts under the new name, nothing changes: the answer is 409 with `more` and a new look, and a person has to press again. Less than what was shown is no reason to ask.
- **After it the page of the folder has "Put it back" and "Leave it here"**, until a person chooses the second or the folder gets another name again. The page of the same folder on another computer says what went along, until somebody closes that on their device. The look at putting it back lists under `stays` what was under the present name before, and does not go back.
- **While it is not finished the page of the folder says so**, from `moving` in `GET /app/status`: busy, waiting for the server, or stopped halfway, with the reason. Another device hears it from the state of the server. If the computer that holds the folder is not reachable, the page says that removing it in Settings ends the hold. The page of a folder with the same name on another computer says which one holds it.
- **What a device keeps by the old path or name follows**, by the last moves in the state (`follow` and `pathNow` in `web/index.html`): an address, a bookmark, a note, the card of a shared file, and a text that was not sent, with its files. An address stays where it is if there is a folder at the old place again, and if more than one had that name it goes by the last one of which the new place is there. What is open goes along at that moment, with what is typed or ticked: a note that is new, a message, the name of a new folder, a search for a repository, and the models that may work there. If nobody looked on that disk yet, the page looks first. While it cannot, a text for a coordinator stays at its old address, because it can be of a new folder there. A card goes by the time that its file was shared, so a later file under the old name is another one. More than 50 moves back, an old address finds nothing.
- **First a look, which changes nothing.** `GET /app/folder/move` in the window of the app gives what goes along, what another computer loses, and all that is in the way, each with what to do (`internal/app/move.go`). It answers within 10 seconds, and says where it could not look or not everywhere. A session is named by its ID only. Only the window of this computer can ask it here, and not while a session has the mouse. A phone asks it of the server.
- **A name is taken if Workmate still has something under it on this computer**, also if nothing is on the disk there: rules, a session with its copies and what it may do, a deleted folder that can be put back, or a start from GitHub. That would count for the folder that gets the name. The same goes for a place deeper in it, for other capitals, and for the name of a link to it.
- **Links are in the way.** A folder does not move by the name of a link, and does not go to a place behind one. So is a link in the folder that would lead to something else after that, and a linked folder that leads to it. One in a folder that git ignores, such as `node_modules`, to a place in the folder itself is not: the look tells how many there are and where, and installing the packages makes them again. On Windows a junction and the letter of another folder count too, and on Linux a folder that is shown at another place. If Workmate cannot tell where something leads, that is in the way as well.
- **A folder in a repository keeps its name**, because that belongs in a commit. An empty `.git` in a folder around it is no repository; the sandbox of Codex can leave one.
- **A command of an update that waits is not rewritten**, because a person gave it as it is. If it names the folder, that is in the way. Workmate says which command, and not what is in it.
- **The copies of repositories** stay known to git, also a copy that waits for something or that Workmate does not know (`Moved` in `internal/git/worktree.go`). A deleted repository that waits can have had the same place. So Workmate goes by what a copy and its repository say of each other, and not by the place alone. If there is no repository in the folder itself, nothing changes and that is an error: git would take the one around it. A repository that borrows from another place in the folder by its whole path cannot go along, so that is in the way. Workmate tells git the new place before the next turn there. A copy can also be away for a while, such as on a disk that is not connected. So Workmate never lets git clean up its list of copies: a new copy, or a session that is deleted, only takes away what git still has of that same copy. If a copy that is away has the branch, the session hears which one that is. A session whose own copy waits in a deleted folder gets no new copy; it hears that the folder has to be put back or removed for good. Whoever moves or deletes a folder waits 3 seconds at most for work on a copy, and then hears to try again. So nothing else that changes the setup, such as a right that is taken away, waits behind it for long.
- **It happens whole, or nothing changes.** `POST /app/folder/move` in the window of the app looks again and lets the server hold the folder. Then the agents of its sessions go, and the app closes its setup, its repositories and the comparing of files for the moment. It looks once more, and only then the folder gets its name. The rules are there for the new place from before that moment. After it follow git, the sessions, a start from GitHub and the setup, and then the server hears "done". If something came in the way, such as an open file or a folder with the new name, all is taken back. A file at the new name is never written over.
- **It can stop at any moment**: the app, the server or the computer. Before anything changes the app writes in `move.json` what it does, and puts a mark in the folder, `.workmate/move`, because a path does not say which folder it is. An app that starts looks at that before anything else begins. If the folder with the mark is at the old place, all is taken back; if it is at the new one, the rest is finished. If it is at neither, because its disk is away or somebody took the mark out, the folder stays held, and Workmate says what it waits for and tries it again. Another folder at the old place is left alone. The mark is written before `move.json` counts on it, and from then on nothing writes or removes it until the server knows all. It goes only once a small file beside `move.json` is surely on that disk too, because the folder can be on another disk than the settings. If a disk says that it could not give the name, the mark tells whether it did. While a disk does not answer there is one look at it at a time, and all other folders go on. If `move.json` cannot be read, the app does not start, and says which file that is and what to do. Each file of the app that follows is made beside the old one and then takes its place, so there is always a whole one.
- **What waits for it.** A message or a session in the folder waits until it is done. An update and the comparing of files wait too, and so does closing the app. If the server is away when it has to hear "done", the folder has its new name already, and nothing begins in it until the server knows. Then the folder, and one around or in it, cannot be linked, deleted or put back either.
- **A right that is taken away meanwhile counts.** As long as nobody knows where the folder is, its rules are kept at one place, and those for the other name are made from them. So a change in the window, from a session or from the server goes to those, by whichever of the two names it comes. It counts at once, and also after the rename is finished or taken back. A phone can take a right away too, and so can the window of another computer: the server keeps that by the old name, and once more by the new one. Who wants to put an earlier setup back hears that it cannot be now. The window shows the folder once, by the name that its rules have.
- **After a hold nothing begins before the app knows all that was taken away.** Each answer of the server about a hold says which was the last narrowing that it keeps for this computer, and only that counts: not what arrived, or in which order, because a connection can break and an answer can get lost. Before the app asks for a hold it writes down for which folder, as `hold` in its setup, and that goes only once it has that last one on its own disk. So it holds for each end: done, let go, a hold that is refused, a new start of the app or of the server, and a computer that was removed. If a removed computer comes back under a new ID, it says what its old one was, and gets what was taken away on that one alone. Until the app knows, it asks again every 5 seconds. A message in the folder waits 10 seconds at most, and then hears why nothing begins there. A server from before this does not say which was the last, so the app does not begin a rename with it, and says that the server needs an update. If the server gets older halfway, the folder waits for a newer one. An app from before this does not wait. So while one of those holds a folder, the server refuses to take a right away there, and the phone hears that. It also refuses that for the same name on another computer and for the models of the folder around it, and says that nothing was changed. The folder around it alone can still get less.
- **If the server lost the move**, as with a backup that was put back, the app writes a new ID in `move.json` before it asks for a hold, and keeps to that one until it knows what was taken away. If the server refuses that hold, the app first lets go of what this computer still holds there, and asks once more by another new ID. A `renamed.json` that cannot be read stops a rename before anything is held, and the message says what to do.
- **Agents in a folder around it hear what is closed.** One that was told of a closed place in the folder, also of a deleted folder that waits there, keeps the folder where it is while it is at work. One at rest begins anew with the next message, in the same conversation, with the paths by the new name. One that hears of nothing closed there goes on as it is.
- **A session goes on in the same conversation**, also one in its own copy. It hears once, before the next message, what the old and the new place are. Each account has a conversation of its own there, so each hears it.
- **The app says it, about its own computer only**, with `POST /api/app/move`: look, hold, done or let go. Nobody else can: no page, phone, agent or other computer.
- **While a folder is held nothing begins there**, at the old place or at the new one: no session, message, folder, start from GitHub or change of what is kept for it, whoever asks. They hear "This folder gets another place now". What Workmate itself has for a session there, such as a report, waits. A hold counts only for its own computer. On another one with a folder of the same name only what both share by that name waits: notes, starts, shared files, and another name for that folder. The computer also gets no [command of a session elsewhere](#another-computer-from-a-session), because nobody knows where that reaches.
- **It is not held if something is in the way**: a session at work, a command of a session elsewhere, a start from GitHub that waits, an update, other notes or another start under the new name, or a new name that is inside the old one, or the other way round. What waited while the server looked goes on then.
- **After "done" it is whole or not there.** The server first writes in `moves.json` that it goes. Then the notes, starts, shared files, narrowings, linked folders and sessions follow, and the pages get that as one change. If a note with another text came under the new name in the meantime, both stay as they are, so no text is lost. A note gets two versions by it, one under each name, and those take no place among the 50 earlier versions that the page gets. A server that stops halfway finishes it at its next start, and the same word twice is one move. The file has what is held and the last 50 moves. Each session gets the event `moved`, with its new folder; it keeps its place in the list.
- **A hold lasts until the app ends it**, also over a restart of the server. The state for the pages says which computer holds the folder. Removing that computer ends it: what was "done" is finished, and a folder that was only held keeps all under its old name, because nobody knows whether it ever got to the new place. The server also looks for that at its start.
- **Files on another computer stay.** If that has a folder with the old name too, the notes do not count there any more, but the app leaves their files in `.workmate` as they are. They are no question, until somebody changes one. An app from before this does not know that, and asks about each of those files. A server that is put back to a version from before this skips what it does not know, and has the notes under both names. So no app removes a file then either, and a later server still knows the move.
- **It can be put back**, as long as nothing else was done with its name. The app keeps which names it gave in `went` in its setup, and `GET /app/status` lists under `renamed` what can go back. `GET /app/folder/move?back=ID` looks, `POST /app/folder/move` with only `back` does it, and `POST /app/folder/move/leave` takes it off the list. It is a rename like each other one, with the same looks, the same hold and the same end if the app stops. So the rules, notes and texts are those of now, also what changed since. What is in the way is said too: something else at the old place, another text under the old name, a session at work, the folder around it that is gone, or a folder that was deleted. After another new name only the last one can go back, and nothing can once the folder was removed for good.
- **What was under the new name before stays there.** If another computer had a folder with that name, its notes, starts and shared files count for both after a rename. The server writes down in `moves.json` what was there, so only what went along goes back, and what both had stays with both. The files of what stays are still in the folder that went back; no file goes without a person, so Workmate asks what to do with them. If the server does not know that rename any more and another folder has the name, it refuses.
- **An earlier setup follows the names.** Each one says after which rename it was written. Putting it back gives its rules to the folder as it is called now, also after more than one new name, and not to something else that had a name before. An older version of the app drops the list of names in the setup. So the time of each rename is in `renamed.json` too, a file that it leaves alone. If a rename since that setup is not in the list, or that file cannot be read, nobody knows which rules belong to which folder, and the app refuses. What was open for [one repository](#linked-to-github-or-not) closes with a new name, and neither putting that back nor an earlier setup opens it.

**A place in another folder.** The app can move a linked folder, or one in a linked folder, into another linked folder on the same disk (`internal/app/place.go`). It goes by the steps of another name above, with the same hold, the same looks and the same end if something stops. What is told here comes on top of that. Only a person in the Workmate window of that computer can ask it, and not while a session has the mouse. A phone, an agent, a proposal and another computer cannot. Those pages say in which window it can be done, once the app there says that it can (`moves` when it connects).

- **The page has a list of all linked folders**, and behind each one that cannot be the new place why that is (`POST /app/folder/move/places`, which only looks). A folder with the same name at the new place is such a reason: the folder keeps its name when it moves.
- **The folder around it is another one then, so other rules can count.** The page has two buttons for that, and shows them only if there is a difference (`internal/rights/move.go`):

  | | Follow NEW PLACE | Keep what counts now |
  | --- | --- | --- |
  | What a person set in the folder itself, its own models, its choice about the VPN and what was approved for good there | goes along, also where the new place says less | goes along |
  | What it had from the folder around it | what the new place has, now and later | what it was, as rules of its own. That is so too for what comes from the choice for this computer |
  | An account that is added later | goes by the new place | is not in those rules, and goes by the new place. The page says that a local model that is added later may read the folder from the one around it |
  | Repositories of the folder around it | those of the new place | those of the new place |

  Workmate keeps whether a person unlinked a folder itself or only the one around it. That changes no right by itself. It says what happens with GitHub here:

  | Before | New place | Follow | Keep |
  | --- | --- | --- | --- |
  | Linked | Linked | Linked | Linked |
  | Linked | Not linked | Closed | Closed |
  | Closed only by the folder around it | Not linked | Closed | Closed |
  | Closed only by the folder around it | Linked | **Opens**, shown as more | Closed, from then on by itself |
  | Closed by itself | Any | Closed | Closed |
  | Open for one repository | Any | Closed, from then on by itself | Closed, from then on by itself |
- **A person sees a table before the press**, in `table` of the look: each thing that is something else then, for the folder and for each one in it with rules of its own, with `more` at what somebody can do from then on and could not before. GitHub is the first row, accounts with the same rows stand together, and the button says "Move, and allow more" if there is more. Under it stands what is easy to miss, such as pushing without a question, a merge that was approved for good, and what goes along though the new place says less. The table can show less than `rights.Wider` says: a rule that gets wider where nobody can do anything by it is no more.
- **The page also says what is not a rule**: which instructions, skills and memory count no more or from now on, how many sessions can then only be read because their account or place may not work there, and which coordinator does not reach its sessions any more.
- **The press goes by that table.** Just before the folder goes, with all locks held, so that nobody can change a rule, the app makes the table once more. If it has something that the person did not see, if a rule or the setting is another one than it was at the look, or if they did not see a table, nothing moves and the person has to look again.
- **A right that is taken away while it waits counts wherever the folder ends.** As long as nobody knows where it is, the rules at its old place are the ones that count, and those for the new place are worked out from them again with each change. With **keep** a folder can have no rules of its own. If a person changes something in such a folder itself, it gets them at its old place, so that this stays apart from what changes around it. What the folder around the old place loses then still counts for it as well (`internal/rights/waits.go`). With **follow** a folder without rules of its own takes no change of its own until the move has ended.
- **If a folder around it is unlinked while it waits**, nothing goes to GitHub from the new place any more, and with **keep** the folder has there what counted for it last. If it is still at its old place and nothing is linked around that any more, the folder is not linked either, unless it has rules that a person gave it before the move.
- **The rules are kept with the move.** What the folder had before and what it has after go in `move.json` before the sessions follow. So an app that stops goes on with those, and with what was taken away meanwhile.
- **An older app does not take it for another name.** For another place `move.json` has a form of its own, with all of it under `move`. An app that does not know that says that it cannot read the file, does not start and leaves the folder alone. For another name the file has the form that it always had, and the app reads each of them.
- **Yeses of sessions are asked again if they begin to do something.** A yes for a command, a site, a model, a folder or a place that did nothing where the session was, and would at the new place, is taken off, and so is an answer that nobody used yet. It is so for each session on the computer, not only for those in the folder. All other yeses stay.
- **Agents around both places hear what is closed.** One in a folder around it that was told of a closed place in there keeps the folder where it is while it is at work. One at rest begins anew with the next message, with what is closed from then on.
- **What keeps a folder where it is**, besides what does so for a name: a place on another disk, in the folder itself, or in no linked folder; something with its name at the new place; a repository around it at one of the two places; and a deleted folder in it that has rules of its own, because no table says what those would do. That one is put back or removed for good first.
- **The outermost linked folder can go into another one.** On the server it has another name then, and all that is kept by its name follows. Out of it again it only comes by putting that back, because around its old place nothing is linked.
- **It can be put back**, in the window only. What nobody changed since the move is as it was before it, for each account and also in a setup that nobody confirmed yet. If the folders around it changed, those of now count. There is one exception, in a setup that nobody confirmed yet: where neither the folder nor one around it has a rule for something, the folder keeps what it had before the move, also if the folder around it allows more by now. Workmate cannot tell there whether a folder that never moved would have more too, so it gives less, and the table says so. What a person made less since then is never more at the old place than it was there before the move: the least counts of what they left and what counted before. What they made more stays, and the table shows it as more. If a person left only the sandbox, commands go on there that asked before, and the table says that too. It has a table and a press of its own, by the same rules (`internal/rights/back.go`).
- **An earlier setup follows it too**: the rules of the folder in that setup go through the same move, and come on the folder where it is now.

**Another name from a phone.** A phone can give a folder another name and put that back, and nothing else: no other place. It is the same page as in the window. **The phone asks, the server passes it on, and the app decides.**

- **Who can ask it**: a device that may approve, so no computer, no browser on a computer that runs agents, no agent, and not the app of another computer. The server refuses all others with 403, for the look too.
- **The look** is `GET /api/folders?about=rename` with the computer, the folder, and a `name` or the ID to put `back`. The app looks as it does for the window, and gives its look an ID. The server keeps nothing of it.
- **The press** is `POST /api/folders/rename` with an ID that the phone makes, the folder, a `name` or `back`, and as `saw` the ID of the look that stood on the page. A name is only a name: one with `/`, `\` or `..` in it is refused by the server and by the app. By that ID the app finds its own look and compares it with what is true now, as for the window. If it does not know that look any more, it only goes on if no other computer loses anything and nothing more counts under the new name. Otherwise nothing changes and the person has to look again.
- **What was asked is a wish**, with what became of it: `asked`, `held`, `done` or `not`. The server keeps the last ones in `wishes.json`, also over a restart, and tells them in the state for the pages. So a phone that lost its connection hears later how it ended. It never asks the same again by itself. The same ID twice is one wish, and each computer has one open at a time.
- **Who reads why it was refused**: every linked device, with the name that was asked and the names of other folders that are in the reason. The owner decided that on 2026-12-30. Who can ask for a rename does not go by that.
- **A wish waits 30 seconds for the app.** After that the server takes it back and says that the computer does not answer. An app that comes with it later gets no hold, and without that it changes nothing. While the app looks, which can take longer, it says that it is still busy. A server that starts again takes back what was only asked.
- **What stops halfway** says so on every device, on the page of the folder and in the list. When the app is on again it finishes that or takes it back, and the wish ends with the truth: `done`, or `not` because the computer stopped before it began.
- **A phone never changes a rule.** The app works out all rules for the folder and all in it before and after, looks at them again once the server holds the folder, and refuses if anything but the path differs. It also refuses if the folder or one in it is open for [one repository](#linked-to-github-or-not), because a new name closes that, if something is kept for the new name already, and to put back what got another place. The answer is "Do this in the Workmate window on" that computer, with the reason. If another computer only can have a folder with the new name, that is no reason to refuse; the phone shows it before the press. When a name is put back, a computer that had it before gets back what it lost, so that is no reason either.
- **"Close" on a phone** hides on that phone that a folder has a new name. "Leave it here" in the window is for good. The server hears it too, with the next connection if there is none at that moment, so no phone offers the old name after that.
- **An older app** does not say `renames` when it connects, and then the phone says to update Workmate there first.

**From a session.** You can ask an agent to change the setup, for example "let my second account work here too". The agent has a tool to propose that. Workmate itself shows what would change, in its own words, and nothing happens before you approve. More rights can only be approved in the window of that computer; a phone can refuse them. An agent sees only the folders in which its own account can work, if need be after a question.

### Repositories from GitHub

A folder can have one or more repositories from GitHub. Behind its gear, under **GitHub**, or in **Settings, Folders**, you see what it is [linked to](#linked-to-github-or-not), and **Link a repository** gives a list of your own ones, or takes an `owner/name`. Every session that starts in the folder then gets its own copy of each, on a branch of its own.

- **Clones.** Workmate puts a clone of each in the folder, by the name of the repository. If that clone is there already, it is used as it is. If something else has that name, Workmate refuses and writes over nothing. A clone is made elsewhere first, so half a one never shows. It takes as long as something moves, and ends after 5 minutes in which nothing does, or with Workmate. Up to four are fetched at the same time, so a slow one does not hold up the others.
- **A session begins at the newest default branch on GitHub**, not at what the clone happens to be on. Commits that are only in the clone do not come along. Without a connection it begins at what was fetched last. Your own files and branches in the clone do not change.
- **The copies** stand next to each other in one folder of the session: in `.workmate` directly on the computer, or in the sandbox. A repository that you link later comes with the next message that starts the agent.
- **Other files in the folder** are not in a copy. Directly on the computer, sessions share them. The sandbox does not have them.
- **Pushing** goes for each repository apart, by the right of the folder. So does what the sandbox may [ask of GitHub](#github). Pull requests are found for each repository, only on the branches that the session committed on there.
- **Folders inside.** A linked folder without repositories of its own gets those of the nearest linked folder around it, if the account may work in that one too. Pushing then needs the right in both. If somebody set that pushing or changing files asks in the folder that the repository is linked to, pushing asks, also with [auto mode](#auto-mode) in the folder inside. If a clone is a linked folder itself, its own rules decide who gets a copy, and what they say about pushing counts as well. All of this is the same for the push tool, for a command in the copy, and for issues and pull requests, with `gh` or from the sandbox. A command in the clone, or in the copy of another session, goes by these rules too. A session whose own folder is the clone goes by that folder alone, with the push tool and with a command, so also where a command merges. The merge tool follows the folder around it there too: if pushing is never in that one, it refuses, and if somebody set that it asks, it asks. Elsewhere the merge tool goes by the folder of the pull request, the one that the repository is linked to, and its clone. A merge with a command goes by all of this. If it cannot be told which repository it is about, each copy of the session counts.
- **A command that names a repository**, with `--repo`, an address or `gh api`, goes by the rules of that repository, for a merge and for issues and pull requests: those of the copy that the session has, or else of the folder that it is linked to on this computer, and of its clone there. If it is linked to more folders, those around where the command runs count, or else those around the folder of the session, or else all of them: if one is never, it is refused. Only what somebody set counts there. A refusal of a merge, and a question about one, names the folder with the rule, but not one where the session may not work.
- **The sign-in** is the one that is on the computer already. Git gets it for one command, only for GitHub, and it is written nowhere. It does not go to the server or into the sandbox. Fetching, comparing and pushing happen in a repository of Workmate aside, so of the settings in the `.git` of the folder only the address of a push counts there. What you set for yourself does count: a proxy, a certificate, short addresses, also in an `includeIf` for one place. A key for ssh that only one repository names belongs there too.
- **Looking at what changed** goes aside too: before a folder or the copy of a session is deleted, on the page of a folder, and before a repository is created on GitHub. It uses the files, the index and the commits of the folder, and writes nothing there. So does taking commits out of the sandbox.
  - Of the settings in the folder only values count that name no program, such as those for line ends, renamed files, and what to leave out. The list is `counts` in `internal/git/look.go`, and with it what is set for submodules. What is not in it does not count, also what a later git adds. A list of files to leave out at another computer does not count either.
  - A filter that you set for yourself runs as with git itself. If only the folder names Git LFS or git-crypt, Workmate starts those with its own words, and never with the text in the folder. If one of them is needed and is not on the computer, Workmate says that it could not see what changed. Any other filter that only the folder names is not started, and the page tells its name.
  - Hooks do not run, also not those that git has in its settings. What git left at an address is not fetched for a look.
  - Making the copy for a session is not like this yet: that still uses the filters of the folder.
- **Linking gives more**, so it is only possible in the window of that computer; an agent can propose it. [Unlinking](#linked-to-github-or-not) is possible on a phone too. It removes no files, stops pushing from sessions that have a copy, and closes the clone as well: that gets rules of its own that keep it away from GitHub. Otherwise it would follow the folder around it, and a session in the clone could still push. Linking it again takes that off.
- **In a folder that follows the one around it** you can add one as well. That folder then gets its own rules, which begin as a copy, without the repositories of the folder around it.
- **A new folder** is not linked. Its page has **Link a repository** and [Create on GitHub](#creating-a-repository). To begin a session in a repository that is not on the computer yet, use [From GitHub](#a-session-in-a-repository-from-github). **Begin with git here**, on the page of an empty folder, gives each session a copy of its own.
- A folder that is a repository itself can be linked to [one repository that it goes with](#linking-a-folder-that-has-git). One that is a repository, or is in one, cannot have others beside it. A session that starts there works as in any other repository, also if it is a clone that Workmate made: it begins at the commit that the clone is on.

#### A session in a repository from GitHub

On **New session**, beside **New folder**, stands **From GitHub**. There you choose a repository that the sign-in of the computer can use, type an `owner/name`, or make a new one. Nothing is made before you press **Get it and start** or **Create and start**. The new folder comes in the folder that you chose. If that is a repository itself, it comes beside it. It is linked at once and follows the rules of the folder around it. Who only chooses a folder sees nothing more than before.

- **The list** is asked for when you open it, and nothing keeps it: not the server, not the browser. It has at most 1000, the last changed first, and says of each if it is on the computer already. An organisation can keep its repositories from Workmate until one of its owners approves that.
- **After the press the server keeps the start** until the session is there, with its task and files, in `arrivals.json`. With the app alone that is on that computer. So the page can be closed, the phone put away, and Workmate or the computer started again: it goes on. Here it is called an arrival (`internal/server/arrivals.go`, `internal/app/arrivals.go`).
- **It has an address of its own**, `#g/ID`, on each linked device. The page shows the steps. In the list it stands in the folder around the new one, as "Getting owner/name". When the session is there, that page goes to it.
- **If something goes wrong**, the page says what, what is there already, and which ways there are: Try again, Choose another, Go there, Start without GitHub, or Throw away. The task, the files and the model stand below it and can be changed. Nothing is tried again by itself. **Go there** starts the session in the folder that has the repository already; also when you choose another one that turns out to be there. The app says which folder that is, not the page, and the checks are those of any new session there. It then waits for a human, with the same [sound](#a-sound) as a session that is stuck.
- **Nothing is made twice.** The page makes the ID, so the same press again, or one of which the answer was lost, is the same start. Of two devices the first one counts, and the other one shows what is so now. What you typed there stays.
- **Throw away** says what goes and what stays. The task and its files go. A new folder that is not linked yet goes only if nothing else is in it. One that is linked, and a repository that was fetched, stay. A repository on GitHub always stays; you delete it there yourself.
- At most 20 starts wait at the same time. They never go by themselves, because the task is in them. If the computer was removed, you can copy the task.

| | A linked phone | The window of that computer |
| --- | --- | --- |
| Get a repository in a linked folder | Yes | Yes |
| Make a private one there | Yes | Yes |
| Make a public one | No | Yes |
| Anything in a folder that is not linked | No, but Start without GitHub | Yes, after a question |

The page only offers what is possible there and says why the rest is not. The app decides, by its own rules, whatever the page or the server says. For a start from its window it needs the word of that window, for exactly this folder and repository. Another computer sees the same without buttons, and an agent has no way in.

**What this gives that was not there before.** A phone sees the names, owners and descriptions of all repositories that the computer can use, private ones too, as long as somebody has the list open. A phone can put a repository on the computer in a linked folder, where agents may push if the rules there say so. It can make a private repository with one empty commit. No other folder gets other rules.

##### In a folder that is not linked

There the window asks first, before anything is made: **Link only this new folder?** It says which folder goes to which repository, that all in it can go there, and whether agents may push without a question. If merging into its main branch was approved for good before, it says that too. The folder around it and all else in it stay as they are.

- The new folder stays closed until the last step. Then it opens for that one repository, and pushing or merging to another one is refused. Directly on the computer a command is no wall, as always.
- The yes is for one try. **Try again** asks again, and so does Workmate if the rules became wider than the question said.
- The yes belongs to the folder that was there. If the folder is gone, or something else is in its place, it closes again. So it does after deleting and putting back. Its page says why, with **Link again**. Moving and renaming outside Workmate take the yes away too, because the new path has no rules of its own.

**Not proven yet:** all of this was only tried with a made-up GitHub.

### Linked to GitHub or not

The page of a folder says whether it is linked to GitHub and to what, with only the actions that are possible there. Not linked is the ordinary state, so that is one line and never a button.

| Folder | Says | Actions in the window |
| --- | --- | --- |
| No git | Not linked | Link a repository, Create on GitHub; if it is empty also Begin with git here |
| Git, without a remote | Not linked | Link a repository, Create on GitHub |
| Git, with a remote on GitHub | `owner/name` | Open on GitHub, Unlink |
| Git, with a remote elsewhere | Its address, without a sign-in | Unlink |
| Part of a repository | That of the top folder | Open the top folder, Unlink only this folder |
| Holds linked repositories | Each one, with busy or what went wrong | Unlink for each, Link a repository. For a new one, make a new folder in it |
| Gets those of a folder around it | Those, and where they are linked | Link a repository, Unlink only this folder |
| Unlinked | Not linked, and what it was linked to | Link again; for a repository itself also Link another, Create on GitHub |
| Was [open for one repository](#in-a-folder-that-is-not-linked), and is closed again | The same, and why | The same |
| On its way to GitHub | The steps, and which one is busy | None |
| Created, not sent | Not linked yet, and what went wrong | Send again, Leave it unlinked |
| The computer is not signed in to GitHub | Not linked, and how to sign in | Look again |

A phone or another computer shows the same lines. It can unlink a folder that has rules of its own; the rest says that it goes in the Workmate window on that computer. An older app does not tell a phone what is in a folder, and then the page says so. The page also says it if git cannot read a repository or takes longer than 12 seconds, and Unlink is still there. Nothing is made or linked from such a folder.

**Before unlinking** the page names the folders inside that have rules of their own, because those are unlinked with it. It shows what is not on GitHub yet: for each branch the commits that no remote has, and the files that are in no commit. It names the other place if the folder is linked elsewhere, and says it if there is no clone of a repository. It also shows open pull requests, which stay open there, and the sessions at work: for one of several repositories only those that have a copy of it. This goes by what the computer knows, so it works without a connection. It warns, and does not refuse. Only for one of several repositories on a computer with an app that is too old for it, Unlink stays off and the page says that the app has to be updated.

**Before linking again** the page names the accounts that push from then on without asking, also those that only do so by auto mode, and the merges that were approved for good with who does them. That is also for sessions in another folder that get a copy of what is in this one, and for merges with a command that names the repository. It is one question, with **Link again**, and only if there is somebody to name; else the press links at once. If the answer changed while the question stood there, it asks once more. The app works it out from the rules (`internal/rights/again.go`), by the functions of the table before a move. An account is named if it pushes or merges anywhere in the folder without a question once that is linked, by a tool or by a command, and could not before. What the rules do not tell, such as where a repository leads to, counts as what lets more go, so now and then a name is one too many. The same question comes before **Link a repository**, **Link another**, **Create on GitHub** and **Send again** in an unlinked folder. The same words are in the question about a proposal of an agent, and not in the answer that the agent gets, in the one before putting back an earlier setup, and in the one before a folder loses its own rules, where that links a folder again.

**Unlinking deletes nothing**, here or on GitHub. The remote stays too, and is blocked, so linking again is one button. What is blocked:

- Git goes on as usual: commits, branches, and a copy for each session.
- The app pushes nothing, looks for no pull requests, merges nothing, fetches nothing and links no repository. The sandbox cannot use GitHub there. For the sandbox this is a wall, because the sign-in is only with the app.
- Directly on the computer, Workmate refuses each command that it recognises as a push or as `gh`, before it looks at anything that was approved: no question, and an earlier "always" or "all commands" does not count. That holds for a session in another folder that goes there as well. Git in such a session also refuses every push, and `gh` has no sign-in, so a script does not do it by accident. **It is not a wall**: a program that wants to can get around it, as with everything directly on the computer. If it has to be one, let the folder only work in the sandbox.
- It is about GitHub and pushing, not about the internet or the model: what a provider sees does not change.
- It goes by the nearest folder with own rules, like all rules. So unlinking also unlinks every folder inside that has them. Linking again is only for the folder itself: those inside stay unlinked, and each has its own **Link again**. Rules that a folder only got from being unlinked go away again. A copy of a repository keeps away from GitHub if the folder of the session, the one that it is linked to, or its own folder says so.
- If one of the repositories of a session directly on the computer is unlinked, no command in that session goes to GitHub any more, because a command does not say for sure which one it is about. The refusal says so. The push tool still works for the others, and so does all in a new session.
- Linking a repository again whose clone was unlinked by itself opens that clone too, and the list of repositories says so beforehand.
- A session directly on the computer that is at work stops, and goes on with your next message. One in the sandbox goes on, and GitHub refuses it at once.
- A repository can be unlinked while it is being fetched, or while its disk is away. The place of its clone is closed at once, so what comes there later is closed too. If it surely never comes, those rules go away.
- Putting back an earlier setup, or a deleted folder, leaves no clone open whose repository is not linked.
- Unlinking in the window counts on that computer. From a phone it counts on every computer with this folder, but for one of several repositories only on that computer. Linking again is only possible in the window. An agent can propose both.
- A folder that is linked in the window while the one around it stays unlinked, is **open for that one repository**. The push tool, merging and the gate of the sandbox refuse every other one from there, and what was approved for good about GitHub in the folder around it does not come along. Workmate looks at each start, before each turn, push, merge and question of the sandbox, and each minute, whether it is still the same repository. If not, or if git cannot tell, it closes. If the folder is gone, its rules go, so what comes at that path later is closed. If the disk is away, nothing changes. Only a person in the window links it again, and then it is for the repository that it has then, also if nothing says any more which one it was; if it does not lead to exactly one, it stays closed and says why. An agent cannot propose it for a folder that was open for one. In the sandbox the gate also refuses what does not say which repository it is about; directly on the computer a command is no wall, as above. If the folder around it is linked, it goes along with that one. An older version of the app finds it closed. Folders that were linked like this before stay as they were.

A folder that was "only on this computer" before there was linking and unlinking has the same block, and shows as unlinked.

#### Linking a folder that has git

Workmate gets the repository first, under names of its own, and compares. Only if it goes with the folder the remote `origin` leads there. No file and no branch in the folder changes.

- **They have a commit in common:** it is linked, also if both went on since. Workmate does not mix them; that is for you or a session.
- **The repository is empty:** the screen shows what would go, as when [creating one](#creating-a-repository).
- **They have nothing in common:** it refuses, and nothing changed.
- **It was linked to another one:** the new address takes the place of the old one, which goes in the history of the setup first. Commits that only that repository had stay under `refs/workmate/was/`.
- A remote that is not on GitHub stays as it is: Workmate refuses there.

#### Creating a repository

**Create on GitHub** makes a new repository and sends the folder there. Only a person can do this, in the window of that computer: not a phone, not an agent, and not the sandbox. What is on GitHub cannot be taken back for sure, so everything is on the screen first.

A new and empty one, to begin a session in, can also be made on [New session](#a-session-in-a-repository-from-github). A phone can do that too, but only a private one in a folder that is linked.

- **Owner, name, and who can see it.** It is private, unless you choose public. Public says that everybody can see it, with the name and email address in the commits.
- **A folder without git** goes as one commit. You see each file and folder in it, with its size, and choose with ticks. Without a tick are: what looks like a sign-in or a key, what a program made, and what is too large. What stays gets its name in `.gitignore`. What `.gitignore` names already, links, empty folders, other repositories, folders with a sign-in, and folders inside that are unlinked themselves cannot go.
- **A folder with git** sends the branch that it is on, with its history. You see how many commits, and what stays: other branches, and files in no commit. If a name in the history looks like a sign-in or a key, or a file there is large, it says so. What looks like a key goes only if you say so.
- Workmate goes by names and sizes. It does not read the files, so a key in an ordinary file does not show.
- **What was on the screen goes, and nothing else.** If something changed in between, nothing is sent and the screen shows it anew. Tags, other branches and Git LFS do not go, and settings or hooks in the folder do not count.
- **What has to stay here stops it.** If a folder that is unlinked by its own rules, or a place with sign-ins, is in any commit, the screen names it and nothing goes. A folder that may go along is linked again on its own page first. It goes by the name that it has now.
- **Not possible** for the work folder without git, a folder that holds repositories, one that holds a sign-in, a history that is not whole or uses Git LFS, or more than the 2 GiB that GitHub takes at once.

**The order makes a break safe.** The folder is unlinked first, so no session can push from there. Then come the commit on this computer, the repository on GitHub, its address in the folder, and the sending. Only when all of that is done is the folder linked. If it breaks off, all work is still there, and so is the block:

- Before the repository is made, the folder shows as not linked, and you can begin again.
- After that it says **Not linked yet**. **Send again** goes on; after a restart of the app it shows first what goes, and also if other people can see the repository than you chose. **Leave it unlinked** forgets the address. The empty repository stays on GitHub, because Workmate deletes nothing there.
- A name that exists already is refused, unless that repository is empty and seen by the same people, or holds exactly this already.
- A folder that is on its way cannot be deleted in Workmate until that is done.
- Whoever unlinks it meanwhile, or a folder in or around it, on any device, is heard: what was not sent yet stays here, and in the end nothing is opened.
- The sending takes as long as something moves. After 5 minutes in which nothing does, it ends.

**Not proven yet:** this was only tried with a made-up GitHub. An organisation with rules of its own about new repositories or signing in can refuse in words that Workmate does not know; those then show as GitHub gave them.

## Sandbox

The sandbox is an option: a session works in it if you chose that for the session or for its folder. Such a session runs in a container of its own, on the computer with the folder. The agent is in there too, so the same holds for Claude Code, Codex and local models.

- **Files.** The container has no folder of the computer. It gets the commits of the repository and makes its own copy, on a branch of its own. After each turn Workmate takes the new commits out, checks them and puts them on that branch in your repository. Git on your computer never runs in files that an agent can write, so hooks and settings in there do nothing. What is not committed stays in the sandbox and is there again at the next message.
- **Network.** The container has none. One connection, over the standard input and output of the container, leads to the app, and the app decides for each host. The agent itself reaches only its provider. A command reaches a host after your answer, and never this computer, its network or a local model server.
- **VPN.** Only for sessions in the sandbox. Choose a WireGuard file in Settings, under Sandbox, and what commands do on the internet goes through it, in every folder where you do not switch that off. The VPN runs in a container of its own, [gluetun](https://github.com/qdm12/gluetun), with a firewall that lets nothing out but the tunnel. Names are looked up in the tunnel too. It uses IPv4 only: IPv6 addresses in the file are left out, and a file without IPv4 is refused. It connects when you choose the file, and after a start of the app at the first session in the sandbox that goes through it. If the VPN is down, there is no internet; nothing goes around it. The talk of the agent with its own provider goes over the ordinary connection, because providers can take shared and changing addresses for misuse. You can put that through the VPN as well. Local models, pushing, GitHub through the app, and work directly on the computer never use it. The page of a new session says for each place whether it goes through the VPN, also on a phone: the server knows that a computer has one, and nothing else about it. The file stays on the computer, and WireGuard wants a file for each device: one that is also in use elsewhere makes both drop out.
- **Sign-in.** The agent signs in once more for the sandbox, with its own sign-in page. That sign-in is in a volume that only the user of the agent can read. Commands run as another user, with an empty environment. The key of a local model server stays outside; the app adds it on the way. Workmate does not put a subscription in between, because [Anthropic does not allow that](https://code.claude.com/docs/en/legal-and-compliance).
- **Limits.** No rights of the system, a read-only system, 4 GB of memory and 1,000 processes.

Codex lets the model choose with which program a command starts, so there a second Codex runs as the user of the commands and does all work on files and commands.

The versions of Claude Code and Codex in the sandbox are fixed, because the tests that try to get out hold for those versions. A new model can therefore reach the sandbox later than the rest.

It needs Docker, and who never uses the sandbox does not. Workmate looks for Docker only when somebody uses the sandbox: at a message for a session in it, at **Sign in for the sandbox**, at **Make it now** in Settings, and when you choose a VPN file or let the VPN try again. At its start it does so only where agents work [only in the sandbox](#how-agents-work-on-a-computer), to clean up after a deleted session that was in it, or to take away a VPN that was still connected when Workmate was cut off. On Windows, Docker inside WSL is found as well.

Making the image takes some minutes, once for each version of it. The first session that needs it waits for that, and its conversation says so. Sessions that come meanwhile wait for the same image. Stop ends the waiting of that session, and the image is still made, for the next time. The app then removes the images of earlier versions, more than 1 GB each, and what Docker kept of making them. An image that a sandbox still uses goes a later time. A session gets in line for [free memory](#memory) only after this, and an update of Workmate does not wait for it: the making then begins again after the update. Cleaning up after a deleted session waits for the image too, without a limit of its own. Docker and WSL get 20 seconds for a question that needs no work; after that Docker counts as not there. An image that somebody took away from Docker is made again when a session needs it. Without Docker a session in the sandbox does not start and says why. It never goes on without the sandbox by itself.

**In Settings** the sandbox is one folded block, in the window of that computer: whether it is made, the sign-in of each account for it, and the VPN. It opens by itself while it is being made or an account signs in, when something went wrong, and where agents work only in the sandbox and an account still has to sign in for it. That is also so if no folder allows direct work. A sign-in that comes before the image waits for that, says so, and then opens its page by itself. No account asks for that sign-in elsewhere on the page. The app remembers which image it made last, so the window can say without Docker that the sandbox may still have to be made. It says may, because an image from before the app remembered that can be there. The page of a new session says that too, and that Docker did not answer the last time. A phone sees it in the conversation, because the server does not know it.

### A folder without git, in the sandbox

There are no commits to go in and out, so Workmate keeps a hidden repository for each session, with its own data and not in your folder.

- **In.** The session gets a copy of the files as they are at its first message. What `.gitignore` names stays out, and so do repositories inside the folder, links, places with sign-ins, and folders inside it with rights of their own. A folder with more than 20,000 files or 1 GB is refused with that reason. The session does not see what you change in the folder later.
- **Out.** The folder changes only when the agent asks to put its work back. The question shows the list of files and the differences. You can approve it once, for the session, or always, as with other questions.
- **You changed the same file.** Then nothing is put back. The agent gets your version beside its own, puts the two together and asks again. Workmate never writes over your work without a word.
- **What cannot come back:** links, anything in `.git` or `.workmate`, names that do not work on every system, and files in a place that the session may not have. One such file stops the whole lot.
- Deleting a session with work that is not in the folder yet keeps its sandbox, as for work that is not committed.

A folder with linked repositories works with those. Loose files beside them do not go into the sandbox.

## Another computer from a session

In a session you can say "look on the laptop", "get that file", "run this there" or "start that". The session stays where it is; the app on the other computer does it. The same tool reaches the computer that the session runs on, outside its sandbox or folder.

- **Switched on once, on that computer.** A computer is closed for this until you switch on **Use from sessions** in its Workmate window, or choose [Go on by themselves](#how-agents-work-on-a-computer) there. No folder has to be linked there.
- **One question to leave the sandbox.** Where agents go on by themselves, a session in the sandbox asks one time whether it may leave it, whatever tool it uses first: this one, `read_outside`, or giving work to a session outside the sandbox. Its own app asks that, before anything goes to another computer, and shows what it begins with.
  - The yes counts for all it does outside after that, on this computer and on your others. It is kept with the session, also through a restart, until its account or model changes, or until you switch **Use from sessions** off on the computer where the session runs. That ends the yes of every session there, also of one at rest. The page says so beside the switch. A yes to a question that was open at that moment does not count either. The next step outside asks again, also after you switch it on again. A yes from before there was one question for all of this counts only for using its own computer; for the rest the session asks once more.
  - A no counts as widely, and is not asked again. It ends when Workmate restarts there, or when you switch **Use from sessions** off and on. If the turn ends before there is an answer, or a yes cannot be written down, that is no answer, and a later step asks again.
  - A session that works directly on the computer has no wall to leave, so it does not ask this.
- **After that it goes on where both computers say so.** The app of the session tells that it goes on by itself. The other computer follows that only if its own choice is Go on by themselves and a person confirmed it.
  - It looks at its own rules, for the account with the same kind and name there. An account that it does not know gets what a new account gets, so a folder that is only for some accounts refuses it.
  - What asks directly on that computer asks here too, by its own list of releases, folders with a rule, and projects with Always. The folder where a command runs counts as one that it names. What is never there is refused.
  - The rights are read again for each step, and once more after an answer.
  - The conversation shows each step that went on like this, and why.
- **Under Ask first each step asks**, also for an account with everything on yes in its folder, and there is no question to leave. That is also so under Go on by themselves for an account that may do less in its folder than the choice says. Looking and getting ask once for each place in each session: a yes counts for that file, or that folder and all below it, until you switch **Use from sessions** off on that computer. It outlives a start of the app. Running and starting ask each time, and the question shows the whole command.
- **Only in the sandbox refuses all of this**, and the agent hears why. It can still see which computers there are.
- **Running and starting** have all your rights there, because there is no wall. A command gives its output and stops after ten minutes, or when the session stops. What is started goes on, and you stop it there.
- **Sign-ins and keys stay closed** for looking and getting: the same list as for [reading](#reading). A command can reach them.
- **The other computer decides** about each step. It writes that question and looks up its own list, and what asks there is not carried out without an answer. The question can be answered on a phone or in the window of that computer, not in the window of the one that asks: an agent there could otherwise approve it.
- An account that may not run commands in the folder of its session may not run them elsewhere either. The same goes for a push or a merge where pushing is never: that is refused, without a question.
- **Never stays never.** A model that may never work in a linked folder of the other computer gets no question about it, and nothing from it. The account goes by its kind and name there, because each computer has its own list. A command somewhere else on that computer has no wall and can still reach the folder.
- **Once only.** The other computer tells the server that it begins, before it does. If it is cut off after that, the session hears that nobody knows how it ended, and nothing is done again by itself.

## The desktop

A model that reads pictures can see the screen of a Windows computer and use its mouse and keyboard: in one program and for a short time, or in each program that Workmate allows if you let the session use the computer. You watch it live on another device. Workmate does the work on the screen [itself](#the-desktop). Only where it cannot notice a person at the mouse or keyboard, [DeskDive](https://github.com/lymvista/DeskDive) (MIT or Apache-2.0) does it. Workmate decides what may be done with both.

**Three times yes.** It takes all of these:

1. The switch **Use the desktop** in Settings, in the window of that computer. It is off at first, and says what a picture can show before it goes on. As long as it is off nothing is fetched or started, no agent gets the tool and nothing asks. With it on, every account may ask in every folder where it works directly on the computer, also one that comes later. Then Workmate fetches one fixed version of DeskDive and checks its sum. A file that differs by one byte is not unpacked and not run.
2. The right of an account in a folder: **Never** or **Ask first**. It follows the switch, unless a person set Never; that stays when the switch goes off and on. There is no yes without a question, and an agent cannot propose it. It counts only for sessions directly on the computer. A phone can take it away and not give it. The one yes to [leave the sandbox](#another-computer-from-a-session) is no yes for the desktop, and the other way round.
3. The question for each task, also where agents go on by themselves. It names the program with its file, the task in the words of the agent, and who gets to see the screen. A yes is for that one program, for 10 or 30 minutes, and never longer than the turn that asked. Two other answers count for longer.

**For some hours, or for the rest of the session,** are buttons of their own under that question, and never what you get by itself. You say how many hours, from 1 to 24; after that it asks again. That program then starts without a question in that session, also in a later turn; each task is still within the turn and at most 30 minutes, and another program asks. So a message that was kept, or a coordinator, can begin work in that program while nobody looks. This yes is only in memory, and for the account that asked. It is gone after Stop, Escape twice, another session that you let take over, the switch, Never, another account or a restart.

**For the whole computer.** With **Let this session use the computer**, under the question or in the menu of the session, a session uses each program that Workmate allows, in each next turn, without another question. You can give it on a phone too.

- It is only there where the commands of a session [go on by themselves](#who-goes-on-by-themselves) directly on the computer, and not while Workmate runs as administrator. Elsewhere the page says why it is not there. Workmate looks at this again before each step.
- A task on it has no time of its own, and still ends with the turn. The model goes to another program with `start`, or by what a click brings up; a click or a key in a program that is not in front is refused as always. A program that does not come to the front calls nobody: the model hears it and can try another one.
- What can never be used stays closed, at each change of program. A program that runs as administrator is not used either.
- No key and no text waits for a yes of its own. With the other yes some do, see **A step that waits for a yes** below. If this one comes while such a step waits, that step is not done: the model hears that it needs no yes any more, and gets a new picture first.
- It is only used where Workmate can [notice a person](#the-desktop) at the mouse or keyboard. If that does not work on a computer, the model gets no task on this yes and says why. Take it back, and it asks for one program.
- While it counts, the page has a line with **Take back**, also when the agent rests and while its computer is away, however long: the app gets that as soon as it is back. In the window of that computer each Stop and Take back goes straight to the app, also without the server, and takes this yes whatever the page last heard. A Stop for a use takes it too, whichever of the two was there first, and so does a Stop of the turn, also while the session waits for a limit. It ends with that, and with Stop, Escape twice, another session that you let take over, putting the session away or deleting it, the switch, Never, another account, and rules under which the session has to ask for its commands, also when its folder moves there.
- It is only in memory. After a restart or an update Workmate asks once again. An answer that has to wait for the end of an update, or for a computer that was away, counts for one program.
- It is given by a device that may approve, never from a browser on a computer in use, nor in the window there meanwhile. The server passes it on once and does not send it again.

For own models you say which ones read images. If the server of a model says that it does not, that counts. A conversation of ChatGPT that began before the switch was on does not get the tool.

**Local models point in their own way.** Some give places in pixels of the picture, others from 0 to 1000 over it, and some mix the two when they are asked for pixels. So Workmate tests each local model that reads images: it asks for the middle of 24 buttons in a drawn picture, first on the scale of 0 to 1000 and then in pixels. A way passes with 22 places inside their button. The text with every picture then asks that model in the way that passed, in the same words as the test, and Workmate converts.

- The test runs by itself when you say that a model reads images, when the switch goes on, and when an untested model wants to begin a task. It can take some minutes, because the model may think first; each of the two questions has at most three. Settings has **Test again**.
- A model that passes neither way, or that was never tested, may look, type and press keys, but give no place: no click, move, drag, scroll or closer look.
- Claude and ChatGPT get pixels and no test.

**Looking closer.** A picture is at most 1280 pixels wide, so small things are not sharp. With a place, `look` gives the 640 by 360 pixels of the screen around it, each of them. Places after it are in that part, until the next picture. They go through the same checks as any other.

**What a click did.** After each click Workmate compares the window with how it was, for at most one second, and tells the model where it clicked and whether something changed. A blinking cursor does not count. That nothing changed can be right, such as with Copy; Workmate cannot tell, and says so. A click within 12 pixels of one that changed nothing is not carried out, until the model looked closer or the window looks different.

**What is kept of it.** One line for each step with a place, for 30 days and at most 20,000: when, the account, the model, the name of the program, the kind of step, the place, and one of a few words for what came of it. No picture, typed text, title of a window or text of an error. It is in the folder of the app on that computer (`clicks.jsonl`) and goes nowhere, also not to your own server. Settings, in the window of that computer, shows for each model and program how many clicks changed nothing, and clears it.

**Why a task waited or stopped** is counted beside it, in `halts.jsonl`, for as long and in the same place. One line for each time has the reason in one of a few words, when it was, how long the wait took, and whether the task ended by it. There is no name of a program, window, model or session in it, and no text or picture. Settings adds them up for each reason, and clears them. A pause that ends by itself is in it too. A break that is over before the task has to pause is not, and neither is a task that ended because the agent was ready or its turn was over.

**Hands** is the part of Workmate that takes the pictures and uses the mouse and keyboard (`internal/desk/hands.go`). It does so for both kinds of yes, wherever Workmate can notice a person.

- **It looks before each input**, not only before each step: whether the turn, the yes, the switch and the rights are still there, the commands of the session still go on by themselves, the server can be reached, the window that gets it may be used, and nobody touched anything. A text goes in pieces of at most 20 characters, with that look before each piece. Such a text ends at once if one of these is not so, and the model hears that a part can be there.
- **It gives way at once.** From the first touch of a person it does nothing more, and what was going on ends within a tenth of a second. It also does nothing while somebody holds down a key such as Shift or a button of the mouse.
- **Nothing stays down.** The keys of one step go down and up in one call to Windows, and so does a click. After a drag the button comes up, however that ended: also after an error, a Stop or a panic. A drag that goes wrong ends where it began. If another window lies there by then, Escape calls it off first, but only as long as the window that is dragged in still gets the keys. Else the button comes up at the first place on the way that is still of that window.
- **What Hands does carries a mark.** While it works, all other input counts as a person, also what another program makes: that can be somebody who works on this computer from afar.
- **In a pause it lets go of everything**, and also while a step waits for a yes. So the window of Workmate on that computer gives approvals again until the task goes on. A browser there still can only read and stop.
- **Pictures** are of one screen, at most 1280 pixels wide and high. The window of Workmate and the line at the top of the screen are not in them, and what is behind those is.
- **A locked screen**, or a question of Windows for an administrator, is no pause: the model hears it at once. The yes stays.
- **Three steps in a row that change nothing** in the window end the call.
- There is never more than one Hands, and none beside a DeskDive. What stands below about DeskDive at a step holds for Hands too. Only its card, its silence and a Stop that it hears itself are of DeskDive alone.

**After a yes for a task there are no more questions in that turn.** The next turn asks again, also when a kept message or a coordinator begins it, unless you approved that program for some hours or for the rest of the session, or let the session use the computer. The model does up to ten steps in one call and gets a picture of what came of it. Workmate looks before each step, and stops the call if one of these is not so:

- The task is still approved, its time is not over, and the switch and the right are still there.
- The computer can still write down what the agent does.
- The app has its connection with the server, so that you can watch and stop.
- The place that is clicked belongs to the approved program, and so does the window in front when it types.
- The window in front has not moved since the picture that the model points at.
- The key does not switch to another program, open the start menu or the like.

While a text is typed, Workmate keeps looking at the window in front, and ends the typing at once when another one comes there. With DeskDive that also holds while a text waits for a click on its card, and after that click. Only the card of the DeskDive that Workmate started for this task is no other window: Workmate knows it by its process, and what Windows does not tell counts as another window. An approved text can close its own window by its end. So Workmate looks for the click all the time, and once it saw one with the very same window still in front, another window of the approved program is no reason to stop. If the text is ended, the model hears that it may be complete. DeskDive gets the text in one piece, because it judges the whole of it. A step has at most 1500 characters, because DeskDive ends each step after 60 seconds; a longer text goes in several steps. If typing goes wrong, the model hears that a part can be there and looks before it types the rest, unless it is certain that nothing was typed. A program that does not come to the front is not used.

The window of Workmate, the terminals that Workmate knows, the desktop of Windows itself, DeskDive, programs that show a phone or another computer and programs that are there to start others can never be approved. Workmate knows them by the name of the program (`internal/desk/program.go`), and terminals by the class of the window too. The class also gives away the console window of a program that was approved. A terminal inside the window of another program, such as an editor, is only seen if it is a window of its own to Windows.

**An agent cannot approve anything with the mouse.** While a turn uses the desktop, the window of Workmate on that computer gives no approval to any session and changes no setting. In a pause of Hands it does, and while a step waits for a yes, because Hands lets go of everything then. Refusing and stopping still work. Approve on a phone meanwhile, or, with the [server inside the app](#the-server-inside-the-app), stop that session first. The window is also left out of the pictures, as far as Windows does that.

**A browser on a computer in use can only read and stop.** While a session uses the desktop of a computer, the server takes nothing from a browser there but a Stop: of a turn, of the desktop, of a merge that waits, and switching off [administrator rights](#administrator-rights-on-windows). For all else it says to use the Workmate window there, or another device. Those do what they always did.

- A pause counts as use, and so does a step that waits for a yes. It lasts until the app says that DeskDive or Hands is closed, also if the session is deleted meanwhile. A computer that goes away counts as in use for two minutes more, longer than a step can last. When it is back, its app says which sessions use the desktop.
- The server knows a browser there by the addresses of that computer. The app looks every two seconds whether they changed, and tells the server at once. An address from before counts as well until the app connects again.
- No step begins before the server confirmed on the line of now that it knows of that use, and of the addresses. If that takes more than 10 seconds, the step is not done and the model hears why.
- An older app says none of this with its connection, so there a computer that comes back is in use from its next message about the desktop.

**Watching.** The conversation shows the live picture, what happens now, and a line with the program, the time left and Stop. **Full screen** gives the picture the whole phone, with an open question or a step that waits for a yes under it. The window of the computer itself shows no picture: you are looking at it. A device that may not approve, such as the window of another computer that runs agents, gets no picture. Pictures are only in the memory of the server, the last one of each session, and gone with the end of the turn, the task or the connection. They are not in the steps of a session. The provider of the model gets them, and the agent program can keep them with its own data of the conversation on that computer.

**A person goes first.** While a task runs, Workmate notices each key, click and movement of the mouse of a person at that computer. It keeps no more of it than when the last one was, and whether Escape was pressed twice: no key and no place. What a program does there is no person, but while Hands works only what it does itself is not. In doubt it is one. This begins with the task and ends with it. If it stops by itself in between, it begins again, and until then it counts as if somebody is there.

**A pause ends by itself.** A task pauses when somebody uses the mouse or keyboard, when another window comes to the front, when the connection with the server breaks during a step, when steps change nothing and when DeskDive gives no answer. Nobody has to press anything. Ten seconds after the last touch it goes on.

- **With a yes for one program** those seconds count from the pause or from the last touch, whichever is later. So there is always a countdown in which you can stop it, and the approved program comes to the front again. **With the yes for the whole computer** a task goes on at once if nobody touched anything for ten seconds.
- **What the page says**: "Waits while you use" that computer, and then "Goes on in 8 seconds". Each new touch begins that anew. The app sends how long it still takes with each message, so the clock of a phone does not matter, and a message that comes late does not make it longer. **Go on** lets it go on sooner. Such a pause is no [question](#who-needs-a-person) and calls nobody.
- **After it** another DeskDive or Hands starts, and the model hears why there was a pause and gets a new picture before it does anything. No step is done again by itself.
- **Escape twice and Stop always count**: during a step, in a pause, during the countdown and while another DeskDive or Hands starts, also when none runs. Such a Stop closes it at once, also while it types. If the task ends or goes on for another reason, a Stop that DeskDive took itself is looked for once more before it closes.
- **Three times in a row** that steps change nothing, or that DeskDive gives no answer, ends the call. The model then stops there and tells you. The first two times it hears that it has to find another way. A picture in which the window changed begins the count anew for the first, and a call that went well for the second.
- **The time of a task runs on** in a pause.
- **If Workmate cannot notice a person** on a computer, a task on a yes for one program waits for **Go on**, as told below.

**A line on the screen itself** says "Workmate uses this computer. Press Escape twice to stop." as long as there is a task, and in a pause how many seconds are left. It stands at the top of the first screen, above other windows. It takes no focus, a click goes through it, and it is in no picture. If it cannot be shown, the task goes on without it.

**A step that waits for a yes.** With a yes for one program some steps wait for a yes of their own: Enter, Delete, Backspace, keys that close something, and text with a line break or that looks like a command. `Needs` in `internal/desk/needs.go` says which. It is a list of Workmate, for the same moments at which DeskDive 0.4.2 shows its card, and in doubt it says yes. No setting changes that. With the yes for the whole computer no step waits.

- **The card.** The page asks "Press Enter in Mail?", or "Type this in Mail?" with all of the text. The live picture stands with it, and **Approve this step** and **Skip this step** under it; **Stop** is in the line above, as always. Each line break in the text shows as ↵ and each Tab, which goes to the next field, as ⇥. Every other character that shows nothing, looks like a plain space or turns text around shows by its number, and so do those two signs themselves. A long text moves in its own box, so the buttons stay in sight, also in full screen on a small phone. The window of the computer itself has the same card without the picture.
- **Who may answer** is a device that may approve, or the window of Workmate on that computer: Hands let go of everything, so a click there is of a person. Not a browser there, and not the window of another computer. Both the server and the app look at that.
- **It stays** until somebody answers, or the time of the task is over. It is [a question](#who-needs-a-person), so it calls you. In a break of the connection it stays too, and takes no yes until the connection is back. The step is only in the memory of the server, like the picture, and gone with it.
- **A yes counts for that one step.** It names the number of the wait that the page showed, and so does a Skip. It is sent once, never kept, and does nothing a second time. If the step still waits some seconds later, the page says so, and you press it again.
- **After the yes** Workmate waits until nobody used the mouse or keyboard for ten seconds, or for one second if the yes came in the window there. Then the program comes to the front, and the step is done only if the window, its place and each pixel in it are still as they were on the card. Else the page says that it was not done, and the model hears that it has to look again. Only what is not of the window does not count, which is its edge and its round corners, and a caret that was seen to blink before the card came.
- **A window that changes by itself**, such as by a clock or a video, can so not be approved. If it never rests for 0.7 seconds, no card comes, and the model hears why. If it does, the card comes, and a yes does not count once something in it changed. Workmate does not look less strictly for it: the model can stop what moves, or ask you to do that step. The same goes for what looks different under the mouse, if you moved that in between.
- **For that look** Workmate keeps one sum of the pixels, and no picture, for as long as the card is there. It reads a window in parts of at most a million pixels.
- **After a Skip** the model hears that you skipped it, and the task goes on. It hears that too if the connection broke around it. A Stop, Escape twice and the end of the turn work as in any other wait, also between the yes and the step.

**Where Workmate cannot notice a person**, DeskDive does the work for a yes for one program, and shows a card of its own at the computer for those same steps. Only a click there lets such a step happen, and Workmate does not go around it. From a phone you can skip it. That card goes away after 10 seconds. Nothing of the step was done then, and the page says that you go to the computer first and then press **Go on** to have it done after all. If the model tries the same step again in that turn without that, Workmate refuses it. A yes for longer stays, because nobody stopped anything. If DeskDive calls off a step that waited for another reason, or another window comes to the front before the click, the page says that and the task pauses in the same way.

Nobody knows there whether a person took over. So a pause does not end by itself: the task waits for **Go on**, which only a device that may approve can press, and it looks again first. DeskDive still pauses when somebody uses the mouse or keyboard, and when steps change nothing. Such a wait counts as [a question](#who-needs-a-person), because another window can also come by itself, or the connection break, while nobody is there. It does not if DeskDive said that a person came in, or if Windows says that the mouse or keyboard was used in the last five seconds by something else than DeskDive: that person is there and knows. When DeskDive was typing itself, only what comes after its end tells that, so then it can take five seconds before it counts. If it is not known, it counts. A pause that DeskDive reports itself, because somebody uses the mouse or keyboard, stays quiet. With the [server inside the app](#the-server-inside-the-app) nobody can press **Go on**, so there the task ends instead, and so does a yes for some hours or for the rest of the session. A break there is something else, as told below under Without the server. The page and the model hear why, the turn goes on, and a new task needs a new yes.

**Stopping.** Stop on the page, Escape twice at the computer, or the end of the time. It ends the step that runs and closes DeskDive or Hands. DeskDive is also closed when it does not answer in time, so that a step cannot still happen later, and Windows closes it when Workmate itself is gone. The ordinary Stop of the session ends the task too, also when it is about a message that still waits. If all that it is about is over, a task that began later goes on, unless it began without a question on a yes for longer: that ends with any Stop, and the task with it.

**A Stop arrives, or you see that it did not.** The app confirms each Stop, Go on and Skip for the desktop as soon as it has it, also while DeskDive still closes. If that takes more than three seconds, the page says under the line with Stop that the computer does not answer and that the word goes on trying. That goes away as soon as it arrives.

- The server keeps the word until then, and sends it again over the next connection, before anything else on the desktop can happen. If the server knows that the computer is away, it keeps a Stop for a session that used the desktop when it went, or that may use the computer. That one comes before the task goes on. All else gets the answer at once that the computer is not reachable, and is not kept.
- Each use of the desktop has a number, and each wait for a person too. A Stop is for one use, and Go on and Skip are for one wait. So a word that comes late does nothing to what began after it, and twice is the same as once. A Skip for a step that a break called off does nothing more either. A yes for longer from before a Stop ends with it, and so does a later use that began on that yes without a question.
- A Stop that waits is not replaced by a Go on or Skip.
- Who presses what, and where, is as before. **Take over** and **Approve this step** are sent once. So is all of it to an older app, which confirms nothing: there the page cannot tell that it did not arrive.
- The server keeps a Stop on disk too, in `stops.json`, until the app has it. So it also arrives after a new start of the server, and the page says until then that it did not. It goes away with its session or its computer. A Go on or Skip is only in memory, because that lets an agent do something: after a new start the page still shows that it waits, and you press it once more.
- The ordinary Stop of a turn says it in the same way and with the same words. It is kept with the session, also when the server starts again, and goes with the next connection to the turn that it was for. The app confirms it before it ends the agent, so an agent that takes a while to end is no Stop that did not arrive. The words also go away when that turn ended by itself. A turn that the agent began by itself has no message that a Stop can name, so that Stop has an ID, and goes with each connection until the app has it or that turn is over. An older app that confirms nothing gets it once. This goes for each kind of agent.
- Without a task on the desktop the app can take 25 seconds to notice a silent line. The page says after three that the Stop did not arrive.

**Without the server** nobody can watch or stop it from afar. The app asks every two seconds whether the server is there. If it is not, no step begins and typing stops.

**The line for commands** is one long answer of the server. Only that one brings a Stop, and it can fall silent without an error while the server answers all else. The server puts something on it every 10 seconds, and the app makes a new line after 25 seconds of silence. During a task on the desktop that is too long. So with each of those questions the app asks for a mark on the line.

- If three marks are missing, and for four seconds nothing at all came while the app was listening, the line is silent. Then the app makes another one. That is four to six seconds after the line stopped, or some more if the server answers slowly.
- A slow line is not a silent one: each byte counts, also of a big message that is still under way. One or two marks that are late break nothing, and neither does a server that needs long to begin a line.
- It costs one small packet each way every two seconds, about 2 kB of text a minute, and only during such a task. A phone or another page gets nothing of it. There are no marks with an older server, or with the server inside the app, where the line does not leave the program.
- What stands between app and server can keep back what comes, or let no mark through. Then another line is no better, and each one would be a break for nothing. So after one silent line the app waits twice as long, eight seconds, and after a second one only the 25 seconds count, as without marks. The task then goes by the answers of the server alone, as with an older server. That costs a task one or two breaks.
- The app remembers that for the next tasks, until it starts again. Marks that came in time for about ten minutes in a row make up for one silent line, so it does not go back and forth.
- A line that is made anew is a break like any other, also if the server answered all the time: a Stop pressed since the last mark did not arrive. So it counts from that mark.
- After a break nothing happens on the desktop until a mark came on the new line, as long as marks count. What a person pressed meanwhile comes before that mark. That can take two seconds more.

What comes after the break depends on what was going on:

| When the connection broke | After it |
| --- | --- |
| At a step: a text, a key, a click, a drag, a scroll or a move | The task pauses, and [goes on by itself](#the-desktop). No step is done again by itself, and the model hears what was done, or that it is not known |
| A step waited for a yes | It still waits, and takes no yes until the connection is back |
| A step waited for a click on the card of DeskDive | It is called off, because nobody could watch it, and the task pauses in the same way |
| It was a pause already | It stays one as long as the connection is gone, and the page shows it again after that. The countdown then begins anew |
| Nothing was done, and nobody used the mouse or keyboard since | The task goes on by itself |
| Nothing was done, but somebody used them since, other than DeskDive | The task pauses, so that this person is not overruled |

Nothing goes on while the connection is gone, and a Stop that was kept comes first. Where marks do not count, that Stop can come a little late. So there a task on the yes for the whole computer has a countdown too, after each pause during which the connection was gone, whatever the pause was for.

- **When it broke** nobody knows exactly. It counts from the last question whose mark came, or with an older server from the last one that it answered. A step that ended after that counts as one that was going on, also if the break shows only while the model thinks.
- **Where Workmate cannot notice a person**, the task waits for **Go on** instead of a countdown. Whether somebody was there is then what Windows tells of the last input. If Windows does not tell it, that alone holds nothing up. The wait counts as [a question](#who-needs-a-person), and another break during it is no new one.
- With the [server inside the app](#the-server-inside-the-app) there is no such connection to lose. If the app cannot reach its own data, no step begins and typing stops. After that the task goes on by itself. Only where Workmate cannot notice a person, a step that waited for a click ends it.

After 15 seconds without the server a task on a yes for one program ends, also while a step waits for a yes. One on the yes for the whole computer waits until the server is back.

**After a restart** of Workmate nothing is approved any more. A turn that used the desktop never [goes on by itself](#never-lose-anything): it waits for **Go on**, also if no step was open. Then, and for a message that was kept, the desktop needs a new question.

**One session at a time.** A second one waits, and its page says who has the desktop. It gets its question when the desktop is free; one that may use the computer goes on by itself then, and its wait calls nobody. You can let it take over, or go on without.

What this does not stop is under [Safety](#safety).

## Administrator rights on Windows

A step that needs administrator rights shows a prompt of Windows, and all waits until somebody clicks at the computer. With **Admin** on, a session runs such commands without that prompt, with every model. It is only there on Windows. An account that is no administrator sees the switch too, and hears at the setup that it cannot have it.

**The switch.** It is in the bar above the message box, on one line with the model and the usage. A person chooses until when: until somebody switches it off, or 1, 4 or 8 hours. Settings has one switch for all sessions of a computer, also new ones, and there one session can stay off. Switching it on for all again clears that. While it is on for all, every page with the folders says so, with a button that switches all of it off.

- **It stays as it was** after a restart of Workmate or the computer, with the same end. The end is a moment and not a length, and each command looks at it.
- **Archiving or deleting a session** switches it off for that one. One that a person switched off while it is on for all stays off, also when it is taken back. A session that another one starts does not get it, unless it is on for all.
- **The first time is at the computer**, in the window of Workmate: Windows asks once, and the helper is set up. After that a phone can switch it on too. This is one of the two exceptions to [the rule that only the window gives more rights](#reading); the other is [a tool for one session](#a-tool-from-a-phone). It needs a device that may approve. Every device can switch it off.
- **An agent cannot switch it on**, and neither can a computer that runs agents. The window does not take it while a session uses the desktop.
- **Where agents only work in the sandbox**, it cannot be on. Choosing that switches it off everywhere.

**The tool.** `run_as_admin` takes a command for PowerShell, a folder and a reason. On Windows it is always in the list, because a conversation of ChatGPT that goes on gets no new tools. It looks at each call whether Admin is on. If not, it runs nothing, and the agent hears to go on with the rest and to say which step waits.

- **The switch is the yes**, so no command asks. An account with Never for commands or for changing files in that folder cannot use it.
- **A session in the sandbox can have it too.** Its command then runs outside the sandbox, on the computer. The page says that before it goes on.
- **A command** gets 10 minutes, no window, and gives back the last 32 KB of what it said. Stopping the session, switching Admin off or the end of the time stops it, with all that it started itself. What it let Windows start, such as a service or a scheduled task, goes on.
- **While a [vault](#vaults) is in use** a command waits, also of a session in the sandbox. After a minute the agent hears that nothing ran, and why. While a command runs, a vault is refused.
- **While a command runs** no folder of that computer gets another name, because nobody knows which folders it reaches.
- **Linking a device or replacing Workmate** is for a person, so a command that names that is refused.
- **What ran** stands in Settings: each command with its session, time and result, and who switched Admin on or off. Without a line in that log nothing runs. A password can be in a command, so the log is one of the places that [stay closed](#reading) for every agent.

**The helper** is a program of its own, `workmate-admin.exe`, so that neither the window nor the network part ever has these rights (`internal/admin`).

- The setup copies it to `Program Files`, where only an administrator can write and no other user can read, with the user, the place of Workmate and a public key. It makes one scheduled task without a time of its own, `\Workmate\Admin`. Starting that task needs no prompt.
- **The helper has to match the app.** `check/build.sh` builds the helper first and puts its SHA-256 in the app (`admin.Mark`), in an own build as well as in a release. The setup reads the `workmate-admin.exe` beside the app once and compares that. Another one is not started, and the page says why. What was read is started from a new folder in the settings, by its real path, and held there so that nobody can write or move it until the setup is over.
- An app that was built in another way has no such hash. It works, also with a helper that was set up before, but sets none up.
- It starts with the first switch that goes on and ends with the last that goes off, or when Workmate ends.
- It takes one connection on a named pipe: from this computer, from the same user, from the program file that was given at the setup, and with an answer to a new challenge that is signed with the key. The app looks in turn whether the other end is the helper in `Program Files`.
- **An update** lays the new helper beside the app, once the new app works. The copy that was set up stays, until a version speaks another language with it. Then the next switch asks for the setup again, at the computer. A copy of Workmate in another place asks for that too.
- **Remove the helper** in Settings takes the task, the program and the log away, after one prompt. If the helper beside the app does not match, the copy in `Program Files` does it itself, which a person approved and only an administrator can change.

What it does not stop is under [Safety](#safety).

## Vaults

**Not released yet.** All of it is built, but no release has the keeper. So the window shows nothing of this, and the app refuses it, until there is one: see "A new version of the keeper" below.

A vault is a password manager to which Workmate brings a new key, so that nobody has to copy it. The first kind is 1Password.

**The keeper** (`workmate-keeper`) is the only program that uses a vault. It is apart from the app, because the library of 1Password is larger than the room that the app has left. The app fetches one fixed version when the first vault is added, in Settings of the window. It starts only if its size and SHA-256 are those that the app knows, and those are looked at again before each start. It runs for one task and stops. It opens no port, writes no file, and takes no sign-in from an argument or the environment.

| What | How |
| --- | --- |
| Adding one | In the window: the name of the vault and the token of a service account, not your own sign-in. With it can come the name of a second vault that Workmate only reads, for keys that can make keys. The vault is kept only if the try works |
| The try | A made-up value goes in, is read back, compared and removed. If it broke off halfway, the next try first removes what was left |
| A token that reaches more | It is refused if it reaches any vault that you did not name, also one with the same name |
| Who may | Only the window of this computer, and not while a session uses the desktop. Not a phone, another computer or an agent |
| Removing it | The app forgets the sign-in, also during a try. The service account itself you delete at 1Password |

**The sign-in** is on this computer and never at the server. It is locked with the account of Windows, so on Linux there are no vaults yet. The page never gets it back, and the setup that a session can read does not have it.

- **Agents work only in the sandbox:** that lock is all.
- **Agents may work directly:** it is also locked with a password of 12 characters or more, which you type at each use and which is not kept. That holds for every choice but "Only in the sandbox".
- **Direct work is switched on later:** a sign-in without a password is removed, also when the choice is put back or was changed in the file. You give it again, with a password.
- **Where agents may work directly, one without a password is never opened**, whatever the settings say of it and whatever you type. That goes by what lets an agent work directly now: the choice for all folders, each folder by itself, sessions without a folder, and **Use from sessions**. One of them is enough, and a choice that Workmate does not know counts as direct work.

**While a vault is in use** no agent begins to work directly on that computer. That holds as long as any keeper lives there, however long that takes, also after the app started again and before the first agent of that app. A message waits, and its conversation says why. A command from another session, or [as administrator](#administrator-rights-on-windows), waits for a minute; then nothing was run, and the answer says why. Neither says which key it is about. If an agent works directly already, or left something running in the background, the vault is refused. An agent with nothing to do is let go first, because it could still begin a turn by itself, and the vault waits until it is gone. Its next message starts it again, in the same conversation.

**Where it connects.** The keeper reaches only the site of the vault, which stands in the token and has to be of 1Password, and that of the service whose key it changes. It connects through one place in its code, with HTTPS, without a proxy and without following to another site. The library of 1Password is a closed part that asks its surroundings for every connection, so it gets that same one. A test runs the real library and looks where it goes, and another one looks that no other file of the keeper has a network of its own.

If the vault does not answer within the time of a step, that counts as "not sure", also if its library never comes back.

**One keeper at a time.** The app writes down which keeper it started, in `keepers.json` and not with the vault, before that one gets its task. As long as it runs, no other is started for whatever vault or key, also not by the next app, or after the vault was removed and added again. A keeper that has the only copy of a new key does not end by itself. If it can never finish, a person can end it: at its key change, or under the vaults in Settings of the window. They first read what is lost with it.

If `keepers.json` is there and cannot be read, the app looks which programs run from the folder of the keeper. Each of those counts as one that may have the only copy of a new key: no other keeper starts, nobody works directly beside it, and a person can end it. As long as the app cannot look, it is the same as if one runs.

**After an update** the next app reads the vaults from its settings. If a try was cut off by it, the next try removes what that left, once the keeper of the last one ended.

**A new version of the keeper** comes with a version of Workmate: the owner releases it, and then its version, sizes and hashes go in `internal/app/vault.go`. An app never takes another one by itself.

### Changing a key

**Where it is.** Only for a computer that has the keeper and a vault. Elsewhere no session is offered the tool, the page shows nothing of it, and the app refuses it. That also holds with an older app or an older server. The constant `KeyChanges` in `internal/wire/wire.go` can shut all of it at once.

A coordinator or lead asks for a new key in the place of one that is in use, or a person begins it. Workmate makes the key, puts it in the vault, tries it, and asks a person whether the old one is revoked. No session, model, server or log ever has a key. The page only has what a person types in the window, until it is sent.

**The steps.** The keeper holds the order, and nobody can change it.

| | Step | If it fails |
| --- | --- | --- |
| 1 | Put a made-up value in the vault, read it back, remove it | Stop. Nothing was made |
| 2 | List the keys at the service, and find the one to replace | Ask which one, or stop |
| 3 | Make a second key with the same rights, under a name that only this task has | Stop. If it is not sure whether it was made, look for that name, and never make a second one |
| 4 | Store it as a new item in the vault. Nothing is written over | Hold it and ask the person |
| 5 | Read it back and compare it | Hold it and ask the person |
| 6 | Try it at the service, with a request that changes nothing | Try three times. Then revoke the new key, archive its item, look how it is with the old one, and stop |
| 7 | Clear up. Both keys work, and the question about the old one stays | See "Clearing up" below |
| 8 | After the yes of a person: revoke the old key by its number, and see that the service no longer has it | Look how it is with the old key, and say only that |

Where only a person can make keys, steps 2 and 3 are not there, and at step 8 the person revokes the old key. The keeper can only see that key go if it saw it work before. So the order is fixed, and the page gives it: the person gives the old key, the keeper sees it work, the page says to revoke it at the service, and the keeper looks whether it is gone. Who does not give it, or revoked it before, ends it without a look: then the end is "not checked".

**What a person sees**

| Where | What |
| --- | --- |
| The first column | A row as long as one goes on, with a mark if it waits for a person. One that ended stays there until somebody looked. It gives the sound of a question |
| A phone or browser that asked for it | One of three [notices](#a-notice-on-a-phone), also while Workmate is closed |
| Key changes, under Settings | All of them, for each computer with a vault, and the button to begin one |
| The page of one | How far it is, one question at a time, and at the end what was cleared up and what was not |
| Settings of the window, under the vaults | Which program uses a vault now, and the button to end it |

- **Typing a key or a password** is only possible in the window of that computer. A phone says so, and shows no field for it. The browser does not keep these fields or fill them in, and they are empty after sending, after an error and when the page is left.
- **The question about revoking** shows the name and number of the old key, and when it was made and last used, or that the service does not say. Nothing is chosen in it: a tick comes before the button, and a word goes out once. If a try failed, or nobody saw what came of it, the question comes back and first says that, with the reason. That holds after a restart too. If the program for the try stopped before it asked the service to revoke anything, the question says that the try did not begin.
- **What may be left** is named only as far as it is known. From step 7 on the new key itself has the name `workmate-…`, so then the page names only the made-up value beside it, `workmate-…-try`, and says to leave the key. It says to remove what has the name only if the new key surely was not ready: a keeper said so, or was taking it back. A keeper goes on with a new key also if the app stops, so if nobody saw the end, nobody is told to remove anything.
- **Of the old key** the page says only what was seen, and when nobody looked it says that. If the service gave the old key another value instead of making a second key, each text warns that the new value can be the only one that works, also once it is over.
- **Before a person ends a program** they read what is lost. Once the new key was seen in the vault and seen to work, that is nothing: it stays there.
- **Which key it is** always shows with its number, because names can look the same.
- **Names from a service and what a session wrote** are shown as text, cut if they are long, and with a mark for characters that do not show.
- **Names of keys leave the page** when the change is over, when the device may not see it any more, and in the window while a session uses the desktop.

| State | What goes on | What a person can say |
| --- | --- | --- |
| `asked` | A session asked. After an hour without an answer it did not start | `start` with the service, the vault and the key that may make keys, or `refuse` |
| `work` | The keeper is at one of the 8 steps | `stop` |
| `waits` | A question, for at most an hour: which key it is, or whether to try again. At step 8 it waits for the person to revoke the old key at the service | `pick`, `again`, `stop` |
| `holds` | The keeper has the only copy of the new key. It waits without end, and agents that work directly there wait for it | `again`, or `drop` after reading what is lost |
| `alone` | The app started again, and a keeper of before is still busy. Agents that work directly there wait for it | `drop`, which ends it |
| `clears` | Something may be left at the service or in the vault. The app tries again by itself, unless something has to be typed: then it waits, and `needs` says what | `clear`, `leave` |
| `revokes` | The new key is ready, and the old one was not seen to go. This waits for days if need be | `revoke` with the old key exactly as it was shown, or where a person revokes it with the old key itself, or `keep` |
| `over` | One line stays: the service, when, how it ended, and the number of the new key. If a model could choose the old key and it came to that, also which model, the word Private or Shielded that the person saw, and that it chose or why not. The app keeps 200. The first to go are those that did not start, because a session can make those by itself. One that says that something may be left goes only by a person | `forget` |

**At step 8** only a refusal of the service means that the new key does not work. If the service is busy or away, the end says that it could not be seen, and the question about revoking stays.

**How many can wait for a yes:** 5 of the sessions in one folder, and 20 on a computer.

#### A local model that chooses the old key

At the start a person says who chooses the old key, if more than one fits: they do, or a local model that is [on for private work](#which-local-models-may-work-privately). Without such a model nobody is asked, and where a person makes the key there is nothing to choose. The model does nothing else: the keeper keeps the order, and makes, stores, tries and revokes as without one.

It works in a [private thread](#the-sandbox-of-a-private-thread) of its own, only when the keeper asks which key it is. The app holds that question back. So the keeper does not know who chose, and still asks no more than one question at a time. The thread has exactly three tools, and none of the agent itself:

| Tool | What it does | What it can give along |
| --- | --- | --- |
| `list_keys` | Gives the keys: a number from 1 on, the name, and when each was made and last used | Nothing |
| `choose_key` | Chooses one of that list | That number |
| `ask_question` | Asks one of the eight fixed questions of `internal/laid`. The person sees it, and the session that asked for the key can give a hint | The number of the question |

- **It never gets** a key or a part of one, a sign-in, an address, or the number that the service has for a key. What looks like a code in the name of a key does not go to it either, because somebody can have typed a key there. A long name of words and numbers does. In doubt it is hidden: of 32 bytes or more only a name of words and short numbers with a mark between them shows, without two words of one size beside each other, so some ordinary names are hidden too. Characters without width are left out before that look. What stays possible is a code that looks like a few words, such as one of only letters in groups of unequal size. The key that signs in at the service is not in its list: only a person can choose that.
- **What it says counts for nothing**, also not that something worked. Nobody reads it, and it is deleted with the thread. Names of keys, and what a session wrote, are given to it as text that is no order.
- **It has three turns and 8 minutes**, and at most two questions, together with those of the keeper. Its thread ends after those 8 minutes, also if a question of it is open: that one stays, and the person chooses. If it chooses nothing in that time, breaks off or does not start, the person gets the question as without a model, with a fixed reason beside it. That is also so if its [gate](#the-sandbox-of-a-private-thread) does not let a question of the agent through. The reason then says that and nothing of the question. `myself` takes the choice away from it at any moment, and `stop` ends the key change.
- **If its tick goes away before it chose**, the key change stops and clears up, and the old key stays. A change of the model or its address does the same.
- **The person sees what it chose**, and that nobody looked whether it is right, at the question about revoking. Until then both keys work. Its choice is never a yes to revoke.
- **After a stop or a crash of the app** its thread is cleared up at the next start, and the key change goes on as any other.
- **While it chooses, nobody can let agents work directly on that computer**, if the person was told that it is Private. That also holds for the clearing up, until its sandbox and both volumes are gone. If the clearing up cannot be done now, because Docker is off for example, the setting is refused with how many there are, and a person can confirm in the window there that what is left becomes Shielded, as for [other private threads](#who-reads-who-asks-who-hears). The list of private threads on that computer keeps which ones were told to be Private, so it also holds after a new start and once the line of the key change is gone.

`GET /app/keychanges` and what the server knows name the model, how far it is (`waits`, `chooses`, `asks`, `chose`, `left`) and that reason. The ID of its thread is in neither, and a person cannot open that thread. The code is in `internal/app/keyhelp.go` and `internal/server/keyhelp.go`.

**Who gets what.** Nobody gets a key.

| Who | What they get |
| --- | --- |
| The window of that computer, and a device that may approve | The states, and the names, dates and numbers of keys. The window shows nothing while a session uses the desktop |
| Another computer that runs agents | Nothing |
| The session that asked | That it began, at most two of three fixed questions, and one end, all from `internal/laid`. If the person did not say within an hour whether the old key goes, or something is still left then, it hears how it is at that moment, and nothing after that |
| A local model that a person lets choose | The names of the keys, when each was made and last used, the name that the person gave, and what the session wrote |
| Diagnostics | How many are not over |
| The server | The same as a device that may approve, only in memory. It forgets that when the computer goes. While a device has [notices](#a-notice-on-a-phone) on, it writes down the random number of each key change, when it began, and which notice was given |
| The push service of a browser that has notices on | That this server sent a notice, and when |
| The disk of that computer | The state. Names and numbers of keys, and what the session wrote, are locked with the account of Windows |

**What a session writes** is at most 1,000 characters each time, and is only shown to the person. It chooses no service, vault or key, and no keeper gets it. If a person lets a local model choose, that model reads it too, as a hint.

**What is typed** is typed in the window of the computer itself: the password of the vault, a key that may make keys, and, where only a person can make keys, the new one and the old one. It goes to the keeper and nowhere else, and is asked again at a next time. A request through the server has no place for it. `needs` says what the next yes needs. `may` says what it can take too: at clearing up that is the key that may make keys, if it was typed, because it is needed only if the new key has to go.

**Where agents may work directly** no keeper starts without the password, and no agent works directly as long as one lives. One yes can take two keepers, the first to clear up and the next to do the task, and the password that came with it counts for both.

- **A yes waits for an agent that is at work**, for at most 10 seconds. The session that asked often begins a turn just when a question shows, because what it hears waited for the same keeper. Meanwhile no other word about a key is taken, except one that takes this yes back: keep, refuse or stop of a person, on any device that may say it, and stop of the session that asked, which stops no revoking. That ends the wait at once, and it is looked at once more in the same step that writes down that the keeper begins. So who hears that it is taken back can be sure that no keeper starts for it. If the taking back cannot be written down it is refused, and the yes ends all the same: what is not sure never revokes. Stop while a yes to revoking waits only ends that yes, and the question stays. Who said yes hears that it did not count. Once the keeper is there a stop goes to it, and no second keeper starts for that yes. A stop after the keeper was told to revoke is refused as too late. If the question changed, or the agent goes on, nothing is done and the page says so. The password is checked before the wait, so a wrong one is told at once. That check opens the sign-in to the vault for a moment, also beside an agent that is at work, and clears it again. During the wait the sign-in is not open, but the password that was typed stays in the memory of the app, because it is needed once more: the sign-in is opened again after the wait, and if that password does not open it any more, or the vault was removed, nothing is done either.
- **A question** holds agents up for 10 minutes. After that the keeper is let go, and once it is gone they go on. An answer starts a new one, with the password.
- **A keeper with the only copy stays, and agents wait as long as it does.** A person sees that in `shuts`, with `holds` and `alone`, and can act: try again, or end it after reading what is lost.
- **What the app has:** it forgets the sign-in and what was typed when the last keeper of that yes has them. The keeper holds on to the key that may make keys, because without it the new key cannot be revoked if it has to go.

**Clearing up**, at each end:

| Place | What Workmate removes | What it cannot |
| --- | --- | --- |
| The keeper with the keys in its memory | It ends after each task, and writes no key to the disk | Its memory could have been in the page file or the sleep file of Windows |
| Pages that are open | The names go when they hear of the end | A page without a connection clears them when it is back. A picture of the screen stays |
| The new key | Never while it is not surely in the vault. If it does not work it is revoked, and its item archived | If the computer restarts while the keeper has the only copy, that key is lost. Then it is revoked at the service, and nothing is done with the old one |
| The sign-in to the vault | Nothing: it stays locked for the next time, and **Remove** takes it away | - |
| Connections | They are closed | What the service and the password manager log themselves |
| What the session heard | Nothing | It stays in its conversation: fixed words only |
| The private thread of a model that chose | [All of it](#what-happens-at-the-end-of-a-private-thread), as soon as it chose or stopped | What the program that runs the model keeps itself |

**What it does not promise**, and the page says so where it matters:

- "Works" means that the service took the new key for one harmless request. Workmate does not know which places use the key.
- Where agents work directly they have the rights of the person. A password and the pause of all direct work make it harder to get at the keeper. That is a shield and not a wall.

**The proof.** `TestKeyChange` in `check/keychange_test.go` does all of this once, on Windows: a real browser for the person, the real server, app and Claude Code, and the real keeper, fetched as from a release. Only the model, the service and the vault are made up. Another one is at a service where a person makes and revokes the key, up to "revoked". The last one breaks the vault while the keeper has the only copy, and starts the app again beside it. After that it looks for every key, the password and the sign-in in each answer, page, request to the model, log and file. The made-up service and vault are in `check/keeper`, which only that test can build into a keeper. On GitHub it has a job of its own, which hands nothing on to the build. The version and the hash of its browser package are in `check/package-lock.json`. `check/keeper.sh` looks that it is in none that is handed on.

**After a crash or a start** the next keeper gets the last note of the one before, unchanged, and clears up before another key change begins. It starts like any other: where agents may work directly, not by itself but after the password. It never revokes the old key: that takes a new yes.

**An update** waits as long as a keeper is there, also while that one waits for a person. It holds no agent for that, and says that it waits for a key change, but not how far that is.

**What the thread hears** can come later. If the server cannot give it now, or the session went on for too long without a person, the app tries it again for a day. A question that was sent once keeps its number, so there are never more than two, also if the server started again.

**If the app cannot write its file**, what a keeper said still counts: a person sees that it holds the only copy, and can answer. `late` says that it is not written down, and the app tries that again by itself. A note is written before the keeper does what is in it, or it does not do that, and a word of a person that cannot be written down is refused.

**If the app cannot read its file**, it keeps that beside the new one, as `keychanges.json.unreadable-` and a part of its hash, and a line says so until a person takes it away. That holds however often it starts again. If the file is only in use by another program for a moment, the app waits for it: nothing begins meanwhile, and `late` says why. A keeper that still lives keeps its state `alone`, also if what was written of its change cannot be read, because it may have the only copy. If only the locked names of one key change do not open, that one ends as it surely is: a new key that was ready is still called that. `unread` says what a person has to look at.

## Shared files

Each folder where sessions work has a place for loose files, for you and for those sessions. It is on the server, so it is the same from every computer, and git does not see it. With the [server inside the app](#the-server-inside-the-app) it is on that computer.

- A session shares a copy of a file it can read, and takes a copy of a shared one. What it gets from another computer arrives there too.
- It reaches the shared files of its own folder and of the folders in it, where its model may work without a question. It does not see those of the folder around it or beside it. The server checks that.
- It can replace only a file that it made itself. Deleting is for people, on a device that may approve.
- A file from a session on a local model goes to an outside model only after a yes. Its name does not go there either: a session with an outside model gets a made-up one in the list, in the question that it can look back at, and for its copy. You see the real name everywhere, also in the question. Who may read that session gets the real name.
- You find them under **Settings, Shared files**, and can add some there. What a session shares also shows in its conversation.
- At most 100 MB for one file and 10 GB together.

### A page that a session made

An HTML file, such as a prototype, has a button **Open** beside **Save**. It opens next to the conversation, or in its place on a phone, and **Full screen** gives it the whole window or the whole screen. Shared again, the new version shows by itself. Only HTML for now, not pictures or Markdown.

An agent made that page, so it is not trusted:

- It runs in a frame with an origin of its own. It has no sign-in, storage or requests of Workmate, and cannot read or replace the page around it, open a window or show a dialog.
- It gets nothing from the network and sends nothing there, so all of it must be in the one file. It cannot send its own frame elsewhere either.
- The bar above it always shows, also in full screen: that it is a preview, which session made it, and the way back. Escape works too. A question of an agent shows as a button in that bar and is answered in the conversation.
- `go test -tags check -run TestPreview ./check` opens a page that tries all of this in a real browser.
- **What this does not stop:** WebRTC. Browsers have no rule that closes it. Workmate takes it out of the page, but a page made for that can get it back, and then send away what is in it or what you type in it. So do not type a secret in a preview.

## Files with a message

You can add files to a message with **+** beside it, or **Add files** at a new session, and paste an image from the clipboard. A message can also be only files. This works on every device and in the app window, for every model.

- **There is no limit of Workmate** on the size of a file, on how many go with a message, or on how long they take. That is for a person: on a device that may approve, or in the window. A browser on a computer that runs agents can be used by an agent, so it keeps its limits: 10 files in a message and 10 MB for one, 10 GB of those together on the server, and 30 that wait. Shared files keep theirs too.
- **A file goes in pieces** of 128 KB to 8 MB, as large as go in a second or two. The page, the server and the app each hold no more than a piece or a buffer of it. The state on the file itself says how far it is, such as `45% of 1.2 GB`. If the connection breaks it says `waits, 45%`, asks the server how much is there and goes on from that byte, by itself for about a minute and later with **Try again**. If the server started again meanwhile, the file begins anew.
- Until all files are on the server **✕** stops the sending, and the message is only sent after that. The files and the words stay, and **Try again** goes on. What went wrong with a file stays beside the message until you remove it or send. Removing a file takes what there is of it off the server.
- **The disk is the real border.** The server and the app keep a twentieth of the disk free, and at most 1 GB, for what Workmate writes itself. Both look before a file comes in and again every 16 MB, because the files of two messages can come in at once. A file that does not fit is refused before it is sent, with how much room there is. If the disk fills up meanwhile, the sending stops, what came goes away, and the page says so.
- If the clipboard holds text too, only the text is pasted: a table also comes with a picture of itself.
- PNG, JPEG, GIF and WebP show as an image, in the message box and in the conversation. The server and the app tell that from the first bytes, not from the name. All else is a file to save, also HTML and SVG.
- The agent gets the path of each file, and never what is in it. With one above 10 MB it hears to look only at the parts that it needs. Claude Code opens it with its own tool; Codex gets the images themselves too, up to 20 MB each and 40 MB together, because a message to it has a border. A larger one goes as a file, and the page says so before you send. If a model cannot see images, an image is refused, and the page says so before you send. If nobody knows whether a local model can, the page warns.
- An image above 25 MB shows as a file, so that a phone does not load all of it.
- A message that you change or send again names the files that the session has already. They are not sent a second time.
- When a session goes to another model, that one hears the names of the earlier files and where they are.
- If the connection breaks while the app fetches a file, it goes on from where it was. After six tries in a row without a new byte, with pauses of a minute together, it gives up. A try also ends when nothing comes in for 20 seconds. There is no limit on the whole. What a crash left half goes when the app starts again. Meanwhile the session counts as busy and can be stopped, and its sandbox stays. If a file still does not reach the agent whole, the agent does not start, and the session says why.
- An app that is too old for this gets no message with files, because it would leave them out without a word. One from before files of any size gets no message with a file above 10 MB or with more than 10; the page says that before it sends them. An older server takes 10 files of 10 MB, and the page says that when you add one.

**Where they are, and for how long:**

| Place | How long |
| --- | --- |
| In the page | Until you send them. They are gone when the page loads again |
| On the server, without a message, also half files | One hour after the device last brought something, or until the server starts again. Only that device can use them |
| On the server, with a message | Until the session is deleted |
| On the computer, directly | In `.workmate`, beside the session's own copy and outside git, until the session is deleted, also if the folder is not linked any more |
| In the sandbox | In a folder beside the copy, until the session is deleted, also if its unfinished work stays. What else is in that folder, such as files that the agent made, stays with that work. If removing fails, for example because Docker does not run, the app tries again at its next start, and so it does for a whole sandbox. The copy that the app makes on the way there goes at once |

**What keeps it safe:**

- The server makes each name plain: no folders, no hidden files, no characters that reorder text, no names that Windows keeps for itself. The app checks that again, and does not follow a link in the place of its folder.
- Every approved device can fetch the files of a session, as it can read the conversation. A file is found only under its own session, and never among the shared files.
- A file never opens as a page of Workmate: it goes out as a download, with a type that is one of those four images or no type at all, and in a sandbox without scripts.
- **What this does not stop:** directly on the computer, another session in the same linked folder can read them, as it can read everything in that folder. The page says so in one line: at a new session when you add files, and later at the first files of a session. So for a session on a local model, use the sandbox or a folder of its own.

## How a session is kept

1. **Conversation.** Every message and step goes to the server straight away. If the connection drops, the computer goes on and sends the rest later.
2. **Files.** After every turn, and every two minutes in a long one, unfinished files are stored on the server as a hidden git snapshot. Ignored files, such as `.env` and installed packages, do not come along. A folder without git needs git first.
3. **One writer.** Each session has one computer that may write, with a number that goes up at every takeover. The server refuses writes that carry an old number.

### A copy for each session

Two sessions in one folder must not get in each other's way. In a folder with git, each new session therefore gets a worktree and a branch of its own, at its first message.

- The copy is in `.workmate` inside the linked folder, and git does not see it. It starts at the commit the folder is on. Changes there that are not committed yet do not come along, and neither do ignored files such as `.env` and installed packages.
- `.workmate` is a normal folder. If it is a link to another place, Workmate makes and removes nothing there, and a session with a copy stops with a message that says what to do. The linked folder itself can be behind a link.
- The branch is called `workmate/` and eight characters, not the words of your message, because a branch often ends up in public. An agent may rename it or start another.
- If the copy cannot be made, the session stops and says why. It never goes to work in the shared folder without telling.
- Directly on the computer, a folder without git, or without a first commit, works as before: all sessions share it. The same goes for a folder deeper in a repository, because a copy would show the agent more than the linked folder. Sessions that began in the folder itself stay there.
- Making the copy starts no hooks from the repository, because an agent could have written those.
- A copy keeps sessions apart. It is not a wall: see [Safety](#safety).

A copy goes when its session is [deleted](#archiving-and-deleting), unless it holds work that is nowhere else. If git takes a copy for that of another session, such as after its repository was deleted and linked again, no turn begins in it: its commits would land on the branch of the other one. The conversation says so, and where its files still are.

### Pull requests

Each session shows its pull requests on GitHub, in the list and above the conversation: draft, waiting for review, approved, changes requested, merged or closed. While one is open, it also says that its checks (CI) are running or failed.

- They are found by the branches on which the session committed, also with a merge that made a commit, and by `gh pr create`. A branch that a session only looked at does not count, nor does one with the same name from a stranger's fork.
- The app asks GitHub after each turn and every minute while a pull request is open. News of a pull request, such as a check that begins or ends, does not move the session in the list and does not count as using it.
- It asks about 40 branches or pull requests at a time. If that takes GitHub too long, it asks them once more in groups of 10. Of a group that fails, what was known stays, and the others go on. A session that just ended a turn is asked about again after a minute then. If all of the first 40 fail, it tries 10 of the rest, and only stops if those fail too: then GitHub is down.
- It uses the sign-in that is on the computer already: that of `gh`, or the one git pushes with. There is nothing to add, and the sign-in does not go to the server. `gh` refreshes it from time to time. So when GitHub refuses it, the app looks once for a newer one and asks again with that. If that does not work either, it asks GitHub nothing for five minutes. Some addresses refuse each sign-in of this kind. So it first asks whose sign-in this is, and if GitHub answers that, only that one address gives an error and the rest goes on. Once GitHub is one of the [tools](#tools), that sign-in takes over.
- If a repository has no rule that asks for reviews, GitHub draws no conclusion. Workmate then takes the last word of each reviewer who may write.
- For an open pull request the app also keeps its last commit, the names of its checks with how each one is, and whether it can be merged. Of a check that ran twice for the same event only the newest counts. At most 30 names go to the server, those that failed first, and a number for the rest. The names of all pull requests of a session together take at most 4 KB on the way to a page, shared evenly, and the rest counts in that number. A name comes from the repository, so it is cut at 80 characters and loses what cannot be printed. The page shows these with the [piece of work](#pieces-of-work) of a coordinator.
- It can be merged if it is no draft, GitHub says that it can be merged, all checks passed, no review is still required and nobody asked for changes. While GitHub works out whether there are conflicts, what was known stays, as long as the commit, the state and the checks are the same.

### Folders and groups in the list

Two sidebars stand on the left of the conversation. The first has the folders, the second what is in the folder that is open. On the right stand the [threads](#coordinator-and-lead) of the coordinator that is open, also while a lead or another session below it is open. A lead without a coordinator has nothing there. No folder unfolds in them, and only the first is indented.

**The first sidebar** has each computer with its folders. In the Workmate window that computer stands on top, and the others follow by name; a browser or a phone has them all by name. Under the name stands "this computer", "linked", or that it is [not reachable](#folders-and-groups-in-the-list) and since when. Its folders stand a step in under it:

- the work folder, and a step in under that every folder right in it, also without sessions;
- under each of those the deeper folders with a coordinator, as a box, however deep they are. No other deeper folder has a row;
- what is linked outside the work folder, below the small line "Other folders".

[Sessions without a folder](#sessions-without-a-folder) count on the row of their computer. With one computer, which has no row, they stand on a row **Without a folder** at the end, which is only there as long as there are any.

With one computer there is nothing to tell apart: its name shows nowhere, and all stands a step to the left. If that one is not reachable, a line on top says it, without a name too. The names come and go at once with the second computer, and what is open stays open. A computer that was removed keeps its folders at the end, as long as a session of it is not archived.

**No row moves by itself.** Folders stand by name, without looking at capitals and with numbers as numbers. A session that starts, ends or is archived moves none, and neither does a computer that goes away or comes back; only a coordinator that begins or goes makes or takes a box, and with one computer the first and the last session without a folder make and take their row at the end. Only a computer that can be reached tells which folder is its work folder, so each device remembers that.

**A row counts what is in its folder and in all deeper ones**, up to the next that has a row of its own: the sessions, and in red what waits for a human. What works without a folder counts on the row of its computer. So all that waits counts on one row, once. A folder without sessions is quiet, without a number. A box says how many threads there are, and opens the coordinator. Every other row opens in the second sidebar, and so does the name of a computer. A device that wants to join stands on top.

**The page opens at the folder that was open last** on this device. If that one is not there any more, it opens the folder of the first session that is not archived: one that asks something goes first, and then the newest. Without such a session that is the work folder.

**The second sidebar** is one folder. It goes along with the conversation. You can also open another folder there, and the conversation stays. From top to bottom:

- **Where it is**: the folders around it from the top on, on one line, and with more than one computer that computer first. Each part opens that folder, so one press goes to any folder above it. Without room the long names in the middle get shorter first, and with more than eight layers the line wraps. Under it stand an arrow to the folder right above, the name of the folder itself, which is never cut off, and the gear for [its settings](#linking-folders). A folder without a [coordinator](#coordinator-and-lead) also has a balloon there, to begin with one. This part stays in its place while the rest scrolls.
- **The coordinator**, if there is one: a box with how it is doing, how many threads it has and how many of those are at work, and in red how many wait for you. The threads themselves are not in this sidebar.
- **Sessions**, with their number and **+ New session**, where you can also make a new folder or begin [in a repository from GitHub](#a-session-in-a-repository-from-github). One that is still on its way stands here too. What waits for a human stands first.
- **Folders**, with their number, on the ground of the first sidebar. Each has in red what waits in it and in all deeper ones, and a balloon if it has a coordinator. It always opens its own page, so every folder can be reached, also without sessions. **+ New folder** stands above them, on a phone too. In a repository nothing can be made there, and if it has no folders to show, this part is not there.

**A new folder** gets a name in a box under that button, and the computer makes it in the folder that is open. That computer checks the name and the place itself, whoever asks. The folder is in the list at once, the page stays where it is, and the bar on top says which rules the new folder follows. A name that is not possible or is taken is said in the box, and what was typed stays, also with news. Escape closes the box, and so does opening another folder. Who does that while the computer is busy with it hears in the bar how it went. Without a clear answer the page looks again: if the folder is there now it was made, and else the box says that this is not known. While the computer is not reachable the button is off, with the reason under it.

The page of a computer has first its [sessions without a folder](#sessions-without-a-folder), with **+ New session**, and then its folders. A session in a folder stands on the page of that folder. With one computer that page is called Without a folder and has only those sessions. Its gear opens Settings.

The computer tells what is in a folder one level at a time, and nothing keeps that. Links do not show, and neither do folders that begin with a dot or that programs keep for themselves, such as `.workmate` and `node_modules`. A folder with a repository is where you work, so it ends there: of what is in it, only folders with a coordinator, with rules of their own or with a repository of their own show. A session in another folder in it stands among the sessions of the project, with the name of that folder. The work folder itself always shows its folders. While the computer is not reachable, the page keeps what it was told. Loaded again, it only knows the linked folders and those with sessions, and the folders between them.

A session with its own copy stands under the folder that the copy was made from. **A folder goes by its computer and its path.** The same path on two computers is two folders, each with the sessions and the coordinator of its own computer, and the address of a page has both. An address without a computer, as from before, opens the first computer that has the folder: the one that you opened, and then by name. What Workmate keeps of a folder goes by its name, as before: instructions, skills, memory, shared files, and what a new session begins with. So those are the same for a folder with the same name on another computer, and the page with its settings names that computer.

**A computer that is not reachable** can be off, asleep or without a connection; Workmate cannot tell which, so it says no more than that, with when it was last there: "not reachable, last seen 14:20", and with the date if that was another day. Its sessions stay to be read. Their rows are dim and say "as it was at 14:20" instead of their age. The conversation, and each folder on it, begin with a line that says the same and that work which was busy there may go on. In such a folder no session can begin. The page of a new session or a new coordinator that was open stays with its computer and folder, says why it cannot begin there, and keeps what you typed and added. It sends nothing until that computer is back or you choose another folder, and never goes to another one by itself. So it is with a folder that is not linked or not found any more, and with the folder that you chose for a shared file. The server keeps the time when the connection of a computer ends, also when the server itself stops in order, and forgets it when that computer is back. So after a hard stop of the server nobody knows it, and the page gives no time.

**What is archived is in no column**, and no number counts it. It has [a page of its own under Settings](#archiving-and-deleting). There too is what is at rest in a folder that is not linked on its computer any more. A session without a folder is only there if you archived it. The same folder on another computer stays as it is. A thread in a folder that is not linked stands in the column of its supervisor, as long as that one is in the list. A folder with nothing but archived sessions is one without sessions. An archived session that is open shows its folder in the second sidebar, without a row of its own; if that folder is not in the list, the second sidebar stays as it was.

**What works or asks something is never out of sight**, also if its folder is not linked any more, and then also while its computer is not reachable. The one exception is what you archived yourself on a computer that is not reachable: that computer may never come back. If it does, and the session still works or asks, it shows again.

A session says at its top where it works: the real folder on the computer, in the sandbox or directly, where its own copy is, on which branch, and from which branch and commit that copy was made.

**Each column folds by itself**, with its button or with Alt+1, Alt+2 and Alt+3, and each device remembers that. Folded, it is a strip with a button to open it again. The first keeps the same rows: two letters for each folder, and four for the name of a computer with a line above it. The second keeps the name of what is open and the third the number of threads. All say how many sessions wait for a human. Of a coordinator both numbers count [pieces of work](#pieces-of-work). If a folder has a coordinator and nothing else, the second sidebar stays closed until you open it.

**In a narrow window the conversation goes first**, and keeps at least 560 px. What does not fit beside that folds, in this order: the folders, then the second sidebar, and the threads last. So without threads both sidebars are open from 1164 px. With threads all three are open from 1484 px, the second sidebar and the threads from 1280 px, and only the threads from 988 px. A page beside the conversation needs room too, so more folds then. What you open by hand goes first, also if the conversation then gets less, and the others give way. When you fold one, no other opens in its place until you go to another page or change the window.

**What you fold stays folded** until you open it again, in a wide and in a narrow window, and beside a preview. Only what you chose is kept, and not what folded for lack of room, so that opens again when there is room. A click on a folder or a computer in the first sidebar or its strip always opens the second sidebar, also if you folded it, and it stays open until you fold it again. Only a folder with a coordinator opens that conversation and leaves the second sidebar as it was.

**Back and forward** of the browser follow the folders that you opened, also beside one conversation, which then stays as it is with what you typed. Each step in the history keeps its folder, so this also works after loading the page again. A folder that you come back to, also with the arrow up or a part of the way to it, stands at the place where you left it, until the page loads again. A folder that you go down to begins at its top.

**On a phone** they are pages after each other: the folders, what is in one, and the session, and the back button goes the same way. The arrow up goes to the folder above, and at the top of the way to the list, which is still at its place. The threads are a page too. When a phone turns and gets wide, back closes the session and shows its folder beside an empty page. If it showed threads, it opens their coordinator, with the threads beside it.

News does not take away the focus, the place in a column or what is unfolded, and folding moves the focus to the button that unfolds. Rows that look the same still each open their own folder or session. The arrow keys walk through a column and to the one beside it. With 300 sessions in 40 folders on three computers, drawing them takes less than 50 ms.

A session is in one group, by who or what has to do something now, and that gives the order in a folder. It is the first that fits:

| Group | What is in it |
| --- | --- |
| **Waiting for human** | The agent asks something, or [its desktop does](#who-needs-a-person). Or it stopped with an error, or gives no sign of life. Or a pull request needs you: changes requested, failed checks, a review, or merging |
| **Waiting for CI** | The checks of a pull request are running, or it goes in by itself once they are green, and nothing else needs you. So is the coordinator or lead that asked for that |
| **Waiting for agent** | You sent a message, and no agent works on it yet or any more, because the computer is not reachable. Or it waits for a [usage limit](#a-usage-limit) and goes on by itself soon |
| **In progress** | The agent is at work |
| **Inactive** | The agent is finished, and no pull request is open |

A session that reached the usage limit of its account waits, and [goes on by itself](#a-usage-limit) with another account or when that limit starts again. It only needs a person if that takes more than six hours, or if it may not go on by itself; then it stands under Waiting for human. So does a supervisor for which [reports wait](#a-usage-limit) that long.

### Who needs a person

The server decides in one place whether a session needs a person, and sends that with its row: what for, and the number of the step with which it began. The same thing keeps its number, so a page can tell what is new. A desktop can wait for a person more than once in one step of the session, so the app also numbers each of its waits, and that goes with it. Each is new once: also a next step that waits for a yes, or a wait for **Go on** that comes in the place of such a step. It keeps its number when the connection breaks. The page has no rule of its own for it.

| | When | Not when |
| --- | --- | --- |
| **It asks** | A question is open, the newest one counts. Or its desktop does not get further, has [a step that waits for a yes](#the-desktop), or [waits for Go on while nobody seems to be there](#the-desktop), also after a break of the connection. So it is for a thread too: only a person can answer | A question of a thread that [nobody answered in time](#coordinator-and-lead): that step is left out, and the work goes on |
| **It is stuck** | It stopped with an error, or was cut off and waits for Go on. Or it reached a [usage limit](#a-usage-limit) and does not go on by itself, or only after more than six hours; that is so for a thread too. Or it leads others, and [reports for it](#coordinator-and-lead) have to wait that long for room on its account. Or its agent gives [no sign of life](#no-sign-of-life) | A person or its supervisor stopped it, or its supervisor heard how it ended. Or it goes on by itself within six hours after a usage limit |
| **It is ready** | It finished. Or it is a coordinator at rest with [a choice that waits](#coordinator-and-lead), whatever else goes on; the same choice is new only once | A person or its supervisor stopped it, somebody leads it, or work that it gave out itself is still going on, or ended and still has to be told. The last turn [had nothing for you](#coordinator-and-lead): then what showed last is ready, at its own step, once that work is over. That is the last answer of the coordinator, or that of a thread to a reply of yours |

A supervisor cannot always hear it: it is put away or deleted, had 40 reports in a row, or all its accounts are used up. Then its thread needs a person, unless the coordinator above it hears of that now, or will. The report to that one names those ends, so this stays so after a new start of the server. The page first gets the row without a need, and once more if the report could not be told, so it never sees a need that is taken back at once. What is put away, waits for an update or is on a computer that is not reachable needs nobody. When such a computer comes back, a desktop that still waits and an agent that is still silent keep their step.

This is less than the group Waiting for human, which also has threads whose coordinator goes on with them, and pull requests.

### No sign of life

An agent writes line after line while its model thinks and answers. If nothing comes for ten minutes, its session is stuck, and shows **no sign** with the time, in the row and above the message box.

- **Only while the model has to say something.** Not while a step or a helper runs, however long, a question is open, a summary is made or an update holds it. What an agent answers Workmate itself, such as how full the conversation is, is no sign of its model.
- **The app counts**, in rounds of eight seconds, and not by the clock. So a computer that slept gives no alarm. With each round it tells the server which agents are silent and since when. The server takes it back at the next line, and when the computer goes away.
- **For a thread too.** Its supervisor only hears of an end.
- **Nothing is stopped because of it.** It can still go on: a slow model of your own can need that long to read a large conversation.
- **What it cannot tell** is whether a step that runs is stuck. A build that works and one that hangs look the same from outside.
- Ten minutes is a guess. [Diagnostics](#diagnostics) shows the longest silence of each turn, so the number can follow what is normal.

### A sound

A device can sound when a session newly [needs a person](#who-needs-a-person): one sound for a question, another one when it is stuck, and if you want a softer one when it is ready. It is off at first, and each device has its own choice, in Settings: which of three sets, how loud, and buttons to listen. The page makes the tones itself, so there is no file.

- **Only what is new**, once: a need that began at a later step than the page knew of that session, or a later wait of its desktop. What is ready counts only against what was ready before, because it can have waited behind a turn that needed somebody itself. What was there when the page loaded is known. After a broken connection the page compares, so a question that came meanwhile sounds. But after two minutes of nothing the computer slept, and then what came is no news.
- **One at a time.** Several at once give one sound, a question before stuck, and for ten seconds after it there is no other. Only the soft one for ready does not hold up a question or stuck. The list shows them all.
- **Not for who is there:** the session that is open, in a page with the focus where somebody did something less than a minute ago.
- **Of several tabs** one sounds, and when that closes the next one does. Browsers only have that lock with https; without it each tab sounds.
- **A browser wants a click first**, after each time that the page loads. Until then Settings says so, and any click or key on the page does it. The window on Windows starts its browser part with a flag that takes that away. Microsoft advises against such flags, so if it stops working the click is needed there too. The flag counts for all that the window shows, so also for a [page that a session made](#a-page-that-a-session-made) and that is open there: its frame can start sound, or a video with sound, without a click. It opens nothing besides playing: no microphone, network, files or rights.
- **What it cannot do.** A computer that sleeps or is muted makes no sound, a phone only does with the page on the screen, and a browser can put a tab in the background to sleep.

The sound starts from the message of the server and not from a timer, because timers of a hidden page can wait a minute. While its sound is on, a hidden page also looks whether its connection still lives. `node check/sound.js` opens the page in a muted browser and counts the sounds in every case above, also in those that have to stay silent.

### A notice on a phone

A [key change](#changing-a-key) can wait for a person who does not have Workmate open, or [a drive can run low](#when-a-drive-runs-low). A device can ask for notices, in Settings. They are off at first, and each device only chooses for itself. There are three for key changes, three for [private threads](#who-reads-who-asks-who-hears) and one for drives. No other text can be sent:

| Notice | When |
| --- | --- |
| A key change worked. | The old key is revoked, and the keeper saw all of it |
| A key change did not work. | It ended without a new key that works, or nobody answered the session within an hour |
| A key change needs you. | A session asks for one, a question waits, the keeper holds the only copy, the old key can be revoked, or the new key is ready while the old one is already gone or got another value |
| A thread worked. | The private threads of an ask gave their answers for all files, or one that owes no answer finished its turn |
| A thread did not work. | One did not start, ended by itself, or gave no answer |
| A thread needs you. | A thread asks for a private one |
| A drive is almost full. | A drive of a linked computer, or the one with the data of the server, went under [the second limit](#when-a-drive-runs-low) |

As long as private threads that read files are [not in use](#who-reads-who-asks-who-hears), the three about a thread are never sent. They do not say private, because a notice shows on a locked screen. A session can cause these three and the one about a drive, so they count as that.

What a person ended or refused gives none. Each thing is told once, also after a start of the server, and what was there before the first device asked is not told.

- **What goes out:** the text, sealed for that browser (RFC 8291) and always equally long, and a signature of this server (RFC 8292). No name of a key, service, session, folder, drive, person or computer is in it, nor in the headers, and those are the same for all of them. A push service wants an address to ask about the sender. It gets `https://example.com`, from every server, because a real one would point to a person.
- **Where it goes:** only over https to `fcm.googleapis.com`, `updates.push.services.mozilla.com`, `*.push.apple.com` and `*.notify.windows.com`. The server looks at that when a device asks and again each time that it sends, goes through no proxy, follows nothing, and refuses a name that points inward. A server that may not reach the internet can send none.
- **What the company of the phone or browser sees:** that this server sent something, from which network address, to which browser, and when. Not the text. The page says so before it is switched on.
- **Who can ask:** a device that may approve, from a page at the server. A computer that runs agents cannot ask, and cannot see or change who gets them. The window of the app has no such setting. A device that is removed or may not approve any more loses them at once, and so does one of which the push service says that it is gone.
- **When there is none:** while a page of Workmate is in sight on that device. A device gets at most 10 in an hour. Those that a session can cause by itself count apart, also at most 10, so they never take the place of what needs the owner. Of these the next one within an hour only comes after somebody looked at Workmate on that device, or said something about a key change on any device or in the window of the computer. The app tells the server when that was last in the window, and nothing else of it.
- **If it does not arrive,** the server tries it twice more, after half a minute and after five minutes. Settings then says that the last one did not arrive. A push service keeps one for a day for a phone that is off.
- **What stays at the server:** the key with which it signs, and the address and keys of each browser. They are in `notices.json` in its data folder, in no log, error or diagnostics, and a page never gets them back. Like the list of devices, they are in a copy of that folder.
- **In the browser** `web/worker.js` shows one of these texts, and a click opens Workmate. It keeps nothing and has no part in loading the page, so it cannot make an old one stay.
- **What it needs:** https, and on an iPhone or iPad Workmate on the Home Screen. The page says which of these is missing, and the browser only asks after a click. The setting names only what there can be notices about here: key changes once a computer of the server has a keeper and a vault, and drives always.

### Stopping

**Stop always gives an end.** A session that stays at work without an agent could never be archived or deleted.

- An agent gets 10 seconds to end its turn. If it does not, Workmate ends the agent; the conversation stays.
- A message that is still on its way to the agent is taken back.
- If the Stop did not arrive after three seconds, the page says so on top, in the words of a [Stop for the desktop](#the-desktop). That is only while the message that it is about did not end. If it is also about a message that was not sent, the page says that it is the Stop for what the agent is doing now. How that ended stands under [the message](#a-message-that-was-not-carried-out), so never both of one message.
- The app first confirms a Stop, and then takes its message back or ends its turn. A Stop names its messages, and one that is sent again has a new name. So a Stop that comes late or twice does nothing to that one, or to a next message.
- An agent can begin a turn by itself, because something in the background ended, while a message waits. One Stop ends both, once that message is with the agent. If it still waits before that, in the app or on the server, the first Stop takes it back and a second one ends the turn. If all that a Stop names is over, it leaves such a turn alone. The same goes while the files of that message are put in its sandbox, for Claude Code and for Codex.
- A message can reach Claude Code just when that begins a turn by itself. It then takes the message along in that turn, or begins with it afterwards. Newer versions say which, so the end of such a turn is not told as the end of the message, and Stop takes back a message that did not begin yet. With an older version the end can be told too early.
- The end of a turn that was stopped reads **Stopped after …** with the time it took, and not **Done in …**.
- What an agent notes for itself never shows, also not in conversations from before: it is left out when they are read, and stays on disk as it was.
- If the computer knows of no work for the session, it says so, and the session is at rest.
- After a restart of the app every session that it does not know any more was cut off. What happens then is under [Never lose anything](#never-lose-anything).
- The end of a turn closes the questions that came before it, on the server and on the page, and none that came later. A question about the next message, such as whether another model may work here, therefore waits until the turn before it has ended. One of a subagent that goes on stays open, if the end names it: then the session is at rest once that has an answer too. The end of a message that no agent got closes none of what goes on beside it, and names those too.
- What Workmate does itself after a turn, such as taking the commits out of the sandbox, does not put the session back to work, also when it fails.

### A message while the agent works

**The model reads a message in the turn that runs**, after the step that it is doing, or at once with **Send now**. The app says `joins` when it links. With an app from before that each message waits for a turn of its own.

- **Who may join.** The server says `joins` with a message if a person sent it and it is no `/` command. Only the server knows who sent it, so no step of an app and no tool of an agent can say it. The app lets it join only a turn with the same account, model and effort. All else waits for a turn of its own, as does what comes after it, because the order stays.
- **How far it is** the app tells in steps, each with the name of the message. `given` comes before the agent gets it, and says whether it can still be taken back and whether the agent can let go of its step for it. `read` is where the model read it, and that is its place in the conversation. The server cuts all else off these steps.
- **One end.** A message that was read belongs to the turn that runs. The session is at rest after the one end of that turn, however many joined it. If a message is read in what the agent does by itself, that becomes its turn.
- **Until `read`** or the begin of its own turn the server keeps the message. What happens if something stops in between stands under [Never lose anything](#never-lose-anything).
- **What waits** is in the row of the session as `unread`: of each message of a person its name, why it waits for the end of the turn if it does, whether it can be taken back, and whether Send now can. The first message of a session at rest does not wait: its turn begins. With an older app the reason is `older`, and it can do neither. What the app said last also holds while it is away, and after a new start of the server, which keeps `joins` with the computer. When an update begins or ends to hold messages back, the pages get those rows again.
- **A page** gets the step `read` with the name of the message, and `given` not. That a message began a turn of its own it gets as `got`, in every session.
- **Take back and Send now** are two requests of the page, `back` and `now`, that name the messages. The server decides which press was first and writes it in the log before the app hears of it. Who comes later gets a 409 with the reason, and nothing happens.
  - A message that never left the server, or is there again, is back at once. For what the app has, it gets an order with an ID of its own, again over each new link, until it answered. It does each order once. Until then the row says `taking` or `sending`, and after three seconds `late`, as with a [Stop](#stopping).
  - The app can say no: the model read it just before, or it could not. Then the message waits as before.
  - Of a message that was taken back the words stay in the log on the disk of the server. No model and no page gets them any more. What it changed in the row goes back too, unless a newer message changed that: the account, the model and the effort, who hears how the work ends, and [a Stop](#coordinator-and-lead) from before it. If it was the answer to a [choice](#coordinator-and-lead), that waits again. So it does when a Stop took the answer back.
  - Send now is no Stop and no answer: it ends no turn, stops nothing that runs in the background and approves nothing. A question that the agent lets go of for it is withdrawn. That is never a yes, also if somebody said yes just before: then its mark at the coordinator, and what an agent looks back at, say that it was withdrawn.
  - Who may: a person on a phone, or in the window of a computer that no session uses the desktop of. No agent and no app has it.
- **A Stop of a person takes back all that waits** too, with such an app, and wins over a Send now, whichever was first. Those messages can be [sent again](#a-message-that-was-not-carried-out). In a session that was stopped for an update it does so for each app, with what the server holds. A Stop of a coordinator or a lead is only about the turn that runs: what a person wrote there waits for a turn of its own.
- **What was stopped before a model got it** goes to no later model, also not with another account. That includes the report on a reply that a person wrote to a thread from the conversation of a coordinator, and what had to stay in a summary. A coordinator only sees that there was such a message.
- **The order.** Messages go to the app in the order of the log, also if two devices send at the same moment. A new link first gets what was cut off and what waited, and then what is new.

**How an agent lets a message join** (`internal/agent/join.go`). A turn with a message that was not read does not end for Workmate, also if the agent ends its own: the agent begins with that message, and all of it is one turn with one end. If the agent does not say which message it reads, nothing joins, because then nobody could confirm it.

- **Claude Code** gets a message at once, because it can give it back until the model reads it. With Send now it moves a running command to the background and goes on with a new request.
- **Codex** cannot give a message back, so the app keeps it, and Codex gets it just before its next request: after a step, or once a step runs for 8 seconds. Codex lets the model go on by itself after 10 seconds, and says nothing of that. With Send now the app breaks off the turn of Codex and begins the next one with the message. The command goes on in the background. `features.instant_interrupt` is off, so that Codex itself never breaks off a step for a message.
- **A change to files** that is under way at Send now can be done in part: some files changed and others not, but each file is whole. The model hears that.
- **At Send now** the model hears of each step that was let go that it did not end, or that it goes on in the background. A subagent of Claude Code goes on, and its result still comes.
- **A session cannot be [packed](#memory)** while a message in it is being taken back.

**What is stored, and older versions.**

| Where | What is new | What an older version does with it |
| --- | --- | --- |
| Log of a session, on the server | The steps `given`, `read`, `back` and `now`, and `asks` with the end of a message that no agent got | An older server keeps them and does not know them. What that means stands under [Never lose anything](#never-lose-anything), at "Between versions". An older page does not draw them: a message stands where it was sent |
| Devices, on the server | `joins`, whether the app of a computer lets a message join | An older server leaves it out when it saves. The app says it again at its next link |
| Computer, with the steps on their way | The same steps | An older app does not get `joins` for anything, so after going back to it each message waits for a turn of its own. What was read is not sent to it again |
| State of a session of Codex that is packed | `Names` and `Older`: whether Codex says which message it reads | Nothing in the app hands on such a state yet |
| Browser | `out/`, the messages that are only on that device, with a mark for what was removed, changed or sent; `change/`, what is being changed, with the page that does it; `joins`, per computer | An older page does not read them, so a message that did not go yet is not in sight until there is a newer page again. It then goes only after **Send again** |

**On the page** what waits stands in one strip above the bar of what the session does, always in sight, and not in the conversation. It says "Not sent yet" or how many, and in one line when it goes.

- **Once, at its place.** With the step `read`, or `got` for a turn of its own, a message leaves the strip and stands in the conversation where that step is. That is so on each device and after loading again. The steps count for more than the row, so nothing shows twice or as read too early. If the words of a message are further back than what is loaded, the page fetches them.
- **Send now** is one button for all that can go. While a question is open, the line says before the press that Send now withdraws it. **Change** and **Remove** stand with each message. Change puts the words, the files and the model at the message box, but only once the server says that the message is back. Until then the device keeps the words, because after that nobody gives them any more. They also work while the app still has to ask whether the model of that message may work in the folder: a question that stood there already goes away with it, and nobody is let in.
- **What cannot be done has no button**, and the line says why: another model, a command, an update, or that the agent has it already. With an older app it only says that the message is read when the turn ends, and has no Send now, Change or Remove. An older server has no `unread`: then the message stands in the conversation at once, as before.
- **Who was too late** sees that, and what is true. Right after the strip or the line above it moved a tap does nothing, in the strip and on a question above it: it was meant for what stood there.
- **On a phone** the messages take at most a fifth of the height. On a low screen, or with a reply to a thread open, the strip is one line with Send now, and unfolds. Why a message was refused, or that it is only on this device, stays in sight there.
- **After a Stop** what waited stands at the end of the conversation, each with [Send again](#a-message-that-was-not-carried-out).

**Without a connection** a message stands in the same strip, and is only on that device.

- It gets its name when it is written, and goes with that name each time. So the server takes it once, also if only the answer got lost. They go one by one, in their order, once there is a connection. What is written meanwhile goes behind them.
- After loading the page again it is still there, and goes only after **Send again**. Its files do not outlive the page: the strip names what has to be added again.
- If the server refuses one, it says why, and what came behind it waits for a person too.
- While it is not known whether one arrived, it cannot be changed or removed. The page knows that as soon as it has all steps since it was written, and reads back for that.
- Two pages of one browser share what the device keeps. What was removed, changed or sent in one leaves a mark there, so it does not go from the other. The page where Change was pressed gets the words, and another one only if that is gone. If the device could not keep a message, only the page that has it knows it.

### A message that was not carried out

**Under it stands in plain words what happened, with Send again and Edit.** Only the last messages of a person have this, not a task of another session.

| What happened | What it says |
| --- | --- |
| No agent got it: it was stopped before its turn, or refused | **Not sent**, and who stopped it or why it was refused |
| An agent had it, and gave nothing yet | **Stopped before there was an answer**, by whom if that is known |
| An agent did something with it | **Stopped**, by whom and after how long, and that part of the work can be done |

- **Not sent is only said if that is certain.** The app tells of each message that it has it, and then that its turn begins or that none does. With an app from before that, it counts as stopped.
- **All of it follows from the steps** (`Undone` in the row of a session), so it is there on each device, after an update and after a restart, and for conversations from before. A step from before or after this version reads the same in both.
- **Send again** is an ordinary message with the text and the files of that one, to the model that is chosen now. The server takes it once: whoever presses second hears that it went already. If a file is gone, it names that file and sends nothing.
- **Edit** puts the text in the box, before what is typed there already, and adds the files that are still there. If they do not all fit, the line under the message names those that were left out. It sends nothing.
- **It goes away** once the message is sent again or the conversation goes on. One that no agent got stays when only a report or another session writes, and when another one that was not sent goes first. If more messages ended with one turn, each has its own line with its words, and sending one again leaves the others until a person writes something else. Then the ordinary line of an end is left.
- **A turn that can go on has its own button**: after a [cut](#never-lose-anything), an update or a [usage limit](#a-usage-limit) there is no Send again beside it.
- **What the server refuses at once** stays in the box, and the page says **Not sent** with the reason. Without an answer of the server nobody knows whether it is there; then the page says that, and the same message sent once more goes only once. A message without an answer goes to [the strip](#a-message-while-the-agent-works), and is sent once more by itself. A reply to a thread, an answer to a choice and Send again stay where they are.
- **One that you sent from the conversation of a coordinator** has a line there too. It says that the thread never got to it, with Send again, as long as that is so in the thread.
- **Only a person sends again**: it goes the way of a message from the page. No tool of an agent has it, and a step of an app cannot say it.
- **A stop during an update** also ends a message that waits at the server: one that never left, and one that the app gave back. It is not sent when the update is over or called off, also if the server started again meanwhile.

### Never lose anything

**When the app, the server or the computer stops, no message, step or report is lost, and none comes twice.**

- **Steps.** The app writes each finished step to its disk before it counts, and sends it until the server has it. A tool is written down before Workmate lets it do anything. If the disk is full, the session stops, because nobody would know later what its agent did. Only pieces of an answer that is not finished can get lost.
- **Messages.** A message stays with the server until its turn begins, or until it was read in [the turn of another one](#a-message-while-the-agent-works). That is on the disk of the computer before the agent gets the message, so after a crash a message is never carried out a second time without a word about it to the model. One that was given to an agent and that nobody saw it read, goes once more with a line for the model that it may have read it already. One that was read just before a cut goes along with the turn that goes on. If an agent ends before it got all of a message, it did nothing with it, so a new agent gets it. In a sandbox, or if what holds for the session changed meanwhile, the turn is cut off then. The page gives each message a name; sent again because the reply got lost, it is there once.
- **Reports.** After each link the server looks whether a supervisor still has to hear that work has ended. That is not about archived sessions, nor about work that had ended before the server had this version. The same goes for turns that an agent began by itself, from the version that tells of those. Whoever goes back to the version before this one and forward again can get the reports from in between twice.
- **A turn that was cut off** by a restart, other than for [an update](#with-sessions-at-work), goes on by itself if nothing was open, and not twice in a row. If a command, a change or a question was open, or something ran in the background, or the turn used the [desktop](#the-desktop), or if only the agent died, it waits for the button **Go on**. The agent hears that it was cut off, and that it has to look before it runs something again. Reading a file is not something open. With an older app nobody knows what was open, so it waits too.
- **A turn that Workmate would let go on** while its account is used up waits as one that ended on that limit: after an update, a restart of the app, or the last answer to a question.
- **A turn that ended on a usage limit** goes on by itself too, with the same care: see [A usage limit](#a-usage-limit). The wait is a step in the conversation, written together with the end of the turn. So it is still there after a restart of the server, the app or the computer, and the turn goes on once. A time that passed meanwhile counts at once.
- **A command counts as finished only if that is certain.** Claude Code can put a command in the background by itself, and says so in words that change. Workmate looks at what it tells besides the text, and at a `&` or a program such as `nohup` in the command. In doubt the turn waits for the button.
- What a person stopped does not go on. The server keeps the stop before the computer hears of it, and tells it again if the connection broke, before any newer message. A stop names the messages that it is about, so one that comes late cannot stop a later turn. An app from before this version stops all that it has at that moment. A message that was stopped before its turn is not carried out either: the server never sends it any more, and an app that does not have it says that it ends. An older app only says that nothing goes on, and then the server ends it. A new message takes the place of the button, also one that waited already.
- A turn that stopped because the rights changed waits for the button. While it is not allowed, the button gives the reason; after it is allowed again, it works.
- **The update to this version** is the exception. The app before it ends its own turns when it stops: those get a plain "Stopped" without a button. It also told the server that it had the messages that waited in it, so those are never carried out. Let all sessions finish before you replace that app.
- **One server for one folder.** Two would write over each other. So a server first takes a lock in its data folder, before it reads or repairs anything, and a second one is refused: in the same program, in another one, or in a container and beside it on Linux. The system holds that lock, so a crash or a power cut leaves nothing to clean up. `workmate-server` waits ten seconds for the one before it, and then stops with the reason. When a server stops in order, it lets go only after its last request. A disk that has no locks gets a line in the log, and the server starts as before. No lock can see a copy of the folder that runs elsewhere.
- **Between versions.** An app does not confirm a request that it does not know, and says so in the session. The server keeps a step that it does not know. A server from before `read` would send a message again that was read or taken back. So with such a step the log also gets the two that it knows: that a turn began with it or none did, and an end. Each is marked `past`, and this version skips them. What is left, after going back to such a server:
  - In a session that is stopped for an update the two are not written, because that server would end its turn. So it sends that message again.
  - So it does with a message that was asked back, or stopped, and of which the app did not confirm that yet.
  - A message that was taken back has its words again, on the page and for a model, because only this version knows `back`.
  - A server that knows `read` but not `past` takes the end for that of the turn that runs.

**An open page loads itself again after an update.** It waits until nobody did anything for ten seconds or the page is out of sight, and until nothing is on its way, no question is open, no model is chosen, no file waits to be sent, no message [waits for a connection](#a-message-while-the-agent-works), and no field is filled in, except a message that the device keeps. A [sound](#a-sound) that just began comes to its end first. Then it stands where it was. It does this once for each new page, and not twice within five minutes. While it waits for a message, a file or a field, one line on top says so, with a button that loads it at once and what that loses.

**Private threads are the exception**, because what they say is never on the disk of the app: see [what can be lost](#what-happens-at-the-end-of-a-private-thread).

This is about what stops halfway. It is no copy: who loses the disk of the server loses the sessions.

### Archiving and deleting

**Archiving** takes a session out of the lists and changes nothing else. You can take it back, and a new message does that too. An archived session that is at work after all, or asks something, shows [in its ordinary group](#folders-and-groups-in-the-list). A [coordinator or lead](#coordinator-and-lead) can find the archived sessions that it reaches.

**Settings, Archived sessions** says how many there are and opens a page with all of them, the last used first and 50 at a time: what you archived, also threads, and what is at rest in a folder that is not linked any more. Each has its title, its folder, its age and, with more than one computer, which one it is on, with **Open** and **Take back**. If its folder is not linked, it says so and has no Take back: link the folder again first. The dialog behind the three dots of a session says the same and has no Take back there either, unless the coordinator or lead that leads the session is in the list: then it goes back to its column. The page follows the news and stays where it was, also when you come back from a session that you opened there. On a phone, back goes to it from such a session, and from it to Settings.

**Deleting** cannot be undone. Neither works while the agent is at work; a computer that is not reachable does not hold it up.

- The conversation goes from the server at once, and from each phone or window when it connects.
- The computer then removes the session's own copy of the folder and the branch made for it, but only if no work gets lost: everything is committed, and each commit was pushed or is on another branch. Otherwise the copy and the branch stay. Files that git ignores do not count as work.
- For a session in the [sandbox](#sandbox) the same holds for its files in there: they go if everything is committed and those commits came out.
- If the computer is not reachable, it does this when it comes back. Until then the server keeps the name of the session and nothing else.
- Files in a folder without git stay, and so do pull requests, and branches the agent made itself.
- Claude Code and Codex keep a record of their own on the computer. Workmate does not touch it.
- Only a device that may approve can delete, so not a computer that runs agents: an agent there could wipe out what it did. The exception is an app with the [server inside](#the-server-inside-the-app), where no other device can. Its window can delete, after a question, and not while a session uses the desktop.

### Taking over

You choose another computer and, if you like, another model. Workmate shows what comes along and what does not, and you confirm.

- The new computer gets the last snapshot and the saved conversation. A long conversation is shortened to a summary, the open work and the last messages.
- Subagents that were interrupted start again from the snapshot.
- If the old computer comes back with later work, that is kept separately. You choose whether to merge it.
- A message to a computer that is not reachable is answered at once with "this computer is not reachable", never with silence.

## Models

| Model | Through | Sign-in |
| --- | --- | --- |
| Claude | Claude Code | The subscription, on the computer that runs it |
| ChatGPT | Codex | The subscription, on the computer that runs it |
| Own or open models | Claude Code, with any server that speaks the Anthropic format, such as [llama.cpp](https://huggingface.co/blog/ggml-org/anthropic-messages-api-in-llamacpp), [Ollama](https://docs.ollama.com/api/anthropic-compatibility), [LM Studio](https://lmstudio.ai/docs/developer/anthropic-compat) or [vLLM](https://docs.vllm.ai/en/v0.35.0/serving/integrations/claude_code/) | None, or a key |

Local models, on a server of which you fill in the address, run in Claude Code as well, and not in a third agent. That way there is one program less to install, and the walls and questions are the same.

For a local model, Claude Code gives all its tools from the start. Otherwise it looks them up when it needs them, with a kind of content that the template of many local models refuses, and then it keeps trying. All tools at once take room in the conversation, so the ones that have no use here, or that need the server of Anthropic, such as its web search, are off.

**Accounts.** You add as many accounts as you like in the settings of the computer that does the work: a name, and one sign-in in the browser. Each account gets a folder of its own, so two seats of the same team do not get in each other's way. A Claude account that is signed in already can be used from its folder. An own server needs only its address, and Workmate can [start it](#starting-an-own-model).

**You choose.** Above the message you choose the account, the model and how hard it thinks (effort), in a new session and halfway. The models are in a list that folds: first the provider (Claude, ChatGPT, Local for local models), then the model, then the effort. The lists come from the agent itself, so new models show up without a new Workmate. Of each family (Opus, Sonnet, and so on) the list shows the newest model; the others are under **More models**. Claude Code does not list its earlier models, so Workmate adds those from a short list of its own. New models often need a new version of the agent, and agents do not update themselves when a program drives them. So the app runs their own update command at the start and once a day, while no session is busy. An update that began goes on when Workmate closes, because half an update leaves an agent that does not start. Set `DISABLE_AUTOUPDATER=1` to switch that off. Effort only shows for models that know it. A new session begins with the newest Opus on medium, whatever you chose before, so a newer Opus takes over by itself, unless [the folder says otherwise](#linking-folders); without an account of Claude your last choice stands ready. With two or more accounts of a provider you can choose one, or **Automatic**. New work goes to the account that is set for [the folder](#linking-folders), or else for [the computer](#how-agents-work-on-a-computer). That is Automatic unless you chose otherwise: then the account with the most of its week left does the work, and each session at work there counts as 5% more used. One that has used 90% of its five hours comes after those with room, and a session keeps its account until nothing is left.

**A set account** counts for models of its own provider. Where it may not work, asks first, is signed out, does not have the model, or did not sign in for a sandbox that the session works in, it is Automatic. If it may work in no folder without a question, Settings says so. So the setting never brings in an account that a folder refuses, or a question. If it is used up it stays the chosen one, the page says so, and a turn that ended on its limit [waits for it](#a-usage-limit). A later change of the setting does not move a session. Local models are not in it.

**Automatic.** Another account does not know the conversation, so a session only moves when its own account has nothing left: at its first message after that, or in the middle of a turn that [ended on the limit](#a-usage-limit). The week is every limit besides the five hours that counts for that model, and the fullest of them decides. An account without known limits comes after those, one with nothing left after that, and one that asks first after all others. Sessions that start at the same moment are divided too: the server chooses for one message at a time. A turn that ends on a usage limit counts for more than the last look: until that limit starts again, Automatic does not choose that account, unless a turn on it ends well before. When no look tells until when, that is an hour. After a restart the server reads it again from the conversations. A session that [a coordinator or lead](#coordinator-and-lead) starts is divided in the same way, and so are its messages and reports, but a session at work does not move. If every account is used up like that, it refuses the message and says for how long. A report waits then, as it was when the work ended, and comes once when an account has room. That is so with an account that you chose yourself too: no report is tried on one that is used up, also not while that session is at work. It waits in memory: after a restart of the server it is made again from the session, but not if that was put away or a person wrote in it since. An account that you chose yourself never changes, also if you look at a model of another provider and go back. With one account there is no choice to make. Only accounts that may work in the folder count. Keys that happen to be set in the environment are not used, so the account you see is the account that works.

**Switching.** Another model of the same account goes on in the same conversation. Another account does not know the conversation, so it gets what was said before as text: the messages, the answers and which tools were used, at most the last 60 KB, and less for a model with a small window. If the conversation was compacted, it begins with that summary. If a message of yours is then not whole in there, [what was asked](#how-full-a-conversation-is) stands in front. Switching waits until the current answer is finished.

**Usage.** For each account you see how much of the limits is used and until when, on every device. Workmate asks the agent, which asks its provider: at the start, every ten minutes and after a turn. Open settings show new numbers by themselves, and leave what you type there alone. That costs no tokens, and Workmate does not touch the sign-in. This part of Claude Code is not documented and may change; the page then says that no usage is known.

**Context.** See [How full a conversation is](#how-full-a-conversation-is).

**What a local model saw.** A session on a local model goes to an outside model only after a separate confirmation, and the server refuses it otherwise. That confirmation is for who may approve: a phone, or the window of the computer where the session works, and not while a session uses the desktop there. The server checks that too. It is an ordinary session: Workmate does not give what is in it to an outside model without a yes, and promises nothing more. Still to do: private threads. [Their store](#where-private-threads-are-kept) is there, and nothing uses it yet. [Which local models may do that](#which-local-models-may-work-privately) can be set already.

**Subagents.** Claude Code can give a part of the work to a subagent, and by itself lets that go on after the turn. The session would look finished, a question of the subagent would be lost, and Workmate would stop the agent after a while as one that has nothing to do. Workmate therefore makes Claude wait for it. What a subagent does asks the same questions.

### A usage limit

**Work that stopped at a usage limit goes on by itself.** With Automatic it goes on at once with another account of the same kind that has room, in the order that Automatic has. Otherwise, or with an account that a person set, it waits until the first of the accounts that it may use starts again, and two minutes more, because clocks differ. Several sessions that stop together are divided. Nothing is sent to an account that is known to be used up, so there are no repeated tries.

- **Which account.** Only one of the same provider, signed in, with the same model, and with a plain yes for that folder. One that asks first is passed over, because nobody may be there to answer; only its own account counts then too, because that got its yes in this session. A local model has no usage limit, so nothing of it moves. Folder, rights, sign-in and model are looked at again at the moment itself, and after an update if the time comes during one.
- **It needs a person** if something may have been open: a command, a change, a question or the desktop, or nobody knows because the app is older. Nothing like that is run again by itself. That stays so until an agent has really gone on after it heard of it: also if a message stood behind that turn, or if Go on runs into the limit at once. A person is needed too if it just went on by itself and reached a limit again before it did anything.
- **If no account may do it by itself** when the time comes, a person has to act: sign in again, for example, or choose another account. With an account that a person set only that one counts, and on Automatic none that asks first. The page says which of the two it is. Workmate looks once more at each news about the accounts, the rights and the folders, so it goes on by itself when that is over. An app that just started knows nothing of its accounts before its first look, so it gets ten minutes for that.
- **A message behind it.** What a person wrote after that turn began is with the app already. If it reaches the limit too, both go on with one message. If it ends well, the turn before it still goes on.
- **If nobody knows the time,** it needs a person and says so. It goes on by itself once a look at the usage tells that there is room, or other work there ends well. For a limit of one model a look tells nothing, so then only such work with that model counts, and the page says that.
- **A wait of more than six hours** still ends by itself, but [needs a person](#who-needs-a-person) too, so that work does not stand still for days unseen.
- **What the agent hears:** that this comes from Workmate, that its account reached a limit, to go on where it was, and not to do again what has a result. If nothing had happened yet, the message comes along whole. Another account also gets what was said and which tools were used, but not what those gave, so it has to look at the files first.
- **What a person can do:** let it go on now, also on that account, because you can have bought more. Choose another account of the same kind that may work there and has room, also one that asks first; the session stays with that one. Stop the wait, also while the computer is off. Or just write: that message goes first, and the agent still knows what was cut off. If no account has room for it, the message is refused and the wait stays. Putting the session away ends the wait; taken back, it has the button **Go on**.
- **What the page shows.** The row says "limit until 14:20", or "limit reached" if it does not go on by itself. The bar above the message says that it waits for its limit and when it goes on. In the conversation a card takes the place of the raw error: which account reached which limit, what happens next or why nothing does, and the buttons. A button for another account is only there if the page knows that it may work there and has room; the server looks again. A press works once. If it is refused, the reason stands in the card. While the computer is off, only **Stop waiting** is there. News of the same wait changes the card in its place. If a message behind it ended well or was refused, the card stands further up: a press on the bar goes to it, and loads older steps up to there if that is needed. Afterwards one line stays, with the account that it went on with; what the agent heard is folded under it. Times are those of who reads them, with the day if that is not today, and with the date if it is almost a week or more.
- **Reports that wait** for a supervisor have words of their own, because it did not stop itself: the row says "reports wait", and a line above the bar says for which account and until when. There is nothing to let go on, so there are no buttons. A message with another account or model gets them sooner.
- **What Workmate sends by itself** looks at the account too. A turn that would go on after an update or a restart of the app waits in the same way, and the agent still hears all that it had to hear then. The update does not wait for that. A message of a person goes to the account that they chose, also if that is used up.
- **What is no usage limit:** too many requests at once, a full conversation or a full disk. Sessions that stopped on a limit before the server had this stay as they are.

What the thread of a coordinator or lead does is under [How work comes back](#coordinator-and-lead).

### Starting a local model

Workmate can start and stop the server of a local model. In **Settings** on the computer that has it, choose the file that starts the server: the script or program that you use already. Workmate runs that file as it is, with the options that you fill in, and adds nothing of its own. So a model runs with the same settings as when you start it by hand.

- **Address and key** come from the script if it names them: `--port`, and a file such as `api-key.txt` in the folder of the script. You can also fill them in yourself.
- **Start and Stop** are in Settings, on the page of a new session, and in a session whose model is off. Also on a phone.
- **How it is:** off, starting, or running. Workmate asks the server itself, at `/health`. While it is off or still loading, a message is refused at once with that reason. A server that you started yourself shows as running, and Workmate does not stop it.
- **It goes on when Workmate closes**, because loading a large model can take minutes. Workmate knows it again at its next start. It never starts or stops one by itself.
- **What the server writes goes nowhere.** It could hold a part of a conversation. If it does not start, start the file by hand once to see why.
- **Only a person chooses the file**, in the window of that computer, because it runs with all your rights and outside the sandbox. The server and a phone can only say on or off. A computer with agents cannot start a model on another one.
- **A changed file does not start.** An agent may be able to write to it. Workmate keeps a fingerprint of the file, and asks you to choose it again after a change. Other files that the script uses are not checked.

What is set on the computer outside the script, such as in the firmware or the driver of the graphics card, stays as it is. Workmate does not touch or check that.

### Which local models may work privately

A setting for private threads. A model that is on can [choose the old key in a key change](#a-local-model-that-chooses-the-old-key), which needs a vault. Nothing else uses it yet, and the page says so. It changes nothing for an ordinary session on a local model.

**Each local model is off until a person switches it on**, in Settings of the window of the computer that has its account. Other devices only read it: which ones are on, and on which computer. The app refuses it while a session uses the desktop or a browser there, and no session, phone or server can ask for it.

**What a person switches on** is one model: its account, its full name, its address, and the file that starts its server, with its options and fingerprint. If one of these is different, it is off:

| What happens | What the setting does |
| --- | --- |
| A new model, or another name | Off, as each model at first |
| Another address, another start file, other options, or a changed file | Off, and the page says which of these changed. It stays off if that changes back |
| The account is removed | The setting goes with it. An account that is added again begins with all models off |
| Its address on the network of Workmate leads to another device, or Workmate is signed in to another network | Off, and the page says so. It stays off if that changes back |
| The start file cannot be read, or that network is off or does not say which device it is | It may not work privately as long as that lasts |
| The setting is damaged, or an older version dropped it | What cannot be read is off |
| It changes between the look and the press | The press is refused, and the person looks again |

**Where it may run.** The app decides at each request, with a new connection each time. It asks no proxy, also not one from the environment, and refuses a server that points to another address.

| The address is | Allowed |
| --- | --- |
| On this computer | Every address behind the name has to belong to this computer. The app connects to the addresses that it looked at, and does not look the name up again. One address elsewhere is enough for no |
| On another computer, with https | After a person called that computer their own. The certificate has to be valid for that name |
| On another computer, over the network of Workmate itself, with http | After a person called that computer their own, and only that device of that network. The app finds it in the list of its own network, not at a name server, and refuses a connection that would go around that network. Not with [the server inside the app](#the-server-inside-the-app), which has no such network |
| On another computer, with http and not over that network | Never |
| Not known, because the name cannot be looked up | Never |

For another computer the page names it, before the yes and after it.

**What the yes to another computer is bound to:**

- **With https: the name in its address.** The certificate proves that name at each connection. Whoever has a valid certificate for the name is that computer, also over the network of Workmate.
- **With http, over the network of Workmate: one device in one network.** A name or an address there can go to another device, and is given out anew in each network. So with the yes the app keeps the ID that the device has for as long as it is in that network, and which network that is. A device that is added again has a new ID. A control server that gives its networks no lasting ID is known by its address and the name of the network, so with another name the setting goes off. Without an ID there is no yes.

The app compares both at each request: before the connection, and again once it is there and nothing was sent. It connects to the address that belongs to that ID. If two devices have the same name or address, it is no. The ID stays in the settings of that computer: no session, page or server gets it with this setting.

**What Workmate cannot see**, and the page says both:

- The program behind an address can pass on what it gets, also to a cloud. That holds for an address on this computer too.
- Another model can stand under the same name. Workmate knows a model by the name that its server gives it.

In the code `privateWay` in `internal/app/privatemodels.go` gives the only way to such a server, for the gate of a sandbox. `mayPrivately` answers for a start.

**Each yes has a number of its own**, random and new each time that a person switches a model on. A way belongs to one number. When that yes goes, for whatever reason in the first table, the answer that is under way is cut off, at the server too, and the way never works again: a new yes for the same model has another number. Workmate notices a changed start file, or another device behind an address, when it looks: at each request, and each time the page or the check at a start asks. So that alone does not cut off an answer that is under way.

### The sandbox of a private thread

The code is in `internal/app/private.go`. A thread that chooses a key works in it. One that reads files does not begin yet: that stands behind [a door that is shut](#who-reads-who-asks-who-hears).

A private thread works in a [sandbox](#sandbox) with the same image, limits and users as others. The differences:

| | An ordinary sandbox | That of a private thread |
| --- | --- | --- |
| Files | Commits of your repository, and new ones come out after each turn | Only the files that a person chose. Nothing comes out by itself: no commit, branch or stash. A person can [take something out](#taking-something-out) |
| Volumes | One for the work of the session, one for the sign-in that sandboxes of an account share | Two of its own, for the work and for what the agent keeps |
| Way out | Each host by its rules, GitHub, the provider, the VPN | Only answers of its own model, and for its commands the one site that a person [opened](#opening-a-site) |
| Tools of Workmate | Those of the session | Only the ones that it was started with, carried out by who started it |
| Tools of the agent | All | All that work inside. In a key change none |
| Questions | A person answers | None. What would need one is refused. In the sandbox its commands run without one |
| Instructions, skills, memory, rules | Those of the folder and the account | None |

**Its gate has a mark of its own** (`box.Gate.Private`), and a gate with that mark goes another path in the code from the first line. If something is missing there, the answer is no: without a way, a yes, a model, or the channel that cuts it off. A sandbox for a private thread does not start with a gate that has no such mark. What it lets through:

- Only `POST` to `/v1/messages` under the address of the account, written in exactly that way, and only from the agent itself. Nothing that lists, loads, fetches or counts, and no other host. The one thing beside it is [a site that a person opened](#opening-a-site), only for commands.
- Only a question that names the one model, once. Names that are there twice, or that differ only in capitals, are refused, because servers differ in which one they take. So are fields that Workmate does not know, at each level of the question, pictures and documents behind an address, and tools that run at the server. Only the input of a tool and the schema of that are free, and a schema cannot point to an address.
- At most 64 levels deep, and four questions of one thread at a time.
- Workmate writes the request anew: the address, the headers and the key come from the app. The agent never has the address or the key.

An agent of a newer version can send a field that is not in the lists. Then the thread does not get an answer, the app hears that a question was refused and nothing of what was in it, and the list in `internal/box/gate.go` needs that field.

**Files that a person chose** go through a pipe into the sandbox, up to 20 of at most 100 MB each, without a copy on the computer. Workmate keeps a fingerprint of what the person chose and compares it while the file goes in. A link, a folder, or a file that changed since is refused, and then nothing of the thread stays. An error says which file by its number, never its name.

**What can be seen outside it** is what Docker shows: a container and two volumes with the random ID of the thread in their name. Docker also notes the arguments of each call, and tells them after the thread is deleted too. So one place in the code builds every call about a private thread (`private` in `internal/box/box.go`), and it refuses an argument that is not a fixed word, a name with that ID, the image, or a random name that Workmate made. No other call can name something of a private thread. All else goes over standard input: the chosen files with their names, each path that the agent wants to read or write, and what the agent starts with, such as its model and the name of its conversation. That start waits in a file in its own volume that no command can read, and is removed before the agent begins.

The list of processes of the computer shows what runs in the sandbox as long as it runs, for who may see all processes: the name of the model and that of the conversation in the arguments of the agent, and the text of a command that the agent gives. Names of files, messages and answers are in no name, label, environment, event or log of Docker, and in no log or file of the app.

**What the sandbox does not stop:**

- **Its volumes are not locked.** Who may use Docker on that computer can read the chosen files and the conversation of the agent in them, until they are deleted.
- **Old blocks can stay on the disk** after deleting. There is no key to throw away, as there is in [the store](#where-private-threads-are-kept).
- **Sandboxes share a kernel.** Two that work together can give each other signs with load, memory and the limits for a user number. So what a private thread read could go that way to another sandbox on that computer, if the agents in both want it.
- **The model server is shared.** How fast it answers can tell another who uses it something about what it had before.

**The name of a conversation** comes from the agent. Workmate takes it only in the form of a UUID, and does not pass on or use another one.

**When something breaks off.** A new thread gets a mark in its own volume once all of it is there. Without that mark it never goes on, and a new thread never takes what is there under its ID. Only the test for that mark can say that it is not there: when Docker gives an error, nobody knows, and nothing is removed for it. If the start fails, the thread is over and [all of it goes](#what-happens-at-the-end-of-a-private-thread). `PrivatePlaces` names all that belongs to one thread. `PrivatesLeft` names each thread of this app that is not open and of which Docker still has something, also after a crash. A sandbox that a crash left running is taken away before its thread goes on. Without Docker each of these is an error, never "there is nothing".

It is never handed on to another app, as a session is at an update: the code that packs a session refuses it. Workmate does not start the server of a model for it.

`go test -tags check -run TestPrivateThread ./check` lets the real agent try to get out in a real Docker, also with the secret that the agent itself uses at the gate. It also looks in the events of Docker for made-up words from the name of a file and a path, during the work and after the deleting. `TestPrivateThreadForAKey` beside it does that with the door as it is in a release: the model is offered three tools, and none of the agent.

### What happens at the end of a private thread

This holds for each private thread, also one that chooses a key. That one never rests: it is over once it chose or stopped. The code is in `internal/app/privateends.go` and `internal/server/private.go`.

**What it says goes to its own store, by requests of their own** (`/api/app/private/…`). Only the app on the computer that the thread runs on may send them, and only for that thread. A page and a window get a refusal; how a person reads one is [below](#who-reads-who-asks-who-hears). Another computer and an ordinary session get the same answer as for an ID that was never given, also after the end of the thread. As long as the disk holds on to a thread of which nobody knows the computer, each of them hears that it has to wait. Of a thread that is damaged nobody knows the computer: whoever is linked and knows its random ID can delete it, and do nothing else with it. That does not hold for [a key that is away](#where-private-threads-are-kept), because that can come back. The requests name a `thread` and refuse one that names a `session`; those for sessions do not know a private thread. The app takes no command for a session whose ID is that of a private thread, and sends only to the server that had the thread at its start.

**It waits in memory alone**, never in the list of steps on disk. What that means:

- When the line is gone, the thread works on and its steps wait. After an hour without the server it ends. The same goes when 16 MB waits, of all private threads together.
- **When the key of a thread is away at the server**, and that was started since, nobody knows whose thread it is. A step for it gets the same answer as an ID that was never given, so the app waits as if the server were away: a step ends a thread only if the server says that it is over. A computer that wants to delete it hears `later`, and so does each one that asks that for an ID that the server does not know. The server writes down who asked, and who was removed meanwhile. Once a start finds the key, the thread goes if it was of one of those, and else it stays and that is forgotten. A person can delete it without the key. Other threads do not wait for any of this, also if the key never comes back.
- When the app stops or crashes while a thread is at work, or before the server has all that it said, that thread is over. What was not sent is lost, and the rest is cleared up at the next start. A thread that rests, with all of it at the server, goes on after a start.
- Pieces of an answer that is not finished are not sent.

**The app and the server each keep a small file**, `private.json`, with random IDs and one word for each: that it rests, is at work, has to go, never began here, or is gone. That of the app also has a mark of the server that each thread is of, made from its address, and for a model that chooses a key the word that the person saw. That of the server has the threads that are over, each with the ID of its computer, so that no other one hears of them. Besides those it has only the ones whose key is away and that a computer asked to delete, with who asked. It has nothing else in it, and it is there only as long as there is an ID in it. The app writes the ID down before it makes anything. So it knows after a crash what has to go, and it never touches a thread of another app that uses the same Docker. If such a file is damaged, nothing begins, nothing is deleted, and each question about these threads gives that as its error. A person has to put the file right or aside.

**Besides that the app keeps**, in `servers.json`, of a model server that it started itself, that a private thread used it and whether one ended since then. That is under the account and names no thread, and it goes when that server stops.

**It ends** when a person deletes or stops it, when the yes to its model goes (the server ends those that are not open then), when its model gives no sign for an hour within an answer, when the server was away for an hour, when the app stops while it is at work, and when its account or its computer goes. If the server cannot read a conversation at that moment, it looks again each minute and at its next start. If it knows no linked device at all, it ends nothing for that: then the list of those can be lost. Closing a thread is no end. Then it rests as soon as its agent is gone and the server has all of it, and what comes later does not count. Time that the computer slept does not count. A private thread has no folder, so nothing happens to it when a folder goes. After each of these, in this order:

| Place | What Workmate does | If that cannot be done now |
| --- | --- | --- |
| The app | Shuts [the site](#opening-a-site) that is open for it. Writes down that it has to go, with nothing but the ID. What waited in memory is dropped, its agent and sandbox end | If the disk is full, the app knows it as long as it runs |
| The conversation at the server | Deleted, [its key first](#where-private-threads-are-kept) | The server writes down the ID and tries again each minute, also after a new start |
| The sandbox and both volumes | Removed. The volumes are not locked before that, and old blocks of them can stay on the disk after it | Tried again: after 5 seconds, then ever less often up to 5 minutes, when the line is back, and at the next start |
| What another sandbox could notice meanwhile | Nothing: [they share a kernel](#the-sandbox-of-a-private-thread) | It stays with who noticed it |
| The server of its model | Stopped if Workmate started it and nobody else uses it, also while another private thread rests that is not open. If others use it, how fast it answers them can tell something of what it had | It stays on as long as nobody knows, and that is asked again |
| The IDs | The server forgets its ID when the app says that all is gone, and then the app does too | Both keep it |

- **It is only told as done when it is.** `DropPrivate` gives an error as long as something is left, and `PrivatesToClear` says of how many threads. A thread that did not begin on this computer is written down in the same way, and then only its conversation has to go: Docker is not needed for that, and what that has under the same ID is of another app. A server that says that it does not know a thread which did begin here is no proof that it was deleted, so that stays an error. If a key is away at the server, one that did not begin here gives an error once, and then only the server goes on with it. After the data of the server was put back to an older time or thrown away, such an ID can stay in the file of the app.
- **At a start** the app first clears up what was left, as far as it can, and only then another private thread begins.
- **The server of a model** is used by all accounts of this computer with the same address: same port, and not surely on another computer. It counts as used if a private thread is open with one of those, if an agent of an ordinary session is there, or if a session works or has a message that waits. Sessions on other computers count too, unless the model of their account is on that computer itself. An app says so of its own accounts (`here`), and says nothing else of the address; without that word nobody knows, and the session counts. If it is used, it stays on, and is not stopped later for this end. What somebody else started is never stopped.
- **A thread that rests and is not open uses no model.** So the server of its model can go off when another one ends. When it goes on, Workmate starts that server again and waits until it answers. It does not start one of which the file changed.
- **An update** waits until a private thread rests, and while something is cleared up. It says at most that one private thread is at work, does not hold the sessions for it, and a person can stop it. An update at once ends it. During an update no private thread begins or gets a message, and nothing is cleared up; the app that comes does that.
- **An older app or server** gets nothing: each says that it knows private threads, and without that the other sends nothing about them. An older app leaves its file, sandbox and volumes alone, and a newer one goes on with them.
- **No log, error, report or measurement** has something of a private thread, nor its ID. Diagnostics look only at the ordinary sessions.
- **What stays:** what Docker noted, as above; memory of a model server that Workmate did not start or that others use; and blocks on a disk.

### Who reads, who asks, who hears

**Not in use yet, but for a key change.** `PrivateDoor` in `internal/wire/wire.go` says for which work one can start: `PrivateKeys` for [choosing a key](#a-local-model-that-chooses-the-old-key), `PrivateReading` for reading files. It has only the first. That one needs a key change, so without a keeper there is nothing of it either. What this section says of tasks with files is built and shut: the server and the app refuse each start and each other request here, no agent gets the tool or is told of it, and the page, Settings and the notices have nothing for it. A test can open the door, and no setting, file or request can. The code is in `internal/server/privateasks.go` and `internal/app/privateorders.go`, and in the part "Private threads" of `web/index.html`.

**A thread that chooses a key** is made by a request of its own (`/api/app/private/key`), only for a key change that is under way on the computer that asks, with the model that the person chose. Nobody can read it, write to it or ask for it, not even a person: `/api/privates` and `/app/privates` do not have it, whether the door is open or not.

**A person says yes each time**, for one task and at most 20 files. If a thread asked, the first yes closes that ask: the files that the person chose then are all of them, and a second yes for more files is refused as answered already. The thread that asked gets one answer for each file and then goes on, so it has to know how many come, and nobody would tell it that an ask that stays open is done. For more files it asks again, or a person starts them without an ask. Each file gets a thread of its own, and the app starts them one after the other. What still waits when the app stops did not start: the server hears that when the app is back. Another task, or other choices, is a new yes: the request has the task and the questions that the person saw in it, and the server refuses it if they are not the ones that were asked. It also has the word that the person saw, Private or Shielded, and the server refuses it if that is another one by now. The same press that comes twice starts once, also after a new start of the server: each thread keeps the mark of its press. For a message that holds until the server stops.

**The yes is for the files as they were.** When the orders come in, the app takes a fingerprint of each file, before the first thread begins, and keeps those in memory with the orders that wait. A file that changed before its turn is refused: the thread that asked hears that this one did not start, and the person sees which file and why. The window sends the size and the time of each file along with the yes, as they were when the person picked it, and the app looks at both again before it takes the fingerprint. So one that changed between the pick and that moment is refused too. What that does not see is a change that keeps the size and puts the time back, or one in the same tick of the clock of the disk.

**Files are picked in the window** of the computer that has them, with the window of the system, one at a time. A phone has no such window, and a path typed there would be a yes for something that nobody looked at. So a phone can start a thread without a file, refuse an ask, and do all the rest. The page is not what holds this: the server refuses a start with files that does not come by the window of that computer, and the app takes only a file that a person picked in that window, just as it was then, and once for each pick. It keeps the last 200 that were picked, in memory alone, so after a new start of the app they have to be picked again. A file that a page, a phone, a session or the server names by itself goes into no thread, and the person sees that nobody chose it.

**No start comes in between.** While direct work is switched on, the app lets no order to start in, from the count of the threads there until the setting is written down. After that it refuses one that a person said yes to as Private. The model has to be [on for private work](#which-local-models-may-work-privately). One of a service never is, and there is no request to switch a thread to another model or to give it to somebody else.

| Who | What they get |
| --- | --- |
| A phone or another device that may approve | All: ask, start, read, answer, stop, delete (`/api/privates`), open and close [one site](#opening-a-site), and take the commits out. No file |
| The window of the computer that the thread is on | The same, for the threads on that computer only (`/app/privates`), and also take a file out. It goes by the app, because the server refuses the browser of a computer with agents |
| Another computer, its window, and a browser on a computer with agents | A refusal. Asked by its ID, a thread is the same as one that was never there |
| Any of these while a session uses the desktop there | Nothing, and nothing is done |
| The thread that asked | How it is, and its own choices |
| Another thread, also one that leads | Nothing: for each of its tools the ID of a private thread is one that does not exist |

A page that is open gets only a sign that there is news, and asks again. Nothing of a private thread is in what it gets of ordinary sessions.

**What a person sees** is a list, reached from a row in the first column that is there as long as there is something to see, and from Settings: what waits for a yes, the threads, those that cannot be opened now, and what did not start or ended by itself with its file and reason. An ask shows who asks, the whole task, the questions with their choices, the files, the model, and Private or Shielded with the reason. A person can also start a thread without an ask. Then only they get what it says. What a private thread writes shows as plain text: no link, picture or formatting of it works, because a link could take a word along to a site.

**A thread that leads can ask for one**, with the tool `ask_private`: a task of at most 4,000 characters, and 1 to 6 questions with 2 to 8 choices each. A person reads all of it before the yes, so a character in the task that is not there to see, or that puts the text in another order, is refused with its number. New lines are fine. In the title of the thread that asked such characters are left out. It cannot choose the files, the model or the moment. It has one open at a time. An older server refuses that word. What it hears is one of these, and at the end, for each file by its number:

- at work;
- did not start: a person said no, it could not begin, or it was stopped or deleted before it began;
- finished, with its own choices as it laid them down, or with cannot tell;
- finished without an answer.

It never hears the name of a file, what the private thread said, or why something went wrong. A person sees the reason, with the name of the file, and that is in memory only. If the thread that asked cannot take a message, because its limit is reached for example, the server tries again each minute. If it is archived or gone, nobody hears anything. What it hears is a message of Workmate and not of a person: it counts as one of the 40 in a row, and does not change who leads that thread. So it is with what a thread hears of a key change.

**The private thread answers with a tool of its own**, `give_answer`: one choice for each question, all in one call. The server compares it with what was laid down and passes on its own text, never what came in. What is wrong is only told to the private thread. It has three tries. An answer that is not taken is one, and so is a turn that Workmate asked for and that the model ended without an answer: then Workmate asks for it. A turn that a person asked for is none. Neither is what broke off or did not arrive, for example because of an update: Workmate asks for that again a minute later, and gives up after 60 of those in a row. After a good answer no second one is taken. If a person deletes a thread before its answer was told, that answer is gone too.

**When it is called Private, and when Shielded.** Both work in the same closed sandbox. The difference is who else could read along on the computer itself. [A site that is open](#opening-a-site) does not change the word: it has a line of its own beside it.

| Direct work on the computer of the thread | The server | The word |
| --- | --- | --- |
| Off: every agent works in a sandbox | In the app on that same computer | Private |
| On, or it is not known | Anywhere | Shielded, because such an agent has the rights of the person |
| Off | In Docker, on another computer, or not known | Shielded, because the server has what the thread says and does not know who works beside it |

Workmate works that out each time. It keeps it nowhere, but for a model that chooses a key: there the word that the person saw stays with the key change, also in the line that is kept. The page says Private only for this, and names the reason if it says Shielded. It never calls an ordinary session on a local model private: `TestNoSessionIsCalledPrivate` reads all texts of the page and the program for that. The yes of a person has the word that they saw. If it is another one by now, nothing starts, and they look again.

Switching direct work on connects the app anew, so the word changes at once. **Before that, with private threads on the computer,** Workmate refuses it with how many there are, until a person deletes them or confirms in the window there that they become Shielded (`/app/privates/shielded`, with that number). As long as only the door for keys is open, that request is there for what is left of a model that chose a key, and else refused. That holds for each setting that lets agents work directly, also if an agent proposed it; that agent only hears that it has to be done in the window.

**What the server keeps of it** is `asks.json`: the session that asked, the computer, the task and the questions. Once a person said yes or no, the task and the questions go out of it, and only how many files there were and which did not start stays, and which ones were deleted, until the last line was told. So a thread that cannot be opened holds up only the one that asked for it. The answer is in the locked store alone. If the file is damaged, no private thread starts and the rest of the server works.

**A day after its last step a thread clears itself up**, also without an answer, unless the person chose Keep. A message of a person begins the day anew, and so does taking Keep off. One that did not begin yet, or that is at work, stays. That holds however old its last step is, also while its computer is away: the list shows it as at work, and a person can delete it. Once that computer is back the server hears whether the turn goes on or is over, and the day begins at that end. **One with an answer that the thread that asked did not hear yet stays too**, for example while another file of the same task takes longer, or because that thread cannot take a message. Only the thread has that answer: `asks.json` is not locked. It goes once the answer was told, or once nobody waits for it any more. The page says when it goes, or for what it waits. The server looks when the next one is due and at least each ten minutes, because a timer stands still while a computer sleeps, and once at its start. So the day also counts while the server is off. What did not start or ended by itself goes from the list after a day too. The rest is as after [each other end](#what-happens-at-the-end-of-a-private-thread).

**The app does one start after the other**, so 20 files are not 20 sandboxes at once: the next one begins when the one before rests and has no message on its way, and that one is closed then. It opens again for a message, and one that comes while it closes waits for that. An order that got lost with the connection is settled when the app is back: the server asks how the threads are that did not begin, owe an answer or are at work. One that waits and that the app does not know did not start. One that began and that the app does not know any more is over, and who asked hears that it finished without an answer. If one rests at the app and is at work for the server, its last message did not arrive: the thread says so, and the person can send it again. The question has the number of the last step that the server has, and the answer has it too. If something came in meanwhile, the server asks once more, so an answer of before that says nothing about a newer message.

#### The check on the way out

Before the server gives a page a step of a private thread, it looks in it (`internal/sift`) for private keys, tokens, and the numbers of cards and bank accounts. If there is one, the page gets no text of that step, but which kind, how many and on which lines, and the person can ask for that one step all the same. Of what a tool gave back it also gets to which call that belongs, if the check finds nothing in that either: else the call seems to wait. What a person wrote themselves is not looked at. If the server cannot look, that counts as found.

- **In an answer to the thread that asked** it refuses, and there is nothing to press: a choice that has such a value in it is not taken. The private thread hears that, and it counts as a try.
- **In the reason why a thread ended** it gives a fixed sentence, because that can have words of another program in it.
- **It keeps nothing.** What it found is in no log, file or error, and not in the locked store either. It looks again each time.
- **What it does not find:** passwords, the secret keys of AWS, old tokens of Cloudflare, values in an encoding such as base64, a token or bank account with a letter or digit right before it, and some cards with other text right against them. So free of these is not free of secrets, and each other word of a file goes as it is. The page says so.
- **What it cannot look at:** more than 16 MB, a PDF, PostScript, an RTF, and what is not plain text in UTF-8. That is held back.

The check helps a person who looks. It is no wall against a model that wants to hide something: the wall is that nobody but that person gets the words.

#### Taking something out

A person can take one file at a time out of a private thread, or the commits of now. It stands behind [the same shut door](#who-reads-who-asks-who-hears). The code is in `privateout.go` in `internal/app` and `internal/server`, `internal/box/out.go` and `internal/git/history.go`.

**Who can.** The commits: a device that may approve, or the window of the computer that the thread is on. A file: only that window, because the person chooses there where it goes, with the window of the system. A phone sees the names of the files no more than it can take one. No tool of an agent has it, and the thread itself, another thread, a computer with agents and another computer get the refusals of the table above. The server looks at that when it is asked, and once more before it passes the answer on: that can take minutes, and a device can lose its right meanwhile. The app looks by itself at the rest: that it is a thread that reads and that rests, that the check was of this same thread, that the place was chosen in its own window, and that the project is one of its folders.

**First the check, then the yes for just that.** The app reads it out of the sandbox and looks in it with [the same check](#the-check-on-the-way-out). The page gets which kind, how many and on which lines, or that Workmate could not look, and never the value. The model chooses what stands in front, so nothing that was found is left out without a word: each kind is counted over everything, with the gravest first, and so are the places in which Workmate could not look. An answer names at most 50 places and 50 finds in each, again the gravest first, and says how many more there are. What is looked at is always all of what goes out: a text that is too long counts as one that Workmate could not look in, and a name in a commit of 4,096 characters or more, with its folders, is refused and never cut. Also a name in which something is found does not show. The person then decides, also if something was found or if Workmate could not look: that is a press of its own with other words on it, and the app refuses one without it. For the yes the app reads all of it once more, compares it with the fingerprint of what was checked, and writes those bytes from memory. If one byte is different, nothing is taken out and the person looks again. A check counts for an hour, and one yes takes it out once, also if the answer got lost and the person presses again.

**A file** is read by a command in the sandbox that has the rights of the thread and no more. It opens the path one step at a time from the folder of the work and follows no link. It takes only a plain file on that same disk, so no folder, pipe or device, and at most 100 MB, also if the file grows meanwhile. The app gets the bytes and nothing else. On the computer it makes a new file where the person chose, and never writes over one that is there. The name that the window begins with has only letters, digits and a few signs. On Windows the file gets the mark that it comes from elsewhere, so that Windows warns before it opens; on a disk that does not take that mark it goes out without it. The list has the 200 files that were written last, and shows the middle of a long name as three dots.

**The commits** are those of the last commit in the folder where the thread works, with all that came before it. Git in the sandbox only lists objects. The app works out the name of each one anew and goes from the last commit itself, so only what that leads to counts: no stash, tag, note, other branch or loose object, and nothing that another repository would have to give. The settings, hooks, filters and attributes of the repository in the sandbox are never on the computer as such. The check looks at each message, at the names and addresses of the people and what else is with a commit, at each name of a file or folder, and at each file in each commit, also one that a later commit took away. A link to another repository shows as something that Workmate could not look in, because that does not come along.

They go to a new branch, `workmate/out-` with eight random letters, in a project that the person chooses: a folder that is linked, or a repository right in one. In a linked folder a link, and a repository that is kept elsewhere, does not count. Git on the computer checks each object strictly in a folder aside, and only then they become part of the project, with the branch as the last. That last step has 8 seconds of its own, also if the time is over or the app closes, and after an error Workmate looks whether the branch is there before it takes the objects away again. If nobody can say that, they stay, and the page says so. So a branch is there with all of its commits, or not at all. No hook, filter or other program of the project starts, no file in its folder changes, and nothing pushes the branch.

**From then on it is an ordinary file or branch.** Other agents on that computer can read it, and nobody can take that back. The page says so before the yes.

**What stays.** Nothing at the server: it passes the question and the answer on from memory, and neither is in the thread, a file, a log or an error. The app keeps of a check the fingerprint, the path and the place in memory. The one thing on the disk is `private-out`, with the folder aside in which git has the commits of now. That goes at the end, and after a crash at the next start of the app. A folder that cannot be removed stays in it, beside the next one, until it can. If the project moved in between, git clears that folder by itself some weeks later. An app that takes over at an update knows no check of the one before, so the person looks once more.

**It holds up nothing for long.** A thread at work is refused: the person waits or stops it first. A message, an update and the clearing up wait while something is read, at most three minutes and the seconds of the last step. Waiting for something else in that project counts in those three minutes. If the thread was deleted meanwhile, nothing comes out. Taking something out is no step, so the day until it clears itself up does not begin anew. If its sandbox went already, the app starts one in which nothing runs and that reaches nothing, also not its model, and ends it right after.

**It stays within a bound.** Whatever the sandbox sends, the app takes at most 1 GB of memory for it, and gives that back at the end. Only one is taken out at a time on a computer, and a second question meanwhile is refused, so two at once take no more. For that at most 100 MB comes in, and of commits at most 500,000 objects, 300,000 names and parents, and 32 MB of names with their folders. Above that they are refused as too wide. Measured at those limits: 160 MB for the commits themselves, and about 750 MB at the highest moment, with what came in, the check, and what is not cleared up yet.

**What this does not hold:**

- The check does not find each secret, and a model can hide something on purpose. A person who takes something out has to look at it.
- If the computer stops in the middle of the last step, a part of the file can be at the place that the person chose. Of commits the objects can then be in the project without a branch; git clears those up by itself, some weeks later.
- Commits come only from the folder where the thread works, and not from another repository that it made. They go only to a project that names its commits with SHA-1, as nearly all do. At most 100 MB at once, and no history that was cut off.

#### Opening a site

A person can open one site for the commands of one private thread, until an answer is finished or for one hour. It stands behind [the same shut door](#who-reads-who-asks-who-hears). The code is in `internal/box/site.go`, and in `privatesite.go` in `internal/app` and `internal/server`.

**Closed is the rule.** What is open is only in memory, at the app and at the server. If one of them starts anew, or if anything is not sure, nothing is open. No yes for an ordinary session, folder or project counts here, and this one counts for nothing else.

**Who can.** A device that may approve, or the window of the computer that the thread is on, for a thread that [a person can read](#who-reads-who-asks-who-hears). No tool of an agent has it, and nothing that a thread says makes the page ask for it. The thread itself, another thread, a computer with agents and another computer get the refusals of the table above. A thread that chooses a key never has one: its gate does not know the word. An app or server of before this says that it cannot, and then the page has no button.

**Which site.** One whole name, typed by the person. The page shows it as it will count: in small letters, and a name in another script in its plain form (`xn--…`). The server and the app take only that form. An address with numbers, a star, a part of a name, a path, a sign-in, a port, and endings for networks at home such as `.local` and `.internal` are refused. Another name, also one that begins or ends like it, stays closed. A second yes takes the place of the first once it counts.

**It opens in two steps**, so that nobody has to guess:

1. The server looks at who asks and sends the question to the app. The app looks where the name leads and whether the thread can have it.
2. The app tells the server that it can. The server looks once more whether that person still may, writes the line in the thread, and says yes. Only then the app opens it.

If the second answer gets lost, the app shuts it, and the one before it too. The same if something ended it after the server said yes. If it ended before the app told that it can, the app says so, and the one before it stays.

**Where it may lead.** Each address of the name has to be one on the internet. Refused is a name of which one address is this computer, a private network, a network that this computer is part of, the server of Workmate, or the server of its model, and a name of which Workmate cannot find that out. The gate looks at each connection anew, and connects to the very address that it looked at. So a name that changes its address in between leads nowhere else. It takes only https on port 443, without the VPN or a proxy. The connection has to begin with a greeting that has the same name in it, once; else no byte goes to the site. A site that sends a command on to another one gets it nowhere. Commands still have no network of their own and cannot look up a name. The agent itself cannot use the site, only what it runs.

**How long.** One hour at most, always counted from the yes. With "this answer" it ends with the answer that the thread works on now. If the thread rests, that is its next answer, and nothing is open until that begins. The app and the page see by the same signs whether it works on one, so this also holds for an answer to a message that waited, and for one that the agent begins by itself when something that it left running ends. The app counts the time, by the time that the computer was awake and by the clock on the wall, so sleep counts too; if that clock was put back, it is over. The server counts the same hour by itself.

It closes earlier with Close now, Stop, each [end of the thread](#what-happens-at-the-end-of-a-private-thread), when the yes to its model goes, when a session starts to use the desktop of that computer, when the app stops, also for an update, and once the app hears from a server that started anew. It does not open again by itself after that. Connections that are open end at the same moment, also in the middle of a file, and what still waits in the app to go out is dropped.

**When the line between the app and the server is gone,** Close now cannot arrive. The app goes on with the hour by itself. The page says that nobody knows whether the site is closed, and until when that can take at most. When the line is back the app hears which site may be open, and shuts each other one. After a new start of the server that is all of them; until the app is back, that takes the same hour at most, and the page has no line for it, because the server does not know of it any more.

**What the page says.** Before the yes: what the thread knows can leave through this site, Workmate cannot see what is sent and cannot take it back, and [the check on the way out](#the-check-on-the-way-out) does not work there, because the connection is encrypted. While it is open there is a line on top of the thread and of the list, which stays in sight, with the site, until when, and Close now.

**What stays.** The thread has a line of Workmate with the site, who opened it and when, in the locked store and nowhere else. No log, error, notice or file has the name of a site.

**What this does not stop:**

- **All that the thread knows can go to that site**, and to who runs it. Workmate counts no bytes and sets no limit to how much. The next step is what that site does with it.
- **A server that has more than one site.** Workmate sees the name in the greeting and nothing after it. Where many sites share a server, a command can ask for another one inside the encrypted connection, or hide a second name in the greeting. It then depends on that server whether that works. The same holds for a site where everybody can put something down.
- **The name goes to the name service** that the computer uses, and the provider sees it too, just as with a browser. A command cannot choose what is looked up, so it cannot put words in that.
- **Not all that is yours can be seen as nearby.** Workmate knows the networks that this computer is part of. It does not know the address of your router on the internet, or another part of your own network with addresses of the internet.
- What was given to the network before the end cannot be called back. A computer that wakes up can still send what was already there.
- A device that loses its right to approve does not shut what it opened before. Each other one that may, and the window, can.

#### What a page keeps of a private thread

Nothing on the device. No draft, no message that was not sent or got no answer, no last steps, and nothing for use without a connection: all of that is only in the memory of the page. Its address has a number that means something to that page alone, and after the page loads again it shows the list. Without a connection it then shows nothing of a private thread. A page that was open keeps showing what it had until the connection is back or the person goes away from it.

- It goes from the page when the person leaves that thread, when the thread ends, when a session begins to use the desktop of that computer, when the device may not approve any more, and when the page is put away by the browser.
- A message that could not be sent stays in its field as long as the thread is open, and the page sends it again only on a press.
- The [three notices](#a-notice-on-a-phone) for these threads name nothing.
- **What this does not hold:** a picture of the screen, a password manager or extension that reads fields, and what the browser itself keeps in memory.

`check/look.js` opens each state of these pages and looks for a word of the thread in every kind of storage that a page has, also after it was loaded again.

#### After this computer was removed

The server cannot clear up any more on a computer that it does not know. The app there still has the list of what is left, so its window says how many private threads something is left of, on the start page and in Settings, with a button that clears it up. It clears the sandboxes and volumes there. What the server had goes there, as with each removed computer.

It counts and clears only the threads of the server that says now that it does not know this computer, by the mark in the list. A server where this computer still waits to be let in says the same, so without that the button would clear up what is of the server before it. A thread that an older app wrote down without a mark is never cleared by this button: nobody knows of which server it is. Neither is one from when the server had another address. Those go when their own server has this computer again, or by hand in Docker.

#### Speech, later

Reading a text aloud and dictating are not there yet. When they come, nothing of a private thread goes through them, unless both work on that computer itself and hold to all of this section: no service gets the words, no sound or text of it is kept, and the page offers it only then. Until somebody decides that, a private thread has no button for it.

#### Every way out of a private thread

What closes each way, who holds it, and the test that tries it. The tests with a real Docker are in `check/private_test.go`.

| Way | What closes it | Held by | Test |
| --- | --- | --- | --- |
| Reading it, its title, search, looking back, the lists and tools of a thread that leads | It is not where these look. Asked by its ID it does not exist | Server, compiler | `TestWhoReadsAPrivateThread`, `TestNoToolOfALeadTellsOfAPrivateThread`, `TestOrdinarySessionsKnowNoPrivateOnes`, `TestTheCompilerKeepsPrivateApart` |
| A thread that chooses a key | As above, and no person can open it either | Server | `TestWhoGetsAPrivateThreadForAKey`, `TestNoOtherThreadGetsTheToolsOfTheModel` |
| What it hands to the thread that asked | Only choices that were laid down before, and none that looks like a key, token or number of a card or account. In a key change a fixed question and a fixed end | Server | `TestAPrivateTaskGivesOnlyItsChoices`, `TestAValueInALaidDownAnswer`, `TestPrivateThreadsThatRead`, `TestAModelThatAsks` |
| A key or number that a person did not expect on the screen | [The check](#the-check-on-the-way-out) holds that step back until they ask for it | Server | `TestTheCheckBeforeAPersonReads` |
| The device of the person: drafts, last steps, use without a connection | [The page writes nothing of it down](#what-a-page-keeps-of-a-private-thread) | Page | `check/look.js`, the states that begin with `privates-` |
| The screen of a phone that is locked, and the company that brings a notice | Three fixed sentences without a name | Server | `TestTheNoticesOfPrivateThreads` |
| A file that changed after the person picked it | Its size and time come along with the yes | App | `TestAFileAsThePersonPickedIt` |
| A file that nobody picked, named by a page, a phone or the server | The server takes files only by the window of that computer, and the app only what was picked there, once | Server, app | `TestWhatAPersonCannotStart`, `TestAFileThatNobodyPicked` |
| Its words in a key change | Only its tools count, and those take a number | App | `TestAModelThatDoesNotChoose` |
| Its files, commits, branches and stash, and what its agent keeps | Two volumes of its own. The app fetches nothing by itself | Sandbox, app | `TestPrivateThread` |
| Files | A person [takes out](#taking-something-out) one at a time, in the window of its computer, after the check. What changed since, a link, and what is no plain file is refused | Server, app, sandbox | `TestWhoTakesSomethingOut`, `TestAThreadOutOfWhichNothingGoes`, `TestAFileInWhichSomethingIsFound`, `TestAllThatIsFoundInAFileIsSaid`, `TestAFileThatIsNotWhatWasChecked`, `TestPrivateThreadsThatRead` |
| Commits | A person takes out those of now, after a check of each message, name and file in them, to a new branch. Nothing else of the repository comes along, and nothing of it starts | Server, app, git | `TestCommitsGoOut`, `TestCommitsInWhichSomethingIsFound`, `TestAllThatIsFoundInCommitsIsSaid`, `TestALongNameIsWholeOrRefused`, `TestAHistoryStaysSmallInMemory`, `TestOnlyTheCommitsComeAlong`, `TestATakeThatIsBrokenOff`, `TestAProjectThatDoesNotTakeThemStaysAsItWas`, `TestPrivateThreadsThatRead` |
| What the check of those says | Only for who asked, and no more once the right is gone | Server | `TestAnAnswerAboutTakingOutIsKeptNowhere`, `TestARightThatGoesWhileAnAppLooks` |
| Internet, GitHub, a page, another model | No network, and a gate that lets only questions for its one model through, and commands to a site that a person opened | Sandbox, app | `TestPrivateThread`, `TestAPrivateGateIsClosed`, `TestAPrivateGateAsksOneModel` |
| Opening a site by itself, or by somebody who may not | Only [a person](#opening-a-site) can, and the server looks again just before it opens | Server, app | `TestWhoOpensASite`, `TestARightThatGoesWhileASiteOpens`, `TestASiteThatIsRefused`, `TestTheDoorOfPrivateThreadsIsShut` |
| Another site while one is open | One whole name, for one thread, on port 443, with the same name in the greeting | App | `TestSiteName`, `TestOneSiteOfAPrivateThread`, `TestASiteWantsAGreeting`, `TestOneSiteForOneThread`, `TestPrivateThreadsThatRead` |
| An address nearby, by way of a site | The app connects to the address that it looked at, and only if each one of that name is on the internet | App | `TestASiteLeadsNowhereNearby`, `TestASiteWhoseAddressChanges` |
| A site that stays open | An hour at most, and each end shuts it with the connections in it. Nothing is written down that opens it again | App, server | `TestASiteThatIsOverIsCutOff`, `TestWhenASiteIsShut`, `TestTheHourOfASite`, `TestASiteForOneAnswer`, `TestASiteWithoutAConnection`, `TestASiteAfterANewStart`, `TestSitesAfterANewConnection`, `TestASiteThatGoesWhileItOpens`, `TestASiteForAnAnswerThatWaited`, `TestPrivateThreadsThatRead` |
| Other tools: shared files, notes, setup, pushing, the desktop, other threads | It does not have them, and a call is refused. In a key change the agent has none of its own | App, agent | `TestPrivateThread`, `TestPrivateThreadsThatRead`, `TestPrivateThreadForAKey` |
| [Tools of services outside Workmate](#tools) | It has none, whatever is switched on or given along. Not in its list, refused when it calls or asks for one, refused to who uses its ID, and its gate lets no question with such a tool through. A turn that begins with its answer has none either | App, server | `TestNoPrivateThreadGetsAnOutsideTool`, `TestNoPrivateThreadHasAnOutsideTool`, `TestPrivateThreadsThatRead`, `TestPrivateThreadForAKey` |
| Handing it to another app, account or model | There is no request for it, and packing it is refused | App, server | `TestAPrivateThreadIsNotPacked` |
| Docker, logs, errors, diagnostics, the state of an update | They have at most its random ID, or that one is at work | App, server | `TestDockerHearsOnlyFixedWordsOfAPrivateThread`, `TestAPrivateGateLogsNothing`, `TestAnUpdateSaysNothingOfAPrivateThread` |
| The disk of the app and the server | Locked with a key for each thread. What waits to be sent is only in memory | App, server | `TestPrivateTextIsNowhereInTheFolder`, `TestWhatAPrivateThreadSaysGoesToItsStore` |
| Another computer or device | Only a device that may approve gets it, and the window of its own computer | Server | `TestAnotherComputerHearsNothingOfAPrivateThread`, `TestWhoReadsAPrivateThread` |
| A session that uses the desktop | Meanwhile that computer gets nothing of it | Server, app | `TestWhoReadsAPrivateThread`, `TestAPersonStartsPrivateThreads` |
| What is left after its end | All of it goes, also after a crash, a day after its last step, and after its computer was removed | App, server | `TestEveryEndOfAPrivateThread`, `TestAThreadClearsItselfUp`, `TestAThreadWaitsUntilItsAnswerIsTold`, `TestAMessageThatGotLost`, `TestWhatIsLeftAfterARemoval`, `TestPrivateThread`, `TestAModelThatChoosesWhenTheAppStops` |
| An agent that works directly on the same computer | Nothing in Workmate. That is why it is called Shielded then | Operating system | `TestPrivateOrShielded`, `TestDirectWorkBesidePrivateThreads`, `TestAModelThatChoosesBesideDirectWork` |

And for the keeper, in a key change:

| Way | What closes it | Held by | Test |
| --- | --- | --- | --- |
| Asking it for a key | It has no such answer: only a step, a fixed reason, and the names, dates and numbers of keys | Keeper | `TestAChange`, `TestASecretDoesNotShow` |
| Another site, a redirect, an address in the own network | It knows only the requests of the card of the service | Keeper | `TestReach`, `TestPublic` |
| An error, a log, the command line, a crash report | A fixed reason. Keys come over its input, and crash reports are off | Keeper | `TestACrashShowsNothing` |
| Another item or vault | Its sign-in opens only the vaults of Workmate, and it reads only what it made and the item that a person named | Password manager, keeper | `TestVaults`, `TestASignInThatReachesMore` |
| A model or thread that widens the task | It can give a number of a list, or a hint. Service, vault and revoking are not in what it can say | Keeper, app, server | `TestAModelThatDoesNotChoose`, `TestWhatAThreadCanAsk` |
| A sandbox that reaches the keeper | There is no way to it from any sandbox, and here no tool that could try | Sandbox, app | `TestPrivateThread`, `TestPrivateThreadForAKey` |

**What this does not close:**

- An agent that works directly has the rights of the person.
- Sandboxes share the kernel of the computer. A fault in that or in Docker can be a way out.
- The program that runs the model sees all that the model sees, and can keep it or pass it on. In a key change that is names, dates, and what a session wrote about the key.
- The original of a file stays where it was, for each agent that may work in that folder.
- What a person took out is an ordinary file or branch from then on.
- What went to [a site that a person opened](#opening-a-site) is out, and nobody can see what it was.
- A choice is one of at most eight, so with every answer a model can say a little. Six questions for 20 files can carry a short word, if the task was made for that. That is why a person reads the whole task before the yes.

### Where private threads are kept

The store is in `internal/store/private.go`. The server opens it with the first private thread. If it cannot be opened, the rest of the server works.

Private threads have a folder of their own and types of their own in the code. The compiler refuses a private thread for each function of ordinary sessions, so the ordinary list, search, diagnostics and reports do not have it. Nor do they become JSON by accident: one function writes them out for a page. Where Workmate looks whether there is still work in a data folder, private threads count, also those that are refused or half deleted. A server from before this store starts beside that folder, shows nothing of it and leaves it alone.

| File | What it has |
| --- | --- |
| `threads/<id>` | The text, in parts that are only added. Each part is locked with the key of that thread (XChaCha20-Poly1305) |
| `keys/<id>` | That key, locked for the user of the program that runs the server. It is written once. While a thread is made or deleted, a mark is in its place |
| `keys/<id>.now` | How many parts there are and which one is the last, locked with the same key |
| `keys/user` | Only where the server does not run on Windows: the file that opens the keys |

**What can be seen without a key:** how many private threads there are, the random ID of each, the times of the files, how many parts a thread has, and how large each one is, rounded up to 256 bytes. **All the rest is locked:** steps, title, names of files, the choices that were laid down, account, model and computer. No error or log line has any of it, nor the place of the folder.

The keys are in a folder that the code is given apart from that of the text. For now that is the folder `keys` in it.

**What opens the keys**

| The server runs | What opens a key | What that does not stop |
| --- | --- | --- |
| On Windows | The sign-in of the user of that program, as for a [vault](#vaults). If somebody else reset the password of that user, they do not open any more | Another program of the same user, and an administrator |
| On Linux, or in Docker | A random key in `keys/user`, which only that user may read. If others may read it, it is not used | Another program of the same user, an administrator, and who has a copy of the whole folder. Docker has one place to keep things, so this file is in the same volume as the text |

- **A key that does not open**, for example for another user of Windows, refuses that thread. The others go on. Nothing is removed or made anew over it, so it works again if the sign-in does, from the next start of the server. A person can delete it.
- **A key file that is gone** refuses that thread too, and nothing of it is removed. From the next start of the server after the file came back, the thread is there again.
- **What the disk could not give for a moment** is tried again at each question. What is damaged stays refused until a start.
- **Without `keys/user`** all threads are refused, and no new file is made as long as there is one that needs the old one.
- **Moving the server:** private threads that were locked on Windows open only there. Those of Linux come along with the whole folder.

**What is noticed.** A part that was changed, swapped, repeated, left out, cut off, put back to an earlier text, or moved to another thread refuses the whole thread. So does a file that is gone, and a part that a newer version wrote. It is never shown as empty. What Workmate cannot see is that a thread was put back to an earlier moment as a whole. For that an older `<id>.now` alone is enough: what came behind that place then counts as a write that broke off.

**A write that breaks off.** A step counts once it and `<id>.now` are on disk. What came behind that and is not whole never counted, and the next step goes over it. A new thread is there only once its key is, which is written last, over a mark that says that the rest may go. If the disk is full, that step is taken back. Only if the disk refuses that too, it can be there after the next start, although it was said to have failed. One program at a time has the folder, by the same lock as [the data folder](#never-lose-anything).

**Deleting** cannot be undone. It first writes a mark over the key, then removes the text, and the file with the mark last. After a crash in between, the next start finishes it, because of that mark. Nothing else makes Workmate remove a thread.

- **If the mark cannot be written**, Workmate removes the file of the key instead. After a crash in between, the thread is then refused as one without a key, and a person deletes it once more.
- **If another program holds the text**, the key goes all the same, and the rest is tried again. If it holds the key and lets nobody write or remove it, deleting fails and the thread is still there. The server has written down that it has to go, so it tries again until it works.
- **While a disk is slow with one thread** the others go on.
- **What a disk can keep:** Workmate writes over the locked key in its place. An SSD, or a file system that writes changes elsewhere, such as Btrfs or ZFS, can keep the old blocks for a while, and so does a snapshot. On Windows such a rest still needs the sign-in of that user, on Linux `keys/user`.
- **A backup** of the whole folder has the locked keys too. One from before deleting still opens where the keys open. Leave the folder `keys` out of a backup, and it cannot open anything, also not after a restore.

### How full a conversation is

Each model holds a different amount of text, its window. Above the message a bar shows how much of it is in use, with a notch where the conversation is compacted: a summary then takes its place, for the model. Your own conversation stays on the page, with one row at that place: **Compacted**, what it went from and to if the agent tells, and the first lines of the summary. **Show all** gives the rest. While it is made, the bar under the conversation says **Compacting** and for how long. If it fails, the row says **Not compacted** and why.

- **The numbers come from the agent**, after each turn and now and then in a long one. That costs no tokens. Claude Code also says what takes the room: instructions and tools, the conversation, and the output of tools. Codex only gives the total, and keeps its summary to itself, so there the row has no text.
- **Automatic**, the usual choice, leaves it to the agent, or to a lower limit that you set. Workmate then asks for the summary itself, right after the answer. The limit cannot be higher than that of the agent.
- **Manual** switches it off in Claude Code. Workmate warns you from 80 percent. If you do nothing, the model refuses the next message once it is full, and compacting still works then. Codex cannot be switched off: it always steps in at 90 percent, and the page says so.
- **Compact now** works in both, when the agent is at rest. You can say what must stay, but not to Codex.
- The choice counts for one model, in every session and with every account, and is kept on the server.
- The model that knows the conversation makes the summary, so of a session on a local model nothing goes to an outside model for it. The server keeps the summary as a step of the session, at most 8 KB of it, and only who may read the conversation sees it. What Claude Code puts around it for the model, such as reminders and the place of its own files, stays out. What the summary itself says about such words stays.
- An own server says how much its model holds. If it does not, you can fill that in; until then the page shows no share, because Claude Code would take it for a very large model. Of a window of 65,536 tokens, 8,192 are kept free for an answer, and Claude Code compacts at about 44,000.

**A coordinator that begins a new conversation** shows the same row, from the server: the decisions and the state that it kept, how many of your messages came along, and how many older ones did not fit. It stands right behind the step that began the conversation, and both are written at once, so it is there once. No model made it, so it has no sizes and is not counted in the diagnosis. All that stood above it stays. See [Coordinator and lead](#coordinator-and-lead).

**What was asked goes along to another account.** That account gets the end of the conversation, which starts at the newest summary or stops where it is full. If a message that counts is not whole in there, what was asked stands in front of it, word for word, from old to new. If all are there, nothing changes, so a short conversation begins as it always did. The server makes the text from its steps, at that moment, so no model has a say in it.

- **What counts** is a message of a person, also one written from the conversation of the coordinator, what a person said had to stay in a summary, and a task of the session that leads this one, which is named as such and never as the words of the user. What Workmate writes itself, what a button says, and what the agent did not get or what was taken back do not count. Of a message that was sent again only the last one does.
- **Before each message** stands its time, who wrote it, and whether its turn ended or the agent was at work on it, against doing something a second time. If a person stopped the work on it, that stands there too: it is no order that is still to do, but its words can matter for what came after.
- **The room** is at most 9,000 characters, or a fifth of what the conversation may take if that is less, but at least 1,500. In the very smallest window it can be less for text of which a character takes several bytes. Up to five ninths are for the newest message and those of the running turn, up to two ninths for the first message, and the rest for others that fit whole, the newest first. How many did not fit is in the text. Of a message that is too long the first two thirds and the last third of what fits are there, with how many characters are left out in between. The conversation gets that much less room.
- **Nothing stands there twice.** The conversation only names a message that stands above it, by its time. A long one that would be cut, but that the conversation still has whole, stays there and is named above. What comes along by itself, because its turn goes on, is in neither.
- **On the page** it is one quiet line, where the other account began: **Your question was given back**, with how many later messages, or **The task** if the session that leads this one gave it, or **The state was given back** of a lead. It opens and shows exactly the text that the agent got, as plain text. The server writes it right behind the step that began the conversation. Until then it holds the text in memory, so if the server restarts in between there is no line, because it does not know any more what the agent got.
- A coordinator [begins in its own way](#coordinator-and-lead).

**What was asked comes back after a summary.** A summary is made by a model, and can lose a limit that you set. So after each one, also in the middle of a turn, the agent gets what was asked again, in the same text as above, with the message that it is at work on. Automatic or by hand makes no difference. It works for Claude Code, own models and Codex.

- **How.** The app asks the server for the text at that moment, once the server has all steps up to there. The server gives it only to the computer that the session is on. Claude Code waits for it, at most 3 seconds, and has it in the first request after the summary. Codex goes on at once, and has it in the second. The app adds where the files are that came with those messages, if there is room, and the server names the skills with which messages began, so that the agent reads those again.
- **What was given back before** falls away with each summary, so it is in the conversation once. The text is at most 9,000 characters here too.
- **If the server does not answer in time**, the turn goes on without it, and the line says **Your question was not given back yet** and why. The app asks again every 10 seconds as long as the turn goes on. Claude Code then gets it with its next step, and Codex at once. If the turn ends first, the app stops, or Codex does not take it, the next message brings it. The server sees by the steps that a summary has no such line behind it, so it also knows after a restart, and when another app goes on with the session.
- **A coordinator** gets what it keeps instead: up to 5,000 characters of decisions and 3,000 of its state, and the advice to look back at the words before it goes by the summary.
- **A helper** of the agent gets nothing: its conversation is not that of the session.
- **What was said to a local model** goes to an outside one only as the conversation itself does.
- **With an app or a server from before this**, or a Codex that cannot do it, all is as it was. An older app and an older server show no line.
- **Private threads stay as they were:** nothing comes back there after a summary.
- **Whether it helps** is not proven. `check/asked_trial.go` measures it, with the task in `check/asked_trial_task.go`: an order desk with 14 batches and a summary after each but the last. The user says 37 limits along the way. Most of them are said once and early, and 19 are first needed six or more summaries later; some change halfway, some hold for one batch, and names are alike. The words and the files are the same with and without giving back, and all that is judged was said in the conversation. It is judged by the slips that the agent made, and never by what it says: how many limits it lost after a summary, steps that were done twice and slips that are missing. That is done with and without giving back, ten times each for one model of Claude Code and one of Codex, or for one of the two alone. It prints only numbers and the names of the limits. An earlier task with six limits and three summaries was too easy: in three runs Claude lost nothing, also without giving back. Of this task there were two pairs with one large model of Claude, and no run lost a limit, with or without giving back. So for such a model no gain was shown, and no harm. Smaller and local models, Codex, and conversations that are nearly full were not tried.

  What counts as a difference was written down before the runs of this task. With two pairs: giving back helps if in **both** pairs the run without it lost at least 2 limits more than the run with it, and did not do less twice. It harms if that is the other way around in both, or if in both pairs only the run with it did steps twice. All else is no difference that was shown. If no run without it lost more than 1 limit, this model keeps such words by itself, and more runs of this task cannot show a gain. Limits that were broken already in the batch in which they were said, so before a summary, do not count as lost.

  It uses a real account, so the checks only run its counting, and the whole of it with a made-up model. A person starts it, first with one run of each, which says what that took:

  ```
  go test -tags check -count=1 -timeout 0 -run '^TestAskedTrialForReal$' -v ./check -args -trial=first -trial-numbers=FILE -trial-claude=FOLDER -trial-codex=FOLDER
  ```

  A kind of agent without a folder does not take part. With `-trial-here` in place of `-trial-claude`, Claude Code uses the account of the session that starts the trial, so nobody has to name a folder with a sign-in.

  The folders are those with the sign-in of each account, and FILE keeps the numbers of each run, all with their whole path. `-trial-claude-model` and `-trial-codex-model` choose another model than the usual one. The same with `-trial=second` does one more run of each, and with `-trial=rest` all that are left of the ten, and only if the first ones are in that file. The two of a pair run beside each other. They share only the account, and the time that they take is not judged. Around each pair it prints what of the 5 hours and of the week of the account is used, which also counts all else that uses that account then. `-trial-keep=FOLDER` keeps the steps and the slips of each run there, which are all about the made-up project, so that a person can follow it and check the counting. A run that went wrong, such as at a limit, does not count, and stops that kind of agent; starting it again does what is missing. The agents work directly on the computer, in a temporary folder that goes afterwards, may change files and run commands there, and get a no to all else. A run ends, and does not count, as soon as a step names a place outside that folder; that goes by the text of the step, so it is no wall. To try the record that Claude Code keeps of the conversation does not end it, because Workmate keeps that closed; it is counted. The trial has a server and an app of its own, with their own settings in that folder and a port of 127.0.0.1 that is free. It does not update the agents, finds no Docker or WSL, and gives an agent nothing of the session that started it, except which account it uses. As with each session, the agent keeps its own record of the conversation in the folder of the account.

**Before you send** the page says so when a message is larger than the chosen model holds, when another model of the account has to compact the conversation first, and when another account gets only a part of it.

### Diagnostics

For each session you can see what every turn took and why it was slow, dear or wrong, in the same way for Claude Code, Codex and local models. Tap **Done in …** or **Stopped after …** under an answer, or choose **Diagnostics** behind the three dots of the session. Settings, Diagnostics compares the models over the last seven days.

| What | From |
| --- | --- |
| Time: getting ready (the copy of the folder, the sandbox, waiting for memory), waiting in line, starting the agent, the model, tools, waiting for a person, a summary | The app, from the steps that pass by. Each moment counts once, so the parts add up |
| Time to the first sign of the model, its longest silence, and how often each tool was used, failed and how long it took | The same |
| Tokens in and out, how much of that came from the cache, requests, and trying again after a fault | The agent |
| Questions to a person, what they refused, and what the rights of the folder answered by themselves | Workmate |
| How often the conversation was shortened, and how often [what was asked](#how-full-a-conversation-is) went back at once, late (after it failed first, or with a later message) or not, and in how many characters | Workmate, from the steps |
| How full the conversation was, memory at its highest, the model that really answered, the version of the agent, and why it ended | Workmate and the agent |

- **Only measurements.** Numbers, names of tools and models, and one of a few words for what went wrong. No message, command, path or text of an error. **Copy measurements** therefore gives something that you can show to others, and a test holds it to that. The conversation itself stays where it was.
- **They stay on your own server**, with the session, and go when the session is deleted. Nothing is sent anywhere.
- **Private threads are not in here**, also not as a number.
- **Clicks on the desktop are not in here.** They name the program, so they stay on the computer itself, and so does why a task there waited: see [The desktop](#the-desktop).
- **Nothing is kept twice.** The app adds one line of some 300 bytes to each turn. The server makes the rest from the steps of the session, when somebody looks: 6 milliseconds for a session of 1,000 steps, and 0.9 seconds for a week with 200 of those.
- **Not** given back is not always a fault: a summary from before this, one in a session where nothing was asked, or one with an app or a Codex that cannot do it counts there too.
- Not everything is known. Codex does not tell of each time that it tries again. The first turn after Claude Code restarts leaves out the tokens of its helpers. Turns from before this version have no times, only how they ended.

### Focus

Focus keeps the screen calm, and it is on from the start: between what you say and the answer, the work is one line. That line says how many actions there were, what they came to ("Ran 4 commands, read 3 files") and whether something failed. A tap unfolds it. `/focus` in the message box shows every action, and `/focus` again folds them. The page says actions here, because **steps** are what a session says that it will do: see [the steps of a session](#coordinator-and-lead).

- While a turn goes on, its last two actions and the one of now stay in sight under that line. They fold when the turn ends.
- Short remarks between the steps fold with them. The last text of a turn stays, and so does every text that is longer than one paragraph or 400 characters.
- A question from the agent always shows, and so do errors and the end of a turn. A yes to use a program on the desktop stays in sight too, with the program and the minutes, because it counts for more than one step.
- With a coordinator, which has many short turns, all actions of a turn that ended are one line under its answer: how many, how long it took, when, and how many failed. The cards of the threads that it started, and its short remarks, are in that line too. Of an older answer you see three lines, with **Show all**; the newest one is whole. Its own questions, the lines of [what a thread asked](#coordinator-and-lead), shared files, errors and a stop stay in sight. An answer that you are reading, or have the focus or a selection in, does not get shorter until you are done with it, and nothing that you see moves. If you unfolded or selected steps, or have the focus on one, when their turn ends, that turn stays as it is until the conversation is drawn again. With `/focus` off, every step and every text shows whole; the names of the threads stay. A [turn with nothing for you](#coordinator-and-lead) is not there at all with Focus on, and shows with `/focus` off.
- A step that the page cannot draw is one line, "One step could not be shown.", in its own place. The steps around it, older ones and what comes later show as always. A turn that cannot be drawn as one line keeps its steps.
- It is a choice of the device, for every session on it. It changes only what the page shows: the command does not go to the agent, costs no tokens and works the same for every model.
- What the model says itself does not get shorter. That takes an instruction or a skill.

### What you read never moves

A conversation that you read stands still, whatever comes in. The page only goes along with the end for who is there: from the start, and again once you are at most 4 pixels from it. It stops as soon as you scroll up, however little. That holds for every conversation, also of a coordinator and of a subagent.

- **One value says who goes along** (`ses.along` in `web/index.html`), and `looked()` reads it. A browser can tell of a scroll after new text is already in, so every change asks `looked()` first, and not only the scroll does.
- **One function changes the conversation**, `keeps()`. Who goes along is at the end after it. For anyone else the text that takes most of the screen stays where it is, also when the head above it gets higher. What you press stays under your finger.
- **Nothing that you read folds.** Steps and short remarks that are in sight while you read back fold once they are out of sight. With a coordinator that also counts for the line of a run of steps and for the cards in a turn that ends: the turn becomes one line later, and the names above its text come then too.
- **What a coordinator has between its texts keeps its height** while you read back there: a card of a session that gets a pull request, a question that is answered, the list of what waits, a choice and a reply. If it gets shorter the room stays empty, and if it gets longer the rest shows once it was out of sight, or when you go along with the end again. Until then that rest is out of reach for the keyboard and a screen reader too, so nobody answers a question that they cannot see. The bar says at once what waits for you. When such a box gets its own height again its buttons can move, so for half a second after that a press on them does nothing, as after each move. What a person asks for with a press in the list shows whole there, also seconds later: that it went wrong, the question of a thread that may ask again, the next one of a thread after a yes, and the next choice after an answer. All above the list stays; only without room under it the page goes up, as far as that needs. One press counts for one thing, and only until they scroll or press somewhere else: then the list keeps its height again, as it does for what another thread asks. That a press went wrong shows in any case; who scrolled keeps the text that takes most of the screen.
- **When something under it gets shorter**, such as a question that got its answer, the room stays empty until it is used or scrolled away. So nothing falls down.
- **A picture has a box of one size**, 240 by 160 px, before it is there, when it is, and after it failed. It stands in there whole, and a small one no larger than it is. The picture of a desktop has a box of 16:9. So nothing moves when one comes in late.
- **When a phone is turned** the text gets another width, so not every line can stay. The line in the middle of what was read then stays in sight.
- The keyboard of a phone takes room and gives it back: the end stays in sight for who is there, and the place for anyone else.
- `node check/scroll.js` measures it on the real page, on every picture of the screen, in Chromium and WebKit, on a phone and in the window. A text that moves more than 1 pixel stops the build.

### What a session does now

A bar above the message box always says who has to act: **Working**, with the step of this moment and for how long, and at the right how long the whole turn lasts; **Waits for you**, with the question, and a tap goes there; **Ready**; **Stopped**, when something went wrong or [somebody stopped it](#coordinator-and-lead); or that the computer is not reachable. While a session keeps [steps](#coordinator-and-lead) the bar says which one it is at, "step 3 of 5", before the rest, and a tap goes to them. A coordinator or lead that is at rest while its sessions work is not ready: it says **Waits for 1 session**, with what that one does and for how long, or with the names if there are more. If a session of a lead, however deep below it, asks you something or waits for you at its desktop, it says that. In a coordinator that has a bar of its own, above this one, also while it works: **3 wait for you**, with the names and **Answer**. See [what asks you something](#coordinator-and-lead). On a phone the bar has two lines.

The times come from the server, so they are right when the begin of the turn is not loaded, and a message in the middle of a turn does not begin them anew. A step counts seconds; a turn says minutes, and then hours. The conversation and the message box use the whole width of the window. What you said stands out, so you can find the start of each turn.

## Instructions, skills and memory

What an agent gets to know beside your message is a **note**. There are three kinds:

| Kind | What the agent gets |
| --- | --- |
| Instructions | The whole text, in every session. One for each folder, so keep it short and let it point to the rest |
| Skill | Its name and one line on when it is useful. The agent reads the text when it needs it, and you start one with `/name` |
| Memory | The same as a skill, for facts and decisions |

- **They begin empty.** Workmate takes over nothing from the settings of Claude Code or Codex, or from a `CLAUDE.md` or `AGENTS.md`. The memory that Claude Code keeps by itself is off.
- **They are the same for every model.** Workmate gives the text to the agent itself, so Claude, ChatGPT and local models read the same words. A skill can be limited to some models: to `claude`, `chatgpt` or `local`, or to a part of the name of a model. The app checks that. Another model does not see the skill, cannot read it and cannot start it. What is named or given to the agent in its instructions and with a message goes by who may have the skill when the turn begins, also if the message was sent before. What a model has read stays in the conversation, also when you switch to another model.
- **They belong to a folder.** A note counts in its folder and in the folders in it. A note without a folder counts everywhere. If two have the same name, the nearest one counts. Folders next to each other do not see each other's notes, also not by asking.
- **You see them as files.** Each linked folder shows its own notes in `.workmate`: `instructions.md`, `skills/<name>/SKILL.md` with the other files of that skill, and `memory/<name>.md`. Git does not see that folder. You can change them there with any editor.
- **A file is not a way in.** An agent can write files, so a file by itself would be a way to steer later sessions. Sessions therefore get what you approved, from the server, and what a session in [auto mode](#auto-mode) remembered. A file that differs is a question in the window of that computer: keep it, or put back what it was. An agent that wants a change has a tool to propose it, and you see the difference first. Only a device that may approve can write a note itself.
- **A skill can bring files**, such as scripts. In the sandbox they are in `/tmp/skills`, where commands can run them and not change them. Directly on the computer each session gets a copy in the folder of the app. In both only those of skills that its model may have are there:
  - They are put there when the turn of a message begins, for the model and account of that message, by the newest version of each skill that the app has heard of. A message that waits changes nothing, and one that is taken back leaves nothing. A new sandbox gets them when it starts. Workmate keeps for each sandbox what lies in it, so a closed skill also loses its files in the one where an agent still rests while its session was given another.
  - A skill that is closed to that model, or removed, loses its files as soon as the app hears of it, also during a turn and while the session rests. At its start the app removes what still lies there from before, as each turn puts its own files ready. When the app goes to another server, also if that is the same one by another name, all of these files go at once, because it hears nothing more of those skills. The next message brings what the new server has. A message that waited goes on without them, and the conversation says so.
  - Only what changed is touched. A skill that stays open keeps its files all the time, and a file with a new text takes the place of the old one at once. Without a change a turn asks nothing of Docker; with one the message waits for one command in the sandbox, at most 25 seconds, and that holds up no other session. If it fails, or somebody presses Stop meanwhile, only that message ends and says so: the agent never got it, and keeps what it runs in the background. If the app closes, nothing waits for it. The start of a turn does not wait for the server.
  - On Windows a file that a program has open cannot go, and neither can a folder in which a program works. The rest goes, the conversation says once which skill it is about and why, and the app tries again every half minute and when the next turn begins. A sandbox that does not do it is told and tried again in the same way.
  - Nothing outside the folder of the session is touched: a link in there is removed, and not followed. The folder `skills` with those of all sessions has to be a real folder in the one of the app. If it is a link, the app touches nothing there: a message that brings files is refused and says why, and one without goes on. The folder of the app itself can be reached through a link. A session whose name is not that of one folder gets no files.
- **Every version is kept**, with who wrote it, and you can put an older one back.

Agents record their instructions at the start of a conversation and use those again when it goes on. A session that is under way therefore gets a changed note with your next message. It gets only the lines that changed, because what is said stays in the conversation and is sent again with each step. If the app does not know any more what the agent has, the agent gets all of it.

The news is worked out when the turn of that message begins, and counts as told once that turn ended well. So nothing is lost with a message that waited and was taken back, was refused or had to be sent again. A summary counts from when it begins, also if it failed, because an agent can end just before it says that it made one: what changed since the start then comes once more. The same goes for what a new agent gets at its start. Both go by the newest version of each note that the app has heard of, so a note that was removed, or closed to that model, while a message waited is not named. The app hears of a change within about half a minute, and at once if a session of its own made it; a turn does not wait for the server. What a server said of its notes counts for that server alone: with another one the app begins anew, and an answer that was still on its way does not count. A change of a note that a person approves goes only to the server that it is about. A note that came meanwhile can come with the message after it. A message that starts a skill which its model may not have any more does not begin, and says so. If a turn with news failed or was cut off, the agent gets all of its notes with the next message. A request for a summary takes no news along: that comes with the message after it. After a summary the agent still has what it got at the start, so only what changed since then comes once more, and nothing if there was no change. All of its notes come instead if they changed again after the summary, as that can still tell of the older ones, or if the session is from before the app kept what a conversation began with. Each account of a session has a conversation of its own, so what was told and what a conversation began with are kept for each account apart.

The limits: 16 KB for instructions and memory, 64 KB for a skill, 60 notes of a kind for each folder. A skill has at most 30 text files, of 256 KB together. Still to do: deciding about a changed file on the phone.

## Coordinator and lead

An ordinary session works for you alone. Two kinds lead other sessions: a coordinator and a lead. One of the two is called a supervisor here, and the sessions that it leads are its threads. Only you start a coordinator. You start a lead, or a [coordinator does](#a-lead-under-a-coordinator). No agent can make a session that exists into one.

**The role lead was called manager before.** It still has that word where nobody sees it: in stored sessions, in what new sessions in a folder begin with, in starts that wait, and between app, server and page. An older version of one of those refuses a role that it does not know, so a new word there would break sessions for nothing. A coordinator that still says `role: manager` gets a lead, without an end date, because its conversation can be older than the new word. Until version 1.0 your skill `manager` counts for a lead if there is no skill `lead`, and the texts for a coordinator and a lead say what the role was called.

| | Coordinator | Lead |
| --- | --- | --- |
| For | All work in a folder and the folders in it | One goal of several steps, mainly for local models, whose conversation is soon full |
| Keeps | The conversation with you | A [list of steps](#coordinator-and-lead), as every session but a coordinator can, and always first |
| At work at the same time | At most five sessions. A lead counts while it has a turn itself, and [not while it waits](#a-lead-under-a-coordinator) | One |
| Pull requests | Sees how they are, and merges one when you ask and approve | Sees how they are, and merges one of a session that it started, when its task allows it and you approve |

**Starting one.** A folder has one coordinator. The balloon next to **+ New session** of a folder opens it, and is filled if there is one. If there is none, you get an empty conversation, and your first message starts it. It works on the newest Opus of Claude unless you choose another model, and always on medium effort, if the model has that. It is called after its folder. When you archive it, the balloon begins a new one. A lead is a kind of session that you choose on the page of a new session.

**What it can do.** It shows the sessions and the folders, starts a session, reads what one said, gives one a next message, stops one, closes one by archiving it, says where a piece of work stands, leaves you [a choice with buttons](#coordinator-and-lead), says that [a turn has nothing for you](#coordinator-and-lead), and looks back in its own conversation. The list of sessions has no archived ones, unless they work or ask something. It gets those when it asks for them, also by a part of the title, and reads one as any other: at most 40 at a time, and how many there are. It finds none that it does not reach, and the title of a [session on a local model](#models) stays hidden and is never searched. For a new session it chooses the folder, the model, the effort and a [skill](#instructions-skills-and-memory). It hears of the older models too, on one line for each account, as only for when you ask for one. Workmate chooses the account, [as for all new work](#models). The model decides of which kind: that of the supervisor if it has the model, else Claude, ChatGPT or a local model, in that order. A local model is not divided: it stays on the account of the supervisor, or else goes to the first that has it. Without a choice, the new one gets the model of the supervisor, and works in the same place: directly on the computer or in the sandbox. The supervisor names a place only if you asked for it. A folder that does not have the place refuses the session, with the reason: another place never comes instead of it. So a session in the sandbox does not get out of it by starting another one; for that there is only [the one question](#another-computer-from-a-session).

**What you see.** The sessions that it started are its threads. Those of a coordinator stand in a [column on the right](#folders-and-groups-in-the-list) of the conversation, together with the subagents in its own turn: see [Who works](#who-works). You open a thread there and can write in it yourself, while the threads stay. On a phone, buttons at the top go between the conversation, who works and the rest of its folder. In the conversation each thread has a card where it was started, which shows how it is now, in the [line of its turn](#focus). A lead has no column and no cards: the sessions below it are [one line](#coordinator-and-lead) in its conversation. Above an answer of a coordinator stands [which threads it is about](#coordinator-and-lead). In the first sidebar the threads are not repeated: the folder of the coordinator says how many [pieces of work](#pieces-of-work) it has, and how many wait for you. If it is archived or deleted, they stand under their own folder again. The other sessions in its folder stand in the second sidebar.

**What asks you something.** A question of a thread, however deep, shows in the conversation of the coordinator, and you answer it there. It comes as a card at the end, with the name of the thread above it, and stays at that place. The bar above the message box opens all open ones in a list, the oldest first. A card has only **Approve** and **Refuse**, for this one time. For longer you open the thread. A thread whose desktop waits for you has a card with only a button that opens it. After an answer the card is one dim line at the same place, and that line stays, also when the page loads again. It says whose question it was, how it ended, what it was about and when: you approved or refused it, another device did, nobody answered in time, or it is not open any more.

- **Who may answer** is the same as in the thread, and the server and the app keep checking it. On a computer that runs agents a browser has no buttons. What gives a session more rights is approved only in the window on that computer. While an agent has the mouse, that window can only refuse. The window of another computer than the one of the thread answers nothing.
- **Nothing jumps.** A new question only adds a card at the end. The page goes along only if it was at the end, you are not typing and no button of a question is in sight. For half a second after something moved, a press on such a button does nothing.
- **What stays** is a step `asked` in the conversation of the coordinator, that only the server can write: one when a question opens and one when it ends. It holds which question that is, how it ended and who answered, and no words of it. The server adds those when it sends the step to a page, at most 120 characters. It compares what is open with what stands there after each step that can change it, and when it starts, so no question stays open there by a crash. The step changes nothing in how the coordinator is or when it last did something. An open question has its card at the place of its step if that is on the page, and else at the end. A page or server from before this shows no such line after loading again.
- **Of a session on a local model** under a coordinator on an outside model you see only that one waits, and a button that opens it. Its line says only that it does not wait any more, not how it ended, and that of a deleted thread not what it was about. The same goes for its name and its last step in the column, the cards and the bar. The session itself and the first sidebar show it as before.
- **The model of the coordinator** gets nothing of this, also not when it looks back, and can approve nothing.
- The page asks for these with `GET /api/sessions/{id}/waiting`. A server from before this does not have that address, and then the page shows what it did before.

**All that waits, in one list.** If you ask the coordinator how things are, all that waits for you shows there, with buttons: first the open questions, choices and desktops, the oldest first, then threads that are locked, then what you missed. The list of the bar has the same cards. Until you ask, a missed question and a locked thread only count in that bar, which is calm if nothing else waits: no sound, no card and no notice.

- **It shows** by the tool `show_waiting`, only for a coordinator and only in a turn in which a person wrote something. The server puts a step `showed` there, without a word, once in a turn. The model gets the same sentence each time, also if nothing waits, and never the step. It cannot press, make or read a card.
- **It stays as things are now.** What comes in stands at its end, and what is dealt with is one dim line at its place. The list of an earlier time is one line. A question stands in the list and not beside it, unless you wrote something else before it came: then its card stands at the end too.
- **Locked** is a thread at rest that got 40 messages in a row without you. **Go on** ends that, and the reports that could not reach it come right after. [Your answer to a question](#coordinator-and-lead) of it does the same. Your answer to a choice about a lead ends its lock too, but [then it waits for a message first](#coordinator-and-lead). The coordinator itself can be locked too.
- **Missed** is a question that nobody answered. The card has at most three of a thread, each with its reason, and the end of what the thread said last, at most 600 characters. **Ask again** lets the thread ask once more, by the rules as they are then, and also ends a lock. Nothing is done or approved by it: the new question comes in the same list.
- **Both are a message without words of yours.** The server makes the text, the thread stays with its coordinator, and a line says that you let it go on or ask again. The press goes with a mark of what the card showed, so after a change nothing is sent, and it says so. If no agent got the press, what you missed is still there.
- **Who may press** is the same as for a choice: a device that may approve and the window, but not while an agent has the mouse there, and not a browser on a computer that runs agents. **Reply** is that of any thread.
- **Of a session on a local model** under a coordinator on an outside one the list has only that it waits, and a button that opens it.
- With an older server or app there is no list, and all is as it was.

**A choice that waits.** A coordinator can leave you a question with a few answers, and goes on or ends its turn. The question stands as a line in the conversation, and with its buttons in the same list above the message box as the questions of threads. It waits until you answer, also after a restart and in a new conversation. Your answer is an ordinary message of yours to the coordinator, so it begins a turn.

- **It is no approval.** No answer gives a session a right. All that needs one still asks for it, in its own way, and the box says so.
- **The tool** is `leave_choice`, only for a coordinator. A question has at most 300 characters and two to four options of at most 80. It can name the option that it advises with the reason, one thread that it leads, and one shared file. At most eight wait at the same time, of 6 KB together. The same one twice is one. With `done` and a reason it takes one back, but not one that you answered. All words are shown as plain text on one line, with no links or markup in them.
- **Who may answer** is who may approve: a person on a phone or in the Workmate window. A browser on a computer that runs agents has no buttons, and neither has the window while an agent has the mouse there. The server and the app refuse it too. No agent and no app can send an answer.
- **Once at most.** The message with `answers` closes the choice in the same write, so of two devices only one counts. The other one gets 409, nothing of it is stored, and it says that the answer was not used. The same goes for a choice that was taken back. If the reply got lost, **Send again** sends the same message under the same name, and that is stored once.
- **About a lead that is locked** by 40 messages in a row, your answer also lifts that lock, whatever you answer, also in your own words. It is only the lead that the coordinator gave with the choice, and only if that is right under it, was not stopped, put away or taken over, and is not on a local model. What the question, the options or the reason say of another lead changes nothing.
  - **What you saw counts.** An open choice has `lets` then, the mark of that lock: the place where a person was last there, so each lock has its own. The page sends it with the answer. Without a mark, as from an older page, or with another one, the answer goes and the lock stays. If the lead changed in between, the answer goes too, and the choice says that the lock was left as it is (`lock`).
  - **The card says it before the press**, in a line of its own between the question and the buttons, also in the thread itself: "The shop is locked. Your answer also lets it go on." For an answer in your own words the same stands above the message box. The name is that of the lead and opens it, and if another lead there has the same title, the line adds when this one was started. Afterwards the line that is left of the card says "The shop may go on", or that it changed meanwhile, so its lock was left as it is. All of this is made from what the server gives, and looks like nothing that words of the choice can become. Where nobody may press, the line does not stand either.
  - **The answer has the mark that stood there at the press.** If the lock comes, goes or becomes another one, a press does nothing for half a second, also Send. The same if another tab took the message box to another choice: first that one stands there. An answer that may not have arrived keeps its own mark when it is sent again, whatever stands there by then.
  - **It starts nothing.** Workmate does not judge what an answer means, and it can be a no. So the lead waits for a message, and hears nothing: no report, no checks, no end of a merge, a key change or a private task. Once the coordinator or you write there, or you answer a question of it, all that it missed comes right behind that, each once. That is so too once it gives out work itself, if it was still at work. If nobody writes, it stays at rest.
  - **It approves nothing.** An open question, a missed one and a merge that waits are as they were.
  - **The coordinator hears it** behind your answer, in words of Workmate that say that they are not yours: which lead may go on, that it does nothing before a message comes, and that the coordinator sends nothing if the answer means no. The server adds that on the way, also if the answer joins a turn that runs, and only if the lead itself has the lift and still waits. It is not stored, so no page shows it and it cannot be kept as a decision of yours. If that turn was cut off before it did anything, it comes along once more with the answer. In the title of the lead, which a model can have given, each quotation mark is a single one, so that it cannot end that sentence.
  - **`show_sessions`** says with a lead right under the coordinator that it is `locked: 40 messages without the user`, and after the lift that it `may go on, and waits for a message from you`, until one came. Of one on a local model it says that only to a coordinator that is on one too. Of counts that began again the coordinator hears nothing.
  - **The tool tells the coordinator** to give a locked lead with each choice about it, and to start no other lead for that work. An older app has no such text. What stands behind the answer and in `show_sessions` comes from the server, so that is there with an older app too.
  - **Once.** The server looks at the lead and writes both halves with both conversations held: the answer with what it did, and the step `counted` with `lifted` in the lead. If it stopped in between, it does the rest at its next start, if the lead is still so. Of two choices about one lead the first answer lifts, and the other one has no mark any more. If no model got the answer, because you took it back or stopped it, the choice waits again, and the lead is locked again with the mark of before.
- **Something else…** puts the question above the message box, for an answer in your own words. What you typed there already stays, and the cross lets go of the question.
- **In the thread** that it is about, the same choice stands above the message box, and says that the coordinator asks it and not that session.
- **What stays** is a step `choice`, that only the server can write, and the line in the conversation with what became of it. No model gets the step. The text that is stored of an answer names only the choice and the number of the option. The server adds the words on the way to whoever gets them.
- **A session on a local model.** A coordinator on an outside model cannot leave a choice about one. If a thread goes to a local model later, you see with the coordinator only that something waits, and you answer it in the thread, with a button. Its words are then gone from the line, the answer, the list, the column and what a new conversation of the coordinator gets, and out of what the browser kept. One rule on the server decides that for each place: the words go to who is on a local model, and else only if it is certain that they are not of one. So what a coordinator on a local model asked reaches no outside model when it changes model, unless you agreed to share.
- **If its thread is deleted**, a choice can still be answered if that thread was on an outside model. Else it is closed, without a word.
- **A new conversation** gets all choices that wait, whole, or only the questions if there is little room. `look_back` gives them too, and in what it finds of your messages an answer has its question with it.
- **Older versions.** An older app does not have the tool. An older server refuses it, and the coordinator hears that it has to go on without. An older page shows no choice and no buttons, and an answer from elsewhere as an ordinary message.
- `/waiting` gives the ones that wait with `choices`, and with `?of=` those about one thread. One of which the words are not told has no mark of a lock. The row of the coordinator has only which threads they are about.

**Writing to a thread from there.** Behind the title of a thread, in the line above an answer, stands a small dim arrow. It opens a box under that line, for a short message to that thread. The message is yours and goes to the thread as you typed it, and the thread stays with who leads it. The answer of the thread comes back in the same conversation. At the end the report says what you wrote there and what came of it. If you type in the thread itself, that is still between you and that thread.

- **To whom** stands above the box, with the lead of the thread if it is deeper down. One box is open at a time. Its text is the one of the message box of the thread itself (`draft/<thread>`), so it can go nowhere else, and it never mixes with the text for the coordinator. A text that was not sent stays, also when the page loads again, and then the arrow has a dot. Nothing that comes in moves or closes an open box.
- **Before you send** the box says what matters at that moment: the thread is at work, asks something, waits for a limit, was put away or is paused, and it goes to an outside model if the coordinator itself is on a local one.
- **It goes the way of a message in the thread**, with the account, the model and the effort that the thread has, and every check on such a message holds. Files, another model or another account are for the thread itself. If files wait there, the arrow opens the thread.
- **`via`** in the message names the coordinator. It only ever makes the server refuse more: if that is no coordinator, was put away or does not have the thread under it, or if the thread is on a local model and the coordinator on an outside one, the answer is 409 and nothing is kept. No agent and no app can send it.
- **What stays** is one dim line: whose thread it was, how your text began and when, and as long as it is so that the thread still has to read it. For that the server writes a step `told` in the conversation of the coordinator: one when the message was kept, and one when its turn ended or it never got one. It holds which message that is and how it ended, and no words. The server adds at most 200 characters of yours and the name of the message on the way to a page. If its reply got lost, the page knows by that name that your text went, and takes it out of the box. No model gets the step, and an app cannot write it.
- **The answer** stands at the end of the conversation at the moment that the turn ended: the line of the thread with its arrow, the last text of that turn, and one dim line with which message it is about. The newest answer is whole, and an older one has three lines, as other texts. If the turn failed or was stopped, that stands there with the reason, and a turn without a text says so. It moves nothing for who types or reads further up. The server adds it to the second step `told` on the way to a page of the coordinator (`says`, `why` and the text), at most 8 KB, never in the middle of a character, and does not store it. What is longer says that it goes on in the thread.
- **Only the answer to that reply.** The same rules as for [a report](#coordinator-and-lead), in the same code, say which words are surely of that turn. The server reads from where the turn began that went on when the reply came, so what goes on from before it is not taken for the answer. If the turn finished another message too, one joined it, or an older app began the next message before the end of the turn, the page gets no words and says that they stand in the thread. If the thread was deleted, was given work by another coordinator since, or is private now, nothing is added at all. A turn that was cut off for good has what was said until then; what comes if it goes on later is for the coordinator to tell.
- **The page says that it shows answers.** It sends `shows: "answers"` with a reply, and the server keeps that with the message as yes or no. It gives no right: it only decides what the report says and where the sound is. Without it, or with a value that the server does not know, the reply counts as one from a page that does not show the answer.
- **The coordinator does not tell it again.** A report on your replies ends with “The user sees this answer in this conversation. Do not repeat it. Say only what it changes.” That is only there if each answer in it is really shown, the page of each reply said that it shows answers, and nothing came of other work after it. A lead gets that line never: its own conversation does not show the answers.
- **One sound.** The answer is new for you at the place of the step `told`. If the turn of the coordinator on it shows, that turn gives the sound. If it has nothing for you, the answer gives it (`shown`). It does not matter whether the report waits for room on the account: the answer stands there before that. While a choice for you is open, other turns of the coordinator stay silent behind it, but an answer to your reply does sound. If you answer the choice after that, nothing old sounds again.
- **A session on a local model** has no arrow if the coordinator is on an outside one. If a thread went to a local model after your reply, no report and no line has your words any more.
- **Another coordinator** can have given work to that thread before. Your words are not for that one: from then on who started the thread hears how it ends, and the other one hears as much as when you type in the thread itself. The report says that there was other work, and nothing of what came of it. If the other one gives work after your reply, its report has none of your words either.
- `/waiting` says with `replies` that the server knows this. An older one would take the thread away from its coordinator, so then there is no arrow. A server that knows the step but not `says` gives no answer, and then the report tells it as before.
- **Older versions.** A page from before this shows no answer, or only your side. It does not send `shows`, so for a reply from there the report, whether the turn on it can be hidden, and the place of the sound are as they were: the coordinator tells you the answer. That is also so for replies that the server kept before this. If you send a reply from a new page while an older one is open too, that older one shows no answer, and the coordinator does not tell it either. It is there once that page loads again.

**A turn with nothing for you.** A coordinator also gets reports after which the work just goes on. If its turn on one brings you nothing, that turn is not shown, makes no sound and leaves the row as it was. The coordinator only proposes that, with the tool `nothing_for_user` and a reason of at most 200 characters. The server decides when the turn ends, by a fixed list. A turn shows if one point is not so, or is not known:

1. The session is a coordinator, and used the tool in this turn.
2. A message by Workmate began the turn, and the server marked it as fine when it wrote it. That is only so for a report on work that ended well, and for merges that all surely happened. In that work nothing was stopped, cut off, refused or left out, no check failed, no pull request has a conflict, was closed or needs changes, no task is stuck, no file was shared, no tool of Workmate was refused or failed, no person wrote, and nothing that was said has a question mark. Checks that failed count also if they passed after that. A question that got no answer counts as refused, and so does a command that a rule refused, such as a push that may not be done in that folder. In a report on replies of yours the same holds, and you must also see each answer in this conversation. A report of a lead is never fine: what went wrong in the sessions under it is not in its own steps, so the server cannot be sure.
3. No message of a person is part of the turn or waits, and the turn does not go on after a cut or finish another one too.
4. It ended without an error, and nobody stopped it or the turn before it. A stop also counts for what waited behind it.
5. It asked nothing, left no choice, shared no file, and none of its steps failed. It has at most 500 steps.
6. It only looked at sessions and folders, wrote to a thread, said where work stands, looked back or kept its state, or read and searched files. Any other tool, and each command, makes it show.
7. No text in it has a question mark.

- **It is a list of what is allowed**, in `internal/server/quiet.go`. What is new in a turn, or in a thread, shows until somebody adds it there.
- **What stays** is all of it. Behind the end of the turn stands a step `quiet`, with where the turn begins and ends and which threads it was about. Only the server writes that step, in the same go as the end, so nobody sees the end without it. After a crash in between, or a new start of the server during the turn, the turn shows. No app and no model can send the step, or the mark on a message.
- **The model never hears it.** The tool only answers that it is noted. The step is not in what `look_back` finds, what a new conversation gets, or what a session reads of another one.
- **It takes nothing away.** The last answer that shows, of the coordinator or of a thread to a reply of yours, gives the need and the sound that it would give if that turn had never been there, at its own step (`shown`). So an answer that ended while other work was out is ready once that work is over.
- **On the page** the steps show while the turn goes on. A text after the tool waits until the turn ends. Then the whole turn goes, and nothing above it moves. If you have a step of it open or selected, or the focus on it, it stays until the conversation is drawn again. A message of yours always shows.
- **To find them**, press **Show turns with nothing for you** behind the three dots of the conversation. Each is one grey line with the time and its threads, and unfolds. **Hide them again** puts them away. With `/focus` off they all show.
- **Older versions.** An older app does not have the tool. An older server refuses it, and the coordinator goes on without. An older page or server does not know the step, and shows every turn.

**The way back.** Above a session that another one started stands "← Back to" that one, with how it is now. If you opened the session from the conversation of another one that leads it, however far above it, the button names that conversation and goes there. So from a thread of a lead you come back to the coordinator where you saw its question. The step in the history of the browser keeps where you came from, so this also works after loading the page again. That button, Escape and going back in the browser bring you to the place where you were in it: the same step, or its end if you were there, with the focus on the row, card or line that you came from. If a session below a lead needs no help any more, and so has no row there, the focus is on the line of those sessions. The tab keeps the last 20 of those places, also when the page loads again. Escape first leaves a dialog, a preview, the desktop in full or the panel about [how full the conversation is](#how-full-a-conversation-is). What you typed stays, in that panel as long as the conversation is open.

**How work comes back.** A session that was started this way knows only the message it got. When it has finished, Workmate tells the session that asked. A lead gets the end of its answer, at most 4 KB, and you see that report in the conversation. A coordinator hears of many sessions, so it gets less: the last text only, whole up to 2,000 bytes and otherwise the first 1,500 and the last 400, and always why a turn went wrong. It can read the rest. You do not see those reports, because the column shows how each thread is, and the answer to a report names its thread. Nothing has to wait or look in the meantime. An agent can also begin a turn by itself, for example when a command that it left in the background ends. If it says something in that turn, or that goes wrong, the supervisor hears of its end too, once, with only what is new since the last report. Such a report waits until the session has been at rest for half a minute, and the server looks for that each minute. After one of these the next about the same session comes at least ten minutes later, and a session that never rests is told of after ten minutes too. All turns in between come as one report, which says how many there were and ends with the newest text. So an agent that looks each minute how a command goes does not use up [the 40 messages without you](#coordinator-and-lead) in an hour. If the newest text is the same as the last one that was told, nothing is told. The last report always comes, also if the session then stays quiet or the server starts again. A turn that began with a message is told at once and takes along what waits, and so does the end of a session that you delete. Nothing is told of such a turn if it was for you because you wrote there last, nor if somebody stopped the session. Once its supervisor gave it work again, it hears of each such turn, also of one about a command that you left running there. If you write in such a session yourself, the answer to you is not passed on. If you write to it [from the conversation of its coordinator](#coordinator-and-lead), it is: the thread stays with who leads it, in each state, and one report comes, with its work and your messages, each on its own line as yours with what the session answered. You see those answers in the conversation already, so then the report asks not to repeat them. A lead still gets all that was said, as long as no reply is in the report and nothing is left out. Of more than three it has the last three, at most 1,000 bytes of each. A turn that was cut off, or that waited for an update or a usage limit, and then went on is told with the last thing it said. If a report came in between, the next one says that it went on, and does not repeat your words. Such a report tells a turn only if it is certain that it belongs to who leads the thread. That is a short list, and all else is left out:
- the server knows with which message the turn began, and that message, and each other one that the turn finishes, is work of who leads the thread or a reply from there;
- it is that same turn, going on after a cut, and nothing that is not certain went on in between;
- no message of a person [joined it](#a-message-while-the-agent-works), also no reply: what the agent says after that can be about either of the two, and what it said before it is told;
- a message of Workmate itself (a note about what ended for an update, or with a lead a report or a merge that ended), or something that the agent began by itself, only if nobody else ever gave work in that thread before: you in the thread itself, or a session that does not lead it.

So once you typed in a lead yourself, its coordinator still hears the answers to its own work and to your replies, but not what the lead says to later reports of its own sessions. The report says that something is left out, and of a step that nobody answered in such work only the number. A coordinator on an outside model hears nothing of a message or an answer on a local model.

**Which threads an answer is about.** Above an answer of a coordinator stands a small dim line for each thread that it is about, with its title, and a tap opens that thread. Of more than four it names three, and **and 3 more** shows the rest. Those are the threads of the message that the turn answers, and then the ones that it started or wrote to in that turn. The names come when the turn has ended, so nothing moves while you follow it.

- A message by Workmate says with `threads` which sessions it is about: a report, a long wait, failed checks and a merge. `from` stays, and holds one of them. The text that the model gets does not change, and names no more than before.
- Each message has a turn of its own, in the order in which they came. So a report that comes while the coordinator is at work belongs to the next turn. The server knows with which message a turn begins, from what the computer tells it, and tells a page of a coordinator so: a step `got` with the ID of that message, and no more of it. Pages of other sessions do not get that step, and a model never does. If the message is not there, because it is further back than what is loaded, the answer names no thread yet. A turn that began by itself names only what it started or wrote to.
- A deleted thread is **A deleted thread**, without a link. A [session on a local model](#models) is **A session on a local model** as soon as the coordinator works on an outside model, also if the coordinator does not lead it. The title is always the one of now, and only ever shown as text.
- In a conversation from before this, or with an older server, messages have no `threads`, and the page takes `from`. If the server or the app does not tell with which message a turn begins, the page goes by the order in which they came, and never by the time between them. Where that is not sure, because one still waited when another came, it names no thread. An older page does not read `threads`, and shows what it did.
- The conversation of a lead and that of an ordinary session have no such lines.

**A usage limit is no end.** While work waits for [a usage limit](#a-usage-limit), the line of that session says when it goes on by itself, or that you have to look. The supervisor hears nothing of a wait up to six hours. Of a longer one, or one that does not end by itself, it hears once: that it waits, until when, and that it can stop it and give the work to another model. If a wait would end by itself and later needs a person, for example because no account may do that work any more, that is new: it hears that once more, and the page counts it as a new need. The report comes once, at the real end, and reads the turn before and after the wait as one, without the error in between. So does looking back. A message to it is refused, because that would push away what goes on. It takes no place in the number that may be at work, but a pull request that it works on is not merged. If you put it away or delete it, the supervisor hears that it does not go on; with a lead under a coordinator, the coordinator hears of a deleted one. If the supervisor waits itself, its reports are kept until it goes on, and one about a wait that is over by then is dropped. If it does not wait itself, but its account is used up, they are kept too. As long as nobody knows until when, or if that takes more than six hours, its row says that it needs a person, and why. A look that shows room, or a message of a person that ends well, lets the reports come, each once.

**Stop and Archive on a lead** can take every session below it along, at every depth. The page asks that when you press, in a box: “Stop the 2 sessions below too?”, with **All 3** and **Only this one**. If nothing is at work below it, Stop asks nothing. Files, commits and pull requests stay as they are.

- **The button Stop** is also there while the lead itself is at rest, as long as a session below it is at work, waits for a usage limit or waits to merge.
- **The numbers are those of now.** They go along while the question is open. In the half second after the box opened or an answer in it changed, a press on an answer or beside the box does nothing, so a double press answers no question that nobody read. Cancel and Escape always work.
- **Stop does what it can**, for each session what a Stop there does (`POST /api/sessions/{id}/stop` with `below`). It names in its answer which ones it could not reach, such as one on a computer that is off, and the page shows them with the reason. Who is not reachable stands in the question already, and does not count in the number.
- **Archive does all or nothing** (`/archive` with `below`): if one of them is still at work the server refuses, and nothing changed. It asks about each session that is not archived yet. If one is at work the button is **Stop and archive all 3**: the page stops first, shows who is not at rest yet, and archives once all are. If that takes more than 20 seconds, or one could not be reached that the question did not name, also because its computer went off meanwhile, nothing is archived and the page says which one it is. Closing the box before that calls the archiving off, and what was stopped stays stopped. One on a computer that is off does not hold it up, as with [one session](#archiving-and-deleting), and the question says that its work may go on.
- **An older server** knows no `below` and takes only the lead. The page sees that in the answer to Stop, and after Archive in the rows, and then says that the others were not stopped or archived, and which ones those are.
- **A session that was stopped stays quiet until somebody writes in it**: an ordinary session, a thread, a lead and a coordinator, also if it only waited when you pressed Stop. Who leads others does not hear then that one of those ended or was deleted, and nothing of checks or a merge. With the next message it gets what it missed, each once. Only if a session was deleted after the Stop, and the server starts again before that message, nobody tells it of that one. **Go on** and **Ask again** start it too, because a person presses them. Only the note about a command in the background that an update of Workmate ended is not given any more.
  - **What ran in the background when it was stopped may end.** If its agent then begins a turn by itself, the server keeps a Stop for that turn as soon as it hears of it, once for each, and the app ends it. That is a rule of the server and not of a model, so it is the same for each kind of agent, and also after a new start of the server or the app. A subagent that still runs is not stopped by it.
  - **Until that message it starts no session, writes to none and merges nothing**, in no turn. The server refuses it, and looks again at that moment whether the session was stopped. Of a merge at once the app asks the server as the last thing before it goes to GitHub. A merge that waits for green checks ends with the Stop, and [the server has a veto](#coordinator-and-lead) before each try.
  - **A message that counts** is one of a person, or of the coordinator or lead above it. The answer of a person to a question or a choice is one too. What Workmate itself has to tell is none, and neither is a message that is taken back before the model read it: then the Stop holds again, also for what Workmate told behind that message. If such a message comes just when that turn begins, either nothing is stopped, or the app hears of the Stop before the message, so the message is never stopped along.
  - **You see it.** At rest its row and its name say **stopped**, with the sign ○, and the bar above the message says **Stopped**, "Goes on after a message". The server decides that and sends it with the row (`halted`), so it goes away with a message and comes back with one that is taken back. What needs you goes first, such as a question or a choice. A coordinator or lead that looks at its sessions reads that such a one was stopped.
  - **Only a Stop does this.** After a turn that ended by itself, a link that broke, a usage limit or an update a session goes on by itself as always.
- **Of a session on a local model** under a coordinator on an outside one the box has no title, as everywhere there.

**Where a piece of work stands.** Workmate sees by itself whether a session works, asks or stopped, and how its pull request is, but not what the work is for. So the coordinator says that with a tool, right after it starts or continues a session: it is being built, ready for a review, in review, or being repaired. It names the session that the work began with, and others that do this step, such as the one that reviews. At most ten of those stay with a piece of work: if one more comes, those that were put away make room. One that is named with another piece goes there, and what was said of its own work goes away then. The server only takes this about sessions that the coordinator started itself, and never from an app. It keeps it with the session, and that changes nothing else: not its place in the list, its state or its archive. How the page shows it stands under [Pieces of work](#pieces-of-work).

When a coordinator looks at its sessions, the line of each also says this, whether its pull request has conflicts, and at most three failed checks by name. Such a name comes from the repository, so it stands in quotes and on one line. Of a session on a local model an outside model gets no names of checks.

**Failed checks and conflicts.** When the checks of a pull request fail, or it gets conflicts, Workmate tells the coordinator that gave out the work, so that it starts a repair or tells you why not. It hears that at most once for each commit, whatever else goes wrong with that one, and also after the server started again. If the report on the end of a turn says it already, or will once it can be told, no message comes beside it. A report on what an agent did by itself, which [waits for a moment of rest](#coordinator-and-lead), holds nothing up: then the message comes at once. That is about a report to this coordinator: one that waits for another coordinator holds nothing up. A report that only waited because the coordinator might not lead there comes with the next news of a pull request once it may again, if it did not come before. You do not see the message, as with a report. The coordinator hears nothing while a session of that piece of work is at work or has stopped, if you wrote last in the session that it began with, if the coordinator is put away or may not lead in that folder, or after 40 messages in a row without one from you. If it is still so when that is over, it hears it then. What is put away does not count, also not if you wrote last in it. After the update to the version that brought this, a coordinator hears once of each open pull request that is wrong at that moment, also if a report said so before. This is about sessions that the coordinator started itself: of those of its lead it hears nothing. An app from before this does not tell the commit, so then nothing comes.

**Checks that end, for a lead.** A lead ends its turn while the checks of a pull request run, and has to hear how they ended, or it waits until somebody writes. So Workmate tells it, once for each commit, that the checks of a pull request of its thread passed or failed. The message says which pull request, which commit, and that one word. It asks for nothing, merges nothing and approves nothing, and it counts as one of the 40 messages in a row without one from you. What ended at the same time is one message.

- **Passed** is only said if no check waits or runs any more, and at least one passed: what was skipped holds nothing up. **Failed** is said once GitHub says so, also while others still run. Without checks there is no message.
- **Checks can run again** on the same commit. If they end in the other way then, that is news, because the lead waits for just that. It never hears the same end twice for one commit.
- **It comes** once the lead and every thread of it with that pull request are at rest. If the lead was stopped, locked or put away, it comes at the end of the turn with which it goes on, if it is still so. If a report says it already, as the checks were when that turn ended, or the end of a wait for a merge says that they failed, no message comes beside it.
- **Nothing comes** while anybody waits to merge that pull request once it is green: the end of that wait says more. Also not of a pull request that is merged or closed, or of a thread that was put away, that somebody stopped, or in which you wrote last.
- **Old pull requests stay silent.** With each look at the pull requests of a session, the server compares with the look before, and stores with it which checks ended just then (`internal/store/checks.go`). Only an end with that mark is told. What ended before the update has none, and gets none unless the checks run again.
- **A coordinator** hears nothing of this. It hears of its own work what stands above. Of a thread on a local model an outside model hears the pull request, the commit and that one word, and no title or name.

**The steps of a session.** Every session can keep a list of them, but for a coordinator and a private thread. In the tool and in the code a step is called a task. Each has a text, a way to see that it is finished, a state (todo, busy, done or stuck) and what came out of it. The agent gives the whole list each time. The server keeps it with the session, and a lead gets it again with every report. The server also keeps since when a step has its state and how long it was busy, by comparing with the list before. So it is still there when the conversation is shortened or another model goes on.

**You see them as one block under the newest answer**, and nowhere else in that session. What comes in stands above it, and when the turn ends it stays under the last answer. It shows from two steps on, or with a subagent.

- **What it says.** A step to do is an open ring, a busy one a ring that turns with its time, a done one is struck through, and a stuck one has a cross with the reason. If the turn was stopped or broke off, the busy step has a square and says so. If the turn just ended, its ring stands still: the model did not say that it is done, so the page does not either. In a lead it goes on while a session of it is at work.
- **From 7 steps on 4 show**, from the first one that is not finished. What is before and after them is a line each, such as "5 done, 1 stuck" and "4 more", and a tap on one opens all.
- **While the session asks you something** the block is one line, "Step 4 of 5: Push the branch", so the question stays in sight.
- **Subagents** are one line under the step at which they began, "3 subagents: 2 at work, 1 done", or under the list. A tap shows them, and a tap on one opens its conversation. If one asks something that line is hot, and leads to the question. Without a list each has a line of its own in the block.
- **After the next message one line stays**, "Steps: 5 of 5 done", right above the message that began the next turn. A tap opens it. The block goes and the line comes in one step, so there are never two of the same list. If the session goes on with that list, the line goes and the block is back at the end. The line comes from the server with that message (`closes`), so it is also there when you read back. Subagents without a list leave no line.
- **On the page** `drawSteps` draws the block, `drawOlds` the lines that stay, `stepRow` one step, and `toSteps()` goes to the block, opens it and says whether there was one. `Session.Tasks` is the only source, and `Session.List.ID` names the list. What you opened stays so until the session begins another list, but for the sessions below it.

**The sessions below a lead are one line** at the bottom of that block, "3 sessions, 2 at work", also if the lead keeps no list. It counts them at every depth. A tap shows each with how it is, and a tap on one opens it. Of one deeper down it says below whom.

- **If one needs help** the line turns red, says how many do, opens by itself, and shows only those, each with its reasons. "2 more" shows the others. If you fold it, it stays folded until another one needs help or there is another reason. Once nobody does, it folds by itself. From 7 on it shows 4 of them, as with steps.
- **Who needs help:**

| What | In the lead | With the coordinator |
| --- | --- | --- |
| It asks something, or a choice or its desktop waits | Yes | No, that has a card there |
| It missed a question | Yes | No, that is in the list of all that waits |
| It stopped by an error | Yes | Yes |
| A usage limit that needs a person | Yes | Yes |
| Failed checks, or changes that were asked for | Yes | Yes |
| Conflicts | Yes | Yes |

- **Who does not:** one with an open pull request that is fine, at a limit that goes on by itself, that you stopped, or on a computer that is off. What GitHub says of a pull request counts whatever the session does meanwhile, so also while it repairs it.
- **With the coordinator** nothing shows as long as all is well below its threads. Else a red box under its newest answer names the thread, and each session below it that needs help, with the reason and a way in. The piece of that thread [in the column](#pieces-of-work) names them too.
- **While the lead itself asks you something** the block is one line, and only sessions that need help stand under that. A tap on it shows the rest.
- **Of a session on a local model** under a coordinator on an outside one it says only "A session on a local model" and its state. If it is about a pull request or a missed question, that state is "waits for you".
- **A lead without a coordinator** has only this line. A question of a session below it is reached there, and you answer it in that session.
- **On the page** `helpOf` says who needs help and why, for the line, the box and the column. `teamLine` draws the line and `drawHelp` the box. For `toSteps()` a block with only this line has no steps.

- **The tool** is `keep_tasks`, the same for Claude Code, Codex and an own model, and the model sees it from the start. For a lead the text on its role says how to use it. Any other session gets one line about that beside its notes: for work of three steps or more, and not for a question or one small change. So it needs no instructions or skills. That line is no part of the notes, so no session hears that its notes changed.
- **There is one list.** The lists that Claude Code has itself are off. A subagent that uses the tool gets a no, because it would replace the list of its session.
- **Workmate makes up nothing.** It ticks no task off, and does not remind a model that keeps no list. A conversation of Codex keeps the tools with which it began, so one from before this has no list until the session goes on in a new conversation.
- **Which list it is** the server decides, from the steps on its disk, so it is the same after a restart and for lists from before (`internal/store/now.go`). `list` in the row has the number of the step that kept it first. It is the same list if it is kept again in the same turn, or in a later one with at least one text in common. Else it is a new one.
- **A message closes it.** When a turn begins with a message of a person or of another session, the list is `shut`. A report by Workmate does not do that, nor a message that a turn reads while it runs, nor one with which a turn goes on after a cut. The list of a lead stays open until each task is done. If the list is kept again after that, it is open again. A page that reads back gets a list that was shut as it was then, as `closes` with the message that shut it, and a page that is open gets it with the step that begins that turn.
- **A subagent** says in `for` during which task it began, if exactly one was busy.
- **Who sees it.** You do, and the session itself when it goes on in a new conversation. The model of a coordinator gets no task of its threads, and a task that is stuck in an ordinary thread does not count for [whether a turn shows](#coordinator-and-lead).
- **With an older server** an ordinary session is told to go on without a list, and nothing in its conversation looks like an error. An older app has no tool for it.
- **While its computer has no link to the server** the app tries again for about two seconds, and no longer than the turn lasts: a list that is kept later would be one of the next turn. If that does not help, the agent hears that the list was not kept because there is no link, that it can go on, and that it has to give the whole list again at its next step. That call shows as failed.

**Looking back.** A coordinator can search and read its own conversation from the first message on, also what its agent does not have any more. The server reads the steps on its disk, so a summary, another account or a restart changes nothing. With words it gets the newest 20 places that have all of them, each with its number, its time, who said it and 300 characters around them, and how to get those before. With a number it reads on from there, at most 12 KB at a time. A message that is longer than that is cut between two characters, and the answer says how to go on in it, so nothing is out of reach. It reads messages, answers to questions, reports, and one line for each tool that was used. It does not read the error of a [usage limit](#a-usage-limit), what tools gave back, what a subagent did (but for a question that you answered), summaries, or its own searches. What it kept and put away stands there too. Three things keep that honest:

- It says of each step who it is from. Only what you wrote stands there as yours. What comes from a session or from Workmate has a sign before each line, so it cannot pass for a message of yours. A question that nobody answered is not told as a no.
- A message that its agent may not have yet says so, because it still comes by itself. Else it would be done twice.
- An outside model gets no title of a session on a local model, and no report from the time that the coordinator had a local model itself. Of a question from that time it hears the tool and the answer, and not what it was about, except for a merge. Of a question about a message to another session it hears no name of one on a local model, whenever that was asked, also when a turn goes on and in a report. The same holds for every session with an outside model: in each message on its way to it, and in what it gets of before in a new conversation. The words of a session or a person stay as they are.

No other session has this: not a lead, and nobody reads the conversation of another one this way.

**What a coordinator keeps.** Its conversation can be shortened, or go on with another account. So it keeps two things outside it, with a tool for each. The descriptions of those tools and the text on its role ask for that, so it needs no instructions or skills. The server keeps both as steps of the session: they are on its disk before the tool says "Kept", outlive a restart, and go when the session is deleted. They do not show in the conversation.

- **The state**: what is at work, what waits and what comes next, in the words of the coordinator. It is replaced as a whole, and has at most 6,000 characters. A longer one is refused and never cut.
- **Decisions, in your own words.** The coordinator names the words and says what they are about, because "1a" says nothing later. The server looks the words up in the newest message of a person in that conversation that has them, and takes them from there. Words that no person wrote there are refused: also those of a report, of the coordinator itself, or of a message that it did not get yet. If they stand in more than one sentence of that message, it has to copy more of them.

The server keeps with the words all that they lean on, and says what it kept, so that no "not" falls away. It goes by marks and lines, and knows no language (`internal/server/passage.go`):

- The whole sentence. A line without an end of its own goes on in the next one, also after an empty line. If that one begins as a new sentence, all of that paragraph belongs to it. A question goes on in its answer. Nothing ends within quotes or brackets, or after a word such as "e.g.".
- Of an item in a list: the lines that the list hangs on, the items that it is under, and the text right under the list. Items next to it are left out, with **[…]** in their place.
- Of a line above a list: the list too. And the titles that it all stands under.

If that is more than 1,200 characters, what is furthest away is left out first. Then each place that shows the decision says that it is only a part, and the message still comes along whole. What comes in a later sentence or paragraph, such as "But not before Friday.", is not in the decision: it comes along as a part of the message that no decision covers. It can limit the decision or turn it around, so each place that shows the decision says that the message says more, and the tool asks to keep those words too.

At most 60 decisions and 16 KB fit. If it is full the tool says so and names the oldest ones, and nothing goes by itself. A decision that is carried out or replaced is put away, with the reason. `look_back` still finds it, and gives all that is kept if it gets no words and no number.

**A new conversation of a coordinator.** It begins one when it goes on with another account. The model there gets this, put together by the server from its own steps, so it does not depend on what a model kept:

1. The decisions that were not put away, the oldest first, the choices that wait, and the state with its date.
2. How the sessions that it started are now, with their pull requests, whatever the state says. So nothing is started or merged once more.
3. What you wrote that no decision covers: the newest 8 KB whole, the begin of older messages, and how many there are besides. The server decides that by comparing words, and no model can mark a message as unimportant. Of a message from which a part was kept the rest comes along. A short answer has the end of what the coordinator said just before it, and says if that was more. What you refused when Workmate asked is there too, until you approve the same thing: a question that differs in anything, such as another commit of the same pull request, does not take a no away. A no to a merge also goes once that pull request is merged, whoever did that.
4. The last messages, and which tools the last turn used. A short answer of which the question is not among these has it with it.

A message that still waits for the agent is not in it, because that comes by itself. A message that you stopped, and one of which the turn ended with an error, says so. One that was stopped before a model got it says only that, without its words. A cut is never within a character, and what is left out is counted, with the way to read it. If the server cannot read the conversation at that moment, the decisions, the state and the sessions come along all the same, because those are in memory, and the text and the row say what is missing. Together it is at most 60 KB, or less for a small window: then decisions go before the state, and the newest ones first. With `open`, `look_back` reads all that no decision covers from the oldest on. The app puts your skill `coordinator` before it, if you wrote one. What is held back after a move to an outside model is the same as with looking back, and a question that you refused is then only named if it was about merging. A lead and an ordinary session get the end of the conversation, and [what was asked](#how-full-a-conversation-is) before that if it is not whole in there.

**What it remembers**, behind the three dots of a coordinator, shows a person the same: the decisions, the state with its date, and what they wrote or refused that is in no decision, the newest first, with how many did not fit. The words stand there as plain text, so nothing in them becomes a link or a picture. A tap on a decision opens the conversation at the message it comes from, however far back. Every linked device may read it, as it may read the conversation. Nothing can be changed there: you say it to the coordinator.

**Its limits.** The server checks each of these, whatever the model or its skill says:

- It reaches its own folder and the folders in it, on its own computer. Of those, only the ones where its own account may work. Others it does not even see. A folder without rules of its own [follows the one around it](#linking-folders).
- A new session has the rights that you gave its account in that folder, and nothing on top. And of the [tools](#tools) only those that were [given along](#tools-that-go-along).
- It cannot choose an account. One that it names is passed over, without an error or a question, and the answer says that Workmate chose. An account that may not work in the folder is never chosen. You can still put such a session on another account yourself.
- A session in the sandbox that wants to start or continue one directly on the computer, asks you first. Where agents go on by themselves that is the one question to [leave the sandbox](#another-computer-from-a-session). A session on a local model that gives work to an outside model asks each time. If it names no model, the work stays with its own model.
- What a session on a local model says does not go to a coordinator with an outside model. It hears only that the session has finished. A question about a message to such a session names it by its number and its folder, because the question stays in the conversation of the coordinator.
- It cannot delete a session, approve anything, change the model of a session, or lead another coordinator or lead, but for a lead that it started itself. An ordinary session that it starts cannot lead.
- After 40 reports and other messages in a row without one from you, it gets no more and can give out no more work. Then it is locked, until you write there, press **Go on**, or answer a question of it. The lock of a lead also ends with your answer to [a choice about it](#coordinator-and-lead).
- **What you say to a coordinator** counts for its leads too. Each message that you type there, and each choice that you answer, starts that count anew in every lead right under it that is not locked. So a lead locks 40 messages after you last wrote there or to its coordinator. This lifts no lock, starts nothing, approves nothing, and shows nowhere. Only an answer to a choice about a lead that is locked lifts a lock, and that of no other one.
  - It counts only from where you may also press **Go on**: a phone, or the window of a computer while no session uses the desktop there. From a browser on a computer that runs agents the message goes as always, and counts only for the coordinator.
  - Only what you typed or answered counts. A report, a message of a session, a turn that goes on by itself, **Reply** or **Go on** for one lead, and text that Workmate makes for a press do not. What the words are never matters.
  - A lead that you or the coordinator stopped, that was put away or taken over, or that is on a local model stays as it is, and so does one of another coordinator.
  - If you take the message back before the coordinator read it, the counts are again as if you had not written it.
  - The server keeps with the message that it counts, and writes a step `counted` with its name in each of those leads, in the same lock in which it looks whether the lead may get one. With `lifted` the step also lifts the lock, and without a name it says that the lead gave out work and hears again. No page, no agent and no tool gets that step, and an app cannot send one.
- **A yes or a no of yours to a question** says that you are there, so that count starts anew, in the session that asked and in no other: not in the one that leads it, and not in the one from which you answered. It is the same for each question with Approve and Refuse, also one for the desktop, wherever you press: on a phone, in the list of the coordinator, or in the window of a computer. A choice that you answer is a message of yours to the coordinator, and counts as one. What you did not press does not count: a question that nobody answered in time, or that was taken back, also if that was before the agent heard your answer, and a step that a rule lets through. The yes to a private task, or to a key change, does not count either. It changes only the count. If the session was locked by it, the reports and the ends of merges that could not reach it come right after, as after a message.

**A question that nobody answers.** A session that another one leads may ask while you sleep. So its question waits for 10 minutes, and then that step is left out and the session goes on with the rest. That is so for every kind of question, also for a card of an agent that [asks for a tool](#an-agent-that-asks-for-a-tool), and there is no setting for it. Nothing is ever approved because a time is over: this way can only refuse.

| | |
| --- | --- |
| Which sessions | Those that another session started and gave the last work, also those of a lead, and a lead that a coordinator started. A session that you started waits without end, and so does one in which you wrote last, from that message on. It is led again when its supervisor gives it new work. What Workmate tells it by itself is no new work: a report of a session of its own, checks that failed or ended, the end of a merge, how a private task or a key change that it asked for goes, or that it goes on after an update or a usage limit |
| What moves the time | Something that you do on the page with that session open, or with its question in sight in the conversation of its coordinator: then it is at least 10 minutes from there. That counts only for the sessions whose question you see. The page tells the server at most once a minute for each (`POST /api/sessions/{id}/here`). A page that is only open does not count |
| What begins it anew | An update, a restart of the server, and a computer that was away. While that lasts nothing is left out |
| Asking again | The same tool with the same text is refused at once, and after three different questions without an answer every next one is. That begins anew when you answer a question or write there, or when new work is given. **Ask again** counts as writing there |
| An answer that comes later | Never counts, also not for the next equal step, and it says so. If two come at the same moment, the first one counts. In the window of the computer the app decides that: a yes there, just before the refusal arrives, stands, and the step is not named as left out |

The server counts the time, looks every 15 seconds, and refuses in the way of a phone, with a mark that nobody answered. An app from before this does not know that mark, so there a question waits as before.

- **The agent hears** that nobody answered, and never that you refused. So does a command that waited in the middle of a step, for GitHub or a host on the internet. The agent is told not to ask the same again and not to get there in another way, but to do another part and to say at the end what it left out.
- **The supervisor hears** nothing at that moment. The line of a session that asks says that the step is left out if nobody answers. The report at the end names each step that was left out, at most 20, with "Do not do these yourself. Tell the user." Of a session on a local model an outside model only hears how many. The report of a lead also has what its sessions left out. For the memory of a coordinator it is no refusal by you.
- **You see** in the question until when it waits. Afterwards the step stands in the conversation as **Left out**, and is never folded away. The row of the session says how many there are, until you write in it or archive it. That makes no sound and [needs nobody](#who-needs-a-person), because the work goes on. The coordinator above it has it in [the list of all that waits](#coordinator-and-lead), with **Ask again**.

**Merging.** Workmate shows the pull request, its last commit and its checks, and asks you each time. Only Always for that project skips that question, [where commands go on](#who-goes-on-by-themselves) and pushing is on yes. It only merges a pull request of a session that the coordinator can see, in a folder where its account may push and change files, and only if nothing changed after you or Workmate looked at it. While a session with that pull request is at work, whoever gave it that work, it merges nothing: what is still to come would not be in it. It says which session that is, or that it is one that the coordinator may not see. Two kinds do not hold it up. One is a session whose computer is off, for at least two minutes: it does nothing now. The other is a session that waits for your answer, if the server knows for certain that nothing in it runs, that its question is only about reading, changing a file or the web, and that the last commit of the pull request is still the one from before its turn began. In doubt the merge is refused: any command can push, so a question about one holds it up, and an older app does not say which commit it is. That is looked at before you are asked and again after your answer. The folder of the session that merges has a say too: if pushing or changing files is never there, or it is not linked to GitHub, it merges nowhere. Such a refusal comes without a question and names the folder with the rule, and a merge that waits ends by it. Where somebody set that one of the two asks, a merge asks, also after Always. GitHub holds it to the rules of the repository.

A lead merges with the same limits, and only a pull request of a session that it started itself, or that came to it when it [took over](#a-new-lead-takes-over). The server refuses every other one: of another lead, of its coordinator, of you, or of a session beside it. It also refuses one that such a session works on as well as its own. Workmate tells the lead to merge only when its task allows it; that is an instruction and no wall, and the limits here are. A coordinator is told to write that in the task only if you said so. An app or server that is older lets no lead merge.

**Merging once the checks are green.** A coordinator or lead can also ask to merge a pull request by itself once its checks are green, and end its turn. The tool has `when` for that: `now`, which is what it does without it, `green`, or `cancel`. It asks you at that moment if it would ask for a merge now, and then waits without a session that wakes up. The app waits, because only that has the sign-in of GitHub and the rights. It looks every 30 seconds, merges exactly the commit that was asked about, and one pull request at a time. In doubt it merges nothing.

| What happens | What Workmate does |
| --- | --- |
| It is a draft, closed, has conflicts, failed checks or requested changes, or a session is at work on it, when it is asked | Refuses at once. Nothing waits |
| All checks passed or were skipped, in two looks at least 30 seconds apart | Merges it, also if the main branch moved on, as long as GitHub sees no conflict |
| A new commit, another branch to go into, failed checks, conflicts, a draft, requested changes, or a review that GitHub still requires | Ends the wait |
| Somebody else merged or closed it | Ends the wait, and says that |
| No check began within 10 minutes, or it waited for 24 hours | Ends the wait. Without checks it is never green |
| A session is at work on it, GitHub or the server gives no answer, GitHub gives one with errors in it, or Workmate is updated | Merges nothing, and looks again |
| The right to push, Always, or the reach of the session is gone | Ends the wait. No question comes up later |
| GitHub refuses the merge itself three times | Ends the wait, with the words of GitHub |
| GitHub was asked to merge it, and after that only answers with errors | Looks again, and says after 24 hours what is known. If that is nothing, it says that nobody knows whether it was merged |
| You press "Do not merge", say no to a merge of it, or stop, archive or delete the session that asked | Ends the wait |

- The session that asked hears once how it ended, unless it cancelled it or merged it itself.
- **The server has a veto.** The app sees at GitHub how it is, and then asks the server, just before each try. Anything but a clear yes is no. What you stopped is kept there first, so a computer that was off cannot merge it later.
- **A yes counts for that one wait.** One that began without a question, by Always, ends when Always is gone.
- The wait is on the disk of the computer before the tool answers, and that it tries before it tries. So after a crash the app first looks whether it was merged, and does not try twice.
- It does not use the auto-merge of GitHub: that needs rules for branches, and goes on with a new commit.
- An older server cannot refuse a merge, so with one nothing waits, and the tool says that the server has to be updated.

It has three limits. Workmate cannot know of a check that starts later than 30 seconds after the others passed. And a stop that comes in the moment between the yes of the server and the merge at GitHub is too late: then the session hears that it was merged. And GitHub guards the commit and not the branch to go into. So Workmate looks at that branch once more after the yes of the server, as the last question before the merge, and again after it. A branch that is changed in the moment between the two cannot be stopped, but the session hears which one it went into.

**How a coordinator works** is built in. Workmate tells its agent what a coordinator is and what its tools are for, at the start of each conversation, and nothing of that shows on the page. Claude Code gets those tools with their descriptions, also when it searches for the others. So it works in a folder without instructions or skills. It gives all work that takes more than one step to a session, also small work: its own conversation is long, and each step there sends all of it again. A skill with the name `coordinator`, which you write yourself, can add to it or change the way of working: such a session begins with it, and it wins where they differ.

So it is for a lead too: it leads one goal, writes its list of steps first and keeps it up to date, gives each larger task to a session, ends its turn instead of waiting, merges only when its task allows it, and tells at the end what came out. Its model sees the tool for that list from the start. A skill with the name `lead` comes on top, or else [one with the name from before](#coordinator-and-lead).

### Who works

A coordinator shows in a column who works under it: the sessions that it started, and the subagents in its own turn. That column stays while a session below it is open, at every depth. A lead shows the sessions below it as [one line](#coordinator-and-lead) in its conversation, and an old link to who works under a lead opens that conversation.

- **A row** has a sign, a title and a time, and under it what it does now, the question, why it stopped, or the beginning of what it said at the end. A session also says what it is, its model and its subagents. A subagent does not.
- **The groups** are those of the [pieces of work](#pieces-of-work), and the subagents of its own turn.
- **What is archived** is not in the column. If that is all there is, it says that there are no open threads. A thread that nobody put away is, in the group where it belongs, also if its folder is not linked any more.
- **The state** is never told by colour alone: each has a sign of its own, and a subagent that is done says "done in 4m".
- **What a subagent does.** The app says with each step and question of which subagent it is, by the step that began that one. What a session does itself stands apart, so one that only waits says "Waits for 3 subagents". A question says which subagent asks, but for one that a tool of Workmate itself asks, such as a push or reading outside the folder: that names nobody. A subagent inside a subagent counts as a step of the outermost one. Claude Code does not say how its steps went, so they end when it does. With an older app all steps count as those of the session, so the page of a subagent says that no steps of it are known.
- **Opening a subagent.** A click on its row shows what it had to do, each of its steps as they come, with the newest one open, and what it said at the end or why it stopped. Above it is the bar back to its session, which ends at the same place, as do Escape and the button of a phone. Nobody can write to it, because its work comes from its session. Its address is that of the session with its own name after it, so it also opens later, when its row is gone.
- **The conversation** has only the steps of the session itself. A question of a subagent stands there too as long as it is open, because that is where a person looks. After the answer it is with the steps of the subagent.
- **A subagent that ended** stays until the next turn of its session begins. If the turn ends or is cut off before the subagent does, it has stopped. A turn that goes on after a cut keeps them.
- **Any other session** has its subagents in the [block](#coordinator-and-lead) at the end of its conversation. With a coordinator that is one line that goes to the column.

#### Pieces of work

The column of a coordinator has one line for each piece of work: a thread, with the threads that [the coordinator named](#coordinator-and-lead) to help with it, but for those that are deleted or archived. Without any word of the coordinator each thread is a piece of its own. A [session on a local model](#models) under a coordinator on an outside model is called "A session on a local model" here, without its folder, model, step, times or pull requests. The rows of the table do not look at those pull requests, and a usage limit shows without until when. Each has one word and stands in one group. The first row that fits counts:

| # | When | Word | Group |
| --- | --- | --- | --- |
| 1 | A session asks | asks you | Waiting for you |
| 1b | [A choice](#coordinator-and-lead) about one of its sessions waits | waits for you | Waiting for you |
| 2 | A session is running and its computer is not reachable | not reachable | At rest |
| 3 | A session stopped after the last word of the coordinator, or without one | stopped | Waiting for you |
| 3b | An agent gives [no sign of life](#no-sign-of-life) | no sign | Waiting for you |
| 4 | It said building or fixing, and one that is no reviewer is at work; or in review, and a reviewer is | building, fixing, in review | On its way |
| 5 | A session is at work, or a lead has work out | working | On its way |
| 5b | A [session on a local model](#models) waits for a person, whatever for | waits for you | Waiting for you |
| 6 | An open pull request has conflicts | conflicts | On its way if the coordinator is at work, else Waiting for you |
| 7 | Changes are requested | changes requested | Waiting for you |
| 8 | Checks failed | checks failed | As 6 |
| 8b | A coordinator or lead wants an open pull request merged once its checks are green | merges when green | On its way |
| 9 | Checks are running | checks running | On its way |
| 10 | GitHub says that it can be merged, and its checks passed | ready to merge | Waiting for you |
| 11 | It is approved | approved | Waiting for you |
| 12 | The coordinator said that it is ready for a review, and not all of its pull requests are at their end | ready for review | At rest |
| 13 | There is an open pull request | draft, or pull request open | At rest |
| 14 | The first session stopped before the last word of the coordinator, and not all of its pull requests are at their end | stopped | Waiting for you |
| 15 | All pull requests are at their end | merged, or closed | Done |
| 16 | The first session [was stopped](#coordinator-and-lead) and is at rest | stopped, with the sign ○ | At rest |
| 17 | Anything else | ready | At rest |

- **The line** has the title and the word, the track, each pull request, and the rows of its sessions. Below those it names each session [that needs help](#coordinator-and-lead) under one of them, with the reason, and a tap opens that one. The first session has no title of its own there, because the piece has that. One that is done is a single line. With a lead the piece also says how many of its steps are done.
- **The track** has five steps: build, review, PR, checks and merge. The one of now has the colour of the group, and those before it are filled. While a session asks, stopped or works, the step of now is the furthest one that is known. Stripes mean that only the coordinator said it.
- **What is not known does not look certain.** Without a word of the coordinator build and review show "?", unless GitHub says that there was a review. Review shows "none" if there is a pull request and no reviewer was named. Checks show "?" if a step after them is reached and nobody told how they went.
- **A pull request** has a mark for each check, at most five and then a number, and the name of the check that failed, or else of one that runs. With an app that does not give those it says what it always said. At most three pull requests show, those that go in by themselves first and then the others that are open.
- **A pull request that goes in by itself** says "merges when green", or "waits for its computer" if the one that asked for it is on a computer that is off: nothing is merged then. That stands in the list, above the conversation of each session that has the pull request, and in the piece of work. Where there is room for it, so above the conversation and in the piece, the button "Do not merge" stands beside it. One tap ends it, from every linked device, also while the computer is off: the server keeps that first and refuses the merge later. If no session in sight has the pull request, it stands above the conversation of the one that asked for it.
- **A lead** counts with its own threads: a question of one of them makes the piece ask you. One that stopped is for the lead, until that one is at rest too.
- **If the first session is archived** and one that helps is not, the piece stays, under the same title. If it is deleted, each that is left is a piece of its own. So nobody at work is out of sight.
- **Subagents of the coordinator itself** are no piece of work. They stand in a group of their own, and do not count.
- **The numbers** of "waiting for you" and of threads count pieces of work, the same in the column, its strip, the button on a phone and the first sidebar. That sidebar also counts the other sessions in the folder that wait. A choice about a thread counts once, with the piece of that thread, and one about none counts for the coordinator.

The server keeps in memory which steps are of a subagent, so a page asks for those of the session or of one subagent, and is full at once, however many steps of others are in between. A page from before an update still gets all of them. If the steps to begin with do not come, the page says why in the conversation. It tries again, less and less often, and stops at an answer that will not change.

The server makes all of this from the steps that it keeps, so it is there after a restart, for sessions from before, with an older app, and for a step that the page did not load. The row of a session goes to every page at each step, so it stays under 8 KB: at most 20 subagents, those at work first, with short texts, and a number for the rest. The names of checks come on top of that, with [a limit of their own](#pull-requests). What is put away sends none of it.

### The state of a lead

A lead keeps a state outside its conversation, so that it goes on by it after a summary, and with another account. You read it above the conversation: one line, that opens.

| Part | Who writes it | At most | Given back, in characters |
| --- | --- | --- | --- |
| What was asked, word for word | nobody: it is made from the messages | | 4,000 |
| The steps | the lead, as [its list](#coordinator-and-lead) | 40 | 1,500: what is busy, stuck or to do, and how many are done |
| Decided, with why | the lead | 40 lines | 2,000, the newest first |
| Do not do again, with why | the lead | 20 lines | 1,000 |
| After that: what comes after the list | the lead | 5 lines | 500 |

- **The lines go in the same call as the list**, `keep_tasks`: all of it is kept, or nothing. A line has at most 300 characters, and so has its why. What is too long, or one too many, is refused with the reason and the names of the oldest lines, and never cut. A line never changes. A new one can take the place of an old one, which then does not show or go back any more. Only a lead has these lines. Any other session that gives one gets a no, and so does a subagent.
- **Where it is.** Each line, and each time that something was struck out, is a step in the file of that session on the server (`line` and `struck`), so an older server goes over them. Archiving changes nothing. Deleting takes the state along with the conversation. An app cannot write these steps.
- **Who reads it.** Every linked device that can read the conversation, with `GET /api/sessions/{id}/state`, and the lead itself. No other session gets a word of it, by any tool, also not the coordinator above it. The row of the session only has numbers and times.
- **It goes back** [as what was asked does](#how-full-a-conversation-is), in the same text. With all parts full that is never more than 9,000 characters, and in a small window each part gets the same share of less. With another account it takes the place of the bare list. The line in the conversation says **The state was given back**.
- **You can strike out** a line, or a message of what was asked, and take that back. Who may send a message there may do that. You change no words. What is struck out stays on the page, with the device that did it, and is in no later text for the lead, also not in the conversation that goes to another account. A summary that the agent made itself can still tell of it, so the text says that this does not count. If the lead wrote another line in the place of a struck one, that one stays struck out.
- **When the lead hears of that.** At work at once, by a message that can join its turn. At rest nothing begins: its next message brings it, once. A lead that somebody stopped does not go on by it either, and a Stop takes along what was pressed and still waits. Such a press is no work of a person, so who leads that session, and who hears how its work ends, stays the same.
- **Out of date.** If a lead worked for 45 minutes without keeping its list or a line, the page says so. Time at rest, or in which it waits for you, does not count. A button asks it to bring its state up to date. Workmate does not ask that by itself.
- **Not saved.** If the server cannot store it, the lead hears that it is not kept yet and goes on. The server holds the lines in memory, names them on the page, and tries again every 30 seconds, at the button, and with the next call of the lead. If it stops before that they are gone, and the page says so.
- **On the page** the state points to the block with the steps, and draws them itself only if there is none, so no step stands there twice. Open, it takes at most half of the screen. Opening it, a new line, a strike and its notices move nothing that you read in the conversation; `check/scroll.js` measures that.
- **Older versions.** An older app has no lines in its tool. With an older server the lead hears that its list was kept and the lines were not.

### A small plan and a big one

Workmate tells a lead to build a small plan itself: at most three tasks that touch the same part of the code. Of a bigger one it gives each task to a session. What was decided goes in its state, and not again in the plan. This is text for the model and no wall. A pull request that a lead opened itself is not of a session that it started, so its tool does not merge that one.

### A new lead takes over

When a conversation got long, or another model fits better, a new lead can go on with the goal. It begins an empty conversation with a copy of the state, and the sessions of the earlier lead with their pull requests are under it from then on. The earlier lead stays to read and leads nothing any more. That cannot be undone.

| Who | How |
| --- | --- |
| You, on a phone or another device without agents, or in the window of a Workmate that is its own server | **Let a new lead take over**, behind the three dots of a lead, with the model of the new one |
| A coordinator, for a lead that it started itself | `takes_over` in its tool to start a lead, with the same questions as [any lead that it starts](#a-lead-under-a-coordinator) |
| A lead, any other session, a browser on a computer that runs agents, the window of a computer that is linked to a server elsewhere | Never |

- **Only from a device that may approve**, as with [deleting](#archiving-and-deleting). To a server elsewhere the window of a linked computer is the same as the app that its agents go through, so the server refuses both, before it looks at the lead. A window that is its own server cannot do it while a session uses the mouse of that computer. The page shuts the button in the same cases, and says where it does work.
- **When not.** The lead is at work, asks something, waits for a usage limit, has a message that waits, was taken over from already, or is no lead. Its computer is off, its account or the one of the new lead may not work there now, or the coordinator that started it is gone. The server could not store yet what it kept last. Each time the page or the coordinator hears why, and nothing changed.
- **The same folder, computer and place.** From a local model to an outside one a person has to say yes, because the whole state goes along.
- **What goes along** is a copy, so the state of the new lead stays whole if you delete the earlier one. What was struck out stays struck out. The conversation stays with the earlier lead, and so do files that were added to a message: only their names go along.
- **The tools** that the earlier lead was given go along too, and so does that a person turned one off there, but no yes for them: see [Tools that go along](#tools-that-go-along).
- **Exactly one of the two leads.** All that says so is one step (`took`) in the file of the new lead, and that file appears whole or not at all. Who leads the sessions, and the step (`passed`) in the earlier lead, follow from it. So a stop of the server halfway leaves the old one in charge or the new one, never both or none. Of two at the same time one goes through.
- **The server looks at each request of a lead** whether another one took over, also at one that was on its way: start, message, stop, merge, read and archive are refused to the earlier one, with the name of the new one.
- **A merge that waited for its checks ends.** The new lead hears which one, and asks for it again if it still has to be.
- **Reports, questions, Stop and Archive with the sessions below** go by the new lead. A report that could not reach the earlier one goes to it too. The coordinator above them hears that with the end of the earlier lead, if that was not told yet.
- **You can still write to the earlier lead.** It answers, and it is told each time that it leads nothing any more.
- **Older versions.** An older app has no `takes_over`, and the server holds its tools to the same rules. With an older server nothing starts, and the page and the coordinator say why. If you put an older server back after a takeover, that does not know the step, and there the earlier lead leads its sessions again.

### A lead under a coordinator

A coordinator can start a lead, for one goal of several steps that have to be done one after the other. Its tool to start a session has a role for that, and says that nothing else makes a lead: not a skill with that name, and not the word in the task or the title. So it also goes well with local models. Only a coordinator has that role to give, so it is never deeper than coordinator, lead, session.

**The question.** Where agents [go on by themselves](#who-goes-on-by-themselves) that it is a lead asks nothing, and the conversation of the coordinator shows that it went on. Elsewhere, and where one of the rights is on ask, there is one question, with what a lead can do, the task, the folder, the model, the place and every other reason in it. A session on a local model that gives work to an outside model always asks. An app or server that is older does not know the role: then nothing starts, and never an ordinary session in its place.

**Its rights are never more than those of the coordinator.** The server looks at each request anew whether both may work in the folder, the lead with its account and the coordinator with its own. Of the sessions it reaches only those that it started itself, so never its coordinator or what works beside it. It merges only the pull requests of those, and starts no lead and lets none take over. For a merge the app looks at the right to push of both: it refuses where one of the two may not push, there or in its own folder, and asks where one of the two would be asked. If the coordinator is deleted, it can do nothing with other sessions any more.

**The coordinator hears of the end of the work, once.** While a session of the lead is at work, asks something, or ended without the lead having heard it, the lead has work out, and the end of its turn is not told. If the last one can no longer be told to it, the coordinator hears that at once, with the reason and the last words of the lead. That is so when somebody deletes that session, puts it away or goes on in it, when the lead is put away, may not lead there any more or had 40 reports in a row, and when the coordinator stops the work. If you delete the lead itself while it has work out, the coordinator hears that too. All of it is looked at again when the computer connects, so also after a new start of the server. One thing is lost then: that you deleted a session while its computer was off or its coordinator had no account left. If you write in the lead, what it answers is not passed on. The coordinator still hears the end of the work, without that answer.

**How many.** A lead that only waits, for its own sessions or for a merge, uses almost nothing, so it takes no place among the five that a coordinator may have at work. Its sessions count for the lead, which has one at work at a time. So that this has an end, a coordinator has at most ten leads that are not finished: at work, waiting, or stopped at a usage limit. One more, new or woken with a message, is refused with the reason; an ordinary session is not. A report goes to a lead however many are at work. So leads that all wake at once lose nothing, and the coordinator starts nothing more until fewer than five are at work.

**With its coordinator.** It can send the lead a next message, also while that waits. To stop it stops the sessions that it started too, but only those that the coordinator reaches itself; it hears which ones go on. The lead does not go on when they end, until it gets a new message. So it is for a lead that you started. It cannot be put away by the coordinator while it has work out. In the column of the coordinator the lead has a row like the others, with its number of threads, how many wait for you, and who of them [needs help](#coordinator-and-lead). When you open it, the column stays that of the coordinator.

Still to do: work on other computers, and projects with files of their own.

## Tools

A tool is a service outside Workmate that a person added, such as an app for notes, with one sign-in for all agents. An action is one thing that it can do. Workmate talks to it with MCP (Model Context Protocol). The plan for all of it is in [#508](https://github.com/leonx03/workmate/issues/508).

**Built so far** is a service that is added by its address and lets Workmate register itself, with rules for computers, folders, accounts, place and each action, an agent that [asks for a tool](#an-agent-that-asks-for-a-tool), [a phone](#a-tool-from-a-phone) that takes away and can turn one on for a session, and a coordinator or lead that [gives tools along](#tools-that-go-along). What comes later: services that need a key or an app of your own, Composio, and programs on a computer.

- **Adding** is only possible in the window of Workmate on a computer. The person gives an address, signs in at the service in the browser, looks at the actions, and then chooses where it is on. Before that the tool does nothing. On the page, reading begins with asking once per session and all else with asking each time. An address with a `?` in it is refused, because a key could stand there. Workmate cannot see a key in another part of an address.
- **The sign-in stays with the server**, or with the app for who works alone. No agent, page, log or other computer gets it. The server makes each call itself, and an agent gets only the answer.
- **The server checks each call**: the computer, the folder, the account and model, the sandbox, and the action as the person saw it. A new action is off, and one whose name, text or fields changed goes off, until a person looked at it. A private thread has no tools, and neither has a session without a linked folder. One that another session started has only what was [given along](#tools-that-go-along), and a turn that another session began has at most what that one has, unless a person turned a tool on for just that session. That holds for the whole of such a turn: also when it goes on after a crash, a limit or an update, when a message of a person joins it, and for what the agent does by itself after it. A turn that a person begins afterwards has its tools again.
- **Five things say where it works**, each with a line on the page of the tool. All of them count, and the server and the app both look.
  - **Computers.** That where the session runs. A computer that is linked later is off.
  - **Folders.** By their name, with all that is in them. The nearest choice counts, so a folder in one that is on can be off, and the other way around. A folder that is not linked has no tools.
  - **Who.** An account, by its kind and name, with its models. A model that comes out later is off.
  - **Place.** The sandbox, or also directly on the computer. The second can only be switched on in the window of that computer, for each tool.
  - **What it may do.** Each action is **Off**, **Ask each time**, **Ask once per session** or **By itself**. The service says whether an action reads, changes, sends or deletes, and one choice can count for all of a kind. What says nothing of itself counts as sending. The service can be wrong there, so the page says to look.
- **Each computer gives its own yes.** A tool that was added on one computer needs no second sign-in on another, and works there while the first one is off. But it waits there until a person presses **Use here** in the window of that computer, and so does all that is made wider elsewhere: a computer, a folder, a model, or an action that asks less. What was on stays as it was meanwhile. On a phone a folder that waits can be [taken away](#a-tool-from-a-phone): then the tool is off there, and can still be turned on for one session. **Not here** takes the tick of that computer away. Narrower counts at once, everywhere. The app keeps its yes in `toolbox.json` in its settings folder, and looks at it before each call. So neither the server nor another computer can switch a tool on there.
- **One rule says what that yes covers**, for each computer, folder, model and action, and for work directly there, apart. What you make wider in that window counts at once. What you take away or make stricter there goes out of the yes at once, and waits again if another computer gives it back. All else stays as it was, so what waits goes on waiting until **Use here**. That is so for each change in that window, whether something else waits or not. A folder or an account that is not on that computer is never in its yes, and goes out of it when it is unlinked or removed there. While a tool has no yes there at all, it waits as a whole. Work directly there can be switched on once nothing waits, and is then for what has a yes: what only the switch below covers waits for **Use here**.
- **A computer can say yes beforehand**: "What I add or change on another computer may work here too". The page asks that once, with more than one computer. It also takes what waits already, and counts only in the sandbox. A folder that was made or renamed from a phone still waits.
- **A question shows what goes out.** It names the tool and the action, and has all that is sent in full. A yes for the session counts for the actions of that kind that ask once, and for that account and model. Another account, a changed action, a new sign-in or a stricter choice asks again, also when it changes while the question is open. A new sign-in ends every yes for a session, also in the middle of a turn: with each call the app says to which sign-in its list belongs, the server refuses one of before, and then the app gets the list again and asks again. [Auto mode](#auto-mode) and what was approved for commands count for nothing here.
- **A folder with a new name** takes its choices for tools along, on this computer and at the server, just as it does those for notes. The new name can have a choice for a tool already, on or off, for example of the same project on another computer. Then the tool waits in that folder and in all that is in it, until a person presses **Use here** in the window of that computer. The page says so before the folder is renamed or moved. Until then no session there has the tool, also not one that was open, with the switch of above on, or after a yes for just that session, and the card of an agent cannot turn it on. The choice itself stays as it was for other computers. If the folder gets its old name back because the move did not go through, its yes from before is back too.
- **A call goes out once.** If nobody knows whether it was carried out, the agent hears that, and Workmate does not send it again.
- **The server reaches only the internet** for a tool, over HTTPS, and follows no redirect to another site. So a tool is no way into the network where the server stands.
- **An answer is information.** It stands between two lines that say that it comes from outside and is never an instruction. That helps a model, and is not a wall. What an agent reads goes to the maker of its model.
- **At most 40 actions** go to a session, and 20 to a local model. A tool that does not fit whole is left out. A conversation of Codex that runs already does not get a new tool, until it goes on in a new one.
- **Signing in again** asks whether it is the same account at the service. In both cases every yes for just one session ends, at each computer. With another one all actions are off again, and each computer has to say yes again, also one that said yes while that question was still open. Where the switch for other computers is on, that covers the tool in the sandbox.
- **Signing in again while the tool works** begins on its page, in the window of a computer: the row **Sign-in** with **Sign in again…**. It is there too while the service gives no answer. A question says first what happens: the browser opens, the tool goes on with the old sign-in until the new one works, and then Workmate ends the old one. Whoever stops halfway, or is refused at the service, still has the old one at work. One sign-in at a time is open in a window. A phone does not have the row, and neither has a tool that wants no sign-in.
- **The old sign-in goes out at the service** as soon as the new one works, and not before: until then the tool goes on with the old one. Workmate registers itself anew for it if the service lets it, because some services end all access of one registration at once. If one ends the new sign-in too, the page says so and asks to sign in once more. If the service has no way to sign out, does not answer, or Workmate stopped in between, the page says that the old access may still be open. It also says so if a renewal of the old one went out and its answer never came, because the service can have given a sign-in then that nobody here knows. That is written down before the service hears of the renewal, without any sign-in, so a start or a crash does not take it away. Then end it at the service itself, and press **I ended it** in the window of Workmate.
- **Changing and removing** can be done from any window, for all computers at once. The page shows the last changes, and from which computer they came. [A phone](#a-tool-from-a-phone) can only take away, and cannot remove a tool. Workmate signs out at the service if that has a way for it, and says if that did not work. Then end the access at the service itself.

#### Tools that go along

A coordinator or lead gives tools along when it starts a session: `start_session` takes `tools`, each with a name and, if wanted, `only_reading`. A session that got none has none. It is kept with the session, and nobody adds to it later. Only a person can turn on more there, for just that session.

- **Never more than who gave it.** Only what the giver has itself at that moment goes along, and who got only reading gives only reading. At each call, and once more right before it goes out, the server looks whether the giver still has the tool, all the way up to the session of a person. If one of them loses it, all below lose it at the next call. Its own folder, account, model and place count as well. The app looks at its own half for each of them.
- **The giver counts as it stands now**, also at rest or stopped. One that is archived or deleted gives nothing, and one with another model or account has what is on for those. What a person turned on with **Only this session** does not go along, and neither does a yes to a question: the new session asks for itself. What they turned off in a session is off below it too.
- **What did not go along** the agent hears by the name that it used, with one reason for all of them. So it cannot find out which tools there are or are off. The session starts anyway. The question about a new lead names what it gets, and after the yes nothing more goes along.
- **A message of another session** begins a turn with at most what the sender has, and a report counts as one. If more sessions wrote in a turn, each of them has to have the tool. Workmate gives no tools where it does not know who wrote.
- **A message keeps who wrote before it.** With each message and each report the server stores which sessions wrote in the turn of its sender at that moment (`words` in the step), and those count too. So words of a session without the tool do not reach it with another session in between. A report counts all that wrote in that session while its agent was there, and a notice of Workmate about more sessions counts each of them. A message from before this was kept does not say it, so it gives no tools. The next message of a person begins a turn of theirs again.
- **Another lead takes over**: the sessions keep what they were given. The next lead has what the one before was given, or, if a person started that one, what is on for its own account and model. If that is less than those below have, they lose the difference. No yes goes along. What a person turned off in the earlier lead is off in the next one too, whoever let it take over, until a person turns it on there. That is written down first; if it cannot be, no lead takes over. In its first turn the earlier lead counts as one that wrote, with all that wrote there, and so does the coordinator if that one let it take over. So it has at most what those have.
- **The page shows it** in the step that starts a session, at the row of the session, and in its line with tools: what it got, "only reading", or that no tools were given. What could not be given stands in the step. The line says what counts now, so a tool that the giver lost is off there.
- **An older app** has no part in this: there such a session and such a turn have no tools, as before. With an older server nothing goes along, and the agent hears that.

#### An agent that asks for a tool

An agent that misses a service can ask for it, with its name and a reason. It can do no more than that. Workmate makes the card from its own list and rules, and only a person turns something on: in the window of the computer where the session runs, or [from a phone](#a-tool-from-a-phone) for only that session. Any other page shows the card and can only say **Not now**.

- **The agent hears only the answer**: turned on, not turned on, or that nobody answered. Not whether the tool is off, where, or that there is no such tool. It may ask three times in a session without getting a yes, for all names together, and has one card open at a time. After **Not now** it cannot ask for that name again there. These limits are the same for each name, so they tell it nothing either.
- **Its words are text from outside.** The card shows them as what the agent says, without an address, a line break or a hidden character, and says so if something was left out. The name of a tool on the card is the one that the person gave it. If the person did not name the service, the card says that, and that a text by somebody else can make an agent ask.
- **The card says what stops the tool**, for the server and this computer together, and what the agent could do with it then. There are two ways to say yes:
  - **Only this session** changes no rule of the tool. It is on for this session, on this computer, with this account and model, and only in the place where the session works now. Each action goes on asking as it was chosen. What is off as an action stays off.
  - **For the folder**, or for this computer, makes the rules wider by what the card named, and by nothing else. If that counts in other folders too, such as a model or work directly on the computer, the card says it. It also says that other computers get the folder too, each after [its own yes](#tools).
- **If something changed while the card was open**, a yes does not count, and the card shows how it is now. A tool that signed out, or that nobody finished adding, is not for a card: that is done on its page.
- **No such tool yet?** Then the card offers to add one, and comes back to the same question after it. The address is never filled in by what the agent said.
- **After a yes the session goes on by itself.** The agent ends its turn and gets a message of Workmate that the tool is on. That message counts as no message of a person, also not for what the person named, and Stop takes it back.
- **A conversation of Codex** gets its tools only when it begins. So a second card asks whether it may go on in a new conversation. That has the texts of this one along, as after a change of account. With **Stay here** it goes on without the tool, which is then there in the next conversation.
- **In a session that another one leads**, the card says so. Nobody but a person can answer it, and after [10 minutes](#coordinator-and-lead) it is refused.
- **Above a conversation** stands which tools it has. There a person can turn each one on or off for just that session. Off is for every page, and counts at the server and in the app. On is for the window of that computer, and [for a phone](#a-tool-from-a-phone). Both choices go when the session is deleted.

#### A tool from a phone

A phone can take away everything of a tool but the tool itself, and give one thing: a tool that is there already, for one session.

- **Taking away** is for every linked device: a computer, a folder, a model, work directly on the computer, or an action that asks more or goes off. It counts at the server at once, also while a computer is off. That computer gets it when it is back, and until then the server lets no call of it through. The server compares all of a change with what there is. If one thing in it is wider, it refuses all of it, whatever the page called it. It does the same if the tool changed since the phone saw it. What was taken away is put back in the window of a computer, and no action that is new or changed counts as looked at by this.
- **Turning on for one session** is **Only this session** on the card of an agent, and **Turn on…** in the list above a conversation. It needs a device that may approve, the same as for Admin. A phone that reaches Workmate through a computer where agents work, and a browser there, may not. Off is for everybody.
- **The app decides.** The server asks the app of that computer, with the name of the phone and what the person saw, and gives a yes that counts once and for 20 seconds. The app looks at its own yes, and refuses what is wider, whatever the server or the phone says. Right before it turns something on it asks the server for that yes, also if only this computer stops the tool. So a phone that is too late, was unlinked meanwhile or may not approve any more turns nothing on, and nothing is turned on while the computer is off.
- **Where a phone does not get past:** the sandbox, a computer where the tool is off or that gave no yes, work directly on the computer that was not switched on there, and a folder, a model or a choice that waits for **Use here**. A folder or a model waits if it is on at the server and has no yes of that computer, for example because another computer added it. One that is off at the server too can go on for one session. It is then the same as before: the card says in which window it can be done. A tool that is signed out, or that nobody finished adding, cannot be turned on either.
- **Taking a folder away on a phone also ends that it waits.** The tool is then simply off in that folder, and no longer waiting for **Use here**. So on a phone that may approve, a person can take a folder that waits away from the tool, and then turn the tool on there for one session. That is meant to be so: it is two choices of a person, for that one session, and the folder itself stays off until a window turns it on. It works in the sandbox. Directly on the computer it only does if the window there had switched that on for this tool before. One kind goes on waiting, also after it was taken away: a folder that [got a name](#tools) for which the tool was set already. Only **Use here** ends that.
- **What a window gave for a session**, such as work directly on the computer, does not come back from a phone once it was turned off.
- **The actions go on asking** as they were chosen, and for the folder, or for all sessions, the window is needed.
- **A card answered twice** at the same moment, in the window and on a phone, counts once. The other one hears that the question is no longer open, or that something changed.
- **A phone never gets** the address of a tool with a key in it, a sign-in, or the ID with which Workmate is known at a service.

**Who can reach a sign-in.** It is locked on disk, in `tools/signins.json` of the data of the server.

- **On Windows** the lock belongs to the account of Windows that runs the server. A copy of the disk or a backup gives nothing without that account.
- **On Linux and in Docker** a random key in `tools/keys` opens it. Whoever has the disk, or a backup of the whole folder, has all sign-ins. So leave `tools/keys` out of a backup. After it is put back without that folder, each tool asks to sign in again.
- **Whoever takes over the server** can use every tool with all that its sign-in allows, also what is off in Workmate. End the access at the service then.
- **If the server runs on a computer where agents work directly**, also inside the app, a sign-in is shielded and not private: what runs there has the rights of your account. For an agent in the sandbox it is a wall.

**Different versions.** The rules of now are number 6, which has the [tools that go along](#tools-that-go-along). Number 5 has what a phone can do, number 4 has the mark for an old access and the tools that wait in a folder by its name, number 3 has the choices for one session, number 2 the rest, and those of the first version, with one computer, one folder and only reading, are number 1.

- **A tool from the first version** keeps its folder, its computer and its actions, and nothing gets wider by an update. What only read may still do that after one yes per session, and all else is off.
- **An older app** on a newer server goes on with the tools that have rules it knows. The others are not there for it, and it cannot change a tool: the page says to update. A phone cannot turn a tool on there when the app is from before number 5. It can take away, because the server does that itself. Such an app does not say to which sign-in its list belongs. Then the list that the server gave it last for that session counts, so it goes on until somebody signs in again, and after its next list. If the server started since, it does not know that list, and refuses the call if somebody ever signed in again there.
- **An older server** with a newer app goes on with its own tools in sessions. The page says that the server is too old. It does not open files of the newer rules: then it has no tools, and leaves the files as they are. With a server from before number 3 an agent cannot ask for a tool, and nothing can be turned on for one session. With one from before number 4 a folder cannot get a name that has a choice for a tool, and neither can it from an app that is older than that. With one from before number 5 a phone only looks, and a yes for a session still goes on after a new sign-in until the next message.
- **An older page** on a newer server only looks on a phone, and can say **Not now** to a card.

`go test -tags check -run TestTools ./check` lets Claude Code, Codex and a local model use a made-up service from the sandbox: reading after one yes, making something after a yes and not after a no, on a second computer while the first one is off. Claude Code and Codex also ask there for the tool where the folder does not have it, and go on with it after a yes for just that session, Codex in a new conversation. It looks for the sign-in in all that they and the page can reach. No real service was tried yet.

### GitHub

Until GitHub is a tool, it works through the sign-in that the computer has already. In the sandbox that is GitHub's own program, `gh api`, without a sign-in there: what it asks goes to the app, and the app decides.

- Only the repositories of the folder in which the session works, also those that are [linked to it](#repositories-from-github), and only their REST addresses.
- It goes by the right to push. No means nothing. Ask means that reading is free and each change is a question that shows all that is sent. Yes means that opening and changing pull requests and issues goes without a question. Where [somebody set](#repositories-from-github) that pushing to a linked repository asks, auto mode does not answer for it; what you approved for that kind does.
- What speaks for you asks also with yes: comments, labels, assigning, asking for a review and deleting a branch. A comment or a label can start work elsewhere. With [Go on by themselves](#who-goes-on-by-themselves) and yes these go on, except deleting the main branch.
- You can approve a sort of change for the session or [for good](#not-asking-again), for one repository: issues, pull requests, comments, labels, or assigning and asking for reviews. A change that does two of those needs both. Where deleting a branch asks, it asks each time.
- What is not in the list is refused: merging, approving, settings, secrets, workflows, releases, and changing files past git.

## Safety

- The program can run commands on your computers. That makes the server and the list of linked devices the most important things to protect.
- The wall around an agent is the [sandbox](#sandbox). `go test -tags check -run TestSandbox ./check` lets Claude Code and Codex try to get out: to files of the computer, Docker, the sign-in, the network, private addresses, a model server and other sessions. `TestPrivateThread` does that for [a private thread](#the-sandbox-of-a-private-thread), and `TestVPN` does the same with a made-up VPN that breaks.
- Work directly on the computer has no wall. That is why commands ask there, until you [choose otherwise](#how-agents-work-on-a-computer). It counts most for a [session without a folder](#sessions-without-a-folder), so that is off until a person at that computer chooses who may.
- No question is ever approved because a time is over. In a session that another one leads, one that [nobody answers](#coordinator-and-lead) is refused after 10 minutes, and a yes after that does not count.
- An agent on a linked computer must not be able to approve its own requests. Approving is done in the app window or on a phone, and the app does not offer the page to other programs on the computer.
- The server therefore refuses approvals from every linked computer: from the app's own connection, and from a browser on that computer. The app window gives the answer to its own agent directly, without the server. A question on one computer cannot be answered in the window of another one; a phone can answer all of them.
- With the [server inside the app](#the-server-inside-the-app) there is no server on another computer to refuse things. The app then tells its window and its agents apart by the connection, and while a session uses the desktop the window counts as an agent. The conversations are on the same computer as the agents, which is less of a wall.
- Directly on the computer, Claude Code asks before everything except reading in its folder, and changing files if the folder allows that. It does not load settings, hooks or MCP servers from files, because an agent could write those. As a result, it does not read a `CLAUDE.md` either; [notes](#instructions-skills-and-memory) take that place.
- Codex asks before every command, also before reading, unless you approved its kind. It treats every folder as not trusted, because settings in a trusted one can start programs without a question. On Linux an approved command still runs in the sandbox of Codex: it can write only in the linked folder and in temporary folders, and has no network. On Windows Workmate does not use that sandbox yet, so there an approved command has all your rights.
- A [coordinator](#coordinator-and-lead) reads what other agents wrote, and one of those can try to steer it. That is why the server holds it to its folder, and why a merge asks, unless you chose [Always for that project](#who-goes-on-by-themselves).
- The server keeps the sign-ins of [tools](#tools). It cannot tell the window of a computer from a program there. So the rules of a tool are as safe as the linked computers, and that is why each computer has a yes of its own.
- Whoever has a linked phone that may approve, or takes over the server, can turn a tool on [for a session](#a-tool-from-a-phone) on a computer that said yes to it, and not past that yes. What its actions ask stays, but whoever can answer a question can answer that one too. Turn a tool off on a computer where it is not needed.
- **What this version does not stop:**
  - Directly on the computer, a command that you approve runs with all the rights of your account. Read it before you approve it. What you approve for good, nobody reads any more.
  - Such a command could also use the app's own sign-in at the server, and with that write a [note](#instructions-skills-and-memory) without asking. The list of versions then shows it.
  - In the sandbox, a host that you allow can receive everything that is in the sandbox. The provider of the model sees what the agent reads, as always.
  - What a tool reads comes from others and can try to steer the model. It goes to the maker of that model, and the first 8 KB of each answer stay in the conversation at the server.
  - Directly on the computer a question about a tool stops only that tool. A command or a browser there can reach the same service in another way.
  - Code that an agent wrote is only code until you run it outside the sandbox. Look at a branch before you do.
  - A computer that you switched on for sessions trusts the server for the answers from a phone. Whoever takes over the server can have it read and run things there.
  - On the [desktop](#the-desktop), an approved program can do all that it can do for you. One with a terminal or a script window in it that Workmate does not recognise runs commands without a question of their own. A window to open or save a file can start programs. A browser is one program with all its sites, also those where you are signed in. Approve such a program only if you watch. The [yes for the whole computer](#the-desktop) covers all that a person could do in the programs that are open, so also on a website. The questions that hold a release and a [merge](#who-goes-on-by-themselves) are about commands.
  - Between the look at what is under a place and the click there is a moment, in which another window can come up there. A wrong click shows only afterwards.
  - The provider of the model sees the whole screen, not only the approved program. What stands on it can try to steer the model.
  - Another agent directly on that computer, with a command that you approved or with [all commands](#all-commands) switched on, can use the mouse without Workmate. A phone that is mirrored on that desktop by a program that Workmate does not know can be used to approve.
  - With [Admin](#administrator-rights-on-windows) on, a session can change and delete everything on that computer, and nobody reads the command first. In a session in the sandbox there is no wall any more then: a text that the agent reads can steer it to run something as administrator.
  - Whoever has a linked phone, or takes over the server, can switch Admin on once it was set up. Remove the helper if you do not use it.
  - The helper refuses other users, other programs and calls from the network. It is no wall against a hostile program that runs as you: that can read the key in the settings, and change Workmate itself. Once the helper is set up, such a program can get administrator rights without a prompt, also while Admin is off.
  - A container shares the kernel of the computer. A fault in that kernel or in Docker can be a way out; a virtual machine would be a stronger wall.
  - While agents are [held by a program of their own](#a-program-that-holds-agents), which is off at first: another program of the same user. The holder checks what Windows shows of a program that links, and that is no wall between programs of one user. The number of claims only shows that somebody claimed an agent.
  - The sign-in of a [vault](#vaults) is shielded, not private, on a computer where agents work directly. What an agent started ends with it, but what it left on the computer and that starts in another way, such as a task of Windows, goes on while the vault is used, with the rights of your account, or of an administrator if [Admin](#administrator-rights-on-windows) was on.
  - Where all settings say that agents work only in the sandbox, and they do, a sign-in without a password is used as it stands in the settings: Workmate does not notice if another program of the same user changed it.
  - What a service account may do in a vault is decided at 1Password. Workmate sees which vaults it reaches, and not whether it may only read the second one.
  - An agent could be talked into using its own sign-in at its provider. It cannot show that sign-in to a command.

## Size

| | Measured on 23 December 2026 | Limit |
| --- | --- | --- |
| Server program | 29.2 MB on Linux with the page packed, measured on 1 January 2027. 2.3 MB of it is the client for [tools](#tools) | 30 MB |
| Server memory in use | 17 MB, in its container, on a made-up network | 50 MB |
| App on Windows | 37.7 MB, measured on 1 January 2027. 1.3 MB of it is the holder of agents, packed, and 2.2 MB the client for [tools](#tools). The parts below would add 2.0 MB | 40 MB |
| App on Linux | About 31.5 MB on 30 December 2026: 38.0 MB was measured before the lookup of methods below was left out here too, and that saves 6.6 MB in a build without C. The client for [tools](#tools) is not in that yet. The parts below would add 1.9 MB | 40 MB |
| Helper for Admin on Windows | 3.5 MB, measured on 28 December 2026 | 8 MB |
| App memory on Linux | 400 MB with the window open, nearly all of it the browser engine of the system. Measured without a graphics card, which makes it higher | Set after measuring on a real computer |
| [Keeper](#vaults), which the app fetches and does not carry | 26.0 MB on Windows and 25.6 MB on Linux, measured on 29 December 2026. 19 MB of it is the library of 1Password | 27 MB |
| Holder of agents, on Windows, unpacked | 3.2 MB, measured on 28 December 2026 | 5 MB |
| Its memory | 13 MB, and 17 MB with 10 agents | 25 MB with 10 agents |
| App memory on Windows | 82 MB with the window open, of which 16 MB for the app itself, shortly after starting on a real computer. 160 MB on a build machine without a graphics card. There `TestRealDesk` writes in its log what it is before, during and after a task on the desktop, also while a step waits for a yes | 150 MB, on a real computer |

Agents come on top, see [Memory](#memory). The server gets at most 256 MB from Docker, whatever goes wrong in it. With 1,000 sessions of 1,000 steps it takes 60 MB, just after starting.

Lists of large values, such as sessions and events, are sorted with `internal/inorder` and not with `slices.SortFunc` or `slices.SortStableFunc`. Those put a copy of all their sorting code in the program for each type, of 4 to 30 kB. The order is the same. It saved 0.3 MB on Windows.

The app is built without the parts of Tailscale's library that it cannot reach. The list is `cmd/workmate/tags`, the only one: `check/build.sh`, with which the checks and the releases are built, the README and the tests at GitHub use it, and a test fails if one of them does not, or if a name in the list does not exist. Without tags the app works the same and is larger. The server has all parts, because it fits its own limit with them, so its connection is also tested without the list.

`check/build.sh` also packs the page in the app, which saves 0.4 MB, and in the server, which saves 0.7 MB. The `Dockerfile` does that for the image. A browser gets the same page with the same headers, packed or not as it asks. Another build, such as one with the commands of the README, has the page as it is. It works the same and is that much larger.

Two options of the compiler and the linker in that script make the app smaller too. Another build does not have them, and works the same.

| Option | Saves on Linux | Saves on Windows | What it costs |
| --- | --- | --- | --- |
| `-gcflags=…/internal/...=-l`: our own small functions are called, and not copied to each place that uses them | 0.66 MB | 0.89 MB | A loop over each letter gets slower. So `internal/sift` is built as usual: it would take 1.7 times as long. Looking at commands (`internal/kinds`) took as long as before. A stack trace still names each function and line. The libraries are built as usual. `go version -m` shows only the last `-gcflags`, and not `-funcalign`, so look in the script for how a program was built |
| `-funcalign=16`: a function begins at a multiple of 16 bytes and not 32 | 0.39 MB | 0.27 MB | Nothing that was measured: JSON and TLS differed by 4% or less, in both directions |

That script also leaves out the lookup of methods by reflection, which saves 6.9 MB on Windows and 6.6 MB on Linux. Because of one such lookup the linker keeps every exported method of every type in the app. Two libraries have one:

- **Wails** asks for the methods of each service that an app hands it. Workmate hands it none. Whoever does gets an error at the start of the app, and has to take that out of `drop_methods` in the script.
- **The library for D-Bus**, on Linux, asks for the methods of what other programs may call: the icon in the tray and its menu, and the first app when a second one starts. The script gives it those by name, with a function that the library has for that. For anything else the library gives an error.

The script builds with the files of both as they are, in the versions of `go.mod`, but for those lines. The changed files are only there while it builds, and nothing of it is unpacked or slower at the start. It stops if one of those lines changed, if Wails hands D-Bus something new, or if something else in the app looks up methods like this. `TestTheNamesForDBus` compares the names with what the library would find. `TestWhatOthersCall` calls all of them in the real app for Linux, also Quit in the menu, and starts it a second time. What it cannot see is a real desktop: how the icon looks, and whether the window really comes to the front.

| Left out (`ts_omit_…`) | Why the app cannot miss it |
| --- | --- |
| `webclient` | Tailscale's own page about this device. It is on by itself, but only the app itself can reach it, and it never does. Showing it to other devices needs a setting that Workmate never makes |
| `serve`, `drive`, `appconnectors` | Serve and Funnel, shared folders, and being a connector for others. Each needs a setting on this computer that Workmate never makes, and the network cannot switch it on |
| `netlog`, `logtail` | Logs of connections for Tailscale, and the part that sends it logs. Workmate always has all logs to Tailscale switched off. The library then also writes no log file of its own |
| `debugeventbus`, `hujsonconf` | A debug page, and comments in a settings file. Only Tailscale's own service uses them |
| `routecheck` | Which of several routers answers. Without a part that Workmate never had, the answer is the same |
| `clientmetrics`, `usermetrics` | Counters of what the library did, such as packets and retries. They go to Tailscale with its logs, which are off, or to who asks the library for them, which Workmate never does. Saves 0.25 MB on Linux and 0.19 MB on Windows |

Kept on purpose: all that makes or guards a connection, such as Tailnet Lock, certificates, ways through a router, proxies, DNS and health. Also signing in with a key from the environment (`oauthkey`), because the library reads that by itself. Using exit nodes and routes of others stays too: Workmate does not set them, and leaving them out was not needed. After an update of the library, look again if this still holds.

`debug` stays as well, though it is 0.2 MB: with it the library names the maker of a firewall that breaks a connection, and writes down why a connection did not come about.

## Memory

Many sessions together must not fill a computer. Agents only use memory on the computers with the app; the server runs none.

| Measured with a fake model and a short conversation | |
| --- | --- |
| Claude Code, without work | 80 to 150 MB on Linux, 170 MB on Windows |
| Codex, without work | 160 to 180 MB on Linux, 50 MB on Windows |
| Either of them in a sandbox | 60 to 100 MB on Linux, as Docker counts: without the program files, which it can drop |

A long conversation takes more, and so does what an agent starts: a build or a test can take gigabytes. So the app does not count agents, it looks at the memory.

- **Before an agent starts**, there must be 1 GB for it, on top of what stays free for the rest: an eighth of the computer, at least 1 and at most 4 GB. If not, idle agents go first. If that is not enough, the message waits its turn. The session says so, and Stop takes the message back. One agent may always run.
- **Idle agents.** One that has nothing to do stops after ten minutes, and sooner if there are more than four. While files for its next message come in, it does not count as idle. The next message starts it again in the same conversation.
- **Work in the background keeps its agent**, however long it takes: a build, a test or a server that goes on after the turn. Such an agent does not count among the four, so it never pushes out one that just finished, which may still have to make its summary or give the commits of its sandbox. Once that work has ended, it stops like any other. The app goes by the list that [an update](#with-sessions-at-work) uses too. Of a command that may have left something running without a name, it looks whether a program is still there that was not there before: when the command has ended, and then every few seconds, also while the agent works on. A command that surely only writes a text to a file leaves nothing running, whatever that text says. Where it cannot look, as on macOS, the agent stays.
- **The price** is memory: a server that is never stopped keeps its agent, until memory is short. Then such an agent goes too, but only after all others without a turn, one at a time, and the one that rested longest first. If there is enough and only the 1 GB for each agent of the last 30 seconds is lacking, a message waits until those count for what they use, and no work ends for it.
- **If work in the background ends with its agent**, because memory is short, the session needs a new agent, or the agent stops, the conversation says what ended and why. Not after a crash of the app or the computer.
- **When it runs out anyway**, because a command grows while it runs: if less than half of what should stay free is left, all idle agents stop, and then one by one those that only have work in the background. If that does not help within a few seconds, the session that uses most stops, if that is more than 2 GB. It says why, and its files stay.
- **Nothing stays behind.** When an agent stops, all that it started stops too, also a server or a watcher in the background. Claude Code by itself leaves those running. On Windows an agent only begins to run once it is in its job object, so what it starts at once is in there too. After a crash of the app, Windows does this at once, and on Linux the app does it at its next start.
- **A session knows its agent only through one interface** (`internal/agent/process.go`): start, write, read, wait, end, which programs run in it and how much memory they use. No command, file or handle comes through, so that another program can hold the agent. There are two kinds. The app starts the agent itself: that is usual, and always so for a sandbox. Or [a program that holds agents](#a-program-that-holds-agents) starts it, if a person switched that on. The session cannot tell which of the two it is, and the same tests go over both. What was written counts once it went into the input of the agent, and after an error that count is a lower bound. A read confirms nothing.
- **What waits in a session is data, and not a piece of the program that runs**, so that it could be handed on later. A step that is held and a tool of Workmate that is under way are the line that the agent sent. That line is handled again from the start, so the rights are looked at again too. What is looked at after a yes is made from the action, with where its path led when the person saw it. A tool of Workmate whose question is open waits for that answer, under the same name, and does nothing before it. After a yes it is carried out from the start, by the rights of then, and the yes counts once, for [exactly what was shown](#with-sessions-at-work): if it asks anything else, that is a new question. The yes is of that tool alone, but a question does not say which tool asks it. So until that tool used the yes or ended, no other one of that name begins, and of two that both have a yes the second begins after the first ended. If another one of that name began before and is still under way, neither gets the yes when it asks: a person is asked, for that tool once more. An answer that comes, or is lost, before the next app carried anything out waits for the tool. After a no, or if nobody answered, it is not carried out at all, because a newer rule may not ask any more. The agent then gets the words that the tool would have given.
- **The state of a session can be packed**, with Claude Code and with Codex, so that another app goes on with it while the agent runs on (`internal/agent/state.go`). Nothing in the app does that yet, and a session in a sandbox is refused.
  - **Only when it is quiet**: at the end of a line, while nothing of Workmate itself is under way for it. A command, a helper, work in the background and an open question do not matter, and neither does a tool of Workmate that waits for a person. A summary, a stop, the start of an agent and a tool of Workmate that runs do, also one that runs after a yes. Two questions of tools do too: that about a merge, because a no to it also ends what waits to merge, and one that is asked while a different tool of Workmate waits as well, because then it is not known which one asks.
  - **It belongs to one byte of what the agent said**: up to there that was handled. What the app had read further is read again by the next one, so nothing is lost or handled twice.
  - **Each field has one of three places**: stored, made again, or empty when quiet. A test goes through all of them and fails on a new one without a place. The lists are in `state_test.go` of `internal/agent` and `internal/app`. How full the drives are is made again: each app measures that itself, and nothing of it goes along.
  - **No key and no right is in it**, only the ID of the account. The next app decides by its own settings. A question that was open stays one, also of a tool of Workmate and also if a newer rule would allow the step. That an agent is held to one model is stored too. An older state does not say it, and then the next message in a folder that is [kept for some models](#yes-ask-first-or-never) gets a new agent. That an agent goes after its turn, because its folder became kept, is stored too. An app that goes on with sessions still has to look itself at those that are not held, in a folder that is kept now (`Host.Bind`).
  - **It is taken whole or not at all.** It has a number and a hash. The app that makes it opens it first, as the next one would. If that fails, nothing is let go and the session stays where it is. An app reads its own number and the one before; what is broken, too new or larger than 16 MB is refused and changes nothing. A state of Claude Code is never taken for one of Codex, or the other way round.
  - **With Codex** the start takes until it has named its conversation. After that nothing of how it was started is kept, so also no key. A copy of the conversation that it answered a question from goes along, because it still has to get a no to all that it asks.
  - **How that is checked**: recorded conversations are played with another app after each line, and the real Claude Code and the real Codex with the made-up model change app at random moments. Events, state and what the agent gets have to be the same as in one app, and each line that the agent wrote has to be handled once and in order.
  - **How soon a session can be handed on** is measured there too: how often it is quiet within 15 seconds, also during summaries and tools of Workmate that take up to 90 seconds. One try in 25 falls in such a slow step. That is an estimate, because nobody measured it in real sessions, so the check also says up to which share it would be enough.
  - **Now it is counted in ordinary use too** (`internal/agent/tries.go`), until #254 is decided. Then this goes away again, with its file.
    - At random moments, about once in ten minutes of work of each session, the app looks whether the session is quiet, and if not, whether it is within 15 seconds. It only looks, never waits for a lock, and holds nothing up. A turn that waits for a person is work too, and has the same chance. A summary that Workmate makes by itself after a turn is work as well, so it counts as `summary`. So does giving back what was asked, right after one.
    - **Kept** are only numbers, for each day and each agent: the tries, how many were quiet at once or later, and how many were not, by what was in the way: a summary, a tool of Workmate, a question, or something else such as a start or a stop. Two more say how many of those tries began while the session only waited for a person (`waiting`), and how many of these were not quiet in time (`waiting-no`). No text, name, folder, session, account, model or time of day.
    - **Only waiting** is: a question is open, and no step, command, helper or tool of Workmate runs beside it. A helper that itself asks does not run. A command or helper in the background does, and so does a server that is left on. What the session does later in the try does not change it.
    - **How to read it**: the share that was not quiet in time is `(summary + tool + question + other) / tries`. Without waiting it is `(summary + tool + question + other - waiting-no) / (tries - waiting)`. The subtraction is needed because a session that only waits can still be not quiet: a question about a merge counts under `question`, and in `waiting-no`. The two are part of the other columns, so they are never added to them. The file says the same above its table.
    - **Where**: in `quiet-tries.txt` in the folder of the app, a table for a text editor, for 90 days. It stays on that computer: it goes to no server, and is not on the page or in the log.
    - **Not counted**, not even as a number: a session in a sandbox, one with a local model now or earlier, one whose work stays only on this computer, and one in a folder called `private` or anywhere below it. What is not sure does not count either, such as a try in which the app could not look at the session for all 15 seconds. So a session from before this was built never counts, because nobody knows what models it had.
- **It shows.** Each session shows what it uses, and the settings show what is free on each computer and who uses the rest.

A sandbox has its own limit of 4 GB, which Docker holds. When that is full, the kernel ends a command first, and not the agent or its way out, also if the agent is larger than each command. Directly on Windows, an agent with all that it started gets at most half of the memory of the computer, which Windows holds. Directly on Linux there is no such wall yet: there the app looks every five seconds, and a command that grows faster can be ahead of it. On Windows the sandboxes share the memory of the virtual machine that Docker runs in, so the app looks at that one too.

On macOS the app does not see how much memory is free, and does none of this apart from the idle agents.

### When a drive runs low

On a full drive nothing can be kept, and making room takes time. So a person hears of it before that. Workmate itself deletes nothing and runs nothing for it.

| | Getting full | Almost full |
| --- | --- | --- |
| Begins | Under 30 GB free, or a tenth of the drive if that is less | Under 10 GB free, or a thirtieth of the drive if that is less |
| Ends | At 35 GB, a sixth above the limit, so that it does not come and go around it | At about 11.7 GB, also a sixth above |
| The row | Quiet, and a person can hide it | In the colour of what needs a person, and nobody can hide it |
| The dialog | Opens when you press the row | Also opens by itself, once |
| A new session that another session started | Starts | Waits |
| [A notice](#a-notice-on-a-phone) | None | One |

Without the shares a small drive would be low for ever. A GB is 1024-based here, as in Windows.

- **Who looks:** the app, once a minute (`internal/app/drives.go`), because only it sees the real drive. A server in WSL sees a virtual disk, which can have much room while the drive under it is full. A server that is not inside an app looks as often, but only at the drive with its own data.
- **Which drives:** those with the settings of the app, the temporary folder, sessions without a folder, the linked folders and the disk of WSL. That list is made again each hour, and when a folder changes. What is on the network, in memory or on a drive that can be taken out is passed over. A drive that is gone or does not answer gives no row and no error.
- **The disk of WSL** is the file in which WSL keeps a Linux. The app reads in the registry where those of this user are, so it starts no WSL and no Docker. The disk of Docker Desktop is found only if it is noted there too; the app never guesses. An app with [the server inside it](#the-server-inside-the-app) does not look for any.
- **What goes to the server:** all drives when the app connects, and after that only news: another level, 1 GB more or less on a low drive, or other drives or things on them. The server has these numbers only in memory, so a computer that is off shows none.
- **What the page shows:** one row in the first column, for the worst drive, with how many more there are. There is no bar at the top of the page. The dialog lists all that are low and not hidden, with what is on each and what you can do. By itself it opens only on a page in sight that is connected, over no other dialog and not while somebody types. Settings shows the room on every drive, also on one that is hidden.
- **Hidden or closed on one device is so on all,** until that drive has another level. Only a device that may approve can do that. On another one a closed dialog stays closed only there.
- **What the server keeps** is in `drives.json` in its data folder, for each computer and drive: the level at which a person hid or closed it, and whether its notice was given. The notice counts as given also if no device asked for any. It can come again only after there was room up to a sixth above the second limit. What it has of a computer goes when that is removed.
- **Who waits:** a session that another session started and that has no copy and no conversation yet, as long as any drive of its computer is almost full, because it starts while nobody looks. One that a person started begins at once, so that they can clean up, and so does a lead that a person let take over. What began already goes on. The drive of a server elsewhere holds up nobody.
- **Where it waits:** before its copy is made, and before the line for memory. The conversation says why, Stop takes the message back, an update of Workmate does not wait for it, and it starts by itself once there is room.
- **That wait can take days, so it holds up nothing else:** no vault, no [key change](#changing-a-key), and not the stopping of a model after a private thread. Those look at who is on the way to an agent, and leave out who only waits for a drive (`onTheWay` in `internal/app/work.go`). The order closes the gap. They first keep others from beginning, and then look. A session first counts as on the way again, and then looks whether it may go on. So one of the two always sees the other. If its model went off meanwhile, the message is refused.
- **Known limits.** Which level a drive had is only in the memory of who looks. So after a restart between 10 and about 11.7 GB the drive is only getting full, and the wait ends. And while `drives.json` cannot be written, only a server that saw the drive go under the limit gives the notice. If the file can be written again after a restart, one more is possible.

## Speed

Speed is a requirement. Each version is measured on the same computer and phone, and a version that misses a limit does not go out.

| What you notice | Limit | Measured so far |
| --- | --- | --- |
| App: from click to a usable window | 1 second | Linux 0.3 to 0.5 seconds, Windows 0.5 to 4.2 seconds on a build machine. **The first start after installing misses the limit:** 1.8 seconds on Linux, 7.5 on that Windows machine. 0.6 and 0.8 seconds on a real Windows computer |
| Server: from start to serving the page | 0.3 seconds, before the network sign-in | 0.2 seconds to read 200 sessions of 1,000 steps each |
| Phone: opening the session list, second time | 0.5 seconds; the last known state shows first and refreshes after | 18 milliseconds in a browser the size of a phone, not on a real phone |
| Phone: from a message to the answer or the question | None; it depends on the model | On a real phone, counted from when the server has the message: 2.0 seconds to a short answer, and over mobile data 1.7 seconds to a request for approval. Measured once each |
| Phone: opening a session with 1,000 steps | 1 second on mobile data; the last screen loads first, older steps while scrolling | Reading the last screen takes 0.1 milliseconds on the server. Not measured on a phone |
| From the agent's output to the screen on the same network | 50 milliseconds, of which at most 5 in Workmate itself | 0.09 milliseconds median and 0.3 at the slowest 1 percent in the server, on one computer |

The time a model takes to think is not in these numbers. It is far larger than all of them together, so what makes Workmate feel fast is showing each piece at once, not waiting for a whole answer.

## Look

The page is one style everywhere, and every change to it is checked against these rules. `node check/look.js` opens every screen and every state in between on made-up data, on a phone and in the window. It needs no server. It measures the first list, and leaves pictures in `look/` for the second. All of it runs only in the checks of the pull request, in two parts beside each other. A new state is in one of them by itself. Whoever makes a change runs `node check/look.js NAME`, for only the states with `NAME` in their name, and looks at those pictures.

Measured, and a mistake stops the build:

- One left edge for what is under each other. Nothing sticks out of the screen or is cut off without "…".
- Controls next to each other are equally high and level, with at least 6 pixels between them, and with room under the text above.
- Buttons at the side of a row start at its top and do not float halfway.
- On a phone everything you tap is at least 44 pixels high.
- On a phone the message, Send and the way back are always wholly on the screen, also with the keyboard up, files, long text and an update. What is above the conversation gives way first and scrolls, then the conversation.
- At most one main button in a row, a question or a dialog.

Looked at, by whoever makes the change:

- A step that is still to do has a block of its own, over the whole width, under what it belongs to. It shows only what can be done now: a button that began something goes away until it is over.
- What is busy says so, what went wrong says what to do, and what is empty says how to begin.
- What is drawn again stays where it was: the place on the page, what was typed, and what was unfolded.
- A step of the agent is one line: what it used, on what, and how it went. The whole command, the full name of the tool and what came back are under it, folded.
- Space sets things apart before lines do. The spaces, sizes and colours come from the names at the top of the style, not from new numbers.

**Light or dark follows the device, unless you choose one in Settings.** The choice stays on that device and holds before the first drawing. Every colour has both values in one place, at the top of the style, and the bar of the browser takes the colour of the page. The frame of the app window follows the system, and the window is dark until the page has loaded, also with Light chosen.

What an agent writes shows as markdown, also while it comes in: headings, bold, lists, tables, quotes, code and links. It is not to be trusted, so it only ever becomes those parts of the page, never HTML of its own. A picture is not fetched but shown as a link, only web addresses can be clicked, and a link with other words than its address shows where it goes. The check tries to get around this, and tries text made to be slow. A block of code has a button beside it that copies exactly the code.

A new part of the page brings its states to `check/look.js`, with the ones that are easy to forget: busy, wrong, empty, and with long text.

## Language: Go

Chosen: Go. Rust was the other candidate.

| | Go | Rust |
| --- | --- | --- |
| Running speed | Fast enough by a wide margin, see the relay above | Can be somewhat faster and use less memory, because it has no garbage collector |
| Size and memory | Measured, see Size | Usually smaller. Not measured here |
| Network library | tsnet, Tailscale's own and in wide use | [tailscale-rs](https://docs.rs/crate/tailscale/0.5.0) calls itself unstable and unaudited, and sends all traffic through relays |
| Window, tray, folder window | Wails | Tauri, equally capable |
| Driving Claude Code and Codex | Existing open code to learn from | To be written |
| Speed of building | Faster: quick builds, one command for every system | Slower |

Go is mainly faster to build with, not faster to run. The network library decides it: in Rust, the connection would be the slowest and least safe part, and its relays would cost far more time than Go does. If a limit above cannot be met in Go, that one part can be rewritten.

## Updates and signing

**Updates.** The app checks the releases on GitHub, shows that there is a new version and installs it when you agree and no session is busy. Every release is signed with a key of the project, and the app refuses anything else. A container is updated by pulling the new image. App and server accept each other's previous version, so they need not be updated at the same moment.

### With sessions at work

**A script can replace the server, the app or both while sessions are at work.** Each session is stopped between two steps and goes on by itself in the new version. Nothing runs twice, and nothing is ended because a time ran out.

| Phase | What happens |
| --- | --- |
| gathering | All go on. No new helper and no new work in the background begins; the agent hears why. What runs already may take as long as it needs |
| holding | Once no long work is left: no new step begins. What runs may end, for at most 10 minutes. After that all go on, and it is tried again when what was in the way has ended |
| ready | Every agent was stopped at a safe point, the server has all that they did, and nothing goes on between computers. Now the script replaces |
| done, off | Another start of the app linked, or it was called off. Each parked session goes on, once, or waits first if its account [is used up](#a-usage-limit) |

- **Where an agent is held.** Claude Code asks before each tool (`PreToolUse`), and Codex before each command, change and tool of Workmate. During holding that answer waits. A no does not wait. The agent is ended, and does not get a refusal: a model takes a refusal for the wish of the user.
- **A safe point** is: no turn; or no step that runs, while one is held or a question is open; or an agent that only thought for two minutes. A command that runs, a summary, long work, a question in the middle of a step, commits that still have to leave the sandbox, and something for another computer are not.
- **What the agent hears** when it goes on: which steps did not run, whatever its conversation says of them, which steps since its last words have a result, because an agent writes that down a moment after it tells of it, and what was ended for the update. A step that began just when its agent was stopped counts as cut off, as after a crash, and waits for the button.
- **A question** stays open, and is the same one after the update. It can be answered at each moment, on the phone and in the window, also while the app is away. The session waits for the last answer, and then goes on and hears what was approved and what was refused. In a session that another one leads, the [time that a question waits](#coordinator-and-lead) stands still meanwhile, and begins anew after it.
- **An answer counts once, and only for exactly that.** The app keeps of each question a hash of the account, the tool and all that was shown, but not what a model calls a command: that differs each time. The agent does the step again, and the answer is taken off the disk before it counts. So after a crash it never counts twice. If it cannot be taken off, a yes does not count, and the person is asked anew until it can. With two equal steps a yes is only for the one that asked. A no counts in the same way, if the agent tries that step all the same. Anything else asks as always, and the rights of that moment go first. What is left ends with the turn. A question that only the window may approve stays so.
- **What cannot stay** closes and is asked again, and that is never taken for a no: with an older app or server, and if the disk is full. A question in the middle of a step that runs, such as a host for a command, has to be answered first, because nobody can do half a step again.
- **Messages** that people send meanwhile wait at the server. The session that gave work hears nothing of all this, and one report at the real end.
- **A person stops** a parked session as any other one; then nothing goes on. It cannot be deleted.
- **Long work is looked at by who started it.** After 10 minutes, and then every 30, the app asks that session about all of its long work in one question; sooner if there was no sign of life for 10 minutes. It asks beside the work (`side_question` of Claude Code, a copy of the conversation in memory for Codex), so a session that waits for its helper can answer too. The session can do nothing with the question, and does not remember it. It gets what is known: what it is, since when, the last sign of life, the last five steps of a helper, the last 2 KB that a command wrote. That is quoted, as information and no order.
- **One word decides.** *works*: it is waited for, however long. *stuck*, or *endless* (it never ends by itself, and can be started again): Workmate ends that one piece. Each piece has a number that no other question uses, and a word only counts with that number, so an answer never counts for other work. The session hears who decided it and why, in its turn if it has one, and after the update that it can start it again. The server hears of it first, so that this is never lost. If it still goes on 2 minutes later, it cannot be ended, and a person has to choose. All else is no word to end something on: no answer within 2 minutes, or a word that its own reason takes back, such as "stuck: no, it runs well".
- **Who else is asked.** If the session cannot tell, its supervisor is asked the same; if that rests, its agent starts for it, without a message in its conversation. Not if the session is on a local model and that one is not, if its account is used up, or if there is no memory for that agent at once, also because other sessions wait for it. If that one cannot tell either, a person has to choose. The time alone never ends anything.
- **Helpers** count as one piece of long work with all that is in them. Claude Code never tells how the steps of a helper inside a helper went, so those end with that helper.
- **The app stays linked** until it closes. A message that waits behind a turn is given back when its agent stops, and the server has it still. The app asks for it once all goes on, and not before: without a link nobody could write to a session on this computer, and the app would not hear that it has to close.
- **If things go wrong.** The app that goes too early, the connection that breaks, or a server that starts again: what was parked goes on when the app links, and the rest is as after a crash. If the script does not ask anything for 30 minutes, or replaces nothing within 10 minutes after all was ready, the update is called off and all goes on. An agent that Workmate ends for want of memory is not waited for.

**A person can also update at once.** Then nothing is waited for. That can be chosen from the start, or while an update waits, also one that a script began.

- **What runs is cut off**: steps, helpers and work in the background, also what goes on for another computer. Only what Workmate itself does gets 15 seconds, such as bringing commits out of a sandbox.
- **It is a stop, and no crash.** Each session goes on by itself after the update. It hears which steps, helpers and work were cut off, that nobody knows how far those came, and that it has to look at that first. Workmate does none of it a second time. A summary that was being made is not made, and the conversation says so.
- **All else stays as with a normal update:** open questions, answers that were kept, messages, approvals and rights. A step that was held, or that only waited for an answer, did not run, so it is not among what was cut off.
- **It never comes from the server.** The app does this by itself, for who sits there. The server only hears of it, so that the pages can say it, and it works with an older server too.

**The page shows it too**, as one line above everything. It opens to what is waited for: by session, each step with how long it takes, who looked at long work and what that one found. The line is hot when a person has to choose. It never opens by itself, and open it takes less than half of the screen, so that a question in a conversation stays within reach. Afterwards it says which sessions went on, which did not and why, until somebody closes it, also after a new start of the server.

- **Three buttons do what the commands do**, through the same code: Stop this is `update stop`, Wait on is `update wait` after a 4, Call off is `update cancel`. Beginning one, or not waiting any more, is only for [the button in the window](#the-update-button).
- **Who may press.** Each device sees it. Only a device that may approve has the buttons, and the window of the computer that is updated. The server refuses each computer that runs agents. From the window they go through the app, which signs them, and not while a session uses the desktop there.
- **Two people at once.** Each press names the update that was seen. If that is over, or somebody chose already, or that step is being stopped, it is refused with that reason. What does not end can be stopped again after 30 seconds.
- **An open page is nobody who waits.** Only the script, and pressing Stop this or Wait on, count for the 30 minutes. After Wait on they begin when the person is asked again, so that this one can still choose without a script. Pressing it once more before that puts nothing off. Once all is ready, the 10 minutes stay 10 minutes.

The script uses the program of the server, on the server itself. On a computer where agents work, a command with `workmate-server` and `approve`, `remove` or `update` asks a person, and so does one that starts `workmate-update`, or that only names [`workmate-release`](#how-the-owner-releases), because that needs no words to begin. That reads text, so it is no wall. Only where commands [go on by themselves](#who-goes-on-by-themselves), what just reads goes on:

- That is a fixed list in `internal/kinds/server.go`: `devices` and `update status`. They show the linked devices with their owners, and how an update is doing: what it waits for, with the title of the session and the command or question itself. Nothing in it is to sign in with. Of a [session on a local model](#models) `status` and `wait` only say that one is at work, waits for an answer or went on, because an outside model can read it: no title, tool, command, question or reason. A session that is gone counts as one on a local model. Asking for the status counts as somebody who follows the update, so that is not called off meanwhile. `update wait` is not in the list, because it can say in the name of a person that it may wait on.
- It counts only if it is known in full: these words and no others, also through `docker exec` and `docker compose exec` with options for the screen, the project or its file, and in `bash -lc` or `wsl -e`. The rest of the line goes by its own rules.
- The whole line asks if it names the program in any other way, gives a word another meaning, such as with a function or an alias, or has a shell carry out what it reads.

| Command | Does | Exit code |
| --- | --- | --- |
| `workmate-server update prepare [NAME]` | Begins. The name of the computer, if more than one is linked | 0 begun, 2 not possible |
| `workmate-server update wait` | Shows what it waits for at each change, until there is an end | 0 ready, 1 called off, 4 a person has to choose |
| `workmate-server update status` | Shows it once, as JSON, also which sessions went on and which did not, and why | 0 ready or done, 1 off or none, 3 waiting, 4 a person has to choose |
| `workmate-server update stop ID` | Ends that one thing, because a person says so. The session goes on, and hears after the update to start it again | 0, 2 unknown |
| `workmate-server update cancel` | Calls it off | 0, 2 there is none |
| `workmate-server update quit` | Asks the app to close, so that it can be replaced. Only once all is ready | 0, 2 not ready |
| `workmate-server update back WHY` | Lets the pages say that the new version did not work and the old one is there again | 0, 2 there is no update |
| `workmate-server update unfinished WHY LEFT` | The same if not all of the old one is there again, with what is not. If the app was put there with the button, that button stays, and pressing it goes on with going back | 0, 2 there is no update |

They give 5 if the server does not answer. **A person has to choose** when no session in charge can tell how long work goes, when work that is stuck cannot be ended, after three times holding in vain, or when the computer is not reachable. With an app that does not let the sessions look yet, that is for all long work after 10 minutes. `wait` and `status` show who looked, and what it said. Then `update wait` once more means: wait on, and ask me again in 30 minutes.

1. `update prepare`, and `update wait` until that gives 0.
2. Replace the server, the app or both, within 10 minutes. For only the server: `update cancel` afterwards.
3. After replacing the app, ask `update status` until the phase is `done`. The code alone does not say it: `ready` gives 0 too, and for a moment that is still the phase while the new app already counts as linked.

The app from before this version cannot do this, so that one is replaced once with all sessions quiet.

**`workmate-update` does those three steps**, on the computer with the app, and puts the old version back if the new one does not work. The [README](../README.md#update-it-while-sessions-are-at-work) says how to use it.

- **The app, the server or both.** What is left out is neither replaced nor put back. For the server it carries out the commands that the person gave, and does nothing in Docker by itself, but for [a release](#a-release-and-the-server-in-docker). No command comes from the page or the server.
- **It works when** the new server answers and the app links to it within 2 minutes, and when the new app links and stays for 5 seconds. A new app that ends or does not link in that time does not work.
- **Never without an app.** The new one and a copy of the old one are laid beside its place before anything is touched, so a full disk shows then. Each comes in place in one step of the file system. Once the new one works, the old one is kept beside it as `.before`, and a person can give that file as the new version. Until then what was kept earlier is only read, so an update that is called off or fails takes nothing away.
- **Only its own computer.** More than one can be linked to the server, and the server leads one update at a time. The program takes the name of this computer from the settings of the app, and only an update of that one counts for it. As long as another computer is being updated, it does not begin, and it never ends or calls off something there.
- **Cut off at any moment**, it goes on after a next start: each step is in `replace.json` in the settings before it is done. That file also says afterwards how it went. No command that a person gave and no output of one is in it. Only one runs at a time.
- **Without a person** it goes on too, with `-apart` also without its window. What takes long is then for the page: it never says to wait on in the name of a person.
- **The helper for [Admin](#administrator-rights-on-windows)** beside the new app comes along, once that app works. Its hash is kept with a version that was put ready, like that of the app. Of [a release](#how-a-release-is-made) only the one that its signed list names comes along. Of any other version only the one that the new app names: with another one nothing is replaced or put ready, and if the app names none, it is replaced without its helper.
- **A version can be put ready** with `-ready`. That replaces nothing, and is what [the button](#the-update-button) starts with `-go`.
- **Never from a session**, also not to put a version ready. A command that names it asks a person, also where commands [go on by themselves](#who-goes-on-by-themselves). If it is started all the same, it refuses when it sees that a session did so:
  - All that a session starts carries a sign: whatever agent it has, on Windows and Linux, and also a command that it gives to another computer. The app does not carry it, so what the app itself starts for a person can go on. There is no word or setting that lets a session through.
  - The sign is in the environment, and also where clearing that does not take it away. On Windows all of it is in one job object, which nothing in it can leave. On Linux the program looks at everything above it, up to the agent, and a command from another computer holds a file open.
  - **This is no wall.** A session directly on the computer has the rights of the person. It is not seen when the session lets something else start the program that was not started by a session: the task scheduler or a service, WMI, a command [as administrator](#administrator-rights-on-windows) that hides it, `systemd-run`, `cron`, `ssh` to the same computer, or a window that is open already, also through [the desktop](#the-desktop). On Linux it is not seen either when an agent clears the environment and also ends all that is between it and the program. A copy of the program that was changed looks at nothing. A sandbox does not reach the app at all.
  - A terminal that a session opened counts as the session. Start the program from one of your own.
- **An app that is its own server** is asked through a socket in its settings, `server/admin.sock`. It opens that once it holds the lock of its folder, and only for who has the rights of the person on that computer. It knows updates and nothing else: listing, letting in or removing a device is not there. App and server end and start together, so the socket goes and comes with them, and silence there is no failure for the first 5 minutes. If it cannot be opened, for example because the path is too long, `workmate.log` says so, and the app works on without updates of this kind.

### A program that holds agents

`workmate-holder` is a small program that has to keep agents going while the app is replaced. **It does not do that yet:** agents can start in it, but the app does not let one go or take one over, so an update still stops or pauses sessions. That is the next step of #254. Only Windows has it. The code is in `internal/holder`, with the side of the app in `client_windows.go`, and what the app does with it is in `internal/agent/process_holder_windows.go` and `internal/app/through.go`.

**The switch** is "Sessions go on during an update" in the settings of the window on that computer. It is a trial, off at first, and says that it is not finished. It is of that computer alone: a phone does not show it, and no session, server or change of the setup can turn it. It counts for agents that start after that, directly on the computer; those in a sandbox stay with the app. Neither way needs a restart.

| | |
| --- | --- |
| Off | As if there were no holder: no file, no folder, no program. A holder that still has agents ends with the last of them |
| On | The holder starts at once, and after a restart of the app with its first agent, so the app opens as fast as before |
| The app closes, crashes, is updated or starts again | All that ran in the holder ends with it, within five seconds, and sessions go on as after any other stop |
| The holder cannot start, ends while an agent starts, or does not answer in time | That agent starts the usual way, and the next ones too. The settings say why, and `workmate.log` too. After five minutes, or with **Try again**, the app tries once more |
| The holder ends while agents work | Each is an agent that ended by itself: nothing goes on by itself if something was open, and no question gets an answer |
| It hangs while agents work | An action on an agent waits at most 2 seconds for it, and letting one go waits for nothing. Once a question of the app has no answer after a minute, or nothing of a message goes through for 10 seconds, the app ends the holder, with all its agents. A large message to a slow holder goes on for as long as something of it goes through. Closing the app ends a holder that hangs within about 3 seconds |
| Nobody knows whether a message arrived | It counts as arrived, so it is never given twice. The turn then ends with its agent, and a person sees that |

**The app carries it, packed.** `go generate ./cmd/workmate` builds it and packs it, and after that the app is built; the checks and the README do the same. The same source always gives the same file, so `go run ./internal/packed/make` with the file of an app can say whether that carries what the source gives now. The checks do so before anybody can take the app from there. A build without it works and says so at the switch.

**On disk** it is in `holder` in the settings, under a name with its hash. It is written whole or not at all. Before each start the app looks at the hash while nobody can write or replace the file, and that lasts until it runs. A file that differs is replaced and never started. It starts by the path where Windows says that this file is; if the folder of the settings has a name that Windows would read in another way, it does not start, and agents start the usual way. At its start the app removes those that nobody uses.

**An older Workmate** does not know the switch. It drops that setting when it saves its settings, so after going back and forward it can be off again. It also leaves the folder `holder` where it is, until a newer one tidies up.

- **What it does:** it starts an agent when the app says so, keeps its input, its output, the end of its errors and its job object, counts bytes and messages, and tells memory, programs and exit code.
- **What it never does:** answer a question, start something by itself, choose a program, a folder or a limit, or open data of Workmate, the network or a log. It has no code for any of that. Of what an agent says it only looks where a line ends. A test looks at what it takes in: `golang.org/x/sys` and the standard library, without `crypto`, which costs 32 MB of memory. Its own code uses no `net` and no log, and of `os` only a short list that opens no file to read or write.
- **A start** goes on beside all else, because Windows can hold one up, for example while a virus scanner looks. One that is late or fails, fails alone. If the app ended it or left meanwhile, the agent never runs.
- **Output** stays there until the app says up to which byte it handled it. The app says so after each line that is really handled, and not when it read one. With 8 MB of whole lines that are not handled, the agent waits. A longer line comes through whole; at 128 MB the agent is ended, with that as the reason. After an agent was ended, only what it wrote just before that is kept, and its output is closed after a second.
- **A message** to an agent has a number, is at most 64 MB, and is taken whole or not at all.
- **Letting go:** the app leaves a package of at most 16 MB with the agent, for one byte of the output and one number of the input. The holder takes it only if both fit with what it counted, and gives it back exactly as it was. The next app **claims** the agent and reads on from that byte. Claims are counted, and after one the package is gone. The count shows that somebody claimed, and not that somebody linked or read a package.
- **Numbers:** the holder says first which number it speaks. An app reads its own and the one before. If it does not fit, nothing in the holder changes.

| The end | What happens |
| --- | --- |
| The line to the app breaks without a word | All agents that this app had end at once, with all that they started. One that was let go, and that this app did not claim, goes on waiting. #254 said that all agents end then; this was changed, because else an app that does not work could not be replaced by the one before |
| Nobody claims an agent that was let go | It ends after 30 minutes. Time that the computer sleeps does not count, and an app that only links gets no more time |
| The holder itself ends | Windows ends all its agents, through their job objects |
| No agents and no app | The holder ends by itself |

**Who may link** is decided at the pipe, by Windows and then by the holder:

| | |
| --- | --- |
| Another user, another computer, a program with fewer rights | Refused by Windows |
| A program in the job object of the sessions, as an agent and what it starts are | Refused by the holder. That is a check on what Windows shows of a program, and no wall between programs of one user |
| A program that does not run from the file of Workmate | Refused by the holder, by the same kind of check |
| A second app, or a second pipe with that name | Not possible: Windows allows one |

The holder makes the name of its pipe itself, from random numbers, so nobody can have it before. The app looks from which file the program at the other end runs, and does not let it act as the user.

What this does not stop is under [Safety](#safety).

The tests end the app hard at random moments, until 100 times another app went on: no line, message or question was lost or there twice, and where the agent had not been let go, nothing was left of it.

### The proof of a release

**Built, and not used yet.** No build has a key, so each release is refused with "no key", and the app does not look for one: `release.Looks` is off. All of it is in `internal/release`. How the app will look is under [How the app finds a release](#how-the-app-finds-a-release).

A release has one small file, `release.signed`: a line with its form, the name of the key and the signature, and then a list as JSON. In the list are the repository, the version and its number, the commit and its time, what is new, and of each file the name, what it is for, the system, the size and the SHA-256, packed and unpacked. The signature is Ed25519.

- **In this order**: the size of the list (at most 256 KB), the signature, the name of the repository, the form, and the number. Who asks for the list gets nothing of it before the signature is right, only that it is refused.
- **Only for this.** The words `workmate release 1` are signed with the list, so nothing else that the same key signed can pass for a release.
- **A file name is only a name**: letters, digits, dots, hyphens and underscores, without a folder, and none twice, also not with other capitals.
- **The number follows from the name**: `2026.12.28` is 2026122801, and `2026.12.28.2` is 2026122802. A build gets only the name, with `-X` in `server.Release`, so the two cannot differ.
- **No way back.** A release has to be higher than the one that runs, and not lower than the highest that was ever proved on that computer. That highest one itself may be looked at again, because it is proved once more before the button and before the update.
- **An own build** has no number. It is offered a release only if the commit of that is newer than its own, which Go writes in the program (`vcs.time`). One that does not know its time is offered nothing.
- **The keys and the address are fixed in the program.** Only a build can give others, with `-X`, for a test. There is no setting and no variable in the environment for them, and only `127.0.0.1` may be without https.
- **No weak key.** A few public keys, such as 32 zero bytes, take signatures that anybody can make. A build with one of those, for example as a placeholder, trusts no release at all.
- **The form stays readable** for apps that people have. A list may get more fields. Another form gets a file of its own beside this one.

### How a release is made

`.github/workflows/release.yml` builds, signs and publishes a release. Nobody at GitHub is asked for a yes. In Workmate a person still presses Update.

- **By hand**: the button **Run workflow** at GitHub, or `gh workflow run release.yml`. Workmate [asks a person](#who-goes-on-by-themselves) before an agent does that. It releases also if nothing changed for people. If it cannot, the run fails and says why.
- **At night**, at five hours, because `main` can still be busy and GitHub often starts late. Only after a first release by hand, only if something changed for people since the last one, and not if there is a release of that day already. Else it ends well, with a notice.
- **Both only** on `main`, with green checks of that commit, also those of the night. A run of before that is started again stops if its commit is older than that of the last release.

| Job | What happens | What it may |
| --- | --- | --- |
| `look` | Whether it may begin, whether `keys.go` has the key, and what is new | Read |
| `linux`, `windows`, `image` | `check/build.sh` builds the programs and the image, as in the checks, now with the name of the release in them. `check/keeper.sh` builds the [keeper](#vaults), which has no name in it | Read |
| `list` | `internal/release/make` packs the programs, and writes the list with the size and the SHA-256 of each | Read |
| `sign` | The `openssl` of the computer signs the list | Read, and use the key |
| `prove` | The code of the app proves `release.signed` with the keys of this commit, and each file with the list | Read |
| `publish` | GitHub attests each file: which workflow made it, from which commit. All files go in a draft. If each is there with its hash, the draft becomes the newest release | Write |

- **The key** is a secret of the environment `release` at GitHub, which lets only `main` in. So another branch, a pull request or a fork does not get it. Its public half is in `internal/release/keys.go`, with the name `github`. There is no key yet, and until then the workflow stops before it builds.
- **Making it** is done once, with `go run ./cmd/workmate-release-key`, by the owner or by a session after their yes: a command that names it asks a person each time, as for `workmate-release`. It makes the environment, looks whether only `main` gets in, and stops if not, or if there is a key already. Only then it makes the key, in memory, hands it to `gh`, and prints the public half. Nobody has a copy: if it is lost, or replaced with `-replace`, everybody installs once by hand.
- **The job with the key** has no checkout, installs nothing and starts nothing that was built. The list is only data there. The key goes to `openssl` through a pipe, so it is in no file and on no command line.
- **What is signed is built with fixed versions**: each action by its full commit, Go by `go.mod`, modules by `go.sum`, images by their hash, and the compiler and libraries for Linux from the archive of Ubuntu as it was on one day. Nothing comes from npm, or from a file or cache of the checks. Only what is on the computers of GitHub itself is their choice, such as Docker, Git and `openssl`. A newer version is a change of those lines.
- **A test holds the workflow to all of this**, and tries for each rule whether it sees a mistake: `internal/release/make/workflow_test.go`.
- **Nothing half.** If something fails before the last step, the draft is taken away and nobody sees a release. What a run that was cut off leaves, the next one removes. It removes only drafts that this workflow made, and never changes a release that is there.
- **The name is the day**, by the clock of UTC, and always higher than that of the last release: `2026.12.28`, then `2026.12.28.2`. A name that is a tag already is passed over.
- **What is new** comes from the titles of the merged pull requests since the last release: `feat` is new, `fix` is repaired, the rest is left out. A line `News: ...` in the text of a pull request takes the place of its title, also for another kind, and `News: none` leaves it out. At most 50 lines of each, and 160 letters a line. The news of up to 19 releases before it come from the list of the last one, if that is signed with a key that this version trusts. The oldest are left out if the list would be too large.
- **A title is text of somebody else.** It goes only in files, never in a command or in what GitHub fills in. On the page at GitHub it shows as it was typed, and calls nobody. Its author can still change it after the merge, until the release is made.
- **The files**: `workmate.exe`, `workmate` and `workmate-admin.exe` for who installs it for the first time, and packed for updates `workmate-windows.zst`, `workmate-linux.zst`, `workmate-update-windows.zst`, `workmate-update-linux.zst`, `workmate-admin-windows.zst` and `workmate-server.tar.zst`, the image as `docker save` gives it. Also `workmate-keeper-windows.zst`, which an app takes only from the one release that it knows. And `release.signed`, the list with its signature.
- **The name has to arrive.** A wrong name would count as an own build without a word, and so would a name that the linker left out. So `check/build.sh` refuses a wrong one, and looks in the app and in the server, also in the image, whether the name is there. An ordinary build has none.
- **The checks make a release too**, of the programs that they built, and prove it with a key that is made in that run. The scripts of the workflow run in a test with a made-up GitHub, where each call fails once. What only `main` can show is the attesting and the publishing itself.
- **What the signature says:** this workflow made it, from a commit of `main`. Who can act as the owner at GitHub, also an agent that uses that account, can put something on `main` and release it. The checks look for faults, and not for bad intent. The owner chose this for as long as only the makers use Workmate. An own key is looked at again before others install it. That takes two releases: one of the workflow that trusts both keys, and then one that the owner signs.

### How the owner releases

**Built, and not in use.** The [workflow](#how-a-release-is-made) releases now. This stays for when the owner has an own key again: that is not in `keys.go`, so no app takes what it signs. `workmate-release` is a program for the owner of the project, in a window of its own. It does all with `gh`, as that is signed in there. It works on a draft that nobody signed yet, with the list in `release.json`, and the workflow does not leave one any more.

| Step | What happens |
| --- | --- |
| Look | It takes the newest draft that the workflow made. It has to be newer than the newest release, and its name may not be a tag yet |
| Check | Each file is downloaded and compared with the list. For each one, and for `release.json`, `gh attestation verify` has to prove: this repository, `release.yml` on `refs/heads/main`, the commit of the draft, and a computer of GitHub. A file more or less, one that is half, or a name that an app refuses, ends it |
| Show | The version, the commit, the files, what was the release before it, and every line of what is new that will be signed, also of older releases |
| Password | It opens the key in memory. Three tries, and only Enter stops |
| Sign | `release.signed` goes in the draft and is read back. Then `release.json` goes away |
| Page | The title and the text at GitHub are set from the signed list: the version, its lines of what is new, and a link to all changes since the release before it |
| Release | It looks at the draft once more. Only if each file is still the one that was checked, and the title and text are those that were set, it becomes the release |

- **What is signed is what was shown.** The list stays in memory from the one to the other. A line with something in it that does not show, or that turns the text around, is refused and not cleaned: else the owner reads something else than what is signed. That is all that Unicode lets programs leave out, such as fillers and variations of a letter, each blank but the plain space, and an accent without a letter before it. The draft of the night is made with the same function, `release.Line`, which takes these out. So an emoji in a title does not stop a release.
- **The page is never that of the draft.** Who may write in the repository can change the title and text of a draft, so both are replaced and read back. They are sent once more in the call that makes it a release, so nothing comes between. `release.Page` makes the text, for the draft too.
- **By its number, never by its name**, because a nightly run can put another draft with the same name in its place. Then nothing is released, and it says to start again.
- **Cut off at any moment**, the next start looks how far it was and goes on. The same key signs the same list with the same bytes, so what is there already is seen. If only `release.signed` is left in the draft, that has to be of this key. There are never two releases of one name. A test cuts it off before and after each call.
- **Two keys**, made at the first start: one to release with, and a spare one, whose file goes to a place that the owner chooses. Each has a password of its own, of 12 letters or more. If the first one is lost, the program asks where the file of the spare one is. It makes no new ones once Workmate has keys, because the apps would refuse those.
- **The key file** holds the key with AES-GCM under the password, through Argon2id with 256 MB and four rounds. All else in the file is protected against changes too. It is in `workmate-release` in the folder for settings of that person, never in a repository, and it never replaces a file that is there.
- **The password** is typed in the window without showing. It goes nowhere else: not to `gh`, a file, an argument or the environment. So the program takes no words, and refuses if nobody can type.
- **A key that the program does not know signs nothing.** It then shows the two public lines for `keys.go`. After they are in there, the program has to be built again.
- **Not from a session**, in the way of [`workmate-update`](#with-sessions-at-work). A command that names the program, or the folder with its keys, asks a person each time, and one that is seen to start it counts as [a release](#who-goes-on-by-themselves). Working on its source does not ask. That is no wall: a session directly on the computer has the rights of the person. The password is what it does not have.
- **None of it is in the app.** That shares the package `internal/release`, and `check/build.sh` looks whether this part stayed out.
- **What is left:** the program is as good as the computer and the copy of the source from which it was built, and `gh` is trusted for what it says about an attestation. A signature says that the owner chose this version, not that it is good.

### The update button

Under the list, with New session and Settings, there is a button **Update** as long as a version is ready. While an update goes on the same place says so, and leads to the line above everything. Without either there is nothing.

**A new version is only what was put ready on that computer:** by a person, or by the app from [a release that it proved](#how-the-app-finds-a-release). The own build script of a person does it with `workmate-update -ready`, which writes `offer.json` in the settings: where the new app is, its commit and its hash, the commands for the server as the person gave them, the hash of each file that those name, and the hash of the program itself. The page and the server hear only the commit and when it was put ready, and nothing that they send can change any of it.

- **It asks the server first**, as the start of an update does, because a button that can only fail is none. Nothing is written if there is no way to the server, if that does not answer, or if the app of this computer is not linked to it, also not within 15 seconds. It then says why, and what was put ready before is not touched. An app that is its own server is asked through its socket, so that one needs no `-server`.
- **The hash is looked at again** when the button is shown, when the program starts, on the copy that is laid beside the app, and on that copy just before it takes the place of the app. The files that the commands name are looked at once more when all sessions of that computer are stopped. If anything changed, nothing is replaced, and it has to be put ready again. What a command itself fetches or starts, such as an image of a container, has no hash here.
- **No button** if the version that is ready runs already, if it is for another app, if anything in it changed, or without the program. A file that cannot be read for a moment, because a virus scanner has it, says none of that: it is looked at again every few seconds.
- **Two choices.** "Update when the steps are done" is the update as above. "Update now" waits for nothing. Above them stands how many sessions are at work now, and that their step is cut off. With nobody at work both would do the same, so there is one button, **Update**. It is the first of the two: a session that begins meanwhile still ends its step.
- **Of a release they say more**, out of its signed list and only once that is proved: its name, three lines of what is new, how many more there are, and whether the server in Docker is replaced too. An own build has none of that, and its choices look as before.
  - What is new is counted from the version that runs, so who skipped some sees those too. First comes all that is new, then what was repaired. An own build has no number, only the time of its commit: a release of that same day counts as new.
  - **"The server in Docker on this computer is replaced too"** stands right above the buttons, each time that an update can be started from there, and only if `offer.json` says that `workmate-update` will do so. The owner allowed that replacing on this condition.
  - The lines are text of others. They go in as text, never as HTML or Markdown. The app sends at most 3 of at most 160 letters, and the server cuts what a computer sends to the same.
  - The link goes to the page of that release at GitHub. The page makes it from the name, and only if that has the form of one.
- **If the app says no** to a press, its sentence stands in the choices, and stays there if the version is gone meanwhile.
- **Only in the window of the app on that computer**, and not while a session uses the desktop there. Every other device sees that there is a version, what is new in it, whether the server there is replaced too, and where it can be started. The server has no way to begin one: it refuses that for everybody, also for the window. So no phone, no computer that runs agents and no session can do it through the server.
- **The app starts the program**, which goes on when the app closes. It looks itself whether a session started it, so the button is no way around that.
- **Pressed twice** does nothing more. A version that is put ready while an update goes on stays ready for the next one.
- **If it went back**, the line says "The old version is back" and why, and the choices say why the last try did not work. The version stays ready, so that a person can try again or put another one ready.
- **What is left:** this is as strong as the rights of the person on that computer. A session that works [directly on the computer](#who-goes-on-by-themselves) can write in the settings, or replace the app itself, without any button. The window is closed for developer tools in the releases, and a page that a session made cannot reach the app.

**A signed release can be put ready too**, with `-ready -release FILE`: a `release.signed` with the files of the release beside it. `workmate-update` fetches nothing. The app starts it this way with [a release that it found](#how-the-app-finds-a-release), and a person can do it too. It needs a build with a key, so until there is one every release is refused. An own build needs no key.

1. The list is read once and proved, as under [The proof of a release](#the-proof-of-a-release). Until then nothing of the release is unpacked, started or shown.
2. The number has to be higher than that of the release that runs, and not lower than the highest that was ever proved here. **Equal to that highest one is allowed**, because a release is proved again at each look; only lower is refused. The highest one is in `releases/seen.json` in the settings. If that file is there and cannot be read, every release is refused.
3. The packed app and the packed `workmate-update` for this system are read. Of each, the size and the hash are looked at, then it is unpacked in memory up to the size that the list says, and then size and hash are looked at once more.
4. Both, and the list, are written from memory to `releases/` in the settings, in a folder with the name of the version and under names that no list can choose. What happens afterwards to the files that were given does not matter.
5. The server is asked, as for an own build. Then `offer.json` gets the place and the hash of the list too, and the release of before is taken away.

- **Proved again** by the app before it shows the button, and by `workmate-update` when it starts: the signature, and that both programs are those of the list. The number is looked at once more by the app, and by `workmate-update` just before it begins. That comes after repairing an update that was cut off, because by then the release itself can be in place.
- **Which release runs** is not in the file of the app: with `-trimpath` Go writes down the time of the commit there, and not the name. So the app hands its name to `workmate-update`, with `-running`. An older app does not. Then it counts as an own build, and a release has to be of a later commit.
- **The version and what is new** are only in the list. A copy in `offer.json` would be text that nobody signed.
- **An own build that is ready stays** if its commit is later than that of the release. Else the release takes its place. A person can always put an own build in the place of a release.
- **An app from before this** also shows the button, because it knows the hashes and not the list. The `workmate-update` of the release, which it starts, proves the list.
- **Names in a list**: those that Windows keeps for devices are refused, such as `NUL`, and those that Workmate uses in `releases/`: `release.signed`, `seen.json` and the name of a version.
- **A server in Docker** on the same computer is replaced too, see [below](#a-release-and-the-server-in-docker). With `-server` only the app is replaced, and the server only by own commands in `-replace` and `-back`.
- **What remains unprotected.** On Windows nobody can change the `workmate-update` of a release between the look at its hash and its start. On Linux a program with the rights of the same person can, in that instant, and on both systems it can change the app between putting it in place and starting it. Such a program can also write an offer without a list, take away `seen.json`, or replace the app itself. So the signature keeps out what comes from elsewhere, and is no wall against what already runs as that person. It tells who signed the list and that the files are those in it. It does not tell that they are without mistakes, or that there is no newer release.

#### How the app finds a release

**Built, and switched off.** The code is in `internal/app/releases.go`. As long as `release.Looks` is off, or the build has no key, nothing is asked and Settings has no line for it.

- **Where**: `releases/latest/download/release.signed` of this repository, one small file. No API and no account. The files come from the release that the list names, so one that comes out meanwhile does not mix with it.
- **When**: 2 to 10 minutes after the start, by chance, then every 6 hours. An hour later if it failed: no connection, a disk that did not take it, a version that cannot be put ready here, or an update that is not over. **Look now** in Settings can be pressed once a minute. It goes by the clock of the computer, so time that it slept counts.
- **What is sent**: `User-Agent: workmate`, and nothing else. No version, name, number, cookie or sign-in, and not where it came from. GitHub sees the IP address, and Settings says so.
- **Never** when it is switched off, on a computer where nobody chose yet where the work is, and in an own build that does not know from when it is.
- **Only to GitHub.** It goes on to another address only with https, and only if that is `github.com` or under `githubusercontent.com`.

| Step | What has to be right |
| --- | --- |
| The list | At most 256 KB, then all under [The proof of a release](#the-proof-of-a-release). Only after that the version may be shown |
| What is needed | The app and `workmate-update` for this system, the helper for Admin on Windows, and the image if the work is on a server |
| Each file | It stays in memory until its size and hash are right, packed and unpacked. Then it goes to `releases/VERSION/`, packed. So what was cut off leaves nothing behind, and what is there already is not fetched again |
| Put ready | The list and the unpacked `workmate-update` are written, `seen.json` is raised, and that program is started with `-ready -release`. It proves all of it once more and writes the offer |

- **Refused** is whatever is not right in the list or in a file, one that is larger or smaller than it says, a lower number and an address that is not of GitHub. What was fetched of it is taken away, and Settings says it in one red line. There is no way to go on all the same. A release that was ready stays.
- **It cannot be put ready here**, such as with a server elsewhere: Settings shows the sentence of `workmate-update`. The files stay for the next look.
- **An update that is busy** is left alone: nothing is fetched, put ready or taken away until it is over. Busy is one whose program runs, which then has the lock on `replace.lock`. What `replace.json` says does not count for that, because [one that was cut off](#an-update-that-was-cut-off) stays in there too. While a release is being put ready, a press on Update is refused for that moment.
- **Switched off**, a download stops, and a release that is ready goes away with its files. If an update was cut off halfway, that is ended first. `seen.json` stays. An own build that is ready stays too.
- **Kept on disk** are the switch and what is ready, and nothing of a session. So a next app, also one that goes on with sessions, looks anew.
- **One release is kept.** Packed files go once it is ready, but for the image, which the update needs.
- **No setting and no variable leads elsewhere.** A test build has its own address and key, through `-ldflags -X`. A proxy of the system or of `HTTPS_PROXY` is followed, as some networks have no other way out: it changes neither the address nor the key, and https and the signature hold behind it.

#### An update that was cut off

The power can go, or somebody ends the program that updates. The app then ends that update by itself: 30 seconds after its own start, or as long after that program was ended. It starts the program with `-go` and the same ID, exactly as the button does: the list is proved, and on Windows nobody can change the program between the look at its hash and its start. The code is in `internal/app/cutoff.go`.

| Cut off at the step | What the app does | How it ends |
| --- | --- | --- |
| `waiting` | Nothing. No part was replaced, and nobody asks for that update now | The release is still ready, with its button |
| `server` | Starts it once the computer is linked, or after 10 minutes: Docker can still be starting | The old server is back |
| `app` | Starts it once the computer is linked. Without a link the new app would count as one that does not work | The new app stays if it is in place, or else the old one |
| `goingBack` | As at `server`, and only when no session is at work: the new app can still run, and is ended then | The old version is back |

- **Once** for each start of the app, and at most three times for one update. That number is kept in `releases/cutoff.json`. If the program itself said what is not back, it is not started again without a person.
- **Only a release without a command of a person in it.** An own build, and what was put ready with `-server`, `-replace` or `-back`, is for a person: those words are in no signed list.
- **If it is not ended**, Settings says so in one sentence, and the app looks for releases all the same. A release that is put ready then ends it first, once a person presses Update. Only if the command that puts the server back is in what is ready, no release takes its place.
- **What it needs to go back** stays. The app touches neither the files beside it nor `replace.json`, and what is ready is not taken away before the update is over. That program takes it away only after it wrote down that it is over.
- **A new app that does not start** ends nothing. Then a person has to start the program again.

#### A release and the server in Docker

**Tried with a real Docker on Linux only, at GitHub.** The job `linux-install` does so with both ways in which Docker keeps images, and also cuts it off there; see `check/release_test.go`. Docker Desktop and Docker in WSL were not tried. Where the work is on a server, `workmate-update -ready -release` finds that server in Docker on the same computer and puts it ready with the app. Nobody writes a command for it. The code is in `internal/replace/docker.go`.

**Which container.** Docker is found in the way of the [sandbox](#sandbox), so also in WSL. All of this has to be true, or nothing is put ready and one sentence says what does not fit. The way with own commands works then too:

- The `docker` command leads to this computer itself, through a socket or a pipe, and has Docker Compose.
- Docker Compose made the container for the project `workmate` and the service `server`. There is one, and it runs.
- The server in it knows this computer by its key. That is looked up in its `devices.json`, which has only the hash of the key. The app also has to be linked to it.
- It was made from a folder with `compose.yaml`, and Docker Compose can still read that. Other files that were given beside it, and those with settings, are used again.
- `docker compose config` gives the same name on the network, volume, network of Docker and limits as the container has. The limits are the memory, and also whether it is read-only, has rights of the system, or publishes a port.
- The image has the name that Compose gives it, `workmate-server`.
- Compose would make this same container again. For that the label `com.docker.compose.config-hash` of the container is compared with `docker compose config --hash server`. That hash is of all that is in the service, such as a mount, a user, a device, a command or a value out of `.env`. If a file changed since the server was made, that could give it rights that nobody saw, or take a working server away.

**What that hash does not tell**, by the source of Compose, is looked at by itself. It leaves out `build`, `pull_policy`, the number of containers, `depends_on` and `profiles`. Of volumes, networks, secrets, configs and models it has only the name. So `pull_policy` may not fetch an image, there is one server, a volume and a network have to be the ones that the container has, and a server with secrets, configs, models or `volumes_from` is not replaced. `build` and `depends_on` do nothing here. Another service in the file is not compared, so it is not started either.

**When the hash differs and nothing is wrong**, making the server again once by hand solves it: `docker compose up -d`. It can happen with another version of Compose. With one from before 2.24 it happens at each update after the first, because `--no-build` counts in the hash there. Many versions of Compose cannot compare a server with `env_file` or with a variable without a value, so that is not replaced; `compose.yaml` of Workmate has neither.

**Which image.** It is a file of the release, for the system that Docker says it has. `releases/` in the settings keeps it packed.

- Its size and hash are looked at when it is put ready, by the app at each look, and against the signed list just before it is loaded.
- A name says nothing of what is in an image, so its ID counts, which is a hash of all of it. Docker has two kinds, by the way it keeps images. Both are worked out from the file itself. What Docker has after loading has to have one of them, and from there on only the ID is used. The file may hold this one image under the name of its version, and no other.

**What it does**, after the sessions came to rest and all of the above was looked at once more:

1. The image is loaded before that already. So a full disk of Docker shows when nothing was touched.
2. The old image is also called `workmate-server:before`.
3. The new one gets the name `workmate-server`.
4. `docker compose up -d --no-build --no-deps server`. Then the container has to have the new image, the server has to answer, and the app has to link to it.

**Back** is step 3 and 4 with the old image. If the new server does not work, only that goes back; if the new app does not work, both do. What it needs for that is in `replace.json` before step 2, also the ID of the old image. So after a cut any next start repairs it, whatever version is ready by then. Before the old server comes back, what Compose would make has to be the same as when the update began, or as the container that is there now. If a file changed meanwhile, it stops there and says so: put the file back or make the server by hand, and start it again.

- **It never touches a volume**, and there is no command for that in it.
- **Once the new version works**, images are taken away whose name is that of an earlier release. One that a person built or named stays, and so does the one from before this update.
- **Called off after the server was replaced?** Then the new server stays, with the app from before. The next try replaces only the app, and keeps `workmate-server:before` as it is.
- **An app that is its own server** has nothing in Docker, and Docker is not asked.
- **A server on another computer** is not replaced. Then nothing is put ready, and it is done by hand.

**What goes back, and what never does.** Conversations never go back, so nothing that was said or done after the update is lost. Of the settings only `config.json` goes back, and only while it is sure that the new app never linked and that no right was taken away since. So it stays as it is if there is a new line in the history of the setup, or if anything differs but the name of the computer and the image of the sandbox. Not each switch is in that history, such as **Use from sessions** and **Use the desktop**, and one that a newer version adds can be a right too. A right that was given meanwhile stays given in the same way. That is no loss: an older version opens the newer settings. `vpn.conf` never goes back, because it is the way out of the sandboxes. `work.json` never goes back: an answer is taken off it when it is used, so an older copy would let a yes count twice, and forget copies, commits and questions of later. The other files hold steps that still have to be sent, or what is so at this moment.

**What is on disk only gets fields added**, for the app and the server. So an older version always opens what a newer one wrote. It may drop what it does not know, and nothing may depend on that being kept. A change that cannot do this needs a step of its own in the plan.

The versions of Claude Code and Codex that work are listed per release, because an update of those can break the link.

**Signing on Windows.** Without a signature Windows warns strongly at the first start. That is acceptable while only the makers use it. The options for a public release, from [Microsoft's overview](https://learn.microsoft.com/windows/apps/package-and-deploy/code-signing-options) and [SignPath's conditions](https://signpath.org/terms):

| Option | Cost | Note |
| --- | --- | --- |
| Microsoft Store (MSIX) | Free | No warning. Whether the Store accepts an app that starts other programs is not checked |
| SignPath Foundation | Free for open source | The project must already have releases. SignPath is shown as the publisher |
| Azure Artifact Signing | About 10 dollars a month | In the EU only for organisations, not for individuals. Warnings fade as downloads grow |
| Own certificate | 150 to 300 dollars a year | Warnings fade as downloads grow |

The order to try: SignPath first, the Store second.

**Signing on Linux.** No central signature is needed. Releases carry checksums and the project's signature.

## Order

Each step works on its own. After each one we decide whether to go on.

| Version | What works afterwards | Proof |
| --- | --- | --- |
| **0.1** Phone and Claude | `workmate-server` in a container, the app on Windows and Linux, linking one test folder in the settings, Claude from the phone | On a real phone on mobile data, typing only the address |
| **0.2** Accounts and models | Several accounts of Claude and ChatGPT, local models, and their usage. The account, model and effort are chosen in the chat | The real agents with a fake model on Windows and Linux; a message with each kind of account on a real computer |
| **0.2.1** Side by side | A copy of the folder for each session, and its pull requests with what reviewers think | Two sessions write the same file and do not see each other's; a review shows on the phone |
| **0.2.2** Order in the list | Sessions by folder, and in groups by who has to do something; archiving and deleting | A deleted session is gone from server and phone, and its copy only if no work gets lost; an agent cannot delete |
| **0.2.3** Context | How full a conversation is, and compacting: automatic, by hand, or at a limit per model | The real agents fill a conversation and compact it when asked, at the limit, and not when it is off |
| **0.2.4** Diagnostics | What each turn took and why it was slow, dear or wrong, for every agent | The real agents with a fake model that is slow, too busy or waits for a person; nothing of the conversation in what comes out |
| **0.2.5** Notes | Instructions, skills and memory for each folder, as files too, the same for every model; GitHub from the sandbox | Each agent knows a note at its start and after a change; a folder next to it does not; an agent cannot write one without approval, also not by changing a file; a pull request opens only after a question, and only in the repository of the folder |
| **0.2.6** Work folder | All folders of one work folder in the list, and sessions that start in any of them | A session cannot start through a link, `..` or a folder of git; an account that is kept out of a folder stays out from above |
| **0.2.7** Repositories | Repositories from GitHub in a folder, and a copy of each for every session | A session changes one of two repositories in the sandbox and pushes only that one; an account gets none from a folder where it may not work |
| **0.2.8** Other computers | A session looks, gets a file, runs or starts something on another computer. Shared files for each folder | Tests that try it without the switch, without a yes, for a sign-in, from the computer that asks, and twice; and for the files of a folder beside it |
| **0.2.9** Local model on and off | Start and stop the server of a local model with the script that you have, from the window and the phone | A made-up server starts, loads, stops with all that it started, and is known again after a restart; a changed file, a server that somebody else started, and a computer with agents are refused |
| **0.2.10** Tidy folders | Deleting a folder and putting it back, repositories from the page of a folder, and work that stays only on this computer | A deleted folder comes back with its files, rules and sessions, and no agent reads it meanwhile; in a folder that stays here a push is refused, also in a script, after an earlier yes, and for one of two repositories |
| **0.2.11** Never lose anything | After a crash or an update messages, steps and reports are there once, a turn goes on or gets a button, and an open page renews itself | Tests that stop the app, the agent or the server halfway: nothing comes twice, and an open command waits for a person |
| **0.2.12** The desktop | Every model that reads pictures uses one program on Windows after a question, and you watch and stop it on a phone | Tests that try to get out: Workmate itself, another program, each terminal that Workmate knows, after the time, after the turn, after Stop, without the server, the switch or the right; the real agents do ten steps after one yes; the real DeskDive on a Windows build machine; and the real app there, in which Enter waits for a yes |
| **0.3** Taking over | A second computer goes on with a session. The app can be the server too | Cut the first computer off mid-turn; the second goes on within a minute, with the files |
| **0.4** Private threads | A separate store for private threads on a local model | A test fails to read a private thread |
| **0.5** Folder rights and moving | Real folders may be linked, with rights per account and model, and a sandbox (built, ahead of 0.3 and 0.4), and the server can move to an always-on computer | Tests that try to get out of the sandbox, and fail. After a move, phone and app work without linking again |
| **0.6** Coordinator and lead | Sessions that lead others in a folder (built, ahead of 0.3). Then on several computers, with projects and notifications | Tests that try to reach a folder, a session on a local model or a merge without you, and fail. One task split over two models and two computers |
| **0.7** [Tools](#tools) | One sign-in per service, with rules for computers, folders, accounts and actions (built, ahead of 0.3: open services, the rules with a yes of each computer, an agent that asks for one, a phone that takes away and turns one on for a session, and giving along. Not yet: services with a key of their own, programs on a computer) | A tool works in one folder and is refused in another |
| **0.8** Scheduled tasks | A prompt that starts a session by itself, once or on a schedule, with the rights of an ordinary session. See [#7](https://github.com/leonx03/workmate/issues/7) | A task runs at its time, and once only, also after a restart of the server |
| **1.0** Public release | Signed installers and automatic updates | Install on a clean Windows and a clean Linux computer |

Not in 0.2: the server inside the app, taking over, automatic updates, signed installers and macOS.

## Building blocks

- **Go**, see Language.
- Claude Code's machine-readable mode, in which it sends its permission questions to Workmate. The quick check holds it to that with every version.
- [Wails](https://wails.io) for the window, the tray and the folder window.
- [tsnet](https://tailscale.com/kb/1244/tsnet), Tailscale's library, for the connection.
- [DeskDive](https://github.com/lymvista/DeskDive) (MIT or Apache-2.0) for the screen, mouse and keyboard on Windows where Workmate cannot notice a person. The app fetches one fixed version when you switch the desktop on; it is not in the download of Workmate. Each start unpacks it into a folder that was just emptied, because Windows also takes libraries from beside a program.
- [The Go SDK of MCP](https://github.com/modelcontextprotocol/go-sdk) (MIT and Apache-2.0), for [tools](#tools): the server, or the app for who works alone, is the client.
- [1Password's library for Go](https://github.com/1password/onepassword-sdk-go) (MIT), for [vaults](#vaults). Only the keeper has it. Its core is a closed part in WebAssembly, which [wazero](https://github.com/tetratelabs/wazero) (Apache-2.0) runs without C.
- [Myco](https://github.com/myco-ai/myco) (MIT) as a source for driving Claude Code and Codex from Go. Its code was read, not run.
- [Agent Client Protocol](https://github.com/agentclientprotocol/agent-client-protocol), which other agents speak.

## Not proven yet

- The desktop on a real Windows computer: with a real model, more than one screen, a locked screen, and with DeskDive also scaled screens and whether the window of Workmate is really left out of the pictures. It was tried on a made-up desktop with the real agent programs, and the real DeskDive, Hands and the card for one step only on a build machine. There Hands worked on a scaled screen, and left out a window that asks for that. The programs of DeskDive are not signed, so Windows may warn.
- Admin with a real model, in a session in the sandbox, and switched on from a phone. The setup, the start without a prompt, the rights of a command and the removal were tried on a real computer.
- Starting a real, large model from Workmate on Windows, and stopping it again. It was tried with a made-up server and a PowerShell script on a build machine.
- A vault at the real 1Password. The keeper was tried on made-up vaults, also together with the whole of Workmate, and the real library only up to its first request, on this computer. Also not tried: fetching the keeper from a real release, and changing a key at a real service.
- [Tools](#tools) at a real service: signing in, a sign-in that renews itself after a day, and signing out there. They were tried with a made-up service, also with two computers on one server, and each time on one machine.
- Linking repositories with the real GitHub: private ones, and a list of them. It was tried with clones on one computer and a made-up list. Also not tried: a session of Codex with more than one repository.
- The sandbox with a real subscription: the second sign-in was tried up to the page of Claude, and not at all for ChatGPT. Also not tried: the sandbox on a real Windows computer, with Docker inside WSL.
- Codex on Linux in a copy of its own: its sandbox may refuse a commit, because the data of git is outside the copy.
- Taking over conversation and files together while the old computer is off. We found no existing project that does this, so it is the hardest part.
- ChatGPT with a real subscription, and local models with a real server. Both were tried with a fake model.
- The tray icon on every Linux desktop. Some need an extension for it.
- The app on Ubuntu 24.04 and later as it comes. Ubuntu blocks the sandbox that WebKitGTK puts around the page, and the app then stops at once. The package for Ubuntu has to bring an AppArmor profile; switching the sandbox off is not an option.
- [Notices](#a-notice-on-a-phone) on a real phone or through a real push service. They were tried with a made-up one, and with the examples of the standards.
- The sound on a real Windows computer: with the window minimised, in the tray, with the screen locked, and after half an hour in the background.
- The program that holds agents, on a computer that sleeps, with a virus scanner that looks at it, and in daily use. The real Claude Code and Codex were tried in it with a made-up model.
- The memory of agents with real, long conversations, and on a real Windows computer with Docker inside WSL.

## Open questions

- A wall for computers without Docker, and for work that needs more than a container, such as building for Windows.
- How a computer without a screen links folders. The server download could get this role later.
