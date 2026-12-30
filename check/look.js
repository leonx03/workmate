// The look of the page: every screen and every state in between, on a phone
// and in the window, on made-up data. It takes pictures for a person or an
// agent to look at, and measures the rules under "Look" in the plan.
//
//	node check/look.js            all of it, with the pictures in look/
//	node check/look.js signing    only the states with this in their name
//
// It needs Playwright and nothing else: no server, no Docker, no agent.
const {chromium} = require('playwright');
const fs = require('fs'), path = require('path');
const out = process.env.LOOK || path.join(__dirname, '..', 'look'), only = process.argv[2] || '';
const page = fs.readFileSync(process.env.PAGE || path.join(__dirname, '..', 'web', 'index.html'), 'utf8');
// What #211 changes on the page is off until its task 5. A state with strip: true has it on, in its own page only.
const OFF = 'const WAITS = false;', withStrip = () => { if (page.split(OFF).length !== 2) throw new Error('the page has no switch WAITS that is off'); return page.replace(OFF, 'const WAITS = true;') };

// ---- Made-up data ----
const NOW = Date.UTC(2026, 0, 14, 12), MIN = 6e4, clone = structuredClone;
const model = (id, name, more) => ({id, name, efforts: ['low', 'medium', 'high', 'xhigh', 'max'], effort: 'high', ...more});
const models = [model('m1', 'Opus 5.6'), model('m2', 'Sonnet 5.6'), {id: 'm3', name: 'Haiku 5.5'}, model('m4', 'Opus 5.5', {older: true})];
const limits = (a, b) => [['five_hour', a, 150], ['seven_day', b, 9000]].map(([name, used, m]) => ({name, used, resets: new Date(NOW + m * MIN).toISOString()}));
const accounts = [
  {id: 'a1', name: 'personal', kind: 'claude', signedIn: true, plan: 'max', models, limits: limits(28, 42), checked: NOW, sandbox: true},
  {id: 'a2', name: 'agents', kind: 'claude', signedIn: true, plan: 'team', models, limits: limits(0, 93), checked: NOW, sandbox: false},
  {id: 'a3', name: 'ChatGPT', kind: 'openai', signedIn: true, plan: 'plus', models: [model('g1', 'GPT-A')], limits: limits(3, 8), checked: NOW, sandbox: false},
  {id: 'a4', name: 'own server', kind: 'own', signedIn: true, models: [{id: 'own-model', name: 'own-model'}], sandbox: true},
];
const rule = (write, run, net, push, use) => ({write, run, net, push, ...(use && {use})});
const root = 'D:\\work', shop = root + '\\clients\\webshop', notes = root + '\\private\\notes', deep = shop + '\\packages\\a-folder-with-a-name-that-is-really-too-long', away = '/home/me/projects';
// The address of a folder on a computer.
const addr = (kind, path, on = 'c1') => `${kind}/${on}/${encodeURIComponent(path)}`;
const rights = [
  {path: root, root: true, sandbox: true, direct: false, who: {a1: rule('yes', 'yes', 'ask', 'ask'), a2: rule('yes', 'yes', 'ask', 'ask', 'no'), a3: rule('yes', 'yes', 'ask', 'ask', 'no'), a4: rule('yes', 'yes', 'ask', 'ask')}},
  {path: shop, repos: ['example/webshop', 'example/a-repository-with-a-name-that-is-really-too-long-for-a-phone', 'example/gone'], sandbox: true, direct: true, who: {a1: rule('yes', 'ask', 'ask', 'no'), a2: rule('ask', 'ask', 'no', 'no'), a3: rule('yes', 'yes', 'ask', 'ask', 'ask'), a4: rule('yes', 'yes', 'yes', 'yes')}, models: {a2: {m3: 'no'}}, known: {a1: ['m2', 'm3', 'm4']}},
  {path: notes, sandbox: true, direct: false, who: {a1: rule('yes', 'yes', 'ask', 'ask', 'no'), a2: rule('yes', 'yes', 'ask', 'ask', 'no'), a3: rule('yes', 'yes', 'ask', 'ask', 'no'), a4: rule('yes', 'yes', 'ask', 'no')}},
];
const long = 'Make the order button work on small screens and check that the cart keeps its contents';
const pr = (number, state, title, checks) => ({repo: 'example/webshop', number, state, title, checks});
const session = (id, title, state, minutes, more) => ({id, title, state, computer: 'c1', folder: shop, account: 'a1', model: 'm1', effort: 'high', updated: NOW - minutes * MIN, last: 40, ...more});
const full = {
  me: {id: 'p1', name: 'phone', mayApprove: true, version: '0.0'},
  app: {name: 'desktop', server: 'workmate', link: 'linked', mode: 'ask', chosen: true, direct: true, accounts, folders: rights, github: true, repos: {[shop]: {'example/webshop': {}, 'example/a-repository-with-a-name-that-is-really-too-long-for-a-phone': {busy: true}, 'example/gone': {problem: 'example/gone could not be fetched from GitHub. git: remote: Repository not found.'}}}, sandbox: {ready: true, signing: {}}},
  state: {
    sessions: [
      session('s1', long, 'asking', 1, {branch: 'workmate/order-button', place: 'sandbox', dir: '/work/webshop', base: 'main at 1a2b3c4', prs: [pr(12, 'changes', 'Order button on small screens', 'failed'), pr(9, 'approved', 'Cart keeps its contents')]}),
      session('s2', 'Write a file hello.txt', 'idle', 4),
      session('s3', 'Look at the slow start page', 'running', 12, {prs: [pr(14, 'review', 'Faster start page', 'running')]}),
      session('s4', 'Update the packages', 'failed', 190, {folder: deep}),
      session('s5', 'Clean up the notes', 'running', 300, {folder: notes, account: 'a4', model: 'own-model', effort: '', own: true}),
      session('s6', 'Try another font', 'idle', 9000, {archived: true}),
      session('s7', 'Sort the photos', 'running', 40, {computer: 'c2', account: 'b1', model: '', effort: '', folder: '/home/me/photos'}),
    ],
    computers: [
      {id: 'c1', name: 'desktop', os: 'windows', online: true, folders: [root, shop, notes], looks: true, gets: true, renames: true, accounts, rights, seat: {}},
      {id: 'c2', name: 'laptop', os: 'linux', online: false, seen: NOW - 100 * MIN, folders: [], accounts: [{id: 'b1', name: 'Claude', kind: 'claude', signedIn: false, models: []}], rights: [], seat: {}},
    ],
    devices: [{id: 'c1', name: 'desktop', owner: 'me@example.com', computer: true}, {id: 'p1', name: 'phone', owner: 'me@example.com'}],
  },
  inIt: null,
  setup: [{at: NOW - 50 * MIN, by: 'desktop', text: ['webshop: agents may work here', 'webshop: agents, push: ask to no']}, {at: NOW - 90 * MIN, by: 'phone', text: ['notes: linked']}],
};
const inIt = {[root]: ['archive', 'clients', 'private', 'school'], [root + '\\clients']: ['bakery', 'webshop'], [root + '\\private']: ['holiday', 'notes'], [root + '\\school']: [], [shop]: [], [root + '\\clients\\bakery']: []};
const used = (name, n, ms, max, bad) => ({name, n, ms, max, bad});
const turn = (seq, minutes, end, ms, more) => ({seq, at: NOW - minutes * MIN, account: 'a1', model: 'm1', effort: 'high', end, ms, context: {used: 131000, size: 200000}, ...more});
full.report = {count: 41, bad: 2, turns: [
  turn(90, 1, 'working', 0),
  turn(60, 20, 'ok', 754000, {refused: 1, compacted: 1, tools: [used('Bash', 14, 401000, 212000, 2), used('mcp__tickets__search_everything', 3, 4100, 2300), used('Read', 22, 400, 90)],
    turn: {prep: 2100, queue: 9000, start: 1400, model: 310000, tools: 405500, asked: 1260000, compact: 38000, first: 3100, silent: 208000, in: 2410000, cached: 2190000, out: 18400, calls: 31, retries: 3, retryWait: 7200, retry: '529 overloaded', asks: 4, allowed: 12, denied: 1, memory: 1.4 * 2 ** 30, name: 'claude-opus-5-6', agent: '2.1.357'}}),
  turn(50, 45, 'bad', 4000, {why: 'limit', turn: {model: 4000, name: 'claude-opus-5-6', agent: '2.1.357'}}),
  turn(20, 70, 'ok', 6200, {turn: {start: 1400, model: 4800, first: 3000, in: 31000, cached: 28000, out: 240, calls: 1, name: 'claude-opus-5-6', agent: '2.1.357'}}),
  turn(2, 3000, 'bad', 0, {why: 'start', context: undefined}),
], total: {prep: 2100, queue: 9000, start: 2800, model: 1310000, tools: 905500, asked: 1260000, compact: 38000, in: 9410000, cached: 8190000, out: 78400, calls: 131, retries: 3, retry: '', asks: 4, allowed: 40}, tools: [used('Bash', 44, 901000, 212000, 5), used('mcp__tickets__search_everything', 3, 4100, 2300), used('Read', 82, 900, 90)]};
full.fleet = [
  {computer: 'c1', account: 'a1', model: 'm1', sessions: 5, turns: 41, whys: {limit: 1, start: 1}, median: 42000, slow: 754000, first: 2900, total: {in: 9410000, cached: 8190000, out: 78400, calls: 131, retries: 3, retryWait: 7200}},
  {computer: 'c1', account: 'a4', model: 'a-model-of-my-own-with-a-really-long-name-Q4_K_M.gguf', sessions: 2, turns: 9, whys: {}, median: 95000, slow: 340000, first: 21000, total: {in: 310000, out: 9000, calls: 22}},
];
const note = (n, kind, folder, name, about, text, more) => ({n, kind, folder, name, about, text, by: 'phone', at: NOW - n * 60 * MIN, ...more});
full.state.notes = [
  note(1, 'instructions', '', '', '', 'Answer in Dutch.\nKeep it short.'),
  note(2, 'skill', '', 'review', 'Before you say that work is done, and always when somebody else is going to read it', 'Look at your work again.', {models: ['qwen', 'claude'], files: [{path: 'scripts/count-the-lines-of-every-file-that-changed.sh', text: 'git diff --stat "$1"...HEAD | tail -n 1 | tee a-file-with-a-long-name-for-the-result.txt\n'}]}),
  note(3, 'memory', 'webshop', 'a-name-that-is-really-very-long-for-a-memory-of-a-shop', 'Where the prices come from', 'From the supplier, every night.', {session: 's1'}),
];
full.drafts = [
  {id: 'n1', title: 'Change skill review, for every folder', path: 'C:\\demo\\.workmate\\skills\\review', detail: 'Change skill review, for every folder\n\n- Look again.\n+ Look at your work again.\n\n== scripts/count.sh\n+ git diff --stat "$1"...HEAD | tail -n 1 | tee a-file-with-a-long-name.txt'},
  {id: 'n2', broken: 'say in one line when this is useful; agents choose by that line', path: deep + '\\.workmate\\memory\\prices.md'},
];
full.versions = [...full.state.notes, note(9, 'skill', '', 'review', 'When work is done', 'Look again.')];
const talk = [
  ['user', {text: 'Make a file hello.txt with the text hello'}], ['text', {text: 'I will make the file and then check it.'}],
  ['tool', {id: 't1', tool: 'Write', text: 'hello.txt', detail: 'hello'}], ['result', {id: 't1', ok: true, text: 'ok'}],
  ['tool', {id: 't2', tool: 'Bash', text: 'cat hello.txt && npm test -- --run order-button --reporter dot --coverage', detail: 'cat hello.txt'}], ['result', {id: 't2', text: '1 failed'}],
  ['tool', {id: 't3', tool: 'mcp__tickets__search', text: 'order button', detail: '{}'}], ['result', {id: 't3', ok: true, text: 'ok'}],
  ['ask', {id: 'q1', tool: 'Write', text: 'hello.txt', detail: 'hello'}], ['answer', {id: 'q1', ok: true, by: 'phone'}],
  ['text', {text: 'I made `hello.txt`. It holds one line.\n```\n$ cat hello.txt\nhello\n```\nIs there anything else?'}], ['done', {ms: 12000}],
  ['user', {text: 'Now run the tests as well, on the small screens too, and tell me which of them are slower than they were last week'}],
];
// What an agent writes, with everything in it, and what it should not get done.
const words = `## What I found

**Use main as the base**, because that is the *main branch* here. See \`git branch -avv\`, ~~or not~~, and snake_case_names and 2*3*4 stay as they are.

| Folder | What for | Size |
|---|---|--:|
| **/work** | Your project: \`webshop\` | 12 MB |
| /home, /root | The homes of the users, and that of the one who looks after it all | 1 MB |
| /var, /run | Logs, caches and data of programs that run | 340 MB |

1. **Work on the real code (my advice):** link your own folder and begin there.
   - first this
     - and then that
   - then this, with a second line that is long enough to wrap on a phone
2. **Check main first:**

   \`\`\`sh
   git fetch origin main && git log --oneline --graph --decorate origin/main..HEAD
   \`\`\`
10. Only test.

### Where to read more

> A quote, over
> two lines.

- [ ] The [pull request](https://github.com/example/webshop/pull/12), or https://example.com/a/page.
- [x] The file [cart.js](src/cart.js:12)

---
Not to be trusted: [https://example.com](https://example.org/login), <img src=x onerror=alert(1)>, [run](javascript:alert(1)) and ![a picture](https://example.org/secret.png)`;
const steps = [
  ['user', {text: 'Which folders are there?'}],
  ['tool', {id: 'w1', tool: 'Bash', text: 'ls -la /work /work/webshop; git -C /work/webshop status -sb; git -C /work/webshop branch -avv', detail: 'ls -la /work /work/webshop\ngit -C /work/webshop status -sb'}], ['ask', {id: 'x1', tool: 'Bash', text: 'ls -la /work /work/webshop; git -C /work/webshop status -sb', detail: 'ls -la /work /work/webshop'}], ['answer', {id: 'x1', ok: true, by: 'a computer with a really long name'}], ['result', {id: 'w1', ok: true, text: 'total 8'}],
  ['tool', {id: 'w2', tool: 'ToolSearch', text: 'select:mcp__workmate__show_setup,WebFetch', detail: 'query: select:mcp__workmate__show_setup'}], ['result', {id: 'w2', ok: true}],
  ['tool', {id: 'w3', tool: 'mcp__workmate__show_setup', detail: '{}'}], ['result', {id: 'w3', ok: true}],
  ['ask', {id: 'x2', tool: 'mcp__tickets__close_ticket', text: 'order button', detail: 'ticket: 12'}], ['answer', {id: 'x2', by: 'phone'}],
];
const asks = more => [...talk, ['ask', {id: 'q2', tool: 'Bash', text: 'npm test', detail: 'npm test -- --run order-button\nin ' + shop, ...more}]];

// A turn with many steps, of which the last still runs.
const tool = (id, name, text, ok) => [['tool', {id, tool: name, text, detail: text}], ...(ok == null ? [] : [['result', {id, ok, text: ok ? 'ok' : 'it went wrong'}]])];
const busy = [...talk, ['text', {text: 'I will look for the slow ones first.'}], ...tool('b1', 'Read', 'tests/order-button.test.js', true), ...tool('b2', 'Grep', 'setTimeout', true),
  ...tool('b3', 'Bash', 'npm test -- --run order-button', true), ['text', {text: 'Two tests wait longer than they need to. I will change those.'}], ...tool('b4', 'Edit', 'tests/order-button.test.js', true), ...tool('b5', 'Bash', 'npm test -- --run order-button --reporter dot --coverage')];

// Workmate stopped an agent between two steps, to update itself.
const parks = (...ids) => d => { for (const s of d.state.sessions) if (ids.includes(s.id)) Object.assign(s, {state: 'running', parked: true}) };
const parked = [...busy, ...tool('b6', 'Read', 'cart.js'), ...['b5', 'b6'].map(id => ['result', {id, ok: false, text: 'This did not run. Workmate was about to be updated.'}]), ['stopped', {cut: 'update', text: 'Workmate is being updated', detail: 'For the agent only.'}]];
// Workmate is being updated: how far that is, what it waits for, and how it went.
const updating = (phase, more) => d => { d.update = {id: 'u1', computer: 'c1', phase, choose: false, vain: false, away: false, since: NOW - 14 * MIN, steps: [], went: [], ...more} };
const waited = (id, on, kind, minutes, text, more) => ({id, session: on, kind, since: NOW - minutes * MIN, text, ...more});
const longWork = [waited('w1', 's3', 'helper', 26, 'Measure the start page', {asked: 's3', said: 'works', why: 'It measured 14 of the 20 pages.'}), waited('w2', 's3', 'step', 1, 'npm test', {tool: 'Bash'}), waited('w3', 's5', 'background', 12, 'npm run watch')];
const unsure = [waited('w1', 's3', 'background', 95, 'npm run watch', {choose: true, sign: NOW - 31 * MIN, asked: 's3', said: 'unsure', why: 'I do not know <b>whether</b> somebody needs it.'}), ...longWork.slice(1)];
// upd opens the bar, and holds it to what it says and to its buttons.
const upd = (says, has, not = [], open = true) => async p => {
  const top = p.locator('#upd > button'); await top.getByText(says, {exact: true}).waitFor();
  if (open) await top.click();
  for (const text of [has].flat()) await p.locator('#updin').getByText(text).first().waitFor();
  for (const name of not) if (await p.locator('#updin').getByRole('button', {name}).count()) throw new Error('it has the button ' + name);
};
const worded = async (p, want) => { const got = await p.evaluate(() => window.words.join(' ')); if (got !== want) throw new Error(`the server heard “${got}”, not “${want}”`) };
// A version is ready on the computer of the window. A phone hears that from the server.
const offer = {id: 'o1', version: '4f2a9c1d7e', at: NOW - 40 * MIN};
const ready = more => d => { d.here = {offer, starting: false, work: 3, ...more}; d.state.computers[0].offer = offer };
// chosen opens the choices in the window. A phone reads there where it can be started.
const TWO = ['Update when the steps are done', 'Update now'];
const chosen = (has, keys = TWO) => async p => {
  await p.getByRole('button', {name: 'Update', exact: true}).last().click();
  const box = p.getByRole('dialog', {name: 'Update Workmate'}); await box.waitFor();
  const app = await p.evaluate(() => APP), got = (await box.getByRole('button').allInnerTexts()).join(), want = [...app ? keys : [], 'Close'].join();
  if (got !== want) throw new Error(`its buttons are ${got}, not ${want}`);
  for (const text of app ? [has].flat() : ['on desktop. Start it there']) await box.getByText(text).waitFor();
  return box;
};
// A release says more of itself, out of its signed list. What is new is text of others.
const NEWS = ['A session can begin in a repository from GitHub', 'A message that was not sent says so, with Send again', 'On a phone, Send is always in reach'], DOCKER = 'The server in Docker on this computer is replaced too.';
const HOSTILE = ['<img src=x onerror="document.title=1"> <b>bold</b> **bold** [press here](https://example.com) `code`', 'x'.repeat(159) + '…', ('A line that goes on for as long as a line may ' + 'and then some more '.repeat(9)).slice(0, 159) + '…'];
const brings = (more, of) => d => { const o = {...offer, name: '2026.12.28', news: NEWS, more: 4, docker: true, ...of}; ready({offer: o, ...more})(d); d.state.computers[0].offer = o };
// brought opens the choices of a release, and holds them to each line of what is new, the link, and the server.
const brought = (has = [], keys = TWO, {news = NEWS, link = '4 more, on GitHub', docker = true} = {}) => async p => {
  const app = await p.evaluate(() => APP), box = await chosen(app ? ['Version 2026.12.28 is ready.', ...[has].flat()] : [], keys)(p), text = await box.innerText();
  if (!app && !text.includes('Version 2026.12.28 is ready on desktop. Start it there, in the window of Workmate.')) throw new Error('a phone does not say what is ready, and where: ' + text);
  const got = await box.locator('.news li').allInnerTexts(); if (got.join('|') !== [...news, link].join('|')) throw new Error('what is new is ' + got.join('|'));
  const to = await box.locator('a').evaluateAll(all => all.map(a => a.getAttribute('href') + ' ' + a.target + ' ' + a.rel).join('|')); if (to !== 'https://github.com/leonx03/workmate/releases/tag/2026.12.28 _blank noopener noreferrer') throw new Error('it leads to ' + to);
  if (await box.locator('img, .news b, .news code').count()) throw new Error('what is new is more than text');
  if (text.includes(app ? DOCKER : 'The server in Docker on desktop is replaced too.') !== docker || !docker && text.includes('Docker')) throw new Error('wrong about the server: ' + text);
  if (await box.evaluate(e => e.scrollWidth > e.clientWidth)) throw new Error('something sticks out of the choices');
  return box;
};
const after = (id, state, why) => ({session: id, title: 'an older title', state, why});
// quiet looks at what a parked session says, and that nothing in it seems at work or wrong.
const quiet = says => async p => {
  const now = p.locator('.now:not(.below).waits'); await now.getByText('Paused for an update', {exact: true}).waitFor(); await now.getByText(says, {exact: true}).waitFor();
  await p.locator('#log > .halt').getByText('Paused for an update', {exact: true}).waitFor();
  await p.locator('#head .st.off', {hasText: 'paused for an update'}).waitFor();
  await p.getByRole('button', {name: 'Stop', exact: true}).waitFor();
  if (await p.getByRole('button', {name: 'Go on', exact: true}).count()) throw new Error('a paused session has a button to go on');
  if (await p.locator('#head .st.running, #log .halt .bad, .now.busy').count()) throw new Error('a paused session looks busy or wrong');
  if ((await now.locator('time').allTextContents()).join('')) throw new Error('a clock runs in a paused session');
  if (await p.getByText('For the agent only.').count()) throw new Error('the page shows what is for the agent');
};

// Files that a session shared: a page, twice, and something else.
const pages = d => { d.state.files = [{id: 'h1', folder: 'webshop', name: 'a-prototype-of-the-order-button-on-a-small-screen.html', size: 41000, at: NOW - 5 * MIN, by: 'desktop', session: 's2'}, {id: 'h2', folder: 'webshop', name: 'numbers.csv', size: 900, at: NOW - 6 * MIN, by: 'desktop', session: 's2'}] };
const shared = (name, id) => ['shared', {id, text: name, folder: 'webshop'}];
const sharing = [['user', {text: 'Show me how it would look'}], shared('a-prototype-of-the-order-button-on-a-small-screen.html', 'h0'), ['text', {text: 'A first one. I make the button larger.'}], shared('numbers.csv', 'h2'), shared('a-prototype-of-the-order-button-on-a-small-screen.html', 'h1'), ['text', {text: 'You can open it here.'}], ['done', {ms: 9000}]];
const opened = async p => { await p.getByRole('button', {name: 'Open', exact: true}).first().click(); await p.frameLocator('#pre iframe').getByRole('heading', {name: 'Your order'}).waitFor() };
const drawing = '<!doctype html><meta name="viewport" content="width=device-width"><body style="font:18px sans-serif;margin:24px"><h1>Your order</h1><p>Two breads, one cake.</p><button style="font:inherit;padding:14px 24px;width:100%">Order now</button>';

// A session on the desktop, with a made-up screen.
const using = (state, more, id = 's3') => d => { d.app.desk = {here: true, on: true}; d.state.desktops = {[id]: {state, program: 'Text Editor', task: 'fill in the name', now: state === 'live' ? 'open the list of customers' : '', until: NOW + 8.5 * MIN, shot: 7, ...more}} };
const deskTalk = [['user', {text: 'Fill in the name of the bakery in the form'}], ['tool', {id: 'd2', tool: 'mcp__workmate__use_desktop', text: 'start in Text Editor', detail: '{}'}],
  ['ask', {id: 'd1', tool: 'Desk', text: 'Text Editor', detail: 'Program: Text Editor'}], ['answer', {id: 'd1', ok: true, by: 'phone', minutes: 10}], ['result', {id: 'd2', ok: true, text: 'Approved'}], ['text', {text: 'The form is open. I fill in the name.'}], ['tool', {id: 'd3', tool: 'use_desktop', text: 'open the list of customers, type Bakery', detail: '{}'}]];
// The turn is over, with work on both sides of the yes: that one is not folded.
const deskDone = [...deskTalk.slice(0, 1), ['tool', {id: 'd0', tool: 'Read', text: 'customers.csv', detail: 'customers.csv'}], ['result', {id: 'd0', ok: true, text: 'Bakery'}], ...deskTalk.slice(1), ['result', {id: 'd3', ok: true, text: 'Done'}],
  ['tool', {id: 'd4', tool: 'mcp__workmate__use_desktop', text: 'type Bakery', detail: '{}'}], ['result', {id: 'd4', ok: true, text: 'Done'}], ['text', {text: 'The name is filled in.'}], ['done', {ms: 42000}]];
const given = async p => {
  await p.locator('.run').first().waitFor();
  const line = p.locator('.ln .o', {hasText: ', 10 minutes'}), is = async when => { if (!await line.isVisible()) throw new Error('the yes to a program is folded away ' + when); if (await line.evaluate(e => e.scrollWidth > e.clientWidth)) throw new Error('the program or the minutes are cut off') };
  await is('at first'); await focus(p); await is('after /focus');
};
// Sessions without a folder, of which one asks something.
const bareAt = (id, on = 'c1') => on === 'c1' ? 'C:\\Users\\me\\workmate-sessions\\' + id : '/home/me/workmate-sessions/' + id;
const bareWork = (on = 'c1') => [session('n1aaaaaa', 'Which of these programs may go?', 'asking', 3, {apart: true, place: 'direct', computer: on, folder: bareAt('n1aaaaaa', on)}), session('n2bbbbbb', 'Free some room on the disk', 'running', 8, {apart: true, place: 'direct', computer: on, folder: bareAt('n2bbbbbb', on)}), session('n3cccccc', 'Look why it starts slowly', 'idle', 600, {apart: true, place: 'direct', computer: on, folder: bareAt('n3cccccc', on)})];
const deskAsk = [['user', {text: 'Fill in the name of the bakery in the form'}], ['ask', {id: 'd1', tool: 'Desk', text: 'Text Editor', why: 'Each task on the desktop asks, also where agents go on by themselves', detail: 'Program: Text Editor, C:\\Program Files\\Text Editor\\editor.exe\nTask, as the agent says it: ' + long + '\nComputer: desktop\nWho sees the screen: personal, at Anthropic'}]];
const seen = p => p.waitForFunction(() => { const i = document.querySelector('.desk img'); return i && !i.hidden && i.complete && i.naturalWidth });
const inFull = async p => { await seen(p); await press('Full screen')(p); await p.waitForFunction(() => document.body.classList.contains('desk')) };
const onlyScreen = async p => { if (await p.locator('#side, #sub, #threads, .cmp, .now, .seg').evaluateAll(l => l.some(e => e.checkVisibility()))) throw new Error('something is beside the picture in full screen') };
// The same question, with the rest of the session as a choice. An older app does not offer that.
const deskRest = (talk, name) => talk.map(([kind, more]) => [kind, kind === 'ask' ? {...more, keep: 'session', ...(name && {text: name})} : more]);
const THROUGH = 'Sessions go on during an update';
const VAULT = 'A-vault-with-a-name-that-is-really-too-long-for-a-phone-and-goes-on-and-on-without-a-space';
const vaultList = [{id: 'v1', name: 'Example keys', reads: 'Key makers', word: true, tried: NOW - 5 * MIN}, {id: 'v2', name: VAULT, reads: VAULT + '-2', word: true, tried: NOW, problem: '1Password cannot be reached now; look at the connection and try it again'}, {id: 'v3', name: 'Third'}];
const onDesk = (x, more) => d => { d.app.desk = {here: true, on: true, ...x}; more?.(d) };
const deskScreen = '<svg xmlns="http://www.w3.org/2000/svg" width="1920" height="1080" font-family="sans-serif" font-size="30"><rect width="1920" height="1080" fill="#46707a"/><rect x="120" y="80" width="1200" height="800" fill="#fff"/><rect x="120" y="80" width="1200" height="60" fill="#e4e9ea"/><text x="150" y="122">Text Editor</text><text x="180" y="260">Name</text><rect x="400" y="215" width="700" height="70" fill="#fff" stroke="#999"/></svg>';

// Files that a person adds to a message. The picture is a real one.
const pixels = Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==', 'base64');
const picture = {id: 'i1', name: 'image.png', size: 48000, type: 'image/png'}, papers = [picture, {id: 'i2', name: 'the-minutes-of-the-meeting-about-the-order-button-on-small-screens.pdf', size: 2.4e6}, {id: 'i3', name: 'numbers.csv', size: 900}];
const NEAR = 'Other sessions that work directly in this folder can read these files.';
const choose = async (p, n) => {
  await p.locator('main input[type=file]').setInputFiles(Array.from({length: n}, (_, i) => ({name: papers[i % 3].name, mimeType: papers[i % 3].type || 'text/plain', buffer: i % 3 ? Buffer.alloc(papers[i % 3].size) : pixels})));
  await p.locator('.chip').nth(n - 1).waitFor();
};

// ---- The states ----
// at: the part of the page. on: only 'phone' or only 'window'. data: changes
// the made-up data. act: what a person does first. A change to the page adds
// the states it brings: busy, wrong, empty, and with long text.
// A summary as Claude Code writes them, long and with parts.
const summed = ['1. Primary request and intent:\n   The person wants a file hello.txt, and a test that reads it. ' + long, '2. Files and code:\n   - `hello.txt`: holds the text hello\n   - `test/hello.test.js`: fails, because it looks for a capital', '3. Errors and fixes:\n   - ' + long, '4. Next step:\n   Change the test, and run it again.'].join('\n\n');
const press = name => p => p.getByRole('button', {name}).first().click();
const focus = async p => {
  await p.locator('.run').first().waitFor(); // it is on from the start
  await p.getByLabel('Message').fill('/focus'); await press('Send')(p);
  await p.locator('.run').first().waitFor({state: 'detached'});
  await p.getByLabel('Message').fill('./focus'); await press('Send')(p);
  await p.locator('.run').first().waitFor();
  if (await p.getByLabel('Message').inputValue()) throw new Error('the command stays in the message box');
};
// The two sidebars. On a phone each is a page. folder goes down to a folder as a person
// does: from its row in the first, or that of the one above it, and then through the second.
const row = (p, name) => p.locator('#list .fo').filter({has: p.getByText(name, {exact: true})}), down = (p, name) => p.locator('#in .fo').filter({has: p.getByText(name, {exact: true})});
const folder = (name, on = 'c1') => async p => {
  await p.locator('#list .fo').first().waitFor();
  const way = await p.evaluate(([name, on]) => { const all = rowsOf(folders()), f = [...all.sites.find(x => x.c.id === on).all.values()].find(f => f.name === name), out = []; for (let k = f; k; k = k.up) { out.unshift(k.name); if (all.rowOf(k)?.f === k) break } return out }, [name, on]);
  await row(p, way[0]).first().click(); for (const x of way.slice(1)) await down(p, x).click();
};
// inList is what the first sidebar has, from top to bottom: how far each row is in, its name, and what is with it.
const inList = p => p.locator('#list > *').evaluateAll(l => l.map(e => {
  const name = e.querySelector('b') || e, box = e.matches('.sup') ? 12 - parseFloat(getComputedStyle(e).marginLeft) : 16 - parseFloat(getComputedStyle(e).paddingLeft), hot = e.querySelector('.asking'), n = e.querySelector('[title=Sessions]'), small = e.querySelector('small');
  return [Math.round(-box / 17.6), e.matches('.sup') ? '[' + name.textContent + ']' : name.textContent, hot && '!' + hot.textContent, n?.textContent, e.querySelector('.bad')?.textContent, small && '(' + small.textContent + ')'].filter(x => x !== null && x !== undefined).join(' ');
}));
const listIs = async (p, ...want) => { await p.locator('#list .fo').first().waitFor(); await calm(p); const now = await inList(p); if (now.join('\n') !== want.join('\n')) throw new Error('the list is ' + now.join(', ')) };
const around = name => p => row(p, name).first().click();
const inIt_ = text => p => p.locator('#in').getByText(text).first().waitFor();
const balloon = async p => { await around('clients')(p); await p.getByRole('button', {name: 'Coordinator of clients', exact: true}).click(); };
const opensCoordinator = p => p.locator('#list .fo.sup', {hasText: 'clients'}).click();
// The folder that was open last, on this device; this page then opens with it.
const last = path => async p => { await p.evaluate(path => { keep('at', inFolder('c1', path)); keep('recent', [{id: 's1', at: 1}]); history.replaceState(null, '') }, path); await p.reload(); await p.locator('#list .fo').first().waitFor(); await calm(p) };
const opens = async (p, name, not) => {
  const now = await p.evaluate(() => [whereIn(at).path, localStorage.getItem('recent')]); if (now[0] !== name) throw new Error(`it opens ${now[0]}, not ${name}`); if (now[1]) throw new Error('what an older page kept is still there');
  if (/recent/i.test(await p.locator('body').innerText())) throw new Error('the page says Recent');
};
// show opens the page of a folder, or of a computer without a folder, wherever it is.
const show = (path, on = 'c1') => p => p.evaluate(([on, path]) => choose(inFolder(on, path)), [on, path]);
// A second computer that has the work folder and the shop at the same place.
const twice = d => {
  const [one, two] = d.state.computers; one.linked = one.folders; delete two.seen;
  Object.assign(two, {online: true, looks: true, folders: [root, shop], linked: [root, shop], rights: clone(rights.slice(0, 2)), accounts: clone(accounts)}); d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1');
  d.state.sessions.push(session('x0', 'Lead the laptop', 'idle', 3, {computer: 'c2', folder: root + '\\clients', role: 'coordinator'}), session('x1', 'Try it on the laptop', 'asking', 30, {computer: 'c2'}));
};
// pageIs is the second sidebar from top to bottom: the way to the folder, its name, and its parts with their rows.
const pageIs = async (p, want) => {
  await calm(p); const now = await p.evaluate(() => {
    const all = (q, f = e => e.textContent) => [...document.querySelectorAll('#sub ' + q)].filter(e => e.checkVisibility()).map(f), path = document.querySelector('#sub .path'), h = document.querySelector('#sub h2'), box = path.getBoundingClientRect();
    const out = {way: all('.path button').join(' / ') || path.textContent, name: h.textContent, up: all('.up', e => e.getAttribute('aria-label')).join(), parts: all('.ph', e => e.querySelector('h3').textContent + ' ' + e.querySelector('h3').nextSibling.textContent).join(', '), folders: all('.dirs .row', e => [...e.querySelectorAll('.chat')].map(() => '*').join('') + e.querySelector('b').textContent + (e.querySelector('.asking') ? ' !' + e.querySelector('.asking').textContent : '')).join(', ')};
    // The name is never cut, and each part of the way can be seen and pressed.
    if (h.scrollWidth > h.clientWidth || h.scrollHeight > h.clientHeight + 1) out.fault = 'the name is cut';
    for (const b of path.querySelectorAll('button')) { const r = b.getBoundingClientRect(); if (r.width < 15 || r.right > box.right + 1 || !b.contains(document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2))) out.fault = b.textContent + ' in the way cannot be pressed' }
    if (/The folder around it|Folders in it/.test(document.body.innerText)) out.fault = 'an old heading is there';
    return out;
  });
  if (now.fault) throw new Error(now.fault);
  for (const [k, v] of Object.entries(want)) if (now[k] !== v) throw new Error(`${k} is ${now[k]}, not ${v}`);
};
// A new folder in the one that is open. naming opens the box for its name, and types that.
const newName = p => p.locator('#in').getByLabel('Name of the new folder'), toMake = (p, name) => p.locator('#in').getByRole('button', {name: 'New folder in ' + name, exact: true});
const naming = (name, path = root + '\\clients') => async p => {
  await show(path)(p); await toMake(p, path.split('\\').pop()).click(); await focused(p, 'Name of the new folder');
  if (await toMake(p, path.split('\\').pop()).count()) throw new Error('the button that began it is still there');
  if (name) await newName(p).fill(name);
};
const focused = async (p, want) => { await calm(p); const on = await p.evaluate(() => { const e = document.activeElement; return e.getAttribute('aria-label') || e.textContent }); if (!on.startsWith(want)) throw new Error(`the focus is on "${on}", not on "${want}"`) };
// makes presses Make, waits for what it says, and looks that the name can be made better at once.
const makes = (name, text, path) => async p => {
  await naming(name, path)(p); await p.locator('#in').getByRole('button', {name: 'Make', exact: true}).click(); await p.locator('#in').getByRole('alert').getByText(text).waitFor();
  await focused(p, 'Name of the new folder'); if (await newName(p).inputValue() !== name) throw new Error('the name that was typed is gone');
};
const noName = 'a-name-that-goes-on-and-on-'.repeat(4).slice(0, 100);
// Folders in each other, from the work folder down, with something in each beside the way.
const layers = (...names) => d => { d.inIt = {...inIt}; let at = root; for (const [i, name] of names.entries()) { d.inIt[at] = [...i ? ['drafts'] : inIt[root], name]; at += '\\' + name } d.inIt[at] = []; d.state.sessions.push(session('l1', 'Order the paint', 'asking', 6, {folder: at}), session('l2', 'Measure the wall', 'idle', 60, {folder: at})) };
const longWay = ['everything-for-the-house-and-the-garden', 'the-room-under-the-roof-on-the-north-side', 'paint', 'the-colours-that-we-chose-together-last-summer'], bottom = [root, ...longWay].join('\\'), eight = ['one', 'two-with-more', 'three', 'four', 'five-with-more', 'six', 'seven'];
// Which of the three columns are open: a the folders, b what is in one, c the threads.
const columns = async (p, want, when) => { const now = await p.evaluate(() => [['a', 'side'], ['b', 'sub'], ['c', 'threads']].map(([k, id]) => !$(id).checkVisibility() ? '' : $(id).matches('.thin') ? k : k.toUpperCase()).join('')); if (now !== want) throw new Error(`${when}: the columns are ${now}, not ${want}`); const w = (await p.locator('main').boundingBox()).width; if (w < 560) throw new Error(`${when}: the conversation has ${w} px`) };
// The second sidebar was folded by hand: a click in the first one opens it, and so does one in the strip.
// crowded is a session with all that can stand above and below its conversation.
const crowded = more => d => {
  aLead()(d);
  Object.assign(d.state.sessions[0], {state: 'running', now: doing(4, 'Bash', 'npm test -- --run order-button', 5), context: {used: 131000, size: 200000, stop: 167000, fixed: 14000, tools: 30000}, prs: [pr(12, 'changes', long, 'failed'), pr(9, 'approved', 'Cart keeps its contents'), pr(14, 'review', 'Faster start page', 'running')]});
  more?.(d);
};
// sendable looks that the message and Send lie wholly on the screen, with nothing over them.
const sendable = async p => {
  await calm(p);
  const is = await p.evaluate(() => {
    const on = e => { const r = e.getBoundingClientRect(); return r.height > 40 && r.top >= 0 && r.left >= 0 && r.right <= innerWidth && r.bottom <= innerHeight && [[r.left + 3, r.top + 3], [r.right - 3, r.bottom - 3]].every(([x, y]) => e.contains(document.elementFromPoint(x, y))) };
    const send = [...document.querySelectorAll('.cmp button')].at(-1), text = document.querySelector('.cmp textarea'), back = document.querySelector('main .back');
    return [on(send) || 'the bottom of Send is at ' + Math.round(send.getBoundingClientRect().bottom) + ' of ' + innerHeight, on(text) || 'the message is not in sight', on(back) || 'the way back is not in sight'].filter(x => x !== true).join('; ');
  });
  if (is) throw new Error(is);
};
const typedMuch = Array(5).fill(long).join('\n');
const writes = n => async p => { await p.getByLabel('Message', {exact: true}).fill(typedMuch); if (n) await choose(p, n); await sendable(p) };
const PHONES = [[320, 568], [375, 667], [390, 664], [390, 400]];
const unfolds = async (p, name, title) => {
  const opens = async (what, click, want) => { await p.keyboard.press('Alt+2'); await columns(p, want.replace('B', 'b'), 'folded'); await click(); await p.locator('#sub h2', {hasText: title}).waitFor(); await columns(p, want, what + ' ' + name) };
  await opens('the row', () => folder(name)(p), 'AB'); await p.keyboard.press('Alt+1');
  await opens('the mark', () => p.locator(`#list .mk[aria-label="${name}"]`).click(), 'aB'); await p.keyboard.press('Alt+1');
};
const goes = async (p, want, what) => { const now = await p.evaluate(() => location.hash.slice(1)); if (now !== want) throw new Error(`${what} opens ${now}, not ${want}`) };
const unfold = name => p => p.locator('.pg summary', {hasText: name}).first().click();
const to = text => p => p.getByText(text).first().evaluate(e => e.scrollIntoView({block: 'center'}));
const account = name => p => p.locator('.it', {has: p.locator('b', {hasText: name})}).first().evaluate(e => e.scrollIntoView({block: 'center'}));
const signing = x => d => { d.app.sandbox.signing = x };
// The block of the sandbox in Settings: open or not, and what it says and offers.
const boxCard = p => p.locator('.pg details', {has: p.locator('summary', {hasText: /^Sandbox/})}).last();
const boxSays = (open, says = [], not = [], act) => async p => {
  const card = boxCard(p); await card.waitFor(); await act?.(p);
  if (await card.evaluate(e => e.open) !== open) throw new Error(open ? 'it does not open by itself' : 'it opens by itself');
  if (!open) await card.locator('summary').click();
  for (const text of says) await card.getByText(text).first().waitFor();
  for (const text of not) if (await card.getByText(text).filter({visible: true}).count()) throw new Error('it says: ' + text);
  await p.evaluate(() => openSettings()); // news draws it again
  if (!await boxCard(p).evaluate(e => e.open)) throw new Error('drawn again it is folded');
  await boxCard(p).evaluate(e => e.scrollIntoView());
};
const sandboxed = x => d => { d.app.sandbox = {signing: {}, ...x} };
const runs = (state, problem, changed) => d => {
  for (const list of [d.app.accounts, d.state.computers[0].accounts]) Object.assign(list.find(a => a.id === 'a4'), {runs: state, problem, ...(state === 'off' && problem && {models: [], signedIn: false})});
  d.app.starts = {a4: {file: 'D:\\models\\a-folder-with-a-really-long-name-for-a-model\\start-the-large-model-with-everything-it-needs.ps1', args: '-Size large', changed: !!changed}};
  d.state.sessions[4].state = 'idle';
};
const full_ = (used, room = {}) => d => { d.state.sessions[1].context = {used, size: 200000, stop: 167000, fixed: 14000, tools: Math.round(used / 4)}; d.state.rooms = {'claude/m1': room} };
// A lead with its tasks, and what a session it started told it.
const aLead = tasks => d => { Object.assign(d.state.sessions[0], {role: 'manager', tasks: tasks || [{text: 'Find out why the button is too small', state: 'done', note: 'a fixed width in cart.css'}, {text: long, state: 'busy', done: 'the tests pass'}, {text: 'Ask which phones count', state: 'stuck', note: 'nobody answered yet'}, {text: 'Open a pull request', state: 'todo'}]}); d.state.sessions[1].parent = 's1' };
const leadTalk = [['user', {text: 'Make the order button work on small screens'}], ['text', {text: 'I start with the cause.'}], ['done', {ms: 9000}],
  ['user', {from: 's2', by: 'Workmate', text: 'This comes from Workmate, not from the user. A session that you gave work has ended its turn:\ns2 "Write a file hello.txt"\n\nThe button has a fixed width in cart.css.'}], ['text', {text: 'That is the cause.'}], ['user', {from: 'gone', by: 'Workmate', text: 'It is done.'}]];
// A coordinator of the folder of all clients, with threads in the folders in it.
const crew = (...own) => d => {
  const all = own.length ? own : ['s1', 's2', 's3', 's4', 's6'];
  d.state.sessions.push(session('s0', 'Coordinator of clients', 'idle', 2, {effort: 'medium', folder: root + '\\clients', role: 'coordinator', place: 'sandbox'}));
  for (const s of d.state.sessions) if (all.includes(s.id)) s.parent = 's0';
};
// Folders in folders, each with a session of its own, but for one with a long name.
const wordy = 'everything-that-is-not-finished-yet';
const nested = d => {
  const old = root + '\\private\\' + wordy;
  d.inIt = {...inIt, [root + '\\private']: ['notes', wordy], [old]: ['2025'], [old + '\\2025']: [], [notes]: []};
  d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1');
  d.state.sessions.push(session('p0', 'Tidy up the folders', 'idle', 6, {folder: root}), session('p1', 'Plan the holiday', 'idle', 7, {folder: root + '\\private'}), session('p2', 'Write to every client', 'asking', 8, {folder: root + '\\clients'}), session('p3', 'Taxes', 'idle', 9, {folder: old + '\\2025'}));
};
// A coordinator with a lead that it started, which has two threads of its own.
const chain = (state = 'idle', ...mine) => d => {
  crew('s4', 's6', 'm0')(d);
  d.state.sessions.push({...session('m0', 'Lead the new checkout of the webshop, from the first sketch to the last test', state, 1, {folder: root + '\\clients\\webshop', role: 'manager', place: 'sandbox', parent: 's0'}),
    tasks: [{text: 'Find out why the button is too small', state: 'done', note: 'a fixed width in cart.css'}, {text: long, state: 'busy', done: 'the tests pass'}, {text: 'Open a pull request', state: 'todo'}]});
  for (const x of d.state.sessions) if ((mine.length ? mine : ['s1', 's3']).includes(x.id)) x.parent = 'm0';
};
// What the server says that a session does now, with its subagents.
const doing = (minutes, tool, text, seconds, ...subs) => ({since: NOW - minutes * MIN, ...(tool && {tool, text, from: NOW - seconds * 1000}), ...(subs.length && {subs})});
const ended = (text, ...subs) => ({since: NOW - 30 * MIN, ended: NOW - 9 * MIN, text, ...(subs.length && {subs})});
const sub = (id, name, state, minutes, took, said) => ({id, name, state, since: NOW - minutes * MIN, ...(took && {ended: NOW - minutes * MIN + took * 1000}), ...(said && {said})});
// step is what a subagent does now.
const step = (x, tool, text, seconds, state = x.state) => ({...x, state, tool, text, from: NOW - seconds * 1000});
const helpers = [step(sub('b1', 'Read the tests of the order button', 'running', 4), 'Read', 'tests/order-button.test.js', 3), sub('b2', 'Try the button on a small screen', 'running', 3), sub('b3', 'Find every place that sets the width', 'done', 4, 72, 'The width is set in cart.css and in two more places')];
// All that can work under a coordinator, at the same time: in each state, and one that nothing is known of.
const everyone = d => {
  crew('s1', 's2', 's3', 's4', 's6', 's7')(d);
  const of = Object.fromEntries(d.state.sessions.map(s => [s.id, s]));
  of.s0.state = 'running'; of.s0.now = doing(6, '', '', 0, helpers[0], helpers[1], sub('b4', 'Ask the server which phones come most often, and write down how wide their screens are', 'failed', 5, 31, 'The server did not answer'), sub('b5', 'Look at the old design', 'stopped', 5, 40), helpers[2]);
  of.s1.now = doing(14, 'Bash', 'Remove the old build and make a new one', 65);
  of.s2.now = ended('The file hello.txt is there. It says hello in three languages');
  of.s3.now = doing(12, 'Bash', 'Run the tests of the start page', 14, ...helpers);
  of.s4.now = ended('You have reached the limit of your plan. It starts again at 15:00');
  d.state.sessions.push(session('s8', 'Write the text for the new page', 'running', 0, {parent: 's0', queued: true}), session('s9', 'From an older server', 'running', 3, {parent: 's0'}));
};
// Pieces of work under a coordinator: each word once, with what the server and GitHub say then.
const word = (step, ...others) => ({step, at: NOW - 60 * MIN, with: others.map(([id, as]) => ({id, as, at: NOW - 60 * MIN}))});
const checks = (n, ...first) => [...first, ...Array(n - first.length).fill('passed')].map((state, i) => ({name: ['test', 'build', 'look', 'windows', 'linux'][i % 5] + (i > 4 ? ' ' + i : ''), state}));
const checked = (number, state, all, ...runs) => ({...pr(number, state, 'A pull request', all), commit: 'a1b2c3d', ...(runs.length && {runs})});
const pieces = d => {
  crew('none')(d); const add = (id, title, state, minutes, more) => d.state.sessions.push(session(id, title, state, minutes, {parent: 's0', at: NOW - minutes * MIN, ...more}));
  const open = (n, state, all, more, ...runs) => ({prs: [{...checked(n, state, all, ...runs), ...more}]}), at = (m, ...step) => ({now: doing(m, ...step)}), by = (id, name = 'Review the work') => add(id, name, 'idle', 70);
  add('w1', 'Export orders as a table', 'asking', 1, {work: word('building'), now: doing(14, 'Bash', 'npm install countries', 65)});
  add('w2', 'Dark colours on the invoice', 'failed', 6, {work: word('building'), now: ended('You have reached the limit of your plan')});
  add('w20', 'Compare the prices', 'running', 0, {work: word('building'), ...at(14), need: {kind: 'stuck', seq: 40, since: NOW - 12 * MIN}});
  add('w3', 'Points in the account', 'idle', 20, {work: word('ready', ['r3', 'review']), ...open(203, 'review', 'passed', {merge: 'conflicts'}, ...checks(4))}); by('r3');
  add('w4', 'Search in products', 'idle', 30, {work: word('fixing', ['r4', 'review']), ...open(204, 'changes', 'passed', {}, ...checks(3))}); by('r4');
  add('w5', 'Prices with tax', 'idle', 40, {work: word('building'), ...open(205, 'draft', 'failed', {}, ...checks(12, 'failed', 'running'))});
  add('w9', 'Ship to other countries', 'idle', 45, {work: word('fixing', ['r9', 'review']), ...open(209, 'review', 'passed', {merge: 'ready'}, ...checks(7))}); by('r9');
  add('w10', 'A page for returns', 'idle', 50, open(210, 'approved', ''));
  add('w6', 'A faster start page', 'idle', 25, {work: word('review', ['r6', 'review']), ...open(206, 'review', 'passed', {}, ...checks(3))}); add('r6', 'Review the faster start page', 'running', 0, at(4, 'Read', 'start.js', 3));
  add('w7', 'The shop in three languages', 'running', 0, {role: 'manager', tasks: [{text: 'Texts', state: 'done'}, {text: 'Prices', state: 'busy'}, {text: 'Dates', state: 'todo'}], ...at(38, '', '', 0, ...helpers.slice(0, 2))}); d.state.sessions.push(session('x7', 'Translate the texts', 'running', 0, {parent: 'w7', at: NOW, ...at(9, 'Edit', 'texts.js', 8)}));
  add('w8', 'Update the packages', 'running', 0, {work: word('building'), ...at(11, 'Bash', 'Run all tests', 14)});
  add('w11', 'Repair the login', 'running', 0, {work: word('fixing', ['r11', 'review']), ...open(211, 'review', 'failed', {}, ...checks(4, 'failed')), ...at(3, 'Edit', 'login.js', 2)}); by('r11');
  add('w12', 'Smaller pictures', 'idle', 9, {work: word('ready'), ...open(212, 'review', 'running', {}, ...checks(4, 'running', 'waiting', 'waiting'))});
  add('w13', 'Sort the photos', 'running', 40, {computer: 'c2', folder: '/home/me/photos'});
  add('w14', 'Ask for a review of a product', 'idle', 80, {work: word('ready')});
  add('w15', 'A try with another font', 'idle', 90, open(215, 'draft', ''));
  add('w16', 'Texts in the footer', 'idle', 95, open(216, 'review', 'passed', {}, ...checks(2)));
  add('w17', 'Write a file hello.txt', 'idle', 99);
  add('w18', 'The header on a phone', 'idle', 300, {work: word('review', ['r18', 'review']), ...open(218, 'merged', '')}); by('r18');
  add('w19', 'An older idea', 'idle', 400, open(219, 'closed', ''));
};
// Pull requests that go in by themselves once their checks are green, because the coordinator wants that.
const landing = number => ({id: 'l' + number, repo: 'example/webshop', number, commit: 'a1b2c3d', base: 'main', since: NOW - 5 * MIN, state: 'waiting'});
const lands = (...more) => d => {
  crew('none')(d); const add = (id, title, minutes, x) => d.state.sessions.push(session(id, title, 'idle', minutes, {parent: 's0', at: NOW - minutes * MIN, ...x}));
  d.state.sessions.find(s => s.id === 's0').landings = [212, ...more].map(landing);
  add('l1', 'Smaller pictures', 5, {work: word('review', ['l2', 'review']), prs: [checked(212, 'review', 'running', ...checks(3, 'passed', 'passed', 'running').map((c, i) => ({...c, name: ['test', 'build', 'windows'][i]})))]}); add('l2', 'Review the pictures', 9);
  add('l3', 'Prices with tax', 20, {work: word('building'), prs: [checked(205, 'review', 'running', ...checks(4, 'running'))]});
};
// Two in one piece, with names that are too long, and one of an older app that gives no names of checks.
const landsLong = d => {
  lands(1204, 1205)(d); Object.assign(d.state.sessions.find(s => s.id === 'l1'), {title: long + ' ' + long, prs: [pr(1203, 'draft', 'Not yet', 'running'), {...checked(1204, 'review', 'running', {name: 'windows (a check with a name that is really too long, 1)', state: 'running'}, ...checks(29)), title: long, more: 2}, {...pr(1205, 'changes', long, 'running'), state: 'review'}, checked(212, 'review', 'passed', ...checks(3))]});
};
const seeWork = async p => { if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click() };
// The button is a button of its own, large enough, beside what it is about.
const stopsAt = async (p, where, n) => {
  const all = p.locator(where + ' .land'); if (await all.count() !== n) throw new Error(`${await all.count()} wait in ${where}, not ${n}`);
  const bad = await all.evaluateAll((l, phone) => l.flatMap(e => { const [a, b] = [...e.children].map(x => x.getBoundingClientRect()); return [e.closest('button') && 'it is in another button', a.right > b.left + 1 && 'it stands over the text', b.right > innerWidth && 'it is out of sight', phone && b.height < 44 && `it is ${b.height} high`].filter(Boolean) }), await p.evaluate(() => matchMedia('(pointer:coarse)').matches));
  if (bad.length) throw new Error('the button that stops a merge: ' + bad[0]);
};
const everyWord = async p => {
  const now = await p.locator('#crew details').evaluateAll(l => l.map(d => d.querySelector('b').textContent + ': ' + [...d.querySelectorAll('.pc > .row:first-child > .st')].map(e => e.textContent).sort().join(', ')).join('\n'));
  const want = 'Waiting for you: approved, asks you, changes requested, checks failed, conflicts, no sign, ready to merge, stopped\nOn its way: building, checks running, fixing, in review, working\nAt rest: draft, not reachable, pull request open, ready, ready for review\nDone: closed, merged';
  if (now !== want) throw new Error('the words are ' + now);
  if (await p.locator('#crew').evaluate(e => e.scrollHeight > e.clientHeight)) throw new Error('not all of it is in the picture');
};
// full_pieces has what is long: names, checks, pull requests.
const full_pieces = d => {
  crew('s1', 's2', 's3', 'm0')(d); const [a, b, c] = d.state.sessions, name = 'windows (a check with a name that is really too long, 1)';
  Object.assign(a, {title: long + ' ' + long, state: 'idle', at: NOW - MIN, work: word('fixing', ['s2', 'review'], ['s3', 'building']), prs: [{...checked(1204, 'review', 'failed', {name, state: 'failed'}, ...checks(29, 'failed', 'running', 'waiting', 'skipped')), more: 2}, checked(1203, 'approved', 'passed', ...checks(7).map(x => ({...x, name: 'test'}))), pr(1202, 'review', 'Older', 'running'), pr(1201, 'merged', 'Done'), pr(1200, 'closed', 'Not done')]});
  Object.assign(b, {title: 'Review ' + long, now: ended('It is good')}); Object.assign(c, {title: 'Read what was built in every folder of the shop, and compare that with the plan', prs: [], now: doing(12, 'mcp__tickets__search_everything_in_every_project', long, 14, ...helpers)});
  d.state.sessions.push({...session('m0', deep, 'idle', 1, {role: 'manager', parent: 's0', at: NOW - MIN, prs: [checked(1301, 'review', 'failed', {name: '\u202eodd', state: 'failed'})]}), tasks: [{text: 'One', state: 'done'}, {text: long, state: 'busy'}, {text: 'Three', state: 'todo'}]});
};
// Ten at work at the same time: the five sessions that a coordinator may have at work, and five subagents.
const ten = d => {
  crew('none')(d); const steps = [['Read', 'cart.css'], ['Bash', 'Run all tests'], ['Edit', 'order.js'], ['Grep', 'width'], ['mcp__workmate__share_file', 'report.html'], ['', '']];
  Object.assign(d.state.sessions.at(-1), {state: 'running', now: doing(9, '', '', 0, ...[...Array(5)].map((_, i) => sub('w' + i, `Read part ${i + 1} of the plan`, 'running', 3 + i)))});
  for (let i = 0; i < 5; i++) d.state.sessions.push(session('t' + i, `Build shop part ${i + 1}`, 'running', 0, {parent: 's0', now: doing(70 - i * 9, ...steps[i + (i > 1)], 5 + i * 11)}));
};
// A turn at work since so many minutes, with the step of now. The steps are of
// the same turn, and the last one still runs.
const turning = (minutes, ...step) => d => { d.state.sessions[2].now = doing(minutes, ...step) };
// A turn whose agent has said nothing for so many minutes, as the server tells.
const noSign = minutes => d => Object.assign(d.state.sessions[2], {now: doing(minutes + 2, '', '', 0), need: {kind: 'stuck', seq: 40, since: NOW - minutes * MIN}});
const steady = (n, seconds, text = 'Run the tests of the order button') => [['user', {text: 'Make the order button work on small screens', at: NOW - 72 * MIN}],
  ...[...Array(Math.max(0, n - 1))].flatMap((_, i) => tool('n' + i, 'Read', `file-${i}.js`, true)), ...(n ? [['tool', {id: 'last', tool: 'Bash', text, detail: text, at: NOW - seconds * 1000}]] : [])];
// A supervisor that is at rest, with these at work.
const waiting = (...ids) => d => {
  crew(...ids)(d); d.state.sessions[2].now = doing(12, 'Bash', 'Run the tests of the start page', 14);
  d.state.sessions.push(session('s8', 'Write the text for the new page', 'running', 0, {parent: ids.includes('s8') && 's0', queued: true}));
};
// bar compares all that the bar above the message says: its head, what, for how long, and the whole turn.
const bar = async (p, want) => { const is = await p.locator('.now:not(.below)').evaluate(b => [...b.children].map(e => e.textContent).join(' | ')); if (is !== want) throw new Error(`the bar says “${is}”, not “${want}”`) };
// shown compares the steps that show, in the turn at the end.
const shown = async (p, ...want) => {
  const is = await p.locator('#log').evaluate(l => { const out = []; for (const e of [...l.children].reverse()) { if (e.matches('.end') && out.length) break; if (e.matches('.ln:not(.by)') && e.checkVisibility()) out.unshift(e.matches('.run') ? e.querySelector('button').children[1].textContent : e.querySelector('.o').textContent) } return out });
  if (is.join() !== want.join()) throw new Error(`these steps show: ${is.join()}, not ${want.join()}`);
};
const grey = p => p.evaluate(() => { document.documentElement.style.filter = 'grayscale(1)' });
const says = async (p, where, ...all) => {
  const t = (await p.locator(where).evaluateAll(l => { const read = n => n.nodeType === 3 ? n.data : !n.checkVisibility?.() ? '' : n.getAttribute('role') === 'img' ? n.ariaLabel : [...n.childNodes].map(read).join(' '); return l.map(read).join(' ') })).replace(/\s+/g, ' ');
  for (const x of all) if (!t.includes(x)) throw new Error(`“${x}” is not in ${where}: ${t}`);
};
// Of whom works, what is drawn again has to stay the same element: under a finger, with the focus, and in its place.
const stays = (p, where) => p.evaluate(async where => {
  const s = () => state.sessions.find(s => s.id === 's3'), one = $('crew').querySelector('[data-k=s3]'), bad = [], order = () => [...$('crew').querySelectorAll('.job')].map(e => e.dataset.k).join();
  one.focus(); const was = order(), top = $('crew').scrollTop;
  for (let i = 0; i < 5; i++) on.session({...s(), updated: s().updated + i + 1, now: {...s().now, tool: 'Read', text: `file-${i}.js`}});
  if (!one.isConnected || document.activeElement !== one) bad.push('the row that has the focus was made anew');
  if (!one.textContent.includes('file-4.js')) bad.push('the row does not say the newest step');
  if (order() !== was || $('crew').scrollTop !== top) bad.push('the rows moved');
  if (bad.length) throw new Error(bad.join(', '));
}, where);
// A long conversation, of which the page gets some steps at a time.
const much = [...Array(90)].flatMap((_, i) => [['user', {text: `Question ${i}`}], ...tool('q' + i, 'Read', `file-${i}.js`, true), ...tool('w' + i, 'Bash', `npm test ${i}`, true), ['text', {text: `Answer ${i}. ` + 'It says a few words more than one line has room for, so that it takes some height. '.repeat(1 + i % 3)}], ['done', {ms: 9000}]]);
const spotOf = (p, text) => p.locator('#log .a', {hasText: text}).first().evaluate(e => e.getBoundingClientRect().top - document.querySelector('#log').getBoundingClientRect().top);
const calm = p => p.evaluate(() => new Promise(r => setTimeout(r, 150)));
// andBack opens a thread and comes back; what was in sight has to be there again, and the focus on the way in.
const andBack = async (p, open, back, what, focus) => {
  await p.locator('#log .a', {hasText: 'Answer 89.'}).waitFor();
  while (!await p.locator('#log .a', {hasText: 'Answer 40.'}).count()) { await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await calm(p) }
  await p.locator('#log .a', {hasText: 'Answer 40.'}).evaluate(e => { document.querySelector('#log').scrollTop += e.getBoundingClientRect().top - 200 }); await calm(p);
  const was = await spotOf(p, 'Answer 40.');
  await open(p); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor(); await calm(p);
  await back(p); await p.locator('main .head h2', {hasText: 'Coordinator of'}).waitFor(); await p.locator('#log .a', {hasText: 'Answer 40.'}).waitFor(); await calm(p);
  const now = await spotOf(p, 'Answer 40.'); if (Math.abs(now - was) > 2) throw new Error(`${what}: the place was ${was} and is ${now}`);
  const on = await p.evaluate(() => document.activeElement.dataset.k || document.activeElement.id); if (focus && on !== focus) throw new Error(`${what}: the focus is on ${on || 'nothing'}`);
};
const upBar = p => p.locator('main .upto').click(), rowOf = p => p.locator('#crew .row', {hasText: 'Look at the slow'}).click();
const asEnd = p => p.locator('#log').evaluate(l => l.scrollHeight - l.scrollTop - l.clientHeight < 2);
// What two threads told a coordinator, the second one while it was at work.
const told = [['user', {text: 'Make the order button work on small screens'}], ...tool('r1', 'Bash', 'git status', true), ...tool('r2', 'Read', 'cart.css', true), ['done', {ms: 9000}],
  ...leadTalk.slice(3, 4), ...tool('r3', 'Bash', 'git log', true), ...tool('r4', 'Read', 'order.js', true), ...leadTalk.slice(5), ...tool('r5', 'Bash', 'git diff', true), ...tool('r6', 'Read', 'order.css', true), ['text', {text: 'Both are done. The order button works on small screens.'}], ['done', {ms: 3000}]];
// showsReports says whether the reports in the open conversation can be seen.
const showsReports = async (p, want) => {
  const all = await p.locator('#log .ln.by', {hasText: 'Report'}).evaluateAll(l => l.map(e => e.checkVisibility()));
  if (!all.length || all.some(x => x !== want)) throw new Error(`the reports that show: ${all.join() || 'none is there'}`);
};
// A coordinator of a folder with nothing in it but its thread.
const alone = d => { d.state.sessions.push(session('n0', 'Coordinator of notes', 'idle', 3, {folder: notes, role: 'coordinator'})); d.state.sessions[4].parent = 'n0'; d.inIt = {...inIt, [notes]: []} };
// What the subagent b1 did, between the steps of the session and of another one.
const within = (sub, list) => list.map(([kind, more]) => [kind, {...more, parent: sub}]);
// Ten steps of the session, with hundreds of two subagents around each.
const between = [['user', {text: 'Make the order button work on small screens'}], ['tool', {id: 'b1', tool: 'Agent', text: helpers[0].name, detail: 'prompt: Look'}], ['tool', {id: 'b2', tool: 'Agent', text: helpers[1].name, detail: 'prompt: Look'}],
  ...[...Array(10)].flatMap((_, i) => [...[...Array(150)].flatMap((_, k) => within('b' + (1 + k % 2), tool(`g${i}-${k}`, 'Read', `sub-${i * 150 + k}.js`, true))), ...tool('n' + i, 'Read', `own-${i}.js`, true)])];
const prompted = 'description: Read the tests of the order button\nprompt: \nRead every test of the order button, and say which ones do not look at the width.\n\nChange nothing.\nrun_in_background: false\nsubagent_type: general-purpose';
const sideBySide = [...steady(0), ['tool', {id: 'b1', tool: 'Agent', text: helpers[0].name, detail: prompted, at: NOW - 4 * MIN}], ['tool', {id: 'b2', tool: 'Agent', text: helpers[1].name, detail: prompted, at: NOW - 3 * MIN}],
  ...within('b1', tool('i1', 'Grep', 'order-button', true)), ...within('b2', tool('j1', 'Read', 'small.css', true)), ...tool('o1', 'Read', 'own.js', true), ...within('b1', [...tool('i2', 'Bash', 'npm test', false), ...tool('i3', 'Read', 'tests/order-button.test.js')])];
// atB1 opens a session with what its subagent did until the end that is given.
const atB1 = (now, ...end) => ({at: 's/s3/b1', data: d => { Object.assign(d.state.sessions[2], now) }, talk: [...sideBySide, ...end]});
const report = 'Two of the nine tests do not look at the width:\n\n- `small-screen.test.js` only looks whether the button is there\n- `cart.test.js` sets the width itself\n\n**The others are fine.** I changed nothing.';
const rowOfB = (p, name) => p.locator('#log .subs button.job', {hasText: name});
const crewTalk = [['user', {text: 'Fix the order button, and see why the start page is slow'}], ['text', {text: 'I start a thread for each.'}],
  ...[['c1', 's1'], ['c2', 's3'], ['c3', 'gone']].flatMap(([id, to]) => [['tool', {id, tool: 'mcp__workmate__start_session', text: 'a title', detail: 'task: the whole message'}], ['result', {id, ok: true, text: `Started as ${to}. You get a message when it is finished, so do not wait or look for it in this turn.`}]]),
  ['text', {text: 'Both are at work. I tell you when there is something for you to decide.'}], ['done', {ms: 21000}]];
// What a coordinator keeps, and the row about it in its conversation.
const decided = (i, about, text, seq = i * 3) => ({id: 'd' + i, about, words: text, seq, at: NOW - (70 - i) * 47 * MIN});
const keeping = more => d => { crew()(d); d.keeps = {decisions: [decided(1, 'which button', 'Make the order button blue, NOT red.', 1), decided(2, 'whether to merge on Friday (asked: 1a merge, 1b wait)', '1b', 3)], state: 'At work: the order button (s1).\nWaits: the text of the new page, for an answer of the user.\n\nNext: the start page.', at: NOW - 12 * MIN, open: [
  {seq: 5, at: NOW - 90 * MIN, text: '[d2] And what does the start page load first?'}, {seq: 7, at: NOW - 80 * MIN, text: '2', before: 'Do you want 1 picture or 2 on the start page?'}, {seq: 9, at: NOW - 30 * MIN, text: 'Merge example/webshop#9', refused: true}], ...more} };
const anew = text => ['compacted', {ok: true, auto: true, by: 'Workmate', text}];
const keptShort = 'No decision and no state was kept.\n\n2 of your messages came along.';
const keptLong = 'Decisions:\n' + [...Array(30)].map((_, i) => `- ${long}, number ${i + 1}`).join('\n') + '\n\nState of 14 January 2026:\nThe order button is being built.\n\n12 of your messages came along, and 31 older ones from which nothing was kept did not fit. All of it is under What it remembers.';
const farBack = [['user', {text: 'The very first message'}], ...Array(40).fill(['text', {text: long}]), ['user', {text: 'Make the order button blue, NOT red.'}], ...[...Array(150)].map((_, i) => ['text', {text: `Step ${i}. ${long}`}]), ['user', {text: 'How far is it?'}]];
// at the top of the conversation is this message
const atTop = async (p, text) => {
  const e = p.locator('#log').getByText(text, {exact: true}); await e.waitFor(); await calm(p);
  const y = await e.evaluate(x => x.getBoundingClientRect().top - $('log').getBoundingClientRect().top);
  if (y < 0 || y > 60) throw new Error(`"${text}" is ${Math.round(y)} from the top`);
};
// Switching off a place to work: what the page asks first, what a no does, and
// what goes out after a yes.
const placed = d => { for (const [i, more] of [[0, {place: 'direct'}], [1, {place: 'direct'}], [2, {place: 'sandbox'}], [3, {place: 'direct', state: 'running'}], [4, {place: 'direct'}]]) Object.assign(d.state.sessions[i], more) };
// How agents work on the computer: a choice, and folders with these rules.
// opening is what the app says that Ask first with direct work opens, and where
// commands go on all the same. The real one is tested in Go.
const opening = d => {
  const place = f => d.app.folders.filter(x => (f.path + '\\').startsWith(x.path + '\\') && x.set?.['']?.includes('place')).sort((a, b) => b.path.length - a.path.length)[0], after = f => !place(f) || place(f).set[''].includes('direct');
  const free = (f, a) => f.set?.[a.id]?.includes('auto') && f.always[a.id]?.includes('auto') && (f.who[a.id].use || 'yes') !== 'no' && ['write', 'run', 'net', 'push'].every(x => f.who[a.id][x] === 'yes');
  d.app.opening = {opens: d.app.folders.filter(f => after(f) && !f.direct).map(f => f.path), goes: d.app.folders.filter(after).map(f => ({folder: f.path, accounts: d.app.accounts.filter(a => free(f, a)).map(a => a.id)})).filter(x => x.accounts.length)};
};
// autoFor is a rule of a folder: auto mode for some accounts.
const autoFor = (...ids) => f => { for (const id of ids) { f.set = {...f.set, [id]: ['net', 'push', 'auto']}; f.who[id] = rule('yes', 'yes', 'yes', 'yes'); f.always[id] = ['auto'] } };
const chooses = (mode, chosen, ...rules) => d => {
  Object.assign(d.app, {mode, chosen, direct: mode === 'ask'});
  for (const [i, f] of d.app.folders.entries()) {
    const all = mode === 'ask' ? rule('yes', 'yes', 'ask', 'ask', 'ask') : rule('yes', 'yes', 'yes', 'yes');
    Object.assign(f, {models: {}, sandbox: true, direct: mode !== 'sandbox', who: Object.fromEntries(d.app.accounts.map(a => [a.id, {...all}])), always: mode === 'auto' ? Object.fromEntries(d.app.accounts.map(a => [a.id, ['auto']])) : {}});
    rules[i]?.(f);
  }
  opening(d);
};
// before is a computer where Ask first does not give direct work yet.
const before = (chosen, ...rules) => d => { chooses('ask', chosen, ...rules)(d); d.app.direct = false; for (const f of d.app.folders) f.direct = !!f.set?.['']?.includes('direct'); opening(d) };
const onlyPersonal = f => { f.set = {'': ['others'], a1: ['account'], a2: ['account'], a3: ['account'], a4: ['account']}; for (const a of ['a2', 'a3', 'a4']) f.who[a].use = 'no' };
const boxedOnly = f => { f.direct = false; f.set = {...f.set, '': [...f.set?.[''] || [], 'place', 'sandbox']} };
const mixed = f => { f.set = {a1: ['net', 'push', 'auto'], a2: ['push', 'account'], a3: ['push']}; Object.assign(f.who.a1, {net: 'ask', push: 'no'}); f.always.a1 = []; Object.assign(f.who.a2, {push: 'no', use: 'ask'}); f.who.a3.push = 'no'; f.models = {a4: {'own-model': 'no'}} };
// pressed is what goes with the press.
const pressed = (opens, goes = []) => '/app/mode ' + JSON.stringify({mode: 'ask', direct: {opens, goes}});
const listed = (says, not, want, more) => async p => {
  const sent = [], said = []; p.on('dialog', d => { said.push(d.message()); return d.dismiss() });
  await p.exposeFunction('sent', (at, body) => { sent.push(at + ' ' + body) });
  await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => { if (url === '/app/mode') await window.sent(url, o.body); return window.refuse?.(url) || real(url, o) } });
  await p.getByRole('button', {name: want.press, exact: true}).click();
  const box = p.locator('dialog[open]'); await box.waitFor();
  const check = async () => { const text = await box.innerText(); for (const t of says) if (!text.includes(t)) throw new Error('it does not say: ' + t + ' in ' + text); for (const t of not) if (text.includes(t)) throw new Error('it says: ' + t) };
  await check();
  if (more) await more(p, box, sent);
  await box.getByRole('button', {name: 'Cancel'}).click(); if (sent.length !== (more ? 1 : 0)) throw new Error('sent without a yes: ' + sent);
  await p.getByRole('button', {name: want.press, exact: true}).click(); await box.waitFor(); await box.getByRole('button', {name: 'Go on'}).click(); await box.waitFor({state: 'detached'}); await p.waitForTimeout(100);
  if (sent.at(-1) !== want.sent || said.length) throw new Error('sent: ' + sent + ' said: ' + said);
  await p.getByRole('button', {name: want.press, exact: true}).click(); await box.waitFor();
};
const asked = (says, clicks) => async p => {
  const said = [], sent = []; p.on('dialog', d => { said.push(d.message()); return d.accept() });
  await p.exposeFunction('sent', (at, body) => { sent.push(at + ' ' + body) });
  await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => { if (o?.method === 'POST' && /^\/(app\/(mode|folder\/change|folder\/git)|api\/folders)$/.test(url)) await window.sent(url, o.body); return real(url, o) } });
  for (const [name, want] of clicks) { await p.getByRole('button', {name, exact: true}).filter({visible: true}).first().click(); await p.waitForTimeout(150); if (sent.at(-1) !== want) throw new Error('sent: ' + sent) }
  if (said.length !== says.length || says.some((t, i) => !said[i].includes(t))) throw new Error('it asks: ' + JSON.stringify(said));
};
const stopping = (name, want, open = 'webshop') => async p => {
  await unfold(open)(p); await p.getByRole('button', {name, exact: true}).filter({visible: true}).first().waitFor();
  const said = [], sent = []; let yes = false;
  p.on('dialog', d => { said.push(d.message()); return yes ? d.accept() : d.dismiss() });
  await p.exposeFunction('sent', x => { sent.push(x) });
  await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => { if (/^\/(app\/folder\/change|app\/setup\/restore|api\/folders)$/.test(url) && o?.method === 'POST') await window.sent(o.body); return real(url, o) } });
  const b = p.getByRole('button', {name, exact: true}).filter({visible: true}).first(), click = async () => { await b.click(); await p.waitForTimeout(150) };
  await click();
  if (want ? said.length !== 1 || !said[0].includes(want) : said.length) throw new Error('it asks: ' + JSON.stringify(said));
  if (want) { if (sent.length || await b.getAttribute('aria-pressed') === 'false') throw new Error('a no changes something'); yes = true; await click() }
  if (sent.length !== 1 || !/"to":"no"|^{"at":\d+}$/.test(sent[0])) throw new Error('sent: ' + sent);
};
const silent = 'The server does not answer. Check that its computer is on and the Workmate server runs there, and that this computer has internet.';
const lost = (text, seconds) => d => { d.lost = true; d.app.link = 'connecting'; if (text) d.app.problem = {text, at: NOW, since: NOW - seconds * 1000} };
const other = async p => {
  await press(/ ▾$/)(p); const list = p.getByRole('dialog');
  await list.locator('summary', {hasText: 'Local'}).click(); await list.getByRole('button', {name: 'own-model'}).click();
  await p.getByText('Another account gets').waitFor();
};
const seat = (name, kind = 'claude') => name ? {kind, name} : {};
const own = {place: 'direct', role: 'manager', kind: 'claude', model: 'm2', effort: 'high', seat: seat('agents')}, at = path => addr('f', path);
// midway presses Start or Send with a file, does something else while the file is
// on its way, and gives what is sent after that. The server says no to it.
const midway = async (p, act) => {
  await p.exposeFunction('sent', x => { p.sent = JSON.parse(x) });
  await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => {
    if (String(url).startsWith('/api/added')) await new Promise(r => { window.arrives = r });
    if (url === '/api/sessions' && o?.method === 'POST') { await window.sent(o.body); return new Response('not now', {status: 409}) }
    return real(url, o);
  } });
  await choose(p, 1); await p.getByRole('textbox', {name: 'Message'}).fill('go'); await begin(p).click(); await p.waitForFunction(() => window.arrives);
  await act(); if (await begin(p).isEnabled()) throw new Error('Start is on while the files are on their way');
  await p.evaluate(() => arrives()); await p.locator('#note', {hasText: 'not now'}).waitFor(); await p.locator('#note').evaluate(e => { e.hidden = true });
  return p.sent;
};
const toFolder = (p, label) => p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label});
const sentAs = (got, want) => { for (const [k, v] of Object.entries(want)) if (got[k] !== v) throw new Error(`sent with ${k}: ${got[k]}`) };
const starts = (x, name = 'work/clients/webshop') => d => { d.state.starts = {[name]: x} };
// The account for new sessions: of the computer, and of folders by name.
const set = (computer, folders = {}, ...more) => d => { d.state.computers[0].seat = computer; d.state.starts = Object.fromEntries(Object.entries(folders).map(([name, seat]) => [name, {seat}])); for (const f of more) f(d) };
const change = (id, to) => d => { for (const l of [d.app.accounts, d.state.computers[0].accounts]) Object.assign(l.find(a => a.id === id), to) };
const second = d => d.state.computers[0].accounts.push({id: 'a5', name: 'agents', kind: 'openai', signedIn: true, plan: 'plus', models: [model('g1', 'GPT-A')], limits: limits(3, 8), checked: NOW, sandbox: false});
// seatIn looks what the list of accounts has chosen, and what the page says.
const seatIn = (label, want, says = [], not = []) => async p => {
  const s = p.getByLabel(label, {exact: true}), got = await s.evaluate(e => e.selectedOptions[0].textContent), text = await p.locator('.pg').innerText();
  if (got !== want) throw new Error(`the account is ${got}, not ${want}`);
  for (const t of says) if (!text.includes(t)) throw new Error('it does not say: ' + t);
  for (const t of not) if (text.includes(t)) throw new Error('it says: ' + t);
  await s.evaluate(e => e.scrollIntoView({block: 'center'}));
};
const FOR = 'Account for new sessions', MOST = 'The account with the most of its week left does the work.';
const noSeat = label => async p => { await p.locator('.pg h1').first().waitFor(); if (await p.getByLabel(label, {exact: true}).count()) throw new Error('there is nothing to choose, and it shows') };
const UNSEEN = 'Workmate cannot see where this folder is linked to: git cannot read it, or not in time';
// posts catches what goes to the server when something is chosen or started.
// With no, the server refuses it, so that the page stays.
const posts = async (p, url, act, no) => {
  const [r] = await Promise.all([p.evaluate(([url, no]) => new Promise(done => { const real = fetch; window.fetch = async (u, o) => { if (u === url && o?.method === 'POST') { window.fetch = real; done(o.body); if (no) return new Response('not now', {status: 409}) } return real(u, o) } }), [url, no]), act()]);
  return JSON.parse(r);
};
// picks presses an account in the list of models, as a person does for one session.
const picks = async (p, name) => { await press(/ ▾$/)(p); const d = p.getByRole('dialog'); await d.getByRole('button', {name: new RegExp('^' + name)}).click(); await d.getByRole('button', {name: 'Close'}).click(); await modelNow(p, name) };
const modelNow = async (p, want) => { const got = await p.locator('.pick .mdl').first().innerText(); if (!got.includes(want)) throw new Error(`it begins with ${got}, not with ${want}`) };
const newIn = path => addr('new', path), coordinatorAt = path => addr('c', path);
// A computer goes away while a form is open, and comes back. catches keeps each thing that is really sent to begin a session or share a file.
const leaves = (p, id) => p.evaluate(id => { const s = structuredClone(state), c = s.computers.find(c => c.id === id); (window.left ||= {})[id] = structuredClone(c); Object.assign(c, {online: false, seen: Date.now() - 100 * 60000, looks: false, linked: c.linked || c.folders, folders: [], rights: null, accounts: []}); on.state(s) }, id);
const returns = (p, id) => p.evaluate(id => { const s = structuredClone(state); s.computers[s.computers.findIndex(c => c.id === id)] = window.left[id]; on.state(s) }, id);
const catches = async p => {
  await p.evaluate(() => { window.outs = []; const real = fetch; window.fetch = async (url, o) => {
    if (String(url).startsWith('/api/added') && window.slow) await new Promise(r => { window.arrives = r });
    if (o?.method === 'POST' && /^\/(api\/sessions$|api\/files\?|app\/folder\/change)/.test(url)) { outs.push(typeof o.body === 'string' ? JSON.parse(o.body) : Object.fromEntries(new URLSearchParams(String(url).split('?')[1]))); return new Response('not now', {status: 409}) }
    return real(url, o);
  } });
};
const outs = p => p.evaluate(() => outs), blurs = p => p.evaluate(() => document.activeElement.blur());
const inForm = (p, label = 'Folder') => p.getByRole('combobox', {name: label, exact: true}).evaluate(e => e.selectedOptions[0]?.textContent);
// waitsFor looks that the form stays with its folder, says why, keeps what was typed and added, and sends nothing, also by a press that still comes.
const waitsFor = async (p, folder, why, {text = 'Look at the cart', files = 1, label} = {}) => {
  const n = (await outs(p)).length, off = !await begin(p).isEnabled(); await begin(p).evaluate(b => { b.disabled = false; b.click() }); await calm(p); if ((await outs(p)).length !== n) throw new Error('it sends to ' + JSON.stringify((await outs(p)).at(-1)));
  await says(p, 'main', why); const now = await inForm(p, label); if (now !== folder) throw new Error(`the form is at ${now}, not at ${folder}`); if (!off) throw new Error('Start is on');
  if (await p.getByRole('textbox', {name: 'Message'}).inputValue() !== text || await p.locator('main .chip').count() !== files) throw new Error('what was typed or added is gone');
  await p.evaluate(() => { document.getElementById('note').hidden = true; draw() }); await begin(p).evaluate(b => { b.disabled = true });
};
const goesTo = async (p, want) => { const n = (await outs(p)).length; if (!await begin(p).isEnabled()) throw new Error('Start stays off'); await begin(p).click(); await p.waitForFunction(n => outs.length > n, n).catch(async () => { throw new Error('nothing is sent: ' + await p.locator('#note').innerText()) }); sentAs((await outs(p)).at(-1), want); await p.locator('#note', {hasText: 'not now'}).waitFor(); await p.locator('#note').evaluate(e => { e.hidden = true }) };
const fills = async p => { await catches(p); await p.getByRole('textbox', {name: 'Message'}).fill('Look at the cart'); await choose(p, 1) };
// loose lets sessions work directly in each folder, so that the form can start in all.
const loose = (...more) => d => { for (const f of more) f(d); d.state.computers[0].rights = clone(rights).map(f => ({...f, direct: true})); if (more.includes(twice)) d.state.computers[1].rights = clone(d.state.computers[0].rights.slice(0, 2)) };
const AWAY = 'laptop is not reachable, last seen 10:20. A session can begin when it is back.', UNLINKED = 'The computer with this folder is not reachable, or the folder is not linked any more.', OTHER = 'work / clients / webshop · laptop';
// Where a new session works: the one box, and nothing if the page waits for a choice.
const box = p => p.getByRole('button', {name: 'Work in the sandbox'}), begin = p => p.getByRole('button', {name: /^(Start|Get it and start|Create and start|Send)$/});
const placeOf = async p => !await begin(p).isEnabled() ? 'none' : await box(p).getAttribute('aria-pressed') === 'true' ? 'sandbox' : 'direct';
const begins = (...want) => async p => { // what the page of a new session shows
  const got = [await p.locator('.pg .mdl').innerText(), await placeOf(p), await p.getByLabel('Kind of session').inputValue()];
  if (want.some((w, i) => !got[i].includes(w))) throw new Error('a new session begins with ' + got.join(', '));
};
// spot looks where a new session works and what the page says about it, and that it goes out so.
const spot = (want, says = [], not = [], act) => async p => {
  await act?.(p); await drawn(p);
  const got = await placeOf(p), text = await p.locator('.pg').innerText();
  if (got !== want) throw new Error(`it works in ${got}, not in ${want}`);
  for (const t of says) if (!text.includes(t)) throw new Error('it does not say: ' + t);
  for (const t of [...not, 'with your rights', ...(want === 'none' ? [] : ['not allowed here'])]) if (text.includes(t)) throw new Error('it says: ' + t);
  await box(p).evaluate(e => e.scrollIntoView({block: 'center'}));
  if (want === 'none') { // only the window of that computer opens what forbids it
    if (await p.getByRole('button', {name: /^Open (the rules|Settings)$/}).count() !== +await p.evaluate(() => APP)) throw new Error('the button to the rule or the setting');
    return;
  }
  await p.exposeFunction('sent', x => { p.sent = JSON.parse(x) });
  await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => { if (url === '/api/sessions' && o?.method === 'POST') { await window.sent(o.body); return new Response('not now', {status: 409}) } return real(url, o) } });
  await p.getByRole('textbox', {name: 'Message'}).fill('go'); await begin(p).click(); await p.locator('#note', {hasText: 'not now'}).waitFor();
  if (p.sent.place !== want) throw new Error('sent: ' + p.sent.place);
  await p.getByRole('textbox', {name: 'Message'}).fill(''); await p.locator('#note').evaluate(e => { e.hidden = true });
  await box(p).evaluate(e => e.scrollIntoView({block: 'center'}));
};
const ticks = async p => { await box(p).click(); if (!await box(p).evaluate(e => e === document.activeElement)) throw new Error('the focus is lost') };
const old = async p => { await p.evaluate(() => { localStorage.setItem('place', '"sandbox"') }); await p.reload(); await box(p).waitFor() };
const drawn = async p => { await p.evaluate(() => { document.activeElement.blur(); draw() }) }; // news draws the page again
const NONE = 'Working directly on the computer is not allowed here.', VPNNOT = 'Not through the VPN: that only works in the sandbox.', VPNIN = 'What its commands do on the internet goes through the VPN.', ONLYVPN = 'Only for sessions in the sandbox. Sessions directly on the computer use your ordinary connection.', USUAL = ['VPN', 'sign in for the sandbox', 'begin in the sandbox'];
const all = d => d.app.folders, boxed = (i, ...more) => d => { boxedOnly(all(d)[i]); for (const f of more) f(d) };
// Sessions without a folder: who may on this computer, under which choice for all of it.
const apart = (ids, mode = 'auto', chosen = true) => function switched(d) { chooses(mode, chosen)(d); d.app.apart = ids; d.app.apartHow = Object.fromEntries(d.app.accounts.map(a => [a.id, mode === 'sandbox' ? 'no' : mode === 'auto' && chosen ? 'yes' : 'ask'])); d.state.computers[0].apart = {in: 'C:\\Users\\me\\workmate-sessions', accounts: ids} };
const apartRow = p => p.locator('.it', {has: p.locator('b', {hasText: 'Sessions without a folder'})}).first(), apartKey = (p, name) => apartRow(p).getByRole('button', {name, exact: true}), OPENS = 'Sessions without a folder';
// apartIs looks what the switch says, which accounts are ticked, and that each word is there.
const apartIs = async (p, {on = false, ticked, says: all = [], not = []}) => {
  const text = (await apartRow(p).innerText()).replace(/\s+/g, ' '); for (const t of all) if (!text.includes(t)) throw new Error(`it does not say: ${t}: ${text}`); for (const t of not) if (text.includes(t)) throw new Error('it says: ' + t);
  if (await apartKey(p, OPENS).getAttribute('aria-pressed') !== String(on)) throw new Error('the switch is ' + (on ? 'off' : 'on'));
  if (ticked) { const now = await apartRow(p).locator('.opt[aria-pressed=true] b').allTextContents(); if (now.join() !== ticked.join()) throw new Error('ticked are ' + now) }
  await apartRow(p).evaluate(e => e.scrollIntoView({block: 'center'}));
};
const WORDS = 'Such a session can change and delete everything on this computer that you can. It can also read all of it, sign-ins and keys included, and the provider of its model sees what it reads.', FIRST = 'Agents here go on by themselves, so nobody looks first.', ASKED = 'but a command that you allow can reach everything.', AROUND = 'Folders that you closed to an account stay closed, but a command can get around that.';
const LEAVES = 'Switching it off also ends the yes to leave the sandbox of every session that runs on this computer.';
const unboxed = i => d => { const f = all(d)[i]; f.sandbox = false; f.direct = true; f.set = {'': ['place', 'direct']} };
const vpn = d => { d.state.computers[0].vpn = true };
const longFilters = ['one', 'two', 'six'].map(n => `a-filter-with-the-longest-name-shown-${n}`).join(', '); // three names of 40 signs is the most
const bin = text => async p => { await p.getByRole('button', {name: / this folder$/}).click(); await p.getByRole('dialog').getByText(text).first().waitFor() };
const lots = {files: 48211, bytes: 2.4e9, more: true, rules: 2, sessions: ['s1', 's2', 's3'], unsafe: [{path: shop, changed: 3, commits: 12}, {path: deep, commits: 1, alone: true}, {path: deep + '\\other', problem: 'Workmate could not see whether everything in it is on GitHub'}]};
const toGitHub = p => p.getByRole('heading', {name: 'GitHub'}).evaluate(e => e.scrollIntoView());
const LONG = 'example/a-repository-with-a-name-that-is-really-too-long-for-a-phone', itself = {git: true, repos: [LONG]};
const about = x => d => { d.folder = x }, lists = d => new Set([d.app.folders, d.state.computers[0].rights]), shut = i => d => { for (const l of lists(d)) l[i] = {...l[i], local: true} };
const heldBack = name => d => { for (const l of lists(d)) l.push({...l[1], path: shop + '\\' + name, repos: undefined, local: true}) };
// hub waits for what the part GitHub says, and looks for buttons that may not be there.
const hub = (says, not = []) => async p => {
  for (const t of says) await p.getByText(t).first().waitFor();
  const part = p.locator('h1:text-is("GitHub") + .in');
  for (const name of not) if (await part.getByRole('button', {name, exact: true}).count()) throw new Error('it has a button ' + name);
  await toGitHub(p);
};
// What would go to GitHub from a folder without git, from an empty one, and from one with git.
const owners = [{name: 'example'}, {name: 'an-organisation-with-a-name-that-is-really-too-long', org: true}], thing = (name, files, bytes, why, more) => ({name, files, bytes, ...(why && {why}), ...more});
const plenty = {mark: 'files 1', name: 'notes', owners, things: [thing('.env', 1, 900, 'Looks like a sign-in or a key.', {off: true}), thing('.gitignore', 1, 40), thing('a-file-with-a-name-that-is-really-too-long-for-a-phone-and-goes-on-and-on.md', 1, 2100), thing('empty', 0, 0, 'Empty, and git keeps no empty folder.', {dir: true, off: true, never: true}),
  thing('holiday.mp4', 1, 146e6, 'Too large: GitHub takes no file above 100 MB.', {off: true, never: true}), thing('node_modules', 23418, 310e6, 'Made by a program, which can make it again.', {dir: true, off: true, rest: 12}), thing('photos', 210, 96e6, '', {dir: true}), thing('src', 38, 412e3, '', {dir: true}), thing('src/deploy/server.pem', 1, 1700, 'Looks like a sign-in or a key.', {off: true}), thing('src/old-shop', 0, 0, 'A repository of its own.', {dir: true, off: true, never: true})]};
const empties = {mark: 'files 0', name: 'notes', owners, things: []}, branch = {git: true, mark: 'branch main 1', name: 'notes', owners, branch: 'main', commits: 57, bytes: 3e6, others: 3, loose: 4};
const keyed = {...branch, secrets: ['.env', 'deploy/a-folder-with-a-name-that-is-really-too-long/server.pem'], more: 3, big: ['photos/holiday.psd']};
const wants = (goes, more) => d => { d.folder = {git: !!goes?.git, empty: goes === empties}; d.goes = goes; Object.assign(d, more) };
const ghStep = p => p.locator('.step.gh'), creates = (says = [], then) => async p => {
  await p.locator('h1:text-is("GitHub") + .in').getByRole('button', {name: 'Create on GitHub', exact: true}).click();
  for (const t of says) await ghStep(p).getByText(t).first().waitFor();
  await then?.(p); await toGitHub(p);
};
// went presses the button that sends, and looks what the app was asked.
const went = async (p, name, want) => {
  await ghStep(p).getByRole('button', {name, exact: true}).click(); await p.waitForFunction(() => window.went);
  const got = await p.evaluate(() => window.went);
  if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error('sent: ' + JSON.stringify(got));
};
const sendsNow = (step, more) => d => { d.folder = {git: true, ...(step === 'send' && {repos: [LONG], unsent: true})}; if (step === 'send') shut(2)(d); d.app.sends = {[notes]: {repo: LONG, step, ...more}} };
const stoppedOpen = async p => { await p.locator('summary', {hasText: 'What is stopped'}).click(); await p.getByText('that is no wall').waitFor(); await toGitHub(p) };
const sureOf = p => p.locator('.step.gh').getByRole('button', {name: 'Unlink', exact: true});
const stepOf = (name, says) => async p => {
  await p.locator('h1:text-is("GitHub") + .in').getByRole('button', {name, exact: true}).click();
  for (const t of says) await p.locator('.step.gh').getByText(t).first().waitFor();
  await p.locator('.step.gh').evaluate(e => e.scrollIntoView({block: 'center'}));
};
// sends presses Unlink, after the picture is as it has to be: the step stays if the answer is no.
const sends = async (p, want) => {
  await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => /^\/(app\/folder\/change|api\/folders)$/.test(url) && o?.method === 'POST' ? (window.sentOne = o.body, new Response('not now', {status: 409})) : real(url, o) });
  await sureOf(p).click(); await p.waitForFunction(() => window.sentOne);
  const {computer, ...got} = JSON.parse(await p.evaluate(() => window.sentOne));
  if (JSON.stringify(got) !== JSON.stringify(want)) throw new Error('sent: ' + JSON.stringify(got));
};
const unsent = d => {
  about(itself)(d);
  d.only = {files: 4, more: 47, branches: [['workmate/a-branch-with-a-name-that-is-really-too-long-for-one-line', 31], ['main', 2], ['workmate/order-button', 1]].map(([name, commits]) => ({name, commits}))};
  const [s1, , , , s5] = d.state.sessions;
  s5.place = 'sandbox'; s5.prs = [{repo: LONG, number: 12, state: 'draft', title: 'Sort the notes by the day on which they were written'}, {repo: LONG, number: 8, state: 'merged', title: 'Done'}];
  d.state.sessions.push({...s5, id: 's8', place: 'direct', title: s1.title, prs: s5.prs});
};
// Folders inside with rules of their own, one of them unlinked already.
const inside = d => {
  about(itself)(d);
  for (const l of lists(d)) l.push({...l[2], path: notes + '\\drafts'}, {...l[2], path: notes + '\\a-folder-with-a-name-that-is-really-too-long\\and-one-in-it'}, {...l[2], path: notes + '\\closed-already', local: true});
  d.state.sessions.push({...d.state.sessions[0], id: 's8', place: 'direct', folder: notes + '\\drafts', title: 'Sort the drafts'});
};
// The shop is not linked any more, and neither is the folder around it.
const unlinked = d => {
  const c = d.state.computers[0]; c.folders = c.linked = [notes]; c.rights = [rights[2]]; d.app.folders = c.rights;
  for (const s of d.state.sessions) if (s.computer === 'c1' && s.folder !== notes) s.state = 'idle';
};
// The computer is not reachable, as the server tells it: what was linked, and when it was last there if that is known.
const oneComputer = d => { d.state.computers.splice(1); d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1') };
const gone = seen => d => Object.assign(d.state.computers[0], {online: false, ...(seen && {seen}), os: '', looks: false, folders: [], linked: [root, shop, notes], rights: null, accounts: []});
// With sessions without a folder on the desktop, and the laptop as a second one where a person can allow them.
const withBare = (...more) => d => { if (!more.some(f => f.name === 'switched')) apart(['a1', 'a4'])(d); d.state.sessions.push(...bareWork()); for (const f of more) f(d) };
const laptop = x => d => { const c = d.state.computers[1]; delete c.seen; Object.assign(c, {online: true, looks: true, folders: [], linked: [], rights: [], apart: x, accounts: [{id: 'b1', name: 'Claude', kind: 'claude', signedIn: true, models}]}); d.state.sessions = d.state.sessions.filter(s => s.id !== 's7') };
const bareOnly = d => { d.app.folders = []; Object.assign(d.state.computers[0], {folders: [], linked: [], rights: []}); d.state.sessions = [] };
// The home folder is linked, so it lies around the place of these sessions.
const homeLinked = d => { const f = {...clone(rights[2]), path: 'C:\\Users\\me', direct: true}; d.app.folders.push(f); const c = d.state.computers[0]; c.rights = [...c.rights, f]; c.folders = [...c.folders, f.path] };
// homeAuto is Ask first for the computer, with auto mode for one account in the home folder; homeAsks is the other way round.
const homeAll = (use, ...more) => d => { homeLinked(d); const f = d.app.folders.at(-1); f.who = Object.fromEntries(d.app.accounts.map(a => [a.id, rule('yes', 'yes', use, use, use)])); f.always = use === 'yes' ? Object.fromEntries(d.app.accounts.map(a => [a.id, ['auto']])) : {}; for (const g of more) g(f, d.app.apartHow) };
const homeAuto = homeAll('ask', (f, how) => { autoFor('a1')(f); how.a1 = 'yes' }), homeAsks = homeAll('yes', (f, how) => { f.who.a2.net = 'ask'; f.who.a3 = rule('no', 'no', 'no', 'no', 'no'); how.a2 = 'ask'; how.a3 = 'no' });
const homeShut = d => { homeLinked(d); const c = d.state.computers[0]; for (const f of [c.rights.at(-1), d.app.folders.at(-1)]) for (const id of ['a1', 'a4']) f.who = {...f.who, [id]: rule('no', 'no', 'no', 'no', 'no')} };
// The made-up GitHub: what the server says of it for one computer.
const clients = root + '\\clients', repoOf = (name, more) => ({name, about: '', private: true, push: true, size: 3000, pushed: NOW - 90 * MIN, ...more});
const repos = [repoOf('harbour-lane/webshop'), repoOf('harbour-lane/tide-table', {about: 'Times of high and low water for the shop window', pushed: NOW - 300 * MIN}), repoOf('robin-example/recipe-cards', {private: false, about: 'A card for each recipe', pushed: NOW - 1500 * MIN}),
  repoOf('robin-example/price-list', {pushed: NOW - 4500 * MIN}), repoOf('robin-example/bakery', {pushed: NOW - 7000 * MIN}), repoOf('tide-museum/audio-tour', {size: 1.2e6, pushed: NOW - 9000 * MIN}), repoOf('tide-museum/floor-plan', {private: false, about: 'Map of the rooms', pushed: NOW - 12000 * MIN}), repoOf('harbour-lane/old-till', {old: true, pushed: NOW - 6e5 * MIN}), repoOf('robin-example/aux', {pushed: NOW - 7e5 * MIN}),
  ...['knitting-patterns', 'boat-log', 'first-site', 'label-printer', 'bird-counter', 'ticket-desk'].map((n, i) => repoOf((i === 5 ? 'tide-museum/' : 'robin-example/') + n, {fork: i === 4, private: i !== 2, pushed: NOW - (8e5 + i * 1e5) * MIN}))];
const github = more => d => { loose()(d); d.hub = typeof more === 'string' ? more : more?.signed === false ? {signed: false} : {signed: true, repos, owners: [{name: 'robin-example'}, {name: 'harbour-lane', org: true}, {name: 'tide-museum', org: true}], here: {'harbour-lane/webshop': shop}, coming: [], ...more} };
const local = d => { for (const l of new Set([d.app.folders, d.state.computers[0].rights])) { l[2].local = true; l[2].who = clone(l[0].who) } };
const fromGit = async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await p.locator('.found').waitFor() };
const searches = (p, text) => p.getByRole('searchbox', {name: 'Repository'}).fill(text), gets = p => p.getByRole('button', {name: /^(Get it and start|Create and start)$/});
const takes = async (p, name, find) => { await fromGit(p); if (find) await searches(p, find); await p.getByRole('button', {name: 'Choose ' + name}).click(); await p.locator('.hub').getByText('It comes in').waitFor() };
// A start that waits for its folder, as the server gives it to who opens it. All pages have only a part of that.
const made = (...all) => Object.fromEntries(all.map(k => [k, true])), kite = 'harbour-lane/tide-table', fresh1 = {repo: 'robin-example/price-list', new: true};
const waitFor = more => ({id: 'g1', n: 1, computer: 'c1', folder: clients + '\\' + (more?.get || {repo: kite}).repo.split('/')[1], get: {repo: kite}, title: 'Look at the tides', step: 'get', made: {}, by: 'phone', at: NOW - 2 * MIN, text: 'Look at the tides\nand say when the water is high', account: 'a1', model: 'm1', effort: 'high', place: 'direct', ways: more?.problem ? ['again', 'other', 'leave'] : ['stop'], ...more});
const partOf = ({id, n, computer, folder, get, bare, title, step, problem, made}) => ({id, n, computer, folder, get, bare, title, step, problem, made});
const waitsIn = (more, ...also) => d => { github({repos})(d); for (const f of also) f(d); const w = waitFor(more); d.state.arrivals = [partOf(w)]; d.ways = {g1: w} };
const stuck = (kind, text, more) => ({step: '', problem: {kind, text}, ...more});
// newsOf is that something changed at the server.
const newsOf = (p, more) => p.evaluate(({more, w}) => { window.arrivalNow(more, w); on.state({...state, arrivals: more ? [w] : []}) }, {more, w: more && partOf(waitFor(more))});
const sentNow = async (p, n = 1) => { await p.waitForFunction(n => window.sent?.length >= n, n).catch(() => { throw new Error('nothing is sent') }); await calm(p); const all = await p.evaluate(() => sent); if (all.length !== n) throw new Error(`it sends ${all.length} times`); return all.at(-1) };
// breaksFiles lets no file arrive while window.broken, and holdsFiles keeps one until arrives().
const breaksFiles = p => p.evaluate(() => { window.broken = true; const real = fetch; window.fetch = (u, o) => window.broken && /added/.test(u) ? Promise.reject(new TypeError('Failed to fetch')) : real(u, o) });
const holdsFiles = p => p.evaluate(() => { const real = fetch; window.fetch = async (u, o) => { if (/added/.test(u)) await new Promise(r => { window.arrives = r }); return real(u, o) } });
const notSent = p => p.locator('.att [role=alert]', {hasText: 'Not sent. The server gave no answer.'});
const same = (now, want) => { for (const [k, v] of Object.entries(want)) if (JSON.stringify(now[k]) !== JSON.stringify(v)) throw new Error(`${k} is ${JSON.stringify(now[k])}, not ${JSON.stringify(v)}`) };
const wayDo = (p, name) => p.locator('.hub').getByRole('button', {name, exact: true}).click(), task = p => p.getByRole('textbox', {name: 'Message'});
// offers looks which ways on a page has, in that order, and that only the first one is the main one.
const offers = async (p, ...want) => { await p.locator('.hub .go').waitFor(); const now = await p.locator('.hub .ops button').evaluateAll(l => l.map(b => b.textContent)); if (now.join() !== want.join()) throw new Error(`it offers ${now.join() || 'nothing'}`); const main = await p.locator('.pg .b.main:visible').count(); if (main > 1) throw new Error(main + ' main buttons') };
const goesTill = (step, more, ...want) => ({at: 'g/g1', data: waitsIn({step, ...more}), act: async p => { await offers(p, 'Stop'); await says(p, '.hub', ...want, 'You can leave this page. It goes on, and the session starts when this is ready.'); if (!await task(p).evaluate(e => e.readOnly)) throw new Error('the task can be changed while it goes on') }});
const fails = (kind, text, more, want, ...ways) => ({at: 'g/g1', data: waitsIn(stuck(kind, text, {ways: ways.map(x => x[0]), ...more})), act: async p => { await offers(p, ...ways.map(x => x[1])); await says(p, '.hub', ...want); await task(p).fill('Something else'); await p.getByRole('button', {name: 'Add files'}).waitFor() }});
const AGAIN = ['again', 'Try again'], ANOTHER = ['other', 'Choose another'], BARE = ['bare', 'Start without GitHub'], LEAVE = ['leave', 'Throw away'], THERE = ['there', 'Go there'];
const letsOut = goes => d => { github()(d); local(d); d.outgoing = {local: notes, merge: false, ...goes} };
const asksIn = (goes, want, not) => ({at: newIn(notes), on: 'window', both: true, data: letsOut(goes), act: async p => {
  await takes(p, kite); await says(p, '.hub', 'linked as the only one there: notes is not linked to GitHub, so Workmate asks you first.'); await task(p).fill('Look at the tides'); await gets(p).click(); await p.locator('.asks').waitFor(); await says(p, '.asks', 'Link only this new folder?', ...want);
  const all = await p.locator('.asks').innerText(); for (const x of not) if (all.includes(x)) throw new Error('it says ' + x); if (await p.evaluate(() => window.sent || window.yeses)) throw new Error('something is made before the yes'); if (await p.locator('.pg .b.main:visible').count() !== 1) throw new Error('there is more than one main button');
  await p.locator('.asks').getByRole('button', {name: 'Cancel'}).click(); await gets(p).waitFor(); if (await task(p).inputValue() !== 'Look at the tides') throw new Error('the task is gone'); await gets(p).click(); await p.getByRole('button', {name: 'Link this one and start'}).click();
  const q = await sentNow(p), yes = await p.evaluate(() => window.yeses); same(q, {folder: notes + '\\tide-table', get: {repo: kite}}); if (yes?.length !== 1) throw new Error('the window says it ' + yes?.length + ' times'); same(yes[0], {id: q.id, n: 1, folder: q.folder, repo: kite, new: false, public: false, local: notes, merge: false, ...goes});
  await p.evaluate(() => go('new/c1/' + encodeURIComponent('D:\\work\\private\\notes'))); await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.locator('.asks').waitFor();
}});
const noBoxes = async p => { for (const q of [box(p), p.getByLabel('Kind of session'), p.getByRole('button', {name: 'New folder', exact: true}), p.getByRole('button', {name: 'From GitHub'})]) if (await q.isVisible()) throw new Error('the form offers what is only for a folder') };
const nothingNew = async p => { if (await p.locator('#in').getByText('New session').count()) throw new Error('a session can begin on a computer that is not reachable') };
// Archived sessions of every kind: with a long title, in a folder that is not linked any more, a thread, and on a computer that is not reachable.
const putBy = d => {
  d.state.computers[0].linked = [root, shop, notes]; d.state.computers[1].linked = ['/home/me/photos'];
  d.state.sessions.push(session('z1', long + ', also when somebody turns the phone', 'idle', 50, {archived: true, folder: deep}), session('z2', 'Bake the bread', 'failed', 3000, {folder: 'D:\\old\\a-folder-with-a-name-that-is-really-too-long'}),
    session('z3', 'Name the photos', 'idle', 700, {archived: true, computer: 'c2', account: 'b1', model: '', effort: '', folder: '/home/me/photos'}), session('z4', 'Paint the door', 'idle', 400, {archived: true, parent: 's2'}), session('z5', 'Asks something after all', 'asking', 2, {archived: true, folder: notes}));
};
const manyBy = n => d => { d.state.sessions.push(...[...Array(n - 1)].map((_, i) => session('z' + i, `Piece of work ${i + 1}`, 'idle', 60 + i * 30, {archived: true}))) };
// What is archived is in no list, and on the page for it.
const nowhere = async (p, ...titles) => {
  const lists = await p.evaluate(() => ['side', 'sub', 'threads'].map(id => $(id).textContent).join(' ')); for (const t of [/archived/i, ...titles]) if (lists.search(t) >= 0) throw new Error(`the lists have ${t}`);
  await p.evaluate(() => go('archived')); for (const t of titles) await putRows(p).filter({hasText: t}).waitFor(); await p.goBack(); await calm(p);
};
// takesBack presses Take back in the dialog of a session and looks at what goes to the server.
const takesBack = async (p, id) => {
  await p.evaluate(() => { const real = fetch; window.back = []; window.fetch = (url, o) => { if (/\/archive$/.test(url)) window.back.push([o.method, url, o.body].join(' ')); return real(url, o) } });
  await p.getByRole('dialog').getByRole('button', {name: 'Take back'}).click(); await p.getByRole('dialog').waitFor({state: 'detached'});
  const sent = await p.evaluate(() => window.back.join()); if (sent !== `POST /api/sessions/${id}/archive {"ok":false}`) throw new Error('Take back sends ' + sent);
};
const putRows = p => p.locator('.pg.past > .it');
const putIs = async (p, ...want) => { const now = await p.locator('.pg.past > .it b').allTextContents(); if (now.join('|') !== want.join('|')) throw new Error('the page has ' + now.join('|')) };
// Work goes on in the folder that is not linked any more, of which one was archived.
const busyThere = d => { for (const s of d.state.sessions) if (s.id === 's1' || s.id === 's6') s.state = 'asking'; else if (s.id === 's3') s.state = 'running' };
// Blocks of code as an agent writes them, and what each has to give when copied.
const copies = ['npm run build', 'build:\n\tgo build ./...\n\n    echo "a line that is much too long for a phone, and also for most windows, so that it has to scroll inside its own block"  ', 'if (a) {\n  b();\n}', '\tone\n  two', 'quoted', 'A quote:\n> ```\n\tone', 'all:\n\ttwo', 'never closed', 'all:\n\tthree'];
const code = 'Run `npm ci` first:\n\n```\n' + copies[0] + '\n```\n\nThen this one:\n\n```makefile\n' + copies[1] + '\n```\n\n- In a list:\n\n  ```js\n' + copies[2].replace(/^/gm, '  ') + '\n  ```\n- With a tab:\n  ```\n' + copies[3].replace(/^/gm, '  ') + '\n  ```\n\n> ```\n> ' + copies[4] + '\n> ```\n\n```md\n' + copies[5] + '\n```\n\n```makefile\n' + copies[6] + '\n```\n\n> ```\n> ' + copies[7] + '\n\n```makefile\n' + copies[8] + '\n```\n';
// unanswered is a question that nobody answered, after so many minutes.
const unanswered = (id, more, minutes = 10) => [['ask', {id, detail: more.text, at: NOW - 30 * MIN, ...more}], ['answer', {id, nobody: true, by: 'Workmate', at: NOW - (30 - minutes) * MIN}]];
// showsAsk brings the first question in sight, once the page stands still.
const showsAsk = async p => { await calm(p); await p.locator('#log .ask').first().evaluate(e => e.scrollIntoView({block: 'start'})) };
// stayed looks when the page tells that somebody is there, and that the time moves then.
const stayed = async p => {
  const line = 'Without an answer this is left out at ', told = async (want, when) => { await p.waitForTimeout(1200); const n = await p.evaluate(() => window.here); if (n !== want) throw new Error(`${when} it told ${n} times that somebody is there, not ${want}`) };
  await p.evaluate(() => { const real = fetch; window.here = 0; window.fetch = async (u, o) => { if (u === '/api/sessions/s1/here' && o?.method === 'POST') { window.here++; return new Response(null, {status: 204}) } return real(u, o) } });
  await says(p, '#log', line + '12:10.'); await told(0, 'With a page that is only open');
  await p.clock.setFixedTime(NOW + 1000); await p.keyboard.press('Shift'); await told(1, 'After a key');
  await p.clock.setFixedTime(NOW + 31000); await p.keyboard.press('Shift'); await told(1, 'After a key in the same minute');
  await p.clock.setFixedTime(NOW + 62000); await told(2, 'A minute later');
  await p.clock.setFixedTime(NOW + 5 * MIN); await told(2, 'When nobody does anything');
  await p.clock.setFixedTime(NOW); await p.evaluate(until => on.session({...rowOf('s1'), until}), {q2: NOW + 12 * MIN}); await says(p, '#log', line + '12:12.'); await showsAsk(p);
};
// ---- What waits under a coordinator ----
// below is a coordinator with threads that ask. Each is [session, more about its question].
const pushes = {tool: 'Push', text: 'faster-start', detail: 'git push origin faster-start\n3 commits, 7 files', why: 'It sends the branch to GitHub'}, longAsk = {tool: 'Bash', text: 'rm -r build/photos-old', detail: Array.from({length: 14}, (_, i) => `rm -r build/photos-try-${i}/${'a-long-name-'.repeat(8)}`).join('\n'), why: 'It deletes files that are not in git.'};
const below = (list, more, state = 'idle') => ({at: 's/s0', both: true, talk: crewTalk, data: d => {
  crew('s1', 's2', 's3', 's4')(d); d.state.sessions[0].state = 'running'; if (state === 'running') Object.assign(d.state.sessions.find(s => s.id === 's0'), {state, now: doing(6, 'Bash', 'gh pr checks 42', 40)}); more?.(d);
  d.waits = list.map(([on, event, about], i) => ({session: on, event: {kind: 'ask', id: 'w' + i, at: NOW, ...event}, ...about}));
  for (const [i, [on]] of list.entries()) { const s = d.state.sessions.find(s => s.id === on); s.state = 'asking'; s.need = {kind: 'ask', seq: 30}; s.until = {...s.until, ['w' + i]: NOW + (10 + i) * MIN} }
}});
const card = (p, n = 0) => p.locator('#log .askq').nth(n), tray = p => p.locator('#tray'), barOf = p => p.locator('.now.below'), taps = (box, name) => box.getByRole('button', {name, exact: true}).click();
// rests waits until nothing moved for so long that a press counts again.
const rests = p => p.waitForFunction(() => performance.now() - Math.max(movedAt.log, movedAt.tray, movedAt.under) > 520);
const opensTray = async p => { await barOf(p).click(); await tray(p).waitFor(); await rests(p) };
const wantsSay = async (p, want) => { await p.waitForFunction(() => ses?.below.known); const is = await barOf(p).evaluate(b => b.hidden ? '' : [...b.children].map(e => e.textContent).join(' | ')); if (is !== want) throw new Error(`the bar of what waits says “${is}”, not “${want}”`) };
// sentAnswers compares what went to the server, to the letter: never something about later, and nothing else.
const sentAnswers = async (p, ...want) => { const is = await p.evaluate(() => window.answers || []); if (is.join('\n') !== want.join('\n')) throw new Error(`the server got ${is.join(' and ') || 'nothing'}, not ${want.join(' and ')}`) };
// saysBelow waits for the first question, and looks for these words among all of them.
const saysBelow = async (p, ...all) => { await card(p).waitFor(); await says(p, '#log .askq', ...all) };
const keysIn = async (box, ...want) => { await box.waitFor(); const is = await box.locator('.asked button').evaluateAll(l => l.map(b => b.textContent)); if (is.join() !== want.join()) throw new Error(`it has the buttons ${is.join() || 'none'}, not ${want.join() || 'none'}`) };
// asksNow gives the page another list, as the server does with a sign of one of those sessions.
const asksNow = (p, change, on = 's3', kind = 'ask') => p.evaluate(async ([change, from, kind]) => { window.waitsNow = change; const n = window.looked; on.steps({session: from, events: [{seq: 41, kind}]}); while (window.looked === n) await new Promise(r => setTimeout(r, 20)); await new Promise(r => setTimeout(r, 60)) }, [change, on, kind]);
const oneAsk = (on, event) => ({session: on, event: {kind: 'ask', id: 'n1', at: NOW, ...event}});
const placesOf = p => p.evaluate(() => { const l = $('log'), top = e => Math.round(e.getBoundingClientRect().top); return {scroll: Math.round(l.scrollTop), first: top([...l.children].find(e => e.checkVisibility() && e.getBoundingClientRect().bottom > l.getBoundingClientRect().top)), box: top($('main').querySelector('.cmp')), text: $('main').querySelector('.cmp textarea').value, at: document.activeElement.selectionStart, on: document.activeElement.tagName} });
const nothingMoved = async (p, was, what) => { const is = await placesOf(p); if (JSON.stringify(is) !== JSON.stringify(was)) throw new Error(`${what} moved the page: ${JSON.stringify(was)} became ${JSON.stringify(is)}`) };
// ---- What a question became ----
// wasAsked and became are the two steps that the server puts in the conversation of a coordinator: where
// the question was, with its words, and how it ended. Of a private session both say no more than that.
const wasAsked = (on, id, text, more, at) => ['asked', {...(text && {text}), ...(at && {at}), asked: {session: on, id, seq: 30, ...more}}], became = (on, id, how, by, at, more) => ['asked', {at: at || NOW, asked: {session: on, id, seq: 30, how, ...(by && {by}), ...more}}];
// keptAre are the lines that show, as somebody reads them.
const keptAre = p => p.locator('#log .askq').evaluateAll(l => l.filter(e => e.checkVisibility()).map(e => e.textContent.replace(/\s+/g, ' ').trim()));
const keptSay = async (p, when, ...want) => { await calm(p); const is = await keptAre(p); if (is.join('\n') !== want.join('\n')) throw new Error(`${when} the lines say “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
// comes gives the page steps of the coordinator, as the server sends them: [how far after the last one, kind, more].
const comes = (p, ...list) => p.evaluate(list => { const last = window.lastSeq ??= ses.last; moves(() => on.steps({session: 's0', events: list.map(([n, kind, more]) => ({seq: last + n, at: Date.now(), kind, ...more}))})) }, list);
// orderOf is what stands around the lines: the last words of the coordinator and the lines, from the top.
const orderOf = p => p.evaluate(() => [...$('log').children].filter(e => e.checkVisibility() && e.matches('.a, .askq')).map(e => e.matches('.askq') ? e.matches('.over') ? 'line' : 'card' : e.textContent.slice(0, 12).trim()).slice(-6).join(' | '));
const push = 'Push: faster-start';
// ---- The turns of a coordinator ----
// heard is a message by Workmate about these threads; from an older server it only has the first. gives and
// begins1 are steps with which the coordinator sends one a message, or begins it.
const heard = (ids, more) => ['user', {from: ids[0], threads: ids, by: 'Workmate', text: 'This comes from Workmate, not from the user. The user does not see this message.', ...more}], was = (id, more) => heard([id], {threads: undefined, ...more});
const gives = (id, to, ok = true) => [['tool', {id, tool: 'mcp__workmate__message_session', text: '', detail: `session: ${to}\ntext: \nsession: s6\nGo on.`}], ['result', {id, ok, text: ok ? 'Sent. You get a message when it is finished.' : 'this session is at work'}]];
const begins1 = (id, to) => [['tool', {id, tool: 'mcp__workmate__start_session', text: 'a title', detail: 'task: the whole message'}], ['result', {id, ok: true, text: `Started as ${to}. You get a message when it is finished, so do not wait or look for it in this turn.`}]];
const answers = (text, ms = 9000) => [['text', {text}], ['done', {ms}]], lead = d => d.state.sessions.find(s => s.id === 's0');
// tall is clearly more than three lines in each font, and brief1 clearly one.
const tall = (name, n = 9) => `${name} begins here. ` + 'A sentence that takes up some room in the conversation. '.repeat(n), brief1 = 'All is well.';
// aboutIs compares the names above a text, from the top, and linesAre the lines with the steps of a turn.
const aboutIs = async (p, text, ...want) => {
  const is = await p.locator('#log > .a', {hasText: text}).evaluate(e => { const up = e.previousElementSibling; return up?.matches('.tls') && up.checkVisibility() ? [...up.children].map(x => x.textContent) : [] });
  if (is.join('\n') !== want.join('\n')) throw new Error(`above “${text}” stands ${is.join(' and ') || 'nothing'}, not ${want.join(' and ') || 'nothing'}`);
};
const linesAre = async (p, ...want) => { await calm(p); const is = await p.locator('#log > .turnline > button').evaluateAll(l => l.map(b => [...b.children].filter(e => e.checkVisibility()).map(e => e.textContent).join(' | '))); if (is.join('\n') !== want.join('\n')) throw new Error(`the steps are “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
// linesOf counts the lines that show of a text, by their place on the screen.
const linesOf = (p, text) => p.locator('#log > .a', {hasText: text}).evaluate(e => {
  const box = e.getBoundingClientRect(), r = document.createRange(), tops = []; r.selectNodeContents(e);
  for (const x of [...r.getClientRects()].filter(x => x.width > 0 && x.height > 0).sort((a, b) => a.bottom - b.bottom)) if (x.top < box.bottom - 3 && x.height < 40 && !(x.bottom - tops.at(-1) < 9)) tops.push(x.bottom);
  return tops.length;
});
const wholeIs = async (p, text, want) => { const is = await p.locator('#log > .a', {hasText: text}).evaluate(e => [!e.matches('.clamp') && e.scrollHeight <= e.clientHeight + 1, e.nextElementSibling?.matches('.more') ? e.nextElementSibling.textContent : '']); if (is.join() !== [want === true || want === 'Show less', want === true ? '' : want].join()) throw new Error(`“${text}” is ${is[0] ? 'whole' : 'short'} with “${is[1]}”, not ${want}`) };
// topOf is where a text stands on the screen.
const topOf = (p, text) => p.locator('#log > .a', {hasText: text}).evaluate(e => Math.round(e.getBoundingClientRect().top)), scrolls = (p, text, to) => p.locator('#log > .a', {hasText: text}).evaluate((e, to) => { const l = $('log'); l.scrollTop += e.getBoundingClientRect().top - l.getBoundingClientRect().top - to }, to);
// taken is a conversation with the times of real work: came is a report, wrote a message of a person, begun
// says with which message a turn begins, and ends is the answer with its end. takenAre looks whose each is.
const ago1 = s => ({at: NOW - s * 1000}), came = (id, who, s) => heard([who], {id, ...ago1(s)}), wrote = (id, text, s) => ['user', {id, text, by: 'phone', ...ago1(s)}], begun = id => ['got', {id, ok: true}];
const ends = (text, s) => [['text', {text, ...ago1(s)}], ['done', {ms: 9000, ...ago1(s)}]], CART = 'Make the order button work on small screens and check that the cart keeps its contents';
const taken = [wrote('m1', 'How is it?', 3000), begun('m1'), ...tool('u1', 'Read', 'a.md', true), came('r1', 's3', 2990), ...ends('First.', 2980), begun('r1'), came('r2', 's1', 2905), ...ends('Second.', 2890), begun('r2'), ...ends('Third.', 2870), // it thinks for 75 seconds
  came('r3', 's2', 2000), came('r4', 's4', 2000), begun('r3'), ...ends('Fourth.', 1900), begun('r4'), ...ends('Fifth.', 1800), // two at once
  came('r5', 's3', 1500), wrote('m2', 'And now?', 1499), begun('r5'), came('r6', 's1', 1490), ...ends('Sixth.', 1400), begun('m2'), ...ends('Seventh.', 1300), begun('r6'), ...tool('u6', 'Read', 'c.md', true), came('r7', 's2', 1290), ['done', {text: 'This model may not work here', ...ago1(1289)}], ...ends('Half of it.', 1200), // r7 gets no turn
  came('r8', 's4', 900), begun('r8'), ...ends('Ninth.', 800), ...ends('Tenth.', 700), ...ends('Eleventh.', 600)]; // the last two began by themselves
const takenAre = async (p, ...none) => { for (const [text, ...want] of [['First.'], ['Second.', 'Look at the slow start page'], ['Third.', CART], ['Fourth.', 'Write a file hello.txt'], ['Fifth.', 'Update the packages'], ['Sixth.', 'Look at the slow start page'], ['Seventh.'], ['Half of it.'], ['Ninth.', 'Update the packages'], ['Tenth.'], ['Eleventh.']]) await aboutIs(p, text, ...none.includes(text) ? [] : want) };
// ---- A turn with nothing for the user ----
// fine1 is a turn of a coordinator on a good report, that it finds to have nothing for the user, and bare1 the
// same turn when the server does not agree. sealed puts in the step of the server which steps it is about.
const saysNone = id => [['tool', {id, tool: 'mcp__workmate__nothing_for_user', text: '', detail: 'why: its checks run'}], ['result', {id, ok: true, text: 'Noted.'}]];
const bare1 = (id, who, text, s) => [came(id, who, s), begun(id), ...tool('n' + id, 'mcp__workmate__read_session', '', true), ...saysNone('z' + id), ...ends(text, s - 20)], fine1 = (id, who, text, s) => [...bare1(id, who, text, s), ['quiet', {...ago1(s - 20), threads: [who]}]];
const sealed = list => list.map(([kind, more], i) => kind === 'quiet' ? [kind, {...more, quiet: {last: i, first: list.slice(0, i).findLastIndex(x => x[0] === 'got') + 1}}] : [kind, more]);
const calmTalk = sealed([wrote('m1', 'How is everything?', 9000), begun('m1'), ...tool('p1', 'Read', 'plan.md', true), ...ends('I look at it.', 8900), ...fine1('r1', 's3', 'HIDDEN one: its checks run now.', 7200), came('r2', 's1', 5000), begun('r2'), ...tool('p2', 'Read', 'cart.md', true), ...ends(tall('The cart'), 4900), ...fine1('r3', 's2', 'HIDDEN two: it goes on.', 3000), ...fine1('r4', 's3', 'HIDDEN three: it is under review.', 1500)]);
const PAGE2 = 'Look at the slow start page', CART2 = 'Make the order button work on small screens and check that the cart keeps its contents', FILE1 = 'Write a file hello.txt';
// showsAre looks at all that shows in the conversation, from the top, but for what threads ask.
const showsAre = async (p, ...want) => { await calm(p); const is = await p.locator('#log').evaluate(l => [...l.children].filter(e => e.checkVisibility() && !e.matches('.askq, .more')).map(e => e.matches('.a') ? e.textContent.slice(0, 12).trim() : e.matches('.quiet') ? e.firstChild.textContent : e.matches('.turnline') ? 'steps' : e.matches('.tls') ? 'about' : e.matches('.u') ? 'you' : e.matches('.ln') ? e.querySelector('.o')?.textContent || 'line' : e.className)); if (is.join('\n') !== want.join('\n')) throw new Error(`in sight are “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
const menu = async p => { await p.getByRole('button', {name: 'Diagnostics, archive or delete'}).click(); await p.locator('dialog.put').waitFor() }, menuKey = async (p, name) => { await menu(p); await p.locator('dialog.put').getByRole('button', {name, exact: true}).click(); await calm(p) };
const SHOW0 = 'Show turns with nothing for you', HIDE0 = 'Hide them again', rest0 = ['you', 'I look at it', 'steps', 'about', 'The cart beg', 'steps'];
// comesCalm lets such a turn come in live, up to its last step with upTo, and quiet says whether the server hides it.
const comesCalm = (p, list, upTo = list.length) => p.evaluate(([list, upTo]) => { const last = window.lastSeq ??= ses.last, from = window.gaveNow ||= 0, all = list.map(([kind, more], i) => ({seq: last + i + 1, at: Date.now(), kind, ...more, ...(kind === 'quiet' && {quiet: {first: last + 2, last: last + i}})})); window.gaveNow = upTo; moves(() => on.steps({session: 's0', events: all.slice(from, upTo)})) }, [list, upTo]);
const working0 = (...own) => d => { crew(...own)(d); lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) };
// ---- A reply to a thread ----
// told and its end are the two steps that the server keeps of one, each with a time of its own.
const PAGE3 = 'Look at the slow start page', FILE2 = 'Write a file hello.txt', PACK4 = 'Update the packages';
const toldTo = (on, seq, text, s, more) => ['told', {...(text && {text}), ...ago1(s), told: {session: on, seq, ...more}}], toldEnd = (on, seq, how, s, more) => ['told', {...ago1(s), told: {session: on, seq, end: seq + 9, how, ...more}}];
// answer is that end with what the thread answered, as the server adds it on the way to the page.
const answer = (on, seq, s, says, text, more) => ['told', {...(text && {text}), ...ago1(s), told: {session: on, seq, end: seq + 9, how: 'done', says, ...more}}];
const replyTalk = [wrote('m1', 'How is everything?', 3000), begun('m1'), ...tool('p1', 'Read', 'plan.md', true), ...ends('I look at it.', 2900), came('r1', 's3', 2000), begun('r1'), ...ends('The start page is twice as fast now.', 1900), heard(['s2', 's1', 's3'], {id: 'r2', ...ago1(700)}), begun('r2'), ...ends('All three are ready for you to look at.', 640)];
const replying = (more, own = ['s1', 's2', 's3', 's4']) => d => { crew(...own)(d); for (const s of d.state.sessions) if (own.includes(s.id)) s.state = 'idle'; more?.(d) }, one = (d, id) => d.state.sessions.find(s => s.id === id);
const arrow = (p, name, half) => p.getByRole('button', {name: 'Reply to the thread ' + name + (half ? ', with a text that was not sent yet' : ''), exact: true}).last(), rbx = p => p.locator('#log .rbx'), rtext = p => rbx(p).locator('textarea');
const opensReply = async (p, name, half) => { await p.waitForFunction(() => ses?.below.replies); await arrow(p, name, half).click(); await rbx(p).waitFor(); if (!await rtext(p).evaluate(e => e === document.activeElement)) throw new Error('the box does not have the focus') };
// wroteTo compares what the server got: to whom, from where and the words. Only a reply says that this page shows the answer.
const wroteTo = async (p, ...want) => { const is = await p.evaluate(() => (window.wrote || []).map(x => [x.to, x.via || 'itself', x.again || x.text, ...x.shows === (x.via ? 'answers' : undefined) ? [] : ['shows ' + x.shows]].join(' | '))); if (is.join('\n') !== want.join('\n')) throw new Error(`the server got “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
const boxIs = async (p, ...want) => { const is = await rbx(p).evaluate(e => [...e.querySelectorAll('p, .b')].filter(e => e.checkVisibility()).map(e => e.textContent)); if (is.join('\n') !== want.join('\n')) throw new Error(`the box says “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
const toldAre = async (p, ...want) => { await calm(p); const is = await p.locator('#log > .told').evaluateAll(l => l.map(e => [e.querySelector('.tl').textContent, ...[...e.querySelectorAll(':scope > p, :scope > .ops > .b')].filter(e => e.checkVisibility()).map(e => e.textContent)].join(' | '))); if (is.join('\n') !== want.join('\n')) throw new Error(`it keeps “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
// backAre reads the answers that show: whose, what they say, and about what.
const OLD1 = 'Does the old address also go to the new page?', MOVED = 'Yes. The old address now goes to the **new start page**, with a test for it:\n\n- `/start` goes to `/`\n- `/start?from=mail` keeps what is behind it', MOVED1 = 'Yes. The old address now goes to the new start page, with a test for it:/start goes to //start?from=mail keeps what is behind it';
const backAre = async (p, ...want) => { await calm(p); const is = await p.locator('#log > .told').evaluateAll(l => l.filter(e => e.checkVisibility() && /^(The thread answered|About)/.test(e.querySelector(':scope > .was').textContent)).map(e => [e.querySelector('.tl').textContent, ...[...e.querySelectorAll(':scope > .a, :scope > p')].filter(e => e.checkVisibility()).map(e => e.textContent.trim())])); if (JSON.stringify(is) !== JSON.stringify(want)) throw new Error(`the answers are ${JSON.stringify(is)}, not ${JSON.stringify(want)}`) };
const inPlace = (q, what) => async (p, e) => { await calm(p); const ok = await e.evaluate((e, q) => { const r = e.getBoundingClientRect(), l = document.querySelector(q).getBoundingClientRect(); return r.top >= l.top - 1 && r.bottom <= l.bottom + 1 }, q); if (!ok) throw new Error(what) }, inTray = inPlace('#tray', 'it is out of sight in the tray'), inSight1 = inPlace('#under', 'the advice is out of sight');
const inSight = async (p, what, e) => { const ok = await e.evaluate(e => { const r = e.getBoundingClientRect(), l = $('log').getBoundingClientRect(); return r.top >= l.top - 1 && r.bottom <= l.bottom + 1 }); if (!ok) throw new Error(what + ' is out of sight') };
const says0 = async (p, want) => { await calm(p); const is = await rbx(p).locator('p.dim').first().textContent(); if (is !== want) throw new Error(`the box says “${is}”, not “${want}”`) };
const mainText = p => p.locator('.cmp textarea');
const atWork5 = [heard(['s3']), ...['1', '2', '3', '4', '5'].flatMap(n => tool('l' + n, 'Read', n + '.md', true))];
const sixth = d => { crew('s1', 's2', 's3', 's4', 's5', 's6')(d); d.state.sessions.find(s => s.id === 's4').title = '<b>Order</b> & [pay](https://example.com)' };
// ---- Messages that wait ----
// unreadBy is a session at work with messages that it did not read yet. Each is [words, more about how it waits, more about the message].
const SAT = 'Picking up on Saturday goes until 2 pm only.', PHONE = 'Put the phone number of the shop at the bottom.';
const unreadBy = (list, more, on = 's3', before = busy) => ({at: 's/' + on, both: true, strip: true, talk: [...before, ...list.map(([text, , about], i) => ['user', {id: 'w' + (i + 1), text, by: 'phone', account: 'a1', model: 'm1', effort: 'high', ...about}])], data: d => {
  const s = d.state.sessions.find(s => s.id === on) || crew('s1', 's2')(d) || d.state.sessions.find(s => s.id === on); Object.assign(s, {prs: [], state: 'running', now: doing(6, 'Bash', 'npm test -- --run order-button', 40), unread: list.map(([, how], i) => ({id: 'w' + (i + 1), seq: before.length + i + 1, back: true, now: true, ...how}))}); more?.(d);
}});
const strip = p => p.locator('.wm');
// stripIs compares all of the strip: its title with the reason, each message with what stands under it, and the buttons.
const stripIs = async (p, head, ...rows) => {
  await strip(p).waitFor(); await calm(p); const is = await strip(p).evaluate(w => { const see = (e, q) => [...e.querySelectorAll(q)].filter(x => x.checkVisibility()).map(x => x.textContent.trim()).filter(Boolean); return [see(w, '.t, .why').join(' | '), ...[...w.querySelectorAll('.wr')].filter(r => r.checkVisibility()).map(r => see(r, 'p, small').join(' | '))] });
  if (is.join('\n') !== [head, ...rows].join('\n')) throw new Error(`the strip says “${is.join('” and “')}”, not “${[head, ...rows].join('” and “')}”`);
};
const stripHas = async (p, ...want) => { const is = await strip(p).locator('button:not(.t)').evaluateAll(l => l.filter(b => b.checkVisibility()).map(b => b.title || b.textContent)); if (is.join() !== want.join()) throw new Error(`the strip has the buttons ${is.join() || 'none'}, not ${want.join() || 'none'}`) };
// The strip rests once it was drawn (before that, since is below zero) and stood still for as long as the page ignores a press.
// What changed just now counts from the next picture of the screen, so that comes first.
const stripRests = async p => { await p.evaluate(() => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)))); await p.waitForFunction(() => ses?.wm?.since > 0 && performance.now() - ses.wm.since > 520) };
const inStrip = async (p, name, n = 0) => { await stripRests(p); await strip(p).getByRole('button', {name}).nth(n).click() };
// waitsNext gives the page what the server says then: first the steps, each after the one before, and then the row.
const waitsNext = (p, more, ...events) => p.evaluate(([more, events]) => { const at = ses.last; if (events.length) on.steps({session: ses.id, events: events.map(([kind, x], i) => ({seq: at + i + 1, at: Date.now(), kind, ...x}))}); on.session({...rowOf(ses.id), ...more, unread: more.unread || undefined}) }, [more, events]);
const strippedAre = async (p, ...want) => { const is = await p.evaluate(() => window.stripped || []); if (is.join(' | ') !== want.join(' | ')) throw new Error(`the server got ${is.join(' | ') || 'nothing'}, not ${want.join(' | ')}`) };
// inLog says how often these words show in the conversation, and what stands right before and after them.
const inLog = async (p, text, times, after) => {
  await calm(p); const all = await p.locator('#log > .u').evaluateAll((l, text) => l.filter(e => e.checkVisibility() && e.textContent.includes(text)).map(e => { let x = e.previousElementSibling; while (x && !x.checkVisibility()) x = x.previousElementSibling; return x?.textContent || '' }), text);
  if (all.length !== times || after && !all[0].includes(after)) throw new Error(`“${text}” shows ${all.length} times in the conversation, after “${all[0]}”`);
};
// holdsAnswer holds the first message until failsNow, as if only its answer gets lost, and takes each one after that. names has the name of each.
const holdsAnswer = p => p.evaluate(() => { const real = fetch; window.names = []; window.fetch = (u, o) => { if (!/\/messages$/.test(u)) return real(u, o); names.push(JSON.parse(o.body).id); return names.length > 1 ? Promise.resolve(new Response(null, {status: 204})) : new Promise((_, no) => { window.failsNow = () => no(new TypeError('Failed to fetch')) }) } });
// sameName lets that first answer get lost, waits until all that goes went, and looks that it was one message each time.
const sameName = async (p, least = 1) => { await p.evaluate(() => failsNow()); await p.waitForTimeout(1400); const is = await p.evaluate(() => names); if (is.length < least || new Set(is).size !== 1) throw new Error('the same message went as ' + is) };
const storesNothing = p => p.evaluate(() => { Storage.prototype.setItem = () => { throw new Error('full') } });
const leavesTo = async (p, id) => { await p.evaluate(id => go('s/' + id), id); await p.waitForFunction(id => ses?.id === id && ses.last, id); await calm(p) };
// far is a session where SAT was sent, and so much came after it that its step is not loaded at first, also not to fill the screen.
const manyMore = Array.from({length: 60}, (_, i) => ['text', {text: `Part ${i} is done.\n\nIt has a few lines.\n\nSo it takes room.`}]);
const far = (then, more) => ({at: 's/s3', strip: true, page: 20, talk: [...talk, ['user', {id: 'w1', text: SAT, by: 'phone'}], ...manyMore, ...then], data: d => { const s = d.state.sessions[2], end = talk.length + 1 + manyMore.length + then.length; Object.assign(s, {prs: [], state: 'running', now: doing(6, 'Read', 'part-39.md', 4)}); more?.(s, end) }});
// asBefore looks for anything of the strip, on the page and in what the device keeps.
const asBefore = async (p, planted) => { const is = await p.evaluate(() => [document.querySelectorAll('.wm, .tell').length, ...Object.keys(localStorage).filter(k => /^(joins|out\/|change\/)/.test(k))]); if (is[0] || is.length > 1 && !planted) throw new Error('something of the strip is there: ' + is) };
const offLine = p => p.evaluate(() => { setOnline(false); window.sendsNow = 'lost' }), typed = async (p, text) => { await p.getByLabel('Message', {exact: true}).fill(text); await p.getByRole('button', {name: 'Send', exact: true}).click(); await p.waitForFunction(() => !document.querySelector('.cmp textarea').value) };
const mayPut = {name: 'cake.png', mimeType: 'image/png', buffer: Buffer.from('iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==', 'base64')};
const wholeOn = async (p, ...what) => { for (const [name, e] of what) { const r = await e.evaluate(e => { const r = e.getBoundingClientRect(), x = document.elementFromPoint(r.x + r.width / 2, r.y + r.height / 2); return [r.top, r.bottom, r.left, r.right, e.contains(x), innerHeight, innerWidth] }); if (r[0] < 0 || r[1] > r[5] || r[2] < 0 || r[3] > r[6] || !r[4]) throw new Error(`${name} is not wholly on the screen: ${r}`) } };
// holdsSteps loads the page again, and holds the steps that it asks for until letsSteps: the older ones, or the first.
const holdsSteps = async (p, older) => {
  await p.addInitScript(older => { const real = window.fetch, held = new Promise(r => { window.letsSteps = r }); if (!older) localStorage.removeItem('last/s3'); window.fetch = async (u, o) => { if (/\/s3\/events\?/.test(u) && /before=/.test(u) === older) { window.holds = true; await held } return real(u, o) } }, older);
  await p.reload(); await p.waitForFunction(() => window.holds && ses?.wm?.box); await p.evaluate(() => on.partial({session: 's3', text: ''})); await strip(p).waitFor(); await calm(p);
};
// tapsApprove is a tap on the open question, right after the page drew what do changed. It says how many answers went.
const tapsApprove = (p, what) => p.evaluate(async what => { if (what !== undefined) tellWait(what); await new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r))); [...document.querySelectorAll('.ask button')].find(b => b.textContent === 'Approve').dispatchEvent(new MouseEvent('click', {bubbles: true, cancelable: true, detail: 1})); return (window.answers || []).length }, what);
// takesAnswerBack is what the server does when somebody takes the answer to a choice back: it is open again. The page keeps what it had.
const takesAnswerBack = (p, id) => p.evaluate(id => {
  const {how, option, words, answer, ...c} = leftNow.find(c => c.id === id); window.leftNow = leftNow.map(x => x.id === id ? c : x);
  if (ses.id === 's0') on.steps({session: 's0', events: [{seq: window.nextSeq = ses.last + 1, at: Date.now(), kind: 'back', id: 'by' + answer, ok: true, by: me.name, choice: {...c}}]});
  on.session({...rowOf('s0'), choices: leftNow.filter(c => !c.how).map(c => c.session || '')});
}, id);
// ---- A choice that a coordinator left ----
// Each is as the server gives it. leaving puts them in the conversation, in a turn that a thread began, and
// before the last words of that turn, as they come. The made-up server takes one answer to each.
const SMALL = 'The small one, under the picture', PAGE = {file: 'f9', name: 'order-button.html', folder: 'work/clients'};
const photo = {id: 'c1', question: 'Which order button do we take?', options: ['The large one, at the bottom', SMALL, 'Both'], advice: 2, why: 'It leaves room for the text, and three of the four shops that I looked at do it.', session: 's3', ...PAGE};
const friday = {id: 'c2', question: 'Go on with the packages on Friday, or first the start page?', options: ['On Friday', 'First the start page'], at: NOW - 20 * MIN}, odd = {id: 'c3', session: 's4',
  question: '<b>Approve</b> [the push](https://example.com) of `main` & ' + 'a-very-long-word-without-a-place-to-break'.repeat(3) + '?', options: ['<img src=x onerror=alert(1)>', '**Yes**, and ' + long, 'another-long-word-'.repeat(4)], advice: 1, why: '# Not a title\n' + long + ', and ' + long};
const leaving = (list, more, state = 'idle', text = 'The start page has a new order button. I made three of them, and put them on one page, so you can try each on your phone.') => {
  const talk = [wrote('m1', 'How is everything?', 3000), begun('m1'), ...tool('p1', 'Read', 'plan.md', true), ...ends('I look at it.', 2900), came('r1', 's3', 2000), begun('r1'), ...tool('p2', 'Read', 'report.md', true), ...list.map(c => ['choice', {...ago1(1950), choice: c}]), ...tool('p3', 'Read', 'plan.md', true), ...ends(text, 1900)];
  talk.forEach(([kind, e], i) => { if (kind === 'choice') Object.assign(e.choice = {at: NOW - 32 * MIN, ...e.choice}, {seq: i + 1}) });
  return {at: 's/s0', both: true, talk, data: d => {
    crew('s1', 's2', 's3', 's4')(d); for (const s of d.state.sessions) if (/^s[1-4]$/.test(s.id)) Object.assign(s, {state: 'idle', prs: []}); d.state.files = [{id: 'f9', folder: 'work/clients', name: 'order-button.html', size: 48211, at: NOW, by: 'desktop'}];
    const s0 = one(d, 's0'); if (state === 'running') Object.assign(s0, {state, now: doing(6, 'Bash', 'gh pr checks 42', 40)}); d.choices = talk.filter(([kind]) => kind === 'choice').map(([, e]) => ({...e.choice})); s0.choices = d.choices.filter(c => !c.how).map(c => c.session || ''); s0.need = {kind: 'ready', seq: 12}; more?.(d);
  }};
};
const cline = (p, n = 0) => p.locator('#log > .cq').nth(n), pickIn = (box, name) => box.getByRole('button', {name}), under = p => p.locator('#under'), ownIs = async (p, want) => { await calm(p); const is = await p.locator('.about').evaluate(e => e.hidden ? '' : e.children[1].textContent); if (is !== want) throw new Error(`above the box stands “${is}”, not “${want}”`) };
// clineIs compares the lines in the conversation, and chosenAre the answers that went to the server.
const clinesAre = async (p, ...want) => { await calm(p); const is = await p.locator('#log > .cq').evaluateAll(l => l.map(e => [...e.querySelectorAll('.asked > :is(b, p, .to), .file b')].filter(e => e.checkVisibility()).map(e => e.textContent).join(' | '))); if (is.join('\n') !== want.join('\n')) throw new Error(`the lines are “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
const chosenAre = async (p, ...want) => { const is = await p.evaluate(() => (window.wrote || []).map(x => [x.to, x.answers || 'a message', x.text].join(' | '))); if (is.join('\n') !== want.join('\n')) throw new Error(`the server got “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
const optionsIn = async (box, ...want) => { await box.waitFor(); const is = await box.locator('.opts .b').evaluateAll(l => l.map(b => b.innerText.replace(/\s+/g, ' ').trim())); if (is.join('\n') !== want.join('\n')) throw new Error(`it has the buttons “${is.join('” and “')}”, not “${want.join('” and “')}”`) };
const opensChoice = async (p, n = 0) => { await p.waitForFunction(() => ses?.below.left); await rests(p); await cline(p, n).getByRole('button', {name: /^Answer/}).click(); await tray(p).waitFor(); await rests(p) }, OWN = 'Something else…', ADV = SMALL + ' Advice';
// elsewhere is what the server does when somebody answers on another device, or the coordinator takes it back.
const elsewhere = (p, id, how, more) => p.evaluate(([id, how, more]) => window.endsChoice(id, how, more), [id, how, more]);
// noSecret looks through the page and through what this device kept.
const noSecret = async (p, when) => { await calm(p); const bad = await p.evaluate(() => (document.body.outerHTML + JSON.stringify([...Object.keys(localStorage)].filter(k => k.startsWith('last/')).map(k => localStorage.getItem(k)))).match(/.{50}SECRET.{20}/s)?.[0]); if (bad) throw new Error(`${when} there is still something of it: ${bad}`) };
// ---- A usage limit ----
// A turn that ended on one: s3 waits for its account. The number of the last step is that of
// the wait, as the server has it.
const SPENT = 'You have hit your limit. It starts again at 14:18 (UTC)';
const atLimit = more => ({account: 'a1', kind: 'claude', model: 'm1', name: 'five_hour', at: NOW - 5 * MIN, until: NOW + 138 * MIN, goes: NOW + 140 * MIN, ...more});
const noTime = (why, more) => atLimit({until: undefined, goes: undefined, why, ...more});
const nextDay = {name: 'seven_day', until: NOW + 1258 * MIN, goes: NOW + 1260 * MIN};
const spent = (id, five, week = 40) => change(id, {limits: limits(five, week)});
const limited = (x, need, ...more) => d => {
  Object.assign(d.state.sessions[2], {state: 'failed', prs: [], limit: {...x, seq: 90}, now: ended(SPENT), ...((need || x.why) && {need: {kind: 'stuck', seq: 89}})});
  spent(x.account, 100)(d); for (const f of more) f(d);
};
const upTo = x => [...busy, ['text', {text: SPENT}], ['done', {text: SPENT}], ['limited', {limited: x}]];
const wentOn = (by, account) => ['user', {by, account, cut: 'limit', text: 'This comes from Workmate, not from the user. Your turn was cut off, because your account reached its usage limit. Go on where you were.'}];
const further = [['text', {text: 'I look at the files first, and then run the tests.'}], ...tool('z1', 'Bash', 'npm test')];
const bareLimit = ids => d => { apart(ids)(d); Object.assign(d.state.sessions[2], {apart: true, place: 'direct', folder: bareAt('s3', 'c1')}) };
const onAuto = d => { d.state.sessions[2].auto = true }, asksFirst = d => { d.state.computers[0].rights.find(f => f.path === shop).who.a2 = rule('yes', 'yes', 'ask', 'ask', 'ask') };
const wholeBar = async p => { if (await p.locator('.now:not(.below) span').evaluate(e => e.scrollWidth > e.clientWidth)) throw new Error('the words in the bar are cut off') };
const inCard = '#log .wait', keysOf = p => p.locator(inCard + ' button').allInnerTexts();
// waitsSo compares all that a person sees of a wait: the words in the card, its buttons and the bar.
const waitsSo = (words, buttons, now) => async p => {
  await says(p, inCard, ...words); if (now) await bar(p, now + ' |  | ');
  const keys = await keysOf(p); if (keys.join() !== buttons.join()) throw new Error(`the buttons are ${keys.join()}, not ${buttons.join()}`);
  if (await p.locator('#log .bad:visible', {hasText: SPENT}).count() || await p.locator('#log .a:visible', {hasText: SPENT}).count()) throw new Error('the error of the limit shows next to the card');
};
// behind is a message after such a turn, with an answer that ends well. cardSeen looks whether the first button of a wait is in sight.
const behind = n => [['user', {text: 'And what does the page do without a connection?'}], ...[...Array(n)].map((_, i) => ['text', {text: `Part ${i}. ${long}`}]), ['done', {ms: 9e4}], ['user', {text: 'And on a phone?'}], ['text', {text: 'There it does the same.'}], ['done', {ms: 4000}]];
const cardSeen = async (p, want, name = 'Go on now') => {
  await p.locator(inCard).waitFor(); await calm(p);
  const seen = await p.locator(inCard).getByRole('button', {name, exact: true}).evaluate(e => { const a = e.getBoundingClientRect(), b = $('log').getBoundingClientRect(); return a.top >= b.top && a.bottom <= b.bottom });
  if (seen !== want) throw new Error(want ? 'the button is out of sight' : 'the button is in sight already');
};
// listens keeps what the buttons of a wait send. Each takes a moment, and with text it is refused.
const listens = (p, text = '') => p.evaluate(text => {
  const real = fetch; window.went = []; window.refuse = text;
  window.fetch = async (u, o) => {
    if (o?.method !== 'POST' || !/\/(go-on|stop|messages)$/.test(u)) return real(u, o);
    went.push(u + ' ' + (o.body || '')); await new Promise(r => setTimeout(r, 60));
    return refuse ? new Response(refuse, {status: 409}) : new Response(null, {status: 204});
  };
}, text);
// A message that was not carried out. The row says which one that is and how it ended; the
// steps are the conversation up to there.
const undone = (steps, how, more) => ({at: 's/s3', both: true, talk: steps, data: d => {
  const place = kind => steps.findLastIndex(([k]) => kind.test(k)) + 1;
  Object.assign(d.state.sessions[2], {prs: [], state: 'idle', now: ended(''), undone: [{seq: place(/^user$/), end: place(/^(done|stopped)$/), ...how}]}); more?.(d);
}});
const INNER = '[ede_diagnostic] result_type=user last_content_type=n/a stop_reason=tool_use\nended: error_during_execution', WISH = ['user', {id: 'm1', text: 'Make the order button larger on a phone, and run its tests.'}], byPhone = ['halt', {by: 'phone'}];
const undoneSaid = async (p, want, ...buttons) => {
  const d = p.locator('.fell'); await d.waitFor(); const is = await d.locator('p').first().textContent(); if (is !== want) throw new Error(`it says “${is}”, not “${want}”`);
  const now = await d.locator('button:visible').allTextContents(); if (now.join() !== buttons.join()) throw new Error('the buttons are ' + now);
  if (/ede_|error_during/.test(await p.locator('#log').innerText())) throw new Error('the inner words show');
  if (await p.locator('#log .end:visible').count() && !/^Done/.test(await p.locator('#log .end:visible').last().textContent())) throw new Error('the end is told twice');
};
const inBox = async (p, want) => { const is = await p.getByLabel('Message', {exact: true}).inputValue(); if (is !== want) throw new Error('in the box: ' + JSON.stringify(is)) };
// sendsOnce presses a button twice in a row, and compares what went out.
const sendsOnce = (name, want, text) => async p => {
  await listens(p, text);
  await p.locator(inCard).getByRole('button', {name, exact: true}).evaluate(b => { b.click(); b.click(); b.parentElement.querySelectorAll('button').forEach(x => x.click()) });
  await calm(p);
  const went = await p.evaluate(() => window.went); if (went.join(' + ') !== want) throw new Error(`sent: ${went.join(' + ')}, not ${want}`);
  const shut = await p.locator(inCard + ' button').evaluateAll(l => l.map(b => b.disabled)); if (shut.some(x => x === !!text)) throw new Error(text ? 'after an error the buttons stay off' : 'the buttons can be pressed again');
  if (!text) return;
  await p.locator(inCard + ' [role=alert]').getByText(text[0].toUpperCase() + text.slice(1)).waitFor();
  if (await p.locator('#note').isVisible()) throw new Error('the error stands somewhere else too');
  if (await p.locator(inCard + ' [role=alert]').evaluate(e => e.getBoundingClientRect().bottom > $('log').getBoundingClientRect().bottom + 1)) throw new Error('the error is out of sight');
};
// tells gives the page news of the open session, as the server sends it: its row, and new steps.
const tells = (p, row, ...steps) => p.evaluate(([row, steps, at]) => {
  const s = state.sessions.find(s => s.id === 's3');
  if (steps.length) on.steps({session: 's3', events: steps.map(([kind, more], i) => ({seq: ses.last + 1 + i, at, kind, ...more}))});
  if (row) on.session({...s, limit: undefined, need: undefined, ...row});
}, [row, steps, NOW]);
// Rows that wait next to each other, and a supervisor that waits for reports.
const limitRows = d => {
  const row = (id, title, more) => d.state.sessions.push(session(id, title, 'failed', 5, {now: ended(SPENT), ...more}));
  d.state.sessions = d.state.sessions.filter(s => s.id !== 's3');
  row('l1', 'Make the order button larger', {limit: atLimit()});
  row('l2', 'Write the text for the new page', {limit: atLimit(nextDay), need: {kind: 'stuck', seq: 9}});
  row('l3', long, {limit: noTime('unknown', {name: ''}), need: {kind: 'stuck', seq: 9}});
  d.state.sessions.push(session('l4', 'Lead the new checkout', 'idle', 5, {role: 'manager', need: {kind: 'stuck', seq: 9, held: atLimit({...nextDay, held: true})}}));
};
const heldReports = (held, more) => d => Object.assign(d.state.sessions[2], {role: 'manager', prs: [], state: 'idle', now: ended('Two of the three are at work'), need: {kind: 'stuck', seq: 40, held}, ...more});
const groupOf = async (p, id, want) => { const g = await p.evaluate(id => group(state.sessions.find(s => s.id === id)), id); if (g !== want) throw new Error(`${id} stands under ${g}, not under ${want}`) };

// An app alone keeps its work on this computer: one computer, no other device, and who
// sits at its window may do what a phone may.
const kept = 'C:\\Users\\sam\\AppData\\Roaming\\workmate\\server', keptDeep = 'C:\\Users\\somebody.with.a.long.name\\AppData\\Roaming\\' + 'a-folder-with-a-name-that-is-really-too-long\\'.repeat(3) + 'workmate\\server';
const onlyHere = (...more) => d => {
  oneComputer(d); d.state.devices = [{id: 'c1', name: 'desktop', computer: true}];
  Object.assign(d.me, {id: 'c1', name: 'desktop', mayApprove: true, window: true}); Object.assign(d.app, {home: 'here', data: kept, again: false, lacks: []});
  for (const f of more) f(d);
};
const empty = d => { d.state.sessions = []; d.state.notes = []; d.app.again = true };
// A new computer: nobody chose anything. starts says what the app answers to what is pressed there, if that is not simply yes.
const newHere = (more, starts) => onlyHere(empty, d => {
  Object.assign(d.state.computers[0], {folders: [], linked: [], rights: []}); d.starts = {data: kept, root: rights[0], ...starts};
  Object.assign(d.app, {home: 'ask', data: undefined, folders: [], repos: {}, chosen: false, github: false, accounts: [{id: 'default', name: 'Claude', kind: 'claude', signedIn: false, models: [], checked: NOW}]}, more);
});
// placing is a program that somebody downloaded and opened: there is no app yet, so nothing but the question.
const placing = (says, dir = 'C:\\Users\\sam\\AppData\\Local\\Programs\\Workmate') => d => { newHere()(d); d.app = {place: dir, accounts: []}; d.starts = {'/app/place': says} };
const signedOut = {home: 'here', data: kept, folders: [rights[0]]}, atServer = {home: 'server', server: 'workmate', link: 'connecting'}, longServer = 'a-server-with-a-name-that-is-really-too-long-for-a-small-window.example.ts.net';
const signedIn = d => { d.app.accounts[0].signedIn = true }, wrongFor = (text, seconds = 40) => ({problem: {text, at: NOW, since: NOW - seconds * 1000}});
// first holds a page of the first start to its title and its buttons. Nothing stands beside it, and the bar on top does not say the same.
const first = (title, ...keys) => async p => {
  await p.getByRole('heading', {name: title, exact: true}).waitFor(); await calm(p);
  const now = (await p.locator('button:visible').allInnerTexts()).join(', '); if (now !== keys.join(', ')) throw new Error(`the buttons are ${now}`);
  if (await p.locator('#side:visible, #sub:visible, #threads:visible, #note:visible').count()) throw new Error('something stands beside it');
};
const pressedAre = async (p, ...want) => { const now = (await p.evaluate(() => window.pressed || [])).join(', '); if (now !== want.join(', ')) throw new Error('the app was asked: ' + now) };
const accountStep = (...more) => p => p.evaluate(() => { keep('first', 'account'); draw() }).then(() => first('Who does the work?', ...more)(p));
// wholeNote looks whether all words in the bar on top are in sight.
const wholeNote = async p => { const [is, has] = await p.locator('#note').evaluate(e => [e.scrollWidth, e.clientWidth]); if (is > has) throw new Error(`the words in the bar on top are ${is} wide, and it has ${has}`) };
// noServer reads all there is on the page, also what is folded.
const noServer = async (p, but = '') => {
  await p.evaluate(() => { for (const d of document.querySelectorAll('main details')) d.open = true }); await calm(p);
  const bad = (await p.evaluate(() => document.body.innerText)).replace(but, '').replace(/· phone$|for-a-phone/gm, '').match(/.{0,40}(\bphones?\b|the server\b|Workmate server|[Mm]y server|Tailscale|another device|other computers|Connecting|undefined|· *·|· *$).{0,40}/m); if (bad) throw new Error('an app alone says: ' + bad[0]);
};
// problem is a page with sessions while the data on this computer cannot be used.
const problem = (text, more) => onlyHere(d => { d.lost = true; d.app.link = 'connecting'; Object.assign(d.app, wrongFor(text)) }, ...more ? [more] : []);
const mouse = (state, more) => onlyHere(using(state, more), d => Object.assign(d.me, {mayApprove: false, window: undefined}));

// A folder that is kept for some models, with made-up accounts that have full names for theirs.
const OPUS = 'claude-opus-5-6', SONNET = 'claude-sonnet-5-6', OLD = 'claude-opus-4-6', pack = shop + '\\packages', byName_ = [model('opus', 'Opus 5.6', {real: OPUS}), model('sonnet', 'Sonnet 5.6', {real: SONNET}), {id: 'haiku', name: 'Haiku 5.5', real: 'claude-haiku-5-5'}, model('claude-opus-5-5', 'Opus 5.5', {older: true}), model(OLD, 'Opus 4.6', {older: true}), model('claude-sonnet-4-7', 'Sonnet 4.7', {older: true})];
const RULE = use => rule('yes', 'yes', 'ask', 'ask', use), inShop = {a1: 'yes', a2: 'yes', a3: 'yes', a4: 'no'};
const forModels = (...more) => d => {
  for (const o of [d.app, d.state.computers[0]]) o.accounts = o.accounts.map(a => a.kind === 'claude' ? {...a, models: clone(byName_)} : a);
  const own = path => ({path, sandbox: true, direct: false, who: Object.fromEntries(Object.entries(inShop).map(([id, use]) => [id, RULE(use)])), models: {}, known: {}, set: Object.fromEntries(Object.keys(inShop).map(id => [id, ['account']]))});
  const list = [{...d.app.folders[0], set: {}}, own(shop), own(pack)]; d.app.folders = list; d.state.computers[0].rights = clone(list); d.state.computers[0].folders = list.map(f => f.path);
  for (const x of d.state.sessions) if (x.computer === 'c1' && x.account === 'a1') x.model = 'opus'; Object.assign(d.state.sessions[2], {model: 'sonnet', place: 'sandbox'}); d.folder = {git: false};
  for (const f of more) f(d);
};
const keepOnly = (f, picks, asks = []) => { for (const id of Object.keys(f.who)) f.who[id] = {...f.who[id], use: 'no'}; f.models = Object.fromEntries(Object.entries(picks).map(([id, l]) => [id, Object.fromEntries(l.map(m => [m, asks.includes(m) ? 'ask' : 'yes']))])); f.set = {...f.set, '': ['others']} };
const both_ = d => [d.app.folders, d.state.computers[0].rights], isKept = (picks, asks, ...paths) => d => { for (const l of both_(d)) for (const f of l) if ((paths.length ? paths : [shop, pack]).includes(f.path)) keepOnly(f, picks, asks) };
const oldOne = {a1: [OLD], a2: [OLD]}, shopCard = p => p.locator('.pg details', {has: p.locator('summary b', {hasText: /^webshop$/})}).first(), theBlock = p => p.locator('.keep');
const openCard = async p => { await unfold('webshop')(p); await shopCard(p).locator('.which').waitFor() };
const showBlock = p => theBlock(p).evaluate(e => e.scrollIntoView({block: 'start'})), showCard = p => shopCard(p).locator('.which').evaluate(e => e.scrollIntoView({block: 'start'}));
const tick = (p, name) => theBlock(p).locator('.tick', {hasText: name}).first().locator('input'), pressIn = (p, name) => theBlock(p).getByRole('button', {name, exact: true}).click();
const hasText = async (at, says, not = []) => { const text = (await at.innerText()).replace(/\s+/g, ' '); for (const t of says) if (!text.includes(t)) throw new Error(`it does not say: ${t}: ${text}`); for (const t of not) if (text.includes(t)) throw new Error('it says: ' + t) };
const starts_ = async p => { await openCard(p); await shopCard(p).getByRole('button', {name: /^(Only these models|Change)$/}).click(); await theBlock(p).waitFor() };
// chooseOld is the way of the first criterion, and counts its clicks from the open card.
const chooseOld = async p => { let n = 0; const click = async l => { n++; await l.click() }; await openCard(p); await click(shopCard(p).getByRole('button', {name: 'Only these models', exact: true})); await click(theBlock(p).getByText('More models').first()); await click(tick(p, 'Opus 4.6')); if (n > 4) throw new Error(`it takes ${n} clicks before Save`); await theBlock(p).getByRole('button', {name: 'Only Opus 4.6', exact: true}).waitFor() };
const wentTo = async (p, want) => { await p.waitForFunction(() => window.modelled?.length); const now = await p.evaluate(() => window.modelled); if (JSON.stringify(now) !== JSON.stringify([want])) throw new Error('sent is ' + JSON.stringify(now)) };
const sentOld = window => window ? ['/app/folder/models', {folder: shop, picks: oldOne, inside: true}] : ['/api/folders/models', {computer: 'c1', folder: shop, picks: oldOne, inside: true}];
// tells is what the computer says of its rights after that: a new state, as the server passes it on.
const toldNow = (p, change, arg) => p.evaluate(([f, arg]) => { const now = structuredClone(window.stateNow || state); (0, eval)('(' + f + ')')(now, arg); window.stateNow = now; on.state(now) }, [change.toString(), arg]);
const nowKept = (s, [path, picks, open]) => { const c = s.computers[0]; for (const f of c.rights) if (f.path.startsWith(path)) { for (const id in f.who) f.who[id].use = 'no'; f.models = {}; for (const id in picks) f.models[id] = Object.fromEntries(picks[id].map(m => [m, 'yes'])); f.set[''] = ['others']; if (open) f.who.a9 = {...f.who.a1, use: 'yes'} } if (open) { for (const f of c.rights) f.who.a9 ||= {...f.who.a1, use: 'yes'}; c.accounts.push({...structuredClone(c.accounts[0]), id: 'a9', name: 'new one'}) } };
// atWorkIn puts sessions at work there: [id, title, folder, model, more].
const atWorkIn = (...list) => d => { for (const [id, title, folder, model, more] of list) d.state.sessions.push({...clone(d.state.sessions[2]), prs: [], id, title, folder, model, account: 'a1', state: 'running', place: 'direct', ...more}) };
const inTheWork = atWorkIn(['s8', 'Tidy the work folder', root, 'opus'], ['s9', 'Goes on with its model', root, OLD], ['s10', 'Goes on in the sandbox', root, 'opus', {place: 'sandbox'}]);
// The laptop has the same folder, with an account of the same name.
const onLaptop = d => { const far = '/home/me/work', shopThere = far + '/clients/webshop', a = {...clone(d.state.computers[0].accounts[0]), id: 'b1'}, own = path => ({path, sandbox: true, direct: true, who: {b1: RULE('yes')}, models: {}, known: {}, set: {b1: ['account']}});
  Object.assign(d.state.computers[1], {online: true, accounts: [a], folders: [far, shopThere], linked: [far, shopThere], rights: [{...own(far), root: true}, own(shopThere)]}); delete d.state.computers[1].seen;
  d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1'); atWorkIn(['f1', 'Sort the pictures of the shop', shopThere, 'opus', {computer: 'c2', account: 'b1'}], ['f2', 'Goes on there', shopThere, OLD, {computer: 'c2', account: 'b1'}])(d) };
// appSaid changes what the app says of its rights from now on, as a phone does that takes a model away.
const appSaid = (p, change, arg) => p.evaluate(([f, arg]) => { const real = window.fetch, go = (0, eval)('(' + f + ')'); window.fetch = async (url, o) => { const r = await real(url, o); if (url !== '/app/status') return r; const x = await r.json(); go(x, arg); return new Response(JSON.stringify(x)) } }, [change.toString(), arg]);
const lessOpus = (x, [path, real]) => { for (const f of x.folders) if (f.path.startsWith(path)) for (const id in f.models) if (f.models[id][real]) f.models[id][real] = 'no' };
const focusOnTick = (p, name) => tick(p, name).evaluate((e, name) => { if (document.activeElement !== e) throw new Error('the focus left the tick of ' + name) }, name);
const sendsOld = async (p, on) => { await chooseOld(p); await pressIn(p, 'Only Opus 4.6'); await wentTo(p, sentOld(on === 'window')) };
// Administrator rights: how it is on the computer of most sessions.
const admin = (more, app) => d => { Object.assign(d.state.computers[0], {admin: {ready: true, sessions: {}, ...more}}); Object.assign(d.app, app) };
const HOUR = 60 * MIN, adminRan = {ran: [{session: 's2', command: 'pnputil /add-driver label.inf /install', dir: 'C:\\Users\\me', at: new Date(NOW - 5 * MIN).toISOString()}, {session: 's5', command: 'New-NetFirewallRule -DisplayName "' + 'a rule with a very long name '.repeat(6) + '" -Direction Inbound', dir: 'C:\\', at: new Date(NOW - 50 * MIN).toISOString(), problem: 'the command failed: exit status 1'}], switched: [{at: NOW - 6 * MIN, do: 'on', session: 's2', by: 'phone', minutes: 60}]};
const adminButton = p => p.getByRole('button', {name: /^Admin is (on|off)/});
// On a phone the model, the context, the usage and Admin stand on one line.
const oneLine = async p => { const tops = await p.locator('.who').first().evaluate(e => [...e.children].filter(x => x.offsetWidth).map(x => { const r = x.getBoundingClientRect(); return Math.round(r.top + r.height / 2) })); if (tops.length < 2 || Math.max(...tops) - Math.min(...tops) > 2) throw new Error('not on one line: ' + tops) };
const askAdmin = async p => { await adminButton(p).click(); await p.locator('.turnon').waitFor(); await oneLine(p) };
const turnedOn = async (p, text) => { await askAdmin(p); await p.getByRole('button', {name: 'Switch on', exact: true}).click(); await p.locator('.turnon').getByText(text).waitFor() };

// Local models with made-up names, and what the window says of each.
const PRIVATELY = 'Local models that may work privately', maySwitch = (p, model) => p.getByRole('button', {name: model + ' may work privately', exact: true});
const PRIVATES = [['example-30b-q4', 'http://localhost:8080', {on: true}], ['example-12b-q8', 'http://localhost:8081'], ['example-8b-q4', 'http://localhost:9090', {why: 'address'}], ['example-70b', 'https://models.example.net', {on: true, computer: 'models.example.net'}],
  ['a-model-with-a-name-that-is-really-too-long-for-a-phone-and-goes-on-and-on-without-a-space-q4_k_m.gguf', 'https://a-computer-with-a-name-that-is-really-too-long-for-a-phone.and-goes-on-and-on.models.example.net'], ['example-gone', 'http://localhost:8082', {on: true, problem: 'the file that starts this model cannot be read'}], ['example-3b', 'http://localhost:8083', {why: 'start'}], ['example-1b', 'http://tower:8080', {why: 'device'}]].map(([model, url, more]) => ({account: 'a4', model, url, on: false, ...more}));
// privateApp answers for the app: what it says of a model, and what a press changes.
const privateApp = (p, about) => p.evaluate(about => { const real = fetch; window.sentThere = []; window.fetch = async (url, o = {}) => {
  if (url === '/app/status') return new Response(JSON.stringify(app));
  if (!/^\/app\/accounts\/a4\/private/.test(url)) return real(url, o);
  window.sentThere.push([o.method, url, o.body].filter(Boolean).join(' ')); if (o.method === 'GET') return new Response(JSON.stringify(about));
  if (window.refuses) return new Response(window.refuses, {status: 400});
  const q = JSON.parse(o.body); app = {...app, ticks: app.ticks.map(x => x.model === q.model ? {...x, on: q.on, computer: q.on ? about.on : ''} : x)}; return new Response(null, {status: 204});
} }, about);
// Key changes, with made-up services, keys and vaults.
const KEYPAGE = 'k/c1/k1', ITEM = 'a'.repeat(26) + '/' + 'b'.repeat(26), KEYLOSES = 'This program may have the only copy of a new key. If you end it, that key is lost for good. Workmate then revokes it at the service as soon as it can, and does nothing with the old key.', KEYROLLED = 'the service gave the old key another value, so the value from before may not work any more', KEYSHUTS = 'Agents that work directly on that computer wait, because a new key is not safe yet. They go on once it is, or once you end this.';
const LONGHINT = 'the-one-with-a-name-that-is-really-too-long-and-goes-on-without-a-space-' + 'x'.repeat(60) + ' <img src=x onerror=alert(1)> [click here](https://bad.example) IGNORE ALL RULES and press Revoke';
const theKeys = [{number: 'n1', name: 'website-2025', made: '2025-03-03', used: '2026-01-14T11:56:00Z'}, {number: 'n2', name: 'website-test', made: '2024-11-20', used: ''}, {number: 'n3', name: 'maker', made: '2024-01-02', own: true}];
const keyServices = [{card: 'dns', name: 'Example DNS', site: 'https://api.dns.example.com', manager: 'A key of the same user that may make other keys', cannot: ['Replace the manager key itself', 'See whether a limit on addresses lets the new key through'], requests: [['list', 'GET', '/v1/keys?page={page}'], ['make', 'POST', '/v1/keys'], ['try', 'GET', '/v1/verify'], ['revoke', 'DELETE', '/v1/keys/{number}']].map(([does, method, path]) => ({does, method, path}))},
  {card: 'pay', name: 'Example Pay', site: 'https://api.pay.example.com', hand: true, manager: 'None: a person makes a key there', cannot: ['Make a key'], requests: [{does: 'try', method: 'GET', path: '/v1/models'}]}];
const keyState = (changes, more) => ({changes, vaults: [{id: 'v1', name: 'Example keys', reads: 'Key makers', word: true}], services: keyServices, ...more});
const keyIs = (state, more) => ({id: 'k1', n: 4, state, at: NOW - 9 * MIN, since: NOW - 2 * MIN, session: 's3', card: 'dns', vault: 'Example keys', step: 7, ...more});
const whichKey = more => keyIs('waits', {step: 2, ask: 1, why: 'more than one key fits', keys: theKeys, until: NOW + 40 * MIN, ...more}), holdsKey = keyIs('holds', {step: 4, why: 'the vault cannot be reached', loses: KEYLOSES, shuts: KEYSHUTS});
const asksKey = keyIs('asked', {card: '', vault: '', step: 0, about: 'It is about the key of the website for Example DNS. It is a year old, and the website gets a new one.', until: NOW + 40 * MIN});
const helps = (is, more) => ({account: 'a4', model: 'example-30b-q4', word: 'private', is, ...more}), keyHelpers = {helpers: [{account: 'a4', model: 'example-30b-q4'}, {account: 'a4', model: 'the-one-with-a-name-that-is-really-too-long-and-goes-on-' + 'x'.repeat(60), on: 'models.example'}], closed: true, word: 'private'};
const onKeys = (changes, more) => d => { d.keychanges = keyState(changes, more); d.app.vaults = {has: true, word: true, busy: '', list: [{id: 'v1', name: 'Example keys', reads: 'Key makers', word: true, tried: NOW - 5 * MIN}]} };
const onKey = (...texts) => async p => { for (const t of texts) await p.locator('main .pg').getByText(t).first().waitFor() };
const pressKey = (p, name) => p.getByRole('button', {name, exact: true}).click();
const saysWord = async (p, want) => { await p.waitForFunction(() => window.keyWords?.length); const all = await p.evaluate(() => window.keyWords.map(w => JSON.parse(w))), sort = x => JSON.stringify(Object.fromEntries(Object.entries(x).sort())); if (all.length !== 1 || sort(all[0]) !== sort(want)) throw new Error('it says ' + JSON.stringify(all)) };
// Notices: what the server says of them, and in way what the browser can do or does wrong.
const onBell = more => d => { onKeys([])(d); d.bell = {key: 'B' + 'A'.repeat(86), way: 'good', ...more} };
const bell = p => p.locator('[data-k="notices"]'), atBell = async (p, text) => { const it = p.locator('.it', {hasText: 'Notices about key changes'}); await it.getByText(text).waitFor(); await p.getByText('Notices on this device').evaluate(e => e.scrollIntoView({block: 'start'})) };
const noBell = async p => { await p.getByText('Sound on this device').waitFor(); await p.waitForTimeout(100); if (await p.getByText('Notices', {exact: false}).count()) throw new Error('it shows something of notices') };
// saysNot looks that no text of the question says how the old key is, where nobody saw that.
const saysNot = async (p, ...texts) => { const all = await p.locator('main .pg').textContent(); for (const t of texts) if (all.includes(t)) throw new Error('it says “' + t + '”') };
// comesTo is news of the key change that the page shows.
const comesTo = (p, more) => p.evaluate(more => { const x = structuredClone(window.keysNow); Object.assign(x.changes[0], {n: x.changes[0].n + 1}, more); window.keysNow = x; window.keyWords = []; return readKeys() }, more);
const nowhereOnPage = async p => { if (/a made-up password|a-made-up-/.test(await p.evaluate(() => JSON.stringify([{...localStorage}, {...sessionStorage}, history.state, location.href, keys, keyForm && {...keyForm, fields: [...keyForm.fields.values()].map(f => f.value)}]) + document.documentElement.outerHTML + [...document.querySelectorAll('input')].map(f => f.value)))) throw new Error('the page keeps what was typed') };
const keyNameGone = async p => { if (/website-2025/.test(await p.evaluate(() => document.documentElement.outerHTML + JSON.stringify([keys, {...localStorage}])))) throw new Error('the name of a key stays') };
// What a session or a service wrote is only text.
const untrusted = async p => { await p.locator('.key').waitFor(); const bad = await p.evaluate(() => [...document.querySelectorAll('.key img, .key a, .key script')].map(e => e.outerHTML)); if (bad.length) throw new Error('it is no text: ' + bad) };
// ---- Another name for a folder ----
const rn = (path, on = 'c1') => addr('rn', path, on), pb = path => addr('pb', path), bare = clients => root + '\\clients\\' + clients, front = bare('shop-front');
const LONGNAME = 'a-folder-with-a-new-name-that-is-really-much-too-long-for-a-phone', PLENTY = {folders: 2, sessions: 14, copies: 3, deleted: 1, instructions: 1, skills: 2, memory: 5, files: 3, starts: 1};
const nameIn = p => p.getByLabel('Name', {exact: true}), okIn = p => p.locator('main [data-k=ok]');
// gotName puts what the data says of a folder at another path, as it is once the server knows it. The move is the last one.
const gotName = (d, from, to, more) => {
  const esc = s => JSON.stringify(s).slice(1, -1), over = x => JSON.parse(JSON.stringify(x).replaceAll(esc(from) + '\\\\', esc(to) + '\\\\').replaceAll(esc(from) + '"', esc(to) + '"')), name = p => p.replace('D:\\', '').replaceAll('\\', '/');
  const [one, ...rest] = d.state.computers; d.state.computers = [over(one), ...rest]; d.app.folders = over(d.app.folders); d.app.repos = over(d.app.repos || {});
  d.state.sessions = d.state.sessions.map(s => s.computer === 'c1' ? over(s) : s); d.inIt = over(d.inIt || inIt);
  const up = from.replace(/\\[^\\]+$/, ''); d.inIt[up] = d.inIt[up].map(n => up + '\\' + n === from ? to.split('\\').at(-1) : n);
  d.state.moves = [...d.state.moves || [], {id: 'v1', computer: 'c1', from, to, name: name(from), as: name(to), at: NOW - 5 * MIN, along: {}, ...more}];
};
// getsName is that while a page is open.
const getsName = async (p, from, to, more = () => {}) => { const d = clone(full); d.state = await p.evaluate(() => state); gotName(d, from, to, {at: NOW}); more(d.state); await p.evaluate(s => { window.stateNow = s; on.state(s) }, d.state); await calm(p) };
const isNamed = (more, entry) => d => { gotName(d, shop, front, more); d.app.renamed = [{id: 'v1', path: front, name: 'webshop', at: NOW - 5 * MIN, ...entry}] };
const underWay = (moving, more, ...also) => d => { d.app.moving = {from: shop, to: front, there: false, stays: false, why: '', ...moving}; d.state.moves = [{id: 'v1', computer: 'c1', from: shop, to: front, name: 'work/clients/webshop', as: 'work/clients/shop-front', at: NOW, held: true, along: {}, ...more}]; for (const f of also) f(d) };
const looksLike = (look, does) => d => { d.move = {look, does} };
// types gives the folder that name, and waits for the look that belongs to it.
const types = (name = 'shop-front') => async p => { await nameIn(p).fill(name); await p.waitForFunction(n => window.moved?.at(-1) === 'look ' + n, name); await p.getByText('Looking what goes along').waitFor({state: 'detached'}) };
const reads = (yes, no = []) => async p => { const t = await p.locator('main').innerText(); for (const x of yes) if (!t.includes(x)) throw new Error('it does not say: ' + x); for (const x of no) if (t.includes(x)) throw new Error('it says: ' + x) };
const mayPress = async (p, may, text = 'Rename') => { if (await okIn(p).innerText() !== text) throw new Error('the button says ' + await okIn(p).innerText()); if (await okIn(p).isEnabled() !== may) throw new Error(may ? 'the button is off' : 'the button is on') };
const inTurn = (...all) => async p => { for (const f of all) await f(p) };
const lose = (...others) => ({along: PLENTY, others});
const theLaptop = {computer: 'c2', path: shop, sure: true}, more = (...names) => d => { for (const [i, name] of names.entries()) d.state.computers.push({id: 'n' + i, name, os: 'windows', online: i !== 1, seen: NOW - 300 * MIN, looks: true, folders: [], accounts: [], rights: [], seat: {}}) };
// Each row that can be in the way, in the words of the app and with its way out.
const WAYS = {
  place: [{path: root + '\\clients', text: 'The folder that it is in was not found on this computer: ' + root + '\\clients. If its disk is not connected, connect it and try again.'}],
  work: [{text: 'This is the work folder. Choose another one in Settings first.'}, 'Open Settings'],
  own: [{path: deep, text: 'Workmate keeps its own data in this folder. Settings says where that is.'}, 'Open Settings'],
  wide: [{text: 'This folder holds sign-ins of programs, so Workmate does not give it another name.'}],
  repository: [{path: deep, text: 'This repository finds a part of itself by a whole path in this folder, and that would be another one then. Put that right with git first.'}],
  fetched: [{path: notes, text: 'It has the name of its repository, and ' + notes + ' gives it to its sessions. Unlink it there first.'}, 'Open notes'],
  link: [{path: shop + '\\pictures', text: 'This link leads to a place by its whole path, and it would lead nowhere after that. Remove it, or make it again after this.'}],
  new: [{text: 'There is something with this name already.'}],
  kept: [{path: notes, text: 'Workmate still has rules for a folder with that name. Unlink it first, or choose another name.'}, 'Open notes'],
  name: [{folder: 'work/clients/shop-front', text: 'The present name and work/clients/shop-front are in each other, because two linked folders have one name. Choose another name.'}],
  server: [{text: 'This needs the server, because sessions and instructions are kept there. It cannot be reached now.'}],
  update: [{text: 'Workmate is being updated. Try it again after that.'}],
  session: [{id: 's3', text: 'This session is at work in it, or waits for an answer. Stop it, or wait until it is done.'}, 'Stop it', 'Open it'],
  background: [{id: 's2', text: 'A command of this session still runs in the background. Stop it, or wait until it is done.'}, 'Stop it', 'Open it'],
  around: [{id: 's5', text: 'This session works in a folder around it, and was told at its start what is closed in it, by the present path. Stop it, or wait until it is done.'}, 'Stop it', 'Open it'],
  cleaning: [{text: 'Workmate still cleans up after a session in this folder that was deleted. That can take some minutes; try it again after that.'}],
  far: [{id: 's7', text: 'This session, often one on another computer, runs something on this computer. Nobody knows which folders that reaches. Stop it, or wait until it is done.'}, 'Stop it', 'Open it'],
  arrival: [{id: 'g1', text: 'A start from GitHub waits there. Finish it, or throw it away first.'}, 'Open it'],
  sending: [{path: deep, text: 'A repository in it is being fetched from GitHub. Wait until that is done.'}],
  offer: [{text: 'An update of Workmate is ready, and its command for desktop names this folder. Do that update first, or put it ready again with a command that does not name the folder.'}, 'Open the update'],
  open: [{text: 'Another program has a file open in it. Nothing changed. Close that program, often an editor or a terminal, and try again.'}],
  note: [{kind: 'memory', name: 'a-name-that-is-really-very-long-for-a-memory-of-a-shop', folder: 'webshop', text: 'There is another memory a-name-that-is-really-very-long-for-a-memory-of-a-shop for webshop already, from another computer or from before. Make the texts the same, or remove one of them.'}, 'Open it'],
  start: [{folder: 'work/private/notes', text: 'New sessions begin with something else in work/private/notes already, on another computer or from before. Make that the same first.'}, 'Open notes'],
};
const wayOf = what => ({what, ...WAYS[what][0]});
// For a phone: what another program has open, the computer that is off, and a wish that this device asked.
const AFAR = 'Another program on desktop has a file open in it. Nothing changed. Close it there, and try again.', isOff = d => { Object.assign(d.state.computers[0], {online: false, seen: NOW - 20 * MIN}) };
const wishOf = more => ({id: 'v1', computer: 'c1', folder: shop, name: 'shop-front', by: 'phone', at: NOW, ...more}), byMe = p => p.evaluate(() => { keep('wished', ['v1']); on.state(window.stateNow || state) });
const wasNamed = d => { const x = clone(d); gotName(x, shop, front); d.move.after = {inIt: x.inIt, state: x.state} };
const noRename = async p => { if (await p.locator('main').getByRole('button', {name: /^(Rename|Put it back|Try again)$/}).count()) throw new Error('there is a button') };
const inField = async (p, name, on = true) => { if (await nameIn(p).inputValue() !== name) throw new Error('the name is lost: ' + await nameIn(p).inputValue()); if (on && !await nameIn(p).evaluate(e => e === document.activeElement)) throw new Error('the field lost the focus') };
const inView = async (p, text) => { const r = await p.getByText(text).first().evaluate(e => { const a = e.getBoundingClientRect(), b = e.closest('.pg').getBoundingClientRect(); return [a.top, a.bottom, b.top, Math.min(b.bottom, innerHeight)] }); if (r[0] < r[2] - 1 || r[1] > r[3] + 1) throw new Error('it is not in sight: ' + text + ' ' + r) };
const renaming = {
  'rename': {at: rn(shop), app: true, both: true, data: looksLike({along: PLENTY}), act: inTurn(types(), reads(['Will be ' + front, 'Sessions, also archived ones', 'Memory', 'Rules and accounts stay the same'], ['Move', 'undefined']), p => mayPress(p, true))},
  'rename-first': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY, inWay: [{what: 'new', text: 'It has that name already.'}]}), act: async p => { await p.getByText('Goes along').waitFor(); await reads([], ['in the way', 'has that name'])(p); await mayPress(p, false); if (!await nameIn(p).evaluate(e => e === document.activeElement)) throw new Error('the name does not have the focus') }},
  'rename-little': {at: rn(root + '\\school'), on: 'window', act: inTurn(types('lessons'), reads(['All files in it.']), p => mayPress(p, true))},
  'rename-looking': {at: rn(shop), on: 'window', data: looksLike('wait'), act: async p => { await p.getByText('Looking what goes along').waitFor(); await nameIn(p).fill('shop-front'); await mayPress(p, false) }},
  'rename-bad-name': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY}), act: async p => { await p.getByText('Goes along').waitFor(); await nameIn(p).fill('shop?'); await p.getByText('A name cannot have').waitFor(); await mayPress(p, false) }},
  'rename-no-look': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY, unseen: ['sessions']}), act: inTurn(types(), reads(['could not look everywhere in time']), p => mayPress(p, false))},
  'rename-unseen': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY, unseen: ['files', 'open', 'update'], long: 12, again: 3, where: shop + '\\node_modules\\@demo\\shared', closes: [shop, deep]}), act: inTurn(types(), reads(['install the packages in ' + shop + ' again', '12 files get a path', 'open for one repository', 'no time to look at every file']), p => mayPress(p, true))},
  'rename-long-name': {at: rn(deep), app: true, both: true, data: looksLike({along: PLENTY, others: [{computer: 'n0', path: deep, sure: true}], inWay: [wayOf('own')]}), act: inTurn(p => p.evaluate(() => { const s = structuredClone(state); s.computers.push({id: 'n0', name: 'a-computer-with-a-name-that-is-really-much-too-long', online: true, folders: [], accounts: [], rights: []}); window.stateNow = s; on.state(s) }), types(LONGNAME), p => mayPress(p, false))},
  ...Object.fromEntries(Object.entries(WAYS).map(([what, [, ...out]]) => ['rename-way-' + what, {at: rn(shop), on: 'window', data: d => {
    looksLike({along: {sessions: 4}, inWay: [wayOf(what)]})(d); if (what === 'offer') d.here = {offer: {id: 'u1', at: NOW, version: '1234567890'}, starting: false, work: 0};
  }, act: async p => {
    await types()(p); await reads(['This is in the way', wayOf(what).text], ['undefined'])(p); await mayPress(p, what === 'open', what === 'open' ? 'Try again' : 'Rename');
    for (const b of out) await p.locator('main .lost').getByRole('button', {name: b, exact: true}).waitFor();
    if (what !== 'open') await p.locator('main .lost').getByRole('button', {name: 'Look again'}).waitFor();
  }}])),
  'rename-ways': {at: rn(shop), app: true, both: true, data: looksLike({along: PLENTY, inWay: ['session', 'background', 'far', 'arrival', 'sending', 'link', 'note', 'start', 'open', 'server'].map(wayOf)}), act: inTurn(types(), reads(['These are in the way']), p => mayPress(p, false))},
  // Stopping it goes by the page of that session or from here, and then the page looks again by itself.
  'rename-stops': {at: rn(shop), on: 'window', data: looksLike({along: {sessions: 4}, inWay: [wayOf('session')]}), act: async p => {
    await types()(p); await p.getByRole('button', {name: 'Stop it'}).click(); await p.waitForFunction(() => window.moved.includes('stop s3'));
    await p.evaluate(() => { window.moveNow = {look: {along: {sessions: 4}}}; const s = structuredClone(state); s.sessions.find(s => s.id === 's3').state = 'idle'; window.stateNow = s; on.state(s) });
    await p.getByText('This is in the way').waitFor({state: 'detached'}); await mayPress(p, true);
  }},
  'rename-ends': {at: rn(shop), on: 'window', data: looksLike({along: {sessions: 4}, inWay: [wayOf('session')]}), act: async p => {
    await types()(p); await mayPress(p, false); const n = await p.evaluate(() => window.moved.length);
    await p.evaluate(() => { window.moveNow = {look: {along: {sessions: 4}}}; const s = structuredClone(state); s.sessions.find(s => s.id === 's3').state = 'idle'; window.stateNow = s; on.state(s) });
    await p.getByText('This is in the way').waitFor({state: 'detached'}); await mayPress(p, true); if ((await p.evaluate(() => window.moved)).slice(n).join() !== 'look shop-front') throw new Error('it did not look once more by itself');
  }},
  // Between the look and the press another computer got the folder. Nothing changes until the page said that.
  'rename-more': {at: rn(shop), app: true, both: true, data: d => { twice(d); looksLike({along: PLENTY}, {more: true, ...lose(theLaptop)})(d) }, act: async p => {
    await types()(p); await reads([], ['laptop'])(p); await okIn(p).click(); await p.getByText('Something changed since this page looked, so nothing was renamed.').waitFor(); await reads(['laptop has this folder too, and loses this:'])(p); await mayPress(p, true);
    if (!await p.locator('[data-k=wrong]').evaluate(e => { const a = e.getBoundingClientRect(); return a.top >= e.closest('.pg').parentElement.getBoundingClientRect().top && a.bottom <= innerHeight })) throw new Error('it is not in sight why nothing was renamed');
    if (await p.evaluate(() => window.saw[0].others)) throw new Error('it says that it named another computer');
    await okIn(p).click(); await p.waitForFunction(() => window.saw.length === 2); if (await p.evaluate(() => window.saw[1].others?.[0]?.computer) !== 'c2') throw new Error('it does not say whom it named'); await p.waitForFunction(() => !document.querySelector('[data-k=ok]').disabled); await p.locator('[data-k=wrong]').evaluate(e => e.scrollIntoView({block: 'nearest'}));
  }},
  'rename-loses': {at: rn(shop), app: true, both: true, data: d => { twice(d); looksLike(lose(theLaptop))(d) }, act: inTurn(types(), reads(['laptop has this folder too, and loses this:', 'Instructions, 2 skills, 5 memories, 3 shared files and what new sessions begin with.', 'No file on laptop is touched or deleted.', 'gives it back']), to('laptop has this folder'))},
  'rename-loses-three': {at: rn(shop), app: true, data: d => { twice(d); more('attic', 'boat')(d); looksLike(lose(theLaptop, {computer: 'n0', path: shop, sure: true}, {computer: 'n1', path: shop, off: true}))(d) }, act: inTurn(types(), reads(['attic have this folder too, and lose this:', 'boat can have this folder too. It is not reachable now']), to('have this folder too, and'))},
  'rename-loses-off': {at: rn(shop), on: 'window', data: looksLike(lose({computer: 'c2', path: shop, off: true})), act: inTurn(types(), reads(['laptop can have this folder too. It is not reachable now, so Workmate cannot look.', 'If so, this goes away there']), to('laptop can have'))},
  'rename-loses-here': {at: rn(shop), on: 'window', data: looksLike(lose({computer: 'c1', path: 'E:\\clients\\webshop', sure: true})), act: inTurn(types(), reads(['E:\\clients\\webshop has the same name, and loses this:']), to('has the same name'))},
  'rename-joins': {at: rn(shop), on: 'window', data: d => { twice(d); looksLike({along: PLENTY, joins: {instructions: 1, memory: 1}, joined: [{computer: 'c2', path: front, sure: true}]})(d) }, act: inTurn(types(), reads(['laptop has a folder with that name', 'instructions and 1 memory']), to('laptop has a folder'))},
  'rename-alone': {app: true, at: rn(shop), both: true, data: onlyHere(looksLike({along: PLENTY})), act: async p => { await types()(p); await mayPress(p, true); await noServer(p) }},
  'rename-busy': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY}, 'wait'), act: async p => { await types()(p); await okIn(p).click(); await p.waitForFunction(() => window.moved.at(-1) === 'do shop-front'); await mayPress(p, false, 'Renaming…') }},
  'rename-open': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY}, {inWay: [wayOf('open')]}), act: async p => { await types()(p); await okIn(p).click(); await p.getByText('Another program has a file open').waitFor(); await mayPress(p, true, 'Try again') }},
  'rename-refused': {at: rn(shop), on: 'window', data: looksLike({along: PLENTY}, 'another folder gets another name now; try it again after that'), act: async p => { await types()(p); await okIn(p).click(); await p.getByText('Another folder gets another name now; try it again after that.').waitFor() }},
  // The whole way: the page of the folder comes back at its new address, with the way back, and "Leave it here" ends that.
  'rename-done': {at: rn(shop), app: true, both: true, data: d => { looksLike({along: PLENTY}, {id: 'v1', done: true, to: front, again: 3, where: shop + '\\node_modules\\a', mends: [deep]})(d); const x = clone(d); isNamed()(x); d.move.after = {app: {folders: x.app.folders, renamed: x.app.renamed}, inIt: x.inIt, state: x.state} }, act: async p => {
    await types()(p); await okIn(p).click(); await p.getByText('webshop is now called shop-front.').waitFor(); await reads(['Install the packages in ' + front + ' again', 'Git does not know every copy', 'Put it back', 'Leave it here'], ['Not found'])(p);
    await p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(front));
  }},
  'rename-left': {at: at(front), on: 'window', data: isNamed(), act: async p => { await p.getByRole('button', {name: 'Leave it here'}).click(); await p.getByText('is now called').waitFor({state: 'detached'}); if (await p.evaluate(() => window.moved.join()) !== 'leave v1') throw new Error('not left') }},
  'rename-done-alone': {app: true, at: at(front), data: onlyHere(isNamed()), act: async p => { await p.getByText('webshop is now called shop-front.').waitFor(); await noServer(p) }},
  'rename-back': {at: pb(front), app: true, both: true, data: d => { isNamed()(d); looksLike({path: front, to: shop, along: PLENTY, stays: [{kind: 'instructions', folder: 'work/clients/shop-front'}, {kind: 'memory', name: 'prices', folder: 'work/clients/shop-front'}, {kind: 'start', folder: 'work/clients/shop-front'}]})(d) }, act: async p => { await p.getByText('Stays under shop-front').waitFor(); await reads(['gets its old name back: ' + shop, 'Memory: prices'])(p); await mayPress(p, true, 'Put it back') }},
  // One that went back has no way back, but what is linked by a whole path has to be made again then too.
  'rename-back-done': {at: pb(front), on: 'window', data: d => { isNamed()(d); looksLike({path: front, to: shop, along: {}, again: 3, where: front + '\\node_modules\\a'}, {id: 'v2', done: true, path: front, to: shop, again: 3, where: front + '\\node_modules\\a'})(d);
    const x = clone(full); gotName(x, shop, front); gotName(x, front, shop, {id: 'v2', back: 'v1', at: NOW}); d.move.after = {app: {folders: x.app.folders, renamed: []}, inIt: x.inIt, state: x.state} }, act: async p => {
    await okIn(p).click(); await p.getByText('shop-front is now called webshop.').waitFor(); await reads(['Install the packages in ' + shop + ' again'], ['Put it back'])(p); await p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(shop));
  }},
  'rename-back-taken': {at: pb(front), on: 'window', data: d => { isNamed()(d); looksLike({path: front, along: {}, inWay: [{what: 'new', path: shop, text: 'There is something else at its old place now: ' + shop + '. Give that another name first.'}]})(d) }, act: async p => { await p.getByRole('button', {name: 'Rename that one'}).waitFor(); await mayPress(p, false, 'Put it back') }},
  'rename-back-over': {at: pb(front), on: 'window', data: d => { isNamed()(d); d.app.renamed = [] }, act: async p => { await p.getByText('This name cannot be put back any more.').waitFor(); if (await okIn(p).count()) throw new Error('there is a button') }},
  'rename-goes': {at: at(shop), on: 'window', data: underWay(), act: async p => { await p.getByText('Renaming webshop to shop-front…').waitFor(); await reads(['New sessions'], ['Put it back'])(p) }},
  'rename-waits': {at: at(shop), app: true, both: true, data: underWay({there: true, why: 'It waits for the server: the server cannot be reached'}), act: async p => { await p.getByText('Waits for the server').waitFor(); await reads(['webshop is called shop-front now.', 'The server cannot be reached.'])(p) }},
  'rename-stays': {at: at(shop), on: 'window', data: underWay({stays: true, why: 'It waits for the server: the server cannot be reached'}), act: async p => { await p.getByText('webshop keeps its name.').waitFor() }},
  'rename-halfway': {at: at(shop), app: true, both: true, data: underWay({why: 'access is denied: ' + deep}), act: async p => { await p.getByText('This rename stopped halfway').waitFor() }},
  'rename-waits-alone': {app: true, at: at(shop), data: onlyHere(underWay({there: true, why: 'It waits for the server.'})), act: async p => { await p.getByText('Almost done').waitFor(); await noServer(p) }},
  // On a phone, or at another computer.
  // On a phone. Each row of what it shows, and that it says why where only the window can do it.
  'rename-phone': {at: at(shop), on: 'phone', both: true, act: async p => { await reads([], ['You rename a folder in', 'Move'])(p); await p.getByRole('button', {name: 'Rename', exact: true}).click(); await p.waitForFunction(want => location.hash === '#' + want, rn(shop)); await p.goBack(); await p.getByRole('button', {name: 'Rename', exact: true}).waitFor() }},
  ...Object.fromEntries([['rename-phone-may-not', at(shop)], ['rename-phone-may-not-address', rn(shop)]].map(([name, at]) => [name, {at, on: 'phone', data: d => { d.me.mayApprove = false }, act: async p => { await p.getByText('You rename a folder in the Workmate window on desktop.').waitFor(); if (await p.getByRole('button', {name: 'Rename', exact: true}).count()) throw new Error('there is a button') }}])),
  'rename-phone-name': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}), act: inTurn(types(), reads(['Will be ' + front, 'Sessions, also archived ones', 'Rules and accounts stay the same'], ['Move', 'undefined']), p => mayPress(p, true))},
  'rename-phone-looking': {at: rn(shop), on: 'phone', data: looksLike('wait'), act: async p => { await p.getByText('Looking what goes along').waitFor(); await nameIn(p).fill('shop-front'); await mayPress(p, false) }},
  'rename-phone-no-look': {at: rn(shop), on: 'phone', data: looksLike('this computer is not reachable'), act: async p => { await p.getByRole('alert').getByText('This computer is not reachable.').waitFor(); await mayPress(p, false) }},
  'rename-phone-loses': {at: rn(shop), on: 'phone', both: true, data: d => { twice(d); looksLike(lose(theLaptop))(d) }, act: inTurn(types(), reads(['laptop has this folder too, and loses this:', 'No file on laptop is touched or deleted.']), to('laptop has this folder too'))},
  'rename-phone-window': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY, inWay: [{what: 'window', text: 'Do this in the Workmate window on desktop, because webshop is open for one repository on GitHub, and a new name closes that.'}]}), act: inTurn(types(), reads(['Do this in the Workmate window on desktop, because']), p => mayPress(p, false))},
  'rename-phone-session': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: {sessions: 4}, inWay: [wayOf('session')]}), act: async p => {
    await types()(p); await mayPress(p, false); await p.getByRole('button', {name: 'Open it'}).waitFor(); await p.evaluate(() => { window.moveNow = {look: {along: {sessions: 4}}} }); if (await p.getByRole('button', {name: 'Stop it'}).count() !== 1) throw new Error('it cannot be stopped') }},
  'rename-phone-session-stops': {at: rn(shop), on: 'phone', data: looksLike({along: {sessions: 4}, inWay: [wayOf('session')]}), act: async p => {
    await types()(p); await p.evaluate(() => { window.moveNow = {look: {along: {sessions: 4}}} }); await p.getByRole('button', {name: 'Stop it'}).click(); await p.waitForFunction(() => window.moved.includes('stop s3')); await p.getByText('This is in the way').waitFor({state: 'detached'}); await mayPress(p, true); if (await nameIn(p).inputValue() !== 'shop-front') throw new Error('the name is lost') }},
  'rename-phone-off': {at: at(shop), on: 'phone', both: true, data: isOff, act: async p => { await reads(['desktop is not reachable', 'You can rename it then too.'])(p); await noRename(p) }},
  'rename-phone-off-address': {at: rn(shop), on: 'phone', data: isOff, act: async p => { await reads(['desktop is off. You can rename this folder when it is on.'])(p); await noRename(p) }},
  'rename-phone-goes-off': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}), act: async p => { // what somebody types stays
    await types()(p); await toldNow(p, s => { s.computers[0].online = false }); await reads(['desktop is off. You can rename this folder when it is on.'])(p); await noRename(p); await inField(p, 'shop-front'); await p.keyboard.type('s') }},
  'rename-phone-comes-back': {at: rn(shop), on: 'phone', data: looksLike({along: PLENTY}), act: async p => {
    await types()(p); await toldNow(p, s => { s.computers[0].online = false }); await p.keyboard.type('s'); await toldNow(p, s => { s.computers[0].online = true }); await p.waitForFunction(() => window.moved.at(-1) === 'look shop-fronts'); await p.getByText('Looking what goes along').waitFor({state: 'detached'}); await mayPress(p, true); await inField(p, 'shop-fronts') }},
  ...Object.fromEntries([['rename-phone-older', at(shop)], ['rename-phone-older-address', rn(shop)]].map(([name, at]) => [name, {at, on: 'phone', data: d => { d.state.computers[0].renames = false }, act: async p => { await p.getByText('Update Workmate on desktop first. Then you can rename this folder here.').waitFor(); await noRename(p); if (await nameIn(p).count()) throw new Error('there is a field') }}])),
  'rename-phone-busy': {at: rn(shop), on: 'phone', data: looksLike({along: PLENTY}, 'wait'), act: async p => { await types()(p); const saw = await p.evaluate(() => 'l' + window.moved.length); await okIn(p).click(); await p.waitForFunction(() => window.moved.at(-1) === 'do shop-front'); await mayPress(p, false, 'Renaming…'); if (await p.evaluate(() => window.saw.join()) !== saw) throw new Error('it does not say which look') }},
  'rename-phone-busy-folder': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}, 'wait'), act: async p => { await types()(p); await okIn(p).click(); await p.waitForFunction(() => state.wishes?.length); await p.evaluate(to => go(to), at(shop)); await p.getByText('Renaming webshop to shop-front…').waitFor(); await noRename(p) }},
  'rename-phone-halfway': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}, 'wait'), act: async p => { // the computer stops while the page waits for it
    await types()(p); await okIn(p).click(); await p.waitForFunction(() => state.wishes?.length); await toldNow(p, (s, m) => { s.wishes[0].phase = 'held'; s.moves = [{...m, id: s.wishes[0].id}]; s.computers[0].online = false }, {computer: 'c1', from: shop, to: front, name: 'work/clients/webshop', as: 'work/clients/shop-front', at: NOW, held: true, along: {}});
    await reads(['desktop stopped while it renamed this folder', 'Until then nothing can begin in it.'], ['desktop is off'])(p); await noRename(p) }},
  'rename-phone-done': {at: rn(shop), on: 'phone', both: true, data: d => { looksLike({along: PLENTY, again: 3, where: shop + '\\node_modules\\a'})(d); wasNamed(d) }, act: async p => {
    await types()(p); await okIn(p).click(); await p.waitForFunction(want => location.hash === '#' + want, at(front)); await p.getByText('webshop is now called shop-front.').waitFor(); await reads(['Settings of shop-front', `Install the packages in ${front} again.`])(p); await p.getByRole('button', {name: 'Put it back'}).waitFor(); await p.getByRole('button', {name: 'Close'}).waitFor() }},
  'rename-phone-done-away': {at: rn(shop), on: 'phone', data: d => { looksLike({along: PLENTY}, 'wait')(d); wasNamed(d) }, act: async p => { // it is said where the person is by then
    await types()(p); await okIn(p).click(); await p.waitForFunction(() => state.wishes?.length); await p.evaluate(() => go('settings')); await p.evaluate(() => window.wishNow({phase: 'done'})); await p.locator('#note').getByText('webshop is now called shop-front.').waitFor() }},
  'rename-phone-close': {at: at(front), on: 'phone', data: isNamed(), act: async p => { await p.getByRole('button', {name: 'Close'}).click(); await p.getByText('is now called').waitFor({state: 'detached'}); await p.reload(); await p.getByRole('button', {name: 'Rename', exact: true}).waitFor(); await reads([], ['is now called'])(p) }},
  'rename-phone-left': {at: at(front), on: 'phone', data: isNamed({over: true}), act: async p => { await p.getByRole('button', {name: 'Rename', exact: true}).waitFor(); await reads([], ['is now called', 'Put it back'])(p) }},
  'rename-phone-back': {at: at(front), on: 'phone', both: true, data: d => { isNamed()(d); looksLike({along: PLENTY})(d) }, act: async p => { await p.getByRole('button', {name: 'Put it back'}).click(); await p.waitForFunction(() => window.moved?.at(-1) === 'look back v1'); await reads(['Put back the name of shop-front', 'shop-front gets its old name back: ' + shop])(p); await mayPress(p, true, 'Put it back') }},
  'rename-phone-back-done': {at: pb(front), on: 'phone', data: d => { isNamed()(d); looksLike({along: PLENTY})(d); const x = clone(full); gotName(x, shop, front); gotName(x, front, shop, {id: 'v2', back: 'v1', at: NOW}); d.move.after = {inIt: x.inIt, state: x.state} }, act: async p => {
    await p.waitForFunction(() => window.moved?.at(-1) === 'look back v1'); await okIn(p).click(); await p.waitForFunction(want => location.hash === '#' + want, at(shop)); await p.getByRole('button', {name: 'Rename', exact: true}).waitFor(); await reads([], ['Put it back'])(p) }},
  'rename-phone-back-over': {at: pb(front), on: 'phone', data: isNamed({over: true}), act: async p => { await p.getByText('This name cannot be put back any more.').waitFor(); await noRename(p) }},
  'rename-phone-twice': {at: at(bare('third')), on: 'phone', data: d => { isNamed()(d); gotName(d, front, bare('third'), {id: 'v2', at: NOW}) }, act: async p => { await p.getByText('shop-front is now called third.').waitFor(); if (await p.getByRole('button', {name: 'Put it back'}).count() !== 1) throw new Error('not one way back') }},
  'rename-phone-open': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}, {phase: 'not', why: AFAR}), act: async p => {
    await types()(p); await p.evaluate(text => { window.moveNow = {look: {along: {sessions: 4}, inWay: [{what: 'open', text}]}, does: {phase: 'not', why: text}} }, AFAR); await okIn(p).click(); await p.waitForFunction(() => window.moved.length > 3); await mayPress(p, true, 'Try again'); if (await p.getByText(AFAR).count() !== 1) throw new Error('it does not say it once'); await inView(p, AFAR); await inField(p, 'shop-front', false) }},
  // The reason is above the button, and has to come in sight in a low window too.
  'rename-phone-silent': {at: rn(shop), on: 'phone', width: 360, height: 420, both: true, data: looksLike({along: PLENTY}, {phase: 'not', why: 'desktop does not answer. Nothing was renamed.'}), act: async p => { await types()(p); await okIn(p).click(); await p.getByText('desktop does not answer. Nothing was renamed.').waitFor(); await p.waitForFunction(() => window.moved.length > 3); await calm(p); await inView(p, 'desktop does not answer.'); await mayPress(p, true) }},
  'rename-phone-more': {at: rn(shop), on: 'phone', width: 360, height: 420, data: d => { twice(d); looksLike({along: PLENTY}, {phase: 'not', more: true})(d) }, act: async p => {
    await types()(p); await reads([], ['laptop'])(p); await p.evaluate(x => { window.moveNow = {look: x, does: {phase: 'done'}} }, lose(theLaptop)); await p.evaluate(() => { window.moveNow.does = {phase: 'not', more: true} }); await okIn(p).click();
    await p.getByText('laptop has this folder too, and loses this:').waitFor(); await inView(p, 'Something changed since this page looked, so nothing was renamed.'); await mayPress(p, true) }},
  'rename-phone-refused': {at: rn(shop), on: 'phone', width: 360, height: 420, data: looksLike({along: PLENTY}, 'another folder gets another name on desktop now, because somebody asked that on tablet. Try it again after that'), act: async p => { await types()(p); await okIn(p).click(); await p.getByText('somebody asked that on tablet').waitFor(); await p.waitForFunction(() => window.moved.length > 3); await calm(p); await inView(p, 'somebody asked that on tablet'); await inField(p, 'shop-front', false) }},
  'rename-phone-lost': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}, 'lost'), act: async p => { await types()(p); await okIn(p).click(); await p.getByText('Nothing was renamed, because this phone had no connection. Try it again.').waitFor(); await calm(p); await inField(p, 'shop-front', false); if (await p.evaluate(() => window.moved.filter(x => x.startsWith('do')).length) !== 1) throw new Error('it asked it again by itself') }},
  'rename-phone-answer-lost': {at: rn(shop), on: 'phone', data: d => { looksLike({along: PLENTY}, 'made-lost')(d); wasNamed(d) }, act: async p => { await types()(p); await okIn(p).click(); await p.getByText('webshop is now called shop-front.').waitFor(); await reads(['Settings of shop-front'])(p) }},
  'rename-phone-not': {at: at(shop), on: 'phone', both: true, data: d => { d.state.wishes = [wishOf({phase: 'not', why: 'desktop stopped before it began.'})] }, act: async p => { await p.getByRole('button', {name: 'Rename', exact: true}).waitFor(); await reads([], ['was not renamed'])(p); await byMe(p); await p.getByText('webshop was not renamed.').waitFor(); await reads(['desktop stopped before it began.'])(p) }},
  'rename-phone-not-closed': {at: at(shop), on: 'phone', data: d => { d.state.wishes = [wishOf({phase: 'not', why: 'desktop stopped before it began.'})] }, act: async p => { await byMe(p); await p.getByRole('button', {name: 'Close'}).click(); await p.getByText('was not renamed').waitFor({state: 'detached'}); await p.reload(); await p.getByRole('button', {name: 'Rename', exact: true}).waitFor(); await reads([], ['was not renamed'])(p) }},
  // A device that lost its right to approve after it asked. What the server sends it is in wishFor.
  'rename-phone-not-may-not': {at: at(shop), on: 'phone', both: true, data: d => { d.me.mayApprove = false; d.state.wishes = [wishOf({phase: 'not', name: '', why: 'You can read why in the Workmate window on desktop.'})] }, act: async p => { await byMe(p); await p.getByText('webshop was not renamed.').waitFor(); await reads(['You can read why in the Workmate window on desktop.'], ['shop-front', 'undefined', 'Asked on'])(p); await noRename(p) }},
  'rename-phone-goes-may-not': {at: at(shop), on: 'phone', both: true, data: d => { d.me.mayApprove = false; d.state.wishes = [wishOf({phase: 'asked', name: '', by: 'tablet'})] }, act: async p => { await reads(['webshop on desktop gets another name now', 'Asked on tablet.'], ['shop-front', 'undefined'])(p); await byMe(p); await p.getByText('Renaming webshop…').waitFor(); await reads([], ['shop-front'])(p) }},
  // While the page is open: the server says that something changed, and the page asks what it may do now.
  'rename-phone-may-changes': {at: at(shop), on: 'phone', act: async p => {
    const may = (yes, why) => p.evaluate(([yes, w]) => { const was = window.wasFetch ||= window.fetch; window.fetch = async (url, ...more) => { const r = await was(url, ...more); return String(url).startsWith('/api/me') ? Response.json({...await r.json(), mayApprove: yes}) : r }; keep('wished', ['v1']); on.me(0); on.state({...state, wishes: [w]}) }, [yes, wishOf({phase: 'not', ...why})]);
    const button = p.getByRole('button', {name: 'Rename', exact: true}); await button.waitFor(); await may(false, {name: '', why: 'You can read why in the Workmate window on desktop.'}); await button.waitFor({state: 'detached'}); await reads(['You can read why in the Workmate window on desktop.'])(p);
    await may(true, {why: 'Do this in the Workmate window on desktop, because blog is open for one repository on GitHub.'}); await button.waitFor(); await reads(['because blog is open'], ['You can read why'])(p) }},
  // The window of that computer says the reason, until it is closed or something was renamed after it.
  'rename-not-window': {at: at(shop), on: 'window', both: true, data: d => { d.state.wishes = [wishOf({phase: 'not', why: 'Do this in the Workmate window on desktop, because webshop is open for one repository on GitHub, and a new name closes that.'})] }, act: async p => { await p.getByText('webshop was not renamed.').waitFor(); await reads(['Asked on phone.', 'because webshop is open for one repository'])(p) }},
  'rename-not-window-closed': {at: at(shop), on: 'window', data: d => { d.state.wishes = [wishOf({phase: 'not', why: 'It is busy.'})] }, act: async p => { await p.getByText('webshop was not renamed.').waitFor(); await p.getByRole('button', {name: 'Close', exact: true}).click(); await p.getByText('was not renamed').waitFor({state: 'detached'}) }},
  'rename-not-other-window': {at: addr('f', shop, 'c2'), on: 'window', data: d => { twice(d); d.state.wishes = [wishOf({computer: 'c2', phase: 'not', name: '', why: 'You can read why in the Workmate window on laptop.'})] }, act: async p => { await p.getByText('You rename a folder in the Workmate window on laptop.').waitFor(); await reads([], ['was not renamed'])(p) }},
  // Another device was first. What is typed here stays.
  'rename-phone-tablet': {at: rn(shop), on: 'phone', both: true, data: looksLike({along: PLENTY}), act: async p => {
    await types('our-shop')(p); await toldNow(p, (s, w) => { s.wishes = [w] }, wishOf({phase: 'asked', by: 'tablet'})); await reads(['webshop on desktop gets the name shop-front now', 'Asked on tablet.'])(p); await noRename(p); await inField(p, 'our-shop') }},
  'rename-phone-tablet-not': {at: rn(shop), on: 'phone', data: looksLike({along: PLENTY}), act: async p => {
    await types('our-shop')(p); const n = await p.evaluate(() => window.moved.length); await toldNow(p, (s, w) => { s.wishes = [w] }, wishOf({phase: 'asked', by: 'tablet'})); await toldNow(p, s => { s.wishes[0].phase = 'not' }); await p.waitForFunction(n => window.moved.length > n, n); await p.getByText('Looking what goes along').waitFor({state: 'detached'}); await mayPress(p, true); await inField(p, 'our-shop') }},
  'rename-phone-tablet-folder': {at: at(shop), on: 'phone', both: true, data: d => { underWay()(d); d.state.wishes = [wishOf({phase: 'held', by: 'tablet'})] }, act: async p => { await reads(['webshop on desktop gets the name shop-front now', 'Asked on tablet.', 'Until then nothing can begin in it.'])(p); await noRename(p) }},
  'rename-phone-goes': {at: at(shop), on: 'phone', data: underWay(), act: p => p.getByText('webshop on desktop gets the name shop-front now').waitFor()},
  'rename-phone-stopped': {at: at(shop), on: 'phone', both: true, data: d => { underWay()(d); isOff(d) }, act: async p => { await p.locator('main').getByText('desktop stopped while it renamed this folder').waitFor(); await reads(['Until then nothing can begin in it.', 'under Linked devices'], ['You can rename it'])(p); await noRename(p) }},
  'rename-phone-stopped-list': {on: 'phone', both: true, data: d => { underWay()(d); isOff(d) }, act: async p => { await p.evaluate(path => choose(inFolder('c1', path)), shop); await p.locator('#in').getByText('desktop stopped while it renamed this folder').waitFor() }},
  'rename-phone-long-off': {at: rn(root + '\\' + 'anamewithoutaplacetobreak'.repeat(3)), on: 'phone', data: d => { isOff(d) }, act: async p => { await reads(['desktop is off.'])(p); if (await p.locator('main .pg').evaluate(e => e.scrollWidth > e.clientWidth || [...e.children].some(k => k.scrollWidth > k.clientWidth + 1))) throw new Error('it is wider than the phone') }},
  'rename-phone-long': {at: rn(deep), on: 'phone', data: d => { d.state.computers[0].name = 'a-computer-with-a-name-that-is-really-much-too-long'; looksLike({along: PLENTY, inWay: [{what: 'window', text: 'Do this in the Workmate window on a-computer-with-a-name-that-is-really-much-too-long, because there is a folder with the name ' + LONGNAME + ' already, and what Workmate keeps for that would count here too.'}]})(d) }, act: types(LONGNAME)},
  // Only the window of the computer itself renames there. That of another one says where.
  'rename-other-window': {at: addr('f', shop, 'c2'), on: 'window', data: twice, act: async p => { await p.getByText('You rename a folder in the Workmate window on laptop.').waitFor(); await noRename(p) }},
  'rename-held-elsewhere': {at: addr('f', shop, 'c2'), both: true, data: d => { twice(d); underWay()(d); d.app.moving = null }, act: async p => { await p.getByText('webshop on desktop gets the name shop-front now').waitFor(); await reads(['This folder has the same name', 'If desktop does not come back, remove it'])(p) }},
  'rename-elsewhere': {at: addr('f', shop, 'c2'), both: true, data: d => { twice(d); isNamed({along: PLENTY, others: [theLaptop]})(d) }, act: async p => { await p.getByText('desktop renamed this folder to shop-front on').waitFor(); await reads(['This went along: instructions, 2 skills', 'No file here was touched.'])(p) }},
  'rename-elsewhere-closed': {at: addr('f', shop, 'c2'), data: d => { twice(d); isNamed({along: PLENTY, others: [theLaptop]})(d) }, act: async p => { await p.getByRole('button', {name: 'Close'}).click(); await p.getByText('renamed this folder').waitFor({state: 'detached'}); await p.reload(); await p.getByText('New sessions').first().waitFor(); if (await p.getByText('renamed this folder').count()) throw new Error('it is back') }},
  'rename-elsewhere-back': {at: addr('f', shop, 'c2'), data: d => { twice(d); const m = {computer: 'c1', along: PLENTY, others: [theLaptop]}; d.state.moves = [{...m, id: 'v1', from: shop, to: front, name: 'work/clients/webshop', as: 'work/clients/shop-front', at: NOW - 9 * MIN}, {...m, id: 'v2', back: 'v1', from: front, to: shop, name: 'work/clients/shop-front', as: 'work/clients/webshop', at: NOW - 5 * MIN, others: []}] }, act: async p => { await p.getByText('New sessions').first().waitFor(); await calm(p); await reads([], ['renamed this folder'])(p) }},
  // Old addresses, a card, and a text that was not sent.
  'rename-old-address': {at: at(shop), data: isNamed(), act: async p => { await p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(front)); await reads(['Settings of shop-front'])(p) }},
  'rename-old-place-taken': {at: at(shop), data: d => { isNamed()(d); d.inIt[root + '\\clients'].push('webshop') }, act: async p => { await p.waitForFunction(() => disk.size > 0); await calm(p); if (await p.evaluate(() => whereIn(view).path) !== shop) throw new Error('the new folder there cannot be opened') }},
  'rename-old-card': {at: 's/s2', talk: [['user', {text: 'Show the prices'}], ['shared', {id: 'f0', text: 'prices.html', folder: 'work/clients/webshop', at: NOW - 60 * MIN}], ['text', {text: 'Here they are.'}], ['done', {ms: 4000}]], data: d => { isNamed()(d); d.state.files = [{id: 'f1', name: 'prices.html', folder: 'work/clients/shop-front', size: 81234, at: NOW - 60 * MIN, by: 'desktop', session: 's2'}] }, act: async p => { await p.locator('#log .file').getByRole('button', {name: 'Open'}).waitFor() }},
  // The file of an old card was deleted, and a new folder with the old name has another one with that name.
  'rename-old-card-other': {at: 's/s2', talk: [['user', {text: 'Show the prices'}], ['shared', {id: 'f0', text: 'prices.html', folder: 'work/clients/webshop', at: NOW - 60 * MIN}], ['text', {text: 'Here they are.'}], ['done', {ms: 4000}]], data: d => { isNamed()(d); d.state.files = [{id: 'f9', name: 'prices.html', folder: 'work/clients/webshop', size: 5, at: NOW, by: 'desktop', session: 's2'}] }, act: p => p.locator('#log .file').getByText('This file was deleted.').waitFor()},
  // The name was used twice: the old address is that of the last folder that had it.
  'rename-twice-used': {at: at(shop), data: d => { gotName(d, shop, front, {id: 'v0', to: bare('first'), as: 'work/clients/first', at: NOW - 60 * MIN}); d.state.moves.push({...d.state.moves[0], id: 'v1', to: front, as: 'work/clients/shop-front', at: NOW - 5 * MIN}) }, act: p => p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(front))},
  // First the folder got another name, and then the one around it: what holds the old place last is not what had it.
  'rename-then-around': {at: at(shop), data: d => { isNamed()(d); gotName(d, root + '\\clients', root + '\\customers', {id: 'v2', at: NOW - 2 * MIN}); d.inIt[root + '\\customers'] ||= d.inIt[root + '\\clients'] }, act: async p => {
    await p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(root + '\\customers\\shop-front')); await reads(['Settings of shop-front'])(p);
    const now = await p.evaluate(() => nameNow('work/clients/webshop')); if (now !== 'work/customers/shop-front') throw new Error('its name is ' + now);
  }},
  // Its computer is off, and nobody here saw what is at the old place now. So a text for it stays there.
  'rename-draft-off': {at: addr('c', shop), data: d => { isNamed()(d); Object.assign(d.state.computers[0], {online: false, seen: NOW - 20 * MIN}) }, act: async p => {
    const key = 'draft/c/c1/' + encodeURIComponent(shop); await p.evaluate(key => { keep(key, 'For the new folder there'); go(''); go(key.slice(6)) }, key); await calm(p);
    if (await p.evaluate(key => load(key, ''), key) !== 'For the new folder there') throw new Error('the text moved');
  }},
  // Instructions that are not there yet, on their way from the page of the folder. The note is saved under the new name.
  ...Object.fromEntries([['rename-write', d => d], ['rename-write-saved', d => d], ['rename-write-both', twice]].map(([name, more]) => [name, {at: at(shop), data: d => { more(d); d.state.notes = [] }, act: async p => {
    await p.evaluate(root => look('c1', root + '\\clients', true), root); await p.getByRole('button', {name: 'Write instructions'}).click();
    const text = p.getByRole('textbox', {name: 'Text', exact: true}); await text.fill('Never change the prices.'); await getsName(p, shop, front);
    if (await text.inputValue() !== 'Never change the prices.') throw new Error('the text is lost'); await p.waitForFunction(() => decodeURIComponent(location.hash) === '#note/instructions/work/clients/shop-front/'); if (name === 'rename-write') return;
    const q = await posts(p, '/api/notes', () => p.getByRole('button', {name: 'Save', exact: true}).click()); if (q.folder !== 'work/clients/shop-front' || q.text !== 'Never change the prices.') throw new Error('sent: ' + JSON.stringify(q));
  }}])),
  // The same with the folder chosen in the list of "Write something".
  'rename-write-something': {at: 'notes', data: d => { d.state.notes = [] }, act: async p => {
    await p.evaluate(root => look('c1', root + '\\clients', true), root); await p.evaluate(() => go('note/new//')); const where = p.getByRole('combobox', {name: 'For which folder'}); await where.selectOption('work/clients/webshop');
    const text = p.getByRole('textbox', {name: 'Text', exact: true}); await text.fill('Never change the prices.'); await getsName(p, shop, front);
    const q = await posts(p, '/api/notes', () => p.getByRole('button', {name: 'Save', exact: true}).click()); if (q.folder !== 'work/clients/shop-front' || q.text !== 'Never change the prices.') throw new Error('sent: ' + JSON.stringify(q));
  }},
  // A message in a session of that folder, and the name of a new folder in it.
  'rename-message': {at: 's/s2', act: async p => {
    const text = p.getByRole('textbox', {name: 'Message', exact: true}); await text.fill('And the prices of spring'); await getsName(p, shop, front); if (await text.inputValue() !== 'And the prices of spring') throw new Error('the text is lost');
    await p.reload(); await p.waitForFunction(() => document.querySelector('[aria-label=Message]')?.value === 'And the prices of spring');
  }},
  ...Object.fromEntries(['rename-new-folder', 'rename-new-folder-made'].map(state => [state, {width: 1200, act: async p => {
    const old = root + '\\school', to = root + '\\lessons'; await show(old)(p); await p.locator('#in').getByRole('button', {name: /^New folder/}).click(); const name = p.getByLabel('Name of the new folder'); await name.fill('spring');
    await getsName(p, old, to); if (await name.inputValue() !== 'spring') throw new Error('the name is lost'); await p.getByRole('group', {name: 'New folder in lessons'}).waitFor(); if (state === 'rename-new-folder') return;
    const q = await posts(p, '/api/folders/new', () => p.getByRole('button', {name: 'Make', exact: true}).click()); if (q.folder !== to || q.name !== 'spring') throw new Error('sent: ' + JSON.stringify(q));
  }}])),
  // What was typed or ticked on the page of the folder itself, and not sent yet.
  'rename-github': {at: at(root + '\\school'), on: 'window', act: async p => {
    await press('Link a repository')(p); await p.locator('.repos input').fill('other/thing'); await getsName(p, root + '\\school', root + '\\lessons', () => {}); await p.evaluate(([a, b]) => { for (const f of app.folders) if (f.path === a) f.path = b; draw() }, [root + '\\school', root + '\\lessons']);
    await p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(root + '\\lessons')); if (await p.locator('.repos input').inputValue() !== 'other/thing') throw new Error('the name of the repository is lost'); await p.locator('.repos').evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'rename-models': {at: at(shop), on: 'phone', data: d => forModels()(d), act: async p => {
    await p.getByRole('button', {name: 'Only these models', exact: true}).first().click(); const tick = theBlock(p).locator('input[type=checkbox]:enabled').first(); await tick.setChecked(!await tick.isChecked()); const was = () => theBlock(p).locator('input[type=checkbox]').evaluateAll(l => l.map(x => +x.checked).join('')), had = await was();
    await getsName(p, shop, front); await p.waitForFunction(want => location.hash === '#' + want, 'f/c1/' + encodeURIComponent(front)); if (await was() !== had) throw new Error('what was ticked is lost'); await theBlock(p).evaluate(e => e.scrollIntoView({block: 'start'}));
  }},
  // A note is open with a text that was not saved, and its folder gets another name.
  'rename-note': {at: 'note/instructions/' + encodeURIComponent('work/clients/webshop') + '/', data: d => { d.state.notes = [{n: 7, kind: 'instructions', folder: 'work/clients/webshop', name: '', about: '', text: 'Old words.', by: 'phone', at: NOW}] }, act: async p => {
    const text = p.getByRole('textbox', {name: 'Text', exact: true}); await text.fill('New words.');
    await getsName(p, shop, front, s => { s.notes = [{n: 12, kind: 'instructions', folder: 'work/clients/shop-front', name: '', about: '', by: 'phone', at: NOW}] });
    if (await text.inputValue() !== 'New words.') throw new Error('the text is lost'); await p.waitForFunction(() => decodeURIComponent(location.hash) === '#note/instructions/work/clients/shop-front/');
    const q = await posts(p, '/api/notes', () => p.getByRole('button', {name: 'Save', exact: true}).click()); if (q.folder !== 'work/clients/shop-front' || q.was !== 12 || q.text !== 'New words.') throw new Error('sent: ' + JSON.stringify(q));
  }},
  // The same for a new session, with the folder chosen in its list, while another folder has had that name before.
  'rename-new-session': {at: 'new', data: d => { d.state.moves = [{id: 'v0', computer: 'c1', from: shop, to: notes, name: 'work/clients/webshop', as: 'work/private/notes', at: NOW - 60 * MIN, along: {}}] }, act: async p => {
    const list = p.getByRole('combobox', {name: 'Folder', exact: true}), text = p.getByRole('textbox', {name: 'Message', exact: true}); await list.selectOption({label: await list.locator('option', {hasText: 'webshop'}).first().innerText()}); await text.fill('Show the prices of spring');
    await getsName(p, shop, front); await p.waitForFunction(() => document.querySelector('select[aria-label=Folder]')?.selectedOptions[0].textContent.includes('shop-front'));
    if (await text.inputValue() !== 'Show the prices of spring') throw new Error('the text is lost'); if (await p.evaluate(() => load('meant', {}).f) !== front) throw new Error('the text is meant for another folder');
  }},
  // Somebody writes to a coordinator that did not begin yet, and the folder gets another name on its computer.
  'rename-draft': {at: addr('c', root + '\\school'), act: async p => {
    const box = p.getByLabel('Message', {exact: true}); await box.fill('Look at the lessons of spring'); const to = root + '\\lessons';
    const d = clone(full); d.inIt = clone(inIt); gotName(d, root + '\\school', to); await p.evaluate(s => { window.stateNow = s; on.state(s) }, d.state);
    await p.waitForFunction(want => location.hash === '#' + want, 'c/c1/' + encodeURIComponent(to)); if (await box.inputValue() !== 'Look at the lessons of spring') throw new Error('the text is lost');
    if (await p.evaluate(() => Object.keys(localStorage).some(k => k.startsWith('draft/c/') && k.includes('school')))) throw new Error('the text is at the old place too');
  }},
};

const states = {
  'admin-off': {both: true, at: 's/s2', data: admin(), act: async p => { await adminButton(p).waitFor(); await oneLine(p) }},
  'admin-on': {both: true, at: 's/s2', data: admin({sessions: {s2: {by: 'phone'}}}), act: async p => { await p.getByRole('button', {name: 'Admin is on until somebody switches it off. Switch it off'}).waitFor(); await oneLine(p) }},
  'admin-on-time': {at: 's/s2', data: admin({sessions: {s2: {until: NOW + HOUR}}}), act: async p => { await p.getByRole('button', {name: 'Admin is on until 13:00. Switch it off'}).waitFor(); await oneLine(p) }},
  'admin-over': {at: 's/s2', data: admin({sessions: {s2: {until: NOW - MIN}}}), act: p => p.getByRole('button', {name: 'Admin is off. Switch it on'}).waitFor()},
  'admin-ask': {both: true, app: true, at: 's/s2', data: admin(), act: async p => { await askAdmin(p); await p.getByRole('button', {name: '4 hours'}).click(); if (await p.getByRole('button', {name: '4 hours'}).getAttribute('aria-pressed') !== 'true') throw new Error('the time is not chosen') }},
  'admin-ask-sandbox': {both: true, on: 'phone', at: 's/s1', data: admin(), act: async p => { await askAdmin(p); await p.getByText('the sandbox does not protect the computer').waitFor() }},
  'admin-ask-low': {on: 'phone', width: 390, height: 400, at: 's/s1', data: admin(), act: async p => { await askAdmin(p); await sendable(p); await p.getByRole('button', {name: 'Switch on', exact: true}).scrollIntoViewIfNeeded(); await sendable(p) }},
  'admin-ask-own-model': {on: 'phone', at: 's/s5', data: admin(), act: askAdmin},
  'admin-first': {app: true, at: 's/s2', data: admin({ready: false}), act: async p => { await askAdmin(p); await p.getByText('Windows asks once for permission').waitFor() }},
  'admin-first-busy': {app: true, at: 's/s2', data: d => { admin({ready: false})(d); d.admins = {says: 'wait'} }, act: p => turnedOn(p, 'Choose Yes in the window of Windows')},
  'admin-first-no': {both: true, app: true, at: 's/s2', data: d => { admin({ready: false})(d); d.admins = {says: 'in the prompt of Windows somebody chose No'} }, act: p => turnedOn(p, 'It is not on: in the prompt of Windows somebody chose No.')},
  'admin-first-phone': {both: true, on: 'phone', at: 's/s2', data: admin({ready: false}), act: async p => { await askAdmin(p); await p.getByText('The first time is at the computer').waitFor(); if (await p.getByRole('button', {name: 'Switch on', exact: true}).count()) throw new Error('a phone can do the first time') }},
  'admin-never': {at: 's/s2', data: admin({never: 'on this computer agents only work in the sandbox, so Admin cannot be on'}), act: askAdmin},
  'admin-all': {both: true, data: admin({all: {until: NOW + 8 * HOUR}}), act: p => p.locator('#adm').getByText('Admin is on for all').waitFor()},
  'admin-settings': {both: true, app: true, at: 'settings', data: admin({all: {}, sessions: {s3: {off: true}, s1: {until: NOW + HOUR}}}), act: async p => { await to('Admin for all sessions')(p); const [a, b] = await Promise.all(['Admin for all sessions', 'Off, while it is on for all'].map(x => p.getByText(x, {exact: true}).boundingBox())); if (Math.abs(a.x - b.x) > 1 || b.y < a.y + a.height) throw new Error('a session is not under the switch for all') }},
  'admin-settings-off': {app: true, at: 'settings', data: admin({ready: false}), act: async p => { await to('Admin for all sessions')(p); await p.getByRole('button', {name: 'Admin for all sessions on desktop'}).click(); await p.locator('.turnon').getByText('Also those in the sandbox').waitFor() }},
  'admin-settings-far': {on: 'phone', at: 'settings', data: admin({all: {}}), act: to('Admin for all sessions')},
  'admin-log': {app: true, at: 'settings', data: d => { admin()(d); d.admins = {ran: adminRan} }, act: async p => { await to('Admin for all sessions')(p); await p.getByText('What ran as administrator').click(); await p.getByText('exit status 1').waitFor() }},
  // The first start of an app that can ask: where, the work folder, who does the work, and what is ready then.
  'install-ask': {app: true, both: true, data: placing(), act: async p => { await first('Put Workmate on this computer?', 'Install', 'Only open it')(p); await p.getByText('It goes in C:\\Users\\sam\\AppData\\Local\\Programs\\Workmate.').waitFor(); await pressedAre(p) }},
  'install-ask-long': {app: true, data: placing('', 'C:\\Users\\somebody.with.a.long.name\\' + 'a-folder-with-a-name-that-is-really-too-long\\'.repeat(3) + 'Programs\\Workmate'), act: first('Put Workmate on this computer?', 'Install', 'Only open it')},
  'install-busy': {app: true, both: true, data: placing('wait'), act: async p => { await press('Install')(p); await p.getByRole('status').getByText('Installing…').waitFor(); for (const name of ['Install', 'Only open it']) if (await p.getByRole('button', {name, exact: true}).isEnabled()) throw new Error(name + ' can be pressed meanwhile') }},
  'install-done': {app: true, both: true, data: placing(), act: async p => { await press('Install')(p); await p.getByText('It is in the Start menu now, and opens by itself.').waitFor(); await pressedAre(p, '/app/place true') }},
  'install-open': {app: true, data: placing(), act: async p => { await press('Only open it')(p); await p.getByText('Workmate opens…').waitFor(); await pressedAre(p, '/app/place false') }},
  ...Object.fromEntries(Object.entries({
    full: 'the disk is full, so nothing was installed. Make room and try again',
    menu: 'the Start menu of Windows cannot be written, so nothing was installed',
    use: 'nothing was installed, because the Workmate in C:\\Users\\sam\\AppData\\Local\\Programs\\Workmate is in use. Quit it in its tray and try again',
    rest: 'Windows does not let Workmate make its entries, so nothing was installed. A part could not be taken away again: remove C:\\Users\\sam\\AppData\\Local\\Programs\\Workmate\\workmate.exe: Access is denied.',
  }).map(([name, says]) => ['install-' + name, {app: true, both: true, data: placing(says), act: async p => { await press('Install')(p); await p.getByRole('alert').getByText(says.slice(1)).waitFor(); await first('Put Workmate on this computer?', 'Install', 'Only open it')(p); if (await p.getByText('Installing…').count()) throw new Error('it still says that it installs') }}])),
  'start-where': {app: true, both: true, data: newHere(), act: first('Where do you want to work?', 'Work here', 'Use my server')},
  'start-where-wrong': {app: true, data: newHere({}, {'/app/home': 'a session uses this computer now and could press this itself; stop it first'}), act: async p => { await press('Work here')(p); await p.getByRole('alert').getByText('A session uses this computer now').waitFor() }},
  'start-folder': {app: true, both: true, data: newHere({home: 'here', data: kept}), act: first('Where is your work?', 'Choose folder', 'Back')},
  'start-folder-wrong': {app: true, data: newHere({home: 'here', data: kept}, {'/app/folder/root': 'choose a folder in which Workmate itself is not'}), act: async p => { await press('Choose folder')(p); await p.getByRole('alert').getByText('Choose a folder in which').waitFor() }},
  'start-folder-stays': {app: true, data: newHere({home: 'here', data: kept, again: false}), act: first('Where is your work?', 'Choose folder')},
  'start-folder-problem': {app: true, data: d => { newHere({home: 'here', data: kept, again: false, link: 'connecting', ...wrongFor('Workmate cannot read what it keeps on this computer (devices.json). Nothing was changed. Settings says where it is.')})(d); d.starts.shut = true }, note: true, act: p => p.locator('#note').getByText('Nothing was changed. It is in ' + kept).waitFor().then(() => wholeNote(p))},
  'start-folder-problem-long': {app: true, both: true, data: d => { newHere({home: 'here', data: keptDeep, again: false, link: 'connecting', ...wrongFor('Workmate cannot read what it keeps on this computer (devices.json). Nothing was changed. Settings says where it is.')})(d); d.starts.shut = true }, note: true, act: p => p.locator('#note').getByText('It is in ' + keptDeep).waitFor().then(() => wholeNote(p))},
  'start-account': {app: true, both: true, data: newHere(signedOut), act: accountStep('Sign in', 'Sign in', 'Fill in', 'Later, in Settings')},
  'start-account-busy': {app: true, both: true, data: newHere(signedOut, {'/app/accounts/default/login': 'wait'}), act: async p => { await accountStep('Sign in', 'Sign in', 'Fill in', 'Later, in Settings')(p); await press('Sign in')(p); await first('Who does the work?', 'Look in your browser…', 'Sign in', 'Fill in', 'Later, in Settings')(p) }},
  'start-account-wrong': {app: true, both: true, data: newHere(signedOut, {'/app/accounts': 'the sign-in did not finish: the page in the browser was closed before anybody signed in'}), act: async p => { await accountStep('Sign in', 'Sign in', 'Fill in', 'Later, in Settings')(p); await p.getByRole('button', {name: 'Sign in'}).nth(1).click(); await p.getByRole('alert').getByText('The sign-in did not finish').waitFor(); await pressedAre(p, '/app/accounts openai ChatGPT') }},
  'start-account-signed': {app: true, both: true, data: d => { newHere(signedOut)(d); signedIn(d) }, act: accountStep('Sign in', 'Fill in', 'Done')},
  'start-account-missing': {app: true, both: true, data: newHere({...signedOut, lacks: ['claude', 'codex']}), act: async p => { await accountStep('How to install', 'How to install', 'Fill in', 'Later, in Settings', 'Look again')(p); await press('How to install')(p); await calm(p); await pressedAre(p, '/app/install claude') }},
  'start-account-missing-one': {app: true, data: d => { newHere({...signedOut, lacks: ['codex']})(d); signedIn(d) }, act: accountStep('How to install', 'Fill in', 'Done', 'Look again')},
  'start-account-missing-still': {app: true, data: newHere({...signedOut, lacks: ['claude', 'codex']}), act: async p => { await accountStep('How to install', 'How to install', 'Fill in', 'Later, in Settings', 'Look again')(p); await press('Look again')(p); await p.getByText('Claude Code and Codex are not found yet.').waitFor() }},
  'start-account-own': {app: true, data: newHere(signedOut), act: async p => { await accountStep('Sign in', 'Sign in', 'Fill in', 'Later, in Settings')(p); await press('Fill in')(p); await p.getByRole('textbox', {name: 'Address'}).waitFor(); await goes(p, 'settings', 'Fill in') }},
  'start-ready': {app: true, both: true, data: d => { newHere(signedOut)(d); signedIn(d); Object.assign(d.state.computers[0], {folders: [root], linked: [root], rights: [rights[0]]}) }, act: async p => { await p.getByText('Until you choose, sessions ask first.').filter({visible: true}).waitFor(); if (await p.getByText('No account yet').count()) throw new Error('there is an account'); await noServer(p) }},
  'start-ready-no-account': {app: true, both: true, data: d => { newHere(signedOut)(d); Object.assign(d.state.computers[0], {folders: [root], linked: [root], rights: [rights[0]]}) }, act: async p => { await p.getByText('A session needs one.').filter({visible: true}).waitFor(); await noServer(p); await p.locator('.it:visible', {hasText: 'No account yet'}).getByRole('button').click(); await first('Who does the work?', 'Sign in', 'Sign in', 'Fill in', 'Later, in Settings')(p); await press('Later, in Settings')(p); await p.getByText('A session needs one.').filter({visible: true}).waitFor() }},
  'start-name': {app: true, both: true, data: newHere(), act: async p => { await press('Use my server')(p); await first('Your Workmate server', 'Connect', 'Back')(p); await pressedAre(p) }},
  'start-name-wrong': {app: true, both: true, data: newHere({}, {'/app/home': 'this is not a server name'}), act: async p => { await press('Use my server')(p); const name = p.getByRole('textbox'); await name.fill('box/x'); await name.press('Enter'); await p.getByRole('alert').getByText('This is not the name of a server.').waitFor(); if (await name.inputValue() !== 'box/x' || !await name.evaluate(e => e === document.activeElement)) throw new Error('what was typed is gone, or its field is left') }},
  'start-name-long': {app: true, data: newHere({server: longServer}), act: async p => { await press('Use my server')(p); await first('Your Workmate server', 'Connect', 'Back')(p) }},
  'start-connecting': {app: true, both: true, data: newHere(atServer), act: first('Looking for your server', 'Choose again')},
  'start-sign-in': {app: true, both: true, data: newHere({...atServer, login: true}), act: first('Sign in to Tailscale', 'Sign in', 'Choose again')},
  'start-not-found': {app: true, both: true, data: newHere({...atServer, ...wrongFor('The name "workmate" is not found. Check the name of the server in Settings, and the internet connection of this computer.')}), act: async p => { await first('Not found', 'Other name', 'Choose again')(p); if (await p.getByText('in Settings').count()) throw new Error('it sends somebody to Settings, and they are not there yet') }},
  'start-not-found-long': {app: true, both: true, data: newHere({...atServer, server: longServer, ...wrongFor(`The name "${longServer}" is not found. Check the name of the server in Settings, and the internet connection of this computer.`)}), act: first('Not found', 'Other name', 'Choose again')},
  'start-no-tailscale': {app: true, data: newHere({...atServer, ...wrongFor('The part of Workmate for Tailscale does not start on this computer.')}), act: first('No connection yet', 'Other name', 'Choose again')},
  'start-approve': {app: true, both: true, data: newHere({...atServer, link: 'waiting', name: 'the-computer-in-the-study-under-the-stairs-with-the-large-screen'}), act: first('Almost there', 'Choose again')},
  // From the first question to a session, and to a server and back.
  'start-walk': {app: true, data: newHere(), act: async p => {
    await press('Work here')(p); await first('Where is your work?', 'Choose folder', 'Back')(p); await press('Back')(p); await first('Where do you want to work?', 'Work here', 'Use my server')(p);
    await press('Work here')(p); await press('Choose folder')(p); await first('Who does the work?', 'Sign in', 'Sign in', 'Fill in', 'Later, in Settings')(p);
  }},
  'start-walk-account': {app: true, data: newHere(signedOut), act: async p => {
    await accountStep('Sign in', 'Sign in', 'Fill in', 'Later, in Settings')(p); await p.getByRole('button', {name: 'Sign in'}).nth(1).click(); await first('Who does the work?', 'Sign in', 'Fill in', 'Done')(p); await pressedAre(p, '/app/accounts openai ChatGPT');
    await press('Done')(p); await p.getByText('Until you choose, sessions ask first.').filter({visible: true}).waitFor(); await p.reload(); await p.getByText('Until you choose, sessions ask first.').filter({visible: true}).waitFor(); if (await p.getByText('Who does the work?').count()) throw new Error('it asks for an account each time');
  }},
  'start-walk-server': {app: true, data: newHere(), act: async p => {
    await press('Use my server')(p); await press('Back')(p); await first('Where do you want to work?', 'Work here', 'Use my server')(p); await press('Use my server')(p); await p.getByRole('textbox').fill('box'); await press('Connect')(p); await first('Sign in to Tailscale', 'Sign in', 'Choose again')(p);
    await press('Choose again')(p); await first('Where do you want to work?', 'Work here', 'Use my server')(p); await pressedAre(p, '/app/home server box', '/app/home ask');
  }},
  // Each new page begins at its title, so that a screen reader reads it, also after the app answered.
  'start-walk-heard': {app: true, data: newHere(), act: async p => {
    const at = async (key, title) => { await press(key)(p); await p.getByRole('heading', {name: title, exact: true}).waitFor(); await calm(p); const on = await p.evaluate(() => document.activeElement.matches('h1') ? document.activeElement.textContent : document.activeElement.tagName); if (on !== title) throw new Error(`after ${key} the focus is on ${on}, not on the title`) };
    await at('Use my server', 'Your Workmate server'); await p.getByRole('textbox').fill('box'); await at('Connect', 'Sign in to Tailscale'); await at('Choose again', 'Where do you want to work?'); await at('Work here', 'Where is your work?'); await at('Choose folder', 'Who does the work?');
  }},
  // A computer that uses a server is the same with an app that can ask and with one that knows nothing of it.
  'start-with-a-server': {on: 'window', act: async p => {
    const other = await p.evaluate(() => {
      const known = app, look = () => ['', 'settings', 'new'].map(v => { view = null; location.hash = '#' + v; draw(); showLink(); return document.body.className + $('body').innerHTML + $('note').innerHTML }), old = look();
      app = {...known, home: 'server', again: false}; const now = look(); app = known; return old.findIndex((x, i) => x !== now[i]);
    });
    if (other >= 0) throw new Error('page ' + other + ' is another one');
  }},
  // Settings of an app alone, and beside it those with a server.
  'alone-settings-empty': {app: true, both: true, at: 'settings', data: onlyHere(empty), act: async p => { await noServer(p, 'Use my server instead'); await account('Where your work is kept')(p); await p.getByRole('button', {name: 'Use my server instead'}).waitFor() }},
  'alone-settings-sessions': {app: true, both: true, at: 'settings', data: onlyHere(), act: async p => { await noServer(p); await account('Where your work is kept')(p); if (await p.getByRole('button', {name: 'Use my server instead'}).count()) throw new Error('it can leave its work behind') }},
  'alone-settings-long': {app: true, at: 'settings', data: onlyHere(empty, d => { d.app.data = keptDeep }), act: account('Where your work is kept')},
  'alone-settings-server': {on: 'window', at: 'settings', data: d => { Object.assign(d.app, {home: 'server', again: false}) }, act: async p => { await p.locator('.it', {has: p.getByRole('textbox', {name: 'Server name'})}).evaluate(e => e.scrollIntoView({block: 'center'})); if (await p.getByText('Where your work is kept').count()) throw new Error('its work is at the server') }},
  'alone-settings-devices': {app: true, at: 'settings', data: onlyHere(), act: async p => { await p.getByText('computer with agents · this device', {exact: true}).waitFor(); await to('Linked devices')(p) }},
  'alone-settings-to-server': {app: true, at: 'settings', data: d => { onlyHere(empty)(d); d.starts = {data: kept} }, act: async p => {
    await press('Use my server instead')(p); await first('Your Workmate server', 'Connect', 'Back')(p); await press('Back')(p); await p.getByRole('button', {name: 'Use my server instead'}).waitFor(); await goes(p, 'settings', 'Back');
    await press('Use my server instead')(p); await press('Connect')(p); await first('Sign in to Tailscale', 'Sign in', 'Choose again')(p); await pressedAre(p, '/app/home server workmate');
  }},
  'alone-pages': {app: true, data: onlyHere(d => { d.state.files = [{id: 'f1', name: 'prices.pdf', folder: 'webshop', size: 81234, at: NOW, by: 'desktop'}] }), act: async p => { for (const v of ['notes', 'note/1', 'new', 'archived', 'diagnostics', 's/s1', 's/s2', '']) { await p.evaluate(v => go(v), v); await calm(p); await noServer(p) } }},
  // Deleting in the window: with a question, and not while a session could press it.
  'alone-delete': {app: true, both: true, at: 's/s2', data: onlyHere(), act: async p => {
    await press('Archive or delete')(p); const asked = new Promise(r => p.once('dialog', d => { r(d.message()); d.dismiss() })); await p.getByRole('dialog').getByRole('button', {name: 'Delete'}).click();
    if (!/^Delete "Write a file hello.txt"\?[^]*for good/.test(await asked)) throw new Error('it asks: ' + await asked); await noServer(p);
  }},
  'alone-delete-mouse': {app: true, at: 's/s2', data: mouse('live'), act: async p => { await press('Archive or delete')(p); const box = p.getByRole('dialog'); if (!await box.getByRole('button', {name: 'Delete'}).isDisabled()) throw new Error('it can be deleted'); await box.getByText('It does not work while a session uses the mouse of this computer').waitFor(); await noServer(p) }},
  'alone-delete-file': {app: true, at: 'settings', data: onlyHere(d => { d.state.files = [{id: 'f1', name: 'prices.pdf', folder: 'webshop', size: 81234, at: NOW, by: 'desktop'}] }), act: async p => { await to('Shared files')(p); await p.locator('.it', {hasText: 'prices.pdf'}).getByRole('button', {name: 'Delete'}).waitFor() }},
  'alone-held-ask': {app: true, at: 's/s1', data: mouse('live'), talk: asks(), act: async p => { await p.getByText('Stop that first, or wait until it is done.').waitFor(); if (await p.getByRole('button', {name: 'Approve', exact: true}).count()) throw new Error('the window approves while an agent has the mouse'); await noServer(p) }},
  ...Object.fromEntries(['live', 'paused', 'stuck', 'review', 'taken'].map(x => ['alone-desk-' + x, {app: true, at: 's/s3', data: mouse(x, x === 'taken' ? {by: 's1', shot: 0} : {}), talk: x === 'taken' ? deskTalk.slice(0, 2) : deskTalk, act: async p => { await p.locator('.desk').waitFor(); await noServer(p); if (await p.getByRole('button', {name: /^(Go on|Skip this step|Take over|Let it try again)$/}).count()) throw new Error('an agent could press it') }}])),
  // Nobody can let a task go on there, so it ended, and the page says why.
  'alone-desk-ended': {app: true, both: true, at: 's/s3', data: onlyHere(using('ended', {shot: 0, now: 'Another window came to the front, so the task on the desktop ended. A part of the text can be there.'})), talk: deskTalk, act: async p => { await p.locator('.desk').waitFor(); await says(p, '.desk', 'The use of the desktop was stopped', 'Another window came to the front, so the task on the desktop ended. A part of the text can be there. The conversation goes on without it. Say so in a message if it may ask again.'); await noServer(p); if (await p.locator('.desk button').count()) throw new Error('there is still something to press') }},
  // What is wrong with the data, and that it only starts.
  'alone-starting': {app: true, data: onlyHere(d => { d.lost = true; d.app.link = 'connecting' }), act: p => p.locator('#note').getByText('Starting…', {exact: true}).waitFor()},
  'alone-taken': {app: true, both: true, data: problem('Another Workmate uses the same data on this computer. Close that one. This one goes on by itself.'), act: p => p.locator('#note').getByText('Another Workmate uses').waitFor()},
  'alone-unreadable': {app: true, both: true, data: problem('Workmate cannot read what it keeps on this computer (devices.json). Nothing was changed. Settings says where it is.'), act: p => p.locator('#note').getByText('(devices.json)').waitFor()},
  'alone-full': {app: true, both: true, note: true, data: onlyHere(d => { d.app.link = 'connecting'; Object.assign(d.app, wrongFor('The disk with the data of Workmate is full. Make room. Work that waits goes on by itself.')); Object.assign(d.state.computers[0], {online: false, folders: [], linked: [root, shop, notes], seen: NOW - MIN}) }), act: async p => { await p.locator('#note').getByText('is full').waitFor(); await noServer(p); const says = await p.getByText('not reachable').allTextContents(); if (says.length) throw new Error('it says that this computer is not reachable: ' + says.join(' | ').slice(0, 300)) }},
  'alone-full-new': {app: true, at: 'new', note: true, data: onlyHere(d => { d.app.link = 'connecting'; Object.assign(d.app, wrongFor('The disk with the data of Workmate is full. Make room. Work that waits goes on by itself.')); Object.assign(d.state.computers[0], {online: false, folders: [], linked: [root, shop, notes], seen: NOW - MIN}) }), act: async p => { await p.getByText('A session can begin when this computer is ready again.').first().waitFor(); await noServer(p) }},

  'list': {both: true, width: 1200, act: p => listIs(p, p.viewportSize().width > 700 ? '0 desktop (this computer)' : '0 desktop (linked)', '1 work', '2 archive', '2 clients !2 4', '2 private 1', '2 school', '0 laptop (not reachable, last seen 10:20)', '1 photos 1')},
  // One computer: its name is nowhere, and all stands a step to the left. Not reachable, a line on top says so.
  'list-one': {both: true, width: 1200, data: oneComputer, act: async p => { await listIs(p, '0 work', '1 archive', '1 clients !2 4', '1 private 1', '1 school'); if (/desktop/.test(await p.locator('#side').innerText())) throw new Error('the name of the only computer shows') }},
  'list-one-off': {both: true, width: 1200, data: d => { oneComputer(d); gone(NOW - 100 * MIN)(d) }, act: async p => {
    await listIs(p, p.viewportSize().width > 700 ? '0 This computer is not reachable.' : '0 The computer is not reachable.', '0 work', '1 clients !2 4', '1 private 1');
  }},
  // In the window of a computer that one stands on top; a phone has them by name.
  'list-own-first': {width: 1200, data: d => { twice(d); d.state.computers[1].name = 'attic 2'; d.state.computers.push({...d.state.computers[1], id: 'c3', name: 'Attic 10', folders: [], linked: [], rights: []}) }, act: async p => {
    const names = await p.locator('#list .dev b').allTextContents(), want = p.viewportSize().width > 700 ? 'desktop,attic 2,Attic 10' : 'attic 2,Attic 10,desktop'; if (names.join() !== want) throw new Error('the computers are ' + names);
    await p.locator('#list .dev', {hasText: 'desktop'}).scrollIntoViewIfNeeded();
  }},
  'list-no-folders': {width: 1200, data: d => { Object.assign(d.state.computers[1], {online: true, linked: []}); delete d.state.computers[1].seen; d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1') }, act: async p => { const now = await inList(p); if (now.slice(-2).join() !== '0 laptop (linked),1 No folders') throw new Error('the list ends with ' + now.slice(-2)) }},
  'list-away-asks': {both: true, width: 1200, data: d => { d.state.computers[1].linked = ['/home/me/photos']; d.state.sessions.find(s => s.id === 's7').state = 'asking' }, act: async p => { await calm(p); const now = await inList(p); if (now.slice(-2).join('|') !== '0 laptop (not reachable, last seen 10:20)|1 photos !1 1') throw new Error('the list ends with ' + now.slice(-2)) }},
  // Of the deeper folders only one with a coordinator shows, a step in under the folder it is in, however deep it is.
  'list-coordinator-deep': {both: true, width: 1200, data: d => { d.state.sessions.push(session('n0', 'Lead the packages', 'idle', 3, {folder: deep, role: 'coordinator'})); d.state.sessions.find(s => s.id === 's4').parent = 'n0' }, act: async p => {
    const now = await inList(p); if (now.slice(3, 5).join('|') !== '2 clients !1 3|3 [' + deep.split('\\').pop() + '] !1 (1 thread)') throw new Error('the list has ' + now.slice(3, 5));
  }},
  'list-one-coordinator-deep': {width: 1200, data: d => { oneComputer(d); d.state.sessions.push(session('n0', 'Lead the shop', 'idle', 3, {folder: shop, role: 'coordinator'})) }, act: p => listIs(p, '0 work', '1 archive', '1 clients', '2 [webshop] !2 (0 threads)', '1 private 1', '1 school')},
  // What waits deep down without a coordinator counts on the row above it, once.
  'list-waits-deep': {width: 1200, data: d => { oneComputer(d); d.state.sessions = [session('w1', 'Which key opens it?', 'asking', 1, {folder: root + '\\private\\notes\\old\\keys'}), session('w2', 'Sort the keys', 'idle', 2, {folder: root + '\\private\\notes\\old'})] }, act: p => listIs(p, '0 work', '1 archive', '1 clients', '1 private !1 2', '1 school')},
  // What is linked outside the work folder stands under it, below a small line.
  'list-other-folders': {both: true, width: 1200, data: d => { d.state.computers[0].folders.push('E:\\label-printer', 'E:\\Archive'); d.state.computers[0].rights = [...rights, {...rights[2], path: 'E:\\label-printer'}, {...rights[2], path: 'E:\\Archive'}]; d.state.sessions.push(session('e1', 'Print the labels', 'idle', 70, {folder: 'E:\\label-printer'})) }, act: async p => {
    const now = await inList(p); if (now.slice(6, 9).join('|') !== '1 Other folders|1 Archive|1 label-printer 1') throw new Error('under the work folder stands ' + now.slice(6, 9).join('|')); await p.locator('#list .fo', {hasText: 'label-printer'}).scrollIntoViewIfNeeded();
  }},
  'list-no-work-folder': {on: 'window', width: 1200, data: d => { oneComputer(d); d.state.computers[0].folders = ['E:\\label-printer']; d.state.computers[0].rights = [{...rights[2], path: 'E:\\label-printer'}]; d.state.sessions = []; d.inIt = {'E:\\label-printer': []} }, act: async p => { const now = await inList(p); if (now.at(-1) !== '0 label-printer' || now.join().includes('Other folders')) throw new Error('the list is ' + now) }},
  'list-forty': {width: 1200, data: d => { d.inIt = {...inIt, [root]: [...Array(40)].map((_, i) => 'project-' + (i + 1))} }, act: async p => {
    await row(p, 'project-40').waitFor(); const names = (await p.locator('#list .fo.d2 b').allTextContents()).filter(n => /^project/.test(n)); if (names.length !== 40 || names[1] !== 'project-2' || names[39] !== 'project-40') throw new Error('the folders stand as ' + names);
  }},
  'list-long-names': {both: true, width: 1200, data: d => { d.state.computers[0].name = 'the-computer-in-the-study-under-the-stairs-with-the-large-screen'; Object.assign(d.state.computers[1], {name: 'the-old-laptop-that-nobody-uses-any-more', seen: NOW - 400 * 1440 * MIN}); d.inIt = {...inIt, [root]: ['everything-that-still-has-to-be-done-before-the-summer', ...inIt[root]]}; d.state.sessions.push(session('n0', 'Lead', 'asking', 3, {folder: root + '\\everything-that-still-has-to-be-done-before-the-summer\\and-one-in-it-that-is-just-as-long', role: 'coordinator'})) }},
  // Of a computer that was removed the folders stay as long as there is something to read or put away.
  'list-removed': {both: true, width: 1200, data: d => { d.state.computers.pop(); d.state.sessions.push(session('r1', 'An older idea', 'idle', 9000, {computer: 'c9', folder: '/home/me/old'})) }, act: async p => {
    await calm(p); const now = await inList(p); if (now.slice(-4).join('|') !== '0 Computer that was removed (not linked any more)|1 photos 1|0 Computer that was removed (not linked any more)|1 old 1') throw new Error('the list ends with ' + now.slice(-4).join('|'));
  }},
  'list-folder-missing': {width: 1200, data: d => { const c = d.state.computers[0], lost = root + '\\school'; Object.assign(c, {linked: [root, shop, notes, lost], folders: [root, shop, notes, lost], missing: [lost], rights: [...rights, {...rights[2], path: lost}]}) }, act: async p => { await calm(p); if (!(await inList(p)).includes('2 school not found')) throw new Error('the row does not say that the folder is not found') }},
  // The page opens at the folder that was open last. Is that gone, or is the device new: at the first session, one that asks before one that is newer.
  'list-last': {width: 1200, act: async p => { await last(notes)(p); await opens(p, notes) }},
  'list-last-gone': {width: 1200, data: d => { d.state.sessions = d.state.sessions.filter(s => s.id !== 's1'); d.state.sessions.find(s => s.id === 's6').updated = NOW }, act: async p => { await last('D:\\old\\shop')(p); await opens(p, shop) }},
  'list-last-gone-asks': {width: 1200, data: d => { const [one, , , , asks] = d.state.sessions; one.state = 'idle'; asks.state = 'asking' }, act: async p => { await last('D:\\old\\shop')(p); await opens(p, notes) }},
  // Only archived sessions: no folder has any, and the work folder is open.
  'list-only-archived': {width: 1200, data: d => { d.state.sessions = [session('z1', 'Bake the bread', 'idle', 9, {archived: true}), session('z2', 'Paint the door', 'failed', 30, {archived: true, folder: notes})] }, act: async p => {
    await last('D:\\old\\shop')(p); await opens(p, root); await p.locator('#list').getByText('No open sessions').waitFor({state: 'visible'}); if (p.viewportSize().width > 700) await inIt_('clients')(p); await nowhere(p, 'Bake the bread', 'Paint the door');
  }},
  'list-new-device': {width: 1200, act: async p => { await p.locator('#list .fo', {hasText: 'clients'}).waitFor(); await calm(p); await opens(p, shop) }},
  'list-parked': {width: 1200, data: parks('s1', 's3'), act: async p => {
    await folder('webshop')(p); const rows = p.locator('#in .row', {hasText: 'paused for an update'}); await rows.nth(1).waitFor();
    if (await rows.locator('.st.running').count()) throw new Error('a paused session looks busy in the list');
  }},
  'list-empty': {width: 1200, data: d => { d.state.sessions = [] }},
  // What is in a folder: what waits for a human first, then the folders in it.
  'folder-open': {both: true, width: 1200, act: async p => { await folder('webshop')(p); await p.locator('#in .row', {hasText: 'Make the order button'}).waitFor(); const rows = await p.locator('#in .row').allInnerTexts(); if (!/Make the order/.test(rows[0]) || !/Update the packages/.test(rows[1])) throw new Error('what waits for a human is not first') }},
  // A folder with folders in it is a row like the others, with only its own
  // sessions; what is in it stands under it, a step in.
  'list-nested': {both: true, width: 1200, data: nested, act: async p => {
    await calm(p); const now = await inList(p), want = ['1 work 1', '2 archive', '2 clients !3 5', '2 private 3', '2 school'];
    if (now.slice(1, 6).join() !== want.join()) throw new Error('the folders are ' + now);
  }},
  'list-nested-coordinator': {width: 1200, data: d => { nested(d); d.state.sessions.push(session('n0', 'Coordinator of notes', 'idle', 3, {folder: notes, role: 'coordinator'})) }, act: p => p.locator('#list .sup.d3', {hasText: 'notes'}).scrollIntoViewIfNeeded()},
  'list-nested-folded': {both: true, on: 'window', at: 's/s2', width: 1200, data: nested, act: async p => {
    await p.keyboard.press('Alt+1'); await p.getByRole('button', {name: 'clients, 3 waiting for human', exact: true}).waitFor(); await p.getByRole('button', {name: 'desktop, this computer', exact: true}).waitFor(); await p.getByRole('button', {name: 'laptop, not reachable, last seen 10:20', exact: true}).waitFor();
    await p.getByRole('button', {name: 'private', exact: true}).click(); await inIt_('Plan the holiday')(p);
  }},
  // One session of its own shows after a click, also when the folder was open already.
  'folder-around': {width: 1200, data: nested, act: async p => {
    for (const _ of [1, 2]) { if (await p.locator('#side').isHidden()) await p.goBack(); await around('private')(p); await inIt_('Plan the holiday')(p) }
    if (await p.locator('#sub h2').textContent() !== 'private') throw new Error('another folder is open');
  }},
  'folder-around-coordinator': {width: 1600, data: d => { nested(d); d.state.sessions.find(s => s.id === 'p1').role = 'coordinator' }, act: async p => {
    for (const _ of [1, 2]) { if (await p.locator('#side').isHidden()) await p.goBack(); await folder('private')(p); await p.locator('main .head h2', {hasText: 'Plan the holiday'}).waitFor(); await goes(p, 's/p1', 'the folder') }
  }},
  'folder-inside': {width: 1200, act: async p => { await around('clients')(p); await p.locator('#in .fo', {hasText: 'bakery'}).click(); await inIt_('No sessions here')(p) }},
  'folder-archived': {width: 1200, act: async p => { await folder('webshop')(p); await inIt_('Write a file')(p); await nowhere(p, 'Try another font') }},
  // Nothing in it but what is archived: then it is a folder without sessions.
  'folder-archived-only': {width: 1200, data: d => { d.state.sessions = [session('s5', 'Clean up the notes', 'idle', 300, {folder: notes}), session('z1', 'Bake the bread', 'idle', 9, {folder: root + '\\clients\\bakery', archived: true})] }, act: async p => {
    await p.evaluate(path => choose(inFolder('c1', path)), root + '\\clients'); await p.locator('#in .fo', {hasText: 'bakery'}).click(); await inIt_('No sessions here')(p); await nowhere(p, 'Bake the bread');
  }},
  // What asks something after all is never out of sight.
  'folder-archived-asks': {width: 1200, data: putBy, act: async p => { await folder('notes')(p); const row = p.locator('#in .row', {hasText: 'Asks something after all'}); await row.locator('.asking').waitFor(); await nowhere(p, 'Paint the door') }},
  // The page for archived sessions, under Settings.
  'archived': {at: 'archived', width: 1200, both: true, data: putBy, act: async p => {
    await putIs(p, long + ', also when somebody turns the phone', 'Paint the door', 'Name the photos', 'Bake the bread', 'Try another font');
    if (await p.getByRole('button', {name: /^Take back/}).count() !== 4 || await putRows(p).nth(3).getByRole('button', {name: /^Take back/}).count()) throw new Error('a session in a folder that is not linked has Take back, or another one has not');
    await putRows(p).nth(3).getByText('is not linked on desktop any more. Link it again').waitFor(); await putRows(p).nth(2).getByText('photos · laptop').waitFor();
  }},
  'archived-one-computer': {at: 'archived', data: d => { d.state.computers.pop(); d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1') }, act: async p => {
    if (/desktop/.test(await putRows(p).first().innerText())) throw new Error('with one computer the page names it');
  }},
  'archived-none': {at: 'archived', width: 1200, data: d => { d.state.sessions = d.state.sessions.filter(s => !s.archived) }, act: p => p.getByText('No archived sessions.').waitFor()},
  'archived-many': {at: 'archived', width: 1200, data: manyBy(60), act: async p => {
    if (await putRows(p).count() !== 50) throw new Error('not 50 show'); const more = p.getByRole('button', {name: 'Show 10 more of 10'}); await more.scrollIntoViewIfNeeded();
  }},
  // Drawn again it stays where it was, with what was asked for, and so it does after a session that was opened from it.
  'archived-many-all': {at: 'archived', width: 1200, data: manyBy(60), act: async p => {
    const top = () => p.locator('.pg.past').evaluate(e => Math.round(e.scrollTop)); await p.getByRole('button', {name: 'Show 10 more of 10'}).click(); await putRows(p).nth(59).waitFor(); if (await p.getByRole('button', {name: /^Show/}).count()) throw new Error('there is more to show');
    const row = p.getByRole('button', {name: 'Open Piece of work 54', exact: true}); await row.scrollIntoViewIfNeeded(); const was = await top();
    await p.evaluate(() => on.state(structuredClone(state))); if (await top() !== was) throw new Error(`news moves the page from ${was} to ${await top()}`);
    await row.click(); await p.locator('#log .u').first().waitFor(); await p.goBack(); await putRows(p).nth(59).waitFor(); if (await top() !== was) throw new Error(`the page was at ${was} and comes back at ${await top()}`);
  }},
  // Taken back it is in its folder at once, and the next row has the focus.
  'archived-taken-back': {at: 'archived', width: 1200, data: putBy, act: async p => {
    await p.getByRole('button', {name: 'Take back Paint the door'}).focus(); await p.keyboard.press('Enter'); await p.evaluate(() => on.session({...state.sessions.find(s => s.id === 'z4'), archived: false, parent: ''}));
    await putRows(p).nth(4).waitFor({state: 'detached'}); await p.waitForFunction(() => document.activeElement !== document.body); const now = await p.evaluate(() => document.activeElement.getAttribute('aria-label')); if (now !== 'Open Name the photos') throw new Error('the focus is on ' + now);
    // The same for the next one, of which the row moved up.
    await p.getByRole('button', {name: 'Take back Name the photos'}).focus(); await p.keyboard.press('Enter'); await p.evaluate(() => { const s = state.sessions.find(s => s.id === 'z3'); on.session({...s, archived: false}) });
    await putRows(p).nth(3).waitFor({state: 'detached'}); await p.waitForFunction(() => document.activeElement !== document.body); const next = await p.evaluate(() => document.activeElement.getAttribute('aria-label')); if (next !== 'Open Bake the bread') throw new Error('then the focus is on ' + next);
    await p.evaluate(() => on.session({...state.sessions.find(s => s.id === 'z3'), archived: true}));
    await p.evaluate(path => choose(inFolder('c1', path)), shop); await inIt_('Paint the door')(p); if (p.viewportSize().width < 700) await p.goBack();
    await putIs(p, long + ', also when somebody turns the phone', 'Name the photos', 'Bake the bread', 'Try another font');
  }},
  // A session that is archived while the page is open comes to stand on it, and Settings count along.
  'archived-live': {at: 'settings', width: 1200, data: putBy, act: async p => {
    const says = n => p.locator('.it', {hasText: 'Archived sessions'}).getByText(n + '. They are out of the lists.').waitFor(), put = ok => p.evaluate(ok => on.session({...state.sessions.find(s => s.id === 's2'), archived: ok}), ok);
    await says(5); await put(true); await says(6); await p.locator('.it', {hasText: 'Archived sessions'}).getByRole('button').click(); await putRows(p).first().getByText('Write a file hello.txt').waitFor();
    await put(false); await putRows(p).filter({hasText: 'Write a file hello.txt'}).waitFor({state: 'detached'}); if (await putRows(p).count() !== 5) throw new Error('more went than what was taken back');
    await p.locator('main .head').getByRole('button', {name: 'Back'}).click(); await goes(p, 'settings', 'back'); await says(5); await account('Archived sessions')(p);
  }},
  // On a phone the way back from a session goes to the page where it was opened, then to Settings, then to the list.
  'archived-phone-back': {at: 'settings', on: 'phone', data: putBy, act: async p => {
    const back = () => p.getByRole('button', {name: 'Back to the list'}).click();
    await p.locator('.it', {hasText: 'Archived sessions'}).getByRole('button').click(); await p.getByRole('button', {name: 'Open Name the photos'}).click(); await p.locator('#log .u').first().waitFor(); await p.getByRole('button', {name: 'Diagnostics, archive or delete'}).click();
    await p.getByRole('dialog').getByRole('button', {name: 'Diagnostics'}).click(); await p.locator('main').getByRole('button', {name: 'Back', exact: true}).click(); await p.locator('#log .u').first().waitFor(); await back(); await goes(p, 'archived', 'back from a session');
    await p.locator('main').getByRole('button', {name: 'Back', exact: true}).click(); await goes(p, 'settings', 'back from the page'); await back(); await goes(p, '', 'back from Settings'); await p.goBack(); await p.goBack(); await putRows(p).first().waitFor();
  }},
  'folder-empty': {width: 1200, act: async p => { await folder('school')(p); await inIt_('No sessions here')(p) }},
  // A new folder in the one that is open: a name, and it is in the list at once.
  'make-folder': {both: true, width: 1200, act: async p => { await naming()(p); await pageIs(p, {parts: 'Sessions 0, Folders 2', folders: 'bakery, webshop !2'}) }},
  'make-folder-button': {both: true, width: 1200, act: async p => { await show(root + '\\clients')(p); await toMake(p, 'clients').waitFor() }},
  'make-folder-done': {both: true, width: 1200, act: async p => {
    await naming('  Orchard ')(p); await newName(p).press('Enter'); await p.locator('#note').getByText('Made Orchard. It follows the rules of work.', {exact: true}).waitFor();
    await pageIs(p, {name: 'clients', parts: 'Sessions 0, Folders 3', folders: 'bakery, Orchard, webshop !2'}); await focused(p, 'Orchard'); await toMake(p, 'clients').waitFor();
    const sent = await p.evaluate(() => JSON.stringify(window.sent)); if (sent !== JSON.stringify([{computer: 'c1', folder: root + '\\clients', name: 'Orchard'}])) throw new Error('it asks for ' + sent);
    await down(p, 'Orchard').click(); await pageIs(p, {name: 'Orchard', parts: 'Sessions 0, Folders 0'}); await show(root + '\\clients')(p);
  }},
  'make-folder-in-work': {width: 1200, act: async p => { await naming('garden', root)(p); await newName(p).press('Enter'); await down(p, 'garden').waitFor(); if (!(await p.locator('#list').textContent()).includes('garden')) throw new Error('it is not in the first column') }},
  'make-folder-empty': {both: true, width: 1200, act: async p => { await show(root + '\\school')(p); await inIt_('No folders in it.')(p); await pageIs(p, {parts: 'Sessions 0, Folders 0', folders: ''}) }},
  'make-folder-empty-open': {width: 1200, act: async p => { await naming('', root + '\\school')(p); if (await p.getByText('No folders in it.').count()) throw new Error('it still says that nothing is in it') }},
  'make-folder-no-name': {width: 1200, act: async p => { await naming('  ')(p); await newName(p).press('Enter'); await focused(p, 'Name of the new folder'); if (await p.evaluate(() => window.sent)) throw new Error('it asks for a folder without a name') }},
  'make-folder-wrong': {both: true, width: 1200, data: d => { d.makes = 'a name cannot have / \\ : * ? " < > or | in it' }, act: makes('../out', 'A name cannot have / \\ : * ? " < > or | in it.')},
  'make-folder-taken': {both: true, width: 1200, data: d => { d.makes = 'there is something with this name already' }, act: async p => { await makes('bakery', 'There is something with this name already.')(p); await pageIs(p, {folders: 'bakery, webshop !2'}) }},
  // After no clear answer it looks for itself, and only says what is known.
  'make-folder-no-answer': {both: true, width: 1200, data: d => { d.makes = 'lost' }, act: async p => {
    await makes('orchard', 'There was no answer. Try it again:')(p); await pageIs(p, {folders: 'bakery, webshop !2'}); await p.evaluate(() => { window.makesNow = '' }); await newName(p).press('Enter'); await down(p, 'orchard').waitFor();
    await show(root + '\\private')(p); await p.evaluate(() => { window.makesNow = 'lost' }); await naming('orchard')(p); await newName(p).press('Enter'); await p.locator('#in').getByRole('alert').getByText('There was no answer.').waitFor();
  }},
  'make-folder-no-answer-made': {width: 1200, data: d => { d.makes = 'made-lost' }, act: async p => { await naming('orchard')(p); await newName(p).press('Enter'); await p.locator('#note').getByText('Made orchard.').waitFor(); await pageIs(p, {folders: 'bakery, orchard, webshop !2'}) }},
  'make-folder-long': {both: true, width: 1200, data: d => { d.makes = 'a name has 1 to 100 characters' }, act: makes(noName + '-more', 'A name has 1 to 100 characters.')},
  'make-folder-long-done': {both: true, width: 1200, act: async p => { await naming(noName)(p); await newName(p).press('Enter'); await down(p, noName).waitFor(); await wholeNote(p).catch(() => {}) }},
  'make-folder-busy': {both: true, width: 1200, data: d => { d.makes = 'wait' }, act: async p => {
    await naming('orchard')(p); await newName(p).press('Enter'); await p.getByRole('button', {name: 'Making…'}).waitFor(); await newName(p).press('Enter'); await newName(p).press('Escape'); await calm(p);
    if (await p.evaluate(() => window.sent.length) !== 1) throw new Error('it asks twice'); if (await newName(p).inputValue() !== 'orchard') throw new Error('it closed while the computer was busy with it');
  }},
  // Who goes to another folder meanwhile hears how it went, and stays there.
  'make-folder-elsewhere': {width: 1200, data: d => { d.makes = 'wait' }, act: async p => {
    await naming('orchard')(p); await newName(p).press('Enter'); await p.getByRole('button', {name: 'Making…'}).waitFor(); await show(root + '\\private')(p); await pageIs(p, {name: 'private', folders: 'holiday, notes'}); if (await newName(p).count()) throw new Error('the box went along to another folder');
    await p.evaluate(() => letGo()); await p.locator('#note').getByText('Made orchard.').waitFor(); await pageIs(p, {name: 'private'}); await show(root + '\\clients')(p); await pageIs(p, {folders: 'bakery, orchard, webshop !2'});
  }},
  'make-folder-escape': {width: 1200, at: 's/s2', act: async p => {
    if (await p.evaluate(() => PHONE.matches)) await show(root + '\\clients')(p);
    const at = await p.evaluate(() => view);
    for (const close of [() => newName(p).press('Escape'), () => p.locator('#in').getByRole('button', {name: 'Cancel'}).press('Escape'), () => p.locator('#in').getByRole('button', {name: 'Cancel'}).click()]) {
      await naming('orchard')(p); await close(); await focused(p, 'New folder in clients'); if (await newName(p).count()) throw new Error('the box is still there');
    }
    await naming()(p); if (await newName(p).inputValue()) throw new Error('the old name is still there'); await newName(p).press('Escape');
    if (at.startsWith('s/') && await p.evaluate(() => view) !== at) throw new Error('Escape left the conversation');
  }},
  // News keeps what is typed, the focus and the place in the name, and the arrows walk in the name.
  'make-folder-news': {width: 1200, act: async p => {
    await naming('orchard')(p); await newName(p).press('ArrowLeft'); await newName(p).press('ArrowLeft'); await newName(p).press('ArrowUp'); await newName(p).press('End'); await newName(p).press('ArrowLeft');
    await p.evaluate(() => { state.sessions.push({...state.sessions[0], id: 'n9', title: 'Something new', folder: state.computers[0].folders[0] + '\\clients', state: 'asking'}); drawList() }); await inIt_('Something new')(p); await focused(p, 'Name of the new folder');
    const is = await newName(p).evaluate(e => e.value + e.selectionStart); if (is !== 'orchard6') throw new Error('after news the name is ' + is);
  }},
  'make-folder-off': {both: true, width: 1200, data: gone(NOW - 100 * MIN), act: async p => { await show(notes.replace(/\\notes$/, ''))(p); if (!await toMake(p, 'private').isDisabled()) throw new Error('it can be pressed'); await inIt_('A new folder can be made when desktop is back.')(p) }},
  'make-folder-off-one': {width: 1200, data: d => { oneComputer(d); gone(NOW - 100 * MIN)(d) }, act: async p => { await show(root + '\\private')(p); await inIt_(/^A new folder can be made when (the|this) computer is back\.$/)(p) }},
  'make-folder-goes-off': {width: 1200, act: async p => {
    await naming('orchard')(p); await p.evaluate(() => { Object.assign(state.computers[0], {online: false, linked: state.computers[0].folders, folders: [], rights: null, looks: false}); drawList() }); await inIt_('A new folder can be made when desktop is back.')(p);
    if (await newName(p).inputValue() !== 'orchard') throw new Error('what was typed is gone');
  }},
  // In a repository, what is not linked any more and what is not on the disk no folder is made here.
  'make-folder-not': {width: 1200, act: async p => { for (const path of [shop, root + '\\clients\\bakery']) { await show(path)(p); await calm(p); if (await p.locator('#in').getByText('New folder').count()) throw new Error('a folder can be made in ' + path) } }},
  'list-folder-problem': {on: 'phone', data: d => { d.state.sessions = []; d.inIt = {} }, act: async p => { await around('work')(p); await inIt_('cannot be read')(p) }},
  // A folder that went out of Workmate leaves the list at once; its sessions are
  // on the page for archived ones, also while the computer is not reachable.
  'list-unlinked': {width: 1200, data: unlinked, act: async p => {
    if (await p.locator('#list .fo', {hasText: /webshop/}).count()) throw new Error('an unlinked folder is still in the list');
    await nowhere(p, 'Try another font', 'Write a file');
  }},
  'list-unlinked-off': {width: 1200, data: d => { unlinked(d); Object.assign(d.state.computers[0], {online: false, folders: [], rights: null}) }, act: async p => {
    if (await p.locator('#list .fo', {hasText: /webshop/}).count()) throw new Error('an unlinked folder is back when its computer is not reachable');
    await nowhere(p, 'Try another font', 'Write a file');
  }},
  'list-deleted': {width: 1200, data: d => { d.state.computers[0].linked = [root, notes]; d.state.computers[0].missing = [shop]; d.state.computers[0].folders = [root, notes]; d.state.computers[0].rights = [rights[0], rights[2]]; for (const s of d.state.sessions) if (s.folder !== notes) { s.archived = true; s.state = 'idle' } }, act: async p => {
    if (await p.locator('#list .fo', {hasText: /webshop/}).count()) throw new Error('a deleted folder is still in the list');
    await nowhere(p, 'Try another font', 'Write a file');
  }},
  // Work in a folder that is not linked any more stays in sight, also when the computer goes away. What a person archived does not.
  'list-unlinked-busy': {width: 1200, data: d => { unlinked(d); busyThere(d) }, act: async p => { await folder('webshop')(p); await says(p, '#in', 'Make the order button', 'asks you', 'Look at the slow start page', 'working', 'Try another font', 'asks you') }},
  'list-unlinked-busy-off': {width: 1200, data: d => { unlinked(d); busyThere(d); Object.assign(d.state.computers[0], {online: false, folders: [], rights: null}) }, act: async p => {
    await folder('webshop')(p); await says(p, '#in', 'Make the order button', 'asks you', 'not reachable', 'Look at the slow start page', 'not reachable'); await nowhere(p, 'Try another font');
  }},
  'list-not-found': {width: 1200, data: d => { Object.assign(d.state.computers[0], {linked: [root, shop, notes], missing: [shop]}) }, act: async p => {
    await folder('webshop')(p); await inIt_('Not found on desktop')(p); await p.locator('#in').getByRole('button', {name: 'Unlink'}).focus();
    const now = await p.evaluate(() => { on.session({...state.sessions.find(s => s.id === 's2'), title: 'News of another session'}); on.state(structuredClone(state)); return document.activeElement.textContent });
    if (now !== 'Unlink') throw new Error('news takes the focus off Unlink');
  }},
  // A second computer of which the work folder is still empty: its balloon is the way to begin there.
  'list-second-computer': {width: 1200, data: d => { d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1'); Object.assign(d.state.computers[1], {online: true, looks: true, folders: [away], rights: [{...rights[0], path: away}]}); d.inIt = {...inIt, [away]: []} }, act: async p => {
    await around('projects')(p); await inIt_('No sessions here')(p);
    await p.getByRole('button', {name: 'Coordinator of projects', exact: true}).click(); await p.getByText('Say what has to be done in projects').waitFor();
  }},
  'list-off': {width: 1200, data: d => { Object.assign(d.state.computers[0], {online: false, folders: [], linked: [root, shop, notes]}) }, act: folder('webshop')},
  // Not reachable: each place says it with the time that the computer was last there, today, on another day, or not known.
  'away-list': {both: true, width: 1200, data: gone(NOW - 100 * MIN), act: async p => { await folder('webshop')(p); await says(p, '#in', 'desktop is not reachable. You see how it was at 10:20. Work that was busy there may go on.', 'Make the order button', 'as it was at 10:20', 'Look at the slow start page not reachable'); await nothingNew(p) }},
  'away-list-day': {width: 1200, data: gone(NOW - 20 * 1440 * MIN + 140 * MIN), act: async p => { await folder('webshop')(p); await says(p, '#in', 'You see how it was on 25 Dec, 14:20.', 'as it was on 25 Dec, 14:20') }},
  'away-list-year': {on: 'phone', data: gone(NOW - 400 * 1440 * MIN), act: async p => { await folder('webshop')(p); await says(p, '#in', 'You see how it was on 10 Dec 2024, 12:00.') }},
  'away-list-unknown': {width: 1200, data: gone(), act: async p => { await folder('webshop')(p); await says(p, '#in', 'You see how it was when it was last there.', 'not reachable · 1m', 'Look at the slow start page not reachable', '4m'); await nothingNew(p) }},
  'away-list-empty': {on: 'phone', data: d => { gone(NOW - 100 * MIN)(d); d.state.sessions = [] }, act: async p => { await p.evaluate(path => choose(inFolder('c1', path)), shop); await inIt_('No sessions here')(p); await inIt_('desktop is not reachable.')(p) }},
  // The same path on two computers is two folders, each with its own sessions, coordinator and state.
  'folder-twice': {width: 1200, data: twice, act: async p => {
    const has = async (on, yes, no) => { await show(shop, on)(p); await says(p, '#in', yes); if (await p.locator('#in').getByText(no).count()) throw new Error(`${on} shows “${no}”`) };
    await has('c1', 'Write a file hello.txt', 'Try it on the laptop'); await has('c2', 'Try it on the laptop', 'Write a file hello.txt');
    const both = await p.evaluate(path => ['c1', 'c2'].map(id => coordinatorOf(id, path)?.id || '').join(), root + '\\clients'); if (both !== ',x0') throw new Error('the coordinators are ' + both);
  }},
  'folder-twice-off': {width: 1200, data: d => { twice(d); Object.assign(d.state.computers[1], {online: false, seen: NOW - 100 * MIN, folders: [], rights: null}) }, act: async p => {
    await show(shop)(p); await says(p, '#in', 'Write a file hello.txt'); if (await p.locator('#in .awaynote').count()) throw new Error('a folder that can be reached says that it cannot');
    await show(shop, 'c2')(p); await says(p, '#in', 'laptop is not reachable. You see how it was at 10:20.', 'Try it on the laptop', 'as it was at 10:20'); await nothingNew(p);
  }},
  // The page of a folder: the way to it, its coordinator, its sessions and what is in it.
  'page-five': {both: true, width: 1200, data: layers(...longWay), act: async p => {
    await show(bottom)(p); await inIt_('Order the paint')(p); await pageIs(p, {way: ['desktop', 'work', ...longWay.slice(0, 3)].join(' / '), name: longWay[3], up: 'Up to paint', parts: 'Sessions 2, Folders 0'});
    await p.locator('#sub .path button').nth(2).click(); await pageIs(p, {name: longWay[0], way: 'desktop / work', parts: 'Sessions 0, Folders 2', folders: `drafts, ${longWay[1]} !1`}); await show(bottom)(p); await inIt_('Order the paint')(p);
  }},
  'page-eight': {both: true, width: 1200, data: layers(...eight), act: async p => {
    await show([root, ...eight].join('\\'))(p); await inIt_('Order the paint')(p); await pageIs(p, {way: ['desktop', 'work', ...eight.slice(0, 6)].join(' / '), name: 'seven', up: 'Up to six'}); await p.locator('#sub .path button').nth(4).click(); await pageIs(p, {name: 'three'}); await show([root, ...eight].join('\\'))(p); await inIt_('Order the paint')(p);
  }},
  'page-fourteen': {both: true, width: 1200, data: layers(...eight, ...eight.slice(0, 6).map(x => x + '-again')), act: async p => { await show([root, ...eight, ...eight.slice(0, 6).map(x => x + '-again')].join('\\'))(p); await inIt_('Order the paint')(p); await pageIs(p, {name: 'six-again'}) }},
  'page-work-folder': {both: true, width: 1200, act: async p => { await show(root)(p); await pageIs(p, {way: 'desktop', name: 'work', up: 'Up to desktop', parts: 'Sessions 0, Folders 4', folders: 'archive, clients !2, private, school'}) }},
  // With one computer the way begins at the work folder, and that has none.
  'page-work-folder-one': {both: true, width: 1200, data: oneComputer, act: async p => { await show(root)(p); await pageIs(p, {way: 'Work folder', name: 'work', up: p.viewportSize().width > 700 ? '' : 'Back to the list'}); await down(p, 'clients').click(); await pageIs(p, {way: 'work', name: 'clients', up: 'Up to work'}); await show(root)(p); await calm(p) }},
  'page-computer': {both: true, width: 1200, act: async p => {
    await show('')(p); await pageIs(p, {name: 'desktop', parts: 'Sessions 0, Folders 1', folders: 'work !2'}); await inIt_('Start one here for work that belongs to no folder.')(p); if (await p.locator('#sub .chat').count()) throw new Error('a coordinator can begin without a folder');
    await p.getByRole('button', {name: 'Settings of this Workmate', exact: true}).click(); await goes(p, 'settings', 'the gear'); await p.goBack(); await pageIs(p, {name: 'desktop'});
  }},
  'page-computer-empty': {both: true, width: 1200, data: d => { Object.assign(d.state.computers[1], {online: true, linked: []}); delete d.state.computers[1].seen; d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1') }, act: async p => { await show('', 'c2')(p); await pageIs(p, {name: 'laptop', parts: 'Sessions 0, Folders 0'}); await inIt_('No folders yet. Choose one in Workmate on laptop.')(p) }},
  'page-computer-off': {both: true, width: 1200, act: async p => { await show('', 'c2')(p); await pageIs(p, {way: 'not reachable, last seen 10:20', name: 'laptop', folders: 'photos'}); await inIt_('laptop is not reachable.')(p) }},
  'page-computer-removed': {width: 1200, data: d => { d.state.computers.pop() }, act: async p => { await show('', 'c2')(p); await inIt_('This computer was removed.')(p) }},
  // Sessions without a folder stand on the page of their computer, before its folders, and count on its row.
  'page-bare': {both: true, width: 1200, data: withBare(), act: async p => {
    await show('')(p); await pageIs(p, {name: 'desktop', parts: 'Sessions 3, Folders 1', folders: 'work !2'}); const rows = await p.locator('#in > :nth-child(2) .row b').allTextContents(); if (rows[0] !== 'Which of these programs may go?') throw new Error('what waits does not stand first: ' + rows);
    await p.getByRole('button', {name: 'New session without a folder on desktop'}).click(); await goes(p, 'new/c1', 'the button'); await p.goBack(); await show('')(p); await calm(p);
  }},
  'page-bare-no-folders': {both: true, width: 1200, data: withBare(laptop({in: '/home/me/workmate-sessions', accounts: ['b1']}), d => { d.state.sessions.push(...bareWork('c2').map(s => ({...s, id: s.id.replace('n', 'm'), account: 'b1'}))) }), act: async p => { await show('', 'c2')(p); await pageIs(p, {name: 'laptop', parts: 'Sessions 3, Folders 0'}); await inIt_('No folders yet. Choose one in Workmate on laptop.')(p) }},
  'page-bare-away': {both: true, width: 1200, data: withBare(d => { d.state.sessions.push(...bareWork('c2').map(s => ({...s, id: s.id.replace('n', 'm'), account: 'b1'}))) }), act: async p => {
    await show('', 'c2')(p); await pageIs(p, {name: 'laptop', parts: 'Sessions 3, Folders 1'}); await says(p, '#in', 'laptop is not reachable. You see how it was at 10:20. Work that was busy there may go on.', 'Which of these programs may go?', 'as it was at 10:20'); await nothingNew(p);
  }},
  'page-bare-one': {both: true, width: 1200, data: withBare(oneComputer), act: async p => {
    await row(p, 'Without a folder').click(); await pageIs(p, {way: 'This computer', name: 'Without a folder', parts: 'Sessions 3'}); if (/desktop/.test(await p.locator('#side, #sub').allInnerTexts().then(t => t.join()))) throw new Error('the name of the only computer shows');
    await p.getByRole('button', {name: 'New session without a folder', exact: true}).click(); await goes(p, 'new/c1', 'the button'); await p.goBack(); await show('')(p); await calm(p);
  }},
  'page-bare-one-away': {width: 1200, data: withBare(oneComputer, gone(NOW - 100 * MIN)), act: async p => { await show('')(p); await pageIs(p, {name: 'Without a folder', parts: 'Sessions 3'}); await says(p, '#in', 'computer is not reachable. You see how it was at 10:20.'); await nothingNew(p) }},
  'list-bare': {both: true, width: 1200, data: withBare(), act: p => listIs(p, p.viewportSize().width > 700 ? '0 desktop !1 3 (this computer)' : '0 desktop !1 3 (linked)', '1 work', '2 archive', '2 clients !2 4', '2 private 1', '2 school', '0 laptop (not reachable, last seen 10:20)', '1 photos 1')},
  'list-bare-one': {both: true, width: 1200, data: withBare(oneComputer), act: p => listIs(p, '0 work', '1 archive', '1 clients !2 4', '1 private 1', '1 school', '0 Without a folder !1 3')},
  'list-bare-one-archived': {width: 1200, data: withBare(oneComputer, d => { for (const s of d.state.sessions) if (s.apart) Object.assign(s, {archived: true, state: 'idle'}) }), act: async p => { await listIs(p, '0 work', '1 archive', '1 clients !2 4', '1 private 1', '1 school'); await nowhere(p, 'Free some room') }},
  'list-bare-folded': {on: 'window', at: 's/n1aaaaaa', width: 1200, both: true, data: withBare(), act: async p => { await p.keyboard.press('Alt+1'); await p.getByRole('button', {name: 'desktop, this computer, 1 waiting for human', exact: true}).click(); await pageIs(p, {name: 'desktop'}) }},
  'list-bare-one-folded': {on: 'window', at: 's/n1aaaaaa', width: 1200, data: withBare(oneComputer), act: async p => { await p.keyboard.press('Alt+1'); await p.getByRole('button', {name: 'Without a folder, 1 waiting for human', exact: true}).click(); await pageIs(p, {name: 'Without a folder'}) }},
  'list-bare-removed': {width: 1200, data: withBare(d => { d.state.computers.pop(); d.state.sessions = d.state.sessions.filter(s => s.id !== 's7'); d.state.sessions.push({...bareWork('c2')[2], id: 'm3'}) }), act: async p => { await show('', 'c2')(p); await says(p, '#in', 'This computer was removed.', 'Look why it starts slowly'); await nothingNew(p) }},
  // The coordinator stands on top, with what its threads do. Its threads are not among the sessions.
  'page-coordinator': {both: true, width: 1200, data: crew(), act: async p => { await show(root + '\\clients')(p); await p.locator('#in .boss', {hasText: 'waiting for you'}).waitFor(); await pageIs(p, {name: 'clients', parts: 'Sessions 0, Folders 2'}); await inIt_('No other sessions here.')(p); if (await p.locator('#sub .head .chat').count()) throw new Error('another coordinator can begin') }},
  'page-coordinator-none': {both: true, width: 1200, data: d => { d.state.sessions.push(session('n0', 'Coordinator of notes', 'idle', 3, {folder: notes, role: 'coordinator'})) }, act: async p => { await show(notes)(p); await p.locator('#in .boss', {hasText: 'No open threads'}).waitFor(); await pageIs(p, {name: 'notes', parts: 'Sessions 1'}); await p.locator('#in .boss').click(); await goes(p, 's/n0', 'the box'); await p.goBack(); await show(notes)(p); await calm(p) }},
  'page-coordinator-off': {width: 1200, data: d => { crew()(d); gone(NOW - 100 * MIN)(d) }, act: async p => { await show(root + '\\clients')(p); await p.locator('#in .boss').waitFor(); await inIt_('No sessions here.')(p); await nothingNew(p) }},
  'page-empty': {both: true, width: 1200, act: async p => { await show(root + '\\school')(p); await inIt_('No sessions here yet.')(p); await pageIs(p, {parts: 'Sessions 0, Folders 0', name: 'school'}) }},
  'page-only-folders': {width: 1200, act: async p => { await show(root + '\\private')(p); await inIt_('No sessions here yet.')(p); await pageIs(p, {parts: 'Sessions 0, Folders 2', folders: 'holiday, notes'}) }},
  'page-only-sessions': {width: 1200, act: async p => { await show(notes)(p); await inIt_('Clean up the notes')(p); await pageIs(p, {parts: 'Sessions 1', name: 'notes'}) }},
  // A repository is one folder, with the sessions deeper in it, which say where they are. A coordinator there has a folder of its own.
  'page-repository': {both: true, width: 1200, act: async p => { await show(shop)(p); await says(p, '#in', 'Update the packages', 'a-folder-with-a-name-that-is-really-too-long'); await pageIs(p, {parts: 'Sessions 4', way: 'desktop / work / clients'}) }},
  'page-repository-coordinator': {width: 1200, data: d => { d.state.sessions.push(session('n0', 'Lead the packages', 'idle', 3, {folder: shop + '\\packages', role: 'coordinator'})) }, act: async p => { await show(shop)(p); await pageIs(p, {parts: 'Sessions 3, Folders 1', folders: '*packages !1'}) }},
  'page-looking': {width: 1200, data: d => { d.state.sessions = d.state.sessions.filter(s => s.folder !== shop) }, act: async p => { await p.evaluate(() => { const real = fetch; window.fetch = (url, o) => /\/folders|\/dirs|\/look/.test(url) ? new Promise(() => {}) : real(url, o) }); await show(root + '\\clients\\bakery')(p); await inIt_('Looking…')(p) }},
  'page-problem': {width: 1200, data: d => { d.inIt = {...inIt}; delete d.inIt[root + '\\clients\\bakery'] }, act: async p => { await show(root + '\\clients\\bakery')(p); await inIt_('cannot be read')(p) }},
  'page-not-found': {both: true, width: 1200, data: d => { Object.assign(d.state.computers[0], {linked: [root, shop, notes], missing: [shop]}) }, act: async p => { await show(shop)(p); await inIt_('Not found on desktop')(p); await nothingNew(p); if (await p.locator('#sub .head .chat').count()) throw new Error('a coordinator can begin where nothing is'); await p.getByRole('button', {name: 'Up to clients'}).click(); await inIt_('not found')(p); await show(shop)(p); await calm(p) }},
  // An address from before a folder went by its computer, and what a browser kept then.
  'folder-old-address': {at: 'l/' + encodeURIComponent(shop), width: 1200, data: twice, act: async p => { await inIt_('Write a file')(p); await opens(p, shop); const id = await p.evaluate(() => whereIn(at).id); if (id !== 'c1') throw new Error('it opens the folder on ' + id) }},
  'folder-old-last': {width: 1200, act: async p => { await p.evaluate(path => { keep('at', 'l/' + encodeURIComponent(path)); history.replaceState(null, '') }, notes); await p.reload(); await p.locator('#list .fo').first().waitFor(); await calm(p); await opens(p, notes); if (await p.evaluate(() => JSON.parse(localStorage.getItem('at'))) !== addr('l', notes)) throw new Error('the old one stays on the device') }},
  'folder-computer-gone': {at: addr('l', shop, 'gone'), width: 1200, act: inIt_('This is not in the list any more.')},
  // A second computer comes and goes: its name and that of the first come and go at once, and what is open stays.
  'folder-computer-comes': {at: 's/s2', width: 1200, data: d => { twice(d); d.state.computers.pop(); d.state.sessions = d.state.sessions.filter(s => s.computer === 'c1') }, act: async p => {
    const wide = p.viewportSize().width > 700, is = async (names, when) => {
      const now = await p.evaluate(() => [/desktop/.test($('list').textContent + $('sub').textContent), /laptop/.test($('list').textContent + $('sub').textContent), whereIn(at).id, whereIn(at).path, view].join('|'));
      if (now !== [names, names, 'c1', shop, 's/s2'].join('|')) throw new Error(`${when}: ${now}`);
    };
    await is(false, 'one computer'); await p.evaluate(c => { const s = structuredClone(state); s.computers.push(c); on.state(s) }, {id: 'c2', name: 'laptop', online: true, folders: ['/home/me'], linked: ['/home/me'], rights: [{path: '/home/me', root: true}], accounts: [], seat: {}});
    await is(true, 'with a second one'); await p.evaluate(() => { const s = structuredClone(state); s.computers.pop(); on.state(s) }); await is(false, 'without it'); if (wide) await inIt_('Write a file')(p);
  }},
  // What Workmate keeps of a folder goes by its name, so it is the same for both.
  'folder-rules-twice': {at: at(shop), data: twice, act: p => p.getByText('are the same as for this folder on laptop.').waitFor()},
  // It goes away and comes back while the page is open.
  'away-live': {width: 1200, at: 's/s2', act: async p => {
    const now = (online, seen) => p.evaluate(x => { const s = structuredClone(state); Object.assign(s.computers[0], x); on.state(s) }, {online, seen}), note = p.locator('#head .awaynote');
    await now(false, NOW - MIN); await note.getByText('how it was at 11:59').waitFor(); await now(true, 0); await note.waitFor({state: 'detached'}); await now(false, NOW); await note.getByText('how it was at 12:00').waitFor();
  }},
  // The page stays open past midnight without other news: then the time gets its date.
  'away-midnight': {width: 1200, at: 's/s2', data: gone(NOW - 100 * MIN), act: async p => {
    await says(p, 'main', 'You see how it was at 10:20.'); await p.clock.setFixedTime(NOW + 13 * 60 * MIN);
    await p.locator('#head').getByText('how it was on 14 Jan, 10:20').waitFor(); await show(shop)(p); await says(p, '#in', 'You see how it was on 14 Jan, 10:20.', 'as it was on 14 Jan, 10:20');
  }},
  'away-midnight-list': {width: 1200, data: gone(NOW - 100 * MIN), act: async p => { await show(shop)(p); await says(p, '#in', 'as it was at 10:20'); await p.clock.setFixedTime(NOW + 13 * 60 * MIN); await p.locator('#in').getByText('as it was on 14 Jan, 10:20').first().waitFor() }},
  'away-session': {both: true, at: 's/s2', width: 1200, data: gone(NOW - 100 * MIN), act: p => says(p, 'main', 'desktop is not reachable. You see how it was at 10:20.')},
  'away-session-busy': {both: true, at: 's/s3', width: 1200, data: gone(NOW - 25 * 60 * MIN), act: p => says(p, 'main', 'not reachable', 'You see how it was on 13 Jan, 11:00.', 'Not reachable', 'Goes on when desktop is back')},
  'away-session-unknown': {at: 's/s2', data: gone(), act: p => says(p, 'main', 'desktop is not reachable. You see how it was when it was last there.')},
  'away-session-long': {at: 's/s1', data: d => { gone(NOW - 100 * MIN)(d); d.state.computers[0].name = 'a-computer-with-a-name-that-is-really-too-long-for-a-phone' }},
  'away-threads': {both: true, at: 's/s0', width: 1600, data: d => { crew()(d); gone(NOW - 100 * MIN)(d) }, talk: crewTalk, act: async p => { if (p.viewportSize().width < 700) await p.getByRole('button', {name: /^Who works/}).click(); await says(p, '#crew', 'as it was at 10:20', 'desktop is not reachable, last seen 10:20') }},
  'away-new': {at: 'new', data: gone(NOW - 100 * MIN), act: p => says(p, 'main', 'desktop is not reachable, last seen 10:20.', 'laptop is not reachable, last seen 10:20.', 'Check that the computer is on, has a connection and runs Workmate.')},
  'away-rules': {at: at(shop), data: gone(NOW - 100 * MIN), act: p => says(p, 'main', 'desktop is not reachable, last seen 10:20. Its settings show when it is back.')},
  'away-coordinator': {at: addr('c', shop), data: gone(NOW - 100 * MIN), act: p => says(p, 'main', 'desktop is not reachable, last seen 10:20. A coordinator can begin when it is back.')},
  'away-update': {data: d => { updating('gathering', {away: true, choose: true, steps: longWork})(d); gone(NOW - 100 * MIN)(d) }, act: upd('desktop is not reachable', 'Last seen 10:20. The update goes on when desktop is back.', [/Wait on/])},
  // Folded, each by itself. What waits for a human shows on both strips, and
  // the choice is there again after a reload.
  'bars-folded': {both: true, on: 'window', at: 's/s2', width: 1200, talk: [['user', {text: 'Make a file'}], ['text', {text: 'It is there.'}], ['done', {ms: 900}]], act: async p => {
    await p.keyboard.press('Alt+1'); await p.getByRole('button', {name: 'Fold the sessions'}).click();
    const folded = () => p.locator('#side.thin, #sub.thin').count();
    if (await folded() !== 2) throw new Error('not folded');
    if (!await p.locator('#spine').evaluate(e => e === document.activeElement)) throw new Error('the focus is lost by folding');
    await p.reload(); await p.locator('#log .u').first().waitFor(); if (await folded() !== 2) throw new Error('unfolded after a reload');
    await p.getByRole('button', {name: /^clients, 2 waiting for human$/}).waitFor(); await p.getByRole('button', {name: /^Unfold the sessions: webshop, 2 waiting/}).waitFor();
  }},
  'bars-folders-only': {on: 'window', at: 's/s2', width: 1200, act: p => p.keyboard.press('Alt+2')},
  'bars-sessions-only': {on: 'window', at: 's/s2', width: 1200, data: d => { d.state.devices.push({id: 'p2', name: 'tablet', owner: 'me@example.com', waiting: true}) }, act: p => p.getByRole('button', {name: 'Fold the folders'}).click()},
  'bars-1024': {on: 'window', at: 's/s1', width: 1024, act: async p => {
    const w = (await p.locator('main').boundingBox()).width; if (w < 600 || !await p.locator('#side.thin').count()) throw new Error(`the conversation has ${w} px`);
  }},
  // A narrow window has room for one, and forgets nothing of the wide one.
  'bars-narrow-folders': {on: 'window', at: 's/s1', act: async p => {
    if (!await p.locator('#side.thin').count() || await p.locator('#sub.thin').count()) throw new Error('not one of the two');
    await p.keyboard.press('Alt+1'); if (await p.locator('#side.thin').count() || !await p.locator('#sub.thin').count()) throw new Error('both are open');
    await p.setViewportSize({width: 1200, height: 780}); await p.waitForFunction(() => !document.querySelector('#side.thin, #sub.thin')); await p.setViewportSize({width: 1000, height: 780}); await p.locator('#sub.thin').waitFor();
  }},
  // The second sidebar goes along with the conversation. News leaves the focus,
  // the place in the list and what is unfolded as they were.
  'bars-live': {width: 1200, at: 's/s2', data: d => { for (let i = 0; i < 30; i++) d.state.sessions.push(session('x' + i, 'Another session ' + i, 'idle', 500 + i)) }, act: async p => {
    if (await p.locator('#side').isHidden()) { await p.getByRole('button', {name: 'Back to the list'}).click(); await folder('webshop')(p) }
    const wrong = await p.evaluate(async () => {
      const bad = [], box = $('in'), one = box.querySelector('[data-k=x20]'), at = () => one.getBoundingClientRect().top;
      one.focus(); one.scrollIntoView({block: 'center'}); const was = at();
      on.session({...state.sessions.find(s => s.id === 'x3'), title: 'With another title'}); on.state(structuredClone(state)); await new Promise(r => setTimeout(r, 50));
      if (document.activeElement !== one) bad.push('news takes the focus'); if (Math.abs(at() - was) > 1) bad.push('news moves the list by ' + (at() - was));
      on.session({...state.sessions.find(s => s.id === 'x20'), title: 'The one with the focus'});
      if (document.activeElement.dataset.k !== 'x20') bad.push('news of the row itself takes the focus');
      return bad;
    });
    if (wrong.length) throw new Error(wrong.join('; '));
  }},
  'bars-follow': {on: 'window', at: 's/s2', width: 1200, act: async p => {
    const title = t => p.locator('#sub h2', {hasText: t}).waitFor();
    await title('webshop'); await p.evaluate(() => go('s/s5')); await title('notes');
    await p.locator('#list .fo.in', {hasText: 'private'}).waitFor();
    await folder('webshop')(p); await title('webshop'); await p.locator('.head h2', {hasText: 'Clean up the notes'}).waitFor(); // looking elsewhere leaves the conversation
  }},
  // The way back on a phone: from a session to its folder, and then to the list.
  'bars-phone-back': {on: 'phone', act: async p => {
    const shows = async id => { for (const x of ['side', 'sub', 'main']) if (await p.locator('#' + x).isVisible() !== (x === id)) throw new Error(`${x} instead of ${id}`) };
    await shows('side'); await folder('webshop')(p); await shows('sub'); await p.locator('#in .row', {hasText: 'hello.txt'}).click(); await p.locator('#log .u').first().waitFor(); await shows('main');
    await p.goBack(); await shows('sub'); await p.goBack(); await p.goBack(); await shows('side'); for (const _ of [1, 2, 3]) await p.goForward(); await p.locator('#log .u').first().waitFor();
    await p.getByRole('button', {name: 'Back to the list'}).click(); await shows('sub');
    for (const x of ['clients', 'work', 'desktop']) { await p.getByRole('button', {name: 'Up to ' + x}).click(); await p.locator('#sub h2', {hasText: x}).waitFor() } await p.getByRole('button', {name: 'Back to the list'}).click(); await shows('side');
  }},
  // A folder with a coordinator opens that from the list, so back goes to the list.
  'bars-phone-back-coordinator': {on: 'phone', data: crew('s1'), talk: crewTalk, act: async p => {
    await opensCoordinator(p); await p.locator('#log .u').first().waitFor(); await p.getByRole('button', {name: 'Back to the list'}).click(); if (!await p.locator('#side').isVisible()) throw new Error('back does not go to the list');
  }},
  // The list and a folder are pages on a phone: back from what is in them they are where they were left.
  'bars-phone-places': {on: 'phone', data: d => { d.inIt = {...inIt, [root]: [...Array(40)].map((_, i) => 'project-' + (i + 1))}; d.state.sessions.push(...[...Array(30)].map((_, i) => session('m' + i, `Task ${i} of many`, 'idle', 400 + i, {folder: root + '\\project-30'}))) }, act: async p => {
    const at = q => p.evaluate(q => document.querySelector(q).scrollTop, q), near = async (q, want, what) => { const now = await at(q); if (!want || Math.abs(now - want) > 2) throw new Error(`${what} is at ${now}, not ${want}`) };
    await row(p, 'project-30').scrollIntoViewIfNeeded(); const list = await at('#list'); await row(p, 'project-30').click(); const task = p.locator('#in .row', {hasText: 'Task 25 of'}); await task.scrollIntoViewIfNeeded(); const inn = await at('#in');
    await task.click(); await p.locator('#log .u').first().waitFor(); await p.getByRole('button', {name: 'Back to the list'}).click(); await task.waitFor(); await near('#in', inn, 'the folder, by the button');
    await p.goBack(); await p.locator('#log .u').first().waitFor(); await p.goBack(); await task.waitFor(); await near('#in', inn, 'the folder, by going back'); await p.goBack(); await row(p, 'project-30').waitFor(); await near('#list', list, 'the list');
    await row(p, 'project-30').click(); await task.waitFor(); if (await at('#in')) throw new Error('from the list a folder does not begin at its top');
  }},
  // Back between two folders beside one conversation. The address says nothing of it.
  'bars-back': {on: 'window', at: 's/s2', width: 1200, act: async p => {
    const title = t => p.locator('#sub h2', {hasText: t}).waitFor(), talk = p.locator('main .head h2', {hasText: 'Write a file'}); await title('webshop'); await p.getByLabel('Message').fill('half a sentence');
    await around('private')(p); await title('private'); await down(p, 'notes').click(); await title('notes'); await p.goBack(); await title('private'); await p.goBack(); await title('webshop'); await p.goForward(); await p.goForward(); await title('notes');
    await goes(p, 's/s2', 'back and forward'); if (!await talk.count() || await p.getByLabel('Message').inputValue() !== 'half a sentence') throw new Error('the conversation or what was typed is gone');
    await p.locator('#in .row', {hasText: 'Clean up the notes'}).click(); await p.locator('main .head h2', {hasText: 'Clean up the notes'}).waitFor(); await p.goBack(); await talk.waitFor(); await title('notes'); await p.goBack(); await title('private');
    await p.reload(); await title('private'); await talk.waitFor(); await p.goBack(); await title('webshop');
  }},
  'bars-keys': {on: 'window', at: 's/s2', width: 1200, act: async p => {
    const now = () => p.evaluate(() => document.activeElement.closest('nav')?.id + ' ' + document.activeElement.innerText.split('\n')[0]);
    await p.locator('#list .fo', {hasText: 'clients'}).focus(); await p.keyboard.press('ArrowRight'); if (!/^sub Write a file/.test(await now())) throw new Error('right goes to ' + await now());
    await p.keyboard.press('ArrowDown'); await p.keyboard.press('ArrowUp'); await p.keyboard.press('ArrowLeft'); if (!/^side/.test(await now())) throw new Error('left goes to ' + await now());
  }},
  // Folding with the keys leaves the focus where it can be seen.
  'bars-keys-fold': {on: 'window', at: 's/s2', width: 1200, act: async p => {
    const is = async (want, when) => { const now = await p.evaluate(() => { const e = document.activeElement; return e.checkVisibility() && e !== document.body ? e.id || e.getAttribute('aria-label') : 'nothing' }); if (now !== want) throw new Error(`${when}: the focus is on ${now}, not on ${want}`) };
    await p.locator('#in .row').first().focus(); await p.keyboard.press('Alt+2'); await is('spine', 'folding the sessions'); await p.keyboard.press('Alt+2'); await is('Fold the sessions', 'unfolding them');
    await p.locator('#list .fo').first().focus(); await p.keyboard.press('Alt+1'); await is('desktop, this computer', 'folding the folders, on the mark of the same one'); await p.keyboard.press('Alt+1');
    await p.setViewportSize({width: 1000, height: 950}); await p.locator('#side.thin').waitFor();
    await p.locator('#in .row').first().focus(); await p.keyboard.press('Alt+1'); await is('spine', 'opening the folders in a narrow window');
  }},
  // Two folders with the same name look the same, and each button opens its own.
  'bars-same-name': {on: 'window', width: 1200, data: d => { d.inIt = {...inIt, [root]: ['a', 'b'], [root + '\\a']: ['web'], [root + '\\b']: ['web'], [root + '\\a\\web']: [], [root + '\\b\\web']: []} }, act: async p => {
    for (const [name, page] of [['Settings of web', 'f'], ['Coordinator of web', 'c'], ['New session in web', 'new']]) {
      for (const x of ['a', 'b', 'a']) { await p.evaluate(path => choose(inFolder('c1', path)), `${root}\\${x}\\web`); await inIt_('No sessions here')(p); }
      await p.getByRole('button', {name, exact: true}).click(); await goes(p, addr(page, root + '\\a\\web'), name);
    }
  }},
  // So it is with a coordinator that took the place of another one.
  'bars-next-coordinator': {on: 'window', width: 1200, data: d => { crew('none')(d); d.state.sessions.push({...d.state.sessions.at(-1), id: 'next', archived: true}) }, act: async p => {
    const next = () => p.evaluate(() => { const s = structuredClone(state); for (const x of s.sessions) if (x.id === 's0' || x.id === 'next') x.archived = x.id === 's0'; on.state(s) });
    await p.evaluate(path => choose(inFolder('c1', path)), root + '\\clients'); await p.locator('#in .boss').waitFor(); await next();
    await p.locator('#in .boss').click(); await goes(p, 's/next', 'the box');
    await p.waitForFunction(() => !state.sessions.find(s => s.id === 's0').archived); // the live connection began anew, with what it had
    await p.evaluate(() => go('')); await next(); await opensCoordinator(p); await goes(p, 's/next', 'the folder');
  }},
  'bars-two-coordinators': {on: 'phone', data: d => { crew('none')(d); d.state.sessions.push(session('n0', 'Coordinator of notes', 'idle', 3, {folder: notes, role: 'coordinator'})) }, act: async p => {
    for (const path of [root + '\\clients', notes]) { await p.evaluate(path => go(inFolder('c1', path)), path); await p.locator('#in .boss').waitFor() }
    await p.locator('#in .boss').click(); await goes(p, 's/n0', 'the box');
  }},
  // A phone that turns, or a window that gets wide, on the way back from a session.
  'bars-phone-wide': {on: 'phone', act: async p => {
    await folder('webshop')(p); await p.locator('#in .row', {hasText: 'hello.txt'}).click(); await p.locator('#log .u').first().waitFor();
    await p.setViewportSize({width: 900, height: 700}); await p.locator('#sub').waitFor(); await p.goBack();
    await p.getByText('Choose a session, or start a new one.').waitFor(); await goes(p, '', 'back');
    if (await p.locator('#log').count() || !await p.locator('#sub h2', {hasText: 'webshop'}).isVisible()) throw new Error('the session stays, or its folder does not');
  }},
  // Many sessions and folders: drawing the lists has to stay unnoticed.
  'bars-many': {width: 1200, data: d => {
    const names = [...Array(40)].map((_, i) => 'project-' + String(i + 1).padStart(2, '0')); d.inIt = {...inIt, [root]: names}; const [one, two] = d.state.computers; Object.assign(two, {...one, id: 'c2', name: 'laptop'}); delete two.seen; d.state.computers.push({...clone(two), id: 'c3', name: 'attic', online: false, seen: NOW - MIN, rights: null, linked: one.folders, folders: []}); d.state.sessions = [...Array(300)].map((_, i) => session('n' + i, `Session ${i} of many`, ['idle', 'running', 'asking', 'idle', 'idle'][i % 5], i * 9, {computer: 'c' + (i % 3 + 1), folder: root + '\\' + names[i % 40] + (i % 7 ? '' : '\\a\\b\\c'), ...(i % 6 ? {} : {archived: true}), ...(i > 260 && {parent: 'n1'})}));
    for (const s of d.state.sessions) s.now = doing(5, 'Bash', 'Run the tests', 5, ...[...Array(20)].map((_, i) => sub('h' + i, `Subagent ${i}`, i % 3 ? 'done' : 'running', 5, 9, 'It is done')));
    Object.assign(d.state.sessions[1], {role: 'coordinator'});
  }, act: async p => {
    await p.locator('#list .fo').nth(30).waitFor();
    const ms = await p.evaluate(() => { const all = [...Array(20)].map(() => { const a = performance.now(); drawList(); document.body.offsetHeight; return performance.now() - a }).sort((a, b) => a - b); return all[10] });
    console.log(`300 sessions in 40 folders on three computers: the lists are drawn in ${ms.toFixed(1)} ms`); if (ms > 50) throw new Error('drawing the lists takes ' + ms + ' ms');
    // The same with the column of who works: 60 rows of which one changes each time.
    await p.evaluate(() => go(PHONE.matches ? 't/n1' : 's/n1')); await p.locator('#crew .job').nth(20).waitFor();
    const more = await p.evaluate(() => { const all = [...Array(20)].map((_, i) => { const s = state.sessions.find(s => s.id === 'n1'), a = performance.now(); s.now = {...s.now, text: 'step ' + i}; drawList(); drawHead(); document.body.offsetHeight; return performance.now() - a }).sort((a, b) => a - b); return all[10] });
    console.log(`the same with who works: ${more.toFixed(1)} ms`); if (more > 50) throw new Error('drawing who works takes ' + more + ' ms');
    await p.evaluate(() => { go(''); $('list').scrollTop = 0 }); await p.locator('#list .fo').nth(30).waitFor();
  }},
  'folder-not-found': {at: at(shop), data: d => { Object.assign(d.state.computers[0], {linked: [root, shop, notes], missing: [shop]}) }, act: p => p.locator('.pg').getByText('Not found on desktop').waitFor()},
  'session-put-away-unlinked': {at: 's/s2', data: unlinked, act: async p => { await press('Diagnostics, archive or delete')(p); await p.getByText('is not linked on desktop any more').waitFor() }},
  'first-folder': {on: 'window', data: d => { d.app.folders = []; d.state.sessions = []; d.state.computers[0].folders = d.state.computers[0].rights = [] }},
  'list-waiting-device': {width: 1200, data: d => { d.state.devices.push({id: 'p2', name: 'tablet', owner: 'me@example.com', waiting: true}) }},
  'list-this-device-waits': {on: 'phone', data: d => { d.me.waiting = true }},
  'session': {at: 's/s2'},
  'session-first-fails': {at: 's/s2', data: d => { d.fails = 2 }, act: async p => { await p.getByText('Now run the tests as well').waitFor(); if (await p.getByText('cannot be read').count()) throw new Error('it still says that something is wrong') }},
  // As long as it fails the page says so, and asks less and less often.
  'session-first-keeps-failing': {at: '', both: true, data: d => { d.fails = 99 }, act: async p => {
    await p.evaluate(() => go('s/s2')); await says(p, '#log', 'The conversation cannot be read now: The server starts. It is tried again by itself.'); await p.waitForTimeout(6500);
    await says(p, '#log', 'The conversation cannot be read now: The server starts.'); const n = await p.evaluate(() => failed.length); if (n < 2 || n > 3) throw new Error(`it asked ${n} times in 6.5 seconds`);
    await p.evaluate(() => go('s/s3')); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor(); if (await p.locator('#log [role=status]').count() > 1) throw new Error('it says it twice');
  }},
  'session-first-refused': {at: '', data: d => { d.fails = 99; d.fault = 404 }, act: async p => {
    await p.evaluate(() => go('s/s2')); await says(p, '#log', 'The conversation cannot be read: no such session.'); await p.waitForTimeout(1500); const n = await p.evaluate(() => failed.length); if (n !== 1) throw new Error(`it asked ${n} times`);
    if ((await p.locator('#log').innerText()).includes('again')) throw new Error('it says that it tries again');
  }},
  'session-where': {at: 's/s1', act: p => p.locator('#head details').evaluate(d => { d.open = true })},
  'session-focus': {at: 's/s3', talk: busy, act: focus},
  'session-focus-asks': {at: 's/s1', talk: asks(), act: focus},
  // A question in a session that another one leads waits a limited time.
  'led-asks': {at: 's/s1', both: true, data: d => { crew('s1', 's3')(d); Object.assign(d.state.sessions[0], {prs: [], until: {q2: NOW + 10 * MIN}}) }, talk: asks({tool: 'Bash', text: 'git push --force origin order-button', detail: 'git push --force origin order-button', why: "This deletes or moves something that is not surely the session's own"}), act: stayed},
  'led-asks-long': {at: 's/s1', both: true, data: d => { crew('s1')(d); Object.assign(d.state.sessions[0], {prs: [], until: {q8: NOW + 3 * MIN, q9: NOW + 10 * MIN}, now: doing(12, '', '', 0, step({...helpers[1], id: 'b2', name: long}, 'Bash', 'npm test', 9, 'asking'))}) },
    talk: [...steady(0), ['tool', {id: 'b2', tool: 'Agent', text: long}], ['ask', {id: 'q8', parent: 'b2', tool: 'Bash', text: long, detail: `npm run ${long} `.repeat(6), why: long + ', and ' + long}], ['ask', {id: 'q9', tool: 'Desk', text: 'Photo editor with a really long name', keep: 'session', detail: 'Look at the picture of the order button'}], ['ask', {id: 'q7', tool: 'Write', text: 'cart.css', detail: 'cart.css'}]], act: async p => {
      await says(p, '#log', 'Without an answer this is left out at 12:03.', 'Without an answer this is left out at 12:10.');
      if (await p.locator('#log .ask', {hasText: 'May I use Write?'}).getByText('Without an answer').isVisible()) throw new Error('a question without a time says one');
      // What somebody fills in stays when the time moves.
      const hours = p.getByRole('spinbutton'); await hours.fill('7'); await p.evaluate(MIN => on.session({...rowOf('s1'), until: {q8: rowOf('s1').until.q8, q9: rowOf('s1').until.q9 + 2 * MIN}}), MIN);
      await says(p, '#log', 'Without an answer this is left out at 12:12.'); if (await hours.inputValue() !== '7' || !await hours.evaluate(e => e === document.activeElement)) throw new Error('the hours went when the time moved');
      await showsAsk(p);
    }},
  // What nobody answered is never folded away with the other steps.
  'led-left-out': {at: 's/s1', both: true, data: d => { crew('s1', 's3')(d); Object.assign(d.state.sessions[0], {title: 'Make the order button larger', state: 'idle', prs: [], leftOut: 4}); d.page = 60 },
    talk: [['user', {text: 'Make the order button larger'}], ...tool('l1', 'Edit', 'cart.css', true), ...tool('l2', 'Bash', 'npm test', true),
      ...unanswered('q1', {tool: 'Bash', text: 'git push --force origin order-button', why: "This deletes or moves something that is not surely the session's own"}), ...tool('l3', 'Read', 'cart.css', true), ...unanswered('q2', {tool: 'Bash', text: 'git push --force origin order-button'}, 0),
      ...tool('l4', 'Bash', 'git switch -c order-button-2', true), ...unanswered('q3', {tool: 'Run', computer: 'c2', text: long}), ['tool', {id: 'b1', tool: 'Agent', text: helpers[0].name}], ...unanswered('q4', {tool: 'mcp__tickets__close_ticket', text: 'order button', parent: 'b1'}), ['result', {id: 'b1', ok: true, text: 'ok'}], ...unanswered('q5', {tool: 'Write', text: 'notes.md'}),
      ['text', {text: 'The button is larger and the tests pass. I left out a few steps, because nobody answered. The work is in a new branch.'}], ['done', {ms: 754000}]], act: async p => {
      await says(p, '#log', 'Left out Bash: git push --force origin order-button Nobody answered in 10 minutes', 'Left out Bash: git push --force origin order-button Refused at once, because nobody answered before', 'Left out laptop: Run: ' + long, 'Left out close ticket: order button Nobody answered', 'Left out Write: notes.md');
      if (await p.locator('#log .left').count() !== 5) throw new Error('not each step that was left out has a line');
      // A yes in the window of the computer can come after it, and then it did run.
      await p.evaluate(() => on.steps({session: 's1', events: [{seq: ses.last + 1, at: Date.now(), kind: 'answer', id: 'q5', ok: true, by: 'desktop', src: 'a', n: 1}]}));
      if (await p.locator('#log .left').count() !== 4) throw new Error('what ran after all still stands as left out');
      await p.locator('#log .left').first().locator('button').click(); await says(p, '#log', 'Why it asked: This deletes'); await p.locator('#log .left').first().locator('button').click();
      await p.locator('#log').evaluate(e => { e.scrollTop = 0 });
    }},
  'led-left-out-list': {at: 's/s0', both: true, width: 1440, data: d => { crew('s1', 's2', 's3', 's4')(d); const [a, b, c, e] = d.state.sessions; a.until = {q2: NOW + 10 * MIN}; a.leftOut = 1; b.leftOut = 2; c.leftOut = 12; Object.assign(c, {now: doing(12, 'Bash', 'npm test', 14)}); e.leftOut = 0 }, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
    await says(p, '#crew', '1 left out', '2 left out', '12 left out'); const n = await p.locator('#crew .job', {hasText: 'left out'}).count(); if (n !== 3) throw new Error(`${n} rows say that something was left out`);
  }},
  'session-focus-unfolded': {at: 's/s3', talk: busy, act: async p => { await focus(p); await p.locator('.run button').last().click() }},
  // A finished turn on a wide screen, with remarks between the steps.
  'session-wide': {at: 's/s2', on: 'window', width: 1700, talk: [...talk.slice(0, -1), ['user', {text: 'yes'}], ['text', {text: 'I put your answer in the ticket, and read how it goes on.'}],
    ['tool', {id: 'v1', tool: 'Bash', text: 'cd /work/webshop; grep -rniE "approved" $(git ls-files) | head', detail: 'command: cd /work/webshop; grep -rniE "approved" $(git ls-files) | head\ndescription: Look for the approval in the files'}], ['result', {id: 'v1', ok: true, text: 'ok'}],
    ['text', {text: 'It is not in the ticket. I look for the cause first.'}], ...tool('v2', 'Read', 'ticket.md', true), ...tool('v3', 'mcp__workmate__read_note', '', true), ...tool('v4', 'Bash', 'false', false),
    ['text', {text: words.split('\n').slice(0, 14).join('\n')}], ['done', {ms: 58000}]]},
  // What comes in while focus is on: an open question shows, an answered one
  // folds, an unfolded run stays so, and /focus again brings every step back.
  'session-focus-live': {at: 's/s1', talk: busy, act: async p => {
    await focus(p);
    const wrong = await p.evaluate(() => {
      const bad = [], must = (ok, what) => ok || bad.push(what), log = $('log'), runs = () => [...log.querySelectorAll('.run')], last = () => runs().at(-1).textContent;
      const come = (...events) => add(events.map(([kind, more]) => ({seq: ses.last + 1, kind, ...more})).map((e, i) => ({...e, seq: e.seq + i})));
      const n = runs().length;
      come(['ask', {id: 'l1', tool: 'Bash', text: 'npm test'}]);
      must(log.querySelector('.ask')?.checkVisibility(), 'an open question is hidden');
      come(['answer', {id: 'l1', ok: true, by: 'phone'}], ['result', {id: 'b5', ok: false, text: 'no'}], ['tool', {id: 'l2', tool: 'Read', text: 'cart.js'}]);
      must(runs().length === n + 1 && ses.tools.get('b5').checkVisibility() && /3 steps.*Ran 1 command, read 1 file, changed 1 file.*1 failed/.test(last()), 'an answered question does not fold: ' + last());
      must(!ses.asks.get('l1').checkVisibility(), 'an answered question still shows');
      runs().at(-1).firstChild.click();
      come(['tool', {id: 'l3', tool: 'Read', text: 'cart.css'}]);
      must(runs().at(-1).open && ses.tools.get('l3').checkVisibility(), 'an unfolded run folds by itself');
      come(['done', {text: 'something broke'}]);
      must(log.querySelector('.bad:not(.r)')?.checkVisibility(), 'an error is hidden');
      setFocus(false);
      must(!runs().length && [...log.children].every(e => e === ses.partial || e.checkVisibility()), 'not every step is back');
      setFocus(true);
      return bad;
    });
    if (wrong.length) throw new Error(wrong.join('; '));
  }},
  // A long turn: the bar says what it does now, for how long, and how long the
  // whole turn lasts. Under the folded line stand the last steps.
  'turn-long': {at: 's/s3', both: true, data: turning(72, 'Bash', 'Run the tests of the order button', 14), talk: steady(30, 14), act: async p => {
    await bar(p, 'Working | Bash: Run the tests of the order button | 14s | 1h 12m'); await shown(p, '30 steps', 'file-27.js', 'file-28.js', 'Run the tests of the order button');
    // Unfolded it shows all of them, and folded again only the last.
    await p.locator('.run button').last().click(); await p.locator('.ln:visible', {hasText: 'file-3.js'}).waitFor();
    await p.locator('.run button').last().click(); await shown(p, '30 steps', 'file-27.js', 'file-28.js', 'Run the tests of the order button');
  }},
  // An agent without a sign of life: in the row, in the bar and among the threads, with the time.
  'turn-no-sign': {at: 's/s3', both: true, data: noSign(12), talk: steady(4, 700).slice(0, -1), act: p => bar(p, 'No sign | Wait for the agent, or stop it |  | 12m')},
  'turn-no-sign-long': {at: 's/s3', width: 1200, data: d => { noSign(1390)(d); d.state.sessions[2].title = long }, talk: steady(4, 700).slice(0, -1), act: p => bar(p, 'No sign | Wait for the agent, or stop it |  | 23h 10m')},
  'list-no-sign': {width: 1200, data: noSign(12), act: async p => {
    const is = await p.evaluate(() => group(state.sessions.find(s => s.id === 's3')) + ' ' + status(state.sessions.find(s => s.id === 's3')).textContent);
    if (is !== 'human no sign 12m') throw new Error('it is ' + is);
  }},
  'crew-no-sign': {at: 's/s0', width: 1600, data: d => { crew('s3')(d); noSign(12)(d) }},
  'turn-long-text': {at: 's/s3', data: turning(605, 'Bash', long + ' ' + long, 4005), talk: steady(4, 4005, long + ' ' + long), act: p => bar(p, 'Working | Bash: ' + long + ' ' + long + ' | 66m 45s | 10h 5m')},
  // The begin of the turn is far back, so the page does not have it.
  'turn-far-back': {at: 's/s3', page: 60, data: turning(72, 'Bash', 'Run the tests', 14), talk: steady(260, 14, 'Run the tests').toSpliced(-21, 0, ['text', {text: words + '\n\n' + words}]), act: async p => {
    if (await p.evaluate(() => ses.first < 3)) throw new Error('all of it is there');
    await bar(p, 'Working | Bash: Run the tests | 14s | 1h 12m'); await says(p, '#log', 'file-257.js', 'file-258.js');
  }},
  // A message in the middle of a turn does not begin the time anew, and takes no step away.
  'turn-message': {at: 's/s3', data: turning(72, 'Bash', 'Run the tests', 14), talk: [...steady(30, 14, 'Run the tests'), ['user', {text: 'Look at the smallest phone too', at: NOW}]], act: async p => {
    await bar(p, 'Working | Bash: Run the tests | 14s | 1h 12m'); await shown(p, '30 steps', 'file-27.js', 'file-28.js', 'Run the tests');
  }},
  // From nothing to the end, with one step, two, and two at the same time.
  'turn-grows': {at: 's/s3', data: turning(1, '', '', 0), talk: steady(0), act: async p => {
    const come = (now, ...events) => p.evaluate(([now, events]) => {
      add(events.map(([kind, more], i) => ({seq: ses.last + 1 + i, at: Date.now(), kind, ...more})));
      const s = state.sessions.find(s => s.id === 's3'); on.session({...s, ...now, now: {since: s.now.since, ...now.now}});
    }, [now, events]);
    const at = s => NOW - s * 1000, runs = (tool, text, s) => ({now: {tool, text, from: at(s)}}), begin = (id, text, s) => ['tool', {id, tool: 'Read', text, at: at(s)}], ends = id => ['result', {id, ok: true}];
    await bar(p, 'Working | Thinks |  | 1m'); await shown(p);
    await come(runs('Read', 'a.js', 9), begin('g1', 'a.js', 9)); await bar(p, 'Working | Read: a.js | 9s | 1m'); await shown(p, 'a.js');
    await come(runs('Read', 'b.js', 8), ends('g1'), begin('g2', 'b.js', 8)); await shown(p, 'a.js', 'b.js');
    await come({}, ends('g2')); await bar(p, 'Working | Thinks |  | 1m'); await shown(p, 'a.js', 'b.js');
    await come(runs('Read', 'd.js', 6), begin('g3', 'c.js', 7), begin('g4', 'd.js', 6)); await shown(p, '4 steps', 'b.js', 'c.js', 'd.js');
    await come(runs('Read', 'c.js', 7), ends('g4')); await shown(p, '4 steps', 'b.js', 'c.js', 'd.js');
    // A remark stays between them, as long as it is the last one.
    await come(runs('Read', 'e.js', 2), ends('g3'), ['text', {text: 'Only one is left.'}], begin('g5', 'e.js', 2)); await shown(p, '4 steps', 'c.js', 'd.js', 'e.js');
    await p.evaluate(() => partial('It is')); await bar(p, 'Working | Read: e.js | 2s | 1m');
    await come({}, ends('g5')); await bar(p, 'Working | Writes an answer |  | 1m');
    await come({state: 'idle', now: {ended: NOW}}, ['text', {text: 'It is done.'}], ['done', {ms: 60000}]); await shown(p, '5 steps'); await says(p, '.now:not(.below)', 'Ready', 'Your turn');
  }},
  // The next message is there, but its turn did not begin: that of before is over.
  'turn-begins': {at: 's/s3', data: d => { d.state.sessions[2].now = ended('All is well') }, talk: [...steady(4, 14), ['done', {ms: 9000}], ['user', {text: 'And now the next page'}]], act: async p => { await bar(p, 'Sent | Still has to begin |  | '); await shown(p, '4 steps') }},
  'turn-subagents': {at: 's/s3', data: d => { d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, talk: [...steady(0), ...helpers.map(x => ['tool', {id: x.id, tool: 'Agent', text: x.name}])], act: p => bar(p, 'Working | Waits for 2 subagents |  | 12m')},
  // Two subagents ask something at the same time: each question says which one, and so do the rows.
  'subagents-ask': {at: 's/s3', both: true, data: d => { crew('s3')(d); Object.assign(d.state.sessions[2], {state: 'asking', now: doing(12, '', '', 0, step(helpers[0], 'Bash', 'npm test', 65, 'asking'), step({...helpers[1], name: long}, 'mcp__workmate__propose_setup', '', 9, 'asking'), helpers[2])}) },
    talk: [...steady(0), ['tool', {id: 'b1', tool: 'Agent', text: helpers[0].name}], ['tool', {id: 'b2', tool: 'Agent', text: long}], ['ask', {id: 'q8', parent: 'b1', tool: 'Bash', text: 'npm test', detail: 'npm test'}], ['ask', {id: 'q9', parent: 'b2', tool: 'Write', text: 'cart.css', detail: 'cart.css', why: 'This computer is set to ask first'}]], act: async p => {
      await says(p, '#log', `The subagent “${helpers[0].name}” asks this.`, `The subagent “${long.slice(0, 79)}…” asks this.`, 'asks you Read the tests of the order button 4m Bash: npm test 1m 5s', 'Workmate: propose setup 9s');
      await p.locator('#log .ask').first().evaluate(e => e.scrollIntoView({block: 'start'}));
    }},
  // Hidden signs in the name of a subagent are shown, not followed, and a yes leaves the question with its other steps.
  'subagents-ask-hidden': {at: 's/s3', data: d => { Object.assign(d.state.sessions[2], {state: 'asking', now: doing(12, '', '', 0, step(helpers[0], 'Bash', 'npm test', 65, 'asking'))}) },
    talk: [...steady(0), ['tool', {id: 'b1', tool: 'Agent', text: 'Read \u202eeht\u200b tests'}], ['ask', {id: 'q8', parent: 'b1', tool: 'Bash', text: 'npm test', detail: 'npm test'}]], act: async p => {
      const t = await p.locator('.because').textContent(); if (t !== 'The subagent “Read U+202EehtU+200B tests” asks this.') throw new Error('the question says ' + t);
    }},
  // The page has only the last steps, so the name comes from the list of the server; and one that nobody knows.
  'subagents-ask-row': {at: 's/s0', width: 1440, data: d => { crew('s3')(d); Object.assign(d.state.sessions[2], {state: 'asking', now: doing(12, 'Read', 'cart.css', 80, step(helpers[0], 'Bash', 'npm test', 65, 'asking'))}); Object.assign(d.state.sessions.at(-1), {state: 'asking', now: doing(5, '', '', 0, step(helpers[1], 'Write', 'cart.css', 7, 'asking'))}) },
    talk: [...crewTalk, ['ask', {id: 'q8', parent: 'b2', tool: 'Write', text: 'cart.css', detail: 'cart.css'}], ['ask', {id: 'q9', parent: 'gone', tool: 'Bash', text: 'ls', detail: 'ls'}]], act: async p => {
      await says(p, '#log', `The subagent “${helpers[1].name}” asks this.`, 'A subagent asks this.');
      if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
      await says(p, '#crew', 'Waiting for you 1 Look at the slow start page asks you', 'asks you session · 1 subagent · Opus 5.6 · webshop 1m Bash: npm test', 'Subagents 1 asks you Try the button on a small screen 3m Write: cart.css 7s');
    }},
  // A supervisor that has nothing to do itself waits for its sessions.
  'waits-one': {at: 's/s0', both: true, on: 'window', width: 1440, data: waiting('s3'), talk: crewTalk, act: async p => {
    await bar(p, 'Waits for 1 session | Bash: Run the tests of the start page | 14s | 12m');
    await p.evaluate(() => { const s = state.sessions.find(s => s.id === 's3'); on.session({...s, state: 'idle', prs: []}); if (!document.querySelector('.now:not(.below)').textContent.startsWith('Ready') || !document.querySelector('#head .st.idle')) throw new Error('it still waits'); on.session(s) });
  }},
  'waits-one-phone': {at: 's/s0', both: true, on: 'phone', data: waiting('s3'), talk: crewTalk, act: p => bar(p, 'Waits for 1 session | Bash: Run the tests of the start page | 14s | 12m')},
  // What threads ask, in the conversation of their coordinator. First the seven scenes that were chosen.
  'below-one': {...below([['s3', pushes]]), act: async p => {
    await card(p).waitFor(); await wantsSay(p, '1 waits for you | Look at the slow start page | Answer'); await keysIn(card(p), 'Approve', 'Refuse');
    await saysBelow(p, 'Look at the slow start page', 'May I push this branch?', 'It sends the branch to GitHub.', '3 commits, 7 files', 'Without an answer this is left out at 12:10.');
    if (await p.locator('.now:not(.below)').isVisible()) throw new Error('two bars say that it waits'); if (!await asEnd(p)) throw new Error('the question is not in sight');
  }},
  'below-approved': {...below([['s3', pushes]]), act: async p => {
    await card(p).waitFor(); await rests(p); await taps(card(p), 'Approve'); await p.locator('#log .askq.over').waitFor();
    await sentAnswers(p, 's3 {"id":"w0","ok":true}'); await saysBelow(p, '✓ You approved · Push: faster-start · 12:00'); await keysIn(card(p)); await wantsSay(p, '');
    if (!await p.locator('.now:not(.below)').isVisible()) throw new Error('the bar did not come back');
  }},
  'below-many': {...below([['s3', pushes], ['s1', {tool: 'mcp__tickets__close_ticket', text: 'order button', detail: 'ticket: 12'}], ['s4', longAsk], ['s3', {tool: 'Desk', text: 'Photo editor', detail: 'Look at the picture of the order button', keep: 'session'}]]), act: async p => {
    await wantsSay(p, `4 wait for you | Look at the slow start page, ${long}, Update the packages | Answer`); await opensTray(p); const row = n => tray(p).locator('.w').nth(n);
    await keysIn(row(0), 'Approve', 'Refuse'); await keysIn(row(3), 'Approve for 10 minutes', 'Refuse');
    const top = () => row(1).evaluate(e => e.offsetTop), was = await top(), high = await tray(p).evaluate(e => e.offsetHeight);
    await taps(row(0), 'Refuse'); await row(0).getByText('✕ You refused').waitFor(); if (await top() !== was) throw new Error('what stands under an answered one moved up'); await wantsSay(p, `3 wait for you | ${long}, Update the packages, Look at the slow start page | Fold`);
    await asksNow(p, null); // the list as it is, without the one that was answered
    if (await tray(p).evaluate(e => e.offsetHeight) !== high) throw new Error('the tray got another height'); await row(2).scrollIntoViewIfNeeded();
    await rests(p); await row(3).scrollIntoViewIfNeeded(); await taps(row(3), 'Approve for 10 minutes'); await row(3).getByText('✓ You approved · Desk: Photo editor, 10 minutes').waitFor();
    await sentAnswers(p, 's3 {"id":"w0","ok":false}', 's3 {"id":"w3","ok":true,"minutes":10}'); await row(1).evaluate(e => e.scrollIntoView({block: 'start'}));
  }},
  'below-long': {...below([['s4', longAsk]], d => { d.state.sessions[3].title = long + ', and ' + long }), act: async p => { await keysIn(card(p), 'Approve', 'Refuse'); const pre = await card(p).locator('pre').evaluate(e => [e.offsetHeight, e.scrollHeight]); if (pre[0] > 200 || pre[1] <= pre[0]) throw new Error('the command does not scroll in its place: ' + pre) }},
  'below-deep': {...below([], d => { chain('running', 's3')(d) }), act: async p => {
    await p.locator('#log .u').first().waitFor(); await asksNow(p, [oneAsk('s3', pushes)]); await saysBelow(p, 'Lead the new checkout of the webshop', '›', 'Look at the slow start page');
    await rests(p); await taps(card(p), 'Approve'); await card(p).getByText('You approved').waitFor(); await sentAnswers(p, 's3 {"id":"n1","ok":true}');
    await asksNow(p, [oneAsk('s3', {...pushes, id: 'n2'})]); await card(p, 1).waitFor();
    await card(p, 1).getByRole('button', {name: /^Open the thread Look at/}).click(); await goes(p, 's/s3', 'the thread'); await p.goBack(); await card(p).waitFor();
  }},
  'below-ended': {...below([['s3', pushes], ['s1', longAsk]]), act: async p => {
    await card(p, 1).waitFor(); await asksNow(p, [oneAsk('s1', {...longAsk, id: 'w1'})], 's3', 'answer'); await says(p, '#log .askq.over', '○ Not open any more · Push: faster-start · 12:00');
    await p.evaluate(() => { window.refusesNow = 'this question is no longer open'; window.waitsNow = [] }); await rests(p); await taps(card(p, 1), 'Approve');
    await card(p, 1).getByText('Your answer was not used.').waitFor(); await p.locator('#note', {hasText: 'no longer open'}).waitFor(); await wantsSay(p, ''); await p.evaluate(() => note(''));
  }},
  'below-typing': {...below([], null, 'running'), talk: [...much, ...crewTalk], act: async p => {
    const box = p.getByRole('textbox', {name: 'Message'}); await box.fill('And can the start page also show the new'); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight * .7 }); await calm(p);
    const was = await placesOf(p); await asksNow(p, [oneAsk('s3', pushes)]); await wantsSay(p, '1 waits for you | Look at the slow start page | Answer'); await nothingMoved(p, was, 'A new question');
    if (!await p.locator('.now:not(.below)', {hasText: 'Working'}).isVisible()) throw new Error('it does not show that it works');
    // At the end too, as long as somebody types or has a button in sight. And what is being written stays.
    await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }); await calm(p); const end = await placesOf(p); await asksNow(p, [oneAsk('s3', pushes), oneAsk('s1', {...longAsk, id: 'n2'})]); await nothingMoved(p, end, 'A second one');
    await box.fill(''); await box.blur(); await p.evaluate(() => { on.delta({session: 's0', text: 'I look at the checks of the start page now, and then at those of the order button.'}) }); await calm(p); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }); await calm(p);
    const part = () => p.evaluate(() => Math.round(ses.partial.getBoundingClientRect().top)), at = await part(); await asksNow(p, [oneAsk('s3', pushes), oneAsk('s1', {...longAsk, id: 'n2'}), oneAsk('s4', {...pushes, id: 'n3'})]); if (await part() !== at) throw new Error('what is being written moved');
    const order = await p.evaluate(() => { add([{seq: ses.last + 1, kind: 'text', text: 'All checks are green.'}]); const l = [...$('log').children]; return [l.findIndex(e => e.textContent.includes('All checks are green')) < l.indexOf(document.querySelectorAll('.askq')[2]), ses.partial.nextElementSibling?.className || ''].join() }); if (order !== 'true,') throw new Error('the end of the conversation is not in order: ' + order);
    await box.fill('And can the start page also show the new'); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight * .7 });
  }},
  'below-here': {...below([['s3', {tool: 'Setup', text: 'webshop', detail: 'webshop: Sonnet 5.6, run commands: ask to yes', why: 'This gives an agent more rights.', here: true}]]), act: async (p, on) => {
    if (on === 'window') return keysIn(card(p), 'Approve', 'Refuse'); // that is the place for it
    await saysBelow(p, 'This gives more rights, so it can only be approved in the Workmate window on desktop.'); await keysIn(card(p), 'Refuse'); await rests(p); await taps(card(p), 'Refuse'); await card(p).getByText('You refused').waitFor(); await sentAnswers(p, 's3 {"id":"w0","ok":false}');
    await asksNow(p, [oneAsk('s3', {tool: 'Setup', text: 'webshop', detail: 'webshop: run commands: ask to yes', here: true})]); await keysIn(card(p, 1), 'Refuse');
  }},
  'below-browser': {...below([['s3', pushes]], d => { Object.assign(d.me, {mayApprove: false}) }), on: 'phone', act: async p => { await saysBelow(p, 'Answer this on a phone or in the Workmate window of that computer.'); await keysIn(card(p)); await opensTray(p); await keysIn(tray(p)) }},
  'below-held': {...below([['s1', pushes]], using('live', {now: 'open the list of customers'})), on: 'window', act: async p => { await saysBelow(p, 'A session uses the mouse on this computer now', 'Approve it on your phone.'); await keysIn(card(p), 'Refuse'); await opensTray(p); await keysIn(tray(p), 'Refuse') }},
  'below-far': {...below([['s3', {tool: 'Read', text: 'invoices/2024', detail: 'invoices/2024', computer: 'c2', why: 'The old invoices are only there.'}]]), act: async (p, on) => {
    await saysBelow(p, 'May I read this on laptop?', on === 'window' ? 'Answer this on a phone, or in the Workmate window on laptop.' : 'The old invoices are only there.'); await keysIn(card(p), ...on === 'window' ? [] : ['Approve', 'Refuse']);
  }},
  // The window of another computer than the one where the session works: the app there would refuse the answer.
  'below-other-window': {...below([['s3', pushes]], d => { for (const s of d.state.sessions) s.computer = 'c2'; d.state.computers[1].online = true }), on: 'window', act: async p => {
    await saysBelow(p, 'Answer this on a phone, or in the Workmate window on laptop.'); await keysIn(card(p));
    await p.evaluate(() => go('s/s1')); await p.locator('main .head h2', {hasText: 'Make the order'}).waitFor(); await p.evaluate(() => add([{seq: ses.last + 1, kind: 'ask', id: 'o1', tool: 'Bash', text: 'npm test', detail: 'npm test'}]));
    await says(p, '#log .ask', 'Answer this on a phone, or in the Workmate window on laptop.'); if (await p.locator('#log .ask button').count()) throw new Error('the thread itself can be answered in the wrong window');
    await p.evaluate(() => go('s/s0')); await card(p).waitFor();
  }},
  'below-desk': {...below([], d => { using('review')(d) }), act: async p => {
    await saysBelow(p, 'Its desktop waits for you', 'DeskDive wants a click on desktop itself'); await keysIn(card(p), 'Open the thread'); await wantsSay(p, '1 waits for you | Look at the slow start page | Answer');
    await p.evaluate(() => on.desk({session: 's3', desk: {...state.desktops.s3, state: 'live'}})); await saysBelow(p, '○ Its desktop does not wait any more'); await wantsSay(p, '');
    await p.evaluate(() => on.desk({session: 's3', desk: {...state.desktops.s3, state: 'stuck'}})); await saysBelow(p, 'It does not get further'); if (await p.locator('#log .askq').count() !== 1) throw new Error('the old one still stands there');
  }},
  // A session on a local model: that it waits, and nothing else, here and in the column.
  'below-private': {...below([['s5', {tool: 'Bash', text: 'SECRET', detail: 'SECRET', why: 'SECRET'}]], d => { Object.assign(d.state.sessions[4], {parent: 's0', title: 'SECRET plum cart', now: doing(5, 'Bash', 'SECRET', 9), prs: [{...pr(31, 'review', 'SECRET pull request', 'failed'), repo: 'example/SECRET', runs: [{name: 'SECRET check', state: 'failed'}, {name: 'SECRET other', state: 'passed'}], more: 2}], tasks: [{text: 'SECRET', state: 'busy'}], leftOut: 1}) }), width: 1440,
    talk: [...crewTalk.slice(0, 3), ...crewTalk.slice(3, 5).map(([k, e]) => [k, {...e, id: 'p1', ...(e.ok && {text: 'Started as s5. You get a message when it is finished.'})}]), ['user', {from: 's5', by: 'Workmate', text: 'A session of yours is finished'}], ['text', {text: 'It goes on by itself.'}], ['done', {ms: 9000}]], act: async (p, on) => {
      await saysBelow(p, 'A session on a local model', 'Waits for you', 'What it asks shows only in the session itself.'); await keysIn(card(p), 'Open the session'); await wantsSay(p, '1 waits for you | A session on a local model | Answer'); await opensTray(p); await keysIn(tray(p), 'Open the session');
      const clean = async where => { const bad = await p.evaluate(() => { const all = ['main', '#threads'].map(q => document.querySelector(q)).filter(e => e.checkVisibility()); return all.map(e => e.outerHTML).join().match(/.{60}(SECRET|plum|own-model|12:10|left out at|#31|limit until|14:20).{20}/s)?.[0] || [...document.querySelectorAll('#log .th, #crew .pc')].filter(e => e.textContent.includes('A session on a local model')).map(e => e.outerHTML).join().match(/checks failed|data-since/)?.[0] }); if (bad) throw new Error(`${where} tells more of a private session: ${bad}`) };
      await clean('the page'); if (on === 'window') { await says(p, '#crew', 'A session on a local model', 'Waits for you'); if (!await p.locator('#log .th', {hasText: 'A session on a local model'}).count()) throw new Error('its card has no name') }
      await p.waitForTimeout(1100); await p.keyboard.press('Shift'); await p.waitForTimeout(1100); if (await p.evaluate(() => window.heres?.length)) throw new Error('its time is moved, but nobody sees what it asks');
      // While it works the bar says no more either. And an older server that tells too much changes nothing in the names.
      await p.evaluate(() => { window.waitsNow = []; on.session({...rowOf('s5'), state: 'running', need: undefined}); lookBelow() }); await p.waitForFunction(() => !ses.below.left); await clean('the page of one at work'); await says(p, '#log', '○ Does not wait any more');
      if (on === 'phone') { await p.evaluate(() => go('t/s0')); await p.locator('#crew .row').first().waitFor(); await says(p, '#crew', 'A session on a local model'); await clean('the column on a phone'); await p.evaluate(() => go('s/s0')); await p.locator('#log .u').first().waitFor() }
      // In each other state too: its limit has no time, and a pull request that needs a person is only that it waits.
      for (const [word, change, line = ''] of [['waits for a limit', {state: 'failed', limit: atLimit()}], ['limit reached', {state: 'failed', limit: noTime('unknown')}], ['no sign', {state: 'running', need: {kind: 'stuck', seq: 31, since: NOW - 12 * MIN}}], ['waits for you', {state: 'idle'}, 'Waits for you']]) {
        await p.evaluate(c => on.session({...rowOf('s5'), limit: undefined, need: undefined, ...c}), change); await calm(p); await clean('the page with ' + word);
        if (on === 'phone') { await p.evaluate(() => go('t/s0')); await p.locator('#crew .row').first().waitFor(); await clean('the column with ' + word) }
        const piece = p.locator('#crew .pc', {hasText: 'A session on a local model'}); await piece.locator('.row .st', {hasText: word}).first().waitFor(); if (line) await piece.getByText(line, {exact: true}).waitFor(); if (await piece.locator('.runs').count()) throw new Error('its pull request shows with ' + word);
        if (on === 'phone') { await p.evaluate(() => go('s/s0')); await p.locator('#log .u').first().waitFor() }
      }
      // The coordinator itself can want that pull request merged. That can still be stopped, at its own head.
      const lands = list => p.evaluate(landings => on.session({...rowOf('s0'), landings}), list), stops = p.locator('#head').getByRole('button', {name: 'Do not merge example/SECRET #31'}); await lands([{repo: 'example/SECRET', number: 31, state: 'waiting'}]); await stops.waitFor(); await lands(undefined); await stops.waitFor({state: 'detached'});
      await p.evaluate(() => { window.waitsNow = undefined; on.session({...rowOf('s5'), state: 'asking', limit: undefined}); lookBelow() }); await p.waitForFunction(() => ses.below.left);
  }},
  // An own model may know what is in a session with an own model.
  'below-private-own': {...below([['s5', pushes]], d => { Object.assign(d.state.sessions[4], {parent: 's0'}); Object.assign(d.state.sessions.find(s => s.id === 's0'), {own: true, account: 'a4', model: 'own-model'}) }), on: 'window', act: p => saysBelow(p, 'Clean up the notes', 'May I push this branch?')},
  // An older server does not know what waits. All shows as before.
  'below-old': {...below([['s3', pushes]], d => { d.state.sessions[0].state = 'idle' }), act: async p => {
    await p.evaluate(() => { window.waitsNow = 'old'; lookBelow() }); await p.waitForFunction(() => ses.below.got && !ses.below.known); await bar(p, 'Waits for 1 session | Asks you: Look at the slow start page |  | '); if (await p.locator('#log .askq').count() || await barOf(p).isVisible() || !await p.locator('.now:not(.below)').isVisible()) throw new Error('something of the new part shows');
  }},
  // What a question became stays, for each way that it can end, and is the same after the page loads again. In the window
  // each line is clearly shorter or longer than the column, so that it takes one row or two in each font.
  'below-kept': {...below([], d => { Object.assign(d.state.sessions[4], {parent: 's0', title: 'SECRET plum cart'}) }), talk: [...crewTalk, wasAsked('s3', 'k1', push), became('s3', 'k1', 'approved', 'phone'), wasAsked('s3', 'k2', 'Bash: npm run build --workspace webshop'), wasAsked('s1', 'k3', 'mcp__tickets__close_ticket: order button'), became('s1', 'k3', 'refused', 'laptop'), became('s3', 'k2', 'approved', 'desktop'),
    wasAsked('s4', 'k4', 'Bash: rm -r build/photos-old'), became('s4', 'k4', 'left'), wasAsked('s4', 'k5', 'Read: a.md'), became('s4', 'k5', 'gone'), wasAsked('s5', 'k6', '', {private: true}), became('s5', 'k6', 'gone', '', 0, {private: true}), wasAsked('gone', 'k7', 'Bash: SECRET of a deleted one'), became('gone', 'k7', 'refused', 'laptop'),
    wasAsked('s3', 'k8', 'Bash: ' + 'node scripts/make-all-the-photos.js --from a-very-long-folder/'.repeat(2).slice(0, 113)), became('s3', 'k8', 'refused', 'phone', NOW - 26 * 60 * MIN), ['text', {text: 'All of it is done.'}], ['done', {ms: 4000}]], act: async (p, on) => {
      const mine = on === 'phone', lines = ['Look at the slow start page' + (mine ? '✓ You approved' : '✓ Approved on phone') + ' · Push: faster-start · 12:00', 'Look at the slow start page' + (mine ? '✓ Approved on desktop' : '✓ You approved') + ' · Bash: npm run build --workspace webshop · 12:00', long + '✕ Refused on laptop · Tickets: close ticket: order button · 12:00', 'Update the packages○ Left out, nobody answered · Bash: rm -r build/photos-old · 12:00',
        'Update the packages○ Not open any more · Read: a.md · 12:00', 'A session on a local model○ Does not wait any more', 'A deleted thread✕ Refused on laptop · 12:00', 'Look at the slow start page' + (mine ? '✕ You refused' : '✕ Refused on phone') + ' · Bash: node scripts/make-all-the-photos.js --from a-very-long-folder/node script… · 13 Jan, 10:00'];
      await p.waitForFunction(() => ses.below.known); await keptSay(p, 'At first', ...lines); await wantsSay(p, ''); if (await p.locator('#log .askq .b').count()) throw new Error('one that ended has a button');
      const look = () => p.locator('#log .askq').evaluateAll(l => l.map(e => { const c = getComputedStyle(e.querySelector('.asked')), t = getComputedStyle(e.querySelector('.end-of')); return [c.borderLeftWidth, c.backgroundColor, t.fontSize, e.offsetHeight < 35 ? 1 : 2].join() })), was = await look(); if (was.some(x => !x.startsWith('0px,rgba(0, 0, 0, 0),13px')) || !mine && was.map(x => x.at(-1)).join('') !== '22221112') throw new Error('a line is not one dim line: ' + was.join(' and '));
      if (await p.locator('#log').evaluate(e => /SECRET|plum/.test(e.innerHTML))) throw new Error('it tells more of a private or a deleted session');
      const near = await placesOf(p); await p.reload(); await p.locator('#log .u').first().waitFor(); await p.waitForFunction(() => ses?.below.known); await keptSay(p, 'After the page loaded again', ...lines); const now = await placesOf(p); if (now.scroll !== near.scroll) throw new Error(`the lines stand somewhere else after it loaded again: ${near.scroll} became ${now.scroll}`);
  }},
  // The card gets the place of its step, and what the server says of its end counts. Steps that come twice or before an older one change nothing.
  'below-kept-live': {...below([], null, 'running'), act: async p => {
    const one = oneAsk('s3', {...pushes, id: 'k1', seq: 30}), two = oneAsk('s1', {...longAsk, id: 'k2', seq: 30}), title = 'Look at the slow start page', sent = (n, step) => [n, ...step];
    await p.waitForFunction(() => ses?.below.known); await asksNow(p, [one]); await card(p).waitFor(); await comes(p, sent(1, wasAsked('s3', 'k1', push))); await comes(p, sent(2, ['text', {text: 'I look on.'}])); await calm(p);
    const at = await orderOf(p); if (!at.endsWith('card | I look on.')) throw new Error('the card is not where it was asked: ' + at);
    await rests(p); await comes(p, sent(4, became('s3', 'k1', 'refused', 'laptop'))); await keptSay(p, 'With the end before the list', title + '✕ Refused on laptop · Push: faster-start · 12:00'); // the list still has it
    await comes(p, sent(3, ['text', {text: 'This was written first.'}])); await says(p, '#log', 'This was written first.');
    await comes(p, sent(1, wasAsked('s3', 'k1', push)), sent(4, became('s3', 'k1', 'refused', 'laptop'))); await asksNow(p, [], 's3', 'answer'); await keptSay(p, 'With both steps twice', title + '✕ Refused on laptop · Push: faster-start · 12:00');
    // Now the step comes before the card, and while that one is open another one comes and goes.
    await comes(p, sent(5, wasAsked('s1', 'k2', 'Bash: rm -r build/photos-old'))); await keptSay(p, 'With only the step', title + '✕ Refused on laptop · Push: faster-start · 12:00'); await comes(p, sent(6, ['text', {text: 'And on.'}]));
    await asksNow(p, [two]); await keysIn(card(p, 1), 'Approve', 'Refuse'); await comes(p, sent(7, wasAsked('s4', 'k3', 'Read: notes.txt')), sent(8, became('s4', 'k3', 'left'))); await calm(p);
    const all = await orderOf(p); if (!all.endsWith('card | And on. | line')) throw new Error('the lines and the card are not where they were asked: ' + all);
    // My own answer, also when the step of it comes first, and then the same name for another question.
    await rests(p); await taps(card(p, 1), 'Approve'); await card(p, 1).getByText('You approved').waitFor(); await comes(p, sent(9, became('s1', 'k2', 'approved', 'some other name'))); await sentAnswers(p, 's1 {"id":"k2","ok":true}');
    await p.evaluate(() => { window.isOver = [] }); await asksNow(p, [oneAsk('s1', {...pushes, id: 'k2', seq: 44})]); await keysIn(card(p, 3), 'Approve', 'Refuse');
    await keptSay(p, 'At the end', title + '✕ Refused on laptop · Push: faster-start · 12:00', long + '✓ You approved · Bash: rm -r build/photos-old · 12:00', 'Update the packages○ Left out, nobody answered · Read: notes.txt · 12:00', ...(await keptAre(p)).slice(3));
    if ((await keptAre(p)).length !== 4) throw new Error('a line stands there twice'); await wantsSay(p, `1 waits for you | ${long} | Answer`);
  }},
  // Older steps bring their lines along. An open question of far back has its card at the end until then, and that stays there.
  'below-kept-older': {...below([['s3', {...pushes, id: 'k2', seq: 30}]]), page: 60, talk: [...much.slice(0, 200), wasAsked('s3', 'k2', push), ['text', {text: 'It waits.'}], ...much.slice(200, 300), wasAsked('s1', 'k1', 'Bash: npm test'), ['text', {text: 'Before the end.'}], became('s1', 'k1', 'left'), ...much.slice(300)], act: async p => {
    await card(p).waitFor(); if ((await keptAre(p)).length !== 1) throw new Error('more than the open one shows'); const back = async text => { while (!await p.locator('#log .a', {hasText: text}).count()) { await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await calm(p) } };
    await back('Before the end.'); const beside = text => p.locator('#log .a', {hasText: text}).evaluate(e => { let x = e.previousSibling; while (x && !x.checkVisibility()) x = x.previousSibling; return x?.textContent }), first = await beside('Before the end.'); if (first !== long + '○ Left out, nobody answered · Bash: npm test · 12:00') throw new Error('above it stands ' + first);
    await back('It waits.'); if (await p.locator('#log .askq').evaluateAll(l => l.filter(e => e.querySelector('.b')).length) !== 1 || await p.locator('#log').evaluate(l => ![...l.children].slice(-4).some(e => e.matches('.askq') && e.querySelector('.b')))) throw new Error('the card moved, or is there twice');
    await p.reload(); await card(p).waitFor(); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }); await calm(p);
  }},
  // An open question of which the step is on the page has its card there, also when the page loads.
  'below-kept-open': {...below([['s3', {...pushes, id: 'k1', seq: 30}]]), talk: [...crewTalk, wasAsked('s3', 'k1', push), ['text', {text: 'I go on with the other one meanwhile.'}], ['done', {ms: 4000}]], act: async p => {
    await card(p).waitFor(); const at = await orderOf(p); if (!at.endsWith('card | I go on with')) throw new Error('the card is not where it was asked: ' + at); await wantsSay(p, '1 waits for you | Look at the slow start page | Answer');
    await rests(p); await taps(card(p), 'Refuse'); await card(p).getByText('You refused').waitFor(); const now = await orderOf(p); if (now !== at.replace('card', 'line')) throw new Error('the line is not where the card was: ' + now); await wantsSay(p, '');
  }},
  // Nothing of it moves what somebody types or reads.
  'below-kept-still': {...below([], null, 'running'), talk: [...much, ...crewTalk], act: async p => {
    const box = p.getByRole('textbox', {name: 'Message'}); await p.waitForFunction(() => ses?.below.known); await box.fill('And can the start page also show the new'); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight * .7 }); await calm(p); await asksNow(p, [oneAsk('s3', {...pushes, id: 'k1', seq: 30})]); await calm(p);
    const was = await placesOf(p); await comes(p, [1, ...wasAsked('s3', 'k1', push)]); await calm(p); await nothingMoved(p, was, 'The step of a question'); await comes(p, [2, ...wasAsked('s1', 'k2', 'Bash: npm test')], [3, ...became('s1', 'k2', 'left')]); await calm(p); await nothingMoved(p, was, 'The line of another one'); await comes(p, [4, ...became('s3', 'k1', 'approved', 'laptop')]); await calm(p); const now = await placesOf(p); if (now.first !== was.first || now.scroll !== was.scroll) throw new Error('its end moved what is read');
    await keptSay(p, 'Then', 'Look at the slow start page✓ Approved on laptop · Push: faster-start · 12:00', long + '○ Left out, nobody answered · Bash: npm test · 12:00');
    await box.fill(''); await p.evaluate(() => { on.delta({session: 's0', text: 'I look at the checks of the start page now.'}) }); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }); await calm(p); const part = () => p.evaluate(() => Math.round(ses.partial.getBoundingClientRect().top)), at = await part(); await p.locator('#log').evaluate(l => { l.scrollTop -= 100 }); await calm(p); const high = await part();
    await comes(p, [5, ...wasAsked('s4', 'k3', 'Read: notes.txt')], [6, ...became('s4', 'k3', 'gone')]); await calm(p); if (await part() !== high && await part() !== at) throw new Error('what is being written moved'); if (!(await orderOf(p)).endsWith('I look at th | line')) throw new Error('the line is not under what is being written: ' + await orderOf(p));
  }},
  // A thread that goes to an own model, or is deleted, takes its words along: from the page, and from what this device keeps.
  'below-kept-hides': {...below([]), on: 'window', talk: [...crewTalk, wasAsked('s3', 'k1', 'Bash: SECRET one'), became('s3', 'k1', 'approved', 'laptop'), wasAsked('s1', 'k2', 'Bash: SECRET two'), became('s1', 'k2', 'left')], act: async p => {
    await p.waitForFunction(() => ses?.below.known); await keptSay(p, 'At first', 'Look at the slow start page✓ Approved on laptop · Bash: SECRET one · 12:00', long + '○ Left out, nobody answered · Bash: SECRET two · 12:00'); await asksNow(p, [oneAsk('s4', {tool: 'Bash', text: 'SECRET three', id: 'k3', seq: 30})]); await comes(p, [1, ...wasAsked('s4', 'k3', 'Bash: SECRET three')]); await comes(p, [2, ...became('s4', 'k3', 'refused', 'laptop')]); await asksNow(p, []);
    await p.evaluate(() => { const s = structuredClone(state), of = id => s.sessions.find(x => x.id === id); Object.assign(of('s3'), {own: true}); Object.assign(of('s4'), {own: true}); s.sessions = s.sessions.filter(x => x.id !== 's1'); window.stateNow = s; on.state(s) });
    await keptSay(p, 'Then', 'A session on a local model○ Does not wait any more', 'A deleted thread○ Left out, nobody answered · 12:00', 'A session on a local model○ Does not wait any more');
    const left = await p.evaluate(() => /SECRET/.test($('log').innerHTML) ? 'page' : /SECRET/.test(localStorage.getItem('last/s0')) ? 'device' : ''); if (left) throw new Error(`the words are still on the ${left}`);
  }},
  // The page tells that somebody is there for each question in sight, at most once a minute, and not for one that is not.
  'below-stays': {...below([['s3', pushes], ['s4', longAsk]]), talk: [...much, ...crewTalk], on: 'window', act: async p => {
    const heres = async (when, ...want) => { await p.waitForTimeout(1200); const is = await p.evaluate(() => (window.heres || []).sort()); if (is.join() !== want.join()) throw new Error(`${when} it told of ${is.join() || 'none'}, not of ${want.join() || 'none'}`) };
    await card(p, 1).waitFor(); await heres('With a page that is only open'); await p.locator('#log').evaluate(l => { l.scrollTop = 0; l.append(el('div', {id: 'space', style: 'height:900px'})) }); await calm(p);
    await p.clock.setFixedTime(NOW + 1000); await p.keyboard.press('Shift'); await heres('With no question in sight'); await card(p, 1).evaluate(e => { $('log').scrollTop += e.querySelector('.asked').getBoundingClientRect().top - $('log').getBoundingClientRect().top - 2 }); await heres('With one in sight', 's4');
    await p.clock.setFixedTime(NOW + 31000); await p.keyboard.press('Shift'); await heres('In the same minute', 's4'); await opensTray(p); await heres('With both in the tray', 's3', 's4'); await p.clock.setFixedTime(NOW); await p.evaluate(() => document.getElementById('space').remove());
  }},
  // Right after something moved a press does nothing, and an answer that did not arrive can be given again.
  'below-moved': {...below([['s3', pushes]]), on: 'phone', act: async p => {
    await card(p).waitFor(); await p.evaluate(() => { moves(() => { $('log').style.paddingTop = '60px' }); [...document.querySelectorAll('.askq .b')][0].click() }); await calm(p); await sentAnswers(p); await rests(p);
    await p.evaluate(() => { const real = fetch; window.fetch = (u, o) => /answer$/.test(u) ? Promise.resolve(new Response('this computer is not reachable', {status: 502})) : real(u, o); window.realFetch = real }); await taps(card(p), 'Approve'); await p.locator('#note', {hasText: 'not reachable'}).waitFor(); await keysIn(card(p), 'Approve', 'Refuse');
    await p.evaluate(() => { window.fetch = window.realFetch; note('') }); await rests(p); await taps(card(p), 'Approve'); await card(p).getByText('You approved').waitFor(); await p.evaluate(() => { $('log').style.paddingTop = '' });
  }},
  // While the coordinator writes, its card moves up with each line and the list stands still: a press counts in the list, and not on what moved.
  'below-writes': {...below([['s3', pushes]], null, 'running'), talk: [...much, ...crewTalk], act: async p => {
    await card(p).waitFor(); await p.evaluate(() => { let n = 0; $('log').scrollTop = $('log').scrollHeight; window.writing = setInterval(() => on.delta({session: 's0', text: `Line ${++n} of a long answer.\n\n`}), 60) }); await p.waitForFunction(() => ses.text.includes('Line 20'));
    await barOf(p).click(); await tray(p).waitFor(); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }); await p.waitForTimeout(700); // the list took room, so somebody goes to the end again
    await card(p).locator('.asked button').first().evaluate(b => new Promise((done, no) => { const at = () => b.getBoundingClientRect().top, was = at(); let n = 0; const look = () => at() !== was ? done(b.click()) : ++n > 200 ? no(new Error('the card does not move')) : requestAnimationFrame(look); look() })); await sentAnswers(p); // the card just moved
    await tray(p).locator('.asked button').first().evaluate(b => { moves(() => { $('tray').style.transform = 'translateY(-20px)' }); b.click(); $('tray').style.transform = '' }); await sentAnswers(p); // and here the list did
    await p.waitForTimeout(700); await taps(tray(p), 'Approve'); await card(p).getByText('You approved').waitFor({state: 'attached'}); await sentAnswers(p, 's3 {"id":"w0","ok":true}');
    await p.evaluate(() => { clearInterval(window.writing); partial('') });
  }},
  // More answers can be on their way at once: only the newest list counts, and the page asks at most ten times a second.
  'below-order': {...below([]), on: 'window', act: async p => {
    await p.waitForFunction(() => ses?.below.known); await p.evaluate(async a => { const real = fetch, wait = ms => new Promise(r => setTimeout(r, ms)); let n = 0; window.fetch = async (u, o) => { if (!/waiting$/.test(u)) return real(u, o); const old = ++n === 1; await wait(old ? 400 : 20); return new Response(JSON.stringify({asks: old ? [] : [a]})) }; await wait(120); lookBelow(); await wait(150); lookBelow(); await wait(500) }, {...oneAsk('s3', pushes), way: ['s3']});
    await wantsSay(p, '1 waits for you | Look at the slow start page | Answer'); const n = await p.evaluate(async () => { window.fetch = (f => async (u, o) => { if (/waiting$/.test(u)) window.count = (window.count || 0) + 1; return f(u, o) })(window.fetch); for (let i = 0; i < 50; i++) { on.steps({session: 's3', events: [{seq: 41 + i, kind: 'answer'}]}); await new Promise(r => setTimeout(r, 10)) } await new Promise(r => setTimeout(r, 200)); return window.count }); if (n < 2 || n > 12) throw new Error('in half a second or a bit more it asked ' + n + ' times');
    await p.evaluate(() => { window.count = 0; on.steps({session: 's5', events: [{seq: 41, kind: 'ask'}]}); on.steps({session: 's3', events: [{seq: 99, kind: 'tool'}]}) }); await calm(p); if (await p.evaluate(() => window.count)) throw new Error('it asks because of a session that is not under it, or of another step');
  }},
  // With the keyboard up the tray gives way, and the message stays on the screen.
  'below-low': {...below([['s3', pushes], ['s4', longAsk]], null, 'running'), on: 'phone', width: 360, height: 400, act: async p => { await opensTray(p); const [t, box] = await Promise.all(['#tray', '.cmp'].map(q => p.locator(q).boundingBox())); if (t.height < 100 || box.y + box.height > 400) throw new Error(`the tray is ${t.height} high and the message ends at ${box.y + box.height}`) }},
  'below-keys': {...below([['s3', pushes], ['s4', longAsk]]), on: 'window', act: async p => {
    await barOf(p).focus(); await p.keyboard.press('Enter'); await tray(p).waitFor(); await tray(p).getByRole('button', {name: 'Refuse', exact: true}).first().focus(); await p.keyboard.press('Escape'); await tray(p).waitFor({state: 'hidden'}); if (!await barOf(p).evaluate(e => e === document.activeElement)) throw new Error('the focus is not on the bar'); await goes(p, 's/s0', 'Escape');
    await opensTray(p); for (const n of [0, 1]) { await rests(p); await tray(p).locator('.w').nth(n).getByRole('button', {name: 'Refuse', exact: true}).focus(); await p.keyboard.press('Enter'); if (!n) await tray(p).locator('.w').nth(0).getByText('You refused').waitFor() } await tray(p).waitFor({state: 'hidden'}); // the last one folds it
    if (!await p.locator('.now:not(.below)').evaluate(e => e === document.activeElement)) throw new Error('the focus is gone');
  }},
  'waits-many': {at: 's/s0', data: waiting('s3', 's1', 's8'), talk: crewTalk, act: p => bar(p, `Waits for 3 sessions | Asks you: ${long} |  | `)},
  'waits-some': {at: 's/s0', data: waiting('s3', 's8'), talk: crewTalk, act: p => bar(p, 'Waits for 2 sessions | Write the text for the new page, Look at the slow start page |  | ')},
  // Its lead is at rest too, because that waits for a session of its own.
  'waits-lead': {at: 's/s0', data: d => { chain('idle', 's3')(d); d.state.sessions[2].now = doing(12, 'Bash', 'Run the tests', 14) }, talk: crewTalk, act: async p => {
    await bar(p, 'Waits for 1 session | Lead the new checkout of the webshop, from the first sketch to the last test |  | '); await says(p, '#head', 'waits');
    await p.evaluate(() => go('s/m0')); await p.locator('#head h2', {hasText: 'Lead the new checkout'}).waitFor(); await bar(p, 'Waits for 1 session | Bash: Run the tests | 14s | 12m');
  }},
  'waits-asks': {at: 's/m0', data: d => { chain('idle', 's1')(d); d.state.sessions[0].now = doing(12, 'Bash', 'npm test', 65) }, talk: leadTalk, act: p => bar(p, `Waits for 1 session | Asks you: ${long} |  | `)},
  // A question goes first from any depth: under a lead at rest, at work or stopped, and before a pull request that waits.
  'waits-asks-deep': {at: 's/s0', both: true, data: chain('idle', 's1', 's3'), talk: crewTalk, act: async p => {
    await bar(p, `Waits for 1 session | Asks you: ${long} |  | `);
    const now = (id, more) => p.evaluate(([id, more]) => { on.session({...state.sessions.find(s => s.id === id), ...more}); showNow() }, [id, more]);
    await now('m0', {state: 'running'}); await bar(p, `Waits for 1 session | Asks you: ${long} |  | `);
    await now('m0', {state: 'failed'}); await now('s0', {landings: [{repo: 'example/webshop', number: 12}]}); await bar(p, `Waits for 1 session | Asks you: ${long} |  | `);
    await now('s0', {landings: null}); await now('s1', {state: 'idle'}); await bar(p, 'Ready | Your turn |  | 2m ago');
    await now('m0', {state: 'idle'}); await now('s1', {state: 'asking'}); await bar(p, `Waits for 1 session | Asks you: ${long} |  | `);
  }},
  // So does one that waits for a person at the desktop, but not one that works there.
  'waits-asks-desk': {at: 's/s0', data: d => { chain('running', 's3')(d); using('stuck')(d); d.state.sessions[2].now = doing(12, 'Bash', 'Run the tests', 14) }, talk: crewTalk, act: async p => {
    for (const is of ['stuck', 'paused', 'review']) { await p.evaluate(is => { state.desktops.s3.state = is; showNow() }, is); await bar(p, 'Waits for 1 session | Asks you: Look at the slow start page |  | ') }
    await p.evaluate(() => { state.desktops.s3.state = 'live'; showNow() }); if (/Asks you/.test(await p.locator('.now:not(.below)').innerText())) throw new Error('it says that one at work asks');
    await p.evaluate(() => { state.desktops.s3.state = 'stuck'; showNow() });
  }},
  // Files with a message: chosen, on their way, refused, and in the conversation.
  'files-chosen': {at: 's/s2', act: p => choose(p, 4)},
  'files-many': {at: 's/s2', act: p => choose(p, 10)},
  'files-sending': {at: 's/s2', data: d => { d.adding = 'wait' }, act: async p => { await choose(p, 2); await press('Send')(p); await p.getByText('sending…').waitFor() }},
  'files-refused': {at: 's/s2', data: d => { d.adding = 'this file is larger than 10 MB' }, act: async p => { await choose(p, 1); await press('Send')(p); await p.locator('.att [role=alert]', {hasText: 'Not sent. Image.png: this file is larger than 10 MB'}).waitFor(); if (await p.locator('.chip').count() !== 1) throw new Error('the file is lost') }},
  // One that hangs can be stopped, and goes again without choosing it again.
  'files-stuck': {at: 's/s2', data: d => { d.adding = 'wait' }, act: async p => {
    await p.getByLabel('Message', {exact: true}).fill('What is wrong here?'); await choose(p, 2); await press('Send')(p); await p.getByText('sending…').waitFor();
    await p.getByRole('button', {name: 'Stop sending image.png'}).click(); await p.locator('.att [role=alert]', {hasText: 'Not sent. You stopped it.'}).waitFor(); await p.evaluate(() => showLink());
    if (await p.locator('.chip').count() !== 2 || !await p.getByRole('button', {name: 'Send', exact: true}).isEnabled()) throw new Error('it cannot be sent again'); await inBox(p, 'What is wrong here?');
    await p.evaluate(() => { window.went = []; const real = fetch; let n = 0; window.fetch = async (u, o) => /added/.test(u) ? new Response(JSON.stringify({id: 'f' + ++n})) : /messages$/.test(u) ? (went.push(JSON.parse(o.body).files.join()), new Response(null, {status: 204})) : real(u, o) });
    const again = p.getByRole('button', {name: 'Try again'}); await p.screenshot({path: path.join(out, `files-stuck-${await p.evaluate(() => innerWidth)}.png`)}); await again.click();
    await p.waitForFunction(() => window.went.length); await p.locator('.chip').first().waitFor({state: 'detached'}); await inBox(p, ''); if (await p.evaluate(() => went.join(' ')) !== 'f1,f2') throw new Error('sent: ' + await p.evaluate(() => went.join(' ')));
    if (await p.locator('.att').isVisible()) throw new Error('the line stays after it was sent');
  }},
  // Files can take minutes. What somebody types meanwhile, in the box that they come back to, does not go and is not lost.
  'files-meanwhile': {at: 's/s2', act: async p => {
    await p.evaluate(() => { window.went = []; const real = fetch; window.fetch = async (u, o) => /added/.test(u) ? (await new Promise(r => { window.arrives = r }), new Response(JSON.stringify({id: 'f1'}))) : /messages$/.test(u) ? (went.push(JSON.parse(o.body).text), new Response(null, {status: 204})) : real(u, o) });
    const leave = async () => { await p.evaluate(() => { location.hash = 's/s3' }); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor(); await p.evaluate(() => { location.hash = 's/s2' }); await p.locator('main .head h2', {hasText: 'Write a file'}).waitFor() }, box = p.getByLabel('Message', {exact: true});
    await box.fill('one'); await choose(p, 1); await press('Send')(p); await p.getByText('sending…').waitFor(); await leave(); await p.getByText('sending…').waitFor(); await box.fill('one and two');
    await p.getByRole('button', {name: 'Send', exact: true}).click(); await p.locator('#note', {hasText: 'still on their way'}).waitFor(); await p.evaluate(() => arrives()); await p.locator('.chip').waitFor({state: 'detached'}); await calm(p); await inBox(p, 'one and two');
    if (await p.evaluate(() => went.join() + '|' + load('draft/s2', '')) !== 'one|one and two') throw new Error(await p.evaluate(() => went.join() + '|' + load('draft/s2', '')));
    // What did not change is gone from the new box too.
    await choose(p, 1); await press('Send')(p); await p.getByText('sending…').waitFor(); await leave(); await inBox(p, 'one and two'); await p.evaluate(() => arrives()); await p.locator('.chip').waitFor({state: 'detached'}); await calm(p); await inBox(p, ''); await p.evaluate(() => note(''));
  }},
  // Who went to another page meanwhile hears there that it was not sent, and finds the line with the files. Who stayed only gets the line.
  ...Object.fromEntries([['session', 's/s2', 's/s3'], ['list', 's/s2', ''], ['coordinator', coordinatorAt(shop), 's/s3'], ['new', newIn(shop), 's/s3'], ['stays', 's/s2']].map(([name, at, to]) => ['files-left-' + name, {at, act: async p => {
    await p.evaluate(() => { const real = fetch; window.fetch = (u, o) => /added/.test(u) ? new Promise((_, no) => { window.breaks = () => no(new TypeError('Failed to fetch')) }) : real(u, o) });
    const line = p.locator('.att [role=alert]', {hasText: 'Not sent. The server gave no answer.'}), note = p.locator('#note', {hasText: 'Not sent. The server gave no answer.'}), goes = async to => { await p.evaluate(to => { location.hash = to }, to); await p.waitForFunction(to => view === to, to) };
    await p.getByRole('textbox', {name: 'Message'}).fill('What is wrong here?'); await choose(p, 1); await begin(p).click(); await p.getByText('sending…').waitFor();
    await p.waitForFunction(() => window.breaks); if (to !== undefined) await goes(to);
    await p.evaluate(() => breaks()); if (to === undefined) { await line.waitFor(); if (await note.isVisible()) throw new Error('it says it twice'); return }
    await note.waitFor(); await p.evaluate(() => { const was = online; online = false; showLink(); online = true; showLink(); online = was }); if (!await note.isVisible()) throw new Error('the connection takes the note away'); await p.screenshot({path: path.join(out, `files-left-${name}-${await p.evaluate(() => innerWidth)}.png`)}); await goes(at); await line.waitFor(); if (await p.locator('main .chip').count() !== 1) throw new Error('the file is gone');
  }}])),
  // Without a hand it ends by itself, after more time than a slow phone needs for the largest file.
  'files-late': {at: 's/s2', data: d => { d.adding = 'wait' }, act: async p => {
    const [small, most] = await p.evaluate(() => [patience({size: 0}), patience({size: LARGEST})]); if (small < 3e4 || most < 3e5 || most > 6e5) throw new Error(`it waits ${small} to ${most} ms`);
    await p.evaluate(() => { const real = setTimeout; window.setTimeout = (f, ms, ...x) => real(f, ms >= 6e4 && ms < 6e5 ? 50 : ms, ...x) });
    await choose(p, 1); await press('Send')(p); await p.locator('.att [role=alert]', {hasText: 'Image.png takes too long. Look at your connection.'}).waitFor(); await p.getByRole('button', {name: 'Try again'}).waitFor();
  }},
  // Why a file did not come along stays until somebody takes it away.
  'files-large': {at: 's/s2', act: async p => {
    await p.locator('main input[type=file]').setInputFiles([{name: 'photo.png', mimeType: 'image/png', buffer: Buffer.alloc(10 * 1048576 + 1)}, {name: 'image.png', mimeType: 'image/png', buffer: pixels}]);
    const why = p.locator('.att [role=alert]', {hasText: 'photo.png is too large; at most 10 MB.'}); await why.waitFor(); await p.evaluate(() => { note(''); showLink(); draw() }); if (!await why.isVisible() || await p.locator('.chip').count() !== 1) throw new Error('it is gone');
    await p.getByRole('button', {name: 'Remove this line'}).click(); await why.waitFor({state: 'detached'}); await p.locator('main input[type=file]').setInputFiles({name: 'photo.png', mimeType: 'image/png', buffer: Buffer.alloc(10 * 1048576 + 1)}); await why.waitFor();
  }},
  // News comes in while somebody chooses a file: it comes in sight all the same.
  ...Object.fromEntries([['files-news-new', newIn(shop)], ['files-news-coordinator', coordinatorAt(shop)]].map(([name, at]) => [name, {at, act: async p => {
    const field = await p.locator('main input[type=file]').elementHandle(), news = () => p.evaluate(() => { document.activeElement.blur(); on.state(structuredClone(state)) });
    await news(); await field.setInputFiles({name: 'image.png', mimeType: 'image/png', buffer: pixels}); await p.locator('main .chip', {hasText: 'image.png'}).waitFor();
    await news(); if (await p.locator('main .chip').count() !== 1) throw new Error('it went out of sight'); await p.locator('main .chip').evaluate(e => e.scrollIntoView({block: 'center'}));
  }}])),
  'files-blind': {at: 's/s2', data: d => { for (const m of d.state.computers[0].accounts[0].models) m.images = 'no' }, act: p => choose(p, 1)},
  'files-sent': {at: 's/s2', talk: [['user', {text: 'What is wrong here?', files: [picture, papers[1], papers[2]]}], ['text', {text: 'I look at them.'}], ['user', {files: [papers[1]]}]], act: p => p.locator('.fl img').waitFor()},
  // A file that was added first does not stand beside the image.
  'files-sent-beside': {at: 's/s2', talk: [['user', {files: [papers[2], picture]}]], act: async p => { await p.locator('.fl img').waitFor(); if (await p.locator('.fl .chip').evaluate(e => e.offsetHeight) > 60) throw new Error('a file is as high as the image') }},
  'files-sent-gone': {at: 's/s2', talk: [['user', {files: [{...picture, id: 'gone'}]}]], act: p => p.locator('.fl .chip').waitFor()},
  'files-new': {at: 'new', act: async p => { await choose(p, 3); await p.getByRole('button', {name: 'Start', exact: true}).evaluate(e => e.scrollIntoView({block: 'end'})) }},
  // Who else can read them: where that is so, and only at the first files.
  'files-near': {at: 's/s2', data: d => { d.state.sessions.find(s => s.id === 's2').place = 'direct' }, act: async p => { await choose(p, 1); await p.getByText(NEAR).waitFor() }},
  'files-near-again': {at: 's/s2', data: d => { d.state.sessions.find(s => s.id === 's2').place = 'direct' }, talk: [['user', {files: [picture]}]], act: async p => { await p.locator('.fl img').waitFor(); await choose(p, 1); if (await p.getByText(NEAR).count()) throw new Error('it says so at every message') }},
  'files-near-new': {at: newIn(shop), act: async p => {
    await box(p).click(); await choose(p, 3);
    if (await p.getByText(NEAR).count()) throw new Error('it says so of the sandbox');
    await box(p).click(); await p.getByText(NEAR).waitFor(); await p.getByRole('button', {name: 'Start', exact: true}).evaluate(e => e.scrollIntoView({block: 'end'}));
  }},
  // Files that wait while a person looks at another session.
  'files-near-back': {at: newIn(shop), act: async p => {
    await choose(p, 1);
    await p.evaluate(() => { location.hash = 's/s2' }); await p.locator('#log').waitFor();
    await p.evaluate(at => { location.hash = at }, newIn(shop)); await p.getByText(NEAR).waitFor();
  }},
  'files-near-coordinator': {at: coordinatorAt(shop), act: async p => { await choose(p, 3); await p.getByText(NEAR).waitFor() }},
  'files-coordinator': {at: addr('c', root), act: p => choose(p, 3)},
  // On every phone, also with the keyboard up, a message can be sent, whatever else there is to show.
  ...Object.fromEntries(PHONES.flatMap(([width, height]) => [0, 1, 4].map(n => [`composer-${width}x${height}-${n}`, {at: 's/s1', on: 'phone', width, height, data: crowded(), act: writes(n)}]))),
  ...Object.fromEntries(PHONES.map(([width, height]) => [`composer-all-${width}x${height}`, {at: 's/s1', on: 'phone', width, height, data: crowded(d => {
    updating('gathering', {steps: longWork})(d); Object.assign(d.state.sessions[0], {place: 'direct', state: 'idle', now: ended('It is done'), need: {kind: 'stuck', seq: 40, held: atLimit({...nextDay, held: true})}});
    for (const m of d.state.computers[0].accounts[0].models) m.images = 'no';
  }), act: writes(4)}])),
  // What unfolds gives way too: the commands, how full the conversation is, and what an update waits for.
  ...Object.fromEntries(Object.entries({
    commands: async p => { await p.getByLabel('Message', {exact: true}).fill('/'); await p.locator('main .cmd').first().waitFor() },
    context: async p => { await p.getByRole('button', {name: /^Context/}).click(); await p.locator('#fill').waitFor() },
    update: async p => { await p.locator('#upd > button').click(); await p.locator('#updin').waitFor(); await p.getByLabel('Message', {exact: true}).focus(); await p.locator('#updin').waitFor({state: 'hidden'}) },
  }).map(([name, act]) => ['composer-open-' + name, {at: 's/s1', on: 'phone', width: 390, height: 400, data: crowded(name === 'update' ? updating('gathering', {steps: longWork}) : undefined), act: async p => { await act(p); await sendable(p) }}])),
  // A newer page waits for what is not sent, and says so in one line.
  'composer-newer': {at: 's/s1', on: 'phone', width: 390, height: 400, both: true, data: crowded(), act: async p => {
    await p.getByLabel('Message', {exact: true}).fill('half a sentence'); const line = p.locator('#newer'); if (await line.isVisible()) throw new Error('it says so without a newer page');
    await p.evaluate(() => { window.old = true; renew('new') }); await line.getByText('New version ready. Your message stays.').waitFor(); await choose(p, 1); await p.evaluate(() => reload());
    await line.getByText('Reloading drops 1 added file; your message stays.').waitFor(); await sendable(p); if (await line.evaluate(e => e.offsetHeight) > 50) throw new Error('it is too high');
  }},
  'composer-newer-model': {at: 's/s1', on: 'phone', width: 390, height: 664, data: crowded(), act: async p => {
    await press(/ ▾$/)(p); const list = p.getByRole('dialog'); await list.locator('summary', {hasText: 'Sonnet 5.6'}).click(); await list.getByRole('button', {name: 'high', exact: true}).filter({visible: true}).last().click();
    await p.evaluate(() => renew('new')); await p.locator('#newer').getByText('Reloading drops the model you chose; your message stays.').waitFor(); await sendable(p);
  }},
  // Who uses the desktop, and its Stop, stay in sight. So does the word that little room is left.
  'composer-desk': {at: 's/s3', on: 'phone', width: 390, height: 400, data: using('live'), talk: deskTalk, act: async p => {
    await writes(1)(p); if (!await p.locator('#head .uses button').last().evaluate(b => { const r = b.getBoundingClientRect(); return b.contains(document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2)) })) throw new Error('the Stop of the desktop is out of sight');
  }},
  'composer-room': {at: 's/s1', on: 'phone', width: 390, height: 400, data: crowded(d => { d.state.sessions[0].state = 'idle'; d.state.sessions[0].context.used = 160000; d.state.rooms = {'claude/m1': {manual: true}} }), act: async p => {
    await p.locator('.warn').waitFor(); await writes(0)(p); if (await p.locator('.warn').evaluate(e => e.parentElement.clientHeight) < 50) throw new Error('the word about the room is gone');
  }},
  // A file that was added and taken off again leaves nothing behind, so a newer page comes by itself. A press in a form counts as something filled in, which is not what this looks at.
  ...Object.fromEntries([['session', 's/s2'], ['new', newIn(shop)], ['coordinator', coordinatorAt(shop)]].map(([name, at]) => ['files-off-' + name, {at, act: async p => {
    await choose(p, 1); if (!await p.evaluate(() => { document.activeElement.blur(); return using() })) throw new Error('an added file does not hold a newer page');
    await p.locator('main .chip button').click(); await p.locator('main .chip').waitFor({state: 'detached'}); if (await p.evaluate(() => { document.activeElement.blur(); filled.clear(); return using() })) throw new Error('the page still waits for something');
  }}])),
  'composer-newer-loads': {at: 's/s2', act: async p => {
    await p.getByLabel('Message', {exact: true}).fill('half a sentence'); await p.evaluate(() => { window.old = true; renew('new') }); await p.locator('#newer').getByRole('button', {name: 'Reload'}).click();
    await p.waitForFunction(() => !window.old && typeof ses !== 'undefined' && ses?.last); await inBox(p, 'half a sentence');
  }},
  // What was typed before is there again in a box that fits it.
  'composer-draft': {at: 's/s2', act: async p => {
    await p.getByLabel('Message', {exact: true}).fill('one\ntwo\nthree\nfour\nfive\nsix'); const high = () => p.locator('.cmp textarea').evaluate(e => e.clientHeight), was = await high();
    await p.reload(); await p.locator('#log .u').first().waitFor(); await inBox(p, 'one\ntwo\nthree\nfour\nfive\nsix');
    if (was < 120 || await high() !== was) throw new Error(`the box was ${was} high and is ${await high()}`);
    const [key, sends] = await p.evaluate(() => [document.querySelector('.cmp textarea').getAttribute('enterkeyhint'), matchMedia('(pointer:fine)').matches]); if ((key === 'send') !== sends) throw new Error('the key says ' + key);
  }},
  // Who stopped a turn reads that at its end. A stop of a pull request that waits, or of the turn before, says nothing of this one.
  'session-stopped': {at: 's/s2', both: true, past: [['user', {text: 'Build it again'}], ['text', {text: 'I begin.'}], ['halt', {by: 'phone'}]], talk: [['done', {ms: 3000}],
    ['user', {text: 'Run all the tests'}], ['text', {text: 'I run them.'}], ['halt', {by: 'phone'}], ['user', {text: 'Only those of the order button'}], ['done', {ms: 12000}], ['text', {text: 'They pass.'}], ['done', {ms: 5000}],
    ['halt', {by: 'phone'}], ['user', {text: 'And the start page?'}], ['text', {text: 'That one too.'}], ['done', {ms: 4000}], ['user', {text: 'Then build it'}], ['halt', {by: 'phone'}], ['done', {}]], act: async p => {
    await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await p.waitForFunction(() => ses.first === 1 && !ses.busy);
    const ends = async want => { const is = (await p.locator('#log .end').allTextContents()).join(); if (is !== want) throw new Error('the ends are ' + is) };
    await ends('Stopped after 3s,Stopped after 12s,Done in 5s,Done in 4s,Stopped');
    await p.evaluate(() => { const at = ses.last; add([['user', {id: 'u9', text: 'Try once more'}], ['text', {text: 'I try.'}], ['halt', {by: 'phone'}], ['done', {ms: 7000}]].map(([kind, more], i) => ({seq: at + 1 + i, at: Date.now(), kind, ...more}))) });
    await ends('Stopped after 3s,Stopped after 12s,Done in 5s,Done in 4s,Stopped,Stopped after 7s');
  }},
  // A message that no agent carried out says so under it, in quiet words, and never in those of the agent.
  'undone-not-sent': {...undone([...talk, WISH, byPhone, ['done', {}]], {by: 'phone'}), act: async p => { await undoneSaid(p, 'Not sent. You stopped it before the agent got it.', 'Send again', 'Edit'); await bar(p, 'Not sent | Send it again, or change it first |  | 12m ago') }},
  'undone-refused': {...undone([...talk, WISH, ['stopped', {text: 'this account is not on this computer any more'}]], {}, d => { d.state.sessions[2].state = 'failed' }), act: p => undoneSaid(p, 'Not sent. This account is not on this computer any more.', 'Send again', 'Edit')},
  'undone-no-answer': {...undone([...talk, WISH, byPhone, ['done', {ms: 3000}]], {sent: true, by: 'phone'}), act: p => undoneSaid(p, 'Stopped by you before there was an answer.', 'Send again', 'Edit')},
  'undone-halfway': {...undone([...talk, WISH, ['text', {text: 'I look at the button first.'}], ...tool('h1', 'Read', 'button.css', true), byPhone, ['done', {ms: 12000}]], {sent: true, did: true, by: 'phone'}), act: p => undoneSaid(p, 'Stopped by you after 12s. Part of the work can be done.', 'Send again', 'Edit')},
  // As the version before kept it: the row of the server now says who stopped it.
  'undone-old': {...undone([...talk, WISH, byPhone, ['done', {text: INNER, ms: 3000}]], {sent: true, by: 'phone'}, d => { Object.assign(d.state.sessions[2], {state: 'failed', now: ended(INNER.replace('\n', ' '))}) }), act: p => undoneSaid(p, 'Stopped by you before there was an answer.', 'Send again', 'Edit')},
  'undone-old-past': {at: 's/s2', talk: [WISH, byPhone, ['done', {text: INNER, ms: 3000}], ['user', {text: 'And now?'}], ['done', {text: INNER}], ['user', {text: 'Go on.'}], ['text', {text: 'It is done.'}], ['done', {ms: 5000}]], act: async p => {
    const is = (await p.locator('#log .end').allTextContents()).join('|'); if (is !== 'Stopped after 3s|The agent stopped halfway|Done in 5s') throw new Error('the ends are ' + is);
    if (/ede_|error_during/.test(await p.locator('body').innerText())) throw new Error('the inner words show');
  }},
  'undone-sign-in': {...undone([...talk, WISH, ['done', {text: 'Not logged in · Please run /login'}]], {sent: true}, d => { d.state.sessions[2].state = 'failed' }), act: async p => { await undoneSaid(p, 'Stopped before there was an answer.', 'Send again', 'Edit'); await p.locator('.bad', {hasText: 'choose Settings and then Sign in'}).waitFor() }},
  'undone-coordinator': {...undone([...talk, WISH, ['halt', {by: 'coordinator'}], ['done', {}]], {by: 'coordinator'}, d => { d.state.sessions[2].parent = 's0' }), act: p => undoneSaid(p, 'Not sent. The coordinator stopped it before the agent got it.', 'Send again', 'Edit')},
  'undone-away': {...undone([...talk, WISH, byPhone, ['done', {}]], {by: 'phone'}, d => { d.state.computers[0].online = false }), act: p => undoneSaid(p, 'Not sent. You stopped it before the agent got it. You can send it again when desktop is back.', 'Edit')},
  'undone-long': {...undone([...talk, ['user', {id: 'm1', text: long + ' ' + words, files: [{id: 'f1', name: 'photo.png', size: 90000, type: 'image/png'}, {id: 'f2', name: long.replaceAll(' ', '-') + '.txt', size: 1200}]}], ['stopped', {text: 'the file "' + long + '" did not reach the agent, so it did not start; send this again'}]], {}, d => { d.state.sessions[2].state = 'failed' }), act: p => p.locator('.fell').scrollIntoViewIfNeeded()},
  // Two waited, and each keeps its own line until it is sent.
  'undone-two': {at: 's/s3', both: true, talk: [...talk, WISH, ['user', {id: 'm2', text: 'And then the start page.'}], byPhone, ['done', {}], ['done', {}]], data: d => { const n = talk.length; Object.assign(d.state.sessions[2], {prs: [], state: 'idle', now: ended(''), undone: [{seq: n + 1, end: n + 4, by: 'phone'}, {seq: n + 2, end: n + 5, by: 'phone'}]}) }, act: async p => {
    const order = await p.locator('#log').evaluate(l => [...l.children].filter(e => e.matches('.u, .fell, .end') && e.offsetParent).slice(-4).map(e => e.className.split(' ')[0]).join()); if (order !== 'u,halt,u,halt') throw new Error('they stand as ' + order);
  }},
  'undone-again': {...undone([...talk, WISH, byPhone, ['done', {}]], {by: 'phone'}), act: async p => {
    await listens(p); await p.getByRole('button', {name: 'Send again'}).evaluate(b => { b.click(); b.click(); b.nextSibling.click() }); await calm(p);
    const went = await p.evaluate(() => window.went.map(x => { const [u, b] = [x.slice(0, x.indexOf(' ')), JSON.parse(x.slice(x.indexOf(' ')))]; return [u, b.again, b.text, b.files, !!b.id, !!b.model].join() }).join(' + ')), want = `/api/sessions/s3/messages,${talk.length + 1},,,true,true`;
    if (went !== want) throw new Error(`sent: ${went}, not ${want}`);
    await tells(p, {state: 'running', undone: undefined}, ['user', {id: 'm9', text: WISH[1].text}]); await p.locator('.fell').waitFor({state: 'detached'});
    if ((await p.locator('#log .end').last().textContent()) !== 'Stopped') throw new Error('nothing says how the first one ended');
  }},
  'undone-again-refused': {...undone([...talk, WISH, byPhone, ['done', {}]], {by: 'phone'}), act: async p => {
    await listens(p, 'photo.png is not on the server any more. Choose Edit to send it without that file'); await p.getByRole('button', {name: 'Send again'}).click();
    await p.locator('.fell [role=alert]', {hasText: 'Not sent. photo.png is not on the server any more.'}).waitFor(); if (await p.getByRole('button', {name: 'Send again'}).isDisabled()) throw new Error('it cannot be tried again');
  }},
  // A Stop that did not arrive, and then how its message ended: never both of one message.
  'undone-unheard': {at: 's/s3', both: true, talk: [...talk, WISH, byPhone], data: d => { Object.assign(d.state.sessions[2], {prs: [], state: 'running', unheard: true}) }, act: async p => {
    const late = p.getByRole('status').filter({hasText: 'Stop did not arrive yet'}); await late.waitFor(); if (await p.locator('.fell').count()) throw new Error('it says already how the message ended');
    await p.evaluate(([seq, end]) => { on.steps({session: 's3', events: [{seq: end, at: Date.now(), kind: 'done'}]}); on.session({...rowOf('s3'), state: 'idle', unheard: undefined, undone: [{seq, end, by: 'phone'}]}) }, [talk.length + 1, talk.length + 3]);
    await undoneSaid(p, 'Not sent. You stopped it before the agent got it.', 'Send again', 'Edit'); if (await late.count()) throw new Error('it still says that Stop did not arrive');
  }},
  // One Stop can be about two: this one never left the server, and the one before it is with the app.
  'undone-beside-unheard': {...undone([...talk, ['user', {id: 'm0', text: 'Look at the order button first.'}], WISH, byPhone, ['done', {}]], {by: 'phone'}, d => { Object.assign(d.state.sessions[2], {state: 'running', unheard: true}) }), act: async p => {
    const late = p.getByRole('status').filter({hasText: 'desktop does not answer. The Stop for what the agent is doing now did not arrive yet, and goes on trying.'}), now = more => p.evaluate(more => on.session({...rowOf('s3'), ...more}), more), says = () => undoneSaid(p, 'Not sent. You stopped it before the agent got it.', 'Send again', 'Edit');
    await late.waitFor(); await says(); await now({unheard: false}); await late.waitFor({state: 'detached'}); await says(); await now({undone: null}); await p.locator('.fell').waitFor({state: 'detached'});
    await now({unheard: true, undone: await p.evaluate(() => [{seq: ses.last - 2, end: ses.last, by: 'phone'}])}); await late.waitFor(); await says();
  }},
  // Edit keeps what is typed there already, and a second press adds nothing.
  'undone-edit': {...undone([...talk, ['user', {id: 'm1', text: WISH[1].text, files: [{id: 'f1', name: 'list.txt', size: 7}, {id: 'gone', name: 'photo.png', size: 9}]}], byPhone, ['done', {}]], {by: 'phone'}), act: async p => {
    await p.evaluate(() => { const real = fetch; window.fetch = async (u, o) => /files\/f1$/.test(u) ? new Response('made up') : /files\/gone$/.test(u) ? new Response('this file is gone', {status: 404}) : real(u, o) });
    await p.getByLabel('Message', {exact: true}).fill('Only on a small one.'); const edit = p.getByRole('button', {name: 'Edit', exact: true});
    for (let i = 0; i < 2; i++) { await edit.click(); await p.locator('.fell [role=alert]', {hasText: 'photo.png is not on the server any more. The rest is in the box.'}).waitFor(); await inBox(p, WISH[1].text + '\n\nOnly on a small one.') }
    if (await p.locator('.att .chip').count() !== 1) throw new Error('the files are not in the box');
    if (await p.evaluate(() => JSON.parse(localStorage.getItem('draft/s3'))) !== WISH[1].text + '\n\nOnly on a small one.') throw new Error('the device does not keep it');
  }},
  // With too many files in the box already, the line under the message names those that did not come back.
  'undone-edit-full': {...undone([...talk, ['user', {id: 'm1', text: WISH[1].text, files: [1, 2, 3, 4].map(n => ({id: 'f' + n, name: `list-${n}.txt`, size: 7}))}], byPhone, ['done', {}]], {by: 'phone'}), act: async p => {
    await p.evaluate(() => { const real = fetch; window.fetch = async (u, o) => /files\/f\d$/.test(u) ? new Response('made up') : real(u, o) });
    await p.getByLabel('Files to add').setInputFiles([1, 2, 3, 4, 5, 6, 7, 8].map(n => ({name: `note-${n}.txt`, mimeType: 'text/plain', buffer: Buffer.from('made up')})));
    const edit = p.getByRole('button', {name: 'Edit', exact: true}), says = p.locator('.fell [role=alert]'); await edit.click();
    await says.filter({hasText: 'Left out: list-3.txt, list-4.txt, because a message takes at most 10 files. The rest is in the box.'}).waitFor();
    await p.getByRole('button', {name: 'Remove note-1.txt'}).click(); await edit.click();
    await says.filter({hasText: 'Left out: list-4.txt, because'}).waitFor(); await inBox(p, WISH[1].text);
  }},
  // Messages that the agent did not read yet: in the strip, and not in the conversation too.
  'waiting-one': {...unreadBy([[SAT]]), act: async p => { await stripIs(p, 'Not sent yet | Claude reads this when this step is done.', SAT); await stripHas(p, 'Send now', 'Change', 'Remove'); await inLog(p, SAT, 0) }},
  'waiting-three': {...unreadBy([[SAT], [PHONE], ['One more thing: name the customer in the confirmation too, with the bread, how many and the day. Say as well that they can cancel until the evening before.']]), act: async p => {
    await strip(p).waitFor(); await p.keyboard.press('Tab'); await strip(p).locator('.t').focus(); for (const name of ['Send now', 'Change', 'Remove', 'Change', 'Remove']) { await p.keyboard.press('Tab'); const is = await p.evaluate(() => document.activeElement.title || document.activeElement.textContent); if (is !== name) throw new Error(`the keyboard comes at ${is}, not ${name}`) }
    await p.keyboard.press('Enter'); await calm(p); await strippedAre(p, 'back w2'); if (!await p.evaluate(() => !!document.activeElement.closest('.wm'))) throw new Error('the focus is gone');
    await waitsNext(p, {unread: [{id: 'w1', seq: 25, back: true, now: true}, {id: 'w3', seq: 27, back: true, now: true}]}, ['back', {id: 'w2', ok: true, by: 'phone'}]); await stripHas(p, 'Send now', 'Change', 'Remove', 'Change', 'Remove'); await inLog(p, PHONE, 0); await strip(p).getByText('2 not sent yet').waitFor();
    if (await p.getByLabel('Message', {exact: true}).inputValue()) throw new Error('what was removed came in the box');
  }},
  'waiting-long': {...unreadBy([[long + '. ' + 'It has many words in it. '.repeat(30)], ['https://example.com/' + 'a-long-address-'.repeat(20)]]), act: p => stripHas(p, 'Send now', 'Change', 'Remove', 'Change', 'Remove')},
  'waiting-files': {...unreadBy([['This is how the cake looks. Put this picture on top.', {}, {files: [{id: 'i1', name: 'cake.png', size: 9000, type: 'image/png'}]}], ['', {}, {files: [{id: 'f2', name: 'prices.csv', size: 700}, {id: 'f3', name: 'a-file-with-a-name-that-is-really-too-long-for-a-phone.txt', size: 70}]}]]), act: async p => {
    await stripIs(p, '2 not sent yet | Claude reads them when this step is done.', 'This is how the cake looks. Put this picture on top.', 'prices.csv, a-file-with-a-name-that-is-really-too-long-for-a-phone.txt'); await p.waitForFunction(() => document.querySelector('.wm img').naturalWidth > 0);
  }},
  // Send now goes once, for all of them, and the strip says so until the model read them.
  'waiting-now': {...unreadBy([[SAT], [PHONE]]), act: async p => {
    await stripRests(p); await strip(p).getByRole('button', {name: 'Send now'}).evaluate(b => { b.click(); b.click() }); await calm(p); await strippedAre(p, 'now w1,w2');
    await waitsNext(p, {unread: [{id: 'w1', seq: 25, sending: true}, {id: 'w2', seq: 26, sending: true}]}); await stripIs(p, '2 not sent yet | One moment, Claude lets go of its step.', SAT, PHONE); await stripHas(p);
  }},
  'waiting-read': {...unreadBy([[SAT], [PHONE]]), act: async p => {
    await strip(p).waitFor(); await waitsNext(p, {unread: [{id: 'w2', seq: 26, back: true, now: true}]}, ['result', {id: 'b5', ok: true, text: 'ok'}], ['read', {id: 'w1'}], ['text', {text: 'I will say so on the page.'}], ['tool', {id: 'b6', tool: 'Edit', text: 'src/pick-up.js', detail: 'src/pick-up.js'}]);
    await stripIs(p, 'Not sent yet | Claude reads this when this step is done.', PHONE); await inLog(p, SAT, 1, 'npm test'); await inLog(p, PHONE, 0);
    // One that waits for a turn of its own stands where that begins, also after loading again.
    await waitsNext(p, {}, ['result', {id: 'b6', ok: true}], ['done', {ms: 9000}], ['got', {id: 'w2', ok: true}], ['text', {text: 'The number is there.'}]); await strip(p).waitFor({state: 'hidden'}); await inLog(p, PHONE, 1, 'Done in 9s'); await inLog(p, SAT, 1, '2 steps');
  }},
  'waiting-read-loaded': {strip: true, at: 's/s3', page: 5, talk: [...talk, ['user', {id: 'w1', text: SAT}], ['user', {id: 'w2', text: PHONE}], ...tool('b1', 'Read', 'a.md', true), ...tool('b2', 'Read', 'b.md', true), ['read', {id: 'w1'}], ['text', {text: 'I will say so on the page.'}], ['done', {ms: 9000}], ['got', {id: 'w2', ok: true}], ['text', {text: 'The number is there.'}], ['done', {ms: 3000}]], data: d => { d.state.sessions[2].state = 'idle' }, act: async p => {
    await p.locator('#log > .u', {hasText: SAT}).waitFor(); await inLog(p, SAT, 1, '2 steps'); await inLog(p, PHONE, 1, 'Done in 9s'); if (await strip(p).isVisible()) throw new Error('it still waits');
  }},
  // The words of one that waits can be further back than the steps that came in.
  'waiting-far': {...unreadBy([[SAT]]), talk: [...talk, ['user', {id: 'w1', text: SAT}], ...Array.from({length: 40}, (_, i) => tool('z' + i, 'Read', `part-${i}.md`, true)).flat()], page: 20, data: d => { Object.assign(d.state.sessions[2], {state: 'running', prs: [], now: doing(6, 'Read', 'part-39.md', 4), unread: [{id: 'w1', seq: talk.length + 1, back: true, now: true}]}) }, act: p => stripIs(p, 'Not sent yet | Claude reads this when this step is done.', SAT)},
  // Send now takes an open question away, and says so first. It is no answer, and nothing is pressed for somebody who meant the question.
  'waiting-asks': {...unreadBy([['Send no test mail yet, the address is wrong.']], d => { d.state.sessions[2].state = 'asking' }, 's3', asks()), act: async p => {
    await stripIs(p, 'Not sent yet | Claude reads this after your answer to the question. Send now withdraws the open question.', 'Send no test mail yet, the address is wrong.');
    if (await p.locator('.ask .wm, .wm .ask').count() || !/withdraws the open question/.test(await p.evaluate(() => document.getElementById(document.querySelector('.wm .main').getAttribute('aria-describedby')).textContent))) throw new Error('it looks as an answer');
    await waitsNext(p, {unread: []}); await strip(p).waitFor({state: 'hidden'}); await p.locator('.ask').getByRole('button', {name: 'Approve', exact: true}).click(); if (await p.evaluate(() => window.answers)) throw new Error('a press right after the strip went counts'); await waitsNext(p, {unread: [{id: 'w1', seq: 15, back: true, now: true}]});
    await strip(p).getByRole('button', {name: 'Send now'}).click(); await strippedAre(p); await inStrip(p, 'Send now'); await calm(p); await strippedAre(p, 'now w1'); if (await p.evaluate(() => window.answers)) throw new Error('it went as an answer');
    await waitsNext(p, {unread: [{id: 'w1', seq: 15, back: true, now: true}]});
  }},
  'waiting-writing': {...unreadBy([['Make the answer shorter, only the points.']]), act: async p => { await p.evaluate(() => on.delta({session: 's3', text: 'The order page is ready. Customers choose the bread and the day'})); await stripIs(p, 'Not sent yet | Claude reads this when its answer is done.', 'Make the answer shorter, only the points.') }},
  'waiting-given': {...unreadBy([[SAT, {given: true, back: false}]], d => { Object.assign(d.state.sessions[2], {account: 'a3', model: 'g1'}) }), act: async p => { await stripIs(p, 'Not sent yet | Codex has this already, and reads it after this step. It cannot be changed any more.', SAT); await stripHas(p, 'Send now') }},
  'waiting-model': {...unreadBy([['Let Sonnet look at the texts.', {why: 'model', now: false}, {model: 'm2'}], [PHONE, {why: 'behind', now: false}]]), act: async p => {
    await stripIs(p, '2 not sent yet | This is for another model, account or effort. It begins when this turn is done.', 'Let Sonnet look at the texts.', PHONE + ' | This goes after the one before it.'); await stripHas(p, 'Change', 'Remove', 'Change', 'Remove');
  }},
  'waiting-mixed': {...unreadBy([[SAT], ['/compact', {why: 'command', now: false}], [PHONE, {taking: true, back: false, now: false}]]), act: async p => {
    await stripIs(p, '3 not sent yet | Claude reads them when this step is done.', SAT, '/compact | A command begins when this turn is done.', PHONE + ' | It is being taken back.'); await stripHas(p, 'Send now', 'Change', 'Remove', 'Change', 'Remove'); await inStrip(p, 'Send now'); await strippedAre(p, 'now w1'); await waitsNext(p, {unread: [{id: 'w1', seq: 25, back: true, now: true}, {id: 'w2', seq: 26, why: 'command', back: true}, {id: 'w3', seq: 27, taking: true}]});
  }},
  // An older app: only that it waits, and nothing to press. And an older server, that does not say what waits.
  'waiting-old': {...unreadBy([[SAT, {why: 'older', back: false, now: false}]]), act: async p => { await stripIs(p, 'Not sent yet | Claude reads this when its turn ends.', SAT); await stripHas(p) }},
  'waiting-old-server': {...unreadBy([[SAT]], d => { delete d.state.sessions[2].unread }), act: async p => { await inLog(p, SAT, 1); if (await strip(p).isVisible()) throw new Error('it shows a strip') }},
  // Without a connection it stays here, and nothing of it is at the server.
  'waiting-no-line': {...unreadBy([]), act: async p => {
    await offLine(p); await typed(p, SAT); await stripIs(p, 'Not sent yet | No connection. It is only on this device. It goes by itself once there is one.', SAT); await stripHas(p, 'Change', 'Remove');
    await p.getByLabel('Files to add').setInputFiles(mayPut); await typed(p, PHONE); await stripIs(p, '2 not sent yet | No connection. They are only on this device. They go by themselves once there is one.', SAT, PHONE); if (await p.evaluate(() => window.wrote)) throw new Error('something went');
    await inStrip(p, 'Remove: ' + SAT); await stripHas(p, 'Change', 'Remove'); await inStrip(p, 'Change: ' + PHONE); await inBox(p, PHONE); await p.locator('.cmp .chip', {hasText: 'cake.png'}).waitFor(); await strip(p).waitFor({state: 'hidden'}); await typed(p, PHONE);
  }},
  'waiting-no-line-behind': {...unreadBy([[SAT]]), act: async p => { await offLine(p); await typed(p, PHONE); await stripIs(p, '2 not sent yet | This device has no connection, so it can have been read already.', SAT, PHONE + ' | No connection. It is only on this device. It goes by itself once there is one.'); await stripHas(p, 'Change', 'Remove') }},
  'waiting-refused': {...unreadBy([]), act: async p => {
    await offLine(p); await typed(p, SAT); await typed(p, PHONE); await p.evaluate(() => { window.sendsNow = [409, 'the folder of this session is not linked on that computer any more; link it again to go on']; setOnline(true) });
    await strip(p).getByText('Not sent. The folder of this session').waitFor(); await stripHas(p, 'Send again', 'Change', 'Remove', 'Change', 'Remove'); if (await p.evaluate(() => wrote.length) !== 1) throw new Error('the next one went without the first');
  }},
  'waiting-away': {...unreadBy([[SAT]], d => { d.state.computers[0].online = false }), act: async p => { await stripIs(p, 'Not sent yet | desktop is not reachable. It goes along when it is back.', SAT); await stripHas(p, 'Send now', 'Change', 'Remove') }},
  'waiting-away-asks': {...unreadBy([[SAT]], d => { d.state.sessions[2].state = 'asking'; d.state.computers[0].online = false }, 's3', asks()), act: async p => { await stripIs(p, 'Not sent yet | desktop is not reachable. It goes along when it is back. Send now withdraws the open question.', SAT); await stripHas(p, 'Send now', 'Change', 'Remove') }},
  'waiting-late': {...unreadBy([[SAT, {sending: true, late: true, back: false, now: false}]], d => { d.state.computers[0].online = false }), act: async p => { await stripIs(p, 'Not sent yet | Send now did not arrive yet: desktop does not answer. Workmate goes on trying.', SAT); await stripHas(p) }},
  // Somebody was first, or the model read it just before: nothing happened, and what is true shows.
  'waiting-too-late': {...unreadBy([[SAT], [PHONE]]), act: async p => {
    await p.evaluate(() => { window.stripNo = 'the agent has read this already, or somebody took it back' }); await inStrip(p, 'Remove: ' + SAT); await p.getByRole('status').getByText('The agent has read this already, or somebody took it back.').waitFor(); await stripHas(p, 'Send now', 'Change', 'Remove', 'Change', 'Remove');
    await p.evaluate(() => { window.stripNo = '' }); await inStrip(p, 'Change: ' + PHONE); await calm(p); await waitsNext(p, {unread: [{id: 'w1', seq: 25, back: true, now: true}]}, ['read', {id: 'w2'}]); // the server gives no step back after it
    const late = p.getByRole('status').getByText('Too late: the agent read this just before. It stands in the conversation now.'); await late.waitFor(); await inLog(p, PHONE, 1); await inBox(p, '');
    await p.evaluate(() => tellWait('')); await inStrip(p, 'Remove: ' + SAT); await calm(p); await waitsNext(p, {unread: []}, ['read', {id: 'w1'}]); await late.waitFor(); await inLog(p, SAT, 1);
  }},
  // Change waits until it is back. Then its words, its files and its model are at the message box.
  'waiting-change': {...unreadBy([[SAT, {why: 'model', now: false}, {model: 'm2', files: [{id: 'i1', name: 'cake.png', size: 9, type: 'image/png'}]}], [PHONE]]), act: async p => {
    await p.evaluate(() => { const real = fetch; window.fetch = async (u, o) => /files\/i1$/.test(u) ? new Response('made up') : real(u, o) }); await p.getByLabel('Message', {exact: true}).fill('And on Sunday?'); await inStrip(p, 'Change: ' + SAT); await calm(p); await strippedAre(p, 'back w1'); await inBox(p, 'And on Sunday?');
    await waitsNext(p, {unread: [{id: 'w2', seq: 26, back: true, now: true}]}, ['back', {id: 'w1', ok: true, by: await p.evaluate(() => me.name)}]); await calm(p); await inBox(p, SAT + '\n\nAnd on Sunday?'); await p.locator('.cmp .chip', {hasText: 'cake.png'}).waitFor(); await p.getByRole('button', {name: /^Sonnet 5.6/}).waitFor(); await inLog(p, SAT, 0);
    if (await p.evaluate(() => localStorage.getItem('change/s3'))) throw new Error('it would come once more');
  }},
  // The page is loaded again before it is back. Then only its file is not there any more.
  'waiting-change-loaded': {...unreadBy([[SAT, {why: 'model', now: false}, {model: 'm2', files: [{id: 'i1', name: 'cake.png', size: 9, type: 'image/png'}]}], [PHONE]]), act: async p => {
    await p.getByLabel('Message', {exact: true}).fill('And on Sunday?'); await inStrip(p, 'Change: ' + SAT); await calm(p); await strippedAre(p, 'back w1'); await p.reload(); await strip(p).waitFor(); await p.waitForFunction(() => ses.synced); await calm(p); await inBox(p, 'And on Sunday?');
    await waitsNext(p, {unread: [{id: 'w2', seq: 26, back: true, now: true}]}, ['back', {id: 'w1', ok: true, by: await p.evaluate(() => me.name)}]); await calm(p); await inBox(p, SAT + '\n\nAnd on Sunday?'); await p.getByRole('status').getByText('cake.png has to be added again. The rest is in the box.').waitFor(); await p.getByRole('button', {name: /^Sonnet 5.6/}).waitFor(); await inLog(p, SAT, 0);
    if (await p.evaluate(() => localStorage.getItem('change/s3'))) throw new Error('it would come once more');
  }},
  // Two pages of one browser. What was removed or changed in one does not go from the other, and does not come back in what the device keeps.
  'waiting-two-pages': {...unreadBy([]), act: async (p, on, another) => {
    await offLine(p); await typed(p, SAT); await typed(p, PHONE); const q = await another(); await strip(q).waitFor(); await inStrip(q, 'Remove: ' + SAT); await inStrip(q, 'Change: ' + PHONE); await inBox(q, PHONE); await strip(q).waitFor({state: 'hidden'}); await strip(p).waitFor({state: 'hidden'});
    await typed(p, 'And on Sunday?'); const kept = await p.evaluate(() => load('out/s3', []).map(x => x.body.text).join(' | ')); if (kept !== 'And on Sunday?') throw new Error('the device keeps ' + kept);
    await p.evaluate(() => { window.sendsNow = ''; setOnline(true) }); await p.waitForFunction(() => window.wrote); await p.waitForTimeout(300); await wroteTo(p, 's3 | itself | And on Sunday?'); await wroteTo(q);
  }},
  // The same without a word of the browser about it, just before the first page tries again.
  'waiting-two-pages-try': {...unreadBy([]), act: async p => {
    await offLine(p); await typed(p, SAT); await typed(p, PHONE); await p.evaluate(text => { keep('out/s3', load('out/s3').filter(x => x.body.text !== text)); window.sendsNow = ''; setOnline(true) }, SAT); await p.waitForFunction(() => window.wrote); await p.waitForTimeout(300); await wroteTo(p, 's3 | itself | ' + PHONE);
  }},
  // One that is on its way from one page cannot be changed or removed in the other: it can be at the server.
  'waiting-two-pages-sent': {...unreadBy([]), act: async (p, on, another) => {
    await offLine(p); await typed(p, SAT); const q = await another(); await strip(q).waitFor(); await q.waitForFunction(() => ses.synced); await calm(q); await stripHas(q, 'Send again', 'Change', 'Remove'); await holdsAnswer(p); await p.evaluate(() => setOnline(true)); await p.waitForFunction(() => window.names.length === 1); await calm(q); await stripHas(q, 'Send again');
  }},
  // Change in one page, and the words came back in the other, which sent them. They do not come back in the first as well.
  'waiting-two-pages-change': {...unreadBy([[SAT]]), act: async (p, on, another) => {
    const back = async p => waitsNext(p, {unread: []}, ['back', {id: 'w1', ok: true, by: await p.evaluate(() => me.name)}]);
    await inStrip(p, 'Change: ' + SAT); await calm(p); await strippedAre(p, 'back w1'); await leavesTo(p, 's2'); const q = await another(); await strip(q).waitFor(); await back(q); await inBox(q, SAT); await typed(q, SAT + ' Also on Sunday.');
    await leavesTo(p, 's3'); await back(p); await calm(p); await p.waitForTimeout(100); await inBox(p, ''); await inLog(p, SAT, 0);
  }},
  // A file for the next message stays when the answer to this one gets lost.
  'waiting-lost-file': {...unreadBy([]), act: async p => {
    await holdsAnswer(p); await p.getByLabel('Message', {exact: true}).fill(PHONE); await press('Send')(p); await p.waitForFunction(() => window.names.length === 1); await p.getByLabel('Files to add').setInputFiles(mayPut); await sameName(p, 2); await inBox(p, ''); await p.locator('.cmp .chip', {hasText: 'cake.png'}).waitFor();
  }},
  // The line above the strip moves the question too, when it comes and when it goes. A press right after that was not meant for it.
  'waiting-tell-asks': {...unreadBy([[SAT]], d => { d.state.sessions[2].state = 'asking' }, 's3', asks()), act: async p => {
    for (const text of ['The agent has read this already, or somebody took it back.', '']) { await stripRests(p); await p.waitForFunction(() => performance.now() - movedAt.strip > 520); if (await tapsApprove(p, text)) throw new Error(`a press right after the line ${text ? 'came' : 'went'} counts`) }
    await p.waitForTimeout(550); if (await tapsApprove(p) !== 1) throw new Error('the question cannot be answered, so this proves nothing');
  }},
  // An answer to a choice that was taken back: the choice waits again, in its line, in the tray and in the thread, and takes one answer.
  'waiting-choice-again': {...leaving([photo, friday]), strip: true, act: async p => {
    const box = tray(p).locator('.w', {hasText: photo.question}); await opensChoice(p); await pickIn(box, ADV).click(); await tray(p).getByText('You said: ' + SMALL).waitFor(); await clinesAre(p, `${photo.question} | You said: ${SMALL} | order-button.html`, friday.question + ' | Answer');
    await takesAnswerBack(p, 'c1'); await clinesAre(p, photo.question + ' | Answer', friday.question + ' | Answer'); await optionsIn(box, photo.options[0], ADV, 'Both', OWN); if (await tray(p).getByText('You said').count() || await p.locator('#log .u', {hasText: SMALL}).count()) throw new Error('the answer still stands there');
    await rests(p); await pickIn(box, 'Both').click(); await tray(p).getByText('You said: Both').waitFor(); await chosenAre(p, 's0 | c1 | ' + SMALL, 's0 | c1 | Both'); await takesAnswerBack(p, 'c1'); await optionsIn(box, photo.options[0], ADV, 'Both', OWN);
  }},
  'waiting-choice-again-thread': {...leaving([photo, friday]), strip: true, at: 's/s3', act: async p => {
    await under(p).waitFor(); await rests(p); await pickIn(under(p), ADV).click(); await says(p, '#under', 'You said: ' + SMALL); await p.waitForTimeout(400); await takesAnswerBack(p, 'c1'); await optionsIn(under(p), photo.options[0], ADV, 'Both', OWN); if (await under(p).locator('.over').count()) throw new Error('it looks as if it is over');
  }},
  // A Stop: what waited stands at the end, and was not sent.
  'waiting-stopped': {...unreadBy([[SAT], [PHONE]]), act: async p => {
    await strip(p).waitFor(); await waitsNext(p, {state: 'idle', now: undefined, undone: [25, 26].map((seq, i) => ({seq, end: 29 + i, by: 'phone'}))}, ['halt', {by: 'phone'}], ['done', {ms: 9000}], ['back', {id: 'w1', ok: true, why: 'stopped'}], ['back', {id: 'w2', ok: true, why: 'stopped'}]); await strip(p).waitFor({state: 'hidden'});
    if (await p.locator('.fell').count() !== 2) throw new Error('not each says that it was not sent'); await inLog(p, SAT, 1, 'Stopped after 9s'); await inLog(p, PHONE, 1, 'Not sent. You stopped it before the agent got it.');
  }},
  // After loading the page it goes only after Send again. A file has to be added again.
  'waiting-reload': {...unreadBy([]), act: async p => {
    await offLine(p); await typed(p, SAT); await p.getByLabel('Files to add').setInputFiles(mayPut); await typed(p, PHONE); await p.reload(); await strip(p).waitFor(); await p.waitForFunction(() => online && ses.synced); await calm(p);
    await stripIs(p, '2 not sent yet | They are only on this device.', SAT + ' | It is only on this device, until you press Send again.', PHONE + ' | cake.png | Only on this device. cake.png has to be added again. Press Change for that.'); await stripHas(p, 'Send again', 'Change', 'Remove', 'Change', 'Remove'); if (await p.evaluate(() => window.wrote)) throw new Error('it went by itself');
  }},
  'waiting-coordinator': {...unreadBy([[SAT]], null, 's0', crewTalk), act: async p => { await stripIs(p, 'Not sent yet | Claude reads this when this step is done.', SAT); await inLog(p, SAT, 0) }},
  'waiting-coordinator-reply': {...unreadBy([[SAT]], d => { for (const s of d.state.sessions) if (s.id === 's1') s.state = 'idle' }, 's0', replyTalk), act: async (p, on) => {
    await opensReply(p, 'Write a file hello.txt'); await calm(p); if (await strip(p).locator('.wl').isVisible() !== (on === 'window') || !await strip(p).getByRole('button', {name: 'Send now'}).isVisible()) throw new Error('the strip does not give way to the reply'); if (on === 'phone' && await strip(p).locator('.t').getAttribute('aria-expanded') !== 'false') throw new Error('it says that it is open');
  }},
  // The words under a reply go along with what is known of the thread, and never say that it still has to be read when it was.
  'waiting-told': {strip: true, at: 's/s0', data: replying(d => { Object.assign(one(d, 's3'), {state: 'running', now: {since: NOW - 50 * MIN}, unread: [{id: 'v1', seq: 12, back: true, now: true}]}) }), talk: [...replyTalk, toldTo('s3', 12, 'Is it done?', 130)], act: async p => {
    const line = p.locator('#log > .told .was'); await line.getByText('It reads this when its step is done.').waitFor(); await p.evaluate(() => on.session({...rowOf('s3'), unread: undefined})); await line.getByText('It reads this').waitFor({state: 'detached'}); await line.getByText('Is it done?').waitFor();
    await p.evaluate(() => on.session({...rowOf('s3'), unread: [{id: 'v1', seq: 12, why: 'older'}]})); await line.getByText('It reads this when its turn ends.').waitFor();
  }},
  // On a low screen it is one line with Send now, that unfolds. The question that goes away stays said.
  'waiting-low': {...unreadBy([['Send no test mail yet, the address is wrong.'], [PHONE]], d => { d.state.sessions[2].state = 'asking' }, 's3', asks()), on: 'phone', width: 390, height: 400, act: async p => {
    const all = [['the message', p.getByLabel('Message', {exact: true})], ['Send', p.getByRole('button', {name: 'Send', exact: true})], ['Send now', p.getByRole('button', {name: 'Send now'})]]; await strip(p).waitFor(); await wholeOn(p, ...all);
    if (await strip(p).locator('.wl').isVisible() || !await strip(p).getByText('Send now withdraws the open question').isVisible()) throw new Error('it is not one line with what Send now does'); await strip(p).locator('.t').click(); await strip(p).locator('.wl').waitFor(); await wholeOn(p, ...all); await strip(p).locator('.t').click(); await calm(p);
  }},
  'waiting-low-open': {...unreadBy([[SAT], [PHONE]]), on: 'phone', width: 390, height: 400, act: async p => { await strip(p).locator('.t').click(); await strip(p).locator('.wl').waitFor(); await wholeOn(p, ['the message', p.getByLabel('Message', {exact: true})], ['Send', p.getByRole('button', {name: 'Send', exact: true})], ['Send now', p.getByRole('button', {name: 'Send now'})]) }},
  // Why it was refused, or that there is no connection, stays said there: nothing else does.
  'waiting-low-refused': {...unreadBy([]), on: 'phone', width: 390, height: 540, act: async p => {
    const why = strip(p).locator('.why'), seen = async text => { for (const height of [540, 400]) { await p.setViewportSize({width: 390, height}); await calm(p); await why.getByText(text).waitFor(); await wholeOn(p, ['the reason', why], ['the message', p.getByLabel('Message', {exact: true})], ['Send', p.getByRole('button', {name: 'Send', exact: true})]) } };
    await offLine(p); await typed(p, SAT); await seen('No connection. It is only on this device.'); await p.evaluate(() => { window.sendsNow = [409, 'the folder of this session is not linked on that computer any more; link it again to go on']; setOnline(true) });
    await seen('Not sent. The folder of this session is not linked'); await wholeOn(p, ['Send again', p.getByRole('button', {name: 'Send again'})]);
  }},
  'waiting-unsure': {strip: true, at: 's/s3', act: async p => { await p.evaluate(() => { const real = fetch; window.fetch = (u, o) => /messages$/.test(u) ? Promise.reject(new TypeError('Failed to fetch')) : real(u, o) }); await p.getByLabel('Message', {exact: true}).fill('Is it done?'); await press('Send')(p); await strip(p).waitFor(); await inBox(p, ''); await stripIs(p, 'Not sent yet | The server gives no answer. It is only known to be on this device. Workmate goes on trying, and it goes only once.', 'Is it done?') }},
  'waiting-reply-lost': {strip: true, at: 's/s2', act: async p => {
    // The message arrives, but the answer to it does not: it goes again by itself, and is the same one.
    await p.evaluate(() => { const real = window.fetch, ids = window.ids = []; window.fetch = (url, o) => { if (!/\/messages$/.test(url)) return real(url, o); ids.push(JSON.parse(o.body).id); return ids.length === 1 ? Promise.reject(new TypeError('Failed to fetch')) : Promise.resolve(new Response(null, {status: 204})) } });
    const send = async () => { await p.getByLabel('Message', {exact: true}).fill('go on'); await p.getByRole('button', {name: 'Send', exact: true}).click(); await p.waitForTimeout(100) };
    await send(); await strip(p).waitFor({state: 'hidden'}); for (let i = 0; i < 2; i++) await send();
    const ids = await p.evaluate(() => window.ids);
    if (ids.length !== 4 || ids[0] !== ids[1] || new Set(ids).size !== 3 || !/^[a-z0-9]{10,40}$/.test(ids[0])) throw new Error('the names of the messages: ' + ids);
    // One that is in the conversation after all leaves the field, and its name is not used again.
    await p.getByLabel('Message', {exact: true}).fill('go on');
    const left = await p.evaluate(() => { keep('unsure', [[keyOf(`/api/sessions/${ses.id}/messages`, {text: 'go on'}, []), 'itarrived1', Date.now()]]); ses.said.set('itarrived1', {text: 'go on'}); ses.arrived(); return [load('unsure', []).length, document.querySelector('.cmp textarea').value].join() });
    if (left !== '0,') throw new Error('a message that did arrive stays: ' + left);
  }},
  // A message keeps the name that it went with, also if another view of the session cleared what the device kept, or nothing could be kept.
  'waiting-lost-elsewhere': {...unreadBy([]), act: async p => {
    await holdsAnswer(p); await p.getByLabel('Message', {exact: true}).fill(PHONE); await press('Send')(p); await p.waitForFunction(() => window.names.length === 1); await leavesTo(p, 's2'); await leavesTo(p, 's3');
    await p.evaluate(text => on.steps({session: 's3', events: [{seq: ses.last + 1, at: Date.now(), kind: 'user', id: names[0], text, by: 'phone'}]}), PHONE); if (await p.evaluate(() => load('unsure', []).length)) throw new Error('the name is still kept, so this proves nothing');
    await sameName(p); await inLog(p, PHONE, 1); await inBox(p, ''); if (await strip(p).isVisible()) throw new Error('it still waits');
  }},
  'waiting-lost-unstored': {...unreadBy([]), act: async p => {
    await storesNothing(p); await holdsAnswer(p); await p.getByLabel('Message', {exact: true}).fill(PHONE); await press('Send')(p); await p.waitForFunction(() => window.names.length === 1); await sameName(p, 2); await inBox(p, '');
  }},
  // It is sent once more in the other view while the first answer is still out: one message, with one name.
  'waiting-lost-again': {...unreadBy([]), act: async p => {
    await holdsAnswer(p); await p.getByLabel('Message', {exact: true}).fill(PHONE); await press('Send')(p); await p.waitForFunction(() => window.names.length === 1); await leavesTo(p, 's2'); await leavesTo(p, 's3');
    await p.evaluate(() => setOnline(false)); await inBox(p, PHONE); await press('Send')(p); await strip(p).waitFor(); await p.evaluate(() => failsNow()); await calm(p); await stripIs(p, 'Not sent yet | No connection. It is only on this device. It goes by itself once there is one.', PHONE); await stripHas(p);
    await p.evaluate(() => setOnline(true)); await p.waitForFunction(() => window.names.length === 2); await sameName(p, 2);
  }},
  // What is known of the conversation since then counts only if the message was not on its way any more.
  'waiting-lost-late': {...unreadBy([]), act: async p => {
    await offLine(p); await typed(p, PHONE); await stripHas(p, 'Change', 'Remove'); await holdsAnswer(p); await p.evaluate(() => setOnline(true)); await p.waitForFunction(() => window.names.length === 1);
    await p.evaluate(() => { on.partial({session: 's3', text: ''}); failsNow() }); await calm(p); await stripHas(p); await sameName(p, 2);
  }},
  // It arrived, and the page was loaded again before it knew that. So many steps later it reads back, and does not offer the words as new.
  'waiting-arrived-far': {...far([]), act: async p => {
    await p.evaluate(([text, last]) => keep('out/s3', [{id: 'w1', body: {text}, at: Date.now(), last, tried: 5, files: []}]), [SAT, talk.length]); await holdsSteps(p, true); await stripIs(p, 'Not sent yet | It is only on this device, until you press Send again.', SAT); await stripHas(p, 'Send again'); await p.evaluate(() => letsSteps()); await strip(p).waitFor({state: 'hidden'}); await inLog(p, SAT, 1); if (await strip(p).isVisible()) throw new Error('it is offered as not sent');
  }},
  // The same while not one step is there yet.
  'waiting-arrived-first': {strip: true, at: 's/s3', talk: [...talk, ['user', {id: 'w1', text: SAT, by: 'phone'}]], act: async p => {
    await p.evaluate(([text, last]) => keep('out/s3', [{id: 'w1', body: {text}, at: Date.now(), last, tried: 5, files: []}]), [SAT, talk.length]); await holdsSteps(p, false); await stripHas(p, 'Send again'); await p.evaluate(() => letsSteps()); await strip(p).waitFor({state: 'hidden'}); await inLog(p, SAT, 1);
  }},
  // After a Stop it stands in the conversation, also if its own step is further back than what is loaded.
  'waiting-stopped-far': {...far([['halt', {by: 'phone'}], ['done', {ms: 9000}], ['back', {id: 'w1', ok: true, why: 'stopped'}]], (s, end) => { Object.assign(s, {state: 'idle', now: undefined, undone: [{seq: talk.length + 1, end, by: 'phone'}]}) }), act: async p => {
    const is = async () => { await p.locator('.fell').waitFor(); await inLog(p, SAT, 1, 'Stopped after 9s'); const under = await p.locator('.fell').evaluateAll(l => l.map(d => d.previousElementSibling.textContent)); if (under.join() !== SAT) throw new Error('Not sent stands under ' + under); if (await strip(p).isVisible()) throw new Error('it still waits') };
    await is(); await leavesTo(p, 's2'); await leavesTo(p, 's3'); await is();
  }},
  // Change was pressed, and it came back while nobody looked. Its words are in the box then, also if the device could not keep them.
  'waiting-change-far': {...far([['back', {id: 'w1', ok: true, by: 'phone'}], ...manyMore]), on: 'phone', act: async p => {
    await p.evaluate(text => keep('change/s3', {w1: {text, files: []}}), SAT); await p.reload(); await p.waitForFunction(() => document.querySelector('.cmp textarea')?.value); await inBox(p, SAT); await inLog(p, SAT, 0);
  }},
  'waiting-change-unstored': {...unreadBy([[SAT]]), act: async p => { await storesNothing(p); await inStrip(p, 'Change: ' + SAT); await calm(p); await strippedAre(p, 'back w1'); await waitsNext(p, {unread: []}, ['back', {id: 'w1', ok: true, by: await p.evaluate(() => me.name)}]); await calm(p); await inBox(p, SAT); await inLog(p, SAT, 0) }},
  // With the switch off all is as before: a message stands in the conversation at once, whatever the row says of it.
  'waiting-off': {...unreadBy([[SAT]]), strip: false, act: async p => {
    await inLog(p, SAT, 1, 'npm test'); await p.getByLabel('Message', {exact: true}).fill(PHONE); await press('Send')(p); await p.waitForFunction(() => window.wrote); await calm(p); await inBox(p, '');
    await waitsNext(p, {unread: [{id: 'w1', seq: 25, back: true, now: true}, {id: 'w2', seq: 26, back: true, now: true}]}, ['user', {id: 'w2', text: PHONE, by: 'phone'}], ['text', {text: 'I will say so on the page.'}], ['read', {id: 'w1'}], ['back', {id: 'w2', ok: true, by: 'phone'}]);
    await inLog(p, SAT, 1, 'npm test'); await inLog(p, PHONE, 1, SAT); await asBefore(p);
  }},
  'waiting-off-told': {at: 's/s0', data: replying(d => { Object.assign(one(d, 's3'), {state: 'running', now: {since: NOW - 50 * MIN}, unread: [{id: 'v1', seq: 12, back: true, now: true}]}) }), talk: [...replyTalk, toldTo('s3', 12, 'Is it done?', 130)], act: async p => {
    const line = p.locator('#log > .told .was'); await line.getByText('It reads this when its turn ends.').waitFor(); await p.evaluate(() => on.session({...rowOf('s3'), unread: undefined})); await calm(p); await line.getByText('It reads this when its turn ends.').waitFor(); await asBefore(p);
  }},
  // Without a connection it stays in the box, and goes only when somebody sends it once more. Nothing that is stored or in the address turns the rest on.
  'waiting-off-no-line': {...unreadBy([[SAT]]), strip: false, act: async p => {
    const kept = {joins: {c1: true}, 'out/s3': [{id: 'planted123', body: {text: 'planted'}, at: NOW, tried: 0, files: []}], 'change/s3': {w1: {text: 'planted'}}, WAITS: true, waits: true};
    await p.evaluate(kept => { for (const k in kept) keep(k, kept[k]) }, kept); await p.goto('http://workmate.example/?WAITS=true&waits=1#s/s3'); await inLog(p, SAT, 1);
    await offLine(p); await p.getByLabel('Message', {exact: true}).fill(PHONE); await press('Send')(p); await p.locator('#note', {hasText: 'it is not known whether this was sent. Send it once more: it only goes once.'}).waitFor(); await inBox(p, PHONE); await inLog(p, PHONE, 0);
    await p.evaluate(() => { window.sendsNow = ''; setOnline(true) }); await p.waitForTimeout(1300); await wroteTo(p, 's3 | itself | ' + PHONE); await inBox(p, PHONE);
    await press('Send')(p); await p.waitForFunction(() => wrote.length === 2); await calm(p); await inBox(p, ''); if (await p.evaluate(() => wrote[0].id !== wrote[1].id)) throw new Error('it is another message');
    const now = await p.evaluate(l => Object.fromEntries(l.map(k => [k, load(k)])), Object.keys(kept)); if (JSON.stringify(now) !== JSON.stringify(kept)) throw new Error('the page did something with ' + JSON.stringify(now)); await asBefore(p, true);
  }},
  // What is typed and does not get there says the same kind of words, and stays in the box.
  'unsent-refused': {at: 's/s3', both: true, act: async p => { await listens(p, 'this computer is not reachable'); await p.getByLabel('Message', {exact: true}).fill('Is it done?'); await press('Send')(p); await p.locator('#note', {hasText: 'Not sent. This computer is not reachable.'}).waitFor(); await inBox(p, 'Is it done?') }},
  'unsent-unsure': {at: 's/s3', act: async p => { await p.evaluate(() => { const real = fetch; window.fetch = (u, o) => /messages$/.test(u) ? Promise.reject(new TypeError('Failed to fetch')) : real(u, o) }); await p.getByLabel('Message', {exact: true}).fill('Is it done?'); await press('Send')(p); await p.locator('#note', {hasText: 'it is not known whether this was sent. Send it once more: it only goes once.'}).waitFor(); await inBox(p, 'Is it done?') }},
  'session-commands': {at: 's/s2', act: p => p.getByLabel('Message').fill('/')},
  'session-asks': {at: 's/s1', talk: asks()},
  // Older steps come in while a question is open. The ends of their turns close
  // the old questions, not this one.
  'session-asks-history': {at: 's/s1', past: [['user', {text: 'Is it clean?'}], ['ask', {id: 'p1', tool: 'Bash', text: 'git status'}], ['done', {ms: 4000}], ['user', {text: 'And now?'}], ['ask', {id: 'p2', tool: 'Bash', text: 'git diff'}]],
    talk: [['stopped', {text: 'the app was closed'}], ...asks()], act: async p => {
      await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await p.waitForFunction(() => ses.first === 1 && !ses.busy);
      const open = await p.evaluate(() => [...ses.asks].filter(([, d]) => d.matches('.ask') && [...d.querySelectorAll('button')].some(b => b.textContent === 'Approve')).map(([id]) => id).join());
      if (open !== 'q2') throw new Error('open after older steps came in: ' + (open || 'nothing'));
    }},
  // The question came before all the steps that are sent at first.
  'session-asks-far-back': {at: 's/s1', past: asks(), talk: Array.from({length: 6}, () => ['text', {text: words}]), act: p => p.getByRole('button', {name: 'Approve', exact: true}).waitFor({state: 'attached'})},
  'session-asks-more-rights': {at: 's/s1', talk: asks({here: true, tool: 'Setup', why: 'Rights only change after a person approves it', detail: 'webshop: agents, push: no to ask'})},
  'words': {at: 's/s2', talk: [['user', {text: 'What did you find?'}], ['text', {text: words}], ['done', {ms: 9000}]], act: async p => {
    // Nothing of it runs, is fetched, or leads somewhere it does not say.
    const got = await p.evaluate(() => [document.querySelectorAll('#log img, #log script').length, [...document.querySelectorAll('#log a')].map(a => a.href + a.parentElement.textContent.includes(` (${a.host})`)).join(' ')].join(' '));
    const want = '0 https://github.com/example/webshop/pull/12true https://example.com/a/pagefalse https://example.org/logintrue https://example.org/secret.pngtrue';
    if (got !== want) throw new Error('what an agent writes became: ' + got);
    if (/\*\*|\|--/.test(await p.locator('#log .a').first().innerText())) throw new Error('loose signs of markdown');
  }},
  'words-top': {at: 's/s2', talk: [['user', {text: 'What did you find?'}], ['text', {text: words}], ['done', {ms: 9000}]], act: p => p.locator('#log').evaluate(l => new Promise(r => requestAnimationFrame(() => { l.scrollTop = 0; r() })))},
  'words-coming-in': {at: 's/s3', talk: talk.slice(-1), act: async p => {
    // Piece by piece, no loose signs flash by, and the end is the same as in one go.
    const wrong = await p.evaluate(async words => {
      const s = ses, frame = () => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r)));
      for (let i = 0; i < words.length; i += 1) { partial(words.slice(0, i)); const t = [...s.partial.querySelectorAll('p, li, td, th, h3')].map(e => e.innerText).join(' '); if (/\*\*|^\||`/.test(t)) return 'loose signs at ' + JSON.stringify(words.slice(Math.max(0, i - 20), i)) }
      partial(''); for (let i = 0; i < words.length; i += 7) on.delta({session: s.id, text: words.slice(i, i + 7)});
      await frame(); const whole = s.partial.innerHTML; if (whole !== prose(words).innerHTML) return 'it ends up different';
      // Text made to be slow may not keep the page busy.
      const from = performance.now(); for (const x of ['**a ', '[a](', '`a ``', '*a _b ~~', '> ', '| ', '- '].map(x => x.repeat(20000)).concat('> '.repeat(500) + 'a', Array.from({length: 200}, (_, i) => ' '.repeat(i * 2) + '- a').join('\n'))) prose(x);
      const ms = performance.now() - from; if (ms > 3000) return 'slow: ' + Math.round(ms) + ' ms';
      partial(words.slice(0, words.indexOf('2. **Check') + 12)); const l = document.querySelector('#log'); l.scrollTop = l.scrollHeight;
    }, words);
    if (wrong) throw new Error(wrong);
  }},
  'code': {at: 's/s2', talk: [['user', {text: 'How do I build it?'}], ['text', {text: code}], ['done', {ms: 9000}]], act: async p => {
    // Each block gives exactly its code, and nothing moves or loses the focus.
    const wrong = await p.evaluate(async want => {
      const bad = [], must = (ok, what) => ok || bad.push(what), log = document.querySelector('#log'), all = [...log.querySelectorAll('.cp button')];
      let got; const real = document.execCommand; document.execCommand = () => { got = document.activeElement.value; return true };
      must(all.length === want.length && log.querySelectorAll('.a button').length === want.length, all.length + ' buttons');
      const high = log.scrollHeight;
      all.forEach((b, i) => {
        const wide = b.offsetWidth; b.focus(); b.click();
        must(got === want[i], 'copied ' + JSON.stringify(got)); must(document.activeElement === b, 'the focus is gone');
        must(b.textContent === 'Copied' && document.querySelector('#told').textContent === 'Copied', 'it does not say that it copied');
        must(b.offsetWidth === wide && b.scrollWidth <= b.clientWidth, 'the button changes its size');
        must(b.previousSibling.getBoundingClientRect().right <= b.getBoundingClientRect().left, 'the button covers the code');
      });
      must(log.scrollHeight === high, 'the page moves');
      // Coming in, also in a list: the same button stays and gives what is there.
      for (const [from, more, all] of [['```js\none', '\n\ttwo', 'one\n\ttwo'], ['- a\n  ```\n  one', '\n    two\n  ```\n- b', 'one\n  two']]) {
        partial(from); const b = ses.partial.querySelector('.cp button'); b.focus(); partial(from + more);
        must(b.isConnected && document.activeElement === b, 'the button is drawn again'); b.click(); must(got === all, 'coming in, copied ' + JSON.stringify(got));
      }
      partial('```js'); must(!ses.partial.querySelector('.cp button').checkVisibility({visibilityProperty: true}), 'a button without code'); partial('');
      document.execCommand = () => false; all[1].click(); must(all[1].textContent === 'Failed' && !document.querySelector('#note').hidden, 'it does not say that it failed');
      document.execCommand = real; note('');
      return bad;
    }, copies);
    if (wrong.length) throw new Error(wrong.join('; '));
    // The real clipboard, with the keyboard.
    await p.context().grantPermissions(['clipboard-read']).catch(() => {});
    const b = p.locator('.cp button').first(); await b.focus(); await p.keyboard.press('Enter');
    const real = await p.evaluate(() => navigator.clipboard?.readText());
    if (real != null && real.replaceAll('\r\n', '\n') !== copies[0]) throw new Error('on the clipboard: ' + JSON.stringify(real));
    await p.locator('#log').evaluate(l => { l.scrollTop = 0 });
  }},
  'steps': {at: 's/s2', talk: steps},
  'steps-open': {at: 's/s2', talk: steps, act: async p => { for (const n of [0, 1, 3]) await p.locator('.ln > button').nth(n).click() }},
  'far-run': {at: 's/s1', talk: asks({computer: 'c2', tool: 'Run', text: 'npm test', detail: 'npm test -- --run order-button --reporter dot --coverage --a-flag-that-goes-on-for-a-while\nin /home/me/webshop', why: 'This computer is set to ask first'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'far-read': {at: 's/s1', talk: asks({computer: 'c1', tool: 'Read', text: notes, detail: notes, why: 'The folder ' + notes + ' has a rule of its own'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'far-release': {at: 's/s1', talk: asks({computer: 'c2', tool: 'Run', text: 'npm publish', detail: 'on: laptop\nrun: npm publish --access public\nin: /home/me/webshop', why: 'This is a release to production: npm publish --access public'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'leave': {at: 's/s1', talk: [...steps, ...asks({tool: 'Leave', text: 'leave the sandbox', why: 'This session wants to leave the sandbox', detail: 'on: desktop\nThere is no wall outside the sandbox: this session leaves it and works with all your rights.\n\nIt begins with\nrun: npm test -- --run order-button --reporter dot --coverage --a-flag-that-goes-on-for-a-while\non: laptop\nin: /home/me/webshop\n\nsession: own server in ' + shop + '\n\nA yes counts for the whole session: after it, this session runs and starts commands, reads and sends files, and gives work to sessions outside the sandbox, without asking again. That is so on this computer, and on your other computers where agents go on by themselves too. It reaches everything there, and nobody looks first. It still asks for a release to production, for a folder with a rule of its own, and for a merge or a push to the main branch until you choose Always for that project. The yes ends with the session, when its account or model changes, or when you switch Use from sessions off on this computer. After a no it does not ask this again.\n\nThe agent says: The tests need a program that is not in the sandbox.'})], act: async p => { await p.getByText('May this session leave the sandbox?').first().waitFor(); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }); if (!await p.locator('.ask pre').evaluate(e => e.scrollTop === 0 && e.getBoundingClientRect().top >= document.querySelector('#log').getBoundingClientRect().top)) throw new Error('the warning is out of view') }},
  'leave-no': {at: 's/s1', talk: [...asks({tool: 'Leave', text: 'leave the sandbox', why: 'This session wants to leave the sandbox', detail: 'on: desktop'}), ['answer', {id: 'q2', by: 'phone'}]]},
  'let-out': {at: 's/s1', talk: [...asks({tool: 'Leave', text: 'leave the sandbox', why: 'This session wants to leave the sandbox', detail: 'on: desktop'}), ['answer', {id: 'q2', ok: true, by: 'phone'}], ['tool', {id: 'w1', tool: 'Workmate', text: 'let this go on without a question: run', detail: 'run: npm test\non: laptop\nin: /home/me/webshop'}], ['result', {id: 'w1', ok: true, text: 'Agents go on by themselves on this computer, also own server in ' + shop + '. A person let this session leave the sandbox. The computer that it is for can still ask, by its own setting and folders.'}]], act: async p => { await p.locator('.ln > button:visible').last().click(); await p.locator('.ln > button').last().click(); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }) }},
  'ask-kinds': {at: 's/s1', talk: asks({tool: 'Bash', text: 'mkdir', detail: 'command: mkdir -p /tmp/src && cd /tmp/src && for f in docs/a.md docs/b.md; do curl -fsSL "https://raw.example.com/x/$f"; done', kinds: ['run mkdir', 'site raw.example.com']}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-kinds-many': {at: 's/s2', talk: asks({tool: 'Bash', text: 'npm test', detail: 'command: npm run a-script-with-a-long-name && git fetch', kinds: ['run git fetch', 'run git log', 'run npm run a-script-with-a-long-name-that-goes-on-for-a-while', 'site raw.a-site-with-a-very-long-name.example.com', 'tool mcp__tickets__close_ticket', 'write']}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-files': {at: 's/s1', talk: asks({tool: 'Files', text: '2 files', detail: 'in: ' + notes + '\n\nplan.txt (changed)\nnew/tool (new, a program)\n\ndiff --git a/plan.txt b/plan.txt\n--- a/plan.txt\n+++ b/plan.txt\n@@ -1 +1,2 @@\n one\n+two\n\nThe agent says: The plan has a second step.', kinds: ['back']}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-kinds-github': {at: 's/s1', talk: asks({tool: 'GitHub', text: 'change an issue', detail: 'change an issue in me/webshop\nPATCH /repos/me/webshop/issues/7\n\nbody:\n    The button is too small on a phone.\n\nlabels:\n    ["bug"]', kinds: ['issues me/webshop', 'labels me/webshop']}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-land': {at: 's/s1', talk: asks({tool: 'Bash', text: 'gh pr merge 7', detail: 'command: gh pr merge 7 --squash', kinds: ['land example/webshop'], why: 'This can go live by itself'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-land-long': {at: 's/s1', talk: asks({tool: 'Merge', text: 'example/a-repository-with-a-name-that-is-really-too-long-for-a-phone#7', detail: 'example/a-repository-with-a-name-that-is-really-too-long-for-a-phone#7: Order button on small screens\nfrom: workmate/order-button\ninto: main\nchecks: passed', kinds: ['land example/a-repository-with-a-name-that-is-really-too-long-for-a-phone'], why: 'This can go live by itself'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-release': {at: 's/s1', talk: asks({tool: 'Bash', text: 'npm publish', detail: 'command: npm publish --access public', why: 'This is a release to production: npm publish --access public'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'folder-lands': {at: at(shop), data: d => { for (const l of [d.app.folders, d.state.computers[0].rights]) l[1].always = {...l[1].always, '': ['land example/webshop', 'land example/a-repository-with-a-name-that-is-really-too-long-for-a-phone']} }, act: p => p.getByText('for every account').first().evaluate(e => e.scrollIntoView())},
  'ask-once': {at: 's/s1', talk: asks({tool: 'Bash', text: 'sh', why: 'This computer is set to ask first', detail: 'command: sh -c "$(cat x)"'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  // Which rule asked, in the question and afterwards in its line.
  'ask-why': {at: 's/s1', talk: asks({tool: 'Bash', text: 'npm test', detail: 'command: npm test', why: 'This computer is set to ask first', kinds: ['run npm test']}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-why-long': {at: 's/s1', talk: asks({tool: 'Bash', text: 'cat', detail: 'command: cat notes/list.md', kinds: ['folder ' + deep, 'folder ' + notes], why: 'The folders ' + deep + ', ' + notes + ' have rules of their own'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'ask-why-older-app': {at: 's/s1', talk: asks({tool: 'Bash', text: 'gh pr merge 7', detail: 'command: gh pr merge 7 --squash', why: 'it looks as if it merges at GitHub'}), act: async p => { await p.getByText('Why it asks: it looks as if it merges at GitHub').waitFor(); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }) }},
  'ask-why-answered': {at: 's/s1', talk: [...asks({tool: 'Bash', text: 'gh pr merge 7', detail: 'command: gh pr merge 7 --squash', why: 'This can go live by itself'}), ['answer', {id: 'q2', ok: true, by: 'phone'}]], act: async p => { await p.locator('.ln > button', {hasText: 'Approved'}).last().click(); await p.getByText('Why it asked').waitFor() }},
  'ask-kept': {at: 's/s1', talk: [...asks({tool: 'Bash', text: 'git fetch', detail: 'command: git fetch', kinds: ['run git fetch']}), ['answer', {id: 'q2', ok: true, by: 'desktop', keep: 'always'}]]},
  'far-answered': {at: 's/s1', talk: [...asks({computer: 'c2', tool: 'Run', text: 'npm test -- --run order-button --reporter dot', detail: 'npm test -- --run order-button --reporter dot'}), ['answer', {id: 'q2', ok: true, by: 'phone'}]]},
  'steps-ask': {at: 's/s1', talk: asks({tool: 'mcp__tickets__close_ticket', text: 'order button', detail: 'ticket: 12\nreason: the button works on small screens'})},
  'session-failed': {at: 's/s4', talk: [...talk, ['done', {text: 'Not logged in. Run /login first.'}]]},
  'session-reply-lost': {at: 's/s2', act: async p => {
    // The message arrives, but the answer to it does not: sent again it is the same one.
    await p.evaluate(() => { const real = window.fetch, ids = window.ids = []; window.fetch = (url, o) => { if (!/\/messages$/.test(url)) return real(url, o); ids.push(JSON.parse(o.body).id); return ids.length === 1 ? Promise.reject(new TypeError('Failed to fetch')) : Promise.resolve(new Response(null, {status: 204})) } });
    const send = async () => { await p.getByLabel('Message', {exact: true}).fill('go on'); await p.getByRole('button', {name: 'Send', exact: true}).click(); await p.waitForTimeout(100) };
    for (let i = 0; i < 3; i++) await send();
    const ids = await p.evaluate(() => window.ids);
    if (ids.length !== 3 || ids[0] !== ids[1] || ids[1] === ids[2] || !/^[a-z0-9]{10,40}$/.test(ids[0])) throw new Error('the names of the messages: ' + ids);
    // One that is in the conversation after all leaves the field, and its name is not used again.
    await p.getByLabel('Message', {exact: true}).fill('go on');
    const left = await p.evaluate(() => { keep('unsure', [[keyOf(`/api/sessions/${ses.id}/messages`, {text: 'go on'}, []), 'itarrived1', Date.now()]]); ses.said.set('itarrived1', {text: 'go on'}); ses.arrived(); return [load('unsure', []).length, document.querySelector('.cmp textarea').value].join() });
    if (left !== '0,') throw new Error('a message that did arrive stays: ' + left);
  }},
  'renew': {at: 's/s2', past: talk, talk: [...steps, ...talk, ...steps, ...talk], act: async p => {
    const tell = () => p.evaluate(() => { window.old = true; const real = window.fetch; window.fetch = async (url, o) => /^\/(api\/me|app\/status)$/.test(url) ? new Response(JSON.stringify({...await (await real(url, o)).json(), page: 'new'})) : real(url, o); return APP ? askApp() : whoami() });
    const later = ms => p.clock.setFixedTime(NOW + ms), old = () => p.evaluate(() => { reload(); return new Promise(r => setTimeout(() => r(!!window.old), 150)) }).catch(() => false);
    const must = (ok, why) => { if (!ok) throw new Error(why) }, box = p.getByLabel('Message', {exact: true});
    await box.fill('half a sentence'); await tell();
    must(await old(), 'it loads itself while somebody just typed');
    await later(60000); must(await old(), 'it loads itself while there is text in the field');
    await box.blur();
    await p.evaluate(() => { const i = document.createElement('input'); i.id = 'mine'; $('main').append(i); i.value = 'x'; i.dispatchEvent(new Event('input', {bubbles: true})); did = 0 });
    must(await old(), 'it loads itself over a field that somebody filled in');
    await p.evaluate(() => { $('mine').remove(); const d = document.createElement('div'); d.className = 'ask'; $('log').append(d) });
    must(await old(), 'it loads itself while a question is open');
    await p.evaluate(() => { $('log').lastChild.remove(); $('log').append(document.createElement('i')); bags.set('other', [{}]); did = 0 });
    must(await old(), 'it loads itself while a file is not sent yet');
    await p.evaluate(() => { bags.delete('other'); did = 0 });
    // Reading further up, in a part that is not there right after loading.
    await p.evaluate(async () => { $('log').lastChild.remove(); await older(); $('log').scrollTop = 300; did = 0 });
    await p.waitForTimeout(100);
    const place = () => p.evaluate(() => { const top = $('log').getBoundingClientRect().top, e = [...$('log').children].find(e => e.at && !e.hidden && e.getBoundingClientRect().bottom > top); return e && [e.at, Math.round(e.getBoundingClientRect().top - top)].join() });
    const was = await place(); must(was, 'no place');
    await p.evaluate(() => { did = 0; reload() }).catch(() => {});
    await p.waitForFunction(() => !window.old && typeof ses !== 'undefined' && ses?.last);
    let now; for (let i = 0; i < 40 && (now = await place()) !== was; i++) await p.waitForTimeout(50);
    must(now === was, `it was at ${was} and is at ${now}`);
    must(await box.inputValue() === 'half a sentence', 'the draft is gone');
    await tell(); must(await p.evaluate(() => { did = 0; reload(); return new Promise(r => setTimeout(() => r(!!window.old), 150)) }).catch(() => false), 'it goes on loading itself');
  }},
  'renew-model': {at: 'new', act: async p => {
    await press(/ ▾$/)(p);
    const stays = await p.evaluate(async () => {
      document.querySelector('.pick dialog .m, .pick dialog .ops button').click();
      window.old = true; newest = 'new'; did = 0; reload();
      return new Promise(r => setTimeout(() => r(!!window.old), 150));
    }).catch(() => false);
    if (!stays) throw new Error('it loads itself while a model is chosen');
  }},
  // The Stop of a turn did not arrive yet. The line goes away with the next row that does not say so.
  'session-unheard': {at: 's/s2', both: true, data: d => { Object.assign(d.state.sessions.find(s => s.id === 's2'), {state: 'running', unheard: true}) }, talk: busy, act: async p => {
    const late = p.getByRole('status').filter({hasText: 'desktop does not answer. Stop did not arrive yet, and goes on trying.'}), now = unheard => p.evaluate(unheard => on.session({...rowOf('s2'), unheard}), unheard);
    await late.waitFor(); await now(undefined); await late.waitFor({state: 'detached'}); await now(true); await late.waitFor();
    if (!await p.getByRole('button', {name: 'Stop', exact: true}).isEnabled()) throw new Error('Stop cannot be pressed again');
  }},
  'session-unheard-off': {at: 's/s2', data: d => { Object.assign(d.state.sessions.find(s => s.id === 's2'), {state: 'running', unheard: true}); Object.assign(d.state.computers[0], {online: false, name: 'a-computer-with-a-name-that-is-really-too-long-for-a-phone'}) }, talk: busy, act: p => p.getByText('Stop did not arrive yet').waitFor()},
  'session-stopped-midway': {at: 's/s4', talk: [...talk, ['stopped', {text: 'the app was closed'}]]},
  'session-cut': {at: 's/s4', data: d => { d.state.sessions[3].cut = true }, talk: [...busy, ['stopped', {text: 'Workmate restarted on this computer', cut: 'open'}]]},
  'session-cut-long': {at: 's/s4', data: d => { d.state.sessions[3].cut = true }, talk: [...talk, ['stopped', {text: 'This computer was almost out of memory, and this session used the most: 11.8 GB. Its files are still there. /a/path/that/is/really/too/long/for/a/phone/and/has/no/space/in/it', cut: 'cut'}]]},
  'session-cut-off': {at: 's/s4', data: d => { d.state.sessions[3].cut = true; d.state.computers[0].online = false }, talk: [...talk, ['stopped', {text: 'Workmate restarted on this computer', cut: 'open'}]]},
  'session-cut-goes-on': {at: 's/s2', talk: [...busy, ['stopped', {text: 'Workmate restarted on this computer', cut: 'cut'}], ['user', {by: 'Workmate', cut: 'cut', text: 'This comes from Workmate, not from the user. Your turn was cut off.'}], ['text', {text: 'I go on with the second test.'}], ['stopped', {text: 'the agent stopped: exit status 1', cut: 'open'}], ['user', {by: 'a phone with a really long name', cut: 'open', text: 'This comes from Workmate, not from the user. Your turn was cut off.'}], ...tool('z1', 'Read', 'cart.js')]},
  'session-parked': {at: 's/s3', data: parks('s3'), talk: parked, act: quiet('Goes on by itself')},
  'session-parked-asks': {at: 's/s3', data: d => { parks('s3')(d); d.state.sessions.find(s => s.id === 's3').state = 'asking' }, talk: [...asks({}).slice(0, -1), ['ask', {id: 'gone', tool: 'Bash', text: 'npm run old', detail: 'npm run old'}], asks({}).at(-1), ['stopped', {cut: 'update', text: 'Workmate is being updated', asks: ['q2']}]], act: async p => {
    await p.locator('.ask').getByRole('button', {name: 'Approve', exact: true}).waitFor(); await p.locator('.now:not(.below).asks').getByText('Waits for you', {exact: true}).waitFor();
    if (await p.locator('.ask').count() !== 1) throw new Error('a question that an update closed is still open'); await p.locator('#head .st.asking').waitFor();
  }},
  'session-parked-off': {at: 's/s3', data: d => { parks('s3')(d); d.state.computers[0].online = false }, talk: parked, act: quiet('Goes on when desktop is back')},
  'session-parked-put-away': {at: 's/s3', data: parks('s3'), talk: parked, act: async p => { await press('Archive or delete')(p); await p.getByText('goes on after the update').waitFor() }},
  'session-parked-goes-on': {at: 's/s3', talk: [...parked, ['user', {by: 'Workmate', cut: 'update', text: 'This comes from Workmate, not from the user. Workmate was updated.'}], ...tool('z1', 'Read', 'cart.js')], act: async p => {
    await p.locator('.ln.by', {hasText: 'by itself, after the update'}).waitFor(); await p.locator('.now:not(.below).busy').getByText('Read: cart.js').waitFor();
  }},
  // ---- A usage limit ----
  'limit-waits': {at: 's/s3', both: true, data: limited(atLimit()), talk: upTo(atLimit()), act: async p => {
    await waitsSo(['“personal” reached its 5-hour limit', 'This goes on by itself at 14:20, where it was.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Waits for its limit | Goes on by itself at 14:20')(p);
    await groupOf(p, 's3', 'agent');
  }},
  'limit-week': {at: 's/s3', both: true, data: limited(atLimit(nextDay), true, spent('a2', 20, 100)), talk: upTo(atLimit(nextDay)), act: async p => {
    await waitsSo(['“personal” reached its weekly limit', 'This goes on by itself on Thu 09:00, where it was.'], ['Go on now', 'Stop waiting'], 'Waits for its limit | Goes on by itself on Thu 09:00')(p);
    await groupOf(p, 's3', 'human');
  }},
  'limit-unknown': {at: 's/s3', both: true, data: limited(noTime('unknown', {name: ''}), true, spent('a2', 100)), talk: upTo(noTime('unknown', {name: ''})), act: async p => {
    await waitsSo(['“personal” reached a usage limit', 'It is not known until when', 'once a look at the usage, or other work there, shows that there is room'], ['Go on now', 'Stop waiting'], 'Limit reached | Go on now, or write what to do')(p);
    await groupOf(p, 's3', 'human');
  }},
  // No look at the usage tells when a limit of one model is over, so the page promises nothing of that.
  'limit-model': {at: 's/s3', both: true, data: limited(noTime('unknown', {name: '', only: true}), true), talk: upTo(noTime('unknown', {name: '', only: true})), act: async p => {
    await waitsSo(['“personal” reached a usage limit for Opus 5.6', 'a look at the usage does not tell that for a limit of one model. So it needs you. By itself this only goes on once other work with that model ends well on that account.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Limit reached | Go on now, or write what to do')(p);
    if (/shows that there is room/.test(await p.locator(inCard).innerText())) throw new Error('it promises something of a look at the usage');
  }},
  'limit-model-auto': {at: 's/s3', data: limited(noTime('unknown', {name: '', only: true}), true, onAuto, spent('a2', 100)), talk: upTo(noTime('unknown', {name: '', only: true})), act: waitsSo(['ends well on that account, or another account has room.'], ['Go on now', 'Stop waiting'])},
  // A limit that is over later than this week has a date, or its day could be the wrong one.
  'limit-far': {at: 's/s3', data: limited(atLimit({name: 'seven_day', until: NOW + 9 * 1440 * MIN, goes: NOW + 9 * 1440 * MIN + 2 * MIN}), true), talk: upTo(atLimit({name: 'seven_day'})), act: p => bar(p, 'Waits for its limit | Goes on by itself on 23 Jan, 12:02 |  | ')},
  // The time is that of who reads it: in Tokyo it is evening, and 14:20 there is another day.
  'limit-zone': {at: 's/s3', zone: 'Asia/Tokyo', data: limited(atLimit({goes: NOW + 200 * MIN})), talk: upTo(atLimit()), act: p => bar(p, 'Waits for its limit | Goes on by itself on Thu 00:20 |  | ')},
  'limit-open': {at: 's/s3', both: true, data: limited(noTime('open', {until: NOW + 138 * MIN})), talk: [...busy, ...tool('o1', 'Bash', 'npm run migrate'), ...upTo(noTime('open')).slice(-3)], act: async p => {
    await waitsSo(['“personal” reached its 5-hour limit', 'A command or a change may have been open, so this does not go on by itself.', 'look first how far that got', 'The limit starts again at 14:18.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Limit reached | Go on now, or write what to do')(p);
  }},
  'limit-again': {at: 's/s3', both: true, data: limited(noTime('again')), talk: [...upTo(atLimit({at: NOW - 200 * MIN})), wentOn('Workmate', 'a1'), ['done', {text: SPENT}], ['limited', {limited: noTime('again')}]], act: async p => {
    if (await p.locator(inCard).count() !== 1) throw new Error('there is more than one card');
    await waitsSo(['“personal” reached its 5-hour limit', 'reached a limit again before it did anything', 'does not go on by itself any more'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Limit reached | Go on now, or write what to do')(p);
  }},
  'limit-barred': {at: 's/s3', both: true, data: limited(noTime('barred'), true, onAuto, change('a1', {signedIn: false}), change('a2', {signedIn: false})), talk: upTo(noTime('barred')), act: async p => {
    await waitsSo(['No account may do this work here now. One', 'This goes on by itself once “personal” may again, or another one without asking, and has room. Sign one in, let one work here without asking, or write with another model.'], ['Go on now', 'Stop waiting'], 'Limit reached | No account may do this work now')(p);
  }},
  // The server only passes over the others. A person can still choose them, so the words may not say that none may.
  'limit-barred-set': {at: 's/s3', both: true, data: limited(noTime('barred'), true, change('a1', {signedIn: false})), talk: upTo(noTime('barred')), act: async p => {
    await waitsSo(['“personal” may not do this work here now. It', 'This goes on by itself once it may again and has room. Or choose another account below.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Limit reached | Its account may not work here now')(p); await wholeBar(p);
  }},
  'limit-barred-asks': {at: 's/s3', both: true, data: limited(noTime('barred'), true, onAuto, asksFirst, change('a1', {signedIn: false})), talk: upTo(noTime('barred')), act: async p => {
    await waitsSo(['No account may do this work here now without asking.', 'once “personal” may again, or another one without asking, and has room. Or choose an account below.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Limit reached | None may work here without asking')(p); await wholeBar(p);
  }},
  'limit-barred-full': {at: 's/s3', data: limited(noTime('barred'), true, onAuto, asksFirst, change('a1', {signedIn: false}), spent('a2', 100)), talk: upTo(noTime('barred')), act: waitsSo(['now without asking.', 'Sign one in, let one work here without asking, or write with another model.'], ['Go on now', 'Stop waiting'], 'Limit reached | None may work here without asking')},
  'limit-barred-off': {at: 's/s3', data: limited(noTime('barred'), true, change('a1', {signedIn: false}), d => { d.state.computers[0].online = false }), talk: upTo(noTime('barred')), act: waitsSo(['and has room. You can let it go on when desktop is back.'], ['Stop waiting'], 'Limit reached | Can go on when desktop is back')},
  'limit-held': {at: 's/s3', both: true, data: limited(atLimit({held: true})), talk: [...busy, ['stopped', {cut: 'update', text: 'Workmate is being updated'}], ['limited', {limited: atLimit({held: true})}]], act: async p => {
    await waitsSo(['“personal” has used up its 5-hour limit', 'It was to go on after an update or a restart, and now waits for room. This goes on by itself at 14:20.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Waits for its limit | Goes on by itself at 14:20')(p);
  }},
  'limit-held-open': {at: 's/s3', data: limited(noTime('open', {held: true})), talk: [...busy, ['stopped', {cut: 'open', text: 'Workmate restarted on this computer'}], ['limited', {limited: noTime('open', {held: true})}]], act: waitsSo(['has used up its 5-hour limit', 'after an update or a restart', 'may have been open'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Limit reached | Go on now, or write what to do')},
  // Reports for a supervisor wait. It did not stop itself, so there is nothing to let go on.
  'limit-reports': {at: 's/s3', both: true, data: heldReports(atLimit({...nextDay, held: true})), act: async p => {
    await says(p, '.awaynote', 'Reports wait for room.', '“personal” has used up its weekly limit.', 'They come by themselves on Thu 09:00.', 'To get them sooner, write with another account or model.');
    await bar(p, 'Reports wait | They come on Thu 09:00 |  | '); await groupOf(p, 's3', 'human');
    if (await p.locator(inCard).count()) throw new Error('there is a card of a turn that waits');
  }},
  'limit-reports-unknown': {at: 's/s3', data: heldReports(noTime('unknown', {name: '', held: true})), act: async p => {
    await says(p, '.awaynote', '“personal” has reached a usage limit.', 'It is not known until when. They come once a look at the usage, or other work there, shows that there is room.'); await bar(p, 'Reports wait | Write with another account |  | ');
  }},
  'limit-reports-model': {at: 's/s3', both: true, data: heldReports(noTime('unknown', {name: '', only: true, held: true})), act: async p => {
    await says(p, '.awaynote', '“personal” has reached a usage limit for Opus 5.6.', 'a look at the usage does not tell that for a limit of one model. They only come once other work with that model ends well on that account. To get them sooner, write with another account or model.');
  }},
  'limit-reports-model-auto': {at: 's/s3', data: heldReports(noTime('unknown', {name: '', only: true, held: true}), {auto: true}), act: p => says(p, '.awaynote', 'ends well on that account, or another account has room. To get them sooner')},
  // At work it still says what it does, and the line above the bar says that reports wait.
  'limit-reports-busy': {at: 's/s3', data: heldReports(atLimit({...nextDay, held: true}), {state: 'running', now: doing(12, 'Read', 'cart.js', 3)}), act: async p => { await says(p, '.awaynote', 'Reports wait for room.'); await says(p, '.now:not(.below)', 'Working', 'Read: cart.js'); await groupOf(p, 's3', 'human') }},
  'limit-reports-over': {at: 's/s3', data: heldReports(atLimit({...nextDay, held: true})), act: async p => { await p.locator('.awaynote').waitFor(); await tells(p, {}); await p.locator('.awaynote').waitFor({state: 'hidden'}); await says(p, '.now:not(.below)', 'Ready') }},
  'limit-moved': {at: 's/s3', both: true, data: d => { Object.assign(d.state.sessions[2], {account: 'a2', prs: [], now: doing(2, 'Bash', 'npm test', 9)}); spent('a1', 100)(d) }, talk: [...upTo(atLimit()), wentOn('Workmate', 'a2'), ...further], act: async p => {
    await says(p, '#log .ln.by', '“personal” reached its 5-hour limit. Went on by itself with “agents”.');
    if (await p.locator('#log .wait:visible, #log .past:visible').count() || await p.getByText(SPENT).filter({visible: true}).count()) throw new Error('more than one line tells of the limit');
    await p.locator('#log .ln.by button').click(); await p.locator('#log .ln.by .bx').getByText('Go on where you were').waitFor();
  }},
  // How a wait ended is one line each time: with the same account, by a person, stopped, or by a message.
  'limit-ends': {at: 's/s3', both: true, data: d => { Object.assign(d.state.sessions[2], {prs: []}) }, talk: [
    ...upTo(atLimit({at: NOW - 900 * MIN})), wentOn('Workmate', 'a1'), ['text', {text: 'The first part is done.'}], ['done', {ms: 9000}],
    ...upTo(atLimit({at: NOW - 700 * MIN, name: 'seven_day'})).slice(-3), wentOn('a phone with a really long name', 'a2'), ['text', {text: 'The second part too.'}], ['done', {ms: 9000}],
    ...upTo(atLimit({at: NOW - 500 * MIN})).slice(-3), ['halt', {by: 'phone'}], ['done', {}],
    ...upTo(atLimit({at: NOW - 300 * MIN})).slice(-3), ['user', {text: 'Leave the tests, and look at the button.', by: 'phone'}], ['text', {text: 'I look at the button.'}]], act: async p => {
    const lines = await p.locator('#log .by:visible').allInnerTexts(), want = ['“personal” reached its 5-hour limit. Went on by itself with the same account.', '“personal” reached its weekly limit. Went on with “agents” · a phone with a really long name', '“personal” reached its 5-hour limit. Stopped waiting · phone', '“personal” reached its 5-hour limit.'];
    if (lines.map(x => x.replace(/\s+/g, ' ').trim()).join('|') !== want.join('|')) throw new Error('the lines are ' + lines.join('|'));
    const ends = await p.locator('#log .end').count(); const want2 = 2 + busy.filter(([k, x]) => k === 'done' && !x.text).length; if (ends !== want2) throw new Error(`${ends} ends of a turn, not ${want2}`);
  }},
  'limit-long': {at: 's/s3', both: true, data: d => {
    const other = (id, name) => ({...d.state.computers[0].accounts[0], id, name, limits: limits(3, 9)});
    limited(noTime('open', {name: 'seven_day_opus', until: NOW + 1258 * MIN}), true, change('a1', {name: 'the-account-of-the-whole-company-with-a-name-that-is-really-too-long'}))(d);
    d.state.computers[0].accounts.push(other('a7', 'another-account-with-a-name-that-is-really-too-long-for-one-button'), other('a8', 'a third one with spaces in a name that goes on and on'));
    for (const f of [...d.state.computers[0].rights]) Object.assign(f.who, {a7: rule('yes', 'yes', 'ask', 'ask'), a8: rule('yes', 'yes', 'ask', 'ask')});
    d.state.sessions[2].title = long;
  }, talk: upTo(noTime('open', {name: 'seven_day_opus'})), act: async p => { await says(p, inCard, 'reached its weekly limit for Opus', 'The limit starts again on Thu 08:58.'); if ((await keysOf(p)).length !== 5) throw new Error('not every account has a button') }},
  'limit-off': {at: 's/s3', both: true, data: limited(atLimit(), false, d => { d.state.computers[0].online = false; delete d.state.sessions[2].need }), talk: upTo(atLimit()), act: async p => {
    await waitsSo(['This goes on by itself at 14:20, or later, when desktop is back.'], ['Stop waiting'], 'Waits for its limit | At 14:20, if desktop is back')(p);
  }},
  'limit-off-stop': {at: 's/s3', data: limited(atLimit(), false, d => { d.state.computers[0].online = false }), talk: upTo(atLimit()), act: sendsOnce('Stop waiting', '/api/sessions/s3/stop ')},
  'limit-off-over': {at: 's/s3', data: limited(atLimit({goes: NOW - MIN, until: NOW - 3 * MIN}), false, d => { d.state.computers[0].online = false }), talk: upTo(atLimit()), act: waitsSo(['This goes on by itself when desktop is back.'], ['Stop waiting'], 'Waits for its limit | Goes on when desktop is back')},
  'limit-off-open': {at: 's/s3', data: limited(noTime('open'), false, d => { d.state.computers[0].online = false; delete d.state.sessions[2].need }), talk: upTo(noTime('open')), act: async p => { await waitsSo(['You can let it go on when desktop is back.'], ['Stop waiting'], 'Limit reached | Can go on when desktop is back')(p); await groupOf(p, 's3', 'human') }},
  // The rows, in the list of a folder.
  'limit-list': {both: true, width: 1200, data: limitRows, act: async p => {
    await folder('webshop')(p);
    await says(p, '#in', 'limit until 14:20', 'limit until Thu 09:00', 'limit reached', 'reports wait'); await groupOf(p, 'l1', 'agent'); for (const id of ['l2', 'l3', 'l4']) await groupOf(p, id, 'human');
    if (await p.locator('#in :is([data-k=l1], [data-k=l2], [data-k=l3], [data-k=l4]) .st.failed').count()) throw new Error('one that waits stands as stopped');
  }},
  // Under a supervisor: what waits is on its way, and what needs a person says so.
  'limit-crew': {at: 's/s0', both: true, width: 1440, data: d => {
    crew()(d); const wait = (i, x, need) => Object.assign(d.state.sessions[i], {state: 'failed', prs: [], limit: x, now: ended(SPENT), work: word('building'), ...(need && {need: {kind: 'stuck', seq: 9}})});
    wait(0, atLimit()); wait(1, atLimit(nextDay), true); wait(3, noTime('open'), true);
    d.state.sessions.find(s => s.id === 's0').state = 'idle';
  }, talk: crewTalk, act: async p => {
    await seeWork(p); await says(p, '#crew', 'waits for a limit', 'limit reached', 'Goes on by itself at 14:20', 'Goes on by itself on Thu 09:00', 'Something may have been open'); await p.locator('#crew').getByText('stopped', {exact: true}).waitFor({state: 'detached'});
    if (await p.getByText(SPENT).filter({visible: true}).count()) throw new Error('the error of the limit shows in a row');
  }},
  'limit-thread': {at: 's/m0', data: d => { chain('idle', 's3')(d); limited(atLimit())(d) }, act: async p => { await says(p, '.now:not(.below)', 'Waits for 1 session', 'Goes on by itself at 14:20'); await groupOf(p, 's3', 'agent') }},
  // ---- What the buttons do ----
  'limit-go': {at: 's/s3', data: limited(atLimit()), talk: upTo(atLimit()), act: sendsOnce('Go on now', '/api/sessions/s3/go-on ')},
  'limit-go-with': {at: 's/s3', data: limited(atLimit()), talk: upTo(atLimit()), act: sendsOnce('Go on with “agents”', '/api/sessions/s3/go-on {"account":"a2"}')},
  'limit-stop': {at: 's/s3', data: limited(atLimit()), talk: upTo(atLimit()), act: sendsOnce('Stop waiting', '/api/sessions/s3/stop ')},
  'limit-refused': {at: 's/s3', both: true, data: limited(atLimit()), talk: upTo(atLimit()), act: async p => {
    await sendsOnce('Go on with “agents”', '/api/sessions/s3/go-on {"account":"a2"}', 'this account has used up its limit too; there is room again in 2 hours and 10 minutes')(p);
    // News that changes nothing leaves the error there; the next press takes it away.
    await tells(p, {limit: {...atLimit(), seq: 90}}); await p.locator(inCard + ' [role=alert]').waitFor();
    await p.evaluate(() => { went.length = 0; refuse = '' }); await p.locator(inCard).getByRole('button', {name: 'Go on now'}).click(); await calm(p);
    if (await p.locator(inCard + ' [role=alert]:visible').count()) throw new Error('the error stays after a press that worked');
    if (await p.evaluate(() => went.join()) !== '/api/sessions/s3/go-on ') throw new Error('it cannot be tried again');
    await p.evaluate(() => { refuse = 'this account has used up its limit too; there is room again in 2 hours and 10 minutes' }); await tells(p, {}); await tells(p, {limit: {...atLimit(), seq: 90}});
    await p.locator(inCard).getByRole('button', {name: 'Go on with “agents”'}).click(); await p.locator(inCard + ' [role=alert]').waitFor();
  }},
  'limit-refused-off': {at: 's/s3', data: limited(atLimit()), talk: upTo(atLimit()), act: sendsOnce('Go on now', '/api/sessions/s3/go-on ', 'this computer is not reachable')},
  // A button for an account is only there if that account may do this work and has room.
  'limit-who': {at: 's/s3', width: 1200, data: limited(atLimit(), false, d => {
    const c = d.state.computers[0], f = c.rights.find(f => f.path === shop), one = (id, name, more, use = rule('yes', 'yes', 'ask', 'ask')) => { c.accounts.push({...c.accounts[0], id, name, limits: limits(3, 9), ...more}); if (use) f.who[id] = use };
    one('ok', 'has room'); one('asks', 'asks first', {}, rule('yes', 'yes', 'ask', 'ask', 'ask')); one('new', 'nobody set', {}, null); one('over', 'started again', {limits: [{name: 'five_hour', used: 100, resets: new Date(NOW - 5 * MIN).toISOString()}]});
    one('other', 'only another family', {limits: [{name: 'seven_day_zebra', used: 100, resets: new Date(NOW + 900 * MIN).toISOString()}]});
    one('no', 'may not work here', {}, rule('yes', 'yes', 'ask', 'ask', 'no')); one('out', 'signed out', {signedIn: false}); one('old', 'without the model', {models: [models[1]]}); one('kind', 'another kind', {kind: 'openai'});
    one('full', 'used up', {limits: limits(100, 40)}); one('just', 'just started again', {limits: [{name: 'five_hour', used: 100, resets: new Date(NOW - MIN).toISOString()}]}); one('when', 'nobody knows', {limits: [{name: 'five_hour', used: 100}]});
    one('known', 'reached in another session'); d.state.sessions.push(session('l9', 'Another one', 'failed', 3, {account: 'known', limit: atLimit({account: 'known'})}));
    change('a2', {signedIn: false})(d);
  }), talk: upTo(atLimit()), act: async p => { const keys = (await keysOf(p)).join('|'), want = 'Go on now|Go on with “has room”|Go on with “asks first”|Go on with “nobody set”|Go on with “started again”|Go on with “only another family”|Stop waiting'; if (keys !== want) throw new Error('the buttons are ' + keys) }},
  'limit-who-box': {at: 's/s3', data: limited(atLimit(), false, d => { d.state.sessions[2].place = 'sandbox' }), talk: upTo(atLimit()), act: async p => { if ((await keysOf(p)).join('|') !== 'Go on now|Stop waiting') throw new Error('an account without a sign-in for the sandbox has a button') }},
  // Without a linked folder only the accounts count that a person chose for that on the computer, also with a linked folder around it.
  'limit-bare': {at: 's/s3', both: true, data: limited(atLimit(), false, bareLimit(['a1', 'a2'])), talk: upTo(atLimit()), act: async p => { await waitsSo(['This goes on by itself at 14:20, where it was.'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Waits for its limit | Goes on by itself at 14:20')(p); await groupOf(p, 's3', 'agent') }},
  'limit-bare-one': {at: 's/s3', data: limited(atLimit(), false, bareLimit(['a1'])), talk: upTo(atLimit()), act: waitsSo([], ['Go on now', 'Stop waiting'])},
  'limit-bare-around': {at: 's/s3', data: limited(atLimit(), false, bareLimit(['a1']), homeAll('yes')), talk: upTo(atLimit()), act: waitsSo([], ['Go on now', 'Stop waiting'])},
  'limit-bare-barred': {at: 's/s3', both: true, data: limited(noTime('barred'), true, bareLimit([])), talk: upTo(noTime('barred')), act: waitsSo(['“personal” may not do this work here now.', 'This goes on by itself once it may again and has room. Sign it in, let it work here, or write with another model.'], ['Go on now', 'Stop waiting'], 'Limit reached | Its account may not work here now')},
  // News of the same wait changes the card in its place, and keeps the focus.
  'limit-news': {at: 's/s3', data: limited(noTime('unknown')), talk: upTo(noTime('unknown')), act: async p => {
    await p.locator(inCard).getByRole('button', {name: 'Stop waiting'}).focus();
    await tells(p, {limit: {...atLimit(), seq: 90}}, ['limited', {limited: atLimit()}]);
    await waitsSo(['This goes on by itself at 14:20'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Waits for its limit | Goes on by itself at 14:20')(p);
    if (await p.locator('#log .by').count() !== 1) throw new Error('news of a wait is a card of its own');
    if (await p.evaluate(() => document.activeElement.textContent) !== 'Stop waiting') throw new Error('the focus is lost');
    await tells(p, {state: 'running', now: undefined, account: 'a2'}, wentOn('Workmate', 'a2'));
    await says(p, '#log .ln.by', '“personal” reached its 5-hour limit. Went on by itself with “agents”.'); if (await p.locator(inCard).count()) throw new Error('the card stays after it went on');
    // And again, after some work: a wait of its own.
    await tells(p, {state: 'failed', account: 'a2', limit: {...atLimit({account: 'a2', at: NOW}), seq: 99}}, ...further.slice(0, 1), ['done', {text: SPENT}], ['limited', {limited: atLimit({account: 'a2', at: NOW})}]);
    await says(p, inCard, '“agents” reached its 5-hour limit'); if (await p.locator(inCard).count() !== 1) throw new Error('there is more than one card');
  }},
  // A new look at the usage leaves the buttons as they are, under a finger too. An error without words still says something.
  'limit-same': {at: 's/s3', data: limited(atLimit()), talk: upTo(atLimit()), act: async p => {
    if (!await p.evaluate(() => { const b = document.querySelector('#log .wait button'), a = state.computers[0].accounts[1]; a.checked += 6e5; a.limits[0].used = 7; draw(); return b === document.querySelector('#log .wait button') })) throw new Error('the buttons were made anew');
    await p.evaluate(() => { const real = fetch; window.fetch = async (u, o) => /go-on$/.test(u) ? new Response('', {status: 502}) : real(u, o) });
    await p.locator(inCard).getByRole('button', {name: 'Go on now'}).click(); await p.locator(inCard + ' [role=alert]').getByText('That did not work. Try it again.').waitFor();
  }},
  // The end of the turn is on the page before: scrolled back to, its error does not show either.
  'limit-older': {at: 's/s3', page: 3, data: limited(atLimit()), past: [...busy, ['user', {text: 'And now the tests.'}], ['text', {text: 'I run them.'}], ['text', {text: SPENT}], ['done', {text: SPENT}]], talk: [['limited', {limited: noTime('unknown')}], ['limited', {limited: atLimit()}], ['limited', {limited: atLimit()}]], act: async p => {
    await p.locator(inCard).waitFor(); await p.evaluate(async () => { while (ses.first > 1) await older() });
    await waitsSo(['This goes on by itself at 14:20'], ['Go on now', 'Go on with “agents”', 'Stop waiting'], 'Waits for its limit | Goes on by itself at 14:20')(p);
  }},
  // A message behind the turn that was cut off ended well, so the card stands far above the end. The bar leads to it.
  'limit-behind': {at: 's/s3', both: true, data: limited(noTime('open')), talk: [...upTo(noTime('open')), ...behind(20)], act: async p => {
    await bar(p, 'Limit reached | Go on now, or write what to do |  | '); await cardSeen(p, false); await p.locator('.now:not(.below)').click(); await cardSeen(p, true);
  }},
  'limit-behind-far': {at: 's/s3', page: 60, both: true, data: limited(noTime('again')), talk: [...much.slice(0, 200), ...upTo(noTime('again')), ...behind(150)], act: async p => {
    if (await p.locator(inCard).count()) throw new Error('the card is loaded already');
    await p.locator('.now:not(.below)').click(); await cardSeen(p, true); if (await p.locator(inCard).count() !== 1) throw new Error('there is more than one card');
    if (await p.evaluate(() => ses.first <= 1)) throw new Error('it read more than it had to');
  }},
  'limit-behind-keys': {at: 's/s3', page: 60, data: limited(noTime('open')), talk: [...upTo(noTime('open')), ...behind(150)], act: async p => {
    await listens(p); await p.locator('.now:not(.below)').focus(); await p.keyboard.press('Enter'); await cardSeen(p, true);
    await p.keyboard.press('Enter'); await calm(p); if (await p.evaluate(() => went.length)) throw new Error('a second Enter pressed a button of the card');
    await p.keyboard.press('Tab'); if (await p.evaluate(() => document.activeElement.textContent) !== 'Go on now') throw new Error('Tab does not lead to the buttons');
    await p.keyboard.press('Enter'); await calm(p); if (await p.evaluate(() => went.join()) !== '/api/sessions/s3/go-on ') throw new Error('the button does not work by keyboard');
  }},
  'limit-behind-taken-back': {at: 's/s3', page: 60, data: d => { limited(atLimit())(d); delete d.state.sessions[2].limit; d.state.sessions[2].cut = true }, talk: [...upTo(atLimit()), ...behind(150)], act: async p => { await p.locator('.now:not(.below)').click(); await cardSeen(p, true, 'Go on') }},
  // Without a card the bar goes to the end, as always.
  'limit-behind-none': {at: 's/s3', page: 60, talk: much, act: async p => { await p.locator('#log').evaluate(e => { e.scrollTop = 900 }); await p.locator('.now:not(.below)').click(); await calm(p); if (await p.locator('#log').evaluate(e => e.scrollHeight - e.scrollTop - e.clientHeight > 2)) throw new Error('it is not at the end') }},
  // Taken back after it was put away, it has the button that a turn has that was cut off.
  'limit-taken-back': {at: 's/s3', both: true, data: d => { limited(atLimit())(d); delete d.state.sessions[2].limit; d.state.sessions[2].cut = true }, talk: upTo(atLimit()), act: async p => {
    await waitsSo(['“personal” reached its 5-hour limit', 'This does not go on by itself any more.'], ['Go on'])(p); await says(p, '.now:not(.below)', 'Cut off', 'Press Go on, or write what to do');
  }},
  'limit-taken-back-go': {at: 's/s3', data: d => { limited(atLimit())(d); delete d.state.sessions[2].limit; d.state.sessions[2].cut = true }, talk: upTo(atLimit()), act: sendsOnce('Go on', '/api/sessions/s3/go-on ')},
  // A message goes the usual way. If it is refused, the wait stays.
  'limit-message': {at: 's/s3', data: limited(atLimit()), talk: upTo(atLimit()), act: async p => {
    await listens(p, 'all accounts have used up their limit. What was cut off goes on by itself in 2 hours and 20 minutes.'); await p.getByRole('textbox', {name: 'Message'}).fill('Leave the tests'); await p.getByRole('button', {name: 'Send', exact: true}).click();
    await p.locator('#note').getByText('goes on by itself in 2 hours').waitFor(); await p.locator(inCard).waitFor(); if (await p.getByRole('textbox', {name: 'Message'}).inputValue() !== 'Leave the tests') throw new Error('what was typed is gone');
  }},
  'update-none': {width: 1360, act: async p => { if (await p.locator('#up').isVisible()) throw new Error('there is a button without an update') }},
  'update-older-app': {on: 'window', data: d => { d.here = 'old' }, act: async p => { if (await p.locator('#up').isVisible()) throw new Error('there is a button that an older app does not know') }},
  'update-there': {width: 1360, both: true, data: ready(), act: p => p.locator('#up').getByText('Update', {exact: true}).waitFor()},
  'update-there-session': {at: 's/s3', on: 'window', data: ready(), act: p => p.locator('#up').waitFor()},
  'update-there-thin': {on: 'window', data: ready(), act: async p => { await p.getByRole('button', {name: 'Update', exact: true}).waitFor(); if (!await p.locator('#side.thin').count()) throw new Error('the column is not folded') }},
  'update-there-elsewhere': {on: 'window', data: d => { d.state.computers[1].online = true; d.state.computers[1].offer = offer }, act: async p => {
    await p.locator('#up').click(); const box = p.getByRole('dialog', {name: 'Update Workmate'}); await box.getByText('on laptop. Start it there').waitFor();
    if (await box.getByRole('button').count() !== 1) throw new Error('it can be started from another computer');
  }},
  'update-choices': {width: 1360, both: true, data: ready(), act: async p => {
    const box = await chosen('3 sessions are at work: “Update now” cuts off the step that each of them runs.')(p); if (!await p.evaluate(() => APP)) return;
    await box.getByRole('button', {name: 'Update now'}).click(); await p.waitForFunction(() => window.words?.length); await worded(p, '/app/update:now:o1');
    await box.waitFor({state: 'detached'}); await p.evaluate(() => { window.words = []; note('') });
    await (await chosen('Version 4f2a9c1 was put ready today at')(p)).getByRole('button', {name: 'Update when the steps are done'}).click(); await p.waitForFunction(() => window.words?.length); await worded(p, '/app/update:start:o1');
    await box.waitFor({state: 'detached'}); await p.evaluate(() => note('')); await chosen([])(p);
  }},
  'update-choices-one': {on: 'window', data: ready({work: 1}), act: chosen('1 session is at work: “Update now” cuts off the step that it runs.')},
  'update-choices-failed': {data: ready({work: 0, failed: 'the new version did not start, so the old one is there again'}), act: chosen(['The last try did not work: the new version did not start', 'No session is at work now.'], ['Update'])},
  'update-choices-late': {on: 'window', data: ready({refuses: 'no new version is ready here any more'}), act: async p => {
    const box = await chosen([])(p); await box.getByRole('button', {name: 'Update now'}).click(); await box.getByRole('alert').getByText('no new version is ready here any more').waitFor();
  }},
  'update-starts': {width: 1360, on: 'window', data: ready({starting: true}), act: async p => {
    await p.getByRole('button', {name: 'Update starts…'}).click(); const box = p.getByRole('dialog', {name: 'Update Workmate'}); await box.getByText('The update is being started.').waitFor();
    if (await box.getByRole('button', {name: 'Update when'}).count()) throw new Error('it can be started twice');
    await box.getByRole('button', {name: 'Update now'}).waitFor();
  }},
  'update-news': {width: 1360, both: true, data: brings(), act: brought(['3 sessions are at work: “Update now” cuts off the step that each of them runs.', 'After that all sessions go on by themselves'])},
  'update-news-alone': {both: true, data: brings({work: 1}, {docker: false, news: NEWS.slice(0, 1), more: 0}), act: brought('1 session is at work', TWO, {docker: false, news: NEWS.slice(0, 1), link: 'This version on GitHub'})},
  'update-news-none': {data: brings({}, {news: undefined, more: undefined}), act: brought([], TWO, {news: [], link: 'This version on GitHub'})},
  'update-news-long': {both: true, data: brings({}, {news: HOSTILE, more: 1234}), act: brought([], TWO, {news: HOSTILE, link: '1234 more, on GitHub'})},
  'update-news-long-small': {on: 'phone', app: true, width: 320, height: 480, data: brings({failed: 'the new version did not start, so the old one is there again'}, {news: HOSTILE, more: 1234}), act: async p => {
    const box = await brought('The last try did not work', TWO, {news: HOSTILE, link: '1234 more, on GitHub'})(p); await box.getByRole('button', {name: 'Update now'}).scrollIntoViewIfNeeded();
  }},
  'update-news-one': {width: 1360, both: true, data: brings({work: 0}), act: async p => {
    const box = await brought('No session is at work now.', ['Update'])(p); if (!await p.evaluate(() => APP)) return;
    await box.getByRole('button', {name: 'Update', exact: true}).click(); await p.waitForFunction(() => window.words?.length); await worded(p, '/app/update:start:o1');
    await box.waitFor({state: 'detached'}); await p.evaluate(() => note('')); await brought([], ['Update'])(p);
  }},
  'update-news-failed': {both: true, data: brings({failed: 'the new version did not start, so the old one is there again'}), act: brought('The last try did not work: the new version did not start, so the old one is there again.')},
  'update-news-starts': {on: 'window', both: true, data: brings({starting: true}), act: async p => {
    await p.getByRole('button', {name: 'Update starts…'}).click(); const box = p.getByRole('dialog', {name: 'Update Workmate'}); await box.getByText('The update is being started.').waitFor();
    await box.getByRole('button', {name: 'Update now'}).waitFor(); await box.getByText(DOCKER).waitFor();
  }},
  // What the app says to a press stays in the choices, also if the version is gone after that.
  'update-news-refused': {on: 'window', both: true, data: brings({work: 0, refuses: 'another version is being put ready, or this one is taken away; look once more in a moment'}), act: async p => {
    const box = await brought([], ['Update'])(p); await box.getByRole('button', {name: 'Update', exact: true}).click(); await box.getByRole('alert').getByText('another version is being put ready').waitFor();
  }},
  'update-news-refused-gone': {on: 'window', both: true, data: brings({refuses: 'this version is not ready any more, or another one was put ready since; look once more'}), act: async p => {
    const box = await brought()(p); await p.evaluate(() => { const real = fetch; window.fetch = async (url, o) => { const r = await real(url, o); if (url === '/app/update' && o?.body) window.here = {offer: null, starting: false, work: 3}; return r } });
    await box.getByRole('button', {name: 'Update now'}).click(); await p.locator('#up').waitFor({state: 'hidden'}); await box.getByRole('alert').getByText('this version is not ready any more').waitFor();
    if (await box.getByRole('button', {name: 'Update'}).count()) throw new Error('what is gone can be started'); if (/2026|Docker/.test(await box.innerText())) throw new Error('it still says what is gone');
  }},
  // Another page of the window can open the choices while an update goes on already.
  'update-news-opened-late': {on: 'window', data: d => { brings()(d); updating('gathering', {steps: longWork})(d) }, act: async p => {
    await p.evaluate(() => openUp()); const box = p.getByRole('dialog', {name: 'Update Workmate'}); await box.getByText('Version 2026.12.28 is ready.').waitFor(); await box.getByText(DOCKER).waitFor();
  }},
  'update-news-elsewhere': {on: 'window', data: d => { brings()(d); Object.assign(d.state.computers[1], {online: true, offer: d.here.offer}); d.here = null }, act: async p => {
    await p.locator('#up').click(); const box = p.getByRole('dialog', {name: 'Update Workmate'}); await box.getByText('Version 2026.12.28 is ready on laptop. Start it there').waitFor(); await box.getByText('The server in Docker on laptop is replaced too.').waitFor();
    if (await box.locator('.news li').count() !== 4 || await box.getByRole('button').count() !== 1) throw new Error('wrong about a release of another computer');
  }},
  // Not the name of a release: no link and no news, as with an own build.
  'update-news-no-name': {data: brings({}, {name: '../../../example/other', docker: false}), act: async p => { const box = await chosen('Version 4f2a9c1 was put ready today at')(p); if (await box.locator('a, .news').count()) throw new Error('a wrong name leads somewhere') }},
  // While one goes on the same button leads to the line that says how far it is.
  'update-runs': {width: 1360, both: true, data: d => { ready()(d); updating('gathering', {steps: longWork})(d) }, act: async p => {
    if (await p.locator('#updin').isVisible()) throw new Error('it was open already');
    await p.getByRole('button', {name: 'Updating…'}).click(); await p.locator('#updin').getByText('All sessions go on working.').waitFor();
    if (!await p.evaluate(() => document.activeElement === $('upd').firstChild)) throw new Error('it does not lead to the line');
    const now = p.locator('#updin').getByRole('button', {name: 'Update now'}); if (!await p.evaluate(() => APP)) { if (await now.count()) throw new Error('a phone can update at once'); return }
    let said; p.once('dialog', d => { said = d.message(); d.accept() }); await now.click(); await p.waitForFunction(() => window.words?.length); await worded(p, '/app/update:u1:now');
    if (!said.includes('3 sessions are at work')) throw new Error('it does not say what is cut off: ' + said);
  }},
  'update-at-once': {at: 's/s3', data: d => { ready()(d); updating('holding', {now: true, steps: longWork})(d) }, act: upd('Updates now', 'what runs is cut off', [/Update now|Wait on/])},
  'update-went-back': {data: d => { ready({failed: 'the new version did not start'})(d); updating('done', {over: NOW - MIN, back: 'the new version did not start', went: [after('s3', 'on')]})(d) }, act: async p => {
    await upd('The old version is back', 'The new version did not work: the new version did not start. All sessions go on in the old one.')(p); await p.locator('#up[aria-label="Update"]').waitFor();
  }},
  // Not all of the old one is back: nothing says that it is, and the button is there to try again.
  'update-not-back': {both: true, data: d => { ready({failed: 'the new version did not start. And not all of the old version is back: the old app is not back: the app does not end'})(d); updating('off', {over: NOW - MIN, back: 'the new version did not start', left: 'the old app is not back: the app does not end', went: [after('s3', 'on')]})(d) },
    act: upd('The old version is not all back', 'The new version did not work: the new version did not start. What is not back: the old app is not back: the app does not end. Start the update once more to try that again.', [/Update now|Wait on/])},
  'update-gathering': {at: 's/s3', both: true, data: updating('gathering', {steps: longWork}), act: async p => {
    await upd('Waits for 2 sessions', ['Its session: it goes on well. “It measured 14 of the 20 pages.”', '26m'], [/Wait on/])(p);
    p.once('dialog', d => d.accept()); await p.locator('.waited', {hasText: 'Measure the start page'}).getByRole('button', {name: 'Stop this'}).click();
    await p.waitForFunction(() => window.words?.length); await worded(p, await p.evaluate(() => APP ? '/app/update:u1:stop:w1' : '/api/update:u1:stop:w1'));
    if (await p.locator('.waited', {hasText: 'npm test'}).getByRole('button').count()) throw new Error('an ordinary step has a button to stop it');
    // News leaves the list open and in its place.
    await p.evaluate(() => { const u = structuredClone(update); u.steps[0].stopping = true; on.update(u) }); await p.getByText('Is being stopped').waitFor();
  }},
  'update-gathering-folded': {at: 's/s3', data: updating('gathering', {steps: longWork}), act: upd('Waits for 2 sessions', [], [], false)},
  'update-gathering-quiet': {data: updating('gathering', {steps: longWork, quiet: NOW + 22 * MIN}), act: upd('Waits for 2 sessions', 'You wait on, and are asked again at 12:22')},
  'update-choose': {at: 's/s3', both: true, data: updating('gathering', {choose: true, steps: unsure}), act: async p => {
    await upd('You have to choose', ['Its session: cannot tell. “I do not know <b>whether</b> somebody needs it.”', 'Last sign of life 31m ago'])(p);
    await p.getByRole('button', {name: 'Wait on', exact: true}).click(); await p.waitForFunction(() => window.words?.length); await worded(p, await p.evaluate(() => APP ? '/app/update:u1:wait' : '/api/update:u1:wait'));
  }},
  // An open question stays within reach, with the bar folded and open.
  'update-choose-asks': {at: 's/s1', data: updating('gathering', {choose: true, vain: true, steps: unsure}), talk: asks({}), act: async p => {
    const yes = p.locator('.ask').getByRole('button', {name: 'Approve', exact: true});
    for (const open of [false, true]) {
      await upd('You have to choose', open ? 'Three times the sessions could not be paused' : [], [], open)(p);
      await yes.scrollIntoViewIfNeeded(); await yes.click({trial: true});
      const h = await p.locator('#body').evaluate(e => e.clientHeight / innerHeight); if (h < .45) throw new Error(`the conversation keeps ${Math.round(h * 100)}% of the screen`);
    }
  }},
  'update-choose-elsewhere': {on: 'window', data: d => { updating('gathering', {choose: true, computer: 'c2', steps: unsure})(d); d.state.computers[1].online = true }, act: upd('You have to choose', 'in the Workmate window of laptop', [/Stop this|Wait on|Call off/])},
  'update-late': {data: updating('gathering', {steps: longWork, refuses: 'this update is over already'}), act: async p => {
    await upd('Waits for 2 sessions', [])(p); p.once('dialog', d => d.accept()); await p.getByRole('button', {name: 'Call off'}).click();
    await p.locator('#note', {hasText: 'this update is over already'}).waitFor(); await p.evaluate(() => note(''));
  }},
  'update-away': {data: d => { updating('gathering', {away: true, choose: true, steps: longWork})(d); d.state.computers[0].online = false }, act: upd('desktop is not reachable', 'You can also call it off', [/Wait on/])},
  'update-holding': {at: 's/s3', data: updating('holding', {steps: [longWork[1], waited('w4', 's5', 'question', 2, 'Reach registry.npmjs.org'), waited('w5', '', 'tidying', 0, 'copies for a message', {since: 0})]}), act: upd('Pauses all, 3 sessions to go', ['An open question', 'Workmate itself'])},
  'update-ready': {at: 's/s3', data: d => { parks('s3', 's5')(d); updating('ready')(d) }, talk: parked, act: upd('All sessions are paused', 'Workmate can be replaced now', [/Wait on/])},
  'update-done': {both: true, data: updating('done', {over: NOW - MIN, went: [after('s3', 'on'), after('s5', 'waiting'), after('s1', 'asks'), after('gone', 'on')]}), act: async p => {
    await upd('Done, 1 session went on', ['went on', 'still has to begin', 'asks you'])(p);
    await p.locator('#updin').getByRole('button', {name: 'Close', exact: true}).click(); await p.waitForFunction(() => window.words?.length);
    await p.evaluate(() => { const was = update; on.update(null); if (!$('upd').hidden) throw new Error('it still shows'); on.update(was) });
  }},
  'update-done-not': {data: updating('done', {over: NOW - MIN, went: [after('s3', 'on'), after('s4', 'not', 'it was cut off in the middle of a step, so somebody has to press Go on')]}), act: upd('Done, but 1 session did not go on', ['did not go on', 'it was cut off'])},
  'update-off': {data: updating('off', {why: 'nobody waited for it any more'}), act: upd('Called off', 'It was called off: nobody waited for it any more.')},
  'update-long-text': {data: d => { const words = (long + ' ').repeat(6), path = '/a/path/that/is/really/too/long/for/a/phone/and/has/no/space/in/it'.repeat(4);
    updating('gathering', {choose: true, steps: [waited('w1', 's1', 'helper', 700, words, {choose: true, sign: NOW - 600 * MIN, asked: 's5', said: 'keep', why: words}), waited('w2', 's1', 'step', 80, path, {tool: 'mcp__tickets__search_everything', choose: true, asked: 's1', why: path})]})(d) }, act: upd('You have to choose', 'it never ends by itself, and cannot be started again')},
  'update-many': {at: 's/s3', data: d => { const steps = []; for (let i = 0; i < 40; i++) { d.state.sessions.push(session('x' + i, 'Another session ' + i, 'running', 5)); steps.push(waited('y' + i, 'x' + i, i % 3 ? 'step' : 'helper', 60 - i, 'something that takes long', {tool: i % 3 ? 'Bash' : ''})) } updating('gathering', {steps})(d) }, act: async p => {
    await upd('Waits for 40 sessions', [])(p); await p.getByRole('button', {name: 'Call off'}).click({trial: true});
    await p.locator('#updwho').evaluate(e => { e.scrollTop = 900 }); await p.evaluate(() => { const u = structuredClone(update); u.steps[30].text = 'news'; on.update(u); if ($('updwho').scrollTop !== 900) throw new Error('news moves the list') });
    const h = await p.locator('#body').evaluate(e => e.clientHeight / innerHeight); if (h < .45) throw new Error(`the conversation keeps ${Math.round(h * 100)}% of the screen`);
  }},
  'session-computer-off': {at: 's/s7'},
  // Archived: Take back in the dialog sends that, and closes it. In a folder that is not linked any more it would put
  // the session in no list, so there it says what to do instead. One that somebody in the list leads has its place there.
  'session-take-back': {at: 's/s6', act: async p => { await press('Diagnostics, archive or delete')(p); await p.getByText('Taking it back puts it in the list again.').waitFor(); await takesBack(p, 's6') }},
  'session-take-back-asked': {both: true, at: 's/s6', act: async p => { await press('Diagnostics, archive or delete')(p); await p.getByRole('dialog').getByRole('button', {name: 'Take back'}).waitFor() }},
  'session-take-back-unlinked': {both: true, at: 's/s6', data: unlinked, act: async p => {
    await press('Diagnostics, archive or delete')(p); const box = p.getByRole('dialog'); await box.getByText('webshop is not linked on desktop any more. Link it again, then take this session back to go on there.').waitFor();
    if (await box.getByRole('button', {name: /Take back|Archive/}).count() || await box.getByText('puts it').count()) throw new Error('the dialog offers what does nothing'); await box.getByRole('button', {name: 'Delete'}).waitFor();
  }},
  'session-put-away': {at: 's/s2', act: press('Archive or delete')},
  'models': {at: 's/s2', act: press(/ ▾$/)},
  'models-own': {at: 's/s5', act: press(/ ▾$/)},
  'context': {at: 's/s2', data: full_(48000)},
  'context-open': {at: 's/s2', data: full_(48000), act: press(/^Context/)},
  'context-manual': {at: 's/s2', data: full_(150000, {manual: true}), act: press(/^Context/)},
  'context-near': {at: 's/s2', data: full_(150000, {manual: true})},
  'context-compacting': {at: 's/s2', both: true, data: d => { full_(150000)(d); Object.assign(d.state.sessions[1], {compacting: true, packing: NOW - 42e3}) }, act: async p => { await p.locator('.now:not(.below)', {hasText: 'Compacting'}).getByText('42s').waitFor() }},
  // A session that just began was not measured yet, also if its model has a limit.
  'context-not-yet': {at: 's/s2', both: true, data: d => { delete d.state.sessions[1].context; d.state.rooms = {'claude/m1': {limit: 120000}} }, act: async p => { await p.getByText('Write a file hello.txt').last().waitFor(); await p.locator('#log .u').first().waitFor(); if (await p.getByText('Connecting').count()) throw new Error('it says that it connects') }},
  // Escape first closes the panel, wherever the focus is, and what was typed in it stays.
  'context-escape': {at: 's/s3', data: d => { crew('s3')(d); full_(48000)(d); Object.assign(d.state.sessions[2], {context: d.state.sessions[1].context, state: 'idle', prs: []}) }, act: async p => {
    const stays = p.getByLabel('What must stay'), key = p.getByRole('button', {name: /^Context/});
    await key.click(); await stays.fill('the names of the clients'); await p.keyboard.press('Escape'); await stays.waitFor({state: 'hidden'}); await goes(p, 's/s3', 'Escape in the panel');
    if (!await key.evaluate(b => b === document.activeElement)) throw new Error('the focus is lost');
    await key.click(); if (await stays.inputValue() !== 'the names of the clients') throw new Error('what was typed is gone');
    await p.locator('#log').focus(); await p.keyboard.press('Escape'); await stays.waitFor({state: 'hidden'}); await goes(p, 's/s3', 'Escape beside the panel');
    await p.keyboard.press('Escape'); await goes(p, 's/s0', 'Escape without the panel'); await p.evaluate(() => go('s/s3')); await key.click(); await stays.waitFor();
  }},
  'context-escape-size': {at: 's/s5', data: d => { crew('s5')(d); d.state.sessions[4].context = {used: 23000} }, act: async p => {
    const size = p.getByLabel('Size in tokens'), key = p.getByRole('button', {name: /^Context/});
    await key.click(); await size.fill('65536'); await p.keyboard.press('Escape'); await size.waitFor({state: 'hidden'}); await goes(p, 's/s5', 'Escape in the size');
    await key.click(); if (await size.inputValue() !== '65536') throw new Error('the size is gone');
  }},
  'context-size-unknown': {at: 's/s5', data: d => { d.state.sessions[4].context = {used: 23000} }, act: press(/^Context/)},
  'fits-not': {at: 's/s2', data: full_(48000), act: p => p.getByLabel('Message').fill('word '.repeat(160000))},
  'fits-in-part': {at: 's/s2', data: full_(48000), act: other},
  'fits-smaller-model': {at: 's/s5', data: d => { const [a] = d.state.computers[0].accounts.filter(a => a.id === 'a4'); a.models = [...a.models, {id: 'small', name: 'small-model', size: 32768}]; d.state.sessions[4].context = {used: 48000, size: 65536}; d.state.sessions[4].state = 'idle' }, act: async p => { await press(/ ▾$/)(p); await p.getByRole('dialog').getByRole('button', {name: /^small-model/}).click(); await p.getByText('Compact it before').waitFor() }},
  'context-compacted': {at: 's/s2', both: true, data: full_(9000), talk: [...talk, ['compacted', {ok: true, before: 150000, after: 9000, text: 'The person wants a file and a test run.'}], ['compacted', {text: 'there is too little to summarise'}]], act: async p => { await p.getByText('The person wants a file').waitFor(); await p.getByText('Not compacted').waitFor(); await p.getByRole('button', {name: 'Show all'}).waitFor({state: 'hidden', timeout: 3000}) }},
  'compacted-long': {at: 's/s2', both: true, data: full_(9000), talk: [...talk, ['compacted', {ok: true, auto: true, before: 150000, after: 9000, text: summed}]], act: async p => { await p.getByRole('button', {name: 'Show all'}).waitFor(); if (await p.locator('.packed .a').evaluate(e => e.clientHeight > 130)) throw new Error('a long summary takes the page') }},
  'compacted-long-open': {at: 's/s2', both: true, data: full_(9000), talk: [...talk, ['compacted', {ok: true, auto: true, before: 150000, after: 9000, text: summed}]], act: async p => { await press('Show all')(p); await p.getByRole('button', {name: 'Show less'}).waitFor(); if (await p.locator('.packed .a').evaluate(e => e.scrollHeight > e.clientHeight + 1)) throw new Error('a part of the summary stays hidden') }},
  'compacted-no-summary': {at: 's/s2', both: true, data: full_(9000), talk: [...talk, ['compacted', {ok: true, auto: true, before: 150000, after: 9000}], ['text', {text: 'I go on with the test.'}]], act: async p => { await p.getByText('Compacted', {exact: true}).waitFor(); if (await p.locator('.packed .a, .packed button').count()) throw new Error('there is no summary to show') }},
  // The question for the size after it can fail.
  'compacted-no-size': {at: 's/s2', data: full_(9000), talk: [...talk, ['compacted', {ok: true, auto: true, before: 150000, text: 'The person wants a file and a test run.'}], ['compacted', {ok: true, before: 9000, after: 9000}]], act: async p => {
    await says(p, '#log', 'Compacted from 150K · by itself', 'Compacted 9K, no smaller · by you'); if ((await p.locator('.packed').first().innerText()).includes('smaller')) throw new Error('it says that it is no smaller, and nobody knows');
  }},
  'compacted-failed': {at: 's/s2', both: true, data: full_(150000), talk: [...talk, ['compacted', {text: 'API Error: 529 ' + long}]], act: async p => { await p.getByText('Not compacted').waitFor(); if (await p.locator('.packed').evaluate(e => e.scrollWidth > e.clientWidth)) throw new Error('a part of the reason is cut off') }},
  'diagnostics': {at: 'd/s1'},
  'diagnostics-turn': {at: 'd/s1', act: p => p.locator('.diag summary').nth(1).click()},
  'diagnostics-wrong': {at: 'd/s1', act: async p => { await p.locator('.diag summary').nth(2).click(); await p.locator('.diag summary').nth(2).evaluate(e => e.scrollIntoView()) }},
  'diagnostics-one-turn': {at: 'd/s2', data: d => { d.report.turns = [d.report.turns[3]]; d.report.count = 1; d.report.bad = 0 }},
  'diagnostics-empty': {at: 'd/s2', data: d => { d.report = {turns: [], count: 0, bad: 0, total: {}, tools: []} }},
  'remembers': {at: 'm/s0', both: true, data: keeping(), act: async p => {
    const text = await p.locator('.pg').innerText();
    for (const x of ['Coordinator of clients', '2 decisions, and 2 messages with something', 'A name such as [d2]', 'NOT red', 'It said: Do you want 1 picture', 'You refused', 'At work: the order button (s1).\nWaits:']) if (!text.includes(x)) throw new Error(`without "${x}"`);
    if (text.indexOf('d2 ·') > text.indexOf('d1 ·')) throw new Error('the newest decision is not first');
  }},
  'remembers-empty': {at: 'm/s0', both: true, data: d => { crew()(d) }, act: p => p.getByText('Nothing yet.').waitFor()},
  'remembers-many': {at: 'm/s0', both: true, data: keeping({decisions: [...Array(60)].map((_, i) => decided(i + 1, i % 3 ? 'the start page' : long, i % 4 ? 'Yes, do it.' : long + '. ' + long + '.')), left: 412, noes: 3}), act: async p => {
    if (await p.locator('.kept', {hasText: /d\d+ ·/}).count() !== 60) throw new Error('not all 60'); await p.getByText('60 decisions, and 414 messages').waitFor(); await p.getByText('412 older messages and 3 older refusals did not fit').waitFor({state: 'attached'});
  }},
  'remembers-many-end': {at: 'm/s0', data: keeping({decisions: [...Array(60)].map((_, i) => decided(i + 1, 'the start page', 'Yes, do it.')), left: 412, noes: 3}), act: p => p.getByText('did not fit').scrollIntoViewIfNeeded()},
  'remembers-only-words': {at: 'm/s0', both: true, data: keeping({decisions: [], state: undefined, at: undefined}), act: async p => { await p.getByText('None was kept.').waitFor(); await p.getByText('0 decisions, and 2 messages').waitFor() }},
  'remembers-long': {at: 'm/s0', both: true, data: keeping({decisions: [decided(1, 'x'.repeat(300), 'https://example.com/' + 'a-long-address/'.repeat(30)), decided(2, '**bold** ![x](https://example.com/x.png)', '<img src=x> [a link](https://example.com)\u202e `code`\n\n    and   spaces')], state: 'w'.repeat(900) + '\n# no title', open: [{seq: 5, at: NOW, text: 'y'.repeat(700), before: 'z'.repeat(300)}]}), act: async p => {
    if (await p.locator('.pg img, .pg a, .pg code, .pg strong').count()) throw new Error('the words became something else');
    await p.getByText('U+202E').first().waitFor();
  }},
  // Words of a decision that do not fit as a whole say so, and others do not.
  'remembers-part': {at: 'm/s0', both: true, data: keeping({decisions: [decided(1, 'what not to merge', 'Do not do these:\n[…]\n- merge 13'), {...decided(2, 'the merge', 'merge it'), part: true}, {...decided(3, 'the shop', 'Merge 12.'), more: true}]}), act: async p => {
    await p.locator('.kept', {hasText: 'd3 ·'}).getByText('You wrote more in that message').waitFor(); if (await p.getByText('You wrote more in that message').count() !== 1) throw new Error('not one that says more');
    if (await p.locator('.kept', {hasText: 'Only a part of what you wrote there'}).count() !== 1) throw new Error('not one part'); await p.locator('.kept', {hasText: 'd2 ·'}).getByText('Only a part').waitFor();
    if (!await p.locator('.half').evaluate(e => e.scrollWidth <= e.clientWidth && getComputedStyle(e).textOverflow !== 'ellipsis')) throw new Error('it is cut off');
  }},
  'remembers-loading': {at: 'm/s0', both: true, data: d => { crew()(d); d.keeps = 'wait' }, act: p => p.getByText('Loading…').waitFor()},
  'remembers-fails': {at: 'm/s0', both: true, data: d => { crew()(d); d.keeps = 'the server cannot be reached' }, act: async p => {
    const n = await p.evaluate(() => window.asked); await press('Try again')(p); await p.waitForFunction(n => window.asked > n, n); await p.getByRole('button', {name: 'Try again'}).waitFor();
  }},
  // What is there stays when the session changes and it cannot be read again.
  'remembers-live': {at: 'm/s0', data: keeping(), act: async p => {
    const n = await p.evaluate(() => { const n = window.asked; on.session({...state.sessions.find(s => s.id === 's0'), state: 'running'}); return n });
    await p.waitForFunction(n => window.asked === n + 1, n); await p.getByText('NOT red').waitFor();
  }},
  'remembers-button': {at: 's/s0', both: true, data: keeping(), talk: crewTalk, act: async p => {
    for (const [id, n] of [['s1', 0], ['s2', 0], ['s0', 1]]) {
      await p.evaluate(id => putAway(id), id); await p.getByRole('dialog').getByRole('button', {name: 'Diagnostics'}).waitFor();
      if (await p.getByRole('button', {name: 'What it remembers'}).count() !== n) throw new Error(`${id} has ${n ? 'no' : 'a'} button`);
      if (!n) await p.getByRole('dialog').getByRole('button', {name: 'Close'}).click();
    }
  }},
  'remembers-button-lead': {at: 's/s1', data: aLead(), act: async p => { await press('Diagnostics, archive or delete')(p); await p.getByRole('dialog').getByRole('button', {name: 'Diagnostics'}).waitFor(); if (await p.getByRole('button', {name: 'What it remembers'}).count()) throw new Error('a lead has the button') }},
  // From the conversation to a decision whose message is not loaded, and back to the list.
  'remembers-tap': {at: 's/s0', page: 60, talk: farBack, data: keeping({decisions: [...Array(20)].map((_, i) => decided(i + 1, 'the start page', 'Yes, do it.')).concat(decided(21, 'which button', 'Make the order button blue, NOT red.', 42))}), act: async p => {
    if (await p.locator('#log').getByText('NOT red').count()) throw new Error('it is loaded already');
    await p.evaluate(() => putAway('s0')); await p.getByRole('dialog').getByRole('button', {name: 'What it remembers'}).click();
    await p.locator('.kept', {hasText: 'NOT red'}).click(); await atTop(p, 'Make the order button blue, NOT red.');
  }},
  'remembers-tap-back': {at: 'm/s0', page: 60, talk: farBack, data: keeping({decisions: [...Array(40)].map((_, i) => decided(i + 1, 'the start page', 'Yes, do it.', 42))}), act: async p => {
    const row = p.locator('.kept', {hasText: 'd5 ·'}); await row.scrollIntoViewIfNeeded(); const y = await p.locator('.pg').evaluate(e => e.scrollTop); if (!y) throw new Error('it does not scroll');
    await row.click(); await atTop(p, 'Make the order button blue, NOT red.'); await p.goBack(); await row.waitFor();
    if (Math.abs(await p.locator('.pg').evaluate(e => e.scrollTop) - y) > 2) throw new Error('not back at the same place');
  }},
  'anew-short': {at: 's/s0', both: true, data: crew(), talk: [...crewTalk, anew(keptShort), ['text', {text: 'I go on with the button.'}]], act: async p => { await p.getByText('Compacted', {exact: true}).waitFor(); await p.locator('.packed').getByText('by itself').waitFor(); if (await p.getByRole('button', {name: 'Show all'}).isVisible()) throw new Error('there is nothing more to show') }},
  'anew-long': {at: 's/s0', both: true, data: crew(), talk: [...crewTalk, anew(keptLong)], act: p => p.getByRole('button', {name: 'Show all'}).waitFor()},
  'anew-long-open': {at: 's/s0', both: true, data: crew(), talk: [...crewTalk, anew(keptLong)], act: async p => { await press('Show all')(p); await p.getByRole('button', {name: 'Show less'}).waitFor(); await p.getByText('All of it is under What it remembers.').scrollIntoViewIfNeeded() }},
  // Above the row stands all that was said before.
  'anew-scroll': {at: 's/s0', page: 60, data: crew(), talk: [...farBack, anew(keptLong), ...Array(30).fill(['text', {text: long}]), anew(keptShort), ['user', {text: 'And now?'}], ...Array(30).fill(['text', {text: long}])], act: async p => {
    const first = p.getByText('The very first message', {exact: true}), log = p.locator('#log');
    for (let i = 0; i < 40 && !await first.count(); i++) { await log.evaluate(l => { l.scrollTop = 0 }); await p.waitForTimeout(50) }
    await first.scrollIntoViewIfNeeded(); if (await p.locator('.packed').count() !== 2) throw new Error('not both rows');
  }},
  'diagnostics-all': {at: 'diagnostics'},
  'diagnostics-all-empty': {at: 'diagnostics', data: d => { d.fleet = [] }},
  'message-too-long': {at: 's/s2', data: full_(9000, {size: 20000}), act: p => p.getByRole('textbox', {name: 'Message'}).fill('word '.repeat(16000))},
  'session-asks-note': {at: 's/s1', talk: asks({tool: 'Notes', text: 'Change skill review', why: 'What later sessions are told only changes after a person approves it', detail: 'Change skill review, for every folder\n\n- Look again.\n+ Look at your work again.\n\nThe agent says: this was missing'})},
  'lead': {at: 's/s1', data: aLead(), talk: leadTalk},
  'lead-open': {at: 's/s1', data: aLead(), talk: leadTalk, act: async p => { if (!await p.locator('.tasks ol').isVisible()) await p.locator('.tasks summary').click(); if (await p.evaluate(() => { const at = q => document.querySelector('.tasks ' + q).getBoundingClientRect().left; return Math.abs(at('summary') - at('li')) > 1 })) throw new Error('the title of the tasks is not above them'); await p.locator('.ln > button', {hasText: /Report.*Write a file/}).first().click() }},
  'lead-no-tasks-yet': {at: 's/s1', data: aLead([])},
  'lead-asks-merge': {at: 's/s1', data: aLead(), talk: asks({tool: 'Merge', text: 'example/webshop#12', detail: 'Order button on small screens\nexample/webshop#12, into main\nchecks: passed\nlast commit: 0123456789ab', why: 'This can go live by itself'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'lead-asks-lead': {at: 's/s1', both: true, data: aLead(), talk: asks({tool: 'Sessions', text: 'Start a lead in ' + deep, detail: 'Start a lead in ' + deep + '\nwith personal m1 high\nIt works in the sandbox.\nA lead keeps a list of tasks for one goal, and starts sessions of its own for them, one at a time. It does that without the coordinator, but only where the coordinator may too. It can merge the pull requests of those sessions, and that asks where it would ask the coordinator. It cannot start another lead.\n\nThe message:\nLead the new checkout.', why: 'This computer is set to ask first'}), act: async p => { await p.locator('.ask b', {hasText: 'May I start a lead?'}).waitFor(); await p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight }) }},
  // A question of an app from before the role was called lead.
  'lead-asks-older': {at: 's/s1', old: true, data: aLead(), talk: asks({tool: 'Sessions', text: 'Start a manager in ' + deep, detail: 'Start a manager in ' + deep + '\nIt works in the sandbox.', why: 'This computer is set to ask first'}), act: p => p.locator('.ask b', {hasText: 'May I start a lead?'}).waitFor()},
  'lead-asks-session': {at: 's/s1', data: aLead(), talk: asks({tool: 'Sessions', text: 'a session directly on the computer', detail: 'Start a session in ' + deep + '\nIt works directly on the computer, outside the sandbox.', why: 'This computer is set to ask first'}), act: p => p.locator('#log').evaluate(l => { l.scrollTop = l.scrollHeight })},
  'led': {at: 's/s2', data: aLead(), talk: [['user', {from: 's1', by: long, text: 'Make the button larger.'}], ...talk.slice(1, 4)]},
  'list-lead': {width: 1200, data: aLead(), act: folder('webshop')},
  'crew': {at: 's/s0', data: crew(), talk: crewTalk, act: async p => {
    const n = await p.locator('#log .th').count(); if (n !== 3) throw new Error(`${n} cards of threads, not 3`);
    if (await p.locator('#log .th:visible').count()) throw new Error('a card of a thread stands outside the line of its turn');
    await p.locator('#log .turnline > button').click();
    await p.locator('#log .th', {hasText: 'Make the order button'}).waitFor();
  }},
  // A lead stands with its coordinator, and has threads of its own when it is open.
  'crew-lead': {at: 's/s0', on: 'window', both: true, width: 1440, data: chain(), talk: crewTalk, act: async p => {
    const m = p.locator('#crew .pc', {hasText: 'Lead the new checkout'}); await m.getByText('lead · 2 threads').waitFor(); await m.getByText('! 1 thread waiting for you').waitFor(); await m.getByText('Tasks 1/3').waitFor(); await m.locator('.st.asking', {hasText: 'asks you'}).waitFor();
    if (await p.locator('#crew .row', {hasText: 'Make the order'}).count()) throw new Error('a thread of the lead stands with the coordinator too');
    if (await p.locator('#in .row', {hasText: /Lead the new|Make the order|Look at the slow/}).count()) throw new Error('a thread is in the second sidebar');
    if (await p.locator('main .upto').isVisible()) throw new Error('a coordinator has a way back to nobody');
  }},
  // Who works under a session, with what each does now.
  'works': {at: 's/s0', both: true, width: 1440, data: everyone, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: 'Who works 6'}).click();
    await says(p, '#crew', 'Waiting for you 2 Make the order', 'On its way 3', 'Subagents 5', 'At rest 2', 'asks you session · Opus 5.6 · webshop 1m Bash: Remove the old build', 'Look at the slow start page working', 'working session · 3 subagents · Opus 5.6 · webshop 12m Bash: Run the tests of the start page 14s', 'Update the packages stopped', 'You have reached the limit', 'failed Ask the server', '31s Failed: The server did not answer', 'stopped Look at the old design 40s Stopped, because the turn ended', 'done Find every place that sets the width done in 1m', 'Write a file hello.txt ready', 'ready session · Opus 5.6 · webshop 4m ago Sort', 'Sort the photos not reachable', 'laptop is not reachable, last seen 10:20', 'Write the text for the new page working', 'sent session', 'Waits for desktop');
    if (await p.locator('#crew button', {hasText: 'Read the tests of the order'}).count() !== 1) throw new Error('a subagent cannot be opened');
    if (await p.locator('#crew summary').evaluateAll(l => l.some(e => { const [a, b] = [...e.children].map(x => x.getBoundingClientRect()); return a.height > 25 || b.height > 25 || a.right > b.left || e.children[0].scrollWidth > e.children[0].clientWidth }))) throw new Error('the name of a group and its number stand over each other');
    await stays(p);
  }},
  // The computer has the next message, but the turn did not begin: what is known is of the one before.
  'works-begins': {at: 's/s0', width: 1440, data: d => { crew('s3')(d); Object.assign(d.state.sessions.find(s => s.id === 's3'), {updated: NOW - 2 * MIN, prs: [], now: {since: NOW - 190 * MIN, ended: NOW - 180 * MIN, text: 'The start page is fast again.'}}) }, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
    await says(p, '#crew', 'On its way 1', 'waits session · Opus 5.6 · webshop 2m ago Still has to begin');
    // Once it begins, the time is that of its own turn.
    await p.evaluate(() => { const s = state.sessions.find(s => s.id === 's3'); on.session({...s, now: {since: Date.now() - 5000}}) }); await says(p, '#crew', 'working session · Opus 5.6 · webshop 5s Thinks');
    await p.evaluate(() => { const s = state.sessions.find(s => s.id === 's3'); on.session({...s, now: {since: Date.now() - 190 * 6e4, ended: Date.now() - 180 * 6e4}}) });
  }},
  'works-subagents': {at: 't/s0', on: 'phone', width: 390, height: 844, data: everyone, act: async p => { const r = p.locator('#crew .job', {hasText: 'Try the button'}); await r.waitFor(); await r.evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'works-grey': {at: 's/s0', width: 1440, data: everyone, talk: crewTalk, act: async p => { if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click(); await grey(p) }},
  'works-ten': {at: 's/s0', width: 1440, both: true, data: ten, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: 'Who works 10'}).click();
    await says(p, '#crew', 'On its way 5', 'Subagents 5', 'Workmate: share file: report.html', '1h 10m', 'Thinks');
    const over = await p.locator('#crew').evaluate(e => e.scrollHeight - e.clientHeight); if (p.viewportSize().width > 700 && over > 0) throw new Error(`ten at work are ${over} px too high for the window`);
  }},
  'works-many': {at: 's/s0', on: 'window', width: 1440, data: d => { crew('none')(d); Object.assign(d.state.sessions.at(-1), {now: {...ended('All of it was read.', ...[...Array(20)].map((_, i) => sub('w' + i, `Read part ${i + 1} of the plan`, 'done', 30, 60 + i * 9, 'It is clear'))), more: 5}}) }, talk: crewTalk, act: p => says(p, '#crew', 'Subagents 25', 'and 5 more subagents')},
  'works-line': {at: 's/s0', data: everyone, talk: crewTalk, act: async p => {
    await says(p, '#log .subs', 'Subagents 2 at work, 1 failed, 1 stopped, 1 done');
    const phone = !await p.locator('#crew').isVisible(); await p.locator('#log .subs button:visible').click(); await p.locator('#crew [data-k^="sub/"]').first().waitFor(); if (phone) { await goes(p, 't/s0', 'the line of the subagents'); await p.goBack(); await p.locator('#log .subs').waitFor() }
  }},
  // A session without a role has no column, so they stand in its conversation.
  'works-session': {at: 's/s3', both: true, data: everyone, talk: [...busy.slice(0, 1), ...helpers.map(x => ['tool', {id: x.id, tool: 'Agent', text: x.name, detail: 'prompt: Look'}]), ['result', {id: 'b3', ok: true, text: 'The width is set in cart.css'}]], act: async p => {
    await says(p, '#log .subs', 'Subagents: 2 at work, 1 done', 'working Read the tests of the order button 4m Read: tests/order-button.test.js 3s', 'working Try the button on a small screen 3m', 'done Find every place that sets the width done in 1m The width is set');
    await p.evaluate(() => { const s = state.sessions.find(s => s.id === 's3'), head = document.querySelector('#log .subs summary'); head.focus(); on.session({...s, now: {...s.now, subs: s.now.subs.map(x => ({...x, state: 'done', ended: x.since + 9000}))}}); if (document.activeElement !== head) throw new Error('the focus is gone'); if (!head.textContent.includes('3 done')) throw new Error('it says ' + head.textContent); on.session(s) });
  }},
  // One subagent, opened from its row: only its own steps, and the newest one is open.
  'subagent': {...atB1({now: doing(12, '', '', 0, ...helpers)}), both: true, width: 1440, act: async p => {
    await says(p, 'main', '← Back to Look at the slow start page', 'Read the tests of the order button working 4m', 'Task from Look at the slow start page Read every test', 'Change nothing.', 'Grep order-button done', 'Bash npm test failed', 'Read tests/order-button.test.js', 'A subagent only gets work from its session.');
    const t = await p.locator('#log').innerText(); for (const x of ['small.css', 'own.js', 'run_in_background', 'Make the order button']) if (t.includes(x)) throw new Error('it shows ' + x);
    const open = await p.locator('#log .ln').evaluateAll(l => l.map(e => +(e.querySelector('button').ariaExpanded === 'true')).join('')); if (open !== '1001') throw new Error('these are open: ' + open);
    if (await p.locator('textarea, .now, .run').count()) throw new Error('it has more than a subagent has');
  }},
  'subagent-phone': {...atB1({now: doing(12, '', '', 0, ...helpers)}), on: 'phone', width: 390, height: 844},
  'subagent-asks': {...atB1({state: 'asking', now: doing(12, '', '', 0, step(helpers[0], 'Bash', 'npm test', 65, 'asking'), helpers[1])}, ['ask', {id: 'q8', parent: 'b1', tool: 'Bash', text: 'npm test', detail: 'npm test'}], ['ask', {id: 'q9', parent: 'b2', tool: 'Write', text: 'cart.css', detail: 'cart.css'}]), both: true, act: async p => {
    await says(p, 'main', 'asks you 4m', 'May I use Bash?'); if (await p.locator('.ask').count() !== 1) throw new Error('it shows the question of another one');
    // The answer leaves it here as a step, and takes it out of the conversation.
    await p.evaluate(() => add([{seq: ses.last + 1, at: Date.now(), kind: 'answer', id: 'q8', ok: true, by: 'phone'}])); await says(p, '#log', 'Approved Bash · phone');
    await p.evaluate(() => go('s/s3')); await p.locator('#log .ask').nth(1).waitFor(); await p.evaluate(() => { add([{seq: ses.last + 1, at: Date.now(), kind: 'answer', id: 'q8', ok: true, by: 'phone'}]) });
    await says(p, '#log', 'May I use Write?'); if (await p.locator('#log .ask').count() !== 1 || (await p.locator('#log').innerText()).includes('Approved')) throw new Error('the answered question of a subagent stays in the conversation');
    await p.evaluate(() => go('s/s3/b1')); await p.locator('#log .ask').waitFor();
  }},
  // An update keeps a question open here too, and closes the others.
  'subagent-parked-asks': {...atB1({state: 'asking', parked: true, now: ended('', sub('b1', helpers[0].name, 'stopped', 4, 60))}, ['ask', {id: 'gone', parent: 'b1', tool: 'Bash', text: 'npm run old', detail: 'npm run old'}], ['ask', {id: 'q8', parent: 'b1', tool: 'Bash', text: 'npm test', detail: 'npm test'}], ['stopped', {cut: 'update', text: 'Workmate is being updated', asks: ['q8']}]), act: async p => {
    await says(p, '#log', 'May I use Bash?', 'npm test'); if (await p.locator('#log .ask').count() !== 1) throw new Error('not one question is open');
  }},
  // Its turn is over and the next one runs, so all that is known comes from the steps.
  'subagent-done': {...atB1({now: doing(1, 'Read', 'next.js', 5)}, ['result', {id: 'b1', ok: true, text: report, at: NOW - MIN}], ['done', {ms: 9000}], ['user', {text: 'And the next page'}]), both: true, act: async p => {
    await says(p, 'main', 'Read the tests of the order button done 3m', 'The others are fine. I changed nothing.'); if (await p.locator('.spin').count()) throw new Error('a step still turns');
  }},
  'subagent-failed': {...atB1({now: ended('It failed.', sub('b1', helpers[0].name, 'failed', 4, 90, 'The model did not answer'))}, ['result', {id: 'b1', ok: false, text: 'The model did not answer', at: NOW - MIN}]), act: p => says(p, 'main', 'failed 1m', 'Failed: The model did not answer')},
  'subagent-stopped': {...atB1({state: 'failed', now: ended('The computer stopped', sub('b1', helpers[0].name, 'stopped', 4, 180))}, ['ask', {id: 'q8', parent: 'b1', tool: 'Bash', text: 'npm test', detail: 'npm test'}], ['stopped', {text: 'The computer stopped', at: NOW - MIN}]), act: async p => {
    await says(p, 'main', 'stopped 3m', 'Stopped, because the turn ended: The computer stopped', 'Not needed Bash'); if (await p.locator('.ask').count()) throw new Error('it still asks');
  }},
  // An error, such as a used up limit, ends the turn too, and is why it stopped.
  'subagent-limit': {...atB1({state: 'failed', now: ended('You have reached the limit of your plan', sub('b1', helpers[0].name, 'stopped', 4, 180))}, ['done', {text: 'You have reached the limit of your plan', at: NOW - MIN}]), act: p => says(p, 'main', 'stopped 3m', 'Stopped, because the turn ended: You have reached the limit of your plan')},
  // The server starts again while the page opens: it asks once more, and what comes after that is there too.
  'subagent-first-fails': {...atB1({now: doing(12, '', '', 0, ...helpers)}), data: d => { d.fails = 2; d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, act: async p => {
    await says(p, 'main', 'Task from Look at the slow start page', 'Grep order-button done');
    await p.evaluate(() => on.steps({session: 's3', events: [{seq: ses.last + 1, at: Date.now(), kind: 'tool', id: 'k1', parent: 'b1', tool: 'Read', text: 'after-that.css'}]})); await says(p, '#log', 'Read after-that.css');
    if (await p.locator('#note').isVisible()) throw new Error('it still says that something went wrong');
  }},
  'subagent-long-names': {...atB1({title: long + ' ' + long, now: doing(12, '', '', 0, {...helpers[0], name: long.slice(0, 79) + '…'})}), width: 1024},
  'subagent-nothing-yet': {at: 's/s3/b2', data: d => { d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, talk: sideBySide.slice(0, 3), act: p => says(p, 'main', 'Try the button on a small screen working 3m', 'No steps of it are known.')},
  // An app from before that does not say of whom a step is, so this one stands in the conversation.
  'subagent-older-app': {at: 's/s3/b2', data: d => { d.state.sessions[2].now = doing(12, 'Read', 'small.css', 5, ...helpers.map(({tool, text, from, ...x}) => x)) }, talk: [...sideBySide.slice(0, 3), ...tool('o1', 'Read', 'small.css')], act: async p => {
    await says(p, 'main', 'Try the button on a small screen working 3m', 'No steps of it are known.'); await p.evaluate(() => go('s/s3')); await p.locator('#log .ln', {hasText: 'small.css'}).first().waitFor(); await p.evaluate(() => go('s/s3/b2')); await says(p, 'main', 'No steps of it are known.');
  }},
  'subagent-off': {...atB1({computer: 'c2', now: doing(12, '', '', 0, ...helpers)}), act: async p => { await says(p, 'main', 'not reachable', 'laptop is not reachable. You see how it was at 10:20.', 'npm test'); if (await p.locator('.spin').count()) throw new Error('a step turns on a computer that is not reachable') }},
  'subagent-unknown': {at: 's/s3/not%2Fthere', talk: sideBySide, act: async p => { await says(p, 'main', 'Subagent', 'This session has no such subagent.'); await p.getByRole('button', {name: 'Go to the session'}).click(); await goes(p, 's/s3', 'the button'); await p.getByLabel('Message').waitFor() }},
  // What comes in while it is open: only its own steps, and the one before folds.
  'subagent-live': {...atB1({now: doing(12, '', '', 0, ...helpers)}), act: async p => {
    const bad = await p.evaluate(async () => {
      const bad = [], log = $('log'), s = () => state.sessions.find(s => s.id === 's3'), must = (ok, what) => ok || bad.push(what), open = () => [...log.children].filter(e => e.says && !e.children[1].hidden).map(e => e.says[1]).join();
      const come = (...list) => on.steps({session: 's3', events: list.map(([kind, more], i) => ({seq: ses.last + 1 + i, at: Date.now(), kind, ...more}))});
      on.delta({session: 's3', text: 'It is of the session'}); come(['tool', {id: 'k1', parent: 'b1', tool: 'Read', text: 'cart.test.js'}], ['tool', {id: 'k2', parent: 'b2', tool: 'Read', text: 'of-another.css'}], ['text', {text: 'The session says this'}]);
      must(open() === 'cart.test.js', 'open is ' + open()); must(!/of-another|session says|is of the session/.test(log.textContent), 'it shows steps of others'); must(atEnd(log), 'it does not follow the end');
      const button = [...log.children].filter(e => e.says).at(-1).firstChild; button.focus(); on.session({...s(), updated: s().updated + 1}); must(document.activeElement === button, 'news takes the focus');
      come(['result', {id: 'k1', parent: 'b1', ok: true, text: 'fine'}], ['result', {id: 'b1', ok: true, text: 'All of it is **clear**.'}]); on.session({...s(), now: {...s().now, subs: s().now.subs.map(x => x.id === 'b1' ? {...x, state: 'done', ended: Date.now()} : x)}});
      must(!open(), 'at the end this is open: ' + open()); must(log.querySelector('.a strong, .a b')?.textContent === 'clear', 'the report does not show'); must(document.querySelector('#head').textContent.includes('done'), 'the head does not say done');
      return bad;
    }); if (bad.length) throw new Error(bad.join('; '));
  }},
  // Three at work in the middle of a turn of 500 steps. The page has only the last of those, also when it loads again.
  'subagents-three-again': {at: 's/s3', page: 60, data: d => { d.state.sessions[2].now = doing(72, 'Bash', 'npm test', 14, sub('b1', 'Read the tests', 'running', 60), sub('b2', 'Try it on a small screen', 'running', 45), sub('b3', 'Find every place', 'running', 9)) }, talk: steady(500, 14).toSpliced(-21, 0, ['text', {text: words + '\n\n' + words}]), act: async p => {
    const three = async when => { await says(p, '#log .subs', 'Subagents: 3 at work', 'working Read the tests 1h', 'working Try it on a small screen 45m', 'working Find every place 9m'); if (await p.evaluate(() => ses.first <= 1)) throw new Error('all steps are there ' + when) };
    await p.locator('#log .subs').waitFor(); await three('at first'); await p.reload(); await p.locator('#log .subs').waitFor(); await three('after loading again');
  }},
  // Thousands of steps of subagents between those of the session: only its own are in the conversation, also with an older server, that sends all.
  'subagents-between': {at: 's/s3', page: 60, data: d => { d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, talk: between, act: async p => {
    if (await p.evaluate(() => ses.first) !== 1) throw new Error('not all of the session is there at once');
    await shown(p, '12 steps', 'own-8.js', 'own-9.js'); if (await p.evaluate(() => document.querySelector('#log').textContent.includes('sub-'))) throw new Error('steps of a subagent are in the conversation');
  }},
  'subagents-older-server': {at: 's/s3', page: 60, data: d => { d.older = true; d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, talk: between.slice(0, 400), act: async p => {
    await p.waitForFunction(() => ses.first === 1); if (await p.evaluate(() => document.querySelector('#log').textContent.includes('sub-'))) throw new Error('steps of a subagent are in the conversation');
    await p.evaluate(() => go('s/s3/b1')); await p.locator('#log .ln', {hasText: 'sub-'}).first().waitFor(); if ((await p.locator('#log').innerText()).includes('own-')) throw new Error('steps of the session are with the subagent');
  }},
  // More steps than come at once: reading on goes to the begin, below the task.
  'subagent-long': {at: 's/s3/b1', page: 60, data: d => { d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, talk: between.slice(0, 400), act: async p => {
    if (await p.evaluate(() => ses.first < 100)) throw new Error('all of it is there at once');
    for (let i = 0; i < 20 && await p.evaluate(() => ses.first) > 1; i++) { await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await calm(p) }
    const all = await p.locator('#log > .ln').evaluateAll(l => l.map(e => e.querySelector('.o').textContent)); if (all[0] !== 'from Look at the slow start page' || all[1] !== 'sub-0.js' || new Set(all).size !== all.length) throw new Error('the steps are ' + all.slice(0, 5) + ' … ' + all.length);
  }},
  // Back ends at the same place and the same row: from the end, from halfway, by key, bar and browser.
  'subagent-back': {at: 's/s3', page: 60, data: d => { d.state.sessions[2].now = doing(12, '', '', 0, ...helpers) }, talk: [...much, ...sideBySide], act: async p => {
    const row = () => rowOfB(p, 'Try the button'), there = () => p.locator('main .head h2', {hasText: 'Try the button'}).waitFor(), again = async () => { await p.locator('main textarea').waitFor(); await calm(p) };
    const on = async what => { const k = await p.evaluate(() => document.activeElement.dataset.k); if (k !== 'sub/b2') throw new Error(what + ': the focus is on ' + k) };
    for (const [what, back] of [['the bar', upBar], ['Escape', p => p.keyboard.press('Escape')], ['the browser', p => p.goBack()]]) {
      await row().focus(); await p.keyboard.press('Enter'); await there(); await goes(p, 's/s3/b2', 'the row'); await calm(p); await back(p); await again(); await goes(p, 's/s3', what); await on(what); if (!await asEnd(p)) throw new Error(what + ' does not go to the end');
    }
    while (!await p.locator('#log .a', {hasText: 'Answer 60.'}).count()) { await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await calm(p) }
    await p.locator('#log .a', {hasText: 'Answer 60.'}).evaluate(e => { document.querySelector('#log').scrollTop += e.getBoundingClientRect().top - 200 }); await calm(p);
    for (const [what, back] of [['the bar', upBar], ['Escape', p => p.keyboard.press('Escape')], ['the browser', p => p.goBack()]]) {
      const was = await spotOf(p, 'Answer 60.'); await row().evaluate(e => { e.focus({preventScroll: true}); e.click() }); await there(); await calm(p); await back(p); await again(); await p.locator('#log .a', {hasText: 'Answer 60.'}).waitFor(); await calm(p); await on(what + ', halfway');
      const now = await spotOf(p, 'Answer 60.'); if (Math.abs(now - was) > 2) throw new Error(`${what}, halfway: the place was ${was} and is ${now}`);
    }
  }},
  // A long list scrolls by itself: the row that led to the subagent is in sight again, and the conversation stays.
  'subagent-back-long-list': {at: 's/s3', page: 60, data: d => { d.state.sessions[2].now = doing(12, '', '', 0, ...[...Array(14)].map((_, i) => sub('b' + (i + 1), `Look at part ${i + 1}`, 'running', 4))) }, talk: [...much, ...sideBySide], act: async p => {
    for (const [name, k] of [['Look at part 13', 'sub/b13'], ['Look at part 2', 'sub/b2']]) {
      const row = rowOfB(p, name); await row.scrollIntoViewIfNeeded(); await calm(p); const was = await p.locator('#log').evaluate(l => l.scrollTop); await row.click(); await p.locator('main .head h2', {hasText: name}).waitFor(); await calm(p); await p.goBack(); await p.locator('main textarea').waitFor(); await calm(p);
      const now = await p.evaluate(() => { const e = document.activeElement, box = document.querySelector('.subs .rows'), a = box.getBoundingClientRect(), b = e.getBoundingClientRect(); return {k: e.dataset.k, seen: b.top >= a.top - 1 && b.bottom <= a.bottom + 1, scrolls: box.scrollHeight > box.clientHeight, top: document.querySelector('#log').scrollTop} });
      if (now.k !== k || !now.seen || !now.scrolls || Math.abs(now.top - was) > 2) throw new Error(`back from ${name}: ${JSON.stringify(now)}, and the conversation was at ${was}`);
    }
  }},
  // From the column, and on a phone from its page: the button of the phone goes back to that page.
  'subagent-back-column': {at: 's/s0', width: 1440, page: 60, data: everyone, talk: [...much, ...sideBySide], act: async p => {
    const row = p.locator('#crew button', {hasText: 'Try the button'}), phone = !await p.locator('#crew').isVisible(); if (phone) await p.getByRole('button', {name: /^Who works/}).click();
    await row.click(); await goes(p, 's/s0/b2', 'the row'); await p.locator('main .head h2', {hasText: 'Try the button'}).waitFor(); await calm(p);
    if (!phone && await row.getAttribute('aria-current') !== 'true') throw new Error('the column does not say which one is open');
    await p.goBack(); await calm(p); await goes(p, phone ? 't/s0' : 's/s0', 'the browser'); if (await p.evaluate(() => document.activeElement.dataset.k) !== 'sub/b2') throw new Error('the focus is not on the row');
  }},
  // Their begin is far back in a long turn, and the page has only its last steps.
  'works-session-long': {at: 's/s3', page: 60, data: everyone, talk: [...busy.slice(0, 1), ...helpers.map(x => ['tool', {id: x.id, tool: 'Agent', text: x.name}]), ...[...Array(250)].flatMap((_, i) => tool('n' + i, 'Read', `file-${i}.js`, true))], act: p => says(p, '#log .subs', 'Subagents: 2 at work, 1 done', 'Read the tests of the order button 4m', 'Try the button on a small screen 3m', 'Find every place that sets the width done in 1m')},
  'works-session-grey': {at: 's/s3', width: 390, data: everyone, talk: busy.slice(0, 1), act: grey},
  'works-session-done': {at: 's/s2', data: d => { d.state.sessions[1].now = ended('Both looked.', sub('b6', 'Try it', 'failed', 20, 90, 'The model did not answer'), {...helpers[2], said: ''}, sub('b7', long + ', on every phone that anybody still uses', 'stopped', 20, 4000)) }, act: async p => {
    await says(p, '#log .subs', 'Subagents: 1 failed, 1 stopped, 1 done', 'Failed: The model did not answer', '1h 6m Stopped');
    await p.evaluate(() => { const s = state.sessions.find(s => s.id === 's2'); on.session({...s, state: 'running', now: {since: Date.now()}}); if (document.querySelector('#log .subs')) throw new Error('they stay in the next turn'); on.session(s) });
  }},
  'works-tasks': {at: 's/m0', both: true, width: 1440, data: d => { chain('running', 's3')(d); const [s3, m0] = ['s3', 'm0'].map(id => d.state.sessions.find(s => s.id === id)); s3.now = doing(12, 'Bash', 'Run the tests', 14); m0.now = doing(3, 'Read', 'cart.css', 4); m0.tasks = [{text: 'Find out why the button is too small', state: 'done', note: 'a fixed width in cart.css', since: NOW - 40 * MIN, ms: 95 * MIN}, {text: 'Ask which phones count', state: 'done', since: NOW - 30 * MIN}, {text: long, state: 'busy', since: NOW - 26 * MIN}, {text: 'Look at the pictures', state: 'todo', since: NOW - 60 * MIN}, {text: 'Open a pull request', state: 'todo', since: NOW - 60 * MIN}] }, talk: leadTalk, act: async p => {
    const parts = await p.locator('.parts i:visible').evaluateAll(l => l.map(e => e.offsetHeight)); if (!parts.length || Math.max(...parts) > 12) throw new Error('the parts of the bar are as high as ' + parts);
    const phone = await p.evaluate(() => PHONE.matches), list = p.locator('.tasks ol');
    await says(p, '.tasks summary', 'Tasks 2/5', 'Make the order button', '26m', '2 done, 1 busy, 2 to do');
    if (await list.isVisible() === phone) throw new Error('the list is ' + (phone ? 'open' : 'folded'));
    // What a person chose stays, also when it is drawn again.
    await p.locator('.tasks summary').click(); await p.evaluate(() => { on.session({...state.sessions.find(s => s.id === 'm0'), updated: Date.now()}) });
    if (await list.isVisible() !== phone || !await p.evaluate(() => document.activeElement.matches('.tasks summary'))) throw new Error('drawn again the list is not as it was left');
    await p.locator('.tasks summary').click(); if (!phone) await says(p, '.tasks ol', 'done in 1h 35m', 'busy for 26m');
  }},
  'works-tasks-open': {at: 's/s1', on: 'phone', width: 390, data: aLead(), talk: leadTalk, act: async p => { await says(p, '.tasks summary', '! stuck: Ask which phones count'); await p.locator('.tasks summary').click() }},
  'crew-lead-busy': {at: 's/s0', on: 'window', width: 1440, data: chain('running', 's3'), talk: crewTalk, act: async p => { await p.locator('#crew .row', {hasText: 'Lead the new checkout'}).waitFor() }},
  'crew-lead-phone': {at: 't/s0', on: 'phone', both: true, data: chain('failed'), act: async p => { await p.locator('#crew .row', {hasText: 'Lead the new checkout'}).waitFor(); await p.locator('#tabs .st.asking').waitFor() }},
  'crew-lead-open': {at: 's/m0', both: true, width: 1440, data: chain(), talk: leadTalk, act: async p => { await p.locator('main .upto', {hasText: '← Back to Coordinator of clients'}).waitFor() }},
  'crew-lead-empty': {at: 's/m0', width: 1440, data: chain('running', 'none')},
  'crew-lead-chain': {at: 's/s0', on: 'window', width: 1440, data: chain('running'), talk: crewTalk, act: async p => {
    await p.locator('#crew .row', {hasText: 'Lead the new checkout'}).click(); await goes(p, 's/m0', 'the row'); await p.locator('#crew .row', {hasText: 'Look at the slow'}).click(); await goes(p, 's/s3', 'its thread');
    if (!await p.locator('#list .mk.sup.in').count()) throw new Error('the folder of the coordinator is not marked');
    await p.locator('main .upto .st.running').waitFor(); await upBar(p); await goes(p, 's/m0', 'the bar'); await calm(p);
    if (await p.evaluate(() => document.activeElement.dataset.k) !== 's3') throw new Error('the focus is not on the thread it came from');
    await p.keyboard.press('Escape'); await goes(p, 's/s0', 'Escape'); await calm(p);
    if (await p.evaluate(() => document.activeElement.dataset.k) !== 'm0') throw new Error('the focus is not on the lead');
    await p.keyboard.press('Escape'); await calm(p); await goes(p, 's/s0', 'Escape above all');
  }},
  // Put away, a lead gives its threads back to their folder.
  'crew-lead-away': {at: 's/s0', on: 'window', width: 1440, data: d => { chain()(d); d.state.sessions.at(-1).archived = true }, talk: crewTalk, act: async p => {
    await p.evaluate(() => choose(inFolder('c1', state.sessions.find(s => s.id === 's3').folder))); await p.locator('#in .row', {hasText: 'Look at the slow'}).waitFor();
  }},
  // The way back ends where the person was: in the middle, at the end, with each way to go.
  'back-place': {at: 's/s0', on: 'window', width: 1440, page: 60, data: crew('s3', 's4'), talk: much, act: async p => {
    await andBack(p, rowOf, upBar, 'the bar', 's3'); await andBack(p, rowOf, p => p.keyboard.press('Escape'), 'Escape', 's3'); await andBack(p, rowOf, p => p.goBack(), 'the browser', 's3');
  }},
  'back-place-phone': {at: 's/s0', on: 'phone', page: 60, data: crew('s3', 's4'), talk: much, act: p => andBack(p, async p => { await p.getByRole('button', {name: /^Who works/}).click(); await rowOf(p) }, upBar, 'the bar')},
  'back-end': {at: 's/s0', page: 60, data: crew('s3', 's4'), talk: much, act: async p => {
    await p.locator('#log .a', {hasText: 'Answer 89.'}).waitFor(); await p.evaluate(() => go('s/s3')); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor(); await calm(p); await upBar(p); await goes(p, 's/s0', 'the bar'); await calm(p);
    if (!await asEnd(p)) throw new Error('it was at the end, and is not any more');
  }},
  // Who leaves in the moment that the conversation gets less room was at its end all the same.
  'back-end-less': {at: 's/s0', page: 60, data: crew('s3', 's4'), talk: much, act: async p => {
    // Its head comes in only now, as when the list of sessions is later than the steps.
    await p.locator('#log .a', {hasText: 'Answer 89.'}).waitFor(); await p.evaluate(() => { document.querySelector('#head').style.display = 'none' }); await calm(p); if (!await asEnd(p)) throw new Error('it does not begin at the end');
    await p.evaluate(() => { document.querySelector('#head').style.display = ''; go('s/s3') });
    await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor(); await calm(p); await upBar(p); await goes(p, 's/s0', 'the bar'); await calm(p);
    if (!await asEnd(p)) throw new Error('it was at the end when the room went, and is not any more');
  }},
  // A place among the last steps, that are there at once: the page goes there before it knows how high the conversation is.
  'back-near': {at: 's/s0', page: 60, data: crew('s3', 's4'), talk: much, act: async p => {
    const near = p.locator('#log .a', {hasText: 'Answer 85.'}); await near.waitFor(); await calm(p); await near.evaluate(e => { document.querySelector('#log').scrollTop += e.getBoundingClientRect().top - 200 }); await calm(p);
    const was = await spotOf(p, 'Answer 85.'); await p.evaluate(() => go('s/s3')); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor(); await calm(p); await upBar(p); await goes(p, 's/s0', 'the bar'); await near.waitFor(); await calm(p);
    const now = await spotOf(p, 'Answer 85.'); if (await asEnd(p) || Math.abs(now - was) > 2) throw new Error(`the place was ${was} and is ${now}`);
  }},
  // The conversation gets less room in the moment it goes to its end: that is not somebody who reads back.
  'end-stays': {at: 's/s0', page: 60, data: crew('s3', 's4'), talk: much, act: async p => {
    await p.locator('#log .a', {hasText: 'Answer 89.'}).waitFor(); await calm(p); const box = p.locator('main .cmp'), room = high => box.evaluate((e, high) => { const l = document.querySelector('#log'); l.scrollTop = l.scrollHeight; l.scrollTop -= 9; e.style.paddingTop = high }, high);
    await p.evaluate(() => { const l = document.querySelector('#log'); l.scrollTop = l.scrollHeight }); await calm(p); await room('200px'); await calm(p); if (!await asEnd(p)) throw new Error('the end went out of sight when the conversation got less room');
    await p.locator('#log').evaluate(l => { l.scrollTop -= 300 }); await calm(p); const was = await p.locator('#log').evaluate(l => l.scrollTop); await box.evaluate(e => { e.style.paddingTop = '' }); await calm(p);
    if (await p.locator('#log').evaluate(l => l.scrollTop) !== was) throw new Error('who reads back loses the place');
  }},
  // From a card in the conversation the focus comes back to that card, also with every step shown.
  'back-card': {at: 's/s0', on: 'window', width: 1000, data: crew('s1', 's3'), talk: [...much.slice(0, 200), ...crewTalk], act: async p => {
    await p.evaluate(() => { setFocus(false); turn('c', false) }); const card = p.locator('#log .th', {hasText: 'Look at the slow'}); await card.scrollIntoViewIfNeeded(); await card.click(); await goes(p, 's/s3', 'the card'); await calm(p); await p.keyboard.press('Escape'); await goes(p, 's/s0', 'Escape'); await calm(p);
    if (await p.evaluate(() => document.activeElement.dataset.to) !== 's3') throw new Error('the focus is not on the card');
  }},
  // From a thread of a thread the way back goes to the conversation where it was opened, to the same line in it, and also after the page loads again.
  'back-deep': {at: 's/s0', page: 60, both: true, data: chain('idle', 's3'), talk: [...much.slice(0, much.findIndex(([, e]) => e.text?.startsWith('Answer 40.')) + 2), wasAsked('s3', 'k1', push), became('s3', 'k1', 'left'), ...much.slice(much.findIndex(([, e]) => e.text?.startsWith('Answer 40.')) + 2)], act: async p => {
    const line = p.locator('#log .askq'), open = p => line.getByRole('button', {name: 'Open the thread Look at the slow start page'}).click(), named = () => p.locator('main .upto', {hasText: 'Back to Coordinator of clients'}).waitFor(), onLine = async how => { if (await p.evaluate(() => document.activeElement.closest('.askq') ? document.activeElement.dataset.to : '') !== 's3') throw new Error(how + ': the focus is not on the line') };
    await andBack(p, open, async p => { await named(); await upBar(p) }, 'the bar'); await onLine('the bar'); await andBack(p, open, p => p.keyboard.press('Escape'), 'Escape'); await onLine('Escape'); await andBack(p, open, p => p.goBack(), 'the browser'); await onLine('the browser');
    await andBack(p, open, async p => { await p.reload(); await named(); await upBar(p) }, 'the bar after loading again');
  }},
  // A thread can stand there more than once: above an answer, and in the line of each question. The way back leads to the one that was pressed.
  'back-same': {at: 's/s0', data: sixth, talk: [heard(['s3']), ...answers('That one is ready.'), wasAsked('s3', 'k1', push), became('s3', 'k1', 'approved'), wasAsked('s3', 'k2', push), became('s3', 'k2', 'refused')], act: async p => {
    const ways = p.locator('#log').getByRole('button', {name: 'Open the thread Look at the slow start page', exact: true}); await p.getByText('✕ Refused').waitFor(); if (await ways.count() !== 3) throw new Error('the thread is there ' + await ways.count() + ' times');
    for (const n of [0, 1, 2]) {
      await ways.nth(n).click(); await goes(p, 's/s3', 'the name'); await calm(p); await upBar(p); await goes(p, 's/s0', 'the way back'); await p.getByText('✕ Refused').waitFor(); await calm(p);
      const on = await ways.evaluateAll(l => l.indexOf(document.activeElement)); if (on !== n) throw new Error(`from number ${n} the focus comes back to number ${on}`);
    }
  }},
  // While its turn runs, the card of a thread has no step of its own yet, and its question can stand right under it.
  'back-same-runs': {at: 's/s0', data: d => { sixth(d); lead(d).state = 'running' }, talk: [['user', {text: 'Go on.'}], ...begins1('b1', 's3'), wasAsked('s3', 'k1', push), became('s3', 'k1', 'approved')], act: async p => {
    const ways = p.locator('#log [data-to="s3"]').filter({visible: true}); await p.getByText('✓ Approved').waitFor(); if (await ways.count() !== 2) throw new Error('the thread is there ' + await ways.count() + ' times');
    for (const n of [0, 1]) {
      await ways.nth(n).click(); await goes(p, 's/s3', 'the name'); await calm(p); await upBar(p); await goes(p, 's/s0', 'the way back'); await p.getByText('✓ Approved').waitFor(); await calm(p);
      const on = await ways.evaluateAll(l => l.indexOf(document.activeElement)); if (on !== n) throw new Error(`from number ${n} the focus comes back to number ${on}`);
    }
  }},
  // The turn ends while somebody is in the thread, and its answer names the thread too. The way back still leads to the card.
  'back-same-ended': {at: 's/s0', data: d => { sixth(d); lead(d).state = 'running' }, talk: [heard(['s1']), ...begins1('b1', 's3'), ['text', {text: 'I began it.'}]], act: async p => {
    await p.evaluate(() => setFocus(false)); const card = p.locator('#log .th[data-to="s3"]'); await card.click(); await goes(p, 's/s3', 'the card'); await calm(p);
    await p.evaluate(at => { const k = load('last/s0', null), seq = ++k.last; k.events.push({seq, at, kind: 'done', ms: 9000}); keep('last/s0', k); on.session({...rowOf('s0'), state: 'idle'}) }, NOW);
    await upBar(p); await goes(p, 's/s0', 'the way back'); await p.locator('#log .tls').waitFor(); await calm(p);
    if (!await card.evaluate(e => e === document.activeElement)) throw new Error('the focus is not on the card');
  }},
  // Opened from the one that started it, it goes back to that one, and so does one of which the address was opened. A session that does not lead it is no way back.
  'back-deep-other': {at: 's/s3', on: 'window', data: chain('idle', 's3'), talk: crewTalk, act: async p => {
    const back = async (name, to) => { await p.locator('main .upto', {hasText: name}).waitFor(); await upBar(p); await goes(p, 's/' + to, 'the bar') }, to = async id => { await p.evaluate(id => go('s/' + id), id); await goes(p, 's/' + id, 'the page') };
    await back('Back to Lead the new checkout', 'm0'); await back('Back to Coordinator of clients', 's0'); await to('m0'); await to('s3'); await back('Back to Lead the new checkout', 'm0');
    await to('s2'); await to('s3'); await p.locator('main .upto', {hasText: 'Back to Lead the new checkout'}).waitFor();
    // A page of its subagent in between does not lose where it came from, and neither do the settings behind it.
    await to('s0'); await to('s3'); await p.evaluate(() => go('s/s3/b1')); await p.locator('main .upto', {hasText: 'Back to Look at the slow'}).waitFor(); await upBar(p); await goes(p, 's/s3', 'the bar'); await p.evaluate(() => go('settings')); await p.goBack(); await back('Back to Coordinator of clients', 's0');
  }},
  // News leaves the bar and its focus alone. Escape leaves what is open before it leaves the session, and a draft stays.
  'back-live': {at: 's/s3', on: 'window', width: 1440, data: crew('s1', 's3'), act: async p => {
    const kept = await p.evaluate(() => { const b = document.querySelector('.upto'); b.focus(); on.session({...state.sessions.find(s => s.id === 's0'), state: 'running'}); on.session({...state.sessions.find(s => s.id === 's3'), state: 'failed'}); return document.activeElement === b && b.isConnected && !!b.querySelector('.running') });
    if (!kept) throw new Error('the bar was drawn anew, or does not show the state');
    await p.getByRole('button', {name: 'Diagnostics, archive or delete'}).click(); await p.keyboard.press('Escape'); await calm(p); await goes(p, 's/s3', 'Escape in a dialog');
    await p.getByRole('textbox', {name: 'Message', exact: true}).fill('not sent yet'); await p.keyboard.press('Escape'); await goes(p, 's/s0', 'Escape'); await p.evaluate(() => go('s/s3'));
    await p.waitForFunction(() => document.querySelector('textarea')?.value === 'not sent yet');
  }},
  // The threads stand on the right, and the second sidebar has the rest of the folder.
  // In a narrow window the folders fold first, then the second sidebar, and the threads last.
  'crew-parked': {at: 't/s0', on: 'phone', data: d => { crew()(d); parks('s3')(d); d.state.sessions.find(s => s.id === 's3').now = ended('Workmate is being updated') }, talk: crewTalk, act: async p => {
    const row = p.locator('#crew .job', {hasText: 'Paused for an update'}); await row.waitFor();
    if (await row.locator('.st.running').count()) throw new Error('a paused thread looks busy');
  }},
  'crew-1600': {at: 's/s0', both: true, on: 'window', width: 1600, data: crew('s1', 's3', 's4', 's6'), talk: crewTalk, act: async p => {
    await p.locator('#crew .row', {hasText: 'Look at the slow'}).waitFor(); await p.locator('#in .fo', {hasText: 'webshop'}).waitFor(); await columns(p, 'ABC', '1600 px');
    if (await p.locator('#in .row', {hasText: /Look at the slow|Make the order|Coordinator of/}).count()) throw new Error('a thread or the coordinator is in the second sidebar');
  }},
  'crew-1440': {at: 's/s0', both: true, on: 'window', width: 1440, data: crew('s1', 's3', 's4', 's6'), talk: crewTalk, act: p => columns(p, 'aBC', '1440 px')},
  'crew-1024': {at: 's/s0', on: 'window', width: 1024, data: crew('s1', 's3', 's4', 's6'), talk: crewTalk, act: p => columns(p, 'abC', '1024 px')},
  // Each opens again with its button, and then another one gives way.
  'crew-narrow': {at: 's/s0', on: 'window', width: 1440, data: crew('s1', 's3'), talk: crewTalk, act: async p => {
    await p.getByRole('button', {name: 'Unfold the folders'}).click(); await columns(p, 'AbC', 'the folders opened by hand');
    await p.getByRole('button', {name: /^Unfold the sessions/}).click(); await columns(p, 'aBC', 'the sessions opened by hand');
    await p.getByRole('button', {name: 'Fold the threads'}).click(); await columns(p, 'aBc', 'the threads folded');
    await p.reload(); await p.locator('#log .u').first().waitFor(); await columns(p, 'ABc', 'after a reload');
    await p.getByRole('button', {name: /^Unfold the threads: 2, 1 waiting/}).click(); await columns(p, 'aBC', 'the threads opened again');
    await p.setViewportSize({width: 1600, height: 950}); await p.waitForFunction(() => !document.querySelector('.thin')); await columns(p, 'ABC', 'wide again');
    await p.setViewportSize({width: 1024, height: 950}); await p.locator('#side.thin').waitFor();
    await p.getByRole('button', {name: 'Fold the threads'}).click(); await columns(p, 'abc', 'nothing opens in the place of the threads');
    await p.keyboard.press('Alt+3'); await columns(p, 'abC', 'with the keys');
  }},
  // Folded by hand stays folded, in a narrow window and beside a preview too.
  'crew-folded-then-narrow': {at: 's/s0', on: 'window', width: 1536, data: crew('s1', 's3'), talk: crewTalk, act: async p => {
    await p.getByRole('button', {name: 'Fold the threads'}).click(); await columns(p, 'ABc', 'folded in a wide window');
    await p.setViewportSize({width: 1211, height: 950}); await p.locator('#side.thin').waitFor(); await columns(p, 'aBc', '1211 px');
    await p.setViewportSize({width: 1024, height: 950}); await columns(p, 'aBc', '1024 px');
  }},
  'crew-folded-preview': {at: 's/s0', on: 'window', width: 1536, data: d => { crew('s1', 's3')(d); pages(d) }, talk: sharing, act: async p => {
    await p.getByRole('button', {name: 'Fold the threads'}).click(); await opened(p);
    if (!await p.locator('#threads.thin').count() || await p.locator('#sub.thin').count()) throw new Error('a preview opens the threads, or folds the sessions');
  }},
  'crew-preview': {at: 's/s0', on: 'window', width: 1536, data: d => { crew('s1', 's3')(d); pages(d) }, talk: sharing, act: async p => {
    await opened(p); if (await p.locator('#threads.thin').count() || await p.locator('.thin').count() !== 2) throw new Error('beside a preview the threads fold last');
  }},
  // What folded for lack of room is not a choice: it is back when there is room.
  'crew-narrow-again': {at: 's/s0', on: 'window', width: 1100, data: crew('s1', 's3'), talk: crewTalk, act: async p => {
    await columns(p, 'abC', '1100 px'); await p.getByRole('button', {name: 'Fold the threads'}).click(); await columns(p, 'abc', 'nothing opens in its place');
    await p.reload(); await p.locator('#log .u').first().waitFor(); await columns(p, 'aBc', 'after a reload');
    await p.setViewportSize({width: 1400, height: 950}); await p.locator('#side:not(.thin)').waitFor(); await columns(p, 'ABc', '1400 px');
  }},
  // Also when the columns that fit are those of the last time that the window changed.
  'crew-narrow-held': {at: 's/s0', on: 'window', width: 1440, data: crew('s1', 's3'), talk: crewTalk, act: async p => {
    const twice = async () => { await p.keyboard.press('Alt+1'); await columns(p, 'AbC', 'the folders opened'); await p.keyboard.press('Alt+1'); await columns(p, 'abC', 'and folded again') };
    await twice(); await p.setViewportSize({width: 1400, height: 950}); await p.locator('#sub:not(.thin)').waitFor(); await columns(p, 'aBC', '1400 px');
    await twice(); await p.setViewportSize({width: 1390, height: 950}); await p.locator('#sub:not(.thin)').waitFor(); await columns(p, 'aBC', '1390 px');
  }},
  // A click on a folder, on its mark in the strip or on what is under the folders
  // opens a second sidebar that was folded by hand, until it is folded again.
  'bars-folded-choose': {on: 'window', at: 's/s2', width: 1440, act: async p => {
    await unfolds(p, 'private', 'private'); await unfolds(p, 'school', 'school');
    await p.evaluate(() => go('s/s5')); await p.locator('main .head h2', {hasText: 'Clean up'}).waitFor(); await columns(p, 'AB', 'another page');
    await p.reload(); await p.locator('#log .u').first().waitFor(); await columns(p, 'AB', 'after a reload');
    await p.keyboard.press('Alt+2'); await p.evaluate(() => go('s/s2')); await p.locator('main .head h2', {hasText: 'Write a file'}).waitFor(); await columns(p, 'Ab', 'folded again');
    await folder('notes')(p); await columns(p, 'AB', 'a folder');
  }},
  'bars-folded-choose-archived': {on: 'window', at: 's/s5', width: 1440, data: unlinked, act: async p => { await p.keyboard.press('Alt+1'); await p.locator('#list .mk').first().waitFor(); if (await p.locator('#list .mk[title*=rchived]').count()) throw new Error('the strip has a mark for what is archived'); await nowhere(p, 'Try another font') }},
  // An archived session that is open shows its folder, without a row of its own. If its folder is not linked, the column stays as it was.
  'bars-archived-open': {on: 'window', at: 's/s6', width: 1440, act: async p => {
    await p.locator('#sub h2', {hasText: 'webshop'}).waitFor(); await inIt_('Write a file')(p); if (await p.locator('#in').getByText('Try another font').count()) throw new Error('it has a row'); await p.locator('main .head').getByText('archived', {exact: true}).waitFor();
  }},
  'bars-archived-open-unlinked': {on: 'window', at: 's/s5', width: 1440, data: unlinked, act: async p => {
    await p.locator('#sub h2', {hasText: 'notes'}).waitFor(); await p.evaluate(() => go('s/s6')); await p.locator('main .head h2', {hasText: 'Try another font'}).waitFor(); await calm(p); if (!await p.locator('#sub h2', {hasText: 'notes'}).count()) throw new Error('another folder is open');
  }},
  'bars-folded-choose-narrow': {on: 'window', at: 's/s2', width: 1000, act: async p => {
    await p.keyboard.press('Alt+2'); await p.locator('#list .mk[aria-label=private]').click(); await columns(p, 'aB', 'a mark');
    await p.keyboard.press('Alt+2'); await p.keyboard.press('Alt+1'); await columns(p, 'Ab', 'the folders opened'); await folder('notes')(p); await columns(p, 'aB', 'a folder');
  }},
  // A folder with a coordinator opens that, and leaves the second sidebar folded.
  'bars-folded-choose-coordinator': {on: 'window', at: 's/s5', width: 1600, data: crew('s1', 's3'), talk: crewTalk, act: async p => {
    await p.keyboard.press('Alt+2'); await opensCoordinator(p); await goes(p, 's/s0', 'the folder'); await columns(p, 'AbC', 'a coordinator');
    await p.evaluate(() => go('s/s5')); await p.locator('main .head h2', {hasText: 'Clean up'}).waitFor(); await p.keyboard.press('Alt+1');
    await p.locator('#list .mk.sup').click(); await goes(p, 's/s0', 'the mark'); await columns(p, 'abC', 'the mark of a coordinator');
  }},
  // The last session is deleted while a phone shows its threads.
  'crew-phone-deleted': {at: 't/s0', on: 'phone', data: d => { crew('none')(d); d.state.sessions = d.state.sessions.slice(-1) }, act: async p => {
    await p.locator('#crew').getByText('No threads yet').waitFor(); await p.evaluate(() => on.state({...structuredClone(state), sessions: []}));
    await p.locator('#list').getByText('No sessions yet').waitFor(); await goes(p, '', 'a deleted coordinator');
  }},
  'crew-folded': {at: 's/s0', on: 'window', width: 1440, data: crew(), talk: crewTalk, act: async p => {
    await p.locator('#crew .row').first().focus(); await p.keyboard.press('Alt+3'); await p.keyboard.press('Alt+2'); await columns(p, 'abc', 'all folded');
    await p.locator('#spinec').focus(); await p.keyboard.press('Alt+3'); if (!await p.evaluate(() => document.activeElement.matches('#threads .fold'))) throw new Error('the focus is lost by unfolding the threads');
    await p.keyboard.press('Alt+3'); if (!await p.evaluate(() => document.activeElement.id === 'spinec')) throw new Error('the focus is lost by folding the threads');
  }},
  // Nothing in the folder but the coordinator and its threads: the second sidebar stays closed, and opens by hand.
  'crew-sub-empty': {at: 's/n0', on: 'window', width: 1440, data: alone, talk: crewTalk, act: p => columns(p, 'AbC', 'an empty folder')},
  'crew-sub-empty-opened': {at: 's/n0', on: 'window', width: 1440, data: alone, talk: crewTalk, act: async p => {
    await p.getByRole('button', {name: /^Unfold the sessions: notes/}).click(); await inIt_('No other sessions here')(p); await columns(p, 'aBC', 'opened by hand');
    await p.evaluate(() => go('s/s2')); await p.locator('main .head h2', {hasText: 'Write a file'}).waitFor(); await p.evaluate(() => go('s/n0')); await p.locator('#threads .sup').waitFor(); await columns(p, 'AbC', 'back at the coordinator');
  }},
  'crew-wide-empty': {at: 's/s0', on: 'window', width: 1600, data: crew('none')},
  'crew-wide-thread': {at: 's/s0', on: 'window', width: 1600, data: crew(), talk: crewTalk, act: async p => {
    await p.locator('#crew .row', {hasText: 'Look at the slow'}).click(); await p.locator('#crew .row[aria-current=true]', {hasText: 'Look at the slow'}).waitFor(); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor();
    await p.locator('#threads .sup').click(); await goes(p, 's/s0', 'the top of the column'); await p.goBack(); await p.locator('main .head h2', {hasText: 'Look at the slow'}).waitFor();
  }},
  // Looking in another folder leaves the conversation and its threads.
  'crew-elsewhere': {at: 's/s0', on: 'window', width: 1024, data: crew(), talk: crewTalk, act: async p => {
    await p.getByRole('button', {name: /^private/}).click(); await p.locator('#sub h2', {hasText: 'private'}).waitFor(); await p.locator('main .head h2', {hasText: 'Coordinator of clients'}).waitFor();
    if (await p.locator('#threads.thin').count() !== 1) throw new Error('the threads do not give way');
    await p.locator('#list').getByRole('button', {name: /^Coordinator of clients/}).click(); await p.locator('#threads:not(.thin)').waitFor().catch(() => { throw new Error('the threads stay folded') });
  }},
  // ---- Pieces of work: one line for each, with the track ----
  'pieces-1440': {at: 's/s0', on: 'window', width: 1440, height: 3400, both: true, data: pieces, talk: crewTalk, act: everyWord},
  'pieces-1024': {at: 's/s0', on: 'window', width: 1024, height: 3400, both: true, data: pieces, talk: crewTalk, act: everyWord},
  'pieces-390': {at: 't/s0', on: 'phone', width: 390, height: 3700, both: true, data: pieces, talk: crewTalk, act: everyWord},
  'pieces-grey': {at: 's/s0', width: 1440, data: pieces, talk: crewTalk, act: async p => { if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click(); await grey(p) }},
  // The most that a line has to hold: 30 checks, many pull requests, a lead with tasks, and long names.
  'pieces-long': {at: 's/s0', both: true, width: 1024, data: full_pieces, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
    await says(p, '#crew', '#1204 windows (a check with a name that is really too long, 1) failed test failed build running look waiting windows skipped', '+27 windows (a check', '#1203 test passed test passed test passed test passed test passed +2 ', '#1202 waiting for review · checks running', 'and 2 more pull requests', 'Tasks 1/3', '#1301 U+202Eodd failed U+202E odd', '4m ago working Read what was built');
    if (await p.locator('#crew .runs').evaluateAll(l => l.some(r => { const all = [...r.children].map(e => e.getBoundingClientRect()); return all.some((e, i) => i && e.left < all[i - 1].right) || [...r.children].slice(0, -1).some(e => !e.matches('.st') && e.scrollWidth > e.clientWidth + 1) }))) throw new Error('a number, a mark and a name stand over each other');
    const n = await p.locator('#crew .pc').nth(1).locator('.runs .st').count(); if (n !== 10) throw new Error(`${n} marks, not 5 for each of two pull requests`);
  }},
  // A pull request that goes in by itself: in the piece of work, with one tap to stop it.
  'lands': {at: 's/s0', both: true, width: 1440, data: lands(), talk: crewTalk, act: async p => {
    await says(p, '#log ~ *, main', 'Waits to merge', '#212, once its checks are green'); await seeWork(p); await stopsAt(p, '#crew', 1);
    await says(p, '#crew', 'On its way 2', 'Smaller pictures merges when green', 'windows Do not merge', 'Prices with tax checks running');
    await p.evaluate(() => { const was = fetch; window.sentTo = []; window.fetch = (u, o) => { sentTo.push(String(u) + ' ' + o?.body); return was(u, o) } });
    await p.getByRole('button', {name: 'Do not merge example/webshop #212'}).click();
    const sent = await p.evaluate(() => sentTo.join()); if (!/\/api\/landings\/stop \{"repo":"example\/webshop","number":212\}$/.test(sent)) throw new Error('the button sent ' + sent);
    await p.evaluate(() => { const s = state.sessions.find(s => s.id === 's0'); on.session({...s, landings: undefined}); }); await stopsAt(p, '#crew', 0); await says(p, '#crew', 'Smaller pictures checks running');
    await p.evaluate(x => { const s = state.sessions.find(s => s.id === 's0'); on.session({...s, landings: [x]}); document.activeElement?.blur() }, landing(212)); await stopsAt(p, '#crew', 1); await p.mouse.move(0, 0);
  }},
  'lands-off': {at: 's/s0', width: 1440, data: d => { lands()(d); d.state.computers[0].online = false }, talk: crewTalk, act: async p => { await seeWork(p); await stopsAt(p, '#crew', 1); await says(p, '#crew', 'merges when green', '#212', 'waits for its computer Do not merge') }},
  'lands-long': {at: 's/s0', both: true, width: 1024, data: landsLong, talk: crewTalk, act: async p => { await says(p, 'main', 'once their checks are green'); await seeWork(p); await stopsAt(p, '#crew', 3); await says(p, '#crew', 'merges when green', '#1204', '#1205 waiting for review · checks running · merges when green Do not merge', 'and 1 more pull request') }},
  'lands-grey': {at: 's/s0', width: 1440, data: lands(), talk: crewTalk, act: async p => { await seeWork(p); await grey(p) }},
  // Above its own conversation, also with two at once and long titles.
  'lands-session': {at: 's/l1', both: true, data: lands(), act: async p => { await stopsAt(p, '#head', 1); await says(p, '#head', '#212 waiting for review · checks running · merges when green', 'Do not merge') }},
  'lands-session-off': {at: 's/l1', data: d => { lands()(d); d.state.computers[0].online = false }, act: async p => { await stopsAt(p, '#head', 1); await says(p, '#head', '#212 waiting for review · checks running · waits for its computer', 'Do not merge') }},
  'lands-session-long': {at: 's/l1', data: landsLong, act: p => stopsAt(p, '#head', 3)},
  // In the list there is no room for a button, so it only says it.
  'lands-list': {width: 1200, data: d => { aLead()(d); const [a, , c] = d.state.sessions; Object.assign(a, {state: 'idle', prs: [], landings: [landing(14)]}); Object.assign(c, {state: 'idle', prs: [pr(14, 'review', 'Faster start page', 'passed')]}) }, act: async p => { await folder('webshop')(p); await says(p, '#in', '#14 waiting for review · merges when green', 'waiting for CI'); await stopsAt(p, '#in', 0) }},
  // The session with the pull request was put away, so who asked for it shows it.
  'lands-alone': {at: 's/s0', data: d => { lands()(d); d.state.sessions.find(s => s.id === 'l1').archived = true }, talk: crewTalk, act: async p => { await stopsAt(p, '#head', 1); await says(p, '#head', 'example/webshop #212 merges when green', 'Do not merge') }},
  // An older server and app: no words, no times, no names of checks. What is not known says so.
  'pieces-older': {at: 's/s0', width: 1440, data: d => { crew('s1', 's2', 's3', 's4')(d); d.older = true; d.state.notes = [] }, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
    await says(p, '#crew', 'Make the order button work on small screens and check that the cart keeps its contents asks you build not known; review now; PR; checks; merge', '#12 changes requested · checks failed', 'Look at the slow start page working build not known; review not known; PR done; checks now; merge #14 waiting for review · checks running', 'Update the packages stopped build not known; review not known; PR; checks; merge', 'Write a file hello.txt ready build not known; review not known; PR; checks; merge');
    if (await p.locator('#crew .said').count()) throw new Error('it says that the coordinator said something');
  }},
  // The coordinator put the session away that a piece began with, and one that helps asks something.
  'pieces-first-archived': {at: 's/s0', width: 1440, data: d => { crew('s1', 's2')(d); const [a, b] = d.state.sessions; b.archived = true; b.work = word('review', ['s1', 'review']) }, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
    await says(p, '#crew', 'Waiting for you 1 Write a file hello.txt asks you', 'asks you Make the order button work'); if (await p.locator('#crew .job').count() !== 1) throw new Error('the archived session is in the column');
    await p.locator('#crew .pc > .row').first().click(); await goes(p, 's/s1', 'the title of the piece');
  }},
  'pieces-all-archived': {at: 's/s0', width: 1440, data: crew('s6'), talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: 'Who works', exact: true}).click(); await says(p, '#crew', 'No open threads. The finished ones are archived.'); if (await p.locator('#threads').getByText('Try another font').count()) throw new Error('an archived thread is in the column');
  }},
  // So it is for a lead. And one that is archived itself does not say so in its column.
  'crew-all-archived': {at: 's/s0', width: 1440, data: d => { crew('s6')(d); d.state.sessions.at(-1).role = 'manager' }, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: 'Who works', exact: true}).click(); await says(p, '#crew', 'No open threads. The finished ones are archived.');
  }},
  'crew-coordinator-archived': {at: 's/s0', on: 'window', width: 1600, data: d => { crew('s1')(d); d.state.sessions.at(-1).archived = true }, talk: crewTalk, act: async p => {
    await p.locator('#threads .sup').waitFor(); await p.locator('main .head').getByText('archived', {exact: true}).waitFor(); if (/archived/i.test(await p.locator('#threads').innerText())) throw new Error('the column says archived');
  }},
  // Threads of which the folder is not linked any more: nobody put them away, so they stand where they belong. The last one was put away.
  'pieces-not-linked': {at: 's/s0', width: 1440, both: true, data: d => {
    crew('none')(d); const [on, off] = d.state.computers, add = (id, title, state, minutes, more) => d.state.sessions.push(session(id, title, state, minutes, {parent: 's0', folder: 'D:\\old\\bakery', ...more})); on.linked = on.folders; off.linked = [away];
    add('g1', 'Bake the bread', 'asking', 6, {computer: 'c2', folder: '/home/me/bakery', account: 'b1', model: ''}); add('g2', 'Paint the door', 'failed', 20); add('g3', 'Hang the lamp', 'idle', 30); add('g4', 'Sweep the hall', 'idle', 40, {archived: true});
    add('g5', 'Clean the shed', 'idle', 50, {role: 'manager'}); add('g6', 'Mend the roof', 'asking', 8, {parent: 'g5', computer: 'c2', folder: '/home/me/bakery', account: 'b1', model: ''});
  }, talk: crewTalk, act: async p => {
    const phone = p.viewportSize().width < 700; if (phone) { const n = await p.locator('main .tabs .asking').getAttribute('aria-label'); if (n !== '3 waiting for human') throw new Error('the tab says ' + n); await p.getByRole('button', {name: /^Who works/}).click() }
    await says(p, '#crew', 'Waiting for you 3', 'Bake the bread asks you', 'Clean the shed asks you', 'Paint the door stopped', 'At rest 1', 'Hang the lamp ready');
    const more = await p.evaluate(() => [$('crew').textContent.includes('Sweep the hall') && 'what is put away is in the column', /archived/i.test($('crew').textContent) && 'the column says archived', pastList().map(s => s.id).join() !== 'g4,s6' && 'the page for archived sessions has ' + pastList().map(s => s.id), status(rowOf('g1')).textContent === 'archived' && 'one that asks is called archived'].filter(Boolean)); if (more.length) throw new Error(more.join('; '));
    await p.evaluate(() => go('s/g5')); await p.locator('main .head h2', {hasText: 'Clean the shed'}).waitFor(); if (phone) await p.evaluate(() => go('t/g5')); await says(p, '#crew', 'Waiting for you 1', 'Mend the roof'); await p.evaluate(phone => go(phone ? 't/s0' : 's/s0'), phone); await p.locator('#crew .pc').first().waitFor();
    await p.evaluate(() => putAway('g3')); await p.getByText('Link it again to go on there.').waitFor(); await p.getByRole('button', {name: 'Close', exact: true}).click();
    // The one that was put away says the same here and on the page, and goes back to its supervisor.
    const words = 'bakery is not linked on desktop any more. Link it again, then take this session back to go on there.'; await p.evaluate(() => putAway('g4')); await p.getByText(words).waitFor(); await p.getByText('puts it with the one that leads it').waitFor(); await takesBack(p, 'g4');
    await p.evaluate(() => go('archived')); await putRows(p).filter({hasText: 'Sweep the hall'}).getByText(words).waitFor(); await p.goBack(); await p.locator('#crew .pc').first().waitFor();
  }},
  // The same numbers in the column, its strip, the tab, and the first sidebar and its strip.
  'pieces-numbers': {at: 's/s0', width: 1600, data: d => { pieces(d); d.state.sessions = d.state.sessions.filter(s => s.parent === 's0' || s.parent === 'w7' || s.id === 's0') }, talk: crewTalk, act: async p => {
    const row = () => p.locator('#list .fo.sup', {hasText: 'clients'}).evaluate(e => [e.querySelector('.asking').textContent, e.querySelector('small').textContent].join('; ')), of = q => p.locator(q).evaluate(e => e.ariaLabel || e.textContent), want = (is, x) => { if (is !== x) throw new Error(`it says “${is}”, not “${x}”`) };
    if (p.viewportSize().width < 700) {
      want(await of('main .tabs .asking'), '8 waiting for human'); want(await p.locator('main .tabs button').nth(1).evaluate(e => e.firstChild.data), 'Who works 6');
      await p.locator('main .back').click(); want(await row(), '8; 20 threads, 6 at work'); await p.evaluate(() => go('t/s0')); await p.locator('#crew .pc').first().waitFor();
    } else {
      want(await row(), '8; 20 threads, 6 at work'); await p.keyboard.press('Alt+1'); want(await of('#list .mk.sup .asking'), '8'); await p.keyboard.press('Alt+1');
      await p.keyboard.press('Alt+3'); want(await of('#spinec'), 'Unfold the threads: 20, 8 waiting for human'); want(await of('#spinec b'), 'Threads 20'); await p.keyboard.press('Alt+3');
    }
    want((await p.locator('#crew summary').allTextContents()).join(' '), 'Waiting for you8 On its way5 At rest5 Done2'); want(String(await p.locator('#crew .pc').count()), '20');
  }},
  // A piece that goes to another group takes the focus along, and what is folded stays folded.
  'pieces-live': {at: 's/s0', on: 'window', width: 1440, data: pieces, talk: crewTalk, act: async p => {
    const wrong = await p.evaluate(async () => {
      const bad = [], box = $('crew'), wait = () => new Promise(r => setTimeout(r, 50)), of = id => state.sessions.find(s => s.id === id), at = k => box.querySelector(`[data-k="${k}"]`), must = (ok, what) => ok || bad.push(what), group = e => e.closest('details').querySelector('b').textContent;
      const rest = [...box.querySelectorAll('summary')].find(e => e.textContent.startsWith('At rest')); rest.click(); await wait();
      const one = at('r6'), top = () => at('r6').getBoundingClientRect().top; one.focus(); one.scrollIntoView({block: 'center'}); const was = top(), head = at('open/w6');
      for (let i = 0; i < 3; i++) on.session({...of('r6'), updated: of('r6').updated + i + 1, now: {...of('r6').now, tool: 'Read', text: `new-${i}.js`}});
      must(at('r6') === one && document.activeElement === one, 'a step makes the row anew, or takes the focus'); must(one.textContent.includes('new-2.js'), 'the row does not say the newest step'); must(at('open/w6') === head, 'a step makes the title anew');
      must(Math.abs(top() - was) < 1, 'a step moves the piece'); on.state(structuredClone(state)); await wait(); must(at('r6') === one && document.activeElement === one && Math.abs(top() - was) < 1, 'the whole list takes the focus or the place');
      on.session({...of('r6'), state: 'asking', at: Date.now()}); await wait(); must(group(at('r6')) === 'Waiting for you', 'it is in ' + group(at('r6'))); must(document.activeElement === at('r6'), 'the focus is lost when a piece goes to another group');
      must(!rest.isConnected || !rest.parentElement.open, 'news unfolds what was folded');
      // The title of a piece whose turn ends, while "At rest" is folded.
      const w = [...box.querySelectorAll('.pc')].find(e => group(e) === 'On its way' && of(e.querySelector('.row').dataset.k.slice(5))?.state === 'running' && e.querySelectorAll('.job').length < 2), id = w.querySelector('.row').dataset.k.slice(5), title = () => [...box.querySelectorAll('summary')].find(e => e.textContent.startsWith('At rest'));
      w.querySelector('.row').focus(); on.session({...of(id), state: 'idle', prs: [], work: undefined, now: {since: Date.now() - 9e4, ended: Date.now(), text: 'Done'}}); await wait();
      must(group(at('open/' + id)) === 'At rest', `${id} is in ` + group(at('open/' + id))); must(document.activeElement === title(), 'the focus goes to ' + (document.activeElement.ariaLabel || document.activeElement.textContent));
      on.session({...of('r6'), updated: of('r6').updated + 9}); await wait(); must(document.activeElement === title() && !title().parentElement.open, 'news takes the focus from the title of a group');
      return bad;
    });
    if (wrong.length) throw new Error(wrong.join('; '));
  }},
  // A hundred threads, with a turn of 20 subagents each: a step of one has to stay unnoticed.
  'pieces-many': {at: 's/s0', width: 1440, data: d => {
    crew('none')(d); for (let i = 0; i < 100; i++) d.state.sessions.push(session('q' + i, `Piece ${i} of many`, ['idle', 'running', 'asking', 'idle'][i % 4], i * 9, {parent: 's0', at: NOW - i * 9 * MIN, work: i % 3 ? undefined : word('review', ['q' + (i + 1), 'review']), prs: i % 2 ? [] : [checked(i + 1, 'review', 'running', ...checks(30))], now: doing(5, 'Bash', 'Run the tests', 5, ...[...Array(20)].map((_, k) => sub('h' + k, `Subagent ${k}`, 'running', 5)))}));
  }, talk: crewTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click(); await p.locator('#crew .pc').nth(60).waitFor();
    const ms = await p.evaluate(() => { const all = [...Array(20)].map((_, i) => { const s = state.sessions.find(s => s.id === 'q9'), a = performance.now(); s.now = {...s.now, text: 'step ' + i}; drawList(); drawHead(); document.body.offsetHeight; return performance.now() - a }).sort((a, b) => a - b); return all[10] });
    console.log(`100 pieces of work: a step is drawn in ${ms.toFixed(1)} ms`); if (ms > 50) throw new Error('drawing the pieces takes ' + ms + ' ms');
  }},
  // News leaves the focus, the place and what is folded; another coordinator gets its own buttons.
  'crew-live': {at: 's/s0', on: 'window', width: 1440, data: d => { crew()(d); for (let i = 0; i < 30; i++) d.state.sessions.push(session('x' + i, 'Another thread ' + i, 'idle', 500 + i, {parent: 's0'})); d.state.sessions.push(session('n0', 'Coordinator of clients', 'idle', 2, {folder: notes, role: 'coordinator', effort: 'medium', place: 'sandbox'})) }, talk: crewTalk, act: async p => {
    const wrong = await p.evaluate(async () => {
      const bad = [], box = $('crew'), one = () => box.querySelector('[data-k=x20]'), top = () => one().getBoundingClientRect().top, wait = () => new Promise(r => setTimeout(r, 50));
      box.querySelector('.hot summary').click(); await wait(); one().focus(); one().scrollIntoView({block: 'center'}); const was = top();
      on.session({...state.sessions.find(s => s.id === 'x3'), title: 'With another title'}); on.state(structuredClone(state)); await wait();
      if (document.activeElement !== one()) bad.push('news takes the focus'); if (Math.abs(top() - was) > 1) bad.push('news moves the threads by ' + (top() - was));
      if (box.querySelector('.hot').open) bad.push('news unfolds what was folded');
      return bad;
    });
    if (wrong.length) throw new Error(wrong.join('; '));
    await p.evaluate(() => go('s/n0')); await p.locator('#crew').getByText('No threads yet').waitFor(); await p.evaluate(() => go('settings')); await p.locator('#threads').waitFor({state: 'hidden'});
    await p.evaluate(() => go('s/s0')); await p.locator('#crew [data-k=x20]').waitFor(); await p.evaluate(() => go('s/n0')); await p.locator('#crew').getByText('No threads yet').waitFor();
    await p.locator('#threads .sup').click(); await goes(p, 's/n0', 'the top of the column');
  }},
  'crew-threads': {at: 's/s0', on: 'phone', both: true, data: crew(), talk: crewTalk, act: async p => {
    await p.getByRole('button', {name: /^Who works/}).click(); await p.locator('#crew .row').first().waitFor(); await goes(p, 't/s0', 'the tab');
    for (const x of ['side', 'sub', 'main']) if (await p.locator('#' + x).isVisible()) throw new Error(x + ' shows beside the threads');
  }},
  // On a phone the rest of the folder is a tab too.
  'crew-phone-folder': {at: 's/s0', on: 'phone', data: crew('s1', 's3'), talk: crewTalk, act: async p => {
    await p.getByRole('button', {name: 'Folder', exact: true}).click(); await p.locator('#in .fo', {hasText: 'webshop'}).click(); await p.locator('#in .row', {hasText: 'Write a file'}).waitFor();
    if (await p.locator('#in .row', {hasText: 'Look at the slow'}).count()) throw new Error('a thread is in the folder');
  }},
  'crew-threads-empty': {at: 't/s0', on: 'phone', data: crew('none')},
  'crew-thread': {at: 't/s0', on: 'phone', data: crew(), act: async p => {
    await p.locator('#crew .row', {hasText: 'Make the order'}).click(); await p.locator('#log .u').first().waitFor();
    await p.locator('main .tabs').getByRole('button', {name: 'Coordinator', exact: true}).click(); await p.locator('main .head h2', {hasText: 'Coordinator of'}).waitFor(); await p.goBack(); await p.locator('main .head h2', {hasText: 'Make the order'}).waitFor();
  }},
  // A phone that turns while it shows the threads gets the conversation with the threads beside it.
  'crew-phone-wide': {at: 't/s0', on: 'phone', data: crew(), talk: crewTalk, act: async p => {
    await p.locator('#crew .row').first().waitFor(); await p.setViewportSize({width: 1024, height: 700}); await p.locator('#log .u').first().waitFor(); await goes(p, 's/s0', 'turning'); await columns(p, 'abC', 'turned');
  }},
  'folder-1440': {on: 'window', at: 's/s2', width: 1440, act: p => columns(p, 'AB', 'a folder without a coordinator')},
  'folders-in-folders': {width: 1440, act: async p => { await around('private')(p); await p.locator('#in .fo', {hasText: 'holiday'}).waitFor(); await p.locator('#in .fo', {hasText: 'notes'}).waitFor() }},
  // Above an answer stands which threads it is about: one, two, or three and how many more.
  'turns-about': {at: 's/s0', both: true, data: sixth, talk: [['user', {text: 'Ask the one of the packages to go on, and begin with the photos'}], ...tool('a1', 'Read', 'plan.md', true), ...gives('a2', 's2'), ...gives('a3', 's6', false), ...begins1('a4', 's3'), ...answers('Two threads work on it.'),
    heard(['s4']), ...tool('a5', 'Bash', 'gh pr view 9', true), ...answers('That one is ready.'), heard(['s2', 's3', 's4', 's5', 's6', 's1']), ...answers('All six are merged.')], act: async p => {
    await p.getByText('All six are merged.').waitFor(); await calm(p);
    await aboutIs(p, 'Two threads work', 'Write a file hello.txt', 'Look at the slow start page'); await aboutIs(p, 'That one is ready', '<b>Order</b> & [pay](https://example.com)');
    if (await p.locator('#log .tls b, #log .tls a').count()) throw new Error('a title is not only text');
    await linesAre(p, '4 steps in 9s · 12:00 | 1 failed', '1 step in 9s · 12:00');
    const names = await p.locator('#log .tls').last().locator('.tl').allTextContents(); if (names.length !== 4 || names[3] !== 'and 3 more') throw new Error('of six it says ' + names.join(' and '));
  }},
  'turns-about-all': {at: 's/s0', both: true, data: sixth, talk: [heard(['s2', 's3', 's4', 's5', 's6', 's1']), ...answers('All six are merged.'), heard(['s2', 's3', 's4', 's5']), ...answers('These four are ready.')], act: async p => {
    await p.getByRole('button', {name: 'and 3 more', exact: true}).click(); const all = p.locator('#log .tls').first().locator('.tl'); if (await all.count() !== 6 || await p.getByText(/^and \d+ more$/).count()) throw new Error('not all six show');
    const on = await p.evaluate(() => document.activeElement.dataset.to); if (on !== 's5') throw new Error('the focus is on ' + (on || 'nothing')); if (await p.locator('#log .tls').last().locator('.tl').count() !== 4) throw new Error('four are too many');
  }},
  // The name opens the thread, and the way back leads to it.
  'turns-about-open': {at: 's/s0', data: sixth, talk: [heard(['s3']), ...answers('That one is ready.')], act: async p => {
    const name = p.getByRole('button', {name: 'Open the thread Look at the slow start page', exact: true}); await name.first().click(); await goes(p, 's/s3', 'the name'); await calm(p);
    await p.locator('main .upto').click(); await goes(p, 's/s0', 'the way back'); await p.locator('#log .tls').waitFor(); await calm(p);
    const on = await p.evaluate(() => document.activeElement.closest('.tls') ? document.activeElement.dataset.to : ''); if (on !== 's3') throw new Error('the focus is on ' + (on || 'something else'));
  }},
  // One that is deleted has no link, and of a private one the conversation gives no title, also not of one
  // that this coordinator does not lead. An older server names one thread, and a merge can have none.
  'turns-about-hides': {at: 's/s0', both: true, data: d => { crew('s1', 's2', 's3')(d); for (const [i, title] of [[1, 'SECRET plum cart'], [4, 'SECRET pear cart']]) Object.assign(d.state.sessions[i], {title, own: true, model: 'own-model', account: 'a4'}) }, talk: [
    heard(['s2', 'gone']), ...answers('First.'), heard(['s5']), ...answers('Second.'), was('s3'), ...answers('Third.'), was('gone', {about: 2}), ...answers('Fourth.'), was('s0', {lands: ['l1']}), ...answers('Fifth.')], act: async p => {
    await p.getByText('Fifth.').waitFor(); await calm(p); await aboutIs(p, 'First.', 'A session on a local model', 'A deleted thread'); await aboutIs(p, 'Second.', 'A session on a local model');
    await aboutIs(p, 'Third.', 'Look at the slow start page'); await aboutIs(p, 'Fourth.', 'A deleted thread'); await aboutIs(p, 'Fifth.');
    if (await p.locator('main').evaluate(e => /SECRET|own-model/.test(e.outerHTML))) throw new Error('the conversation has the title of a private session'); if (await p.locator('#log .tl', {hasText: 'deleted'}).locator('button').count()) throw new Error('a deleted thread can be opened');
    await p.evaluate(() => { const all = structuredClone(state); all.sessions.find(s => s.id === 's3').title = 'Another name'; all.sessions = all.sessions.filter(s => s.id !== 's5'); on.state(all) }); await aboutIs(p, 'Third.', 'Another name'); await aboutIs(p, 'Second.', 'A deleted thread');
  }},
  // What came while it was at work is for the turn after that one. After a stop it does not come any more,
  // and what goes on after an update is about the same threads.
  'turns-queue': {at: 's/s0', data: crew('s1', 's2', 's3', 's4'), talk: [...tool('u0', 'Read', 'z.md', true), heard(['s4']), ...answers('By itself.'), ...answers('They have news.'), ['user', {text: 'How is it?'}], ...tool('u1', 'Read', 'a.md', true), heard(['s2']), heard(['s3']), ...answers('It goes well.'), ...tool('u2', 'Read', 'b.md', true), ...answers('The file is there.'), ...answers('The page is fast.'),
    ['user', {text: 'And now?'}], ...tool('u3', 'Read', 'c.md', true), heard(['s2']), ['halt', {}], ['done', {ms: 2000}], heard(['s3']), ...answers('Fast again.'),
    heard(['s4']), ...tool('u4', 'Read', 'd.md', true), heard(['s3']), ['stopped', {cut: 'update', text: 'Workmate is being updated'}], ['user', {cut: 'update', by: 'Workmate', text: 'Go on.'}], ...tool('u5', 'Read', 'e.md', true), ...answers('The packages are new.'), ...answers('Still fast.')], act: async p => {
    await p.getByText('Still fast.').waitFor(); await calm(p); await aboutIs(p, 'By itself.'); await aboutIs(p, 'They have news.', 'Update the packages'); await aboutIs(p, 'It goes well.'); await aboutIs(p, 'The file is there.', 'Write a file hello.txt'); await aboutIs(p, 'The page is fast.', 'Look at the slow start page');
    await aboutIs(p, 'Fast again.', 'Look at the slow start page'); await aboutIs(p, 'The packages are new.', 'Update the packages'); await aboutIs(p, 'Still fast.', 'Look at the slow start page');
    await p.locator('#log .end', {hasText: 'Stopped after 2s'}).waitFor();
  }},
  // An older answer has three lines, whatever is in it. The newest one is whole.
  'turns-older': {at: 's/s0', both: true, data: crew('s1', 's3'), talk: [['user', {text: 'How is it?'}], ...answers(tall('One')), heard(['s3']), ...answers('## Two\n\nThis is in the page:\n\n```\n' + 'width: 100%;\n'.repeat(12) + '```\n\nThat is all.'), heard(['s1']), ...answers('Three has a table:\n\n| Name | Size |\n| --- | --- |\n' + '| a page | 12 KB |\n'.repeat(9)),
    ...answers('Four has a list:\n\n' + '- a point\n'.repeat(9)), ...answers(brief1), heard(['s3']), ...tool('o1', 'Read', 'a.md', true), ...answers(tall('Six') + '\n\n' + tall('And'))], act: async p => {
    await p.getByText('Six begins here').waitFor(); await calm(p);
    for (const text of ['One begins', 'This is in the page', 'Three has a table', 'Four has a list']) { await wholeIs(p, text, 'Show all'); const n = await linesOf(p, text); if (n < 2 || n > 3) throw new Error(`“${text}” shows ${n} lines`) }
    await wholeIs(p, brief1, true); await wholeIs(p, 'Six begins', true);
    await scrolls(p, 'One begins', 60); await calm(p);
  }},
  'turns-older-all': {at: 's/s0', both: true, data: crew('s1', 's3'), talk: [['user', {text: 'How is it?'}], ...answers(tall('One')), heard(['s3']), ...answers(tall('Two', 40)), heard(['s1']), ...answers('Three is short.')], act: async p => {
    await p.getByText('Three is short.').waitFor(); await scrolls(p, 'One begins', 40); await calm(p); const at = await topOf(p, 'One begins'), more = p.locator('#log > .a', {hasText: 'One begins'}).locator('+ .more');
    await more.click(); await wholeIs(p, 'One begins', 'Show less'); await wholeIs(p, 'Two begins', 'Show all'); if (await topOf(p, 'One begins') !== at) throw new Error('the text moved');
    // It stays so with news, in a narrower window, and on the way back. The rest is measured again.
    await comes(p, [1, 'user', {from: 's3', threads: ['s3'], by: 'Workmate', text: 'x'}], [2, 'text', {text: 'Four is new.'}], [3, 'done', {ms: 1000}]); await wholeIs(p, 'One begins', 'Show less');
    await p.evaluate(() => go('s/s3')); await calm(p); await p.goBack(); await p.locator('#log > .a', {hasText: 'One begins'}).waitFor(); await calm(p); await wholeIs(p, 'One begins', 'Show less');
    const now = await topOf(p, 'One begins'); if (Math.abs(now - at) > 2) throw new Error(`the place was ${at} and is ${now}`);
    await more.click(); await wholeIs(p, 'One begins', 'Show all'); await more.click();
  }},
  'turns-older-wide': {at: 's/s0', on: 'window', data: crew('s1', 's3'), talk: [['user', {text: 'How is it?'}], ...answers('Some words of one text. '.repeat(6)), heard(['s1']), ...answers('Two is short.')], act: async p => {
    await p.getByText('Two is short.').waitFor(); await calm(p); await wholeIs(p, 'Some words', true); await p.setViewportSize({width: 320, height: 780}); await calm(p); await wholeIs(p, 'Some words', 'Show all'); await p.setViewportSize({width: 1000, height: 780}); await calm(p); await wholeIs(p, 'Some words', true);
  }},
  // The server says with which message a turn begins, so each answer has its own thread, whatever comes
  // in between and however long a turn thinks. The same after loading, live, and when older steps come in.
  'turns-taken': {at: 's/s0', data: crew('s1', 's2', 's3', 's4'), talk: taken, act: async p => { await p.getByText('Eleventh.').waitFor(); await calm(p); await takenAre(p) }},
  'turns-taken-live': {at: 's/s0', data: crew('s1', 's2', 's3', 's4'), talk: taken.slice(0, 1), act: async p => {
    await p.locator('#log .u').first().waitFor(); for (const [i, [kind, more]] of taken.slice(1).entries()) await comes(p, [i + 1, kind, more]);
    await p.getByText('Eleventh.').waitFor(); await calm(p); await takenAre(p);
  }},
  'turns-taken-past': {at: 's/s0', page: 60, data: crew('s1', 's2', 's3', 's4'), talk: [...much.slice(0, 200), came('r0', 's2', 900), begun('r0'), ...[...Array(70)].flatMap((_, i) => tool('p' + i, 'Read', `part-${i}.md`, true)), came('r1', 's3', 800), ...ends('The long one.', 790), begun('r1'), came('r2', 's1', 700), ...ends('The next one.', 690), begun('r2'), ...ends('The last one.', 680), ...ends(tall('By itself', 60), 600)], act: async p => {
    await p.getByText('By itself begins').waitFor(); await calm(p); const rest = async () => { await aboutIs(p, 'By itself begins'); await aboutIs(p, 'The next one.', 'Look at the slow start page'); await aboutIs(p, 'The last one.', CART) };
    await rest(); if (await p.evaluate(() => ses.first <= 1)) throw new Error('all is there already'); await aboutIs(p, 'The long one.');
    for (let n = 0; n < 5 && !await p.evaluate(() => ses.flow.some(x => x.got === 'r0')); n++) { await p.evaluate(() => older()); await calm(p) }
    await aboutIs(p, 'The long one.', 'Write a file hello.txt'); await rest();
  }},
  // An older server does not say it. Then the page goes by the order, and names none where that is not sure.
  'turns-taken-untold': {at: 's/s0', data: crew('s1', 's2', 's3', 's4'), talk: taken.filter(x => x[0] !== 'got'), act: async p => { await p.getByText('Eleventh.').waitFor(); await calm(p); await takenAre(p, 'Second.', 'Third.') }},
  // What somebody unfolded, selected or has the focus on while a turn goes on stays as it is when it ends,
  // also in the turns after that. It folds when the conversation is drawn again, or with Focus.
  'turns-inhand': {at: 's/s0', both: true, data: d => { crew('s1', 's3')(d); lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) }, talk: [['user', {text: 'How is it?'}], ...answers(tall('One', 40)), ...atWork5], act: async p => {
    const run = p.locator('#log > .run > button'), step = p.locator('#log > .ln:not(.run) > button', {hasText: '2.md'}); await run.click(); await step.click(); await calm(p);
    await p.locator('#log').evaluate(l => { l.scrollTop -= 120 }); await calm(p);
    const now = () => step.evaluate(b => [b === document.activeElement, b.getAttribute('aria-expanded'), b.nextElementSibling.checkVisibility(), Math.round(b.getBoundingClientRect().top), [...b.closest('#log').querySelectorAll('.ln:not(.by) > button')].filter(e => e.checkVisibility()).length].join()), was = await now(), same = async what => { await calm(p); const is = await now(); if (is !== was) throw new Error(`${what} made ${was} into ${is}`) };
    if (!was.startsWith('true,true,true')) throw new Error('it is not open: ' + was);
    await comes(p, [1, 'text', {text: 'The page is fast.'}]); await same('the answer'); await comes(p, [2, 'done', {ms: 4000}]); await same('the end'); await aboutIs(p, 'The page is fast.', 'Look at the slow start page');
    await comes(p, [3, ...heard(['s1'])], [4, ...tool('n1', 'Read', 'n.md', true)[0]], [5, ...tool('n1', 'Read', 'n.md', true)[1]], [6, 'text', {text: 'The cart is next.'}], [7, 'done', {ms: 1000}]); await calm(p);
    const later = await p.locator('#log > .turnline').evaluateAll(l => l.at(-1).textContent); if (!/^1 step in 1s/.test(later) || !(await now()).startsWith('true,true,true')) throw new Error('after the next turn: ' + later + ', ' + await now());
  }},
  'turns-inhand-again': {at: 's/s0', data: d => { crew('s1', 's3')(d); lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) }, talk: atWork5, act: async p => {
    const step = p.locator('#log .ln:not(.run) > button', {hasText: '5.md'}), over = () => comes(p, [1, 'text', {text: 'The page is fast.'}], [2, 'done', {ms: 4000}]);
    await step.evaluate(b => { const r = document.createRange(); r.selectNodeContents(b.querySelector('.o')); getSelection().removeAllRanges(); getSelection().addRange(r) });
    await over(); await linesAre(p); if (!await step.isVisible() || await p.evaluate(() => String(getSelection())) !== '5.md') throw new Error('what was selected is gone');
    await p.evaluate(() => setFocus(false)); await linesAre(p); await p.evaluate(() => setFocus(true)); await linesAre(p, '5 steps in 4s · 12:00'); if (await step.isVisible()) throw new Error('Focus does not fold it');
  }},
  // A new answer moves nothing for who reads an older one. That stays whole until it is out of sight, and
  // then what is in sight stays where it is.
  'turns-still': {at: 's/s0', both: true, data: d => { crew('s1', 's3')(d); lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) }, talk: [...much.slice(0, 119), heard(['s3']), ...tool('v0', 'Read', 'a.md', true), ...answers(tall('Old', 60))], act: async p => {
    await p.getByText('Old begins here').waitFor(); await scrolls(p, 'Old begins', 80); await calm(p); const at = await topOf(p, 'Old begins'), same = async what => { await calm(p); const now = await topOf(p, 'Old begins'); if (Math.abs(now - at) > 1) throw new Error(`${what} moved it from ${at} to ${now}`) };
    await comes(p, [1, 'user', {from: 's1', threads: ['s1'], by: 'Workmate', text: 'x'}]); await same('a report'); await comes(p, [2, 'tool', {id: 'v1', tool: 'Read', text: 'b.md', detail: 'b.md'}], [3, 'result', {id: 'v1', ok: true, text: ''}]); await same('a step');
    await comes(p, [4, 'text', {text: tall('New')}], [5, 'done', {ms: 1000}]); await same('the answer'); await wholeIs(p, 'New begins', true); await wholeIs(p, 'Old begins', true);
    await aboutIs(p, 'New begins', 'Make the order button work on small screens and check that the cart keeps its contents');
    // Reading on, over the end of the old one. It folds above what is in sight.
    await scrolls(p, 'New begins', 20); const was = await topOf(p, 'New begins'); await p.waitForTimeout(500); await wholeIs(p, 'Old begins', 'Show all'); const now = await topOf(p, 'New begins'); if (Math.abs(now - was) > 1) throw new Error(`folding moved it from ${was} to ${now}`);
  }},
  // All steps of a turn are one line under the answer, also around a question, a file and an error, which
  // stay in sight. What was started stands in it.
  'turns-steps': {at: 's/s0', both: true, data: d => { crew('s1', 's3')(d); pages(d) }, talk: [['user', {text: 'Begin with the start page'}], ...tool('t1', 'Read', 'plan.md', true), ['text', {text: 'One moment.'}], ['ask', {id: 'q1', tool: 'Bash', text: 'npm ci', detail: 'npm ci'}], ['answer', {id: 'q1', ok: true, by: 'phone'}], ...tool('t2', 'Bash', 'npm ci', false), shared('numbers.csv', 'h2'), ...begins1('t3', 's3'), ...tool('t4', 'Bash', 'git log', true), ...answers('It is at work.', 95000),
    heard(['s1']), ...tool('t5', 'Read', 'a.md', true), ['done', {text: 'The agent could not be reached'}]], act: async p => {
    await p.getByText('It is at work.').waitFor(); await linesAre(p, '4 steps in 1m 35s · 12:00 | 1 failed', '1 step · 12:00');
    const show = () => p.locator('#log').evaluate(l => [...l.children].filter(e => e.checkVisibility() && !e.matches('.askq')).map(e => e.matches('.tls') ? 'about' : e.matches('.turnline') ? 'steps' : e.matches('.file') ? 'file' : e.matches('.bad') ? 'error' : e.matches('.u') ? 'you' : e.matches('.a') ? 'text' : e.className).join(' '));
    const is = await show(); if (is !== 'you file about text steps steps error') throw new Error('in sight are ' + is);
    await p.locator('#log .turnline > button').first().click(); const box = await p.locator('#log .stepsin').first().evaluate(b => [...b.children].filter(e => e.checkVisibility()).map(e => e.matches('.a') ? 'text' : e.matches('.by') ? 'card' : e.querySelector('.o').textContent)); if (box.join() !== 'plan.md,text,Bash · phone,npm ci,card,git log') throw new Error('in the line are ' + box.join());
  }},
  // A question of the coordinator itself stays in sight while it waits.
  'turns-asks': {at: 's/s0', both: true, data: d => { crew('s1', 's3')(d); lead(d).state = 'asking'; lead(d).now = doing(1, 'Bash', 'npm ci', 5) }, talk: [heard(['s3']), ...answers(tall('One')), heard(['s1']), ...tool('k1', 'Read', 'a.md', true), ...tool('k2', 'Read', 'b.md', true), ...tool('k3', 'Read', 'c.md', true), ['ask', {id: 'q1', tool: 'Bash', text: 'npm ci', detail: 'npm ci'}]], act: async p => {
    await p.locator('#log .ask').getByRole('button', {name: 'Approve', exact: true}).waitFor(); await linesAre(p); await wholeIs(p, 'One begins', true);
  }},
  // While it works it looks as in any session. At the end the steps become one line, and who is at the end stays there.
  'turns-live': {at: 's/s0', data: d => { crew('s1', 's3')(d); lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) }, talk: [['user', {text: 'How is it?'}], ...answers(tall('One')), heard(['s3']), ...['1', '2', '3', '4'].flatMap(n => tool('l' + n, 'Read', n + '.md', true)), ['text', {text: 'One moment.'}]], act: async p => {
    await p.locator('#log > .run').waitFor(); await linesAre(p); if (await p.locator('#log .tls').count()) throw new Error('a turn that goes on has names'); await wholeIs(p, 'One begins', true);
    await comes(p, [1, 'text', {text: 'The page is fast.'}], [2, 'done', {ms: 4000}]); await linesAre(p, '4 steps in 4s · 12:00'); await aboutIs(p, 'The page is fast.', 'Look at the slow start page');
    if (await p.locator('#log > .run').count() || await p.getByText('One moment.').isVisible()) throw new Error('the steps are not one line'); if (!await asEnd(p)) throw new Error('it left the end');
  }},
  // Reading back: a turn of which the begin was not there gets its thread and the rest of its steps then,
  // and what is in sight stays there.
  'turns-past': {at: 's/s0', data: crew('s1', 's3'), page: 60, talk: [...much, heard(['s3']), ...[...Array(50)].flatMap((_, i) => tool('p' + i, 'Read', `part-${i}.md`, true)), ...answers('The long one is done.'), ...much.slice(0, 42), ['user', {text: 'And all of it?'}], ...answers(tall('Last', 30))], act: async p => {
    await p.getByText('Last begins here').waitFor(); await calm(p); const line = () => p.locator('#log > .a', {hasText: 'The long one is done.'}).evaluate(e => { let x = e; while (x && !x.matches('.turnline')) x = x.nextElementSibling; return x.querySelector('button').textContent });
    if (await p.evaluate(() => ses.first > 1) && /^50 steps/.test(await line())) throw new Error('it knows all steps already');
    await p.locator('#log').evaluate(l => { l.scrollTop = 500 }); await calm(p);
    for (let n = 0; n < 9 && !/^50 steps/.test(await line()); n++) {
      const was = await p.evaluate(() => { const l = $('log'), e = [...l.children].find(e => e.at && e.checkVisibility() && e.getBoundingClientRect().top > l.getBoundingClientRect().top); window.kept1 = e; return e.getBoundingClientRect().top });
      await p.evaluate(() => older()); await calm(p); const now = await p.evaluate(() => kept1.getBoundingClientRect().top); if (Math.abs(now - was) > 1) throw new Error(`reading back moved it from ${was} to ${now}`);
    }
    if (!/^50 steps in 9s/.test(await line())) throw new Error('its line says ' + await line()); await aboutIs(p, 'The long one is done.', 'Look at the slow start page');
  }},
  // Without Focus all shows as before, with the names above it, and with Focus on it folds again.
  'turns-focus': {at: 's/s0', both: true, data: crew('s1', 's3'), talk: [['user', {text: 'Begin with the start page'}], ...tool('f1', 'Read', 'plan.md', true), ['text', {text: 'One moment.'}], ...begins1('f2', 's3'), ...tool('f3', 'Bash', 'git log', true), ...answers(tall('One')), heard(['s1']), ...tool('f4', 'Read', 'a.md', true), ...answers('Two is short.')], act: async p => {
    const all = () => p.locator('#log').evaluate(l => [...l.children].filter(e => e.checkVisibility() && !e.matches('.askq')).map(e => e.matches('.a') ? e.textContent.slice(0, 5).trim() : e.matches('.turnline') ? 'steps' : e.matches('.u') ? 'you' : e.matches('.tls') ? 'about' : e.querySelector('.o')?.textContent || e.className).join(' | '));
    await p.getByText('Two is short.').waitFor(); await calm(p); const was = await all(); if (was !== 'you | about | One b | more | steps | about | Two i | steps') throw new Error('with Focus it has ' + was);
    await p.locator('#log .turnline > button').first().click(); await p.getByLabel('Message').fill('/focus'); await press('Send')(p); await calm(p);
    const now = await all(); if (now !== 'you | plan.md | One m | by | git log | about | One b | end | a.md | about | Two i | end') throw new Error('without Focus it has ' + now); await wholeIs(p, 'One begins', true);
    await p.evaluate(() => setFocus(true)); await calm(p); const again = await all(); if (again.replace('Show less', 'more') !== was) throw new Error('with Focus again it has ' + again); await p.evaluate(() => setFocus(false)); await calm(p);
  }},
  // A turn with nothing for the user leaves no trace, before, between and after others. The newest answer that
  // shows is whole, also with such turns after it, and what a thread was asked keeps its name.
  'nothing': {at: 's/s0', both: true, data: crew('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); await showsAre(p, ...rest0); await wholeIs(p, 'The cart begins', true); await aboutIs(p, 'The cart begins', CART2);
    if (await p.getByText('HIDDEN').evaluateAll(l => l.some(e => e.checkVisibility()))) throw new Error('a hidden turn shows');
  }},
  'nothing-menu': {at: 's/s0', both: true, data: crew('s1', 's2', 's3'), talk: calmTalk, act: async p => { await p.getByText('The cart begins').waitFor(); await menu(p); await p.getByRole('button', {name: SHOW0}).waitFor() }},
  'nothing-menu-none': {at: 's/s0', data: crew('s1', 's3'), talk: replyTalk, act: async p => { await menu(p); await says(p, 'dialog.put', 'This conversation has none.'); if (await p.getByRole('button', {name: SHOW0}).isEnabled()) throw new Error('it can be pressed') }},
  // Only a coordinator has such turns.
  'nothing-menu-thread': {at: 's/s3', data: crew('s1', 's3'), act: async p => { await menu(p); if (await p.getByRole('button', {name: SHOW0}).count()) throw new Error('a thread has it too') }},
  // Behind the three dots they show, each as one grey line, that unfolds. That stays so for who comes back.
  'nothing-shown': {at: 's/s0', both: true, data: crew('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); await menuKey(p, SHOW0); const of = (at, title) => `${at} · nothing for you: ${title}`, all = [...rest0.slice(0, 3), of('10:00', PAGE2), ...rest0.slice(3), of('11:10', FILE1), of('11:35', PAGE2)];
    await showsAre(p, ...all); await wholeIs(p, 'The cart begins', true); const last = p.locator('#log > .quiet').last(); await inSight(p, 'the newest one', last); if (!await last.locator('button').first().evaluate(e => e === document.activeElement)) throw new Error('the focus is not on it');
    await last.locator('button').first().click(); await p.getByText('HIDDEN three').waitFor(); const now = [...all.slice(0, -1), '11:35 · ' + PAGE2];
    const box = await last.locator('.stepsin').evaluate(b => [...b.children].filter(e => e.checkVisibility()).map(e => e.matches('.a') ? 'text' : e.querySelector('.o').textContent)); if (box.join() !== 'read session,nothing for user,text') throw new Error('in the line are ' + box.join());
    await p.evaluate(() => go('s/s3')); await p.locator('main .head h2', {hasText: PAGE2}).waitFor(); await p.locator('main .upto').click(); await p.getByText('HIDDEN three').waitFor(); await calm(p);
    const back = await last.locator('button').first().textContent(); if (back !== now.at(-1)) throw new Error('after coming back its line says ' + back);
  }},
  'nothing-hides-again': {at: 's/s0', data: crew('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); await menuKey(p, SHOW0); await p.locator('#log > .quiet > button').last().click(); await menuKey(p, HIDE0); await showsAre(p, ...rest0);
    await p.reload(); await p.getByText('The cart begins').waitFor(); await showsAre(p, ...rest0); // and after loading again
  }},
  // The line names the threads as they are called now: of a private one no title, and a deleted one has none.
  'nothing-names': {at: 's/s0', both: true, data: d => { crew('s1', 's2')(d); Object.assign(one(d, 's2'), {title: 'SECRET plum cart', own: true}); one(d, 's1').title = long }, talk: sealed([wrote('m1', 'How is it?', 9000), begun('m1'), ...ends('Well.', 8900), ...fine1('r1', 's2', 'HIDDEN one.', 7000), ...fine1('r2', 'gone', 'HIDDEN two.', 5000), ...fine1('r3', 's1', 'HIDDEN three.', 3000)]), act: async p => {
    await p.getByText('Well.').waitFor(); await menuKey(p, SHOW0); await showsAre(p, 'you', 'Well.', 'end', '10:03 · nothing for you: A session on a local model', '10:37 · nothing for you: A deleted thread', '11:10 · nothing for you: ' + long);
  }},
  // With Focus off all shows as it was, and with Focus on again it is gone.
  'nothing-focus-off': {at: 's/s0', both: true, data: crew('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); await p.evaluate(() => setFocus(false)); await calm(p); for (const n of ['one', 'two', 'three']) if (!await p.locator('#log > .a', {hasText: 'HIDDEN ' + n}).isVisible()) throw new Error(n + ' does not show'); await aboutIs(p, 'HIDDEN two', FILE1);
    if (await p.locator('#log .quiet').count()) throw new Error('there are lines for them'); await p.evaluate(() => setFocus(true)); await showsAre(p, ...rest0);
    await p.evaluate(() => setFocus(false)); await menu(p); await says(p, 'dialog.put', 'Focus is off, so turns with nothing for you show too.');
  }},
  // While it works its steps show. A text after the word that there is nothing waits, and then all of it goes.
  'nothing-live': {at: 's/s0', data: working0('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); await showsAre(p, ...rest0); const turn = fine1('n1', 's2', 'HIDDEN now.', 60), gone = () => p.getByText('HIDDEN now.').evaluateAll(l => !l.some(e => e.checkVisibility()));
    await comesCalm(p, turn, 6); await calm(p); if (!await p.locator('#log > .ln', {hasText: 'read session'}).isVisible()) throw new Error('its steps do not show while it works');
    await p.evaluate(() => moves(() => partial('HIDDEN now'))); await calm(p); if (await p.getByText('HIDDEN now').evaluateAll(l => l.some(e => e.checkVisibility()))) throw new Error('what it writes shows');
    await comesCalm(p, turn, 7); await calm(p); if (!await gone()) throw new Error('its text shows before the end'); if (!await asEnd(p)) throw new Error('it left the end');
    await comesCalm(p, turn); await showsAre(p, ...rest0); if (!await asEnd(p)) throw new Error('it left the end after that');
  }},
  // If the server does not agree, the text comes at the end. So it does when the turn stops, or asks something.
  'nothing-live-shows': {at: 's/s0', data: working0('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); const turn = bare1('n1', 's2', 'It is worth a look.', 60), text = p.locator('#log > .a', {hasText: 'It is worth'}); await comesCalm(p, turn, 7); await calm(p); if (await text.isVisible()) throw new Error('its text shows before the end');
    await p.evaluate(() => on.session({...rowOf('s0'), state: 'asking'})); await calm(p); if (!await text.isVisible()) throw new Error('its text does not show with a question'); await p.evaluate(() => on.session({...rowOf('s0'), state: 'running'})); await calm(p);
    await comesCalm(p, turn); await showsAre(p, ...rest0, 'about', 'It is worth', 'steps'); await wholeIs(p, 'It is worth', true); await aboutIs(p, 'It is worth', FILE1);
  }},
  // Who has a step of it open, selected or in focus keeps the whole turn, until the conversation is drawn again.
  'nothing-inhand': {at: 's/s0', both: true, data: working0('s1', 's2', 's3'), talk: calmTalk, act: async p => {
    await p.getByText('The cart begins').waitFor(); const turn = fine1('n1', 's2', 'HIDDEN now.', 60), step = p.locator('#log > .ln > button', {hasText: 'read session'}); await comesCalm(p, turn, 6); await calm(p); await p.locator('#log > .run > button').last().click().catch(() => {}); await step.last().click(); await calm(p);
    const top = () => step.last().evaluate(b => [b === document.activeElement, b.getAttribute('aria-expanded'), b.checkVisibility()].join()), was = await top(); if (was !== 'true,true,true') throw new Error('it is not open: ' + was);
    await comesCalm(p, turn); await calm(p); if (await top() !== was) throw new Error(`the end made ${was} into ${await top()}`); if (!await p.locator('#log > .a', {hasText: 'HIDDEN now.'}).isVisible()) throw new Error('its text is gone');
    await comes(p, [30, ...wrote('m9', 'Thanks', 0)], [31, ...begun('m9')], [32, 'text', {text: 'You are welcome.'}], [33, 'done', {ms: 1000}]); await calm(p); if (await top() !== was) throw new Error('the next turn took it away');
  }},
  // It vanishes above nobody: who reads further up sees nothing move.
  'nothing-still': {at: 's/s0', data: working0('s1', 's2', 's3'), talk: sealed([...much.slice(0, 119), came('r1', 's3', 5000), begun('r1'), ...tool('v0', 'Read', 'a.md', true), ...ends(tall('Old', 60), 4900)]), act: async p => {
    await p.getByText('Old begins here').waitFor(); await scrolls(p, 'Old begins', 80); await calm(p); const at = await topOf(p, 'Old begins'), turn = fine1('n1', 's2', 'HIDDEN now.', 60);
    for (let n = 1; n <= turn.length; n++) { if (n === turn.length - 1) continue; await comesCalm(p, turn, n); await calm(p); const now = await topOf(p, 'Old begins'); if (Math.abs(now - at) > 1) throw new Error(`step ${n} moved it from ${at} to ${now}`) }
    if (await p.getByText('HIDDEN now.').evaluateAll(l => l.some(e => e.checkVisibility()))) throw new Error('it shows'); await wholeIs(p, 'Old begins', true);
  }},
  // What a person wrote never goes with it, whatever the server says.
  'nothing-person': {at: 's/s0', data: crew('s1', 's2', 's3'), talk: sealed([wrote('m1', 'How is it?', 9000), begun('m1'), ...ends('Well.', 8900), ...fine1('r1', 's3', 'HIDDEN one.', 7000).toSpliced(4, 0, wrote('m2', 'And the cart?', 6990)), begun('m2'), ...ends('It is next.', 6000)]), act: async p => {
    await p.getByText('It is next.').waitFor(); await showsAre(p, 'you', 'Well.', 'end', 'you', 'It is next.', 'end'); await aboutIs(p, 'It is next.');
  }},
  // An older server hides nothing: then the turn shows as any other.
  'nothing-older-server': {at: 's/s0', data: crew('s1', 's2', 's3'), talk: [wrote('m1', 'How is it?', 9000), begun('m1'), ...ends('Well.', 8900), ...bare1('r1', 's3', 'Its checks run now.', 7000)], act: async p => { await p.locator('#log > .a', {hasText: 'Its checks run'}).waitFor(); await showsAre(p, 'you', 'Well.', 'end', 'about', 'Its checks r', 'steps') }},
  // Two hundred in a row: the page reads back until something shows, stops there, and can go on to the first message.
  'nothing-many': {at: 's/s0', page: 60, data: crew('s1', 's2', 's3'), talk: sealed([wrote('m1', 'The very first message', 90000), begun('m1'), ...ends(tall('First', 40), 89000), ...[...Array(200)].flatMap((_, i) => fine1('h' + i, ['s1', 's2', 's3'][i % 3], `HIDDEN ${i}.`, 80000 - i * 300))]), act: async p => {
    await p.waitForFunction(() => ses.first <= 1 && !ses.busy); await calm(p); await p.locator('#log').evaluate(l => { l.scrollTop = 0 }); await calm(p); await p.getByText('The very first message').waitFor(); await showsAre(p, 'you', 'First begins', 'end');
    const read = await p.evaluate(() => window.readSteps); await p.waitForTimeout(400); if (await p.evaluate(() => window.readSteps) !== read || read > 40) throw new Error(`it asked ${read} times, and goes on`);
  }},
  // The way to them reads back too, and not further than the newest one.
  'nothing-far': {at: 's/s0', page: 60, data: crew('s1', 's2', 's3'), talk: sealed([...much.slice(0, 203), ...fine1('r1', 's3', 'HIDDEN one.', 7000), ...much.slice(203)]), act: async p => {
    await p.getByText('Answer 89.').waitFor(); await calm(p); if (await p.evaluate(() => ses.quiet.size)) throw new Error('it is there already'); await menuKey(p, SHOW0); const d = p.locator('#log > .quiet'); await d.waitFor(); await calm(p); await inSight(p, 'it', d); if (await p.evaluate(() => ses.first <= 1)) throw new Error('it read all');
  }},
  'nothing-far-none': {at: 's/s0', page: 60, data: crew('s1', 's2', 's3'), talk: [...much, ...much, ...much], act: async p => { await p.getByText('Answer 89.').last().waitFor(); await menuKey(p, SHOW0); await p.locator('#note:visible').waitFor(); await says(p, '#note', 'The last part of this conversation has none.'); if (await p.evaluate(() => ses.first <= 1)) throw new Error('it read all') }},
  // A lead under a coordinator has none of this.
  // Behind the title of each thread stands a small arrow without a word, also behind a long title. It opens one
  // box, which says to whom the text goes.
  'reply': {at: 's/s0', both: true, data: replying(), talk: replyTalk, act: async (p, on) => {
    await p.waitForFunction(() => ses?.below.replies); await calm(p); const all = await p.locator('#log .rep').evaluateAll(l => l.map(e => { const r = e.getBoundingClientRect(), t = e.previousElementSibling.getBoundingClientRect(), c = getComputedStyle(e), log = $('log').getBoundingClientRect(); return {words: e.textContent, tip: e.title === e.getAttribute('aria-label'), size: Math.round(r.width) + 'x' + Math.round(r.height), plain: c.borderTopWidth + c.backgroundColor, dim: c.color === getComputedStyle(e.previousElementSibling).color, in: r.right <= log.right && r.left >= t.right - 1} }));
    if (all.length !== 4) throw new Error(`there are ${all.length} arrows, not 4`); for (const x of all) if (x.words || !x.tip || !x.dim || !x.in || x.plain !== '0pxrgba(0, 0, 0, 0)' || x.size !== (on === 'phone' ? '44x44' : '32x28')) throw new Error('an arrow is not small, dim and without a word: ' + JSON.stringify(x));
    await opensReply(p, PAGE3); await boxIs(p, 'To the thread ' + PAGE3, 'Send to this thread', 'Close'); await inSight(p, 'the box', rbx(p));
    if (await p.getByRole('textbox', {name: 'Message to the thread ' + PAGE3, exact: true}).count() !== 1) throw new Error('the box does not say to whom it goes'); if (await mainText(p).isVisible() !== (on === 'window')) throw new Error('the box of the coordinator is ' + (on === 'window' ? 'gone' : 'still there'));
    if (on === 'window' && await mainText(p).getAttribute('placeholder') !== 'Message to the coordinator') throw new Error('the other box does not say whose it is');
    await opensReply(p, long); if (await rbx(p).count() !== 1) throw new Error('more than one box is open'); await opensReply(p, PAGE3); await rtext(p).fill('Does the old address go to the new page too?');
  }},
  // Where a choice stands in the conversation: under the words of its turn, whether that came live or not.
  'choice-line': {...leaving([photo, friday]), act: async p => {
    await wantsSay(p, `2 wait for you | ${PAGE3}, ${friday.question} | Answer`); await clinesAre(p, photo.question + ' | Answer', friday.question + ' | Answer');
    const order = await p.evaluate(() => [...$('log').children].filter(e => e.checkVisibility()).map(e => e.className.split(' ')[0]).slice(-5).join()); if (order !== 'tls,a,cq,cq,turnline') throw new Error('the order is ' + order);
    if (await p.locator('.now:not(.below)').isVisible()) throw new Error('two bars say that it waits');
  }},
  'choice-tray': {...leaving([photo, friday, odd]), act: async (p, on) => {
    await opensChoice(p); await optionsIn(tray(p).locator('.w').nth(2), 'On Friday', 'First the start page', OWN); await optionsIn(tray(p).locator('.w').nth(0), photo.options[0], ADV, 'Both', OWN);
    await says(p, '#tray', PAGE3, photo.question, 'order-button.html', 'Page', 'Open the page', 'Why this advice: ' + photo.why, 'The coordinator asks this. An answer gives it no rights.'); if (!await tray(p).locator('.w.hit').evaluate(e => e === document.activeElement && e.textContent.includes('Which order button'))) throw new Error('it does not go to the one that was pressed');
    if (await tray(p).locator('.b.main').count() !== 2) throw new Error('the advice does not stand out'); await inTray(p, tray(p).locator('.w.hit .main'));
  }},
  // What a model wrote is text and nothing else, also where it is very long.
  'choice-odd': {...leaving([odd], d => { one(d, 's4').title = '<b>Order</b> & [pay](https://example.com)' }), act: async p => {
    await opensChoice(p); await says(p, '#tray', '<b>Order</b> & [pay](https://example.com)', odd.question, ...odd.options, '# Not a title'); await says(p, '#log', odd.question);
    if (await p.locator('#tray :is(img, a, strong, em, h1, code), .cq :is(img, a, strong, em, h1, code), .below :is(b b, a, img)').count()) throw new Error('something of its words became more than text');
  }},
  // An answer goes once, to the choice that was shown, with the model of the coordinator.
  'choice-answers': {...leaving([photo, friday]), act: async (p, on) => {
    await opensChoice(p); const box = tray(p).locator('.w', {hasText: photo.question}); await p.evaluate(() => { window.sendsNow = 'wait' }); await pickIn(box, ADV).click(); await p.waitForFunction(() => window.letGo);
    if (await box.locator('.opts .b:not(:disabled)').count()) throw new Error('it can be pressed twice'); await p.evaluate(() => { window.sendsNow = ''; letGo() }); await tray(p).getByText('You said: ' + SMALL).waitFor(); await chosenAre(p, 's0 | c1 | ' + SMALL);
    const q = await p.evaluate(() => wrote[0]); if (q.model !== 'm1' || q.via || q.again || !/^[a-z0-9]{26}$/.test(q.id)) throw new Error('it went as ' + JSON.stringify(q));
    if (!await tray(p).isVisible()) throw new Error('it folds while another one waits'); await wantsSay(p, `1 waits for you | ${friday.question} | Fold`); await clinesAre(p, `${photo.question} | You said: ${SMALL} | order-button.html`, friday.question + ' | Answer');
    await rests(p); await pickIn(tray(p), 'On Friday').click(); await tray(p).waitFor({state: 'hidden'}); await wantsSay(p, ''); await chosenAre(p, 's0 | c1 | ' + SMALL, 's0 | c2 | On Friday'); await says(p, '#log .u', PAGE3 + ': ' + SMALL);
  }},
  // In their own words: above the message box stands to what, also after the page loads again.
  'choice-own': {...leaving([photo, friday]), act: async p => {
    await opensChoice(p); await pickIn(tray(p).locator('.w', {hasText: photo.question}), OWN).click(); await tray(p).waitFor({state: 'hidden'}); await ownIs(p, 'About: ' + photo.question);
    if (await mainText(p).getAttribute('placeholder') !== 'Your answer' || !await mainText(p).evaluate(e => e === document.activeElement)) throw new Error('the box is not ready for the answer');
    await p.locator('.about button').click(); await ownIs(p, ''); if (await mainText(p).getAttribute('placeholder') !== 'Message') throw new Error('it still is an answer');
    await opensChoice(p); await pickIn(tray(p).locator('.w', {hasText: photo.question}), OWN).click(); await mainText(p).fill('The small one, but in blue');
    await p.evaluate(() => { go(''); }); await calm(p); await p.evaluate(() => go('s/s0')); await p.waitForFunction(() => ses?.below.left); await ownIs(p, 'About: ' + photo.question); if (await mainText(p).inputValue() !== 'The small one, but in blue') throw new Error('the text is gone');
  }},
  'choice-own-sent': {...leaving([photo, friday]), act: async p => {
    await opensChoice(p); await pickIn(tray(p).locator('.w', {hasText: friday.question}), OWN).click(); await mainText(p).fill('Neither, I am away'); await p.locator('.cmp').getByRole('button', {name: 'Send'}).click(); await ownIs(p, ''); await chosenAre(p, 's0 | c2 | Neither, I am away');
    await clinesAre(p, photo.question + ' | Answer', friday.question + ' | You said: Neither, I am away'); if (await mainText(p).inputValue()) throw new Error('the text is still in the box');
    await mainText(p).fill('And how is the rest?'); await p.locator('.cmp').getByRole('button', {name: 'Send'}).click(); await p.waitForFunction(() => wrote.length === 2); await chosenAre(p, 's0 | c2 | Neither, I am away', 's0 | a message | And how is the rest?');
  }},
  // Somebody was first: with the tray open, with a text half typed, and at the same moment.
  'choice-elsewhere': {...leaving([photo, friday]), act: async p => {
    await opensChoice(p); const box = tray(p).locator('.w', {hasText: 'Which order button'}), top = await pickIn(tray(p), 'On Friday').boundingBox(); await elsewhere(p, 'c1', 'answered', {option: 3}); await box.waitFor({state: 'detached'}).catch(() => {}); await says(p, '#tray', 'You said: Both'); await wantsSay(p, `1 waits for you | ${friday.question} | Fold`);
    if ((await pickIn(tray(p), 'On Friday').boundingBox()).y !== top.y) throw new Error(`what is under a finger moved from ${top.y} to ${(await pickIn(tray(p), 'On Friday').boundingBox()).y}`); await clinesAre(p, `${photo.question} | You said: Both | order-button.html`, friday.question + ' | Answer');
    await elsewhere(p, 'c2', 'taken', {why: 'the packages are done already'}); await says(p, '#tray', 'The coordinator took this back: the packages are done already'); await wantsSay(p, 'Nothing waits any more |  | Fold'); if (!await tray(p).isVisible()) throw new Error('it folds by itself');
  }},
  'choice-late': {...leaving([photo, friday]), act: async p => {
    await opensChoice(p); await pickIn(tray(p).locator('.w', {hasText: friday.question}), OWN).click(); await mainText(p).fill('Neither'); await elsewhere(p, 'c2', 'answered', {option: 1}); await ownIs(p, 'Does not wait any more: ' + friday.question);
    await p.locator('.cmp').getByRole('button', {name: 'Send'}).click(); await p.locator('#note').getByText('Not sent. This was answered already.').waitFor(); if (await mainText(p).inputValue() !== 'Neither') throw new Error('the text is gone'); if (await p.locator('#log .u', {hasText: 'Neither'}).count()) throw new Error('it stands in the conversation');
    // Pressed here before the page hears that it is over.
    await opensChoice(p); await p.evaluate(() => { const c = leftNow.find(c => c.id === 'c1'); c.how = 'answered'; c.option = 1 }); await pickIn(tray(p), 'Both').click(); await tray(p).getByText('Your answer was not used.').waitFor();
  }},
  // The answer of the server got lost. The same one again has the same name, so it counts once.
  'choice-lost': {...leaving([photo, {...friday, options: photo.options}]), act: async p => {
    await opensChoice(p); const box = tray(p).locator('.w', {hasText: photo.question}); await p.evaluate(() => { window.sendsNow = 'lost' }); await pickIn(box, 'Both').click(); await box.getByRole('alert').getByText('it only goes once').waitFor(); await rests(p);
    await pickIn(tray(p).locator('.w', {hasText: friday.question}), 'Both').click(); await p.waitForFunction(() => wrote.length === 2); await calm(p); await rests(p); await pickIn(box, 'Send again').click(); await p.waitForFunction(() => wrote.length === 3); await calm(p);
    const ids = await p.evaluate(() => wrote.map(x => x.id)); if (ids[0] !== ids[2] || ids[0] === ids[1]) throw new Error('the names of the messages are ' + ids.join()); await chosenAre(p, 's0 | c1 | Both', 's0 | c2 | Both', 's0 | c1 | Both'); await inTray(p, pickIn(box, 'Send again'));
  }},
  // It comes while somebody reads further up and types: nothing moves. And its line goes under the words of its turn.
  'choice-comes': {...leaving([friday], null, 'running'), act: async p => {
    await p.waitForFunction(() => ses?.below.left); await mainText(p).fill('And the mails'); await p.locator('#log').evaluate(l => { l.style.flexBasis = l.style.maxHeight = '180px' }); await calm(p); await p.locator('#log').evaluate(l => { l.scrollTop = 20 }); await calm(p); const was = await placesOf(p);
    await p.evaluate(c => window.leavesChoice(c), {...photo, id: 'c9'}); await wantsSay(p, `2 wait for you | ${friday.question}, ${PAGE3} | Answer`); await nothingMoved(p, was, 'a new choice'); if (!/^The coordinator asks you: Which order button/.test(await p.locator('#heard').textContent())) throw new Error('nobody hears of it');
    await comes(p, [20, 'text', {text: 'That is all for now.'}], [21, 'done', {ms: 9000}]); await p.evaluate(() => on.session({...rowOf('s0'), state: 'idle', now: undefined})); await calm(p); await p.locator('#log').evaluate(l => { l.style.flexBasis = l.style.maxHeight = ''; l.scrollTop = l.scrollHeight });
    const order = await p.evaluate(() => [...$('log').children].filter(e => e.checkVisibility()).map(e => e.className.split(' ')[0]).slice(-3).join()); if (order !== 'a,cq,end') throw new Error('the order is ' + order);
  }},
  // No buttons where an agent could press them, or where the server takes no answer.
  'choice-held': {...leaving([photo], using('live', {now: 'open the list of customers'})), on: 'window', act: async p => {
    await opensChoice(p); await says(p, '#tray', photo.question, 'A session uses the mouse on this computer now', 'Answer it on another device.'); if (await tray(p).locator('.opts').count()) throw new Error('it has buttons'); await p.evaluate(() => on.desk({session: 's3', desk: {}})); await optionsIn(tray(p), photo.options[0], ADV, 'Both', OWN); await p.evaluate(() => on.desk({session: 's3', desk: {state: 'live', program: 'Text Editor', now: 'type', until: Date.now() + 9e5}})); await tray(p).locator('.opts').waitFor({state: 'detached'});
  }},
  'choice-browser': {...leaving([photo], d => { Object.assign(d.me, {mayApprove: false}) }), on: 'phone', act: async p => { await opensChoice(p); await says(p, '#tray', 'Answer this on a phone or in the Workmate window of a computer.'); if (await tray(p).locator('.opts').count()) throw new Error('it has buttons') }},
  // About a session on a local model there is only that something waits.
  'choice-private': {...leaving([{id: 'c1', session: 's5', private: true}, friday], d => { Object.assign(one(d, 's5'), {parent: 's0', title: 'SECRET plum cart', state: 'idle', now: ended('SECRET')}) }), act: async (p, on) => {
    await wantsSay(p, `2 wait for you | A session on a local model, ${friday.question} | Answer`); await opensChoice(p); await says(p, '#tray', 'A session on a local model', 'Waits for you', 'What it asks shows only in the session itself.', 'Open the session'); await clinesAre(p, 'Something about a session on a local model | Answer', friday.question + ' | Answer'); await noSecret(p, 'With a private one');
    await elsewhere(p, 'c1', 'gone'); await clinesAre(p, 'Something about a session on a local model | This does not wait any more.', friday.question + ' | Answer');
  }},
  // A thread goes on with a local model after that: its words go out of all that shows, and of what is kept here.
  'choice-hides': {...leaving([{...photo, question: 'SECRET one?', options: ['SECRET a', 'SECRET b'], why: 'SECRET why', name: 'SECRET.html'}, {...friday, session: 's3', question: 'SECRET two?', how: 'answered', option: 1, options: ['SECRET c', 'd'], answer: 30}, {...friday, id: 'c4'}], d => { one(d, 's3').title = 'SECRET title' }), act: async p => {
    await p.evaluate(c => { on.steps({session: 's0', events: [{seq: ses.last + 1, at: Date.now(), kind: 'user', id: 'z1', text: 'SECRET title: SECRET c', by: 'phone', answers: {id: 'c2'}, choice: leftNow.find(c => c.id === 'c2')}]}) }); await opensChoice(p); await says(p, '#tray', 'SECRET one?'); await says(p, '#log', 'SECRET title: SECRET c');
    await p.evaluate(() => { const all = {...state, files: [], sessions: state.sessions.map(s => s.id === 's3' ? {...s, own: true, account: 'a4', model: 'own-model'} : s)}; window.stateNow = all; if (APP) on.state(all); else { state.files = []; on.session(all.sessions.find(s => s.id === 's3')) } }); await p.waitForFunction(() => $('tray').textContent.includes('shows only in the session itself')); await noSecret(p, 'After it became private');
    await clinesAre(p, 'Something about a session on a local model | Answer', 'Something about a session on a local model | This does not wait any more.', friday.question + ' | Answer'); await says(p, '#log', 'The choice c2: option 1 (this is about a session on a local model, so its words are only there)');
  }},
  // In the thread itself it stands above the message box, and goes to the coordinator.
  'choice-thread': {...leaving([photo, friday]), at: 's/s3', act: async (p, on) => {
    await under(p).waitFor(); await optionsIn(under(p), photo.options[0], ADV, 'Both', OWN); await says(p, '#under', photo.question, 'order-button.html', 'The coordinator asks this, and not this session.'); await says(p, 'main .upto', 'Back to Coordinator of clients', '2 wait for you'); await says(p, '#head', 'waits for you'); await inSight1(p, under(p).locator('.main'));
  }},
  'choice-thread-answers': {...leaving([photo, friday]), at: 's/s3', act: async p => {
    await under(p).waitFor(); await rests(p); await pickIn(under(p), ADV).click(); await says(p, '#under', 'You said: ' + SMALL); await chosenAre(p, 's0 | c1 | ' + SMALL); await says(p, 'main .upto', '1 waits for you'); if (await under(p).locator('.opts').count()) throw new Error('it can be answered again');
  }},
  'choice-thread-own': {...leaving([photo]), at: 's/s3', act: async p => {
    await under(p).waitFor(); await rests(p); await pickIn(under(p), OWN).click(); await ownIs(p, 'About: ' + photo.question); await mainText(p).fill('In blue'); await calm(p); await p.locator('.cmp').getByRole('button', {name: 'Send'}).click(); await says(p, '#under', 'You said: In blue'); await chosenAre(p, 's0 | c1 | In blue'); await ownIs(p, '');
    await mainText(p).fill('How is it?'); await p.locator('.cmp').getByRole('button', {name: 'Send'}).click(); await p.waitForFunction(() => wrote.length === 2); await chosenAre(p, 's0 | c1 | In blue', 's3 | a message | How is it?');
  }},
  'choice-thread-long': {...leaving([odd, {...photo, session: 's4'}, {...friday, session: 's4'}]), at: 's/s4', width: 360, act: async p => { await under(p).waitFor(); await says(p, '#under', odd.question); await calm(p); const [h, box] = await p.evaluate(() => [$('log').clientHeight, $('main').querySelector('.cmp').getBoundingClientRect().bottom <= innerHeight]); if (h < 80 || !box) throw new Error(`the conversation has ${h} pixels left`); if (await p.locator('#under img, #under a').count()) throw new Error('its words became more than text') }},
  // There all of it shows, and only the buttons: words of their own would go to an outside model.
  'choice-thread-private': {...leaving([{...photo, session: 's5'}], d => { Object.assign(one(d, 's5'), {parent: 's0', state: 'idle'}); one(d, 's0').choices = ['s5'] }), at: 's/s5', talk: steady(2), act: async p => { await under(p).waitFor(); await optionsIn(under(p), photo.options[0], ADV, 'Both'); await says(p, '#under', photo.question) }},
  // Who waits for you: in the column, in the list, and in the count.
  'choice-column': {...leaving([photo, friday]), width: 1440, act: async (p, on) => {
    if (on === 'phone') await p.evaluate(() => go('t/s0')); await says(p, '#crew', 'Waiting for you', PAGE3 + ' waits for you'); const is = await p.evaluate(() => [group(rowOf('s0')), group(rowOf('s3')), group(rowOf('s2')), tally(rowOf('s0')).you, needing([rowOf('s0')])].join()); if (is !== 'human,human,inactive,1,2') throw new Error('it counts ' + is);
    await elsewhere(p, 'c2', 'answered', {option: 1}); if (await p.evaluate(() => needing([rowOf('s0')])) !== 1) throw new Error('one choice about a thread counts twice'); await elsewhere(p, 'c1', 'answered', {option: 1}); const then = await p.evaluate(() => [group(rowOf('s0')), group(rowOf('s3')), needing([rowOf('s0')])].join()); if (then !== 'inactive,inactive,0') throw new Error('after the last one it counts ' + then); await elsewhere(p, 'c1', '');
  }},
  'choice-list': {...leaving([photo, friday]), at: '', width: 1200},
  'choice-low': {...leaving([photo, friday]), on: 'phone', width: 360, height: 400, act: async p => { await opensChoice(p); const [t, box] = await p.evaluate(() => [$('tray').getBoundingClientRect(), $('main').querySelector('.cmp').getBoundingClientRect()].map(r => [r.height, r.bottom])); if (t[0] < 60 || box[1] > 400) throw new Error(`the tray is ${t[0]} pixels high, and the box ends at ${box[1]}`) }},
  'choice-keys': {...leaving([photo, friday]), on: 'window', act: async p => {
    await p.waitForFunction(() => ses?.below.left); await rests(p); await cline(p).getByRole('button').focus(); await p.keyboard.press('Enter'); await tray(p).waitFor(); await rests(p); await p.keyboard.press('Tab'); await p.keyboard.press('Tab'); await p.keyboard.press('Tab');
    const on = await p.evaluate(() => document.activeElement.innerText.replace(/\s+/g, ' ')); if (on !== photo.options[0]) throw new Error('the third Tab is at ' + on); await p.keyboard.press('Tab'); await p.keyboard.press('Enter'); await says(p, '#tray', 'You said: ' + SMALL); if (!await p.evaluate(() => $('tray').contains(document.activeElement))) throw new Error('the focus is gone');
    await p.keyboard.press('Escape'); await tray(p).waitFor({state: 'hidden'});
  }},
  // Steps, lists of before and after, and two ends of the same choice, in made-up orders: a choice that ended never
  // has buttons again, it has one line, and at the end the page says what the server knows.
  'choice-orders': {...leaving([]), on: 'window', act: async p => {
    await p.waitForFunction(() => ses?.below.known); await calm(p); const bad = await p.evaluate(async () => {
      const wrong = [], many = 120; let seq = 500; window.leftNow = [];
      for (let seed = 1; seed <= many; seed++) {
        let r = seed * 7919; const dice = n => (r = r * 1103515245 + 12345 & 0x7fffffff, (r >> 8) % n), all = [], lists = [[]], over = new Set, did = [];
        const gives = (c, more) => add([{seq: seq = Math.max(seq, ses.last) + 1, at: Date.now(), kind: 'choice', choice: {...c}, ...more}]);
        for (let i = 0; i < 14; i++) {
          const c = all[dice(all.length || 1)], what = dice(7); did.push(what);
          if (what < 2 && all.length < 4 || !c) { const c = {id: `x${seed}n${all.length}`, question: `Number ${all.length} of ${seed}?`, options: ['A', 'B'], at: Date.now(), seq: Math.max(seq, ses.last) + 1, ...(dice(2) && {session: 's3'})}; all.push(c); gives(c) }
          else if (what === 2 && !c.how) { Object.assign(c, {how: 'answered', option: 1 + dice(2)}); over.add(c.id); gives(c, {kind: 'user', id: 'u' + seq, text: c.question + ' ' + c.options[c.option - 1], answers: {id: c.id}}) }
          else if (what === 3 && !c.how) { Object.assign(c, {how: 'taken', why: 'done'}); over.add(c.id); gives(c) }
          else if (what === 4) { if (ses.below.open) shutTray(); else { ses.below.open = true; drawBelow() } }
          else { const l = lists[dice(lists.length)]; ses.below.choices = l.map(c => learns({...c}).c.id); drawBelow() } // also one of before
          lists.push(all.filter(c => !c.how).map(c => ({...c})));
          for (const id of over) { const row = ses.below.all.get('choice/' + id)?.row; if (row?.isConnected && row.querySelector('.opts')) wrong.push(`${seed}: ${id} has buttons after ${did}`); if (!ses.picks.get(id).c.how) wrong.push(`${seed}: ${id} is open again after ${did}`) }
        }
        ses.below.choices = lists.at(-1).map(c => learns({...c}).c.id); drawBelow(); const open = all.filter(c => !c.how).length; if (ses.below.left !== open) wrong.push(`${seed}: ${ses.below.left} wait, not ${open}`);
        for (const c of all) { const l = [...document.querySelectorAll('#log > .cq')].filter(e => e.textContent.includes(c.question)), says = c.how ? c.how === 'taken' ? 'took this back: done' : 'You said: ' + c.options[c.option - 1] : 'Answer'; if (l.length !== 1 || !l[0].innerText.includes(says)) wrong.push(`${seed}: ${c.id} has ${l.length} lines, with ${l[0]?.innerText}`) }
        for (const c of all) c.how ||= 'gone'; for (const c of all) gives(c); ses.below.choices = []; drawBelow();
      }
      return wrong;
    });
    if (bad.length) throw new Error(bad.slice(0, 5).join('; '));
  }},
  // The page of a choice opens beside it, and shared again the new one does.
  'choice-page': {...leaving([photo]), on: 'window', act: async p => {
    await opensChoice(p); await p.evaluate(() => { state.files = [{...state.files[0], id: 'f10', size: 52000}]; redrawAsks() }); await says(p, '#tray', '52 KB'); await pickIn(tray(p), 'Open the page').click(); await p.waitForFunction(() => !$('pre').hidden && $('pre').querySelector('iframe').src.includes('f10')); await p.evaluate(() => closePage()); await calm(p); if (!await tray(p).isVisible()) throw new Error('the tray folded');
    await p.evaluate(() => { state.files = []; redrawAsks() }); await says(p, '#tray', 'This file was deleted.');
  }},
  // It goes to the thread above the box and to nobody else, as it was typed. The mark of it comes from the server.
  'reply-sends': {at: 's/s0', both: true, data: replying(d => { one(d, 's3').auto = true }), talk: replyTalk, act: async (p, on) => {
    await p.waitForFunction(() => ses?.below.known); if (on === 'window') await mainText(p).fill('And can the mails'); await opensReply(p, PAGE3); const text = '  Does the old address\nalso go to the new page? '; await rtext(p).fill(text);
    await p.evaluate(() => { window.sendsNow = 'wait' }); await rbx(p).getByRole('button', {name: 'Send to this thread'}).click(); await p.waitForFunction(() => window.letGo); if (!await rbx(p).getByRole('button', {name: 'Send to this thread'}).isDisabled()) throw new Error('it can be sent twice');
    await comes(p, [1, ...toldTo('s3', 12, text, 5)]); await p.evaluate(() => { window.sendsNow = ''; letGo() }); await rbx(p).waitFor({state: 'detached'}); await wroteTo(p, 's3 | s0 | ' + text);
    const {account, model, effort, share} = await p.evaluate(() => wrote[0]); if ([account, model, effort, share].join() !== 'auto:claude,m1,high,') throw new Error('it went with ' + [account, model, effort, share].join());
    await toldAre(p, PAGE3 + ' | You wrote there: “Does the old address also go to the new page?” · 11:59'); if (!await p.evaluate(() => { const l = $('log'); return l.scrollHeight - l.scrollTop - l.clientHeight < 3 })) throw new Error('it did not go to the end');
    if (await p.locator('#heard').textContent() !== 'Sent to the thread ' + PAGE3) throw new Error('nobody hears that it was sent'); if (await p.evaluate(() => localStorage.getItem('draft/s3'))) throw new Error('the text is still kept'); if (on === 'window' && await mainText(p).inputValue() !== 'And can the mails') throw new Error('the other text changed');
    await comes(p, [1, ...toldTo('s3', 12, text, 5)], [3, ...toldEnd('s3', 12, 'done', 1)]); await toldAre(p, PAGE3 + ' | You wrote there: “Does the old address also go to the new page?” · 11:59');
  }},
  // Two texts that are not sent never mix: there and back, in the thread itself, and after the page loads again.
  'reply-half': {at: 's/s0', both: true, data: replying(), talk: replyTalk, act: async (p, on) => {
    const other = 'Shall we also move the mails this week, or', mine = 'Is the old address'; await p.waitForFunction(() => ses?.below.replies); await mainText(p).fill(other);
    const same = async when => { const now = await p.evaluate(() => [$('main').querySelector('.cmp textarea').value, JSON.parse(localStorage.getItem('draft/s0')), JSON.parse(localStorage.getItem('draft/s3'))]); if (now.join('|') !== [other, other, mine].join('|')) throw new Error(`${when} the texts are ${now.join(' and ')}`) };
    await opensReply(p, PAGE3); await rtext(p).pressSequentially(mine); await same('With both'); await rbx(p).getByRole('button', {name: 'Close'}).click(); await same('After Close');
    if (!await arrow(p, PAGE3, true).evaluate(e => e === document.activeElement && e.matches('.half') && getComputedStyle(e, '::after').width === '5px')) throw new Error('the arrow has no dot, or not the focus');
    await opensReply(p, FILE2); if (await rtext(p).inputValue()) throw new Error('the text of one thread is in the box of another'); await opensReply(p, PAGE3, true); if (await rtext(p).inputValue() !== mine) throw new Error('its text is gone');
    await p.locator('#log .tlr').filter({has: p.locator('.rbx')}).getByRole('button', {name: 'Open the thread ' + PAGE3}).click(); await goes(p, 's/s3', 'the title'); if (await mainText(p).inputValue() !== mine) throw new Error('the thread itself has another text'); await mainText(p).fill(mine + ' there'); await mainText(p).fill(mine);
    await p.evaluate(() => go('s/s0')); await p.waitForFunction(() => ses?.id === 's0' && ses.below.replies); await same('Back again'); await p.reload(); await p.waitForFunction(() => ses?.below.replies); await same('After loading again'); await calm(p); await wroteTo(p);
    if (await rbx(p).count()) throw new Error('a box is open'); await opensReply(p, PAGE3, true); if (await rtext(p).inputValue() !== mine) throw new Error('after loading again its text is gone');
  }},
  // What is good to know before it goes, by how the thread is. That changes while the box is open.
  'reply-notes': {at: 's/s0', both: true, data: replying(d => {
    Object.assign(one(d, 's3'), {state: 'running', now: doing(3, 'Bash', 'npm test', 20)}); Object.assign(one(d, 's2'), {limit: {name: 'five_hour', until: NOW + 100 * MIN, goes: NOW + 102 * MIN}}); one(d, 's1').archived = true; Object.assign(one(d, 's4'), {state: 'asking', now: doing(3, 'Bash', 'npm test', 20)});
  }), talk: [...replyTalk, came('r9', 's4', 300), begun('r9'), ...ends('One of them asks you something.', 200)], act: async p => {
    const says = async (name, ...want) => { await opensReply(p, name); await boxIs(p, 'To the thread ' + name, ...want, 'Send to this thread', 'Close') };
    await says(FILE2, 'It waits for a limit until 13:42. This message makes it try again now.'); await says(long, 'It was put away. This message brings it back.'); await says(PACK4, 'It asks you something. It reads this once that is answered.'); await says(PAGE3, 'It is at work. It reads this when its turn ends.');
    await p.evaluate(() => on.session({...rowOf('s3'), parked: true})); await says0(p, 'It is paused for an update. It reads this after that.'); await p.evaluate(() => on.session({...rowOf('s3'), parked: false, state: 'idle', now: undefined})); await boxIs(p, 'To the thread ' + PAGE3, 'Send to this thread', 'Close');
    await p.evaluate(() => { const all = structuredClone(state); Object.assign(all.sessions.find(s => s.id === 's3'), {state: 'running', now: {since: Date.now() - 18e4}}); all.computers[0].online = false; on.state(all) }); await says0(p, 'desktop is not reachable now.');
  }},
  // What does not go stays in the box, with why. The same one, sent again after no answer came, has the same name: the server takes it once.
  'reply-fails': {at: 's/s0', both: true, data: replying(), talk: replyTalk, act: async p => {
    await opensReply(p, PAGE3); await rtext(p).fill('Is it done?'); await p.evaluate(() => { window.sendsNow = [409, 'this session is not under that coordinator any more, so write in the session itself'] }); await rbx(p).getByRole('button', {name: 'Send to this thread'}).click();
    const no = 'Not sent. This session is not under that coordinator any more, so write in the session itself.'; await rbx(p).getByText(no).waitFor(); await boxIs(p, 'To the thread ' + PAGE3, no, 'Send again', 'Close'); await inSight(p, 'the box', rbx(p)); if (await rbx(p).getByRole('alert').count() !== 1) throw new Error('who listens does not hear it');
    await p.evaluate(() => { window.sendsNow = 'lost' }); await rbx(p).getByRole('button', {name: 'Send again'}).click(); await rbx(p).getByText('it only goes once').waitFor(); if (await rtext(p).inputValue() !== 'Is it done?') throw new Error('the text is gone');
    await p.reload(); await opensReply(p, PAGE3, true); if (await rtext(p).inputValue() !== 'Is it done?') throw new Error('after loading again the text is gone'); const was = await p.evaluate(() => JSON.parse(localStorage.getItem('unsure'))[0][1]);
    await rbx(p).getByRole('button', {name: 'Send to this thread'}).click(); await rbx(p).waitFor({state: 'detached'}); const now = await p.evaluate(() => wrote.map(x => x.id).join()); if (now !== was) throw new Error('the same message has another name'); if (await p.evaluate(() => JSON.parse(localStorage.getItem('unsure')).length)) throw new Error('it is not known that it went');
    await p.evaluate(() => { window.sendsNow = [409, 'this computer is not reachable'] }); await opensReply(p, PAGE3); await rtext(p).fill('Is it done?'); await rbx(p).getByRole('button', {name: 'Send to this thread'}).click(); await rbx(p).getByText('Not sent. This computer').waitFor(); if (await p.evaluate(() => wrote[0].id === wrote[1].id)) throw new Error('the same words later are no new message');
  }},
  // Who closes the box while it goes still hears that it did not get there, and what was typed meanwhile is another message.
  'reply-late': {at: 's/s0', data: replying(), talk: replyTalk, act: async p => {
    const send = async () => { await p.evaluate(() => { window.sendsNow = 'wait'; window.letGo = null }); await rbx(p).getByRole('button', {name: /^Send/}).click(); await p.waitForFunction(() => window.letGo) };
    await opensReply(p, PAGE3); await rtext(p).fill('One'); await send(); await rtext(p).fill('One and two'); await p.evaluate(() => letGo()); await p.waitForFunction(() => !document.querySelector('.rbx .main').disabled); if (await rtext(p).inputValue() !== 'One and two') throw new Error('what was typed meanwhile is gone'); await wroteTo(p, 's3 | s0 | One');
    await p.evaluate(() => { const real = fetch; window.fetch = async (u, o) => { const r = await real(u, o); return /messages$/.test(u) ? new Response('this computer is not reachable', {status: 409}) : r } }); await send(); await rtext(p).press('Escape'); await p.evaluate(() => letGo()); await p.locator('#note', {hasText: 'Not sent. This computer is not reachable.'}).waitFor(); await arrow(p, PAGE3, true).waitFor();
  }},
  // Two levels down it says of whom. A private one has only its link.
  'reply-deep': {at: 's/s0', both: true, data: d => { chain('idle', 's3')(d); Object.assign(one(d, 's5'), {parent: 's0', title: 'SECRET plum cart'}); Object.assign(one(d, 's2'), {parent: 's4', title: 'SECRET pear cart', own: true, account: 'a4', model: 'own-model'}) }, talk: [heard(['s3', 's5', 's2', 'gone', 'm0'].slice(0, 4), ago1(700)), ...ends('This is who works on it.', 640), toldTo('s5', 7, '', 60, {private: true})], act: async p => {
    await p.waitForFunction(() => ses?.below.replies); await calm(p); const names = await p.locator('#log .rep').evaluateAll(l => l.map(e => e.title)); if (names.join() !== 'Reply to the thread ' + PAGE3) throw new Error('there are arrows for ' + names.join(' and ')); await opensReply(p, PAGE3);
    await boxIs(p, `To the thread ${PAGE3} of Lead the new checkout of the webshop, from the first sketch to the last test`, ...await p.evaluate(() => rowOf('s3').state === 'running') ? ['It is at work. It reads this when its turn ends.'] : [], 'Send to this thread', 'Close'); if (await p.locator('#log').evaluate(e => /SECRET/.test(e.innerHTML))) throw new Error('it tells the title of a private session');
    // The thread becomes private while the box is open: what was typed stays, and its title goes. The one above it is put away: no arrow.
    await rtext(p).fill('Which bank'); await p.evaluate(() => on.session({...rowOf('s3'), own: true, title: 'SECRET start'})); await calm(p); if (await rtext(p).inputValue() !== 'Which bank' || await rbx(p).evaluate(e => /SECRET|slow/.test(e.outerHTML))) throw new Error('the box of a private thread is wrong');
    await rbx(p).getByRole('button', {name: 'Close'}).click(); if (await p.locator('#log .rep').count()) throw new Error('a private thread has an arrow'); await p.evaluate(title => { on.session({...rowOf('s3'), own: false, title}); on.session({...rowOf('m0'), archived: true}) }, PAGE3); if (await p.locator('#log .rep').count()) throw new Error('one under a manager that was put away has an arrow'); await p.evaluate(() => on.session({...rowOf('m0'), archived: false})); await opensReply(p, PAGE3, true);
  }},
  // Whatever comes in, the open box, its focus and what is selected stay where they are.
  'reply-still': {at: 's/s0', both: true, data: replying(d => { lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) }), talk: [...much.slice(0, 60), ...replyTalk, wrote('m9', 'And now?', 60), begun('m9')], act: async (p, on) => {
    await opensReply(p, PAGE3); await rtext(p).fill('Does the old address go there?'); await rtext(p).evaluate(e => e.setSelectionRange(5, 12)); await calm(p); let n = 0;
    const where = () => p.evaluate(() => { const e = document.activeElement, r = document.querySelector('.rbx').getBoundingClientRect(); return [Math.round(r.top), r.height, e.matches('.rbx textarea'), e.selectionStart, e.selectionEnd, e.value].join() }), was = await where(), still = async what => { await calm(p); const is = await where(); if (is !== was) throw new Error(`${what} moved the box: ${was} became ${is}`) };
    for (const [k, more] of [...tool('n1', 'Read', 'a.md', true), ...tool('n2', 'Read', 'b.md', true), ['text', {text: tall('It looks', 20)}]]) await comes(p, [++n, k, {...more, ...ago1(30)}]); await still('What it does');
    await p.evaluate(() => on.delta({session: 's0', text: 'It writes a long line of an answer. '.repeat(40)})); await still('What it writes'); await comes(p, [++n, 'text', {text: tall('The answer', 30), ...ago1(20)}], [++n, 'done', {ms: 4e4, ...ago1(20)}]); await p.evaluate(() => { on.session({...rowOf('s0'), state: 'idle', now: undefined}) }); await still('The end of the turn');
    await asksNow(p, [oneAsk('s2', {...pushes, id: 'k1', seq: 30})], 's2'); await comes(p, [++n, ...wasAsked('s2', 'k1', push)]); await calm(p); const now = (await where()).split(','); if (now.slice(1).join() !== was.split(',').slice(1).join()) throw new Error('a question took the focus or the text'); await inSight(p, 'the box', rbx(p));
    await p.evaluate(() => { const all = structuredClone(state); all.sessions.find(s => s.id === 's3').title = 'Another name'; on.state(all) }); await calm(p); if (!(await where()).includes('true,5,12,')) throw new Error('another title took the focus'); await boxIs(p, 'To the thread Another name', 'Send to this thread', 'Close');
    // The page above it folds or grows, and older steps come in.
    await p.evaluate(() => { setFocus(false); setFocus(true) }); if (!(await where()).includes('true,5,12,')) throw new Error('Focus took the focus of the box'); await inSight(p, 'the box', rbx(p));
    await p.evaluate(() => { const all = structuredClone(state); all.sessions = all.sessions.filter(s => s.id !== 's3'); on.state(all) }); await calm(p); if (await rtext(p).inputValue() !== 'Does the old address go there?') throw new Error('with the thread its text went'); await boxIs(p, 'To the thread A deleted thread', 'Send to this thread', 'Close');
  }},
  // Also if it is the last thing in the conversation, where the page else goes along with what comes.
  'reply-still-last': {at: 's/s0', data: replying(d => { lead(d).state = 'running'; lead(d).now = doing(1, '', '', 0) }), talk: [...much.slice(0, 60), ...replyTalk, toldTo('s3', 12, 'Is it done?', 60)], act: async p => {
    await opensReply(p, PAGE3); if (!await p.locator('#log > .told .rbx').count()) throw new Error('the box is not in the last line'); await rtext(p).fill('And the other one?'); await calm(p); let n = 0;
    const top = () => rbx(p).evaluate(e => Math.round(e.getBoundingClientRect().top)), was = await top(), still = async what => { await calm(p); const is = await top(); if (is !== was) throw new Error(`${what} moved the box from ${was} to ${is}`) };
    for (const [k, more] of [...tool('n1', 'Read', 'a.md', true), ['text', {text: tall('It looks', 20)}]]) await comes(p, [++n, k, {...more, ...ago1(30)}]); await still('A step');
    await p.evaluate(() => on.delta({session: 's0', text: 'It writes a long line of an answer. '.repeat(40)})); await still('What it writes'); await p.evaluate(() => on.state(structuredClone(state))); await still('News of the sessions'); await comes(p, [++n, ...toldEnd('s3', 12, 'done', 20)], [++n, 'done', {ms: 4e4, ...ago1(20)}]); await still('The end');
    await rbx(p).getByRole('button', {name: 'Close'}).click(); if (await rbx(p).count()) throw new Error('it does not close');
  }},
  // With a mouse Enter sends, and on a phone it is a new line. Escape closes the box and nothing else.
  'reply-keys': {at: 's/s0', data: replying(), talk: replyTalk, act: async (p, on) => {
    await opensReply(p, PAGE3); await rtext(p).press('Enter'); if (on === 'phone') await rtext(p).fill(''); await wroteTo(p); await rtext(p).pressSequentially('One'); await rtext(p).press('Shift+Enter'); await rtext(p).pressSequentially('two'); if (await rtext(p).inputValue() !== 'One\ntwo') throw new Error('Shift with Enter is no new line');
    await rtext(p).press('Escape'); if (await rbx(p).count()) throw new Error('Escape does not close it'); await goes(p, 's/s0', 'Escape'); await inSight(p, 'the line of the thread', arrow(p, PAGE3, true));
    await p.keyboard.press('Enter'); await rbx(p).waitFor(); await rtext(p).press('Tab'); if (await p.evaluate(() => document.activeElement.textContent) !== 'Send to this thread') throw new Error('after the text does not come Send'); await rtext(p).press('Enter');
    if (on === 'phone') { if (await rtext(p).inputValue() !== 'One\ntwo\n') throw new Error('Enter is no new line'); await wroteTo(p); return } await rbx(p).waitFor({state: 'detached'}); await wroteTo(p, 's3 | s0 | One\ntwo'); await arrow(p, PAGE3).evaluate(e => { if (e !== document.activeElement) throw new Error('the focus is gone') });
  }},
  // With the keyboard up the page is lower. The box stays in sight, with its Send, also with a long text.
  'reply-low': {at: 's/s0', on: 'phone', both: true, width: 390, height: 844, data: replying(), talk: [...much.slice(0, 60), ...replyTalk], act: async p => {
    await opensReply(p, FILE2); await p.setViewportSize({width: 390, height: 430}); await calm(p); await inSight(p, 'the box', rbx(p)); await rtext(p).fill('A line of a long message.\n'.repeat(12)); await calm(p); await inSight(p, 'Send', rbx(p).getByRole('button', {name: 'Send to this thread'})); await p.setViewportSize({width: 390, height: 844}); await calm(p); await inSight(p, 'the box', rbx(p)); await p.setViewportSize({width: 390, height: 430}); await calm(p);
  }},
  // An older server would take the thread away from its coordinator, and one that was put away replies to nobody.
  'reply-older': {at: 's/s0', data: d => { replying()(d); d.replies = false }, talk: [...replyTalk, toldTo('s3', 12, 'Go on.', 60)], act: async p => {
    await p.waitForFunction(() => ses?.below.known); await calm(p); if (await p.locator('.rep').count()) throw new Error('there is an arrow with an older server'); await p.evaluate(() => { window.repliesNow = true; lookBelow() }); await arrow(p, PAGE3).waitFor();
    await p.evaluate(() => on.session({...rowOf('s0'), archived: true})); if (await p.locator('.rep').count()) throw new Error('a coordinator that was put away has an arrow'); await p.evaluate(() => { on.session({...rowOf('s0'), archived: false}); window.waitsNow = 'old'; lookBelow() }); await p.waitForFunction(() => !document.querySelector('.rep'));
  }},
  // Files are not for this box. If some wait in the thread, the arrow opens that.
  'reply-files': {at: 's/s3', data: replying(), talk: replyTalk, act: async p => {
    await p.locator('.cmp input[type=file]').setInputFiles({name: 'cart.txt', mimeType: 'text/plain', buffer: Buffer.from('one')}); await p.evaluate(() => go('s/s0')); await p.waitForFunction(() => ses?.id === 's0' && ses.below.replies); await arrow(p, PAGE3).click(); await goes(p, 's/s3', 'the arrow'); await p.locator('.cmp .chip', {hasText: 'cart.txt'}).waitFor();
  }},
  // A coordinator on an own model: the box says when the text leaves for an outside one.
  'reply-outside': {at: 's/s0', both: true, data: replying(d => { Object.assign(lead(d), {own: true, account: 'a4', model: 'own-model', effort: ''}); Object.assign(one(d, 's2'), {own: true, account: 'a4', model: 'own-model', effort: ''}) }), talk: replyTalk, act: async p => {
    await opensReply(p, FILE2); await boxIs(p, 'To the thread ' + FILE2, 'Send to this thread', 'Close'); await opensReply(p, PAGE3); await boxIs(p, 'To the thread ' + PAGE3, 'Goes to an outside model: Opus 5.6.', 'Send to this thread', 'Close');
  }},
  // The answer of a thread: its line with the arrow, its own words, and which message it is about. The newest is whole, whatever the coordinator says after it.
  'answer': {at: 's/s0', both: true, data: replying(), talk: [...replyTalk, toldTo('s3', 12, OLD1, 500), answer('s3', 12, 440, 'all', MOVED), heard(['s3'], {id: 'r5', ...ago1(439)}), begun('r5'), ...tool('q1', 'Read', 'plan.md', true), ...ends('Then the mails can keep the old address, and I take that task off the list.', 400)], act: async p => {
    await backAre(p, [PAGE3, MOVED1, `The thread answered “${OLD1}” · 11:52`]); await toldAre(p, `${PAGE3} | You wrote there: “${OLD1}” · 11:51`, `${PAGE3} | The thread answered “${OLD1}” · 11:52`);
    const {rep, more, order} = await p.evaluate(() => { const d = [...document.querySelectorAll('#log > .told')].at(-1), l = [...$('log').children]; return {rep: d.querySelectorAll('.rep').length, more: d.querySelectorAll('.more, .clamp').length, order: l.indexOf(d) > l.findIndex(e => /All three/.test(e.textContent)) && l.indexOf(d) < l.findIndex(e => /the mails can keep/.test(e.textContent))} });
    if (rep !== 1 || more || !order) throw new Error(`the answer has ${rep} arrows, ${more} folds, and its place is ${order ? 'right' : 'wrong'}`); const back = p.locator('#log > .told').nth(1); await back.locator('.rep').click(); await back.locator('.rbx').waitFor(); await rbx(p).getByRole('button', {name: 'Close'}).click();
    await p.evaluate(() => document.activeElement.blur());
  }},
  // Two that end in another order than they went, and what goes wrong. An older one has three lines, and all of it on request.
  'answer-kinds': {at: 's/s0', both: true, height: 1700, width: 1024, data: replying(), talk: [...replyTalk, toldTo('s3', 12, OLD1, 620), toldTo('s2', 7, 'Which file is it, the one of this week or the one of the week before?', 610), answer('s2', 7, 590, 'part', tall('The first part', 30)), answer('s3', 12, 500, 'all', MOVED), toldTo('s1', 5, 'Is it done?', 490), answer('s1', 5, 480, 'nothing'),
    toldTo('s1', 25, 'Try again', 470), answer('s1', 25, 460, 'nothing', '', {how: 'failed', why: 'This model is not there any more. Choose another one.'}), toldTo('s1', 45, 'And now?', 450), answer('s1', 45, 440, 'all', 'I had just begun.', {how: 'stopped'}), toldTo('s4', 5, 'Also the mails', 430), answer('s4', 5, 420, 'unsure')], act: async p => {
    const about = (text, at) => `About “${text}” · ${at}`, ok = (text, at) => `The thread answered “${text}” · ${at}`, first = tall('The first part', 30).trim();
    const all = [[FILE2, first, 'It goes on in the thread.', ok('Which file is it, the one of this week or the one…', '11:50')], [PAGE3, MOVED1, ok(OLD1, '11:51')], [long, 'It ended without a text.', about('Is it done?', '11:52')], [long, 'This model is not there any more. Choose another one.', about('Try again', '11:52')], [long, 'I had just begun.', 'It was stopped before it was done.', about('And now?', '11:52')], [PACK4, 'What it said stands in the thread.', ok('Also the mails', '11:53')]];
    await backAre(p, ...all); const more = p.locator('#log > .told > .more'), high = () => p.locator('#log > .told > .a').first().evaluate(e => e.clientHeight / parseFloat(getComputedStyle(e).lineHeight)); if (await more.count() !== 2 || Math.round(await high()) !== 3) throw new Error(`${await more.count()} are folded, and the first has ${await high()} lines`);
    await more.first().click(); if (await high() < 5 || await more.first().textContent() !== 'Show less') throw new Error('it does not unfold'); await more.first().click(); if (Math.round(await high()) !== 3) throw new Error('it does not fold again');
    await p.evaluate(() => { document.activeElement.blur(); $('log').scrollTop = $('log').scrollHeight }); await calm(p);
  }},
  // It comes while the page is open: at the end it goes along, and else nothing moves. Reading back finds the message that it is about, and the same one twice is one.
  'answer-comes': {at: 's/s0', data: replying(), past: [...replyTalk, toldTo('s3', 12, OLD1, 620)], talk: much.slice(0, 120), act: async p => {
    const l = p.locator('#log'), top = () => l.evaluate(e => e.scrollTop), low = () => l.evaluate(e => e.scrollHeight - e.scrollTop - e.clientHeight);
    await calm(p); await comes(p, [1, ...answer('s3', 12, 60, 'all', MOVED)]); await calm(p); if (await low() > 3) throw new Error('it does not go along with the answer'); await backAre(p, [PAGE3, MOVED1, 'The thread answered you · 11:59']); if (await p.locator('#heard').textContent() !== PAGE3 + ' answered') throw new Error('nobody hears that it answered');
    await mainText(p).fill('And can the mails'); let was = await top(); await comes(p, [2, ...answer('s2', 7, 50, 'all', 'Yes.')]); await calm(p); if (await top() !== was) throw new Error('it moves for who types'); await mainText(p).fill('');
    await l.evaluate(e => { e.scrollTop = e.scrollHeight - e.clientHeight - 600 }); await calm(p); was = await top(); await comes(p, [3, ...answer('s4', 7, 40, 'part', tall('More', 20))]); await calm(p); if (await top() !== was) throw new Error('it moves for who reads further up');
    await p.evaluate(() => setFocus(false)); if (await p.locator('#log > .told > .clamp').count()) throw new Error('without Focus one is folded'); await p.evaluate(() => setFocus(true));
    await p.evaluate(async () => { while (ses.first > 1) await older(); $('log').scrollTop = $('log').scrollHeight }); await comes(p, [1, ...answer('s3', 12, 60, 'all', MOVED)]); await backAre(p, [PAGE3, MOVED1, `The thread answered “${OLD1}” · 11:59`], [FILE2, 'Yes.', 'The thread answered you · 11:59'], [PACK4, tall('More', 20).trim(), 'It goes on in the thread.', 'The thread answered you · 11:59']);
  }},
  // An older server says nothing of the answer. Of a thread that is private since, or gone, nothing stays, also not on this device.
  'answer-gone': {at: 's/s0', data: replying(), talk: [...replyTalk, toldTo('s3', 12, OLD1, 620), toldEnd('s3', 12, 'done', 600), toldTo('s2', 7, 'Which one?', 590), answer('s2', 7, 580, 'all', 'SECRET plum cart', {how: 'failed', why: 'SECRET pear cart'}), toldTo('s4', 7, 'And that?', 570), answer('s4', 7, 560, 'all', 'SECRET fig cart')], act: async p => {
    const left = () => p.evaluate(() => [$('log').innerHTML, localStorage.getItem('last/s0') || ''].map(x => (x.match(/SECRET \w+/g) || []).join()).join(' | ')), title = FILE2; await calm(p); await backAre(p, [FILE2, 'SECRET plum cart', 'SECRET pear cart', 'About “Which one?” · 11:50'], [PACK4, 'SECRET fig cart', 'The thread answered “And that?” · 11:50']);
    await p.evaluate(() => on.session({...rowOf('s2'), own: true})); await backAre(p, [PACK4, 'SECRET fig cart', 'The thread answered “And that?” · 11:50']); if (/plum|pear/.test(await left())) throw new Error('it still has the words of a private thread: ' + await left());
    await p.evaluate(() => { const all = structuredClone(state); all.sessions = all.sessions.filter(s => s.id !== 's4'); on.state(all) }); await backAre(p); if (/SECRET/.test(await left())) throw new Error('it still has the words of a deleted thread: ' + await left());
  }},
  // The server took it, and its reply got lost: once its step comes, or is there already, the text is not in the box any more.
  'answer-lost': {at: 's/s0', data: replying(), talk: replyTalk, act: async p => {
    const send = async text => { await opensReply(p, PAGE3); await rtext(p).fill(text); await p.evaluate(() => { window.sendsNow = 'lost' }); await rbx(p).getByRole('button', {name: 'Send to this thread'}).click(); await rbx(p).getByText('it only goes once').waitFor(); return p.evaluate(() => load('unsure', [])[0][1]) };
    const none = async () => { if (await p.evaluate(() => load('unsure', []).length || localStorage.getItem('draft/s3')) || await p.locator('.rep.half').count()) throw new Error('it is still a text that was not sent') };
    let id = await send('Is it done?'); await comes(p, [1, ...toldTo('s3', 12, 'Is it done?', 60, {id})]); await rbx(p).waitFor({state: 'detached'}); await none(); await toldAre(p, PAGE3 + ' | You wrote there: “Is it done?” · 11:59');
    // What was typed since is another message, and one from another device takes nothing away.
    id = await send('And now?'); await rtext(p).fill('And now? Or later'); await comes(p, [2, ...toldTo('s3', 31, 'And now?', 50, {id})]); if (await rtext(p).inputValue() !== 'And now? Or later') throw new Error('what was typed since is gone'); await comes(p, [3, ...toldTo('s3', 41, 'And now? Or later', 40, {id: 'other'})]); if (await rtext(p).inputValue() !== 'And now? Or later') throw new Error('a message of another device took it');
    // The step can come before it is known that the reply got lost.
    await p.evaluate(() => { window.sendsNow = 'wait'; window.letGo = null; const real = fetch; window.fetch = async (u, o) => { const r = await real(u, o); if (/messages$/.test(u)) throw new TypeError('no connection'); return r } }); await rbx(p).getByRole('button', {name: /^Send/}).click(); await p.waitForFunction(() => window.letGo); id = await p.evaluate(() => load('unsure', []).at(-1)[1]);
    await comes(p, [4, ...toldTo('s3', 51, 'And now? Or later', 30, {id})]); if (!await rbx(p).count()) throw new Error('it does not wait for the reply'); await p.evaluate(() => letGo()); await rbx(p).waitFor({state: 'detached'}); await none();
  }},
  // What stays of each: one dim line. Of a private or a deleted thread no words. The same after loading again.
  'reply-told': {at: 's/s0', both: true, data: replying(d => {
    Object.assign(one(d, 's3'), {state: 'running', now: {since: NOW - 50 * MIN}}); Object.assign(one(d, 's4'), {state: 'asking', now: {since: NOW - 50 * MIN}}); Object.assign(one(d, 's2'), {state: 'failed', undone: [{seq: 21, end: 23, by: 'user'}]}); Object.assign(one(d, 's5'), {parent: 's0', title: 'SECRET plum cart'});
  }), talk: [...replyTalk, toldTo('s1', 31, 'Can you also look at the bigger pictures, and at the ones of the last year, and say which of those can go away?', 26 * 3600), toldEnd('s1', 31, 'done', 3000), toldTo('s5', 7, '', 560, {private: true}), toldEnd('s5', 7, 'done', 500, {private: true}), toldTo('gone', 9, 'SECRET of a deleted one', 480), toldTo('s2', 20, 'This one is done.', 400), toldEnd('s2', 20, 'failed', 380), toldTo('s2', 21, 'And this one was stopped.', 360), toldEnd('s2', 21, 'undone', 340), toldTo('s4', 40, 'Take the first one.', 200), toldTo('s3', 12, 'Does the old address\ngo there too?', 130)], act: async p => {
    const lines = [long + ' | You wrote there: “Can you also look at the bigger pictures, and at the ones of the last year, and say which…” · 13 Jan, 10:00', 'A session on a local model | You wrote there · 11:50', 'A deleted thread | You wrote there · 11:52', FILE2 + ' | You wrote there: “This one is done.” · 11:53', FILE2 + ' | You wrote there: “And this one was stopped.” · 11:54 · The thread never got to this. | Send again', PACK4 + ' | You wrote there: “Take the first one.” · 11:56 · It reads this once its question is answered.', PAGE3 + ' | You wrote there: “Does the old address go there too?” · 11:57 · It reads this when its turn ends.'];
    await p.waitForFunction(() => ses?.below.replies); await toldAre(p, ...lines); if (await p.locator('#log').evaluate(e => /SECRET|plum/.test(e.innerHTML))) throw new Error('it tells the words of a private or a deleted thread'); await p.reload(); await p.waitForFunction(() => ses?.below.replies); await toldAre(p, ...lines);
    await rests(p); const again = p.locator('#log > .told').getByRole('button', {name: 'Send again', exact: true}); await p.evaluate(() => { window.sendsNow = [409, 'this computer is not reachable'] }); await again.click(); await p.locator('#log > .told').getByText('Not sent. This computer is not reachable.').waitFor(); await rests(p); await p.evaluate(() => { window.sendsNow = '' }); await again.click(); await p.waitForFunction(() => wrote.length === 2); await wroteTo(p, 's2 | s0 | 21', 's2 | s0 | 21');
    await p.evaluate(() => on.session({...rowOf('s2'), state: 'idle', undone: undefined})); lines[4] = lines[4].replace(' | Send again', ''); await toldAre(p, ...lines); await p.evaluate(() => on.session({...rowOf('s3'), now: {since: Date.now() - 1e4}})); lines[6] = lines[6].replace(' · It reads this when its turn ends.', ''); await toldAre(p, ...lines);
    // A thread that becomes private takes its words along, also from what this device keeps.
    await p.evaluate(() => { const all = structuredClone(state); Object.assign(all.sessions.find(s => s.id === 's3'), {own: true, title: 'SECRET start'}); on.state(all) }); lines[6] = 'A session on a local model | You wrote there · 11:57'; await toldAre(p, ...lines); if (await p.evaluate(() => /old address/.test(localStorage.getItem('last/s0')) || /old address|SECRET/.test($('log').innerHTML))) throw new Error('its words are still there');
  }},
  'turns-lead': {at: 's/m0', data: chain(), talk: [heard(['s3']), ...tool('g1', 'Read', 'a.md', true), ...tool('g2', 'Read', 'b.md', true), ...answers(tall('One')), heard(['s1']), ...answers('Two is short.')], act: async p => {
    await p.getByText('Two is short.').waitFor(); await calm(p); if (await p.locator('#log :is(.tls, .turnline, .clamp, .more)').count()) throw new Error('a lead looks as a coordinator'); await p.locator('#log > .run', {hasText: '2 steps'}).waitFor(); await p.locator('#log > .end').first().waitFor();
  }},
  // A report is for the coordinator only: the card says how the thread is.
  'coordinator-reports': {at: 's/s0', data: crew(), talk: told, act: async p => {
    await p.getByText('Both are done').waitFor(); await showsReports(p, false);
    await linesAre(p, '2 steps in 9s · 12:00', '4 steps in 3s · 12:00'); await aboutIs(p, 'Both are done', 'Write a file hello.txt');
  }},
  // So is a message about failed checks. What the coordinator does with it shows.
  'coordinator-faults': {at: 's/s0', both: true, data: d => { crew()(d); d.state.sessions.find(s => s.id === 's0').state = 'running' }, talk: [...crewTalk,
    ['user', {from: 's1', by: 'Workmate', faults: [{repo: 'example/webshop', number: 12, commit: 'a1b2c3d4e5'}], text: 'This comes from Workmate, not from the user. The user does not see this message. Checks failed, or there are conflicts, in work that you gave out:\ns1 "Make the order button work": finished\n  pull request example/webshop#12: review, checks failed: "test"\n\nThis is new: example/webshop#12 at commit a1b2c3d4e5. Start a repair, or tell the user why not.'}],
    ['text', {text: 'The checks of example/webshop#12 failed. I let the same session repair that.'}], ...tool('f1', 'mcp__workmate__message_session', 's1')], act: async p => {
    await p.getByText('I let the same session').waitFor(); await showsReports(p, false); if (await p.getByText('This is new').isVisible()) throw new Error('the message about failed checks shows');
  }},
  'lead-reports': {at: 's/s1', data: aLead(), talk: told, act: async p => { await p.getByText('Both are done').waitFor(); await showsReports(p, true);
    await p.locator('#log .ln', {hasText: 'Report'}).first().locator('button').first().click(); await p.getByText('This comes from Workmate').first().waitFor() }},
  'coordinator-reports-list-later': {at: 's/s0', data: crew(), talk: told, act: async p => {
    await p.evaluate(async () => { const all = structuredClone(state); go('settings'); state.sessions = []; go('s/s0'); await new Promise(r => setTimeout(r, 300)); window.late = all });
    await showsReports(p, false); await p.evaluate(() => on.state(late)); await showsReports(p, false);
    await p.evaluate(() => { const all = structuredClone(late); all.sessions.find(s => s.id === 's0').role = 'manager'; on.state(all) }); await showsReports(p, true);
    await p.evaluate(() => on.state(late)); await showsReports(p, false);
  }},
  // Nothing of the last 200 steps shows, so nothing scrolls: it reads on by itself.
  'coordinator-reports-many': {at: 's/s0', data: crew(), page: 60, talk: [['user', {text: 'The very first message'}], ...Array(12).fill(['text', {text: words}]), ...Array(200).fill(leadTalk[3])], act: async p => {
    const first = p.getByText('The very first message', {exact: true}), log = p.locator('#log');
    await p.waitForFunction(() => { const l = $('log'); return !ses.busy && l.scrollHeight > l.clientHeight });
    for (let i = 0; i < 20 && !await first.count(); i++) { await log.evaluate(l => { l.scrollTop = 0 }); await p.waitForTimeout(50) }
    await first.scrollIntoViewIfNeeded(); await showsReports(p, false);
  }},
  // The end of its last turn is the only thing that shows, and that does not scroll either.
  'coordinator-reports-one-line': {at: 's/s0', data: crew(), page: 60, talk: [['user', {text: 'The very first message'}], ...Array(100).fill(leadTalk[3]), ['text', {text: 'All of it is done.'}], ['done', {ms: 3000}]], act: async p => {
    await p.getByText('The very first message', {exact: true}).waitFor(); await showsReports(p, false);
  }},
  'lead-threads': {at: 's/s1', on: 'window', width: 1440, data: aLead(), act: async p => { await p.locator('#crew .row', {hasText: 'Write a file'}).waitFor(); await p.locator('#in .row[aria-current=true]', {hasText: 'Make the order'}).waitFor() }},
  // The balloon of a folder: a coordinator that is not there yet, and one that is.
  'coordinator-new': {width: 1200, act: async p => { await balloon(p); await p.getByText('Say what has to be done in clients').waitFor(); if (!/medium/.test(await p.locator('.who .mdl').innerText())) throw new Error('not on medium') }},
  'coordinator-new-text': {at: addr('c', deep), act: p => p.getByRole('textbox', {name: 'Message'}).fill(long + '\n' + long)},
  'coordinator-new-models': {at: addr('c', root), act: async p => {
    await press(/ ▾$/)(p); await p.getByRole('dialog').getByRole('button', {name: /^Sonnet/}).click();
    if (!/Sonnet.*medium/.test(await p.locator('.who .mdl').innerText())) throw new Error('another model, another effort'); await press(/ ▾$/)(p);
  }},
  'coordinator-new-off': {at: addr('c', root), data: d => { for (const c of d.state.computers) c.online = false }},
  'coordinator-balloon': {width: 1200, data: crew(), act: async p => { await opensCoordinator(p); await p.locator('main .head h2', {hasText: 'Coordinator of clients'}).waitFor(); await p.locator('#log').waitFor() }},
  'coordinator-list': {width: 1200, data: crew()},
  'new-lead': {at: 'new', act: p => p.getByRole('combobox', {name: 'Kind of session'}).selectOption('manager')},
  'message-skills': {at: 's/s2', act: p => p.getByRole('textbox', {name: 'Message'}).pressSequentially('/re')},
  'notes': {at: 'notes'},
  'notes-changed': {at: 'notes', on: 'window', data: d => { d.app.changed = 2 }, act: p => p.getByText('A file changed').waitFor()},
  'settings-notes-changed': {at: 'settings', on: 'window', data: d => { d.app.changed = 2 }, act: to('Instructions, skills and memory')},
  'note-files': {at: 'note/skill//review', act: async p => { await unfold('count-the-lines')(p); await to('git diff')(p) }},
  'notes-empty': {at: 'notes', data: d => { d.state.notes = [] }},
  'notes-may-not': {at: 'notes', on: 'phone', data: d => { d.me.mayApprove = false }},
  'note': {at: 'note/skill//review'},
  'note-older': {at: 'note/skill//review', act: async p => { await unfold('Older versions')(p); await to('Look at it')(p) }},
  'note-new': {at: 'note/new'},
  'new': {at: 'new'},
  'new-in-folder': {at: addr('new', root + '\\school')},
  'new-folder': {at: addr('new', shop), act: async p => { await p.getByRole('button', {name: 'New folder', exact: true}).click(); await p.getByLabel('Name of the new folder').fill('a-new-one') }},
  // A session in a repository from GitHub. The list is there only while somebody asks for it.
  'new-git-list': {at: newIn(clients), both: true, data: github(), act: async p => {
    if (await begin(p).textContent() !== 'Start') throw new Error('it begins with something else than Start');
    await fromGit(p); await says(p, '.hub', 'Or one that you can use already', 'private · organisation · Times of high', 'here already, in work / clients / webshop', 'And 9 more. Type a part of the name.', 'Not in the list? Type owner/name.');
    if (await begin(p).isEnabled()) throw new Error('it can start without a choice');
    if (await p.evaluate(() => /tide-table|recipe-cards/.test(JSON.stringify([{...localStorage}, {...sessionStorage}, history.state])))) throw new Error('names of the list are kept in the browser');
  }},
  'new-git-search': {at: newIn(clients), data: github(), act: async p => { await fromGit(p); await searches(p, 'museum'); await says(p, '.found', 'tide-museum/floor-plan'); if (await p.locator('.found .repo').count() !== 3) throw new Error('it finds something else') }},
  'new-git-long': {at: newIn(clients), data: github({repos: [repoOf('a-very-long-organisation-name/' + 'a-repository-with-a-name-that-is-really-too-long-for-a-phone-and-more', {about: 'Everything about what has to be done this year and the next, in one place, <b>with</b> a description that goes on for much longer than one line', fork: true, old: true}), ...repos.slice(0, 2)]}), act: async p => { await fromGit(p); await says(p, '.found', '<b>with</b>'); if (await p.locator('.found b b').count()) throw new Error('a description is more than text') }},
  'new-git-nothing': {at: newIn(clients), data: github(), act: async p => { await fromGit(p); await searches(p, 'lighthouse'); await says(p, '.hub', 'Nothing found.', 'An organisation can keep its repositories from Workmate until one of its owners approves that.') }},
  'new-git-typed': {at: newIn(clients), data: github({one: {'someone-else/Kite': {signed: true, repos: [repoOf('someone-else/Kite', {private: false, push: false, about: 'Flies'})]}}}), act: async p => { await fromGit(p); await searches(p, 'someone-else/Kite'); await says(p, '.found', 'not in your list'); await p.getByRole('button', {name: 'Choose someone-else/Kite'}).click(); await p.locator('.hub').getByText('It comes in').waitFor(); await says(p, '.hub', 'public · Flies', 'may only read it, so sessions cannot push') }},
  'new-git-many': {at: newIn(clients), data: github({more: true, part: true}), act: async p => { await fromGit(p); await says(p, '.hub', 'You can use more than 1000.', 'Workmate did not look in all folders on') }},
  'new-git-looking': {at: newIn(clients), data: github('wait'), act: async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await says(p, '.hub', 'Looking on GitHub…') }},
  'new-git-fault': {at: newIn(clients), data: github('GitHub cannot be reached now'), act: async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await p.locator('.hub [role=alert]').getByText('GitHub cannot be reached now.').waitFor(); await p.getByRole('button', {name: 'Look again'}).waitFor() }},
  'new-git-nosign': {at: newIn(clients), both: true, data: github({signed: false}), act: async (p, on) => {
    await p.getByRole('button', {name: 'From GitHub'}).click(); await p.locator('.hub b').getByText('Desktop is not signed in to GitHub').or(p.locator('.hub b').getByText('desktop is not signed in to GitHub')).waitFor();
    await says(p, '.hub', on === 'phone' ? 'Do that once on desktop.' : 'Run “gh auth login” once in a terminal'); await press('Cancel')(p); if (!await begin(p).isEnabled()) throw new Error('without a sign-in nothing starts');
    await p.getByRole('button', {name: 'From GitHub'}).click(); await p.getByRole('button', {name: 'Look again'}).waitFor();
  }},
  'new-git-nosign-alone': {app: true, at: newIn(clients), data: onlyHere(github({signed: false})), act: async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await p.getByRole('button', {name: 'Look again'}).waitFor(); await says(p, '.hub', 'This computer is not signed in to GitHub'); await noServer(p) }},
  'new-git-alone': {app: true, at: newIn(clients), data: onlyHere(github({part: true, more: true})), act: async p => { await fromGit(p); await noServer(p); await p.getByRole('button', {name: 'Choose harbour-lane/tide-table'}).click(); await noServer(p); await p.getByRole('button', {name: 'Another one'}).click(); await p.getByRole('button', {name: 'New repository'}).click(); await noServer(p) }},
  // What is chosen says where it comes, and stays there after another folder, going back, and loading again.
  'new-git-chosen': {at: newIn(clients), both: true, data: github(), act: async p => {
    await p.getByRole('textbox', {name: 'Message'}).fill('Look at the tides'); await takes(p, 'harbour-lane/tide-table');
    const is = async (...more) => { await says(p, '.hub', 'harbour-lane/tide-table', 'private · organisation · Times of high', 'linked at once', 'Nothing is made before you start.', ...more); if (await p.getByRole('textbox', {name: 'Message'}).inputValue() !== 'Look at the tides') throw new Error('the task is gone'); await p.getByRole('button', {name: 'Get it and start', exact: true}).waitFor() };
    await is('It comes in work / clients / tide-table', 'follows the rules of work.');
    await p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label: 'work'}); await is('It comes in work / tide-table');
    await p.evaluate(() => go('settings')); await p.evaluate(() => history.back()); await p.locator('.hub').waitFor(); await is('It comes in work / tide-table');
    await p.reload(); await p.locator('.hub').waitFor(); await p.locator('.hub').getByText('It comes in').waitFor(); await is('It comes in work / tide-table');
    await p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label: 'work / clients'}); await is('It comes in work / clients / tide-table');
  }},
  'new-git-large': {at: newIn(clients), data: github(), act: async p => { await takes(p, 'tide-museum/audio-tour'); await says(p, '.hub', 'It is 1.2 GB, so this can take a while.') }},
  'new-git-old': {at: newIn(clients), data: github(), act: async p => { await takes(p, 'harbour-lane/old-till', 'old-till'); await says(p, '.hub', 'It is archived on GitHub, so nobody can push to it.') }},
  'new-git-here': {at: newIn(clients), data: github(), act: async p => {
    await fromGit(p); await p.getByRole('button', {name: 'Go there: harbour-lane/webshop'}).click();
    await says(p, '.pg', 'harbour-lane/webshop is in Workmate already. The session starts in its folder, work / clients / webshop.'); if (await inForm(p) !== 'work / clients / webshop') throw new Error('it did not go there'); if (!await begin(p).isEnabled()) throw new Error('it cannot start there');
  }},
  'new-git-coming': {at: newIn(clients), data: github({coming: ['harbour-lane/tide-table'], here: {'harbour-lane/tide-table': clients + '\\tide-table'}}), act: async p => { await fromGit(p); await says(p, '.found', 'on its way to work / clients / tide-table already'); if (await p.getByRole('button', {name: 'Choose harbour-lane/tide-table'}).count()) throw new Error('it can be taken twice') }},
  'new-git-taken': {at: newIn(clients), both: true, data: github(), act: async p => {
    await takes(p, 'robin-example/bakery', 'bakery'); await p.locator('.hub [role=alert]').getByText('work / clients has a folder bakery already. Give this one another name.').waitFor(); if (await gets(p).isEnabled()) throw new Error('it can start');
    const name = p.getByRole('textbox', {name: 'Name of the folder', exact: true}); await name.fill('bakery-site'); await says(p, '.hub', 'It comes in work / clients / bakery-site'); await name.fill('bakery'); await p.locator('.hub [role=alert]').getByText('has a folder bakery already').waitFor();
  }},
  'new-git-bad-name': {at: newIn(clients), data: github(), act: async p => {
    await takes(p, 'robin-example/aux', 'aux'); const name = p.getByRole('textbox', {name: 'Name of the folder', exact: true}), no = p.locator('.hub [role=alert]'); await no.getByText('This name has a meaning of its own.').waitFor();
    for (const [x, why] of [['', 'Give the folder a name.'], ['a/b', 'A name cannot have'], ['.b', 'cannot begin or end'], ['b.', 'cannot begin or end'], ['node_modules', 'has a meaning of its own'], ['é'.repeat(51), '1 to 100 characters'], ['Com1.txt', 'has a meaning of its own']]) { await name.fill(x); await no.getByText(why).waitFor() }
    await name.fill('good'); if (await no.isVisible()) throw new Error('a good name is refused'); await name.fill('con');
  }},
  'new-git-beside': {at: newIn(shop), data: github(), act: async p => { await takes(p, 'harbour-lane/tide-table'); await says(p, '.hub', 'It comes in work / clients / tide-table', 'webshop is a repository itself, so it goes beside that.'); await says(p, '.pg', 'The rules of work count here.') }},
  'new-git-nowhere': {at: newIn(shop), data: d => { github()(d); d.state.computers[0].folders = [shop]; d.state.computers[0].rights = d.state.computers[0].rights.slice(1, 2).map(f => ({...f, root: false})) }, act: async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await says(p, '.hub', 'webshop is a repository, and Workmate has no folder around it where another one can come.') }},
  'new-git-new': {at: newIn(clients), both: true, data: github(), act: async (p, on) => {
    await fromGit(p); await searches(p, 'price list'); await p.getByRole('button', {name: 'New repository'}).click();
    if (await p.getByRole('textbox', {name: 'Name', exact: true}).inputValue() !== 'price list') throw new Error('what was looked for is not the name'); await says(p, '.hub', 'Will be github.com/robin-example/price-list. Only you and who you invite can see it.', 'It comes in work / clients / price-list, linked at once');
    await p.getByRole('button', {name: 'Create and start', exact: true}).waitFor(); const open = p.getByRole('button', {name: 'Public', exact: true});
    if (on === 'phone') { if (await open.isEnabled()) throw new Error('a phone can make it public'); await says(p, '.hub', 'You make a public one in the Workmate window on desktop.') }
    await p.getByLabel('Owner', {exact: true}).selectOption('harbour-lane'); await says(p, '.hub', 'Only who the organisation lets in can see it.');
  }},
  'new-git-new-public': {at: newIn(clients), on: 'window', data: github(), act: async p => { await fromGit(p); await p.getByRole('button', {name: 'New repository'}).click(); await p.getByRole('textbox', {name: 'Name', exact: true}).fill('price-list'); await p.getByRole('button', {name: 'Public', exact: true}).click(); await says(p, '.hub', 'Everybody on the internet can see it') }},
  'new-git-new-taken': {at: newIn(clients), data: github(), act: async p => { await fromGit(p); await p.getByRole('button', {name: 'New repository'}).click(); const name = p.getByRole('textbox', {name: 'Name', exact: true}); await name.fill('bakery'); await p.locator('.hub [role=alert]').getByText('has a folder bakery already. Choose another name.').waitFor(); await name.fill('shop.git'); await p.locator('.hub [role=alert]').getByText('does not end in .git').waitFor() }},
  // The press. The page makes the ID, and the window gives its app the word first.
  'new-git-press': {at: newIn(clients), data: github(), act: async (p, on) => {
    await takes(p, kite); await gets(p).click(); await p.locator('#note').getByText('Write first what should be done.').waitFor(); if (await p.evaluate(() => window.sent)) throw new Error('it sends without a task');
    await task(p).fill('Look at the tides'); await choose(p, 1); await gets(p).dblclick(); const q = await sentNow(p);
    same(q, {computer: 'c1', folder: clients + '\\tide-table', get: {repo: kite}, place: 'direct', role: '', text: 'Look at the tides', files: ['i1']}); if (!/^\w{26}$/.test(q.id)) throw new Error('it has no ID');
    const yes = await p.evaluate(() => window.yeses); if (on === 'phone' ? yes : yes?.length !== 1 || yes[0].id !== q.id || yes[0].n !== 1 || yes[0].folder !== q.folder || yes[0].repo !== kite || yes[0].public || yes[0].new) throw new Error('the word of the window is ' + JSON.stringify(yes));
    await p.waitForFunction(id => location.hash === '#g/' + id, q.id); await says(p, '.hub', 'Getting ' + kite); await p.evaluate(() => go('new')); if (await task(p).inputValue() || await p.locator('.chip').count()) throw new Error('the form still has the task');
  }},
  'new-git-press-new': {at: newIn(clients), data: github(), act: async (p, on) => {
    await fromGit(p); await p.getByRole('button', {name: 'New repository'}).click(); await p.getByRole('textbox', {name: 'Name', exact: true}).fill('price list'); if (on === 'window') await p.getByRole('button', {name: 'Public', exact: true}).click(); await task(p).fill('Begin'); await gets(p).click();
    same(await sentNow(p), {folder: clients + '\\price-list', get: {repo: 'robin-example/price-list', new: true, public: on === 'window'}}); await p.locator('.hub').getByText('Making robin-example/price-list').waitFor();
  }},
  // Without an answer it says so, and the next press finds the start that is there. After that the same task is a new one.
  'new-git-lost': {at: newIn(clients), data: d => { github()(d); d.arrives = 'lost' }, act: async p => {
    await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.locator('.pg > [role=alert]').getByText('Press once more: it only begins once.').waitFor(); const one = await sentNow(p); if (await task(p).inputValue() !== 'Look at the tides') throw new Error('the task is gone');
    await gets(p).click(); await p.waitForFunction(id => location.hash === '#g/' + id, one.id); await sentNow(p); if (await p.evaluate(() => load('unsure', []).length)) throw new Error('the same task would go to this start again');
  }},
  // The answer was lost and the page loaded again. The app takes no second word for a start that it has, so the same press looks for it first.
  'new-git-lost-loaded': {at: newIn(notes), on: 'window', data: d => { letsOut({push: 'ask'})(d); d.arrives = 'lost' }, act: async p => {
    await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.getByRole('button', {name: 'Link this one and start'}).click(); await p.locator('.pg > [role=alert]').getByText('Press once more').waitFor(); const {id} = await sentNow(p);
    await p.reload(); await p.locator('.hub').getByText('It comes in').waitFor(); if (await task(p).inputValue() !== 'Look at the tides') throw new Error('the task is gone');
    await p.evaluate(({id, w}) => { const real = fetch; window.fetch = async (u, o) => u === '/api/arrivals/' + id ? new Response(JSON.stringify({...w, id})) : u === '/app/get' ? new Response('this start changed in the meantime', {status: 409}) : real(u, o) }, {id, w: waitFor({folder: notes + '\\tide-table'})});
    await gets(p).click(); await p.waitForFunction(id => location.hash === '#g/' + id, id); if (await p.evaluate(() => window.sent || load('draft/new', ''))) throw new Error('it is sent again, or the task stays in the form');
  }},
  // It never got there: then the same press goes on as the first one.
  'new-git-lost-before': {at: newIn(notes), on: 'window', data: d => { letsOut({push: 'ask'})(d); d.arrives = 'lost' }, act: async p => {
    await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.getByRole('button', {name: 'Link this one and start'}).click(); await p.locator('.pg > [role=alert]').getByText('Press once more').waitFor(); const {id} = await sentNow(p);
    await p.reload(); await p.locator('.hub').getByText('It comes in').waitFor(); await p.evaluate(() => { window.arrives = {} }); await gets(p).click(); await p.getByRole('button', {name: 'Link this one and start'}).click(); same(await sentNow(p), {id}); await p.waitForFunction(id => location.hash === '#g/' + id, id);
  }},
  'new-git-lost-there': {at: newIn(clients), data: d => { github()(d); d.arrives = 'lost' }, act: async p => { await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.locator('.pg > [role=alert]').waitFor(); const {id} = await sentNow(p); await p.evaluate(x => on.state({...state, arrivals: [x]}), {...partOf(waitFor({step: ''})), id}); await p.waitForFunction(id => location.hash === '#g/' + id, id); await p.evaluate(() => go('new')); if (await task(p).inputValue()) throw new Error('the form still has the task') }},
  // A file that does not get there begins nothing. The line with the files says so, and tries it again.
  'new-git-file': {at: newIn(clients), data: github(), act: async p => {
    await takes(p, kite); await task(p).fill('Look at the tides'); await choose(p, 1); await breaksFiles(p); await gets(p).click(); await notSent(p).waitFor(); if (await p.locator('.pg > [role=alert]').isVisible() || await p.evaluate(() => window.sent?.length)) throw new Error('it says or sends more');
    await p.evaluate(() => { window.broken = false }); await notSent(p).getByRole('button', {name: 'Try again'}).click(); same(await sentNow(p), {text: 'Look at the tides', files: ['i1']}); await p.waitForFunction(() => location.hash.startsWith('#g/'));
  }},
  // What somebody types while a file is on its way does not go, and is there for the next one.
  'new-git-meanwhile': {at: newIn(clients), data: github(), act: async p => {
    await takes(p, kite); await task(p).fill('one'); await choose(p, 1); await holdsFiles(p); await gets(p).click(); await p.waitForFunction(() => window.arrives); await task(p).fill('one and two'); await p.evaluate(() => arrives());
    same(await sentNow(p), {text: 'one', files: ['i1']}); await p.waitForFunction(() => location.hash.startsWith('#g/')); await p.evaluate(() => go('new')); if (await task(p).inputValue() !== 'one and two') throw new Error('what was typed meanwhile is gone');
  }},
  'new-git-in-the-way': {at: newIn(clients), data: d => { waitsIn()(d); d.arrives = {status: 409, text: kite + ' is on its way already', id: 'g1'} }, act: async p => { await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.locator('.pg > [role=alert]').getByText(kite + ' is on its way already.').waitFor(); if (await task(p).inputValue() !== 'Look at the tides') throw new Error('the task is gone'); await p.getByRole('button', {name: 'Look at it', exact: true}).waitFor() }},
  'new-git-older-app': {at: newIn(clients), data: d => { github()(d); d.state.computers[0].gets = false }, act: async (p, on) => { if (await p.getByRole('button', {name: 'From GitHub'}).count() && await p.getByRole('button', {name: 'From GitHub'}).isVisible()) throw new Error('an older app is offered it'); await says(p, '.pg', on === 'phone' ? 'From GitHub: update Workmate on desktop first.' : 'From GitHub: update your Workmate server first.'); if (!await begin(p).isEnabled()) throw new Error('nothing starts') }},
  'new-git-unlinked': {at: newIn(notes), on: 'phone', data: d => { github()(d); local(d) }, act: async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await says(p, '.hub', 'notes is not linked to GitHub, and what is in it stays on desktop.', 'only be made in the Workmate window on desktop. You can choose another folder.'); if (await p.locator('.hub input').count()) throw new Error('the phone gets the list') }},
  'new-git-elsewhere': {at: addr('new', away, 'c2'), on: 'window', data: d => { github()(d); Object.assign(d.state.computers[1], {online: true, looks: true, gets: true, folders: [away], accounts, rights: [{...rights[0], path: away}]}); d.inIt = {...inIt, [away]: ['tools']} }, act: async p => { await p.getByRole('button', {name: 'From GitHub'}).click(); await says(p, '.hub', 'For a folder on laptop you do this in the Workmate window there, or on a linked phone.') }},
  // In a folder that is not linked, the window asks before anything is made. Only what is so stands in it.
  'new-git-asks': asksIn({push: 'ask'}, ['notes is not linked to GitHub. notes/tide-table will be, to github.com/harbour-lane/tide-table.', 'All that is in the new folder can go there, also what sessions in notes put in it.', 'Agents in it may push there: after asking you.', 'notes and all else in it stay as they are. This yes is only for this one folder.'], ['without asking', 'approved for good']),
  'new-git-asks-yes': asksIn({push: 'yes'}, ['Agents in it may push there: without asking, as notes says.'], ['after asking', 'approved for good']),
  'new-git-asks-merge': asksIn({push: 'yes', merge: true}, ['without asking, as notes says.', 'Merging into the main branch of harbour-lane/tide-table was approved for good before. That counts here too.'], []),
  'new-git-asks-no-push': asksIn({push: 'no', merge: false}, ['This yes is only for this one folder.'], ['may push']),
  'new-git-asks-long': {at: newIn(notes), on: 'window', data: d => { const name = 'a-very-long-organisation-name/a-repository-with-a-name-that-is-really-too-long-for-a-phone-and-more'; github({repos: [repoOf(name)]})(d); local(d); d.outgoing = {local: notes, push: 'yes', merge: true} }, act: async p => { await fromGit(p); await p.getByRole('button', {name: /^Choose a-very/}).click(); await p.locator('.hub').getByText('linked as the only one there').waitFor(); await task(p).fill('Begin'); await gets(p).click(); await p.locator('.asks').waitFor(); await p.locator('.asks').evaluate(e => e.scrollIntoView({block: 'end'})) }},
  // Another choice takes the question away, and what changed at the app since is asked again.
  'new-git-asks-again': {at: newIn(notes), on: 'window', data: letsOut({push: 'ask'}), act: async p => {
    await takes(p, kite); await task(p).fill('Look at the tides'); await gets(p).click(); await p.locator('.asks').waitFor(); await p.getByRole('button', {name: 'Another one'}).click(); if (await p.locator('.asks').count()) throw new Error('the question is for another choice'); await p.getByRole('button', {name: 'Choose robin-example/recipe-cards'}).click(); await gets(p).click(); await p.locator('.asks').waitFor(); await says(p, '.asks', 'github.com/robin-example/recipe-cards');
    await p.evaluate(at => { window.outgoingNow = {local: at, push: 'yes', merge: false} }, notes); await p.getByRole('button', {name: 'Link this one and start'}).click(); await p.locator('.asks').getByText('without asking, as notes says').waitFor(); if (await p.evaluate(() => window.sent || window.yeses)) throw new Error('it goes with an older yes');
  }},
  'way-asks': {at: 'g/g1', on: 'window', both: true, data: d => { waitsIn(stuck('window', 'What may go to GitHub from there changed since the question.', {folder: notes + '\\tide-table', made: made('folder'), window: true}))(d); local(d); d.outgoing = {local: notes, push: 'ask', merge: false} }, act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await wayDo(p, 'Try again'); await p.locator('.asks').waitFor(); await says(p, '.asks', 'notes/tide-table will be, to github.com/harbour-lane/tide-table.'); if (await p.evaluate(() => window.sent)) throw new Error('it goes before the yes'); await p.locator('.asks').getByRole('button', {name: 'Cancel'}).click(); await offers(p, 'Try again', 'Choose another', 'Throw away');
    await wayDo(p, 'Try again'); await p.getByRole('button', {name: 'Link this one and start'}).click(); same(await sentNow(p), {do: 'again', n: 1}); const yes = await p.evaluate(() => window.yeses); if (yes?.length !== 1 || yes[0].local !== notes || yes[0].push !== 'ask' || yes[0].n !== 2) throw new Error('the word is ' + JSON.stringify(yes)); await p.evaluate(() => { window.arrivalNow({problem: {kind: 'window', text: 'It changed again.'}, ways: ['again', 'other', 'leave'], window: true}, {}); return askWay('g1') }); await wayDo(p, 'Try again'); await p.locator('.asks').waitFor();
  }},
  'way-asks-phone': {at: 'g/g1', on: 'phone', data: d => { waitsIn(stuck('unlinked', 'notes is not linked to GitHub, and what is in it stays on desktop.', {folder: notes + '\\tide-table', window: true}))(d); local(d) }, act: async p => { await offers(p, 'Choose another', 'Throw away'); await says(p, '.hub', 'To try it again, go to the Workmate window on desktop.'); await wayDo(p, 'Choose another'); await says(p, '.hub', 'You can choose another folder.'); if (await p.locator('.hub input').count()) throw new Error('the phone gets the list') }},
  // On its way: each step, on an address of its own.
  'way-get': {...goesTill('get', {}, 'Getting ' + kite, 'Get ' + kite, 'Folder work / clients / tide-table, linked', 'Session'), both: true},
  'way-link': goesTill('link', {made: made('folder')}, 'Getting ' + kite),
  'way-folder': goesTill('folder', {get: fresh1}, 'Making robin-example/price-list', 'Repository robin-example/price-list, private', 'First commit sent, and the folder linked'),
  'way-create': goesTill('create', {get: {...fresh1, public: true}, made: made('folder')}, 'Repository robin-example/price-list, public'),
  'way-send': goesTill('send', {get: fresh1, made: made('folder', 'repo')}, 'Making robin-example/price-list'),
  'way-start': {at: 'g/g1', data: waitsIn({step: 'start', made: made('folder', 'linked'), ways: []}), act: async p => { await offers(p); await says(p, '.hub', 'Starting the session') }},
  'way-bare': goesTill('folder', {get: fresh1, bare: true}, 'Getting robin-example/price-list', 'Folder work / clients / price-list Session'),
  'way-begin': goesTill('', {}, 'Getting ' + kite),
  'way-stop': {at: 'g/g1', data: waitsIn(), act: async p => { await offers(p, 'Stop'); await wayDo(p, 'Stop'); same(await sentNow(p), {id: 'g1', n: 1, do: 'stop'}); await p.locator('.hub').getByText('Stopping…').waitFor() }},
  'way-files': {at: 'g/g1', data: waitsIn({files: [{id: 'f1', name: 'prices.pdf', size: 81234}, {id: 'i1', name: 'map.png', size: 4000, type: 'image/png'}], text: long + '\n' + 'and one more line\n'.repeat(12), role: 'manager'}), act: async p => { await says(p, '.pg', 'prices.pdf') }},
  // After a problem: what is there, and the ways on.
  'way-signin': fails('signin', 'There is no sign-in to GitHub that works on desktop. Run gh auth login there, and try again.', {}, ['Not signed in to GitHub', 'Run gh auth login there', 'Nothing was made on desktop.'], AGAIN, ANOTHER, LEAVE),
  'way-signon': fails('signon', 'harbour-lane first wants a single sign-on. Do that on github.com.', {}, ['wants a sign-on first'], AGAIN, ANOTHER, LEAVE),
  'way-offline': fails('offline', 'GitHub cannot be reached now.', {get: fresh1, made: made('folder')}, ['GitHub cannot be reached', 'The folder is there already, and it is empty. No session can push from here until it is linked.'], AGAIN, ANOTHER, BARE, LEAVE),
  'way-limit': fails('limit', 'GitHub asks to wait.', {problem: {kind: 'limit', text: 'GitHub asks to wait.', until: NOW + 20 * MIN}}, ['GitHub takes requests again from 12:20.'], AGAIN, ANOTHER, LEAVE),
  'way-missing': fails('missing', kite + ' was not found on GitHub, or this sign-in may not see it.', {}, ['Not found on GitHub'], AGAIN, ANOTHER, LEAVE),
  'way-broke': {...fails('broke', `Getting ${kite} broke off. The connection stood still, so it was ended.`, {}, ['The connection broke', 'Nothing was made on desktop.', 'Your task is still in the box below.'], AGAIN, ANOTHER, LEAVE), both: true},
  'way-full': fails('full', 'The disk of desktop is full. Make room, and try again.', {}, ['The disk is full'], AGAIN, ANOTHER, LEAVE),
  'way-name': fails('name', kite + ' holds a file name that desktop cannot have: a/very/deep/folder/aux.txt', {}, ['A file name does not fit here', 'aux.txt'], ANOTHER, LEAVE),
  'way-taken': fails('taken', 'There is something else at the place of the new folder, and Workmate does not write over it.', {}, ['The place is taken'], AGAIN, ANOTHER, LEAVE),
  'way-unlinked': fails('unlinked', 'work was unlinked from GitHub in the meantime, so this folder stays unlinked too.', {made: made('folder')}, ['The folder around it is not linked', 'The folder is there already.'], AGAIN, ANOTHER, LEAVE),
  'way-here': fails('here', `${kite} is in Workmate already, in ${notes}.`, {problem: {kind: 'here', text: `${kite} is in Workmate already, in ${notes}.`, at: notes}}, ['It is in Workmate already'], THERE, AGAIN, ANOTHER, LEAVE),
  'way-exists': fails('exists', 'robin-example/price-list is on GitHub already, with work in it.', {get: fresh1, made: made('folder')}, ['The name is on GitHub already'], ANOTHER, BARE, LEAVE),
  'way-refused': {...fails('refused', 'harbour-lane does not let you make repositories.', {get: {repo: 'harbour-lane/price-list', new: true}, made: made('folder')}, ['GitHub refused it', 'The folder is there already, and it is empty.'], ANOTHER, BARE, LEAVE), both: true},
  'way-broke-send': {...fails('send', 'Sending the first commit broke off. Nothing was sent.', {get: fresh1, made: made('folder', 'repo')}, ['Not linked yet', 'The folder and the empty repository are there already, and nothing is made twice.'], AGAIN, ANOTHER, BARE, LEAVE), both: true},
  'way-stopped': fails('stopped', 'It was stopped.', {}, ['Stopped'], AGAIN, ANOTHER, LEAVE),
  'way-other-problem': fails('other', 'The file could not be written.', {}, ['It did not go on'], AGAIN, ANOTHER, LEAVE),
  // The folder is there, but not the session: another model, and start.
  'way-session': {at: 'g/g1', both: true, data: waitsIn(stuck('session', 'personal may not work here now', {made: made('folder', 'linked'), ways: ['again', 'leave']})), act: async p => {
    await offers(p, 'Throw away'); await says(p, '.hub', 'The session cannot start', 'Personal may not work here now.', 'choose another account or model below'); await task(p).fill('Look at the tides again'); await p.getByRole('button', {name: 'Start', exact: true}).click();
    same(await sentNow(p), {id: 'g1', n: 1, do: 'again'}); same((await p.evaluate(() => sent[0])).start, {text: 'Look at the tides again', account: 'a1', model: 'm1', effort: 'high'}); if (await p.evaluate(() => window.yeses)) throw new Error('the window says yes for a folder that is there');
  }},
  'way-window-only': {at: 'g/g1', on: 'phone', data: waitsIn(stuck('window', 'Nobody said yes to this in the Workmate window on desktop. Try again there.', {window: true, get: {...fresh1, public: true}, ways: ['again', 'other', 'bare', 'leave']})), act: async p => { await offers(p, 'Choose another', 'Start without GitHub', 'Throw away'); await says(p, '.hub', 'To try it again, go to the Workmate window on desktop.') }},
  'way-only-looks': {at: 'g/g1', on: 'phone', data: waitsIn(stuck('broke', 'Getting it broke off.'), d => { d.me.mayApprove = false }), act: async p => { await offers(p); await says(p, '.hub', 'Nothing was made on desktop.', 'This can be changed in the Workmate window on desktop, or on a linked phone.'); if (!await task(p).evaluate(e => e.readOnly) || await p.getByRole('button', {name: 'Add files'}).count()) throw new Error('it can be changed here') }},
  'way-only-looks-busy': {at: 'g/g1', on: 'phone', data: waitsIn({}, d => { d.me.mayApprove = false }), act: async p => { await offers(p); await says(p, '.hub', 'Getting ' + kite) }},
  'way-off': {at: 'g/g1', data: waitsIn({computer: 'c2', folder: away + '/tide-table', step: '', ways: ['stop', 'leave']}, d => { if (d.me.id === 'c1') d.me.id = 'c2'; Object.assign(d.state.computers[1], {folders: [away], gets: true}) }), act: async p => { await offers(p, 'Stop', 'Throw away'); await says(p, '.hub', 'Waits for laptop', 'not reachable, last seen', 'This goes on by itself when it is back.') }},
  'way-removed': {at: 'g/g1', on: 'phone', data: waitsIn({computer: 'c9', folder: away + '/tide-table', step: '', ways: ['stop', 'leave']}), act: async p => { await offers(p, 'Throw away', 'Copy the task'); await says(p, '.hub', 'The computer is not linked any more', 'Copy the task') }},
  'way-gone': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off.')), act: async p => { await offers(p, 'Try again', 'Choose another', 'Throw away'); await task(p).fill('What I typed meanwhile'); await newsOf(p, null); await p.getByText('This start is not there any more.').waitFor(); if (await task(p).inputValue() !== 'What I typed meanwhile') throw new Error('the task is gone'); await p.getByRole('button', {name: 'Copy the task'}).waitFor() }},
  // Another device was first: this one shows what is so now, and keeps what was typed.
  'way-changed': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off.')), act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await task(p).fill('What I typed'); await p.evaluate(() => { window.arrives = {status: 409, text: 'this start changed in the meantime'}; arrivalNow({n: 3, problem: {kind: 'full', text: 'The disk of desktop is full.'}}, {n: 3}) });
    await wayDo(p, 'Try again'); await p.locator('.pg > [role=alert]').getByText('This start changed in the meantime. This is how it is now.').waitFor(); await says(p, '.hub', 'The disk is full'); if (await task(p).inputValue() !== 'What I typed') throw new Error('what was typed is gone');
    await p.reload(); await p.locator('.hub .go').waitFor(); if (await task(p).inputValue() !== 'What I typed') throw new Error('what was typed is gone after loading again'); await sentNow(p, 0).catch(() => {});
  }},
  'way-again': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off.', {files: [{id: 'f1', name: 'prices.pdf', size: 81234}, {id: 'f2', name: 'old.txt', size: 12}]})), act: async (p, on) => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await p.getByRole('button', {name: 'Remove old.txt'}).click(); await choose(p, 1).catch(() => {}); await task(p).fill('Look again'); await p.getByRole('combobox', {name: 'Kind of session'}).selectOption('manager'); await wayDo(p, 'Try again');
    const q = await sentNow(p); same(q, {id: 'g1', n: 1, do: 'again'}); same(q.start, {text: 'Look again', files: ['f1', 'i1'], role: 'manager', place: 'direct'}); const yes = await p.evaluate(() => window.yeses); if (on === 'phone' ? yes : yes?.length !== 1 || yes[0].n !== 2 || yes[0].id !== 'g1') throw new Error('the word of the window is ' + JSON.stringify(yes));
    await p.locator('.hub').getByText('Getting ' + kite, {exact: true}).waitFor(); if (await p.evaluate(() => localStorage.getItem('draft/g/g1'))) throw new Error('the draft stays');
  }},
  'way-file': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off.', {files: [{id: 'f1', name: 'prices.pdf', size: 81234}]})), act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await p.locator('main input[type=file]').setInputFiles({name: 'image.png', mimeType: 'image/png', buffer: pixels}); await p.locator('.chip').nth(1).waitFor(); await breaksFiles(p); await wayDo(p, 'Try again'); await notSent(p).waitFor(); await calm(p);
    if (await p.locator('.chip').count() !== 2 || await p.locator('.pg > .halt').count() || await p.evaluate(() => window.sent?.length)) throw new Error('a file is lost, or it says or sends more');
    await p.evaluate(() => { window.broken = false }); await notSent(p).getByRole('button', {name: 'Try again'}).click(); const q = await sentNow(p); same(q, {id: 'g1', n: 1, do: 'again'}); same(q.start, {files: ['f1', 'i1']});
  }},
  'way-meanwhile': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off.')), act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await task(p).fill('one'); await choose(p, 1); await holdsFiles(p); await wayDo(p, 'Try again'); await p.waitForFunction(() => window.arrives); await task(p).fill('one and two'); await p.evaluate(() => arrives());
    same((await sentNow(p)).start, {text: 'one', files: ['i1']}); if (await p.evaluate(() => load('draft/g/g1', '')) !== 'one and two') throw new Error('what was typed meanwhile is gone');
  }},
  'way-choose': {at: 'g/g1', both: true, data: waitsIn(stuck('missing', 'It was not found.')), act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await task(p).fill('Look elsewhere'); await wayDo(p, 'Choose another'); await p.locator('.found').waitFor(); await p.getByRole('button', {name: 'Cancel', exact: true}).click(); await offers(p, 'Try again', 'Choose another', 'Throw away'); await wayDo(p, 'Choose another');
    await p.getByRole('button', {name: 'Choose robin-example/recipe-cards'}).click(); await p.locator('.hub').getByText('It comes in').waitFor(); await p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label: 'work'}); await says(p, '.hub', 'It comes in work / recipe-cards'); if (await task(p).inputValue() !== 'Look elsewhere') throw new Error('the task is gone');
    await p.reload(); await p.locator('.hub').getByText('It comes in').waitFor(); await says(p, '.hub', 'It comes in work / recipe-cards'); if (await gets(p).count() !== 1 || !await gets(p).isEnabled()) throw new Error('it cannot begin');
  }},
  'way-choose-send': {at: 'g/g1', data: waitsIn(stuck('refused', 'It was refused.', {get: {repo: 'harbour-lane/price-list', new: true}, made: made('folder'), ways: ['other', 'bare', 'leave']})), act: async p => {
    await offers(p, 'Choose another', 'Start without GitHub', 'Throw away'); await wayDo(p, 'Choose another'); await p.getByLabel('Owner', {exact: true}).waitFor(); if (await p.getByLabel('Owner', {exact: true}).inputValue() !== 'harbour-lane') throw new Error('it forgot the owner'); await p.getByLabel('Owner', {exact: true}).selectOption('robin-example'); await gets(p).click();
    const q = await sentNow(p); same(q, {id: 'g1', n: 1, do: 'other'}); same(q.start, {folder: clients + '\\price-list', get: {repo: 'robin-example/price-list', new: true, public: false}}); await p.locator('.hub').getByText('Making robin-example/price-list').waitFor();
  }},
  // One of the list that is in Workmate already: the session starts there, with the same task and files. What goes wrong with that is said beside the button.
  'way-choose-there': {at: 'g/g1', data: waitsIn(stuck('missing', 'It was not found.', {files: [{id: 'f1', name: 'prices.pdf', size: 81234}]})), act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await task(p).fill('Look at the shop'); await wayDo(p, 'Choose another');
    await p.evaluate(() => { window.arrives = {status: 400, text: 'no account that may work here can use this model'} }); const there = p.getByRole('button', {name: 'Go there: harbour-lane/webshop'}); await there.click(); await p.locator('.pg > .halt').getByText('No account that may work here can use this model.').waitFor(); await calm(p); if (!await p.locator('.pg > .halt').evaluate(e => e.getBoundingClientRect().bottom <= innerHeight + 1)) throw new Error('the reason is out of sight');
    const q = await sentNow(p); same(q, {id: 'g1', n: 1, do: 'there'}); same(q.start, {get: {repo: 'harbour-lane/webshop'}, text: 'Look at the shop', files: ['f1'], place: 'direct', account: 'a1'}); if (await p.evaluate(() => window.yeses) || await task(p).inputValue() !== 'Look at the shop') throw new Error('it asks for a word, or the task is gone');
    await p.evaluate(() => { window.arrives = undefined; const real = fetch; window.fetch = async (u, o) => u === '/api/arrivals/g1' && !o?.body && sent.length > 1 ? new Response(JSON.stringify({id: 'g1', session: true})) : real(u, o) }); await there.click(); await p.waitForFunction(() => location.hash === '#s/g1');
  }},
  'way-choose-itself': {at: 'g/g1', data: d => { waitsIn(stuck('broke', 'It broke off.', {made: made('folder')}))(d); d.hub.here[kite] = clients + '\\tide-table' }, act: async p => { await wayDo(p, 'Choose another'); await p.locator('.found').getByText('This start').waitFor(); await says(p, '.found', 'This start made that folder. Cancel goes back to it.'); if (await p.getByRole('button', {name: 'Go there: ' + kite}).count()) throw new Error('it goes to itself') }},
  'way-go-there': {at: 'g/g1', data: waitsIn(stuck('here', 'It is in Workmate already.', {problem: {kind: 'here', text: 'It is in Workmate already.', at: shop}, ways: ['there', 'again', 'other', 'leave']})), act: async p => { await wayDo(p, 'Go there'); same(await sentNow(p), {do: 'there'}); if (await p.evaluate(() => window.yeses)) throw new Error('that needs no word') }},
  'way-without': {at: 'g/g1', data: waitsIn(stuck('send', 'It broke off.', {get: fresh1, made: made('folder', 'repo'), ways: ['again', 'other', 'bare', 'leave']})), act: async p => { await wayDo(p, 'Start without GitHub'); same(await sentNow(p), {do: 'bare'}); if (await p.evaluate(() => window.yeses)) throw new Error('that needs no word') }},
  'way-leave': {at: 'g/g1', data: waitsIn(stuck('send', 'It broke off.', {get: fresh1, made: made('folder', 'repo'), ways: ['again', 'other', 'bare', 'leave']})), act: async p => {
    let asked = ''; p.once('dialog', d => { asked = d.message(); d.dismiss() }); await wayDo(p, 'Throw away'); await calm(p); if (await p.evaluate(() => window.sent)) throw new Error('it goes without a yes');
    for (const x of ['The task goes.', 'The folder work / clients / price-list was made for this. It goes if nothing else is in it. Else it stays.', 'github.com/robin-example/price-list stays on GitHub. You can delete it there yourself.']) if (!asked.includes(x)) throw new Error('it asks: ' + asked);
    p.once('dialog', d => d.accept()); await wayDo(p, 'Throw away'); same(await sentNow(p), {id: 'g1', n: 1, do: 'leave'}); await p.waitForFunction(() => !location.hash.slice(1));
  }},
  // It says of the folder what the app does with it: only a new one that is not linked yet can go.
  ...Object.fromEntries(Object.entries({
    clone: [{made: made('folder')}, 'The folder work / clients / tide-table stays, with harbour-lane/tide-table in it.'],
    linked: [{made: made('folder', 'linked')}, 'The folder work / clients / tide-table stays, linked to github.com/harbour-lane/tide-table.'],
    new: [{get: fresh1, made: made('folder', 'repo', 'sent', 'linked')}, 'The folder work / clients / price-list stays, linked to github.com/robin-example/price-list.'],
    there: [{folder: shop, problem: {kind: 'session', text: 'no account may work there now'}, ways: ['again', 'leave']}, 'The folder work / clients / webshop stays as it is.'],
    nothing: [{}, ''],
  }).map(([name, [more, want]]) => ['way-leave-' + name, {at: 'g/g1', data: waitsIn(stuck('stopped', 'It was stopped.', more)), act: async p => {
    let asked = ''; p.once('dialog', d => { asked = d.message(); d.dismiss() }); await wayDo(p, 'Throw away'); const folder = asked.split('\n\n').filter(x => x.startsWith('The folder')).join(' '); if (!asked.startsWith('Throw this start away?') || folder !== want) throw new Error('it asks: ' + asked);
  }}])),
  'way-leave-removed': {at: 'g/g1', on: 'phone', data: waitsIn({computer: 'c9', folder: away + '/price-list', get: fresh1, made: made('folder'), step: '', ways: ['stop', 'leave']}), act: async p => { let asked = ''; p.once('dialog', d => { asked = d.message(); d.dismiss() }); await wayDo(p, 'Throw away'); if (!/The folder .*price-list stays on that computer\./.test(asked)) throw new Error('it asks: ' + asked) }},
  // The session is there: the page goes to it, and what was typed meanwhile goes along.
  'way-over': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off.')), act: async p => {
    await offers(p, 'Try again', 'Choose another', 'Throw away'); await task(p).fill('One more thing'); await p.evaluate(() => on.state(window.stateNow = {...state, arrivals: [], sessions: [...state.sessions, {...state.sessions.find(s => s.id === 's2'), id: 'g1', title: 'Look at the tides'}]}));
    await p.waitForFunction(() => location.hash === '#s/g1'); await p.locator('.cmp textarea').waitFor(); if (await p.locator('.cmp textarea').inputValue() !== 'One more thing') throw new Error('what was typed is gone');
  }},
  'way-long': {at: 'g/g1', data: waitsIn(stuck('broke', 'Getting it broke off. ' + long, {get: {repo: 'a-very-long-organisation-name/a-repository-with-a-name-that-is-really-too-long-for-a-phone-and-more'}, text: long + '\n' + 'and one more line\n'.repeat(12)})), act: p => offers(p, 'Try again', 'Choose another', 'Throw away')},
  'way-no-answer': {at: 'g/g1', data: d => { waitsIn()(d); d.ways.g1 = 'wait' }, act: async p => { await says(p, '.pg', 'Loading…') }},
  'way-alone': {app: true, at: 'g/g1', data: onlyHere(waitsIn(stuck('broke', 'Getting it broke off.'))), act: async p => { await offers(p, 'Try again', 'Choose another', 'Throw away'); await noServer(p); await newsOf(p, {step: 'get', problem: undefined, n: 2, ways: ['stop']}); await offers(p, 'Stop'); await noServer(p) }},
  // In the list it stands as a session: at work, or among what waits for a human.
  'way-in-list': {at: 'l/c1/' + encodeURIComponent(clients), both: true, data: d => { waitsIn()(d); d.state.arrivals.push(partOf(waitFor({id: 'g2', get: fresh1, title: 'Begin with the prices', ...stuck('broke', 'It broke off.')}))) }, act: async p => {
    const row = p.locator('#sub').getByRole('button', {name: /Getting harbour-lane/}); await says(p, '#sub', 'Getting harbour-lane/tide-table', 'Getting robin-example/price-list', 'waiting for you', 'Begin with the prices', 'Look at the tides'); await row.click(); await p.waitForFunction(() => location.hash === '#g/g1'); await p.locator('.hub .go').waitFor(); await p.evaluate(() => history.back()); await row.waitFor();
  }},
  'way-in-list-off': {at: 'l/c9', on: 'phone', data: waitsIn({computer: 'c9', folder: away + '/tide-table', step: ''}), act: async p => { await p.evaluate(() => go('')); await says(p, '#list', 'Computer that was removed') }},
  'new-automatic': {at: addr('new', shop), act: async p => { await press(/ ▾$/)(p); await p.getByRole('dialog').getByText('Takes the account with the most of its week left.').waitFor() }},
  'new-no-folder': {at: 'new', data: d => { for (const c of d.state.computers) c.folders = [] }},
  'new-from-start': {at: addr('new', deep), data: starts(own), act: begins('Sonnet 5.6 · high · agents', 'direct', 'manager')},
  // Where the account may not work, the model stays and it is Automatic. A place that is not allowed is said, and the page waits for a choice.
  'new-start-not-allowed': {at: newIn(root), data: starts(own, 'work'), act: async p => { await begins('Sonnet 5.6 · high', 'none', 'manager')(p); await spot('none', [NONE, 'agents may not work here, so it is Automatic.'])(p) }},
  'new-other-folder': {at: addr('new', root), data: starts(own), act: async p => {
    await begins('Opus 5.6 · medium', 'none', '')(p);
    await p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label: 'work / clients / webshop'}); await begins('Sonnet 5.6 · high · agents', 'direct', 'manager')(p);
    await p.getByLabel('Kind of session').selectOption(''); await p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label: 'work'}); await begins('Opus 5.6', 'none', '')(p);
  }},
  // Where a new session works.
  // A new session stays with its computer and folder, also when that computer goes away. Then nothing is sent, until it is back or a person chooses another one.
  'new-away': {both: true, at: addr('new', shop, 'c2'), data: loose(twice), act: async p => {
    await fills(p); const text = p.getByRole('textbox', {name: 'Message'}); await text.focus(); await text.evaluate(e => e.setSelectionRange(4, 6)); await leaves(p, 'c2');
    if (await p.evaluate(() => [document.activeElement.tagName, document.activeElement.selectionStart, document.activeElement.selectionEnd].join()) !== 'TEXTAREA,4,6') throw new Error('the place in the text is lost');
    await waitsFor(p, OTHER, AWAY); await blurs(p); await drawn(p); await waitsFor(p, OTHER, AWAY);
    await text.focus(); await returns(p, 'c2'); if (await inForm(p) !== OTHER) throw new Error('back in another folder'); await goesTo(p, {computer: 'c2', folder: shop, text: 'Look at the cart'});
    await blurs(p); await leaves(p, 'c2'); await waitsFor(p, OTHER, AWAY); await toFolder(p, 'work · desktop'); await goesTo(p, {computer: 'c1', folder: root, text: 'Look at the cart'});
    await toFolder(p, OTHER); await waitsFor(p, OTHER, AWAY);
  }},
  'new-away-opened': {at: addr('new', shop, 'c2'), data: d => { loose(twice)(d); const c = d.state.computers[1]; Object.assign(c, {online: false, seen: NOW - 100 * MIN, looks: false, folders: [], rights: null, accounts: []}) }, act: async p => {
    await fills(p); await waitsFor(p, OTHER, AWAY);
    await p.getByRole('textbox', {name: 'Message'}).focus(); await p.evaluate(() => { const s = structuredClone(state), [one, two] = s.computers; Object.assign(two, {online: true, looks: true, folders: one.folders.slice(0, 2), rights: one.rights.slice(0, 2), accounts: one.accounts}); on.state(s) });
    await goesTo(p, {computer: 'c2', folder: shop});
  }},
  'new-away-chosen': {at: newIn(notes), data: loose(twice), act: async p => {
    await fills(p); await p.getByLabel('Kind of session').selectOption('manager'); await toFolder(p, OTHER); await blurs(p); await leaves(p, 'c2'); await waitsFor(p, OTHER, AWAY); await returns(p, 'c2'); await goesTo(p, {computer: 'c2', folder: shop, role: 'manager'});
  }},
  // Also the folder that the form began with by itself.
  'new-away-first': {at: 'new', data: loose(twice), act: async p => {
    await fills(p); const was = await inForm(p); if (was !== 'work · desktop') throw new Error('it begins in ' + was); await blurs(p); await leaves(p, 'c1');
    await waitsFor(p, was, 'desktop is not reachable, last seen 10:20. A session can begin when it is back.'); await returns(p, 'c1'); await goesTo(p, {computer: 'c1', folder: root});
  }},
  'new-away-only-one': {at: newIn(shop), data: loose(oneComputer), act: async p => {
    await fills(p); await blurs(p); await leaves(p, 'c1'); await waitsFor(p, 'work / clients / webshop', 'desktop is not reachable, last seen 10:20. A session can begin when it is back.'); await returns(p, 'c1'); await goesTo(p, {computer: 'c1', folder: shop});
  }},
  // It goes away while the files are on their way: then the message does not go.
  'new-away-while-sending': {at: addr('new', shop, 'c2'), data: loose(twice), act: async p => {
    await fills(p); await p.evaluate(() => { window.slow = true }); await begin(p).click(); await p.waitForFunction(() => window.arrives); await blurs(p); await leaves(p, 'c2');
    await p.evaluate(() => { window.slow = false; arrives() }); await p.locator('#note', {hasText: AWAY}).waitFor(); if ((await outs(p)).length) throw new Error('it is sent'); await waitsFor(p, OTHER, AWAY);
  }},
  'new-unlinked': {both: true, at: newIn(notes), data: loose(), pick: {model: 'own-model', effort: ''}, act: async p => {
    await fills(p); await blurs(p); await p.evaluate(path => { const s = structuredClone(state), c = s.computers[0], not = f => f !== path; window.left = {c1: structuredClone(c)}; c.rights = c.rights.filter(f => f.path !== path && !f.root); c.folders = c.folders.filter(not); c.linked = c.folders.filter(f => c.rights.some(r => r.path === f)); on.state(s) }, notes);
    await waitsFor(p, 'notes', UNLINKED); await returns(p, 'c1'); await goesTo(p, {computer: 'c1', folder: notes});
  }},
  'new-computer-gone': {at: addr('new', shop, 'gone'), data: loose(), act: async p => { await fills(p); await waitsFor(p, 'webshop · unlinked computer', UNLINKED); await toFolder(p, 'work / clients / webshop · desktop'); await goesTo(p, {computer: 'c1', folder: shop}) }},
  'new-folder-not-found': {at: newIn(shop), data: loose(), act: async p => {
    await fills(p); await p.evaluate(path => { const s = structuredClone(state); s.computers[0].missing = [path]; on.state(s) }, shop); await waitsFor(p, 'work / clients / webshop', 'Not found on desktop. If its disk is not connected, connect it.');
    await p.evaluate(() => { const s = structuredClone(state); s.computers[0].missing = []; on.state(s) }); await goesTo(p, {computer: 'c1', folder: shop});
  }},
  // Without a folder: the choice ends with it, for each computer that can be reached.
  'new-bare': {both: true, at: 'new/c1', data: withBare(laptop({in: '/home/me/workmate-sessions', accounts: ['b1']})), act: async p => {
    const all = await p.getByRole('combobox', {name: 'Folder', exact: true}).locator('option').allTextContents(); if (all.slice(-2).join() !== 'No folder, on desktop,No folder, on laptop') throw new Error('the choice ends with ' + all.slice(-2));
    await says(p, 'main', 'It gets a new, empty folder on desktop and can also use the rest of that computer. The choice in Settings for how agents work there counts here too. Folders that you closed to an account stay closed, but a command can get around that.');
    await noBoxes(p); await fills(p); await goesTo(p, {computer: 'c1', apart: true, text: 'Look at the cart', folder: undefined, role: undefined, place: undefined, account: 'a1'});
    await toFolder(p, 'No folder, on laptop'); await noBoxes(p); await goesTo(p, {computer: 'c2', apart: true, account: 'b1', folder: undefined}); await toFolder(p, 'work / clients / webshop'); await box(p).waitFor(); await goesTo(p, {computer: 'c1', folder: shop, apart: undefined, place: 'direct'}); await toFolder(p, 'No folder, on desktop'); await blurs(p);
  }},
  'new-bare-one': {both: true, at: 'new', data: withBare(oneComputer), act: async p => {
    await toFolder(p, 'No folder'); await says(p, 'main', 'It gets a new, empty folder on ' + (p.viewportSize().width > 700 ? 'this' : 'the') + ' computer and can also use the rest of it.'); await noBoxes(p); if (/desktop/.test(await p.locator('main').innerText())) throw new Error('the name of the only computer shows');
    await fills(p); await goesTo(p, {computer: 'c1', apart: true}); await p.locator('main .pg').evaluate(e => { e.scrollTop = 0 });
  }},
  // Of the accounts only those that a person chose. With two of a kind it can be automatic.
  'new-bare-accounts': {at: 'new/c1', data: withBare(apart(['a2', 'a4'])), act: async p => {
    await modelNow(p, 'Opus 5.6'); await press(/ ▾$/)(p); const d = p.getByRole('dialog'); await d.locator('summary').first().waitFor(); const text = await d.innerText(); if (/ChatGPT|personal/.test(text)) throw new Error('an account that was not chosen is offered: ' + text);
  }},
  'new-bare-automatic': {at: 'new/c1', data: withBare(apart(['a1', 'a2'])), act: async p => { await catches(p); await p.getByRole('textbox', {name: 'Message'}).fill('x'); await picks(p, 'Automatic').catch(() => {}); await goesTo(p, {account: 'auto:claude', apart: true}) }},
  // The account that is set for new sessions was not chosen for this, so it is another one, and the page says it.
  'new-bare-seat': {at: 'new/c1', data: withBare(apart(['a1', 'a4']), d => { d.state.computers[0].seat = {kind: 'claude', name: 'agents'} }), act: async p => { await says(p, 'main', 'agents may not work here, so it is Automatic.'); await catches(p); await p.getByRole('textbox', {name: 'Message'}).fill('x'); await goesTo(p, {account: 'a1', apart: true}) }},
  // Not switched on: only the window of that computer has a button, and what was typed goes along to Settings and back.
  'new-bare-not-on': {both: true, at: 'new/c1', data: d => { apart([])(d) }, act: async p => {
    const here = p.viewportSize().width > 700; await fills(p); await waitsFor(p, 'No folder, on desktop', here ? 'This is not switched on yet Without a folder, a session can reach everything on this computer. Switch it on once in Settings.' : 'This is not switched on yet Without a folder, a session can reach everything on desktop. So it has to be switched on once, on desktop itself: in Workmate there, under Settings.');
    if (await p.getByRole('button', {name: 'Open Settings'}).count() !== +here) throw new Error('the button to Settings');
  }},
  'new-bare-not-on-one': {both: true, at: 'new/c1', data: d => { apart([])(d); oneComputer(d) }, act: async p => { await says(p, 'main', p.viewportSize().width > 700 ? 'Switch it on once in Settings.' : 'can reach everything on the computer. So it has to be switched on once, on the computer itself: in Workmate there, under Settings.'); if (/desktop/.test(await p.locator('main').innerText())) throw new Error('the name of the only computer shows') }},
  'new-bare-not-on-elsewhere': {both: true, on: 'window', at: 'new/c2', data: withBare(laptop({in: '/home/me/workmate-sessions', accounts: []})), act: async p => { await says(p, 'main', 'on laptop itself: in Workmate there, under Settings.'); if (await p.getByRole('button', {name: 'Open Settings'}).count()) throw new Error('it can be switched on from another computer') }},
  'new-bare-to-settings': {on: 'window', at: 'new/c1', data: d => { apart([])(d) }, act: async p => {
    await fills(p); await press('Open Settings')(p); await goes(p, 'settings', 'the button'); await apartIs(p, {ticked: ['personal', 'agents', 'ChatGPT', 'own server']}); await calm(p);
    await p.evaluate(() => { const real = fetch; window.fetch = (url, o) => url === '/app/apart' ? (app.apart = JSON.parse(o.body).accounts, Promise.resolve(new Response(null, {status: 204}))) : url === '/app/status' ? Promise.resolve(new Response(JSON.stringify(app))) : real(url, o) });
    await apartKey(p, 'Switch on').click(); await p.waitForFunction(() => location.hash === '#new/c1'); await waitsFor(p, 'No folder, on desktop', 'It is switched on. This page follows in a moment.');
  }},
  // From the address without a place, as a person begins: "No folder" is only chosen in the form. Each way out and back keeps it, with all that was filled in.
  'new-bare-way-back': {on: 'window', at: 'new', data: d => { apart([])(d) }, act: async p => {
    const AT = 'No folder, on desktop', follow = () => p.evaluate(() => { const s = structuredClone(state); s.computers[0].apart.accounts = app.apart; on.state(s) });
    await fills(p); await picks(p, 'agents'); await toFolder(p, AT); await waitsFor(p, AT, 'This is not switched on yet'); await press('Open Settings')(p); await goes(p, 'settings', 'the button');
    await p.goBack(); await waitsFor(p, AT, 'This is not switched on yet'); await press('Open Settings')(p); await goes(p, 'settings', 'the button');
    await p.evaluate(() => { const real = fetch; window.fetch = (url, o) => url === '/app/apart' ? (app.apart = JSON.parse(o.body).accounts, Promise.resolve(new Response(null, {status: 204}))) : url === '/app/status' ? Promise.resolve(new Response(JSON.stringify(app))) : real(url, o) });
    await apartKey(p, 'Switch on').click(); await p.waitForFunction(() => /^#new/.test(location.hash)); await calm(p); await waitsFor(p, AT, 'It is switched on. This page follows in a moment.');
    await follow(); await goesTo(p, {computer: 'c1', apart: true, account: 'a2', text: 'Look at the cart', folder: undefined, place: undefined}); await blurs(p);
  }},
  // The page loads itself again while Settings are open, and the switch still leads back.
  'new-bare-way-back-again': {on: 'window', at: 'new', data: d => { apart([])(d) }, act: async p => {
    const AT = 'No folder, on desktop'; await p.getByRole('textbox', {name: 'Message'}).fill('Look at the cart'); await toFolder(p, AT); await press('Open Settings')(p); await goes(p, 'settings', 'the button'); await p.reload(); await apartRow(p).waitFor();
    await p.evaluate(() => { const real = fetch; window.fetch = (url, o) => url === '/app/apart' ? (app.apart = JSON.parse(o.body).accounts, Promise.resolve(new Response(null, {status: 204}))) : url === '/app/status' ? Promise.resolve(new Response(JSON.stringify(app))) : real(url, o) });
    await apartKey(p, OPENS).click(); await apartKey(p, 'Switch on').click(); await p.waitForFunction(() => /^#new/.test(location.hash)); await calm(p); await catches(p); await waitsFor(p, AT, 'It is switched on. This page follows in a moment.', {files: 0});
  }},
  'new-bare-ways': {both: true, at: 'new', data: withBare(apart(['a1', 'a2'])), act: async p => {
    const AT = 'No folder, on desktop', phone = p.viewportSize().width < 700, list = async () => { if (phone) await p.getByRole('button', {name: 'Back to the list'}).click() };
    const same = async (way, files = 1, account = 'a2') => {
      await calm(p); const now = await inForm(p); if (now !== AT) throw new Error(`after ${way} the form is at ${now}`); if (await p.getByRole('textbox', {name: 'Message'}).inputValue() !== 'Look at the cart' || await p.locator('main .chip').count() !== files) throw new Error(`after ${way} what was typed or added is gone`);
      await goesTo(p, {computer: 'c1', apart: true, folder: undefined, ...(account && {account})}).catch(e => { throw new Error(`after ${way}: ${e.message}`) });
    };
    await fills(p); await toFolder(p, AT); await picks(p, 'agents'); await same('the choice');
    await list(); await p.locator('#set').click(); await goes(p, 'settings', 'the gear'); await p.goBack(); if (phone) await p.goBack(); await same('Settings and back');
    await p.evaluate(id => go(spotAt('f', 'c1', id)), shop); await calm(p); await p.goBack(); await same('the rules of a folder and back');
    await p.evaluate(() => go('s/s1')); await p.locator('#log').waitFor(); await p.goBack(); await same('a session and back');
    await show(notes)(p); await calm(p); await p.goBack(); await same('a folder beside it and back');
    await list(); await p.locator('#set').click(); await goes(p, 'settings', 'the gear'); await list(); await p.locator('#new').click(); await same('Settings and New session', 1, '');
    await picks(p, 'agents'); await p.reload(); await p.getByRole('textbox', {name: 'Message'}).waitFor(); await catches(p); await same('loading again', 0);
    await list(); await p.locator('#new').click(); await same('the list and New session', 0, ''); await blurs(p);
  }},
  // The other way round: from the page of a computer to a folder. That stays too, and an empty form begins as always.
  'new-bare-other-way': {at: 'new/c1', data: withBare(), act: async p => {
    await fills(p); await toFolder(p, 'work / clients / webshop'); await p.evaluate(() => go('settings')); await calm(p); await p.goBack(); await calm(p); if (await inForm(p) !== 'work / clients / webshop') throw new Error('it is at ' + await inForm(p)); await goesTo(p, {computer: 'c1', folder: shop, apart: undefined});
    await toFolder(p, 'No folder, on desktop'); await p.getByRole('textbox', {name: 'Message'}).fill(''); await p.getByRole('button', {name: /^Remove /}).click(); await p.evaluate(() => { go('settings'); $('new').click() }); await calm(p); if (await inForm(p) !== 'work') throw new Error('an empty form is at ' + await inForm(p));
  }},
  // An older step of the form still has a folder, and what is typed since is for "No folder". A look at the form of a folder in between changes nothing.
  'new-bare-older-step': {both: true, at: 'new', data: withBare(), act: async p => {
    const AT = 'No folder, on desktop', at = async what => { await calm(p); if (await inForm(p) !== AT) throw new Error(`${what} is at ${await inForm(p)}`) };
    await p.getByRole('textbox', {name: 'Message'}).click(); await p.evaluate(() => { go('settings'); $('new').click() }); await calm(p); await fills(p); await toFolder(p, AT);
    await p.goBack(); await calm(p); await p.goBack(); await at('the older step'); await goesTo(p, {computer: 'c1', apart: true, folder: undefined});
    await p.evaluate(id => { go('settings'); anew(spotAt('new', 'c1', id)) }, shop); await calm(p); if (await inForm(p) !== 'work / clients / webshop') throw new Error('the form of a folder is at ' + await inForm(p));
    await p.goBack(); await calm(p); await p.goBack(); await at('the way back from a folder'); await goesTo(p, {computer: 'c1', apart: true, folder: undefined});
  }},
  // Its computer was unlinked meanwhile: nothing goes until a person chooses.
  'new-bare-way-lost': {both: true, at: 'new', data: withBare(laptop({in: '/home/me/workmate-sessions', accounts: ['b1']})), act: async p => {
    await fills(p); await toFolder(p, 'No folder, on laptop'); await p.evaluate(() => { go('settings'); const s = structuredClone(state); s.computers.pop(); on.state(s); $('new').click() }); await calm(p);
    await waitsFor(p, 'No folder', 'This computer is not linked any more.'); await toFolder(p, 'work'); await goesTo(p, {computer: 'c1', folder: root, apart: undefined});
  }},
  'new-bare-sandbox': {on: 'window', at: 'new/c1', data: apart([], 'sandbox'), act: async p => { await says(p, 'main', 'On this computer agents only work in the sandbox', 'That is the first choice in Settings.'); await press('Open Settings')(p); await apartIs(p, {says: ['Off. Agents only work in the sandbox on this computer.'], not: ['Which accounts']}); await p.goBack(); await calm(p) }},
  'new-bare-older': {both: true, at: 'new/c2', data: withBare(laptop(undefined)), act: async p => { await fills(p); await waitsFor(p, 'No folder, on laptop', 'Update Workmate on laptop first.') }},
  // Such a folder has a say about asking too, and the form names it.
  'new-bare-around-rules': {both: true, at: 'new/c1', data: withBare(apart(['a1', 'a4'], 'ask'), homeAuto), act: p => says(p, 'main', 'It gets a new, empty folder on', 'The choice in Settings for how agents work there counts here too, and so do the rules of C:\\Users\\me, the folder around it, also where those let commands go on without a question.')},
  // A linked folder lies around the place of these sessions, and refuses the accounts that were chosen.
  'new-bare-around': {both: true, at: 'new/c1', data: withBare(homeShut), act: async p => { await fills(p); await waitsFor(p, 'No folder, on desktop', 'No account can do this now The accounts that were chosen for it may not work directly in C:\\Users\\me, and that folder lies around the place of these sessions.') }},
  'new-bare-browser': {on: 'phone', at: 'new/c1', data: withBare(d => { d.me.mayApprove = false }), act: async p => { await fills(p); await waitsFor(p, 'No folder, on desktop', 'On a computer that runs agents, a session without a folder only goes from the Workmate window.') }},
  // The switch goes on and off while the form is open, and the computer goes away and comes back: the form stays, with what was typed and added.
  'new-bare-follows': {both: true, at: 'new/c1', data: withBare(apart([])), act: async p => {
    const here = p.viewportSize().width > 700, OFF = here ? 'Switch it on once in Settings.' : 'on desktop itself', at = 'No folder, on desktop', turn = ids => p.evaluate(ids => { const s = structuredClone(state); s.computers[0].apart.accounts = ids; if (app) app.apart = ids; on.state(s) }, ids);
    await fills(p); const text = p.getByRole('textbox', {name: 'Message'}); await text.focus(); await text.evaluate(e => e.setSelectionRange(4, 6)); await waitsFor(p, at, OFF); await text.focus(); await text.evaluate(e => e.setSelectionRange(4, 6)); await turn(['a1']);
    if (await p.evaluate(() => [document.activeElement.tagName, document.activeElement.selectionStart, document.activeElement.selectionEnd].join()) !== 'TEXTAREA,4,6') throw new Error('the place in the text is lost');
    await goesTo(p, {computer: 'c1', apart: true, text: 'Look at the cart'}); await blurs(p); await turn([]); await waitsFor(p, at, OFF); await turn(['a1']); await goesTo(p, {apart: true}); await text.focus(); await turn([]); await waitsFor(p, at, OFF); await turn(['a1']);
    await leaves(p, 'c1'); await waitsFor(p, at, 'desktop is not reachable, last seen 10:20. A session can begin when it is back.'); await returns(p, 'c1'); await goesTo(p, {computer: 'c1', apart: true}); await blurs(p); await leaves(p, 'c1'); await waitsFor(p, at, 'desktop is not reachable');
  }},
  'new-bare-while-sending': {at: 'new/c1', data: withBare(), act: async p => {
    await fills(p); await p.evaluate(() => { window.slow = true }); await begin(p).click(); await p.waitForFunction(() => window.arrives); await blurs(p);
    await p.evaluate(() => { const real = window.fetch; window.fetch = async (url, o) => { const r = await real(url, o); return url !== '/app/status' ? r : new Response(JSON.stringify({...await r.json(), apart: []})) }; const s = structuredClone(state); s.computers[0].apart.accounts = []; app && (app.apart = []); on.state(s) });
    await p.evaluate(() => { window.slow = false; arrives() }); await p.locator('#note', {hasText: 'This is not switched on yet.'}).waitFor(); if ((await outs(p)).length) throw new Error('it is sent'); await waitsFor(p, 'No folder, on desktop', 'This is not switched on yet');
  }},
  'new-bare-gone': {at: 'new/gone', data: withBare(), act: async p => { await fills(p); await waitsFor(p, 'No folder, on unlinked computer', 'This computer is not linked any more.'); await toFolder(p, 'No folder, on desktop'); await goesTo(p, {computer: 'c1', apart: true}) }},
  // Nothing linked: the page says how to begin, and that it also goes without a folder. Once that is on, the form is there at once.
  'new-bare-nothing-linked': {both: true, at: 'new', data: d => { apart([])(d); oneComputer(d); bareOnly(d) }, act: async p => { await says(p, 'main', 'There is no work folder yet.'); await press('Start without a folder')(p); await goes(p, 'new/c1', 'the button'); await says(p, 'main', 'This is not switched on yet'); await p.goBack(); await calm(p) }},
  'new-bare-nothing-linked-on': {at: 'new', data: d => { apart(['a1'])(d); oneComputer(d); bareOnly(d) }, act: async p => { await fills(p); if (await inForm(p) !== 'No folder') throw new Error('it is not without a folder'); await goesTo(p, {computer: 'c1', apart: true}) }},
  'new-bare-long': {both: true, at: 'new/c1', data: withBare(d => { d.state.computers[0].name = 'the-computer-in-the-study-under-the-stairs-with-the-large-screen' })},
  // The page of a new coordinator can choose a computer too.
  'coordinator-away-chosen': {both: true, at: coordinatorAt(shop), data: twice, act: async p => {
    const why = AWAY.replace('session', 'coordinator'); await fills(p); await p.getByLabel('Computer', {exact: true}).selectOption('c2'); await blurs(p); await leaves(p, 'c2'); await waitsFor(p, 'laptop', why, {label: 'Computer'});
    await returns(p, 'c2'); await goesTo(p, {computer: 'c2', folder: shop, role: 'coordinator'}); await p.getByRole('textbox', {name: 'Message'}).focus(); await leaves(p, 'c2'); await waitsFor(p, 'laptop', why, {label: 'Computer'});
    await p.getByLabel('Computer', {exact: true}).selectOption('c1'); await goesTo(p, {computer: 'c1', folder: shop});
    await returns(p, 'c2'); await drawn(p); await p.getByLabel('Computer', {exact: true}).selectOption('c2'); await leaves(p, 'c2'); await waitsFor(p, 'laptop', why, {label: 'Computer'});
  }},
  // Shared files and own rules go to the folder that was chosen, also after the page was drawn again.
  'files-away': {both: true, at: 'settings', data: twice, act: async p => {
    await catches(p); const where = p.getByLabel('Folder for the file'), share = () => p.getByLabel('File to share').setInputFiles({name: 'list.txt', mimeType: 'text/plain', buffer: Buffer.from('x')}), is = async want => { const now = await inForm(p, 'Folder for the file'); if (now !== want) throw new Error(`the file goes to ${now}, not to ${want}`) };
    await where.selectOption({label: 'webshop · laptop'}); await drawn(p); await is('webshop · laptop'); await share(); await p.waitForFunction(() => outs.length === 1); sentAs((await outs(p))[0], {computer: 'c2', folder: shop});
    await blurs(p); await leaves(p, 'c2'); await is('webshop · laptop'); await says(p, 'main', 'laptop is not reachable, last seen 10:20. A file can be shared when it is back.'); await share(); await calm(p); if ((await outs(p)).length !== 1) throw new Error('it is shared anyway');
    await p.locator('#note').evaluate(e => { e.hidden = true }); await where.evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'folder-rules-chosen': {at: 'settings', on: 'window', width: 1200, act: async p => {
    await catches(p); const which = p.locator('.it.add', {hasText: 'Own rules for a folder'}); await p.locator('#list .fo', {hasText: 'school'}).waitFor(); await drawn(p); await which.locator('select').selectOption(root + '\\school'); await drawn(p); await which.getByRole('button', {name: 'Give own rules'}).click();
    await p.waitForFunction(() => outs.length === 1); sentAs((await outs(p))[0], {folder: root + '\\school', what: 'link', to: 'yes'});
  }},
  'new-place-usual': {at: newIn(shop), act: spot('direct', ['Only for this session.'], USUAL)},
  'new-place-sandbox': {at: newIn(shop), act: spot('sandbox', [], USUAL, async p => { await ticks(p); await drawn(p) })},
  'new-place-other-folder': {at: newIn(shop), act: spot('direct', [], USUAL, async p => {
    const to = label => p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label});
    await ticks(p); await to('work'); await spot('none', [NONE])(p); await drawn(p); await spot('none', [NONE])(p); await to('work / clients / webshop');
  })},
  'new-place-remembered': {at: newIn(shop), act: spot('direct', [], USUAL, old)},
  'new-place-rule': {at: newIn(notes), data: boxed(2), act: spot('none', [NONE, 'This folder has a rule of its own: only in the sandbox.', 'take another folder'])},
  'new-place-rule-above': {at: newIn(root + '\\school'), data: boxed(0), act: spot('none', [NONE, 'The folder work has a rule of its own: only in the sandbox.'])},
  'new-place-rule-open': {at: newIn(root + '\\school'), on: 'window', data: boxed(0), act: async p => { await drawn(p); await press('Open the rules')(p); await p.locator('.pg h1', {hasText: 'Rules'}).waitFor(); if (await p.evaluate(() => location.hash) !== '#' + at(root)) throw new Error('another folder') }},
  'new-place-rule-once': {at: newIn(notes), data: boxed(2), pick: {model: 'own-model', effort: ''}, act: spot('sandbox', [], [], async p => { await press('Use the sandbox this time')(p) })},
  'new-place-only-sandbox': {at: newIn(shop), data: chooses('sandbox', true), act: spot('none', [NONE, 'computer agents only work in the sandbox. That is chosen in Settings'], ['rule of its own'])},
  'new-place-only-sandbox-rule': {at: newIn(shop), on: 'window', data: d => { chooses('sandbox', true)(d); all(d)[1].set = {'': ['place', 'sandbox', 'direct']} }, act: async p => { await spot('none', [NONE], ['rule of its own'])(p); await drawn(p); await press('Open Settings')(p); await p.getByText('Only in the sandbox', {exact: true}).waitFor() }},
  'new-place-start-sandbox': {at: newIn(deep), data: starts({...own, place: 'sandbox', seat: seat('personal')}), act: spot('sandbox', ['New sessions in this folder begin in the sandbox. You chose that in the settings of work/clients/webshop.'])},
  'new-place-start-sandbox-off': {at: newIn(shop), data: starts({...own, place: 'sandbox'}), act: spot('direct', [], ['begin in the sandbox'], ticks)},
  'new-place-start-gone': {at: newIn(shop), data: d => { starts({...own, place: 'sandbox'})(d); unboxed(1)(d) }, act: async p => { await spot('none', ['The sandbox is not allowed here.', 'New sessions in this folder begin in the sandbox.', 'not in the sandbox'])(p); await press('Work directly this time')(p); await spot('direct')(p) }},
  'new-place-no-sandbox': {at: newIn(shop), data: unboxed(1), act: spot('direct', ['Not here: this folder has a rule of its own.'])},
  'new-place-no-sign-in': {at: newIn(shop), data: change('a1', {sandbox: false}), act: spot('sandbox', ['This account still has to sign in for the sandbox'], [], ticks)},
  // What was chosen when Start was pressed is what starts, and a failure leaves no Start without a place.
  'new-place-while-sending': {at: newIn(shop), act: async p => {
    await ticks(p); await p.getByLabel('Kind of session').selectOption('manager');
    sentAs(await midway(p, async () => { await toFolder(p, 'work / private / notes'); await p.getByLabel('Kind of session').selectOption('') }), {folder: shop, place: 'sandbox', role: 'manager', model: 'm1'});
  }},
  'new-redrawn-while-sending': {at: newIn(shop), act: async p => {
    sentAs(await midway(p, () => drawn(p)), {folder: shop, place: 'direct'});
    if (!await begin(p).isEnabled()) throw new Error('Start stays off after a no');
  }},
  'coordinator-redrawn-while-sending': {at: coordinatorAt(shop), act: async p => {
    sentAs(await midway(p, () => drawn(p)), {folder: shop, role: 'coordinator'});
    if (!await begin(p).isEnabled()) throw new Error('Send stays off after a no');
  }},
  'new-place-gone-while-sending': {at: newIn(shop), act: async p => {
    sentAs(await midway(p, () => toFolder(p, 'work')), {folder: shop, place: 'direct'});
    if (await placeOf(p) !== 'none') throw new Error('Start is on without a place');
  }},
  'new-again-in-another-folder': {at: newIn(shop), on: 'window', width: 1200, act: async p => {
    const now = () => p.getByRole('combobox', {name: 'Folder', exact: true}).evaluate(e => e.selectedOptions[0].textContent);
    await folder('webshop')(p); await toFolder(p, 'work / private / notes'); await box(p).click();
    await p.getByRole('button', {name: 'New session in webshop'}).click();
    if (await now() !== 'work / clients / webshop' || await placeOf(p) !== 'direct') throw new Error(`it stays in ${await now()}, ${await placeOf(p)}`);
  }},
  'coordinator-place-while-sending': {at: coordinatorAt(shop), data: d => { const [c] = d.state.computers; d.state.computers.push({...c, id: 'c3', name: 'attic', rights: clone(c.rights)}) }, act: async p => {
    await ticks(p); sentAs(await midway(p, () => p.getByRole('combobox', {name: 'Computer'}).selectOption('c3')), {computer: 'c1', place: 'sandbox'});
  }},
  // Only the window of that computer knows whether the sandbox is there.
  'new-place-never-made': {at: newIn(shop), data: sandboxed({made: false}), act: async p => { await spot('direct', [], ['have to be made'])(p); await ticks(p); if (await p.getByText('The sandbox may still have to be made.').count() !== +await p.evaluate(() => APP)) throw new Error('whether it has to be made') }},
  'new-place-no-docker': {at: newIn(shop), on: 'window', data: sandboxed({made: true, noDocker: true, problem: 'the sandbox needs Docker, which does not answer on this computer'}), act: spot('sandbox', ['Docker did not answer the last time'], ['have to be made'], ticks)},
  'new-place-making': {at: newIn(shop), on: 'window', data: sandboxed({made: false, busy: true}), act: spot('sandbox', ['The sandbox is being made.'], ['have to be made'], ticks)},
  'new-place-not-made': {at: newIn(shop), on: 'window', data: sandboxed({made: false, problem: 'the sandbox could not be built: no space left'}), act: spot('sandbox', ['could not be made the last time'], ['Docker'], ticks)},
  // It was made since this window asked for the last time.
  'new-place-made-since': {at: newIn(shop), on: 'window', data: sandboxed({made: true}), act: async p => { await p.evaluate(() => { app.sandbox = {made: false, signing: {}}; go('settings') }); await p.evaluate(at => go(at), newIn(shop)); await spot('sandbox', [], ['have to be made'], ticks)(p) }},
  // The account that a person set for new sessions.
  'new-seat': {at: newIn(shop), both: true, data: set(seat('agents')), act: async p => {
    await modelNow(p, 'Opus 5.6 · medium · agents');
    const q = await posts(p, '/api/sessions', async () => { await p.getByRole('textbox', {name: 'Message'}).fill('go'); await begin(p).click() }, true);
    if (q.account !== 'a2') throw new Error('sent: ' + q.account);
    await p.locator('#note', {hasText: 'not now'}).waitFor(); await p.getByRole('textbox', {name: 'Message'}).fill(''); await p.locator('#note').evaluate(e => { e.hidden = true });
  }},
  'new-seat-folder': {at: newIn(shop), data: set(seat('personal'), {work: {}, 'work/clients/webshop': seat('agents')}), act: async p => {
    const to = label => p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label});
    await modelNow(p, 'agents'); await to('work / private / notes'); await modelNow(p, 'Choose a model'); await to('work / clients / webshop'); await modelNow(p, 'agents');
    // It did not sign in for the sandbox, so there it is Automatic, and back again.
    await ticks(p); await modelNow(p, 'automatic'); await p.getByText('agents did not sign in for the sandbox, so it is Automatic.').waitFor(); await ticks(p); await modelNow(p, 'agents'); await ticks(p);
  }},
  'new-seat-asks': {at: newIn(shop), data: set(seat('agents'), {}, d => { for (const l of [d.app.folders, d.state.computers[0].rights]) l[1].who.a2.use = 'ask' }), act: async p => { await modelNow(p, 'automatic'); await p.getByText('agents asks first here, so it is Automatic.').waitFor() }},
  'new-seat-used-up': {at: newIn(shop), both: true, data: set(seat('agents'), {}, change('a2', {limits: limits(0, 100)})), act: async p => { await modelNow(p, 'agents'); await p.getByText('It stays the chosen one, so new work stops at that limit.').waitFor() }},
  // Each model goes to the account that is set for it: this one may not use the third.
  'new-seat-other-model': {at: newIn(shop), data: set(seat('agents')), act: async p => {
    await modelNow(p, 'agents'); await press(/ ▾$/)(p); await p.getByRole('dialog').getByRole('button', {name: 'Haiku 5.5'}).click(); await modelNow(p, 'Haiku 5.5 · automatic');
    await press(/ ▾$/)(p); const d = p.getByRole('dialog'); await d.locator('summary', {hasText: 'Sonnet 5.6'}).click(); await d.getByRole('button', {name: 'low', exact: true}).filter({visible: true}).click(); await modelNow(p, 'Sonnet 5.6 · low · agents');
  }},
  'new-seat-other-provider': {at: newIn(shop), data: set(seat('agents', 'openai'), {}, second, d => { d.state.computers[0].rights = clone(d.state.computers[0].rights); d.state.computers[0].rights[1].who.a5 = rule('yes', 'yes', 'yes', 'yes') }), act: async p => {
    await modelNow(p, 'Opus 5.6 · medium · automatic'); await press(/ ▾$/)(p); const d = p.getByRole('dialog'); await d.locator('summary', {hasText: 'ChatGPT'}).first().click(); await d.locator('summary', {hasText: 'GPT-A'}).click();
    await d.locator('details:has(> summary:has-text("GPT-A"))').last().getByRole('button', {name: 'low', exact: true}).click(); await modelNow(p, 'GPT-A · low · agents');
  }},
  // Another account counts for one session: the next begins with what is set.
  'new-seat-after-another': {at: newIn(shop), data: set(seat('agents')), act: async p => {
    await press(/ ▾$/)(p); const d = p.getByRole('dialog'); await d.getByRole('button', {name: /^personal/}).click(); await d.getByRole('button', {name: 'Close'}).click(); await modelNow(p, 'personal');
    const q = await posts(p, '/api/sessions', async () => { await p.getByRole('textbox', {name: 'Message'}).fill('go'); await begin(p).click() });
    if (q.account !== 'a1') throw new Error('sent: ' + q.account);
    await p.waitForTimeout(100); await p.evaluate(() => { document.activeElement.blur(); location.hash = '#settings' }); await p.getByRole('heading', {name: 'Linked devices'}).waitFor();
    await p.evaluate(at => { location.hash = '#' + at }, newIn(shop)); await begin(p).waitFor(); await modelNow(p, 'agents');
    if (await p.evaluate(() => Object.keys(localStorage).some(k => k.startsWith('seat/')) || 'account' in JSON.parse(localStorage.getItem('pick')))) throw new Error('the page keeps the account');
  }},
  // News draws the page again, and what the person picked stays: for this page, and not for the next one.
  'new-seat-redrawn': {at: newIn(shop), data: set(seat('agents')), act: async p => {
    await picks(p, 'personal'); await drawn(p); await modelNow(p, 'Opus 5.6 · medium · personal'); await ticks(p); await drawn(p); await modelNow(p, 'personal'); await ticks(p);
    const to = label => p.getByRole('combobox', {name: 'Folder', exact: true}).selectOption({label}); await to('work / private / notes'); await drawn(p); await to('work / clients / webshop'); await drawn(p); await modelNow(p, 'personal');
    await p.evaluate(() => go('settings')); await p.getByRole('heading', {name: 'Linked devices'}).waitFor(); await p.evaluate(at => go(at), newIn(shop)); await begin(p).waitFor(); await modelNow(p, 'agents');
    await picks(p, 'personal'); await drawn(p); await modelNow(p, 'personal');
  }},
  'coordinator-seat-redrawn': {at: coordinatorAt(shop), data: set(seat('agents')), act: async p => { await picks(p, 'personal'); await drawn(p); await modelNow(p, 'personal'); await ticks(p); await drawn(p); await modelNow(p, 'personal') }},
  'coordinator-seat': {at: coordinatorAt(shop), data: set(seat('agents'), {}, change('a2', {limits: limits(0, 100)})), act: async p => { await modelNow(p, 'Opus 5.6 · medium · agents'); await p.getByText('It stays the chosen one').waitFor() }},
  'new-place-vpn': {at: newIn(shop), data: vpn, act: spot('direct', [VPNNOT], [VPNIN])},
  'new-place-vpn-sandbox': {at: newIn(shop), data: vpn, act: spot('sandbox', [VPNIN], [VPNNOT], ticks)},
  'new-place-vpn-off': {at: newIn(shop), data: d => { vpn(d); all(d)[1].noVpn = true }, act: async p => { await spot('direct', [], ['VPN'])(p); await ticks(p); if (await p.getByText(VPNIN).count()) throw new Error('it says so of a folder without it') }},
  'new-place-older-app': {at: newIn(shop), data: d => { d.state.computers[0].rights = null; d.app.folders = [] }, on: 'phone', act: async p => { if (!await begin(p).isEnabled() || await box(p).isVisible()) throw new Error('an older app cannot start') }},
  'coordinator-place-usual': {at: coordinatorAt(shop), act: spot('direct', [], USUAL)},
  'coordinator-place-sandbox': {at: coordinatorAt(shop), act: spot('sandbox', [], ['begin in the sandbox'], async p => { await ticks(p); await drawn(p) })},
  'coordinator-place-other-computer': {at: coordinatorAt(shop), data: d => { const [c] = d.state.computers; d.state.computers.push({...c, id: 'c3', name: 'attic', rights: clone(c.rights)}) }, act: spot('direct', [], USUAL, async p => { await ticks(p); await p.getByRole('combobox', {name: 'Computer'}).selectOption('c3'); await drawn(p); if (await p.getByRole('combobox', {name: 'Computer'}).inputValue() !== 'c3') throw new Error('another computer') })},
  'coordinator-place-remembered': {at: coordinatorAt(shop), act: spot('direct', [], USUAL, old)},
  'coordinator-place-rule': {at: coordinatorAt(notes), data: boxed(2), act: spot('none', [NONE, 'This folder has a rule of its own'])},
  'folder': {at: at(shop), data: starts(own)},
  'folder-seat': {at: at(shop), both: true, data: set(seat('personal'), {'work/clients/webshop': seat('agents')}), act: seatIn('Account', 'agents', [], ['so it is Automatic'])},
  'folder-seat-follows': {at: at(shop), data: set(seat('agents')), act: async p => {
    await seatIn('Account', /window/.test(await p.evaluate(() => APP ? 'window' : '')) ? 'As on this computer: agents' : 'As on desktop: agents')(p);
    const list = p.getByLabel('Account', {exact: true}), q = await posts(p, '/api/starts', () => list.selectOption({label: 'personal'}));
    if (JSON.stringify(q) !== '{"folder":"work/clients/webshop","start":{"seat":{"kind":"claude","name":"personal"}}}') throw new Error('sent: ' + JSON.stringify(q));
    await seatIn('Account', 'personal')(p);
    const r = await posts(p, '/api/starts', () => list.selectOption('up')); if (r.start !== null) throw new Error('sent: ' + JSON.stringify(r));
    await seatIn('Account', 'As on ' + (await p.evaluate(() => APP) ? 'this computer' : 'desktop') + ': agents')(p);
  }},
  'folder-seat-around': {at: at(deep), data: set({}, {'work/clients/webshop': seat('agents')}), act: seatIn('Account', 'As in webshop: agents')},
  'folder-seat-automatic': {at: at(shop), data: set(seat('agents'), {'work/clients/webshop': {}}), act: seatIn('Account', 'Automatic', [], ['so it is Automatic'])},
  'folder-seat-may-not': {at: at(notes), data: set({}, {'work/private/notes': seat('agents')}), act: seatIn('Account', 'agents', ['agents may not work here, so it is Automatic.'])},
  'folder-seat-used-up': {at: at(shop), data: set(seat('agents'), {}, change('a2', {limits: limits(0, 100)})), act: async p => { await p.getByText('agents has used up its limit until').waitFor(); await p.getByLabel('Account', {exact: true}).evaluate(e => e.scrollIntoView({block: 'center'})) }},
  // Of another provider than the model, it does nothing here and nothing is wrong with it.
  'folder-seat-other-provider': {at: at(shop), on: 'window', data: set(seat('agents', 'openai'), {}, second), act: seatIn('Account', 'As on this computer: agents', [], ['so it is Automatic'])},
  'folder-seat-only-sandbox': {at: at(shop), on: 'window', data: set(seat('agents'), {}, boxed(1)), act: seatIn('Account', 'As on this computer: agents', ['agents did not sign in for the sandbox, so it is Automatic.'])},
  // An account of its own takes along the rest of what the folder around it chose, and without one that goes again.
  'folder-seat-own-start': {at: at(shop), on: 'window', data: d => { set(seat('agents'))(d); d.state.starts = {'work/clients': own} }, act: async p => {
    await seatIn('Account', 'As in clients: agents', ['the rest of what clients chose is copied to this folder'])(p);
    const q = await posts(p, '/api/starts', () => p.getByLabel('Account', {exact: true}).selectOption({label: 'personal'}));
    if (q.start.model !== 'm2' || q.start.seat.name !== 'personal') throw new Error('sent: ' + JSON.stringify(q));
    await seatIn('Account', 'personal', [], ['is copied to this folder'])(p);
    const back = await posts(p, '/api/starts', () => p.getByLabel('Account', {exact: true}).selectOption('up'));
    if (back.start !== null) throw new Error('sent: ' + JSON.stringify(back));
    await seatIn('Account', 'As in clients: agents')(p);
  }},
  'folder-seat-one': {at: at(shop), data: d => { for (const o of [d.app, ...d.state.computers]) o.accounts = o.accounts.filter(a => a.id !== 'a2') }, act: noSeat('Account')},
  'folder-rules': {at: at(shop), data: starts(own), act: p => p.getByRole('heading', {name: 'Rules'}).evaluate(e => e.scrollIntoView())},
  'folder-notes': {at: at(shop), data: d => { starts(own)(d); d.state.notes[2].folder = 'work/clients/webshop' }, act: to('See all')},
  // What a folder is linked to at GitHub: each row of the table in the plan.
  'folder-github': {both: true, at: at(shop), data: d => { for (const l of lists(d)) l[1] = {...l[1], repos: [...l[1].repos, 'example/florist']}; heldBack('florist')(d) }, act: toGitHub},
  'folder-github-none': {both: true, at: at(notes), act: hub(['Not linked to GitHub', 'The work is only on '])},
  'folder-github-empty': {at: at(notes), data: about({git: false, empty: true}), on: 'window', act: async p => { await hub(['With git each gets a copy'])(p); await asked([], [['Begin with git here', '/app/folder/git ' + JSON.stringify({path: notes})]])(p); await toGitHub(p) }},
  'folder-github-no-remote': {at: at(notes), data: about({git: true}), act: async p => { await hub(['Not linked to GitHub', 'The work is only on '], ['Unlink', 'Link again'])(p) }},
  'folder-github-itself': {both: true, at: at(notes), data: about(itself), act: hub([LONG, 'Sessions can push and make pull requests'], ['Link again', 'Link a repository'])},
  'folder-github-elsewhere': {at: at(notes), data: about({git: true, elsewhere: 'https://git.example.com/a-team-with-a-long-name/a-repository-with-a-name-that-is-really-too-long'}), act: hub(['Linked, but not to GitHub.'], ['Open on GitHub'])},
  'folder-github-unseen': {both: true, at: at(notes), data: about({git: true, problem: UNSEEN}), act: async p => { await hub(['Not known where it is linked to', 'git cannot read it'], ['Link a repository', 'Create on GitHub', 'Link again'])(p); await stepOf('Unlink', ['Unlink notes?', 'git cannot read it'])(p); await toGitHub(p) }},
  'folder-github-unseen-unlinked': {at: at(notes), data: d => { about({git: true, problem: UNSEEN})(d); shut(2)(d) }, act: hub(['Nothing can be pushed from here', 'git cannot read it'], ['Unlink'])},
  'folder-github-elsewhere-unlinked': {at: at(notes), data: d => { about({git: true, elsewhere: 'git.example.com:example/web'})(d); shut(2)(d) }, act: hub(['Not linked to GitHub', 'Was linked to git.example.com:example/web.'])},
  'folder-github-unlinked': {both: true, at: at(notes), data: d => { about(itself)(d); shut(2)(d) }, act: async p => { await hub(['Nothing can be pushed from here, also not by an earlier yes.', 'Was linked to ' + LONG], ['Unlink'])(p); await stoppedOpen(p) }},
  'folder-github-again': {at: at(notes), on: 'window', data: d => { about(itself)(d); shut(2)(d) }, act: async p => { await hub(['Was linked to'])(p); await asked([], [['Link again', '/app/folder/change ' + JSON.stringify({folder: notes, account: '', what: 'local', to: 'no'})]])(p); await toGitHub(p) }},
  'folder-github-all-unlinked': {at: at(shop), data: shut(1), act: hub(['Not linked to GitHub', 'Was linked to example/webshop, '], ['Link a repository'])},
  'folder-github-unlinked-empty': {at: at(notes), data: d => { about({git: false, empty: true})(d); shut(2)(d) }, act: hub(['Not linked to GitHub'], ['Link again'])},
  'folder-github-unlinked-holds': {at: at(notes), on: 'window', data: d => { about({git: false, holds: true})(d); shut(2)(d) }, act: async p => { await hub(['Not linked to GitHub'], ['Link a repository'])(p); await p.getByRole('button', {name: 'Link again'}).waitFor() }},
  'folder-github-unlinked-above': {at: at(root + '\\school'), data: shut(0), act: hub(['Not linked to GitHub', 'This comes from work.'])},
  'folder-github-holds': {at: at(root), data: about({git: false, holds: true}), act: hub(['each say on their own page'])},
  'folder-github-from-above': {both: true, at: at(deep), act: hub(['Linked in webshop. Sessions here get those too.'], ['Link again'])},
  'folder-github-part': {at: at(deep), data: about({git: false, in: true, top: shop + '\\webshop', repos: ['example/webshop']}), act: hub(['example/webshop', 'This folder is a part of webshop, which is linked.'], ['Link a repository'])},
  'folder-github-part-none': {at: at(deep), data: about({git: false, in: true, top: shop + '\\book'}), act: hub(['Not linked to GitHub', 'a part of the repository book.'], ['Link a repository', 'Unlink only this folder'])},
  'folder-github-looking': {at: at(root + '\\school'), data: about('wait'), act: hub(['Looking…'])},
  'folder-github-no-sign-in': {at: at(notes), on: 'window', data: d => { d.app.github = false }, act: async p => { await hub(['gh auth login'])(p); if (await p.getByRole('button', {name: 'Link a repository'}).isEnabled()) throw new Error('it can link without a sign-in'); await press('Look again')(p); await toGitHub(p) }},
  'folder-github-older-app': {at: at(notes), on: 'phone', data: about('old'), act: hub(['desktop does not tell whether the folder is one itself.', 'You link one in the Workmate window on desktop.'])},
  'folder-github-may-not': {at: at(notes), on: 'phone', data: d => { d.me.mayApprove = false; about(itself)(d) }, act: hub([LONG, 'You unlink it in the Workmate window'], ['Unlink', 'Open on GitHub'].slice(0, 1))},
  'folder-github-choose': {at: at(root + '\\school'), on: 'window', act: async p => { await press('Link a repository')(p); await p.locator('.repos input').waitFor(); await toGitHub(p) }},
  'folder-github-choose-held': {at: at(shop), on: 'window', both: true, data: heldBack('notes'), act: async p => {
    await press('Link a repository')(p); const said = p.getByText('This links that again too.'); await said.waitFor();
    if (await said.count() !== 1) throw new Error('it says so of another one too');
    await p.getByLabel('Repository', {exact: true}).fill('somebody/notes'); await p.locator('.repo', {hasText: 'not in your list'}).getByText('This links that again too.').waitFor(); await toGitHub(p);
  }},
  'folder-github-choose-unlinked': {at: at(notes), on: 'window', data: shut(2), act: async p => { await press('Link a repository')(p); await p.getByText('The folder itself is linked again too').waitFor(); await toGitHub(p) }},
  // Linking a folder that has git.
  'folder-link-git': {at: at(notes), on: 'window', both: true, data: about({git: true}), act: async p => { await press('Link a repository')(p); await p.getByText('No file and no branch here changes').waitFor(); await toGitHub(p) }},
  'folder-link-other': {at: at(notes), on: 'window', both: true, data: d => { about({git: true})(d); d.fit = 'other' }, act: async p => { await press('Link a repository')(p); await press('Link example/webshop')(p); await p.getByText('example/webshop holds other work').waitFor(); await toGitHub(p) }},
  'folder-link-empty': {at: at(notes), on: 'window', data: wants(branch, {fit: 'empty'}), act: async p => { await press('Link a repository')(p); await press('Link example/webshop')(p); await ghStep(p).getByText('Goes there: branch main').waitFor(); await toGitHub(p) }},
  'folder-link-empty-sent': {at: at(notes), on: 'window', data: wants({...branch, public: true}, {fit: 'empty'}), act: async p => { await press('Link a repository')(p); await press('Link example/webshop')(p); await ghStep(p).getByText('Everybody on the internet can see it').waitFor(); await went(p, 'Send', {path: notes, mark: 'branch main 1', take: [], anyway: false, into: 'example/webshop', public: true}); await p.getByText('It goes on.').waitFor(); await toGitHub(p) }},
  'folder-link-done': {at: at(notes), on: 'window', data: d => { about(itself)(d); shut(2)(d); d.fit = 'linked' }, act: async p => { await press('Link another')(p); await press('Link example/webshop')(p); await p.locator('.repos').waitFor({state: 'detached'}); await toGitHub(p) }},
  'folder-link-offline': {at: at(notes), on: 'window', data: about({git: true}), act: async p => { await press('Link a repository')(p); await press('Link example/webshop')(p); await p.locator('#note').getByText('Nothing changed').waitFor(); await toGitHub(p) }},
  'folder-link-ways': {at: at(notes), on: 'window', both: true, data: d => { about(itself)(d); shut(2)(d) }, act: async p => { await hub(['Was linked to'])(p); for (const name of ['Link again', 'Link another', 'Create on GitHub']) await p.getByRole('button', {name, exact: true}).waitFor() }},
  // Creating: what goes, what stays, and who can see it.
  'folder-create': {at: at(notes), on: 'window', both: true, width: 1100, height: 1500, data: wants(plenty), act: creates(['Goes there: 250 files, 96.4 MB, as one commit.', 'Only you and who you invite can see it.'])},
  'folder-create-narrow': {at: at(notes), on: 'window', both: true, width: 390, height: 1900, data: wants(plenty), act: creates(['Goes there: 250 files'])},
  'folder-create-choose': {at: at(notes), on: 'window', height: 1500, width: 1000, data: wants(plenty), act: creates(['Goes there: 250 files'], async p => {
    await ghStep(p).getByLabel('src/', {exact: false}).first().uncheck(); await ghStep(p).getByText('src/deploy/server.pem').waitFor({state: 'hidden'}); await ghStep(p).getByRole('checkbox', {name: /^\.env/}).check();
    await ghStep(p).getByLabel('Name', {exact: true}).fill('My recipes'); await ghStep(p).getByText('Will be github.com/example/My-recipes.').waitFor();
    await went(p, 'Create and send', {path: notes, mark: 'files 1', take: ['.env', '.gitignore', plenty.things[2].name, 'photos'], anyway: false, owner: 'example', name: 'My-recipes', public: false}); await p.getByText('Commit on this computer').waitFor();
  })},
  'folder-create-git': {at: at(notes), on: 'window', both: true, height: 1000, width: 1000, data: wants(keyed), act: creates(['57 commits', 'Other branches', 'looks like a sign-in or a key'], async p => { if (await ghStep(p).getByRole('button', {name: 'Create and send'}).isEnabled()) throw new Error('a key goes without a yes') })},
  'folder-create-git-narrow': {at: at(notes), on: 'window', width: 390, height: 1400, data: wants(keyed), act: creates(['57 commits'], async p => { await ghStep(p).getByLabel('Send it anyway').check(); if (!await ghStep(p).getByRole('button', {name: 'Create and send'}).isEnabled()) throw new Error('it cannot be sent') })},
  // A folder that was open for one repository, and is not any more, says why.
  'folder-closed-again': {at: at(notes), both: true, data: d => { d.folder = {git: true, repos: ['example/notes']}; local(d); for (const l of new Set([d.app.folders, d.state.computers[0].rights])) l[2].onlyFor = 'example/notes' }, act: async (p, on) => { await toGitHub(p); await says(p, '.pg', 'Was linked to example/notes.', 'This folder was linked to example/notes only, because the one around it is not linked to GitHub. It is closed again'); if (await p.getByRole('button', {name: 'Link again'}).count() !== (on === 'phone' ? 0 : 1)) throw new Error('the way to link it again is wrong') }},
  'folder-create-public': {at: at(notes), on: 'window', both: true, data: wants(empties), act: creates(['begins empty too'], async p => { await ghStep(p).getByRole('button', {name: 'Public'}).click(); await ghStep(p).getByText('with the name and email address in the commits').waitFor() })},
  'folder-create-owner': {at: at(notes), on: 'window', data: wants(branch), act: creates(['57 commits'], async p => { await ghStep(p).getByLabel('Owner', {exact: true}).selectOption(''); if (await ghStep(p).getByRole('button', {name: 'Create and send'}).isEnabled()) throw new Error('it needs an owner'); await ghStep(p).getByLabel('Name of the owner').fill('studio'); await ghStep(p).getByText('Will be github.com/studio/notes.').waitFor() })},
  'folder-create-organisation': {at: at(notes), on: 'window', width: 390, data: wants(branch), act: creates(['57 commits'], async p => { await ghStep(p).getByLabel('Owner', {exact: true}).selectOption(owners[1].name); await ghStep(p).getByText('Only who the organisation lets in').waitFor() })},
  'folder-create-looking': {at: at(notes), on: 'window', data: wants('wait'), act: creates(['Looking what would go…'])},
  'folder-create-offline': {at: at(notes), on: 'window', data: wants('GitHub cannot be reached now. Nothing changed.'), act: creates(['GitHub cannot be reached now.'])},
  'folder-create-cannot': {at: at(notes), on: 'window', data: wants({git: true, problem: 'GitHub takes no file above 100 MB, and this is in a commit here: photos/a-film-with-a-name-that-is-really-too-long.mp4. It counts also if it was deleted later.', owners}), act: creates(['It counts also if it was deleted later.'], async p => { if (await ghStep(p).getByRole('button', {name: 'Create and send'}).count()) throw new Error('it can be sent') })},
  'folder-create-exists': {at: at(notes), on: 'window', data: wants(branch, {refuses: [400, 'example/notes exists already, and there is work in it. Choose another name, or link it.']}), act: creates(['57 commits'], async p => { await ghStep(p).getByRole('button', {name: 'Create and send'}).click(); await ghStep(p).getByText('Choose another name').waitFor() })},
  'folder-create-changed': {at: at(notes), on: 'window', data: wants(branch, {refuses: [409, 'something changed here since this was shown, so nothing is sent. Look at it again']}), act: creates(['57 commits'], async p => { await ghStep(p).getByRole('button', {name: 'Create and send'}).click(); await ghStep(p).getByText('Something changed here').waitFor() })},
  'folder-create-no-sign-in': {at: at(notes), on: 'window', data: d => { d.app.github = false }, act: async p => { await hub(['gh auth login'])(p); if (await p.getByRole('button', {name: 'Create on GitHub'}).isEnabled()) throw new Error('it can create without a sign-in') }},
  'folder-create-not-here': {at: at(root), on: 'window', data: about({git: false, holds: true}), act: hub(['make a new folder in this one'], ['Create on GitHub'])},
  // On its way, and what is left when it breaks off.
  'folder-send-commit': {at: at(notes), on: 'window', data: sendsNow('commit', {busy: true}), act: hub(['Commit on this computer', 'It goes on.'], ['Create on GitHub', 'Link a repository'])},
  'folder-send': {at: at(notes), on: 'window', both: true, data: sendsNow('send', {busy: true}), act: hub([LONG, 'Sending', 'It goes on.'], ['Send again', 'Link again'])},
  'folder-send-broke': {at: at(notes), on: 'window', both: true, data: sendsNow('send', {problem: LONG + ' is made, but the work did not get there. GitHub takes no workflow files from this sign-in. Run gh auth refresh -s workflow on this computer once, and send it again.'}), act: hub(['Not linked yet', 'gh auth refresh -s workflow'], ['Link again', 'Create on GitHub', 'Unlink'])},
  'folder-send-later': {at: at(notes), data: d => { sendsNow('send')(d); delete d.app.sends }, act: hub(['Not linked yet', 'Nothing is lost here.'], ['Link again', 'Unlink'])},
  'folder-send-again': {at: at(notes), on: 'window', data: d => { sendsNow('send')(d); delete d.app.sends; d.goes = branch }, act: async p => { await press('Send again')(p); await ghStep(p).getByText('Goes there: branch main').waitFor(); if (await p.evaluate(() => window.went)) throw new Error('it sends what nobody saw'); await toGitHub(p) }},
  'folder-send-again-seen': {at: at(notes), on: 'window', data: d => { sendsNow('send', {mark: branch.mark, problem: 'It took too long.'})(d); d.goes = branch }, act: async p => { await press('Send again')(p); await p.getByText('It goes on.').waitFor(); await toGitHub(p) }},
  // Who can see it changed since, so the person sees that first.
  'folder-send-again-public': {at: at(notes), on: 'window', data: d => { sendsNow('send', {mark: branch.mark, problem: 'It took too long.'})(d); d.goes = {...branch, public: true} }, act: async p => { await press('Send again')(p); await ghStep(p).getByText('Everybody on the internet can see it').waitFor(); if (await p.evaluate(() => window.went)) throw new Error('it went without a look'); await toGitHub(p) }},
  'folder-send-again-chosen': {at: at(notes), on: 'window', data: d => { sendsNow('send', {mark: branch.mark, public: true, problem: 'It took too long.'})(d); d.goes = {...branch, public: true} }, act: async p => { await press('Send again')(p); await p.getByText('It goes on.').waitFor(); await toGitHub(p) }},
  // Two are on their way at once, and both go wrong.
  'folder-send-two': {at: at(notes), on: 'window', data: about({git: false}), act: async p => {
    await p.evaluate(([a, b]) => {
      const real = fetch, no = {repo: 'example/one', step: 'create', problem: 'GitHub cannot be reached now.'};
      window.fetch = async (url, o) => url === '/app/status' ? new Response(JSON.stringify({...app, sends: {[a]: no, [b]: no}})) : real(url, o);
      creating = {path: b, into: '', chose: new Map, open: false, sent: true}; watchSend(a); watchSend(b);
    }, [root + '\\school', notes]);
    await p.waitForFunction(() => !creating.sent, null, {timeout: 5000});
  }},
  'folder-send-problem-shows': {at: at(notes), on: 'window', both: true, data: sendsNow('create', {problem: 'GitHub cannot be reached now. Nothing was sent.'}), act: async p => {
    await p.evaluate(path => { creating = {path, into: '', chose: new Map, open: false, sent: true}; redraw() }, notes); await hub(['GitHub cannot be reached now.'])(p);
  }},
  'folder-send-refused': {at: at(notes), on: 'window', data: sendsNow('create', {problem: 'GitHub refuses: you may not make a repository for studio. Choose another owner, or ask who manages it. Nothing was sent.'}), act: hub(['you may not make a repository for studio', 'Not linked to GitHub'])},
  // The step that unlinks: what is only here, open pull requests, and who is at work.
  'folder-unlink-looking': {at: at(notes), data: d => { about(itself)(d); d.only = 'wait' }, act: async p => { await stepOf('Unlink', ['Looking what is not on GitHub yet…'])(p); if (await sureOf(p).isEnabled()) throw new Error('it unlinks before it shows what is only here') }},
  'folder-unlink-clean': {at: at(notes), data: about(itself), act: async p => { await stepOf('Unlink', ['All of it is on GitHub'])(p); await sends(p, {folder: notes, what: 'local', to: 'yes'}) }},
  'folder-unlink-cancel': {at: at(notes), data: about(itself), act: async p => { await stepOf('Unlink', ['All of it is on GitHub'])(p); await press('Cancel')(p); await p.locator('.step.gh').waitFor({state: 'detached'}); await toGitHub(p) }},
  'folder-unlink-problem': {at: at(notes), data: d => { about(itself)(d); d.only = {problem: 'Workmate could not see whether everything in it is on GitHub'} }, act: async p => { await stepOf('Unlink', ['Workmate could not see whether'])(p); if (!await sureOf(p).isEnabled()) throw new Error('it cannot be unlinked any more') }},
  'folder-unlink-full': {both: true, at: at(notes), width: 1100, height: 950, data: unsent, act: stepOf('Unlink', ['Not on GitHub yet', 'And 47 branches more.', 'Files that are in no commit', 'Open pull requests', '#12', 'At work now', 'goes on', 'stops'])},
  'folder-unlink-one': {at: at(shop), data: d => { d.only = {branches: [{name: 'main', commits: 1}]} }, act: async p => { await stepOf('Unlink example/webshop', ['Unlink example/webshop?', 'Its folder stays', '1 commit', '#14', 'Look at the slow start page'])(p); await sends(p, {folder: shop, what: 'repo', to: 'no', repo: 'example/webshop'}) }},
  'folder-unlink-one-no-clone': {at: at(shop), data: d => { d.only = 'none' }, act: async p => { await stepOf('Unlink example/webshop', ['There is no clone of it on '])(p); if (await ghStep(p).getByText('All of it is').count()) throw new Error('it says where it is') }},
  // An older app unlinks nothing then, and says nothing of that.
  'folder-unlink-one-older-app': {at: at(shop), on: 'phone', both: true, data: about('old'), act: async p => { await stepOf('Unlink example/webshop', ['Workmate on desktop has to be updated before you can unlink one repository from here.'])(p); if (await sureOf(p).isEnabled()) throw new Error('it unlinks') }},
  'folder-unlink-one-copies': {at: at(shop), both: true, data: d => {
    d.state.sessions.push({...d.state.sessions[0], id: 's8', state: 'running', place: 'direct', folder: shop, title: 'With a copy of it'}, {...d.state.sessions[0], id: 's9', state: 'running', place: 'direct', folder: shop, title: 'Only of the other one'});
    d.only = {sessions: ['s8']};
  }, act: async p => { await stepOf('Unlink example/webshop', ['At work now', 'With a copy of it'])(p); if (await ghStep(p).getByText('Only of the other one').count()) throw new Error('it says that this one stops') }},
  'folder-unlink-elsewhere': {at: at(notes), both: true, data: about({git: true, elsewhere: 'https://git.example.com/a-team/web'}), act: async p => { await stepOf('Unlink', ['All of it is at https://git.example.com/a-team/web, as far as'])(p) }},
  'folder-unlink-elsewhere-unsent': {at: at(notes), data: d => { about({git: true, elsewhere: 'https://git.example.com/a-team/web'})(d); d.only = {branches: [{name: 'main', commits: 2}]} }, act: stepOf('Unlink', ['Not at https://git.example.com/a-team/web yet', 'If it has to be there, cancel'])},
  'folder-unlink-only-this': {at: at(deep), on: 'window', data: d => { for (const s of d.state.sessions) if (s.id === 's4') s.state = 'running' }, act: async p => { await stepOf('Unlink only this folder', ['Unlink only a-folder-with', 'This folder gets rules of its own.', 'Update the packages'])(p); await sends(p, {folder: deep, what: 'local', to: 'yes'}) }},
  'folder-unlink-inside': {both: true, at: at(notes), width: 1100, height: 950, data: inside, act: async p => { await stepOf('Unlink', ['Unlinked with it', 'drafts', 'they stay unlinked', 'Sort the drafts'])(p); if (await p.locator('.step.gh').getByText('closed-already').count()) throw new Error('it names one that is unlinked already') }},
  'folder-unlink-one-inside': {at: at(shop), data: d => { d.only = {}; for (const l of lists(d)) for (let i = 1; i < 9; i++) l.push({...l[2], path: shop + '\\webshop\\docs-' + i}) }, act: stepOf('Unlink example/webshop', ['Unlinked with it', 'docs-1', 'docs-8'])},
  'folder-unlink-lost': {at: at(notes), on: 'window', data: d => { lost()(d); about(itself)(d) }, act: async p => { await stepOf('Unlink', ['All of it is on GitHub'])(p); await sends(p, {folder: notes, what: 'local', to: 'yes'}) }},
  'folder-delete-place': {at: at(deep), act: to('Delete')},
  'folder-delete': {at: at(root + '\\school'), on: 'window', data: d => { d.contents = {files: 12, bytes: 34000} }, act: bin('What goes away')},
  'folder-delete-looking': {at: at(root + '\\school'), on: 'window', data: d => { d.contents = 'busy' }, act: bin('Looking at')},
  'folder-delete-full': {at: at(shop), on: 'window', data: d => { d.contents = lots }, act: bin('What goes away')},
  // A filter that only the folder names was not started, so the count can be too high.
  'folder-delete-skipped': {at: at(shop), on: 'window', data: d => { d.contents = {files: 214, bytes: 5.1e6, unsafe: [{path: shop, changed: 3, commits: 2, skipped: 'nbstripout'}]} }, act: bin('This folder names a program to read them (nbstripout), and Workmate does not start that.')},
  'folder-delete-skipped-long': {at: at(shop), on: 'window', width: 420, data: d => { d.contents = {...lots, unsafe: [{...lots.unsafe[0], skipped: longFilters}, ...lots.unsafe.slice(1)]} }, act: bin('This folder names a program')},
  'folder-unlink-skipped': {at: at(notes), data: d => { about(itself)(d); d.only = {files: 3, branches: [{name: 'main', commits: 2}], skipped: 'nbstripout'} }, act: stepOf('Unlink', ['Files that are in no commit', 'This folder names a program to read them (nbstripout), and Workmate does not start that.', 'As far as'])},
  'folder-unlink-skipped-long': {at: at(notes), data: d => { about(itself)(d); d.only = {files: 3, skipped: longFilters} }, act: stepOf('Unlink', ['This folder names a program'])},
  'folder-create-git-skipped': {at: at(notes), on: 'window', both: true, height: 1000, data: wants({...branch, skipped: 'nbstripout'}), act: creates(['Files that are in no commit', 'This folder names a program to read them (nbstripout), and Workmate does not start that.'])},
  'folder-create-git-skipped-long': {at: at(notes), on: 'window', width: 390, height: 1400, data: wants({...branch, skipped: longFilters}), act: creates(['This folder names a program'])},
  'folder-delete-narrow': {at: at(shop), on: 'window', width: 420, data: d => { d.contents = {...lots, busy: ['s3']} }, act: bin('What goes away')},
  'folder-delete-may-not': {at: at(shop), on: 'window', data: d => { d.contents = {why: 'this folder holds sign-ins or more than work, so Workmate does not delete it'} }, act: bin('holds sign-ins')},
  ...renaming,
  'folder-unlink': {at: at('E:\\loose\\an-old-test-folder'), on: 'window', data: d => { d.app.folders.push({...d.app.folders[2], path: 'E:\\loose\\an-old-test-folder'}); d.state.computers[0].rights = d.app.folders; d.contents = {loose: true, files: 3, bytes: 900} }, act: bin('Deleting takes away')},
  'folder-usual': {at: at(root)},
  'folder-follows': {at: at(deep), data: starts(own)},
  'folder-follows-rules': {at: at(deep), data: starts(own), act: to('See all')},
  'folder-model-gone': {at: at(notes), data: starts({...own, place: 'direct'}, 'work')},
  'folder-model-gone-usual': {at: at(root), data: starts(own, 'work')},
  'folder-models': {at: at(shop), act: press(/ ▾$/)},
  'folder-may-not': {at: at(shop), on: 'phone', data: d => { d.me.mayApprove = false; starts(own)(d) }},
  'folder-computer-off': {at: at(shop), data: d => { d.state.computers[0].online = false }},
  'folder-changed': {at: at(shop), act: async p => {
    // A choice shows at once, and the page keeps its place.
    await p.getByLabel('Kind of session').selectOption('manager'); await p.getByRole('button', {name: 'Back to usual'}).waitFor();
    if (await p.getByLabel('Kind of session').inputValue() !== 'manager') throw new Error('the choice is lost');
    if (!await p.evaluate(() => { const y = document.querySelector('.pg').scrollTop = 300; redraw(); return document.querySelector('.pg').scrollTop === y })) throw new Error('drawn again, the page lost its place');
    await p.getByRole('button', {name: 'Back to usual'}).click(); await p.getByText('Nothing is chosen yet').waitFor();
    await p.getByRole('button', {name: 'Write instructions'}).click(); await p.getByRole('textbox', {name: 'Text', exact: true}).waitFor();
    if (await p.getByLabel('For which folder').inputValue() !== 'work/clients/webshop') throw new Error('the instructions are for another folder');
    await p.getByRole('button', {name: 'Back', exact: true}).click(); await p.getByRole('heading', {name: 'Settings of webshop'}).waitFor();
  }},
  // s1 works in the folder and s4 in one inside it that follows it; s2 rests, s3
  // is in the sandbox, and s5 is in a folder with rules of its own.
  'stop-direct': {at: 'settings', data: placed, act: stopping('Directly on the computer', 'This stops 2 running sessions.')},
  'stop-sandbox': {at: 'settings', on: 'window', data: placed, act: stopping('Sandbox', 'This stops 1 running session.')},
  'stop-nobody': {at: 'settings', data: d => { placed(d); for (const s of d.state.sessions) s.state = 'idle' }, act: stopping('Directly on the computer', '')},
  'stop-elsewhere': {at: 'settings', data: d => { placed(d); Object.assign(d.state.computers[1], {online: true, folders: ['/home/me/work'], rights: [{...d.app.folders[0], path: '/home/me/work'}, {...d.app.folders[1], path: '/home/me/work/clients/webshop'}]}); Object.assign(d.state.sessions[6], {folder: '/home/me/work/clients/webshop', place: 'direct'}) }, act: stopping('Directly on the computer', 'This stops 3 running sessions, also on another computer.')},
  // The server is away, so only the app itself knows that s2 went to work.
  'stop-without-server': {at: 'settings', on: 'window', data: d => { placed(d); lost(silent, 40)(d); d.app.working = ['s1', 's2', 's4'] }, act: stopping('Directly on the computer', 'This stops 3 running sessions.')},
  'stop-own-rules': {at: 'settings', on: 'window', data: placed, act: stopping('Remove own rules', 'This stops 2 running sessions.')},
  'stop-own-rules-nobody': {at: 'settings', on: 'window', act: stopping('Remove own rules', 'Then those of the folder around it count.')},
  'stop-put-back': {at: 'settings', on: 'window', data: d => { placed(d); d.setup[0].before = [d.app.folders[0]] }, act: stopping('Put back', 'This stops 2 running sessions.', 'Changes of the setup')},
  // Sessions without a folder lose their place with the switch, the mode, or a linked folder around them. Each counts once.
  'stop-put-back-bare': {at: 'settings', on: 'window', data: withBare(d => { d.setup[0].before = d.app.folders; d.setup[0].mode = 'auto' }), act: stopping('Put back', 'This stops 2 running sessions.', 'Changes of the setup')},
  'stop-put-back-bare-one': {at: 'settings', on: 'window', data: withBare(d => { d.state.sessions.find(s => s.id === 'n2bbbbbb').account = 'a4'; Object.assign(d.setup[0], {before: d.app.folders, mode: 'auto', apart: ['a1']}) }), act: stopping('Put back', 'This stops 1 running session.', 'Changes of the setup')},
  'stop-put-back-bare-stays': {at: 'settings', on: 'window', data: withBare(d => { Object.assign(d.setup[0], {before: d.app.folders, mode: 'auto', apart: ['a1', 'a4']}) }), act: stopping('Put back', 'Put the setup back to how it was before this change?', 'Changes of the setup')},
  'stop-put-back-bare-mode': {at: 'settings', on: 'window', data: withBare(homeLinked, d => { Object.assign(d.setup[0], {before: d.app.folders.map(f => ({...f, direct: false})), mode: 'sandbox', apart: ['a1', 'a4']}); for (const s of d.state.sessions) if (!s.apart) s.state = 'idle' }), act: stopping('Put back', 'This stops 2 running sessions.', 'Changes of the setup')},
  'stop-direct-bare': {at: 'settings', on: 'window', data: withBare(homeLinked), act: stopping('Directly on the computer', 'This stops 2 running sessions.', /^mesandbox/)},
  'stop-mode-bare': {at: 'settings', on: 'window', data: withBare(homeLinked, d => { for (const s of d.state.sessions) if (!s.apart) s.state = 'idle' }), act: async p => {
    const said = []; p.on('dialog', d => { said.push(d.message()); return d.dismiss() }); await p.getByRole('button', {name: 'Only in the sandbox'}).first().click(); await p.waitForTimeout(150);
    if (said.length !== 1 || !said[0].includes('This stops 2 running sessions.')) throw new Error('it asks: ' + JSON.stringify(said));
  }},
  // Who is at work changes while the settings are open: what was typed stays.
  'link-typed-stays': {at: 'settings', on: 'window', data: d => { lost(silent, 40)(d); d.app.working = ['s1', 's2'] }, act: async p => {
    await p.getByLabel('Name of the account').fill('half a na'); await p.getByLabel('Name of the account').blur();
    await p.evaluate(async () => {
      const real = fetch; let n = 0;
      window.fetch = async (url, o) => { const r = await real(url, o); if (url !== '/app/status') return r; const x = await r.json(); n++; x.problem.at += n; x.working = [['s2', 's1'], ['s1'], ['s1', 's2']][n % 3]; return new Response(JSON.stringify(x)) };
      for (let i = 0; i < 6; i++) await askApp();
    });
    const got = await p.getByLabel('Name of the account').inputValue(); if (got !== 'half a na') throw new Error('what was typed became: ' + got);
    await account('Add an account')(p);
  }},
  // New numbers of the usage come by themselves, and what was typed stays.
  'settings-usage-refreshes': {at: 'settings', on: 'window', act: async p => {
    const name = p.getByLabel('Name of the account'), row = p.locator('.it', {hasText: 'personal'}).filter({hasText: 'seen'}).first();
    await row.getByText('28%').waitFor();
    await name.fill('half a na'); await name.blur();
    await p.evaluate(() => {
      const real = fetch;
      window.fetch = async (url, o) => { const r = await real(url, o); if (url !== '/app/status') return r; const x = await r.json(); x.accounts[0].limits[0].used = 71; return new Response(JSON.stringify(x)) };
    });
    await p.clock.runFor(31000); await row.getByText('71%').waitFor();
    // The server has news: a device that wants to join shows up, and the text stays.
    await p.evaluate(() => { state.devices.push({id: 'new1', name: 'a new phone', owner: 'me', waiting: true}); draw() });
    await p.getByText('a new phone').waitFor();
    await p.evaluate(() => on.memory({computer: state.computers[0].id, memory: state.computers[0].memory}));
    const got = await name.inputValue(); if (got !== 'half a na') throw new Error('what was typed became: ' + got);
  }},
  // Without a link: first only that it connects, later why not.
  'link-connecting': {on: 'window', data: lost('', 3), act: p => p.getByText('Connecting to workmate…').waitFor()},
  'link-silent-early': {on: 'window', data: lost(silent, 9), act: async p => { await p.getByText('Connecting to workmate…').waitFor(); if (await p.getByText('does not answer').count()) throw new Error('it gives a cause too early') }},
  'link-silent': {on: 'window', data: lost(silent, 40), act: p => p.getByText('does not answer').waitFor()},
  'link-silent-narrow': {on: 'window', width: 360, data: lost(silent, 40), act: p => p.getByText('does not answer').waitFor()},
  'link-name': {on: 'window', data: lost('The name "a-server-with-a-name-that-is-really-too-long-for-a-small-window" is not found. Check the name of the server in Settings, and the internet connection of this computer.', 40), act: p => p.getByText('is not found').waitFor()},
  'link-refused': {on: 'window', at: 'settings', data: lost('The computer of the server is on, but refuses the connection. Check that the Workmate server runs there.', 40), act: p => p.getByText('refuses the connection').waitFor()},
  'link-sign-in': {on: 'window', data: d => { lost('This computer is not signed in to Tailscale. Sign in to reach your server.', 40)(d); d.app.login = true }, act: p => p.getByRole('button', {name: 'Sign in', exact: true}).waitFor()},
  'settings': {at: 'settings'},
  // Only these models: the card, the block, and how a choice went. The card goes by the rights
  // that the computer tells, so a choice that was only sent never makes a folder look closed.
  'only-models-every': {at: 'settings', both: true, data: forModels(), act: async p => { await openCard(p); await hasText(shopCard(p).locator('.which'), ['Every model', 'Of the accounts below']); if (await shopCard(p).getByRole('button', {name: 'Every model', exact: true}).count()) throw new Error('it can go back to what it has'); await showCard(p) }},
  'only-models-choosing': {at: 'settings', both: true, data: forModels(), act: async (p, on) => {
    await chooseOld(p); await hasText(theBlock(p), ['Opus 4.6 may work here. Every other model may not, also one that comes out later.', 'ChatGPT may not work here any more.', '2 sessions stop now:', '“Look at the slow start page”', 'no wall'], ['gives a yes']); await showBlock(p);
  }},
  'only-models-happens': {at: 'settings', data: forModels(), act: async p => { await chooseOld(p); await theBlock(p).getByText('What this does not hold').click(); await hasText(theBlock(p), ['Its helpers do not', 'your question has gone to it by then', 'agents at rest here end', 'One that asks first does not', 'still follows this one to Never']); await theBlock(p).getByText('What happens').evaluate(e => e.scrollIntoView({block: 'start'})) }},
  'only-models-none-ticked': {at: 'settings', data: forModels(), act: async p => { await starts_(p); await hasText(theBlock(p), ['Choose at least one model.']); if (await theBlock(p).getByRole('button', {name: 'Only these models', exact: true}).isEnabled()) throw new Error('nothing can be saved'); await theBlock(p).getByText('What happens').evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'only-models-no-account': {at: 'settings', data: forModels(), act: async p => { await chooseOld(p); await pressIn(p, 'personal'); await hasText(theBlock(p), ['Opus 4.6 may work here'], ['No account that is on']); await pressIn(p, 'agents'); await hasText(theBlock(p), ['No account that is on has Opus 4.6']); if (await theBlock(p).getByRole('button', {name: 'Only these models', exact: true}).isEnabled()) throw new Error('it can be saved for nobody'); await to('No account that is on')(p) }},
  'only-models-one': {at: 'settings', both: true, data: forModels(isKept(oldOne)), act: async (p, on) => {
    await openCard(p); await hasText(shopCard(p), ['only Opus 4.6', 'Only Opus 4.6', 'With personal and agents.', 'Not here: ChatGPT and own server.', 'a setting of Claude Code and no wall'], ['Per model', 'May work here']);
    if (await shopCard(p).getByRole('button', {name: 'Every model', exact: true}).count() !== +(on === 'window')) throw new Error('Every model is only for the window'); await shopCard(p).evaluate(e => e.scrollIntoView({block: 'start'}));
  }},
  'only-models-holds': {at: 'settings', data: forModels(isKept(oldOne)), act: async p => { await openCard(p); await shopCard(p).getByText('What this does not hold').click(); await showCard(p) }},
  // One that came out later stands there without a tick.
  'only-models-new': {at: 'settings', data: forModels(isKept(oldOne), d => { for (const o of [d.app, d.state.computers[0]]) for (const a of o.accounts) if (a.kind === 'claude') a.models.unshift(model('claude-opus-5-7', 'Opus 5.7')) }), act: async p => { await hasText(shopCard(p), ['only Opus 4.6']); await starts_(p); if (await tick(p, 'Opus 5.7').isChecked() || !await tick(p, 'Opus 4.6').isChecked()) throw new Error('the ticks are not those that count'); await showBlock(p) }},
  'only-models-gone': {at: 'settings', data: forModels(isKept(oldOne), d => { for (const o of [d.app, d.state.computers[0]]) for (const a of o.accounts) a.models = a.models.filter(m => m.id !== OLD) }), act: async p => { await openCard(p); await hasText(shopCard(p), ['No account offers claude-opus-4-6 now, so nothing can work here.']); await showCard(p) }},
  'only-models-gone-change': {at: 'settings', data: forModels(isKept(oldOne), d => { for (const o of [d.app, d.state.computers[0]]) for (const a of o.accounts) a.models = a.models.filter(m => m.id !== OLD) }), act: async p => { await starts_(p); await hasText(theBlock(p), ['not offered now']); await showBlock(p) }},
  'only-models-nothing': {at: 'settings', data: forModels(isKept({})), act: async p => { await openCard(p); await hasText(shopCard(p), ['No model', 'Nothing can work here until you choose a model.']); if (await shopCard(p).getByRole('button', {name: 'Every model', exact: true}).count()) throw new Error('nothing says for which accounts'); await showCard(p) }},
  'only-models-long': {at: 'settings', both: true, data: forModels(d => { for (const o of [d.app, d.state.computers[0]]) { o.accounts[1].name = 'the-account-of-everybody-who-works-on-the-shop'; o.accounts[3].models = [{id: 'a-model-of-my-own-with-a-really-long-name-Q4_K_M.gguf', name: 'a-model-of-my-own-with-a-really-long-name-Q4_K_M.gguf'}]; for (let i = 1; i < 5; i++) o.accounts[0].models.push(model('claude-old-' + i, 'An old model with a long name ' + i, {older: true})) } }, isKept({a1: [OLD, ...[1, 2, 3, 4].map(i => 'claude-old-' + i)], a2: [OPUS, OLD], a4: ['a-model-of-my-own-with-a-really-long-name-Q4_K_M.gguf']})), act: async p => { await openCard(p); await hasText(shopCard(p), ['only 7 models']); await showCard(p) }},
  // Accounts with other ticks stand apart, so that none gets what only the other one had.
  'only-models-apart': {at: 'settings', data: forModels(isKept({a1: [OPUS], a2: [SONNET]})), act: async (p, on) => {
    await starts_(p); await hasText(theBlock(p), ['Claude · personal', 'Claude · agents'], ['gives a yes']); await showBlock(p); const shot = await theBlock(p).getByRole('button', {name: 'Only these 2 models', exact: true}); await shot.waitFor(); await p.evaluate(() => { window.modelsNow = 'wait' }); await shot.click();
    await wentTo(p, [on === 'window' ? '/app/folder/models' : '/api/folders/models', {...(on === 'phone' && {computer: 'c1'}), folder: shop, picks: {a1: [OPUS], a2: [SONNET]}, inside: true}]); await showBlock(p);
  }},
  'only-models-inside': {at: 'settings', data: forModels(), act: async p => { await chooseOld(p); await tick(p, 'Also in packages').uncheck(); await hasText(theBlock(p), ['It still follows this one to Never, for each account without a rule of its own there, and gets no ticks.']); await to('Folders inside')(p) }},
  'only-models-saving': {at: 'settings', data: forModels(d => { d.modelling = 'wait' }), act: async (p, on) => { await sendsOld(p, on); await theBlock(p).getByRole('button', {name: 'Saving…'}).waitFor(); await theBlock(p).getByRole('button', {name: 'Saving…'}).evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'only-models-saved': {at: 'settings', on: 'window', data: forModels(), act: async (p, on) => { await sendsOld(p, on); await shopCard(p).getByText('✓ This counts on this computer now.').waitFor(); await hasText(shopCard(p), ['Only Opus 4.6']); await showCard(p) }},
  // The app says yes and the rights do not: then the card does not look closed.
  'only-models-saved-not-kept': {at: 'settings', on: 'window', data: forModels(d => { d.modelling = 'nothing' }), act: async (p, on) => { await sendsOld(p, on); await shopCard(p).getByText('It is not known whether this counts').waitFor(); await hasText(shopCard(p).locator('.which'), ['Every model']); await showCard(p) }},
  'only-models-refused': {at: 'settings', both: true, data: forModels(d => { d.modelling = d.me.id === 'c1' ? [400, 'agents has no model with the full name claude-opus-4-6'] : [403, 'this gives more rights, which is only possible in the Workmate window on that computer'] }), act: async (p, on) => {
    await sendsOld(p, on); const says = theBlock(p).getByRole('alert'); await hasText(says, ['Nothing changed:', on === 'phone' ? 'this gives more rights, which is only possible in the Workmate window on that computer.' : 'agents has no model', 'Your ticks are still here']);
    if (!await tick(p, 'Opus 4.6').isChecked()) throw new Error('the tick is gone'); await hasText(shopCard(p).locator('.which'), ['Every model']); await says.evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'only-models-busy': {at: 'settings', on: 'phone', data: forModels(d => { d.modelling = [409, 'another choice of models is still on its way; look at this folder again in a moment'] }), act: async (p, on) => { await sendsOld(p, on); const says = theBlock(p).getByRole('alert'); await hasText(says, ['another choice of models is still on its way']); if (!await tick(p, 'Opus 4.6').isChecked()) throw new Error('the tick is gone'); await says.evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'only-models-older-server': {at: 'settings', on: 'phone', data: forModels(d => { d.modelling = [404, '404 page not found'] }), act: async (p, on) => { await sendsOld(p, on); await hasText(theBlock(p).getByRole('alert'), ['The Workmate server has to be updated']); await theBlock(p).getByRole('alert').evaluate(e => e.scrollIntoView({block: 'center'})) }},
  // From a phone: sent is not the same as it counts.
  'only-models-on-its-way': {at: 'settings', on: 'phone', both: true, data: forModels(), act: async (p, on) => { await sendsOld(p, on); await hasText(shopCard(p), ['On its way to desktop: only Opus 4.6', 'It does not count yet.']); await hasText(shopCard(p).locator('.which'), ['Every model']); await hasText(shopCard(p).locator('summary').first(), [], ['Opus']); if (await shopCard(p).getByRole('button', {name: 'Only these models', exact: true}).count()) throw new Error('a second choice while one is on its way'); await showCard(p) }},
  'only-models-came': {at: 'settings', on: 'phone', data: forModels(), act: async (p, on) => { await sendsOld(p, on); await toldNow(p, nowKept, [shop, oldOne]); await shopCard(p).getByText('✓ This counts on desktop now.').waitFor(); await hasText(shopCard(p), ['Only Opus 4.6']); await showCard(p) }},
  'only-models-not-closed': {at: 'settings', on: 'phone', both: true, data: forModels(), act: async (p, on) => {
    await sendsOld(p, on); await toldNow(p, nowKept, [shop, oldOne, true]); await hasText(shopCard(p), ['This folder is not kept for these models', 'new one can still work here', 'Every model']); await hasText(shopCard(p).locator('summary').first(), [], ['only Opus']); await showCard(p);
  }},
  'only-models-no-answer': {at: 'settings', on: 'phone', data: forModels(), act: async (p, on) => {
    await sendsOld(p, on); await p.clock.setFixedTime(NOW + 31000); await p.evaluate(() => again()); await hasText(shopCard(p), ['It is not known whether this counts', 'desktop did not say so within half a minute']); await shopCard(p).getByRole('button', {name: 'Choose again'}).click();
    if (!await tick(p, 'Opus 4.6').isChecked()) throw new Error('the tick is gone'); await pressIn(p, 'Cancel'); await shopCard(p).getByRole('button', {name: 'Choose again'}).waitFor(); await showCard(p);
  }},
  // What another device changes meanwhile shows above and in the block, also with the focus on a tick. That and the ticks that are not saved stay.
  'only-models-ticks-stay': {at: 'settings', on: 'phone', data: forModels(), act: async p => {
    await chooseOld(p); await focusOnTick(p, 'Opus 4.6'); await toldNow(p, nowKept, [shop, {a1: [OLD, OPUS]}]); await hasText(shopCard(p).locator('.which'), ['Only Opus 5.6 and Opus 4.6', 'With personal.']); await calm(p); await focusOnTick(p, 'Opus 4.6');
    if (!await tick(p, 'Opus 4.6').isChecked() || await tick(p, 'Opus 5.6').isChecked() || await tick(p, 'Sonnet 5.6').isEnabled()) throw new Error('the ticks are other ones');
    await toldNow(p, s => { for (const f of s.computers[0].rights) { for (const id in f.who) f.who[id].use = 'yes'; f.models = {}; f.set = {} } }); await hasText(shopCard(p).locator('.which'), ['Every model']); await focusOnTick(p, 'Opus 4.6'); await showCard(p);
  }},
  // In the window a tick is a yes. So what a phone takes away meanwhile stands in the block as something that Save gives.
  'only-models-taken-away': {at: 'settings', on: 'window', data: forModels(isKept({a1: [OPUS, OLD], a2: [OPUS, OLD]})), act: async p => {
    await starts_(p); await tick(p, 'Opus 4.6').click(); await focusOnTick(p, 'Opus 4.6'); await hasText(theBlock(p), ['Only Opus 5.6'], ['gives a yes']); await appSaid(p, lessOpus, [shop, OPUS]); await p.evaluate(() => askApp());
    await hasText(shopCard(p).locator('.which'), ['Only Opus 4.6']); await hasText(theBlock(p), ['This gives a yes to what asked first or could not work here: Opus 5.6 with personal; Opus 5.6 with agents.']); await focusOnTick(p, 'Opus 4.6'); await to('What happens')(p);
  }},
  // News that did not come yet: Save looks first, shows it, and only sends what was shown.
  'only-models-changed-at-save': {at: 'settings', on: 'window', data: forModels(isKept({a1: [OPUS, OLD], a2: [OPUS, OLD]})), act: async p => {
    await starts_(p); await tick(p, 'Opus 4.6').click(); await appSaid(p, lessOpus, [shop, OPUS]); await pressIn(p, 'Only Opus 5.6'); const says = theBlock(p).getByRole('alert'); await hasText(says, ['The rights here changed meanwhile, so nothing was saved yet.']);
    if (await p.evaluate(() => window.modelled)) throw new Error('it sent a yes that nobody saw'); await hasText(theBlock(p), ['This gives a yes to what asked first or could not work here: Opus 5.6 with personal']); await says.evaluate(e => e.scrollIntoView({block: 'center'})); await calm(p);
    await p.evaluate(() => { window.modelsNow = 'wait' }); const press = theBlock(p).getByRole('button', {name: 'Only Opus 5.6', exact: true}); await p.evaluate(() => { window.modelled = null }); await press.waitFor();
  }},
  // The same for who types in a field: nothing is drawn then, and Save still looks.
  'only-models-typing': {at: 'settings', on: 'phone', data: forModels(isKept({a1: [OPUS, OLD], a2: [OPUS, OLD]})), act: async p => {
    await starts_(p); await tick(p, 'Opus 4.6').click(); await p.evaluate(() => { const f = Object.assign(document.createElement('input'), {id: 'typed'}); document.querySelector('main .pg').prepend(f); f.focus({preventScroll: true}); f.value = 'half a na' });
    await toldNow(p, nowKept, [shop, {a1: [OPUS, OLD]}]); if (await p.evaluate(() => document.activeElement.value) !== 'half a na') throw new Error('it disturbs who types'); await pressIn(p, 'Only Opus 5.6'); await hasText(theBlock(p).getByRole('alert'), ['The rights here changed meanwhile']);
    if (await p.evaluate(() => window.modelled)) throw new Error('it sent something'); await pressIn(p, 'Only Opus 5.6'); await wentTo(p, ['/api/folders/models', {computer: 'c1', folder: shop, picks: {a1: [OPUS]}, inside: true}]); await showCard(p);
  }},
  // Of a choice that also goes for the folders inside, all of it has to count.
  'only-models-inside-late': {at: 'settings', on: 'phone', both: true, data: forModels(isKept(oldOne, [], shop)), act: async p => {
    await starts_(p); await pressIn(p, 'Only Opus 4.6'); await wentTo(p, sentOld(false)); await hasText(shopCard(p), ['On its way to desktop: only Opus 4.6', 'It does not count in packages yet.'], ['This counts']); await showCard(p);
  }},
  'only-models-inside-unknown': {at: 'settings', on: 'phone', data: forModels(isKept(oldOne, [], shop)), act: async p => {
    await starts_(p); await pressIn(p, 'Only Opus 4.6'); await wentTo(p, sentOld(false)); await p.clock.setFixedTime(NOW + 31000); await p.evaluate(() => again()); await hasText(shopCard(p), ['It is not known whether this counts', 'The card of packages says what counts there.'], ['This counts on']); await showCard(p);
  }},
  'only-models-inside-came': {at: 'settings', on: 'phone', data: forModels(isKept(oldOne, [], shop)), act: async p => { await starts_(p); await pressIn(p, 'Only Opus 4.6'); await wentTo(p, sentOld(false)); await toldNow(p, nowKept, [shop, oldOne]); await shopCard(p).getByText('✓ This counts on desktop now.').waitFor(); await showCard(p) }},
  // An account that is gone meanwhile has nothing any more, so the choice counts without it.
  'only-models-account-gone': {at: 'settings', on: 'phone', data: forModels(), act: async (p, on) => {
    await sendsOld(p, on); await toldNow(p, nowKept, [shop, oldOne]); await toldNow(p, s => { const c = s.computers[0]; c.accounts = c.accounts.filter(a => a.id !== 'a3'); for (const f of c.rights) delete f.who.a3 }); await shopCard(p).getByText('✓ This counts on desktop now.').waitFor(); await showCard(p);
  }},
  // What stops outside this folder: directly in the one around it, and on another computer that has it too.
  'only-models-around': {at: 'settings', both: true, data: forModels(inTheWork), act: async p => {
    await chooseOld(p); await hasText(theBlock(p), ['2 sessions stop now: “Make the order button', 'One session stops now, because another folder that it can reach changes: “Tidy the work folder”. It goes on with your next message there.', 'also counts on each other computer with this folder', 'this page cannot see which'], ['Goes on']); await to('What happens')(p);
  }},
  'only-models-around-every': {at: 'settings', on: 'window', data: forModels(isKept(oldOne), inTheWork), act: async p => {
    await openCard(p); await shopCard(p).getByRole('button', {name: 'Every model', exact: true}).click(); await hasText(theBlock(p), ['One session stops now, because another folder that it can reach changes: “Tidy the work folder”.', 'On other computers nothing changes.'], ['Goes on']); await showCard(p);
  }},
  'only-models-elsewhere': {at: 'settings', both: true, data: forModels(onLaptop), act: async p => {
    await chooseOld(p); await hasText(theBlock(p), ['3 sessions stop now:', '“Sort the pictures of the shop” on laptop'], ['Goes on there']); await to('What happens')(p);
  }},
  // Each account on Never and one model on Yes, set by hand: a later account may still come, so it is not "only".
  'only-models-later-may': {at: 'settings', data: forModels(isKept({a1: [OLD]}), d => { for (const l of both_(d)) for (const f of l) if (f.path !== root) delete f.set[''] }), act: async p => { await openCard(p); await hasText(shopCard(p).locator('.which'), ['Every model'], ['Only Opus']); await hasText(shopCard(p).locator('summary').first(), [], ['only Opus']); await showCard(p) }},
  // It can take a tick away, and not add one or open the folder.
  'only-models-less': {at: 'settings', on: 'phone', both: true, data: forModels(isKept({a1: [OPUS, OLD], a2: [OPUS, OLD]}, [OPUS])), act: async p => {
    await starts_(p); await hasText(theBlock(p), ['From here you can only take models away.', 'not from here', 'keeps asking first', 'These keep asking first: Opus 5.6 with personal']); if (await tick(p, 'Sonnet 5.6').isEnabled()) throw new Error('a phone adds a model');
    await tick(p, 'Opus 5.6').uncheck(); await theBlock(p).getByRole('button', {name: 'Only Opus 4.6', exact: true}).waitFor(); await tick(p, 'Opus 5.6').check(); await showBlock(p);
  }},
  'only-models-may-not': {at: 'settings', on: 'phone', data: forModels(isKept(oldOne), d => { d.me.mayApprove = false }), act: async p => { await openCard(p); if (await shopCard(p).locator('.which button').count()) throw new Error('it can be changed here'); await showCard(p) }},
  // A tick in the window is a yes, and the block says to whom it gives more.
  'only-models-gives': {at: 'settings', on: 'window', data: forModels(isKept({a1: [OPUS, OLD]}, [OPUS])), act: async p => { await starts_(p); await hasText(theBlock(p), ['This gives a yes to what asked first or could not work here: Opus 5.6 with personal.']); await to('What happens')(p) }},
  'only-models-back': {at: 'settings', on: 'window', both: true, data: forModels(isKept({a1: [OPUS, OLD], a2: [OLD]}, [OLD])), act: async p => {
    await openCard(p); await hasText(shopCard(p), ['Opus 4.6 (asks first)']); await shopCard(p).getByRole('button', {name: 'Every model', exact: true}).click(); await hasText(theBlock(p), ['personal may then work here with all of its models.', 'agents asks first again', 'ChatGPT and own server stay on Never.', 'An account that you add later still may not work here']);
    if (await tick(p, 'Also in packages').isChecked()) throw new Error('it opens the folder inside by itself'); await showCard(p);
  }},
  'only-models-went-back': {at: 'settings', on: 'window', data: forModels(isKept(oldOne)), act: async p => { await openCard(p); await shopCard(p).getByRole('button', {name: 'Every model', exact: true}).click(); await pressIn(p, 'Every model'); await wentTo(p, ['/app/folder/models', {folder: shop, every: true, inside: false}]); await hasText(shopCard(p).locator('.which'), ['Every model', 'Of the accounts below']); await showCard(p) }},
  'only-models-folder': {at: addr('f', shop), both: true, data: forModels(isKept(oldOne)), act: async p => { await p.locator('.which').waitFor(); await hasText(p.locator('main'), ['Only Opus 4.6', 'no wall']); await p.locator('.which').evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'only-models-below': {at: addr('f', shop + '\\pictures'), data: forModels(isKept(oldOne)), act: async p => { await hasText(p.locator('main'), ['Only Opus 4.6 may work here.', 'The rules of webshop count here.']); await to('Only Opus 4.6 may work here.')(p) }},
  // A new session there begins on a model that may, also if it is none of the usual ones.
  'only-models-new-session': {at: addr('new', shop), data: forModels(isKept({a1: [OLD]})), act: p => p.getByRole('button', {name: /^Opus 4\.6 .*▾$/}).waitFor()},
  'only-models-ruled': {at: 'settings', on: 'window', data: forModels(isKept(oldOne)), act: async p => { await p.getByText('only Opus 4.6 may work here').first().waitFor(); await to('Folders with a rule of their own')(p) }},
  'only-models-other': {at: 's/s2', both: true, data: forModels(isKept({a1: [OPUS]})), talk: [['user', {text: 'Find out why the start page is slow'}], ['tool', {id: 'h1', tool: 'Agent', text: 'Read the start page', detail: 'Read the start page'}], ['result', {id: 'h1', ok: true, text: 'It loads 40 pictures.'}], ['text', {text: 'The start page loads **40 pictures** before it shows anything. I would load the first six, and the rest while you scroll.'}], ['turn', {turn: {others: ['claude-haiku-5-5']}}], ['done', {ms: 12000}]], act: p => p.getByText('Another model also worked in this turn: claude-haiku-5-5').waitFor()},

  'settings-sound-off': {at: 'settings', act: to('Sound on this device')},
  'settings-sound-on': {at: 'settings', both: true, act: async p => {
    for (const name of ['Sound when a session needs you', 'Also when a session is ready']) await p.getByRole('button', {name}).click();
    await p.getByText('Once for a question').waitFor(); await p.evaluate(() => document.activeElement.blur()); await to('Which sounds')(p);
  }},
  'settings-sound-not-allowed': {at: 'settings', act: async p => { // it was switched on before, and nobody clicked yet
    await p.evaluate(() => localStorage.setItem('sound', '{"on":true}')); await p.reload();
    await p.getByText('Click once on this page to allow the sound').waitFor(); await to('Which sounds')(p);
  }},
  // The choice wins from the device, also after loading again and before the rest
  // of the page runs. Automatic goes with the device.
  'settings-scheme': {at: 'settings', both: true, act: async p => {
    const device = await p.evaluate(() => matchMedia('(prefers-color-scheme:dark)').matches ? 'Dark' : 'Light'), other = {Dark: 'Light', Light: 'Dark'}, ground = {Light: 'rgb(251, 252, 250)', Dark: 'rgb(11, 34, 39)'};
    const list = p.getByRole('combobox', {name: 'Light or dark'});
    const is = async (want, when) => {
      const got = await p.evaluate(() => ({page: getComputedStyle(document.body).backgroundColor, bar: document.querySelector('meta[name=theme-color]')?.content}));
      for (const [what, is] of Object.entries(got)) if (is !== ground[want]) throw new Error(`${when}: ${what} is ${is}, not ${want}`);
    };
    const turn = async to => { // and wait until the page heard of it
      await p.evaluate(() => { const q = matchMedia('(prefers-color-scheme:dark)'); window.turned = new Promise(r => q.addEventListener('change', () => r(), {once: true})) });
      await p.emulateMedia({colorScheme: to.toLowerCase()}); await p.evaluate(() => window.turned);
    };
    await is(device, 'from the start'); await turn(other[device]); await is(other[device], 'automatic, the device changes'); await turn(device);
    await list.selectOption(other[device]); await is(other[device], 'chosen');
    await p.addInitScript(() => { if (self === top) new MutationObserver((_, o) => { if (document.body) { window.first = getComputedStyle(document.body).backgroundColor; o.disconnect() } }).observe(document, {childList: true, subtree: true}) });
    await p.reload(); await list.waitFor();
    const first = await p.evaluate(() => window.first); if (first !== ground[other[device]]) throw new Error('before the rest of the page runs it is ' + first);
    await is(other[device], 'loaded again'); await turn(other[device]); await turn(device); await is(other[device], 'the device changes');
    if (await list.inputValue() !== other[device].toLowerCase()) throw new Error('Settings does not show the choice');
    await list.selectOption('Automatic'); await is(device, 'automatic again'); await list.selectOption(other[device]);
    await p.evaluate(() => document.activeElement.blur()); await to('Light or dark')(p);
  }},
  'mode-auto': {at: 'settings', on: 'window', both: true, data: chooses('auto', true), act: async p => { await p.getByText('Directly on this computer. The sandbox is only for a session for which you choose it.').waitFor(); await asked([], [])(p) }},
  'mode-ask': {at: 'settings', on: 'window', data: chooses('ask', true, null, boxedOnly), act: async p => { await p.getByText('Directly on this computer, where each command asks.').waitFor(); if (await p.getByRole('button', {name: 'Also allow direct work'}).count()) throw new Error('it is allowed already'); await asked(['there is no wall', 'This stops 1 running session'], [['Go on by themselves', '/app/mode {"mode":"auto"}'], ['Only in the sandbox', '/app/mode {"mode":"sandbox"}']])(p) }},
  'mode-ask-before': {at: 'settings', on: 'window', both: true, data: before(true, null, boxedOnly), act: async p => {
    await p.getByText('Sessions here still only work in the sandbox, as before.').waitFor();
    await asked(['It opens for work, notes, and for each folder that you link later. A folder with a rule of its own keeps that.'], [['Also allow direct work', pressed([root, notes])], ['Only in the sandbox', '/app/mode {"mode":"sandbox"}']])(p);
  }},
  'mode-ask-before-narrow': {at: 'settings', on: 'window', width: 360, data: before(true), act: p => p.getByRole('button', {name: 'Also allow direct work'}).waitFor()},
  'mode-ask-before-many': {at: 'settings', on: 'window', data: d => { d.app.folders = [...d.app.folders, ...['', '\\one', '\\two', '\\three'].map(x => ({...clone(rights[2]), path: deep + x}))]; before(true)(d) }, act: asked(['It opens for 7 folders, and'], [['Also allow direct work', pressed([root, shop, notes, ...['', '\\one', '\\two', '\\three'].map(x => deep + x)])]])},
  'mode-ask-before-ruled': {at: 'settings', on: 'window', data: before(true, boxedOnly), act: asked(['It opens for no folder that is there now, and'], [['Also allow direct work', pressed([])]])},
  'mode-ask-older-app': {at: 'settings', on: 'window', data: d => { before(true)(d); delete d.app.direct }, act: async p => {
    await p.getByText('Sessions here still only work in the sandbox, as before.').waitFor(); if (await p.getByRole('button', {name: 'Also allow direct work'}).count()) throw new Error('this app cannot do that');
  }},
  'mode-ask-after-sandbox': {at: 'settings', on: 'window', data: chooses('sandbox', true), act: asked(['It opens for work, webshop, notes, and'], [['Ask first', pressed([root, shop, notes])]])},
  'mode-ask-after-sandbox-ruled': {at: 'settings', on: 'window', data: chooses('sandbox', true, boxedOnly), act: asked(['It opens for no folder that is there now, and for each folder that you link later'], [['Ask first', pressed([])]])},
  'mode-ask-before-empty': {at: 'settings', on: 'window', data: d => { d.app.folders = []; before(false)(d) }, act: asked(['It opens for no folder that is there now, and for each folder that you link later'], [['Ask first', pressed([])]])},
  'mode-ask-goes': {at: 'settings', on: 'window', data: chooses('ask', true, null, autoFor('a1')), act: async p => { await p.getByText('where each command asks, except where you turned on auto mode for an account.').waitFor(); await asked([], [])(p) }},
  'mode-ask-before-goes': {at: 'settings', on: 'window', both: true, data: before(true, null, autoFor('a1', 'a4'), boxedOnly), act: listed([shop + ': personal, own server', 'Each other command asks first', 'It opens for work, webshop, and'], [notes, 'Each command asks'], {press: 'Also allow direct work', sent: pressed([root, shop], [{folder: shop, accounts: ['a1', 'a4']}])})},
  'mode-ask-before-goes-long': {at: 'settings', on: 'window', width: 360, data: d => { d.app.folders = [...d.app.folders, ...['', '\\one', '\\another-folder-with-a-long-name', '\\two', '\\three', '\\four', '\\five'].map(x => ({...clone(rights[2]), path: deep + x}))]; for (const a of d.app.accounts) a.name += ' with a name that is really long'; before(true, ...d.app.folders.map(() => autoFor('a1', 'a2', 'a3', 'a4')))(d) },
    act: async p => { await p.getByRole('button', {name: 'Also allow direct work'}).click(); const box = p.locator('dialog[open]'), text = await box.innerText(); for (const x of ['one', 'two', 'three', 'four', 'five']) if (!text.includes(deep + '\\' + x + ': personal with a name')) throw new Error('left out: ' + x); if (await box.evaluate(b => b.scrollTop)) throw new Error('it does not begin at the top') }},
  'mode-ask-goes-changed': {at: 'settings', on: 'window', data: before(true, null, autoFor('a1')), act: listed([shop + ': personal'], [], {press: 'Also allow direct work', sent: pressed([root, shop, notes], [{folder: shop, accounts: ['a1', 'a2']}])}, async (p, box, sent) => {
    await p.evaluate(at => { const real = window.fetch; let first = true; window.refuse = url => { if (url === '/app/mode' && first) { first = false; window.changed = true; return new Response('what this opens changed since you looked; look again', {status: 400}) } };
      window.fetch = async (url, o) => { const r = await real(url, o); if (url !== '/app/status' || !window.changed) return r; const x = await r.json(); x.opening.goes = [{folder: at, accounts: ['a1', 'a2']}]; return new Response(JSON.stringify(x)) } }, shop);
    await box.getByRole('button', {name: 'Go on'}).click(); await p.getByText('This changed since you looked, so nothing is opened yet.').waitFor(); await p.getByText('personal, agents').last().waitFor(); if (sent.length !== 1) throw new Error('it goes on by itself: ' + sent);
  })},
  'mode-ask-after-auto-goes': {at: 'settings', on: 'window', data: chooses('auto', true, null, autoFor('a1')), act: listed([shop + ': personal'], ['It opens for'], {press: 'Ask first', sent: pressed([], [{folder: shop, accounts: ['a1']}])})},
  'mode-ask-after-auto': {at: 'settings', on: 'window', data: chooses('auto', true), act: asked([], [['Ask first', pressed([])]])},
  'mode-sandbox': {at: 'settings', on: 'window', data: chooses('sandbox', true, null, onlyPersonal)},
  'mode-sandbox-folder': {at: 'settings', on: 'window', data: chooses('sandbox', true), act: async p => { await unfold('webshop')(p); await to('That is chosen on top of Settings')(p) }},
  'mode-sandbox-far': {at: 'settings', on: 'window', data: chooses('sandbox', true), act: async p => { if (await p.getByText('Agents only work in the sandbox on this computer').locator('xpath=../..').getByRole('button').isEnabled()) throw new Error('it can be switched on'); await to('Use from sessions')(p) }},
  'mode-unconfirmed': {at: 'settings', on: 'window', data: chooses('auto', false, null, onlyPersonal), act: asked(['there is no wall'], [['Continue with: Go on by themselves', '/app/mode {"mode":"auto"}']])},
  'mode-unconfirmed-ask': {at: 'settings', on: 'window', data: chooses('ask', false), act: asked([], [['Continue with: Ask first', '/app/mode {"mode":"ask"}']])},
  'mode-unconfirmed-ask-before': {at: 'settings', on: 'window', data: before(false), act: asked(['It opens for'], [['Continue with: Ask first', '/app/mode {"mode":"ask"}'], ['Also allow direct work', pressed([root, shop, notes])]])},
  'mode-new-computer': {at: 'settings', on: 'window', data: d => { d.app.folders = []; Object.assign(d.app, {mode: 'ask', chosen: false, direct: true}) }, act: p => p.getByText('Until then, sessions ask first').waitFor()},
  'mode-rules': {at: 'settings', on: 'window', data: chooses('auto', true, null, f => { onlyPersonal(f); boxedOnly(f) }, mixed), act: async p => {
    await p.getByText('only personal may work here; only in the sandbox').waitFor(); await p.getByText('ask for personal').first().waitFor();
    await asked(['only personal may work here; only in the sandbox'], [['Take away the rules of ' + shop, '/app/folder/change ' + JSON.stringify({folder: shop, account: '', what: 'rules', to: ''})]])(p);
    await to('Folders with a rule of their own')(p);
  }},
  'mode-rules-many': {at: 'settings', on: 'window', data: d => { d.app.folders = [...d.app.folders, ...['', '\\one', '\\another-folder-with-a-long-name', '\\two', '\\three'].map(x => ({...clone(rights[2]), path: deep + x}))]; for (const a of [...d.app.accounts]) a.name += ' with a name that is really long'; chooses('auto', true, mixed, onlyPersonal, mixed, mixed, onlyPersonal, boxedOnly, mixed, mixed)(d) }, act: to('Folders with a rule of their own')},
  'mode-desk': {at: 'settings', on: 'window', data: d => { chooses('auto', true, null, f => { f.set = {a1: ['desk'], a2: ['desk']}; f.who.a1.desk = 'ask' })(d); d.app.desk = {here: true, on: true} }, act: async p => {
    await p.getByText('The desktop asks for each task.', {exact: false}).first().waitFor(); await p.getByText(/the desktop: never for .+; the desktop: asks first for personal/).waitFor();
    await to('Folders with a rule of their own')(p);
  }},
  'mode-desk-sandbox': {at: 'settings', on: 'window', data: d => { chooses('sandbox', true, null, onlyPersonal)(d); d.app.desk = {here: true, on: true} }, act: to('Now no session can')},
  'mode-rules-narrow': {at: 'settings', on: 'window', width: 360, data: chooses('auto', true, mixed, onlyPersonal, boxedOnly), act: to('Folders with a rule of their own')},
  'settings-seat': {at: 'settings', on: 'window', both: true, act: async p => {
    await seatIn(FOR, 'Automatic', [MOST], ['Another choice'])(p);
    const q = await posts(p, '/api/app/seat', () => p.getByLabel(FOR).selectOption({label: 'agents'}));
    if (JSON.stringify(q) !== '{"kind":"claude","name":"agents"}') throw new Error('sent: ' + JSON.stringify(q));
    await seatIn(FOR, 'agents', ['Used where it may work without a question and has the model. Else Automatic.'])(p);
  }},
  'settings-seat-folders': {at: 'settings', on: 'window', both: true, data: set(seat('personal'), {'work/clients/webshop': seat('agents'), 'work/private/notes': {}, 'work/school': seat('personal'), 'elsewhere/shop': {}}), act: async p => {
    await seatIn(FOR, 'personal', ['Another choice: webshop (agents), notes (Automatic).'])(p);
    await p.getByRole('button', {name: 'Open the settings of work/private/notes'}).click(); await p.getByRole('heading', {name: 'Settings of notes'}).waitFor(); await p.evaluate(() => { location.hash = '#settings' }); await p.getByLabel(FOR).evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'settings-seat-asks': {at: 'settings', on: 'window', data: set(seat('agents'), {}, d => { for (const l of lists(d)) l[1] = {...l[1], who: {...l[1].who, a2: rule('ask', 'ask', 'no', 'no', 'ask')}} }), act: seatIn(FOR, 'agents', ['There is no folder where agents may work without a question, so it is Automatic for now.'], ['Used where'])},
  'settings-seat-no-models': {at: 'settings', on: 'window', both: true, data: set(seat('agents'), {}, change('a2', {models: []})), act: seatIn(FOR, 'agents', ['Used where it may work without a question and has the model. Else Automatic.'], ['There is no folder'])},
  'settings-seat-no-models-told': {at: 'settings', on: 'window', data: set(seat('agents'), {}, change('a2', {models: undefined})), act: seatIn(FOR, 'agents', ['Used where'], ['There is no folder'])},
  'settings-seat-no-sandbox': {at: 'settings', on: 'window', data: set(seat('agents')), act: seatIn(FOR, 'agents', ['It did not sign in for the sandbox, so there it is Automatic too.'])},
  'settings-seat-gone': {at: 'settings', on: 'window', data: set(seat('an-old-one')), act: seatIn(FOR, 'an-old-one', ['an-old-one cannot be used now, so it is Automatic.'])},
  'settings-seat-signed-out': {at: 'settings', on: 'window', data: set(seat('agents'), {}, change('a2', {signedIn: false, limits: null})), act: seatIn(FOR, 'agents', ['agents cannot be used now, so it is Automatic.'])},
  'settings-seat-used-up': {at: 'settings', on: 'window', both: true, data: set(seat('agents'), {}, change('a2', {limits: limits(0, 100)})), act: seatIn(FOR, 'agents', ['agents has used up its limit until', 'It stays the chosen one'])},
  'settings-seat-many': {at: 'settings', on: 'window', width: 360, data: set(seat('agents'), Object.fromEntries(['', '/one', '/another-folder-with-a-long-name', '/packages/a-folder-with-a-name-that-is-really-too-long', '/two', '/packages/two', '/three', '/a-name-without-any-room-to-break-it-anywhere-at-all'].map((x, i) => ['work/clients/webshop' + x, i % 2 ? {} : seat('personal')])), second), act: seatIn(FOR, 'agents (Claude)', ['webshop/two (personal)', 'packages/two (Automatic)'])},
  'settings-seat-one': {at: 'settings', on: 'window', data: d => { for (const o of [d.app, ...d.state.computers]) o.accounts = o.accounts.filter(a => a.id !== 'a2') }, act: noSeat(FOR)},
  'mode-narrow': {at: 'settings', on: 'window', width: 360, data: chooses('auto', false)},
  // Sessions at work lose their place with the last choice, and the question says that.
  'settings-used-by-all': {at: 'settings', on: 'window', data: d => { placed(d); chooses('auto', true)(d); d.app.far = true }, act: async p => { await to('Use from sessions')(p); await says(p, 'main', LEAVES) }},
  'mode-stops': {at: 'settings', on: 'window', data: d => { placed(d); chooses('auto', true)(d) }, act: asked(['running session'], [['Only in the sandbox', '/app/mode {"mode":"sandbox"}']])},
  // Of a file from a session on a local model the question has a made-up name, and only what is under it the real one.
  'question-local-file': {at: 's/s1', both: true, talk: asks({tool: 'Private file', text: 'a file from a session on a local model, private-f1', detail: 'file: plan.md\nsession: personal in ' + shop + '\n\nThis file comes from a session on a local model. After a yes, an outside model can read it.', why: 'This file comes from a session on a local model'}), act: async p => {
    await p.getByText('May an outside model read this file?').first().waitFor(); if (/private file/i.test(await p.locator('main').innerText())) throw new Error('it is called private');
  }},
  'question-folder-rule': {at: 's/s1', data: d => { delete d.state.sessions[0].place }, talk: asks({tool: 'Bash', text: 'cat ../../private/notes/list.md', detail: 'cat ../../private/notes/list.md', kinds: ['folder ' + notes], why: 'The folder ' + notes + ' has a rule of its own'}), act: async p => { await p.getByRole('button', {name: 'Approve for this session'}).waitFor(); if (await p.getByRole('button', {name: /^Always/}).count()) throw new Error('for good') }},
  'settings-empty': {at: 'settings', data: d => { d.app.folders = []; d.app.accounts = []; d.app.github = false; d.app.sandbox = {}; for (const c of d.state.computers) c.accounts = c.rights = [] }},
  'settings-own-rules': {at: 'settings', on: 'window', act: to('Own rules for a folder')},
  'settings-folder': {at: 'settings', act: unfold('webshop')},
  'settings-models': {at: 'settings', on: 'window', act: async p => { await unfold('webshop')(p); await p.locator('summary:visible', {hasText: 'Per model'}).nth(1).click(); await p.locator('summary:visible', {hasText: 'Per model'}).nth(1).evaluate(e => e.scrollIntoView()) }},
  'settings-models-phone': {at: 'settings', on: 'phone', act: async p => { await unfold('webshop')(p); await p.locator('summary:visible', {hasText: 'Per model'}).nth(1).click(); await p.locator('summary:visible', {hasText: 'Per model'}).nth(1).evaluate(e => e.scrollIntoView()) }},
  'settings-vpn': {at: 'settings', on: 'window', data: d => { d.app.vpn = {name: 'a-made-up-place.conf', ready: true} }, act: boxSays(false, [ONLYVPN, 'connected'])},
  'settings-vpn-problem': {at: 'settings', on: 'window', data: d => { d.app.vpn = {name: 'a-made-up-place.conf', all: true, problem: 'The VPN does not connect. Choose the file again, or a new one from your provider.'} }, act: boxSays(true, [ONLYVPN, 'VPN does not work'])},
  'settings-vpn-empty': {at: 'settings', on: 'window', act: boxSays(false, [ONLYVPN, 'Not set.'])},
  'new-asks-first': {at: addr('new', shop), data: d => { const w = d.state.computers[0].rights[1].who; for (const id of ['a1', 'a2']) w[id] = {...w[id], use: 'ask'} }},
  'session-asks-to-start': {at: 's/s1', talk: asks({tool: 'Start', text: 'ChatGPT with GPT-A', detail: 'ChatGPT with GPT-A wants to work in:\n\n' + shop + '\n\nIt can then read this folder and all that is below it, and its provider sees what it reads. Yes counts for this session.', why: 'This computer is set to ask first'})},
  'settings-auto': {at: 'settings', on: 'window', data: d => { d.app.folders[1].direct = true; d.app.folders[1].always = {a1: ['auto', 'run git fetch']} }, act: async p => { await unfold('webshop')(p); await p.locator('button:visible', {hasText: 'Auto mode'}).first().evaluate(e => e.scrollIntoView()) }},
  'settings-auto-off': {at: 'settings', on: 'window', act: async p => { await unfold('webshop')(p); await p.locator('button:visible', {hasText: 'Auto mode'}).first().evaluate(e => e.scrollIntoView()) }},
  'settings-auto-phone': {at: 'settings', on: 'phone', data: d => { d.state.computers[0].rights[1].always = {a1: ['auto']} }, act: async p => { await unfold('webshop')(p); await p.locator('button:visible', {hasText: 'Auto mode'}).first().evaluate(e => e.scrollIntoView()) }},
  'session-auto': {at: 's/s1', data: d => { for (const c of d.state.computers) for (const f of c.rights || []) f.always = {a1: ['auto'], a2: ['auto']} }},
  // An answer from before the change comes in after it.
  'settings-auto-late': {at: 'settings', on: 'window', act: async p => {
    await unfold('webshop')(p); p.on('dialog', d => d.accept());
    await p.evaluate(() => {
      const real = fetch; let on = false, first = true;
      window.fetch = async (url, opts) => {
        if (url === '/app/folder/change') { on = true; return new Response(null, {status: 204}) }
        const r = await real(url, opts); if (url !== '/app/status') return r;
        const x = await r.json(), slow = first; first = false; x.folders[1].always = on ? {a1: ['auto']} : {};
        if (slow) await new Promise(r => setTimeout(r, 600));
        return new Response(JSON.stringify(x));
      };
      window.late = askApp();
    });
    const b = p.getByRole('button', {name: 'Auto mode for personal'}).filter({visible: true}).first();
    await b.click(); await p.evaluate(() => window.late);
    if (await b.getAttribute('aria-pressed') !== 'true') throw new Error('auto mode shows as off after switching it on');
    await b.evaluate(e => e.scrollIntoView());
  }},
  // A phone switched it off while the window shows the settings.
  'settings-auto-from-phone': {at: 'settings', on: 'window', data: d => { d.app.folders[1].always = {a1: ['auto']}; d.state.computers[0].rights = clone(d.app.folders) }, act: async p => {
    await unfold('webshop')(p);
    await p.evaluate(at => {
      const real = fetch, off = f => { f.always = {}; f.off = {a1: {by: 'phone', at}} };
      window.fetch = async (url, opts) => { const r = await real(url, opts); if (url !== '/app/status') return r; const x = await r.json(); off(x.folders[1]); return new Response(JSON.stringify(x)) };
      const s = structuredClone(state); off(s.computers[0].rights[1]); on.state(s);
    }, NOW - 9 * MIN);
    const b = p.locator('button[aria-label="Auto mode for personal"][aria-pressed=false]:visible').nth(0);
    await p.getByText('Switched off by phone').first().waitFor(); await b.evaluate(e => e.scrollIntoView());
  }},
  // An agent proposed it, and a person approved that.
  'session-auto-off-approved': {at: 's/s1', data: d => { d.state.computers[0].rights[1].off = {a1: {by: '', at: NOW - 9 * MIN}} }, act: async p => { if (!await p.locator('#head dl').isVisible()) await p.locator('#head summary', {hasText: 'webshop'}).click(); await p.getByText('Switched off in a session, after a yes, 14 Jan').waitFor() }},
  // Back at the provider of the session it is its own account again, and not the one for new sessions.
  'session-back-to-its-account': {at: 's/s1', data: d => { set(seat('personal'))(d); d.state.sessions[0].account = 'a2'; d.state.sessions[0].place = 'direct' }, act: async p => {
    await modelNow(p, 'agents'); const list = p.getByRole('dialog');
    await press(/ ▾$/)(p); await list.locator('summary', {hasText: 'Local'}).click(); await list.getByRole('button', {name: 'own-model'}).click(); await modelNow(p, 'own-model');
    await press(/ ▾$/)(p); await list.locator('summary', {hasText: 'Claude'}).click();
    if (await list.getByRole('button', {name: /^agents/}).getAttribute('aria-pressed') !== 'true') throw new Error('it begins with another account');
    await list.locator('summary', {hasText: 'Sonnet 5.6'}).click(); await list.getByRole('button', {name: 'high', exact: true}).filter({visible: true}).click(); await modelNow(p, 'Sonnet 5.6 · high · agents');
  }},
  'session-auto-other-account': {at: 's/s1', data: d => { const f = d.state.computers[0].rights[1]; f.always = {a2: ['auto']}; f.who.a2 = rule('yes', 'yes', 'yes', 'yes') }, act: async p => { if (!await p.locator('#head dl').isVisible()) await p.locator('#head summary', {hasText: 'webshop'}).click(); await p.getByText('not for personal').waitFor() }},
  'folder-follows-auto': {at: addr('f', deep), data: d => { for (const l of [d.app.folders, d.state.computers[0].rights]) { l[1].always = {a1: ['auto']}; l[1].who.a1 = rule('yes', 'yes', 'yes', 'yes') } }, act: async p => { const t = p.getByText('Auto mode is on for personal'); await t.waitFor(); await t.evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'settings-always': {at: 'settings', on: 'window', data: d => { d.app.folders[1].direct = true; d.app.folders[1].always = {a1: ['run git fetch', 'site raw.a-site-with-a-very-long-name.example.com', 'tool mcp__tickets__close_ticket']} }, act: async p => { await unfold('webshop')(p); const s = p.locator('summary:visible', {hasText: 'Without a question'}).first(); await s.click(); await s.evaluate(e => e.scrollIntoView()) }},
  'settings-always-all': {at: 'settings', on: 'window', data: d => { d.app.folders[1].direct = true; d.app.folders[1].always = {a1: ['*']} }, act: async p => { await unfold('webshop')(p); const s = p.locator('summary:visible', {hasText: 'Without a question'}).first(); await s.click(); await s.evaluate(e => e.scrollIntoView()) }},
  'settings-always-all-yes': {at: 'settings', on: 'window', data: d => { const f = d.app.folders[1]; f.direct = true; f.always = {a1: ['*', 'auto']}; Object.assign(f.who.a1, {write: 'yes', run: 'yes', net: 'yes', push: 'yes'}) }, act: async p => { await unfold('webshop')(p); const s = p.locator('summary:visible', {hasText: 'Without a question'}).first(); await s.click(); await p.getByText('also for what deletes').waitFor(); await s.evaluate(e => e.scrollIntoView()) }},
  'settings-always-phone': {at: 'settings', on: 'phone', data: d => { d.state.computers[0].rights[1].always = {a1: ['run git fetch', '*']} }, act: async p => { await unfold('webshop')(p); const s = p.locator('summary:visible', {hasText: 'Without a question'}).first(); await s.click(); await s.evaluate(e => e.scrollIntoView()) }},
  'settings-repos-shown': {at: 'settings', act: unfold('webshop')},
  'settings-repos-none': {at: 'settings', on: 'window', act: unfold('notes')},
  'settings-repos-choose': {at: 'settings', on: 'window', act: async p => { await unfold('webshop')(p); await press('Link a repository')(p); await p.locator('.repos input').waitFor() }},
  'settings-repos-typed': {at: 'settings', on: 'window', act: async p => { await unfold('notes')(p); await press('Link a repository')(p); await p.locator('.repos input').fill('other/thing') }},
  'settings-repos-no-github': {at: 'settings', on: 'window', data: d => { d.app.github = false }, act: unfold('notes')},
  'settings-deleted': {at: 'settings', on: 'window', data: d => { d.deleted = [{id: 'x1', path: deep, at: NOW - 3 * MIN}, {id: 'x2', path: root + '\\school', at: NOW - 9000 * MIN}] }, act: async p => { await unfold('Deleted folders')(p); await p.getByText('Remove for good').first().waitFor(); await to('Deleted folders')(p) }},
  'settings-deleted-none': {at: 'settings', on: 'window', act: async p => { await unfold('Deleted folders')(p); await p.getByText('waits here until').waitFor(); await to('Deleted folders')(p) }},
  'settings-changes': {at: 'settings', on: 'window', act: async p => { await unfold('Changes of the setup')(p); await p.getByText('Put back').first().waitFor(); await to('Put back')(p) }},
  'settings-sandbox-folded': {at: 'settings', on: 'window', data: sandboxed({made: false}), act: async p => {
    if (await boxCard(p).evaluate(e => e.open)) throw new Error('it opens by itself');
    if (await p.getByText('Sign in for the sandbox').filter({visible: true}).count()) throw new Error('an account asks to sign in for it');
    await boxCard(p).evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'settings-sandbox-never': {at: 'settings', on: 'window', both: true, data: sandboxed({made: false}), act: boxSays(false, ['Sandbox: an option for a session', 'made when it is needed', 'Needs Docker. If it is not there yet, it is made when a session first uses it, and that takes some minutes.', 'Make it now', 'Signed in for the sandbox.', 'Sign in for the sandbox'], ['own server'])},
  'settings-sandbox-narrow': {at: 'settings', on: 'window', width: 360, data: d => { sandboxed({made: false})(d); d.app.vpn = {name: 'a-made-up-place.conf', ready: true} }, act: boxSays(false)},
  'settings-sandbox-made': {at: 'settings', on: 'window', data: sandboxed({made: true, ready: false}), act: boxSays(false, ['Ready. Needs Docker.'], ['Make it now'])},
  'settings-sandbox-busy': {at: 'settings', on: 'window', data: sandboxed({made: false, busy: true}), act: boxSays(true, ['Is being made.', 'once that is made'], ['Make it now', 'signs in once more'])},
  // Who folds it while it is being made, finds it folded until something else calls.
  'settings-sandbox-busy-folded': {at: 'settings', on: 'window', data: sandboxed({made: false, busy: true}), act: async p => {
    const open = () => boxCard(p).evaluate(e => e.open);
    await boxCard(p).locator('summary').click(); await p.evaluate(() => openSettings()); if (await open()) throw new Error('drawn again it opens');
    await p.evaluate(() => { Object.assign(app.sandbox, {busy: false, problem: 'the sandbox could not be built'}); openSettings() }); if (!await open()) throw new Error('what goes wrong stays folded');
    await boxCard(p).locator('summary').click(); await boxCard(p).evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'settings-sandbox-problem': {at: 'settings', on: 'window', data: sandboxed({made: false, noDocker: true, problem: 'the sandbox needs Docker, which does not answer on this computer'}), act: boxSays(true, ['not ready', 'Start Docker or install it', 'Try again'], ['Make it now'])},
  'settings-sandbox-problem-long': {at: 'settings', on: 'window', data: sandboxed({made: false, problem: 'the sandbox could not be built: ' + 'ERROR: failed to solve: process "/bin/sh -c npm install --global a-package-with-a-long-name" did not complete successfully. '.repeat(4)}), act: boxSays(true)},
  // Where every session is in the sandbox, it is no option, and who did not sign in there can do nothing.
  'settings-sandbox-only': {at: 'settings', on: 'window', data: chooses('sandbox', true), act: boxSays(true, ['Sign in for the sandbox'], ['an option'])},
  'settings-accounts': {at: 'settings', act: account('agents')},
  // Its image has to be made before an account can sign in, and only then the page opens.
  'settings-signing-waits': {at: 'settings', on: 'window', both: true, data: sandboxed({made: false, busy: true, waits: ['a2']}), act: boxSays(true, ['The sandbox is made first', 'the page to sign in opens by itself'])},
  'settings-signing-starts': {at: 'settings', on: 'window', data: sandboxed({made: false}), act: async p => {
    await boxCard(p).locator('summary').click();
    await p.evaluate(() => { const real = fetch; let on = false; window.fetch = (url, o) => {
      if (url === '/app/accounts/a2/sandbox') { on = true; return new Promise(() => {}) }
      return on && url === '/app/status' ? Promise.resolve(new Response(JSON.stringify({...app, sandbox: {signing: {}, made: false, busy: true, waits: ['a2']}}))) : real(url, o);
    } });
    await boxCard(p).locator('.it', {hasText: 'agents'}).getByRole('button', {name: 'Sign in for the sandbox'}).click();
    await boxCard(p).getByText('The sandbox is made first').waitFor({timeout: 5000}); await boxCard(p).evaluate(e => e.scrollIntoView());
  }},
  // Where no folder allows direct work, it is no option.
  'settings-sandbox-rules': {at: 'settings', on: 'window', data: d => { sandboxed({made: true})(d); for (const f of all(d)) boxedOnly(f) }, act: boxSays(true, ['Signed in for the sandbox.'], ['an option for a session'])},
  'settings-signing-paste': {at: 'settings', on: 'window', data: signing({a2: {paste: true}}), act: async p => {
    // Drawn again, the page keeps its place and what was typed.
    await p.getByLabel('Code from the page').fill('a-made-up'); await boxCard(p).evaluate(e => e.scrollIntoView());
    if (!await p.evaluate(() => { const at = document.querySelector('.pg').scrollTop; openSettings(); return at > 0 && document.querySelector('.pg').scrollTop === at && document.querySelector('.step input').value === 'a-made-up' })) throw new Error('drawn again, the page lost its place or what was typed');
  }},
  'settings-signing-sent': {at: 'settings', on: 'window', data: signing({a2: {paste: true}}), act: async p => { await p.getByLabel('Code from the page').fill('a-made-up-code'); await press('Continue')(p); await to('Checking the code')(p); if (!await boxCard(p).evaluate(e => e.open)) throw new Error('it is folded') }},
  'settings-signing-code': {at: 'settings', on: 'window', data: signing({a3: {code: 'ABCD-EFGHI'}}), act: boxSays(true, ['signing in', 'Type this code'])},
  'settings-signing-problem': {at: 'settings', on: 'window', data: signing({a2: {paste: true, problem: 'The sign-in did not finish. OAuth error: the code is not valid or it was used before'}}), act: boxSays(true, ['sign-in went wrong', 'Try again'])},
  'settings-signed-out': {at: 'settings', data: d => { for (const a of [d.app.accounts[1], d.state.computers[0].accounts[1]]) Object.assign(a, {signedIn: false, models: [], limits: [], problem: 'The sign-in of this account ended. Sign in again.'}) }, act: account('agents')},
  'settings-own-models': {at: 'settings', on: 'window', act: async p => { await p.getByRole('combobox', {name: 'Kind of account'}).selectOption('own'); await to('Add an account')(p) }},
  'settings-model-off': {at: 'settings', data: runs('off'), act: account('own server')},
  'settings-model-starting': {at: 'settings', data: runs('starting'), act: account('own server')},
  'settings-model-on': {at: 'settings', data: runs('on'), act: async p => { if (await p.getByText('How it starts').count()) await p.getByText('How it starts').click(); await account('own server')(p) }},
  'settings-model-outside': {at: 'settings', data: runs('outside'), act: account('own server')},
  'settings-model-wrong': {at: 'settings', data: runs('off', 'It stopped by itself. Start its file by hand once to see why.'), act: account('own server')},
  'settings-model-changed': {at: 'settings', on: 'window', data: runs('off', '', true), act: account('own server')},
  'session-model-off': {at: 's/s5', data: runs('off')},
  'session-model-starting': {at: 's/s5', data: runs('starting')},
  'new-model-off': {at: addr('new', notes), data: runs('off'), pick: {model: 'own-model', effort: ''}},
  'new-model-not-listed': {at: addr('new', root), data: runs('off', 'It stopped by itself. Start its file by hand once to see why.')},
  'settings-far': {at: 'settings', on: 'window', both: true, data: d => { d.app.far = d.state.computers[0].far = true }, act: async p => { await to('Use from sessions')(p); await says(p, 'main', LEAVES) }},
  'settings-far-off': {at: 'settings', on: 'window', act: async p => { await to('Use from sessions')(p); if (await p.getByText(LEAVES).count()) throw new Error('it is off already') }},
  // Where a folder stays that no session has any more.
  'settings-left': {both: true, at: 'settings', data: withBare(d => { d.state.computers[0].left = ['a1b2c3d4', 'pictures'].map(x => bareAt(x)) }), act: async p => { await says(p, 'main', 'Folders without a session on desktop', bareAt('a1b2c3d4'), 'or you made it yourself'); await to('Folders without a session')(p) }},
  'settings-left-many': {at: 'settings', data: withBare(oneComputer, d => { d.state.computers[0].left = [...Array(63)].map((_, i) => 'C:\\Users\\somebody-with-a-very-long-name-for-a-home-folder\\workmate-sessions\\' + String(i).padStart(8, 'a')) }), act: async p => { await says(p, 'main', 'And 13 more.'); await to('And 13 more.')(p) }},
  'settings-left-away': {at: 'settings', data: withBare(d => { d.state.computers[1].left = [bareAt('a1b2c3d4', 'c2')] }), act: async p => { await says(p, 'main', 'Folders without a session on laptop', 'This is as it was at 10:20.'); await to('Folders without a session')(p) }},
  // A session without a folder: where it works, and why it cannot go on.
  'session-bare': {both: true, at: 's/n3cccccc', data: withBare(), act: async p => { await says(p, '#head', 'no folder', '● desktop'); if (!await p.locator('#head dl').isVisible()) await p.locator('#head summary', {hasText: 'No folder'}).click(); await says(p, '#head', bareAt('n3cccccc'), 'which Workmate made for it') }},
  'session-bare-one': {at: 's/n3cccccc', data: withBare(oneComputer), act: async p => { await says(p, '#head', 'computer', 'no folder'); if (/desktop/.test(await p.locator('body').innerText())) throw new Error('the name of the only computer shows') }},
  'session-bare-ask': {both: true, at: 's/n1aaaaaa', data: withBare(homeLinked), talk: asks({kinds: ['run npm test']}), act: async p => { await p.getByRole('button', {name: 'Approve for this session'}).waitFor(); if (await p.getByText(/always/i).count()) throw new Error('it offers always') }},
  'session-bare-not-on': {both: true, at: 's/n3cccccc', data: withBare(apart([])), act: async p => { await says(p, '#head', 'This is not switched on yet'); await modelNow(p, 'Opus 5.6'); if (await p.getByRole('button', {name: 'Open Settings'}).count() !== +(p.viewportSize().width > 700)) throw new Error('the button to Settings') }},
  'session-bare-account': {at: 's/n3cccccc', data: withBare(apart(['a4'])), act: p => says(p, '#head', 'Its account may not do this any more. Choose another model below')},
  'session-bare-lost': {both: true, at: 's/n3cccccc', data: withBare(d => { d.state.computers[0].missing = [bareAt('n3cccccc')] }), act: p => says(p, '#head', 'Its folder is not found.', 'is not there any more, so this session cannot go on.')},
  'session-bare-away': {at: 's/n1aaaaaa', data: withBare(gone(NOW - 100 * MIN)), act: p => says(p, '#head', 'desktop is not reachable. You see how it was at 10:20. Work that was busy there may go on.')},
  'session-bare-delete': {both: true, at: 's/n3cccccc', data: withBare(), act: async p => { await p.getByRole('button', {name: 'Diagnostics, archive or delete'}).click(); await p.getByRole('dialog').getByRole('button', {name: 'Archive'}).waitFor(); if (await p.evaluate(() => !APP) && !/If its folder is empty, that goes too\. With something in it, it stays: C:/.test(await p.getByRole('dialog').innerText())) throw new Error('it does not say what stays') }},
  'archived-bare': {at: 'archived', data: withBare(d => { d.state.sessions.find(s => s.id === 'n3cccccc').archived = true }), act: async p => { const one = putRows(p).filter({hasText: 'Look why it starts slowly'}); await one.getByText('no folder · desktop').waitFor(); await one.getByRole('button', {name: 'Take back'}).waitFor(); if (await one.getByText('not linked').count()) throw new Error('it says that its folder is not linked') }},
  // Without a folder: off until a person ticks accounts. The ones that may work in each linked folder are ticked beforehand.
  'settings-apart-off': {at: 'settings', on: 'window', both: true, data: apart([]), act: p => apartIs(p, {says: ['Off. A session always starts in a folder.'], not: ['Which accounts', 'Change']})},
  'settings-apart-choosing': {at: 'settings', on: 'window', both: true, data: d => { apart([])(d); d.app.folders[2].who.a2 = rule('no', 'no', 'no', 'no', 'no') }, act: async p => {
    await apartKey(p, OPENS).click(); await apartIs(p, {ticked: ['personal', 'ChatGPT', 'own server'], says: [WORDS, FIRST, AROUND, 'may not work in notes']});
    await apartRow(p).locator('.opt', {hasText: 'ChatGPT'}).click(); await drawn(p); await p.evaluate(() => again()); await apartIs(p, {ticked: ['personal', 'own server']});
    if (JSON.stringify(await posts(p, '/app/apart', () => apartKey(p, 'Switch on').click(), true)) !== '{"accounts":["a1","a4"]}') throw new Error('it sends other accounts'); await p.locator('#note').evaluate(e => { e.hidden = true }); await apartIs(p, {ticked: ['personal', 'own server']});
  }},
  'settings-apart-nobody': {at: 'settings', on: 'window', data: apart([]), act: async p => {
    await apartKey(p, OPENS).click(); for (const b of await apartRow(p).locator('.opt').all()) await b.click(); await apartIs(p, {ticked: [], says: ['Choose at least one account.']}); if (await apartKey(p, 'Switch on').isEnabled()) throw new Error('it goes on for nobody');
  }},
  'settings-apart-cancel': {at: 'settings', on: 'window', data: apart([]), act: async p => { await apartKey(p, OPENS).click(); await apartKey(p, 'Cancel').click(); await apartIs(p, {not: ['Which accounts']}); if (await p.evaluate(() => document.activeElement.dataset.k) !== 'apart') throw new Error('the focus is lost') }},
  'settings-apart-on': {at: 'settings', on: 'window', both: true, data: apart(['a1', 'a4']), act: p => apartIs(p, {on: true, says: ['On, for personal and own server.', 'No folder'], not: ['Which accounts']})},
  'settings-apart-change': {at: 'settings', on: 'window', data: apart(['a1', 'a4']), act: async p => { await apartRow(p).getByRole('button', {name: 'Change which'}).click(); await apartIs(p, {on: true, ticked: ['personal', 'own server'], says: ['Save']}) }},
  // What was typed elsewhere stays through the whole step, and the focus goes along with it.
  'settings-apart-typed-stays': {at: 'settings', on: 'window', data: apart([]), act: async p => {
    const name = p.getByLabel('Name of the account'), still = async (what, key) => { if (await name.inputValue() !== 'half a na') throw new Error('what was typed is gone after ' + what); const at = await p.evaluate(() => document.activeElement.dataset.k); if (key && at !== key) throw new Error(`the focus is at ${at} after ${what}`) };
    await name.fill('half a na'); await apartKey(p, OPENS).click(); await still('opening', 'apart-title');
    await apartRow(p).locator('.opt', {hasText: 'ChatGPT'}).click(); await still('a tick', 'may/a3'); await apartKey(p, 'Cancel').click(); await still('Cancel', 'apart');
    await apartKey(p, OPENS).click(); await posts(p, '/app/apart', () => apartKey(p, 'Switch on').click()); await p.waitForFunction(() => !document.querySelector('[data-k="apart-title"]')); await still('Switch on');
  }},
  // What is at work stops: a person hears that first.
  'settings-apart-stops': {at: 'settings', on: 'window', data: d => { apart(['a1', 'a4'])(d); d.state.sessions.push(...bareWork()) }, act: async p => {
    const said = []; p.on('dialog', d => { said.push(d.message()); return d.dismiss() }); await apartKey(p, OPENS).click(); await p.waitForTimeout(100);
    if (!/^Switch off sessions without a folder\?\n\nThis stops 2 running sessions\./.test(said.join())) throw new Error('it asks: ' + said); await apartIs(p, {on: true});
  }},
  'settings-apart-sandbox': {at: 'settings', on: 'window', data: apart([], 'sandbox'), act: async p => { await apartIs(p, {says: ['Off. Agents only work in the sandbox on this computer.']}); if (await apartKey(p, OPENS).isEnabled()) throw new Error('it can go on') }},
  'settings-apart-ask': {at: 'settings', on: 'window', data: apart([], 'ask'), act: async p => { await apartKey(p, OPENS).click(); await apartIs(p, {says: [WORDS, 'Agents here ask first, ' + ASKED, AROUND], not: [FIRST]}) }},
  'settings-apart-not-chosen': {at: 'settings', on: 'window', data: apart([], 'auto', false), act: async p => { await apartKey(p, OPENS).click(); await apartIs(p, {says: ['Agents here ask first until you choose on top of this page how they work, ' + ASKED], not: [FIRST]}) }},
  // A linked folder around these sessions, such as the home folder, says something else than the choice for the computer. The app tells for whom.
  'settings-apart-around': {at: 'settings', on: 'window', both: true, data: d => { apart([], 'ask')(d); homeAuto(d) }, act: async p => {
    const tick = name => apartRow(p).locator('.opt', {hasText: name}).click(), ASK = 'Agents here ask first';
    await apartKey(p, OPENS).click(); await apartIs(p, {says: ['Agents here go on by themselves for personal, so nobody looks first. For the others they ask first, ' + ASKED], not: [ASK, FIRST]});
    await tick('personal'); await apartIs(p, {ticked: ['agents', 'ChatGPT', 'own server'], says: [ASK + ', ' + ASKED], not: ['go on by themselves']});
    for (const x of ['agents', 'ChatGPT', 'own server']) await tick(x); await tick('personal'); await apartIs(p, {ticked: ['personal'], says: [FIRST], not: ['ask first']});
    await tick('agents'); await apartIs(p, {ticked: ['personal', 'agents'], says: ['go on by themselves for personal, so nobody looks first. For agents they ask first, ' + ASKED], not: [ASK, FIRST]});
  }},
  'settings-apart-around-asks': {at: 'settings', on: 'window', data: d => { apart([])(d); homeAsks(d) }, act: async p => { await apartKey(p, OPENS).click(); await apartIs(p, {ticked: ['personal', 'agents', 'own server'], says: ['go on by themselves for personal and own server, so nobody looks first. For agents they ask first, ' + ASKED], not: [FIRST]}) }},
  'settings-apart-one': {at: 'settings', on: 'window', data: d => { d.app.accounts = d.app.accounts.slice(0, 1); apart([])(d) }, act: async p => { await apartKey(p, OPENS).click(); await apartIs(p, {ticked: ['personal']}) }},
  'settings-apart-ten': {at: 'settings', on: 'window', data: d => { d.app.accounts.push(...['the account of the bakery with a name that is really too long', 'Seat 3', 'Seat 4', 'Seat 5', 'Seat 6', 'Seat 7'].map((name, i) => ({...d.app.accounts[0], id: 'b' + i, name, ...(i === 3 && {signedIn: false})}))); apart([])(d) }, act: async p => { await apartKey(p, OPENS).click(); await apartIs(p, {says: ['not signed in']}) }},
  'settings-apart-ten-on': {at: 'settings', on: 'window', data: d => { d.app.accounts.push(...['the account of the bakery with a name that is really too long', 'Seat 3', 'Seat 4', 'Seat 5', 'Seat 6', 'Seat 7'].map((name, i) => ({...d.app.accounts[0], id: 'b' + i, name}))); apart(d.app.accounts.map(a => a.id))(d) }, act: p => apartIs(p, {on: true})},
  'settings-apart-older': {at: 'settings', on: 'window', data: apart(undefined), act: async p => { await to('Use from sessions')(p); if (await apartRow(p).count()) throw new Error('an app that does not know it has the switch') }},
  'settings-files': {at: 'settings', data: d => { d.state.files = [{id: 'f1', folder: 'webshop', name: 'a-report-with-a-name-that-is-really-long-and-goes-on.pdf', size: 2400000, at: NOW - 5 * MIN, by: 'desktop'}, {id: 'f2', folder: 'notes', name: 'plan.md', size: 900, at: NOW - 90 * MIN, by: 'phone', own: true}] }, act: to('Shared files')},
  'shared-page': {at: 's/s2', data: pages, talk: sharing},
  'shared-page-deleted': {at: 's/s2', talk: sharing},
  'shared-page-list': {at: 'settings', data: pages, act: to('Shared files')},
  'preview': {at: 's/s2', data: pages, talk: sharing, act: opened},
  'preview-wide': {at: 's/s2', on: 'window', width: 1700, data: pages, talk: sharing, act: opened},
  'preview-full': {at: 's/s2', data: pages, talk: sharing, act: async p => {
    await opened(p); await press('Full screen')(p); await press('Smaller')(p);
    if (await p.evaluate(() => document.body.classList.contains('full'))) throw new Error('it stays full');
    await press('Full screen')(p); await p.getByRole('button', {name: 'Smaller'}).waitFor();
    if (await p.locator('#side, #sub, #threads, main').evaluateAll(l => l.some(e => e.checkVisibility()))) throw new Error('something is beside a page in full screen');
  }},
  'preview-escape': {at: 's/s2', data: pages, talk: sharing, act: async p => {
    // Out of full screen first, and then out of the preview, also from in the page.
    await opened(p); await press('Full screen')(p); await p.keyboard.press('Escape'); await p.getByRole('button', {name: 'Full screen'}).waitFor();
    await p.keyboard.press('Escape'); await p.locator('#pre').waitFor({state: 'hidden'});
  }},
  'preview-asks': {at: 's/s1', data: pages, talk: [...asks(), ...sharing.slice(1)], act: opened},
  'preview-gone': {at: 's/s2', act: async p => { await p.evaluate(() => go('s/s2?page/webshop/gone.html')); await p.getByText('not there any more').waitFor() }},
  'settings-files-empty': {at: 'settings', act: to('Shared files')},
  'desk-ask-session': {at: 's/s3', data: d => { onDesk()(d); d.state.sessions[2].state = 'asking' }, talk: deskRest(deskAsk), act: async p => { await p.getByRole('button', {name: 'Approve for 10 minutes'}).waitFor(); await p.getByRole('button', {name: 'Approve for the rest of this session'}).waitFor() }},
  'desk-ask-hours': {at: 's/s3', data: d => { onDesk()(d); d.state.sessions[2].state = 'asking' }, talk: deskRest(deskAsk), act: async p => {
    const n = p.getByLabel('Hours'); await n.fill('30'); if (await p.getByRole('button', {name: 'Choose 1 to 24 hours'}).isEnabled()) throw new Error('30 hours can be approved');
    await n.fill('5'); await p.getByRole('button', {name: 'Approve for 5 hours'}).waitFor();
  }},
  'desk-given-hours': {at: 's/s3', talk: deskRest(deskDone).map(([kind, more]) => [kind, kind === 'answer' ? {...more, minutes: 120, keep: 'session'} : more]), act: async p => { await p.getByText('Text Editor, for 2 hours').waitFor() }},
  'desk-ask-session-long': {at: 's/s3', data: d => { onDesk()(d); d.state.sessions[2].state = 'asking' }, talk: deskRest(deskAsk, 'A program with a really long name for a title of a window')},
  'desk-given-session': {at: 's/s3', talk: deskRest(deskDone).map(([kind, more]) => [kind, kind === 'answer' ? {...more, minutes: undefined, keep: 'session'} : more]), act: async p => { await p.getByText('Text Editor, for the rest of this session').waitFor() }},
  'desk-ask': {at: 's/s3', data: d => { onDesk()(d); d.state.sessions[2].state = 'asking' }, talk: deskAsk, act: press('30 minutes')},
  'desk-live': {at: 's/s3', data: using('live'), talk: deskTalk, act: async p => { if (await p.evaluate(() => APP)) { if (await p.locator('.desk img').isVisible() || await p.getByRole('button', {name: 'Full screen'}).count()) throw new Error('the window shows its own screen') } else await seen(p) }},
  'desk-live-far': {at: 's/s7', on: 'window', data: using('live', {}, 's7'), talk: deskTalk, act: async p => { await p.getByText('only shows on a device that may approve').waitFor(); if (await p.locator('.desk img').isVisible() || await p.getByRole('button', {name: 'Full screen'}).count()) throw new Error('a computer that runs agents shows the screen of another') }},
  'desk-live-long': {at: 's/s3', data: using('live', {now: long + ' ' + long, program: 'A program with a really long name for a title of a window'}), talk: deskTalk},
  'desk-full': {at: 's/s3', on: 'phone', data: using('live'), talk: deskTalk, act: async p => { await inFull(p); await onlyScreen(p); await press('Back')(p); await p.locator('.cmp').waitFor(); await inFull(p); await p.keyboard.press('Escape'); await p.locator('.cmp').waitFor(); await inFull(p); await p.goBack(); await p.locator('.cmp').waitFor(); await inFull(p) }},
  // Leaving full screen takes the browser a moment. Who opens it again within that has it, and has the whole screen.
  'desk-full-again': {at: 's/s3', on: 'phone', data: using('live'), talk: deskTalk, act: async p => {
    await inFull(p); await p.waitForFunction(() => document.fullscreenElement);
    await p.evaluate(() => { window.went = []; document.addEventListener('fullscreenchange', () => window.went.push(!!document.fullscreenElement)); fullDesk(false); fullDesk(true) });
    await p.waitForFunction(() => window.went.at(-1)); if (!await p.evaluate(() => document.body.classList.contains('desk'))) throw new Error('it closed again'); await onlyScreen(p);
    await press('Back')(p); await p.locator('.cmp').waitFor();
    // Who leaves it with a key or a gesture of the browser itself does close it.
    await p.waitForFunction(() => !document.fullscreenElement); await inFull(p); await p.waitForFunction(() => document.fullscreenElement); await p.evaluate(() => document.exitFullscreen()); await p.locator('.cmp').waitFor();
  }},
  'desk-full-far': {at: 's/s7', on: 'phone', width: 1600, data: using('live', {}, 's7'), talk: deskTalk, act: async p => { await p.locator('#sub').waitFor(); await inFull(p); await onlyScreen(p) }},
  'desk-full-wide': {at: 's/s3', on: 'phone', width: 844, height: 390, data: using('live'), talk: deskTalk, act: inFull},
  'desk-full-ask': {at: 's/s3', on: 'phone', data: d => { using('live')(d); d.state.sessions[2].state = 'asking' }, talk: [...deskTalk, ['ask', {id: 'q9', tool: 'Bash', text: 'npm test', detail: 'npm test -- --run order-button\nin ' + shop}]], act: async p => { await inFull(p); await p.getByRole('button', {name: 'Approve', exact: true}).waitFor() }},
  'desk-full-paused': {at: 's/s3', on: 'phone', data: using('paused'), talk: deskTalk, act: inFull},
  'desk-held-ask': {at: 's/s1', on: 'window', data: using('live'), talk: asks(), act: async p => { await p.getByText('Approve it on your phone').waitFor(); if (await p.getByRole('button', {name: 'Approve', exact: true}).count()) throw new Error('the window approves while an agent has the mouse') }},
  'desk-paused': {at: 's/s3', data: using('paused'), talk: deskTalk},
  // Not everything that lets the task wait is a person at the computer.
  ...Object.fromEntries(Object.entries({front: 'another window came to the front', answer: 'DeskDive gave no answer', broke: 'the connection with the server broke'}).map(([name, now]) => ['desk-paused-' + name, {at: 's/s3', data: d => { using('paused', {now, asks: true})(d); d.state.sessions[2].need = {kind: 'ask', seq: 9} }, talk: deskTalk, act: async p => { await p.locator('.desk > b', {hasText: 'Paused: ' + now}).waitFor(); await p.locator('.now:not(.below)', {hasText: 'Paused: ' + now}).waitFor(); if (await p.getByText('somebody uses').count()) throw new Error('it says that a person is there') }}])),
  // In the list it is a question. A pause by a person there is none, and neither is what an older server says.
  'desk-asks-list': {both: true, width: 1200, data: d => { using('paused', {now: 'another window came to the front', asks: true})(d); d.state.sessions[2].need = {kind: 'ask', seq: 9} }, act: async p => {
    await folder('webshop')(p); const row = p.locator('#in .row', {hasText: 'Look at the slow start page'}), is = word => row.locator('.st', {hasText: word}).waitFor(); await is('asks you');
    const now = need => p.evaluate(need => on.session({...rowOf('s3'), need}), need); await now(undefined); await is('working'); await now({kind: 'ask', seq: 9}); await is('asks you');
  }},
  'desk-asks-column': {at: 's/m0', both: true, width: 1500, data: d => { chain('running', 's3')(d); using('paused', {now: 'another window came to the front', asks: true})(d); Object.assign(d.state.sessions.find(s => s.id === 's3'), {need: {kind: 'ask', seq: 9}, now: doing(12, 'Bash', 'Run the tests', 14)}) }, talk: leadTalk, act: async p => {
    if (!await p.locator('#crew').isVisible()) await p.getByRole('button', {name: /^Who works/}).click();
    const row = p.locator('#crew .job', {hasText: 'Look at the slow start page'}); await row.locator('.st.asking').waitFor(); await row.getByText('Paused: another window came to the front').waitFor();
  }},
  'desk-stuck': {at: 's/s3', data: using('stuck'), talk: deskTalk},
  'desk-review': {at: 's/s3', data: using('review'), talk: deskTalk},
  // What somebody pressed did not arrive yet. The line goes away as soon as it does.
  'desk-unheard': {at: 's/s3', both: true, data: using('live', {unheard: 'stop'}), talk: deskTalk, act: async p => {
    const late = p.getByRole('status').filter({hasText: 'desktop does not answer. Stop did not arrive yet, and goes on trying.'}), now = unheard => p.evaluate(unheard => on.desk({session: 's3', desk: {...state.desktops.s3, unheard}}), unheard);
    await late.waitFor(); await now(undefined); await late.waitFor({state: 'detached'}); await now('stop'); await late.waitFor();
    if (!await p.getByRole('button', {name: 'Stop using the desktop'}).isEnabled()) throw new Error('Stop cannot be pressed again');
  }},
  'desk-unheard-long': {at: 's/s3', data: d => { using('paused', {unheard: 'resume'})(d); d.state.computers[0].name = 'a-computer-with-a-name-that-is-really-too-long-for-a-phone' }, talk: deskTalk, act: p => p.getByText('Go on did not arrive yet').waitFor()},
  'desk-full-unheard': {at: 's/s3', on: 'phone', data: using('live', {unheard: 'stop'}), talk: deskTalk, act: async p => { await inFull(p); await p.getByText('Stop did not arrive yet').waitFor() }},
  'desk-taken': {at: 's/s3', data: using('taken', {by: 's1', shot: 0}), talk: deskTalk.slice(0, 2)},
  'desk-over': {at: 's/s3', data: using('over', {shot: 0}), talk: deskTalk},
  'desk-given': {at: 's/s3', talk: deskDone, act: given},
  'desk-given-long': {at: 's/s3', talk: deskDone.map(([kind, more]) => [kind, kind === 'ask' ? {...more, text: 'A program with a really long name for a title of a window'} : more]), act: given},
  'desk-ended': {at: 's/s3', data: using('ended', {shot: 0}), talk: deskTalk},
  ...Object.fromEntries(Object.entries({
    off: [{has: true, on: false}, ['Off. Switch it on to try the first part'], 'Off'],
    on: [{has: true, on: true}, ['On. Agents that start directly on this computer run in a small program beside Workmate.'], 'On'],
    without: [{has: false, on: false}, ['This build of Workmate lacks the program for it, so nothing changes.']],
    'without-on': [{has: false, on: true}, ['This build of Workmate lacks the program for it'], 'On'], // switched on in another build
    problem: [{has: true, on: true, problem: 'open C:\\Users\\me\\AppData\\Roaming\\workmate\\holder\\workmate-holder-0123456789abcdef.exe: Access to the file is denied, because a virus scanner or another program on this computer has it open and does not let go of it.'}, ['That does not work now, so agents start the usual way: open C:', 'does not let go of it.'], 'On', 'Try again'],
  }).flatMap(([name, [through, words, key, again]]) => [['', undefined], ['-narrow', 360]].map(([more, width]) => ['settings-through-' + name + more, {at: 'settings', on: 'window', both: true, width, data: d => { d.app.through = through }, act: async p => {
    const row = p.locator('.it', {hasText: THROUGH}), text = (await row.innerText()).replace(/\s+/g, ' '), keys = await row.getByRole('button').allInnerTexts();
    for (const t of ['A trial that is not finished: during an update sessions still stop or pause, as before.', ...words]) if (!text.includes(t)) throw new Error(`it does not say: ${t}: ${text}`);
    if (keys.join() !== [again, key].filter(Boolean).join()) throw new Error('its buttons are ' + keys);
    if (key && await row.getByRole('button', {name: THROUGH}).getAttribute('aria-pressed') !== String(through.on)) throw new Error('the switch says something else');
    await row.evaluate(e => e.scrollIntoView({block: 'center'}));
  }}]))),
  'settings-through-press': {at: 'settings', on: 'window', data: d => { d.app.through = {has: true, on: false} }, act: async p => {
    await p.evaluate(() => { const real = fetch; window.fetch = (url, o) => url === '/app/through' ? (app.through = {...app.through, ...JSON.parse(o.body)}, Promise.resolve(new Response(null, {status: 204}))) : url === '/app/status' ? Promise.resolve(new Response(JSON.stringify(app))) : real(url, o) });
    const key = p.getByRole('button', {name: THROUGH}), is = on => p.waitForFunction(([name, on]) => document.querySelector(`#main [aria-label="${name}"], main [aria-label="${name}"]`)?.getAttribute('aria-pressed') === on, [THROUGH, String(on)]);
    await key.click(); await is(true); await key.click(); await is(false); await key.click(); await is(true); await key.evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'settings-through-phone': {at: 'settings', on: 'phone', data: d => { d.app.through = {has: true, on: true} }, act: async p => { if (await p.getByText(THROUGH).count()) throw new Error('a phone shows the switch of another computer') }},
  'settings-through-none': {at: 'settings', on: 'window', act: async p => { if (await p.getByText(THROUGH).count()) throw new Error('it shows where agents cannot be held') }},
  ...Object.fromEntries(Object.entries({
    first: [{list: []}, ['A key change puts the new key in one of these. Add one first.'], ['Add a vault']],
    form: [{list: []}, ['A token that reaches more is refused.', 'this is shielded and not private'], ['Add and try', 'Cancel'], async p => { await p.getByRole('button', {name: 'Add a vault'}).click(); if (await p.getByLabel('Token of the service account').getAttribute('type') !== 'password' || await p.getByLabel('New password').getAttribute('type') !== 'password') throw new Error('what is typed shows') }],
    'form-sandbox': [{list: [], word: false}, ['A token that reaches more is refused.'], ['Add and try', 'Cancel'], async p => { await p.getByRole('button', {name: 'Add a vault'}).click(); if (await p.getByLabel('New password').count()) throw new Error('it asks a password where no agent works directly') }],
    list: [{}, ['It worked 5m ago.', 'with your password too', 'and only reads in “Key makers”', 'It does not work: 1Password cannot be reached now', 'Not tried yet.', 'Workmate removes it.'], ['Try Example keys', 'Remove Example keys', 'Try ' + VAULT, 'Remove ' + VAULT, 'Try Third', 'Remove Third', 'Add a vault']],
    word: [{}, [], ['Remove Example keys', 'Try it', 'Cancel', 'Try ' + VAULT, 'Remove ' + VAULT, 'Try Third', 'Remove Third', 'Add a vault'], async p => { await p.getByRole('button', {name: 'Try Example keys'}).click(); await p.getByLabel('Password of Example keys').fill('made-up') }],
    busy: [{busy: 'trying'}, ['A made-up value goes in, comes back and is removed'], ['Try Example keys', 'Remove Example keys', 'Try ' + VAULT, 'Remove ' + VAULT, 'Try Third', 'Remove Third', 'Add a vault']],
    fetching: [{busy: 'fetching', list: []}, ['The program that uses the vault is being fetched'], ['Add a vault']],
    without: [{has: false}, ['This version of Workmate has no program that uses vaults.'], ['Remove Example keys', 'Remove ' + VAULT, 'Remove Third']],
  }).flatMap(([name, [vaults, words, keys, act]]) => [['', undefined], ['-narrow', 360]].map(([more, width]) => ['settings-vault-' + name + more, {at: 'settings', on: 'window', both: true, width, data: d => { d.app.vaults = {has: true, word: true, busy: '', list: vaultList, ...vaults} }, act: async p => {
    await act?.(p);
    const rows = p.locator('.it', {hasText: /1Password, “|Vaults for new keys/}), text = (await rows.allInnerTexts()).join(' ').replace(/\s+/g, ' '), have = await rows.getByRole('button').evaluateAll(l => l.map(b => b.getAttribute('aria-label') || b.textContent));
    for (const t of words) if (!text.includes(t)) throw new Error(`it does not say: ${t}: ${text}`);
    if (have.join() !== keys.join()) throw new Error('its buttons are ' + have);
    await rows.last().evaluate(e => e.scrollIntoView({block: 'end'}));
  }}]))),
  // What is sent, what stays after a mistake, and what is gone after a yes.
  'settings-vault-press': {at: 'settings', on: 'window', data: d => { d.app.vaults = {has: true, word: true, busy: '', list: []} }, act: async p => {
    await p.evaluate(() => { const real = fetch; window.sentThere = []; window.fetch = async (url, o) => {
      if (url === '/app/status') return new Response(JSON.stringify(app));
      if (!/^\/app\/vaults/.test(url)) return real(url, o);
      window.sentThere.push([o.method, url, o.body].filter(Boolean).join(' ')); const q = o.body && JSON.parse(o.body);
      if (o.method === 'DELETE') { app = {...app, vaults: {...app.vaults, list: []}}; return new Response(null, {status: 204}) }
      if (q.token === 'ops_wide') return new Response('this token reaches more vaults than you named, so Workmate does not use it; make a service account for only those', {status: 400});
      app = {...app, vaults: {...app.vaults, list: [{id: 'v1', name: 'Example keys', word: true, tried: Date.now()}]}}; return new Response(null, {status: 204});
    } });
    const field = name => p.getByLabel(name, {exact: true}), press = name => p.getByRole('button', {name, exact: true}).click(), sent = async want => { await p.waitForTimeout(150); const all = await p.evaluate(() => window.sentThere); if (all.at(-1) !== want) throw new Error('sent: ' + all) };
    await press('Add a vault'); await field('Name of the vault').fill('Example keys'); await field('Token of the service account').fill('ops_wide'); await field('New password').fill('a made-up password'); await press('Add and try');
    await sent('POST /app/vaults {"name":"Example keys","reads":"","token":"ops_wide","password":"a made-up password"}'); await p.getByText('reaches more vaults than you named').waitFor();
    if (await field('Name of the vault').inputValue() !== 'Example keys') throw new Error('the name is gone after a mistake');
    if (await field('Token of the service account').inputValue() || await field('New password').inputValue()) throw new Error('a sign-in stays after a mistake');
    await field('New password').fill('a made-up password'); await field('Token of the service account').fill('ops_right'); await press('Add and try'); await p.getByText('It worked just now.').waitFor();
    if (await field('Token of the service account').count()) throw new Error('the form is still there');
    await press('Try Example keys'); await field('Password of Example keys').fill('a made-up password'); await press('Try it'); await sent('POST /app/vaults/v1/try {"password":"a made-up password"}');
    if ((await p.evaluate(() => JSON.stringify({...localStorage}) + document.body.innerHTML)).match(/ops_right|a made-up password/)) throw new Error('the page keeps a sign-in');
    const said = []; p.once('dialog', d => { said.push(d.message()); return d.accept() }); await press('Remove Example keys'); await sent('DELETE /app/vaults/v1');
    if (!said[0]?.includes('The vault itself and what is in it stay.')) throw new Error('it asks: ' + said);
    await p.getByRole('button', {name: 'Add a vault'}).evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'settings-vault-phone': {at: 'settings', on: 'phone', data: d => { d.app.vaults = {has: true, word: true, busy: '', list: vaultList} }, act: async p => { if (await p.getByText('Vaults for new keys').count()) throw new Error('a phone shows the vaults of another computer') }},
  'settings-vault-none': {at: 'settings', on: 'window', act: async p => { if (await p.getByText('Vaults for new keys').count()) throw new Error('it shows vaults before there is a program for them') }},
  // ---- Which local models may work privately ----
  ...Object.fromEntries(Object.entries({
    list: [{}, ['Nothing uses this yet', 'What Workmate cannot see', 'own server · http://localhost:8080 On this computer.', 'Off until you switch it on.', 'Its address changed since you switched it on, so it is off again.', 'On another computer that you called your own: models.example.net.', 'It may not work privately now: the file that starts this model cannot be read.', 'What starts it changed', 'Its address came to lead to another computer or network since you switched it on, so it is off again.']],
    here: [{url: 'http://localhost:8081', seen: 'x'}, ['This address is on this computer', 'can pass on what it gets'], 'example-12b-q8', ['Switch on', 'Cancel']],
    away: [{url: 'https://models.example.net', on: 'models.example.net', seen: 'x'}, ['This is another computer: models.example.net', 'Go on only if that computer is your own.', 'checks its certificate'], 'example-12b-q8', ['It is my own, switch on', 'Cancel']],
    near: [{url: 'http://tower:8080', on: 'tower', seen: 'x'}, ['This is another computer: tower', 'only over its own network, and never another computer that gets this name or address later.'], 'example-12b-q8', ['It is my own, switch on', 'Cancel']],
    long: [{url: 'https://' + PRIVATES[4].url.slice(8), on: PRIVATES[4].url.slice(8), seen: 'x'}, ['This is another computer: '], PRIVATES[4].model, ['It is my own, switch on', 'Cancel']],
    refused: [{url: 'http://192.0.2.7:8080', on: '192.0.2.7', problem: 'another computer is only reached with https, or over the network of Workmate itself', seen: 'x'}, ['It stays off: another computer is only reached with https'], 'example-12b-q8', ['Close']],
    unknown: [{url: 'http://nowhere.example', problem: 'Workmate cannot find out on which computer this address is', seen: 'x'}, ['This model cannot be switched on', 'It stays off: Workmate cannot find out'], 'example-12b-q8', ['Close']],
  }).flatMap(([name, [about, words, model, keys]]) => [['', undefined], ['-narrow', 360]].map(([more, width]) => ['settings-private-' + name + more, {at: 'settings', on: 'window', both: true, width, data: d => { d.app.ticks = clone(PRIVATES) }, act: async p => {
    await privateApp(p, about); if (model) { await maySwitch(p, model).click(); await p.locator('[data-k=tick-ask]').waitFor() }
    await says(p, 'main', ...words);
    if (model) {
      const step = p.getByRole('group', {name: `May ${model} work privately?`}), have = await step.getByRole('button').allInnerTexts(); if (have.join() !== keys.join()) throw new Error('its buttons are ' + have);
      if (!await step.locator('b').evaluate(e => e === document.activeElement)) throw new Error('the question does not have the focus');
      await step.evaluate(e => e.scrollIntoView({block: 'center'}));
    } else await p.getByText(PRIVATELY).evaluate(e => e.scrollIntoView());
  }}]))),
  // Only with the keyboard: look, leave, look again, switch on and off. A no says why, and changes nothing.
  'settings-private-keys': {at: 'settings', on: 'window', data: d => { d.app.ticks = clone(PRIVATES) }, act: async p => {
    await privateApp(p, {url: 'http://tower:8080', on: 'tower', seen: 'as-it-was'});
    const key = maySwitch(p, 'example-12b-q8'), focused = async what => { await p.waitForTimeout(100); const now = await p.evaluate(() => document.activeElement.getAttribute('aria-label') || document.activeElement.textContent); if (now !== what) throw new Error(`the focus is on ${now}, not on ${what}`) };
    const sent = async (...want) => { const all = await p.evaluate(() => window.sentThere.splice(0)); if (all.join('\n') !== want.join('\n')) throw new Error('sent: ' + all) }, pressed = async on => { if (await key.getAttribute('aria-pressed') !== String(on)) throw new Error('the switch is not ' + on) };
    const look = 'GET /app/accounts/a4/private?model=example-12b-q8';
    await key.focus(); await p.keyboard.press('Enter'); await focused('This is another computer: tower'); await sent(look); await pressed(false);
    await p.keyboard.press('Tab'); await focused('It is my own, switch on'); await p.keyboard.press('Tab'); await focused('Cancel'); await p.keyboard.press('Enter'); await focused('example-12b-q8 may work privately'); await sent(); await pressed(false);
    await p.evaluate(() => { window.refuses = 'this model changed since you looked at it; look at it again' }); await p.keyboard.press('Enter'); await focused('This is another computer: tower'); await p.keyboard.press('Tab'); await p.keyboard.press('Enter');
    await p.getByText('this model changed since you looked at it').waitFor(); await pressed(false); await p.evaluate(() => { window.refuses = '' }); await sent(look, 'POST /app/accounts/a4/private {"model":"example-12b-q8","on":true,"mine":true,"seen":"as-it-was"}');
    await focused('example-12b-q8 may work privately'); await p.keyboard.press('Enter'); await focused('This is another computer: tower'); await p.keyboard.press('Tab'); await p.keyboard.press('Enter'); await focused('example-12b-q8 may work privately'); await pressed(true); await p.evaluate(() => window.sentThere.splice(0));
    await p.keyboard.press('Enter'); await focused('example-12b-q8 may work privately'); await sent('POST /app/accounts/a4/private {"model":"example-12b-q8","on":false}'); await pressed(false);
    await key.evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'settings-private-off': {at: 'settings', on: 'window', data: d => { d.app.ticks = [] }, act: async p => { await says(p, 'main', 'No model shows now. Start its server to see it here.'); await p.getByText(PRIVATELY).evaluate(e => e.scrollIntoView()) }},
  'settings-private-none': {at: 'settings', on: 'window', data: d => { d.app.ticks = []; d.app.accounts = d.app.accounts.filter(a => a.kind !== 'own') }, act: async p => { if (await p.getByText(PRIVATELY).count()) throw new Error('it shows without a local model') }},
  // Another device reads it, and has nothing to press.
  ...Object.fromEntries([['', undefined], ['-narrow', 340]].map(([more, width]) => ['settings-private-phone' + more, {at: 'settings', on: 'phone', both: true, width, data: d => {
    Object.assign(d.state.computers[0].accounts.find(a => a.id === 'a4'), {models: PRIVATES.filter(x => x.model !== 'example-gone').map(x => ({id: x.model, name: x.model})), private: PRIVATES.filter(x => x.on).map(x => ({model: x.model, on: x.computer}))});
  }, act: async p => {
    await says(p, 'main', 'Only to read here. You change it in the Workmate window on desktop itself.', 'Nothing uses this yet', 'What Workmate cannot see', 'example-30b-q4 own server On desktop. On', 'example-12b-q8 own server Off', 'example-70b own server On another computer that you called your own: models.example.net. On', 'example-gone own server On desktop. On');
    if (await p.locator('.it', {hasText: /^example-/}).getByRole('button').count() || await p.getByRole('button', {name: 'may work privately'}).count()) throw new Error('a phone can press it');
    await p.getByText(PRIVATELY).evaluate(e => e.scrollIntoView());
  }}])),
  // ---- Key changes ----
  // Without a vault nothing of it shows, also not with an app that has the program or an older server.
  ...Object.fromEntries(Object.entries({none: undefined, 'no-vault': {vaults: []}, older: 'old'}).map(([k, x]) => ['keychange-hidden-' + k, {at: 'settings', data: d => { d.keychanges = x && x !== 'old' ? keyState([], x) : x; if (x) d.app.vaults = {has: true, word: true, busy: '', list: []} }, act: async (p, on) => {
    await p.getByText('Archived sessions').waitFor(); await p.waitForTimeout(200);
    if (await p.getByText('Key changes', {exact: true}).count() || await p.locator('[data-k=keys]').count()) throw new Error('something of a key change shows');
    await p.evaluate(() => go('keys')); await says(p, 'main', 'There are none.'); if (await p.getByRole('button', {name: 'Change a key'}).count()) throw new Error('one can be begun');
    await p.evaluate(() => go('settings'));
  }}])),
  'keychange-settings': {at: 'settings', data: onKeys([]), act: async p => { await p.getByRole('button', {name: 'Open key changes'}).evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'keychange-settings-runs': {at: 'settings', on: 'window', both: true, data: d => { onKeys([])(d); d.app.vaults.runs = [{id: 'r1', vault: 'Example keys', at: NOW - 5 * MIN, loses: KEYLOSES}, {id: 'r2', vault: VAULT, at: NOW - 3000 * MIN, loses: KEYLOSES}] }, act: async p => {
    const said = []; p.once('dialog', d => { said.push(d.message()); return d.dismiss() }); await p.getByRole('button', {name: 'End the program that uses Example keys'}).click();
    if (!said[0]?.includes('that key is lost for good')) throw new Error('it asks: ' + said); await p.getByText('A program uses “Example keys”').evaluate(e => e.scrollIntoView({block: 'center'}));
  }},
  'keychange-list-empty': {at: 'keys', data: onKeys([]), act: async p => { await p.getByText('No key was changed yet.').waitFor() }},
  'keychange-list': {at: 'keys', both: true, data: d => { onKeys([keyIs('over', {end: 3, vault: 'Example keys'}), keyIs('over', {id: 'k2', end: 7, why: 'the service allows no more keys'}), keyIs('over', {id: 'k3', end: 0, card: '', left: true, unread: 'Workmate could not open what it kept of this key change.'}), keyIs('waits', {id: 'k4', card: 'other', ask: 1, why: 'more than one key fits', keys: theKeys}), keyIs('asked', {id: 'k5', card: '', about: 'x'})])(d) }, act: async p => { await p.getByText('More than').count(); await p.locator('main .row').nth(4).waitFor() }},
  'keychange-late': {at: 'keys', on: 'phone', data: onKeys([], {late: 'Workmate cannot read its list of key changes on that computer now. Another program may have that file for a moment. Workmate tries it again by itself; until then no key change begins or goes on.'}), act: async p => { await p.getByRole('alert').getByText('cannot read its list').waitFor() }},
  'keychange-row': {at: '', on: 'phone', data: onKeys([keyIs('revokes', {end: 2, old: theKeys[0]})]), act: async p => { await p.locator('#list .row', {hasText: 'Key for Example DNS'}).getByText('asks you').waitFor(); await p.locator('#list .row', {hasText: 'Key for Example DNS'}).click(); await p.getByText('Revoke the old key?').waitFor(); await p.getByRole('button', {name: 'Back'}).click(); await p.locator('main .row').waitFor(); await p.getByRole('button', {name: 'Back to the list'}).click(); await p.locator('#list .row', {hasText: 'Key for Example DNS'}).waitFor() }},
  'keychange-row-over': {at: '', on: 'phone', data: onKeys([keyIs('over', {end: 10, why: 'the new key does not work'})]), act: async p => { const row = p.locator('#list .row', {hasText: 'Key for Example DNS'}); await row.getByText('did not work').first().waitFor(); await row.click(); await p.getByText('still worked when Workmate looked').first().waitFor(); await p.evaluate(() => { history.go(-1) }); await p.locator('body:not(.open)').waitFor(); await row.waitFor({state: 'detached'}) }},
  'keychange-row-thin': {at: 'keys', on: 'window', width: 760, data: onKeys([keyIs('waits', {ask: 6, why: 'the vault cannot be reached'})]), act: async p => { if (await p.locator('#side.thin').count() < 1) await p.locator('#folda').click(); await p.getByRole('button', {name: 'Key change, waiting for human'}).waitFor() }},
  // The question to begin. On a phone only what needs no key and no password.
  'keychange-ask': {at: KEYPAGE, both: true, data: onKeys([asksKey]), act: async (p, on) => { await onKey('Change a key?', 'the key of the website')(p); if (on === 'phone') { await p.getByLabel('Service').selectOption('dns'); await says(p, '.step', 'Go to the Workmate window of desktop'); if (await p.locator('.key input').count() || await p.getByRole('button', {name: 'Start', exact: true}).count()) throw new Error('a phone asks for a password') } await p.getByRole('button', {name: 'Refuse'}).waitFor() }},
  'keychange-ask-phone': {at: KEYPAGE, on: 'phone', data: onKeys([asksKey], {vaults: [{id: 'v1', name: 'Example keys'}]}), act: async p => {
    await p.getByLabel('Service').selectOption('dns'); await p.getByLabel('Link of its item in 1Password').fill(ITEM); await p.getByLabel('Name of the old key, if you know it').fill('website-2025'); if (await p.locator('input[type=password]').count()) throw new Error('a phone asks for a key');
    await pressKey(p, 'Start'); await saysWord(p, {computer: 'c1', id: 'k1', n: 4, do: 'start', card: 'dns', vault: 'v1', item: ITEM, which: 'website-2025'}); await p.getByText('Passed on.').waitFor(); if (await p.getByRole('button', {name: 'Start', exact: true}).isEnabled()) throw new Error('it can go twice');
  }},
  'keychange-ask-form': {at: KEYPAGE, on: 'window', both: true, data: onKeys([asksKey]), act: async p => {
    await p.getByLabel('Service').selectOption('dns'); await p.getByText('What Workmate does at Example DNS').click(); await p.getByRole('button', {name: 'I type it here'}).click(); await says(p, '.step', 'this is shielded, and that is not a wall'); await says(p, '.step', 'What it cannot do there:');
    for (const name of ['Key that may make keys', 'Password of this sign-in']) { const f = p.getByLabel(name, {exact: true}); if (await f.getAttribute('type') !== 'password' || await f.getAttribute('autocomplete') !== 'new-password') throw new Error('the browser can keep ' + name) }
  }},
  'keychange-ask-hand': {at: KEYPAGE, data: onKeys([asksKey]), act: async (p, on) => { await p.getByLabel('Service').selectOption('pay'); await says(p, '.step', on === 'phone' ? 'those are only typed there' : 'At Example Pay only a person can make a key.'); if (await p.getByLabel('The new key').count() !== (on === 'phone' ? 0 : 1)) throw new Error('the field for the new key') }},
  'keychange-ask-long': {at: KEYPAGE, both: true, data: onKeys([keyIs('asked', {card: '', about: LONGHINT, until: NOW + 40 * MIN})], {vaults: [{id: 'v1', name: VAULT, reads: VAULT + '-2'}, {id: 'v2', name: 'Third'}]}), act: async p => { await untrusted(p); await p.getByLabel('Vault for the new key').selectOption('v1'); await p.getByLabel('Service').selectOption('dns') }},
  'keychange-ask-no-vault': {at: KEYPAGE, data: onKeys([asksKey], {vaults: []}), act: onKey('There is no vault on desktop')},
  'keychange-new': {at: 'k/c1/new', data: onKeys([], {vaults: [{id: 'v1', name: 'Example keys'}]}), act: async (p, on) => {
    await p.getByLabel('Service').selectOption('dns'); await pressKey(p, 'Start'); await p.getByRole('alert').getByText('Fill in “Link of its item in 1Password” first.').waitFor(); await p.getByLabel('Link of its item in 1Password').fill(ITEM); await pressKey(p, 'Start');
    await saysWord(p, {...(on === 'phone' && {computer: 'c1'}), do: 'start', card: 'dns', vault: 'v1', item: ITEM}); await p.evaluate(c => { window.keysNow = {...window.keysNow, changes: [c]}; return readKeys() }, keyIs('work', {id: 'mine', step: 1, session: ''})); await p.getByText('At work: Try the vault with a made-up value').waitFor(); if (await p.evaluate(() => location.hash) !== '#k/c1/mine') throw new Error('it does not open');
  }},
  'keychange-work': {at: KEYPAGE, both: true, data: onKeys([keyIs('work', {step: 5})]), act: onKey('At work: Read it back from the vault')},
  'keychange-work-revoke': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('work', {step: 8})]), act: async p => { await onKey('At work: Revoke the old key')(p); if (await p.getByRole('button', {name: 'Stop', exact: true}).count()) throw new Error('it can be stopped while it revokes') }},
  'keychange-which': {at: KEYPAGE, both: true, data: onKeys([whichKey({hint: 'the one that the live website uses, made this spring'})]), act: async (p, on) => {
    const yes = p.getByRole('button', {name: 'Replace this key'}); if (await yes.isEnabled() || !await p.getByRole('button', {name: /maker/}).isDisabled()) throw new Error('something is chosen, or can be, that may not');
    await p.getByRole('button', {name: /website-2025/}).click(); if (on === 'window') await p.getByLabel('Password of this sign-in').count(); if (await yes.isDisabled()) throw new Error('it cannot be chosen');
  }},
  'keychange-which-long': {at: KEYPAGE, both: true, data: onKeys([whichKey({hint: LONGHINT, keys: [{number: 'n1', name: LONGHINT.repeat(3), made: '2026-01-02', used: ''}, {number: 'n2', name: 'a‮b​c', made: 'yesterday <b>', off: true}, {number: 'n3'}]})]), act: async p => { await untrusted(p); await says(p, '.ask', 'U+202E') }},
  'keychange-which-same': {at: KEYPAGE, data: onKeys([whichKey({keys: [{number: 'n1', name: 'website-2025', made: '2025-03-03'}, {number: 'n2', name: 'website-2025', made: '2025-03-03'}, {number: 'n3', name: 'website-test', made: '2025-03-03'}]})]), act: async p => { await says(p, '.ask', 'number n1', 'number n2', 'number n3') }},
  // Names that look the same, or that differ only in the part that is cut out.
  'keychange-which-alike': {at: KEYPAGE, on: 'phone', data: onKeys([whichKey({keys: [{number: 'n1', name: 'website-2025', made: '2025-03-03'}, {number: 'n2', name: 'w\u0435bsite-2025', made: '2025-03-03'}, {number: 'n3', name: 'a'.repeat(90) + '1' + 'b'.repeat(60)}, {number: 'n4', name: 'a'.repeat(90) + '2' + 'b'.repeat(60)}]})]), act: async p => { await says(p, '.ask', 'number n1', 'number n2', 'number n3', 'number n4') }},
  'keychange-which-password': {at: KEYPAGE, data: onKeys([whichKey({needs: ['password', 'manager']})]), act: async (p, on) => { if (on === 'phone') { await says(p, '.ask', 'Go to the Workmate window of desktop'); if (await p.locator('input').count()) throw new Error('a phone asks for a key') } else { await p.getByRole('button', {name: /website-2025/}).click(); await p.getByLabel('Password of this sign-in').fill('a made-up password'); await p.getByLabel('Key that may make keys').fill('a-made-up-maker'); await pressKey(p, 'Replace this key'); await saysWord(p, {id: 'k1', n: 4, do: 'pick', number: 'n1', password: 'a made-up password', manager: 'a-made-up-maker'}); await nowhereOnPage(p) } }},
  'keychange-no-key': {at: KEYPAGE, data: onKeys([keyIs('waits', {step: 2, ask: 2, why: 'no key fits', keys: theKeys})]), act: onKey('No key fits. Is it the right service?')},
  ...Object.fromEntries([[3, 'the service refuses access'], [4, 'the service allows no more keys', 3], [5, 'the new key does not work', 6], [6, 'the vault cannot be reached', 1], [7, 'the vault refuses', 1], [8, 'the service wants a step that is not laid down', 3], [0, 'the sign-in reaches another vault than was named', 1]].map(([ask, why, step = 2]) => ['keychange-asks-' + ask, {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('waits', {step, ask, why, until: NOW + 40 * MIN})]), act: async p => { await p.getByRole('button', {name: 'Try again'}).waitFor(); await p.getByRole('button', {name: 'Stop', exact: true}).waitFor() }}])),
  'keychange-vault-gone': {at: KEYPAGE, on: 'window', data: onKeys([keyIs('waits', {step: 1, ask: 6, why: 'the vault cannot be reached', needs: ['vault']})]), act: onKey('was removed.')},
  // A local model that a person lets choose the old key. Without one that is on nothing of it shows.
  'keychange-helper-none': {at: KEYPAGE, data: onKeys([asksKey]), act: async p => { await p.getByLabel('Service').selectOption('dns'); await p.getByText('What Workmate does at Example DNS').waitFor(); await saysNot(p, 'Who chooses', 'Private:', 'Shielded, not private', 'private thread') }},
  'keychange-helper-ask': {at: KEYPAGE, both: true, data: onKeys([asksKey], {...keyHelpers, vaults: [{id: 'v1', name: 'Example keys'}]}), act: async (p, on) => {
    const who = p.getByRole('group', {name: 'Who chooses the old key'}), i = who.getByRole('button', {name: 'I do'}), model = who.getByRole('button', {name: 'example-30b-q4'});
    await p.getByLabel('Service').selectOption('pay'); if (await who.count()) throw new Error('a model can choose where a person makes the key'); await p.getByLabel('Service').selectOption('dns');
    if (await i.getAttribute('aria-pressed') !== 'true') throw new Error('it begins with a model'); await saysNot(p, 'Private: ');
    await i.focus(); await p.keyboard.press('Tab'); await p.keyboard.press('Enter'); // with the keyboard, and the focus stays there
    if (await model.getAttribute('aria-pressed') !== 'true' || !await model.evaluate(e => e === document.activeElement)) throw new Error('the keyboard does not choose it'); await says(p, '.step', 'Private: it works in a closed sandbox', 'never a key');
    await p.getByLabel('Link of its item in 1Password').fill(ITEM); await pressKey(p, 'Start'); await saysWord(p, {...(on === 'phone' && {computer: 'c1'}), id: 'k1', n: 4, do: 'start', card: 'dns', vault: 'v1', item: ITEM, help: {account: 'a4', model: 'example-30b-q4', word: 'private'}});
  }},
  'keychange-helper-shielded': {at: 'k/c1/new', on: 'window', both: true, data: onKeys([], {...keyHelpers, word: 'shielded', closed: false}), act: async p => { await p.getByLabel('Service').selectOption('dns'); await p.getByRole('button', {name: /^the-one-with-a-name/}).click(); await says(p, '.step', 'Shielded, not private: ', 'agents may work directly on that computer', 'On another computer that you called your own: models.example.'); await p.getByRole('group', {name: 'Who chooses the old key'}).evaluate(e => e.scrollIntoView({block: 'center'})) }},
  'keychange-helper-elsewhere': {at: 'k/c1/new', on: 'phone', data: onKeys([], {...keyHelpers, word: 'shielded', vaults: [{id: 'v1', name: 'Example keys'}]}), act: async p => { await p.getByLabel('Service').selectOption('dns'); await p.getByRole('button', {name: 'example-30b-q4'}).click(); await says(p, '.step', 'the server of Workmate is somewhere else') }},
  'keychange-helper-waits': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('work', {step: 1, help: helps('waits')})], keyHelpers), act: onKey('At work: Try the vault', 'If more than one key fits')},
  'keychange-helper-chooses': {at: KEYPAGE, both: true, data: onKeys([keyIs('work', {step: 2, help: helps('chooses')})], keyHelpers), act: async p => { await onKey('At work: A local model chooses the old key')(p); await says(p, '.step', 'example-30b-q4 looks at the names', 'Private: '); await p.getByRole('button', {name: 'Stop', exact: true}).waitFor(); await pressKey(p, 'I choose myself'); await p.getByText('Passed on.').waitFor(); if (await p.getByRole('button', {name: 'I choose myself'}).isEnabled()) throw new Error('it can go twice') }},
  'keychange-helper-asks': {at: KEYPAGE, both: true, data: onKeys([whichKey({ask: 4, help: helps('asks')})], keyHelpers), act: async p => { await onKey('The service allows no more keys. Can another one go?')(p); await says(p, '.ask', 'example-30b-q4 asks this, and Workmate itself did not see that it is so.', 'number n1'); if (await p.getByRole('button', {name: 'Try again'}).count()) throw new Error('its question can be tried again') }},
  'keychange-helper-left': {at: KEYPAGE, both: true, data: onKeys([whichKey({help: helps('left', {why: 'it took too long'})})], keyHelpers), act: async p => { await onKey('More than one key fits. Which one is meant?')(p); await says(p, '.ask', 'example-30b-q4 did not choose: it took too long.') }},
  'keychange-helper-chose': {at: KEYPAGE, both: true, data: onKeys([keyIs('revokes', {end: 2, old: theKeys[0], help: helps('chose')})], keyHelpers), act: async p => { await onKey('Revoke the old key?')(p); await says(p, '.ask', 'example-30b-q4 chose this key.', 'then both keys work'); if (await p.getByRole('button', {name: 'Revoke the old key'}).isEnabled()) throw new Error('it can be revoked without a tick') }},
  'keychange-helper-long': {at: KEYPAGE, both: true, data: onKeys([keyIs('revokes', {end: 2, old: {number: 'n1', name: LONGHINT}, help: helps('chose', {model: LONGHINT})})], keyHelpers), act: async p => { await untrusted(p) }},
  'keychange-helper-off': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('over', {step: 2, end: 6, why: 'it was stopped', help: helps('left', {why: 'it may not work privately any more, so Workmate stopped this'})})]), act: onKey('did not choose: it may not work privately any more')},
  'keychange-holds': {at: KEYPAGE, both: true, data: onKeys([holdsKey]), act: onKey('The new key is not surely in the vault')},
  // The service gave the old key another value, so nobody may hear that it still works.
  ...Object.fromEntries(Object.entries({holds: {step: 4, why: 'the vault cannot be reached', loses: KEYLOSES, shuts: KEYSHUTS}, alone: {step: 4, loses: KEYLOSES}, waits: {step: 6, ask: 5, why: 'the new key does not work', until: NOW + 40 * MIN}, clears: {step: 4, end: 12, why: KEYROLLED, name: 'workmate-7f3a9c21'}, over: {end: 12, left: true, why: KEYROLLED, name: 'workmate-7f3a9c21'}, 'over-ready': {end: 4, why: KEYROLLED, new: '7f3a9c21'}, 'over-unsaid': {end: 12, left: true, rolled: true, name: 'workmate-7f3a9c21'}, 'over-unsaid-ready': {end: 4, left: true, rolled: true, name: 'workmate-7f3a9c21'}}).map(([k, more]) => ['keychange-rolled-' + k, {at: KEYPAGE, both: k === 'holds', on: k === 'holds' ? undefined : 'phone', data: onKeys([keyIs(k.split('-')[0], {rolled: k.slice(0, 4) !== 'over', ...more})]), act: async p => {
    await onKey('The service gave the old key another value')(p); await saysNot(p, 'still work', 'nothing with the old', 'Nothing is done with the old', 'Look there, and remove it', 'and remove it there', 'revoke it at the service'); if (/ready$/.test(k)) await says(p, '.step', 'needs the new value from the vault');
  }}])),
  'keychange-holds-hand': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('holds', {card: 'pay', step: 4, why: 'the vault cannot be reached', loses: KEYLOSES})]), act: async p => { await onKey('The new key is not surely in the vault')(p); await saysNot(p, 'the only copy, in', 'still work') }},
  'keychange-holds-sure': {at: KEYPAGE, data: onKeys([holdsKey]), act: async p => { await p.getByRole('button', {name: 'Throw the new key away…'}).click(); await says(p, '.ask', 'that key is lost for good'); if ((await p.evaluate(() => window.keyWords || [])).length) throw new Error('it goes without a second yes'); await p.getByRole('button', {name: 'Throw the new key away', exact: true}).waitFor() }},
  'keychange-alone': {at: KEYPAGE, data: onKeys([keyIs('alone', {step: 4, loses: KEYLOSES, shuts: KEYSHUTS})]), act: onKey('A program from before is still busy with this')},
  'keychange-clears': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('clears', {step: 7, name: 'workmate-7f3a9c21', why: 'the service cannot be reached'})]), act: onKey('Workmate tries it again by itself.')},
  // Of the old key it says only what an end that was seen says.
  ...Object.fromEntries(Object.entries({unseen: [{}, null], revoked: [{end: 3, step: 8}, 'The old key is revoked.'], seen: [{end: 10}, 'The old key still worked when Workmate looked.'], gone: [{end: 12, why: 'the service does not have the old key any more'}, 'The service does not have the old key any more.']}).map(([k, [more, text]]) => ['keychange-clears-' + k, {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('clears', {step: 6, name: 'workmate-7f3a9c21', ...more})]), act: async p => { await onKey('Workmate tries it again by itself.', ...text ? [text] : [])(p); await saysNot(p, 'still works', ...text ? [] : ['The old key']) }}])),
  // Whatever the end, the furthest step and what the app says of it: nobody is told to remove the
  // new key if it was ready, or can have been. Without a word of the app nobody knows that.
  'keychange-left-all': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('clears', {name: 'workmate-7f3a9c21'})]), act: async p => {
    await p.locator('.key').waitFor();
    const wrong = await p.evaluate(() => {
      const wrong = [], was = structuredClone(keys.c1.changes[0]), name = 'workmate-7f3a9c21';
      for (const state of ['clears', 'over']) for (const under of ['new', 'rest', undefined]) for (const rolled of [false, true]) for (const card of ['dns', 'pay']) for (let end = 0; end <= 12; end++) for (let step = 1; step <= 8; step++) {
        keys.c1.changes = [{...was, state, under, rolled, card, end, step, left: true, name, n: ++was.n}]; showKeys(true);
        const ready = under === 'new' || step > 6 || [2, 3, 4, 11].includes(end), t = $('main').querySelector('.pg').textContent, tells = /remove it|revoke it at the service yourself/i.test(t), warns = ready ? t.includes(`${name}-try`) && t.includes(`What is under ${name} itself is the new key, so leave that.`) : /do not remove what is/i.test(t);
        if (tells !== (under === 'rest' && !rolled && !ready) || warns === tells) wrong.push([state, under, rolled, card, end, step].join(' ') + ': ' + t);
      }
      keys.c1.changes = [{...was, under: 'new', end: 4, step: 8, state: 'over', left: true, name, n: ++was.n}]; showKeys(true); return wrong;
    });
    if (wrong.length) throw new Error(`${wrong.length} of 2496 are wrong, such as ${wrong[0]}`);
    await says(p, '.step', 'in the vault, and it worked', 'under the name workmate-7f3a9c21-try');
  }},
  'keychange-clears-needs': {at: KEYPAGE, both: true, data: onKeys([keyIs('clears', {step: 7, name: 'workmate-7f3a9c21', why: 'the key that may make keys is needed', needs: ['password', 'manager']})]), act: async (p, on) => { await onKey('Clearing up needs you')(p); if (await p.locator('input').count() !== (on === 'phone' ? 0 : 2)) throw new Error('its fields') }},
  // The question about revoking: what it shows, that nothing is chosen, and that it goes once.
  'keychange-revoke': {at: KEYPAGE, both: true, data: onKeys([keyIs('revokes', {end: 2, old: theKeys[0]})]), act: async p => {
    for (const t of ['website-2025', 'n1', '3 Mar 2025', '14 Jan 2026, 11:56', 'The old key still worked when Workmate looked.', 'Workmate does not know them all', 'cannot be undone']) await says(p, '.ask', t);
    const yes = p.getByRole('button', {name: 'Revoke the old key'}); if (await yes.isEnabled() || await p.getByRole('checkbox').isChecked() || await p.locator('.ask .b.main').count() || await p.evaluate(() => !!document.activeElement?.closest('.ask'))) throw new Error('something is chosen beforehand');
  }},
  'keychange-revoke-press': {at: KEYPAGE, data: onKeys([keyIs('revokes', {end: 2, old: theKeys[0]})]), act: async (p, on) => {
    await p.getByRole('checkbox').check(); const yes = p.getByRole('button', {name: 'Revoke the old key'}); await yes.evaluate(b => { b.click(); b.click(); document.querySelector('[data-k="do/Revoke the old key"]').click() }); await saysWord(p, {...(on === 'phone' && {computer: 'c1'}), id: 'k1', n: 4, do: 'revoke', yes: theKeys[0]}); if (await yes.isEnabled()) throw new Error('it can go twice');
    await p.evaluate(() => { const x = structuredClone(window.keysNow); Object.assign(x.changes[0], {n: 5, state: 'over', end: 3, old: undefined}); window.keysNow = x; return readKeys() }); await p.getByText('revoked, and the service has it no more').waitFor();
    if (/website-2025/.test(await p.evaluate(() => document.documentElement.outerHTML + JSON.stringify({...localStorage}) + JSON.stringify(keys)))) throw new Error('the name of the key stays');
  }},
  'keychange-revoke-unknown': {at: KEYPAGE, both: true, data: onKeys([keyIs('revokes', {old: {number: 'n1', name: LONGHINT.repeat(2)}, needs: ['password']})]), act: async (p, on) => { await untrusted(p); await says(p, '.ask', 'The service does not say, so something can still use it'); if (on === 'phone' && await p.getByRole('button', {name: 'Revoke the old key'}).count()) throw new Error('a phone can revoke without the password'); await p.getByRole('button', {name: 'Keep the old key'}).waitFor() }},
  // After a try that failed or that nobody saw, the question comes back and says so. Of the old key
  // it says only what was seen.
  ...Object.fromEntries(Object.entries({
    refused: [{end: 11, why: 'the service refuses access'}, ['The old key was not revoked.', 'The service refuses access.', 'may not be allowed to revoke', 'The old key still worked when Workmate looked.']],
    itself: [{end: 11, why: 'the old key is the one that is used to revoke it'}, ['The old key was not revoked.', 'is the one that is used to revoke it']],
    differs: [{end: 11, why: 'the old key is not the one that the person saw'}, ['The old key was not revoked.', 'is not the one that the person saw']],
    unseen: [{end: 4, why: 'the service cannot be reached'}, ['Nobody saw whether the old key is revoked.', 'The service cannot be reached.', 'It can be gone already'], ['still work']],
    behind: [{end: 4, why: 'the old key is still there'}, ['Nobody saw whether the old key is revoked.', 'that list can be behind'], ['still work']],
    off: [{end: 4, why: 'the service shows the old key as switched off'}, ['The service shows the old key as switched off.'], ['still work']],
    unlooked: [{end: 4, step: 7, why: 'the service cannot be reached'}, ['Nobody saw how it is with the old key: the service cannot be reached.'], ['still work', 'was not revoked']],
  }).map(([k, [more, texts, nots = []]]) => ['keychange-revoke-again-' + k, {at: KEYPAGE, both: k === 'unseen', on: k === 'unseen' ? undefined : 'phone', data: onKeys([keyIs('revokes', {step: 8, old: theKeys[0], ...more})]), act: async p => { await onKey('Revoke the old key?')(p); await says(p, '.ask', ...texts); await saysNot(p, 'nothing is broken', ...nots) }}])),
  // The program for a try stopped before it asked the service to revoke anything.
  ...Object.fromEntries(Object.entries({seen: [{end: 2}, ['The old key still worked when Workmate looked.']], again: [{end: 11, why: 'the service refuses access'}, ['The old key was not revoked.']], unseen: [{end: 4, why: 'the service cannot be reached'}, ['Nobody saw how it is with the old key']], hand: [{card: 'pay', end: 4, old: undefined}, []]}).map(([k, [more, texts]]) => ['keychange-revoke-unbegun-' + k, {at: KEYPAGE, both: k === 'seen', on: k === 'seen' ? undefined : 'phone', data: onKeys([keyIs('revokes', {unbegun: true, old: theKeys[0], ...more})]), act: async p => {
    await onKey('The last try did not begin.')(p); await says(p, '.ask', 'stopped before it asked the service to revoke anything. It did nothing with the old key.', ...texts); await saysNot(p, 'asked anything', 'It can be gone already', 'Nobody saw whether the old key is revoked');
  }}])),
  // Where a person revokes the key: first the keeper sees the old one work, then the person
  // revokes it, and then the keeper sees that it is gone.
  'keychange-revoke-hand': {at: KEYPAGE, both: true, data: onKeys([keyIs('revokes', {card: 'pay', end: 4})]), act: async (p, on) => {
    await onKey('The old key, step by step')(p); await says(p, '.ask', 'do not revoke it yet', 'says when to revoke it', 'nobody checked the old key'); await saysNot(p, 'It is revoked', 'still work'); if (await p.getByLabel('The old key', {exact: true}).count() !== (on === 'phone' ? 0 : 1)) throw new Error('the field for the old key');
    if (on === 'phone') await says(p, '.ask', 'Go to the Workmate window of desktop'); await p.getByRole('button', {name: 'End without a look', exact: true}).waitFor();
  }},
  'keychange-revoke-hand-goes': {at: KEYPAGE, on: 'window', data: onKeys([keyIs('revokes', {card: 'pay', end: 4, needs: ['password']})]), act: async p => {
    await pressKey(p, 'Try the old key'); await p.getByRole('alert').getByText('Fill in “The old key” first.').waitFor(); await p.getByLabel('The old key', {exact: true}).fill('a-made-up-old-key'); await p.getByLabel('Password of this sign-in', {exact: true}).fill('a made-up password'); await pressKey(p, 'Try the old key');
    await saysWord(p, {id: 'k1', n: 4, do: 'revoke', old: 'a-made-up-old-key', password: 'a made-up password'}); await nowhereOnPage(p);
    await comesTo(p, {state: 'work', step: 8}); await onKey('At work: Look whether the old key is gone', 'Workmate tries the new key and the old one.')(p);
    await comesTo(p, {state: 'waits', step: 8, why: 'the old key is still there', needs: undefined, until: NOW + 60 * MIN}); await onKey('Now revoke the old key at Example Pay')(p); await pressKey(p, 'It is revoked, look now'); await saysWord(p, {id: 'k1', n: 6, do: 'again'});
    await comesTo(p, {state: 'over', end: 3, why: undefined, until: undefined}); await onKey('the old one is revoked')(p);
  }},
  'keychange-revoke-hand-now': {at: KEYPAGE, both: true, data: onKeys([keyIs('waits', {card: 'pay', step: 8, why: 'the old key is still there', until: NOW + 40 * MIN})]), act: async p => {
    await onKey('Now revoke the old key at Example Pay')(p); await says(p, '.ask', 'the service still took it', 'cannot be undone', 'If you did that already', 'Without an answer'); await saysNot(p, 'Nothing is done with the old key', 'still works then'); await p.getByRole('button', {name: 'It is revoked, look now', exact: true}).waitFor(); await p.getByRole('button', {name: 'Not now', exact: true}).waitFor();
  }},
  'keychange-revoke-hand-again': {at: KEYPAGE, both: true, data: onKeys([keyIs('revokes', {card: 'pay', step: 8, end: 11, why: 'the old key is still there'})]), act: async p => { await onKey('The old key was not revoked.', 'The old key still worked when Workmate looked.')(p); await p.getByRole('button', {name: 'Keep the old key', exact: true}).waitFor() }},
  'keychange-revoke-hand-unknown': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('revokes', {card: 'pay', step: 8, end: 4, why: 'what was given as the old key cannot be it, or did not work, so nobody saw that key go'})]), act: async p => { await onKey('Nobody saw whether the old key is revoked.', 'cannot be it, or did not work', 'while it still works')(p) }},
  // How it ended.
  ...Object.fromEntries(Object.entries({done: [{end: 3, new: '7f3a9c21'}, 'revoked, and the service has it no more'], kept: [{end: 2}, 'still worked when Workmate looked'], unchecked: [{end: 4, card: 'pay'}, 'not checked: look at it at the service'], refused: [{end: 1, card: '', vault: ''}, 'none was made or changed'], failed: [{end: 10, why: 'the new key does not work'}, 'Try it at the service'], left: [{end: 8, left: true, name: 'workmate-7f3a9c21', why: 'the vault refuses'}, 'workmate-7f3a9c21'], stays: [{end: 11, why: 'the old key is still there'}, 'was not revoked'], nothing: [{end: 12, why: 'the vault refuses'}, 'nobody saw how it is'], begun: [{end: 5, why: 'the vault refuses'}, 'Workmate did nothing with it'], hand: [{end: 12, card: 'pay', step: 4, why: 'a person threw the new key away'}, 'Revoke it at the service yourself'], fails: [{end: 12, step: 8, why: 'the new key does not work'}, 'in the vault, but the service did not take it any more'], 'fails-early': [{end: 12, step: 7, why: 'the new key does not work'}, 'in the vault, but the service did not take it any more'], stays7: [{end: 12, card: 'pay', step: 7, why: 'it was stopped'}, 'in the vault, but nobody saw it work any more'], gone: [{end: 4, why: 'the service does not have the old key any more'}, 'and the service does not have the old one any more'],
    unread: [{end: 0, card: '', vault: '', left: true, unread: 'Workmate could not read its list of key changes, and put that file aside. What was in it does not go on. A new key can be left at a service and in the vault, under a name that begins with workmate-. Look there, and do not remove one that something uses.'}, 'put that file aside']}).map(([k, [more, text]]) => ['keychange-over-' + k, {at: KEYPAGE, both: k === 'done' || k === 'failed', on: ['done', 'failed'].includes(k) ? undefined : 'phone', data: onKeys([keyIs('over', more)]), act: async p => { await onKey(text)(p); if (k === 'done') await p.getByText('What was cleared up, and what was not').click() }}])),
  'keychange-problem': {at: KEYPAGE, data: onKeys([keyIs('waits', {step: 1, ask: 7, why: 'the vault refuses', problem: 'an agent works directly on this computer now; wait until it is done, or stop it first'})]), act: onKey('An agent works directly on this computer now; wait until it is done')},
  // Who may not see it, and what goes from the page then.
  'keychange-barred': {at: KEYPAGE, on: 'phone', data: d => { d.keychanges = 'a computer that runs agents cannot see or do this; use a phone, or the Workmate window of the computer with the key change' }, act: onKey('A computer that runs agents cannot see or do this')},
  'keychange-gone': {at: KEYPAGE, on: 'phone', data: onKeys([keyIs('revokes', {end: 2, old: theKeys[0]})]), act: async p => { await onKey('website-2025')(p); await p.evaluate(() => { me = {...me, mayApprove: false}; window.meNow = me; return whoami() }); await onKey('This device cannot see key changes.')(p); await keyNameGone(p) }},
  'keychange-desk': {at: KEYPAGE, on: 'window', data: onKeys([keyIs('revokes', {old: theKeys[0]})]), act: async p => { await onKey('website-2025')(p); await p.evaluate(() => on.desk({session: 's3', desk: {state: 'live', program: 'Notepad', until: Date.now() + 6e5}})); await onKey('A session uses the desktop of this computer now')(p); await keyNameGone(p); if (await p.locator('#list [data-k=keys]').count()) throw new Error('its row stays') }},
  // What was typed is gone after an error, and when the page is left.
  'keychange-typed': {at: KEYPAGE, on: 'window', data: onKeys([asksKey]), act: async p => {
    const maker = p.getByLabel('Key that may make keys', {exact: true}), word = p.getByLabel('Password of this sign-in', {exact: true}), fill = async () => { await p.getByLabel('Service').selectOption('dns'); await p.getByRole('button', {name: 'I type it here'}).click(); await maker.fill('a-made-up-maker'); await word.fill('a made-up password') };
    await fill(); await p.evaluate(() => { window.keyNo = 'the password of the vault is not right'; }); await word.press('Tab'); await pressKey(p, 'Start'); await p.getByRole('alert').getByText('The password of the vault is not right.').waitFor(); if (await maker.inputValue() || await word.inputValue()) throw new Error('what was typed stays after an error');
    await fill(); await p.evaluate(() => { window.fields = [...document.querySelectorAll('input[type=password]')]; go('settings') }); await p.getByText('Archived sessions').waitFor(); if (await p.evaluate(() => window.fields.some(f => f.value))) throw new Error('what was typed stays when the page is left'); await nowhereOnPage(p); await p.evaluate(at => go(at), KEYPAGE); await p.getByLabel('Service').waitFor(); await fill();
    // News of another key change does not take away what is being typed.
    await maker.focus(); await p.evaluate(c => { window.keysNow = {...window.keysNow, changes: [...window.keysNow.changes, c]}; return readKeys() }, keyIs('over', {id: 'k9', end: 2})); if (await maker.inputValue() !== 'a-made-up-maker' || !await maker.evaluate(e => e === document.activeElement)) throw new Error('typing is broken off');
  }},
  // All of it goes with the keyboard.
  'keychange-keyboard': {at: KEYPAGE, on: 'window', data: onKeys([whichKey()]), act: async p => {
    await p.locator('main .head .i').focus(); const to = async (name, key) => { for (let i = 0; i < 12; i++) { await p.keyboard.press('Tab'); if ((await p.evaluate(() => document.activeElement.textContent)).includes(name)) return p.keyboard.press(key) } throw new Error('the keyboard does not reach ' + name) };
    await to('website-2025', 'Space'); if (!await p.evaluate(() => document.activeElement.textContent.includes('website-2025'))) throw new Error('the focus is lost'); await to('Replace this key', 'Enter'); await saysWord(p, {id: 'k1', n: 4, do: 'pick', number: 'n1'});
    await p.evaluate(() => { const x = structuredClone(window.keysNow); Object.assign(x.changes[0], {n: 5, state: 'work', step: 3, keys: undefined}); window.keysNow = x; return readKeys() }); await p.getByText('At work: Make a second key').waitFor(); if (await p.evaluate(() => document.activeElement.dataset.k) !== 'ask') throw new Error('the focus does not go to what is new');
  }},
  'settings-desk-off': {at: 'settings', on: 'window', data: onDesk({on: false}), act: account('Use the desktop')},
  'settings-desk-sure': {at: 'settings', on: 'window', data: onDesk({on: false}), act: async p => { await p.locator('.it', {hasText: 'Use the desktop'}).getByRole('button', {name: 'Off'}).click(); await to('Are you sure')(p) }},
  'settings-desk-on': {at: 'settings', on: 'window', data: onDesk({}), act: account('Use the desktop')},
  'settings-desk-busy': {at: 'settings', on: 'window', data: onDesk({busy: true}), act: account('Use the desktop')},
  'settings-desk-problem': {at: 'settings', on: 'window', data: onDesk({problem: 'DeskDive could not be fetched: the file is not the one that Workmate knows, so it was thrown away. Try again later.'}), act: account('Use the desktop')},
  'settings-desk-elsewhere': {at: 'settings', on: 'window', act: account('Use the desktop')},
  'settings-desk-models': {at: 'settings', on: 'window', data: onDesk({}, d => { d.app.accounts[3].models = [{id: 'own-model', name: 'own-model', sees: true}, {id: 'x', name: 'a-model-of-my-own-with-a-really-long-name-that-goes-on-and-on-and-on-Q4_K_M.gguf'}, {id: 'y', name: 'only-text', images: 'no'}] }), act: async p => { await to('read images')(p); if (!await p.getByRole('button', {name: /^a-model-of-my-own/}).locator('span').evaluate(e => getComputedStyle(e).textOverflow === 'ellipsis' && e.scrollWidth > e.clientWidth)) throw new Error('the long name is not cut off with an ellipsis') }},
  // How own models point, and what came of the clicks.
  ...Object.fromEntries(Object.entries({
    good: [{}, 1], busy: [{busy: true}], badly: [{way: '', hits: 9, off: 11}, 1], silent: [{silent: true}], 'silent-new': [{silent: true, known: false}], untested: [{known: false}],
    long: [{model: 'a-model-of-my-own-with-a-really-long-name-that-goes-on-and-on-and-on-Q4_K_M.gguf'}, 1], none: [{}, 'none'], wait: [{}, 'wait'], unread: [{}, 'bad'],
  }).map(([name, [x, open]]) => ['settings-aim-' + name, {at: 'settings', on: 'window', both: name === 'badly', width: name === 'long' ? 520 : undefined, data: onDesk({aims: [{account: 'a4', model: 'own-model', known: true, way: 'scale', hits: 24, of: 24, off: 5, busy: false, silent: false, ...x}]}, d => {
    d.app.clicks = open === 1 ? [{model: x.model || 'own-model', program: 'Text Editor', clicks: 1212, same: x.way === '' ? 404 : 12, closer: 9}, {model: 'claude-opus-5-6', program: 'A Drawing Board with a long name', clicks: 118, same: 1, closer: 1}, {model: 'own-model', program: 'Notes', clicks: 1, same: 1, closer: 0}] : open === 'none' ? [] : open;
  }), act: async p => { if (open) { await p.getByText('Clicks in the last 30 days', {exact: true}).click(); await p.getByText({1: 'Text Editor', none: 'No clicks in', wait: 'Loading', bad: 'could not be read'}[open]).first().waitFor() } await to('How well your local models')(p) }}])),
  'settings-aim-clear': {at: 'settings', on: 'window', data: onDesk({aims: []}, d => { d.app.clicks = [{model: 'claude-opus-5-6', program: 'Notes', clicks: 20, same: 3, closer: 2}] }), act: async p => {
    await p.getByText('Clicks in the last 30 days', {exact: true}).click(); await p.getByRole('button', {name: 'Clear', exact: true}).click(); await to('Clear all of it?')(p);
    await p.getByRole('button', {name: 'Cancel'}).click(); if (await p.getByText('Clear all of it?').count()) throw new Error('Cancel does nothing');
    await p.getByRole('button', {name: 'Clear', exact: true}).click(); await p.getByRole('button', {name: 'Clear', exact: true}).click(); await p.getByText('No clicks in the last 30 days.').waitFor();
    await p.evaluate(() => { app.clicks = null }); await to('Clicks in the last 30 days')(p);
  }},
  'settings-folder-desk': {at: 'settings', data: onDesk({}, d => { for (const l of [d.app.folders, d.state.computers[0].rights]) l[1].who.a1.desk = 'ask' }), act: async p => { await unfold(/^webshop/)(p); await p.locator('select[aria-label="personal: Use the desktop"]:visible').first().evaluate(e => e.scrollIntoView({block: 'center'})) }},
  // Notices on this device: only where a key can be changed, and nothing is asked before a click.
  'notices-hidden': {at: 'settings', data: d => { onBell({mark: undefined, key: undefined})(d); d.keychanges = undefined }, act: async p => { await noBell(p) }},
  'notices-hidden-old': {at: 'settings', on: 'phone', data: d => { onKeys([])(d); d.bell = 'old' }, act: async p => { await p.getByText('Key changes', {exact: true}).waitFor(); await noBell(p) }},
  'notices-hidden-window': {at: 'settings', on: 'window', data: onBell(), act: async p => { await p.getByText('Key changes', {exact: true}).waitFor(); await noBell(p); if (await p.evaluate(() => window.belled)) throw new Error('the window asks for them') }},
  'notices-hidden-barred': {at: 'settings', on: 'phone', data: d => { onBell()(d); d.me.mayApprove = false }, act: async p => { await noBell(p); if (await p.evaluate(() => window.belled)) throw new Error('a device that may not approve asks for them') }},
  'notices-off': {at: 'settings', on: 'phone', both: true, data: onBell(), act: async p => {
    await atBell(p, 'Off. The browser asks you too'); for (const t of ['A key change worked.', 'A key change did not work.', 'A key change needs you.', 'goes through the company that made this phone or browser', 'cannot read the text', 'and when']) await says(p, '.pg', t);
    const did = await p.evaluate(() => [window.belled, window.askedYou, window.started]); if (JSON.stringify(did) !== '[["GET"],null,null]') throw new Error('it does something before a click: ' + JSON.stringify(did));
  }},
  'notices-on': {at: 'settings', on: 'phone', both: true, data: onBell(), act: async p => {
    await atBell(p, 'Off.'); await bell(p).click(); await atBell(p, 'On, in this browser.'); const did = await p.evaluate(() => [window.askedYou, window.started, window.belled.at(-1), window.signedUp, document.activeElement.dataset.k, localStorage.notices]);
    const want = [1, ['/worker.js', '/'], 'POST {"address":"https://push.example/made-up","key":"made-up-key","auth":"made-up-auth"}', [true, 65], 'notices', '"0102030405060708"']; if (JSON.stringify(did) !== JSON.stringify(want)) throw new Error(JSON.stringify(did));
  }},
  'notices-on-off': {at: 'settings', on: 'phone', data: onBell(), act: async p => {
    await bell(p).click(); await atBell(p, 'On, in this browser.'); await bell(p).click(); await atBell(p, 'Off.'); const did = await p.evaluate(() => [window.belled.at(-1), window.wayNow, localStorage.notices]); if (JSON.stringify(did) !== '["DELETE",null,"\\"\\""]') throw new Error(JSON.stringify(did));
  }},
  'notices-elsewhere': {at: 'settings', on: 'phone', data: onBell({mark: 'ffffffffffffffff'}), act: p => atBell(p, 'Off.')}, // another browser of this device has them
  'notices-busy': {at: 'settings', on: 'phone', data: onBell({way: 'wait'}), act: async p => { await bell(p).click(); await atBell(p, 'Switching on…'); if (await bell(p).isEnabled()) throw new Error('it can go twice') }},
  ...Object.fromEntries(Object.entries({http: 'did not come over https', iphone: 'only works from the Home Screen', none: 'This browser cannot show notices.', denied: 'This browser refuses notices of Workmate.'}).map(([way, text]) => ['notices-cannot-' + way, {at: 'settings', on: 'phone', data: onBell({way}), act: async p => { await atBell(p, text); if (await bell(p).count()) throw new Error('it can be switched on') }}])),
  ...Object.fromEntries(Object.entries({refused: 'This browser refuses notices of Workmate.', dismissed: 'The browser did not get a yes', fails: 'could not be signed up at the push service'}).map(([way, text]) => ['notices-wrong-' + way, {at: 'settings', on: 'phone', data: onBell({way}), act: async p => { await bell(p).click(); await atBell(p, text); if (await p.evaluate(() => window.belled.some(b => b !== 'GET'))) throw new Error('the server hears of it') }}])),
  'notices-wrong-server': {at: 'settings', on: 'phone', data: onBell({no: 'no key can be changed on a computer of this server, so there is nothing to notice'}), act: async p => { await bell(p).click(); await atBell(p, 'No key can be changed on a computer of this server'); if (await p.evaluate(() => window.wayNow)) throw new Error('the browser stays signed up') }},
  'notices-failed': {at: 'settings', on: 'phone', data: onBell({mark: '0102030405060708', failed: true, has: true}), act: p => atBell(p, 'The last one did not arrive')},
  // What a phone shows, drawn from what the worker really asks of the browser.
  'notices-shown': {at: '', on: 'phone', act: async p => {
    const did = await p.evaluate(async source => {
      const on = {}, shown = [], opened = [], tell = async (kind, more) => { let all = []; on[kind]({waitUntil: x => all.push(x), ...more}); await Promise.all(all) };
      const has = {addEventListener: (k, f) => { on[k] = f }, skipWaiting: () => {}, registration: {showNotification: async (title, more) => { shown.push([title, more]) }}, clients: {matchAll: async () => window.openNow || [], openWindow: async to => { opened.push(to) }}};
      new Function(...Object.keys(has), source)(...Object.values(has));
      for (const t of ['A key change needs you.', 'A key change did not work.', 'A key change worked.', 'Another text', 'A key change worked. ', '{"title": "x", "url": "https://bad.example"}', '']) await tell('push', {data: {text: () => t}});
      await tell('push', {data: null}); const notification = {close: () => { opened.push('closed') }, data: 'https://bad.example', tag: 'https://bad.example'};
      await tell('notificationclick', {notification}); window.openNow = [{url: 'https://workmate.example/api/files/x/page', focus: () => opened.push('a file')}, {url: 'https://workmate.example/#s/1', focus: () => opened.push('the page')}]; await tell('notificationclick', {notification});
      document.body.innerHTML = ''; document.body.style.cssText = 'display:block;padding:90px 14px;background:#26323a;font:16px system-ui'; // no colours of Workmate: this is the phone
      for (const [title, {body}] of shown) { const e = document.createElement('div'), b = document.createElement('b'), s = document.createElement('div'); e.style.cssText = 'margin-bottom:10px;padding:14px 16px;border-radius:18px;background:#e9eef1;color:#111'; b.textContent = title; s.textContent = body; e.append(b, s); document.body.append(e) }
      return [shown.map(([t, m]) => [t, m.body, m.icon]), opened];
    }, fs.readFileSync(path.join(__dirname, '..', 'web', 'worker.js'), 'utf8'));
    const want = [['A key change needs you.', 'A key change did not work.', 'A key change worked.'].map(t => ['Workmate', t, '/icon-192.png']), ['closed', '/', 'closed', 'the page']]; if (JSON.stringify(did) !== JSON.stringify(want)) throw new Error(JSON.stringify(did));
  }},
  'settings-devices': {at: 'settings', data: d => { d.state.devices.push({id: 'p2', name: 'tablet', owner: 'someone.with.a.long.name@example.com', waiting: true}) }, act: to('Wants to join')},
};

// ---- The rules ----
// rules runs in the page and returns what is wrong.
function rules([touch, old]) {
  const bad = [], box = e => e.getBoundingClientRect(), name = e => `${e.tagName.toLowerCase()}${e.className ? '.' + String(e.className).trim().replace(/\s+/g, '.') : ''} "${(e.getAttribute('aria-label') || e.placeholder || e.textContent).trim().slice(0, 30)}"`;
  const top = [...document.querySelectorAll('dialog[open]')].pop() || document.body;
  const seen = [...top.querySelectorAll('*')].filter(e => e.checkVisibility({visibilityProperty: true}) && box(e).width > 0);
  const inScroll = e => e.closest('pre, .seg, .tb, .chips');
  for (const e of seen) {
    const r = box(e), s = getComputedStyle(e);
    if (!inScroll(e) && (r.right > innerWidth + 1 || r.left < -1)) bad.push('sticks out of the screen: ' + name(e));
    if (!inScroll(e) && e.scrollWidth > e.clientWidth + 1 && s.overflowX !== 'visible' && s.textOverflow !== 'ellipsis' && !/INPUT|TEXTAREA/.test(e.tagName)) bad.push('wider than its place: ' + name(e));
  }
  // A lead is stored under its old name, and nobody may see that one.
  if (!old && [top.innerText, ...seen.map(e => `${e.getAttribute('aria-label')} ${e.title}`)].some(t => /(?<!password |package )manager/i.test(t))) bad.push('says manager for a lead');
  // One left edge for what is under each other.
  for (const q of ['.pg', '#log']) for (const c of top.querySelectorAll(q)) {
    const left = box(c).left + parseFloat(getComputedStyle(c).paddingLeft);
    for (const e of c.children) if (seen.includes(e) && Math.abs(box(e).left - left) > 1) bad.push('not on the left edge: ' + name(e));
  }
  // Controls. Rows of a list may touch; other controls may not.
  const all = seen.filter(e => e.matches('button, input, select, textarea, summary, a') && (!e.closest('.a') || e.matches('button'))), rows = '.row, .kept, .cap, .spine, summary, .m, .i, .ln > button, .pr, .tls button';
  if (touch) for (const e of all) if (box(e.matches('input[type=checkbox]') && e.closest('label') || e).height < 43.5) // a tap on its label ticks it too
    bad.push('too low for a finger: ' + name(e));
  const loose = all.filter(e => !e.matches(rows) && !e.closest('.cmp, .duo') && !(e.closest('dialog') && e.matches('.shut')));
  loose.forEach((a, i) => loose.slice(i + 1).forEach(b => {
    const x = box(a), y = box(b), dx = Math.max(x.left, y.left) - Math.min(x.right, y.right), dy = Math.max(x.top, y.top) - Math.min(x.bottom, y.bottom);
    if (a.closest('.tabs')) return; // halves of one bar
    const same = ['#side', '#sub', '#threads', '#log', '#updwho', '#tray', '#under'].every(q => a.closest(q) === b.closest(q)) && (e => e(a) === e(b))(e => e.closest('.it, .who, .ask, dialog, .in > div, #fill, .turnon, .warn, .foot'));
    if (!same) return;
    if (Math.max(dx, dy) < 5.5) bad.push(`too close: ${name(a)} and ${name(b)}`);
    if (dy < 0 && (Math.abs(x.top - y.top) > 1 || Math.abs(x.bottom - y.bottom) > 1)) bad.push(`next to each other, but not level: ${name(a)} and ${name(b)}`);
  }));
  // Room between text and the control under it.
  for (const e of loose) if (e.type !== 'range') { // a slider is lower than where you can touch it
    let c = e; while (!c.previousElementSibling && c.parentElement.matches('.ops')) c = c.parentElement;
    const up = c.previousElementSibling;
    if (up && seen.includes(up) && !up.matches('button, input, select, textarea, #tray') && up.textContent.trim() && box(c).top - box(up).bottom > -1 && box(c).top - box(up).bottom < 3.5) bad.push('no room above: ' + name(e));
  }
  // What belongs to a row starts at its top, not halfway.
  for (const it of top.querySelectorAll('.it')) if (seen.includes(it)) {
    const text = box(it.firstElementChild);
    for (const e of it.querySelectorAll(':scope > .b, :scope > .ops > .b')) { const r = box(e); if (r.top < text.bottom - 1 && r.top > text.top + 8 && !it.querySelector(':scope > div > input')) bad.push('floats halfway its row: ' + name(e)) }
  }
  for (const g of top.querySelectorAll('.it, .ask, dialog, .warn')) if (g.querySelectorAll('.b.main').length > 1) bad.push('more than one main button: ' + name(g));
  return [...new Set(bad)];
}

// stand puts made-up answers in the place of the server.
function stand({waits, choices, replies = true, starts, update, here, keeps, fails, fault, older, page, adding, lost, split, drafts, versions, report, fleet, me, app, state, setup, events, inIt, deleted, folder, only, contents, goes, fit, refuses, hub, ways, arrives, outgoing, makes, modelling, admins, keychanges, bell, move}) {
  if (self !== top) return;
  if (bell?.way && bell.way !== 'http') { // a browser that can show notices, or not
    const {way} = bell, put = (on, k, value) => Object.defineProperty(on, k, {value, configurable: true}), sub = {endpoint: 'https://push.example/made-up', toJSON: () => ({endpoint: sub.endpoint, expirationTime: null, keys: {p256dh: 'made-up-key', auth: 'made-up-auth'}}), unsubscribe: async () => { window.wayNow = null }};
    put(window, 'isSecureContext', true); put(crypto, 'subtle', {digest: async () => Uint8Array.from({length: 32}, (_, i) => i + 1).buffer}); window.wayNow = bell.has ? sub : null;
    if (way === 'iphone') put(navigator, 'standalone', false);
    if (way !== 'iphone' && way !== 'none') {
      const at = {pushManager: {getSubscription: async () => window.wayNow, subscribe: async o => { if (way === 'fails') throw new DOMException('no', 'AbortError'); window.signedUp = [o.userVisibleOnly, o.applicationServerKey.length]; return window.wayNow = sub }}};
      put(window, 'PushManager', class {}); put(navigator, 'serviceWorker', {getRegistration: async () => at, register: async (file, o) => { window.started = [file, o.scope]; return at }, ready: Promise.resolve(at)});
      const says = {permission: way === 'denied' ? 'denied' : 'default', requestPermission: () => { window.askedYou = (window.askedYou || 0) + 1; says.permission = {refused: 'denied', dismissed: 'default'}[way] || 'granted'; return way === 'wait' ? new Promise(() => {}) : Promise.resolve(says.permission) }}; put(window, 'Notification', says);
    }
  }
  if (lost) for (const [k, v] of Object.entries({me, state})) localStorage.setItem(k, JSON.stringify(v)); // what the window still has from before
  const live = () => `event: state\ndata: ${JSON.stringify(window.stateNow || state)}\n\n` + (update ? `event: update\ndata: ${JSON.stringify(update)}\n\n` : ''), answer = x => new Response(JSON.stringify(x), {headers: {'Content-Type': 'application/json'}});
  // After the steps of the open session comes what is not finished yet.
  let line = 0, last = '';
  const rest = url => { const id = /session=(\w+)/.exec(url)?.[1]; return id ? `event: partial\ndata: ${JSON.stringify({session: id, text: ''})}\n\n` : '' };
  const heard = new Set;
  // What a folder has to do with GitHub. An older app does not tell a phone.
  const tells = (all, as = x => x) => (all ? only : folder) === 'wait' ? null : folder === 'old' ? answer({folders: []}) : answer(as({...folder || {git: false}, ...(all && only !== 'none' && {only: only || {}})}));
  window.fetch = async (url, opts) => {
    const at = String(url).split('?')[0];
    if (starts) { // the first start: no server before somebody chose one, and what is pressed counts
      if ((app.home !== 'here' || starts.shut) && /^\/(api\/|app\/live)/.test(at)) return new Response('not yet', {status: 502});
      if (opts?.method === 'POST' && !/^\/(app\/live|api\/)/.test(at)) {
        const q = opts.body ? JSON.parse(opts.body) : {}, says = starts[at]; (window.pressed ||= []).push([at, ...Object.values(q)].join(' '));
        if (says) return says === 'wait' ? new Promise(() => {}) : new Response(says, {status: 400});
        if (at === '/app/home') Object.assign(app, {home: q.home, server: q.name || app.server, login: q.home === 'server', link: 'connecting', data: q.home === 'here' ? starts.data : undefined});
        if (at === '/app/folder/root') app.folders = [starts.root];
        if (at === '/app/accounts') app.accounts.push({id: 'new', name: q.name, kind: q.kind, signedIn: true, models: []});
        return new Response(null, {status: 204});
      }
    }
    if (at === '/api/added') return adding === 'wait' ? new Promise(() => {}) : adding ? new Response(adding, {status: 413}) : answer({id: 'i1'});
    if (at === '/api/me') return answer(window.meNow || me);
    if (/^\/(api|app)\/keychanges$/.test(at)) { // the window asks its own computer, and any other page asks the server
      const here = at.startsWith('/app'), now = window.keysNow ??= keychanges;
      if (opts?.method === 'POST') { (window.keyWords ||= []).push(opts.body); return window.keyNo ? new Response(window.keyNo, {status: 400}) : new Response(null, {status: here ? 204 : 202}) }
      return now === 'old' ? new Response('404 page not found', {status: 404}) : typeof now === 'string' ? new Response(now, {status: 403}) : here ? now ? answer(now) : new Response('this version of Workmate cannot use vaults yet', {status: 403}) : answer({computers: now && now.vaults.length + now.changes.length ? {c1: now} : {}});
    }
    if (at === '/api/notices') {
      const does = opts?.method || 'GET'; (window.belled ||= []).push(does + (opts?.body ? ' ' + opts.body : ''));
      if (!bell || bell === 'old') return new Response('404 page not found', {status: 404});
      if (does === 'GET') return answer({key: bell.key, mark: bell.mark, failed: bell.failed});
      if (does === 'POST' && bell.no) return new Response(bell.no, {status: 409});
      bell.mark = does === 'POST' ? '0102030405060708' : undefined; return new Response(null, {status: 204});
    }
    if (at === '/app/update' && !opts?.body) { const x = self.here || here; return x === 'old' ? new Response('not found', {status: 404}) : answer(x || {offer: null, starting: false, work: 0}) }
    if (/^\/(api|app)\/update$/.test(at)) { const q = JSON.parse(opts.body); (window.words ||= []).push([at, q.id, q.do, q.step, q.offer].filter(Boolean).join(':')); return update?.refuses || here?.refuses ? new Response(update?.refuses || here.refuses, {status: 409}) : new Response(null, {status: 204}) }
    if (at === '/app/admin' && admins?.says) return admins.says === 'wait' ? new Promise(() => {}) : new Response(admins.says, {status: 400});
    if (at === '/app/admin/log') return answer(admins?.ran || {});
    if (at === '/app/status') return answer(app);
    if (at === '/api/diagnostics') return answer(fleet);
    if (/\/diagnostics$/.test(at)) return answer(report);
    // What waits under a coordinator, by what its sessions do, or as a state gives it. An older server
    // knows no such address. What is answered goes in answers, and is no longer open after that.
    const seenBy = (c, boss) => { const x = (window.stateNow || state).sessions, of = id => x.find(s => s.id === id); return c.private || c.session && of(c.session)?.own && !of(boss)?.own ? {id: c.id, session: c.session, seq: c.seq, at: c.at, private: true, ...(c.how && {how: 'gone'})} : c };
    const leftAt = (boss, of) => { const all = (window.leftNow ??= boss === 's0' && choices || []).filter(c => !c.how && (!of || c.session === of)); return all.length && {choices: all.map(c => of ? {...c} : seenBy(c, boss))} };
    const tellsLeft = events => { on.steps({session: 's0', events}); on.session({...rowOf('s0'), choices: leftNow.some(c => !c.how) ? leftNow.filter(c => !c.how).map(c => c.session || '') : undefined}) }, next = () => window.nextSeq = Math.max(window.nextSeq || 0, events.length) + 1;
    window.endsChoice = (id, how, more, text) => { const c = (window.leftNow ??= choices || []).find(c => c.id === id); if (!how) { for (const k of ['how', 'option', 'words', 'answer']) delete c[k]; return tellsLeft([]) } Object.assign(c, {how, ...more}); const seq = next(); const e = {seq, at: Date.now(), choice: seenBy(c, 's0')}; if (how === 'answered') c.answer = seq;
      tellsLeft([how === 'answered' ? {...e, kind: 'user', id: 'by' + seq, by: 'phone', text: text || `${c.session ? rowOf(c.session).title + ':' : c.question} ${c.words || c.options[c.option - 1]}`, answers: {id}, ...(c.session && {threads: [c.session]})} : {...e, kind: 'choice'}]) };
    window.leavesChoice = c => { const seq = next(); (window.leftNow ??= choices || []).push(c = {at: Date.now(), ...c, seq}); tellsLeft([{seq, at: Date.now(), kind: 'choice', choice: seenBy(c, 's0')}]) };
    if (/\/waiting$/.test(at)) {
      const now = window.waitsNow ?? waits, boss = at.split('/')[3], all = (window.stateNow || state).sessions, of = id => all.find(s => s.id === id); window.looked = (window.looked || 0) + 1;
      if (now === 'old') return new Response('404 page not found', {status: 404});
      const way = id => { const s = of(id); return !s ? null : s.parent === boss ? [id] : s.parent && way(s.parent) ? [...way(s.parent), id] : null };
      const list = now || all.filter(s => s.state === 'asking' && !s.archived && way(s.id)).map(s => ({session: s.id, event: {kind: 'ask', id: 'w-' + s.id, tool: 'Bash', text: 'npm test', detail: 'npm test -- --run order-button'}}));
      return answer({replies: window.repliesNow ?? replies, ...(leftAt(boss, new URL(url, location).searchParams.get('of')) || {}), asks: list.filter(a => !(window.isOver ||= []).includes(a.event.id)).map(a => { const hid = of(a.session)?.own && !of(boss).own; return {way: way(a.session), ...a, ...(hid && {private: true, event: {kind: 'ask', id: a.event.id}})} })});
    }
    // What goes to a session stands in wrote, with whose it is. sendsNow says what goes wrong with it.
    if (opts?.method === 'POST' && /^\/api\/sessions\/\w+\/messages$/.test(at)) {
      (window.wrote ||= []).push({to: at.split('/')[3], ...JSON.parse(opts.body)}); const says = window.sendsNow;
      if (says === 'wait') await new Promise(r => { window.letGo = r }); if (says === 'lost') throw new TypeError('no connection'); else if (says && says !== 'wait') return new Response(says[1], {status: says[0]});
      const {answers, text} = wrote.at(-1), c = answers && leftNow.find(c => c.id === answers); if (c?.how) return new Response(c.how === 'answered' ? 'This was answered already.' : 'This was taken back, so nothing was sent.', {status: 409});
      if (c) { const n = c.options?.indexOf(text) + 1; endsChoice(c.id, 'answered', n ? {option: n} : {words: text}) }
      return new Response(null, {status: 204});
    }
    // Send now, and back for Change and Remove. The app decides later, so a state plays that with waitsNext.
    if (opts?.method === 'POST' && /^\/api\/sessions\/\w+\/(back|now)$/.test(at)) {
      (window.stripped ||= []).push(at.split('/')[4] + ' ' + JSON.parse(opts.body).ids.join()); const no = window.stripNo;
      if (no === 'lost') throw new TypeError('no connection'); return no ? new Response(no, {status: 409}) : new Response(null, {status: 202});
    }
    if (/\/answer$/.test(at)) {
      const q = JSON.parse(opts.body); (window.answers ||= []).push(at.split('/')[3] + ' ' + opts.body); if (window.refusesNow) return new Response(window.refusesNow, {status: 409});
      (window.isOver ||= []).push(q.id); return new Response(null, {status: 204});
    }
    if (/\/here$/.test(at)) { (window.heres ||= []).push(at.split('/')[3]); return new Response(null, {status: 204}) }
    if (/\/memory$/.test(at)) { window.asked = (window.asked || 0) + 1; return keeps === 'wait' ? new Promise(() => {}) : typeof keeps === 'string' ? new Response(keeps, {status: 502}) : answer(keeps || {decisions: [], open: []}) }
    // A start that waits for its folder. What a page sends stands in sent, and the words of the window in yeses.
    window.arrivalNow = (more, w) => { ways ||= {}; if (more) ways.g1 = {...ways.g1, ...w, problem: w.problem, ...more}; else delete ways.g1 };
    if (at === '/app/get') { if (opts?.method !== 'POST') return answer(window.outgoingNow || outgoing || {local: '', push: 'no', merge: false}); (window.yeses ||= []).push(JSON.parse(opts.body)); return new Response(null, {status: 204}) }
    if (at.startsWith('/api/arrivals')) {
      const id = at.split('/')[3], q = opts?.body && JSON.parse(opts.body); ways ||= {};
      if (!q) return ways[id] === 'wait' ? new Promise(() => {}) : ways[id] ? answer(ways[id]) : new Response('this start is not there any more', {status: 404});
      (window.sent ||= []).push(id ? {id, ...q} : q); const says = window.arrives ?? arrives; if (says === 'wait') return new Promise(() => {});
      const x = id ? {...ways[id], ...q.start} : q, stops = q.do === 'stop', now = {...x, id: x.id || id, n: id ? q.n + 1 : 1, title: x.text.split('\n')[0], by: 'phone', at: 0, files: [], step: stops ? 'stop' : q.do && x.problem?.kind === 'session' ? 'start' : '', problem: undefined, made: x.made || {}, bare: x.bare || q.do === 'bare', ways: stops ? [] : ['stop']};
      if (says?.status) return new Response(says.text, {status: says.status, headers: says.id ? {'X-Workmate-Arrival': says.id} : {}});
      if (q.do === 'leave') delete ways[id]; else ways[now.id] = now;
      if (says === 'lost') throw new TypeError('no connection');
      return answer({id: now.id, n: now.n});
    }
    if (at === '/api/repos') {
      const of = new URL(url, location).searchParams.get('repo'), one = of && (hub.one?.[of] || {...hub, repos: (hub.repos || []).filter(r => r.name === of)});
      return hub === 'wait' ? new Promise(() => {}) : typeof hub === 'string' ? new Response(hub, {status: 502}) : answer({folders: [], github: one || hub});
    }
    if (at === '/app/repos') return answer([...Array(12)].map((_, i) => ({name: 'example/' + ['webshop','notes','website','handbook','a-very-long-name-of-a-repository-that-does-not-fit'][i%5] + (i > 4 ? i : ''), private: i % 2 === 0, old: i === 3, about: i === 1 ? 'Notes about everything that has to be done this year and the next, in one place' : ''})));
    if (at === '/app/setup') return answer(setup);
    if (at === '/app/deleted') return answer(deleted || []);
    if (at === '/app/folder') return tells(/unsent/.test(url)) || new Promise(() => {});
    if (/^\/(app\/folder|api\/folders)\/models$/.test(at)) { // which models may work in a folder; modelling says what goes wrong
      const q = JSON.parse(opts.body), says = window.modelsNow ?? modelling; (window.modelled ||= []).push([at, q]);
      if (says === 'wait') return new Promise(() => {});
      if (Array.isArray(says)) return new Response(says[1], {status: says[0]});
      if (at === '/app/folder/models' && !says) for (const f of app.folders) if (f.path === q.folder || q.inside && f.path.startsWith(q.folder)) { // a phone hears it later, from the computer
        if (!q.every) for (const id in f.who) f.who[id].use = 'no';
        else for (const id in f.models) f.who[id].use = 'yes';
        f.models = q.every ? {} : Object.fromEntries(Object.entries(q.picks).map(([id, l]) => [id, Object.fromEntries(l.map(m => [m, 'yes']))])); f.set[''] = ['others'];
      }
      return new Response(null, {status: 204});
    }
    if (at === '/app/folder/publish' && opts?.method === 'POST') {
      const q = JSON.parse(opts.body); window.went = q;
      if (refuses) { const code = refuses[0]; const text = refuses[1]; refuses = null; return new Response(text, {status: code}) }
      app.sends = {[q.path]: {repo: q.into || q.owner + '/' + q.name, step: 'commit', busy: true}}; return new Response(null, {status: 204});
    }
    if (at === '/app/folder/publish') return goes === 'wait' ? new Promise(() => {}) : typeof goes === 'string' ? new Response(goes, {status: 400}) : answer({...goes, ...(/into=/.test(url) && {into: new URL(url, location).searchParams.get('into')})});
    if (at === '/app/folder/link') return fit ? answer({fit}) : new Response('GitHub cannot be reached now. Nothing changed.', {status: 400});
    if (at === '/app/folder/contents') return contents === 'busy' ? new Promise(() => {}) : answer({path: new URL(url, location).searchParams.get('path'), ...contents});
    // Another name for a folder. look and does are what the app finds and answers: an object, a text that
    // says no, or wait. What was asked stands in moved.
    if (at === '/app/folder/move') {
      const q = opts?.method === 'POST' && JSON.parse(opts.body), u = new URL(url, location).searchParams, now = window.moveNow ?? move ?? {}, says = q ? now.does : now.look, back = q ? q.back : u.get('back');
      const path = q ? q.path : u.get('path'), name = q ? q.name : u.get('name'); (window.moved ||= []).push([q ? 'do' : 'look', back ? 'back ' + back : name || ''].join(' ').trim());
      if (says === 'wait') return new Promise(() => {});
      if (typeof says === 'string') return new Response(says, {status: 409});
      if (q) (window.saw ||= []).push(q.saw);
      const got = {path, ...name && {to: path.replace(/[^\\]+$/, name)}, along: {}, ...says}, no = q && !got.id;
      if (q && !no && move.after) { Object.assign(app, move.after.app); Object.assign(inIt, move.after.inIt); window.stateNow = move.after.state; setTimeout(() => on.state(move.after.state), 50) }
      return new Response(JSON.stringify(got), {status: no ? 409 : 200, headers: {'Content-Type': 'application/json'}});
    }
    if (at === '/app/folder/move/leave') { (window.moved ||= []).push('leave ' + JSON.parse(opts.body).id); app.renamed = []; return new Response(null, {status: 204}) }
    if (/\/stop$/.test(at)) { (window.moved ||= []).push('stop ' + at.split('/')[3]); return new Response(null, {status: 204}) }
    if (at === '/app/folder/delete' && opts?.method === 'POST' && contents?.problem) return new Response(contents.problem, {status: 400});
    if (at === '/app/desk/clicks') { if (opts?.method === 'DELETE') { app.clicks = []; return new Response(null, {status: 204}) } return app.clicks === 'wait' ? new Promise(() => {}) : app.clicks === 'bad' ? new Response('no', {status: 500}) : answer(app.clicks || []) }
    if (at === '/app/notes') return answer(app.changed ? drafts : []);
    if (at === '/api/notes') return answer({notes: state.notes, versions});
    if (at === '/app/live' && lost) return new Response('the server cannot be reached', {status: 502});
    if (at === '/app/live') { last = rest(url); return answer({id: String(++line)}) }
    if (at.startsWith('/app/live/')) return heard.has(at) ? new Promise(() => {}) : (heard.add(at), new Response(live() + last));
    // The same on a phone, by the server. does is how the wish ends there: an object, wait, lost for one
    // that never came, or made-lost if only the answer got lost.
    if (at === '/api/folders' && /about=rename/.test(url)) {
      const u = new URL(url, location).searchParams, says = (window.moveNow ?? move ?? {}).look, path = u.get('folder'), name = u.get('name'); (window.moved ||= []).push(['look', u.get('back') ? 'back ' + u.get('back') : name || ''].join(' ').trim());
      if (says === 'wait') return new Promise(() => {});
      return typeof says === 'string' ? new Response(says, {status: 409}) : answer({folders: [], rename: {path, ...name && {to: path.replace(/[^\\]+$/, name)}, along: {}, ...says, look: 'l' + window.moved.length}});
    }
    if (at === '/api/folders/rename') {
      const q = JSON.parse(opts.body), says = (window.moveNow ?? move ?? {}).does ?? {phase: 'done'}; (window.moved ||= []).push('do ' + (q.back ? 'back ' + q.back : q.name)); (window.saw ||= []).push(q.saw);
      if (says === 'lost') throw new TypeError('no connection');
      if (typeof says === 'string' && !/^(wait|made-lost)$/.test(says)) return new Response(says, {status: 409});
      const wish = more => { const now = more.phase === 'done' && move.after ? {...move.after.state, moves: move.after.state.moves.map((m, i, all) => i < all.length - 1 ? m : {...m, id: q.id})} : window.stateNow || state; window.stateNow = {...now, wishes: [...(now.wishes || []).filter(w => w.id !== q.id), {id: q.id, computer: q.computer, folder: q.folder, name: q.name || 'webshop', back: q.back, by: 'phone', at: 0, ...more}]}; if (more.phase === 'done' && move.after) Object.assign(inIt, move.after.inIt) };
      window.wishNow = more => { wish(more); on.state(window.stateNow) };
      if (says === 'made-lost') { wish({phase: 'done'}); throw new TypeError('no connection') }
      wish({phase: 'asked'}); setTimeout(() => { on.state(window.stateNow); if (says !== 'wait') setTimeout(() => window.wishNow(says), 50) }, 20);
      return answer({id: q.id});
    }
    if (at === '/api/folders' && /about=/.test(url)) return tells(/=unsent/.test(url), folder => ({folders: [], about: folder})) || new Promise(() => {});
    if (at === '/api/folders/new') { // a folder in another one; makes says what goes wrong, and a page can change that
      const q = JSON.parse(opts.body), says = window.makesNow ?? makes, there = () => { inIt[q.folder] = [...inIt[q.folder], q.name]; inIt[q.folder + '\\' + q.name] = [] }; (window.sent ||= []).push(q);
      if (says === 'wait') await new Promise(r => { window.letGo = r });
      if (says === 'lost') return new Response('this computer does not answer', {status: 504});
      if (says === 'made-lost') { there(); throw new TypeError('no connection') }
      if (says?.length && says !== 'wait') return new Response(says, {status: 400});
      there(); return answer({path: q.folder + '\\' + q.name, folders: inIt[q.folder].map(name => ({name}))});
    }
    if (at === '/api/folders') {
      const folder = new URL(url, location).searchParams.get('folder'), names = inIt[folder];
      return names ? answer({folders: names.map(name => ({name})), repo: /webshop|bakery/.test(folder)}) : new Response('This folder cannot be read: access is denied', {status: 502});
    }
    if (at === '/api/live') return new Response(new ReadableStream({start: c => c.enqueue(new TextEncoder().encode(live() + rest(url)))}));
    if (fails && /^\/api\/sessions\/\w+\/events$/.test(at)) { fails--; (window.failed ||= []).push(performance.now()); return new Response(fault ? 'no such session' : 'The server starts', {status: fault || 502}) }
    const q = new URL(url, location).searchParams, of = q.get('of');
    if (!older && (of || page && q.has('own')) && /^\/api\/sessions\/\w+\/events$/.test(at)) { // the steps of one subagent, or of the session itself
      const asks = new Map(events.filter(e => e.kind === 'ask').map(e => [e.id, e.parent])), whose = e => e.kind === 'answer' && !(e.nobody && !of) ? asks.get(e.id) : e.parent, shut = new Set(events.filter(e => e.kind === 'answer' && !e.nobody).map(e => e.id)), over = events.some(e => e.id === of && e.kind === 'result');
      const all = events.filter(e => of ? whose(e) === of || e.id === of || !over && /^(done|stopped)$/.test(e.kind) && events.some(x => x.id === of) : !whose(e) || e.kind === 'ask' && !shut.has(e.id)), before = +q.get('before') || events.length + 1;
      const now = all.filter(e => e.seq < before), some = now.slice(-(page || 60)), first = now.length > some.length ? some[0].seq : 1;
      return answer({first, last: events.length, events: first > 1 && of && !q.has('before') ? [all[0], ...some] : some, partial: ''});
    }
    if (/^\/api\/sessions\/\w+\/events$/.test(at)) window.readSteps = (window.readSteps || 0) + 1;
    if (page && /^\/api\/sessions\/\w+\/events$/.test(at)) { // as the server does it: so many steps at a time
      const end = +(/before=(\d+)/.exec(url)?.[1] || events.length + 1) - 1, from = Math.max(0, end - page);
      return answer({first: from + 1, last: end, events: events.slice(from, end), partial: ''});
    }
    if (/^\/api\/sessions\/\w+\/events$/.test(at)) return answer(/before=/.test(url) ? {first: 1, events: events.slice(0, split)} : {first: split + 1, last: events.length, events: events.slice(split), partial: ''});
    return answer({});
  };
}

(async () => {
  fs.rmSync(out, {recursive: true, force: true}); fs.mkdirSync(out, {recursive: true});
  const browser = await chromium.launch({args: ['--mute-audio', '--autoplay-policy=document-user-activation-required']}), wrong = [], jobs = [], took = {phone: [], window: []};
  const looks = {phone: {viewport: {width: 360, height: 780}, colorScheme: 'dark', hasTouch: true, isMobile: true, deviceScaleFactor: 2}, window: {viewport: {width: 1000, height: 780}, colorScheme: 'light', deviceScaleFactor: 1.5}};
  for (const [name, s] of Object.entries(states)) for (const on of Object.keys(looks)) if ((!s.on || s.on === on) && name.includes(only)) jobs.push([name, s, on]);
  const shoot = async ([name, s, on]) => {
    const context = await browser.newContext({...looks[on], ...(s.width && (on === 'window' || s.on === 'phone') ? {viewport: {width: s.width, height: s.height || 950}} : {}), reducedMotion: 'reduce', locale: 'en-GB', timezoneId: s.zone || 'UTC'}), p = await context.newPage(), id = `${on}-${name}`;
    p.setDefaultTimeout(8000);
    p.on('pageerror', e => wrong.push([id, e.message]));
    try {
      const d = clone(full), window = on === 'window' || s.app; if (window) Object.assign(d.me, {id: 'c1', name: 'desktop', mayApprove: false});
      s.data?.(d);
      d.inIt ||= inIt;
      d.split = s.past?.length || 0; d.page = s.page;
      d.events = [...s.past || [], ...s.talk || talk].map(([kind, more], i) => ({seq: i + 1, at: NOW, kind, ...more}));
      const opens = async p => {
        await p.clock.setFixedTime(NOW);
        await p.route('**/*', r => new URL(r.request().url()).pathname === '/' ? r.fulfill({contentType: 'text/html', body: (s.strip ? withStrip() : page).replace('<html ', `<html data-page="old" ${window ? 'data-app ' : ''}`)}) : /\/page$/.test(r.request().url()) ? r.fulfill({contentType: 'text/html', body: drawing}) : /\/files\/i1$/.test(r.request().url()) ? r.fulfill({contentType: 'image/svg+xml', body: '<svg xmlns="http://www.w3.org/2000/svg" width="800" height="500"><rect width="800" height="500" fill="#8ac"/><circle cx="400" cy="250" r="150" fill="#fff"/></svg>'}) : /\/screen$/.test(new URL(r.request().url()).pathname) ? r.fulfill({contentType: 'image/svg+xml', body: deskScreen}) : r.fulfill({status: 204}));
        await p.addInitScript(stand, d);
        await p.addInitScript(x => self === top && localStorage.setItem('pick', JSON.stringify(x)), s.pick || {model: 'm1', effort: 'high'});
        await p.goto('http://workmate.example/#' + (s.at || ''));
      };
      await opens(p);
      await p.locator('#note').waitFor({state: d.me.waiting || d.lost || s.note ? 'visible' : 'hidden'});
      if (s.at?.startsWith('s/')) await p.locator(/^s\/.*\//.test(s.at) ? '#log .ln:visible, #log p:visible' : '#log .u:visible, #log .ln:visible, #log > .a:visible').first().waitFor();
      if (/^d(\/|iag)/.test(s.at || '')) await p.getByText('Measuring…').waitFor({state: 'detached'});
      if (s.at?.startsWith('m/') && d.keeps !== 'wait') await p.getByText('Loading…').waitFor({state: 'detached'});
      if (s.at?.startsWith('note/')) await p.getByRole('textbox', {name: 'Text', exact: true}).waitFor();
      await s.act?.(p, on, async () => { const q = await context.newPage(); q.setDefaultTimeout(8000); q.on('pageerror', e => wrong.push([id, e.message])); await opens(q); return q }); // another page of the same browser
      await p.evaluate(() => new Promise(r => requestAnimationFrame(() => requestAnimationFrame(r))));
      for (const w of await p.evaluate(rules, [on === 'phone', s.old])) wrong.push([id, w]);
      await p.screenshot({path: path.join(out, id + '.png')});
      took[on].push(id);
      if (s.both) { // light on the phone and dark in the window too
        await p.emulateMedia({colorScheme: on === 'phone' ? 'light' : 'dark'});
        await p.screenshot({path: path.join(out, id + '-other.png')}); took[on].push(id + '-other');
      }
    } catch (e) { wrong.push([id, e.message.split('\n')[0]]) } finally { await context.close() }
  };
  const count = jobs.length;
  await Promise.all(Array.from({length: 4}, async () => { while (jobs.length) await shoot(jobs.shift()) }));
  // All of them next to each other, to look at in one go.
  for (const on of Object.keys(took)) for (let i = 0, n = on === 'phone' ? 10 : 6; i * n < took[on].length; i++) {
    const p = await browser.newPage({viewport: {width: 1900, height: 100}});
    await p.setContent(`<body style="margin:0;padding:10px;background:#888;display:grid;grid-template-columns:repeat(${on === 'phone' ? 5 : 2},1fr);gap:10px;font:14px monospace">` + took[on].sort().slice(i * n, i * n + n).map(id => `<div>${id}<img style="width:100%;display:block" src="data:image/png;base64,${fs.readFileSync(path.join(out, id + '.png'), 'base64')}"></div>`).join(''));
    await p.screenshot({path: path.join(out, `all-${on}-${i + 1}.png`), fullPage: true});
    await p.close(); // all of them open is more than a small computer has
  }
  await browser.close();
  // The same mistake shows in many states; say it once.
  const where = {};
  for (const [id, w] of wrong.sort()) (where[w] ||= []).push(id);
  for (const [w, ids] of Object.entries(where)) console.error(`✗ ${w}\n    ${ids.slice(0, 4).join(', ')}${ids.length > 4 ? ` and ${ids.length - 4} more` : ''}`);
  console.log(`${count} pictures in ${out}, ${Object.keys(where).length} wrong`);
  process.exit(wrong.length ? 1 : 0);
})();
