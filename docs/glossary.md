# Glossary

The words of Workmate, and what each one means here. How it all works is in [the plan](plan.md).

| Word | Meaning |
| --- | --- |
| **Model** | What thinks and writes, such as Opus or Qwen. |
| **Harness** | The program that talks to the model, gives it tools and keeps the conversation: Claude Code, Codex. Workmate starts and steers harnesses; they are programs of their own, and Workmate has no agent loop itself. |
| **Orchestrator** | Workmate. It starts and leads sessions of several agents, divides work and enforces rights; what it enforces is code, not text. "Meta-harness" is sometimes used for this; we do not use it. |
| **Workflow** | The layer that a user builds on top: instructions, skills and memory. It is text that a model follows, so not a wall. For a workflow of GitHub Actions, write "GitHub workflow". |
| **Starter pack** | Planned, it does not exist yet: the base workflow that a new user can get, to choose and change. How it works is not decided. |
| **Session** | A conversation with an agent and the work that it does. The server keeps it, so another computer or model can go on with it. |
| **Waiting message** | A message that a person sent while the agent works, and that the model has not read yet. It can be changed or removed until then. **Send now** lets the model read it at once: the agent lets go of its step. |
| **Coordinator** | The session that leads all work in a folder and the folders in it, through other sessions. Only a person starts one. |
| **Steps** | What a session says that it will do, does and has done, as one block in its conversation. The agent keeps it with the tool `keep_tasks`; Workmate never ticks one off. What Focus counts are actions. |
| **Lead** | The session that brings one goal to its end, step by step, with a list of steps. It builds a small plan itself, and gives each step of a big one to a session. A new lead can **take over** from it, with a copy of its state and its sessions; the earlier one then leads nothing any more. It was called manager before, and is still stored under that name. |
| **Supervisor** | A session that has other sessions work for it: a coordinator or a lead. Those sessions are its threads. The page does not use this word; it names the role. |
| **Missed question** | A question of a thread that nobody answered in 10 minutes. The step was left out. **Ask again** lets the thread ask it once more, and approves nothing. |
| **Locked** | A session at rest that Workmate lets do nothing, or not all, before a person says something there: it has a missed question, or had 40 messages in a row without a person. **Go on** ends that. If a lead was locked by the 40 messages, the user's answer to a choice about it does so too. Neither approves anything. |
| **Notes** | What an agent gets to know beside your message. Instructions come whole in every session; a skill (a way of working) and a memory (facts and decisions) are read when they are needed. |
| **Linked folder** | A folder on a computer in which agents may work, with rights for each account. They also count in the folders in it, up to one with rights of its own. |
| **Sandbox** | A container of its own in which a session can work, with its own copy and no folder of the computer. This is a wall. |
| **Tool** | An outside service or program that a person added, such as Gmail, with one sign-in, kept by the server, and rules for which computers, folders, accounts and models may use it, and what asks first. The tools that Workmate itself gives an agent are called "tools of Workmate". |
| **Action** | One thing that a tool can do, such as sending a message. Each has its own choice: off, ask each time, ask once per session, or by itself. |
| **Given along** | Of a tool: that a coordinator or lead let a session that it started use it. Without that such a session has none. |
| **Vault** | A password manager to which Workmate brings a new key, such as 1Password. |
| **Keeper** | The program that uses a vault, apart from the app and from every agent. It runs for one task. |
| **Wide yes** | A yes of a person with which one session uses the desktop of its computer in every program that Workmate allows, until it is taken back or the session ends. It is only in memory. The page does not use this word; it says that the session may use the computer. |
| **Direct** | A session that works on the computer itself, without a wall. Workmate asks or refuses, but a command that runs can reach what you can. |
| **Given back** | What was asked of a session, and the state of a lead, that Workmate gives to the agent again after its conversation was shortened or began anew. The conversation shows it as one line. |
| **State** | What a lead or a coordinator keeps outside its conversation. Of a lead: what was asked, its steps, decisions, what not to do again, and what comes after. It shows above the conversation. |
