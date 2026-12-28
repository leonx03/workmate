# Workmate

Read [docs/plan.md](docs/plan.md) first. It is the design; change it in the same pull request when the work changes the design.

- This repository is public. No secrets, no customer data, and nothing about anyone's own machines, accounts, network or folders, in files, issues or commits. Examples are made up.
- Everything is in English, except the text of the prototype.
- Workmate drives existing agents and has no agent loop of its own.
- Keep it light: the limits in the plan are tests, not wishes.
- Whoever changes what the page shows runs `node check/look.js` (it needs only Playwright), with new states for what is new: busy, wrong, empty, long text. Then look at the pictures yourself, phone and window, and show before and after to who asked. The rules are under "Look" in the plan. Green is not enough: it measures what is crooked, not what is ugly.
- A wall is enforced by the operating system or the server and has a test that tries to get through. An instruction to a model is not a wall.
- Tests listen on 127.0.0.1 only and open no window. What cannot calls `internal/madeup` first; never set `WORKMATE_TEST_LISTEN` on somebody's Windows computer.
- No Go on the computer? Use `sh check/go.sh '<command>'`. It keeps its caches on disk. Put nothing big in `/tmp`: on many computers that is memory.
