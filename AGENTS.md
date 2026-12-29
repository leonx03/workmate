# Workmate

Read [docs/plan.md](docs/plan.md) first. It is the design; change it in the same pull request when the work changes the design.

- This repository is public. No secrets, no customer data, and nothing about anyone's own machines, accounts, network or folders, in files, issues or commits. Examples are made up.
- Everything is in English, except the text of the prototype.
- Workmate drives existing agents and has no agent loop of its own.
- Keep it light: the limits in the plan are tests, not wishes.
- On the computer where you build, run only format and vet, the tests that belong to your change, by name, pictures of only the screens that changed, and what GitHub cannot do. The whole suite and all pictures run only in the checks of the pull request.
- Whoever changes what the page shows adds states to `check/look.js` for what is new: busy, wrong, empty, long text. Make only the pictures of what changed: `node check/look.js NAME` (it needs only Playwright) takes the states with `NAME` in their name, so run it once for each name. Each run first empties `look/`; to keep pictures, such as those of before, set `LOOK` to a new folder. Then look at the pictures yourself, phone and window, and show before and after to who asked. The rules are under "Look" in the plan. Green is not enough: it measures what is crooked, not what is ugly.
- A wall is enforced by the operating system or the server and has a test that tries to get through. An instruction to a model is not a wall.
- Tests listen on 127.0.0.1 only and open no window. What cannot calls `internal/madeup` first; never set `WORKMATE_TEST_LISTEN` on somebody's Windows computer.
- No Go on the computer? Use `sh check/go.sh '<command>'`. It keeps its caches on disk. Put nothing big in `/tmp`: on many computers that is memory.
