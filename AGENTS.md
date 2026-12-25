# Workmate

[docs/plan.md](docs/plan.md) is the design. It is long: read the sections about what you are going to change, not all of it. If your work changes the design, change the plan in the same pull request.

What always holds, because a mistake here cannot be taken back or breaks a promise to users:

- This repository is public. No secrets, no customer data, and nothing about anyone's own machines, accounts, network or folders, in files, issues or commits. Examples are made up.
- What the plan calls a wall is enforced by the operating system or the server, and has a test that tries to get through. An instruction to a model is not a wall.

How the project works:

- Files, issues and commits are in English. Only the prototype has Dutch text.
- Workmate drives existing agents and has no agent loop of its own.
- It stays light. The plan has limits for size, memory and speed, and CI stops a program that is too large. If a change needs more, say so and why.

Checking your work, in proportion to the change:

- `go test ./internal/...` for Go. No Go on the computer? Use `sh check/go.sh '<command>'`. Its caches are on disk; keep big files out of `/tmp`, which is memory on many computers.
- `node check/look.js <part of a name>` for what the page shows; it needs only Playwright. A new or changed part gets states for what is easily forgotten: busy, wrong, empty, long text. It measures what is crooked, not what is ugly, so look at the pictures of what you changed too, phone and window. Run all of it before a pull request that touches the page. What to look for is under [Look](docs/plan.md#look).

Use your own judgment for the rest. Finish what was asked, choose the simple option when something small is unclear, and say afterwards what you chose. Ask first only for what cannot be undone, or what makes the task a different one.
